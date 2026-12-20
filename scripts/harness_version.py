#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Check that the harness's version identifies the harness (harness/README.md, "Releases").

    python3 scripts/harness_version.py                  # exit 0: fine; 1: what to fix, one line each
    python3 scripts/harness_version.py --require-tags   # as CI runs it: a checkout without the tags fails

Projects pin the harness by its version (a tag harness-v<version>, or a lowest version they accept), so one
number must never name two different packages. The check:

- harness/pyproject.toml and aisathome_harness.__version__ give the same version, and harness/CHANGELOG.md has a
  section for it;
- when the tag harness-v<version> exists, harness/aisathome_harness is what the tag holds, and so are the
  tables of pyproject.toml that describe the package ([project], [build-system], [tool.setuptools...]; not
  the lint and type check settings). A change to the package after its release therefore raises the version
  (in pyproject.toml, __version__ and the changelog) in the same pull request.

A version with no tag yet is one being prepared: the package may change freely until it is tagged. The check
reads only the checkout and its tags (no network). It cannot tell a tag that does not exist from one that was
not fetched, so a shallow clone, or with --require-tags a checkout with no harness-v* tag at all, fails
rather than passes: git fetch --tags (in CI: actions/checkout with fetch-depth: 0).
"""
from __future__ import annotations

import argparse
import pathlib
import re
import subprocess
import sys

PACKAGE = "harness/aisathome_harness"
PYPROJECT = "harness/pyproject.toml"
INIT = PACKAGE + "/__init__.py"
CHANGELOG = "harness/CHANGELOG.md"
TAG_PREFIX = "harness-v"
# no leading zeros: packaging reads 00.5.0 as 0.5.0, which would be a second name for a released version
VERSION = re.compile(r"(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)")
PACKAGING_TABLES = re.compile(r"\[+(project|build-system|tool\.setuptools)[.\]]")


def pyproject_version(text: str) -> str | None:
    """The version of the [project] table; None when there is none."""
    table = ""
    for line in text.splitlines():
        line = line.strip()
        if line.startswith("["):
            table = line
        elif table == "[project]" and (m := re.fullmatch(r'version\s*=\s*"([^"]*)"\s*(#.*)?', line)):
            return m.group(1)
    return None


def packaging(text: str) -> list[str]:
    """The lines of pyproject.toml that say what is installed: its packaging tables, without blank lines and
    comments. All of them, the version too: it is compared only with the tag of the same version."""
    out, keep = [], False
    for line in text.splitlines():
        line = line.strip()
        if line.startswith("["):
            keep = PACKAGING_TABLES.match(line) is not None
        if keep and line and not line.startswith("#"):
            out.append(line)
    return out


def init_version(text: str) -> str | None:
    m = re.search(r'^__version__\s*=\s*"([^"]*)"', text, re.M)
    return m.group(1) if m else None


def changelog_has(text: str, version: str) -> bool:
    return re.search(r"^## \[" + re.escape(version) + r"\]", text, re.M) is not None


def git(root: pathlib.Path, *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(["git", "-C", str(root), *args], capture_output=True, text=True)


def changed_since(root: pathlib.Path, tag: str) -> list[str] | None:
    """The package's files that differ from the tag (committed, uncommitted or untracked), and pyproject.toml
    when its packaging tables do; None: git failed."""
    diff = git(root, "diff", "--name-only", f"refs/tags/{tag}", "--", PACKAGE)
    new = git(root, "ls-files", "--others", "--exclude-standard", "--", PACKAGE)
    if diff.returncode != 0 or new.returncode != 0:
        return None
    changed = set(diff.stdout.split("\n") + new.stdout.split("\n")) - {""}
    at_tag = git(root, "show", f"refs/tags/{tag}:{PYPROJECT}")
    try:
        if at_tag.returncode != 0 or packaging(at_tag.stdout) != packaging((root / PYPROJECT).read_text()):
            changed.add(PYPROJECT + " (its packaging tables)")
    except OSError:
        return None
    return sorted(changed)


def problems(root: pathlib.Path, require_tags: bool = False) -> list[str]:
    try:
        version = pyproject_version((root / PYPROJECT).read_text())
        init = init_version((root / INIT).read_text())
        changelog = (root / CHANGELOG).read_text()
    except OSError as e:
        return [f"cannot read {e.filename}: {e.strerror}"]
    if version is None or not VERSION.fullmatch(version):
        return [f"{PYPROJECT}: no version of the form 1.2.3 in [project] (found {version!r})"]
    found: list[str] = []
    if init != version:
        found.append(f"{INIT}: __version__ is {init!r}, {PYPROJECT} says {version!r}: they must be the same")
    if not changelog_has(changelog, version):
        found.append(f"{CHANGELOG}: no section \"## [{version}]\"")

    tags = git(root, "tag", "--list", TAG_PREFIX + "*")
    shallow = git(root, "rev-parse", "--is-shallow-repository")
    if tags.returncode != 0 or shallow.returncode != 0:
        return [*found, "not a git checkout: the version cannot be compared with its tag"]
    names = tags.stdout.split()
    tag = TAG_PREFIX + version
    if tag in names:
        changed = changed_since(root, tag)
        if changed is None:
            found.append(f"cannot compare {PACKAGE} with the tag {tag}")
        elif changed:
            shown = ", ".join(changed[:5]) + (f" and {len(changed) - 5} more" if len(changed) > 5 else "")
            found.append(f"{PACKAGE} differs from the tag {tag} ({shown}), but the version is still {version}: "
                         f"raise it in {PYPROJECT}, in {INIT} and with a section in {CHANGELOG}")
    elif shallow.stdout.strip() == "true":
        found.append(f"a shallow clone without the tag {tag}: whether {version} is released cannot be told; "
                     "git fetch --tags (actions/checkout: fetch-depth: 0)")
    elif require_tags and not names:
        found.append(f"no {TAG_PREFIX}* tag in this checkout: git fetch --tags (actions/checkout: fetch-depth: 0)")
    return found


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--require-tags", action="store_true", help="fail when the checkout has no harness-v* tag")
    ap.add_argument("--root", type=pathlib.Path, default=pathlib.Path(__file__).resolve().parent.parent,
                    help="the repository (default: this script's)")
    args = ap.parse_args(argv)
    found = problems(args.root, args.require_tags)
    for p in found:
        print(f"harness version: {p}")
    return 1 if found else 0


if __name__ == "__main__":
    sys.exit(main())
