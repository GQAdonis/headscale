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
TAILSCALE_IMAGE_TAG="docker.io/tailscale/tailscale:v1.104.4"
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

# registry_bound_to_loopback: every published port of the registry
# container is bound to 127.0.0.1 (review 6.4 N4/R15: k3d defaults the host
# side to 0.0.0.0, and the registry is plain HTTP without authentication).
# Writes registry-binding.json.
registry_bound_to_loopback() {
	run_cmd -- docker port "k3d-${REGISTRY_NAME}"
	local ok=true line bindings=""
	if ((RC != 0)) || [[ ! -s ${OUT} ]]; then ok=false; fi
	while IFS= read -r line; do
		[[ -n ${line} ]] || continue
		bindings="${bindings}${line};"
		case ${line##*-> } in
		127.0.0.1:*) ;;
		*) ok=false ;;
		esac
	done <"${OUT}"
	jq -n --arg r "k3d-${REGISTRY_NAME}" --arg b "${bindings}" --argjson ok "${ok}" --arg p "${REGISTRY_PORT}" \
		'{registry: $r, hostPort: $p, bindings: ($b | split(";") | map(select(. != ""))), loopbackOnly: $ok}' \
		>"${RUN_DIR}/registry-binding.json"
	[[ ${ok} == true ]]
}

cluster_up() {
	delete_cluster_and_registry
	run_cmd --timeout 120 -- k3d registry create "${REGISTRY_NAME}" --port "127.0.0.1:${REGISTRY_PORT}"
	if ((RC != 0)); then STEP_NOTE="k3d registry create failed"; return 1; fi
	if ! registry_bound_to_loopback; then
		STEP_NOTE="registry k3d-${REGISTRY_NAME} is not bound to 127.0.0.1 only (registry-binding.json)"
		return 1
	fi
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
	save_evidence "${OUT}" "${RUN_DIR}/kubernetes-version.json"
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

# local_push_digest NAME [TAG]: the digest the local Docker daemon recorded
# for localhost:${REGISTRY_PORT}/NAME:TAG (default e2e) when it pushed it
# (RepoDigests).
local_push_digest() {
	docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "localhost:${REGISTRY_PORT}/$1:${2:-e2e}" 2>/dev/null |
		sed -n "s|^localhost:${REGISTRY_PORT}/$1@\(sha256:[a-f0-9]\{64\}\)\$|\1|p" | head -n 1
}

# build_push NAME CONTEXT DOCKERFILE [BUILD-ARGS...]: sets IMG_REF to the
# in-cluster reference pinned by digest. The digest is the one the local
# push produced; the registry must serve the same digest for the tag, or
# the step fails (review 6.4 N4: a digest read back from the tag alone
# would pin whatever another writer pushed in between). Both digests are
# recorded. BUILD_TAG (default e2e) is the tag pushed and checked; the
# second headscale build of LC-5 uses e2e-b in the same repository.
build_push() {
	local name=$1 ctx=$2 file=$3 digest local_digest tag=${BUILD_TAG:-e2e}
	shift 3
	local host_ref="localhost:${REGISTRY_PORT}/${name}:${tag}"
	run_cmd --timeout 2400 -- docker build -f "${file}" "$@" -t "${host_ref}" "${ctx}"
	if ((RC != 0)); then STEP_NOTE="docker build ${name} failed"; return 1; fi
	run_cmd --timeout 600 -- docker push "${host_ref}"
	if ((RC != 0)); then STEP_NOTE="docker push ${name} failed"; return 1; fi
	local_digest=$(local_push_digest "${name}" "${tag}")
	digest=$(registry_digest "${name}" "${tag}")
	if [[ ! ${local_digest} =~ ^sha256:[a-f0-9]{64}$ || ! ${digest} =~ ^sha256:[a-f0-9]{64}$ || ${digest} != "${local_digest}" ]]; then
		jq -cn --arg n "${name}" --arg t "${tag}" --arg l "${local_digest}" --arg d "${digest}" --arg f "${file}" \
			'{name: $n, tag: $t, localDigest: $l, registryDigest: $d, digestsMatch: false, dockerfile: $f, builtFrom: "this tree"}' \
			>>"${RUN_DIR}/images-built.jsonl"
		STEP_NOTE="${name}: local push digest '${local_digest}' and registry digest '${digest}' are missing or differ"
		return 1
	fi
	IMG_REF="k3d-${REGISTRY_NAME}:${REGISTRY_PORT}/${name}@${digest}"
	jq -cn --arg n "${name}" --arg t "${tag}" --arg r "${IMG_REF}" --arg d "${digest}" --arg l "${local_digest}" --arg f "${file}" \
		--arg label "${BUILD_LABEL:-}" \
		'{name: $n, tag: $t, ref: $r, digest: $d, localDigest: $l, registryDigest: $d, digestsMatch: true,
		  pinnedBy: "local-push-digest==registry-digest", dockerfile: $f, builtFrom: "this tree"}
		 + (if $label == "" then {} else {buildLabel: $label} end)' >>"${RUN_DIR}/images-built.jsonl"
	return 0
}

