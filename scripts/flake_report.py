#!/usr/bin/env python3
"""The Go tests that failed in CI over the last days, and which of them look intermittent.

    python3 scripts/flake_report.py [--days 7] [--repo owner/name] [--workflow ci.yml] [--cache DIR]

It needs the GitHub CLI (gh), logged in. It lists the workflow's runs since --days ago on every
branch, then the failed jobs of every attempt of each failed or re-run run (a re-run that passed
hides its failed attempt from the run list), reads each job's log and takes the failing tests from
it (scripts/go_test_summary.py). A failure is marked intermittent when:

  - "same commit": a run or attempt of the same commit passed, or
  - "N branches": the same test failed on more than one branch.

A test that failed again and again on one branch only, and passed once the branch changed, is a
regression its pull request fixed, not a flake; it is listed under "other" with the count. Job logs
expire (90 days by default); expired ones are counted and skipped. --cache keeps the logs it read.
Output: Markdown, intermittent tests first (test, job, failures, branches, first and last seen, the
first message, links).
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
import pathlib
import subprocess
import sys
import time
from dataclasses import dataclass, field

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import go_test_summary as S  # noqa: E402


@dataclass
class Hit:
    test: str
    job: str
    branch: str
    sha: str
    at: str
    url: str
    message: str


@dataclass
class Row:
    test: str
    job: str
    hits: list[Hit] = field(default_factory=list)
    why: str = ""  # "": not intermittent


def gh(*args: str, tries: int = 3) -> str:
    """gh's output; a failed call is tried again (the API answers 5xx now and then)."""
    for i in range(tries):
        try:
            return subprocess.run(["gh", *args], check=True, capture_output=True, text=True).stdout
        except subprocess.CalledProcessError:
            if i == tries - 1:
                raise
            time.sleep(2 * (i + 1))
    raise AssertionError("unreachable")


def gh_json_lines(path: str, jq: str) -> list[dict]:
    out = gh("api", "--paginate", path, "--jq", jq)
    return [json.loads(line) for line in out.splitlines() if line.strip()]


def job_base(name: str) -> str:
    """The job's name without its matrix suffix: "e2e (2)" is "e2e"."""
    return name.split(" (")[0]


def classify(rows: dict[tuple[str, str], Row], passed_shas: set[str]) -> None:
    """Marks each row intermittent or not (Row.why)."""
    for row in rows.values():
        branches = {h.branch for h in row.hits}
        if any(h.sha in passed_shas for h in row.hits):
            row.why = "same commit passed"
        elif len(branches) > 1:
            row.why = f"{len(branches)} branches"


def collect(repo: str, workflow: str, days: int, cache: pathlib.Path | None) -> tuple[dict, set[str], int]:
    since = (dt.datetime.now(dt.timezone.utc) - dt.timedelta(days=days)).strftime("%Y-%m-%d")
    runs = gh_json_lines(f"repos/{repo}/actions/workflows/{workflow}/runs?created=>={since}&per_page=100",
                         ".workflow_runs[] | {id, run_attempt, conclusion, head_sha, head_branch}")
    passed = {r["head_sha"] for r in runs if r["conclusion"] == "success"}
    rows: dict[tuple[str, str], Row] = {}
    expired = 0
    for r in runs:
        if r["conclusion"] != "failure" and r["run_attempt"] < 2:
            continue
        for attempt in range(1, r["run_attempt"] + 1):
            jobs = gh_json_lines(f"repos/{repo}/actions/runs/{r['id']}/attempts/{attempt}/jobs?per_page=100",
                                 '.jobs[] | select(.conclusion == "failure") | {id, name, completed_at, html_url}')
            for j in jobs:
                if j["name"] == "check":  # the roll-up of the others
                    continue
                log = read_log(repo, j["id"], cache)
                if log is None:
                    expired += 1
                    continue
                for f in S.parse(log).failures:
                    key = (f.test, job_base(j["name"]))
                    rows.setdefault(key, Row(*key)).hits.append(Hit(
                        f.test, j["name"], r["head_branch"], r["head_sha"], j["completed_at"] or "", j["html_url"],
                        f.lines[0] if f.lines else ""))
    return rows, passed, expired


def read_log(repo: str, job: int, cache: pathlib.Path | None) -> str | None:
    path = cache / f"{job}.log" if cache else None
    if path and path.exists():
        return path.read_text(errors="replace")
    try:
        text = gh("api", f"repos/{repo}/actions/jobs/{job}/logs", tries=1)
    except subprocess.CalledProcessError:
        return None  # expired, or the job never started
    if path:
        path.write_text(text)
    return text


def markdown(rows: dict[tuple[str, str], Row], days: int, expired: int) -> str:
    out = [f"# Go test failures in CI, last {days} days", ""]
    flaky = sorted((r for r in rows.values() if r.why), key=lambda r: -len(r.hits))
    other = sorted((r for r in rows.values() if not r.why), key=lambda r: -len(r.hits))
    out += ["## Intermittent", "", "| Test | Job | Failures | Branches | First | Last | Why | Message | Runs |",
            "|---|---|---|---|---|---|---|---|---|"]
    for r in flaky:
        hits = sorted(r.hits, key=lambda h: h.at)
        branches = sorted({h.branch for h in hits})
        links = " ".join(f"[{i + 1}]({h.url})" for i, h in enumerate(hits[:8]))
        msg = hits[0].message.replace("|", "\\|")[:120]
        out.append(f"| `{r.test}` | {r.job} | {len(hits)} | {', '.join(branches)[:80]} | {hits[0].at[:16]} | "
                   f"{hits[-1].at[:16]} | {r.why} | {msg} | {links} |")
    out += ["", "## Other (one branch only)", ""]
    out += [f"- `{r.test}` ({r.job}): {len(r.hits)} on {r.hits[0].branch}" for r in other]
    if expired:
        out += ["", f"{expired} failed job log(s) had expired or could not be read."]
    return "\n".join(out) + "\n"


def main() -> int:
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument("--days", type=int, default=7)
    p.add_argument("--repo", default="")
    p.add_argument("--workflow", default="ci.yml")
    p.add_argument("--cache", type=pathlib.Path)
    a = p.parse_args()
    repo = a.repo or gh("repo", "view", "--json", "nameWithOwner", "--jq", ".nameWithOwner").strip()
    if a.cache:
        a.cache.mkdir(parents=True, exist_ok=True)
    rows, passed, expired = collect(repo, a.workflow, a.days, a.cache)
    classify(rows, passed)
    sys.stdout.write(markdown(rows, a.days, expired))
    return 0


if __name__ == "__main__":
    sys.exit(main())
