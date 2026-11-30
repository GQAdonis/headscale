# shellcheck shell=bash
# Security review lifecycle (.agent-team/findings/security/review-lifecycle.md)
# R-01 and R-02, and the re-review (rereview-lifecycle.md) RR-01, RR-03
# and RR-06: SEC-14 (a forged foreign-looking database stamp) and
# SEC-15 (a peer tenant tampers with its own database after granting to a
# deleted tenant's role). Sourced by run.sh after lifecycle.sh, whose
# helpers (db_name, lc_delete, lc_time, purge_complete, deleting_message,
# wait_until, pg_count) it uses. Every Tenant is deleted through the
# operator, never by editing finalizers.
#
# Scheduling (run.sh) and the Postgres capacity rule (at most 11 tenant
# roles): sec10b is created by lc_create_b, after the first deletion group
# has purged (alpha, bravo, delta, epsilon, zeta, kappa, sec13 and sec10b:
# 8 roles; LC-7's retries create zeta-b and zeta-c only after the previous
# attempt's tenant purged). SEC-14 runs after SEC-12 and before LC-6, so
# no check that weakens shared state is active during its purge. SEC-15
# runs last before REG-1: it creates sec11b-ro, sec11b-nc and sec11b-role
# only after LC-6..SEC-13 purged their tenants (alpha, bravo, delta and
# those three: 6 roles), and it changes hs_bravo, shared state, with
# nothing else in a purge.

# ---------------------------------------------------------------------------
# SEC-14 A forged foreign-looking stamp does not wedge the purge (R-01).

SEC10B_FORGED_UID=00000000-0000-0000-0000-000000000000

# db_stamp DB: the database's comment as the superuser ("<null>" if none).
db_stamp() {
	pg_admin postgres "select coalesce(pg_catalog.shobj_description(oid, 'pg_database'), '<null>') from pg_catalog.pg_database where datname = '$1'"
	tr -d '\n' <"${OUT}"
}

# sec10b_fixture: as tenant role hs_sec10b, replace the database's stamp
# with one naming a foreign UID. Records SEC-14's negative control (the
# fixture) before the delete; returns 0 when the forged stamp is in place.
sec10b_fixture() {
	SECTION=SEC-14.negativeControl
	local uid role pass before after crc forged v=FAIL
	uid=$(k get tenant sec10b -o 'jsonpath={.metadata.uid}')
	forged="tenancy.know-me.tools/tenant-uid=${SEC10B_FORGED_UID}"
	before=$(db_stamp hs_sec10b)
	role=$(secret_value tenant-sec10b headscale-db HEADSCALE_DATABASE_POSTGRES_USER)
	pass=$(secret_value tenant-sec10b headscale-db HEADSCALE_DATABASE_POSTGRES_PASS)
	register_secret "${pass}"
	psql_sql "${role}" hs_sec10b "${pass}" "COMMENT ON DATABASE hs_sec10b IS '${forged}'"
	crc=${RC}
	unset pass
	after=$(db_stamp hs_sec10b)
	[[ -n ${uid} && ${before} == *"tenant-uid=${uid}"* && ${crc} == 0 && ${after} == "${forged}" ]] && v=PASS
	part SEC-14 negativeControl "${v}" \
		"the forgery takes effect before the delete: hs_sec10b carries sec10b's own stamp (uid ${uid:-?}), then tenant role ${role} runs COMMENT ON DATABASE hs_sec10b IS '${forged}' and the comment reads the forged value" \
		"stamp before: ${before}; COMMENT as ${role}: exit ${crc} ($(head -c 200 "${ERR}" | tr '\n' ' ')); stamp after: ${after}"
	[[ ${v} == PASS ]]
}

