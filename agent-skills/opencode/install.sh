#!/usr/bin/env bash
# Installs the headscale skills and commands for OpenCode, which has no plugin
# format for them and reads plain directories instead.
#
#   install.sh                 into ~/.config/opencode (all projects)
#   install.sh --project DIR   into DIR/.opencode (one project)
#   install.sh --link ...      symlink instead of copy, to follow a checkout
#
# Existing skills or commands with the same names are replaced; nothing else
# in the target is touched. Run it again to update.
set -euo pipefail

here=$(cd "$(dirname "$0")/.." && pwd)
target="${XDG_CONFIG_HOME:-${HOME}/.config}/opencode"
link=0

while [[ $# -gt 0 ]]; do
	case "$1" in
	--project)
		target="${2:?--project needs a directory}/.opencode"
		shift 2
		;;
	--link) link=1; shift ;;
	-h | --help) sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
	*) echo "install.sh: unknown option $1" >&2; exit 2 ;;
	esac
done

place() {
	local src=$1 dst=$2
	rm -rf "${dst}"
	if [[ ${link} -eq 1 ]]; then
		ln -s "${src}" "${dst}"
	else
		cp -R "${src}" "${dst}"
	fi
}

mkdir -p "${target}/skills" "${target}/commands"

count=0
for skill in "${here}"/headscale-admin/skills/*/ "${here}"/headscale-tenancy/skills/*/; do
	skill=${skill%/}
	place "${skill}" "${target}/skills/$(basename "${skill}")"
	count=$((count + 1))
done

for command in "${here}"/opencode/commands/*.md; do
	place "${command}" "${target}/commands/$(basename "${command}")"
done

echo "installed ${count} skills and the headscale commands into ${target}"
echo "to add the MCP server, merge opencode.example.json into your opencode.json"
