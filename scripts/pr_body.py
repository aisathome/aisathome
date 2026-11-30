#!/usr/bin/env python3
"""Check a pull request's description against .github/pull_request_template.md (CONTRIBUTING.md, "Pull requests").

    python3 scripts/pr_body.py < body.md        # exit 0: fine; 1: what to fix, one line each

The description must have the sections "Why", "What changed" and "How it was tested", each with text of its own
(the template's comments do not count), may have "Compatibility" and "Follow-ups", has no other top-level (##)
sections, and stays short: at most MAX_CHARS characters of text outside comments. The details belong in the commits,
the docs and the tests. Commit trailers and tool footers (Co-Authored-By, "Generated with") are not part of it.
"""
from __future__ import annotations

import re
import sys

REQUIRED = ("Why", "What changed", "How it was tested")
OPTIONAL = ("Compatibility", "Follow-ups")
MAX_CHARS = 3000
COMMENT = re.compile(r"<!--.*?-->", re.S)
HEADING = re.compile(r"^##[ \t]+(.+?)[ \t]*#*[ \t]*$", re.M)
FOOTER = re.compile(r"(?im)^\s*(co-authored-by:|.*generated with \[?claude)")


def sections(text: str) -> list[tuple[str, str]]:
    """(heading, body) for each "## " section, in order; text before the first heading is ("", text)."""
    out, last, name = [], 0, ""
    for m in HEADING.finditer(text):
        out.append((name, text[last:m.start()]))
        name, last = m.group(1).strip(), m.end()
    out.append((name, text[last:]))
    return out


def problems(body: str) -> list[str]:
    text = COMMENT.sub("", (body or "").replace("\r\n", "\n"))
    found: list[str] = []
    secs = sections(text)
    names = [n for n, _ in secs if n]
    by_name = {n: b for n, b in secs if n}
    for n in REQUIRED:
        if n not in by_name:
            found.append(f'missing section "## {n}"')
        elif not by_name[n].strip():
            found.append(f'section "## {n}" is empty')
    for n in names:
        if n not in REQUIRED + OPTIONAL:
            found.append(f'unexpected section "## {n}" (allowed: {", ".join(REQUIRED + OPTIONAL)})')
        elif n in OPTIONAL and not by_name[n].strip():
            found.append(f'section "## {n}" is empty: delete it or fill it in')
    dupes = sorted({n for n in names if names.count(n) > 1})
    found += [f'section "## {n}" appears more than once' for n in dupes]
    order = [n for n in names if n in REQUIRED + OPTIONAL]
    if order != sorted(order, key=(REQUIRED + OPTIONAL).index):
        found.append("sections out of order (Why, What changed, How it was tested, Compatibility, Follow-ups)")
    if secs[0][1].strip():
        found.append("text before the first section: put it under \"## Why\"")
    size = len(text.strip())
    if size > MAX_CHARS:
        found.append(f"{size} characters; at most {MAX_CHARS} (the details belong in the commits, docs and tests)")
    if FOOTER.search(text):
        found.append("a Co-Authored-By or \"Generated with\" line: not part of the description")
    return found


def main() -> int:
    found = problems(sys.stdin.read())
    for p in found:
        print(f"pull request description: {p}")
    if found:
        print("see .github/pull_request_template.md and CONTRIBUTING.md (\"Pull requests\")")
    return 1 if found else 0


if __name__ == "__main__":
    sys.exit(main())
