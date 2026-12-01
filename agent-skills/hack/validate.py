#!/usr/bin/env python3
"""Validate agent-skills/: the Agent Skills specification, the plugin and
marketplace manifests, links, scripts and the absence of secrets.

Standard library only. Run from anywhere:

    agent-skills/hack/validate.py

Exit status 0 when everything passes, 1 otherwise.
"""

from __future__ import annotations

import json
import os
import re
import stat
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
REPO = ROOT.parent
PLUGINS = ("headscale-admin", "headscale-tenancy", "headscale-mcp")
SKILL_PLUGINS = ("headscale-admin", "headscale-tenancy")
EXPECTED_SKILLS = 17

NAME_RE = re.compile(r"^[a-z0-9]+(-[a-z0-9]+)*$")
ALLOWED_KEYS = {"name", "description", "license", "compatibility", "metadata", "allowed-tools"}
MAX_NAME = 64
MAX_DESCRIPTION = 1024
MAX_COMPATIBILITY = 500
MAX_SKILL_LINES = 500
LINK_RE = re.compile(r"\[[^\]]*\]\(([^)#\s]+)(?:#[^)]*)?\)")
SCRIPT_RE = re.compile(r"\bscripts/([a-z][a-z0-9-]*)")

# Shapes of real credentials. Placeholders in the docs do not match these.
SECRET_PATTERNS = (
    re.compile(r"-----BEGIN [A-Z ]*PRIVATE KEY-----"),
    re.compile(r"\bhskey-[a-z]+-[A-Za-z0-9_-]{20,}"),
    re.compile(r"\btskey-[a-z]+-[A-Za-z0-9_-]{20,}"),
    re.compile(r"\bgh[pousr]_[A-Za-z0-9]{30,}"),
    re.compile(r"\bAKIA[0-9A-Z]{16}\b"),
    re.compile(r"\beyJhbGciOi[A-Za-z0-9_-]{20,}"),
)

errors: list[str] = []


def fail(path: Path, message: str) -> None:
    errors.append(f"{path.relative_to(REPO)}: {message}")


def parse_frontmatter(path: Path) -> dict[str, object] | None:
    """Parse the small YAML subset the skills use: top-level scalars and one
    nested map of scalars."""
    lines = path.read_text(encoding="utf-8").splitlines()
    if not lines or lines[0] != "---":
        fail(path, "must start with a --- frontmatter line")
        return None
    try:
        end = lines.index("---", 1)
    except ValueError:
        fail(path, "frontmatter is not closed with ---")
        return None

    data: dict[str, object] = {}
    parent: str | None = None
    for raw in lines[1:end]:
        if not raw.strip():
            continue
        nested = raw.startswith("  ")
        key, sep, value = raw.strip().partition(":")
        if not sep:
            fail(path, f"cannot parse frontmatter line: {raw!r}")
            return None
        value = value.strip().strip('"')
        if nested:
            if parent is None or not isinstance(data.get(parent), dict):
                fail(path, f"unexpected indented frontmatter line: {raw!r}")
                return None
            data[parent][key] = value  # type: ignore[index]
        elif value == "":
            data[key] = {}
            parent = key
        else:
            data[key] = value
            parent = None
    return data


def check_skill(skill_dir: Path) -> None:
    skill_md = skill_dir / "SKILL.md"
    if not skill_md.is_file():
        fail(skill_dir, "has no SKILL.md")
        return
    front = parse_frontmatter(skill_md)
    if front is None:
        return

    for key in front:
        if key not in ALLOWED_KEYS:
            fail(skill_md, f"frontmatter key {key!r} is not in the Agent Skills specification")

    name = front.get("name")
    if not isinstance(name, str) or not name:
        fail(skill_md, "frontmatter needs a name")
    else:
        if len(name) > MAX_NAME or not NAME_RE.match(name):
            fail(skill_md, f"name {name!r} must be 1-64 lowercase letters, digits and single hyphens")
        if name != skill_dir.name:
            fail(skill_md, f"name {name!r} must equal the directory name {skill_dir.name!r}")
        if "claude" in name or "anthropic" in name:
            fail(skill_md, "name must not contain a reserved word")

    description = front.get("description")
    if not isinstance(description, str) or not description:
        fail(skill_md, "frontmatter needs a description")
    else:
        if len(description) > MAX_DESCRIPTION:
            fail(skill_md, f"description is {len(description)} characters; the limit is {MAX_DESCRIPTION}")
        if "<" in description or ">" in description:
            fail(skill_md, "description must not contain < or >")
        if "Use when" not in description:
            fail(skill_md, "description should say when to use the skill (\"Use when ...\")")

    compatibility = front.get("compatibility")
    if isinstance(compatibility, str) and len(compatibility) > MAX_COMPATIBILITY:
        fail(skill_md, f"compatibility is longer than {MAX_COMPATIBILITY} characters")

    metadata = front.get("metadata", {})
    if not isinstance(metadata, dict) or any(not isinstance(v, str) for v in metadata.values()):
        fail(skill_md, "metadata must be a map of strings")

    text = skill_md.read_text(encoding="utf-8")
    if len(text.splitlines()) > MAX_SKILL_LINES:
        fail(skill_md, f"is longer than {MAX_SKILL_LINES} lines; move detail to references/")

    for target in LINK_RE.findall(text):
        if "://" in target or target.startswith("mailto:"):
            continue
        if not (skill_dir / target).exists():
            fail(skill_md, f"links to {target}, which does not exist")

    for script in sorted(set(SCRIPT_RE.findall(text))):
        check_script(skill_md, skill_dir / "scripts" / script)


