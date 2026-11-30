#!/usr/bin/env bash
# Constraint controlplane-isolated-from-core: from the headscale core module
# the control plane may import only github.com/juanfont/headscale/gen/client/v1.
# Checks the full dependency closure, including test imports, not just
# direct import lines. Run from controlplane/.
set -euo pipefail

core='github.com/juanfont/headscale/'
self='github.com/juanfont/headscale/controlplane'
allowed='github.com/juanfont/headscale/gen/client/v1'

bad=$(go list -deps -test -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./... |
	sed 's/ \[.*\]$//' |
	grep "^${core}" |
	grep -v "^${self}" |
	grep -vx "${allowed}" |
	sort -u || true)

if [[ -n "${bad}" ]]; then
	echo "forbidden imports from the headscale core module:" >&2
	echo "${bad}" >&2
	exit 1
fi

echo "import guard: ok"
