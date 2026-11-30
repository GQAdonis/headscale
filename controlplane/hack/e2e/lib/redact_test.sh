#!/usr/bin/env bash
# Unit tests of the e2e harness shell library (lib/common.sh): redaction,
# secret registration, the evidence scan, record helpers and restores
# (security review 6.4, M6/N5; scenario SEC-8). No cluster, no Docker:
# bash, perl, jq, grep and base64 only.
#
#   make -C controlplane test-e2e-lib
#   bash controlplane/hack/e2e/lib/redact_test.sh
#
# Exit status 0 when every case passes, 1 otherwise.
set -uo pipefail

LIB_DIR=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=common.sh
. "${LIB_DIR}/common.sh"
# shellcheck source=security.sh
. "${LIB_DIR}/security.sh"

TEST_ROOT=$(mktemp -d "${TMPDIR:-/tmp}/e2e-lib-test.XXXXXX")
trap 'rm -rf "${TEST_ROOT}"' EXIT
WORK="${TEST_ROOT}/work"
RUN_DIR="${TEST_ROOT}/run"
mkdir -p "${WORK}" "${RUN_DIR}/scenarios" "${RUN_DIR}/logs"
: >"${WORK}/secrets"
: >"${WORK}/restores"
: >"${RUN_DIR}/run.log"
: >"${RUN_DIR}/commands.jsonl"

FAILED=0
PASSED=0

pass() { PASSED=$((PASSED + 1)); }
fail() {
	FAILED=$((FAILED + 1))
	printf 'FAIL %s\n' "$*" >&2
}

# expect_eq NAME GOT WANT
expect_eq() {
	if [[ $2 == "$3" ]]; then pass; else fail "$1: got [$2], want [$3]"; fi
}

# expect_absent NAME HAYSTACK NEEDLE
expect_absent() {
	case $2 in
	*"$3"*) fail "$1: [$3] still present in [$2]" ;;
	*) pass ;;
	esac
}

hex() { od -An -N"$1" -tx1 /dev/urandom | tr -d ' \n'; }

# --- the four hskey credential shapes are redacted --------------------------
for kind in api auth client oauthtok; do
	key="hskey-${kind}-$(hex 6)-$(hex 32)"
	got=$(printf 'token %s end\n' "${key}" | redact)
	expect_eq "redact hskey-${kind}" "${got}" "token hskey-[REDACTED] end"
done

# --- a tailscale private key (LC-1/LC-4 relay probes) is redacted and scanned -
pk="privkey:$(hex 32)"
got=$(printf '{"k":"%s"}\n' "${pk}" | redact)
expect_eq "redact privkey" "${got}" '{"k":"privkey:[REDACTED]"}'
mkdir -p "${TEST_ROOT}/privkey"
printf 'state %s\n' "${pk}" >"${TEST_ROOT}/privkey/state.txt"
if evidence_scan "${TEST_ROOT}/privkey" >/dev/null; then fail "scan misses a privkey"; else pass; fi
printf 'public nodekey:%s\n' "$(hex 32)" >"${TEST_ROOT}/privkey/state.txt"
if evidence_scan "${TEST_ROOT}/privkey" >/dev/null; then pass; else fail "scan flags a public nodekey"; fi

# --- a display prefix is not a credential: the scan ignores it --------------
mkdir -p "${TEST_ROOT}/prefix"
printf 'listed prefix hskey-api-0123456789ab\n' >"${TEST_ROOT}/prefix/list.txt"
if evidence_scan "${TEST_ROOT}/prefix" >/dev/null; then pass; else fail "scan flags a display prefix"; fi

# --- registered secrets, plain and base64 (padded and unpadded) -------------
secret="s3cr3t-$(hex 10)"
register_secret "${secret}"
got=$(printf 'pw=%s;\n' "${secret}" | redact)
expect_eq "redact registered plain" "${got}" "pw=[REDACTED];"
b64=$(printf '%s' "${secret}" | base64 | tr -d '\n')
got=$(printf '{"data":{"password":"%s"}}\n' "${b64}" | redact)
expect_absent "redact registered base64" "${got}" "${b64%%=*}"
if jq -e . >/dev/null 2>&1 <<<"${got}"; then pass; else fail "base64 redaction broke JSON: ${got}"; fi

# --- redaction keeps JSON valid ---------------------------------------------
got=$(printf '{"a":"PGPASSWORD=abc","x":1}\n' | redact)
if [[ $(jq -r .x <<<"${got}" 2>/dev/null) == 1 && $(jq -r .a <<<"${got}") == "PGPASSWORD=[REDACTED]" ]]; then
	pass
else
	fail "PGPASSWORD redaction broke JSON: ${got}"
