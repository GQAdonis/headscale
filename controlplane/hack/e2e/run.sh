#!/usr/bin/env bash
# End-to-end tenant-isolation harness (OpenSpec change
# tenant-isolation-acceptance, tasks 6.1 and 6.2). Read README.md first.
#
#   bash controlplane/hack/e2e/run.sh --cluster mtcp-e2e \
#     --evidence .kbd-orchestrator/phases/multi-tenant-control-plane/evidence/e2e.json
#
# Brings up a fresh k3d cluster with a k3d-managed registry, builds the
# headscale, operator, derper and derpprobe images from this tree and pins
# them by registry digest, installs cert-manager and Envoy Gateway at their
# pinned versions, runs the /ts2021 spike, applies deploy/overlays/dev
# through a generated digest-pinning overlay, creates tenants alpha and
# bravo, joins DERP-only tailscale clients and runs SC-1..SC-11, each with
# its oracle and negative control.
#
# Evidence: the directory of --evidence is the evidence root. Each run
# writes a NEW folder <root>/<UTC timestamp>/ (e2e.json, README.md, logs,
# spike evidence, the generated overlay) and never touches earlier folders;
# the exact --evidence path is then refreshed as a copy of this run's
# e2e.json (a pointer to the latest run).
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

  --cluster NAME        k3d cluster name (default mtcp-e2e)
  --evidence PATH       evidence pointer file; its directory is the evidence root
                        (default .kbd-orchestrator/phases/multi-tenant-control-plane/evidence/e2e.json)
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

CLUSTER=mtcp-e2e
EVIDENCE="${REPO}/.kbd-orchestrator/phases/multi-tenant-control-plane/evidence/e2e.json"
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
DNS_TENANTS="alpha bravo"

# --- evidence folder: new per run, never overwritten -------------------------
EVIDENCE_ROOT=$(dirname "${EVIDENCE}")
RUN_ID=$(date -u +%Y%m%dT%H%M%SZ)
RUN_DIR="${EVIDENCE_ROOT}/${RUN_ID}"
n=1
while [[ -e ${RUN_DIR} ]]; do
	RUN_DIR="${EVIDENCE_ROOT}/${RUN_ID}-${n}"
	n=$((n + 1))
done
RUN_ID=$(basename "${RUN_DIR}")
mkdir -p "${RUN_DIR}/logs" "${RUN_DIR}/scenarios"
: >"${RUN_DIR}/commands.jsonl"
: >"${RUN_DIR}/steps.jsonl"
: >"${RUN_DIR}/images-built.jsonl"
: >"${RUN_DIR}/run.log"

WORK=$(mktemp -d "${TMPDIR:-/tmp}/mtcp-e2e.XXXXXX")
chmod 700 "${WORK}"
: >"${WORK}/secrets"
chmod 600 "${WORK}/secrets"

STARTED_AT=$(now)
HEADSCALE_REF="" OPERATOR_REF="" DERPER_REF="" DERPPROBE_REF="" TAILSCALE_IMAGE="" CURL_IMAGE=""
ASSERT="${WORK}/bin/assert"
CHECKDERPMAP="${WORK}/bin/checkderpmap"
CLUSTER_CREATED=false

# --- freshness keys (adopted contract evidenceInvalidation) ------------------
freshness() {
	local contract="${REPO}/.kbd-orchestrator/phases/multi-tenant-control-plane/adopted-contract.json"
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
	save_log controlplane-system deployment/controlplane-operator operator.log
	save_log controlplane-derp deployment/derper derper.log
	save_log tenant-alpha deployment/headscale headscale-alpha.log
	save_log tenant-bravo deployment/headscale headscale-bravo.log
	local p
	for p in alpha-c1 alpha-c2 bravo-c1 bravo-c2; do save_log e2e-clients "pod/${p}" "${p}.log"; done
	k get pods -A -o json 2>/dev/null |
		jq '[.items[] | .metadata.namespace as $ns | .status.containerStatuses[]? | {namespace: $ns, image, imageID}] | unique_by(.image)' \
			>"${RUN_DIR}/images-running.json" 2>/dev/null || true
	k get tenants -o json 2>/dev/null | jq '[.items[] | {name: .metadata.name, status: .status}]' >"${RUN_DIR}/tenants-final.json" 2>/dev/null || true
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
	for s in SC-1 SC-2 SC-3 SC-4 SC-5 SC-6 SC-7 SC-8 SC-9 SC-10 SC-11; do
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
}