sec10b() {
	local ok=true obs="" p ev rown
	SECTION=SEC-14.oracle
	if ! pg_admin_load; then
		part SEC-14 oracle BLOCKED "read the Postgres superuser Secret" "unreadable"
		part SEC-14 negativeControl NOT_EXERCISED "forged stamp" "oracle blocked"
		return
	fi
	if ! wait_tenant_ready sec10b 900; then
		part SEC-14 oracle BLOCKED "tenant sec10b Ready" "$(condition_reason sec10b Ready)"
		part SEC-14 negativeControl NOT_EXERCISED "forged stamp" "oracle blocked"
		return
	fi
	lc_remember_prefixes sec10b
	sec10b_fixture || ok=false
	SECTION=SEC-14.oracle
	# The role is still stamped with sec10b's own UID and owns hs_sec10b:
	# the precondition of R-01's fix (drop it, it cannot be legitimate).
	pg_admin postgres "select coalesce(pg_catalog.shobj_description(r.oid, 'pg_authid'), '<null>') || ' | owner=' || pg_catalog.pg_get_userbyid(d.datdba) from pg_catalog.pg_roles r, pg_catalog.pg_database d where r.rolname = 'hs_sec10b' and d.datname = 'hs_sec10b'"
	rown=$(tr -d '\n' <"${OUT}")
	obs="role stamp | database owner before the delete: ${rown:-?}; "
	if ! lc_delete sec10b; then
		part SEC-14 oracle FAIL "kubectl delete tenant sec10b, read purgeAfter" "${obs}delete failed or no purgeAfter within 60s"
		return
	fi
	p=$(lc_time sec10b 2)
	poll $((p + 240 - $(epoch))) 5 tenant_absent sec10b
	purge_complete sec10b "$(lc_prefix sec10b 1)" "$(lc_prefix sec10b 2)" || ok=false
	ev=$(k -n controlplane-system get events -o json 2>/dev/null |
		jq -r '[.items[] | select(.involvedObject.kind == "Tenant" and .involvedObject.name == "sec10b" and .reason == "DatabaseStampForged") | "\(.type): \(.message)"] | join(" | ")')
	[[ ${ev} == Warning:* ]] || ok=false
	obs="${obs}${PURGE_OBS}; DatabaseStampForged events: [${ev}]"
	part SEC-14 oracle "$([[ ${ok} == true ]] && echo PASS || echo FAIL)" \
		"after tenant role hs_sec10b (stamped with sec10b's UID, owner of hs_sec10b) replaced its database stamp with a foreign UID, kubectl delete tenant sec10b purges fully (LC-2 checks for sec10b: hs_sec10b dropped, role gone) and records a Warning DatabaseStampForged event; the fixture must have taken effect" \
		"${obs}"
}

# SEC-15 A peer tenant's tampered database does not wedge the purge (R-02,
# RR-01).
#
# Three sub-cases, each with its own fresh tenant whose role bravo's role
# grants a table in hs_bravo (a pg_shdepend dependency there):
#   ro    as hs_bravo: ALTER DATABASE hs_bravo SET default_transaction_read_only = on
#   nc    ALTER DATABASE hs_bravo ALLOW_CONNECTIONS false
#   role  as hs_bravo: ALTER DATABASE hs_bravo SET role = 'hs_bravo'
#         (RR-01: the admin, a member of every role, would assume it at
#         session start in hs_bravo and DROP OWNED would be denied)
# The tamper is applied 10 s before the tenant's purgeAfter (bravo's own
# headscale opens new sessions under it, so the window is kept short) and
# undone as the superuser as soon as the tenant is gone; then hs_bravo's
# datallowconn and database-level settings must equal those recorded
# before, and bravo must be Ready. ro, nc and role run in that order.
#
# Each sub-case's negative control requires the tamper to read back as the
# superuser while the tenant still exists in Deleting=True/GracePeriod, so
# the tamper is known to have landed before the purge (RR-06). nc's oracle
# also requires the operator's own restore: right after the purge
# hs_bravo's state must equal the state read back after the tamper
# (datallowconn false, the operator closed what it opened), and a Warning
# DependentDatabaseReopened event, and no DependentDatabaseLeftOpen event,
# for the tenant (RR-03, RR-06).
#
# Each sub-case's verdict is recorded as an observation of SEC-15
# (subcase.ro, subcase.nc, subcase.role); SEC-15 has one verdict, PASS
# only when all three sub-cases pass.
#
# Postgres refuses ALLOW_CONNECTIONS false for the database the session is
# connected to ("cannot disallow connections for current database"), and
# a tenant role can connect only to its own database. The harness tries it
# as hs_bravo first and records the answer; if Postgres refuses it, the
# superuser sets the same state, so the purge's handling of a dependent
# database that refuses connections is still exercised (recorded as
# "tamper by: superuser (tenant refused: ...)").

SEC11B_TENANTS="sec11b-ro sec11b-nc sec11b-role"
# The database-level settings a sub-case may change; the restore puts each
# back to its recorded value (or resets it).
SEC11B_SETTINGS="default_transaction_read_only role"
SEC11B_BASE_CONN=""
SEC11B_BASE_CONF=""
SEC11B_LAST_MSG=""

