#!/usr/bin/env bash
# Constraints deploy-renders and no-credentials-in-deploy:
#  1. every Kustomize entry point under deploy/ (base and overlays/*) builds;
#  2. no rendered Secret carries data or stringData;
#  3. the operator ClusterRole has no wildcards and pods/exec grants only create.
# Requires kustomize and python3 (with PyYAML) on PATH.
set -euo pipefail

deploy_dir=${1:-../deploy}
here=$(cd "$(dirname "$0")" && pwd)

entries=("${deploy_dir}/base")
for d in "${deploy_dir}"/overlays/*/; do
	[[ -f "${d}kustomization.yaml" ]] && entries+=("${d%/}")
done

for d in "${entries[@]}"; do
	echo "kustomize build ${d}"
	kustomize build "${d}" | python3 "${here}/check_rendered.py" "${d}"
done
