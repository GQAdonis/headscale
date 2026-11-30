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
  must not set -verify-clients (local tailscaled verification), and must set
  no -accept-connection-limit/-accept-connection-burst: the pinned derper
  exits when its accept limit trips (boundary run SEC-6); bounds live in the
  operator /verify (review 6.4, H2).
- Security review 6.4:
  * B1: ClusterRole controlplane-operator grants nothing on secrets,
    configmaps, services, persistentvolumeclaims, pods or pods/exec, and only
    get/list/watch on deployments, networkpolicies and httproutes;
  * ValidatingAdmissionPolicy(Binding) objects are cluster-scoped: the
    namespace transformer must not have set metadata.namespace;
  * M7: when the operator Deployment is rendered, its namespace has a
    default-deny NetworkPolicy (empty podSelector, Ingress and Egress), the
    operator egress allow-lists, and an immutable controlplane-operator-config
    ConfigMap; H2: a PodDisruptionBudget and at least two replicas.
- Re-review 6.6: when the operator Deployment is rendered, the policies
  tenant-namespace-identity (incl. the PSA pin, NB1),
  controlplane-operator-rolebinding-scope and tenant-service-type (NM2) are
  rendered, each with a Deny binding (and, as above, unnamespaced).
- SEC-9 (release-tenant-resources): tenant-namespace-identity keeps
  failurePolicy Fail and matches namespace DELETE, and its binding does not
  narrow the operations it covers (no matchResources), so the operator's
  namespace deletes are confined by the policy.
- Threat model L2: the operator ClusterRole may only `get` the
  ValidatingAdmissionPolicy and binding named tenant-namespace-identity
  (it checks them before every namespace delete) and holds nothing else
  in admissionregistration.k8s.io.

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
DERPER_ACCEPT_LIMITS = ("-accept-connection-limit=", "-accept-connection-burst=")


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
        for flag in DERPER_ACCEPT_LIMITS:
            if any(a.startswith(flag) for a in args):
                problems.append(f"{kind}/{name}: derper must not set {flag}<n>: the pinned derper exits (log.Fatal) when the accept limit trips")
    return problems


OPERATOR = "controlplane-operator"
FORBIDDEN_CLUSTER_RESOURCES = {"secrets", "configmaps", "services", "persistentvolumeclaims", "pods", "pods/exec"}
READ_ONLY_CLUSTER_RESOURCES = {"deployments", "networkpolicies", "httproutes"}
READ_VERBS = {"get", "list", "watch"}
CLUSTER_SCOPED_ADMISSION = ("ValidatingAdmissionPolicy", "ValidatingAdmissionPolicyBinding")
# Policies every render carrying the operator must include, each with its
# binding: namespace identity and PSA pin (H1, NB1), RoleBinding scope (B1)
# and tenant Service shape (re-review 6.6, NM2).
REQUIRED_OPERATOR_POLICIES = (
    "tenant-namespace-identity",
    "controlplane-operator-rolebinding-scope",
    "tenant-service-type",
)


def operator_clusterrole_violations(kind, name, doc):
    if kind != "ClusterRole" or name != OPERATOR:
        return []
    problems = []
    for rule in doc.get("rules") or []:
        resources = set(rule.get("resources") or [])
        verbs = set(rule.get("verbs") or [])
        for r in sorted(resources & FORBIDDEN_CLUSTER_RESOURCES):
            problems.append(f"ClusterRole/{name}: grants {sorted(verbs)} on {r} cluster-wide (B1)")
        for r in sorted(resources & READ_ONLY_CLUSTER_RESOURCES):
            if verbs - READ_VERBS:
                problems.append(f"ClusterRole/{name}: grants {sorted(verbs - READ_VERBS)} on {r} cluster-wide (B1)")
        if "admissionregistration.k8s.io" in (rule.get("apiGroups") or []):
            if not resources <= NAMESPACE_GUARD_RESOURCES or verbs != {"get"} or \
                    (rule.get("resourceNames") or []) != [NAMESPACE_POLICY]:
                problems.append(
                    f"ClusterRole/{name}: admissionregistration.k8s.io may only grant get on "
                    f"{sorted(NAMESPACE_GUARD_RESOURCES)} named {NAMESPACE_POLICY} (L2), "
                    f"got {sorted(verbs)} on {sorted(resources)} names {rule.get('resourceNames')}")
    return problems


def namespaced_admission_violations(kind, name, doc):
    if kind in CLUSTER_SCOPED_ADMISSION and (doc.get("metadata") or {}).get("namespace"):
        return [f"{kind}/{name}: cluster-scoped but rendered with metadata.namespace"]
    return []


