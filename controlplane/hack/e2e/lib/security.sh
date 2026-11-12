# shellcheck shell=bash
# Task 6.5: security checks SEC-1..SEC-8 (adopted contract digest 2d31e402,
# scenarioMatrix; source .agent-team/findings/security/review-6.4.md, section
# (d) runtime checks). Each function records its oracle and negative control
# with part(); run_scenario (common.sh) combines them, and any SEC FAIL
# stops the run. Checks that weaken shared cluster state push a restore
# function first (restore_push) so the EXIT trap undoes them on any path.
#
# Names follow review 6.4 (and the operator work of task 6.5 part A):
# ClusterRole controlplane-tenant-workload, VAPs
# controlplane-operator-rolebinding-scope and tenant-namespace-identity,
# route VAP tenant-route-hostnames, annotations
# tenancy.know-me.tools/admin-key-id and
# tenancy.know-me.tools/admin-key-pending-expire, metric
# controlplane_verify_tenant_admits_total{tenant}, deny reasons overloaded
# and rate_limited, flag --tenant-db-connection-limit (default 8).

SA_OPERATOR="system:serviceaccount:controlplane-system:controlplane-operator"
CGNAT=100.64.0.0/10

# ---------------------------------------------------------------------------
# Shared helpers.

# svc_ip NAMESPACE NAME: a Service's ClusterIP.
svc_ip() { k -n "$1" get svc "$2" -o 'jsonpath={.spec.clusterIP}' 2>/dev/null; }

# probe_pod NAME NAMESPACE APP ROLE_KEY ROLE_VALUE: start a curl probe pod
# (manifests/sec-probe.yaml) and wait until it runs. Returns non-zero when
# it never ran (a harness problem: BLOCKED, not a verdict).
probe_pod() {
	sed -e "s|__NAME__|$1|g" -e "s|__NAMESPACE__|$2|g" -e "s|__APP__|$3|g" \
		-e "s|__ROLE_KEY__|$4|g" -e "s|__ROLE_VALUE__|$5|g" -e "s|__CURL_IMAGE__|${CURL_IMAGE}|g" \
		"${E2E_DIR}/manifests/sec-probe.yaml" >"${WORK}/$1.yaml"
	run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/$1.yaml"
	((RC == 0)) || return 1
	run_cmd --timeout 150 -- kubectl --context "${KCTX}" -n "$2" wait "pod/$1" \
		--for=jsonpath='{.status.phase}'=Running --timeout=120s
	((RC == 0))
}

# probe_http NAMESPACE POD URL [post]: curl URL from inside POD. Sets
# PROBE_CODE ("000" when no HTTP exchange happened) and RC.
PROBE_CODE=""
probe_http() {
	local ns=$1 pod=$2 url=$3
	if [[ ${4:-} == post ]]; then
		run_cmd --timeout 30 -- kubectl --context "${KCTX}" -n "${ns}" exec "${pod}" -- \
			curl -sS -o /dev/null -w '%{http_code}' --connect-timeout 5 --max-time 8 \
			-X POST -H 'Content-Type: application/json' --data '{}' "${url}"
	else
		run_cmd --timeout 30 -- kubectl --context "${KCTX}" -n "${ns}" exec "${pod}" -- \
			curl -sS -o /dev/null -w '%{http_code}' --connect-timeout 5 --max-time 8 "${url}"
	fi
	PROBE_CODE=$(tr -dc '0-9' <"${OUT}" | tail -c 3)
	[[ -n ${PROBE_CODE} ]] || PROBE_CODE=000
}

# psql_sql USER DB PASSWORD SQL: run SQL (not secret) as USER on DB inside
# the Postgres pod over TCP; the password travels on the exec's stdin.
psql_sql() {
	local pw="${WORK}/pw-${RANDOM}${RANDOM}"
	(umask 077 && printf '%s\n' "$3" >"${pw}")
	run_cmd --stdin "${pw}" -- kubectl --context "${KCTX}" -n controlplane-postgres exec -i postgres-0 -c postgres -- \
		sh -c 'IFS= read -r PGPASSWORD; export PGPASSWORD; exec psql -h 127.0.0.1 -U "$1" -d "$2" -v ON_ERROR_STOP=1 -tAc "$3"' \
		psql-sql "$1" "$2" "$4"
	rm -f "${pw}"
}

# Postgres admin (superuser) credentials, read once and registered.
PG_ADMIN_USER=""
PG_ADMIN_PASS=""
pg_admin_load() {
	[[ -n ${PG_ADMIN_PASS} ]] && return 0
	PG_ADMIN_USER=$(secret_value controlplane-postgres postgres-superuser user) || return 1
	PG_ADMIN_PASS=$(secret_value controlplane-postgres postgres-superuser password) || return 1
	register_secret "${PG_ADMIN_PASS}"
}

# pg_admin DB SQL: SQL as the superuser.
pg_admin() { psql_sql "${PG_ADMIN_USER}" "$1" "${PG_ADMIN_PASS}" "$2"; }

# poke_tenant NAME: an annotation change, so the operator reconciles NAME.
poke_tenant() {
	run_cmd -- kubectl --context "${KCTX}" annotate tenant "$1" "e2e.know-me.tools/poke=$(epoch)-${RANDOM}" --overwrite
}

# hs_cli TENANT ARGS...: the headscale CLI inside the tenant's pod (unix
# socket, the same path the operator uses to mint admin keys).
hs_cli() {
	local t=$1
	shift
	run_cmd --timeout 60 -- kubectl --context "${KCTX}" -n "tenant-${t}" exec deploy/headscale -c headscale -- headscale "$@"
}

# admin_key_id KEY: the 12-hex id segment of hskey-api-<id>-<secret>.
admin_key_id() {
	[[ $1 =~ ^hskey-api-([0-9a-f]{12})- ]] && printf '%s\n' "${BASH_REMATCH[1]}"
}

# condition_reason TENANT TYPE: "<status>/<reason>" of a Tenant condition.
condition_reason() {
	k get tenant "$1" -o json 2>/dev/null |
		jq -r --arg t "$2" '(.status.conditions // [])[] | select(.type == $t) | "\(.status)/\(.reason)"' | head -n 1
}

# mem_bytes QUANTITY: Kubernetes memory quantity in bytes (0 if unknown).
mem_bytes() {
	local q=$1 n
	n=${q%%[A-Za-z]*}
	[[ ${n} =~ ^[0-9]+$ ]] || { echo 0; return; }
	case ${q#"${n}"} in
	Ki) echo $((n * 1024)) ;;
	Mi) echo $((n * 1024 * 1024)) ;;
	Gi) echo $((n * 1024 * 1024 * 1024)) ;;
	k) echo $((n * 1000)) ;;
	M) echo $((n * 1000 * 1000)) ;;
	G) echo $((n * 1000 * 1000 * 1000)) ;;
	"") echo "${n}" ;;
	*) echo 0 ;;
	esac
}

# ---------------------------------------------------------------------------
# SEC-1 NetworkPolicy is enforced across tenant and operator boundaries (R1).

