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

import unittest

from test_rules import replicate_series, replicate_tests

PODS = [f'pod="virtualization-controller-{i}"' for i in range(3)]


class ReplicateSeriesTest(unittest.TestCase):
    def test_series_without_labels(self):
        self.assertEqual(
            replicate_series("d8_virtualization_deprecated_vmip_count"),
            [f"d8_virtualization_deprecated_vmip_count{{{p}}}" for p in PODS],
        )

    def test_series_with_labels(self):
        self.assertEqual(
            replicate_series('d8_virtualization_virtualmachine_firmware_up_to_date{namespace="default", name="vm"}'),
            [f'd8_virtualization_virtualmachine_firmware_up_to_date{{namespace="default", name="vm", {p}}}' for p in PODS],
        )

    def test_pod_label_is_replaced_wherever_it_stands(self):
        want = [f'd8_virtualization_virtualmachineclass_status_phase{{name="c", phase="Ready", {p}}}' for p in PODS]
        for labels in (
            'pod="virtualization-controller-abc", name="c", phase="Ready"',
            'name="c", pod="virtualization-controller-abc", phase="Ready"',
            'name="c", phase="Ready", pod="virtualization-controller-abc"',
        ):
            with self.subTest(labels=labels):
                self.assertEqual(replicate_series(f"d8_virtualization_virtualmachineclass_status_phase{{{labels}}}"), want)

    def test_label_value_with_comma_and_quote(self):
        self.assertEqual(
            replicate_series(r'd8_virtualization_virtualmachine_info{name="a,b", note="x\"y"}'),
            [rf'd8_virtualization_virtualmachine_info{{name="a,b", note="x\"y", {p}}}' for p in PODS],
        )

    def test_series_of_other_exporters_stay_unchanged(self):
        series = 'kube_deployment_status_replicas_available{namespace="d8-virtualization", deployment="dvcr"}'
        self.assertEqual(replicate_series(series), [series])


class ReplicateTestsTest(unittest.TestCase):
    def test_expectations_stay_and_series_multiply(self):
        doc = {
            "tests": [{
                "name": "fires",
                "input_series": [
                    {"series": 'd8_virtualization_virtualmachine_firmware_up_to_date{name="vm"}', "values": "0+0x70"},
                    {"series": 'up{job="x"}', "values": "1+0x70"},
                ],
                "alert_rule_test": [{"eval_time": "65m", "alertname": "A", "exp_alerts": []}],
            }],
        }
        test = replicate_tests(doc)["tests"][0]
        self.assertEqual(test["name"], "fires (three controller replicas)")
        self.assertEqual([s["series"] for s in test["input_series"]][-1], 'up{job="x"}')
        self.assertEqual(len(test["input_series"]), 4)
        self.assertTrue(all(s["values"] == "0+0x70" for s in test["input_series"][:3]))
        self.assertEqual(test["alert_rule_test"], [{"eval_time": "65m", "alertname": "A", "exp_alerts": []}])


if __name__ == "__main__":
    unittest.main()
