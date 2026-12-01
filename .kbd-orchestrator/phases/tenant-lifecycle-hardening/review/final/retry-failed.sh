#!/usr/bin/env bash
# Final cumulative cross-model diff review for tenant-lifecycle-hardening.
# Diff base 7f83cd05 (phase start) .. HEAD, sliced into packets of <= ~35 KB of
# diff each, plus two D-06 slices (previous-phase cmd and workload/hsconfig,
# main...HEAD) re-reviewed cross-model. Judge: Kimi k3.1-pro-highspeed; a
# failed dispatch is retried once with MiniMax-M3.
set -u
cd /Volumes/T7/Projects/references/headscale
D=.kbd-orchestrator/phases/tenant-lifecycle-hardening/review/final
SP=/private/tmp/claude-501/-Volumes-T7-Projects-references-headscale/eb271aea-07f4-41c5-8fb1-08766dfe7135/scratchpad
export PATH="$SP/pybin:$(echo "$PATH" | tr ':' '\n' | grep -v 'modern-python' | paste -sd: -)"
set -a; . ~/.prometheus/kbd/secrets.env; set +a
export KBD_PRODUCER_MODEL=claude-opus-5-5 CLAUDE_PLUGIN_ROOT=/Users/gqadonis/.prometheus/plugins/prometheus-skill-pack/generations/8f1d6344a1b9586458b06105c4b38ab95a7000d5ceb7e2bf9cdd13efa89d2196
export ADV_JUDGE_RETRIES=1 PROMETHEUS_ADV_NO_PROMPT=1
kimi() { export PROMETHEUS_KBD_JUDGE_MODEL=k3.1-pro-highspeed PROMETHEUS_KBD_JUDGE_PROVIDER_ID=moonshot PROMETHEUS_KBD_JUDGE_PROVIDER_CONNECTION_ID=kimi-coding-plan PROMETHEUS_KBD_JUDGE_MODEL_ID=k3.1-pro-highspeed; }
minimax() { export PROMETHEUS_KBD_JUDGE_MODEL=MiniMax-M3 PROMETHEUS_KBD_JUDGE_PROVIDER_ID=minimax PROMETHEUS_KBD_JUDGE_PROVIDER_CONNECTION_ID=minimax-direct PROMETHEUS_KBD_JUDGE_MODEL_ID=MiniMax-M3 PROMETHEUS_KBD_CRITIC_MODEL=k3.1-pro-highspeed PROMETHEUS_KBD_CRITIC_PROVIDER_ID=moonshot PROMETHEUS_KBD_CRITIC_PROVIDER_CONNECTION_ID=kimi-coding-plan PROMETHEUS_KBD_CRITIC_MODEL_ID=k3.1-pro-highspeed; }
S=$CLAUDE_PLUGIN_ROOT/skills/adversarial-review/scripts
BASE=7f83cd05
MAX=45000
X=(':(exclude)**/*_test.go' ':(exclude)**/zz_generated*' ':(exclude)**/testdata/**' ':(exclude)**/go.sum' ':(exclude)deploy/base/crd/**')
# area|spec capabilities|base|paths
AREAS=(
"controller-delete|tenant-model tenant-database tenant-routing shared-derp|$BASE|controlplane/internal/controller/delete*.go"
"controller-rest|tenant-instance tenant-model tenant-routing|$BASE|controlplane/internal/controller/suspend*.go controlplane/internal/controller/image*.go controlplane/internal/controller/instance*.go controlplane/internal/controller/adminkey*.go controlplane/internal/controller/route*.go controlplane/internal/controller/tenant_controller*.go controlplane/internal/controller/stage*.go controlplane/internal/controller/database*.go controlplane/internal/controller/suite*.go controlplane/internal/controller/tenant_*_test.go"
"pgprovision|tenant-database|$BASE|controlplane/internal/pgprovision"
"ipam|tenant-model|$BASE|controlplane/internal/ipam"
"verify|shared-derp|$BASE|controlplane/internal/verify"
"workload-hsconfig-podexec|tenant-instance shared-derp|$BASE|controlplane/internal/workload controlplane/internal/hsconfig controlplane/internal/podexec controlplane/internal/tenantrbac"
"cmd-api|tenant-model tenant-instance|$BASE|controlplane/cmd controlplane/api controlplane/Makefile controlplane/go.mod controlplane/README.md"
"deploy-ci|tenant-model tenant-routing shared-derp|$BASE|deploy .github/workflows/controlplane.yml controlplane/hack/check_monitoring_render.sh controlplane/hack/check_rendered.py controlplane/hack/fixtures"
"e2e-harness|tenant-isolation-acceptance|$BASE|controlplane/hack/e2e"
"d06-cmd|tenant-model tenant-instance|main|controlplane/cmd"
"d06-workload-hsconfig|tenant-instance shared-derp|main|controlplane/internal/workload controlplane/internal/hsconfig"
)
review_slice() { # name specs patchfile
  local n=$1 specs=$2 patch=$3 out=$D/$1 rc
  mkdir -p $out; cp $patch $out/diff.patch
  { echo "# Acceptance criteria for slice $n (phase tenant-lifecycle-hardening)"; echo; echo "Scope: diff $(head -1 $out/diff.patch | cut -c1-80)...; tests are included."; for s in $specs; do cat openspec/changes/*/specs/$s/spec.md 2>/dev/null; done
    echo; echo "# Security findings this code must close (threat model section 8, review-lifecycle, rereview-lifecycle)"; sed -n '/^## 8. Lifecycle/,$p' .agent-team/findings/security/threat-model.md | head -150; cat .agent-team/findings/security/review-lifecycle.md .agent-team/findings/security/rereview-lifecycle.md; } > $out/acceptance.md
  jq --arg t "final-$n" --rawfile diff $out/diff.patch --rawfile ac $out/acceptance.md '.target=$t | .diff=$diff | .acceptance_criteria=$ac | .producer_model="claude-opus-5-5"' $D/template.json > $out/packet.json
  kimi; bash $S/dispatch-judge.sh --mode diff --packet $out/packet.json --out $out/findings.json > $out/dispatch.log 2>&1; rc=$?
  if [ $rc -ne 0 ] || [ ! -s $out/findings.json ]; then minimax; bash $S/dispatch-judge.sh --mode diff --packet $out/packet.json --out $out/findings.json > $out/dispatch-minimax.log 2>&1; rc=$?; fi
  if [ $rc -eq 0 ] && [ -s $out/findings.json ]; then
    bash $S/check-findings-sycophancy.sh --findings $out/findings.json --counter-key final-tlh-$n > $out/syco.log 2>&1
    echo "[$n] judge=$(jq -r .judge_model $out/findings.json) verdict=$(jq -r .verdict $out/findings.json) $(jq -r '[.findings[].severity]|group_by(.)|map("\(.[0])=\(length)")|join(",")' $out/findings.json) syco=$(tail -1 $out/syco.log)"
  else echo "[$n] DISPATCH-FAILED rc=$rc $(tail -1 $out/dispatch.log) / $(tail -1 $out/dispatch-minimax.log 2>/dev/null)"; fi
}
# Retry only slices without findings.json, reusing their recorded diff and acceptance specs.
declare -A SPECS=([controller-rest]="tenant-instance tenant-model tenant-routing" [pgprovision]="tenant-database" [ipam]="tenant-model" [verify]="shared-derp" [workload-hsconfig-podexec]="tenant-instance shared-derp" [cmd-api]="tenant-model tenant-instance" [deploy-ci]="tenant-model tenant-routing shared-derp" [e2e-harness]="tenant-isolation-acceptance" [d06-cmd]="tenant-model tenant-instance" [d06-workload-hsconfig]="tenant-instance shared-derp")
for dir in $D/*/; do n=$(basename $dir); [ -s $dir/findings.json ] && continue; [ -f $dir/diff.patch ] || continue
  cp $dir/diff.patch $SP/rv-retry-$n.patch; review_slice "$n" "${SPECS[${n%-*}]}" $SP/rv-retry-$n.patch; done
echo "RETRY-DONE"
