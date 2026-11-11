# shellcheck shell=bash
# Task 6.1: preflight, cluster, images, prerequisites, the /ts2021 spike,
# the dev overlay pinned by digest, secrets, CoreDNS, tenants and clients.
# Sourced by run.sh. Each function is one bring-up step (see step() in
# common.sh); it returns non-zero and sets STEP_NOTE on failure.

# Pinned versions (deploy/components/gateway/README.md, spike README).
CERT_MANAGER_VERSION=v1.21.3
ENVOY_GATEWAY_VERSION=v1.9.3
# Kubernetes >= 1.30 (ValidatingAdmissionPolicy v1). Digest read from
# Docker Hub on 2026-11-11.
K3S_IMAGE_DEFAULT="docker.io/rancher/k3s:v1.35.10-k3s1@sha256:8262ca99a558dca0c0437443421986480b2359f9118f2371359f88a41514522f"
TAILSCALE_IMAGE_TAG="docker.io/tailscale/tailscale:v1.104.6"
CURL_IMAGE_TAG="docker.io/curlimages/curl:8.11.1"

REQUIRED_TOOLS="docker k3d kubectl helm kustomize go jq curl perl git shasum base64"

# ---------------------------------------------------------------------------
# Preflight: every tool present, docker daemon reachable. Missing tooling
# is BLOCKED, never FAIL (adopted contract stop conditions).

preflight() {
	local t missing="" v
	: >"${WORK}/tools.jsonl"
	for t in ${REQUIRED_TOOLS}; do
		if ! command -v "${t}" >/dev/null 2>&1; then
			missing="${missing} ${t}"
			jq -cn --arg t "${t}" '{tool: $t, present: false}' >>"${WORK}/tools.jsonl"
			continue
		fi
		case ${t} in
		docker) v=$(docker version --format '{{.Client.Version}} / server {{.Server.Version}}' 2>&1) ;;
		k3d) v=$(k3d version 2>&1 | tr '\n' ' ') ;;
		kubectl) v=$(kubectl version --client 2>&1 | tr '\n' ' ') ;;
		helm) v=$(helm version --short 2>&1) ;;
		kustomize) v=$(kustomize version 2>&1) ;;
		go) v=$(go version 2>&1) ;;
		jq) v=$(jq --version 2>&1) ;;
		curl) v=$(curl --version 2>&1 | head -n 1) ;;
		perl) v=$(perl -e 'print $^V' 2>&1) ;;
		git) v=$(git --version 2>&1) ;;
		*) v=present ;;
		esac
		jq -cn --arg t "${t}" --arg v "${v}" '{tool: $t, present: true, version: $v}' >>"${WORK}/tools.jsonl"
	done
	jq -cn --arg v "${BASH_VERSION}" '{tool: "bash", present: true, version: $v}' >>"${WORK}/tools.jsonl"
	jq -s . "${WORK}/tools.jsonl" >"${RUN_DIR}/tools.json"

	if [[ -n ${missing} ]]; then
		STEP_NOTE="missing tools:${missing}"
		return 1
	fi
	run_cmd -- docker info --format '{{.ServerVersion}} {{.OperatingSystem}} {{.Architecture}}'
	if ((RC != 0)); then
		STEP_NOTE="docker daemon unavailable"
		return 1
	fi
	return 0
}

# ---------------------------------------------------------------------------
# Cluster and registry: always fresh (fixture "Fresh k3d cluster mtcp-e2e").
# Re-running deletes what a previous run (or --keep) left, so two runs in a
# row bring up the same topology.

delete_cluster_and_registry() {
	if k3d cluster list -o json 2>/dev/null | jq -e --arg c "${CLUSTER}" '.[] | select(.name == $c)' >/dev/null; then
		run_cmd --timeout 300 -- k3d cluster delete "${CLUSTER}"
	fi
	if k3d registry list -o json 2>/dev/null | jq -e --arg r "k3d-${REGISTRY_NAME}" '.[] | select(.name == $r)' >/dev/null; then
		run_cmd --timeout 120 -- k3d registry delete "k3d-${REGISTRY_NAME}"
	fi
}

