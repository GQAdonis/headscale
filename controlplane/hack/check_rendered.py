#!/usr/bin/env python3
"""Check rendered Kustomize output (stdin) for policy violations.

- No Secret may carry `data` or `stringData` (constraint no-credentials-in-deploy).
- No ClusterRole or Role may use a wildcard verb, resource or API group.
- `pods/exec` may be granted only the `create` verb.

Usage: kustomize build deploy/base | check_rendered.py deploy/base
"""

import sys

import yaml


def rule_violations(kind, name, rule):
    problems = []
    for field in ("verbs", "resources", "apiGroups"):
        if "*" in (rule.get(field) or []):
            problems.append(f"{kind}/{name}: wildcard in {field}")
    if "pods/exec" in (rule.get("resources") or []):
        verbs = sorted(rule.get("verbs") or [])
        if verbs != ["create"]:
            problems.append(f"{kind}/{name}: pods/exec grants {verbs}, only [create] is allowed")
    return problems


def main():
    entry = sys.argv[1] if len(sys.argv) > 1 else "<stdin>"
    problems = []
    count = 0

    for doc in yaml.safe_load_all(sys.stdin):
        if not doc:
            continue
        count += 1
        kind = doc.get("kind", "")
        name = doc.get("metadata", {}).get("name", "")

        if kind == "Secret" and (doc.get("data") or doc.get("stringData")):
            problems.append(f"Secret/{name}: carries data or stringData")

        if kind in ("ClusterRole", "Role"):
            for rule in doc.get("rules") or []:
                problems.extend(rule_violations(kind, name, rule))

    if count == 0:
        problems.append("rendered no objects")

    if problems:
        for p in problems:
            print(f"{entry}: {p}", file=sys.stderr)
        sys.exit(1)

    print(f"{entry}: {count} objects, policy ok")


if __name__ == "__main__":
    main()
