#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
#
# Builds the local `garm` repository into a lightweight image, pushes it to the
# kind local registry (localhost:5000/garm:local), and deploys garm-server into
# the `kind-garm-operator` cluster.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OPERATOR_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
GARM_REPO_DIR="${GARM_REPO_DIR:-$(cd "${OPERATOR_ROOT}/../garm" 2>/dev/null && pwd || true)}"
KUBE_CONTEXT="${KUBE_CONTEXT:-kind-garm-operator}"
IMAGE="${IMAGE:-localhost:5000/garm:local}"
INCLUDE_K8S_PROVIDER="false"
BUILD_WEBAPP="false"
SKIP_BUILD="false"

usage() {
  cat <<EOF
Usage: $(basename "$0") [options]

Options:
  --with-k8s-provider   Build garm-provider-k8s into the image and enable both
                        'dummy' and 'k8s' providers in garm-server.
  --build-webapp        Rebuild the SvelteKit WebUI from ../garm/webapp and
                        embed it into the garm binary (slower; opt-in).
  --garm-dir <path>     Path to local garm repository (default: ../garm).
  --skip-build          Skip docker build/push and only apply manifests.
  -h, --help            Show this help message.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --with-k8s-provider)
      INCLUDE_K8S_PROVIDER="true"
      shift
      ;;
    --build-webapp)
      BUILD_WEBAPP="true"
      shift
      ;;
    --garm-dir)
      GARM_REPO_DIR="$2"
      shift 2
      ;;
    --skip-build)
      SKIP_BUILD="true"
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

if [[ "${SKIP_BUILD}" != "true" ]]; then
  if [[ -z "${GARM_REPO_DIR}" || ! -d "${GARM_REPO_DIR}" ]]; then
    echo "Error: local garm repo not found. Pass --garm-dir /path/to/garm or set GARM_REPO_DIR." >&2
    exit 1
  fi
fi

if ! kubectl config get-contexts "${KUBE_CONTEXT}" >/dev/null 2>&1; then
  echo "Error: kubectl context '${KUBE_CONTEXT}' not found." >&2
  echo "Run 'make tilt-up' (or 'make kind-cluster') in ${OPERATOR_ROOT} first." >&2
  exit 1
fi

if [[ "${SKIP_BUILD}" != "true" ]]; then
  echo "==> Building ${IMAGE} from ${GARM_REPO_DIR} (INCLUDE_K8S_PROVIDER=${INCLUDE_K8S_PROVIDER}, BUILD_WEBAPP=${BUILD_WEBAPP})"
  DOCKER_BUILDKIT=1 docker build \
    -f "${SCRIPT_DIR}/Dockerfile.garm" \
    --build-context "localgarm=${SCRIPT_DIR}" \
    --build-arg "INCLUDE_K8S_PROVIDER=${INCLUDE_K8S_PROVIDER}" \
    --build-arg "BUILD_WEBAPP=${BUILD_WEBAPP}" \
    -t "${IMAGE}" \
    "${GARM_REPO_DIR}"

  echo "==> Pushing ${IMAGE}"
  docker push "${IMAGE}"
fi

echo "==> Applying garm-server manifests to context ${KUBE_CONTEXT}"
kubectl --context "${KUBE_CONTEXT}" apply -f "${SCRIPT_DIR}/k8s-manifests.yaml"

CONFIG_FILE="/etc/garm/config-dummy.toml"
if [[ "${INCLUDE_K8S_PROVIDER}" == "true" ]]; then
  CONFIG_FILE="/etc/garm/config-k8s.toml"
fi

kubectl --context "${KUBE_CONTEXT}" -n garm-server patch deployment garm-server \
  --type='json' \
  -p="[{\"op\":\"replace\",\"path\":\"/spec/template/spec/containers/0/args\",\"value\":[\"--config\",\"${CONFIG_FILE}\"]}]"

echo "==> Restarting garm-server and waiting for rollout"
kubectl --context "${KUBE_CONTEXT}" -n garm-server rollout restart deployment/garm-server
kubectl --context "${KUBE_CONTEXT}" -n garm-server rollout status deployment/garm-server --timeout=120s

echo ""
echo "garm-server is ready (config: ${CONFIG_FILE})."
echo "  - Operator URL:  http://garm-server.garm-server.svc.cluster.local:9997"
echo "  - Logs:          kubectl --context ${KUBE_CONTEXT} -n garm-server logs -f deploy/garm-server"
echo "  - Port-forward:  kubectl --context ${KUBE_CONTEXT} -n garm-server port-forward svc/garm-server 9997:9997 5556:5556"
echo "  - Mock Entra UI: http://localhost:5556/.well-known/openid-configuration"
