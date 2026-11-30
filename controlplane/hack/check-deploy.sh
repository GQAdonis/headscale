#!/usr/bin/env bash
# Constraints deploy-renders and no-credentials-in-deploy:
#  1. every Kustomize entry point under deploy/ (base and overlays/*) builds;
#  2. no rendered Secret carries data or stringData;
#  3. the operator ClusterRole has no wildcards and pods/exec grants only create;
#  4. overlays/dev renders the Postgres StatefulSet (spec tenant-database,
#     "Dev overlay renders without credentials") and the shared Gateway with
#     the dev CA ClusterIssuer (spec tenant-routing, "Dev TLS");
#  5. overlays/prod-gateway renders an ACME DNS-01 ClusterIssuer and no
#     Secret (spec tenant-routing, "Template renders without credentials");
#  6. routing policy (check_rendered.py): no reserved hostname, upgrade
#     types present, no requestBuffer, ALPN http/1.1 only;
#  7. overlays/dev renders the operator's controlplane-verify Service and
#     the shared derper (spec shared-derp) failing closed
#     (check_rendered.py) behind its own LoadBalancer;
#  8. security review 6.4 (check_rendered.py): the operator ClusterRole has
#     no namespaced writes (B1); admission policies are not namespaced; the
#     operator namespace has default-deny plus egress allow-lists and an
#     immutable generated ConfigMap (M7); two replicas with a PDB (H2);
#     base renders the three admission policies it owns.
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

	case "$(basename "${d}")" in
	base)
		for want in 'name: tenant-namespace-identity' 'name: controlplane-operator-rolebinding-scope' \
			'name: tenant-service-type' 'name: controlplane-tenant-workload'; do
			if ! grep -qF -- "${want}" <<<"${rendered}"; then
				echo "${d}: expected ${want}" >&2
				exit 1
			fi
		done
		;;
	dev)
		for kind in StatefulSet Gateway BackendTrafficPolicy ClientTrafficPolicy ClusterIssuer Certificate; do
			if ! grep -q "^kind: ${kind}\$" <<<"${rendered}"; then
				echo "${d}: expected kind ${kind}" >&2
				exit 1
			fi
		done
		if ! grep -q '^  ca:$' <<<"${rendered}"; then
			echo "${d}: expected the dev CA ClusterIssuer" >&2
			exit 1
		fi
		for want in '-verify-client-url=http://controlplane-verify.controlplane-system.svc:8081/verify' \
			'-verify-client-url-fail-open=false' '  type: LoadBalancer' '  name: derper-egress-verify' '  name: controlplane-verify'; do
			if ! grep -qF -- "${want}" <<<"${rendered}"; then
				echo "${d}: expected the shared derper (${want})" >&2
				exit 1
			fi
		done
		;;
	ssr)
		# The ssr cluster's Gateway, its class and its certificates belong
		# to other releases; this overlay must never render one, nor a Secret.
		for kind in Gateway GatewayClass EnvoyProxy Certificate ClusterIssuer Secret; do
			if grep -q "^kind: ${kind}\$" <<<"${rendered}"; then
				echo "${d}: must not render kind ${kind}" >&2
				exit 1
			fi
		done
		if [[ $(grep -c 'sectionName: https-headscale' <<<"${rendered}") -ne 2 ]]; then
			echo "${d}: both traffic policies must target listener https-headscale only" >&2
			exit 1
		fi
		;;
	prod-gateway)
		if ! grep -q 'dns01:' <<<"${rendered}"; then
			echo "${d}: expected a DNS-01 ClusterIssuer" >&2
			exit 1
		fi
		if grep -q '^kind: Secret$' <<<"${rendered}"; then
			echo "${d}: must render no Secret" >&2
			exit 1
		fi
		;;
	esac
done
