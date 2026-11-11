# shellcheck shell=bash
# Shared helpers of the e2e harness: logging, redaction, command recording,
# scenario records and waits. Sourced by run.sh; bash 3.2 compatible (macOS
# ships 3.2): no associative arrays, no mapfile, no ${x,,}, and no empty
# "${arr[@]}" expansions under set -u.
#
# Evidence layout (all written by these helpers, all redacted):
#   ${RUN_DIR}/commands.jsonl          one JSON object per recorded command
#   ${RUN_DIR}/steps.jsonl             bring-up steps
#   ${RUN_DIR}/scenarios/<ID>.<part>.json   oracle / negativeControl results
#   ${RUN_DIR}/scenarios/<ID>.json     the finished scenario record
#   ${RUN_DIR}/logs/                   redacted pod logs
#
# Secrets (admin API keys, pre-auth keys, database passwords) live only in
# shell variables and in files under ${WORK} (mode 700, deleted on exit).
# Every byte that reaches ${RUN_DIR} passes through redact().

log() {
	printf '%s %s\n' "$(date -u +%FT%TZ)" "$*" | tee -a "${RUN_DIR}/run.log" >&2
}

now() { date -u +%FT%TZ; }
epoch() { date -u +%s; }

# register_secret VALUE: every later redact() replaces VALUE.
register_secret() {
	[[ -n ${1:-} ]] || return 0
	printf '%s\n' "$1" >>"${WORK}/secrets"
}

# redact: stdin -> stdout with registered secrets and credential-shaped
# strings replaced. The secret list is read from a private file, never from
# argv or the environment.
redact() {
	E2E_SECRETS_FILE="${WORK}/secrets" perl -pe '
		BEGIN {
			@s = ();
			if (open(my $f, "<", $ENV{E2E_SECRETS_FILE})) {
				while (my $l = <$f>) { chomp $l; push @s, $l if length($l) >= 6; }
				close $f;
			}
		}
		for my $x (@s) { s/\Q$x\E/[REDACTED]/g; }
		s/hskey-[A-Za-z]+-[A-Za-z0-9_\-]+/hskey-[REDACTED]/g;
		s/(Authorization:\s*Bearer\s+)\S+/$1\[REDACTED]/gi;
		s/(PGPASSWORD=)\S+/$1\[REDACTED]/g;
		s/(TS_AUTHKEY=)\S+/$1\[REDACTED]/g;
	'
}

# excerpt FILE: last 40 lines, at most 4000 bytes, redacted, as a JSON string.
excerpt() {
	if [[ -s $1 ]]; then
		tail -n 40 "$1" | tail -c 4000 | redact | jq -Rs .
	else
		printf '""'
	fi
}

# Global outputs of run_cmd.
RC=0
OUT=""
ERR=""

