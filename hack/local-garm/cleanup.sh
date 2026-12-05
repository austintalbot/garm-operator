#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
#
# Robust, idempotent cleanup for the local kind + garm-server + garm-operator setup.
#
# Default behavior:
#   1. Gracefully deletes garm-operator CRs in reverse dependency order while
#      garm-server is still running (so GitHub scale sets / webhooks are cleaned up).
#   2. Strips stuck finalizers if deletion times out (e.g. garm-server is down).
#   3. Deletes the garm-server and garm-runners namespaces and stops lingering
#      port-forwards.
#
# With --all / --cluster:
#   Also deletes the `garm-operator` kind cluster and removes `kind-registry`.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OPERATOR_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
KIND_CLUSTER_NAME="${CAPI_KIND_CLUSTER_NAME:-garm-operator}"
KUBE_CONTEXT="${KUBE_CONTEXT:-kind-${KIND_CLUSTER_NAME}}"
OPERATOR_NS="${OPERATOR_NS:-garm-operator-system}"
REG_NAME="${REG_NAME:-kind-registry}"
CR_DELETE_TIMEOUT="${CR_DELETE_TIMEOUT:-30s}"

DELETE_CLUSTER="false"
PRUNE_IMAGES="false"
FORCE="false"

usage() {
  cat <<EOF
Usage: $(basename "$0") [options]

Options:
  --all, --cluster   Also delete the kind cluster (${KIND_CLUSTER_NAME}) and ${REG_NAME}.
  --prune-images     Remove local localhost:5000/garm and localhost:5000/controller images.
  --force            Skip waiting for graceful CR deletion and strip finalizers immediately.
  -h, --help         Show this help message.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --all|--cluster)
      DELETE_CLUSTER="true"
      shift
      ;;
    --prune-images)
      PRUNE_IMAGES="true"
      shift
      ;;
    --force)
      FORCE="true"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      usage
      exit 1
      ;;
  esac
done

resolve_kind_bin() {
  if [[ -x "${OPERATOR_ROOT}/bin/kind" ]]; then
    echo "${OPERATOR_ROOT}/bin/kind"
  elif command -v kind >/dev/null 2>&1; then
    command -v kind
  else
    echo ""
  fi
}

cluster_reachable() {
  kubectl --context "${KUBE_CONTEXT}" cluster-info >/dev/null 2>&1
}

strip_finalizers_for_kind() {
  local kind="$1"
  local names
  names="$(kubectl --context "${KUBE_CONTEXT}" -n "${OPERATOR_NS}" get "${kind}" -o name 2>/dev/null || true)"
  if [[ -z "${names}" ]]; then
    return 0
  fi
  for obj in ${names}; do
    echo "  -> stripping finalizers on ${obj}"
    kubectl --context "${KUBE_CONTEXT}" -n "${OPERATOR_NS}" patch "${obj}" \
      --type=merge -p '{"metadata":{"finalizers":null}}' >/dev/null 2>&1 || true
  done
}

delete_crs_gracefully() {
  # Reverse dependency order so child resources are removed from GARM/GitHub first.
  local kinds=(
    "runners.garm-operator.mercedes-benz.com"
    "pools.garm-operator.mercedes-benz.com"
    "scalesets.garm-operator.mercedes-benz.com"
    "repositories.garm-operator.mercedes-benz.com"
    "organizations.garm-operator.mercedes-benz.com"
    "enterprises.garm-operator.mercedes-benz.com"
    "githubcredentials.garm-operator.mercedes-benz.com"
    "githubendpoints.garm-operator.mercedes-benz.com"
    "images.garm-operator.mercedes-benz.com"
    "garmserverconfigs.garm-operator.mercedes-benz.com"
  )

  echo "==> Cleaning up garm-operator CRs in namespace ${OPERATOR_NS}"
  for kind in "${kinds[@]}"; do
    # Skip CRDs that are not installed in the cluster.
    if ! kubectl --context "${KUBE_CONTEXT}" get crd "${kind}" >/dev/null 2>&1; then
      continue
    fi
    local existing
    existing="$(kubectl --context "${KUBE_CONTEXT}" -n "${OPERATOR_NS}" get "${kind}" -o name 2>/dev/null || true)"
    if [[ -z "${existing}" ]]; then
      continue
    fi

    echo "  -> deleting ${kind}"
    if [[ "${FORCE}" == "true" ]]; then
      kubectl --context "${KUBE_CONTEXT}" -n "${OPERATOR_NS}" delete "${kind}" --all --wait=false --ignore-not-found >/dev/null 2>&1 || true
      strip_finalizers_for_kind "${kind}"
    else
      if ! kubectl --context "${KUBE_CONTEXT}" -n "${OPERATOR_NS}" delete "${kind}" --all --timeout="${CR_DELETE_TIMEOUT}" --ignore-not-found 2>/dev/null; then
        echo "  -> timed out deleting ${kind}; stripping finalizers"
        strip_finalizers_for_kind "${kind}"
      fi
    fi
  done
}