# bravo_db_state: "datallowconn|setconfig" of hs_bravo as the superuser
# (setconfig is the database-level pg_db_role_setting entry, "<none>" when
# absent); "?" on failure.
bravo_db_state() {
	pg_admin postgres "select d.datallowconn::text || '|' || coalesce((select pg_catalog.array_to_string(s.setconfig, ',') from pg_catalog.pg_db_role_setting s where s.setdatabase = d.oid and s.setrole = 0), '<none>') from pg_catalog.pg_database d where d.datname = 'hs_bravo'"
	local v
	v=$(tr -d '\n' <"${OUT}")
	if ((RC == 0)) && [[ ${v} == *'|'* ]]; then printf '%s' "${v}"; else printf '?'; fi
}

# restore_sec11b_bravo: put hs_bravo's datallowconn and every setting in
# SEC11B_SETTINGS back to the values recorded before the first tamper (as
# the superuser, connected to postgres), then require the state to equal
# the recorded one. Idempotent; does nothing before the baseline exists.
restore_sec11b_bravo() {
	local conn key val cur
	[[ -n ${SEC11B_BASE_CONN} ]] || return 0
	case ${SEC11B_BASE_CONN} in
	true) conn=true ;;
	false) conn=false ;;
	*) return 1 ;;
	esac
	pg_admin postgres "ALTER DATABASE hs_bravo ALLOW_CONNECTIONS ${conn}"
	((RC == 0)) || return 1
	for key in ${SEC11B_SETTINGS}; do
		val=$(tr ',' '\n' <<<"${SEC11B_BASE_CONF}" | sed -n "s/^${key}=//p" | head -n 1)
		if [[ -z ${val} ]]; then
			pg_admin postgres "ALTER DATABASE hs_bravo RESET ${key}"
		elif [[ ${val} =~ ^[a-z0-9_]+$ ]]; then
			pg_admin postgres "ALTER DATABASE hs_bravo SET ${key} = '${val}'"
		else
			return 1
		fi
		((RC == 0)) || return 1
	done
	cur=$(bravo_db_state)
	[[ ${cur} == "${SEC11B_BASE_CONN}|${SEC11B_BASE_CONF}" ]]
}

# sec11b_gone TENANT: the Tenant is gone; otherwise keep its latest
# Deleting message (R-02 names the blocking database in PurgeFailed).
sec11b_gone() {
	tenant_absent "$1" && return 0
	local m
	m=$(deleting_message "$1")
	[[ -n ${m} ]] && SEC11B_LAST_MSG=${m}
	return 1
}

# sec11b_grant TENANT BROLE BPASS: bravo's role grants table e2e_sec11b in
# hs_bravo to the tenant's role. Prints the fixture observation; returns 0
# when the privilege and a pg_shdepend row of the role in hs_bravo exist.
sec11b_grant() {
	local t=$1 brole=$2 bpass=$3 role c1 c2 priv dep
	role=$(db_name "${t}")
	psql_sql "${brole}" hs_bravo "${bpass}" 'CREATE TABLE IF NOT EXISTS public.e2e_sec11b (id int)'
	c1=${RC}
	psql_sql "${brole}" hs_bravo "${bpass}" "GRANT SELECT ON public.e2e_sec11b TO ${role}"
	c2=${RC}
	pg_admin hs_bravo "select pg_catalog.has_table_privilege('${role}', 'public.e2e_sec11b', 'SELECT')"
	priv=$(tr -d '[:space:]' <"${OUT}")
	dep=$(pg_count "select count(*) from pg_catalog.pg_shdepend d join pg_catalog.pg_database db on db.oid = d.dbid join pg_catalog.pg_roles r on r.oid = d.refobjid where r.rolname = '${role}' and db.datname = 'hs_bravo'")
	printf '[%s] as %s in hs_bravo: create exit %s, GRANT SELECT to %s exit %s; has_table_privilege %s; pg_shdepend rows of %s in hs_bravo: %s; ' \
		"${t}" "${brole}" "${c1}" "${role}" "${c2}" "${priv:-?}" "${role}" "${dep}"
	[[ ${c1} == 0 && ${c2} == 0 && ${priv} == t && ${dep} =~ ^[0-9]+$ && ${dep} -ge 1 ]]
}

