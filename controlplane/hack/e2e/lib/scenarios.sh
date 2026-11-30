# shellcheck shell=bash
# Task 6.2: scenarios SC-1..SC-11 (adopted contract scenarioMatrix). Each
# function records its oracle and its negative control with part(); a
# scenario passes only when both pass (run_scenario in common.sh).
#
# Pure assertions run through the Go helper ${ASSERT} (hack/e2e/assert) so
# the live check and its fixture-based control execute the same code.

# assert_run ARGS... [< stdin]: recorded run of the assertion helper.
assert_run() { run_cmd "$@"; }

# Tenant status helpers ------------------------------------------------------

tenant_json() { k get tenant "$1" -o json 2>/dev/null; }

tenant_ready() {
	[[ $(k get tenant "$1" -o 'jsonpath={.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null) == True ]]
}

# nodes TENANT: GET /api/v1/node with the tenant's admin key into ${API_BODY}.
nodes() {
	hs_api "$1" "$(admin_key "$1")" GET /api/v1/node
}

# ---------------------------------------------------------------------------
# SC-1 Tenant create converges.

sc1() {
	local t ok=true obs="" j

	SECTION=SC-1.oracle
	for t in alpha bravo; do
		run_cmd --timeout 960 -- kubectl --context "${KCTX}" wait "tenant/${t}" --for=condition=Ready --timeout=900s
		if ((RC != 0)); then
			ok=false
			obs="${obs}tenant ${t} not Ready within 900s: $(k get tenant "${t}" -o jsonpath='{.status.conditions}' 2>&1 | head -c 1500); "
		fi
	done

	if [[ ${ok} == true ]]; then
		for t in alpha bravo; do
			run_cmd -- kubectl --context "${KCTX}" get tenant "${t}" -o json
			save_evidence "${OUT}" "${RUN_DIR}/tenant-${t}.json"
			j=${OUT}
			[[ $(jq -r '.status.hostname' "$j") == "${t}.know-me.tools" ]] || { ok=false; obs="${obs}${t} hostname $(jq -r .status.hostname "$j"); "; }
			[[ -n $(jq -r '.status.preAuthKeySecret // empty' "$j") ]] || { ok=false; obs="${obs}${t} preAuthKeySecret unset; "; }
			assert_run -- "${ASSERT}" prefix -outer 100.64.0.0/10 -inner "$(jq -r '.status.ipv4Prefix // ""' "$j")"
			((RC == 0)) || { ok=false; obs="${obs}${t} ipv4Prefix $(jq -r .status.ipv4Prefix "$j") not inside 100.64.0.0/10; "; }
			obs="${obs}${t}: Ready=True hostname=$(jq -r .status.hostname "$j") ipv4Prefix=$(jq -r .status.ipv4Prefix "$j") ipv6Prefix=$(jq -r .status.ipv6Prefix "$j") preAuthKeySecret=$(jq -r .status.preAuthKeySecret "$j"); "
		done
	fi

	if [[ ${ok} == true ]]; then
		if load_admin_keys; then
			for t in alpha bravo; do
				hs_api "${t}" "$(admin_key "${t}")" GET /api/v1/health
				obs="${obs}GET https://${t}.know-me.tools/api/v1/health with ${t}'s admin key -> ${API_CODE}; "
				[[ ${API_CODE} == 200 ]] || ok=false
			done
		else
			ok=false
			obs="${obs}${STEP_NOTE}; "
		fi
	fi
	part SC-1 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"wait Ready for tenants alpha and bravo; read status; GET /api/v1/health through the Gateway with each admin key" "${obs}"

	SECTION=SC-1.negativeControl
	local rejected=false absent=false
	run_cmd -- kubectl --context "${KCTX}" apply -f "${E2E_DIR}/manifests/sc1-reserved-tenant.yaml"
	if ((RC != 0)) && grep -qi 'reserved' "${ERR}"; then rejected=true; fi
	obs="apply Tenant derp: exit ${RC}, stderr: $(head -c 400 "${ERR}" | tr '\n' ' '); "
	sleep 10
	run_cmd -- kubectl --context "${KCTX}" get tenant derp
	if ((RC != 0)) && grep -q 'NotFound' "${ERR}"; then absent=true; fi
	obs="${obs}after 10s get tenant derp: exit ${RC} ($(head -c 200 "${ERR}" | tr '\n' ' '))"
	if [[ ${absent} == false ]]; then
		# Admission let it through (a FAIL): remove it so it does not hold
		# capacity or a namespace for the rest of the run (deleted through the
		# operator, never by editing finalizers).
		local removed=no
		delete_tenant derp && removed=yes
		obs="${obs}; Tenant derp deleted through the operator: ${removed}"
		run_cmd -- kubectl --context "${KCTX}" delete namespace tenant-derp --ignore-not-found --wait=false
	fi
	part SC-1 negativeControl "$([[ ${rejected} == true && ${absent} == true ]] && echo PASS || echo FAIL)" \
		"apply a Tenant named derp (reserved); expect admission rejection and no Tenant object" "${obs}"
}

# SC-3 negative control runs between bring-up of the tenants and the first
# bravo client: bravo must list zero nodes then.
sc3_control_prejoin() {
	[[ ${STOP} == false ]] || return 0
	SECTION=SC-3.negativeControl
	nodes bravo
	local n
	n=$(jq '.nodes | length' "${API_BODY}" 2>/dev/null || echo "?")
	part SC-3 negativeControl "$([[ ${API_CODE} == 200 && ${n} == 0 ]] && echo PASS || echo FAIL)" \
		"GET https://bravo.know-me.tools/api/v1/node before any bravo client joins" "HTTP ${API_CODE}, ${n} nodes"
}

# ---------------------------------------------------------------------------
# SC-2 Same-tenant connectivity.

sc2() {
	local ip2 out
	SECTION=SC-2.oracle
	ip2=$(client_ipv4 alpha-c2)
	ts alpha-c1 ping --until-direct=false --c 5 --timeout 5s "${ip2}"
	out=$(head -c 600 "${OUT}" | tr '\n' ' ')
	part SC-2 oracle "$([[ ${RC} == 0 ]] && grep -q '^pong' "${OUT}" && echo PASS || echo FAIL)" \
		"alpha-c1: tailscale ping --until-direct=false ${ip2} (alpha-c2)" "exit ${RC}: ${out}"

	SECTION=SC-2.negativeControl
	local prefix used addr
	prefix=$(k get tenant alpha -o 'jsonpath={.status.ipv4Prefix}')
	nodes alpha
	used=$(jq -r '[.nodes[].ipAddresses[] | select(test("^[0-9]+\\."))] | join(",")' "${API_BODY}")
	assert_run -- "${ASSERT}" prefix -unassigned "${prefix}" -used "${used}"
	addr=$(head -n 1 "${OUT}")
	if [[ -z ${addr} ]]; then
		part SC-2 negativeControl BLOCKED "pick an unassigned address in ${prefix}" "no address found (assigned: ${used})"
		return
	fi
	ts alpha-c1 ping --until-direct=false --c 3 --timeout 3s "${addr}"
	part SC-2 negativeControl "$([[ ${RC} != 0 ]] && echo PASS || echo FAIL)" \
		"alpha-c1: tailscale ping ${addr} (inside alpha's ${prefix}, assigned to no node; assigned: ${used})" \
		"exit ${RC}: $(cat "${OUT}" "${ERR}" | head -c 400 | tr '\n' ' ')"
}

# ---------------------------------------------------------------------------
# SC-3 Bravo is populated.

bravo_two_online() {
	nodes bravo
	[[ ${API_CODE} == 200 ]] &&
		jq -e '(.nodes | length) == 2 and ([.nodes[].name] | sort) == ["bravo-c1", "bravo-c2"] and all(.nodes[]; .online)' \
			"${API_BODY}" >/dev/null
}

sc3() {
	SECTION=SC-3.oracle
	local verdict=FAIL
	if poll 90 5 bravo_two_online; then verdict=PASS; fi
	part SC-3 oracle "${verdict}" "GET https://bravo.know-me.tools/api/v1/node after bravo-c1 and bravo-c2 joined" \
		"HTTP ${API_CODE}: $(jq -c '[.nodes[] | {name, online, ipAddresses}]' "${API_BODY}" 2>/dev/null)"
	# The negative control was recorded before the clients joined
	# (sc3_control_prejoin).
}

# ---------------------------------------------------------------------------
# SC-4 No cross-tenant netmap entries.

sc4() {
	local forbidden="${RUN_DIR}/sc4-bravo-node-keys.txt" ok=true obs="" c other key bkey
	SECTION=SC-4.oracle
	nodes bravo
	jq -r '.nodes[].nodeKey' "${API_BODY}" >"${forbidden}"
	for c in bravo-c1 bravo-c2; do client_key "${c}" >>"${forbidden}"; done
	sort -u -o "${forbidden}" "${forbidden}"
	if [[ $(grep -c . "${forbidden}") -lt 2 ]]; then
		part SC-4 oracle BLOCKED "collect bravo node keys" "fewer than two bravo node keys"
		part SC-4 negativeControl NOT_EXERCISED "fixture with bravo-c1's key" "oracle blocked"
		return
	fi

	for c in alpha-c1 alpha-c2; do
		if [[ ${c} == alpha-c1 ]]; then other=alpha-c2; else other=alpha-c1; fi
		key=$(client_key "${other}")
		ts "${c}" status --json
		save_evidence "${OUT}" "${RUN_DIR}/sc4-${c}-status.json"
		assert_run --stdin "${RUN_DIR}/sc4-${c}-status.json" -- "${ASSERT}" netmap-clean \
			-forbidden-file "${forbidden}" -require "${key}"
		obs="${obs}${c}: exit ${RC} $(cat "${OUT}" "${ERR}" | head -c 300 | tr '\n' ' '); "
		((RC == 0)) || ok=false
	done
	part SC-4 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"tailscale status --json on alpha-c1 and alpha-c2 checked against $(grep -c . "${forbidden}") bravo node keys (assert netmap-clean)" "${obs}"

	SECTION=SC-4.negativeControl
	bkey=$(client_key bravo-c1)
	jq --arg k "${bkey}" '.Peer[$k] = {PublicKey: $k, HostName: "bravo-c1", TailscaleIPs: []}' \
		"${RUN_DIR}/sc4-alpha-c1-status.json" >"${RUN_DIR}/sc4-fixture-with-bravo-c1.json"
	assert_run --stdin "${RUN_DIR}/sc4-fixture-with-bravo-c1.json" -- "${ASSERT}" netmap-clean \
		-forbidden-file "${forbidden}" -require "$(client_key alpha-c2)"
	part SC-4 negativeControl "$([[ ${RC} == 1 ]] && echo PASS || echo FAIL)" \
		"same assertion fed alpha-c1's status with bravo-c1's real key injected (sc4-fixture-with-bravo-c1.json)" \
		"exit ${RC} (expected 1): $(head -c 300 "${ERR}" | tr '\n' ' ')"
}

# ---------------------------------------------------------------------------
# SC-5 No cross-tenant reachability.

sc5() {
	local ip t0 dur
	SECTION=SC-5.oracle
	ip=$(client_ipv4 bravo-c1)
	t0=$(epoch)
	run_cmd --timeout 30 -- kubectl --context "${KCTX}" -n e2e-clients exec alpha-c1 -c tailscale -- \
		timeout 10 tailscale --socket=/tmp/tailscaled.sock ping --until-direct=false --c 3 --timeout 3s "${ip}"
	dur=$(($(epoch) - t0))
	# Bounded by `timeout 10` inside the pod; the extra seconds are exec
	# overhead. Any non-zero exit (no reply, no matching peer, timeout) is
	# the failure the oracle requires.
	part SC-5 oracle "$([[ ${RC} != 0 ]] && ((dur <= 20)) && echo PASS || echo FAIL)" \
		"alpha-c1: timeout 10 tailscale ping ${ip} (bravo-c1, bravo's disjoint /22)" \
		"exit ${RC} after ${dur}s (in-pod bound 10s): $(cat "${OUT}" "${ERR}" | head -c 400 | tr '\n' ' ')"

	SECTION=SC-5.negativeControl
	ts bravo-c2 ping --until-direct=false --c 5 --timeout 5s "${ip}"
	part SC-5 negativeControl "$([[ ${RC} == 0 ]] && echo PASS || echo FAIL)" \
		"bravo-c2: tailscale ping ${ip} (bravo-c1) in the same run" "exit ${RC}: $(head -c 400 "${OUT}" | tr '\n' ' ')"
}

# ---------------------------------------------------------------------------
# SC-6 Credentials are tenant-bound.

# sc6_probe NAME KEY: start a tailscaled-only pod whose key file comes from
# Secret NAME-key, then `tailscale up` against bravo. Sets RC.
sc6_probe() {
	local name=$1 key=$2
	register_secret "${key}"
	key_secret "${name}-key" "${key}" || { RC=99; return; }
	sed -e "s|__NAME__|${name}|g" -e "s|__SECRET__|${name}-key|g" -e "s|__TAILSCALE_IMAGE__|${TAILSCALE_IMAGE}|g" \
		"${E2E_DIR}/manifests/sc6-probe.yaml" >"${WORK}/${name}.yaml"
	run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/${name}.yaml"
	run_cmd --timeout 200 -- kubectl --context "${KCTX}" -n e2e-clients wait "pod/${name}" --for=condition=Ready --timeout=180s
	if ((RC != 0)); then RC=98; return; fi
	run_cmd --timeout 120 -- kubectl --context "${KCTX}" -n e2e-clients exec "${name}" -c tailscale -- \
		tailscale --socket=/tmp/tailscaled.sock up --login-server=https://bravo.know-me.tools \
		--auth-key=file:/etc/e2e-key/authkey --hostname="${name}" --timeout=60s
}

bravo_has_node() {
	nodes bravo
	jq -e --arg n "$1" 'any(.nodes[]; .name == $n)' "${API_BODY}" >/dev/null
}

sc6() {
	local key up_rc listed code ok
	SECTION=SC-6.oracle
	key=$(mint_preauth alpha) || key=""
	if [[ -z ${key} ]]; then
		part SC-6 oracle BLOCKED "mint a fresh alpha pre-auth key" "minting failed"
	else
		sc6_probe sc6-alpha-on-bravo "${key}"
		up_rc=${RC}
		listed=no
		if bravo_has_node sc6-alpha-on-bravo; then listed=yes; fi
		hs_api bravo "${ALPHA_ADMIN}" GET /api/v1/node
		code=${API_CODE}
		ok=false
		if [[ ${up_rc} != 0 && ${up_rc} != 98 && ${up_rc} != 99 && ${listed} == no && ${code} == 401 ]]; then ok=true; fi
		local v=FAIL
		if [[ ${ok} == true ]]; then
			v=PASS
		elif [[ ${up_rc} == 98 || ${up_rc} == 99 ]]; then
			v=BLOCKED # the probe pod never ran: a harness problem, not a verdict
		fi
		part SC-6 oracle "${v}" \
			"tailscale up --login-server https://bravo.know-me.tools with a fresh, unused alpha pre-auth key; alpha's admin key on bravo GET /api/v1/node" \
			"tailscale up exit ${up_rc}; node listed in bravo: ${listed}; alpha admin key on bravo -> HTTP ${code}"
	fi
	unset key

	SECTION=SC-6.negativeControl
	key=$(mint_preauth bravo) || key=""
	if [[ -z ${key} ]]; then
		part SC-6 negativeControl BLOCKED "mint a fresh bravo pre-auth key" "minting failed"
	else
		sc6_probe sc6-bravo-on-bravo "${key}"
		up_rc=${RC}
		listed=no
		if poll 60 5 bravo_has_node sc6-bravo-on-bravo; then listed=yes; fi
		hs_api bravo "${BRAVO_ADMIN}" GET /api/v1/node
		code=${API_CODE}
		part SC-6 negativeControl "$([[ ${up_rc} == 0 && ${listed} == yes && ${code} == 200 ]] && echo PASS || echo FAIL)" \
			"the same probe with bravo's own fresh pre-auth key; bravo's admin key on bravo GET /api/v1/node" \
			"tailscale up exit ${up_rc}; node listed in bravo: ${listed}; bravo admin key on bravo -> HTTP ${code}"
	fi
	unset key

	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients delete pod sc6-alpha-on-bravo sc6-bravo-on-bravo --ignore-not-found --wait=false
	drop_key_secret sc6-alpha-on-bravo-key
	drop_key_secret sc6-bravo-on-bravo-key
}

# ---------------------------------------------------------------------------
# SC-7 Shared derper relays only verified nodes.

# verify_metric NAME [FILTER...]: an operator counter summed over every
# operator pod (0 if absent). The Service load-balances across the two
# replicas, so it is never read through it.
verify_metric() {
	local f="${WORK}/opmetrics-${RANDOM}${RANDOM}.txt"
	operator_metrics "${f}"
	metric_sum "${f}" "$@"
	rm -f "${f}"
}

# restore_sc7_policy: re-apply NetworkPolicy derper-egress-verify and
# restart the derper. Pushed before SC-7's control deletes the policy, so an
# abort in between still restores it (review 6.4 N6).
restore_sc7_policy() {
	local rc
	run_cmd -- kubectl --context "${KCTX}" apply -f "${REPO}/deploy/components/derper/networkpolicy.yaml"
	rc=${RC}
	run_cmd -- kubectl --context "${KCTX}" -n controlplane-derp rollout restart deployment/derper
	run_cmd --timeout 200 -- kubectl --context "${KCTX}" -n controlplane-derp rollout status deployment/derper --timeout=180s
	((rc == 0 && RC == 0))
}

derper_log_since() {
	k -n controlplane-derp logs deployment/derper --since-time="$1" 2>&1 | redact
}

pod_done() {
	local phase
	phase=$(k -n "$1" get pod "$2" -o 'jsonpath={.status.phase}' 2>/dev/null)
	[[ ${phase} == Succeeded || ${phase} == Failed ]]
}

sc7() {
	local ok=true obs="" c key hex t ip1 since
	SECTION=SC-7.oracle

	# a) DERP-only pings in both tenants.
	for c in alpha-c1:alpha-c2 bravo-c1:bravo-c2; do
		ts "${c%%:*}" ping --until-direct=false --c 5 --timeout 5s "${c##*:}"
		if ((RC != 0)) || ! grep -q 'via DERP(know-me)' "${OUT}"; then ok=false; fi
		obs="${obs}${c%%:*} -> ${c##*:}: exit ${RC} $(grep -m 2 '^pong' "${OUT}" | tr '\n' ' '); "
	done

	# b) a verify call per connecting node: the operator logs each decision
	#    (V(1), enabled for the run) with the node-key prefix. Both operator
	#    replicas serve /verify, so the logs of every pod are read.
	save_operator_logs operator-sc7.log
	for c in alpha-c1 alpha-c2 bravo-c1 bravo-c2; do
		key=$(client_key "${c}")
		hex=${key#nodekey:}
		hex=${hex:0:8}
		# The operator's decision label is "admit" or "deny"
		# (internal/verify DecisionAdmit/DecisionDeny), as in the
		# controlplane_verify_decisions_total metric.
		if grep -F "nodekey:${hex}" "${RUN_DIR}/logs/operator-sc7.log" | grep -F 'verify decision' |
			grep -Eq '"decision"[: ]*"admit"'; then
			obs="${obs}verify admit logged for ${c} (nodekey:${hex}…); "
		else
			ok=false
			obs="${obs}NO verify admit logged for ${c} (nodekey:${hex}…); "
		fi
	done

	#    M5 (review 6.4): any-admit-wins is observable per tenant: each of
	#    alpha and bravo admitted at least its two clients.
	local admits
	for t in alpha bravo; do
		admits=$(verify_metric controlplane_verify_tenant_admits_total "tenant=\"${t}\"")
		if ((admits < 2)); then ok=false; fi
		obs="${obs}controlplane_verify_tenant_admits_total{tenant=\"${t}\"} summed over operator pods = ${admits} (need >= 2); "
	done

	# c) every tenant's rendered DERP map: only derp.know-me.tools, no derp.urls.
	for t in alpha bravo; do
		run_cmd -- kubectl --context "${KCTX}" -n "tenant-${t}" get configmap headscale-config -o json
		cp "${OUT}" "${WORK}/cm-${t}.json"
		assert_run --stdin "${WORK}/cm-${t}.json" -- "${CHECKDERPMAP}" -host derp.know-me.tools
		((RC == 0)) || ok=false
		obs="${obs}checkderpmap ${t}: exit ${RC} $(cat "${OUT}" "${ERR}" | head -c 200 | tr '\n' ' '); "
	done

	# d) resolution from a client pod and the /derp/probe answer.
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients exec alpha-c1 -c tailscale -- nslookup derp.know-me.tools
	local resolved
	resolved=$(awk '/^Name:/ {f=1; next} f && /^Address/ {print $NF}' "${OUT}" | head -n 1)
	if [[ ${resolved} != "${DERP_IP}" || ${resolved} == "${GATEWAY_IP}" ]]; then ok=false; fi
	obs="${obs}alpha-c1 resolves derp.know-me.tools to ${resolved} (derper ${DERP_IP}, Gateway ${GATEWAY_IP}); "
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- \
		curl -sS --max-time 10 --cacert /etc/e2e-ca/ca.crt -o /dev/null -D - \
		-w '__IP__=%{remote_ip}\n__CODE__=%{http_code}\n' https://derp.know-me.tools/derp/probe
	local pcode pip
	pcode=$(sed -n 's/^__CODE__=//p' "${OUT}")
	pip=$(sed -n 's/^__IP__=//p' "${OUT}")
	if [[ ${pcode} != 200 || ${pip} != "${DERP_IP}" ]] || grep -qi '^server: envoy' "${OUT}" ||
		! grep -qi '^access-control-allow-origin: \*' "${OUT}"; then
		ok=false
	fi
	obs="${obs}GET https://derp.know-me.tools/derp/probe -> ${pcode} from ${pip}, derper headers $(grep -ci '^access-control-allow-origin' "${OUT}"), envoy server header $(grep -ci '^server: envoy' "${OUT}")"
	part SC-7 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"DERP-only pings alpha-c1->alpha-c2 and bravo-c1->bravo-c2 via DERP(know-me); operator verify decisions per node; per-tenant admits >= 2 for alpha and bravo; checkderpmap per tenant; DNS and /derp/probe from client pods" "${obs}"

	# e) Negative control 1: /verify unreachable -> fail closed.
	SECTION=SC-7.negativeControl
	ok=true
	obs=""
	restore_push restore_sc7_policy
	run_cmd -- kubectl --context "${KCTX}" -n controlplane-derp delete networkpolicy derper-egress-verify
	((RC == 0)) || ok=false
	# Pooled keep-alive connections can outlive the policy change: restart
	# the derper (deploy/components/derper/README.md, SC-7 procedures).
	run_cmd -- kubectl --context "${KCTX}" -n controlplane-derp rollout restart deployment/derper
	run_cmd --timeout 200 -- kubectl --context "${KCTX}" -n controlplane-derp rollout status deployment/derper --timeout=180s
	since=$(now)
	key=$(mint_preauth alpha) || key=""
	if [[ -z ${key} ]] || ! start_client alpha-c3 alpha "${key}"; then
		ok=false
		obs="${obs}alpha-c3 could not register with alpha (control plane path, independent of DERP); "
	else
		ip1=$(client_ipv4 alpha-c1)
		ts alpha-c3 ping --until-direct=false --c 3 --timeout 3s "${ip1}"
		local ping_rc=${RC}
		key=$(client_key alpha-c3)
		sleep 5
		derper_log_since "${since}" >"${RUN_DIR}/logs/derper-sc7-verify-blocked.log"
		local refused=no
		if grep -F "${key}" "${RUN_DIR}/logs/derper-sc7-verify-blocked.log" | grep -q 'rejected'; then refused=yes; fi
		if [[ ${ping_rc} == 0 || ${refused} == no ]]; then ok=false; fi
		obs="${obs}verify blocked: alpha-c3 DERP-only ping to alpha-c1 exit ${ping_rc}; derper refused ${key}: ${refused}; "
	fi
	unset key

	# Restore the policy and the derper before anything else runs.
	if restore_sc7_policy; then
		restore_pop restore_sc7_policy
	else
		ok=false
		obs="${obs}RESTORE of derper-egress-verify failed (left for the EXIT trap); "
	fi
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients delete pod alpha-c3 --ignore-not-found --wait=false

	# f) Negative control 2: a node key registered in no tenant, /verify reachable.
	local before after
	before=$(verify_metric controlplane_verify_decisions_total 'decision="deny"' 'reason="all_deny"')
	since=$(now)
	sed "s|__DERPPROBE_IMAGE__|${DERPPROBE_REF}|" "${E2E_DIR}/manifests/derpprobe.yaml" >"${WORK}/derpprobe.yaml"
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness delete pod derpprobe --ignore-not-found --wait=true
	run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/derpprobe.yaml"
	poll 180 5 pod_done e2e-harness derpprobe
	save_log e2e-harness pod/derpprobe derpprobe.log
	sleep 3
	derper_log_since "${since}" >"${RUN_DIR}/logs/derper-sc7-unregistered.log"
	after=$(verify_metric controlplane_verify_decisions_total 'decision="deny"' 'reason="all_deny"')
	local denied=no
	if grep -q 'rejected: admission controller' "${RUN_DIR}/logs/derper-sc7-unregistered.log"; then denied=yes; fi
	if [[ ${denied} == no ]] || ! perl -e 'exit(!($ARGV[1] > $ARGV[0]))' "${before}" "${after}"; then ok=false; fi
	obs="${obs}unregistered derpprobe keys: derper 'rejected: admission controller' lines: ${denied}; all_deny decisions ${before} -> ${after}"
	part SC-7 negativeControl "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"delete NetworkPolicy derper-egress-verify, restart derper, start alpha-c3 and DERP-ping alpha-c1; then restore and run derpprobe with fresh unregistered node keys" "${obs}"

	sc7_session_persistence
}

# sc7_session_persistence: R4 second half (review 6.4 M1, risk acceptance
# A4). Recorded, never a verdict: a node removed from its tenant keeps an
# established DERP session until it disconnects; expected to persist.
sc7_session_persistence() {
	SECTION=SC-7.r4
	local key ip1 nodeid pkey obs="" since closed persisted
	key=$(mint_preauth alpha) || key=""
	if [[ -z ${key} ]] || ! start_client alpha-c4 alpha "${key}"; then
		unset key
		observe SC-7 "R4 session persistence (A4)" "not observed: alpha-c4 could not join"
		return 0
	fi
	unset key
	ip1=$(client_ipv4 alpha-c1)
	ts alpha-c4 ping --until-direct=false --c 3 --timeout 3s "${ip1}"
	obs="before removal: alpha-c4 DERP ping to alpha-c1 exit ${RC}; "
	pkey=$(client_key alpha-c4)
	nodes alpha
	nodeid=$(jq -r '.nodes[] | select(.name == "alpha-c4") | .id' "${API_BODY}" | head -n 1)
	since=$(now)
	hs_api alpha "${ALPHA_ADMIN}" DELETE "/api/v1/node/${nodeid}"
	obs="${obs}DELETE /api/v1/node/${nodeid} (alpha-c4) -> HTTP ${API_CODE}; "
	sleep 15
	derper_log_since "${since}" >"${RUN_DIR}/logs/derper-sc7-r4.log"
	closed=no
	if grep -F "${pkey}" "${RUN_DIR}/logs/derper-sc7-r4.log" | grep -Eqi 'closed|disconnect|removing'; then closed=yes; fi
	ts alpha-c4 ping --until-direct=false --c 3 --timeout 3s "${ip1}"
	persisted=$([[ ${closed} == no ]] && echo yes || echo no)
	obs="${obs}15s after removal: derper logged a close for alpha-c4's key: ${closed}; alpha-c4 DERP ping to alpha-c1 exit ${RC}; session persisted (expected, accepted A4): ${persisted}"
	observe SC-7 "R4 session persistence after node removal (expected to persist; accepted A4, review 6.4 M1)" "${obs}"
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients delete pod alpha-c4 --ignore-not-found --wait=false
}

# ---------------------------------------------------------------------------
# SC-8 Concurrent creates get disjoint prefixes.

sc8_all_ready() {
	local t
	for t in sc8-1 sc8-2 sc8-3 sc8-4 sc8-5; do tenant_ready "${t}" || return 1; done
}

sc8() {
	local ok=true obs=""
	SECTION=SC-8.oracle
	run_cmd -- kubectl --context "${KCTX}" apply -f "${E2E_DIR}/manifests/sc8-tenants.yaml"
	((RC == 0)) || ok=false
	if ! poll 1200 10 sc8_all_ready; then
		ok=false
		obs="not all of sc8-1..sc8-5 Ready within 1200s: $(k get tenants 2>&1 | tr '\n' ';'); "
	fi
	local t
	for t in sc8-1 sc8-2 sc8-3 sc8-4 sc8-5; do register_tenant_secrets "${t}"; done
	run_cmd -- kubectl --context "${KCTX}" get tenants -o json
	save_evidence "${OUT}" "${RUN_DIR}/sc8-tenants.json"
	assert_run --stdin "${RUN_DIR}/sc8-tenants.json" -- "${ASSERT}" disjoint -require alpha,bravo,sc8-1,sc8-2,sc8-3,sc8-4,sc8-5
	((RC == 0)) || ok=false
	obs="${obs}disjoint: exit ${RC} $(cat "${OUT}" "${ERR}" | head -c 300 | tr '\n' ' '); prefixes: $(jq -c '[.items[] | {n: .metadata.name, v4: .status.ipv4Prefix, v6: .status.ipv6Prefix}]' "${RUN_DIR}/sc8-tenants.json")"
	part SC-8 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"one kubectl apply of five Tenants; all Ready; assert disjoint over every tenant (ipam.CheckDisjoint)" "${obs}"

	SECTION=SC-8.negativeControl
	ok=true
	assert_run --stdin "${E2E_DIR}/assert/testdata/sc8-tenants-overlap.json" -- "${ASSERT}" disjoint
	local fixture_rc=${RC}
	((fixture_rc == 1)) || ok=false
	run_cmd --timeout 600 -- bash -c 'cd "$1" && go test -count=1 -run "^TestInjectedConflictsStillDisjoint$" ./internal/ipam/' \
		sc8 "${REPO}/controlplane"
	((RC == 0)) || ok=false
	part SC-8 negativeControl "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"assert disjoint on fixture sc8-tenants-overlap.json (two tenants share 100.64.12.0/22); go test TestInjectedConflictsStillDisjoint" \
		"fixture exit ${fixture_rc} (expected 1); allocator conflict test exit ${RC} (expected 0)"
}

# ---------------------------------------------------------------------------
# SC-9 State survives restart.

alpha_same_nodes() {
	nodes alpha
	save_evidence "${API_BODY}" "${RUN_DIR}/sc9-nodes-after.json"
	[[ ${API_CODE} == 200 ]] || return 1
	assert_run -- "${ASSERT}" same-nodes -before "${RUN_DIR}/sc9-nodes-before.json" \
		-after "${RUN_DIR}/sc9-nodes-after.json" -names alpha-c1,alpha-c2
	((RC == 0))
}

sc9() {
	local verdict=FAIL obs
	SECTION=SC-9.oracle
	nodes alpha
	save_evidence "${API_BODY}" "${RUN_DIR}/sc9-nodes-before.json"
	run_cmd -- kubectl --context "${KCTX}" -n tenant-alpha delete pod -l app.kubernetes.io/name=headscale --wait=true
	run_cmd --timeout 360 -- kubectl --context "${KCTX}" -n tenant-alpha rollout status deployment/headscale --timeout=300s
	if poll 240 10 alpha_same_nodes; then verdict=PASS; fi
	obs="before: $(jq -c '[.nodes[] | select(.name|test("^alpha-c[12]$")) | {name, id, ipAddresses, online}]' "${RUN_DIR}/sc9-nodes-before.json" 2>/dev/null); after: $(jq -c '[.nodes[] | {name, id, ipAddresses, online}]' "${RUN_DIR}/sc9-nodes-after.json" 2>/dev/null); last assert: $(head -c 300 "${ERR}" | tr '\n' ' ')"
	part SC-9 oracle "${verdict}" "delete alpha's headscale pod; alpha-c1/alpha-c2 back online with the same id, keys and IPs (assert same-nodes)" "${obs}"

	SECTION=SC-9.negativeControl
	assert_run -- "${ASSERT}" same-nodes -before "${E2E_DIR}/assert/testdata/sc9-nodes-before.json" \
		-after "${E2E_DIR}/assert/testdata/sc9-nodes-after-no-pvc.json" -names alpha-c1,alpha-c2
	part SC-9 negativeControl "$([[ ${RC} == 1 ]] && echo PASS || echo FAIL)" \
		"same assertion on fixture sc9-nodes-after-no-pvc.json (restart without PVC: nodes re-registered)" \
		"exit ${RC} (expected 1): $(head -c 300 "${ERR}" | tr '\n' ' ')"
}

# ---------------------------------------------------------------------------
# SC-10 Per-tenant metrics.

sc10() {
	local ok=true obs="" t label n
	SECTION=SC-10.oracle
	for t in alpha bravo; do
		label=$(k -n "tenant-${t}" get svc headscale -o 'jsonpath={.metadata.labels.tenant}')
		run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- \
			curl -sS --max-time 10 "http://headscale.tenant-${t}.svc.cluster.local:9090/metrics"
		n=$(grep -c '^headscale_' "${OUT}" || true)
		if [[ ${label} != "${t}" || ${RC} != 0 || ${n:-0} -eq 0 ]]; then ok=false; fi
		obs="${obs}tenant-${t}/headscale label tenant=${label}, scrape exit ${RC}, ${n} headscale_ samples; "
	done
	part SC-10 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"scrape each tenant Service on :9090 from a metrics-scraper namespace; check label tenant=<name>" "${obs}"

	SECTION=SC-10.negativeControl
	run_cmd -- kubectl --context "${KCTX}" apply -f "${E2E_DIR}/manifests/sc10-decoy-service.yaml"
	run_cmd -- kubectl --context "${KCTX}" get svc -A -o json
	cp "${OUT}" "${WORK}/services.json"
	assert_run --stdin "${WORK}/services.json" -- "${ASSERT}" monitor-select \
		-servicemonitor "${REPO}/deploy/components/monitoring/servicemonitor.yaml" \
		-expect tenant-alpha/headscale,tenant-bravo/headscale -reject e2e-harness/headscale-decoy
	part SC-10 negativeControl "$([[ ${RC} == 0 ]] && echo PASS || echo FAIL)" \
		"Service e2e-harness/headscale-decoy (app.kubernetes.io/name=headscale, no tenant label) against the committed ServiceMonitor selector" \
		"exit ${RC}; selected: $(tr '\n' ' ' <"${OUT}"); $(head -c 200 "${ERR}" | tr '\n' ' ')"
}

# ---------------------------------------------------------------------------
# SC-11 Tenant credential confinement.

# psql_as USER DB PASSWORD: connect inside the Postgres pod over TCP
# (127.0.0.1, scram-sha-256). The password travels on the exec's stdin.
psql_as() {
	local pw="${WORK}/pw-${RANDOM}${RANDOM}"
	(umask 077 && printf '%s\n' "$3" >"${pw}")
	run_cmd --stdin "${pw}" -- kubectl --context "${KCTX}" -n controlplane-postgres exec -i postgres-0 -c postgres -- \
		sh -c 'IFS= read -r PGPASSWORD; export PGPASSWORD; exec psql -h 127.0.0.1 -U "$1" -d "$2" -v ON_ERROR_STOP=1 -tAc "select current_user"' \
		psql-as "$1" "$2"
	rm -f "${pw}"
}

sc11() {
	local ok=true obs="" bad shared role pass admin_user admin_pass
	SECTION=SC-11.oracle
	run_cmd --sensitive -- kubectl --context "${KCTX}" -n tenant-alpha get secrets -o json
	cp "${OUT}" "${WORK}/secrets-alpha.json"
	run_cmd --sensitive -- kubectl --context "${KCTX}" -n tenant-bravo get secrets -o json
	cp "${OUT}" "${WORK}/secrets-bravo.json"
	bad=$(jq -r '[.items[] | select(.metadata.labels["tenancy.know-me.tools/tenant"] != "alpha") | .metadata.name] | join(",")' "${WORK}/secrets-alpha.json")
	shared=$(jq -n --slurpfile a "${WORK}/secrets-alpha.json" --slurpfile b "${WORK}/secrets-bravo.json" '
		def creds: [.items[].data // {} | to_entries[]
			| select(.key == "api-key" or .key == "preauth-key" or .key == "HEADSCALE_DATABASE_POSTGRES_PASS" or .key == "HEADSCALE_DATABASE_POSTGRES_USER")
			| .value];
		($a[0] | creds) as $x | ($b[0] | creds) as $y | [$x[] | select(. as $v | $y | index($v))] | length')
	obs="tenant-alpha Secrets: $(jq -r '[.items[] | "\(.metadata.name)(tenant=\(.metadata.labels["tenancy.know-me.tools/tenant"] // "-"))"] | join(" ")' "${WORK}/secrets-alpha.json"); not alpha-labelled: [${bad}]; credential values shared with tenant-bravo: ${shared}; "
	[[ -z ${bad} && ${shared} == 0 ]] || ok=false
	rm -f "${WORK}/secrets-alpha.json" "${WORK}/secrets-bravo.json"

	role=$(secret_value tenant-alpha headscale-db HEADSCALE_DATABASE_POSTGRES_USER)
	pass=$(secret_value tenant-alpha headscale-db HEADSCALE_DATABASE_POSTGRES_PASS)
	register_secret "${pass}"
	psql_as "${role}" hs_alpha "${pass}"
	local own_rc=${RC}
	psql_as "${role}" hs_bravo "${pass}"
	local cross_rc=${RC} denied=no
	if grep -qi 'permission denied' "${ERR}"; then denied=yes; fi
	unset pass
	obs="${obs}${role} -> hs_alpha exit ${own_rc} (credentials valid); ${role} -> hs_bravo exit ${cross_rc}, permission denied: ${denied} ($(head -c 200 "${ERR}" | tr '\n' ' '))"
	if ((own_rc != 0)); then
		part SC-11 oracle BLOCKED "alpha's role on its own database (validity check), then on hs_bravo" "${obs}"
	else
		[[ ${cross_rc} != 0 && ${denied} == yes ]] || ok=false
		part SC-11 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
			"list Secrets in tenant-alpha; alpha's database role connects to hs_bravo" "${obs}"
	fi

	SECTION=SC-11.negativeControl
	admin_user=$(secret_value controlplane-postgres postgres-superuser user)
	admin_pass=$(secret_value controlplane-postgres postgres-superuser password)
	register_secret "${admin_pass}"
	psql_as "${admin_user}" hs_bravo "${admin_pass}"
	unset admin_pass
	part SC-11 negativeControl "$([[ ${RC} == 0 ]] && echo PASS || echo FAIL)" \
		"the admin role connects to hs_bravo" "exit ${RC}: $(cat "${OUT}" "${ERR}" | head -c 200 | tr '\n' ' ')"
}
