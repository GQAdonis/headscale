#!/usr/bin/env bash
# Task 4.1 spike: prove the Tailscale control-protocol upgrade (/ts2021)
# through Envoy Gateway with a stock headscale and a real tailscale client.
#
# Run by the boundary harness (change tenant-isolation-acceptance) on a
# cluster that already has cert-manager and Envoy Gateway installed at the
# versions in deploy/components/gateway/README.md. It never installs another
# ingress controller. Read README.md first.
#
# Usage: run.sh <evidence-dir>
#   KUBECTL   kubectl command (default: kubectl), e.g. "kubectl --context k3d-mtcp-e2e"
#   SPIKE_SOAK  optional soak duration in seconds after registration (default 0)
#   SPIKE_SECRETS_FILE  optional private file (mode 600) the minted pre-auth
#               key is appended to, so the caller (the e2e harness) can
#               register it for redaction; never printed or put on argv
#
# Exit codes: 0 PASS; 1 FAIL (upgrade not forwarded or client not online:
# the change is BLOCKED and escalated, see README.md); 2 precondition error.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
evidence=${1:?usage: run.sh <evidence-dir>}
kubectl=${KUBECTL:-kubectl}
soak=${SPIKE_SOAK:-0}

mkdir -p "${evidence}"
log() { printf '%s %s\n' "$(date -u +%FT%TZ)" "$*" | tee -a "${evidence}/run.log"; }
fail() { log "FAIL: $*"; echo FAIL >"${evidence}/verdict"; exit 1; }
precondition() { log "PRECONDITION: $*"; echo PRECONDITION >"${evidence}/verdict"; exit 2; }

k() { ${kubectl} "$@"; }

log "preconditions"
k get crd httproutes.gateway.networking.k8s.io >/dev/null 2>&1 || precondition "Gateway API CRDs missing (install Envoy Gateway)"
k get crd backendtrafficpolicies.gateway.envoyproxy.io >/dev/null 2>&1 || precondition "Envoy Gateway CRDs missing"
k get crd certificates.cert-manager.io >/dev/null 2>&1 || precondition "cert-manager CRDs missing"
k -n envoy-gateway-system get deploy envoy-gateway -o jsonpath='{.spec.template.spec.containers[0].image}' \
	>"${evidence}/envoy-gateway-image.txt" || precondition "envoy-gateway controller not found"

log "apply spike manifests"
k apply -k "${here}" >"${evidence}/apply.txt" 2>&1 || { cat "${evidence}/apply.txt" >&2; precondition "kubectl apply of the spike manifests failed (see apply.txt)"; }

log "wait for the dev CA, the wildcard certificate and the Gateway"
k -n cert-manager wait certificate/controlplane-dev-ca --for=condition=Ready --timeout=180s
k -n envoy-gateway-system wait certificate/tenant-wildcard --for=condition=Ready --timeout=180s
k -n envoy-gateway-system wait gateway/tenants --for=condition=Programmed --timeout=300s
k -n tenant-spike rollout status deploy/headscale --timeout=300s

log "policy and route status"
k -n envoy-gateway-system get backendtrafficpolicy tenants-upgrade -o yaml >"${evidence}/btp.yaml"
k -n envoy-gateway-system get clienttrafficpolicy tenants-https -o yaml >"${evidence}/ctp.yaml"
k -n tenant-spike get httproute headscale -o yaml >"${evidence}/httproute.yaml"
for p in backendtrafficpolicy/tenants-upgrade clienttrafficpolicy/tenants-https; do
	k -n envoy-gateway-system wait "${p}" --for=jsonpath='{.status.ancestors[0].conditions[?(@.type=="Accepted")].status}'=True --timeout=120s ||
		fail "${p} not Accepted (see ${evidence})"
done
k -n tenant-spike wait httproute/headscale --for=jsonpath='{.status.parents[0].conditions[?(@.type=="Accepted")].status}'=True --timeout=120s ||
	fail "HTTPRoute not Accepted"

log "envoy configuration: upgrade_configs on the tenant route"
proxy=$(k -n envoy-gateway-system get pod \
	-l gateway.envoyproxy.io/owning-gateway-name=tenants,gateway.envoyproxy.io/owning-gateway-namespace=envoy-gateway-system \
	-o jsonpath='{.items[0].metadata.name}')
k -n envoy-gateway-system get pod "${proxy}" -o jsonpath='{.spec.containers[*].image}' >"${evidence}/envoy-image.txt"
# The Envoy admin interface listens on localhost:19000 inside the proxy pod.
k -n envoy-gateway-system port-forward "pod/${proxy}" 19000:19000 >"${evidence}/port-forward.log" 2>&1 &
pf=$!
trap 'kill ${pf} 2>/dev/null || true; rm -f "${keyfile:-}"' EXIT
sleep 3
curl -fsS 'http://127.0.0.1:19000/config_dump?resource=dynamic_route_configs' >"${evidence}/route-config-dump.json" ||
	fail "could not read the Envoy config dump"
grep -q '"upgrade_type": "tailscale-control-protocol"' "${evidence}/route-config-dump.json" ||
	fail "Envoy route has no tailscale-control-protocol upgrade_config"
