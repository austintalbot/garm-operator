#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
#
# Minimal stateful dummy external provider for GARM local testing.
# Implements the GARM external provider contract without launching real VMs/pods.
# State is stored as JSON files under DUMMY_STATE_DIR (default: /tmp/garm-provider-dummy).

set -euo pipefail

STATE_DIR="${DUMMY_STATE_DIR:-/tmp/garm-provider-dummy}"
mkdir -p "${STATE_DIR}"

case "${GARM_COMMAND:-}" in
  CreateInstance)
    INPUT="$(cat)"
    NAME="$(echo "${INPUT}" | jq -r '.name')"
    OS_TYPE="$(echo "${INPUT}" | jq -r '.os_type // "linux"')"
    OS_ARCH="$(echo "${INPUT}" | jq -r '.os_arch // "amd64"')"
    POOL_ID="${GARM_POOL_ID:-$(echo "${INPUT}" | jq -r '.pool_id // ""')}"
    PROVIDER_ID="dummy-${NAME}"

    INSTANCE_JSON="$(jq -n \
      --arg provider_id "${PROVIDER_ID}" \
      --arg name "${NAME}" \
      --arg os_type "${OS_TYPE}" \
      --arg os_arch "${OS_ARCH}" \
      --arg pool_id "${POOL_ID}" \
      '{
        provider_id: $provider_id,
        name: $name,
        os_type: $os_type,
        os_name: "ubuntu",
        os_version: "22.04",
        os_arch: $os_arch,
        status: "running",
        pool_id: $pool_id,
        provider_fault: ""
      }')"

    echo "${INSTANCE_JSON}" > "${STATE_DIR}/${PROVIDER_ID}.json"
    echo "${INSTANCE_JSON}"
    ;;

  GetInstance)
    ID="${GARM_INSTANCE_ID:?GARM_INSTANCE_ID is required}"
    if [[ -f "${STATE_DIR}/${ID}.json" ]]; then
      cat "${STATE_DIR}/${ID}.json"
    elif [[ -f "${STATE_DIR}/dummy-${ID}.json" ]]; then
      cat "${STATE_DIR}/dummy-${ID}.json"
    else
      echo "instance ${ID} not found" >&2
      exit 1
    fi
    ;;

  ListInstances)
    POOL_ID="${GARM_POOL_ID:-}"
    shopt -s nullglob
    FILES=("${STATE_DIR}"/*.json)
    if [[ ${#FILES[@]} -eq 0 ]]; then
      echo "[]"
    elif [[ -n "${POOL_ID}" ]]; then
      jq -s --arg pool_id "${POOL_ID}" '[.[] | select(.pool_id == $pool_id)]' "${FILES[@]}"
    else
      jq -s '.' "${FILES[@]}"
    fi
    ;;

  DeleteInstance)
    ID="${GARM_INSTANCE_ID:-}"
    rm -f "${STATE_DIR}/${ID}.json" "${STATE_DIR}/dummy-${ID}.json"
    ;;

  RemoveAllInstances)
    rm -f "${STATE_DIR}"/*.json
    ;;

  Start|Stop)
    exit 0
    ;;

  *)
    echo "unknown command: ${GARM_COMMAND:-}" >&2
    exit 1
    ;;
esac