def check_script(referrer: Path, script: Path) -> None:
    if not script.is_file():
        fail(referrer, f"refers to scripts/{script.name}, which does not exist")
        return
    if not script.stat().st_mode & stat.S_IXUSR:
        fail(script, "is not executable")
    with script.open("rb") as handle:
        if handle.read(2) != b"#!":
            fail(script, "has no shebang line")


def load_json(path: Path) -> dict | None:
    try:
        loaded = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        fail(path, f"is not valid JSON: {exc}")
        return None
    if not isinstance(loaded, dict):
        fail(path, "must be a JSON object")
        return None
    return loaded


def check_plugin(plugin: str) -> None:
    base = ROOT / plugin
    claude = load_json(base / ".claude-plugin" / "plugin.json")
    codex = load_json(base / "plugin.json")
    for manifest, path in ((claude, base / ".claude-plugin" / "plugin.json"), (codex, base / "plugin.json")):
        if manifest is None:
            continue
        if manifest.get("name") != plugin:
            fail(path, f"name must be {plugin!r}")
        for field in ("version", "description", "license"):
            if not manifest.get(field):
                fail(path, f"needs a {field}")
    if claude and codex and claude.get("version") != codex.get("version"):
        fail(base / "plugin.json", "version differs from .claude-plugin/plugin.json")

    stray = [p.name for p in (base / ".claude-plugin").iterdir() if p.name != "plugin.json"]
    if stray:
        fail(base / ".claude-plugin", f"may contain only plugin.json, found {stray}")

    commands = base / "commands"
    if commands.is_dir():
        skills = {p.name for p in (base / "skills").iterdir()} if (base / "skills").is_dir() else set()
        for command in sorted(commands.glob("*.md")):
            if command.stem in skills:
                fail(command, "has the same name as a skill in this plugin")
            front = parse_frontmatter(command)
            if front is not None and not front.get("description"):
                fail(command, "needs a description")


def check_marketplaces() -> None:
    claude_path = REPO / ".claude-plugin" / "marketplace.json"
    codex_path = REPO / ".agents" / "plugins" / "marketplace.json"
    claude = load_json(claude_path)
    codex = load_json(codex_path)

    if claude is not None:
        if not claude.get("name") or not isinstance(claude.get("owner"), dict):
            fail(claude_path, "needs a name and an owner object")
        listed = []
        for entry in claude.get("plugins", []):
            listed.append(entry.get("name"))
            source = entry.get("source")
            if not isinstance(source, str) or not (REPO / source / ".claude-plugin" / "plugin.json").is_file():
                fail(claude_path, f"plugin {entry.get('name')!r}: source {source!r} is not a plugin directory")
        if sorted(listed) != sorted(PLUGINS):
            fail(claude_path, f"must list exactly {sorted(PLUGINS)}")

    if codex is not None:
        listed = []
        for entry in codex.get("plugins", []):
            listed.append(entry.get("name"))
            source = entry.get("source", {})
            path = source.get("path") if isinstance(source, dict) else source
            if not isinstance(path, str) or not (REPO / path / "plugin.json").is_file():
                fail(codex_path, f"plugin {entry.get('name')!r}: source {path!r} has no plugin.json")
        if sorted(listed) != sorted(PLUGINS):
            fail(codex_path, f"must list exactly {sorted(PLUGINS)}")


def check_secrets() -> None:
    for path in sorted(ROOT.rglob("*")):
        if not path.is_file() or path.suffix in {".png", ".jpg", ".gif"}:
            continue
        try:
            text = path.read_text(encoding="utf-8")
        except UnicodeDecodeError:
            fail(path, "is not UTF-8 text")
            continue
        for pattern in SECRET_PATTERNS:
            if pattern.search(text):
                fail(path, f"contains something shaped like a credential ({pattern.pattern[:24]}...)")


def check_sync() -> None:
    result = subprocess.run(
        [str(ROOT / "hack" / "sync.sh"), "--check"],
        capture_output=True,
        text=True,
        check=False,
    )
    if result.returncode != 0:
        for line in result.stderr.strip().splitlines():
            errors.append(line)


def main() -> int:
    skills: list[Path] = []
    for plugin in SKILL_PLUGINS:
        skills.extend(sorted(p for p in (ROOT / plugin / "skills").iterdir() if p.is_dir()))
    names = [p.name for p in skills]
    for duplicate in sorted({n for n in names if names.count(n) > 1}):
        errors.append(f"skill name {duplicate!r} is used in more than one plugin")
    if len(skills) != EXPECTED_SKILLS:
        errors.append(f"expected {EXPECTED_SKILLS} skills, found {len(skills)}")

    for skill in skills:
        check_skill(skill)
    for plugin in PLUGINS:
        check_plugin(plugin)
    check_marketplaces()
    check_secrets()
    check_sync()

    if errors:
        for error in errors:
            print(f"FAIL {error}", file=sys.stderr)
        print(f"{len(errors)} problem(s)", file=sys.stderr)
        return 1
    print(f"ok: {len(skills)} skills, {len(PLUGINS)} plugins, 2 marketplaces")
    return 0


if __name__ == "__main__":
    os.chdir(REPO)
    sys.exit(main())
