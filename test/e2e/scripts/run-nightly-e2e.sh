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

set -Eeuo pipefail

# test/e2e is a separate Go module: "task run" and the report files both
# resolve relative to it, so run from there.
echo "[INFO] Changing directory to ./test/e2e/"
cd ./test/e2e/

FOCUS="${FOCUS:-}"
LABELS="${LABELS:-}"
CSI="${CSI:-unknown}"

date_tag="$(date +"%Y-%m-%d")"
# The nightly jobs (one per guest OS) set E2E_OS and may land on the same CSI on
# the same day, so the OS goes into the filename to keep the reports distinct
# once they are merged for the Loop report. MR buttons leave E2E_OS empty and
# keep the original name.
report_prefix="e2e_report${E2E_OS:+_${E2E_OS}}"
output_prefix="e2e_output${E2E_OS:+_${E2E_OS}}"
e2e_report_file="${report_prefix}_${CSI}_${date_tag}.json"
e2e_output_file="${output_prefix}_${CSI}_${date_tag}.log"

echo "[INFO] Kubernetes server version: ${SERVER_K8S_VERSION:-unknown}"
echo "[INFO] USB E2E supported: ${USB_SUPPORTED:-unknown}"
if [ -n "${LABELS}" ]; then
  echo "[INFO] Applying Ginkgo label filter: ${LABELS}"
fi

# Delegate the actual run to "task run" so CI uses the same ginkgo invocation
# (parallelism, timeouts, precheck preparation) as local runs; CI only adds
# the JSON report and captures the output for the report artifacts.
set +e
JSON_REPORT="${e2e_report_file}" task run 2>&1 | tee "${e2e_output_file}"
ginkgo_exit_code="${PIPESTATUS[0]}"
set -e

echo "[INFO] Exit code: ${ginkgo_exit_code}"
exit "${ginkgo_exit_code}"