write_readme() {
	cat >"${RUN_DIR}/README.md" <<EOF
# e2e run ${RUN_ID}

Tenant-isolation acceptance run (OpenSpec change
\`tenant-isolation-acceptance\`, tasks 6.1/6.2), produced by
\`controlplane/hack/e2e/run.sh\`.

- Overall verdict: **${OVERALL}**${OVERALL_REASON:+ (${OVERALL_REASON})}
- Started ${STARTED_AT}, finished $(now); cluster \`${CLUSTER}\`; keep=${KEEP}
- \`e2e.json\` is the evidence record: freshness keys, tool and component
  versions, image digests, bring-up steps, the spike verdict, SC-1..SC-11
  (oracle, negative control, verdict, every command with argv, exit code
  and redacted stdout/stderr excerpts) and the cleanup result.

This folder is written once and never overwritten. The file
\`$(basename "${EVIDENCE}")\` in the parent directory is a copy of this run's
\`e2e.json\`, refreshed by every run as a pointer to the latest one; earlier
runs stay in their own dated folders.

Contents: \`scenarios/\` (per-scenario records), \`commands.jsonl\`,
\`steps.jsonl\`, \`logs/\` (redacted pod logs), \`spike-ts2021/\` (task 4.1
spike evidence), \`overlay/\` (the generated digest-pinning overlay and the
CoreDNS entries), \`dev-ca.crt\` (public CA certificate only), node-key
lists and status snapshots used by SC-4, node lists used by SC-9.

No credential is stored: API keys, pre-auth keys and database passwords
were held in memory or in a private temp directory, passed to pods on
stdin or through Secrets, and every recorded byte went through redaction.
EOF
}

finish() {
	local rc=$?
	trap - EXIT INT TERM
	SECTION=finalize
	if [[ ${CLUSTER_CREATED} == true ]]; then collect_cluster_facts; fi
	cleanup_cluster
	rm -rf "${E2E_DIR}/.work/${RUN_ID}"
	overall_verdict
	[[ -f ${WORK}/freshness.json ]] || freshness

	local scen="${WORK}/scenarios.jsonl" s
	: >"${scen}"
	for s in SC-1 SC-2 SC-3 SC-4 SC-5 SC-6 SC-7 SC-8 SC-9 SC-10 SC-11; do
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
		--slurpfile running <(cat "${RUN_DIR}/images-running.json" 2>/dev/null || echo 'null') \
		--arg tailscale "${TAILSCALE_IMAGE}" --arg curl "${CURL_IMAGE}" \
		--arg certManager "${CERT_MANAGER_VERSION}" --arg envoyGateway "${ENVOY_GATEWAY_VERSION}" \
		--slurpfile steps <(jq -s . "${RUN_DIR}/steps.jsonl") \
		--arg bringup "${BRINGUP_VERDICT}" --arg bringupReason "${BRINGUP_REASON}" \
		--arg spike "${SPIKE_VERDICT}" \
		--slurpfile scenarios <(jq -s . "${scen}") \
		--argjson cleanup "${CLEANUP_JSON}" \
		--arg overall "${OVERALL}" --arg reason "${OVERALL_REASON}" --argjson exitBeforeFinalize "${rc}" \
		'{
		  schemaVersion: 1,
		  kind: "mtcp.e2e-evidence",
		  change: "tenant-isolation-acceptance",
		  runId: $runId, startedAt: $started, finishedAt: $finished,
		  statusVocabulary: ["PASS", "FAIL", "BLOCKED", "NOT_EXERCISED"],
		  invocation: {argv: $argv, cluster: $cluster, evidence: $evidence, keep: $keep},
		  freshnessKeys: ($fresh[0] + {
		    images: {built: $built[0], tailscaleClient: $tailscale, curl: $curl, k3sNode: $k3s, running: $running[0]},
		    versions: {certManager: $certManager, envoyGateway: $envoyGateway, kubernetes: $kver[0], helmReleases: $helm[0],
		               k3d: ([$tools[0][] | select(.tool == "k3d") | .version][0] // null)}
		  }),
		  tools: $tools[0],
		  harnessOverrides: [
		    "operator started with --zap-log-level=debug (generated overlay) so /verify decisions are logged per node key (SC-7)",
		    "images pinned by k3d registry digest through a generated overlay; committed overlays unchanged"
		  ],
		  bringup: {verdict: $bringup, reason: $bringupReason, steps: $steps[0]},
		  spikeTs2021: {verdict: $spike, evidence: "spike-ts2021/"},
		  scenarios: $scenarios[0],
		  cleanup: $cleanup,
		  overall: {verdict: $overall, reason: $reason, exitStatusBeforeFinalize: $exitBeforeFinalize}
		}' >"${RUN_DIR}/e2e.json.tmp"

	# Last line of defence: the evidence must not contain a registered secret.
	redact <"${RUN_DIR}/e2e.json.tmp" >"${RUN_DIR}/e2e.json"
	rm -f "${RUN_DIR}/e2e.json.tmp"
	write_readme
	cp "${RUN_DIR}/e2e.json" "${EVIDENCE}"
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
run_scenario SC-7 "Shared derper relays only verified nodes" sc7
run_scenario SC-8 "Concurrent creates get disjoint prefixes" sc8
run_scenario SC-9 "State survives restart" sc9
run_scenario SC-10 "Per-tenant metrics" sc10
run_scenario SC-11 "Tenant credential confinement" sc11
exit 0
