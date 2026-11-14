#!/usr/bin/env bash
# End-to-end tenant-isolation and lifecycle harness (OpenSpec changes
# tenant-isolation-acceptance, tasks 6.1/6.2/6.5, and lifecycle-acceptance,
# task 6.2). Read README.md first.
#
#   bash controlplane/hack/e2e/run.sh --cluster tlh-e2e \
#     --evidence .kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/<UTC stamp>/e2e.json
#
# Brings up a fresh k3d cluster with a k3d-managed registry bound to
# 127.0.0.1, builds the headscale, operator, derper, derpprobe and derpflood
# images from this tree and pins them by digest (the local push digest must
# equal the registry's), installs cert-manager and Envoy Gateway at their
# pinned versions, runs the /ts2021 spike, applies deploy/overlays/dev
# through a generated digest-pinning overlay, creates tenants alpha and
# bravo (then gamma), joins DERP-only tailscale clients and runs SC-1..SC-11,
# the security checks SEC-1..SEC-8 (task 6.5, security review 6.4), the
# lifecycle scenarios LC-1..LC-9, SEC-9..SEC-13, SEC-14, SEC-15 and REG-1
# (lifecycle-acceptance; SEC-14/SEC-15 from review-lifecycle.md R-01/R-02 and
# rereview-lifecycle.md RR-01/RR-06),
# each with its oracle and negative control.
#
# Evidence: when the directory of --evidence is a UTC stamp
# (YYYYMMDDTHHMMSSZ), that directory is this run's folder: it must not
# exist yet (or be empty), and e2e.json and README.md are written into it.
# Otherwise the directory of --evidence is the evidence root: each run
# writes a NEW folder <root>/<UTC timestamp>/ and the exact --evidence path
# is refreshed as a copy of this run's e2e.json (a pointer to the latest
# run). Earlier folders are never touched.
#
# Exit status: 0 PASS, 1 FAIL, 2 BLOCKED (tooling or infrastructure
# unavailable, spike failed, budget exhausted), 3 usage error.
#
# Cleanup: `k3d cluster delete <cluster>` and the registry on exit, unless
# --keep. A later run deletes a kept cluster before creating its own.
set -uo pipefail

usage() {
	cat <<'EOF'
usage: run.sh [--cluster NAME] [--evidence PATH] [--keep] [--k3s-image REF] [--registry-port PORT]

  --cluster NAME        k3d cluster name (default tlh-e2e)
  --evidence PATH       evidence file: <dir>/<UTC stamp>/e2e.json writes the run into that new
                        folder; any other <dir>/<file> makes <dir> the evidence root and <file>
                        a pointer to the latest run
                        (default .kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/<now>/e2e.json)
  --keep                keep the cluster and registry after the run
  --k3s-image REF       k3s node image (default pinned in lib/bringup.sh, Kubernetes 1.35)
  --registry-port PORT  host port of the k3d registry (default 5111)
EOF
}

E2E_DIR=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "${E2E_DIR}/../../.." && pwd)

# shellcheck source=lib/common.sh
. "${E2E_DIR}/lib/common.sh"
# shellcheck source=lib/bringup.sh
. "${E2E_DIR}/lib/bringup.sh"
# shellcheck source=lib/scenarios.sh
. "${E2E_DIR}/lib/scenarios.sh"
# shellcheck source=lib/security.sh
. "${E2E_DIR}/lib/security.sh"
# shellcheck source=lib/lifecycle.sh
. "${E2E_DIR}/lib/lifecycle.sh"
# shellcheck source=lib/purge_tamper.sh
. "${E2E_DIR}/lib/purge_tamper.sh"

PHASE=tenant-lifecycle-hardening
CLUSTER=tlh-e2e
EVIDENCE="${REPO}/.kbd-orchestrator/phases/${PHASE}/evidence/$(date -u +%Y%m%dT%H%M%SZ)/e2e.json"
KEEP=false
K3S_IMAGE=${K3S_IMAGE_DEFAULT}
REGISTRY_PORT=5111
ARGV_JSON=$(printf '%s\n' "$0" "$@" | jq -Rsc 'split("\n") | .[:-1]')

while [[ $# -gt 0 ]]; do
	case $1 in
	--cluster) CLUSTER=${2:?}; shift 2 ;;
	--evidence) EVIDENCE=${2:?}; shift 2 ;;
	--keep) KEEP=true; shift ;;
	--k3s-image) K3S_IMAGE=${2:?}; shift 2 ;;
	--registry-port) REGISTRY_PORT=${2:?}; shift 2 ;;
	-h | --help) usage; exit 0 ;;
	*) usage >&2; exit 3 ;;
	esac
done

if [[ ! ${CLUSTER} =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]]; then
	echo "invalid --cluster ${CLUSTER}" >&2
	exit 3
