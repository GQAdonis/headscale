#!/usr/bin/env bash
# Copies the shared files in agent-skills/lib into each skill that uses them,
# and the plugin commands into agent-skills/opencode/commands.
#
# A skill must be usable on its own (agentskills.io), so each one carries its
# own copy of the scripts it calls. lib/ is the only place to edit them.
#
#   hack/sync.sh           write the copies
#   hack/sync.sh --check   exit 1 if any copy is missing or differs
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
check=0
[[ ${1:-} == --check ]] && check=1
status=0

# skill directory (relative to agent-skills/) : files from lib/ it needs
admin=headscale-admin/skills
tenancy=headscale-tenancy/skills
api_cli="hs-api hs-cli"
plan=(
	"${admin}/headscale-connect:${api_cli}"
	"${admin}/headscale-users:${api_cli}"
	"${admin}/headscale-nodes:${api_cli}"
	"${admin}/headscale-keys:${api_cli}"
	"${admin}/headscale-policy:${api_cli}"
	"${admin}/headscale-routes:${api_cli}"
	"${admin}/headscale-server:hs-api"
	"${admin}/headscale-tailscale-api:hs-api"
	"${tenancy}/tenant-create:tenant"
	"${tenancy}/tenant-lifecycle:tenant"
	"${tenancy}/tenant-access:${api_cli}"
	"${tenancy}/tenancy-troubleshoot:tenant"
)

# copy SRC DST MODE
copy() {
	local src=$1 dst=$2 mode=$3
	if [[ ${check} -eq 1 ]]; then
		if ! cmp -s "${src}" "${dst}"; then
			echo "out of sync: ${dst#"${root}"/} (run agent-skills/hack/sync.sh)" >&2
			status=1
		fi
		return
	fi
	mkdir -p "$(dirname "${dst}")"
	cp "${src}" "${dst}"
	chmod "${mode}" "${dst}"
}

for entry in "${plan[@]}"; do
	skill=${entry%%:*}
	for script in ${entry#*:}; do
		copy "${root}/lib/${script}" "${root}/${skill}/scripts/${script}" 755
	done
done

# Version notes go to every skill of the administration plugin.
for dir in "${root}/${admin}"/*/; do
	copy "${root}/lib/versions.md" "${dir}references/versions.md" 644
done

# OpenCode has no plugin format for commands; it reads plain files. Its
# frontmatter does not know argument-hint, so that line is dropped.
for src in "${root}"/headscale-admin/commands/*.md "${root}"/headscale-tenancy/commands/*.md; do
	dst="${root}/opencode/commands/$(basename "${src}")"
	tmp=$(mktemp)
	grep -v '^argument-hint:' "${src}" >"${tmp}"
	copy "${tmp}" "${dst}" 644
	rm -f "${tmp}"
done

exit "${status}"