# sec11b_tamper KIND BROLE BPASS: apply the sub-case's tamper. Sets
# TAMPER_OBS and TAMPER_STATE (hs_bravo's state read back afterwards);
# returns 0 when that state reads tampered.
TAMPER_OBS=""
TAMPER_STATE=""
sec11b_tamper() {
	local kind=$1 brole=$2 bpass=$3 st by
	case ${kind} in
	ro)
		psql_sql "${brole}" hs_bravo "${bpass}" 'ALTER DATABASE hs_bravo SET default_transaction_read_only = on'
		by="${brole} (exit ${RC})"
		((RC == 0)) || by="${by}: $(head -c 200 "${ERR}" | tr '\n' ' ')"
		st=$(bravo_db_state)
		TAMPER_OBS="tamper by ${by}; hs_bravo state after: ${st}"
		TAMPER_STATE=${st}
		[[ ${st} == *default_transaction_read_only=on* ]]
		;;
	nc)
		psql_sql "${brole}" hs_bravo "${bpass}" 'ALTER DATABASE hs_bravo ALLOW_CONNECTIONS false'
		if ((RC == 0)); then
			by="${brole} (exit 0)"
		else
			by="superuser (tenant role ${brole} refused, exit ${RC}: $(head -c 200 "${ERR}" | tr '\n' ' '))"
			pg_admin postgres 'ALTER DATABASE hs_bravo ALLOW_CONNECTIONS false'
			by="${by}; superuser exit ${RC}"
		fi
		st=$(bravo_db_state)
		TAMPER_OBS="tamper by ${by}; hs_bravo state after: ${st}"
		TAMPER_STATE=${st}
		[[ ${st} == false\|* ]]
		;;
	role)
		[[ ${brole} =~ ^[a-z0-9_]+$ ]] || {
			TAMPER_OBS="bravo's role name ${brole} is not a plain identifier; not tampered"
			TAMPER_STATE=""
			return 1
		}
		psql_sql "${brole}" hs_bravo "${bpass}" "ALTER DATABASE hs_bravo SET role = '${brole}'"
		by="${brole} (exit ${RC})"
		((RC == 0)) || by="${by}: $(head -c 200 "${ERR}" | tr '\n' ' ')"
		st=$(bravo_db_state)
		TAMPER_OBS="tamper by ${by}; hs_bravo state after: ${st}"
		TAMPER_STATE=${st}
		[[ ${st} == *"role=${brole}"* ]]
		;;
	*) return 1 ;;
	esac
}

# tenant_events TENANT REASON: "type: message" of every event with REASON
# recorded for the Tenant, joined by " | " (empty when none).
tenant_events() {
	k -n controlplane-system get events -o json 2>/dev/null |
		jq -r --arg t "$1" --arg r "$2" '[.items[] | select(.involvedObject.kind == "Tenant" and .involvedObject.name == $t and .reason == $r) | "\(.type): \(.message)"] | join(" | ")'
}

