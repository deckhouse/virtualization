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

"""Check the alerting rules of the module.

Renders the chart, extracts the alerting rules from the rendered PrometheusRule
resources and runs promtool against them: a syntax check plus the unit tests
from ./tests, which assert that every alert fires when it should and stays
silent when it should not.

promtool is taken from the official Prometheus image when it is not installed,
so nothing has to be installed on the host except helm and docker.
"""

import os
import re
import shutil
import subprocess
import sys
import tempfile

import yaml

HERE = os.path.dirname(os.path.abspath(__file__))
CHART = os.path.normpath(os.path.join(HERE, "..", ".."))
RULES_DIR = os.path.join(CHART, "monitoring", "prometheus-rules")
VALUES = os.path.join(HERE, "..", "kubeconform", "fixtures", "module-values.yaml")
TESTS = os.path.join(HERE, "tests")
PROMETHEUS_IMAGE = os.environ.get("PROMETHEUS_IMAGE", "prom/prometheus:v3.1.0")

# In HA mode virtualization-controller runs three replicas, and each of them
# exports the same d8_virtualization_* series, told apart only by the pod label.
REPLICAS = 3
SERIES_RE = re.compile(r"^(d8_virtualization_\w+)(?:\{(.*)\})?$")
LABEL_RE = re.compile(r'(\w+)\s*=\s*"((?:[^"\\]|\\.)*)"')


def replicate_series(series):
    """Return the series as every replica of virtualization-controller exports it.

    A pod label set by the test names one replica, so it is replaced.
    Series of other exporters are returned unchanged.
    """
    m = SERIES_RE.match(series.strip())
    if not m:
        return [series]
    labels = [f'{k}="{v}"' for k, v in LABEL_RE.findall(m.group(2) or "") if k != "pod"]
    return [
        "%s{%s}" % (m.group(1), ", ".join(labels + [f'pod="virtualization-controller-{i}"']))
        for i in range(REPLICAS)
    ]


def replicate_tests(doc):
    """Return the promtool test file with every series coming from all replicas.

    The expectations stay the same: a rule that counts series instead of objects
    reports a multiplied number, and a rule that does not aggregate raises one
    alert per replica.
    """
    for test in doc.get("tests", []):
        test["name"] = test.get("name", "") + " (three controller replicas)"
        test["input_series"] = [
            dict(item, series=series)
            for item in test.get("input_series", [])
            for series in replicate_series(item["series"])
        ]
    return doc


def extract_rules(rendered):
    groups = []
    for doc in yaml.safe_load_all(rendered):
        if doc and doc.get("kind") == "PrometheusRule":
            groups.extend(doc["spec"]["groups"])
    if not groups:
        raise SystemExit("Error: the chart rendered no PrometheusRule resources")
    return {"groups": groups}


def dump(path, doc):
    with open(path, "w", encoding="utf-8") as f:
        yaml.safe_dump(doc, f, allow_unicode=True, sort_keys=False, width=10000)


def promtool(workdir, *args):
    """Run promtool in workdir with paths relative to it."""
    if shutil.which("promtool"):
        cmd = ["promtool", *args]
    elif shutil.which("docker"):
        # The image runs as nobody, and the temporary directory is readable by its owner only.
        cmd = ["docker", "run", "--rm", "--user", f"{os.getuid()}:{os.getgid()}",
               "-v", f"{workdir}:/workdir", "-w", "/workdir",
               "--entrypoint", "/bin/promtool", PROMETHEUS_IMAGE, *args]
    else:
        raise SystemExit("Error: neither promtool nor docker is available")
    subprocess.run(cmd, cwd=workdir, check=True)


def main():
    if not shutil.which("helm"):
        raise SystemExit("Error: Helm v3 is not installed or not in PATH")

    # The rules ship in every edition, while the components they watch do not: the CE
    # bundle drops the directories of the optional ones (see werf.yaml). helm_lib runs
    # only *.tpl files of this directory through `tpl`, so a plain YAML rule cannot
    # reach for a helper that CE does not carry, and the chart cannot fail to render
    # there. Keep the rules free of templating and that stays true by construction.
    templated = sorted(f for f in os.listdir(RULES_DIR) if f.endswith(".tpl"))
    if templated:
        raise SystemExit(
            "Error: the alerting rules must stay plain YAML, these files are templated:\n  "
            + "\n  ".join(templated)
            + "\nA helper called from here may live in a directory the CE bundle drops, "
            "and then the whole chart fails to render for CE."
        )

    with tempfile.TemporaryDirectory() as work:
        print("==> Rendering the chart", flush=True)
        rendered = subprocess.run(
            ["helm", "template", "virtualization", CHART, "-f", VALUES, "--devel"],
            check=True, capture_output=True, text=True,
        ).stdout

        print("==> Extracting alerting rules", flush=True)
        rules = extract_rules(rendered)
        dump(os.path.join(work, "rendered-rules.yaml"), rules)
        print(f"    groups: {len(rules['groups'])}, "
              f"rules: {sum(len(g['rules']) for g in rules['groups'])}", flush=True)

        # The test files refer to ../rendered-rules.yaml, so both test directories
        # sit next to it.
        names = sorted(f for f in os.listdir(TESTS) if f.endswith(".yaml"))
        os.mkdir(os.path.join(work, "tests"))
        os.mkdir(os.path.join(work, "tests-replicas"))
        for name in names:
            shutil.copy(os.path.join(TESTS, name), os.path.join(work, "tests", name))
            with open(os.path.join(TESTS, name), encoding="utf-8") as f:
                doc = yaml.safe_load(f)
            dump(os.path.join(work, "tests-replicas", name), replicate_tests(doc))

        print("==> promtool check rules", flush=True)
        promtool(work, "check", "rules", "rendered-rules.yaml")

        print("==> promtool test rules", flush=True)
        promtool(work, "test", "rules", *[f"tests/{n}" for n in names])

        print("==> promtool test rules, metrics exported by three replicas", flush=True)
        promtool(work, "test", "rules", *[f"tests-replicas/{n}" for n in names])


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as e:
        if e.stderr:
            sys.stderr.write(e.stderr)
        sys.exit(e.returncode or 1)
