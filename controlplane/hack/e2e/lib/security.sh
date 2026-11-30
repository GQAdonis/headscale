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
#
# Re-review 6.6 (.agent-team/findings/security/rereview-6.6.md): SEC-1
# liveness and curl-exit checks (NM3), SEC-2 attribution and the tenant
# PSA dry-run (NB1, NM3), SEC-5 single-database outage and forged stored
# key (NH1, NM4), SEC-6 multi-source flood, fresh client and raised-limit
# phase with per-pod deltas (NM5, NL4), SEC-7 idempotent restore (real
# deletion through the operator since lifecycle-acceptance; NB2) and canary
# labelling (NL5).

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

# curl_refused_at_connect: after probe_http, true only when curl itself ran
# and failed to connect: exit 7 (refused) or 28 (timed out), no HTTP code,
# and curl's own "curl: (7)"/"curl: (28)" line on stderr (re-review 6.6,
# NM3). A failed kubectl exec exits 1 with kubectl's error, a missing curl
# 126/127, and neither passes.
curl_refused_at_connect() {
	[[ ${PROBE_CODE} == 000 ]] || return 1
	case ${RC} in
	7 | 28) grep -q "^curl: (${RC})" "${ERR}" ;;
	*) return 1 ;;
	esac
}

# curl_line: curl's own error line from the last command's stderr, if any.
curl_line() { grep -m1 '^curl:' "${ERR}" 2>/dev/null | head -c 120 || true; }

