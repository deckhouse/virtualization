#!/usr/bin/env bash

# Copyright 2026 Flant JSC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

d8_queue_list() {
  d8 s queue list | grep -Po '([0-9]+)(?= active)' || echo "[WARNING] Failed to retrieve list queue"
}

d8_queue() {
  local count=90
  local delay=10
  local queue_count

  for i in $(seq 1 "$count"); do
    queue_count="$(d8_queue_list)"
    if [ -n "$queue_count" ] && [ "$queue_count" = "0" ]; then
      echo "[SUCCESS] Queue is clear"
      return 0
    fi

    echo "[INFO] Wait until queues are empty ${i}/${count}"
    if (( i % 5 == 0 )); then
      echo "[INFO] Show queue list"
      d8 s queue list | head -n25 || echo "[WARNING] Failed to retrieve list queue"
      echo " "
    fi

    if (( i % 10 == 0 )); then
      echo "[INFO] deckhouse logs"
      echo "[DEBUG] deckhouse logs"
      d8 s logs | tail -n 100
      echo " "
    fi

    if [ "$i" -lt "$count" ]; then
      sleep "$delay"
    fi
  done

  echo "[ERROR] Deckhouse queue is not clear after ${count} attempts"
  return 1
}