# run_cmd [--stdin FILE] [--sensitive] [--timeout SEC] -- ARGV...
#   Runs ARGV, keeps stdout/stderr in ${OUT}/${ERR} (private ${WORK} files),
#   sets RC and appends a redacted record to commands.jsonl under the current
#   ${SECTION}. --sensitive withholds stdout from the evidence entirely (key
#   minting, Secret reads). Never fails the shell: callers check ${RC}.
run_cmd() {
	local stdin_file="" sensitive=false timeout=""
	while [[ $# -gt 0 ]]; do
		case $1 in
		--stdin) stdin_file=$2; shift 2 ;;
		--sensitive) sensitive=true; shift ;;
		--timeout) timeout=$2; shift 2 ;;
		--) shift; break ;;
		*) break ;;
		esac
	done

	# Derived from the log so commands run in $(...) subshells keep unique numbers.
	CMD_SEQ=$(($(wc -l <"${RUN_DIR}/commands.jsonl") + 1))
	OUT="${WORK}/cmd-${CMD_SEQ}.out"
	ERR="${WORK}/cmd-${CMD_SEQ}.err"
	local started t0
	started=$(now)
	t0=$(epoch)

	if [[ -n ${timeout} ]]; then
		run_with_timeout "${timeout}" "${stdin_file}" "$@"
	elif [[ -n ${stdin_file} ]]; then
		"$@" <"${stdin_file}" >"${OUT}" 2>"${ERR}"
		RC=$?
	else
		"$@" </dev/null >"${OUT}" 2>"${ERR}"
		RC=$?
	fi

	local dur stdout_json
	dur=$(($(epoch) - t0))
	if [[ ${sensitive} == true ]]; then
		stdout_json='"[sensitive output withheld]"'
	else
		stdout_json=$(excerpt "${OUT}")
	fi

	jq -cn \
		--arg section "${SECTION:-}" \
		--arg started "${started}" \
		--argjson seq "${CMD_SEQ}" \
		--argjson rc "${RC}" \
		--argjson dur "${dur}" \
		--argjson stdout "${stdout_json}" \
		--argjson stderr "$(excerpt "${ERR}")" \
		--argjson argv "$(printf '%s\n' "$@" | redact | jq -Rsc 'split("\n") | .[:-1]')" \
		'{seq: $seq, section: $section, startedAt: $started, durationSec: $dur,
		  argv: $argv, exitCode: $rc, stdoutExcerpt: $stdout, stderrExcerpt: $stderr}' \
		>>"${RUN_DIR}/commands.jsonl"
	return 0
}

# run_with_timeout SEC STDIN_FILE ARGV...: portable timeout (macOS has no
# timeout(1)). Sets RC; 124 on timeout.
run_with_timeout() {
	local secs=$1 in=$2
	shift 2
	if [[ -z ${in} ]]; then in=/dev/null; fi
	"$@" <"${in}" >"${OUT}" 2>"${ERR}" &
	local pid=$! waited=0
	while kill -0 "${pid}" 2>/dev/null; do
		if ((waited >= secs)); then
			kill "${pid}" 2>/dev/null
			sleep 1
			kill -9 "${pid}" 2>/dev/null
			wait "${pid}" 2>/dev/null
			RC=124
			echo "run_cmd: timed out after ${secs}s" >>"${ERR}"
			return 0
		fi
		sleep 1
		waited=$((waited + 1))
	done
	wait "${pid}"
	RC=$?
}

# k ARGS...: kubectl against the e2e cluster.
k() { kubectl --context "${KCTX}" "$@"; }

# rk SECTION-less wrapper: run_cmd around kubectl.
rk() { run_cmd -- kubectl --context "${KCTX}" "$@"; }

# poll SEC INTERVAL FUNC ARGS...: call FUNC until it returns 0 or SEC pass.
poll() {
	local secs=$1 interval=$2
	shift 2
	local start
	start=$(epoch)
	while :; do
		if "$@"; then return 0; fi
		if (($(epoch) - start >= secs)); then return 1; fi
		sleep "${interval}"
	done
}

# ---------------------------------------------------------------------------
# Bring-up steps.

BRINGUP_VERDICT=PASS
BRINGUP_REASON=""

# step NAME CLASS FUNC: run FUNC as a bring-up step. CLASS is "infra"
# (unavailable tooling, registry, chart or image pulls: failure => BLOCKED),
# "escalate" (the /ts2021 spike: failure => BLOCKED, escalated to the
# operator) or "product" (code of this tree: failure => FAIL). Returns FUNC's status.
step() {
	local name=$1 class=$2 fn=$3 started rc verdict
	started=$(now)
	SECTION="bringup.${name}"
	log "step ${name}"
	STEP_NOTE=""
	"${fn}"
	rc=$?
	verdict=PASS
	if ((rc != 0)); then
		if [[ ${class} == infra || ${class} == escalate ]]; then verdict=BLOCKED; else verdict=FAIL; fi
		if [[ ${BRINGUP_VERDICT} == PASS ]]; then
			BRINGUP_VERDICT=${verdict}
			BRINGUP_REASON="step ${name} failed${STEP_NOTE:+: ${STEP_NOTE}}"
		fi
		log "step ${name}: ${verdict} ${STEP_NOTE}"
	fi
	jq -cn --arg name "${name}" --arg class "${class}" --arg started "${started}" \
		--arg finished "$(now)" --arg verdict "${verdict}" --arg note "$(printf '%s' "${STEP_NOTE}" | redact)" \
		'{name: $name, class: $class, startedAt: $started, finishedAt: $finished, verdict: $verdict, note: $note}' \
		>>"${RUN_DIR}/steps.jsonl"
	return "${rc}"
}