cluster_up() {
	delete_cluster_and_registry
	run_cmd --timeout 120 -- k3d registry create "${REGISTRY_NAME}" --port "${REGISTRY_PORT}"
	if ((RC != 0)); then STEP_NOTE="k3d registry create failed"; return 1; fi
	run_cmd --timeout 600 -- k3d cluster create "${CLUSTER}" \
		--image "${K3S_IMAGE}" \
		--servers 1 --agents 1 \
		--registry-use "k3d-${REGISTRY_NAME}:${REGISTRY_PORT}" \
		--k3s-arg "--disable=traefik@server:*" \
		--kubeconfig-update-default --kubeconfig-switch-context=false \
		--wait --timeout 300s
	if ((RC != 0)); then STEP_NOTE="k3d cluster create failed"; return 1; fi
	run_cmd -- kubectl --context "${KCTX}" version -o json
	if ((RC != 0)); then STEP_NOTE="cluster API unreachable"; return 1; fi
	cp "${OUT}" "${RUN_DIR}/kubernetes-version.json"
	return 0
}

# ---------------------------------------------------------------------------
# Images. Built from this tree, pushed to the k3d-managed registry and
# pinned by the registry's manifest digest (k3d image import does not give
# a resolvable digest; finding from change 4).

# registry_digest NAME TAG: the digest the registry serves for NAME:TAG.
registry_digest() {
	curl -sSfI \
		-H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json' \
		"http://localhost:${REGISTRY_PORT}/v2/$1/manifests/$2" |
		tr -d '\r' | awk -F': ' 'tolower($1) == "docker-content-digest" {print $2}'
}

# build_push NAME CONTEXT DOCKERFILE [BUILD-ARGS...]: sets IMG_REF to the
# in-cluster reference pinned by digest.
build_push() {
	local name=$1 ctx=$2 file=$3 digest
	shift 3
	local host_ref="localhost:${REGISTRY_PORT}/${name}:e2e"
	run_cmd --timeout 2400 -- docker build -f "${file}" "$@" -t "${host_ref}" "${ctx}"
	if ((RC != 0)); then STEP_NOTE="docker build ${name} failed"; return 1; fi
	run_cmd --timeout 600 -- docker push "${host_ref}"
	if ((RC != 0)); then STEP_NOTE="docker push ${name} failed"; return 1; fi
	digest=$(registry_digest "${name}" e2e)
	if [[ ! ${digest} =~ ^sha256:[a-f0-9]{64}$ ]]; then
		STEP_NOTE="no manifest digest for ${name} from the registry"
		return 1
	fi
	IMG_REF="k3d-${REGISTRY_NAME}:${REGISTRY_PORT}/${name}@${digest}"
	jq -cn --arg n "${name}" --arg r "${IMG_REF}" --arg d "${digest}" --arg f "${file}" \
		'{name: $n, ref: $r, digest: $d, dockerfile: $f, builtFrom: "this tree"}' >>"${RUN_DIR}/images-built.jsonl"
	return 0
}

build_images() {
	TAILSCALE_GO_VERSION=$(awk '$1 == "tailscale.com" {print $2; exit}' "${REPO}/go.mod")
	if [[ -z ${TAILSCALE_GO_VERSION} ]]; then STEP_NOTE="tailscale.com not found in go.mod"; return 1; fi

	build_push headscale-dev "${REPO}" "${E2E_DIR}/images/headscale.Dockerfile" || return 1
	HEADSCALE_REF=${IMG_REF}
	build_push headscale-controlplane "${REPO}" "${REPO}/controlplane/Dockerfile" || return 1
	OPERATOR_REF=${IMG_REF}
	build_push derper-dev "${REPO}/controlplane/hack/derper" "${REPO}/controlplane/hack/derper/Dockerfile" \
		--build-arg "TAILSCALE_VERSION=${TAILSCALE_GO_VERSION}" || return 1
	DERPER_REF=${IMG_REF}
	build_push derpprobe-dev "${E2E_DIR}/images" "${E2E_DIR}/images/derpprobe.Dockerfile" \
		--build-arg "TAILSCALE_VERSION=${TAILSCALE_GO_VERSION}" || return 1
	DERPPROBE_REF=${IMG_REF}
	return 0
}

# pin_upstream TAG: pull an upstream image and print it pinned by its
# registry digest (repo@sha256:...). Infra step: failure => BLOCKED.
pin_upstream() {
	local tag=$1 repo digest
	run_cmd --timeout 600 -- docker pull "${tag}"
	((RC == 0)) || return 1
	repo=${tag%:*}
	digest=$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "${tag}" 2>/dev/null |
		sed -n 's/^.*@\(sha256:[a-f0-9]\{64\}\)$/\1/p' | head -n 1)
	[[ -n ${digest} ]] || return 1
	printf '%s@%s\n' "${repo}" "${digest}"
}