stop_port_forwards() {
  echo "==> Stopping lingering garm-server port-forwards (if any)"
  pkill -f "kubectl.*garm-server.*port-forward.*svc/garm-server" 2>/dev/null || true
}

delete_garm_namespaces() {
  echo "==> Removing garm-server and garm-runners namespaces"
  kubectl --context "${KUBE_CONTEXT}" delete -f "${SCRIPT_DIR}/k8s-manifests.yaml" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  for ns in garm-runners garm-server; do
    if kubectl --context "${KUBE_CONTEXT}" get namespace "${ns}" >/dev/null 2>&1; then
      if ! kubectl --context "${KUBE_CONTEXT}" delete namespace "${ns}" --timeout=45s --ignore-not-found 2>/dev/null; then
        echo "  -> namespace ${ns} stuck terminating; clearing namespace finalizers"
        kubectl --context "${KUBE_CONTEXT}" get namespace "${ns}" -o json \
          | jq '.spec.finalizers = []' \
          | kubectl --context "${KUBE_CONTEXT}" replace --raw "/api/v1/namespaces/${ns}/finalize" -f - >/dev/null 2>&1 || true
      fi
    fi
  done
}

if cluster_reachable; then
  delete_crs_gracefully
  stop_port_forwards
  if [[ "${DELETE_CLUSTER}" != "true" ]]; then
    delete_garm_namespaces
  fi
else
  echo "==> Cluster context '${KUBE_CONTEXT}' not reachable; skipping in-cluster resource cleanup"
  stop_port_forwards
fi

if [[ "${DELETE_CLUSTER}" == "true" ]]; then
  KIND_BIN="$(resolve_kind_bin)"
  if [[ -n "${KIND_BIN}" ]]; then
    if "${KIND_BIN}" get clusters 2>/dev/null | grep -qx "${KIND_CLUSTER_NAME}"; then
      echo "==> Deleting kind cluster '${KIND_CLUSTER_NAME}'"
      "${KIND_BIN}" delete cluster --name "${KIND_CLUSTER_NAME}"
    else
      echo "==> kind cluster '${KIND_CLUSTER_NAME}' already absent"
    fi
  else
    echo "Warning: kind binary not found; skipping cluster deletion" >&2
  fi

  if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx "${REG_NAME}"; then
    echo "==> Removing container '${REG_NAME}'"
    docker rm -f "${REG_NAME}" >/dev/null
  else
    echo "==> Container '${REG_NAME}' already absent"
  fi
fi

if [[ "${PRUNE_IMAGES}" == "true" ]]; then
  echo "==> Pruning local dev images"
  for img in "localhost:5000/garm:local" "localhost:5000/controller"; do
    ids="$(docker images --format '{{.ID}}' "${img}" 2>/dev/null | sort -u || true)"
    if [[ -n "${ids}" ]]; then
      # shellcheck disable=SC2086
      docker rmi -f ${ids} >/dev/null 2>&1 || true
    fi
  done
fi

echo "==> Cleanup complete."
