#!/usr/bin/env python3
"""Check rendered Kustomize output (stdin) for policy violations.

- No Secret may carry `data` or `stringData` (constraint no-credentials-in-deploy).
- No ClusterRole or Role may use a wildcard verb, resource or API group.
- `pods/exec` may be granted only the `create` verb.
- Gateway routing (route-tenant-hostnames): no Gateway listener or route
  claims a reserved hostname (derp.*); a BackendTrafficPolicy that sets
  httpUpgrade lists websocket and tailscale-control-protocol and never sets
  requestBuffer; a ClientTrafficPolicy offers ALPN http/1.1 only and no HTTP/3;
  a DNS-01 ACME ClusterIssuer references credentials only by Secret name.
- Shared derper (shared-derp-verify-fanout): a container running derper with
  -verify-client-url must also set -verify-client-url-fail-open=false and
  must not set -verify-clients (local tailscaled verification).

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


RESERVED_HOST_LABELS = ("derp",)
REQUIRED_UPGRADES = {"websocket", "tailscale-control-protocol"}


def reserved(hostname):
    return (hostname or "").split(".", 1)[0] in RESERVED_HOST_LABELS


def routing_violations(kind, name, doc):
    spec = doc.get("spec") or {}
    problems = []

    if kind == "Gateway":
        for listener in spec.get("listeners") or []:
            if reserved(listener.get("hostname")):
                problems.append(f"Gateway/{name}: listener claims reserved hostname {listener.get('hostname')}")
            if listener.get("protocol") == "HTTP":
                problems.append(f"Gateway/{name}: plain HTTP listener {listener.get('name')} (tenant Gateway is HTTPS only)")

    if kind in ("HTTPRoute", "GRPCRoute"):
        for host in spec.get("hostnames") or []:
            if reserved(host):
                problems.append(f"{kind}/{name}: claims reserved hostname {host}")

    if kind == "BackendTrafficPolicy":
        if "requestBuffer" in spec:
            problems.append(f"BackendTrafficPolicy/{name}: requestBuffer disables protocol upgrades")
        if "httpUpgrade" in spec:
            types = {u.get("type") for u in spec.get("httpUpgrade") or []}
            missing = REQUIRED_UPGRADES - types
            if missing:
                problems.append(f"BackendTrafficPolicy/{name}: httpUpgrade lacks {sorted(missing)}")

    if kind == "ClientTrafficPolicy":
        alpn = ((spec.get("tls") or {}).get("alpnProtocols"))
        if alpn is not None and alpn != ["http/1.1"]:
            problems.append(f"ClientTrafficPolicy/{name}: ALPN {alpn}, only [http/1.1] is allowed")
        if "http3" in spec:
            problems.append(f"ClientTrafficPolicy/{name}: HTTP/3 must stay disabled")

    if kind == "ClusterIssuer":
        for solver in ((spec.get("acme") or {}).get("solvers")) or []:
            dns01 = solver.get("dns01")
            if dns01 is None:
                continue
            for provider in dns01.values():
                if not isinstance(provider, dict):
                    continue
                for key, value in provider.items():
                    if key.endswith("SecretRef") or isinstance(value, dict):
                        continue
                    if any(word in key.lower() for word in ("token", "secret", "password", "key")):
                        problems.append(f"ClusterIssuer/{name}: dns01 field {key} carries an inline credential")

    return problems


DERPER_FAIL_CLOSED = "-verify-client-url-fail-open=false"


def derper_violations(kind, name, doc):
    if kind not in ("Deployment", "StatefulSet", "DaemonSet"):
        return []
    problems = []
    pod = ((doc.get("spec") or {}).get("template") or {}).get("spec") or {}
    for container in pod.get("containers") or []:
        args = [str(a) for a in (container.get("args") or [])]
        if not any(a.startswith("-verify-client-url=") for a in args):
            continue
        if DERPER_FAIL_CLOSED not in args:
            problems.append(f"{kind}/{name}: derper must set {DERPER_FAIL_CLOSED}")
        if any(a == "-verify-clients" or a.startswith("-verify-clients=") for a in args):
            problems.append(f"{kind}/{name}: derper must not set -verify-clients (no local tailscaled)")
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

        problems.extend(routing_violations(kind, name, doc))
        problems.extend(derper_violations(kind, name, doc))

    if count == 0:
        problems.append("rendered no objects")

    if problems:
        for p in problems:
            print(f"{entry}: {p}", file=sys.stderr)
        sys.exit(1)

    print(f"{entry}: {count} objects, policy ok")


if __name__ == "__main__":
    main()