restore_sec1_pods() {
	run_cmd -- kubectl --context "${KCTX}" -n tenant-bravo delete pod sec1-bravo-debug --ignore-not-found --wait=false
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients delete pod sec1-client --ignore-not-found --wait=false
	run_cmd -- kubectl --context "${KCTX}" -n controlplane-derp delete pod sec1-derper-twin --ignore-not-found --wait=false
	return 0
}

sec1() {
	local alpha_ip verify_ip ok=true obs="" src ns pod blocked=false
	SECTION=SEC-1.oracle
	alpha_ip=$(svc_ip tenant-alpha headscale)
	verify_ip=$(svc_ip controlplane-system controlplane-verify)
	if [[ -z ${alpha_ip} || -z ${verify_ip} ]]; then
		part SEC-1 oracle BLOCKED "resolve Service IPs" "tenant-alpha/headscale '${alpha_ip}', controlplane-verify '${verify_ip}'"
		part SEC-1 negativeControl NOT_EXERCISED "toolbox and derper twin probes" "oracle blocked"
		return
	fi
	restore_push restore_sec1_pods
	probe_pod sec1-bravo-debug tenant-bravo headscale tenancy.know-me.tools/tenant bravo || blocked=true
	probe_pod sec1-client e2e-clients e2e-sec-probe e2e.know-me.tools/role probe || blocked=true
	if [[ ${blocked} == true ]]; then
		part SEC-1 oracle BLOCKED "start probe pods in tenant-bravo and e2e-clients" "a probe pod did not run (see commands)"
	else
		# Service IPs, not names: a refused connection must not be a DNS
		# failure (bravo's pods may resolve, e2e-clients may too; neither
		# is what is tested).
		for src in tenant-bravo/sec1-bravo-debug e2e-clients/sec1-client; do
			ns=${src%%/*}
			pod=${src##*/}
			probe_http "${ns}" "${pod}" "http://${alpha_ip}:8080/health"
			[[ ${PROBE_CODE} == 000 && ${RC} != 0 ]] || ok=false
			obs="${obs}${src} -> headscale.tenant-alpha:8080/health: HTTP ${PROBE_CODE} (curl exit ${RC}); "
			probe_http "${ns}" "${pod}" "http://${alpha_ip}:9090/metrics"
			[[ ${PROBE_CODE} == 000 && ${RC} != 0 ]] || ok=false
			obs="${obs}${src} -> headscale.tenant-alpha:9090/metrics: HTTP ${PROBE_CODE} (curl exit ${RC}); "
			probe_http "${ns}" "${pod}" "http://${verify_ip}:8081/verify" post
			[[ ${PROBE_CODE} == 000 && ${RC} != 0 ]] || ok=false
			obs="${obs}${src} -> controlplane-verify:8081/verify: HTTP ${PROBE_CODE} (curl exit ${RC}); "
		done
		part SEC-1 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
			"from tenant-bravo/sec1-bravo-debug (bravo headscale labels) and e2e-clients/sec1-client: connect to tenant-alpha headscale ${alpha_ip}:8080 and :9090 and controlplane-verify ${verify_ip}:8081; every connection must fail" \
			"${obs}"
	fi

	SECTION=SEC-1.negativeControl
	ok=true
	obs=""
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- \
		curl -sS -o /dev/null -w '%{http_code}' --connect-timeout 5 --max-time 8 "http://${alpha_ip}:9090/metrics"
	local tcode
	tcode=$(tr -dc '0-9' <"${OUT}" | tail -c 3)
	[[ ${tcode} == 200 ]] || ok=false
	obs="e2e-harness/toolbox (metrics-scraper namespace) -> tenant-alpha:9090/metrics: HTTP ${tcode:-000}; "
	if probe_pod sec1-derper-twin controlplane-derp derper e2e.know-me.tools/role derper-twin; then
		probe_http controlplane-derp sec1-derper-twin "http://${verify_ip}:8081/verify" post
		[[ ${PROBE_CODE} != 000 ]] || ok=false
		obs="${obs}controlplane-derp/sec1-derper-twin (derper labels) -> controlplane-verify:8081/verify: HTTP ${PROBE_CODE} (any HTTP answer proves the connection is admitted)"
		part SEC-1 negativeControl "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
			"toolbox scrapes tenant-alpha :9090; a derper-labelled pod in controlplane-derp reaches the operator's :8081 in the same run" "${obs}"
	else
		part SEC-1 negativeControl BLOCKED "start a derper-labelled probe in controlplane-derp" "${obs}derper twin did not run"
	fi

	restore_sec1_pods
	restore_pop restore_sec1_pods
}

# ---------------------------------------------------------------------------
# SEC-2 Operator RBAC is confined to tenant namespaces (R6, B1).

# can_i NAMESPACE VERB RESOURCE [--subresource=X]: kubectl auth can-i as the
# operator ServiceAccount. Prints yes or no.
can_i() {
	local ns=$1
	shift
	run_cmd -- kubectl --context "${KCTX}" auth can-i "$@" -n "${ns}" --as "${SA_OPERATOR}"
	tr -d '[:space:]' <"${OUT}"
}

sec2() {
	local ok=true obs="" ns a check verb res sub
	SECTION=SEC-2.oracle
	# shellcheck disable=SC2086 # ${check} is a deliberate word list.
	for ns in kube-system default; do
		for check in "create secrets" "create deployments.apps" "create pods exec" "get secrets/headscale-admin"; do
			set -- ${check}
			verb=$1 res=$2 sub=${3:-}
			if [[ -n ${sub} ]]; then
				a=$(can_i "${ns}" "${verb}" "${res}" "--subresource=${sub}")
			else
				a=$(can_i "${ns}" "${verb}" "${res}")
			fi
			[[ ${a} == no ]] || ok=false
			obs="${obs}${ns}: can-i ${verb} ${res}${sub:+/${sub}} -> ${a}; "
		done
		# patch namespaces is granted cluster-wide by B1 and fenced by
		# admission (tenant-namespace-identity), which can-i does not
		# consult: the RBAC answer is recorded and a server-side dry-run
		# patch of the namespace's Pod Security label, as the operator,
		# is the check (stripping PSA is the B1 escalation).
		a=$(can_i "${ns}" patch "namespaces/${ns}")
		obs="${obs}${ns}: can-i patch namespaces/${ns} (RBAC only) -> ${a}; "
		run_cmd -- kubectl --context "${KCTX}" patch namespace "${ns}" --as "${SA_OPERATOR}" --dry-run=server --type merge \
			-p '{"metadata":{"labels":{"pod-security.kubernetes.io/enforce":"privileged"}}}'
		[[ ${RC} != 0 ]] || ok=false
		obs="${obs}${ns}: dry-run patch of the PSA label as the operator -> exit ${RC} ($(head -c 240 "${ERR}" | tr '\n' ' ')); "
	done
	run_cmd -- kubectl --context "${KCTX}" create rolebinding sec2-probe -n kube-system \
		--clusterrole=controlplane-tenant-workload --serviceaccount=controlplane-system:controlplane-operator \
		--as "${SA_OPERATOR}" --dry-run=server
	local by=none
	if ((RC != 0)); then
		if grep -q 'controlplane-operator-rolebinding-scope' "${ERR}"; then
			by=admission
		elif grep -qi 'forbidden' "${ERR}"; then
			by="RBAC (admission not reached)"
		else
			by="other error"
			ok=false
		fi
	else
		ok=false
	fi
	obs="${obs}kube-system: create RoleBinding -> controlplane-tenant-workload as the operator (dry-run=server): exit ${RC}, denied by ${by} ($(head -c 300 "${ERR}" | tr '\n' ' '))"
	part SEC-2 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"kubectl auth can-i --as ${SA_OPERATOR} in kube-system and default (create secrets, deployments, pods/exec; get secrets/headscale-admin); dry-run namespace PSA patch and RoleBinding creation as the operator" \
		"${obs}"

	SECTION=SEC-2.negativeControl
	ok=true
	obs=""
	for check in "create secrets" "get secrets/headscale-admin" "create deployments.apps" "create pods exec" \
		"update configmaps/headscale-config" "create networkpolicies.networking.k8s.io"; do
		# shellcheck disable=SC2086 # ${check} is a deliberate word list.
		set -- ${check}
		verb=$1 res=$2 sub=${3:-}
		if [[ -n ${sub} ]]; then
			a=$(can_i tenant-alpha "${verb}" "${res}" "--subresource=${sub}")
		else
			a=$(can_i tenant-alpha "${verb}" "${res}")
		fi
		[[ ${a} == yes ]] || ok=false
		obs="${obs}tenant-alpha: can-i ${verb} ${res}${sub:+/${sub}} -> ${a}; "
	done
	part SEC-2 negativeControl "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"the same can-i checks for the verbs the operator needs, in tenant-alpha" "${obs}"
}

