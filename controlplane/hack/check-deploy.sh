#!/usr/bin/env bash
# Constraints deploy-renders and no-credentials-in-deploy:
#  1. every Kustomize entry point under deploy/ (base and overlays/*) builds;
#  2. no rendered Secret carries data or stringData;
#  3. the operator ClusterRole has no wildcards and pods/exec grants only create;
#  4. overlays/dev renders the Postgres StatefulSet (spec tenant-database,
#     "Dev overlay renders without credentials").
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
	rendered=$(kustomize build "${d}")
	python3 "${here}/check_rendered.py" "${d}" <<<"${rendered}"

	if [[ "$(basename "${d}")" == "dev" ]] && ! grep -q '^kind: StatefulSet$' <<<"${rendered}"; then
		echo "${d}: expected the dev Postgres StatefulSet" >&2
		exit 1
	fi
done