fi
got=$(printf '{"h":"Authorization: Bearer tok123","y":2}\n' | redact)
if [[ $(jq -r .y <<<"${got}" 2>/dev/null) == 2 && $(jq -r .h <<<"${got}") == "Authorization: Bearer [REDACTED]" ]]; then
	pass
else
	fail "Bearer redaction broke JSON: ${got}"
fi
got=$(printf '["TS_AUTHKEY=tskey-x","next"]\n' | redact)
expect_eq "TS_AUTHKEY redaction keeps the array" "$(jq -c . <<<"${got}" 2>/dev/null)" '["TS_AUTHKEY=[REDACTED]","next"]'

# --- part() redacts attempted and observed ---------------------------------
part T-1 oracle PASS "curl with ${secret}" "saw ${secret}"
rec=$(cat "${RUN_DIR}/scenarios/T-1.oracle.json")
expect_absent "part redacts attempted/observed" "${rec}" "${secret}"
expect_eq "part verdict" "$(jq -r .verdict <<<"${rec}")" PASS

# --- evidence_scan: a planted file fails, a clean folder passes ------------
mkdir -p "${TEST_ROOT}/scan/sub"
printf 'nothing here\n' >"${TEST_ROOT}/scan/clean.txt"
if evidence_scan "${TEST_ROOT}/scan" >/dev/null; then pass; else fail "clean folder flagged"; fi
printf 'leak %s\n' "${secret}" >"${TEST_ROOT}/scan/sub/planted.log"
hits=$(evidence_scan "${TEST_ROOT}/scan")
rc=$?
expect_eq "scan exit on planted secret" "${rc}" 1
expect_eq "scan names the planted file" "${hits}" "${TEST_ROOT}/scan/sub/planted.log"
rm -f "${TEST_ROOT}/scan/sub/planted.log"
printf '{"k":"%s"}\n' "${b64}" >"${TEST_ROOT}/scan/b64.json"
evidence_scan "${TEST_ROOT}/scan" >/dev/null
expect_eq "scan exit on planted base64 secret" "$?" 1
rm -f "${TEST_ROOT}/scan/b64.json"
printf 'k=hskey-client-%s-%s\n' "$(hex 6)" "$(hex 32)" >"${TEST_ROOT}/scan/shape.txt"
evidence_scan "${TEST_ROOT}/scan" >/dev/null
expect_eq "scan exit on hskey shape" "$?" 1

# A binary file (NUL bytes) holding a registered secret or an hskey shape
# is flagged too (lifecycle review R-08: grep -a, not -I).
rm -f "${TEST_ROOT}/scan/shape.txt"
printf '\000\001bin %s\000\n' "${secret}" >"${TEST_ROOT}/scan/planted.bin"
evidence_scan "${TEST_ROOT}/scan" >/dev/null
expect_eq "scan exit on a secret in a binary file" "$?" 1
printf '\000\001hskey-api-%s-%s\000\n' "$(hex 6)" "$(hex 32)" >"${TEST_ROOT}/scan/planted.bin"
evidence_scan "${TEST_ROOT}/scan" >/dev/null
expect_eq "scan exit on an hskey shape in a binary file" "$?" 1
rm -f "${TEST_ROOT}/scan/planted.bin"