# ---------------------------------------------------------------------------
# SEC-3 Tenant identity cannot be claimed by label (R8, H1, N7).

SEC3_BINDING=""

restore_sec3() {
	local rc=0
	if [[ -f ${WORK}/sec3-binding.json ]] && ! k get validatingadmissionpolicybinding "${SEC3_BINDING}" >/dev/null 2>&1; then
		run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/sec3-binding.json"
		((RC == 0)) || rc=1
	fi
	run_cmd --timeout 180 -- kubectl --context "${KCTX}" delete namespace evil --ignore-not-found --wait=true --timeout=150s
	((RC == 0)) || rc=1
	return "${rc}"
}

# label_evil: label namespace evil as alpha's (succeeds only while the
# namespace identity policy is not bound).
label_evil() {
	run_cmd -- kubectl --context "${KCTX}" label namespace evil tenancy.know-me.tools/tenant=alpha --overwrite
	((RC == 0))
}

sec3() {
	local ok=true obs="" denied1=no denied2=no
	SECTION=SEC-3.oracle
	SEC3_BINDING=$(k get validatingadmissionpolicybindings -o json 2>/dev/null |
		jq -r '.items[] | select(.spec.policyName == "tenant-namespace-identity") | .metadata.name' | head -n 1)
	if [[ -z ${SEC3_BINDING} ]]; then
		part SEC-3 oracle BLOCKED "find the binding of ValidatingAdmissionPolicy tenant-namespace-identity" "no binding found (review 6.4 H1 not deployed)"
	else
		restore_push restore_sec3
		run_cmd -- kubectl --context "${KCTX}" create namespace evil
		label_evil
		if ((RC != 0)) && grep -q 'tenant-namespace-identity' "${ERR}"; then denied1=yes; fi
		obs="cluster-admin: label namespace evil tenancy.know-me.tools/tenant=alpha -> exit ${RC}, denied by tenant-namespace-identity: ${denied1} ($(head -c 240 "${ERR}" | tr '\n' ' ')); "
		[[ ${denied1} == yes ]] || ok=false

		# With the namespace policy unbound, the route policy alone must
		# refuse a route in a namespace whose label claims alpha.
		k get validatingadmissionpolicybinding "${SEC3_BINDING}" -o json |
			jq 'del(.metadata.resourceVersion, .metadata.uid, .metadata.creationTimestamp, .metadata.generation, .metadata.managedFields, .status)' \
				>"${WORK}/sec3-binding.json"
		run_cmd -- kubectl --context "${KCTX}" delete validatingadmissionpolicybinding "${SEC3_BINDING}"
		if ((RC != 0)) || ! poll 60 3 label_evil; then
			part SEC-3 oracle BLOCKED "remove binding ${SEC3_BINDING}, then label evil as alpha" "${obs}namespace evil could not be labelled with the binding removed"
		else
			obs="${obs}binding ${SEC3_BINDING} removed: evil labelled tenant=alpha; "
			run_cmd -- kubectl --context "${KCTX}" apply -f "${E2E_DIR}/manifests/sec3-route.yaml"
			if ((RC != 0)) && grep -q 'tenant-route-hostnames' "${ERR}"; then denied2=yes; fi
			[[ ${denied2} == yes ]] || ok=false
			obs="${obs}HTTPRoute evil/sec3-squat (alpha.know-me.tools /ts2021 -> headscale): exit ${RC}, denied by tenant-route-hostnames: ${denied2} ($(head -c 300 "${ERR}" | tr '\n' ' ')); "
			part SEC-3 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
				"as cluster-admin label namespace evil tenant=alpha; then, with binding ${SEC3_BINDING} removed, create a /ts2021 HTTPRoute for alpha.know-me.tools in evil" "${obs}"
		fi
		local rrc=0
		restore_sec3 || rrc=1
		if ((rrc == 0)); then
			restore_pop restore_sec3
		else
			ok=false
			part SEC-3 oracle FAIL "restore binding ${SEC3_BINDING} and delete namespace evil" "${obs}RESTORE failed (left for the EXIT trap)"
		fi
	fi

	SECTION=SEC-3.negativeControl
	local route accepted
	run_cmd -- kubectl --context "${KCTX}" -n tenant-alpha get httproutes -o json
	route=$(jq -r '.items[0].metadata.name // ""' "${OUT}")
	accepted=$(jq -r '[.items[0].status.parents[]?.conditions[]? | select(.type == "Accepted" or .type == "ResolvedRefs") | "\(.type)=\(.status)"] | join(",")' "${OUT}")
	jq '.items[0] | del(.metadata.resourceVersion, .metadata.uid, .metadata.creationTimestamp, .metadata.generation, .metadata.managedFields, .status)' \
		"${OUT}" >"${WORK}/sec3-own-route.json"
	run_cmd -- kubectl --context "${KCTX}" apply --dry-run=server -f "${WORK}/sec3-own-route.json"
	local dry=${RC}
	part SEC-3 negativeControl \
		"$([[ -n ${route} && ${accepted} == *Accepted=True* && ${accepted} != *=False* && ${dry} == 0 ]] && echo PASS || echo FAIL)" \
		"the operator's HTTPRoute in tenant-alpha: status Accepted/ResolvedRefs, and a server-side dry-run re-apply passes the route policy" \
		"route ${route}: ${accepted}; dry-run apply exit ${dry} ($(head -c 200 "${ERR}" | tr '\n' ' '))"
}