# sec11b_case KIND TENANT BROLE BPASS: one sub-case. Appends to S11_OBS and
# S11_CTL; clears S11_OK / S11_CTL_OK on failure and records the
# sub-case's own verdict as observation subcase.KIND of SEC-15. A failed
# restore stops the run (STOP), like SEC-13's.
S11_OBS=""
S11_CTL=""
S11_OK=true
S11_CTL_OK=true
sec11b_case() {
	local kind=$1 t=$2 brole=$3 bpass=$4 p ts killed after ok=true ctl_ok=true code br st phase reopened leftopen extra=""
	SECTION=SEC-15.oracle
	lc_remember_prefixes "${t}"
	if ! lc_delete "${t}"; then
		S11_OK=false
		S11_OBS="${S11_OBS}[${kind} ${t}] delete failed or no purgeAfter within 60s; "
		observe SEC-15 "subcase.${kind}" "FAIL: kubectl delete tenant ${t} failed or no purgeAfter within 60s"
		return
	fi
	p=$(lc_time "${t}" 2)
	restore_push restore_sec11b_bravo
	wait_until $((p - 10))
	pg_admin postgres 'select pg_catalog.clock_timestamp()'
	ts=$(tr -d '\n' <"${OUT}")
	SECTION=SEC-15.negativeControl
	sec11b_tamper "${kind}" "${brole}" "${bpass}" || ctl_ok=false
	# RR-06: the tamper must have landed while the tenant still waited out
	# its grace period, i.e. before the purge began.
	phase=$(condition_reason "${t}" Deleting)
	[[ ${phase} == True/GracePeriod ]] || ctl_ok=false
	if [[ ${ctl_ok} == true ]]; then
		S11_CTL="${S11_CTL}[${kind}] ${TAMPER_OBS}; tenant ${t} Deleting at read-back: ${phase:-absent} (tampered before the purge); "
	else
		S11_CTL_OK=false
		S11_CTL="${S11_CTL}[${kind}] ${TAMPER_OBS}; tenant ${t} Deleting at read-back: ${phase:-absent} (NOT tampered, or not before the purge: want True/GracePeriod); "
	fi
	SECTION=SEC-15.oracle
	SEC11B_LAST_MSG=""
	poll $((p + 240 - $(epoch))) 2 sec11b_gone "${t}"
	after=$(bravo_db_state)
	# Undo the tamper at once: bravo's headscale cannot open sessions (nc)
	# or opens read-only ones (ro) until then.
	if restore_sec11b_bravo; then
		restore_pop restore_sec11b_bravo
	else
		ok=false
		STOP=true
		STOP_REASON="SEC-15 could not restore hs_bravo's datallowconn and settings to ${SEC11B_BASE_CONN}|${SEC11B_BASE_CONF} (left for the EXIT trap; run stopped)"
	fi
	st=$(bravo_db_state)
	# Sessions of bravo's role opened under the read-only default keep it
	# for their lifetime; end them so bravo's pool reconnects read-write.
	killed=0
	if [[ ${kind} == ro && ${ts} =~ ^[0-9] ]]; then
		pg_admin postgres "select count(pg_catalog.pg_terminate_backend(pid)) from pg_catalog.pg_stat_activity where datname = 'hs_bravo' and usename = '${brole}' and backend_start >= '${ts}'::timestamptz"
		killed=$(tr -d '[:space:]' <"${OUT}")
	fi
	if [[ ${kind} == nc ]]; then
		# RR-06: the operator's own restore. It opened hs_bravo to revoke
		# the grant and must have closed it again: right after the purge
		# hs_bravo reads exactly as it did after the tamper (datallowconn
		# false), before the harness restores the recorded baseline.
		[[ -n ${TAMPER_STATE} && ${after} == "${TAMPER_STATE}" && ${after} == false\|* ]] || ok=false
		reopened=$(tenant_events "${t}" DependentDatabaseReopened)
		leftopen=$(tenant_events "${t}" DependentDatabaseLeftOpen)
		[[ ${reopened} == Warning:* && ${reopened} == *hs_bravo* ]] || ok=false
		[[ -z ${leftopen} ]] || ok=false
		extra="operator restore: state right after the purge ${after} vs read back after the tamper ${TAMPER_STATE:-?}; DependentDatabaseReopened events: [${reopened}]; DependentDatabaseLeftOpen events: [${leftopen}]; "
	fi
	purge_complete "${t}" "$(lc_prefix "${t}" 1)" "$(lc_prefix "${t}" 2)" || ok=false
	poll 300 5 tenant_ready bravo && br=yes || br=no
	hs_api bravo "${BRAVO_ADMIN}" GET /api/v1/health
	code=${API_CODE}
	[[ ${st} == "${SEC11B_BASE_CONN}|${SEC11B_BASE_CONF}" && ${br} == yes && ${code} == 200 ]] || ok=false
	[[ ${ok} == true ]] || S11_OK=false
	S11_OBS="${S11_OBS}[${kind} ${t}] tamper at purgeAfter-10s (${ts:-?}); hs_bravo state right after the purge ended: ${after}; ${extra}last Deleting message seen: ${SEC11B_LAST_MSG:-none}; ${PURGE_OBS}; hs_bravo state after the harness restore: ${st} (recorded before: ${SEC11B_BASE_CONN}|${SEC11B_BASE_CONF}); bravo sessions opened under the tamper terminated: ${killed:-?}; bravo Ready ${br}, /api/v1/health -> ${code}; "
	observe SEC-15 "subcase.${kind}" \
		"$([[ ${ok} == true && ${ctl_ok} == true ]] && echo PASS || echo FAIL): oracle $([[ ${ok} == true ]] && echo PASS || echo FAIL), negative control $([[ ${ctl_ok} == true ]] && echo PASS || echo FAIL); tenant ${t}; tamper read-back while Deleting ${phase:-absent}"
}