build_images() {
	TAILSCALE_GO_VERSION=$(awk '$1 == "tailscale.com" {print $2; exit}' "${REPO}/go.mod")
	if [[ -z ${TAILSCALE_GO_VERSION} ]]; then STEP_NOTE="tailscale.com not found in go.mod"; return 1; fi

	BUILD_LABEL=a build_push headscale-dev "${REPO}" "${E2E_DIR}/images/headscale.Dockerfile" \
		--build-arg E2E_BUILD_LABEL=a || return 1
	HEADSCALE_REF=${IMG_REF}
	# LC-5: the same tree with a distinct build label, pushed to the same
	# repository (tag e2e-b), so --allowed-image-repositories at its default
	# (the repository of --headscale-image) admits it and only the digest
	# differs. Both digests are freshness keys (images-built.jsonl).
	BUILD_TAG=e2e-b BUILD_LABEL=b build_push headscale-dev "${REPO}" "${E2E_DIR}/images/headscale.Dockerfile" \
		--build-arg E2E_BUILD_LABEL=b || return 1
	HEADSCALE2_REF=${IMG_REF}
	if [[ ${HEADSCALE2_REF#*@} == "${HEADSCALE_REF#*@}" ]]; then
		STEP_NOTE="the second headscale build (label b) has the same digest as the first; LC-5 needs a different one"
		return 1
	fi
	build_push headscale-controlplane "${REPO}" "${REPO}/controlplane/Dockerfile" || return 1
	OPERATOR_REF=${IMG_REF}
	build_push derper-dev "${REPO}/controlplane/hack/derper" "${REPO}/controlplane/hack/derper/Dockerfile" \
		--build-arg "TAILSCALE_VERSION=${TAILSCALE_GO_VERSION}" || return 1
	DERPER_REF=${IMG_REF}
	build_push derpprobe-dev "${E2E_DIR}/images" "${E2E_DIR}/images/derpprobe.Dockerfile" \
		--build-arg "TAILSCALE_VERSION=${TAILSCALE_GO_VERSION}" || return 1
	DERPPROBE_REF=${IMG_REF}
	# SEC-6 /verify flood client (images/derpflood, its own Go module).
	build_push derpflood-dev "${E2E_DIR}/images" "${E2E_DIR}/images/derpflood.Dockerfile" \
		--build-arg "TAILSCALE_VERSION=${TAILSCALE_GO_VERSION}" || return 1
	DERPFLOOD_REF=${IMG_REF}
	return 0
}

# pin_upstream TAG: pull an upstream image and print it pinned by its
# registry digest (repo@sha256:...). Infra step: failure => BLOCKED. The
# pin is trust-on-first-use of the tag at pull time (review 6.4 N4) and is
# recorded as such in images-upstream.jsonl.
pin_upstream() {
	local tag=$1 repo digest
	run_cmd --timeout 600 -- docker pull "${tag}"
	((RC == 0)) || return 1
	repo=${tag%:*}
	digest=$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "${tag}" 2>/dev/null |
		sed -n 's/^.*@\(sha256:[a-f0-9]\{64\}\)$/\1/p' | head -n 1)
	[[ -n ${digest} ]] || return 1
	jq -cn --arg t "${tag}" --arg r "${repo}@${digest}" --arg d "${digest}" \
		'{tag: $t, ref: $r, digest: $d, pinnedBy: "tofu-tag"}' >>"${RUN_DIR}/images-upstream.jsonl"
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
	# Isolate helm from the operator's personal repositories: helm 4 loads every
	# configured repo index even with --repo, and a stale entry fails the install.
	export HELM_REPOSITORY_CONFIG="${WORK}/helm/repositories.yaml"
	export HELM_REPOSITORY_CACHE="${WORK}/helm/cache"
	export HELM_REGISTRY_CONFIG="${WORK}/helm/registry.json"
	mkdir -p "${WORK}/helm/cache"
	: >"${HELM_REPOSITORY_CONFIG}"
	run_cmd --timeout 900 -- helm --kube-context "${KCTX}" upgrade --install cert-manager cert-manager \
		--repo https://charts.jetstack.io --version "${CERT_MANAGER_VERSION}" \
		-n cert-manager --create-namespace --set crds.enabled=true --wait --timeout 10m
	if ((RC != 0)); then STEP_NOTE="helm install cert-manager ${CERT_MANAGER_VERSION} failed"; return 1; fi
	run_cmd --timeout 900 -- helm --kube-context "${KCTX}" upgrade --install eg oci://docker.io/envoyproxy/gateway-helm \
		--version "${ENVOY_GATEWAY_VERSION}" -n envoy-gateway-system --create-namespace --wait --timeout 10m
	if ((RC != 0)); then STEP_NOTE="helm install Envoy Gateway ${ENVOY_GATEWAY_VERSION} failed"; return 1; fi
	run_cmd -- helm --kube-context "${KCTX}" list -A -o json
	save_evidence "${OUT}" "${RUN_DIR}/helm-releases.json"
	return 0
}

# ---------------------------------------------------------------------------
# Task 4.1 spike first: FAIL => the run stops, verdict BLOCKED (escalate to
# the operator; spike README "Pass, fail and the stop rule").

SPIKE_VERDICT=NOT_EXERCISED

run_spike() {
	local sdir="${RUN_DIR}/spike-ts2021"
	mkdir -p "${sdir}"
	# The spike appends the pre-auth key it mints to this private file (mode
	# 600 inside ${WORK}) so the harness can register it for redaction; the
	# key never travels on argv (review 6.4 N5).
	(umask 077 && : >"${WORK}/spike-secrets")
	run_cmd --timeout 1800 -- env "KUBECTL=kubectl --context ${KCTX}" "SPIKE_SECRETS_FILE=${WORK}/spike-secrets" \
		bash "${REPO}/controlplane/hack/spike-ts2021/run.sh" "${sdir}"
	local spike_rc=${RC}
	SPIKE_VERDICT=$(cat "${sdir}/verdict" 2>/dev/null || echo UNKNOWN)
	local line
	while IFS= read -r line; do register_secret "${line}"; done <"${WORK}/spike-secrets"
	rm -f "${WORK}/spike-secrets"
	# The spike's own evidence (logs, policy and route YAML, config dumps)
	# is redacted in place; only the public CA certificate is left as is.
	local f
	for f in "${sdir}"/*; do
		[[ -f $f && $(basename "$f") != dev-ca.crt ]] || continue
		redact_in_place "$f"
	done
	# Remove only the spike-specific namespaces. The shared Gateway
	# objects stay; the dev overlay applies the identical objects, so the
	# Envoy Service (and its ClusterIP) and the dev CA are not recreated.
	run_cmd --timeout 300 -- kubectl --context "${KCTX}" delete namespace tenant-spike spike-client --ignore-not-found --wait=true
	if [[ ${SPIKE_VERDICT} == FAIL ]]; then
		STEP_NOTE="spike-ts2021 verdict FAIL (exit ${spike_rc}): Envoy did not carry the /ts2021 upgrade; BLOCKED-escalate to the operator per controlplane/hack/spike-ts2021/README.md"
		return 1
	fi
	if [[ ${SPIKE_VERDICT} != PASS ]]; then
		STEP_NOTE="spike-ts2021 verdict ${SPIKE_VERDICT} (exit ${spike_rc}): spike setup did not complete, so the upgrade was not exercised (see spike-ts2021/run.log and apply.txt)"
		return 1
	fi
	return 0
}

# ---------------------------------------------------------------------------
# Dev overlay through a generated overlay that pins every image by digest.
# Committed overlays are never edited; the generated one lives under
# controlplane/hack/e2e/.work/<run-id>/overlay (gitignored) and is copied
# into the evidence.

# apiserver_egress_policy FILE: a patch of NetworkPolicy
# controlplane-operator-apiserver-egress narrowing the operator's egress to
# this cluster's API server (the kubernetes Service IP on 443 and its
# endpoints on their port). deploy/base puts controlplane-system under
# default-deny with a TEST-NET placeholder and deploy/overlays/dev widens it
# to 0.0.0.0/0 on 443/6443 (review 6.4 M7); NetworkPolicies are additive, so
# the harness replaces that policy's egress list (strategic merge: the list
# has no merge key) rather than adding a second policy.
apiserver_egress_policy() {
	local out=$1 svc eps ports ip port
	svc=$(k -n default get svc kubernetes -o 'jsonpath={.spec.clusterIP}' 2>/dev/null)
	eps=$(k -n default get endpointslices -l kubernetes.io/service-name=kubernetes \
		-o 'jsonpath={range .items[*].endpoints[*]}{.addresses[0]}{"\n"}{end}' 2>/dev/null | sort -u)
	ports=$(k -n default get endpointslices -l kubernetes.io/service-name=kubernetes \
		-o 'jsonpath={range .items[*].ports[*]}{.port}{"\n"}{end}' 2>/dev/null | sort -u)
	[[ -n ${svc} && -n ${eps} && -n ${ports} ]] || return 1
	{
		printf '# Generated by controlplane/hack/e2e/run.sh for run %s: operator egress\n' "${RUN_ID}"
		printf '# to the API server of this k3d cluster (Service IP and endpoints).\n'
		printf 'apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata:\n'
		printf '  name: controlplane-operator-apiserver-egress\n  namespace: controlplane-system\n'
		printf 'spec:\n  egress:\n    - to:\n'
		for ip in ${svc} ${eps}; do
			printf '        - ipBlock:\n            cidr: %s/32\n' "${ip}"
		done
		printf '      ports:\n        - port: 443\n          protocol: TCP\n'
		for port in ${ports}; do
			[[ ${port} == 443 ]] && continue
			printf '        - port: %s\n          protocol: TCP\n' "${port}"
		done
	} >"${out}"
}

# base_uses_config_generator: deploy/base renders the operator config with
# a configMapGenerator (immutable since review 6.4 M7). The generated
# overlay then replaces it (behavior: replace); a plain ConfigMap is
# patched instead.
base_uses_config_generator() {
	grep -q 'configMapGenerator' "${REPO}/deploy/base/kustomization.yaml"
}

write_overlay() {
	OVERLAY="${E2E_DIR}/.work/${RUN_ID}/overlay"
	mkdir -p "${OVERLAY}"
	local op_name=${OPERATOR_REF%@*} op_digest=${OPERATOR_REF#*@}
	local derp_name=${DERPER_REF%@*} derp_digest=${DERPER_REF#*@}
	apiserver_egress_policy "${OVERLAY}/apiserver-egress.yaml" || return 1
	local config_block="" config_patch="  - path: operator-config.yaml"
	if base_uses_config_generator; then
		config_patch="  # operator config: configMapGenerator behavior: replace (above)"
		config_block="configMapGenerator:
  - name: controlplane-operator-config
    namespace: controlplane-system
    behavior: replace
    literals:
      - headscale-image=${HEADSCALE_REF}
    options:
      immutable: true"
	fi
	cat >"${OVERLAY}/kustomization.yaml" <<EOF
# Generated by controlplane/hack/e2e/run.sh for run ${RUN_ID}. Do not commit.
# deploy/overlays/dev with every image pinned by the k3d registry's digest.
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../../../../../../deploy/overlays/dev
${config_block}
images:
  - name: headscale-controlplane
    newName: ${op_name}
    digest: ${op_digest}
  - name: localhost/derper-dev
    newName: ${derp_name}
    digest: ${derp_digest}
patches:
${config_patch}
  # Operator egress narrowed to this cluster's API server (generated).
  - path: apiserver-egress.yaml
  # Harness-only: the operator logs each /verify decision at V(1) with the
  # node-key prefix; SC-7 needs "a verify call per connecting node".
  # Lifecycle flags of the e2e run (lifecycle-acceptance design decision
  # 2): a 90s grace period so purges finish within the run, and quarantine
  # in force for the whole run. Two replicas come from deploy/base.
  - target:
      kind: Deployment
      name: controlplane-operator
    patch: |
      - op: add
        path: /spec/template/spec/containers/0/args/-
        value: --zap-log-level=debug
      - op: add
        path: /spec/template/spec/containers/0/args/-
        value: --deletion-grace-period=${E2E_DELETION_GRACE}
      - op: add
        path: /spec/template/spec/containers/0/args/-
        value: --prefix-quarantine=${E2E_PREFIX_QUARANTINE}
EOF
	if ! base_uses_config_generator; then
		cat >"${OVERLAY}/operator-config.yaml" <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: controlplane-operator-config
  namespace: controlplane-system
data:
  headscale-image: ${HEADSCALE_REF}
EOF
	fi
	mkdir -p "${RUN_DIR}/overlay"
	local f
	for f in "${OVERLAY}"/*.yaml; do save_evidence "$f" "${RUN_DIR}/overlay/$(basename "$f")"; done
}

apply_overlay() {
	if ! write_overlay; then
		STEP_NOTE="cannot derive the API server egress policy from Service/EndpointSlice default/kubernetes"
		return 1
	fi
	run_cmd --timeout 120 -- kustomize build "${OVERLAY}"
	if ((RC != 0)); then STEP_NOTE="kustomize build of the generated overlay failed"; return 1; fi
	cp "${OUT}" "${WORK}/rendered.yaml"
	run_cmd --timeout 300 -- kubectl --context "${KCTX}" apply -f "${WORK}/rendered.yaml"
	if ((RC != 0)); then STEP_NOTE="kubectl apply of the dev overlay failed"; return 1; fi
	run_cmd --timeout 120 -- bash "${REPO}/controlplane/hack/dev-secrets.sh" --context "${KCTX}"
	if ((RC != 0)); then STEP_NOTE="dev-secrets.sh failed"; return 1; fi
	# Register the Postgres superuser and operator admin passwords up front
	# (review 6.4 M6), before any scenario can echo them.
	local pw
	pw=$(secret_value controlplane-postgres postgres-superuser password) || { STEP_NOTE="postgres-superuser password unreadable"; return 1; }
	register_secret "${pw}"
	pw=$(secret_value controlplane-system postgres-admin password) || { STEP_NOTE="postgres-admin password unreadable"; return 1; }
	register_secret "${pw}"
	unset pw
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
		hosts="${hosts}            ${GATEWAY_IP} ${t}.know-me.tools
"
	done
	E2E_HOSTS="${hosts}" awk '/^[[:space:]]*__TENANT_HOSTS__[[:space:]]*$/ {printf "%s", ENVIRON["E2E_HOSTS"]; next} {print}' \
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

# tenant_has_prefixes NAME: status carries both prefixes.
tenant_has_prefixes() {
	[[ -n $(k get tenant "$1" -o 'jsonpath={.status.ipv4Prefix}' 2>/dev/null) &&
		-n $(k get tenant "$1" -o 'jsonpath={.status.ipv6Prefix}' 2>/dev/null) ]]
}

# apply_tenants: alpha and bravo, then (once both hold their prefixes)
# gamma, the tenant LC-1..LC-3 delete. Created right after alpha and bravo,
# gamma takes the next-lowest slots; LC-3 nevertheless reads the actual
# ledger instead of assuming it.
apply_tenants() {
	run_cmd -- kubectl --context "${KCTX}" apply -f "${E2E_DIR}/manifests/tenants.yaml"
	if ((RC != 0)); then STEP_NOTE="apply tenants alpha and bravo"; return 1; fi
	if ! poll 600 5 tenant_has_prefixes alpha || ! poll 600 5 tenant_has_prefixes bravo; then
		STEP_NOTE="alpha or bravo got no address prefixes within 600s"
		return 1
	fi
	create_tenant gamma || { STEP_NOTE="apply tenant gamma"; return 1; }
	return 0
}

# create_tenant NAME [TEMPLATE]: apply a Tenant from a template
# (__NAME__ substituted; default manifests/lc-tenant.yaml).
create_tenant() {
	local name=$1 src=${2:-${E2E_DIR}/manifests/lc-tenant.yaml}
	sed "s|__NAME__|${name}|g" "${src}" >"${WORK}/tenant-${name}.yaml"
	run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/tenant-${name}.yaml"
	((RC == 0))
}

# Admin keys are read once SC-1 has seen the tenants Ready.
ALPHA_ADMIN=""
BRAVO_ADMIN=""

load_admin_keys() {
	ALPHA_ADMIN=$(secret_value tenant-alpha headscale-admin api-key) || { STEP_NOTE="alpha admin key unreadable"; return 1; }
	register_secret "${ALPHA_ADMIN}"
	BRAVO_ADMIN=$(secret_value tenant-bravo headscale-admin api-key) || { STEP_NOTE="bravo admin key unreadable"; return 1; }
	register_secret "${BRAVO_ADMIN}"
	register_tenant_secrets alpha
	register_tenant_secrets bravo
	return 0
}

# register_tenant_secrets TENANT: register the tenant's database password,
# admin key and operator pre-auth key as soon as the tenant exists (review
# 6.4 M6: every tenant DB password up front).
register_tenant_secrets() {
	local v
	v=$(secret_value "tenant-$1" headscale-db HEADSCALE_DATABASE_POSTGRES_PASS) && register_secret "${v}"
	v=$(secret_value "tenant-$1" tenant-preauth preauth-key) && register_secret "${v}"
	v=$(secret_value "tenant-$1" headscale-admin api-key) && register_secret "${v}"
	unset v
	return 0
}

# register_cluster_secrets: register every credential value the cluster
# holds in tenant namespaces, the Postgres and operator namespaces and the
# client namespace (credential keys only, so non-secret values such as role
# names stay readable). Values go from kubectl into a private ${WORK} file
# and are never recorded.
register_cluster_secrets() {
	local f="${WORK}/cluster-secret-values" v
	(umask 077 && : >"${f}")
	k get secrets -A -o json 2>/dev/null | jq -r '
		.items[]
		| select((.metadata.namespace | startswith("tenant-")) or .metadata.namespace == "controlplane-postgres"
		         or .metadata.namespace == "controlplane-system" or .metadata.namespace == "e2e-clients")
		| .data // {} | to_entries[]
		| select(.key == "api-key" or .key == "preauth-key" or .key == "authkey" or .key == "password"
		         or .key == "HEADSCALE_DATABASE_POSTGRES_PASS")
		| .value | @base64d' >>"${f}" 2>/dev/null
	while IFS= read -r v; do register_secret "${v}"; done <"${f}"
	rm -f "${f}"
	unset v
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

# key_secret NAME VALUE: Secret NAME in e2e-clients with key authkey and
# label e2e.know-me.tools/key=true, created labelled in ONE server-side
# apply from a mode-600 manifest (security review lifecycle R-07: creating
# it and labelling it in a second step left an unlabelled key Secret behind
# when the run aborted in between). The value reaches the manifest through
# jq --rawfile from a mode-600 file, never argv; server-side apply keeps no
# last-applied-configuration annotation, so the key is not copied into the
# object's metadata. finish() deletes every labelled Secret, and every
# e2e-clients Secret named *-key, that an early return or an abort left
# behind (review 6.4 N6).
key_secret() {
	local f="${WORK}/key-${RANDOM}${RANDOM}" m="${WORK}/key-secret-${RANDOM}${RANDOM}.json" mrc
	(
		umask 077
		printf '%s' "$2" >"${f}"
		jq -n --arg n "$1" --rawfile v "${f}" \
			'{apiVersion: "v1", kind: "Secret", type: "Opaque",
			  metadata: {name: $n, namespace: "e2e-clients", labels: {"e2e.know-me.tools/key": "true"}},
			  data: {authkey: ($v | @base64)}}' >"${m}"
	)
	mrc=$?
	rm -f "${f}"
	if ((mrc != 0)); then
		rm -f "${m}"
		return 1
	fi
	# A leftover of an earlier use goes first, so no stale field survives.
	k -n e2e-clients delete secret "$1" --ignore-not-found >/dev/null 2>&1
	run_cmd -- kubectl --context "${KCTX}" apply --server-side --force-conflicts --field-manager=e2e-harness -f "${m}"
	rm -f "${m}"
	if ((RC != 0)); then
		drop_key_secret "$1"
		return 1
	fi
	return 0
}

# drop_key_secret NAME: delete a client key Secret (every exit path).
drop_key_secret() {
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients delete secret "$1" --ignore-not-found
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
	((RC == 0)) || { drop_key_secret "${name}-key"; return 1; }
	run_cmd --timeout 200 -- kubectl --context "${KCTX}" -n e2e-clients wait "pod/${name}" --for=condition=Ready --timeout=180s
	((RC == 0)) || { drop_key_secret "${name}-key"; return 1; }
	if ! poll 180 5 client_running "${name}"; then
		save_log e2e-clients "pod/${name}" "${name}.log"
		drop_key_secret "${name}-key"
		return 1
	fi
	# The key was single-use and is consumed; drop the Secret.
	drop_key_secret "${name}-key"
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
	# gamma-c1 (lifecycle-acceptance design decision 1): the registered
	# client whose key LC-1 probes the relay with.
	run_cmd --timeout 960 -- kubectl --context "${KCTX}" wait tenant/gamma --for=condition=Ready --timeout=900s
	((RC == 0)) || { STEP_NOTE="tenant gamma not Ready within 900s"; return 1; }
	register_tenant_secrets gamma
	key=$(secret_value tenant-gamma tenant-preauth preauth-key) || { STEP_NOTE="Secret tenant-gamma/tenant-preauth unreadable"; return 1; }
	start_client gamma-c1 gamma "${key}" || { STEP_NOTE="gamma-c1 did not reach Running"; return 1; }
	unset key
	return 0
}