def operator_namespace_violations(docs):
    """M7/H2 checks, only when the operator Deployment is part of the render."""
    deployments = [d for d in docs if d.get("kind") == "Deployment" and d["metadata"].get("name") == OPERATOR]
    if not deployments:
        return []
    namespace = deployments[0]["metadata"].get("namespace", "")
    problems = []

    if (deployments[0].get("spec") or {}).get("replicas", 1) < 2:
        problems.append(f"Deployment/{OPERATOR}: needs at least 2 replicas (H2)")

    def in_ns(kind):
        return [d for d in docs if d.get("kind") == kind and d["metadata"].get("namespace", "") == namespace]

    policies = {d["metadata"]["name"]: d.get("spec") or {} for d in in_ns("NetworkPolicy")}
    deny = policies.get("default-deny")
    if deny is None or deny.get("podSelector") not in ({}, None) or sorted(deny.get("policyTypes") or []) != ["Egress", "Ingress"]:
        problems.append(f"{namespace}: missing default-deny NetworkPolicy (empty podSelector, Ingress and Egress) (M7)")
    for want in (f"{OPERATOR}-egress", f"{OPERATOR}-apiserver-egress"):
        if "Egress" not in (policies.get(want) or {}).get("policyTypes", []):
            problems.append(f"{namespace}: missing egress NetworkPolicy {want} (M7)")
    ingress = policies.get(f"{OPERATOR}-ingress") or {}
    for rule in ingress.get("ingress") or []:
        ports = {p.get("port") for p in rule.get("ports") or []}
        if 8080 in ports and not rule.get("from"):
            problems.append(f"NetworkPolicy/{OPERATOR}-ingress: metrics port 8080 open to every source (M7)")

    configmaps = [d for d in in_ns("ConfigMap") if d["metadata"]["name"].startswith(f"{OPERATOR}-config")]
    if not configmaps:
        problems.append(f"{namespace}: missing ConfigMap {OPERATOR}-config")
    for cm in configmaps:
        if cm.get("immutable") is not True:
            problems.append(f"ConfigMap/{cm['metadata']['name']}: must be immutable (M7)")

    if not any(d["metadata"]["name"] == OPERATOR for d in in_ns("PodDisruptionBudget")):
        problems.append(f"{namespace}: missing PodDisruptionBudget {OPERATOR} (H2)")

    for kind in CLUSTER_SCOPED_ADMISSION:
        rendered = {d["metadata"].get("name") for d in docs if d.get("kind") == kind}
        for want in REQUIRED_OPERATOR_POLICIES:
            if want not in rendered:
                problems.append(f"missing {kind}/{want}")
    for d in docs:
        if d.get("kind") == "ValidatingAdmissionPolicyBinding" and d["metadata"].get("name") in REQUIRED_OPERATOR_POLICIES:
            if "Deny" not in ((d.get("spec") or {}).get("validationActions") or []):
                problems.append(f"ValidatingAdmissionPolicyBinding/{d['metadata']['name']}: must use validationActions Deny")
    problems.extend(namespace_delete_violations(docs))
    return problems


NAMESPACE_POLICY = "tenant-namespace-identity"
NAMESPACE_GUARD_RESOURCES = {"validatingadmissionpolicies", "validatingadmissionpolicybindings"}


def namespace_delete_violations(docs):
    """SEC-9: the namespace identity policy fails closed and covers DELETE."""
    problems = []
    for d in docs:
        name = d["metadata"].get("name")
        spec = d.get("spec") or {}
        if d.get("kind") == "ValidatingAdmissionPolicy" and name == NAMESPACE_POLICY:
            if spec.get("failurePolicy") != "Fail":
                problems.append(f"ValidatingAdmissionPolicy/{name}: must keep failurePolicy Fail (SEC-9)")
            rules = (spec.get("matchConstraints") or {}).get("resourceRules") or []
            if not any("namespaces" in (r.get("resources") or []) and "DELETE" in (r.get("operations") or []) for r in rules):
                problems.append(f"ValidatingAdmissionPolicy/{name}: must match namespace DELETE (SEC-9)")
        if d.get("kind") == "ValidatingAdmissionPolicyBinding" and name == NAMESPACE_POLICY:
            if spec.get("matchResources"):
                problems.append(f"ValidatingAdmissionPolicyBinding/{name}: must not narrow matchResources (SEC-9: it must cover namespace DELETE)")
    return problems


def main():
    entry = sys.argv[1] if len(sys.argv) > 1 else "<stdin>"
    problems = []
    count = 0

    docs = [d for d in yaml.safe_load_all(sys.stdin) if d]

    for doc in docs:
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
        problems.extend(operator_clusterrole_violations(kind, name, doc))
        problems.extend(namespaced_admission_violations(kind, name, doc))

    problems.extend(operator_namespace_violations(docs))

    if count == 0:
        problems.append("rendered no objects")

    if problems:
        for p in problems:
            print(f"{entry}: {p}", file=sys.stderr)
        sys.exit(1)

    print(f"{entry}: {count} objects, policy ok")


if __name__ == "__main__":
    main()
