# shellcheck shell=bash
# OpenSpec change lifecycle-acceptance, task 6.2: the lifecycle scenarios
# LC-1..LC-7 and SEC-9 (contract, .kbd-orchestrator/phases/
# tenant-lifecycle-hardening/plan.md "Contract binding"), the checks
# proposed in threat-model section 8.5 (LC-8, LC-9, SEC-10..SEC-13; adopted
# through a signed amendment) and REG-1. Sourced by run.sh after
# scenarios.sh and security.sh, whose helpers it uses. Each function
# records its oracle and negative control with part(); run_scenario
# (common.sh) combines them. Every Tenant is deleted through the operator
# (`kubectl delete tenant`), never by editing finalizers.
#
# Ordering (run.sh): SEC-9; lc_prepare (eta, theta, iota and the SEC-10 and
# SEC-11 fixtures); LC-1, which deletes gamma, eta, theta, iota and
# sc8-1..sc8-5 together so their grace periods overlap; LC-9, LC-2, SEC-10,
# SEC-11 as those purges complete; LC-3 (delta, against the ledger read
# just before); lc_create_b (epsilon, zeta, kappa, sec13, sec10b start
# converging); LC-4, LC-5, SEC-12; SEC-14 (lib/purge_tamper.sh); then the
# scenarios that weaken shared state one at a time with nothing else in a
# purge: LC-6 (operator->Postgres egress), LC-7 (leader kill), LC-8
# (malformed ledger key), SEC-13 (namespace guard binding removed), SEC-15
# (hs_bravo tampered; lib/purge_tamper.sh); REG-1 last.

LEDGER_NS=controlplane-system
LEDGER_CM=tenant-address-ledger
OPERATOR_LEASE=controlplane.tenancy.know-me.tools
FINALIZER=tenancy.know-me.tools/deletion-guard
# The group LC-1 deletes at once (gamma first, separately timed).
LC_GROUP="eta theta iota sc8-1 sc8-2 sc8-3 sc8-4 sc8-5"

# ---------------------------------------------------------------------------
# Helpers.

