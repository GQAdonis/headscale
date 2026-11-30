#!/usr/bin/env bash
# DB-1 (W-12): the tenant ServiceMonitor keeps tenant targets.
#
# The final relabel rule of every headscale-tenants endpoint must drop only
# targets whose tenant label is empty. The Prometheus Operator omits an
# empty `regex` from the relabel config it generates, and Prometheus then
# defaults it to (.*), so a rule written with `regex: ""` (or none) drops
# every target. This check asserts, on the rendered manifests, that the
# final rule:
#   - reads __meta_kubernetes_service_label_tenant and has action drop;
#   - states a non-empty regex;
#   - matches the empty value and no non-empty tenant value, evaluated
#     fully anchored as Prometheus does (^(?:regex)$).
#
# It runs the check twice:
#   1. on `kustomize build deploy/overlays/dev-monitoring`: must PASS;
#   2. on controlplane/hack/fixtures/servicemonitor-prefix.yaml, the pre-fix
#      ServiceMonitor: must FAIL (negative control: proves the check can
#      detect the defect).
# The script exits non-zero if either expectation is not met.
#
# Requires kustomize and python3 (with PyYAML) on PATH. Run from anywhere.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "${here}/../.." && pwd)
overlay="${repo}/deploy/overlays/dev-monitoring"
fixture="${here}/fixtures/servicemonitor-prefix.yaml"

# check_relabel reads manifests on stdin and exits 0 only when every
# headscale-tenants ServiceMonitor endpoint ends with a correct drop rule.
read -r -d '' check_relabel <<'PY' || true
import re
import sys

import yaml

SOURCE = "__meta_kubernetes_service_label_tenant"
NON_EMPTY_SAMPLES = ["alpha", "team-a", "a", " ", "tenant-x", "0"]


def fail(msg):
    print(f"FAIL: {msg}", file=sys.stderr)
    sys.exit(1)


monitors = [
    doc
    for doc in yaml.safe_load_all(sys.stdin)
    if isinstance(doc, dict)
    and doc.get("kind") == "ServiceMonitor"
    and (doc.get("metadata") or {}).get("name") == "headscale-tenants"
]
if not monitors:
    fail("no ServiceMonitor headscale-tenants rendered")

for sm in monitors:
    endpoints = (sm.get("spec") or {}).get("endpoints") or []
    if not endpoints:
        fail("ServiceMonitor headscale-tenants has no endpoints")
    for i, ep in enumerate(endpoints):
        rules = ep.get("relabelings") or []
        if not rules:
            fail(f"endpoint {i} has no relabelings")
        last = rules[-1]
        if last.get("sourceLabels") != [SOURCE]:
            fail(f"endpoint {i}: final rule sourceLabels {last.get('sourceLabels')!r}, want [{SOURCE}]")
        if str(last.get("action", "")).lower() != "drop":
            fail(f"endpoint {i}: final rule action {last.get('action')!r}, want drop")
        regex = last.get("regex")
        if not isinstance(regex, str) or regex == "":
            fail(f"endpoint {i}: final rule regex is {regex!r}; an omitted or empty regex "
                 "is dropped by the Prometheus Operator and defaults to (.*), dropping every target")
        try:
            anchored = re.compile(f"^(?:{regex})$")
        except re.error as err:
            fail(f"endpoint {i}: regex {regex!r} does not compile: {err}")
        if not anchored.match(""):
            fail(f"endpoint {i}: regex {regex!r} does not match an empty tenant label")
        for value in NON_EMPTY_SAMPLES:
            if anchored.match(value):
                fail(f"endpoint {i}: regex {regex!r} matches non-empty tenant {value!r}; it would drop tenant targets")

print("ok: final relabel rule drops only targets with an empty tenant label")
PY

status=0

echo "== kustomize build ${overlay#"${repo}/"} (must pass)"
rendered=$(kustomize build "${overlay}")
if python3 -c "${check_relabel}" <<<"${rendered}"; then
	echo "PASS: rendered overlay keeps tenant targets"
else
	echo "ERROR: rendered overlay fails the relabel check" >&2
	status=1
fi

echo "== ${fixture#"${repo}/"} (negative control, must fail)"
if python3 -c "${check_relabel}" <"${fixture}"; then
	echo "ERROR: the check accepted the pre-fix fixture; it cannot detect W-12" >&2
	status=1
else
	echo "PASS: the check rejects the pre-fix fixture"
fi

exit "${status}"