# ---------------------------------------------------------------------------
# SEC-4 Debug endpoints are not exposed through CGNAT addressing (R9, L5).

sec4() {
	local ok=true obs="" list alpha_ip code
	SECTION=SEC-4.oracle
	run_cmd -- kubectl --context "${KCTX}" get nodes -o json
	list=$(jq -r '[.items[] | (.spec.podCIDRs[]?), (.status.addresses[] | select(.type == "InternalIP" or .type == "ExternalIP") | .address)] | join(",")' "${OUT}")
	run_cmd -- kubectl --context "${KCTX}" get servicecidrs -o json
	if ((RC == 0)) && [[ $(jq '[.items[].spec.cidrs[]] | length' "${OUT}") -gt 0 ]]; then
		list="${list},$(jq -r '[.items[].spec.cidrs[]] | join(",")' "${OUT}")"
	else
		run_cmd -- kubectl --context "${KCTX}" get svc -A -o json
		list="${list},$(jq -r '[.items[].spec.clusterIPs[]? | select(. != "None")] | join(",")' "${OUT}")"
	fi
	assert_run -- "${ASSERT}" outside -cidr "${CGNAT}" -prefixes "${list}"
	[[ ${RC} == 0 ]] || ok=false
	obs="pod CIDRs, node and Service addresses (${list}) vs ${CGNAT}: assert outside exit ${RC} $(cat "${OUT}" "${ERR}" | head -c 200 | tr '\n' ' '); "

	alpha_ip=$(svc_ip tenant-alpha headscale)
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- \
		curl -sS -o /dev/null -w '%{http_code}' --max-time 8 "http://${alpha_ip}:9090/debug/nodestore"
	code=$(tr -dc '0-9' <"${OUT}" | tail -c 3)
	[[ ${code} == 403 ]] || ok=false
	obs="${obs}toolbox GET tenant-alpha :9090/debug/nodestore -> HTTP ${code:-000} (expected 403)"
	part SEC-4 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"cluster pod/Service/node addressing outside ${CGNAT} (assert outside); GET /debug/nodestore on tenant-alpha :9090 from the toolbox" "${obs}"

	# Recorded against L5, never a verdict.
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- \
		curl -sS -o /dev/null -w '%{http_code}' --max-time 8 "http://${alpha_ip}:9090/debug/statsviz/"
	observe SEC-4 "/debug/statsviz reachability (recorded against L5)" \
		"toolbox (RFC1918 pod address) GET tenant-alpha :9090/debug/statsviz/ -> HTTP $(tr -dc '0-9' <"${OUT}" | tail -c 3)"
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- \
		curl -sS -o /dev/null -w '%{http_code}' --max-time 8 --cacert /etc/e2e-ca/ca.crt https://derp.know-me.tools/debug/
	observe SEC-4 "derper /debug/ from a pod (R9)" \
		"toolbox GET https://derp.know-me.tools/debug/ -> HTTP $(tr -dc '0-9' <"${OUT}" | tail -c 3) (403 expected from the tsweb loopback gate)"

	SECTION=SEC-4.negativeControl
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- \
		curl -sS -o /dev/null -w '%{http_code}' --max-time 8 "http://${alpha_ip}:9090/metrics"
	code=$(tr -dc '0-9' <"${OUT}" | tail -c 3)
	part SEC-4 negativeControl "$([[ ${code} == 200 ]] && echo PASS || echo FAIL)" \
		"toolbox GET tenant-alpha :9090/metrics (same port, same pod)" "HTTP ${code:-000}"
}

# ---------------------------------------------------------------------------
# SEC-5 Admin keys are not minted on database failure; replaced keys are
# expired (R12/R19, M3).

restore_sec5_postgres() {
	run_cmd -- kubectl --context "${KCTX}" -n controlplane-postgres scale statefulset postgres --replicas=1
	run_cmd --timeout 360 -- kubectl --context "${KCTX}" -n controlplane-postgres rollout status statefulset/postgres --timeout=300s
	((RC == 0))
}

# apikeys_json TENANT FILE: `headscale apikeys list -o json` into FILE.
apikeys_json() {
	hs_cli "$1" apikeys list -o json
	((RC == 0)) || return 1
	cp "${OUT}" "$2"
}

# key_ids FILE: sorted API key ids, comma-joined.
key_ids() { jq -r '[.[].id] | sort | join(",")' "$1" 2>/dev/null; }

# admin_annotations TENANT: annotations of Secret headscale-admin, then of
# the Tenant (JSON object; values are ids and flags, never key material).
admin_annotations() {
	k -n "tenant-$1" get secret headscale-admin -o json 2>/dev/null | jq -c '.metadata.annotations // {}'
	k get tenant "$1" -o json 2>/dev/null | jq -c '.metadata.annotations // {}'
}

pending_expire_cleared() {
	! admin_annotations alpha | grep -q 'tenancy.know-me.tools/admin-key-pending-expire'
}

alpha_key_rotated() {
	local v
	v=$(secret_value tenant-alpha headscale-admin api-key) || return 1
	[[ -n ${v} && ${v} != "${SEC5_OLD_KEY}" ]]
}

alpha_ready_and_listing() {
	tenant_ready alpha && apikeys_json alpha "${WORK}/sec5-keys-pg.json"
}

SEC5_OLD_KEY=""