pin_upstream_images() {
	TAILSCALE_IMAGE=$(pin_upstream "${TAILSCALE_IMAGE_TAG}") || { STEP_NOTE="cannot pull ${TAILSCALE_IMAGE_TAG}"; return 1; }
	CURL_IMAGE=$(pin_upstream "${CURL_IMAGE_TAG}") || { STEP_NOTE="cannot pull ${CURL_IMAGE_TAG}"; return 1; }
	return 0
}

# ---------------------------------------------------------------------------
# Cluster prerequisites at the pinned versions.

install_prereqs() {
	run_cmd --timeout 900 -- helm --kube-context "${KCTX}" upgrade --install cert-manager cert-manager \
		--repo https://charts.jetstack.io --version "${CERT_MANAGER_VERSION}" \
		-n cert-manager --create-namespace --set crds.enabled=true --wait --timeout 10m
	if ((RC != 0)); then STEP_NOTE="helm install cert-manager ${CERT_MANAGER_VERSION} failed"; return 1; fi
	run_cmd --timeout 900 -- helm --kube-context "${KCTX}" upgrade --install eg oci://docker.io/envoyproxy/gateway-helm \
		--version "${ENVOY_GATEWAY_VERSION}" -n envoy-gateway-system --create-namespace --wait --timeout 10m
	if ((RC != 0)); then STEP_NOTE="helm install Envoy Gateway ${ENVOY_GATEWAY_VERSION} failed"; return 1; fi
	run_cmd -- helm --kube-context "${KCTX}" list -A -o json
	cp "${OUT}" "${RUN_DIR}/helm-releases.json"
	return 0
}

# ---------------------------------------------------------------------------
# Task 4.1 spike first: FAIL => the run stops, verdict BLOCKED (escalate to
# the operator; spike README "Pass, fail and the stop rule").

SPIKE_VERDICT=NOT_EXERCISED

