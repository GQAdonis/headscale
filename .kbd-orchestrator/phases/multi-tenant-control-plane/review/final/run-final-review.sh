#!/usr/bin/env bash
# Final cumulative cross-model diff review, sliced by area (branch diff main...HEAD).
set -u
cd /Volumes/T7/Projects/references/headscale
D=.kbd-orchestrator/phases/multi-tenant-control-plane/review/final
export PATH=$(echo "$PATH" | tr ':' '\n' | grep -v 'modern-python' | paste -sd: -)
set -a; . ~/.prometheus/kbd/secrets.env; set +a
export KBD_PRODUCER_MODEL=claude-opus-5-5 CLAUDE_PLUGIN_ROOT=/Users/gqadonis/.prometheus/plugins/prometheus-skill-pack/generations/8f1d6344a1b9586458b06105c4b38ab95a7000d5ceb7e2bf9cdd13efa89d2196
export PROMETHEUS_KBD_JUDGE_MODEL=k3.1-pro-highspeed PROMETHEUS_KBD_JUDGE_PROVIDER_ID=moonshot PROMETHEUS_KBD_JUDGE_PROVIDER_CONNECTION_ID=kimi-coding-plan PROMETHEUS_KBD_JUDGE_MODEL_ID=k3.1-pro-highspeed ADV_JUDGE_RETRIES=1 PROMETHEUS_ADV_NO_PROMPT=1
S=~/.claude/skills/adversarial-review/scripts
X=(':(exclude)**/*_test.go' ':(exclude)**/zz_generated*' ':(exclude)**/testdata/**' ':(exclude)**/go.sum' ':(exclude)deploy/base/crd/**')
C=controlplane/internal/controller
CTRL=$(cd $C && ls *.go | grep -v _test.go)
CA=$(for f in $CTRL; do echo $f; done | awk 'NR%2==1{print "'$C'/"$0}')
CB=$(for f in $CTRL; do echo $f; done | awk 'NR%2==0{print "'$C'/"$0}')
declare -a NAMES=(controller-a controller-b verify pgprovision api-exec workload-config deploy-base deploy-components)
declare -a PATHS=("$CA" "$CB" "controlplane/internal/verify" "controlplane/internal/pgprovision" "controlplane/internal/headscaleapi controlplane/internal/podexec controlplane/internal/naming controlplane/api" "controlplane/internal/workload controlplane/internal/hsconfig controlplane/internal/ipam controlplane/cmd controlplane/go.mod controlplane/Makefile" "deploy/base deploy/overlays" "deploy/components")
declare -a SPECS=("tenant-model tenant-instance tenant-database tenant-routing" "tenant-model tenant-instance tenant-database tenant-routing" "shared-derp" "tenant-database" "tenant-instance tenant-model" "tenant-instance tenant-model shared-derp" "tenant-model tenant-routing shared-derp tenant-database" "tenant-routing shared-derp")
for i in "${!NAMES[@]}"; do
  n=${NAMES[$i]}; out=$D/$n; mkdir -p $out
  git diff main...HEAD -- ${PATHS[$i]} "${X[@]}" > $out/diff.patch
  : > $out/acceptance.md
  for s in ${SPECS[$i]}; do cat openspec/changes/*/specs/$s/spec.md >> $out/acceptance.md; done
  printf '\n\n# Security remediation specs (operator-approved fix list B1,H1-H3,M1-M7,N1,N4,N7; H2 without deny cache; derper accept flags removed because the pinned derper log.Fatal-s when they trip)\n' >> $out/acceptance.md
  sed -n '/^## (c) Remediation specs/,/^## (d)/p' .agent-team/findings/security/review-6.4.md >> $out/acceptance.md
  jq --arg t "final-$n" --rawfile diff $out/diff.patch --rawfile ac $out/acceptance.md \
     '.target=$t | .diff=$diff | .acceptance_criteria=$ac | .producer_model="claude-opus-5-5"' $D/template.json > $out/packet.json
  echo "[$n] diff=$(wc -c < $out/diff.patch) bytes" 
  bash $S/dispatch-judge.sh --mode diff --packet $out/packet.json --out $out/findings.json > $out/dispatch.log 2>&1; rc=$?
  if [ $rc -eq 0 ]; then
    bash $S/check-findings-sycophancy.sh --findings $out/findings.json --counter-key final-$n > $out/syco.log 2>&1
    echo "[$n] rc=0 verdict=$(jq -r .verdict $out/findings.json) $(jq -r '[.findings[].severity]|group_by(.)|map("\(.[0])=\(length)")|join(",")' $out/findings.json) syco=$(tail -1 $out/syco.log)"
  else echo "[$n] dispatch rc=$rc $(tail -2 $out/dispatch.log | tr '\n' ' ')"; fi
done
echo "FINAL-REVIEW-DONE"