grep -q '"upgrade_type": "websocket"' "${evidence}/route-config-dump.json" ||
	fail "Envoy route lost the websocket upgrade_config"

log "trust material for the client (public CA certificate only)"
k -n cert-manager get secret controlplane-dev-ca -o jsonpath='{.data.ca\.crt}' | base64 -d >"${evidence}/dev-ca.crt"
k -n spike-client create configmap spike-ca --from-file=ca.crt="${evidence}/dev-ca.crt" --dry-run=client -o yaml | k apply -f -

envoy_ip=$(k -n envoy-gateway-system get svc envoy-tenants -o jsonpath='{.spec.clusterIP}')
[[ -n "${envoy_ip}" ]] || fail "Service envoy-gateway-system/envoy-tenants has no ClusterIP"
echo "${envoy_ip}" >"${evidence}/envoy-cluster-ip.txt"

log "pre-auth key from the stock headscale CLI"
hs() { k -n tenant-spike exec deploy/headscale -c headscale -- headscale "$@"; }
hs users create spike >/dev/null 2>&1 || true
user_id=$(hs users list -o json | jq -r '.[] | select(.name=="spike") | .id')
[[ -n "${user_id}" ]] || fail "could not create or find user spike"
authkey=$(hs preauthkeys create --user "${user_id}" --expiration 1h -o json | jq -r '.key')
[[ -n "${authkey}" && "${authkey}" != null ]] || fail "could not create a pre-auth key"
# The key goes into a Secret from a mode-600 temp file (never argv, review
# 6.4 N5) and is never written to the evidence.
keyfile=$(mktemp "${TMPDIR:-/tmp}/spike-authkey.XXXXXX")
chmod 600 "${keyfile}" # removed below and by the EXIT trap set above
printf '%s' "${authkey}" >"${keyfile}"
if [[ -n ${SPIKE_SECRETS_FILE:-} ]]; then
	printf '%s\n' "${authkey}" >>"${SPIKE_SECRETS_FILE}"
fi
unset authkey
k -n spike-client create secret generic spike-authkey --from-file=authkey="${keyfile}" --dry-run=client -o yaml | k apply -f - >/dev/null
rm -f "${keyfile}"

log "start the tailscale client"
k -n spike-client delete pod tailscale --ignore-not-found --wait=true
sed "s/ENVOY_CLUSTER_IP/${envoy_ip}/" "${here}/client.yaml" | k apply -f -
k -n spike-client wait pod/tailscale --for=condition=Ready --timeout=180s || true

log "wait for the node to be online in headscale"
online=false
for _ in $(seq 1 60); do
	if hs nodes list -o json | jq -e '.[] | select(.name=="spike-client" or .given_name=="spike-client") | select(.online==true)' >/dev/null 2>&1; then
		online=true
		break
	fi
	sleep 5
done
hs nodes list -o json >"${evidence}/nodes.json" || true
k -n spike-client logs tailscale >"${evidence}/tailscale.log" 2>&1 || true
k -n tenant-spike logs deploy/headscale >"${evidence}/headscale.log" 2>&1 || true
k -n envoy-gateway-system logs "${proxy}" -c envoy >"${evidence}/envoy.log" 2>&1 || true
[[ "${online}" == true ]] || fail "client did not come online through the Gateway (see tailscale.log, envoy.log)"

# Which underlay won: the client tries :80 first; the Gateway has no :80
# listener, so the Noise connection must be the :443 one through Envoy.
grep -E 'noise dial|controlhttp' "${evidence}/tailscale.log" >"${evidence}/noise-dial.txt" || true
grep -E '/ts2021' "${evidence}/envoy.log" >"${evidence}/envoy-ts2021.txt" || true
grep -q ' 101 ' "${evidence}/envoy-ts2021.txt" ||
	log "WARN: no 101 access-log line for /ts2021 (access logging may be off); online=true is the verdict"

log "host isolation probes"
k -n spike-client run curl --rm -i --restart=Never --image=docker.io/curlimages/curl:8.11.1 -- \
	sh -c "curl -s -o /dev/null -w '%{http_code}' --resolve spike.know-me.tools:443:${envoy_ip} -k https://spike.know-me.tools/health; echo; \
	curl -s -o /dev/null -w '%{http_code}' --resolve nosuch.know-me.tools:443:${envoy_ip} -k https://nosuch.know-me.tools/health; echo; \
	curl -s -o /dev/null -w '%{http_code}' --connect-timeout 3 http://${envoy_ip}:80/ts2021 || echo refused" \
	>"${evidence}/host-probes.txt" 2>&1 || true

if ((soak > 0)); then
	log "soak ${soak}s: the upgraded connection must survive"
	sleep "${soak}"
	hs nodes list -o json >"${evidence}/nodes-after-soak.json"
	jq -e '.[] | select(.name=="spike-client" or .given_name=="spike-client") | select(.online==true)' \
		"${evidence}/nodes-after-soak.json" >/dev/null || fail "client went offline during the soak"
fi

log "PASS: tailscale client registered and online through Envoy Gateway"
echo PASS >"${evidence}/verdict"
