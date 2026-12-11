#!/usr/bin/env python3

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

import copy
from pathlib import Path
import subprocess
import sys

import yaml

ROOT = Path(__file__).resolve().parents[2]
API = "deckhouse.io/v1alpha2/Descheduler"
LEGACY = {"enabled": True, "thresholds": {"cpu": 50}, "targetThresholds": {"cpu": 80}}
CURRENT = {
    "enabled": True,
    "evictionLimits": {"node": 2},
    "metricsSource": "Prometheus",
    "thresholds": {"cpu": 5},
    "targetThresholds": {"cpu": 5},
    "useDeviationThresholds": True,
}
COMMON = {
    "evictLocalStoragePods": True,
    "podLabelSelector": {
        "matchExpressions": [
            {"key": "vm.kubevirt.internal.virtualization.deckhouse.io/name", "operator": "Exists"},
            {"key": "vm.virtualization.deckhouse.io/live-migratable", "operator": "In", "values": ["true"]},
        ],
    },
    "strategies": {
        "removePodsViolatingInterPodAntiAffinity": {"enabled": True},
        "removePodsViolatingNodeAffinity": {
            "enabled": True,
            "nodeAffinityType": ["requiredDuringSchedulingIgnoredDuringExecution"],
        },
    },
}


def render(values, edition, version, api_available):
    values = copy.deepcopy(values)
    if not api_available:
        values["global"]["discovery"]["apiVersions"].remove(API)
    out = subprocess.run(
        ["helm", "template", "virtualization", str(ROOT), "-f", "-",
         "--set-string", f"global.deckhouseEdition={edition}",
         "--set-string", f"global.deckhouseVersion={version}"],
        input=yaml.safe_dump(values), check=True, capture_output=True, text=True,
    ).stdout
    return [doc for doc in yaml.safe_load_all(out) if doc and doc.get("kind") == "Descheduler"]


def check(resources, policy, api_available):
    if not api_available:
        return [] if not resources else ["resource rendered without its API"]
    if len(resources) != 1:
        return [f"expected one Descheduler, got {len(resources)}"]
    expected = copy.deepcopy(COMMON)
    expected["strategies"]["lowNodeUtilization"] = policy
    errors = []
    if resources[0].get("spec") != expected:
        errors.append(f"unexpected policy: {resources[0].get('spec')}")
    if resources[0].get("metadata", {}).get("name") != "virtualization":
        errors.append("unexpected resource name")
    return errors


def main():
    values = yaml.safe_load((ROOT / "tools/kubeconform/fixtures/module-values.yaml").read_text())
    module = yaml.safe_load((ROOT / "module.yaml").read_text())
    # Selecting a newer policy must not raise the minimum supported Deckhouse version.
    failed = module["requirements"]["deckhouse"] != ">= 1.74.2"
    if failed:
        print("descheduler: minimum supported Deckhouse version changed. Review descheduler_check.py logic.")
    for edition in ("CE", "EE"):
        for version, policy in (
            ("v1.74.2", LEGACY), ("v1.77.99", LEGACY),
            ("v1.78.0-rc.1", CURRENT), ("v1.78.0", CURRENT),
            ("v1.79.0", CURRENT), ("dev", CURRENT),
        ):
            for api_available in (True, False):
                resources = render(values, edition, version, api_available)
                errors = check(resources, policy, api_available)
                print(f"descheduler {edition} {version} API={api_available}: {len(errors)} problems")
                for error in errors:
                    print(f"  {error}")
                failed = failed or bool(errors)
    return int(failed)


if __name__ == "__main__":
    sys.exit(main())