# --- redact_in_place then scan: the finish() sequence ----------------------
printf 'leak %s and hskey-auth-%s-%s\n' "${secret}" "$(hex 6)" "$(hex 32)" >"${TEST_ROOT}/scan/late.log"
rm -f "${TEST_ROOT}/scan/shape.txt"
for f in "${TEST_ROOT}/scan"/*; do redact_in_place "$f"; done
if evidence_scan "${TEST_ROOT}/scan" >/dev/null; then pass; else fail "scan still hits after redact_in_place"; fi

# --- short registered values are neither redacted nor scanned --------------
register_secret "abc"
expect_eq "short value not redacted" "$(printf 'abc\n' | redact)" "abc"

# --- metric_sum adds samples across pods and filters labels ----------------
cat >"${TEST_ROOT}/metrics.txt" <<'METRICS'
# HELP controlplane_verify_decisions_total x
controlplane_verify_decisions_total{decision="deny",reason="overloaded"} 3
controlplane_verify_decisions_total{decision="deny",reason="rate_limited"} 5
controlplane_verify_decisions_total{decision="deny",reason="overloaded"} 4
controlplane_verify_tenant_admits_total{tenant="alpha"} 2
controlplane_verify_tenant_admits_total{tenant="alpha"} 1
METRICS
expect_eq "metric_sum overloaded" "$(metric_sum "${TEST_ROOT}/metrics.txt" controlplane_verify_decisions_total 'reason="overloaded"')" 7
expect_eq "metric_sum tenant" "$(metric_sum "${TEST_ROOT}/metrics.txt" controlplane_verify_tenant_admits_total 'tenant="alpha"')" 3
expect_eq "metric_sum absent" "$(metric_sum "${TEST_ROOT}/metrics.txt" controlplane_verify_decisions_total 'reason="cached_deny"')" 0

# --- restores run newest first and pop removes one entry -------------------
ORDER=""
r_one() { ORDER="${ORDER}1"; }
r_two() { ORDER="${ORDER}2"; }
r_bad() { return 1; }
restore_push r_one
restore_push r_two
restore_push r_bad
restore_pop r_bad
RESTORE_FAILED=false
: >"${WORK}/restores-run"
run_pending_restores
expect_eq "restores LIFO" "${ORDER}" "21"
expect_eq "restore list empty" "$(wc -l <"${WORK}/restores" | tr -d ' ')" 0
restore_push r_bad
run_pending_restores
expect_eq "failed restore recorded" "${RESTORE_FAILED}" true

# --- observations are recorded redacted ------------------------------------
observe T-2 "note" "saw ${secret}"
expect_absent "observe redacts" "$(cat "${RUN_DIR}/scenarios/T-2.observations.jsonl")" "${secret}"

# --- combine_verdict: spec "Control misbehaves" -----------------------------
for c in PASS:PASS:PASS PASS:FAIL:FAIL PASS:BLOCKED:FAIL PASS:INCONCLUSIVE:FAIL \
	PASS::FAIL PASS:bogus:FAIL FAIL:PASS:FAIL BLOCKED:FAIL:FAIL BLOCKED:PASS:BLOCKED \
	INCONCLUSIVE:PASS:INCONCLUSIVE INCONCLUSIVE:BLOCKED:BLOCKED NOT_EXERCISED:NOT_EXERCISED:NOT_EXERCISED; do
	IFS=: read -r o n want <<<"${c}"
	expect_eq "combine_verdict ${o}/${n}" "$(combine_verdict "${o}" "${n}")" "${want}"
done

# --- restarts_stable compares restart snapshots per pod ---------------------
rs() { if restarts_stable "$1" "$2"; then echo yes; else echo no; fi; }
expect_eq "restarts unchanged" "$(rs "a=0,b=1" "a=0,b=1")" yes
expect_eq "old pod gone after rollout" "$(rs "a=0,old=0" "a=0")" yes
expect_eq "new pod with no restarts" "$(rs "a=0" "a=0,new=0")" yes
expect_eq "restart counted" "$(rs "a=0,b=1" "a=0,b=2")" no
expect_eq "terminating pod restarted" "$(rs "old=0,a=0" "a=0,old=1")" no
expect_eq "new pod already restarted" "$(rs "a=0" "a=0,new=1")" no
expect_eq "OOMKilled after" "$(rs "a=0" "a=0:OOMKilled")" no
expect_eq "prefix names not confused" "$(rs "ab=3" "a=0,ab=3")" yes
expect_eq "empty after snapshot" "$(rs "a=0,b=1" "")" no
expect_eq "empty before snapshot" "$(rs "" "a=0")" no
expect_eq "both snapshots empty" "$(rs "" "")" no

# --- operator_restarts never reports a failed sample as a snapshot ----------
# k is stubbed: K_RC is kubectl's exit status, K_OUT what it printed.
snap() (
	k() {
		printf '%s' "${K_OUT}"
		return "${K_RC}"
	}
	out=$(operator_restarts)
	printf '%s|%s' "$?" "${out}"
)
K_RC=0 K_OUT='{"items":[{"metadata":{"name":"b"},"status":{"containerStatuses":[{"restartCount":2,"lastState":{"terminated":{"reason":"OOMKilled"}}}]}},{"metadata":{"name":"a"},"status":{"containerStatuses":[{"restartCount":0}]}}]}'
expect_eq "snapshot of two pods" "$(snap)" "0|a=0,b=2:OOMKilled"
K_RC=1 K_OUT=''
expect_eq "kubectl failed" "$(snap)" "1|"
K_RC=1 K_OUT='{"items":[{"metadata":{"name":"a"},"status":{"containerStatuses":[{"restartCount":0}]}}]}'
expect_eq "kubectl failed after printing" "$(snap)" "1|"
K_RC=0 K_OUT='{"items":[]}'
expect_eq "no operator pod listed" "$(snap)" "1|"
K_RC=0 K_OUT='{"items":[{"metadata":'
expect_eq "truncated kubectl output" "$(snap)" "1|"
K_RC=0 K_OUT=''
expect_eq "empty kubectl output" "$(snap)" "1|"

printf 'redact_test: %d passed, %d failed\n' "${PASSED}" "${FAILED}"
((FAILED == 0))
