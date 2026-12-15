#!/usr/bin/env python3
"""Bump the project SemVer version, update CHANGELOG.md and openapi.json, then commit and tag.

The version source of truth is the VERSION file, cross-checked against existing
stable vMAJOR.MINOR.PATCH git tags. The release commit is created as
"chore(release): v{version}" and tagged with an annotated "v{version}" tag.
Pushing is left to the caller so CI can push the branch and tag atomically.
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
import re
import subprocess
import sys
from pathlib import Path

SEMVER_RE = re.compile(r"^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$")
TAG_RE = re.compile(r"^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$")
OPENAPI_PATH = Path("internal/api/openapi.json")


def git(root: Path, *args: str, check: bool = True) -> str:
    result = subprocess.run(
        ["git", *args],
        cwd=root,
        check=False,
        capture_output=True,
        text=True,
    )
    if check and result.returncode != 0:
        raise SystemExit(f"git {' '.join(args)} failed: {result.stderr.strip()}")
    return result.stdout.strip()


def parse_version(raw: str) -> tuple[int, int, int]:
    match = SEMVER_RE.fullmatch(raw.strip())
    if not match:
        raise SystemExit(f"invalid SemVer version: {raw!r}")
    major, minor, patch = (int(part) for part in match.groups())
    return major, minor, patch


def base_version(root: Path) -> tuple[tuple[int, int, int], str]:
    version_file = root / "VERSION"
    if not version_file.is_file():
        raise SystemExit("VERSION file not found")
    from_file = parse_version(version_file.read_text(encoding="utf-8"))

    candidates: list[tuple[tuple[int, int, int], str]] = [(from_file, f"v{'.'.join(map(str, from_file))}")]
    for tag in git(root, "tag", "--list").splitlines():
        match = TAG_RE.fullmatch(tag)
        if match:
            major, minor, patch = (int(part) for part in match.groups())
            candidates.append(((major, minor, patch), tag))

    return max(candidates, key=lambda item: item[0])


def bump_version(base: tuple[int, int, int], bump: str) -> tuple[int, int, int]:
    major, minor, patch = base
    if bump == "major":
        return major + 1, 0, 0
    if bump == "minor":
        return major, minor + 1, 0
    return major, minor, patch + 1


def commit_subjects(root: Path, previous_tag: str) -> list[str]:
    revision = f"{previous_tag}..HEAD" if previous_tag else "HEAD"
    output = git(root, "log", "--format=%s", revision, check=False)
    return [line for line in output.splitlines() if line.strip()]


def build_changelog_entry(version: str, bump: str, subjects: list[str], date: str) -> str:
    lines = [f"## [{version}] - {date}", "", f"### {bump.capitalize()}", ""]
    if subjects:
        lines.extend(f"- {subject}" for subject in subjects)
    else:
        lines.append("- No commits since the previous release.")
    return "\n".join(lines) + "\n\n"


def update_changelog(root: Path, entry: str) -> None:
    path = root / "CHANGELOG.md"
    if path.exists():
        content = path.read_text(encoding="utf-8")
        if not content.startswith("# Changelog\n"):
            raise SystemExit("CHANGELOG.md must start with '# Changelog'")
        body = content[len("# Changelog\n") :].lstrip("\n")
    else:
        body = ""
    path.write_text("# Changelog\n\n" + entry + body, encoding="utf-8")


def update_openapi_version(root: Path, version: str) -> bool:
    path = root / OPENAPI_PATH
    if not path.is_file():
        return False
    document = json.loads(path.read_text(encoding="utf-8"))
    document.setdefault("info", {})["version"] = version
    path.write_text(json.dumps(document, indent=2) + "\n", encoding="utf-8")
    return True


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bump", choices=("patch", "minor", "major"), default="patch")
    parser.add_argument("--root", default=".", help="path to the git repository (default: current directory)")
    parser.add_argument("--dry-run", action="store_true", help="print the planned version without changing anything")
    args = parser.parse_args()

    root = Path(args.root).resolve()
    if not (root / ".git").exists():
        raise SystemExit(f"{root} is not a git repository")

    base, previous_tag = base_version(root)
    major, minor, patch = bump_version(base, args.bump)
    version = f"{major}.{minor}.{patch}"
    tag = f"v{version}"

    if git(root, "tag", "--list", tag):
        raise SystemExit(f"tag already exists: {tag}")

    subjects = commit_subjects(root, previous_tag if git(root, "tag", "--list", previous_tag) else "")
    entry = build_changelog_entry(version, args.bump, subjects, datetime.date.today().isoformat())

    if args.dry_run:
        print(f"version={version}\ntag={tag}\nmajor_minor={major}.{minor}")
        print(entry, end="")
        return 0

    (root / "VERSION").write_text(version + "\n", encoding="utf-8")
    update_changelog(root, entry)
    files = ["VERSION", "CHANGELOG.md"]
    if update_openapi_version(root, version):
        files.append(str(OPENAPI_PATH))

    git(root, "add", "--", *files)
    git(root, "commit", "-m", f"chore(release): {tag}")
    git(root, "tag", "-a", tag, "-m", f"Release {tag}")

    print(f"version={version}")
    print(f"tag={tag}")
    print(f"major_minor={major}.{minor}")
    print(f"sha={git(root, 'rev-parse', 'HEAD')}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