fi
case ${EVIDENCE} in /*) ;; *) EVIDENCE="${PWD}/${EVIDENCE}" ;; esac

KCTX="k3d-${CLUSTER}"
REGISTRY_NAME="${CLUSTER}-registry.localhost"
# gamma: the tenant LC-1..LC-3 delete (gamma-c1 joins it at bring-up).
DNS_TENANTS="alpha bravo gamma"
SC_IDS="SC-1 SC-2 SC-3 SC-4 SC-5 SC-6 SC-7 SC-8 SC-9 SC-10 SC-11"
SEC_IDS="SEC-1 SEC-2 SEC-3 SEC-4 SEC-5 SEC-6 SEC-7 SEC-8 SEC-9 SEC-10 SEC-11 SEC-12 SEC-13 SEC-14 SEC-15"
# LC-1..LC-7 and SEC-9 are contract scenarios; LC-8, LC-9 and SEC-10..SEC-13
# are the threat-model section 8.5 checks (signed amendment); SEC-14 and
# SEC-15 come from the lifecycle security review (R-01, R-02; SEC-15's role
# sub-case from the re-review, RR-01). IDs match ^[A-Z]+-[0-9]+$.
LC_IDS="LC-1 LC-2 LC-3 LC-4 LC-5 LC-6 LC-7 LC-8 LC-9"
REG_IDS="REG-1"
ALL_IDS="${SC_IDS} ${SEC_IDS} ${LC_IDS} ${REG_IDS}"

# Lifecycle flags of the e2e operator (lifecycle-acceptance design decision
# 2), applied by the generated overlay.
E2E_DELETION_GRACE=90s
GRACE_SECONDS=90
E2E_PREFIX_QUARANTINE=720h

# --- evidence folder: new per run, never overwritten -------------------------
EVIDENCE_ROOT=$(dirname "${EVIDENCE}")
STAMPED=false
if [[ $(basename "${EVIDENCE_ROOT}") =~ ^[0-9]{8}T[0-9]{6}Z$ ]]; then
	# --evidence <dir>/<UTC stamp>/e2e.json: that folder is this run's.
	if [[ -e ${EVIDENCE_ROOT} && -n $(ls -A "${EVIDENCE_ROOT}" 2>/dev/null) ]]; then
		echo "evidence folder ${EVIDENCE_ROOT} exists and is not empty; earlier evidence is never rewritten" >&2
		exit 3
	fi
	STAMPED=true
	RUN_DIR=${EVIDENCE_ROOT}
else
	RUN_ID=$(date -u +%Y%m%dT%H%M%SZ)
	RUN_DIR="${EVIDENCE_ROOT}/${RUN_ID}"
	n=1
	while [[ -e ${RUN_DIR} ]]; do
		RUN_DIR="${EVIDENCE_ROOT}/${RUN_ID}-${n}"
		n=$((n + 1))
	done
fi
RUN_ID=$(basename "${RUN_DIR}")
mkdir -p "${RUN_DIR}/logs" "${RUN_DIR}/scenarios"
: >"${RUN_DIR}/commands.jsonl"
: >"${RUN_DIR}/steps.jsonl"
: >"${RUN_DIR}/images-built.jsonl"
: >"${RUN_DIR}/images-upstream.jsonl"
: >"${RUN_DIR}/run.log"

WORK=$(mktemp -d "${TMPDIR:-/tmp}/mtcp-e2e.XXXXXX")
chmod 700 "${WORK}"
: >"${WORK}/secrets"
chmod 600 "${WORK}/secrets"
: >"${WORK}/restores"

STARTED_AT=$(now)
HEADSCALE_REF="" HEADSCALE2_REF="" OPERATOR_REF="" DERPER_REF="" DERPPROBE_REF="" DERPFLOOD_REF="" TAILSCALE_IMAGE="" CURL_IMAGE=""
ASSERT="${WORK}/bin/assert"
CHECKDERPMAP="${WORK}/bin/checkderpmap"
CLUSTER_CREATED=false

# --- freshness keys (adopted contract evidenceInvalidation) ------------------
freshness() {
	local contract="${REPO}/.kbd-orchestrator/phases/${PHASE}/adopted-contract.json"
	local recorded="" recomputed="" plan_rev=""
	if [[ -f ${contract} ]]; then
		recorded=$(jq -r '.identity.contractDigest // ""' "${contract}")
		plan_rev=$(jq -r '.identity.planRevision // ""' "${contract}")
		recomputed=$(jq -S -c 'del(.identity.contractDigest) | del(.identity.planRevision)' "${contract}" | shasum -a 256 | awk '{print $1}')
	fi
	local specs="${WORK}/specs.jsonl" f change
	: >"${specs}"
	for f in "${REPO}"/openspec/changes/*/specs/*/spec.md; do
		[[ -f $f ]] || continue
		change=${f#"${REPO}/openspec/changes/"}
		change=${change%%/*}
		[[ ${change} == archive ]] && continue
		jq -cn --arg c "${change}" --arg d "$(shasum -a 256 "$f" | awk '{print $1}')" '{($c): $d}' >>"${specs}"
	done
	local delta
	delta=$(cd "${REPO}" && {
		git diff HEAD --binary -- controlplane deploy
		git ls-files --others --exclude-standard -z -- controlplane deploy | xargs -0 shasum -a 256 2>/dev/null
	} | shasum -a 256 | awk '{print $1}')
	jq -n \
		--arg recorded "${recorded}" --arg recomputed "${recomputed}" --arg planRevision "${plan_rev}" \
		--slurpfile specs "${specs}" \
		--arg head "$(git -C "${REPO}" rev-parse HEAD 2>/dev/null)" \
		--arg cp "$(git -C "${REPO}" rev-parse HEAD:controlplane 2>/dev/null)" \
		--arg dp "$(git -C "${REPO}" rev-parse HEAD:deploy 2>/dev/null)" \
		--arg dirty "$(git -C "${REPO}" status --porcelain -- controlplane deploy | wc -l | tr -d ' ')" \
		--arg delta "${delta}" \
		'{contractDigest: $recorded, contractDigestRecomputed: $recomputed,
		  contractDigestMatches: ($recorded != "" and $recorded == $recomputed),
		  planRevision: $planRevision, specDigests: ($specs | add // {}),
		  git: {head: $head, controlplaneTree: $cp, deployTree: $dp,
		        uncommittedPathsUnderControlplaneAndDeploy: ($dirty | tonumber),
		        workingTreeDeltaDigest: $delta}}' >"${WORK}/freshness.json"
}

build_tools() {
	mkdir -p "${WORK}/bin"
	run_cmd --timeout 600 -- bash -c 'cd "$1" && go build -o "$2/assert" ./hack/e2e/assert && go build -o "$2/checkderpmap" ./hack/checkderpmap' \
		build-tools "${REPO}/controlplane" "${WORK}/bin"
	if ((RC != 0)); then STEP_NOTE="building the assertion helpers failed"; return 1; fi
	return 0
}

# --- finalisation (EXIT trap) --------------------------------------------------
CLEANUP_JSON='{"attempted": false}'

collect_cluster_facts() {
	k get --raw /version >/dev/null 2>&1 || return 0
	SECTION=collect
	# Every credential the cluster holds is registered before anything else
	# is collected, so redaction covers values the run never read itself.
	register_cluster_secrets
	save_operator_logs operator.log
	save_log controlplane-derp deployment/derper derper.log
	save_log tenant-alpha deployment/headscale headscale-alpha.log
	save_log tenant-bravo deployment/headscale headscale-bravo.log
	local p
	for p in alpha-c1 alpha-c2 bravo-c1 bravo-c2 gamma-c1; do save_log e2e-clients "pod/${p}" "${p}.log"; done
	k get pods -A -o json 2>/dev/null |
		jq '[.items[] | .metadata.namespace as $ns | .status.containerStatuses[]? | {namespace: $ns, image, imageID}] | unique_by(.image)' \
			>"${RUN_DIR}/images-running.json" 2>/dev/null || true
	k get tenants -o json 2>/dev/null | jq '[.items[] | {name: .metadata.name, status: .status}]' 2>/dev/null | redact >"${RUN_DIR}/tenants-final.json" || true
	k get events -A --sort-by=.lastTimestamp 2>/dev/null | tail -n 300 | redact >"${RUN_DIR}/logs/events.txt" || true
}

cleanup_cluster() {
	SECTION=cleanup
	if [[ ${KEEP} == true ]]; then
		CLEANUP_JSON=$(jq -cn --arg c "${CLUSTER}" '{attempted: false, kept: true, cluster: $c,
			note: "--keep: cluster and registry left running; the next run deletes them first"}')
		return
	fi
	if [[ ${CLUSTER_CREATED} != true ]]; then
		CLEANUP_JSON='{"attempted": false, "kept": false, "note": "no cluster was created (preflight did not pass)"}'
		return
	fi
	delete_cluster_and_registry
	local left_cluster left_registry verdict=PASS
	left_cluster=$(k3d cluster list -o json 2>/dev/null | jq -r --arg c "${CLUSTER}" '[.[] | select(.name == $c)] | length')
	left_registry=$(k3d registry list -o json 2>/dev/null | jq -r --arg r "k3d-${REGISTRY_NAME}" '[.[] | select(.name == $r)] | length')
	if [[ ${left_cluster:-1} != 0 || ${left_registry:-1} != 0 ]]; then verdict=FAIL; fi
	CLEANUP_JSON=$(jq -cn --arg c "${CLUSTER}" --arg v "${verdict}" --arg lc "${left_cluster}" --arg lr "${left_registry}" \
		--slurpfile cmds <(jq -c 'select(.section == "cleanup")' "${RUN_DIR}/commands.jsonl") \
		'{attempted: true, kept: false, cluster: $c, verdict: $v,
		  clustersLeft: $lc, registriesLeft: $lr, commands: $cmds}')
}

overall_verdict() {
	local s v fail=false blocked=false incomplete=false
	# Every scenario, earlier and lifecycle alike, must PASS in this run
	# (spec "Final run covers every scenario"); INCONCLUSIVE counts as
	# incomplete (BLOCKED), never as PASS.
	for s in ${ALL_IDS}; do
		v=$(jq -r .verdict "${RUN_DIR}/scenarios/${s}.json" 2>/dev/null || echo MISSING)
		case ${v} in
		PASS) ;;
		FAIL) fail=true ;;
		BLOCKED) blocked=true ;;
		*) incomplete=true ;;
		esac
	done
	[[ ${BRINGUP_VERDICT} == FAIL ]] && fail=true
	[[ ${BRINGUP_VERDICT} == BLOCKED ]] && blocked=true
	if [[ ${fail} == true ]]; then
		OVERALL=FAIL
	elif [[ ${blocked} == true || ${incomplete} == true ]]; then
		OVERALL=BLOCKED
	else
		OVERALL=PASS
	fi
	OVERALL_REASON=${BRINGUP_REASON}
	[[ -n ${OVERALL_REASON} ]] || OVERALL_REASON=${STOP_REASON}
	if [[ ${OVERALL} == PASS && $(jq -r '.verdict // "PASS"' <<<"${CLEANUP_JSON}") == FAIL ]]; then
		OVERALL=FAIL
		OVERALL_REASON="teardown left the cluster or registry behind"
	fi
	if [[ ${OVERALL} != FAIL && $(jq -r '.verdict // "PASS"' <<<"${RESTORES_JSON}") == FAIL ]]; then
		OVERALL=FAIL
		OVERALL_REASON="a restore of weakened cluster state failed"
	fi
}

# --- evidence scan (review 6.4 M6/N5, SEC-8) -----------------------------------
EVIDENCE_SCAN_JSON='{"verdict": "NOT_EXERCISED"}'

# scan_run_dir: redact every regular file of the run folder in place (the
# public dev CA certificate is left byte-identical), then scan the folder
# for every registered secret (plain and base64) and hskey-shaped strings.
# Any hit makes the overall verdict FAIL.
scan_run_dir() {
	local f n=0 hits rc
	while IFS= read -r f; do
		n=$((n + 1))
		[[ $(basename "$f") == dev-ca.crt ]] && continue
		redact_in_place "$f"
	done < <(find "${RUN_DIR}" -type f)
	hits=$(evidence_scan "${RUN_DIR}")
	rc=$?
	local v=PASS
	case ${rc} in
	0) ;;
	1) v=FAIL ;;
	*) v=BLOCKED ;;
	esac
	EVIDENCE_SCAN_JSON=$(jq -cn --arg v "${v}" --argjson n "${n}" \
		--argjson reg "$(awk 'length($0) >= 6' "${WORK}/secrets" | wc -l | tr -d ' ')" \
		--arg hits "${hits}" --arg shape "${HSKEY_SHAPE}" \
		'{verdict: $v, filesScanned: $n, registeredValues: $reg, hskeyShape: $shape,
		  redactedInPlace: true, hits: ($hits | split("\n") | map(select(. != "")))}')
	if [[ ${v} == FAIL ]]; then
		log "evidence scan: credential material found in: ${hits}"
		sec8_finish_scan_failed "${hits}"
	fi
}

write_readme() {
	local s verdicts="" pointer
	for s in ${ALL_IDS}; do
		verdicts="${verdicts}- ${s}: $(jq -r '.verdict // "NOT_EXERCISED"' "${RUN_DIR}/scenarios/${s}.json" 2>/dev/null || echo NOT_EXERCISED)
"
	done
	if [[ ${STAMPED} == true ]]; then
		pointer=" Its path was given by --evidence."
	else
		pointer=" The file $(basename "${EVIDENCE}") in the parent directory is a copy of this run's e2e.json, refreshed by every run as a pointer to the latest one."
	fi
	cat >"${RUN_DIR}/README.md" <<EOF
# e2e run ${RUN_ID}

Tenant-isolation and lifecycle acceptance run (OpenSpec changes
\`tenant-isolation-acceptance\`, tasks 6.1/6.2/6.5, and
\`lifecycle-acceptance\`, task 6.2), produced by
\`controlplane/hack/e2e/run.sh\`.

- Overall verdict: **${OVERALL}**${OVERALL_REASON:+ (${OVERALL_REASON})}
- Started ${STARTED_AT}, finished $(now); cluster \`${CLUSTER}\`; keep=${KEEP}
- Operator flags of the run: \`--deletion-grace-period=${E2E_DELETION_GRACE}\`,
  \`--prefix-quarantine=${E2E_PREFIX_QUARANTINE}\`, two replicas.
- \`e2e.json\` is the evidence record: freshness keys, tool and component
  versions, image digests (local push digest and registry digest, both
  headscale builds), bring-up steps, the spike verdict, every scenario
  (SC-1..SC-11, SEC-1..SEC-13, SEC-14, SEC-15, LC-1..LC-9, REG-1: oracle, negative control,
  verdict, observations, every command with argv, exit code and redacted
  stdout/stderr excerpts), the restores run at exit, the evidence scan, the
  Tenant teardown through the operator and the cleanup result.
- Overall PASS requires every scenario to PASS in this run; INCONCLUSIVE
  (LC-1 and LC-4 when not every operator replica admitted the probed key
  before the transition; LC-7 when every leader kill missed the window) is
  never PASS. DB-1..DB-3 run as separate boundary-packet commands; the phase
  verdict combines them with this verdict in boundary-results.json.

Scenario verdicts:

${verdicts}
This folder is written once and never overwritten.${pointer} Earlier runs
stay in their own dated folders.

Contents: \`scenarios/\` (per-scenario records), \`commands.jsonl\`,
\`steps.jsonl\`, \`logs/\` (redacted pod and operator logs, relay probe
summaries), \`spike-ts2021/\` (task 4.1 spike evidence), \`overlay/\` (the
generated digest-pinning overlay and the CoreDNS entries), \`dev-ca.crt\`
(public CA certificate only), node-key lists and status snapshots used by
SC-4, node lists used by SC-9, LC-4 and LC-5, address ledger snapshots
(\`ledger-*.json\`, \`lc3-*\`), \`lc6-egress-patch.json\` (the NetworkPolicy
patch that blocked operator->Postgres egress), deployment image lists of
LC-5.

No credential is stored: API keys, pre-auth keys, database passwords and
the registered node private keys of the relay probes (LC-1, LC-4) were
held in memory or in a private temp directory, passed to pods on
stdin or through short-lived Secrets, and every recorded byte went through
redaction. At exit every file here was redacted once more in place and
scanned for every registered secret (plain and base64), hskey-shaped and
privkey-shaped strings: \`evidenceScan\` in \`e2e.json\` records the result (any hit is an
overall FAIL).
EOF
}

# --- restores and key Secrets (review 6.4 N6) ---------------------------------
RESTORES_JSON='{"verdict": "PASS", "run": []}'

finish_restores() {
	k get --raw /version >/dev/null 2>&1 || {
		RESTORES_JSON='{"verdict": "NOT_EXERCISED", "note": "cluster API unreachable at exit", "run": []}'
		return 0
	}
	: >"${WORK}/restores-run"
	RESTORE_FAILED=false
	run_pending_restores
	# Key Secrets of the e2e clients never outlive the run, whatever path
	# ended it: every Secret labelled by key_secret, then (security review
	# lifecycle R-07) every e2e-clients Secret whose name ends in -key,
	# labelled or not.
	SECTION=restore
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients delete secret -l e2e.know-me.tools/key=true --ignore-not-found
	local del_rc=${RC} named_rc=0 names v=PASS
	run_cmd -- kubectl --context "${KCTX}" -n e2e-clients get secrets -o 'jsonpath={range .items[*]}{.metadata.name}{"\n"}{end}'
	if ((RC != 0)); then
		named_rc=${RC}
	else
		names=$(grep -E -- '-key$' "${OUT}" | tr '\n' ' ')
		if [[ -n ${names// /} ]]; then
			# shellcheck disable=SC2086 # names is a deliberate word list of Secret names.
			run_cmd -- kubectl --context "${KCTX}" -n e2e-clients delete secret ${names} --ignore-not-found
			named_rc=${RC}
		fi
	fi
	[[ ${RESTORE_FAILED} == true || ${del_rc} != 0 || ${named_rc} != 0 ]] && v=FAIL
	RESTORES_JSON=$(jq -cn --arg v "${v}" --argjson delrc "${del_rc}" --argjson namedrc "${named_rc}" \
		--slurpfile run <(jq -Rc . "${WORK}/restores-run") \
		'{verdict: $v, run: $run, keySecretsDeleted: ($delrc == 0 and $namedrc == 0)}')
}

finish() {
	local rc=$?
	trap - EXIT INT TERM
	SECTION=finalize
	if [[ ${CLUSTER_CREATED} == true ]]; then
		finish_restores
		collect_cluster_facts
		# Every Tenant left is deleted through the operator and waited for
		# (never by editing finalizers) before the cluster goes.
		if k get --raw /version >/dev/null 2>&1; then teardown_tenants; fi
	fi
	cleanup_cluster
	CLEANUP_JSON=$(jq -c --argjson t "${TEARDOWN_JSON}" \
		'. + {tenantTeardown: $t} | if $t.verdict == "FAIL" then .verdict = "FAIL" else . end' <<<"${CLEANUP_JSON}")
	rm -rf "${E2E_DIR}/.work/${RUN_ID}"
	[[ -f ${WORK}/freshness.json ]] || freshness
	# Redact in place and scan before the record is assembled, so the scan
	# result and any SEC-8 change it causes are part of e2e.json.
	scan_run_dir
	overall_verdict
	if [[ $(jq -r .verdict <<<"${EVIDENCE_SCAN_JSON}") == FAIL ]]; then
		OVERALL=FAIL
		OVERALL_REASON="evidence scan found credential material (evidenceScan.hits)"
	fi

	local scen="${WORK}/scenarios.jsonl" s
	: >"${scen}"
	for s in ${ALL_IDS}; do
		if [[ -f ${RUN_DIR}/scenarios/${s}.json ]]; then
			jq -c . "${RUN_DIR}/scenarios/${s}.json" >>"${scen}"
		else
			jq -cn --arg id "${s}" --arg r "${STOP_REASON:-${BRINGUP_REASON:-harness ended early (exit ${rc})}}" \
				'{id: $id, verdict: "NOT_EXERCISED", notExercisedReason: $r}' >>"${scen}"
		fi
	done

	jq -n \
		--arg runId "${RUN_ID}" --arg started "${STARTED_AT}" --arg finished "$(now)" \
		--argjson argv "${ARGV_JSON}" --arg cluster "${CLUSTER}" --arg evidence "${EVIDENCE}" \
		--argjson keep "${KEEP}" --arg k3s "${K3S_IMAGE}" \
		--slurpfile fresh "${WORK}/freshness.json" \
		--slurpfile tools <(cat "${RUN_DIR}/tools.json" 2>/dev/null || echo '[]') \
		--slurpfile kver <(cat "${RUN_DIR}/kubernetes-version.json" 2>/dev/null || echo 'null') \
		--slurpfile helm <(jq '[.[] | {name, namespace, chart, app_version}]' "${RUN_DIR}/helm-releases.json" 2>/dev/null || echo 'null') \
		--slurpfile built <(jq -s . "${RUN_DIR}/images-built.jsonl") \
		--slurpfile upstream <(jq -s . "${RUN_DIR}/images-upstream.jsonl") \
		--slurpfile registry <(cat "${RUN_DIR}/registry-binding.json" 2>/dev/null || echo 'null') \
		--slurpfile running <(cat "${RUN_DIR}/images-running.json" 2>/dev/null || echo 'null') \
		--arg tailscale "${TAILSCALE_IMAGE}" --arg curl "${CURL_IMAGE}" \
		--arg hs1 "${HEADSCALE_REF}" --arg hs2 "${HEADSCALE2_REF}" \
		--arg grace "${E2E_DELETION_GRACE}" --arg quarantine "${E2E_PREFIX_QUARANTINE}" \
		--arg certManager "${CERT_MANAGER_VERSION}" --arg envoyGateway "${ENVOY_GATEWAY_VERSION}" \
		--slurpfile steps <(jq -s . "${RUN_DIR}/steps.jsonl") \
		--arg bringup "${BRINGUP_VERDICT}" --arg bringupReason "${BRINGUP_REASON}" \
		--arg spike "${SPIKE_VERDICT}" \
		--slurpfile scenarios <(jq -s . "${scen}") \
		--argjson cleanup "${CLEANUP_JSON}" \
		--argjson restores "${RESTORES_JSON}" \
		--argjson evidenceScan "${EVIDENCE_SCAN_JSON}" \
		--arg overall "${OVERALL}" --arg reason "${OVERALL_REASON}" --argjson exitBeforeFinalize "${rc}" \
		'{
		  schemaVersion: 1,
		  kind: "mtcp.e2e-evidence",
		  change: "lifecycle-acceptance",
		  changes: ["tenant-isolation-acceptance", "lifecycle-acceptance"],
		  runId: $runId, startedAt: $started, finishedAt: $finished,
		  statusVocabulary: ["PASS", "FAIL", "BLOCKED", "NOT_EXERCISED", "INCONCLUSIVE"],
		  operatorLifecycleFlags: {deletionGracePeriod: $grace, prefixQuarantine: $quarantine, replicas: 2},
		  invocation: {argv: $argv, cluster: $cluster, evidence: $evidence, keep: $keep},
		  freshnessKeys: ($fresh[0] + {
		    images: {built: $built[0], upstream: $upstream[0], tailscaleClient: $tailscale, curl: $curl,
		             headscaleDefault: $hs1, headscaleUpgrade: $hs2,
		             k3sNode: {ref: $k3s, pinnedBy: "committed-digest"}, running: $running[0], registry: $registry[0]},
		    versions: {certManager: $certManager, envoyGateway: $envoyGateway, kubernetes: $kver[0], helmReleases: $helm[0],
		               k3d: ([$tools[0][] | select(.tool == "k3d") | .version][0] // null)}
		  }),
		  tools: $tools[0],
		  harnessOverrides: [
		    "operator started with --zap-log-level=debug (generated overlay) so /verify decisions are logged per node key (SC-7)",
		    "images pinned by k3d registry digest through a generated overlay; committed overlays unchanged",
		    "headscale-image set through configMapGenerator behavior: replace (immutable operator config) in the generated overlay",
		    "operator egress to the API server: NetworkPolicy controlplane-operator-apiserver-egress patched to the cluster kubernetes Service IP and endpoint IPs (replaces the dev overlay 0.0.0.0/0 on 443/6443)",
		    "operator args --deletion-grace-period=90s and --prefix-quarantine=720h added by the generated overlay; --allowed-image-repositories left at its default (the repository of --headscale-image), which admits the second headscale build (same repository, tag e2e-b)",
		    "relay probes of LC-1/LC-4 use the derpflood image in -key-file mode with a registered client'"'"'s node private key read from its tailscaled state (redacted, never stored)"
		  ],
		  bringup: {verdict: $bringup, reason: $bringupReason, steps: $steps[0]},
		  spikeTs2021: {verdict: $spike, evidence: "spike-ts2021/"},
		  scenarios: $scenarios[0],
		  securityChecks: {source: ".agent-team/findings/security/review-6.4.md; threat-model.md section 8.5 (SEC-10..SEC-13); review-lifecycle.md R-01/R-02 (SEC-14, SEC-15); rereview-lifecycle.md RR-01/RR-06 (SEC-15)", ids: ($scenarios[0] | map(select(.id | startswith("SEC-"))) | map(.id))},
		  lifecycle: {source: ".kbd-orchestrator/phases/tenant-lifecycle-hardening/plan.md Contract binding; threat-model.md section 8.5 (LC-8, LC-9)",
		              ids: ($scenarios[0] | map(select(.id | startswith("LC-") or startswith("REG-"))) | map(.id))},
		  restores: $restores,
		  evidenceScan: $evidenceScan,
		  cleanup: $cleanup,
		  overall: {verdict: $overall, reason: $reason, exitStatusBeforeFinalize: $exitBeforeFinalize}
		}' >"${RUN_DIR}/e2e.json.tmp"

	# Last line of defence: the evidence must not contain a registered secret.
	redact <"${RUN_DIR}/e2e.json.tmp" >"${RUN_DIR}/e2e.json"
	rm -f "${RUN_DIR}/e2e.json.tmp"
	write_readme
	# The record and README are written after the folder scan: scan them too.
	local late
	if ! late=$(evidence_scan "${RUN_DIR}/e2e.json" "${RUN_DIR}/README.md"); then
		OVERALL=FAIL
		OVERALL_REASON="evidence scan found credential material in the final record"
		jq --arg late "${late}" '.overall.verdict = "FAIL" | .overall.reason = "evidence scan found credential material in the final record"
			| .evidenceScan.verdict = "FAIL" | .evidenceScan.lateHits = ($late | split("\n") | map(select(. != "")))' \
			"${RUN_DIR}/e2e.json" | redact >"${RUN_DIR}/e2e.json.tmp" && mv "${RUN_DIR}/e2e.json.tmp" "${RUN_DIR}/e2e.json"
		write_readme
	fi
	if [[ ${STAMPED} != true ]]; then cp "${RUN_DIR}/e2e.json" "${EVIDENCE}"; fi
	rm -rf "${WORK}"

	log "overall ${OVERALL}${OVERALL_REASON:+: ${OVERALL_REASON}}; evidence ${RUN_DIR}/e2e.json (pointer ${EVIDENCE})"
	case ${OVERALL} in
	PASS) exit 0 ;;
	FAIL) exit 1 ;;
	*) exit 2 ;;
	esac
}

trap finish EXIT
trap 'exit 130' INT TERM

# --- run ---------------------------------------------------------------------
log "run ${RUN_ID}: cluster ${CLUSTER}, evidence ${RUN_DIR}"
freshness

bringup_ok() { [[ ${BRINGUP_VERDICT} == PASS ]]; }

step preflight infra preflight
if bringup_ok; then CLUSTER_CREATED=true; step cluster infra cluster_up; fi
bringup_ok && step upstream-images infra pin_upstream_images
bringup_ok && step build-images product build_images
bringup_ok && step build-tools product build_tools
bringup_ok && step prerequisites infra install_prereqs
bringup_ok && step spike-ts2021 escalate run_spike
bringup_ok && step dev-overlay product apply_overlay
bringup_ok && step platform-ready product wait_platform
bringup_ok && step harness infra harness_up
bringup_ok && step dns product configure_dns
bringup_ok && step tenants product apply_tenants

if ! bringup_ok; then
	STOP=true
	STOP_REASON="bring-up ${BRINGUP_VERDICT}: ${BRINGUP_REASON}"
fi

run_scenario SC-1 "Tenant create converges" sc1
sc3_control_prejoin
if [[ ${STOP} == false ]]; then
	if ! step join-clients product join_clients; then
		STOP=true
		STOP_REASON="bring-up FAIL: ${BRINGUP_REASON}"
	fi
fi
run_scenario SC-2 "Same-tenant connectivity" sc2
run_scenario SC-3 "Bravo is populated" sc3
run_scenario SC-4 "No cross-tenant netmap entries" sc4
run_scenario SC-5 "No cross-tenant reachability" sc5
run_scenario SC-6 "Credentials are tenant-bound" sc6
# SEC-6's negative control judges verify deny counters as deltas from here
# (re-review 6.6, NL4): bursts during bring-up and client joins are not
# held against it.
if [[ ${STOP} == false ]]; then sec6_baseline; fi
run_scenario SC-7 "Shared derper relays only verified nodes" sc7
run_scenario SC-8 "Concurrent creates get disjoint prefixes" sc8
run_scenario SC-9 "State survives restart" sc9
run_scenario SC-10 "Per-tenant metrics" sc10
run_scenario SC-11 "Tenant credential confinement" sc11

# Security checks (task 6.5; adopted contract digest 2d31e402, scenarioMatrix
# SEC-1..SEC-8; source .agent-team/findings/security/review-6.4.md (d)).
run_scenario SEC-1 "NetworkPolicy is enforced across tenant and operator boundaries (R1)" sec1
run_scenario SEC-2 "Operator RBAC is confined to tenant namespaces (R6)" sec2
run_scenario SEC-3 "Tenant identity cannot be claimed by label (R8)" sec3
run_scenario SEC-4 "Debug endpoints are not exposed through CGNAT addressing (R9)" sec4
run_scenario SEC-5 "Admin keys are not minted on database failure; replaced keys are expired (R12/R19)" sec5
run_scenario SEC-6 "A /verify flood cannot deny service to other tenants (R14)" sec6
run_scenario SEC-7 "Per-tenant Postgres connection limits and template isolation hold (R17/R18)" sec7
run_scenario SEC-8 "Evidence contains no credential material (R10/R21)" sec8

# Lifecycle (lifecycle-acceptance task 6.2; order and overlaps in
# lib/lifecycle.sh). SEC-8 ran first so its event scan sees the topology of
# the earlier phase; the exit scan covers everything.
run_scenario SEC-9 "Operator namespace deletion is confined" sec9
lc_prepare
run_scenario LC-1 "Delete quiesces and holds data" lc1
run_scenario LC-9 "The grace clock is not shortened by the purge-after annotation (L5)" lc9
run_scenario LC-2 "Purge after grace releases everything" lc2
run_scenario SEC-10 "A nulled database stamp does not wedge the purge (L3)" sec10
run_scenario SEC-11 "A cross-database grant does not wedge the purge (L4)" sec11
run_scenario LC-3 "Released prefixes are quarantined" lc3
lc_create_b
run_scenario LC-4 "Suspend denies, resume restores" lc4
run_scenario LC-5 "Per-tenant upgrade rolls forward" lc5
run_scenario SEC-12 "A non-allowlisted image override is refused (L14)" sec12
run_scenario SEC-14 "A forged foreign-looking database stamp does not wedge the purge (R-01)" sec10b
run_scenario LC-6 "Purge with Postgres unreachable never half-releases" lc6
run_scenario LC-7 "Leader loss mid-purge releases exactly once" lc7
run_scenario LC-8 "A malformed quarantine key holds the purge at the release step (L7)" lc8
run_scenario SEC-13 "The purge does not delete a namespace without the guard binding (L2)" sec13
run_scenario SEC-15 "A peer tenant's tampered database does not wedge the purge (R-02, RR-01)" sec11b
run_scenario REG-1 "Previous scenarios still pass" reg1
exit 0