sec11b() {
	local brole bpass t kind base fix_ok=true fix_obs="" o v
	SECTION=SEC-15.oracle
	S11_OBS="" S11_CTL="" S11_OK=true S11_CTL_OK=true
	if ! pg_admin_load || ! tenant_ready bravo; then
		part SEC-15 oracle BLOCKED "the Postgres superuser and bravo Ready" "bravo Ready: $(condition_reason bravo Ready)"
		part SEC-15 negativeControl NOT_EXERCISED "grant and tamper fixtures" "oracle blocked"
		return
	fi
	# Created only now: LC-6..SEC-13 purged their tenants (capacity rule:
	# alpha, bravo, delta and the three sub-case tenants, 6 roles).
	for t in ${SEC11B_TENANTS}; do create_tenant "${t}"; done
	for t in ${SEC11B_TENANTS}; do
		if ! wait_tenant_ready "${t}" 900; then
			part SEC-15 oracle BLOCKED "tenant ${t} Ready" "$(condition_reason "${t}" Ready)"
			part SEC-15 negativeControl NOT_EXERCISED "grant and tamper fixtures" "oracle blocked"
			return
		fi
	done
	base=$(bravo_db_state)
	if [[ ${base} == '?' ]]; then
		part SEC-15 oracle BLOCKED "record hs_bravo's datallowconn and settings" "unreadable"
		part SEC-15 negativeControl NOT_EXERCISED "grant and tamper fixtures" "oracle blocked"
		return
	fi
	SEC11B_BASE_CONN=${base%%|*}
	SEC11B_BASE_CONF=${base#*|}
	brole=$(secret_value tenant-bravo headscale-db HEADSCALE_DATABASE_POSTGRES_USER)
	bpass=$(secret_value tenant-bravo headscale-db HEADSCALE_DATABASE_POSTGRES_PASS)
	register_secret "${bpass}"

	# Fixtures, recorded before the deletes: the grant to each role.
	SECTION=SEC-15.negativeControl
	for t in ${SEC11B_TENANTS}; do
		o=$(sec11b_grant "${t}" "${brole}" "${bpass}") || fix_ok=false
		fix_obs="${fix_obs}${o}"
	done
	[[ ${fix_ok} == true ]] || S11_CTL_OK=false
	S11_CTL="hs_bravo before: ${base}; ${fix_obs}"

	# ro, nc, then role; bravo is confirmed Ready between them.
	for t in ${SEC11B_TENANTS}; do
		kind=${t#sec11b-}
		sec11b_case "${kind}" "${t}" "${brole}" "${bpass}"
		[[ ${STOP} == false ]] || break
	done

	# The harness's own fixture table (connections and writes allowed again).
	SECTION=SEC-15.oracle
	if [[ ${STOP} == false ]]; then
		psql_sql "${brole}" hs_bravo "${bpass}" 'DROP TABLE IF EXISTS public.e2e_sec11b'
		S11_OBS="${S11_OBS}fixture table e2e_sec11b dropped by ${brole}: exit ${RC}"
	fi
	unset bpass
	v=$([[ ${S11_OK} == true ]] && echo PASS || echo FAIL)
	part SEC-15 oracle "${v}" \
		"for each sub-case (ro: as hs_bravo ALTER DATABASE hs_bravo SET default_transaction_read_only = on; nc: ALTER DATABASE hs_bravo ALLOW_CONNECTIONS false; role: as hs_bravo ALTER DATABASE hs_bravo SET role = 'hs_bravo'), a fresh tenant whose role holds a grant in hs_bravo is deleted, the tamper applied 10 s before its purgeAfter: the tenant purges as in LC-2 (role gone); nc only: right after the purge hs_bravo reads as it did after the tamper (the operator closed what it opened) and a Warning DependentDatabaseReopened event naming hs_bravo, and no DependentDatabaseLeftOpen event, is recorded for the tenant; then, after the harness restore, hs_bravo's datallowconn and settings equal those recorded before, and bravo is Ready with /api/v1/health 200. PASS only when all three sub-cases pass" \
		"${S11_OBS}"
	SECTION=SEC-15.negativeControl
	part SEC-15 negativeControl "$([[ ${S11_CTL_OK} == true ]] && echo PASS || echo FAIL)" \
		"the fixtures take effect: before the deletes bravo's role grants e2e_sec11b to hs_sec11b_ro, hs_sec11b_nc and hs_sec11b_role (privilege and a pg_shdepend row in hs_bravo each); before each purge the tamper reads back as the superuser (ro: default_transaction_read_only=on in hs_bravo's settings; nc: datallowconn false; role: role=hs_bravo in hs_bravo's settings) while the tenant is still Deleting=True/GracePeriod" \
		"${S11_CTL}"
}
