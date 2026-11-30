#!/usr/bin/env python3
"""The failures in go test output, as Markdown for a CI job's step summary.

    python3 scripts/go_test_summary.py "<title>" <log>... >> "$GITHUB_STEP_SUMMARY"

Each log is go test's output (with or without -v, as a test binary or through go test; CI log lines
that start with a timestamp work too). It prints, under the title: each failing test with the lines it
logged, each data race report, a test binary's timeout panic, and the shuffle seed when -shuffle was
on, so a failure can be read (and searched for: scripts/flake_report.py) without opening the job's
whole log. Nothing is printed for logs without failures. Exit status 0 whatever it finds: CI's own
test step decides whether the job fails.
"""
from __future__ import annotations

import re
import sys
from dataclasses import dataclass, field

STAMP = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z ")  # GitHub's log line prefix
RUN = re.compile(r"^=== (?:RUN|CONT|PAUSE)\s+(\S+)")
FAIL = re.compile(r"^(\s*)--- FAIL: (\S+) \(([\d.]+s)\)")
PKG_FAIL = re.compile(r"^FAIL\t(\S+)")
SEED = re.compile(r"-test\.shuffle (\d+)")
LOGGED = re.compile(r"^\s+\S+\.go:\d+: ")
RACE_START, RACE_END = "WARNING: DATA RACE", "=================="
MAX_LINES = 15  # of one test's output
MAX_RACES = 3
MAX_CHARS = 60_000  # a step summary holds 1 MiB; one job's share stays small


@dataclass
class Failure:
    test: str
    took: str
    lines: list[str] = field(default_factory=list)


@dataclass
class Report:
    failures: list[Failure] = field(default_factory=list)
    races: list[list[str]] = field(default_factory=list)
    packages: list[str] = field(default_factory=list)
    timeouts: list[list[str]] = field(default_factory=list)
    seeds: list[str] = field(default_factory=list)

    def empty(self) -> bool:
        return not (self.failures or self.races or self.packages or self.timeouts)


def clean(text: str) -> list[str]:
    return [STAMP.sub("", line.rstrip("\r")) for line in text.splitlines()]


def parse(text: str) -> Report:
    """The failures in one go test output."""
    lines = clean(text)
    r = Report()
    running: dict[str, int] = {}  # test: the line its last "=== RUN" is on
    i = 0
    while i < len(lines):
        line = lines[i]
        if m := RUN.match(line):
            running[m.group(1)] = i
        elif m := SEED.search(line):
            if m.group(1) not in r.seeds:
                r.seeds.append(m.group(1))
        if m := FAIL.match(line):
            f = Failure(m.group(2), m.group(3))
            # Without -v the test's output follows its --- FAIL line, indented one level deeper.
            indent = len(m.group(1))
            j = i + 1
            while j < len(lines) and lines[j].startswith(" " * (indent + 4)) and not FAIL.match(lines[j]):
                f.lines.append(lines[j].strip())
                j += 1
            # With -v it came between its === RUN and here: the lines a t.Error or t.Log wrote, and
            # their continuations.
            if not f.lines and f.test in running:
                keep = False
                for k in range(running[f.test] + 1, i):
                    if LOGGED.match(lines[k]):
                        keep = True
                    elif not lines[k].startswith("        "):
                        keep = False
                    if keep:
                        f.lines.append(lines[k].strip())
            del f.lines[MAX_LINES:]
            r.failures.append(f)
        elif line.startswith(RACE_START):
            j = i + 1
            while j < len(lines) and not lines[j].startswith(RACE_END):
                j += 1
            if len(r.races) < MAX_RACES:
                r.races.append(lines[i:j][:40])
            i = j
        elif line.startswith("panic: test timed out"):
            r.timeouts.append(lines[i:i + 12])
        elif m := PKG_FAIL.match(line):
            r.packages.append(m.group(1))
        i += 1
    return r


def markdown(title: str, reports: list[Report]) -> str:
    out = [f"### Go test failures: {title}", ""]
    seeds = [s for r in reports for s in r.seeds]
    if seeds:
        out += [f"Shuffle seed(s): {', '.join(f'`{s}`' for s in seeds)} (rerun with `-test.shuffle <seed>`)", ""]
    for r in reports:
        for f in r.failures:
            out.append(f"- `{f.test}` ({f.took})")
            if f.lines:
                out += ["  ```", *[f"  {l}" for l in f.lines], "  ```"]
        for race in r.races:
            out += ["", "<details><summary>DATA RACE</summary>", "", "```", *race, "```", "</details>"]
        for t in r.timeouts:
            out += ["", "Timeout:", "```", *t, "```"]
        if r.packages:
            out += ["", "Failed packages: " + ", ".join(f"`{p}`" for p in r.packages)]
    text = "\n".join(out) + "\n"
    if len(text) > MAX_CHARS:
        text = text[:MAX_CHARS] + "\n… (cut; the job's log has the rest)\n```\n"
    return text


def main(argv: list[str]) -> int:
    if len(argv) < 2:
        print(__doc__.strip(), file=sys.stderr)
        return 2
    reports = []
    for path in argv[1:]:
        try:
            with open(path, encoding="utf-8", errors="replace") as f:
                reports.append(parse(f.read()))
        except OSError as e:  # a step that failed before it wrote its log
            print(f"go_test_summary: {e}", file=sys.stderr)
    reports = [r for r in reports if not r.empty()]
    if reports:
        sys.stdout.write(markdown(argv[0], reports))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