# ---------------------------------------------------------------------------
# Scenario records.

STOP=false
STOP_REASON=""

# part ID PART VERDICT ATTEMPTED OBSERVED: record an oracle or negative
# control result. PART is oracle or negativeControl.
part() {
	local id=$1 p=$2 verdict=$3 attempted=$4 observed=$5
	jq -cn --arg v "${verdict}" --arg a "${attempted}" \
		--arg o "$(printf '%s' "${observed}" | redact)" --arg at "$(now)" \
		'{verdict: $v, attempted: $a, observed: $o, recordedAt: $at}' \
		>"${RUN_DIR}/scenarios/${id}.${p}.json"
}

part_verdict() {
	local f="${RUN_DIR}/scenarios/$1.$2.json"
	if [[ -f $f ]]; then jq -r .verdict "$f"; else echo MISSING; fi
}

# run_scenario ID NAME FUNC: run FUNC unless an earlier stop condition
# holds, then combine its oracle and negative-control parts. A scenario
# passes only when both parts pass (spec "Evidence record / Control
# misbehaves").
run_scenario() {
	local id=$1 name=$2 fn=$3 started verdict ov cv reason=""
	started=$(now)
	SECTION=${id}

	if [[ ${STOP} == true ]]; then
		part "${id}" oracle NOT_EXERCISED "not run" "${STOP_REASON}"
		part "${id}" negativeControl NOT_EXERCISED "not run" "${STOP_REASON}"
		reason=${STOP_REASON}
	else
		log "scenario ${id}: ${name}"
		"${fn}"
	fi

	ov=$(part_verdict "${id}" oracle)
	cv=$(part_verdict "${id}" negativeControl)
	if [[ ${ov} == MISSING ]]; then part "${id}" oracle BLOCKED "harness" "oracle result not recorded"; ov=BLOCKED; fi
	if [[ ${cv} == MISSING ]]; then part "${id}" negativeControl BLOCKED "harness" "negative control result not recorded"; cv=BLOCKED; fi

	if [[ ${ov} == FAIL || ${cv} == FAIL ]]; then
		verdict=FAIL
	elif [[ ${ov} == BLOCKED || ${cv} == BLOCKED ]]; then
		verdict=BLOCKED
	elif [[ ${ov} == NOT_EXERCISED || ${cv} == NOT_EXERCISED ]]; then
		verdict=NOT_EXERCISED
	else
		verdict=PASS
	fi

	jq -n --arg id "${id}" --arg name "${name}" --arg v "${verdict}" --arg started "${started}" \
		--arg finished "$(now)" --arg reason "${reason}" \
		--slurpfile o "${RUN_DIR}/scenarios/${id}.oracle.json" \
		--slurpfile c "${RUN_DIR}/scenarios/${id}.negativeControl.json" \
		--slurpfile cmds <(jq -c --arg id "${id}" 'select(.section == $id or (.section | startswith($id + ".")))' "${RUN_DIR}/commands.jsonl") \
		'{id: $id, name: $name, verdict: $v, startedAt: $started, finishedAt: $finished,
		  oracle: $o[0], negativeControl: $c[0], commands: $cmds}
		 + (if $reason == "" then {} else {notExercisedReason: $reason} end)' \
		>"${RUN_DIR}/scenarios/${id}.json"
	log "scenario ${id}: ${verdict}"

	# Stop conditions (adopted contract boundaryPacket.stopConditions): an
	# isolation scenario FAIL stops the run; SC-1 is the prerequisite of
	# every other scenario, so its FAIL stops it too. BLOCKED isolation
	# scenarios also stop: later results would be unjudgeable.
	if [[ ${STOP} == false ]]; then
		case "${id}:${verdict}" in
		SC-1:FAIL | SC-1:BLOCKED | SC-4:FAIL | SC-5:FAIL | SC-6:FAIL | SC-7:FAIL | SC-11:FAIL | \
			SC-4:BLOCKED | SC-5:BLOCKED | SC-6:BLOCKED | SC-7:BLOCKED | SC-11:BLOCKED)
			STOP=true
			STOP_REASON="stopped after ${id} ${verdict} (stop condition)"
			;;
		esac
	fi
}