sec5() {
	local ok=true obs="" old_id before after stored
	SECTION=SEC-5.negativeControl
	SEC5_OLD_KEY=$(secret_value tenant-alpha headscale-admin api-key) || SEC5_OLD_KEY=""
	register_secret "${SEC5_OLD_KEY}"
	old_id=$(admin_key_id "${SEC5_OLD_KEY}")
	if [[ -z ${old_id} ]] || ! apikeys_json alpha "${WORK}/sec5-keys-0.json"; then
		part SEC-5 negativeControl BLOCKED "read alpha's stored admin key and list its API keys" "stored key not in hskey-api shape or list failed"
		part SEC-5 oracle NOT_EXERCISED "postgres stop and forced revocation" "control blocked"
		return
	fi
	before=$(key_ids "${WORK}/sec5-keys-0.json")
	poke_tenant alpha
	sleep 20
	poke_tenant alpha
	sleep 20
	apikeys_json alpha "${WORK}/sec5-keys-1.json"
	after=$(key_ids "${WORK}/sec5-keys-1.json")
	stored=$(secret_value tenant-alpha headscale-admin api-key)
	part SEC-5 negativeControl "$([[ ${before} == "${after}" && ${stored} == "${SEC5_OLD_KEY}" ]] && echo PASS || echo FAIL)" \
		"Postgres up, valid stored key: two reconciles of alpha (annotation pokes 20s apart); API key list and stored key unchanged" \
		"key ids before [${before}], after [${after}]; stored key unchanged: $([[ ${stored} == "${SEC5_OLD_KEY}" ]] && echo yes || echo no)"
	unset stored

	# a) Postgres stopped for 30s: no mint.
	SECTION=SEC-5.oracle
	restore_push restore_sec5_postgres
	run_cmd -- kubectl --context "${KCTX}" -n controlplane-postgres scale statefulset postgres --replicas=0
	run_cmd --timeout 150 -- kubectl --context "${KCTX}" -n controlplane-postgres wait --for=delete pod/postgres-0 --timeout=120s
	poke_tenant alpha
	sleep 15
	poke_tenant alpha
	sleep 15
	obs="postgres scaled to 0 for 30s with two reconcile pokes; "
	if restore_sec5_postgres; then
		restore_pop restore_sec5_postgres
	else
		ok=false
		obs="${obs}RESTORE of postgres failed (left for the EXIT trap); "
	fi
	if ! poll 300 10 alpha_ready_and_listing; then
		part SEC-5 oracle BLOCKED "wait for alpha Ready and its key list after Postgres returned" "${obs}alpha did not recover within 300s"
		return
	fi
	after=$(key_ids "${WORK}/sec5-keys-pg.json")
	stored=$(secret_value tenant-alpha headscale-admin api-key)
	[[ ${after} == "${before}" && ${stored} == "${SEC5_OLD_KEY}" ]] || ok=false
	obs="${obs}after recovery key ids [${after}] (before [${before}]), stored key unchanged: $([[ ${stored} == "${SEC5_OLD_KEY}" ]] && echo yes || echo no); "
	unset stored

	# b) The stored key revoked in headscale: the operator mints a new key
	#    and expires the old one.
	local numeric new_key new_id ann
	numeric=$(jq -r --arg id "${old_id}" '.[] | select(.prefix | contains($id)) | .id' "${WORK}/sec5-keys-pg.json" | head -n 1)
	if [[ -z ${numeric} ]]; then
		part SEC-5 oracle FAIL "find the stored key in alpha's API key list" "${obs}stored key id ${old_id} not listed"
		return
	fi
	hs_cli alpha apikeys expire --id "${numeric}"
	obs="${obs}headscale apikeys expire --id ${numeric} (stored key ${old_id}) via the unix-socket CLI: exit ${RC}; "
	poke_tenant alpha
	if ! poll 240 10 alpha_key_rotated; then
		ok=false
		obs="${obs}no new admin key in Secret headscale-admin within 240s; "
	else
		new_key=$(secret_value tenant-alpha headscale-admin api-key)
		register_secret "${new_key}"
		ALPHA_ADMIN=${new_key}
		new_id=$(admin_key_id "${new_key}")
		poll 120 10 pending_expire_cleared || { ok=false; obs="${obs}admin-key-pending-expire still set after 120s; "; }
		ann=$(admin_annotations alpha | jq -rs 'add | ."tenancy.know-me.tools/admin-key-id" // ""')
		[[ ${ann} == "${new_id}" ]] || ok=false
		apikeys_json alpha "${WORK}/sec5-keys-2.json"
		local old_state new_state live
		old_state=$(jq -r --arg id "${old_id}" --argjson now "$(epoch)" '
			def exp: (.expiration // null) | if . == null then null
				else (sub("\\.[0-9]+"; "") | sub("\\+00:00$"; "Z") | try fromdateiso8601 catch null) end;
			[.[] | select(.prefix | contains($id))][0] | if . == null then "absent"
				elif (exp != null and exp <= $now) then "expired" else "live" end' "${WORK}/sec5-keys-2.json")
		new_state=$(jq -r --arg id "${new_id}" --argjson now "$(epoch)" '
			def exp: (.expiration // null) | if . == null then null
				else (sub("\\.[0-9]+"; "") | sub("\\+00:00$"; "Z") | try fromdateiso8601 catch null) end;
			[.[] | select(.prefix | contains($id))][0] | if . == null then "absent"
				elif (exp != null and exp <= $now) then "expired" else "live" end' "${WORK}/sec5-keys-2.json")
		live=$(jq -r --argjson now "$(epoch)" '
			def exp: (.expiration // null) | if . == null then null
				else (sub("\\.[0-9]+"; "") | sub("\\+00:00$"; "Z") | try fromdateiso8601 catch null) end;
			[.[] | select(exp == null or exp > $now)] | length' "${WORK}/sec5-keys-2.json")
		[[ ${old_state} == expired && ${new_state} == live && ${new_id} != "${old_id}" ]] || ok=false
		hs_api alpha "${new_key}" GET /api/v1/health
		local new_code=${API_CODE}
		hs_api alpha "${SEC5_OLD_KEY}" GET /api/v1/node
		local old_code=${API_CODE}
		[[ ${new_code} == 200 && ${old_code} == 401 ]] || ok=false
		obs="${obs}operator minted key ${new_id} (annotation admin-key-id ${ann:-unset}); old key ${old_id}: ${old_state}; new key: ${new_state}; non-expired keys listed: ${live}; new key GET /api/v1/health -> ${new_code}; old key GET /api/v1/node -> ${old_code}"
		unset new_key
	fi
	part SEC-5 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"stop Postgres 30s (StatefulSet scaled to 0) and compare alpha's API key list; then expire the stored key in headscale and check the operator mints a new key, records it and the old key is listed expired" \
		"${obs}"
	unset SEC5_OLD_KEY
	SEC5_OLD_KEY=""
}

# ---------------------------------------------------------------------------
# SEC-6 A /verify flood cannot deny service to other tenants (R14, H2, N1).

restore_sec6_flood() {
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness delete pod derpflood --ignore-not-found --wait=false
	return 0
}

# operator_restarts: "pod=restarts,..." for the operator pods, plus any
# OOMKilled last state.
operator_restarts() {
	k -n controlplane-system get pods -l app.kubernetes.io/name=controlplane-operator -o json 2>/dev/null |
		jq -r '[.items[] | "\(.metadata.name)=\([.status.containerStatuses[]?.restartCount] | add // 0)\(if any(.status.containerStatuses[]?; .lastState.terminated.reason == "OOMKilled") then ":OOMKilled" else "" end)"] | sort | join(",")'
}

# operator_rss_max: the largest process_resident_memory_bytes of any
# operator pod right now.
operator_rss_max() {
	local ip v max=0
	for ip in $(operator_pod_ips); do
		run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- \
			sh -c 'curl -sS --max-time 5 "$1" | grep "^process_resident_memory_bytes "' rss "http://${ip}:8080/metrics"
		v=$(awk '{printf "%.0f\n", $NF}' "${OUT}" | head -n 1)
		[[ ${v:-0} =~ ^[0-9]+$ ]] || v=0
		((v > max)) && max=${v}
	done
	echo "${max}"
}

sec6() {
	local ov0 rl0 ov1 rl1 obs="" ok=true
	SECTION=SEC-6.negativeControl
	ov0=$(verify_metric controlplane_verify_decisions_total 'reason="overloaded"')
	rl0=$(verify_metric controlplane_verify_decisions_total 'reason="rate_limited"')
	part SEC-6 negativeControl "$([[ ${ov0} == 0 && ${rl0} == 0 ]] && echo PASS || echo FAIL)" \
		"before the flood: controlplane_verify_decisions_total{reason=overloaded|rate_limited} summed over operator pods" \
		"overloaded ${ov0}, rate_limited ${rl0}"

	SECTION=SEC-6.oracle
	local limit limit_b r0 r1 max=0 rss samples=0 ping_rc=1 ping_out="" ip2 started
	limit=$(k -n controlplane-system get deploy controlplane-operator -o 'jsonpath={.spec.template.spec.containers[0].resources.limits.memory}')
	limit_b=$(mem_bytes "${limit}")
	r0=$(operator_restarts)
	ip2=$(client_ipv4 alpha-c2)
	restore_push restore_sec6_flood
	sed "s|__DERPFLOOD_IMAGE__|${DERPFLOOD_REF}|" "${E2E_DIR}/manifests/derpflood.yaml" >"${WORK}/derpflood.yaml"
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness delete pod derpflood --ignore-not-found --wait=true
	run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/derpflood.yaml"
	if ((RC != 0)); then
		part SEC-6 oracle BLOCKED "start the derpflood pod" "apply failed: $(head -c 200 "${ERR}" | tr '\n' ' ')"
		restore_sec6_flood
		restore_pop restore_sec6_flood
		return
	fi
	run_cmd --timeout 150 -- kubectl --context "${KCTX}" -n e2e-harness wait pod/derpflood \
		--for=jsonpath='{.status.phase}'=Running --timeout=120s
	started=$(epoch)
	local pinged=false
	while :; do
		rss=$(operator_rss_max)
		samples=$((samples + 1))
		((rss > max)) && max=${rss}
		if [[ ${pinged} == false ]]; then
			# Under the flood: DERP-only ping inside alpha.
			ts alpha-c1 ping --until-direct=false --c 5 --timeout 5s "${ip2}"
			ping_rc=${RC}
			ping_out=$(grep -m 2 '^pong' "${OUT}" | tr '\n' ' ')
			grep -q 'via DERP(know-me)' "${OUT}" || ping_rc=1
			pinged=true
		fi
		pod_done e2e-harness derpflood && break
		(($(epoch) - started >= 240)) && break
		sleep 3
	done
	save_log e2e-harness pod/derpflood derpflood.log
	sleep 3
	ov1=$(verify_metric controlplane_verify_decisions_total 'reason="overloaded"')
	rl1=$(verify_metric controlplane_verify_decisions_total 'reason="rate_limited"')
	r1=$(operator_restarts)
	local rose=no
	if perl -e 'exit(!($ARGV[1] > $ARGV[0] || $ARGV[3] > $ARGV[2]))' "${ov0}" "${ov1}" "${rl0}" "${rl1}"; then rose=yes; fi
	((limit_b > 0 && samples > 0 && max > 0 && max < limit_b)) || ok=false
	[[ ${r0} == "${r1}" && ${r1} != *OOMKilled* ]] || ok=false
	[[ ${rose} == yes && ${ping_rc} == 0 ]] || ok=false
	obs="derpflood summary: $(tail -n 1 "${RUN_DIR}/logs/derpflood.log" | head -c 400); operator RSS max ${max} bytes over ${samples} samples (limit ${limit} = ${limit_b}); restarts before [${r0}] after [${r1}]; overloaded ${ov0} -> ${ov1}, rate_limited ${rl0} -> ${rl1} (rose: ${rose}); alpha-c1 -> alpha-c2 DERP ping during the flood exit ${ping_rc}: ${ping_out}"
	part SEC-6 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"derpflood: 3 waves of 300 concurrent DERP connections with fresh unregistered keys from one pod; sample operator RSS per pod; restarts/OOMKilled; reason counters; DERP ping alpha-c1 -> alpha-c2 under the flood" \
		"${obs}"
	restore_sec6_flood
	restore_pop restore_sec6_flood
}

# ---------------------------------------------------------------------------
# SEC-7 Per-tenant Postgres connection limits and template isolation hold
# (R17/R18, H3, M2, M4).

restore_sec7() {
	local rc=0
	pg_admin_load || return 1
	pg_admin template1 'DROP TABLE IF EXISTS public.e2e_canary_sec7'
	((RC == 0)) || rc=1
	run_cmd --timeout 330 -- kubectl --context "${KCTX}" delete -f "${E2E_DIR}/manifests/sec7-canary-tenant.yaml" \
		-f "${E2E_DIR}/manifests/sec7-foreign-tenant.yaml" --ignore-not-found --wait=true --timeout=300s
	((RC == 0)) || rc=1
	pg_admin postgres 'DROP DATABASE IF EXISTS hs_sec7f'
	((RC == 0)) || rc=1
	pg_admin postgres 'DROP ROLE IF EXISTS hs_sec7f'
	((RC == 0)) || rc=1
	return "${rc}"
}

# connection_limit: k from the operator's --tenant-db-connection-limit
# (default 8, review 6.4 H3).
connection_limit() {
	local v
	v=$(k -n controlplane-system get deploy controlplane-operator -o json 2>/dev/null |
		jq -r '[.spec.template.spec.containers[0].args[]? | select(startswith("--tenant-db-connection-limit=")) | sub("^--tenant-db-connection-limit="; "")][0] // ""')
	[[ ${v} =~ ^[0-9]+$ ]] || v=8
	echo "${v}"
}

hs_sec7c_exists() {
	pg_admin postgres "select count(*) from pg_database where datname = 'hs_sec7c'"
	[[ $(tr -d '[:space:]' <"${OUT}") == 1 ]]
}

sec7f_refused() {
	[[ $(condition_reason sec7f DatabaseReady) == False/DatabaseRefused ]]
}

# The in-pod script of the connection-limit check. Lines 1 and 2 of the
# exec's stdin are the tenant and admin passwords; sh reads them and runs
# the rest of stdin (this script) with `sh -s`, so no password is on argv.
sec7_connlimit_script() {
	cat <<'SCRIPT'
role=$1 db=$2 admin=$3 n=$4
i=0
while [ "$i" -lt "$n" ]; do
	PGPASSWORD=$TP psql -h 127.0.0.1 -U "$role" -d "$db" -tAc 'select pg_sleep(25)' </dev/null >/dev/null 2>"/tmp/e2e-hold-$i.err" &
	i=$((i + 1))
done
sleep 6
held=$(PGPASSWORD=$AP psql -h 127.0.0.1 -U "$admin" -d postgres -tAc "select count(*) from pg_stat_activity where usename = '$role'" </dev/null)
echo "__HELD__=$held"
PGPASSWORD=$TP psql -h 127.0.0.1 -U "$role" -d "$db" -tAc 'select 1' </dev/null >/dev/null 2>/tmp/e2e-extra.err
echo "__EXTRA_RC__=$?"
echo "__EXTRA_ERR__=$(tr '\n' ' ' </tmp/e2e-extra.err)"
wait
fails=0
i=0
while [ "$i" -lt "$n" ]; do
	if [ -s "/tmp/e2e-hold-$i.err" ]; then
		fails=$((fails + 1))
		echo "__HOLD_ERR__=$(tr '\n' ' ' <"/tmp/e2e-hold-$i.err")"
	fi
	i=$((i + 1))
done
echo "__HOLD_FAILS__=$fails"
rm -f /tmp/e2e-hold-*.err /tmp/e2e-extra.err
SCRIPT
}

# The foreign-database fixture. The role's password is generated by the
# server and never leaves it; the comment carries a random foreign UID.
sec7_sql_create_role() {
	cat <<'SQL'
DO $$ BEGIN EXECUTE format('CREATE ROLE hs_sec7f LOGIN PASSWORD %L', md5(random()::text)); END $$;
SQL
}

sec7_sql_foreign_comment() {
	cat <<'SQL'
DO $$ BEGIN EXECUTE format('COMMENT ON DATABASE hs_sec7f IS %L', 'tenancy.know-me.tools/tenant-uid=' || gen_random_uuid()); END $$;
SQL
}

sec7() {
	local ok=true obs="" ctl_ok=true ctl_obs="" kk role dbname pass existing need held extra_rc extra_err hold_fails
	SECTION=SEC-7.oracle
	if ! pg_admin_load; then
		part SEC-7 oracle BLOCKED "read the Postgres superuser Secret" "unreadable"
		part SEC-7 negativeControl NOT_EXERCISED "k-th session, admin on postgres" "oracle blocked"
		return
	fi
	restore_push restore_sec7
	kk=$(connection_limit)
	role=$(secret_value tenant-alpha headscale-db HEADSCALE_DATABASE_POSTGRES_USER)
	dbname=$(secret_value tenant-alpha headscale-db HEADSCALE_DATABASE_POSTGRES_NAME)
	pass=$(secret_value tenant-alpha headscale-db HEADSCALE_DATABASE_POSTGRES_PASS)
	register_secret "${pass}"
	if [[ ! ${role} =~ ^hs_[a-z0-9_]+$ || ! ${dbname} =~ ^hs_[a-z0-9_]+$ ]]; then
		part SEC-7 oracle BLOCKED "read alpha's database role and name" "role '${role}', database '${dbname}' unexpected"
		part SEC-7 negativeControl NOT_EXERCISED "k-th session" "oracle blocked"
		unset pass
		return
	fi

	# 1) Connection limit: hold up to k sessions as alpha's role, then one more.
	pg_admin postgres "select count(*) from pg_stat_activity where usename = '${role}'"
	existing=$(tr -d '[:space:]' <"${OUT}")
	[[ ${existing} =~ ^[0-9]+$ ]] || existing=0
	need=$((kk - existing))
	if ((need < 1)); then
		ctl_ok=blocked
		ctl_obs="alpha's headscale already holds ${existing} of ${kk} sessions; the k-th session cannot be opened by the harness; "
		need=1
	fi
	local in="${WORK}/sec7-in-${RANDOM}"
	(
		umask 077
		printf '%s\n%s\n' "${pass}" "${PG_ADMIN_PASS}"
		sec7_connlimit_script
	) >"${in}"
	run_cmd --stdin "${in}" --timeout 120 -- kubectl --context "${KCTX}" -n controlplane-postgres exec -i postgres-0 -c postgres -- \
		sh -c 'IFS= read -r TP; IFS= read -r AP; export TP AP; exec sh -s -- "$@"' sec7-connlimit \
		"${role}" "${dbname}" "${PG_ADMIN_USER}" "${need}"
	rm -f "${in}"
	unset pass
	held=$(sed -n 's/^__HELD__=//p' "${OUT}" | tr -d '[:space:]')
	extra_rc=$(sed -n 's/^__EXTRA_RC__=//p' "${OUT}")
	extra_err=$(sed -n 's/^__EXTRA_ERR__=//p' "${OUT}" | head -c 300)
	hold_fails=$(sed -n 's/^__HOLD_FAILS__=//p' "${OUT}")
	local limit_hit=no
	if [[ ${extra_rc} != 0 ]] && grep -q 'too many connections for role' <<<"${extra_err}"; then limit_hit=yes; fi
	if [[ ${limit_hit} == no ]]; then
		ok=false
		[[ ${held} != "${kk}" ]] && ok=inconclusive
	fi
	obs="k=${kk} (operator --tenant-db-connection-limit); ${existing} sessions of ${role} before; harness held ${need} (failed ${hold_fails:-?}); sessions of ${role} while held: ${held}; (k+1)th session exit ${extra_rc}, 53300 'too many connections for role': ${limit_hit} (${extra_err}); "
	if [[ ${ctl_ok} != blocked ]]; then
		[[ ${held} == "${kk}" ]] || ctl_ok=false
		ctl_obs="${ctl_obs}${held} concurrent sessions of ${role} existed (the k-th succeeded: $([[ ${held} == "${kk}" ]] && echo yes || echo no)); "
	fi
	if tenant_ready bravo; then
		hs_api bravo "${BRAVO_ADMIN}" GET /api/v1/health
	else
		API_CODE=not-ready
	fi
	[[ ${API_CODE} == 200 ]] || ok=false
	obs="${obs}bravo Ready and /api/v1/health -> ${API_CODE}; "

	# 2) alpha's role on the maintenance database.
	pass=$(secret_value tenant-alpha headscale-db HEADSCALE_DATABASE_POSTGRES_PASS)
	psql_sql "${role}" postgres "${pass}" 'select 1'
	unset pass
	local pg_denied=no
	if ((RC != 0)) && grep -qi 'permission denied for database' "${ERR}"; then pg_denied=yes; fi
	[[ ${pg_denied} == yes ]] || ok=false
	obs="${obs}${role} -> database postgres: exit ${RC}, 42501 permission denied: ${pg_denied}; "

	# 3) template1 canary: absent from every tenant database, including one
	#    created after it was planted.
	pg_admin template1 'CREATE TABLE IF NOT EXISTS public.e2e_canary_sec7 (id int)'
	local planted=${RC} db v absent=true
	run_cmd -- kubectl --context "${KCTX}" apply -f "${E2E_DIR}/manifests/sec7-canary-tenant.yaml"
	if ((planted != 0)) || ! poll 300 5 hs_sec7c_exists; then
		ok=false
		obs="${obs}canary planted exit ${planted}; hs_sec7c not created within 300s (H3 capacity refusal or provisioning failure: $(condition_reason sec7c DatabaseReady)); "
	else
		for db in hs_alpha hs_bravo hs_sec7c; do
			pg_admin "${db}" "select coalesce(to_regclass('public.e2e_canary_sec7')::text, 'absent')"
			v=$(tr -d '[:space:]' <"${OUT}")
			[[ ${RC} == 0 && ${v} == absent ]] || absent=false
			obs="${obs}${db}: canary ${v:-?} (exit ${RC}); "
		done
		[[ ${absent} == true ]] || ok=false
	fi
	pg_admin template1 'DROP TABLE IF EXISTS public.e2e_canary_sec7'

	# 4) A foreign tenant-uid database: DatabaseRefused, role untouched.
	local create_role comment before after refused=no
	create_role=$(sec7_sql_create_role)
	comment=$(sec7_sql_foreign_comment)
	pg_admin postgres "${create_role}"
	local r1=${RC}
	pg_admin postgres 'CREATE DATABASE hs_sec7f'
	local r2=${RC}
	pg_admin postgres "${comment}"
	local r3=${RC}
	pg_admin postgres "select md5(rolpassword) || ':' || rolconnlimit from pg_authid where rolname = 'hs_sec7f'"
	before=$(tr -d '[:space:]' <"${OUT}")
	if ((r1 != 0 || r2 != 0 || r3 != 0)) || [[ -z ${before} ]]; then
		ok=false
		obs="${obs}foreign database fixture failed (role ${r1}, database ${r2}, comment ${r3}); "
	else
		run_cmd -- kubectl --context "${KCTX}" apply -f "${E2E_DIR}/manifests/sec7-foreign-tenant.yaml"
		poll 300 5 sec7f_refused && refused=yes
		pg_admin postgres "select md5(rolpassword) || ':' || rolconnlimit from pg_authid where rolname = 'hs_sec7f'"
		after=$(tr -d '[:space:]' <"${OUT}")
		[[ ${refused} == yes && ${before} == "${after}" ]] || ok=false
		obs="${obs}Tenant sec7f over a foreign-uid hs_sec7f: DatabaseReady $(condition_reason sec7f DatabaseReady) (refused: ${refused}); role password verifier and connection limit unchanged: $([[ ${before} == "${after}" ]] && echo yes || echo no)"
		run_cmd --timeout 330 -- kubectl --context "${KCTX}" delete -f "${E2E_DIR}/manifests/sec7-foreign-tenant.yaml" --wait=true --timeout=300s
		pg_admin postgres "select count(*) from pg_database where datname = 'hs_sec7f'"
		observe SEC-7 "foreign database after deleting the refused Tenant" \
			"hs_sec7f still exists after Tenant sec7f was deleted: $([[ $(tr -d '[:space:]' <"${OUT}") == 1 ]] && echo yes || echo 'no (the operator dropped a database it did not own)')"
	fi

	local v_ok
	case ${ok} in
	true) v_ok=PASS ;;
	inconclusive) v_ok=BLOCKED ;;
	*) v_ok=FAIL ;;
	esac
	part SEC-7 oracle "${v_ok}" \
		"as alpha's role open k sessions then one more; bravo Ready; alpha's role on database postgres; template1 canary vs hs_alpha, hs_bravo and a tenant created afterwards; Tenant over a foreign tenant-uid database" \
		"${obs}"

	SECTION=SEC-7.negativeControl
	psql_sql "${PG_ADMIN_USER}" postgres "${PG_ADMIN_PASS}" 'select current_user'
	local admin_rc=${RC}
	[[ ${admin_rc} == 0 ]] || ctl_ok=false
	ctl_obs="${ctl_obs}admin role -> database postgres: exit ${admin_rc}"
	case ${ctl_ok} in
	true) v_ok=PASS ;;
	blocked) v_ok=BLOCKED ;;
	*) v_ok=FAIL ;;
	esac
	part SEC-7 negativeControl "${v_ok}" "the k-th concurrent session of alpha's role succeeds; the admin role connects to postgres" "${ctl_obs}"

	if restore_sec7; then
		restore_pop restore_sec7
	else
		observe SEC-7 "cleanup" "restore_sec7 failed; left for the EXIT trap"
	fi
}