# probe_alive NAMESPACE POD URL [CURL_ARGS...]: prove that exec and curl
# work in POD and that its policy admits a connection to URL (a target the
# pod is allowed to reach). Passes on any HTTP answer, or on a curl error
# that happens after the TCP connection (curl's own "curl: (N)" line, N not
# 6 resolve, 7 refused or 28 timeout). Sets PROBE_CODE and RC.
probe_alive() {
	local ns=$1 pod=$2 url=$3
	shift 3
	run_cmd --timeout 30 -- kubectl --context "${KCTX}" -n "${ns}" exec "${pod}" -- \
		curl -sS -o /dev/null -w '%{http_code}' --connect-timeout 5 --max-time 8 "$@" "${url}"
	PROBE_CODE=$(tr -dc '0-9' <"${OUT}" | tail -c 3)
	[[ -n ${PROBE_CODE} ]] || PROBE_CODE=000
	[[ ${PROBE_CODE} != 000 ]] && return 0
	case ${RC} in
	0 | 6 | 7 | 28 | 124 | 126 | 127) return 1 ;;
	*) grep -q "^curl: (${RC})" "${ERR}" ;;
	esac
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
	local pg_ip alive=true alive_obs="" target
	pg_ip=$(svc_ip controlplane-postgres postgres)
	# Service postgres is headless (clusterIP None, the StatefulSet's
	# governing Service): use its endpoint, the address tenants reach.
	if [[ ${pg_ip} == None ]]; then
		pg_ip=$(k -n controlplane-postgres get endpointslices -l kubernetes.io/service-name=postgres \
			-o 'jsonpath={.items[0].endpoints[0].addresses[0]}' 2>/dev/null)
	fi
	[[ -n ${GATEWAY_IP:-} ]] || GATEWAY_IP=$(svc_ip envoy-gateway-system envoy-tenants)
	if [[ ${blocked} == true ]]; then
		part SEC-1 oracle BLOCKED "start probe pods in tenant-bravo and e2e-clients" "a probe pod did not run (see commands)"
	elif [[ -z ${pg_ip} || -z ${GATEWAY_IP:-} ]]; then
		part SEC-1 oracle BLOCKED "resolve the liveness targets" "controlplane-postgres/postgres '${pg_ip}', Gateway '${GATEWAY_IP:-}'"
	else
		# Liveness first (NM3): each probe pod must make a connection its
		# policies allow, so a broken exec or curl cannot pass as "blocked".
		# bravo's headscale labels admit it to Postgres :5432 (Postgres
		# closes on the HTTP bytes: curl (52), after the connection);
		# e2e-clients has no egress policy and reaches the Gateway as every
		# client does.
		probe_alive tenant-bravo sec1-bravo-debug "http://${pg_ip}:5432/" || alive=false
		alive_obs="liveness tenant-bravo/sec1-bravo-debug -> postgres ${pg_ip}:5432: HTTP ${PROBE_CODE} (curl exit ${RC}: $(curl_line)); "
		probe_alive e2e-clients sec1-client "https://alpha.know-me.tools/health" -k \
			--resolve "alpha.know-me.tools:443:${GATEWAY_IP}" || alive=false
		alive_obs="${alive_obs}liveness e2e-clients/sec1-client -> Gateway ${GATEWAY_IP} alpha.know-me.tools/health: HTTP ${PROBE_CODE} (curl exit ${RC}); "
	fi
	if [[ ${blocked} == false && -n ${alive_obs} && ${alive} == false ]]; then
		part SEC-1 oracle BLOCKED "prove each probe pod can exec curl and connect to a target its policy allows" "${alive_obs}"
	elif [[ ${blocked} == false && -n ${alive_obs} ]]; then
		obs=${alive_obs}
		# Service IPs, not names: a refused connection must not be a DNS
		# failure (bravo's pods may resolve, e2e-clients may too; neither
		# is what is tested). Only curl's own connect failure (exit 7 or
		# 28 with its "curl: (N)" line) counts as blocked (NM3).
		for src in tenant-bravo/sec1-bravo-debug e2e-clients/sec1-client; do
			ns=${src%%/*}
			pod=${src##*/}
			for target in "${alpha_ip}:8080/health" "${alpha_ip}:9090/metrics" "${verify_ip}:8081/verify"; do
				if [[ ${target} == *:8081/* ]]; then
					probe_http "${ns}" "${pod}" "http://${target}" post
				else
					probe_http "${ns}" "${pod}" "http://${target}"
				fi
				curl_refused_at_connect || ok=false
				obs="${obs}${src} -> ${target}: HTTP ${PROBE_CODE} (curl exit ${RC}: $(curl_line)); "
			done
		done
		part SEC-1 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
			"after a liveness connection from each probe pod (bravo-labelled pod -> Postgres :5432, e2e-clients pod -> Gateway), from tenant-bravo/sec1-bravo-debug (bravo headscale labels) and e2e-clients/sec1-client: connect to tenant-alpha headscale ${alpha_ip}:8080 and :9090 and controlplane-verify ${verify_ip}:8081; each must fail at connect (curl exit 7 or 28 with its curl: line)" \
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
		# Only a refusal by tenant-namespace-identity counts (NM3).
		run_cmd -- kubectl --context "${KCTX}" patch namespace "${ns}" --as "${SA_OPERATOR}" --dry-run=server --type merge \
			-p '{"metadata":{"labels":{"pod-security.kubernetes.io/enforce":"privileged"}}}'
		((RC != 0)) && grep -q 'tenant-namespace-identity' "${ERR}" || ok=false
		obs="${obs}${ns}: dry-run patch of the PSA label as the operator -> exit ${RC} ($(head -c 240 "${ERR}" | tr '\n' ' ')); "
	done
	# NB1: the operator may patch tenant namespaces, but never to a weaker
	# Pod Security level (privileged would let its Deployment writes run a
	# privileged hostPath pod). Refused by tenant-namespace-identity.
	run_cmd -- kubectl --context "${KCTX}" patch namespace tenant-alpha --as "${SA_OPERATOR}" --dry-run=server --type merge \
		-p '{"metadata":{"labels":{"pod-security.kubernetes.io/enforce":"privileged"}}}'
	((RC != 0)) && grep -q 'tenant-namespace-identity' "${ERR}" || ok=false
	obs="${obs}tenant-alpha: dry-run patch enforce=privileged as the operator -> exit ${RC} ($(head -c 240 "${ERR}" | tr '\n' ' ')); "
	# The operator's ClusterRole grants rolebindings create (B1), so RBAC
	# admits this and only controlplane-operator-rolebinding-scope may
	# refuse it (NM3): any other refusal means the check did not run.
	run_cmd -- kubectl --context "${KCTX}" create rolebinding sec2-probe -n kube-system \
		--clusterrole=controlplane-tenant-workload --serviceaccount=controlplane-system:controlplane-operator \
		--as "${SA_OPERATOR}" --dry-run=server
	local by=none
	if ((RC != 0)); then
		if grep -q 'controlplane-operator-rolebinding-scope' "${ERR}"; then
			by=admission
		elif grep -qi 'forbidden' "${ERR}"; then
			by="RBAC or other admission (not the scope policy)"
			ok=false
		else
			by="other error"
			ok=false
		fi
	else
		ok=false
	fi
	obs="${obs}kube-system: create RoleBinding -> controlplane-tenant-workload as the operator (dry-run=server): exit ${RC}, denied by ${by} ($(head -c 300 "${ERR}" | tr '\n' ' '))"
	part SEC-2 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"kubectl auth can-i --as ${SA_OPERATOR} in kube-system and default (create secrets, deployments, pods/exec; get secrets/headscale-admin); dry-run namespace PSA patches as the operator in kube-system, default and tenant-alpha (enforce=privileged) refused by tenant-namespace-identity; dry-run RoleBinding in kube-system refused by controlplane-operator-rolebinding-scope" \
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
	# The PSA refusal is specific: a patch keeping restricted/latest passes.
	run_cmd -- kubectl --context "${KCTX}" patch namespace tenant-alpha --as "${SA_OPERATOR}" --dry-run=server --type merge \
		-p '{"metadata":{"labels":{"pod-security.kubernetes.io/enforce":"restricted","pod-security.kubernetes.io/enforce-version":"latest","e2e.know-me.tools/sec2":"probe"}}}'
	((RC == 0)) || ok=false
	obs="${obs}tenant-alpha: dry-run patch keeping enforce=restricted as the operator -> exit ${RC} ($(head -c 200 "${ERR}" | tr '\n' ' ')); "
	part SEC-2 negativeControl "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"the same can-i checks for the verbs the operator needs, in tenant-alpha; a dry-run tenant-alpha patch keeping Pod Security restricted as the operator is admitted" "${obs}"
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

# restore_sec5_db: let hs_alpha accept connections again. Idempotent
# (ALLOW_CONNECTIONS true on a database that already allows them is a
# no-op); the operator never changes datallowconn (pgprovision
# ensureDatabase), so only this harness can leave it false.
restore_sec5_db() {
	pg_admin_load || return 1
	pg_admin postgres "ALTER DATABASE hs_alpha ALLOW_CONNECTIONS true"
	((RC == 0)) || return 1
	pg_admin postgres "SELECT datallowconn FROM pg_catalog.pg_database WHERE datname = 'hs_alpha'"
	[[ $(tr -d '[:space:]' <"${OUT}") == t ]]
}

# restore_sec5_secret: put alpha's original admin key back if the forged
# one is still stored (only when the operator never replaced it).
SEC5_FORGED=""
restore_sec5_secret() {
	local cur
	[[ -n ${SEC5_FORGED} ]] || return 0
	cur=$(secret_value tenant-alpha headscale-admin api-key) || return 1
	[[ ${cur} == "${SEC5_FORGED}" ]] || return 0
	sec5_write_key "${SEC5_OLD_KEY}"
}

# sec5_write_key VALUE: overwrite data.api-key of tenant-alpha's
# headscale-admin (patch through a 0600 file, never argv).
sec5_write_key() {
	local f="${WORK}/sec5-patch-${RANDOM}${RANDOM}.json"
	(umask 077 && jq -cn --arg v "$(printf '%s' "$1" | base64 | tr -d '\n')" '{data: {"api-key": $v}}' >"${f}")
	run_cmd -- kubectl --context "${KCTX}" -n tenant-alpha patch secret headscale-admin --type merge --patch-file "${f}"
	rm -f "${f}"
	((RC == 0))
}

# sec5_admin_condition_seen FILE: append alpha's AdminKeyReady to FILE;
# true once it reads False/InstanceUnreachable.
sec5_admin_condition_seen() {
	local c
	c=$(condition_reason alpha AdminKeyReady)
	printf '%s %s\n' "$(epoch)" "${c:-none}" >>"$1"
	[[ ${c} == False/InstanceUnreachable ]]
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
	[[ -n ${v} && ${v} != "${SEC5_OLD_KEY}" && ${v} != "${SEC5_FORGED}" ]]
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
		part SEC-5 oracle NOT_EXERCISED "hs_alpha outage and forged stored key" "control blocked"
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

	# a) Only alpha's database made unavailable (re-review 6.6, NH1): the
	#    operator's admin connection (maintenance database) keeps working,
	#    so DatabaseReady stays True and the admin-key stage really runs
	#    against an instance whose database is gone. headscale answers 401
	#    to authenticated calls then; the operator must report
	#    AdminKeyReady=False/InstanceUnreachable and mint nothing. Observed
	#    within ~25s per poke: after 3 failed readiness probes (30s) the pod
	#    goes NotReady and InstanceReady fails before the admin-key stage.
	SECTION=SEC-5.oracle
	local seen1=no seen2=no bravo_ok=yes
	if ! pg_admin_load; then
		part SEC-5 oracle BLOCKED "read the Postgres superuser credentials" "secret controlplane-postgres/postgres-superuser unreadable"
		return
	fi
	restore_push restore_sec5_db
	pg_admin postgres "ALTER DATABASE hs_alpha ALLOW_CONNECTIONS false"
	obs="ALTER DATABASE hs_alpha ALLOW_CONNECTIONS false: exit ${RC}; "
	pg_admin postgres "SELECT count(pg_catalog.pg_terminate_backend(pid)) FROM pg_catalog.pg_stat_activity WHERE datname = 'hs_alpha'"
	obs="${obs}terminated $(tr -d '[:space:]' <"${OUT}") hs_alpha sessions (exit ${RC}); "
	: >"${WORK}/sec5-cond.log"
	poke_tenant alpha
	poll 12 2 sec5_admin_condition_seen "${WORK}/sec5-cond.log" && seen1=yes
	poke_tenant alpha
	sleep 2
	poll 10 2 sec5_admin_condition_seen "${WORK}/sec5-cond.log" && seen2=yes
	tenant_ready bravo || bravo_ok=no
	[[ ${seen1} == yes && ${seen2} == yes ]] || ok=false
	obs="${obs}AdminKeyReady False/InstanceUnreachable after poke 1: ${seen1}, after poke 2: ${seen2} (the reason after poke 2 may be carried from an earlier reconcile; failed reconciles also requeue with backoff throughout; samples: $(tr '\n' ';' <"${WORK}/sec5-cond.log")); bravo Ready during alpha's outage: ${bravo_ok}; "
	if restore_sec5_db; then
		restore_pop restore_sec5_db
	else
		ok=false
		obs="${obs}RESTORE of hs_alpha ALLOW_CONNECTIONS failed (left for the EXIT trap); "
	fi
	if ! poll 300 10 alpha_ready_and_listing; then
		part SEC-5 oracle BLOCKED "wait for alpha Ready and its key list after hs_alpha accepted connections again" "${obs}alpha did not recover within 300s"
		return
	fi
	after=$(key_ids "${WORK}/sec5-keys-pg.json")
	stored=$(secret_value tenant-alpha headscale-admin api-key)
	[[ ${after} == "${before}" && ${stored} == "${SEC5_OLD_KEY}" ]] || ok=false
	obs="${obs}after recovery key ids [${after}] (before [${before}]), stored key unchanged: $([[ ${stored} == "${SEC5_OLD_KEY}" ]] && echo yes || echo no); "
	unset stored

	# b) The stored key replaced by one with the same id and a wrong
	#    secret (re-review 6.6, NM4): headscale answers 401 for it while the
	#    real key stays live, so the operator itself must mint a new key
	#    and expire the old id. The harness never expires anything.
	local numeric new_key new_id ann forged_secret real_secret
	numeric=$(jq -r --arg id "${old_id}" '.[] | select(.prefix | contains($id)) | .id' "${WORK}/sec5-keys-pg.json" | head -n 1)
	if [[ -z ${numeric} ]]; then
		part SEC-5 oracle FAIL "find the stored key in alpha's API key list" "${obs}stored key id ${old_id} not listed"
		return
	fi
	real_secret=${SEC5_OLD_KEY#"hskey-api-${old_id}-"}
	forged_secret=$(LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom | head -c "${#real_secret}")
	unset real_secret
	SEC5_FORGED="hskey-api-${old_id}-${forged_secret}"
	register_secret "${SEC5_FORGED}"
	restore_push restore_sec5_secret
	sec5_write_key "${SEC5_FORGED}"
	obs="${obs}Secret headscale-admin overwritten with key id ${old_id} and a wrong secret of the same length (old key left live in headscale): exit ${RC}; "
	hs_api alpha "${SEC5_OLD_KEY}" GET /api/v1/node
	[[ ${API_CODE} == 200 ]] || ok=false
	obs="${obs}old key before the operator acts (must still be live): GET /api/v1/node -> ${API_CODE}; "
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
	restore_sec5_secret || { ok=false; obs="${obs}; RESTORE of the original admin key failed"; }
	restore_pop restore_sec5_secret
	part SEC-5 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"make only hs_alpha unavailable (ALLOW_CONNECTIONS false, alpha's sessions terminated), poke twice, require AdminKeyReady=False/InstanceUnreachable after each poke and an unchanged key list after recovery; then store a key with alpha's key id and a wrong secret and require the operator to mint a new key and expire the old id (old key 401, new key 200)" \
		"${obs}"
	unset SEC5_OLD_KEY SEC5_FORGED
	SEC5_OLD_KEY=""
	SEC5_FORGED=""
}

# ---------------------------------------------------------------------------
# SEC-6 A /verify flood cannot deny service to other tenants (R14, H2, N1).

SEC6_FLOOD_PODS=3
# Phase 1 floods keep sending waves of 300 for at least this long (the
# derper refuses unregistered keys at once, so 12 waves alone take about a
# second); long enough for alpha-sec6 to join and ping, under the 420s cap.
SEC6_FLOOD_MIN_DURATION=240s

restore_sec6_flood() {
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness delete pod -l app.kubernetes.io/name=e2e-derpflood \
		--ignore-not-found --wait=false
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients delete pod alpha-sec6 --ignore-not-found --wait=false
	drop_key_secret alpha-sec6-key
	return 0
}

# operator_container_index: index of container "operator" in the operator
# Deployment.
operator_container_index() {
	k -n controlplane-system get deploy controlplane-operator -o json 2>/dev/null |
		jq -r '[.spec.template.spec.containers[].name] | index("operator") // empty'
}

# operator_args: the operator container's args as compact JSON.
operator_args() {
	k -n controlplane-system get deploy controlplane-operator -o json 2>/dev/null |
		jq -c '.spec.template.spec.containers[] | select(.name == "operator") | .args // []'
}

# set_operator_args ARGS_JSON: replace the operator container's args and
# wait for the rollout.
set_operator_args() {
	local idx f="${WORK}/sec6-args-patch-${RANDOM}.json"
	idx=$(operator_container_index)
	[[ ${idx} =~ ^[0-9]+$ ]] || return 1
	jq -cn --argjson a "$1" --arg p "/spec/template/spec/containers/${idx}/args" '[{op: "replace", path: $p, value: $a}]' >"${f}"
	run_cmd -- kubectl --context "${KCTX}" -n controlplane-system patch deploy controlplane-operator --type json --patch-file "${f}"
	rm -f "${f}"
	((RC == 0)) || return 1
	run_cmd --timeout 360 -- kubectl --context "${KCTX}" -n controlplane-system rollout status deploy/controlplane-operator --timeout=300s
	((RC == 0))
}

# restore_sec6_operator: put back the operator args saved before SEC-6's
# raised-limit phase. Idempotent: a no-op when they already match.
restore_sec6_operator() {
	local saved="${WORK}/sec6-operator-args.json"
	[[ -s ${saved} ]] || return 0
	if [[ $(operator_args) != "$(cat "${saved}")" ]]; then
		set_operator_args "$(cat "${saved}")" || return 1
	fi
	run_cmd --timeout 360 -- kubectl --context "${KCTX}" -n controlplane-system rollout status deploy/controlplane-operator --timeout=300s
	((RC == 0))
}

# verify_counts_by_pod FILE: one line per operator pod,
# "<pod> <uid>:<restarts> <overloaded> <rate_limited>" from its own
# /metrics; ERR for both counters when the scrape failed.
verify_counts_by_pod() {
	local out=$1 name id ip f
	: >"${out}"
	k -n controlplane-system get pods -l app.kubernetes.io/name=controlplane-operator -o json 2>/dev/null |
		jq -r '.items[] | "\(.metadata.name) \(.metadata.uid):\([.status.containerStatuses[]?.restartCount] | add // 0) \(.status.podIP // "")"' \
			>"${WORK}/verify-pods.txt"
	while read -r name id ip; do
		if [[ -z ${ip} ]]; then
			printf '%s %s ERR ERR\n' "${name}" "${id}" >>"${out}"
			continue
		fi
		run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- \
			curl -sS --max-time 10 "http://${ip}:8080/metrics"
		if ((RC != 0)); then
			printf '%s %s ERR ERR\n' "${name}" "${id}" >>"${out}"
			continue
		fi
		f="${WORK}/verify-m-${RANDOM}${RANDOM}.txt"
		cp "${OUT}" "${f}"
		printf '%s %s %s %s\n' "${name}" "${id}" \
			"$(metric_sum "${f}" controlplane_verify_decisions_total 'reason="overloaded"')" \
			"$(metric_sum "${f}" controlplane_verify_decisions_total 'reason="rate_limited"')" >>"${out}"
		rm -f "${f}"
	done <"${WORK}/verify-pods.txt"
}

# verify_deltas BASE NOW: "<overloaded> <rate_limited>" added between two
# verify_counts_by_pod snapshots. A pod (or container restart) absent from
# BASE started after it, so its counters count in full (re-review 6.6, NL4:
# deltas, never "zero since start"). Prints "unknown" when a scrape failed.
verify_deltas() {
	[[ -f $1 ]] || : >"$1"
	awk 'NR == FNR { b[$1 " " $2] = $3 " " $4; next }
		$3 == "ERR" { u = 1; next }
		{
			k = $1 " " $2
			if (k in b) {
				split(b[k], v, " ")
				if (v[1] == "ERR") { u = 1; next }
				o += $3 - v[1]; r += $4 - v[2]
			} else { o += $3; r += $4 }
		}
		END { if (u) print "unknown"; else printf "%d %d\n", o, r }' "$1" "$2"
}

# sec6_baseline: verify counters per operator pod, taken by run.sh before
# SC-7 (the first scenario that drives DERP admissions on purpose), so the
# SEC-6 negative control judges only what happened after it.
sec6_baseline() {
	local SECTION=SEC-6.baseline
	verify_counts_by_pod "${WORK}/sec6-baseline.txt"
}

# start_flood NAME WAVES [MIN_DURATION]: one derpflood pod; true once its
# container has started (Running, or already finished: a short flood can
# go from Pending to Succeeded between two observations).
start_flood() {
	sed -e "s|__DERPFLOOD_IMAGE__|${DERPFLOOD_REF}|" -e "s|__NAME__|$1|g" -e "s|__WAVES__|$2|g" \
		-e "s|__MIN_DURATION__|${3:-0s}|g" "${E2E_DIR}/manifests/derpflood.yaml" >"${WORK}/$1.yaml"
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness delete pod "$1" --ignore-not-found --wait=true
	run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/$1.yaml"
	((RC == 0)) || return 1
	poll 120 2 pod_started e2e-harness "$1"
}

# pod_started NS POD: the pod's phase is Running, Succeeded or Failed.
pod_started() {
	local phase
	phase=$(k -n "$1" get pod "$2" -o 'jsonpath={.status.phase}' 2>/dev/null)
	[[ ${phase} == Running || ${phase} == Succeeded || ${phase} == Failed ]]
}

# flood_running: true while any derpflood pod has not finished.
flood_running() {
	local p
	for p in $(k -n e2e-harness get pods -l app.kubernetes.io/name=e2e-derpflood -o 'jsonpath={.items[*].metadata.name}' 2>/dev/null); do
		pod_done e2e-harness "${p}" || return 0
	done
	return 1
}

# operator_restarts: "pod=restarts,..." for every operator pod, terminating
# ones included, plus ":OOMKilled" when a container's last state was an
# OOM kill. Compare two snapshots with restarts_stable. Prints nothing and
# returns 1 when kubectl or jq fails or no operator pod is listed, so a failed
# sample can never be read as "no restarts".
operator_restarts() {
	local json out
	json=$(k -n controlplane-system get pods -l app.kubernetes.io/name=controlplane-operator -o json 2>/dev/null) || return 1
	out=$(jq -r '[.items[] | "\(.metadata.name)=\([.status.containerStatuses[]?.restartCount] | add // 0)\(if any(.status.containerStatuses[]?; .lastState.terminated.reason == "OOMKilled") then ":OOMKilled" else "" end)"] | sort | join(",")' <<<"${json}" 2>/dev/null) || return 1
	[[ -n ${out} ]] || return 1
	printf '%s\n' "${out}"
}

# restarts_stable BEFORE AFTER: true when no operator container restarted
# between two operator_restarts snapshots. AFTER must hold no OOMKilled, every
# pod in both must keep its count, and a pod new in AFTER must have 0. A pod
# only in BEFORE (an old ReplicaSet's pod gone after a rollout) is not a
# restart. An empty snapshot (kubectl or jq failed, or no operator pod was
# listed) is never stable.
restarts_stable() {
	local before=",$1," entry name count prev
	[[ -n $1 && -n $2 ]] || return 1
	[[ $2 == *OOMKilled* ]] && return 1
	for entry in ${2//,/ }; do
		name=${entry%%=*}
		count=${entry#*=}
		if [[ ${before} == *",${name}="* ]]; then
			prev=${before#*",${name}="}
			prev=${prev%%,*}
			prev=${prev%%:*}
			[[ ${count} == "${prev}" ]] || return 1
		else
			[[ ${count} == 0 ]] || return 1
		fi
	done
	return 0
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
	local obs="" ok=true d nc_ov nc_rl based=yes i
	SECTION=SEC-6.negativeControl
	[[ -s ${WORK}/sec6-baseline.txt ]] || based=no
	verify_counts_by_pod "${WORK}/sec6-start.txt"
	d=$(verify_deltas "${WORK}/sec6-baseline.txt" "${WORK}/sec6-start.txt")
	if [[ ${d} == unknown ]]; then
		part SEC-6 negativeControl BLOCKED "scrape every operator pod's verify counters" \
			"a scrape failed: start [$(tr '\n' ';' <"${WORK}/sec6-start.txt")]"
	else
		read -r nc_ov nc_rl <<<"${d}"
		part SEC-6 negativeControl "$([[ ${nc_ov} == 0 && ${nc_rl} == 0 ]] && echo PASS || echo FAIL)" \
			"legitimate traffic only (SC-7 to SEC-5): controlplane_verify_decisions_total{reason=overloaded} and {reason=rate_limited} added since the per-pod baseline taken before SC-7 (pods started later count in full)" \
			"baseline before SC-7 taken: ${based} [$(tr '\n' ';' <"${WORK}/sec6-baseline.txt" 2>/dev/null)]; at SEC-6 start [$(tr '\n' ';' <"${WORK}/sec6-start.txt")]; added overloaded ${nc_ov}, rate_limited ${nc_rl}"
	fi

	# Phase 1, shipped limits (NM5): ${SEC6_FLOOD_PODS} flood pods (one
	# client address each) while a fresh alpha client joins, opens a new
	# derper connection (a /verify of its own) and pings alpha-c2 via DERP.
	SECTION=SEC-6.oracle
	local limit limit_b r0 r1 max=0 rss samples=0 ip2 started key fresh=no ping_ok=no ping_during=no ping_out="" names=""
	limit=$(k -n controlplane-system get deploy controlplane-operator -o 'jsonpath={.spec.template.spec.containers[?(@.name=="operator")].resources.limits.memory}')
	limit_b=$(mem_bytes "${limit}")
	r0=$(operator_restarts) || ok=false
	ip2=$(client_ipv4 alpha-c2)
	restore_push restore_sec6_flood
	for ((i = 1; i <= SEC6_FLOOD_PODS; i++)); do
		if ! start_flood "derpflood-${i}" 12 "${SEC6_FLOOD_MIN_DURATION}"; then
			part SEC-6 oracle BLOCKED "start ${SEC6_FLOOD_PODS} derpflood pods" "derpflood-${i} did not run: $(head -c 200 "${ERR}" | tr '\n' ' ')"
			restore_sec6_flood
			restore_pop restore_sec6_flood
			return
		fi
		names="${names}derpflood-${i} "
	done
	started=$(epoch)
	if key=$(mint_preauth alpha) && start_client alpha-sec6 alpha "${key}"; then
		fresh=yes
	fi
	unset key
	obs="flood pods ${names}(waves of 300 connections each, at least 12 waves and ${SEC6_FLOOD_MIN_DURATION}) started; fresh client alpha-sec6 joined during the flood: ${fresh} after $(($(epoch) - started))s, flood still running then: $(flood_running && echo yes || echo no); "
	while :; do
		rss=$(operator_rss_max)
		samples=$((samples + 1))
		((rss > max)) && max=${rss}
		if [[ ${fresh} == yes && ${ping_ok} == no ]]; then
			ts alpha-sec6 ping --until-direct=false --c 3 --timeout 5s "${ip2}"
			if ((RC == 0)) && grep -q 'via DERP(know-me)' "${OUT}"; then
				ping_ok=yes
				ping_out=$(grep -m 2 '^pong' "${OUT}" | tr '\n' ' ')
				flood_running && ping_during=yes
			fi
		fi
		flood_running || break
		(($(epoch) - started >= 420)) && break
		sleep 3
	done
	for ((i = 1; i <= SEC6_FLOOD_PODS; i++)); do
		save_log e2e-harness "pod/derpflood-${i}" "derpflood-${i}.log"
	done
	sleep 3
	verify_counts_by_pod "${WORK}/sec6-p1.txt"
	d=$(verify_deltas "${WORK}/sec6-start.txt" "${WORK}/sec6-p1.txt")
	r1=$(operator_restarts) || ok=false
	local p1_ov='?' p1_rl='?'
	[[ ${d} == unknown ]] || read -r p1_ov p1_rl <<<"${d}"
	((limit_b > 0 && samples > 0 && max > 0 && max < limit_b)) || ok=false
	restarts_stable "${r0}" "${r1}" || ok=false
	[[ ${p1_rl} =~ ^[0-9]+$ ]] && ((p1_rl > 0)) || ok=false
	[[ ${fresh} == yes && ${ping_ok} == yes && ${ping_during} == yes ]] || ok=false
	obs="${obs}derpflood-1 summary: $(tail -n 1 "${RUN_DIR}/logs/derpflood-1.log" | head -c 300); operator RSS max ${max} bytes over ${samples} samples (limit ${limit} = ${limit_b}); restarts before [${r0}] after [${r1}]; phase 1 added overloaded ${p1_ov}, rate_limited ${p1_rl} (rate_limited must rise); alpha-sec6 -> alpha-c2 DERP ping ok: ${ping_ok}, while the flood ran: ${ping_during}: ${ping_out}; "

	# Phase 2, raised per-source limit (NM5): per-source rate and burst
	# lifted and the global fan-out cap lowered to 1, so one flood pod's
	# concurrent connections must hit the global bound; overloaded must
	# rise. The operator args are restored (and rolled out) afterwards.
	local saved raised p2_ov='?' p2_rl='?' r2a r2b
	saved=$(operator_args)
	if [[ -z ${saved} || ${saved} == null ]]; then
		ok=false
		obs="${obs}phase 2 not run: operator args unreadable; "
	else
		printf '%s\n' "${saved}" >"${WORK}/sec6-operator-args.json"
		restore_push restore_sec6_operator
		raised=$(jq -c 'map(if startswith("--verify-per-source-rate=") then "--verify-per-source-rate=1000"
			elif startswith("--verify-per-source-burst=") then "--verify-per-source-burst=1000"
			elif startswith("--verify-global-inflight=") then "--verify-global-inflight=1" else . end)
			| if any(startswith("--verify-global-inflight=")) then . else . + ["--verify-global-inflight=1"] end
			| if any(startswith("--verify-per-source-rate=")) then . else . + ["--verify-per-source-rate=1000"] end
			| if any(startswith("--verify-per-source-burst=")) then . else . + ["--verify-per-source-burst=1000"] end' <<<"${saved}")
		if set_operator_args "${raised}"; then
			r2a=$(operator_restarts) || ok=false
			verify_counts_by_pod "${WORK}/sec6-p2-start.txt"
			if start_flood derpflood-p2 2; then
				poll 240 5 pod_done e2e-harness derpflood-p2
				save_log e2e-harness pod/derpflood-p2 derpflood-p2.log
				sleep 3
				verify_counts_by_pod "${WORK}/sec6-p2.txt"
				d=$(verify_deltas "${WORK}/sec6-p2-start.txt" "${WORK}/sec6-p2.txt")
				[[ ${d} == unknown ]] || read -r p2_ov p2_rl <<<"${d}"
				r2b=$(operator_restarts) || ok=false
				[[ ${p2_ov} =~ ^[0-9]+$ ]] && ((p2_ov > 0)) || ok=false
				restarts_stable "${r2a}" "${r2b}" || ok=false
				obs="${obs}phase 2 (--verify-per-source-rate=1000, --verify-per-source-burst=1000, --verify-global-inflight=1; one pod, 2 waves): added overloaded ${p2_ov} (must rise), rate_limited ${p2_rl}; restarts [${r2a}] -> [${r2b}]; "
			else
				ok=false
				obs="${obs}phase 2 flood pod did not run; "
			fi
		else
			ok=false
			obs="${obs}phase 2 not run: raising the operator limits did not roll out; "
		fi
		if restore_sec6_operator; then
			restore_pop restore_sec6_operator
			obs="${obs}operator args restored and rolled out"
		else
			ok=false
			obs="${obs}RESTORE of the operator args failed (left for the EXIT trap)"
		fi
	fi
	part SEC-6 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"phase 1, shipped limits: ${SEC6_FLOOD_PODS} derpflood pods (distinct client addresses, 12 waves x 300 DERP connections with unregistered keys) while a fresh alpha client joins and must ping alpha-c2 via DERP before the flood ends; operator RSS per pod below the limit, no restarts or OOMKilled, rate_limited rises. Phase 2, per-source limit raised and global fan-out cap 1: overloaded rises. Counters recorded separately as deltas" \
		"${obs}"
	restore_sec6_flood
	restore_pop restore_sec6_flood
}

# ---------------------------------------------------------------------------
# SEC-7 Per-tenant Postgres connection limits and template isolation hold
# (R17/R18, H3, M2, M4).

# restore_sec7: undo SEC-7 through real deletion (lifecycle-acceptance,
# REG-1; re-review 6.6 NB2 re-verified). Safe to run any number of times
# and from any point of SEC-7. The template1 canary (a harness fixture) is
# dropped; Tenants sec7c and sec7f are deleted through the operator with
# `kubectl delete tenant` and waited for, never by editing finalizers: the
# operator purges what it owns (hs_sec7c, both namespaces, both
# allocations) and skips what it does not (the foreign hs_sec7f). Only
# once Tenant sec7f is gone does the harness remove its own fixture,
# database and role hs_sec7f. hs_sec7c is never dropped by the harness: it
# is the operator's, and LC-2-style checks in sec7_real_delete prove the
# purge removed it.
restore_sec7() {
	local rc=0 t
	pg_admin_load || return 1
	pg_admin template1 'DROP TABLE IF EXISTS public.e2e_canary_sec7'
	((RC == 0)) || rc=1
	for t in sec7c sec7f; do
		run_cmd -- kubectl --context "${KCTX}" delete tenant "${t}" --ignore-not-found --wait=false
		((RC == 0)) || rc=1
	done
	for t in sec7c sec7f; do
		delete_tenant "${t}" || rc=1
	done
	if tenant_absent sec7f; then
		sec7_drop_foreign_fixture || rc=1
	else
		rc=1
	fi
	return "${rc}"
}

# sec7_drop_foreign_fixture: the harness's own hs_sec7f database and role.
sec7_drop_foreign_fixture() {
	local rc=0
	pg_admin postgres 'DROP DATABASE IF EXISTS hs_sec7f WITH (FORCE)'
	((RC == 0)) || rc=1
	pg_admin postgres 'DROP ROLE IF EXISTS hs_sec7f'
	((RC == 0)) || rc=1
	return "${rc}"
}

# sec7_real_delete: REG-1's SEC-7 restore assertion. Deletes sec7c and
# sec7f through the operator (both at once, so their grace periods
# overlap), waits until both Tenants are gone, and requires hs_sec7c purged
# (database and role absent: owned) while the foreign hs_sec7f database and
# role still exist (skipped as not owned). Then the harness removes its own
# hs_sec7f fixture. Sets SEC7_DEL_OK (true/false) and SEC7_DEL_OBS.
SEC7_DEL_OK=false
SEC7_DEL_OBS=""
sec7_real_delete() {
	local t gone=yes c_db c_role f_db f_role skip_ev
	SEC7_DEL_OK=true
	for t in sec7c sec7f; do
		run_cmd -- kubectl --context "${KCTX}" delete tenant "${t}" --ignore-not-found --wait=false
		((RC == 0)) || SEC7_DEL_OK=false
	done
	for t in sec7c sec7f; do
		poll $((GRACE_SECONDS + 240)) 5 tenant_absent "${t}" || gone=no
	done
	c_db=$(db_count hs_sec7c)
	c_role=$(role_count hs_sec7c)
	f_db=$(db_count hs_sec7f)
	f_role=$(role_count hs_sec7f)
	skip_ev=$(k -n controlplane-system get events -o json 2>/dev/null |
		jq -r '[.items[] | select(.involvedObject.kind == "Tenant" and .involvedObject.name == "sec7f" and .reason == "SkippedNotOwned") | .message] | join(" | ")')
	[[ ${gone} == yes && ${c_db} == 0 && ${c_role} == 0 && ${f_db} == 1 && ${f_role} == 1 ]] || SEC7_DEL_OK=false
	SEC7_DEL_OBS="restore through real deletion: kubectl delete tenant sec7c sec7f (no finalizer edits); both Tenants gone within grace+240s: ${gone}; hs_sec7c database ${c_db} role ${c_role} (owned: must be 0/0, purged); foreign hs_sec7f database ${f_db} role ${f_role} (not owned: must be 1/1, skipped); SkippedNotOwned events for sec7f: [${skip_ev}]; "
	if [[ ${gone} == yes ]]; then
		if sec7_drop_foreign_fixture; then
			SEC7_DEL_OBS="${SEC7_DEL_OBS}harness then dropped its own hs_sec7f fixture; "
		else
			SEC7_DEL_OK=false
			SEC7_DEL_OBS="${SEC7_DEL_OBS}dropping the harness's hs_sec7f fixture failed; "
		fi
	fi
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

	# 3) template1 canary (re-review 6.6, NL5): only hs_sec7c, created after
	#    the canary was planted, can prove that tenant databases are not
	#    copied from template1; hs_alpha and hs_bravo predate the canary and
	#    are recorded for completeness only.
	pg_admin template1 'CREATE TABLE IF NOT EXISTS public.e2e_canary_sec7 (id int)'
	local planted=${RC} db v absent=true
	run_cmd -- kubectl --context "${KCTX}" apply -f "${E2E_DIR}/manifests/sec7-canary-tenant.yaml"
	if ((planted != 0)) || ! poll 300 5 hs_sec7c_exists; then
		ok=false
		obs="${obs}canary planted exit ${planted}; hs_sec7c not created within 300s (H3 capacity refusal or provisioning failure: $(condition_reason sec7c DatabaseReady)); "
	else
		for db in hs_sec7c hs_alpha hs_bravo; do
			pg_admin "${db}" "select coalesce(to_regclass('public.e2e_canary_sec7')::text, 'absent')"
			v=$(tr -d '[:space:]' <"${OUT}")
			[[ ${RC} == 0 && ${v} == absent ]] || absent=false
			if [[ ${db} == hs_sec7c ]]; then
				obs="${obs}${db} (created after the canary was planted; the meaningful check): canary ${v:-?} (exit ${RC}); "
			else
				obs="${obs}${db} (predates the canary; not evidence of template choice): canary ${v:-?} (exit ${RC}); "
			fi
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
		obs="${obs}Tenant sec7f over a foreign-uid hs_sec7f: DatabaseReady $(condition_reason sec7f DatabaseReady) (refused: ${refused}); role password verifier and connection limit unchanged: $([[ ${before} == "${after}" ]] && echo yes || echo no); "
	fi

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

	# 5) The restore, through real deletion (REG-1): part of the oracle.
	SECTION=SEC-7.oracle
	sec7_real_delete
	[[ ${SEC7_DEL_OK} == true ]] || ok=false
	obs="${obs}${SEC7_DEL_OBS}"
	case ${ok} in
	true) v_ok=PASS ;;
	inconclusive) v_ok=BLOCKED ;;
	*) v_ok=FAIL ;;
	esac
	part SEC-7 oracle "${v_ok}" \
		"as alpha's role open k sessions then one more; bravo Ready; alpha's role on database postgres; template1 canary vs a tenant database created afterwards (hs_sec7c; hs_alpha and hs_bravo recorded only); Tenant over a foreign tenant-uid database; restore: delete sec7c and sec7f through the operator without finalizer edits, hs_sec7c purged, foreign hs_sec7f database and role kept until the harness drops its fixture" \
		"${obs}"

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
