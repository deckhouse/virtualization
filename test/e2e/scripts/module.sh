#!/usr/bin/env bash

# Copyright 2026 Flant JSC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#      http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Puts a build of the virtualization module on the cluster through its
# ModulePullOverride and waits until the cluster is stable.
#
#   module.sh switch <tag>     put <tag> on
#   module.sh prepare <tag>    freeze every ModulePullOverride, put <tag> on
#   module.sh restore [tag]    unfreeze every ModulePullOverride, put [tag] on
#
# A ModulePullOverride follows its tag: a new build under the same tag replaces the
# module and restarts Deckhouse. This must not happen during an e2e run, so prepare
# sets a long scanInterval and restore removes it. Each of them changes the spec, and
# Deckhouse gets the current build of the tag on each change of the spec.

set -Eeuo pipefail

SCRIPTS_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../../../.github/scripts/bash/e2e" && pwd)"
# shellcheck source=.github/scripts/bash/e2e/wait-virtualization-ready.sh
source "${SCRIPTS_DIR}/wait-virtualization-ready.sh"

export DEV_MODULE_SOURCE="${DEV_MODULE_SOURCE:-dev-registry.deckhouse.io/sys/deckhouse-oss/modules}"
MODULE="virtualization"
REPO="${DEV_MODULE_SOURCE}/${MODULE}"
# Longer than a run. A freeze that nobody removed ends by itself.
FREEZE="24h"

feature_gates() {
  bash "${SCRIPTS_DIR}/patch-virtualization-feature-gates.sh" "$@"
}

# Sets scanInterval (a JSON value, null removes it) on every ModulePullOverride but
# the module itself: switch sets the module in the same patch as its tag.
set_scan_interval() {
  local value="$1" name
  for name in $(kubectl get modulepulloverrides -o jsonpath='{.items[*].metadata.name}'); do
    [ "${name}" = "${MODULE}" ] && continue
    kubectl patch modulepulloverride "${name}" --type merge -p "{\"spec\":{\"scanInterval\":${value}}}"
  done
}

# Images of the module workloads that are not in the build of the tag.
stale_images() {
  kubectl -n d8-virtualization get deploy,ds -o json |
    jq -r --arg repo "${REPO}@" '.items[].spec.template.spec
      | (.containers[], .initContainers[]?) | .image
      | select(startswith($repo)) | sub(".*@"; "")' |
    sort -u | grep -vxF -f "$1" || true
}

# switch <tag> [scanInterval as JSON]
switch() {
  local tag="$1" interval="${2:-}" current digest digests deadline

  # A gate that the new build removed makes Deckhouse refuse the build. Drop such
  # gates while the current module can still admit the change. A current tag that is
  # gone from the registry has no gates to compare.
  current="$(kubectl get modulepulloverride "${MODULE}" -o jsonpath='{.spec.imageTag}')"
  if [ "${current}" != "${tag}" ] && crane digest "${REPO}:${current}" >/dev/null 2>&1; then
    feature_gates "${current}" "${tag}"
  else
    feature_gates "${tag}"
  fi

  digest="$(crane digest "${REPO}:${tag}")"
  digests="$(mktemp)"
  crane export "${REPO}:${tag}" - | tar -Oxf - images_digests.json | jq -r '.[]' >"${digests}"

  kubectl patch modulepulloverride "${MODULE}" --type merge \
    -p "{\"spec\":{\"imageTag\":\"${tag}\"${interval:+,\"scanInterval\":${interval}}}}"
  kubectl wait "modulepulloverride/${MODULE}" --for=jsonpath='{.status.imageDigest}'="${digest}" --timeout=10m

  # The ModulePullOverride reports the digest before Deckhouse restarts, and only the
  # restarted Deckhouse renders the workloads of the new build.
  deadline=$((SECONDS + 600))
  until [ -z "$(stale_images "${digests}")" ]; do
    if ((SECONDS >= deadline)); then
      echo "[ERROR] Workloads in d8-virtualization still run images outside ${tag}:" >&2
      stale_images "${digests}" >&2
      exit 1
    fi
    sleep 10
  done
  rm -f "${digests}"

  feature_gates "${tag}"

  # A Deckhouse that cannot start leaves the old module running and Ready.
  kubectl -n d8-system rollout status deployment/deckhouse --timeout=10m
  d8_queue
  virtualization_ready
  kubectl -n d8-virtualization wait --for=condition=Available deployment --all --timeout=900s
  virt_handler_ready
}

prepare() {
  local tag="$1"
  if ! crane digest "${REPO}:${tag}" >/dev/null; then
    echo "[ERROR] Cannot read ${REPO}:${tag}. Check the tag and log in: crane auth login" >&2
    exit 1
  fi
  # A killed run can leave the freeze. Remove it first, so that the freeze always
  # changes the spec.
  set_scan_interval null
  set_scan_interval "\"${FREEZE}\""
  switch "${tag}" "\"${FREEZE}\""
}

restore() {
  local tag="${1:-}"
  [ -n "${tag}" ] || tag="$(kubectl get modulepulloverride "${MODULE}" -o jsonpath='{.spec.imageTag}')"
  # null removes the field, and the default of the CRD applies again.
  set_scan_interval null
  switch "${tag}" null
}

usage() {
  echo "Usage: $(basename -- "$0") switch <tag> | prepare <tag> | restore [tag]" >&2
  exit 1
}

case "${1:-}" in
  switch | prepare) [ -n "${2:-}" ] || usage; "$1" "$2" ;;
  restore) restore "${2:-}" ;;
  *) usage ;;
esac