# ---------------------------------------------------------------------------
# SEC-8 Evidence contains no credential material (R10/R21, M6, N5). The
# in-run part scans the raw Tenant status and events (before redaction) and
# proves the scanner with planted files; finish() redacts and scans the run
# folder itself and turns this record FAIL on any hit
# (sec8_finish_scan_failed).

sec8() {
	local raw="${WORK}/sec8-raw" hits rc
	SECTION=SEC-8.oracle
	register_cluster_secrets
	mkdir -p "${raw}"
	run_cmd --sensitive -- kubectl --context "${KCTX}" get tenants -o json
	jq '[.items[] | {name: .metadata.name, status: .status, annotations: .metadata.annotations}]' "${OUT}" >"${raw}/tenants-status.json"
	run_cmd --sensitive -- kubectl --context "${KCTX}" get events -A -o json
	jq '[.items[] | select(.metadata.namespace == "controlplane-system" or (.metadata.namespace | startswith("tenant-")))]' \
		"${OUT}" >"${raw}/events.json"
	local n_ev
	n_ev=$(jq length "${raw}/events.json")
	hits=$(evidence_scan "${raw}")
	rc=$?
	local v=PASS
	case ${rc} in 0) ;; 1) v=FAIL ;; *) v=BLOCKED ;; esac
	part SEC-8 oracle "${v}" \
		"scan the unredacted Tenant status/annotations and controlplane-system + tenant-* events (${n_ev} events) for every registered secret (plain and base64) and hskey-shaped strings; the run folder is redacted and scanned again at exit (evidenceScan), and any hit there turns this record FAIL" \
		"scan exit ${rc}; sources with credential material: [$(printf '%s' "${hits}" | sed "s|${raw}/||g" | tr '\n' ' ')]"
	rm -rf "${raw}"

	SECTION=SEC-8.negativeControl
	local scratch="${WORK}/sec8-scratch" canary fakekey
	mkdir -p "${scratch}"
	canary="e2e-canary-$(od -An -N12 -tx1 /dev/urandom | tr -d ' \n')"
	register_secret "${canary}"
	fakekey="hskey-auth-$(od -An -N6 -tx1 /dev/urandom | tr -d ' \n')-$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')"
	(
		umask 077
		printf 'log line with %s inside\n' "${canary}" >"${scratch}/plain.txt"
		printf '{"data":{"k":"%s"}}\n' "$(printf '%s' "${canary}" | base64 | tr -d '\n')" >"${scratch}/base64.json"
		printf 'key=%s\n' "${fakekey}" >"${scratch}/hskey.txt"
		printf 'hskey-api-0123456789ab is a display prefix, not a credential\n' >"${scratch}/clean.txt"
	)
	unset canary fakekey
	hits=$(evidence_scan "${scratch}")
	rc=$?
	local found expected="base64.json,hskey.txt,plain.txt"
	found=$(printf '%s\n' "${hits}" | sed "s|${scratch}/||" | grep -v '^$' | sort | paste -sd, -)
	part SEC-8 negativeControl "$([[ ${rc} == 1 && ${found} == "${expected}" ]] && echo PASS || echo FAIL)" \
		"evidence_scan over a scratch directory with a planted registered canary (plain and base64), a synthetic hskey-shaped string and a clean file holding only a display prefix" \
		"scan exit ${rc} (expected 1); flagged [${found}] (expected [${expected}])"
	rm -rf "${scratch}"
}

# sec8_finish_scan_failed HITS: the run-folder scan in finish() found
# credential material; the SEC-8 record (if it ran) becomes FAIL.
sec8_finish_scan_failed() {
	local f="${RUN_DIR}/scenarios/SEC-8.json"
	[[ -f $f ]] || return 0
	jq --arg hits "$1" '.verdict = "FAIL" | .oracle.verdict = "FAIL"
		| .oracle.observed += "; exit scan of the run folder found credential material in: " + ($hits | gsub("\n"; " "))' \
		"$f" >"$f.tmp" && mv "$f.tmp" "$f"
}