# ---------------------------------------------------------------------------
# Tenant API through the Gateway, from the toolbox pod.

API_CODE=""
API_BODY=""

# hs_api TENANT KEY METHOD PATH [JSON]: call https://TENANT.know-me.tools
# PATH with KEY as bearer token. The key reaches curl through `curl -K -`
# on the exec's stdin (a private config file), never through argv. Sets
# API_CODE and API_BODY (a private file). Extra run_cmd flags via
# HS_API_FLAGS (for example --sensitive).
hs_api() {
	local tenant=$1 key=$2 method=$3 path=$4 body=${5:-}
	local cfg="${WORK}/curl-${RANDOM}${RANDOM}.cfg"
	(
		umask 077
		{
			printf 'header = "Authorization: Bearer %s"\n' "${key}"
			if [[ -n ${body} ]]; then
				printf 'header = "Content-Type: application/json"\n'
				printf 'data = "%s"\n' "$(printf '%s' "${body}" | sed 's/\\/\\\\/g; s/"/\\"/g')"
			fi
		} >"${cfg}"
	)
	# shellcheck disable=SC2086 # HS_API_FLAGS is a deliberate word list.
	run_cmd --stdin "${cfg}" ${HS_API_FLAGS:-} -- kubectl --context "${KCTX}" -n e2e-harness exec -i toolbox -- \
		curl -sS --max-time 20 --cacert /etc/e2e-ca/ca.crt -K - -X "${method}" \
		-w '\n__HTTP_CODE__=%{http_code}\n' "https://${tenant}.know-me.tools${path}"
	rm -f "${cfg}"
	API_CODE=$(sed -n 's/^__HTTP_CODE__=//p' "${OUT}" | tail -n 1)
	API_BODY="${OUT}.body"
	sed '/^__HTTP_CODE__=/d' "${OUT}" >"${API_BODY}"
	[[ -n ${API_CODE} ]] || API_CODE=000
}

# secret_value NAMESPACE NAME KEY: print a Secret value (never recorded).
secret_value() {
	run_cmd --sensitive -- kubectl --context "${KCTX}" -n "$1" get secret "$2" -o "jsonpath={.data.$3}"
	if ((RC != 0)) || [[ ! -s ${OUT} ]]; then return 1; fi
	base64 -d <"${OUT}"
}

# ts NAME ARGS...: tailscale CLI inside client pod NAME (recorded).
ts() {
	local pod=$1
	shift
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients exec "${pod}" -c tailscale -- \
		tailscale --socket=/tmp/tailscaled.sock "$@"
}

# save_log NAMESPACE TARGET FILE [ARGS]: redacted pod log into logs/.
save_log() {
	local ns=$1 target=$2 file=$3
	shift 3
	k -n "${ns}" logs "${target}" "$@" 2>&1 | redact >"${RUN_DIR}/logs/${file}" || true
}