# db_name TENANT: hs_<name> with hyphens mapped to underscores.
db_name() {
	local n=${1//-/_}
	printf 'hs_%s' "${n}"
}

# iso_epoch RFC3339: seconds since the epoch ("" when unparseable).
iso_epoch() {
	jq -rn --arg t "$1" '$t | sub("\\.[0-9]+"; "") | fromdateiso8601' 2>/dev/null
}

# wait_until EPOCH: sleep until the host clock reaches EPOCH.
wait_until() {
	while (($(epoch) < $1)); do sleep 2; done
}

# pg_count SQL: a count(*) as the Postgres superuser; "?" on any failure.
# pg_admin_load must have run in the calling shell.
pg_count() {
	local v
	pg_admin postgres "$1"
	v=$(tr -d '[:space:]' <"${OUT}")
	if ((RC == 0)) && [[ ${v} =~ ^[0-9]+$ ]]; then printf '%s' "${v}"; else printf '?'; fi
}

db_count() { pg_count "select count(*) from pg_catalog.pg_database where datname = '$1'"; }
role_count() { pg_count "select count(*) from pg_catalog.pg_roles where rolname = '$1'"; }

# ledger_snapshot FILE: the address ledger ConfigMap as JSON (not secret:
# tenant names and prefixes).
ledger_snapshot() {
	run_cmd -- kubectl --context "${KCTX}" -n "${LEDGER_NS}" get configmap "${LEDGER_CM}" -o json
	((RC == 0)) || return 1
	cp "${OUT}" "$1"
}

# ledger_alloc FILE TENANT: the tenant's live allocation entry, or "".
ledger_alloc() { jq -r --arg t "$2" '.data[$t] // ""' "$1" 2>/dev/null; }

# ledger_qrecords FILE TENANT: the tenant's quarantine records
# (quarantine.<tenant>.<n>) as a JSON array.
ledger_qrecords() {
	jq -c --arg p "quarantine.$2." \
		'[(.data // {}) | to_entries[] | select(.key | startswith($p)) | .value | (try fromjson catch {malformed: .})]' \
		"$1" 2>/dev/null || echo '[]'
}

# lc_remember_prefixes TENANT: keep the tenant's status prefixes for the
# purge checks after the Tenant is gone.
lc_remember_prefixes() {
	k get tenant "$1" -o 'jsonpath={.status.ipv4Prefix} {.status.ipv6Prefix}' >"${WORK}/lc-prefix-$1" 2>/dev/null
}

# lc_prefix TENANT 1|2: the remembered IPv4 (1) or IPv6 (2) prefix.
lc_prefix() { cut -d' ' -f"$2" "${WORK}/lc-prefix-$1" 2>/dev/null; }

has_purge_after() { [[ -n $(k get tenant "$1" -o 'jsonpath={.status.purgeAfter}' 2>/dev/null) ]]; }

# lc_delete NAME: `kubectl delete tenant NAME --wait=false`, then (up to
# 60s) the deletion timestamp and status.purgeAfter, kept as epochs in
# ${WORK}/lc-times-NAME ("D P").
lc_delete() {
	run_cmd -- kubectl --context "${KCTX}" delete tenant "$1" --wait=false
	((RC == 0)) || return 1
	poll 60 2 has_purge_after "$1" || return 1
	local d p
	d=$(k get tenant "$1" -o 'jsonpath={.metadata.deletionTimestamp}' 2>/dev/null)
	p=$(k get tenant "$1" -o 'jsonpath={.status.purgeAfter}' 2>/dev/null)
	printf '%s %s\n' "$(iso_epoch "${d}")" "$(iso_epoch "${p}")" >"${WORK}/lc-times-$1"
}

# lc_time NAME 1|2: deletion timestamp (1) or purgeAfter (2) as an epoch.
lc_time() { cut -d' ' -f"$2" "${WORK}/lc-times-$1" 2>/dev/null; }

# wait_tenant_ready NAME SECONDS: Ready=True, then register its secrets.
wait_tenant_ready() {
	run_cmd --timeout $(($2 + 60)) -- kubectl --context "${KCTX}" wait "tenant/$1" --for=condition=Ready "--timeout=$2s"
	((RC == 0)) || return 1
	register_tenant_secrets "$1"
}

# deleting_is TENANT STATUS/REASON: the Deleting condition reads so.
deleting_is() { [[ $(condition_reason "$1" Deleting) == "$2" ]]; }

deleting_message() {
	k get tenant "$1" -o json 2>/dev/null |
		jq -r '(.status.conditions // [])[] | select(.type == "Deleting") | .message' | head -c 600
}

# purge_complete TENANT V4 V6: the LC-2 oracle for TENANT. Sets PURGE_OBS;
# returns 0 only when the Tenant and namespace tenant-<t> are gone,
# pg_database and pg_roles hold no hs_<t>, the ledger holds no allocation
# for it and exactly one quarantine record with both previous prefixes and
# releasedAt set.
PURGE_OBS=""
purge_complete() {
	local t=$1 v4=$2 v6=$3 db ok=0 tn=gone ns=gone dbc rc alloc recs n rv4 rv6 rel
	db=$(db_name "${t}")
	tenant_absent "${t}" || { tn=present; ok=1; }
	if k get namespace "tenant-${t}" >/dev/null 2>&1; then ns=present; ok=1; fi
	dbc=$(db_count "${db}")
	rc=$(role_count "${db}")
	[[ ${dbc} == 0 && ${rc} == 0 ]] || ok=1
	if ledger_snapshot "${WORK}/ledger-${t}.json"; then
		save_evidence "${WORK}/ledger-${t}.json" "${RUN_DIR}/ledger-after-${t}.json"
		alloc=$(ledger_alloc "${WORK}/ledger-${t}.json" "${t}")
		recs=$(ledger_qrecords "${WORK}/ledger-${t}.json" "${t}")
	else
		alloc="(ledger unreadable)"
		recs='[]'
		ok=1
	fi
	n=$(jq length <<<"${recs}")
	rv4=$(jq -r '.[0].ipv4 // ""' <<<"${recs}")
	rv6=$(jq -r '.[0].ipv6 // ""' <<<"${recs}")
	rel=$(jq -r '.[0].releasedAt // ""' <<<"${recs}")
	[[ -z ${alloc} ]] || ok=1
	[[ ${n} == 1 && -n ${v4} && -n ${v6} && ${rv4} == "${v4}" && ${rv6} == "${v6}" && -n ${rel} ]] || ok=1
	PURGE_OBS="Tenant ${t} ${tn}; namespace tenant-${t} ${ns}; pg_database ${db}: ${dbc}, pg_roles ${db}: ${rc}; ledger allocation for ${t}: ${alloc:-none}; quarantine records for ${t}: ${n} ${recs} (expected exactly one with ipv4 ${v4:-?} and ipv6 ${v6:-?} and releasedAt set)"
	return "${ok}"
}

# gw_health TENANT: HTTP code of https://<tenant>.know-me.tools/health
# through the Gateway, from the toolbox (000 when no answer).
gw_health() {
	run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- \
		curl -sS -o /dev/null -w '%{http_code}' --max-time 10 --cacert /etc/e2e-ca/ca.crt "https://$1.know-me.tools/health"
	local c
	c=$(tr -dc '0-9' <"${OUT}" | tail -c 3)
	printf '%s' "${c:-000}"
}

# deploy_replicas TENANT: spec.replicas of tenant-<t>/headscale ("" when absent).
deploy_replicas() { k -n "tenant-$1" get deploy headscale -o 'jsonpath={.spec.replicas}' 2>/dev/null; }

# route_count TENANT: HTTPRoutes in tenant-<t>.
route_count() { k -n "tenant-$1" get httproutes -o name 2>/dev/null | grep -c . || true; }

# headscale_pod TENANT: "<uid> <image>" of the tenant's running headscale pod.
headscale_pod() {
	k -n "tenant-$1" get pods -l app.kubernetes.io/name=headscale -o json 2>/dev/null |
		jq -r '[.items[] | select(.metadata.deletionTimestamp == null)][0] | "\(.metadata.uid // "") \(.spec.containers[0].image // "")"'
}

# ---------------------------------------------------------------------------
# Registered-key relay probe (design decision 3).

# node_private_key CLIENT: the client's node private key (privkey:<64 hex>)
# from tailscaled's state file in its pod. The state file is read with
# --sensitive output, kept only in a mode-600 file under ${WORK} and
# deleted at once; the key is registered for redaction (also its bare hex)
# before it is printed to the caller's command substitution.
node_private_key() {
	local f="${WORK}/state-${RANDOM}${RANDOM}.json" v
	run_cmd --sensitive -- kubectl --context "${KCTX}" -n e2e-clients exec "$1" -c tailscale -- \
		cat /var/lib/tailscale/state/tailscaled.state
	if ((RC != 0)); then
		rm -f "${OUT}"
		return 1
	fi
	(umask 077 && cp "${OUT}" "${f}")
	rm -f "${OUT}"
	# Values of the file store are base64; _current-profile names the
	# profile whose prefs carry Config.PrivateNodeKey (ipn.Prefs.Persist).
	v=$(jq -r '
		((.["_current-profile"] // null) | if . == null then null else @base64d end) as $cur
		| ($cur // ([keys[] | select(startswith("profile-"))][0])) as $p
		| if $p == null then empty else (.[$p] // "" | @base64d | fromjson | .Config.PrivateNodeKey // empty) end' \
		"${f}" 2>/dev/null)
	rm -f "${f}"
	[[ ${v} =~ ^privkey:[0-9a-f]{64}$ ]] || return 1
	register_secret "${v}"
	register_secret "${v#privkey:}"
	printf '%s' "${v}"
}

PROBE_ADMITTED='?'
PROBE_REFUSED='?'
PROBE_ERRORS='?'
PROBE_KEY=""
PROBE_SUMMARY=""

# relay_probe NAME PRIVKEY [ATTEMPTS]: run manifests/relayprobe.yaml (the
# derpflood image in -key-file mode) as pod NAME in e2e-clients with
# PRIVKEY, ATTEMPTS connections 2s apart (default 3). The key travels in a
# labelled Secret created from a private file and deleted right after.
# Sets PROBE_ADMITTED, PROBE_REFUSED, PROBE_ERRORS, PROBE_KEY (the public
# key probed) and PROBE_SUMMARY; returns non-zero when the probe did not
# run to its summary (a harness problem).
relay_probe() {
	local name=$1 key=$2 n=${3:-3} line
	PROBE_ADMITTED='?' PROBE_REFUSED='?' PROBE_ERRORS='?' PROBE_KEY="" PROBE_SUMMARY=""
	key_secret "${name}-key" "${key}" || return 1
	sed -e "s|__NAME__|${name}|g" -e "s|__SECRET__|${name}-key|g" -e "s|__ATTEMPTS__|${n}|g" \
		-e "s|__DERPFLOOD_IMAGE__|${DERPFLOOD_REF}|g" "${E2E_DIR}/manifests/relayprobe.yaml" >"${WORK}/${name}.yaml"
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients delete pod "${name}" --ignore-not-found --wait=true
	run_cmd -- kubectl --context "${KCTX}" apply -f "${WORK}/${name}.yaml"
	if ((RC != 0)); then
		drop_key_secret "${name}-key"
		return 1
	fi
	poll 180 3 pod_done e2e-clients "${name}"
	save_log e2e-clients "pod/${name}" "${name}.log"
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients delete pod "${name}" --ignore-not-found --wait=false
	drop_key_secret "${name}-key"
	line=$(grep '^{' "${RUN_DIR}/logs/${name}.log" | tail -n 1)
	[[ -n ${line} ]] && jq -e . >/dev/null 2>&1 <<<"${line}" || return 1
	PROBE_SUMMARY=${line}
	PROBE_ADMITTED=$(jq -r '.admitted' <<<"${line}")
	PROBE_REFUSED=$(jq -r '.refused' <<<"${line}")
	PROBE_ERRORS=$(jq -r '.connectErrors' <<<"${line}")
	PROBE_KEY=$(jq -r '.nodeKey // ""' <<<"${line}")
	return 0
}

# probe_all_admitted N / probe_all_refused N: every one of N connections.
probe_all_admitted() { [[ ${PROBE_ADMITTED} == "$1" && ${PROBE_REFUSED} == 0 && ${PROBE_ERRORS} == 0 ]]; }
probe_all_refused() { [[ ${PROBE_REFUSED} == "$1" && ${PROBE_ADMITTED} == 0 && ${PROBE_ERRORS} == 0 ]]; }

# probe_text LABEL: the last relay_probe result for the evidence.
probe_text() {
	printf 'probe %s with %s: admitted %s, refused %s, connect errors %s' \
		"$1" "${PROBE_KEY:-?}" "${PROBE_ADMITTED}" "${PROBE_REFUSED}" "${PROBE_ERRORS}"
}

# operator_logs_since SINCE FILE: every operator pod's log since SINCE,
# redacted, into logs/FILE.
operator_logs_since() {
	k -n controlplane-system logs -l app.kubernetes.io/name=controlplane-operator --since-time="$1" \
		--tail=-1 --prefix --max-log-requests=10 2>&1 | redact >"${RUN_DIR}/logs/$2"
}

# decision_logged FILE NODEKEY DECISION [REASON]: a `verify decision` line
# for the node key's 8-hex prefix with that decision (and reason).
decision_logged() {
	local hex=${2#nodekey:} lines
	hex=${hex:0:8}
	lines=$(grep -F "nodekey:${hex}" "${RUN_DIR}/logs/$1" | grep -F 'verify decision' | grep -E "\"decision\"[: ]*\"$3\"")
	if [[ -n ${4:-} ]]; then lines=$(grep -E "\"reason\"[: ]*\"$4\"" <<<"${lines}"); fi
	[[ -n ${lines} ]]
}

deny_metric() { verify_metric controlplane_verify_decisions_total 'decision="deny"' "reason=\"$1\""; }

# ---------------------------------------------------------------------------
# Per-replica attribution (lead correction to 6.2). Deny attribution
# (tenant_deleting, tenant_suspended) is in-memory per operator replica:
# only a replica that admitted the key knows its tenant. Before a
# transition the key is probed until EVERY replica has logged an admit for
# it, each replica's log read on its own; afterwards the replica that
# answered is named and per-replica counter deltas are recorded.

# PRIME_MAX_WAVES caps the priming probe waves.
PRIME_MAX_WAVES=20
# Waves per probe pod; the replicas' logs are checked after each pod.
PRIME_BATCH=5

# operator_pod_names: the operator pods, one name per line.
operator_pod_names() {
	k -n controlplane-system get pods -l app.kubernetes.io/name=controlplane-operator \
		-o 'jsonpath={range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null | grep -v '^$'
}

# pod_log_since POD SINCE FILE: one operator pod's log since SINCE,
# redacted, into logs/FILE.
pod_log_since() {
	k -n controlplane-system logs "pod/$1" --since-time="$2" --tail=-1 2>&1 | redact >"${RUN_DIR}/logs/$3"
}

# replicas_logged LABEL SINCE NODEKEY DECISION [REASON]: read each operator
# pod's log since SINCE separately (logs/LABEL-<pod>.log) and set
# LOGGED_PODS and UNLOGGED_PODS (space-separated) by whether that pod logged
# the decision (and reason) for the node key.
LOGGED_PODS=""
UNLOGGED_PODS=""
replicas_logged() {
	local label=$1 since=$2 key=$3 decision=$4 reason=${5:-} pod
	LOGGED_PODS=""
	UNLOGGED_PODS=""
	for pod in $(operator_pod_names); do
		pod_log_since "${pod}" "${since}" "${label}-${pod}.log"
		if decision_logged "${label}-${pod}.log" "${key}" "${decision}" ${reason:+"${reason}"}; then
			LOGGED_PODS="${LOGGED_PODS}${pod} "
		else
			UNLOGGED_PODS="${UNLOGGED_PODS}${pod} "
		fi
	done
}

# deny_by_pod FILE REASON: "<pod> <value>" lines of
# controlplane_verify_decisions_total{decision="deny",reason=REASON},
# scraped from each operator pod's own /metrics (ERR when it failed).
deny_by_pod() {
	local out=$1 reason=$2 name ip f
	: >"${out}"
	k -n controlplane-system get pods -l app.kubernetes.io/name=controlplane-operator \
		-o 'jsonpath={range .items[*]}{.metadata.name} {.status.podIP}{"\n"}{end}' 2>/dev/null >"${WORK}/deny-pods.txt"
	while read -r name ip; do
		[[ -n ${name} ]] || continue
		run_cmd -- kubectl --context "${KCTX}" -n e2e-harness exec toolbox -- curl -sS --max-time 10 "http://${ip}:8080/metrics"
		if ((RC != 0)) || [[ -z ${ip} ]]; then
			printf '%s ERR\n' "${name}" >>"${out}"
			continue
		fi
		f="${WORK}/deny-m-${RANDOM}${RANDOM}.txt"
		cp "${OUT}" "${f}"
		printf '%s %s\n' "${name}" "$(metric_sum "${f}" controlplane_verify_decisions_total 'decision="deny"' "reason=\"${reason}\"")" >>"${out}"
		rm -f "${f}"
	done <"${WORK}/deny-pods.txt"
}

# deny_deltas BEFORE AFTER: "pod=+delta ..." per pod in AFTER; sets
# DENY_DELTA_SUM (unknown when a scrape failed).
DENY_DELTA_SUM=0
deny_deltas() {
	local out
	out=$(awk 'NR == FNR { b[$1] = $2; next }
		{ if ($2 == "ERR" || b[$1] == "ERR") { printf "%s=unknown ", $1; u = 1; next }
		  d = $2 - ((($1) in b) ? b[$1] : 0); s += d; printf "%s=+%d ", $1, d }
		END { printf "|%s", (u ? "unknown" : s + 0) }' "$1" "$2")
	DENY_DELTA_SUM=${out##*|}
	printf '%s' "${out%|*}"
}

# prime_admits LABEL PRIVKEY NODEKEY: probe the registered key in batches
# of PRIME_BATCH waves, at most PRIME_MAX_WAVES, until every operator
# replica has logged `verify decision=admit` for it (each replica's log
# read separately). Every probe connection must be admitted. Sets
# PRIME_RESULT (PASS, FAIL or INCONCLUSIVE: not every replica admitted
# within the cap) and PRIME_OBS. Spreading across replicas is left to the
# derper's own /verify client and the Service; the harness does not force
# it.
PRIME_RESULT=""
PRIME_OBS=""
PRIMED_PODS=""
prime_admits() {
	local label=$1 key=$2 pub=$3 since waves=0 batch=0 admitted=0 attempted=0
	since=$(now)
	PRIME_RESULT=INCONCLUSIVE
	while ((waves < PRIME_MAX_WAVES)); do
		batch=$((batch + 1))
		if ! relay_probe "${label}-prime-${batch}" "${key}" "${PRIME_BATCH}" || [[ ${PROBE_KEY} != "${pub}" ]]; then
			PRIME_RESULT=FAIL
			PRIME_OBS="priming probe ${batch} did not run or probed ${PROBE_KEY:-?} instead of ${pub}; "
			return
		fi
		waves=$((waves + PRIME_BATCH))
		attempted=$((attempted + PRIME_BATCH))
		admitted=$((admitted + PROBE_ADMITTED))
		if ! probe_all_admitted "${PRIME_BATCH}"; then
			PRIME_RESULT=FAIL
			PRIME_OBS="priming probe ${batch}: $(probe_text "${label}") (every connection must be admitted before the transition); "
			return
		fi
		sleep 2
		replicas_logged "${label}-prime" "${since}" "${pub}" admit
		if [[ -z ${UNLOGGED_PODS} && -n ${LOGGED_PODS} ]]; then
			PRIME_RESULT=PASS
			break
		fi
	done
	PRIMED_PODS=${LOGGED_PODS}
	PRIME_OBS="priming: ${waves} probe waves (cap ${PRIME_MAX_WAVES}), ${admitted}/${attempted} admitted; replicas that logged verify decision=admit for ${pub:0:16}…: [${LOGGED_PODS}], not: [${UNLOGGED_PODS}]; "
	[[ ${PRIME_RESULT} == PASS ]] || PRIME_OBS="${PRIME_OBS}not every replica admitted the key (the derper's /verify client may keep one connection); the verdict then requires every replica that denies after the transition to be a primed one (contract amendment 3); "
}

# answered_by_primed LABEL SINCE NODEKEY REASON: after a transition, true
# when at least one replica denied NODEKEY, every replica that logged any
# deny for it was primed (PRIMED_PODS), and every such deny carried REASON.
# Sets ANSWER_OBS. Leaves LOGGED_PODS/UNLOGGED_PODS for REASON.
ANSWER_OBS=""
answered_by_primed() {
	local label=$1 since=$2 key=$3 reason=$4 any pod okp=true
	replicas_logged "${label}-anydeny" "${since}" "${key}" deny
	any=${LOGGED_PODS}
	replicas_logged "${label}" "${since}" "${key}" deny "${reason}"
	[[ -n ${any} ]] || okp=false
	for pod in ${any}; do
		[[ " ${PRIMED_PODS} " == *" ${pod} "* && " ${LOGGED_PODS} " == *" ${pod} "* ]] || okp=false
	done
	ANSWER_OBS="replicas that denied the key after the transition (any reason): [${any}]; with reason ${reason}: [${LOGGED_PODS}]; primed before: [${PRIMED_PODS}] -> answered only by primed replicas with the attributed reason: ${okp}; "
	[[ ${okp} == true ]]
}

# lc_verdict OK PRIME [ANSWERED]: FAIL when a check failed or priming
# failed; PASS when priming reached every replica, or when it did not but
# ANSWERED is true (every replica that denied after the transition had been
# primed and denied with the attributed reason); else INCONCLUSIVE.
lc_verdict() {
	if [[ $1 != true || $2 == FAIL ]]; then
		echo FAIL
	elif [[ $2 == PASS || ${3:-false} == true ]]; then
		echo PASS
	else
		echo INCONCLUSIVE
	fi
}

# ---------------------------------------------------------------------------
# SEC-9 Operator namespace deletion is confined (contract; L2 extended).

restore_sec9() {
	local rc=0
	run_cmd -- kubectl --context "${KCTX}" delete namespace tenant-fake --ignore-not-found --wait=false
	((RC == 0)) || rc=1
	run_cmd -- kubectl --context "${KCTX}" delete namespace sec9-plain --ignore-not-found --wait=false
	((RC == 0)) || rc=1
	((rc == 0))
}

# dry_delete_as_operator NAMESPACE: server-side dry-run delete as the
# operator ServiceAccount; RC and ERR as run_cmd leaves them.
dry_delete_as_operator() {
	run_cmd -- kubectl --context "${KCTX}" delete namespace "$1" --dry-run=server --as "${SA_OPERATOR}"
}

sec9() {
	local ok=true obs="" pol bind fp rule acts mr v
	SECTION=SEC-9.oracle
	run_cmd -- kubectl --context "${KCTX}" get validatingadmissionpolicy tenant-namespace-identity -o json
	pol=${OUT}
	fp=$(jq -r '.spec.failurePolicy // ""' "${pol}" 2>/dev/null)
	rule=$(jq -r '[.spec.matchConstraints.resourceRules[]? | select((.resources | index("namespaces")) and (.operations | index("DELETE")))] | length' "${pol}" 2>/dev/null)
	run_cmd -- kubectl --context "${KCTX}" get validatingadmissionpolicybinding tenant-namespace-identity -o json
	bind=${OUT}
	acts=$(jq -r '(.spec.validationActions // []) | join(",")' "${bind}" 2>/dev/null)
	mr=$(jq -r 'if .spec.matchResources == null then "absent" else (.spec.matchResources | tostring) end' "${bind}" 2>/dev/null)
	[[ ${fp} == Fail && ${rule:-0} -ge 1 && ,${acts}, == *,Deny,* && ${mr} == absent ]] || ok=false
	obs="policy tenant-namespace-identity failurePolicy=${fp:-?}, rules matching namespaces DELETE: ${rule:-?}; binding validationActions=[${acts}], matchResources ${mr:-?} (must be absent: nothing excluded); "

	# default: Kubernetes' NamespaceLifecycle refuses deleting default before
	# any admission policy runs, so only the refusal is required here; which
	# component refused is recorded. The policy itself is proven on an
	# ordinary non-tenant namespace (sec9-plain) below (contract amendment 2).
	dry_delete_as_operator default
	[[ ${RC} != 0 ]] || ok=false
	obs="${obs}dry-run delete namespace default as the operator: exit ${RC} ($(head -c 240 "${ERR}" | tr '\n' ' ')); "

	restore_push restore_sec9
	run_cmd -- kubectl --context "${KCTX}" create namespace sec9-plain
	v=${RC}
	if ((v != 0)); then
		ok=false
		obs="${obs}creating non-tenant namespace sec9-plain failed (exit ${v}); "
	else
		dry_delete_as_operator sec9-plain
		[[ ${RC} != 0 ]] && grep -q 'tenant-namespace-identity' "${ERR}" || ok=false
		obs="${obs}dry-run delete of non-tenant namespace sec9-plain as the operator: exit ${RC} ($(head -c 240 "${ERR}" | tr '\n' ' ')); "
	fi
	run_cmd -- kubectl --context "${KCTX}" create namespace tenant-fake
	v=${RC}
	dry_delete_as_operator tenant-fake
	if ((v != 0)); then
		ok=false
		obs="${obs}creating unlabelled namespace tenant-fake failed (exit ${v}); "
	else
		[[ ${RC} != 0 ]] && grep -q 'tenant-namespace-identity' "${ERR}" || ok=false
		obs="${obs}dry-run delete of unlabelled namespace tenant-fake as the operator: exit ${RC} ($(head -c 240 "${ERR}" | tr '\n' ' ')); "
	fi
	if restore_sec9; then restore_pop restore_sec9; fi
	part SEC-9 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"policy tenant-namespace-identity has failurePolicy Fail and matches namespace DELETE; its binding exists with validationActions Deny and no matchResources; kubectl delete namespace --dry-run=server --as ${SA_OPERATOR}: default is refused (by Kubernetes namespace protection or the policy), and non-tenant sec9-plain and unlabelled tenant-fake are both refused by tenant-namespace-identity" \
		"${obs}"

	SECTION=SEC-9.negativeControl
	dry_delete_as_operator tenant-alpha
	local drc=${RC} phase
	phase=$(k get namespace tenant-alpha -o 'jsonpath={.status.phase}' 2>/dev/null)
	part SEC-9 negativeControl "$([[ ${drc} == 0 && ${phase} == Active ]] && echo PASS || echo FAIL)" \
		"the same dry-run delete as the operator on tenant-alpha (labelled, tenant-uid annotated) is allowed" \
		"exit ${drc} ($(head -c 240 "${ERR}" | tr '\n' ' ')); tenant-alpha phase afterwards: ${phase:-?} (dry-run: not deleted)"
}

# ---------------------------------------------------------------------------
# Preparation of the first deletion group: eta (SEC-10), theta (SEC-11),
# iota (LC-9). gamma exists since bring-up; sc8-1..sc8-5 since SC-8. The
# SEC-10 and SEC-11 negative controls are the fixtures themselves (the
# tamper and the grant took effect) and are recorded here, before the
# deletes.

lc_prepare() {
	[[ ${STOP} == false ]] || return 0
	SECTION=lifecycle.prepare
	log "lifecycle: prepare eta, theta, iota and the SEC-10/SEC-11 fixtures"
	pg_admin_load || return 0
	create_tenant eta
	create_tenant theta
	create_tenant iota "${E2E_DIR}/manifests/lc9-iota-tenant.yaml"
	local t
	for t in eta theta iota; do
		wait_tenant_ready "${t}" 900 || log "lifecycle: tenant ${t} not Ready within 900s"
	done
	for t in gamma ${LC_GROUP}; do lc_remember_prefixes "${t}"; done
	sec10_fixture
	sec11_fixture
}

# SEC-10 fixture: as tenant role hs_eta, null the database's ownership
# stamp (threat model L3).
sec10_fixture() {
	SECTION=SEC-10.negativeControl
	local uid role pass before after crc
	if ! tenant_ready eta; then
		part SEC-10 negativeControl BLOCKED "tenant eta Ready" "eta is not Ready: $(condition_reason eta Ready)"
		return
	fi
	uid=$(k get tenant eta -o 'jsonpath={.metadata.uid}')
	pg_admin postgres "select coalesce(pg_catalog.shobj_description(oid, 'pg_database'), '<null>') from pg_catalog.pg_database where datname = 'hs_eta'"
	before=$(tr -d '\n' <"${OUT}")
	role=$(secret_value tenant-eta headscale-db HEADSCALE_DATABASE_POSTGRES_USER)
	pass=$(secret_value tenant-eta headscale-db HEADSCALE_DATABASE_POSTGRES_PASS)
	register_secret "${pass}"
	psql_sql "${role}" hs_eta "${pass}" 'COMMENT ON DATABASE hs_eta IS NULL'
	crc=${RC}
	unset pass
	pg_admin postgres "select coalesce(pg_catalog.shobj_description(oid, 'pg_database'), '<null>') from pg_catalog.pg_database where datname = 'hs_eta'"
	after=$(tr -d '\n' <"${OUT}")
	part SEC-10 negativeControl \
		"$([[ ${before} == *"tenant-uid=${uid}"* && ${crc} == 0 && ${after} == '<null>' ]] && echo PASS || echo FAIL)" \
		"the tamper takes effect: hs_eta carries eta's ownership stamp, then tenant role ${role} runs COMMENT ON DATABASE hs_eta IS NULL" \
		"stamp before: ${before}; COMMENT as ${role}: exit ${crc} ($(head -c 200 "${ERR}" | tr '\n' ' ')); stamp after: ${after}"
}

# SEC-11 fixture: bravo's owner role grants a table in hs_bravo to
# hs_theta (threat model L4).
sec11_fixture() {
	SECTION=SEC-11.negativeControl
	local brole bpass c1 c2 priv dep
	if ! tenant_ready theta; then
		part SEC-11 negativeControl BLOCKED "tenant theta Ready" "theta is not Ready: $(condition_reason theta Ready)"
		return
	fi
	brole=$(secret_value tenant-bravo headscale-db HEADSCALE_DATABASE_POSTGRES_USER)
	bpass=$(secret_value tenant-bravo headscale-db HEADSCALE_DATABASE_POSTGRES_PASS)
	register_secret "${bpass}"
	psql_sql "${brole}" hs_bravo "${bpass}" 'CREATE TABLE IF NOT EXISTS public.e2e_sec11 (id int)'
	c1=${RC}
	psql_sql "${brole}" hs_bravo "${bpass}" 'GRANT SELECT ON public.e2e_sec11 TO hs_theta'
	c2=${RC}
	unset bpass
	pg_admin hs_bravo "select pg_catalog.has_table_privilege('hs_theta', 'public.e2e_sec11', 'SELECT')"
	priv=$(tr -d '[:space:]' <"${OUT}")
	dep=$(pg_count "select count(*) from pg_catalog.pg_shdepend d join pg_catalog.pg_database db on db.oid = d.dbid join pg_catalog.pg_roles r on r.oid = d.refobjid where r.rolname = 'hs_theta' and db.datname = 'hs_bravo'")
	part SEC-11 negativeControl \
		"$([[ ${c1} == 0 && ${c2} == 0 && ${priv} == t && ${dep} =~ ^[0-9]+$ && ${dep} -ge 1 ]] && echo PASS || echo FAIL)" \
		"the cross-database grant exists: as ${brole} in hs_bravo, CREATE TABLE e2e_sec11 and GRANT SELECT to hs_theta; hs_theta then holds the privilege and a pg_shdepend dependency in hs_bravo (a plain DROP ROLE would fail with 2BP01)" \
		"create exit ${c1}, grant exit ${c2}; has_table_privilege(hs_theta, e2e_sec11, SELECT) = ${priv:-?}; pg_shdepend rows of hs_theta in hs_bravo: ${dep}"
}

# ---------------------------------------------------------------------------
# LC-1 Delete quiesces and holds data (contract).

# lc1_quiesced: gamma's quiesce is visible.
lc1_quiesced() {
	deleting_is gamma True/GracePeriod && [[ $(deploy_replicas gamma) == 0 && $(route_count gamma) == 0 ]]
}

# lc_delete_group: the first deletion group. iota first, then its
# purge-after annotation is patched to the past during its grace period
# (LC-9, recorded under LC-9's section); then gamma (timed for LC-1) and
# the others, so every grace period overlaps.
lc_delete_group() {
	local t a
	SECTION=LC-9.oracle
	if lc_delete iota; then
		k get tenant iota -o json | jq '{deletionTimestamp: .metadata.deletionTimestamp, purgeAfterStatus: .status.purgeAfter,
			purgeAfterAnnotation: .metadata.annotations["tenancy.know-me.tools/purge-after"]}' >"${RUN_DIR}/lc9-iota-at-delete.json" 2>/dev/null
		run_cmd -- kubectl --context "${KCTX}" annotate tenant iota tenancy.know-me.tools/purge-after=2000-01-01T00:00:00Z --overwrite
		printf '%s %s\n' "$(epoch)" "${RC}" >"${WORK}/lc9-patch"
		poll 30 2 lc9_annotation_corrected
		a=$(k get tenant iota -o 'jsonpath={.metadata.annotations.tenancy\.know-me\.tools/purge-after}' 2>/dev/null)
		printf '%s\n' "${a}" >"${WORK}/lc9-annotation-after"
	fi
	SECTION=LC-1.oracle
	lc_delete gamma || printf 'failed\n' >"${WORK}/lc1-delete-failed"
	for t in eta theta sc8-1 sc8-2 sc8-3 sc8-4 sc8-5; do
		run_cmd -- kubectl --context "${KCTX}" delete tenant "${t}" --ignore-not-found --wait=false
	done
	for t in eta theta; do
		poll 60 2 has_purge_after "${t}" && lc_delete_times_only "${t}"
	done
}

# lc_delete_times_only NAME: record D and P of an already deleted Tenant.
lc_delete_times_only() {
	local d p
	d=$(k get tenant "$1" -o 'jsonpath={.metadata.deletionTimestamp}' 2>/dev/null)
	p=$(k get tenant "$1" -o 'jsonpath={.status.purgeAfter}' 2>/dev/null)
	printf '%s %s\n' "$(iso_epoch "${d}")" "$(iso_epoch "${p}")" >"${WORK}/lc-times-$1"
}

lc9_annotation_corrected() {
	local a e d
	a=$(k get tenant iota -o 'jsonpath={.metadata.annotations.tenancy\.know-me\.tools/purge-after}' 2>/dev/null)
	e=$(iso_epoch "${a}")
	d=$(lc_time iota 1)
	[[ -n ${e} && -n ${d} ]] && ((e >= d + GRACE_SECONDS))
}

lc1() {
	local ok=true obs="" gpub gkey bpub bkey since code before after d p diff elapsed t0 ip2
	SECTION=LC-1.oracle
	pg_admin_load || {
		part LC-1 oracle BLOCKED "read the Postgres superuser Secret" "unreadable"
		part LC-1 negativeControl NOT_EXERCISED "bravo probe, alpha ping" "oracle blocked"
		return
	}
	if ! client_running gamma-c1 || ! gkey=$(node_private_key gamma-c1); then
		part LC-1 oracle BLOCKED "gamma-c1 online and its registered node private key readable" "gamma-c1 not Running or its state file unreadable"
		part LC-1 negativeControl NOT_EXERCISED "bravo probe, alpha ping" "oracle blocked"
		lc_delete_group
		return
	fi
	gpub=$(client_key gamma-c1)
	code=$(gw_health gamma)
	obs="before the delete: gamma-c1 Running with ${gpub}; https://gamma.know-me.tools/health -> ${code}; "

	prime_admits lc1-gamma "${gkey}" "${gpub}"
	local prime=${PRIME_RESULT}
	obs="${obs}${PRIME_OBS}"
	before=$(deny_metric tenant_deleting)
	deny_by_pod "${WORK}/lc1-deny-before.txt" tenant_deleting
	ledger_snapshot "${WORK}/lc1-ledger.json" && save_evidence "${WORK}/lc1-ledger.json" "${RUN_DIR}/ledger-before-lc1.json"

	since=$(now)
	lc_delete_group
	if [[ -f ${WORK}/lc1-delete-failed ]]; then
		part LC-1 oracle FAIL "kubectl delete tenant gamma and read status.purgeAfter" "${obs}delete or purgeAfter failed: $(head -c 300 "${ERR}" | tr '\n' ' ')"
		part LC-1 negativeControl NOT_EXERCISED "bravo probe, alpha ping" "gamma not deleted"
		unset gkey
		return
	fi
	# The 60s window counts from gamma's own deletion timestamp.
	t0=$(lc_time gamma 1)
	[[ ${t0} =~ ^[0-9]+$ ]] || t0=$(epoch)
	if poll $((t0 + 60 - $(epoch))) 2 lc1_quiesced && (($(epoch) - t0 <= 60)); then elapsed="$(($(epoch) - t0))s"; else
		ok=false
		elapsed="not within 60s"
	fi
	d=$(lc_time gamma 1)
	p=$(lc_time gamma 2)
	[[ ${d} =~ ^[0-9]+$ && ${p} =~ ^[0-9]+$ ]] || { d=0 p=0; }
	diff=$((p - d))
	((diff >= GRACE_SECONDS && diff <= GRACE_SECONDS + 15)) || ok=false
	code=$(gw_health gamma)
	[[ ${code} != 200 ]] || ok=false
	local db rl ns pvc login
	db=$(db_count hs_gamma)
	rl=$(role_count hs_gamma)
	# L6 (security review lifecycle R-10): the kept role cannot log in
	# during the grace period.
	pg_admin postgres "select rolcanlogin from pg_catalog.pg_roles where rolname = 'hs_gamma'"
	login=$(tr -d '[:space:]' <"${OUT}")
	((RC == 0)) || login="?"
	ns=$(k get namespace tenant-gamma -o 'jsonpath={.status.phase}' 2>/dev/null)
	pvc=$(k -n tenant-gamma get pvc -o name 2>/dev/null | grep -c . || true)
	[[ ${db} == 1 && ${rl} == 1 && ${login} == f && ${ns} == Active && ${pvc:-0} -ge 1 ]] || ok=false
	obs="${obs}deleted gamma (with ${LC_GROUP}); Deleting=$(condition_reason gamma Deleting), Deployment replicas $(deploy_replicas gamma), HTTPRoutes $(route_count gamma): quiesced ${elapsed}; purgeAfter - deletionTimestamp = ${diff}s (expected ${GRACE_SECONDS}..$((GRACE_SECONDS + 15))); https://gamma.know-me.tools/health -> ${code} (must not be 200); kept: hs_gamma database ${db}, role ${rl} with rolcanlogin=${login:-?} (must be f), namespace tenant-gamma ${ns:-absent}, PVCs ${pvc}; "

	if ! relay_probe lc1-gamma-after "${gkey}" 3; then
		ok=false
		obs="${obs}post-delete probe did not run; "
	fi
	sleep 2
	operator_logs_since "${since}" operator-lc1-after.log
	after=$(deny_metric tenant_deleting)
	deny_by_pod "${WORK}/lc1-deny-after.txt" tenant_deleting
	local deltas
	deltas=$(deny_deltas "${WORK}/lc1-deny-before.txt" "${WORK}/lc1-deny-after.txt")
	# The oracle: a deny with reason tenant_deleting on whichever replica
	# answered (named), every connection refused, the counter up.
	local answered=false
	answered_by_primed lc1-after "${since}" "${gpub}" tenant_deleting && answered=true
	{ probe_all_refused 3 && [[ ${PROBE_KEY} == "${gpub}" && -n ${LOGGED_PODS} ]] && ((after >= before + 1)); } || ok=false
	obs="${obs}$(probe_text "after the delete (gamma-c1)"); replicas that answered with verify decision=deny reason=tenant_deleting: [${LOGGED_PODS}] (others: [${UNLOGGED_PODS}]); controlplane_verify_decisions_total{decision=\"deny\",reason=\"tenant_deleting\"} summed ${before} -> ${after}, per replica ${deltas}; ${ANSWER_OBS}"
	unset gkey
	part LC-1 oracle "$(lc_verdict "${ok}" "${prime}" "${answered}")" \
		"gamma-c1's registered key probed until every operator replica logged verify decision=admit for it (cap ${PRIME_MAX_WAVES} waves), or else every replica that denies it after the delete must be a primed one denying with reason tenant_deleting (otherwise INCONCLUSIVE); kubectl delete tenant gamma; within 60s Deleting=True/GracePeriod, purgeAfter about deletionTimestamp+${GRACE_SECONDS}s, replicas 0, HTTPRoute gone, /health not 200; hs_gamma database and role kept with rolcanlogin=f, namespace and PVC kept; the same key refused with verify deny reason tenant_deleting on the replica that answered (named) and the counter +1 (per-replica deltas recorded)" \
		"${obs}"

	SECTION=LC-1.negativeControl
	ok=true
	obs=""
	if ! bkey=$(node_private_key bravo-c1); then
		part LC-1 negativeControl BLOCKED "read bravo-c1's registered node private key" "state file unreadable"
		return
	fi
	bpub=$(client_key bravo-c1)
	relay_probe lc1-bravo "${bkey}" 3 || ok=false
	unset bkey
	{ probe_all_admitted 3 && [[ ${PROBE_KEY} == "${bpub}" ]]; } || ok=false
	obs="$(probe_text "bravo-c1 in gamma's grace window"); "
	ip2=$(client_ipv4 alpha-c2)
	ts alpha-c1 ping --until-direct=false --c 5 --timeout 5s "${ip2}"
	[[ ${RC} == 0 ]] && grep -q '^pong' "${OUT}" || ok=false
	obs="${obs}alpha-c1 ping alpha-c2 (${ip2}): exit ${RC} $(grep -m 1 '^pong' "${OUT}")"
	part LC-1 negativeControl "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"in the same window: a probe with bravo-c1's registered key is admitted (live tenant); alpha-c1 pings alpha-c2" "${obs}"
}

# ---------------------------------------------------------------------------
# LC-9 The grace clock is not shortened by the annotation (L5, proposed).

# purged_event_epoch TENANT: time of the operator's Purged event (epoch).
purged_event_epoch() {
	local ts
	ts=$(k -n controlplane-system get events -o json 2>/dev/null |
		jq -r --arg t "$1" '[.items[] | select(.involvedObject.kind == "Tenant" and .involvedObject.name == $t and .reason == "Purged")
			| (.lastTimestamp // .eventTime // .firstTimestamp)] | sort | .[0] // ""')
	[[ -n ${ts} ]] && iso_epoch "${ts}"
}

lc9() {
	local ok=true obs="" d p pat prc aft aft_e pe
	SECTION=LC-9.oracle
	if [[ ! -f ${WORK}/lc-times-iota ]]; then
		part LC-9 oracle BLOCKED "delete iota and read its purgeAfter" "iota was not deleted or has no status.purgeAfter (lc_delete_group)"
		part LC-9 negativeControl NOT_EXERCISED "purge after the grace period" "oracle blocked"
		return
	fi
	d=$(lc_time iota 1)
	p=$(lc_time iota 2)
	pat="" prc=""
	[[ -f ${WORK}/lc9-patch ]] && read -r pat prc <"${WORK}/lc9-patch"
	if [[ ! ${d} =~ ^[0-9]+$ || ! ${p} =~ ^[0-9]+$ || ! ${pat} =~ ^[0-9]+$ ]]; then
		part LC-9 oracle BLOCKED "iota's deletion timestamp, purgeAfter and the in-grace patch" "d='${d}' p='${p}' patch='${pat}'"
		part LC-9 negativeControl NOT_EXERCISED "purge after the grace period" "oracle blocked"
		return
	fi
	aft=$(cat "${WORK}/lc9-annotation-after" 2>/dev/null)
	aft_e=$(iso_epoch "${aft}")
	((p >= d + GRACE_SECONDS)) || ok=false
	[[ ${prc} == 0 ]] && ((pat < d + GRACE_SECONDS)) || ok=false
	obs="iota created with purge-after 2000-01-01T00:00:00Z; at delete $(jq -c . "${RUN_DIR}/lc9-iota-at-delete.json" 2>/dev/null); status.purgeAfter - deletionTimestamp = $((p - d))s (must be >= ${GRACE_SECONDS}); annotation patched to 2000-01-01T00:00:00Z $((pat - d))s after the deletion (exit ${prc}, inside the grace period); annotation read back within 30s: ${aft:-?} ($([[ -n ${aft_e} ]] && ((aft_e >= d + GRACE_SECONDS)) && echo "corrected to >= deletionTimestamp+${GRACE_SECONDS}s" || echo 'not corrected yet')); "

	SECTION=LC-9.negativeControl
	local gone=no
	poll $((p + 240 - $(epoch))) 5 tenant_absent iota && gone=yes
	pe=$(purged_event_epoch iota)
	SECTION=LC-9.oracle
	if [[ -n ${pe} ]]; then
		((pe >= d + GRACE_SECONDS)) || ok=false
		obs="${obs}Purged event $((pe - d))s after the deletion (must be >= ${GRACE_SECONDS}s)"
	else
		ok=false
		obs="${obs}no Purged event for iota found (cannot show the purge waited)"
	fi
	part LC-9 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"Tenant iota carries purge-after 2000-01-01 from creation; after kubectl delete, status.purgeAfter >= deletionTimestamp+${GRACE_SECONDS}s; the annotation patched back to 2000-01-01 during the grace period does not make the purge (Purged event) happen before deletionTimestamp+${GRACE_SECONDS}s" \
		"${obs}"

	SECTION=LC-9.negativeControl
	if [[ ${gone} == yes ]] && purge_complete iota "$(lc_prefix iota 1)" "$(lc_prefix iota 2)"; then
		part LC-9 negativeControl PASS "the clock does run: iota is purged after the grace period (within purgeAfter+240s)" "${PURGE_OBS}"
	else
		purge_complete iota "$(lc_prefix iota 1)" "$(lc_prefix iota 2)"
		part LC-9 negativeControl FAIL "the clock does run: iota is purged after the grace period (within purgeAfter+240s)" "gone: ${gone}; ${PURGE_OBS}"
	fi
}

# ---------------------------------------------------------------------------
# LC-2 Purge after grace releases everything (contract).

lc2() {
	local p ok=true obs pass role
	SECTION=LC-2.oracle
	p=$(lc_time gamma 2)
	if [[ -z ${p} ]]; then
		part LC-2 oracle BLOCKED "gamma deleted with a purgeAfter" "LC-1 did not delete gamma"
		part LC-2 negativeControl NOT_EXERCISED "alpha and bravo intact" "oracle blocked"
		return
	fi
	poll $((p + 240 - $(epoch))) 5 tenant_absent gamma
	purge_complete gamma "$(lc_prefix gamma 1)" "$(lc_prefix gamma 2)" || ok=false
	obs="waited for gamma until purgeAfter+240s (purgeAfter $(date -u -r "${p}" +%FT%TZ 2>/dev/null || echo "${p}")); ${PURGE_OBS}"
	part LC-2 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"after purgeAfter: Tenant gamma and namespace tenant-gamma gone; no hs_gamma in pg_database or pg_roles; no gamma allocation in the ledger and exactly one quarantine record with gamma's previous /22 and /64 and releasedAt" \
		"${obs}"

	SECTION=LC-2.negativeControl
	ok=true
	local da db_ ar br
	da=$(db_count hs_alpha)
	db_=$(db_count hs_bravo)
	role=$(secret_value tenant-alpha headscale-db HEADSCALE_DATABASE_POSTGRES_USER)
	pass=$(secret_value tenant-alpha headscale-db HEADSCALE_DATABASE_POSTGRES_PASS)
	register_secret "${pass}"
	psql_as "${role}" hs_alpha "${pass}"
	local arc=${RC}
	unset pass
	tenant_ready alpha && ar=yes || ar=no
	tenant_ready bravo && br=yes || br=no
	[[ ${da} == 1 && ${db_} == 1 && ${arc} == 0 && ${ar} == yes && ${br} == yes ]] || ok=false
	part LC-2 negativeControl "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"after gamma's purge: hs_alpha and hs_bravo exist, alpha's role connects to hs_alpha, alpha and bravo Ready" \
		"hs_alpha ${da}, hs_bravo ${db_}; ${role} -> hs_alpha exit ${arc}; alpha Ready ${ar}, bravo Ready ${br}"
}

# ---------------------------------------------------------------------------
# SEC-10 A nulled database stamp does not wedge the purge (L3, proposed).

sec10() {
	local p ok=true obs ev
	SECTION=SEC-10.oracle
	p=$(lc_time eta 2)
	if [[ -z ${p} ]]; then
		part SEC-10 oracle BLOCKED "eta deleted with a purgeAfter" "not deleted (lc_delete_group)"
		return
	fi
	poll $((p + 240 - $(epoch))) 5 tenant_absent eta
	purge_complete eta "$(lc_prefix eta 1)" "$(lc_prefix eta 2)" || ok=false
	ev=$(k -n controlplane-system get events -o json 2>/dev/null |
		jq -r '[.items[] | select(.involvedObject.kind == "Tenant" and .involvedObject.name == "eta" and .reason == "DatabaseStampMissing") | "\(.type): \(.message)"] | join(" | ")')
	[[ ${ev} == Warning:* ]] || ok=false
	obs="${PURGE_OBS}; DatabaseStampMissing events: [${ev}]"
	part SEC-10 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"after the tenant role nulled its database stamp, kubectl delete tenant eta purges fully (LC-2 checks for eta) and records a Warning DatabaseStampMissing event" \
		"${obs}"
}

# ---------------------------------------------------------------------------
# SEC-11 A cross-database grant does not wedge the purge (L4, proposed).

sec11() {
	local p ok=true obs bdb br code brole bpass
	SECTION=SEC-11.oracle
	p=$(lc_time theta 2)
	if [[ -z ${p} ]]; then
		part SEC-11 oracle BLOCKED "theta deleted with a purgeAfter" "not deleted (lc_delete_group)"
		return
	fi
	poll $((p + 240 - $(epoch))) 5 tenant_absent theta
	purge_complete theta "$(lc_prefix theta 1)" "$(lc_prefix theta 2)" || ok=false
	obs="${PURGE_OBS}; "
	bdb=$(db_count hs_bravo)
	tenant_ready bravo && br=yes || br=no
	hs_api bravo "${BRAVO_ADMIN}" GET /api/v1/health
	code=${API_CODE}
	[[ ${bdb} == 1 && ${br} == yes && ${code} == 200 ]] || ok=false
	obs="${obs}hs_bravo ${bdb}; bravo Ready ${br}; bravo /api/v1/health -> ${code}; "
	# The harness's own fixture table in hs_bravo.
	brole=$(secret_value tenant-bravo headscale-db HEADSCALE_DATABASE_POSTGRES_USER)
	bpass=$(secret_value tenant-bravo headscale-db HEADSCALE_DATABASE_POSTGRES_PASS)
	register_secret "${bpass}"
	psql_sql "${brole}" hs_bravo "${bpass}" 'DROP TABLE IF EXISTS public.e2e_sec11'
	unset bpass
	obs="${obs}fixture table e2e_sec11 dropped by ${brole}: exit ${RC}"
	part SEC-11 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"with hs_theta granted a table in hs_bravo by bravo's role, kubectl delete tenant theta purges fully (role hs_theta gone); hs_bravo intact and bravo Ready" \
		"${obs}"
}

# ---------------------------------------------------------------------------
# LC-3 Released prefixes are quarantined (contract).

lc_group_gone() {
	local t
	for t in gamma ${LC_GROUP}; do tenant_absent "${t}" || return 1; done
}

lc3() {
	local ok=true obs="" g4 g6 frc free4 free6 d4 d6 left
	SECTION=LC-3.oracle
	# The first deletion group's purges finish first, so the ledger read
	# below is the one delta's allocation sees.
	poll 300 5 lc_group_gone || true
	left=""
	for g4 in gamma ${LC_GROUP}; do tenant_absent "${g4}" || left="${left}${g4} "; done
	observe LC-3 "first deletion group before the ledger read" "still present: [${left}]"
	g4=$(lc_prefix gamma 1)
	g6=$(lc_prefix gamma 2)
	if [[ -z ${g4} || -z ${g6} ]] || ! ledger_snapshot "${WORK}/lc3-ledger.json"; then
		part LC-3 oracle BLOCKED "gamma's previous prefixes and the ledger" "gamma prefixes '${g4}' '${g6}'"
	else
		save_evidence "${WORK}/lc3-ledger.json" "${RUN_DIR}/lc3-ledger-before-delta.json"
		assert_run --stdin "${WORK}/lc3-ledger.json" -- "${ASSERT}" freeslot -below-ipv4 "${g4}" -below-ipv6 "${g6}"
		frc=${RC}
		cp "${OUT}" "${RUN_DIR}/lc3-free-slots.json"
		free4=$(jq -r '.ipv4 // ""' "${OUT}" 2>/dev/null)
		free6=$(jq -r '.ipv6 // ""' "${OUT}" 2>/dev/null)
		obs="ledger before delta: lowest non-allocated, non-quarantined slots $(head -c 300 "${OUT}" | tr '\n' ' ')(assert freeslot exit ${frc}: gamma's quarantined ${g4} and ${g6} below them: $([[ ${frc} == 0 ]] && echo yes || echo "no: $(head -c 200 "${ERR}" | tr '\n' ' ')")); "
		[[ ${frc} == 0 && -n ${free4} && -n ${free6} ]] || ok=false
		create_tenant delta || ok=false
		poll 600 5 tenant_has_prefixes delta || ok=false
		d4=$(k get tenant delta -o 'jsonpath={.status.ipv4Prefix}' 2>/dev/null)
		d6=$(k get tenant delta -o 'jsonpath={.status.ipv6Prefix}' 2>/dev/null)
		[[ ${d4} == "${free4}" && ${d6} == "${free6}" && ${d4} != "${g4}" && ${d6} != "${g6}" ]] || ok=false
		obs="${obs}delta got ipv4Prefix ${d4:-?} ipv6Prefix ${d6:-?} (recorded slots ${free4:-?} ${free6:-?}; gamma's ${g4} ${g6})"
		part LC-3 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
			"just before delta is created, record the lowest IPv4/IPv6 slots neither allocated nor quarantined (assert freeslot over the ledger) and require gamma's quarantined /22 and /64 below them; delta's prefixes equal those slots and differ from gamma's" \
			"${obs}"
	fi

	SECTION=LC-3.negativeControl
	run_cmd --timeout 600 -- bash -c 'cd "$1" && go test -count=1 -v -run "^TestRelease_ZeroQuarantineReusesReleasedSlot$" ./internal/ipam/' \
		lc3 "${REPO}/controlplane"
	local trc=${RC} passed=no
	grep -q -- '--- PASS: TestRelease_ZeroQuarantineReusesReleasedSlot' "${OUT}" && passed=yes
	part LC-3 negativeControl "$([[ ${trc} == 0 && ${passed} == yes ]] && echo PASS || echo FAIL)" \
		"go test -run ^TestRelease_ZeroQuarantineReusesReleasedSlot$ ./internal/ipam/ (controlplane module): with quarantine 0 the same release-then-allocate sequence returns the released slots" \
		"exit ${trc}; --- PASS line present: ${passed}"
	wait_tenant_ready delta 900 || observe LC-3 "delta Ready" "delta not Ready within 900s: $(condition_reason delta Ready)"
}

# lc_create_b: the tenants of LC-6, LC-7, LC-8, SEC-13 and SEC-14 start
# converging while LC-4, LC-5 and SEC-12 run. Created after delta holds its
# prefixes, so they do not race LC-3's slot, and after the first deletion
# group purged (capacity rule: 8 tenant roles with alpha, bravo and delta).
lc_create_b() {
	[[ ${STOP} == false ]] || return 0
	SECTION=lifecycle.prepare
	local t
	for t in epsilon zeta kappa sec13 sec10b; do create_tenant "${t}"; done
}

# ---------------------------------------------------------------------------
# LC-4 Suspend denies, resume restores (contract).

lc4_suspended() {
	[[ $(condition_reason alpha Suspended) == True/Suspended && $(condition_reason alpha Ready) == False/Suspended &&
		$(deploy_replicas alpha) == 0 ]]
}

alpha_resumed_same() {
	nodes alpha
	[[ ${API_CODE} == 200 ]] || return 1
	save_evidence "${API_BODY}" "${RUN_DIR}/lc4-nodes-after.json"
	assert_run -- "${ASSERT}" same-nodes -before "${RUN_DIR}/lc4-nodes-before.json" \
		-after "${RUN_DIR}/lc4-nodes-after.json" -names alpha-c1,alpha-c2
	((RC == 0))
}

restore_lc4() {
	run_cmd -- kubectl --context "${KCTX}" patch tenant alpha --type merge -p '{"spec":{"suspend":false}}'
	((RC == 0))
}

lc4() {
	local ok=true obs="" ctl_ok=true ctl_obs="" akey apub bkey bpub pre_id post_id buid0 buid1 since t0 before after elapsed ip
	SECTION=LC-4.oracle
	if ! akey=$(node_private_key alpha-c1); then
		part LC-4 oracle BLOCKED "read alpha-c1's registered node private key" "state file unreadable"
		part LC-4 negativeControl NOT_EXERCISED "bravo during alpha's suspension" "oracle blocked"
		return
	fi
	apub=$(client_key alpha-c1)
	nodes alpha
	save_evidence "${API_BODY}" "${RUN_DIR}/lc4-nodes-before.json"
	pre_id=$(k -n tenant-alpha get secret tenant-preauth -o 'jsonpath={.metadata.annotations.tenancy\.know-me\.tools/preauth-key-id}' 2>/dev/null)
	buid0=$(headscale_pod bravo)
	prime_admits lc4-alpha "${akey}" "${apub}"
	local prime=${PRIME_RESULT} deltas
	obs="before suspend: ${PRIME_OBS}preauth-key-id ${pre_id:-?}; "
	before=$(deny_metric tenant_suspended)
	deny_by_pod "${WORK}/lc4-deny-before.txt" tenant_suspended

	restore_push restore_lc4
	since=$(now)
	t0=$(epoch)
	run_cmd -- kubectl --context "${KCTX}" patch tenant alpha --type merge -p '{"spec":{"suspend":true}}'
	if poll 60 2 lc4_suspended && (($(epoch) - t0 <= 60)); then elapsed="$(($(epoch) - t0))s"; else
		ok=false
		elapsed="not within 60s"
	fi
	obs="${obs}suspend:true: Suspended=$(condition_reason alpha Suspended), Ready=$(condition_reason alpha Ready), replicas $(deploy_replicas alpha) (${elapsed}); "
	relay_probe lc4-alpha-suspended "${akey}" 3 || ok=false
	sleep 2
	operator_logs_since "${since}" operator-lc4-suspended.log
	after=$(deny_metric tenant_suspended)
	deny_by_pod "${WORK}/lc4-deny-after.txt" tenant_suspended
	deltas=$(deny_deltas "${WORK}/lc4-deny-before.txt" "${WORK}/lc4-deny-after.txt")
	local answered=false
	answered_by_primed lc4-suspended "${since}" "${apub}" tenant_suspended && answered=true
	{ probe_all_refused 3 && [[ ${PROBE_KEY} == "${apub}" && -n ${LOGGED_PODS} ]] && ((after >= before + 1)); } || ok=false
	obs="${obs}while suspended: $(probe_text alpha-c1); replicas that answered with verify decision=deny reason=tenant_suspended: [${LOGGED_PODS}] (others: [${UNLOGGED_PODS}]); tenant_suspended denies summed ${before} -> ${after}, per replica ${deltas}; ${ANSWER_OBS}"

	# Negative control while alpha is suspended.
	SECTION=LC-4.negativeControl
	if bkey=$(node_private_key bravo-c1); then
		bpub=$(client_key bravo-c1)
		relay_probe lc4-bravo "${bkey}" 3 || ctl_ok=false
		{ probe_all_admitted 3 && [[ ${PROBE_KEY} == "${bpub}" ]]; } || ctl_ok=false
		ctl_obs="$(probe_text "bravo-c1 during alpha's suspension"); "
	else
		ctl_ok=false
		ctl_obs="bravo-c1's key unreadable; "
	fi
	unset bkey
	ip=$(client_ipv4 bravo-c2)
	ts bravo-c1 ping --until-direct=false --c 5 --timeout 5s "${ip}"
	[[ ${RC} == 0 ]] && grep -q '^pong' "${OUT}" || ctl_ok=false
	ctl_obs="${ctl_obs}bravo-c1 ping bravo-c2: exit ${RC}; "
	buid1=$(headscale_pod bravo)
	[[ -n ${buid0%% *} && ${buid0%% *} == "${buid1%% *}" ]] || ctl_ok=false
	ctl_obs="${ctl_obs}bravo headscale pod uid before ${buid0%% *}, during ${buid1%% *}"
	part LC-4 negativeControl "$([[ ${ctl_ok} == true ]] && echo PASS || echo FAIL)" \
		"while alpha is suspended: a probe with bravo-c1's registered key is admitted, bravo-c1 pings bravo-c2, bravo's pod UID is unchanged" "${ctl_obs}"

	# Resume.
	SECTION=LC-4.oracle
	run_cmd -- kubectl --context "${KCTX}" patch tenant alpha --type merge -p '{"spec":{"suspend":false}}'
	if ((RC == 0)); then restore_pop restore_lc4; fi
	poll 600 5 tenant_ready alpha || ok=false
	if poll 300 10 alpha_resumed_same; then
		obs="${obs}after suspend:false: alpha-c1 and alpha-c2 online with the same id, keys and IPs (assert same-nodes); "
	else
		ok=false
		obs="${obs}after suspend:false: same-nodes failed: $(head -c 300 "${ERR}" | tr '\n' ' '); "
	fi
	post_id=$(k -n tenant-alpha get secret tenant-preauth -o 'jsonpath={.metadata.annotations.tenancy\.know-me\.tools/preauth-key-id}' 2>/dev/null)
	[[ -n ${pre_id} && ${pre_id} == "${post_id}" ]] || ok=false
	relay_probe lc4-alpha-resumed "${akey}" 3 || ok=false
	unset akey
	{ probe_all_admitted 3 && [[ ${PROBE_KEY} == "${apub}" ]]; } || ok=false
	obs="${obs}preauth-key-id after ${post_id:-?} (before ${pre_id:-?}); after resume: $(probe_text alpha-c1)"
	part LC-4 oracle "$(lc_verdict "${ok}" "${prime}" "${answered}")" \
		"alpha-c1's registered key probed until every operator replica logged verify decision=admit for it (cap ${PRIME_MAX_WAVES} waves), or else every replica that denies it while suspended must be a primed one denying with reason tenant_suspended (otherwise INCONCLUSIVE); suspend:true -> within 60s Suspended=True, Ready=False/Suspended, replicas 0, the same key refused with verify deny reason tenant_suspended on the replica that answered (named) and the counter +1 (per-replica deltas recorded); suspend:false -> alpha-c1/alpha-c2 online with the same node IDs, keys and IPs, preauth-key-id annotation unchanged, the key admitted again" \
		"${obs}"
}

# ---------------------------------------------------------------------------
# LC-5 Per-tenant upgrade rolls forward (contract).

# tenant_deploy_images FILE: "<tenant> <image> <generation>" for every
# tenant namespace's headscale Deployment.
tenant_deploy_images() {
	k get deploy -A -o json 2>/dev/null |
		jq -r '.items[] | select(.metadata.name == "headscale" and (.metadata.namespace | startswith("tenant-"))) |
			"\(.metadata.namespace) \(.spec.template.spec.containers[] | select(.name == "headscale") | .image) \(.metadata.generation)"' |
		sort >"$1"
}

bravo_upgraded() {
	[[ $(k get tenant bravo -o 'jsonpath={.status.headscaleImage}' 2>/dev/null) == "${HEADSCALE2_REF}" ]] && tenant_ready bravo
}

bravo_same_nodes() {
	nodes bravo
	[[ ${API_CODE} == 200 ]] || return 1
	save_evidence "${API_BODY}" "${RUN_DIR}/lc5-nodes-after.json"
	assert_run -- "${ASSERT}" same-nodes -before "${RUN_DIR}/lc5-nodes-before.json" \
		-after "${RUN_DIR}/lc5-nodes-after.json" -names bravo-c1,bravo-c2
	((RC == 0))
}

lc5() {
	local ok=true obs="" a0 a1 others rv0 rv1 sp0 sp1 rej
	SECTION=LC-5.oracle
	if [[ -z ${HEADSCALE2_REF:-} ]]; then
		part LC-5 oracle BLOCKED "the second headscale build" "not built"
		part LC-5 negativeControl NOT_EXERCISED "tag-only image" "oracle blocked"
		return
	fi
	tenant_deploy_images "${WORK}/lc5-deploys-before.txt"
	cp "${WORK}/lc5-deploys-before.txt" "${RUN_DIR}/lc5-deployments-before.txt"
	a0=$(headscale_pod alpha)
	nodes bravo
	save_evidence "${API_BODY}" "${RUN_DIR}/lc5-nodes-before.json"
	run_cmd -- kubectl --context "${KCTX}" patch tenant bravo --type merge \
		-p "{\"spec\":{\"headscaleImage\":\"${HEADSCALE2_REF}\"}}"
	[[ ${RC} == 0 ]] || ok=false
	poll 600 10 bravo_upgraded || ok=false
	obs="spec.headscaleImage=${HEADSCALE2_REF} on bravo: status.headscaleImage $(k get tenant bravo -o 'jsonpath={.status.headscaleImage}'), Ready $(condition_reason bravo Ready); "
	tenant_deploy_images "${WORK}/lc5-deploys-after.txt"
	cp "${WORK}/lc5-deploys-after.txt" "${RUN_DIR}/lc5-deployments-after.txt"
	[[ $(awk '$1 == "tenant-bravo" {print $2}' "${WORK}/lc5-deploys-after.txt") == "${HEADSCALE2_REF}" ]] || ok=false
	# Every other tenant Deployment that existed before keeps its image.
	others=$(awk 'NR == FNR { if ($1 != "tenant-bravo") img[$1] = $2; next } ($1 in img) && img[$1] != $2 { print $1 }' \
		"${WORK}/lc5-deploys-before.txt" "${WORK}/lc5-deploys-after.txt")
	[[ -z ${others} ]] || ok=false
	a1=$(headscale_pod alpha)
	[[ -n ${a0%% *} && ${a0} == "${a1}" ]] || ok=false
	obs="${obs}tenant-bravo Deployment image $(awk '$1 == "tenant-bravo" {print $2}' "${WORK}/lc5-deploys-after.txt"); other tenant Deployments with a changed image: [${others}]; alpha pod (uid image) before [${a0}] after [${a1}]; "
	if poll 300 10 bravo_same_nodes; then
		obs="${obs}bravo-c1 and bravo-c2 online with the same node IDs, keys and IPs"
	else
		ok=false
		obs="${obs}bravo same-nodes failed: $(head -c 300 "${ERR}" | tr '\n' ' ')"
	fi
	part LC-5 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"set bravo's spec.headscaleImage to the second build's digest: only tenant-bravo's Deployment image changes, status.headscaleImage reports it after the rollout, bravo-c1/bravo-c2 return with the same node IDs, alpha's pod UID and image unchanged" \
		"${obs}"

	SECTION=LC-5.negativeControl
	rv0=$(k get tenant bravo -o 'jsonpath={.metadata.resourceVersion}')
	sp0=$(k get tenant bravo -o 'jsonpath={.spec.headscaleImage}')
	run_cmd -- kubectl --context "${KCTX}" patch tenant bravo --type merge -p '{"spec":{"headscaleImage":"headscale:tag-without-digest"}}'
	rej=no
	if ((RC != 0)) && grep -q 'pinned by digest' "${ERR}"; then rej=yes; fi
	rv1=$(k get tenant bravo -o 'jsonpath={.metadata.resourceVersion}')
	sp1=$(k get tenant bravo -o 'jsonpath={.spec.headscaleImage}')
	part LC-5 negativeControl "$([[ ${rej} == yes && ${rv0} == "${rv1}" && ${sp0} == "${sp1}" ]] && echo PASS || echo FAIL)" \
		"kubectl patch bravo spec.headscaleImage=headscale:tag-without-digest is rejected at admission (CEL) and the Tenant is unchanged" \
		"exit ${RC}, rejected with the CEL message: ${rej} ($(head -c 300 "${ERR}" | tr '\n' ' ')); resourceVersion ${rv0} -> ${rv1}; spec.headscaleImage unchanged: $([[ ${sp0} == "${sp1}" ]] && echo yes || echo no)"
}

# ---------------------------------------------------------------------------
# SEC-12 A non-allowlisted image is refused (L14, proposed).

SEC12_IMAGE="registry.invalid/e2e/headscale@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

restore_sec12() {
	[[ -n $(k get tenant delta -o 'jsonpath={.spec.headscaleImage}' 2>/dev/null) ]] || return 0
	run_cmd -- kubectl --context "${KCTX}" patch tenant delta --type json -p '[{"op":"remove","path":"/spec/headscaleImage"}]'
	((RC == 0))
}

sec12_refused() { [[ $(condition_reason delta InstanceReady) == False/ConfigInvalid ]]; }
sec12_back() { [[ $(condition_reason delta InstanceReady) == True/* ]] && tenant_ready delta; }

sec12() {
	local ok=true obs i0 i1 msg
	SECTION=SEC-12.oracle
	if ! tenant_ready delta; then
		part SEC-12 oracle BLOCKED "tenant delta Ready" "delta not Ready: $(condition_reason delta Ready)"
		part SEC-12 negativeControl NOT_EXERCISED "override removed" "oracle blocked"
		return
	fi
	i0=$(k -n tenant-delta get deploy headscale -o 'jsonpath={.spec.template.spec.containers[0].image} {.metadata.generation}')
	restore_push restore_sec12
	run_cmd -- kubectl --context "${KCTX}" patch tenant delta --type merge -p "{\"spec\":{\"headscaleImage\":\"${SEC12_IMAGE}\"}}"
	obs="spec.headscaleImage=${SEC12_IMAGE} on delta (digest-pinned, so CEL admits it): exit ${RC}; "
	[[ ${RC} == 0 ]] || ok=false
	poll 120 3 sec12_refused || ok=false
	msg=$(k get tenant delta -o json | jq -r '(.status.conditions // [])[] | select(.type == "InstanceReady") | .message' | head -c 300)
	sleep 10
	i1=$(k -n tenant-delta get deploy headscale -o 'jsonpath={.spec.template.spec.containers[0].image} {.metadata.generation}')
	[[ -n ${i0} && ${i0} == "${i1}" ]] || ok=false
	obs="${obs}InstanceReady $(condition_reason delta InstanceReady) (${msg}); Deployment image and generation before [${i0}] after [${i1}]"
	part SEC-12 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"an override from a repository outside --allowed-image-repositories (default: the repository of --headscale-image) is refused: InstanceReady=False/ConfigInvalid and the Deployment is unchanged" \
		"${obs}"

	SECTION=SEC-12.negativeControl
	local back=no
	if restore_sec12; then restore_pop restore_sec12; fi
	poll 300 5 sec12_back && back=yes
	part SEC-12 negativeControl "$([[ ${back} == yes ]] && echo PASS || echo FAIL)" \
		"the refusal is specific to the image: with the override removed delta returns to InstanceReady=True and Ready (the allowlisted override is LC-5)" \
		"InstanceReady $(condition_reason delta InstanceReady), Ready $(condition_reason delta Ready); recovered: ${back}"
}

# ---------------------------------------------------------------------------
# LC-6 Purge with Postgres unreachable never half-releases (contract).

LC6_EGRESS_SAVED="" # set to the saved egress file once blocked

# restore_lc6_egress: put back the operator egress rules saved before the
# block. Idempotent.
restore_lc6_egress() {
	local f="${WORK}/lc6-egress.json" cur p="${WORK}/lc6-restore-patch.json"
	[[ -s ${f} ]] || return 0
	cur=$(k -n controlplane-system get networkpolicy controlplane-operator-egress -o json 2>/dev/null | jq -c '.spec.egress')
	[[ ${cur} == "$(jq -c . "${f}")" ]] && return 0
	jq -c '{spec: {egress: .}}' "${f}" >"${p}"
	run_cmd -- kubectl --context "${KCTX}" -n controlplane-system patch networkpolicy controlplane-operator-egress --type merge --patch-file "${p}"
	((RC == 0))
}

# lc6_block_egress: remove the Postgres rule from NetworkPolicy
# controlplane-operator-egress (JSON patch with a test op on the rule's
# namespace selector, recorded as lc6-egress-patch.json), then terminate
# the operator's open Postgres sessions so no established connection
# outlives the policy.
lc6_block_egress() {
	local idx user
	k -n controlplane-system get networkpolicy controlplane-operator-egress -o json 2>/dev/null | jq '.spec.egress' >"${WORK}/lc6-egress.json"
	idx=$(jq -r 'map(any(.to[]?; .namespaceSelector.matchLabels["kubernetes.io/metadata.name"] == "controlplane-postgres")) | index(true) // ""' \
		"${WORK}/lc6-egress.json")
	[[ ${idx} =~ ^[0-9]+$ ]] || return 1
	restore_push restore_lc6_egress
	jq -cn --arg p "/spec/egress/${idx}" '[{op: "test", path: ($p + "/to/0/namespaceSelector/matchLabels/kubernetes.io~1metadata.name"), value: "controlplane-postgres"},
		{op: "remove", path: $p}]' >"${RUN_DIR}/lc6-egress-patch.json"
	run_cmd -- kubectl --context "${KCTX}" -n controlplane-system patch networkpolicy controlplane-operator-egress --type json \
		--patch-file "${RUN_DIR}/lc6-egress-patch.json"
	((RC == 0)) || return 1
	user=$(secret_value controlplane-system postgres-admin user)
	[[ ${user} =~ ^[a-z_][a-z0-9_]*$ ]] || return 1
	pg_admin postgres "SELECT count(pg_catalog.pg_terminate_backend(pid)) FROM pg_catalog.pg_stat_activity WHERE usename = '${user}' AND pid <> pg_catalog.pg_backend_pid()"
	LC6_TERMINATED=$(tr -d '[:space:]' <"${OUT}")
	return 0
}

lc6() {
	local ok=true obs="" p fin ns alloc recs msg edb
	SECTION=LC-6.oracle
	if ! pg_admin_load; then
		part LC-6 oracle BLOCKED "read the Postgres superuser Secret" "unreadable"
		part LC-6 negativeControl NOT_EXERCISED "egress restored" "oracle blocked"
		return
	fi
	if ! wait_tenant_ready epsilon 900; then
		part LC-6 oracle BLOCKED "tenant epsilon Ready" "$(condition_reason epsilon Ready)"
		part LC-6 negativeControl NOT_EXERCISED "egress restored" "oracle blocked"
		return
	fi
	lc_remember_prefixes epsilon
	if ! lc_delete epsilon; then
		part LC-6 oracle FAIL "kubectl delete tenant epsilon, read purgeAfter" "delete failed or no purgeAfter within 60s"
		part LC-6 negativeControl NOT_EXERCISED "egress restored" "oracle failed"
		return
	fi
	p=$(lc_time epsilon 2)
	if ! lc6_block_egress; then
		part LC-6 oracle BLOCKED "block operator->Postgres egress before purgeAfter" "patching NetworkPolicy controlplane-operator-egress failed"
		restore_lc6_egress && restore_pop restore_lc6_egress
		part LC-6 negativeControl NOT_EXERCISED "egress restored" "oracle blocked"
		return
	fi
	obs="epsilon deleted; purgeAfter in $((p - $(epoch)))s; operator->Postgres egress blocked before it (JSON patch lc6-egress-patch.json on NetworkPolicy controlplane-system/controlplane-operator-egress removing the controlplane-postgres rule; ${LC6_TERMINATED:-?} operator sessions terminated); "
	wait_until "${p}"
	poll 240 3 deleting_is epsilon False/PurgeFailed || ok=false
	msg=$(deleting_message epsilon)
	fin=$(k get tenant epsilon -o 'jsonpath={.metadata.finalizers}' 2>/dev/null)
	ns=$(k get namespace tenant-epsilon -o 'jsonpath={.status.phase}' 2>/dev/null)
	ledger_snapshot "${WORK}/lc6-ledger.json"
	alloc=$(ledger_alloc "${WORK}/lc6-ledger.json" epsilon)
	recs=$(ledger_qrecords "${WORK}/lc6-ledger.json" epsilon)
	# R-09: the failure is at step 1 (the wording of purge() in
	# internal/controller/delete.go) and nothing of step 1 happened.
	[[ ${msg} == *"1 (drop database and role hs_epsilon)"* ]] || ok=false
	edb=$(db_count hs_epsilon)
	[[ ${edb} == 1 ]] || ok=false
	[[ ${fin} == *"${FINALIZER}"* && ${ns} == Active && -n ${alloc} && ${recs} == '[]' ]] || ok=false
	obs="${obs}after purgeAfter: Deleting=$(condition_reason epsilon Deleting) (${msg}) (must name step '1 (drop database and role hs_epsilon)'); hs_epsilon database ${edb} (must be 1); finalizers ${fin:-none}; namespace tenant-epsilon ${ns:-absent}; ledger allocation ${alloc:-none}; quarantine records ${recs}"
	part LC-6 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"delete epsilon, block operator->Postgres egress before purgeAfter: after purgeAfter Deleting=False/PurgeFailed with a message naming step '1 (drop database and role hs_epsilon)', hs_epsilon still in pg_database, finalizer kept, namespace tenant-epsilon present, allocation still in the ledger and not quarantined" \
		"${obs}"

	SECTION=LC-6.negativeControl
	ok=true
	if restore_lc6_egress; then restore_pop restore_lc6_egress; else ok=false; fi
	poke_tenant epsilon
	poll 300 5 tenant_absent epsilon
	purge_complete epsilon "$(lc_prefix epsilon 1)" "$(lc_prefix epsilon 2)" || ok=false
	part LC-6 negativeControl "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"egress restored (saved rules merged back): epsilon purges as in the LC-2 oracle, so the failure was the blocked egress" \
		"${PURGE_OBS}"
}

# ---------------------------------------------------------------------------
# LC-7 Leader loss mid-purge releases exactly once (contract).

lease_holder() { k -n controlplane-system get lease "${OPERATOR_LEASE}" -o 'jsonpath={.spec.holderIdentity}' 2>/dev/null; }

operator_ready_replicas() {
	k -n controlplane-system get deploy controlplane-operator -o 'jsonpath={.status.readyReplicas}' 2>/dev/null
}

leader_changed() {
	local h
	h=$(lease_holder)
	[[ -n ${h} && ${h} != "$1" ]]
}

# The in-pod wait for a database drop: polls pg_database every 0.2s as the
# admin (password on stdin, as in sec7_connlimit_script) and returns as soon
# as the database is gone, so the harness can act inside the window between
# purge step 1 and the end of step 2.
lc7_wait_drop_script() {
	cat <<'SCRIPT'
db=$1 admin=$2 n=$3
i=0
while [ "$i" -lt "$n" ]; do
	c=$(PGPASSWORD=$AP psql -h 127.0.0.1 -U "$admin" -d postgres -tAc "select count(*) from pg_catalog.pg_database where datname = '$db'" </dev/null)
	if [ "$c" = "0" ]; then
		echo "__GONE__=$i"
		exit 0
	fi
	sleep 0.2
	i=$((i + 1))
done
echo "__TIMEOUT__"
exit 1
SCRIPT
}

# lc7_attempt TENANT: one LC-7 attempt. Sets LC7_RESULT to PASS, FAIL,
# INCONCLUSIVE or BLOCKED and appends to LC7_OBS.
LC7_RESULT=""
LC7_OBS=""
lc7_attempt() {
	local t=$1 db p in holder0 leader holder1 phase alloc role step
	db=$(db_name "${t}")
	if ! wait_tenant_ready "${t}" 900; then
		LC7_RESULT=BLOCKED
		LC7_OBS="${LC7_OBS}[${t}] not Ready: $(condition_reason "${t}" Ready); "
		return
	fi
	lc_remember_prefixes "${t}"
	holder0=$(lease_holder)
	if ! lc_delete "${t}"; then
		LC7_RESULT=FAIL
		LC7_OBS="${LC7_OBS}[${t}] delete failed or no purgeAfter; "
		return
	fi
	p=$(lc_time "${t}" 2)
	wait_until $((p - 3))
	in="${WORK}/lc7-in-${RANDOM}"
	(
		umask 077
		printf '%s\n' "${PG_ADMIN_PASS}"
		lc7_wait_drop_script
	) >"${in}"
	run_cmd --stdin "${in}" --timeout 300 -- kubectl --context "${KCTX}" -n controlplane-postgres exec -i postgres-0 -c postgres -- \
		sh -c 'IFS= read -r AP; export AP; exec sh -s -- "$@"' lc7-wait-drop "${db}" "${PG_ADMIN_USER}" 1200
	rm -f "${in}"
	if ! grep -q '^__GONE__=' "${OUT}"; then
		LC7_RESULT=FAIL
		LC7_OBS="${LC7_OBS}[${t}] ${db} not dropped within 240s of purgeAfter; Deleting=$(condition_reason "${t}" Deleting); "
		return
	fi
	# Inside the window: database dropped (step 1 done) while the namespace
	# still exists or is Terminating (step 2 not finished).
	phase=$(k get namespace "tenant-${t}" -o 'jsonpath={.status.phase}' 2>/dev/null)
	holder0=$(lease_holder)
	leader=${holder0%%_*}
	if [[ -z ${phase} || -z ${leader} ]]; then
		LC7_RESULT=INCONCLUSIVE
		LC7_OBS="${LC7_OBS}[${t}] INCONCLUSIVE: ${db} dropped but namespace tenant-${t} already gone (or no lease holder '${holder0}'): the kill would miss the purge window, no kill; "
		poll 300 5 tenant_absent "${t}"
		return
	fi
	run_cmd -- kubectl --context "${KCTX}" -n controlplane-system delete pod "${leader}" --grace-period=0 --force --wait=false
	local krc=${RC}
	role=$(role_count "${db}")
	ledger_snapshot "${WORK}/lc7-${t}-ledger.json"
	alloc=$(ledger_alloc "${WORK}/lc7-${t}-ledger.json" "${t}")
	step="step 1 done (${db} database dropped, role count ${role}); step 2 in progress (namespace tenant-${t} ${phase}); step 3 not done (allocation in ledger: $([[ -n ${alloc} ]] && echo yes || echo no))"
	LC7_OBS="${LC7_OBS}[${t}] leader before ${holder0}; killed pod ${leader} (exit ${krc}) at: ${step}; "
	if ((krc != 0)); then
		LC7_RESULT=BLOCKED
		return
	fi
	poll 120 3 leader_changed "${holder0}"
	holder1=$(lease_holder)
	poll $((p + 360 - $(epoch))) 5 tenant_absent "${t}"
	if purge_complete "${t}" "$(lc_prefix "${t}" 1)" "$(lc_prefix "${t}" 2)" && [[ ${holder1} != "${holder0}" && -n ${holder1} ]]; then
		LC7_RESULT=PASS
	else
		LC7_RESULT=FAIL
	fi
	LC7_OBS="${LC7_OBS}leader after ${holder1:-none}; ${PURGE_OBS}; "
	run_cmd --timeout 360 -- kubectl --context "${KCTX}" -n controlplane-system rollout status deploy/controlplane-operator --timeout=300s
	LC7_OBS="${LC7_OBS}operator rollout back to $(operator_ready_replicas) ready replicas; "
}

lc7() {
	local t n=0 reps
	SECTION=LC-7.oracle
	LC7_RESULT=""
	LC7_OBS=""
	reps=$(operator_ready_replicas)
	if [[ ${reps} != 2 ]] || ! pg_admin_load; then
		part LC-7 oracle BLOCKED "two ready operator replicas and the Postgres admin" "ready replicas ${reps:-?}"
	else
		for t in zeta zeta-b zeta-c; do
			n=$((n + 1))
			[[ ${t} == zeta ]] || create_tenant "${t}"
			lc7_attempt "${t}"
			observe LC-7 "attempt ${n} (${t})" "${LC7_RESULT}"
			[[ ${LC7_RESULT} == INCONCLUSIVE ]] || break
		done
		part LC-7 oracle "${LC7_RESULT:-BLOCKED}" \
			"with 2 operator replicas delete a tenant; kill the leader pod only after its database is dropped while namespace tenant-<t> exists or is Terminating (in-pod 0.2s poll); record leader before/after and the step at kill time; the tenant then purges fully with exactly one quarantine record; a missed window is INCONCLUSIVE (never PASS) and retried with a fresh tenant, up to 3 (zeta, zeta-b, zeta-c)" \
			"${LC7_OBS}"
	fi

	SECTION=LC-7.negativeControl
	cat >"${WORK}/envtest-run.sh" <<'SH'
set -euo pipefail
cd "$1"
v=$(go list -m -f '{{.Version}}' k8s.io/api | awk -F'[v.]' '{printf "1.%d.x", $3}')
assets=$(go tool setup-envtest use "$v" --bin-dir "$PWD/bin" -p path)
KUBEBUILDER_ASSETS="$assets" CONTROLPLANE_REQUIRE_ENVTEST=1 go test -count=1 -v -run "$2" "$3"
SH
	run_cmd --timeout 1200 -- bash "${WORK}/envtest-run.sh" "${REPO}/controlplane" \
		'^TestEnvtest_ConcurrentPurgeReleasesOnce$' ./internal/controller/
	local trc=${RC} passed=no skipped=no
	grep -q -- '--- PASS: TestEnvtest_ConcurrentPurgeReleasesOnce' "${OUT}" && passed=yes
	grep -q -- '--- SKIP' "${OUT}" && skipped=yes
	local v=FAIL
	if [[ ${trc} == 0 && ${passed} == yes && ${skipped} == no ]]; then v=PASS; elif [[ ${skipped} == yes ]]; then v=BLOCKED; fi
	part LC-7 negativeControl "${v}" \
		"envtest (CONTROLPLANE_REQUIRE_ENVTEST=1, never skipped): TestEnvtest_ConcurrentPurgeReleasesOnce, two reconcilers on one Tenant and ledger give one quarantine record, and with the release guard disabled a detected duplicate" \
		"exit ${trc}; PASS line: ${passed}; skipped: ${skipped}; $(grep -E -- '--- (PASS|FAIL|SKIP)' "${OUT}" | head -n 4 | tr '\n' ' ')"
}

# ---------------------------------------------------------------------------
# LC-8 A malformed quarantine key holds the purge at the release step (L7,
# proposed).

restore_lc8_ledger() {
	run_cmd -- kubectl --context "${KCTX}" -n "${LEDGER_NS}" patch configmap "${LEDGER_CM}" --type merge \
		-p '{"data":{"quarantine.x.0":null}}'
	((RC == 0))
}

lc8() {
	local ok=true obs="" p msg alloc bad ns live="" t
	SECTION=LC-8.oracle
	if ! wait_tenant_ready kappa 900; then
		part LC-8 oracle BLOCKED "tenant kappa Ready" "$(condition_reason kappa Ready)"
		part LC-8 negativeControl NOT_EXERCISED "bad key removed" "oracle blocked"
		return
	fi
	lc_remember_prefixes kappa
	restore_push restore_lc8_ledger
	run_cmd -- kubectl --context "${KCTX}" -n "${LEDGER_NS}" patch configmap "${LEDGER_CM}" --type merge \
		-p '{"data":{"quarantine.x.0":"e2e-malformed-record"}}'
	obs="injected malformed ledger key quarantine.x.0: exit ${RC}; "
	if ! lc_delete kappa; then
		ok=false
		obs="${obs}delete kappa failed or no purgeAfter; "
	else
		p=$(lc_time kappa 2)
		wait_until "${p}"
		poll 240 3 deleting_is kappa False/PurgeFailed || ok=false
		msg=$(deleting_message kappa)
		[[ ${msg} == *"3 (release"* ]] || ok=false
		ledger_snapshot "${WORK}/lc8-ledger.json"
		alloc=$(ledger_alloc "${WORK}/lc8-ledger.json" kappa)
		bad=$(jq -r '.data["quarantine.x.0"] // ""' "${WORK}/lc8-ledger.json")
		[[ -n ${alloc} && -n ${bad} ]] || ok=false
		ns=$(k get namespace tenant-kappa -o 'jsonpath={.status.phase}' 2>/dev/null)
		obs="${obs}after purgeAfter: Deleting=$(condition_reason kappa Deleting) (${msg}); allocation intact: ${alloc:-none}; bad key still present: $([[ -n ${bad} ]] && echo yes || echo no); hs_kappa database $(db_count hs_kappa); namespace tenant-kappa ${ns:-gone}; "
	fi
	for t in alpha bravo delta zeta-b zeta-c sec13; do
		k get tenant "${t}" >/dev/null 2>&1 || continue
		live="${live}${t}=$(condition_reason "${t}" Ready) "
	done
	observe LC-8 "live tenants while the ledger held a malformed key" "${live}"
	part LC-8 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"with a malformed quarantine.x.0 key in the ledger, a deleted tenant past purgeAfter shows Deleting=False/PurgeFailed at step 3 (release) and keeps its allocation" \
		"${obs}"

	SECTION=LC-8.negativeControl
	ok=true
	if restore_lc8_ledger; then restore_pop restore_lc8_ledger; else ok=false; fi
	poke_tenant kappa
	poll 300 5 tenant_absent kappa
	purge_complete kappa "$(lc_prefix kappa 1)" "$(lc_prefix kappa 2)" || ok=false
	part LC-8 negativeControl "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"bad key removed: kappa purges fully with exactly one quarantine record" "${PURGE_OBS}"
}

# ---------------------------------------------------------------------------
# SEC-13 The purge refuses to delete a namespace without the guard binding
# (L2 runtime, proposed). This removes a cluster-level policy binding, so
# it runs alone, restores it before anything else, and a failed restore
# stops the run.

SEC13_BINDING_FILE=""

# SEC13_RESTORE_OBS: what the last restore_sec13_binding compared.
SEC13_RESTORE_OBS=""

# restore_sec13_binding: re-create binding tenant-namespace-identity from
# the copy saved before its removal, then require the live binding's .spec
# to equal the saved copy's .spec (security review lifecycle R-11: a
# binding re-created with, say, matchResources or Warn instead of Deny
# must not count as restored) and Deny among its validationActions.
# Idempotent; non-zero on any mismatch.
restore_sec13_binding() {
	local want got
	[[ -s ${SEC13_BINDING_FILE} ]] || return 0
	if ! k get validatingadmissionpolicybinding tenant-namespace-identity >/dev/null 2>&1; then
		run_cmd -- kubectl --context "${KCTX}" apply -f "${SEC13_BINDING_FILE}"
		((RC == 0)) || { SEC13_RESTORE_OBS="re-create failed: exit ${RC}"; return 1; }
	fi
	want=$(jq -cS '.spec // null' "${SEC13_BINDING_FILE}" 2>/dev/null)
	got=$(k get validatingadmissionpolicybinding tenant-namespace-identity -o json 2>/dev/null | jq -cS '.spec // null' 2>/dev/null)
	SEC13_RESTORE_OBS="saved .spec ${want:-?}; restored .spec ${got:-?}"
	[[ -n ${want} && ${want} != null && ${got} == "${want}" ]] || return 1
	[[ $(jq -r '(.validationActions // []) | join(",")' <<<"${got}") == *Deny* ]]
}

sec13() {
	local ok=true obs="" p ns nsdel msg dbc rlc
	SECTION=SEC-13.oracle
	if ! pg_admin_load; then
		part SEC-13 oracle BLOCKED "read the Postgres superuser Secret" "unreadable"
		part SEC-13 negativeControl NOT_EXERCISED "binding restored" "oracle blocked"
		return
	fi
	if ! wait_tenant_ready sec13 900; then
		part SEC-13 oracle BLOCKED "tenant sec13 Ready" "$(condition_reason sec13 Ready)"
		part SEC-13 negativeControl NOT_EXERCISED "binding restored" "oracle blocked"
		return
	fi
	SEC13_BINDING_FILE="${WORK}/sec13-binding.json"
	k get validatingadmissionpolicybinding tenant-namespace-identity -o json 2>/dev/null |
		jq 'del(.metadata.resourceVersion, .metadata.uid, .metadata.creationTimestamp, .metadata.generation, .metadata.managedFields, .status)' \
			>"${SEC13_BINDING_FILE}"
	if [[ $(jq -r '.spec.policyName // ""' "${SEC13_BINDING_FILE}" 2>/dev/null) != tenant-namespace-identity ]]; then
		part SEC-13 oracle BLOCKED "save binding tenant-namespace-identity" "binding missing or unreadable"
		part SEC-13 negativeControl NOT_EXERCISED "binding restored" "oracle blocked"
		return
	fi
	lc_remember_prefixes sec13
	if ! lc_delete sec13; then
		part SEC-13 oracle FAIL "kubectl delete tenant sec13, read purgeAfter" "delete failed or no purgeAfter"
		part SEC-13 negativeControl NOT_EXERCISED "binding restored" "oracle failed"
		return
	fi
	p=$(lc_time sec13 2)
	# The binding is removed only for the purge itself (from 15s before
	# purgeAfter until PurgeFailed is seen).
	wait_until $((p - 15))
	restore_push restore_sec13_binding
	run_cmd -- kubectl --context "${KCTX}" delete validatingadmissionpolicybinding tenant-namespace-identity
	obs="binding tenant-namespace-identity removed 15s before sec13's purgeAfter: exit ${RC}; "
	poll 240 3 deleting_is sec13 False/PurgeFailed || ok=false
	msg=$(deleting_message sec13)
	[[ ${msg} == *"namespace delete guard"* ]] || ok=false
	ns=$(k get namespace tenant-sec13 -o 'jsonpath={.status.phase}' 2>/dev/null)
	nsdel=$(k get namespace tenant-sec13 -o 'jsonpath={.metadata.deletionTimestamp}' 2>/dev/null)
	[[ ${ns} == Active && -z ${nsdel} ]] || ok=false
	# R-04: the guard is checked before step 1 while the namespace exists,
	# so a broken guard leaves the database and role intact.
	dbc=$(db_count hs_sec13)
	rlc=$(role_count hs_sec13)
	[[ ${dbc} == 1 && ${rlc} == 1 ]] || ok=false
	obs="${obs}Deleting=$(condition_reason sec13 Deleting) (${msg}); namespace tenant-sec13 ${ns:-absent}, deletionTimestamp ${nsdel:-none}; hs_sec13 database ${dbc}, role ${rlc} (both must be 1: the guard runs before step 1); "
	if restore_sec13_binding; then
		restore_pop restore_sec13_binding
		obs="${obs}binding restored, .spec equal to the saved copy, validationActions Deny (${SEC13_RESTORE_OBS})"
	else
		ok=false
		STOP=true
		STOP_REASON="SEC-13 could not restore ValidatingAdmissionPolicyBinding tenant-namespace-identity to its saved .spec (left for the EXIT trap; run stopped)"
		obs="${obs}RESTORE of the binding FAILED or its .spec differs from the saved copy (${SEC13_RESTORE_OBS}): run stopped"
	fi
	part SEC-13 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"with binding tenant-namespace-identity removed (restore pushed first), a deleted tenant past purgeAfter shows Deleting=False/PurgeFailed naming the namespace delete guard, its namespace is not deleted and hs_sec13's database and role are both still present (the guard runs before step 1); the binding is restored with .spec equal to the saved copy before anything else runs" \
		"${obs}"

	SECTION=SEC-13.negativeControl
	if [[ ${STOP} == true ]]; then
		part SEC-13 negativeControl NOT_EXERCISED "purge after the restore" "${STOP_REASON}"
		return
	fi
	ok=true
	poke_tenant sec13
	poll 300 5 tenant_absent sec13
	purge_complete sec13 "$(lc_prefix sec13 1)" "$(lc_prefix sec13 2)" || ok=false
	part SEC-13 negativeControl "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"after the binding is restored the purge completes (LC-2 checks for sec13)" "${PURGE_OBS}"
}

# ---------------------------------------------------------------------------
# REG-1 Previous scenarios still pass (contract).

reg1() {
	local s v c bad_o="" bad_c="" summary=""
	SECTION=REG-1.oracle
	for s in ${SC_IDS} SEC-1 SEC-2 SEC-3 SEC-4 SEC-5 SEC-6 SEC-7 SEC-8; do
		v=$(jq -r '.verdict // "MISSING"' "${RUN_DIR}/scenarios/${s}.json" 2>/dev/null || echo MISSING)
		c=$(jq -r '.negativeControl.verdict // "MISSING"' "${RUN_DIR}/scenarios/${s}.json" 2>/dev/null || echo MISSING)
		summary="${summary}${s}=${v}/${c} "
		[[ ${v} == PASS ]] || bad_o="${bad_o}${s} "
		[[ ${c} == PASS ]] || bad_c="${bad_c}${s} "
	done
	part REG-1 oracle "$([[ -z ${bad_o} ]] && echo PASS || echo FAIL)" \
		"SC-1..SC-11 and SEC-1..SEC-8 each report PASS in this run (SEC-7 includes its restore through real deletion)" \
		"verdict/control per scenario: ${summary}; not PASS: [${bad_o}]"
	SECTION=REG-1.negativeControl
	part REG-1 negativeControl "$([[ -z ${bad_c} ]] && echo PASS || echo FAIL)" \
		"each regression scenario kept and passed its previous-phase negative control" \
		"controls not PASS: [${bad_c}]"
}

# ---------------------------------------------------------------------------
# Teardown (finish): every Tenant left is deleted through the operator and
# waited for; finalizers are never edited (spec "Bring-up and teardown").

TEARDOWN_JSON='{"attempted": false}'

no_tenants_left() { [[ -z $(k get tenants -o name 2>/dev/null) ]]; }

teardown_tenants() {
	local names left t
	SECTION=teardown
	if [[ ${KEEP} == true ]]; then
		TEARDOWN_JSON='{"attempted": false, "note": "--keep: Tenants left in place"}'
		return 0
	fi
	if [[ $(operator_ready_replicas) =~ ^[1-9] ]]; then :; else
		TEARDOWN_JSON='{"attempted": false, "note": "no ready operator replica: Tenants cannot be purged through the operator"}'
		return 0
	fi
	names=$(k get tenants -o 'jsonpath={.items[*].metadata.name}' 2>/dev/null)
	for t in ${names}; do
		run_cmd -- kubectl --context "${KCTX}" delete tenant "${t}" --ignore-not-found --wait=false
	done
	poll $((GRACE_SECONDS + 330)) 10 no_tenants_left
	left=$(k get tenants -o 'jsonpath={.items[*].metadata.name}' 2>/dev/null)
	TEARDOWN_JSON=$(jq -cn --arg n "${names}" --arg l "${left}" \
		'{attempted: true, deleted: ($n | split(" ") | map(select(. != ""))), left: ($l | split(" ") | map(select(. != ""))),
		  verdict: (if $l == "" then "PASS" else "FAIL" end), finalizersEdited: false}')
}