run_spike() {
	local sdir="${RUN_DIR}/spike-ts2021"
	mkdir -p "${sdir}"
	run_cmd --timeout 1800 -- env "KUBECTL=kubectl --context ${KCTX}" bash "${REPO}/controlplane/hack/spike-ts2021/run.sh" "${sdir}"
	SPIKE_VERDICT=$(cat "${sdir}/verdict" 2>/dev/null || echo UNKNOWN)
	# The spike's own evidence may hold logs; redact in place.
	local f
	for f in "${sdir}"/*.log "${sdir}"/*.txt "${sdir}"/*.json; do
		[[ -f $f ]] || continue
		redact <"$f" >"$f.r" && mv "$f.r" "$f"
	done
	# Remove only the spike-specific namespaces. The shared Gateway
	# objects stay; the dev overlay applies the identical objects, so the
	# Envoy Service (and its ClusterIP) and the dev CA are not recreated.
	run_cmd --timeout 300 -- kubectl --context "${KCTX}" delete namespace tenant-spike spike-client --ignore-not-found --wait=true
	if [[ ${SPIKE_VERDICT} != PASS ]]; then
		STEP_NOTE="spike-ts2021 verdict ${SPIKE_VERDICT} (exit ${RC}); BLOCKED-escalate to the operator per controlplane/hack/spike-ts2021/README.md"
		return 1
	fi
	return 0
}

# ---------------------------------------------------------------------------
# Dev overlay through a generated overlay that pins every image by digest.
# Committed overlays are never edited; the generated one lives under
# controlplane/hack/e2e/.work/<run-id>/overlay (gitignored) and is copied
# into the evidence.

write_overlay() {
	OVERLAY="${E2E_DIR}/.work/${RUN_ID}/overlay"
	mkdir -p "${OVERLAY}"
	local op_name=${OPERATOR_REF%@*} op_digest=${OPERATOR_REF#*@}
	local derp_name=${DERPER_REF%@*} derp_digest=${DERPER_REF#*@}
	cat >"${OVERLAY}/kustomization.yaml" <<EOF
# Generated by controlplane/hack/e2e/run.sh for run ${RUN_ID}. Do not commit.
# deploy/overlays/dev with every image pinned by the k3d registry's digest.
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../../../../../../deploy/overlays/dev
images:
  - name: headscale-controlplane
    newName: ${op_name}
    digest: ${op_digest}
  - name: localhost/derper-dev
    newName: ${derp_name}
    digest: ${derp_digest}
patches:
  - path: operator-config.yaml
  # Harness-only: the operator logs each /verify decision at V(1) with the
  # node-key prefix; SC-7 needs "a verify call per connecting node".
  - target:
      kind: Deployment
      name: controlplane-operator
    patch: |
      - op: add
        path: /spec/template/spec/containers/0/args/-
        value: --zap-log-level=debug
EOF
	cat >"${OVERLAY}/operator-config.yaml" <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: controlplane-operator-config
  namespace: controlplane-system
data:
  headscale-image: ${HEADSCALE_REF}
EOF
	mkdir -p "${RUN_DIR}/overlay"
	cp "${OVERLAY}"/*.yaml "${RUN_DIR}/overlay/"
}

apply_overlay() {
	write_overlay
	run_cmd --timeout 120 -- kustomize build "${OVERLAY}"
	if ((RC != 0)); then STEP_NOTE="kustomize build of the generated overlay failed"; return 1; fi
	cp "${OUT}" "${WORK}/rendered.yaml"
	run_cmd --timeout 300 -- kubectl --context "${KCTX}" apply -f "${WORK}/rendered.yaml"
	if ((RC != 0)); then STEP_NOTE="kubectl apply of the dev overlay failed"; return 1; fi
	run_cmd --timeout 120 -- bash "${REPO}/controlplane/hack/dev-secrets.sh" --context "${KCTX}"
	if ((RC != 0)); then STEP_NOTE="dev-secrets.sh failed"; return 1; fi
	return 0
}

wait_platform() {
	local w
	for w in \
		"-n cert-manager wait certificate/controlplane-dev-ca --for=condition=Ready --timeout=300s" \
		"-n envoy-gateway-system wait certificate/tenant-wildcard --for=condition=Ready --timeout=300s" \
		"-n controlplane-derp wait certificate/derp --for=condition=Ready --timeout=300s" \
		"-n envoy-gateway-system wait gateway/tenants --for=condition=Programmed --timeout=300s" \
		"-n controlplane-postgres rollout status statefulset/postgres --timeout=300s" \
		"-n controlplane-system rollout status deployment/controlplane-operator --timeout=300s" \
		"-n controlplane-derp rollout status deployment/derper --timeout=300s"; do
		# shellcheck disable=SC2086 # deliberate word splitting of the kubectl args.
		run_cmd --timeout 360 -- kubectl --context "${KCTX}" ${w}
		if ((RC != 0)); then STEP_NOTE="not ready: kubectl ${w}"; return 1; fi
	done
	return 0
}

# ---------------------------------------------------------------------------
# Harness namespaces, dev CA trust and CoreDNS.

harness_up() {
	sed "s|__CURL_IMAGE__|${CURL_IMAGE}|" "${E2E_DIR}/manifests/harness.yaml" >"${WORK}/harness.yaml"
	run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/harness.yaml"
	if ((RC != 0)); then STEP_NOTE="harness namespaces"; return 1; fi

	# Public CA certificate only.
	k -n cert-manager get secret controlplane-dev-ca -o 'jsonpath={.data.ca\.crt}' | base64 -d >"${WORK}/ca.crt"
	if ! grep -q 'BEGIN CERTIFICATE' "${WORK}/ca.crt"; then STEP_NOTE="dev CA certificate unreadable"; return 1; fi
	cp "${WORK}/ca.crt" "${RUN_DIR}/dev-ca.crt"
	local ns
	for ns in e2e-harness e2e-clients; do
		k -n "${ns}" create configmap e2e-ca --from-file=ca.crt="${WORK}/ca.crt" --dry-run=client -o yaml >"${WORK}/ca-${ns}.yaml"
		run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/ca-${ns}.yaml"
		if ((RC != 0)); then STEP_NOTE="CA ConfigMap in ${ns}"; return 1; fi
	done
	run_cmd --timeout 200 -- kubectl --context "${KCTX}" -n e2e-harness wait pod/toolbox --for=condition=Ready --timeout=180s
	if ((RC != 0)); then STEP_NOTE="toolbox pod not Ready"; return 1; fi
	return 0
}

GATEWAY_IP=""
DERP_IP=""

configure_dns() {
	GATEWAY_IP=$(k -n envoy-gateway-system get svc envoy-tenants -o 'jsonpath={.spec.clusterIP}')
	DERP_IP=$(k -n controlplane-derp get svc derper -o 'jsonpath={.spec.clusterIP}')
	if [[ -z ${GATEWAY_IP} || -z ${DERP_IP} ]]; then STEP_NOTE="Gateway or derper ClusterIP missing"; return 1; fi
	if [[ ${GATEWAY_IP} == "${DERP_IP}" ]]; then STEP_NOTE="Gateway and derper share an address"; return 1; fi

	local hosts="" t
	for t in ${DNS_TENANTS}; do
		hosts="${hosts}        ${GATEWAY_IP} ${t}.know-me.tools
"
	done
	E2E_HOSTS="${hosts}" awk '/__TENANT_HOSTS__/ {printf "%s", ENVIRON["E2E_HOSTS"]; next} {print}' \
		"${E2E_DIR}/manifests/coredns-custom.yaml" | sed "s|__DERP_IP__|${DERP_IP}|" >"${WORK}/coredns-custom.yaml"
	cp "${WORK}/coredns-custom.yaml" "${RUN_DIR}/overlay/coredns-custom.yaml"
	run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/coredns-custom.yaml"
	if ((RC != 0)); then STEP_NOTE="coredns-custom apply"; return 1; fi
	run_cmd -- kubectl --context "${KCTX}" -n kube-system rollout restart deployment/coredns
	run_cmd --timeout 200 -- kubectl --context "${KCTX}" -n kube-system rollout status deployment/coredns --timeout=180s
	if ((RC != 0)); then STEP_NOTE="CoreDNS did not restart"; return 1; fi

	# The entries resolve as configured (SC-7 asserts it again from a client).
	poll 60 3 dns_resolves alpha.know-me.tools "${GATEWAY_IP}" || { STEP_NOTE="alpha.know-me.tools does not resolve to the Gateway"; return 1; }
	poll 60 3 dns_resolves derp.know-me.tools "${DERP_IP}" || { STEP_NOTE="derp.know-me.tools does not resolve to the derper"; return 1; }
	return 0
}

# dns_resolves NAME IP: from the toolbox, NAME resolves to exactly IP.
dns_resolves() {
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- nslookup "$1"
	((RC == 0)) || return 1
	awk '/^Name:/ {found=1; next} found && /^Address/ {print $NF}' "${OUT}" | grep -qx "$2"
}

# ---------------------------------------------------------------------------
# Tenants and clients.

apply_tenants() {
	run_cmd -- kubectl --context "${KCTX}" apply -f "${E2E_DIR}/manifests/tenants.yaml"
	if ((RC != 0)); then STEP_NOTE="apply tenants alpha and bravo"; return 1; fi
	return 0
}

# Admin keys are read once SC-1 has seen the tenants Ready.
ALPHA_ADMIN=""
BRAVO_ADMIN=""

load_admin_keys() {
	ALPHA_ADMIN=$(secret_value tenant-alpha headscale-admin api-key) || { STEP_NOTE="alpha admin key unreadable"; return 1; }
	register_secret "${ALPHA_ADMIN}"
	BRAVO_ADMIN=$(secret_value tenant-bravo headscale-admin api-key) || { STEP_NOTE="bravo admin key unreadable"; return 1; }
	register_secret "${BRAVO_ADMIN}"
	return 0
}

# admin_key TENANT: print the admin key held in memory.
admin_key() {
	case $1 in
	alpha) printf '%s' "${ALPHA_ADMIN}" ;;
	bravo) printf '%s' "${BRAVO_ADMIN}" ;;
	*) return 1 ;;
	esac
}

# mint_preauth TENANT: mint a single-use, non-ephemeral pre-auth key for
# the tenant user (named like the tenant) over /api/v1 with the admin key.
# Prints the key (captured by the caller, never recorded).
mint_preauth() {
	local tenant=$1 key uid exp body
	key=$(admin_key "${tenant}") || return 1
	hs_api "${tenant}" "${key}" GET "/api/v1/user?name=${tenant}"
	[[ ${API_CODE} == 200 ]] || return 1
	uid=$(jq -r --arg n "${tenant}" '.users[] | select(.name == $n) | .id' "${API_BODY}" | head -n 1)
	[[ -n ${uid} ]] || return 1
	exp=$(perl -MPOSIX -e 'print strftime("%Y-%m-%dT%H:%M:%SZ", gmtime(time + 7200))')
	body=$(jq -cn --arg u "${uid}" --arg e "${exp}" '{user: $u, reusable: false, ephemeral: false, expiration: $e}')
	HS_API_FLAGS=--sensitive hs_api "${tenant}" "${key}" POST /api/v1/preauthkey "${body}"
	[[ ${API_CODE} == 200 ]] || { rm -f "${API_BODY}" "${OUT}"; return 1; }
	jq -r '.preAuthKey.key' "${API_BODY}"
	rm -f "${API_BODY}" "${OUT}"
}

# key_secret NAME VALUE: Secret NAME in e2e-clients with key authkey,
# created from a private file (never argv).
key_secret() {
	local f="${WORK}/key-${RANDOM}${RANDOM}"
	(umask 077 && printf '%s' "$2" >"${f}")
	k -n e2e-clients delete secret "$1" --ignore-not-found >/dev/null 2>&1
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients create secret generic "$1" --from-file=authkey="${f}"
	rm -f "${f}"
	return "${RC}"
}

# start_client NAME TENANT KEY: run one tailscale client and wait until its
# backend is Running.
start_client() {
	local name=$1 tenant=$2 key=$3
	register_secret "${key}"
	key_secret "${name}-key" "${key}" || return 1
	sed -e "s|__NAME__|${name}|g" -e "s|__TENANT__|${tenant}|g" -e "s|__SECRET__|${name}-key|g" \
		-e "s|__TAILSCALE_IMAGE__|${TAILSCALE_IMAGE}|g" "${E2E_DIR}/manifests/client.yaml" >"${WORK}/${name}.yaml"
	run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/${name}.yaml"
	((RC == 0)) || return 1
	run_cmd --timeout 200 -- kubectl --context "${KCTX}" -n e2e-clients wait "pod/${name}" --for=condition=Ready --timeout=180s
	((RC == 0)) || return 1
	if ! poll 180 5 client_running "${name}"; then
		save_log e2e-clients "pod/${name}" "${name}.log"
		return 1
	fi
	# The key was single-use and is consumed; drop the Secret.
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients delete secret "${name}-key" --ignore-not-found
	return 0
}

client_running() {
	ts "$1" status --json
	((RC == 0)) && [[ $(jq -r '.BackendState' "${OUT}" 2>/dev/null) == Running ]]
}

# client_key NAME: the client's node public key ("nodekey:...").
client_key() {
	ts "$1" status --json
	jq -r '.Self.PublicKey' "${OUT}"
}

# client_ipv4 NAME: the client's tailnet IPv4.
client_ipv4() {
	ts "$1" status --json
	jq -r '.Self.TailscaleIPs[] | select(test("^[0-9]+\\."))' "${OUT}" | head -n 1
}

join_clients() {
	local key
	# First client of each tenant: the operator's own pre-auth key.
	key=$(secret_value tenant-alpha tenant-preauth preauth-key) || { STEP_NOTE="Secret tenant-alpha/tenant-preauth unreadable"; return 1; }
	start_client alpha-c1 alpha "${key}" || { STEP_NOTE="alpha-c1 did not reach Running"; return 1; }
	key=$(secret_value tenant-bravo tenant-preauth preauth-key) || { STEP_NOTE="Secret tenant-bravo/tenant-preauth unreadable"; return 1; }
	start_client bravo-c1 bravo "${key}" || { STEP_NOTE="bravo-c1 did not reach Running"; return 1; }
	# Further clients: keys minted with the tenant admin key over /api/v1.
	key=$(mint_preauth alpha) || { STEP_NOTE="minting an alpha pre-auth key failed"; return 1; }
	start_client alpha-c2 alpha "${key}" || { STEP_NOTE="alpha-c2 did not reach Running"; return 1; }
	key=$(mint_preauth bravo) || { STEP_NOTE="minting a bravo pre-auth key failed"; return 1; }
	start_client bravo-c2 bravo "${key}" || { STEP_NOTE="bravo-c2 did not reach Running"; return 1; }
	unset key
	return 0
}
