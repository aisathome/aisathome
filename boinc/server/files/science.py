#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The BOINC front page's science panel: how many Lean proofs prove2me accepted, as on aisathome.org's front page.

    science.py --api https://api.aisathome.org --site https://aisathome.org --model "Qwen3.8 27B" --out <project>/news

Reads the gateway's public prove2me records (the ones aisathome.org counts) and writes --out/science.html, which
index.php includes: the count, a chart of it over time, and links. The two numbers are counted as the site counts them
(site/src/data/prove2me-records.ts, scienceView()):
  proofs   accepted results that are not a reuse (a theorem someone else had proved already);
  tried    distinct open leaves: trials 1 to 5 (no records on the gateway, fixed below), each finished trial's, and those
           of a running trial that a task has started on. Calibration leaves and leaves closed by reuse do not count.
Only numbers and dates read here reach the page, never text from the records. On any failure it exits 1 and leaves the
last good file in place. Standard library only.
"""
import argparse
import html
import json
import os
import re
import sys
import tempfile
import urllib.parse
import urllib.request
from datetime import datetime, timedelta, timezone

MAX_BYTES = 8 << 20
MAX_PAGES = 20
# Trials 1 to 5 ran before the gateway kept records: their open leaves, from aisathome.org/science/prove2me.json, which
# is final. Trial 1 started on the first date of the chart.
FROZEN_THROUGH = 5
FROZEN_OPEN = {"p2m-" + i for i in (
    "12ea27 2499fd 35e2da 42603f 5e7987 6c35d7 6ed316 7f145a 83aae8 8503e6 87ebdd a146ce c0eca8 c3c3c4 ca216e d1f097 "
    "f10c9d").split()}
START = datetime(2026, 11, 7, tzinfo=timezone.utc)


def fetch(url):
    req = urllib.request.Request(url, headers={"User-Agent": "aisathome-boinc-news", "Accept": "application/json"})
    with urllib.request.urlopen(req, timeout=30) as r:
        if r.status != 200:
            raise ValueError(f"HTTP {r.status}")
        data = r.read(MAX_BYTES + 1)
    if len(data) > MAX_BYTES:
        raise ValueError("answer larger than 8 MB")
    return json.loads(data)


def walk(get, path, key, enough=lambda rows: False):
    """Every row of a list of the gateway's, page after page (?after=<next>), or until `enough` of a page's rows."""
    rows, after = {}, None
    for _ in range(MAX_PAGES):
        d = get(path + (f"&after={urllib.parse.quote(after)}" if after else ""))
        page = d[key]
        for r in page:
            rows.setdefault(r["id"], r)
        nxt = d.get("next")
        if not nxt or enough(page):
            return list(rows.values())
        if nxt == after:
            raise ValueError(f"{path}: the cursor came back again")
        after = nxt
    raise ValueError(f"{path}: more than {MAX_PAGES} pages")


def when(s):
    t = datetime.fromisoformat(s.replace("Z", "+00:00"))
    return (t if t.tzinfo else t.replace(tzinfo=timezone.utc)).astimezone(timezone.utc)


def records(get):
    """(dates of the accepted proofs, oldest first; number of open leaves tried)."""
    campaigns = walk(get, "/v1/projects/prove2me/campaigns?limit=200", "campaigns")
    accepted = [r for r in walk(get, "/v1/projects/prove2me/results?limit=500", "results") if r["state"] == "accepted"]
    is_reuse = lambda r: (r.get("labels") or {}).get("kind") == "reuse" or bool(r.get("reuse"))
    proofs = sorted(when(r.get("verdict_at") or r["submitted_at"]) for r in accepted if not is_reuse(r))
    reused = {(r["campaign"], r.get("item")) for r in accepted if is_reuse(r)}

    trials = []
    for c in campaigns:
        m = re.fullmatch(r"t(\d+)", c["id"])
        if m and int(m[1]) > FROZEN_THROUGH and (c.get("labels") or {}).get("kind", "trial") == "trial":
            trials.append(c)
    running = {c["id"]: when(c["started_at"]) for c in trials if c["status"] != "finished" and c.get("started_at")}
    started = set()
    if running:
        # Newest first: the running trials' tasks are all in the pages back to the first one's start (an hour's margin:
        # the tasks may be there a moment before the trial is marked as started).
        since = min(running.values()) - timedelta(hours=1)
        for t in walk(get, "/v1/tasks?project=prove2me&limit=500", "tasks", lambda p: bool(p) and when(p[-1]["created_at"]) < since):
            lab = t.get("labels") or {}
            if lab.get("trial") in running and (t.get("started_at") or (t.get("steps") or 0) > 0):
                started |= {(lab["trial"], lab.get("leaf")), (lab["trial"], lab.get("alias"))}
    tried = set(FROZEN_OPEN)
    for c in trials:
        for i in c["items"]:
            alias = (i.get("labels") or {}).get("alias")
            if i["role"] == "calibration" or (c["id"], i["id"]) in reused:
                continue
            if c["status"] == "finished" or (c["id"], i["id"]) in started or (alias and (c["id"], alias) in started):
                tried.add(i["id"])
    if not proofs or len(tried) < len(FROZEN_OPEN):
        raise ValueError("no accepted proofs in the records")
    return proofs, len(tried)


def nice(top):
    p = 10 ** (len(str(top)) - 1)
    return next(int(m * p) for m in (1, 2, 3, 4, 5, 6, 8, 10) if m * p >= top)


def day(t):
    return f"{t.day} {t.strftime('%b')}"


def chart(proofs, now):
    """The count over time as steps, one step per day; aihome.css (.aihome-chart) has its look, over the plain
    colours in the attributes here, which a page without that style falls back to. Each day says its numbers on hover."""
    w, h, left, right, top, bottom = 420, 170, 30, 34, 12, 24
    days = max((now - START).days + 1, 1)
    per = [0] * days
    for p in proofs:
        per[min(max((p - START).days, 0), days - 1)] += 1
    most = max(nice(len(proofs)), 2)
    x = lambda d: round(left + (w - left - right) * d / days, 1)
    y = lambda v: round(top + (h - top - bottom) * (1 - v / most), 1)
    out = []
    for v in (0, most // 2, most):
        out.append(f'<line class="grid" stroke="#999" x1="{left}" x2="{w - right}" y1="{y(v)}" y2="{y(v)}"/>'
                   f'<text x="{left - 6}" y="{y(v) + 4}" text-anchor="end">{v}</text>')
    pts, hits, n = [f"{x(0)},{y(0)}"], [], 0
    for d, k in enumerate(per):
        n += k
        pts += [f"{x(d)},{y(n)}", f"{x(d + 1)},{y(n)}"]
        hits.append(f'<rect x="{x(d)}" y="{top}" width="{round(x(d + 1) - x(d), 1)}" height="{h - top - bottom}">'
                    f"<title>{day(START + timedelta(days=d))}: {n} in all, {k} that day</title></rect>")
    line = " ".join(pts)
    out.append(f'<polygon class="wash" fill="none" points="{line} {x(days)},{y(0)}"/><polyline class="line" fill="none" stroke="#1baf7a" stroke-width="2" points="{line}"/>'
               f'<circle class="end" fill="#1baf7a" cx="{x(days)}" cy="{y(n)}" r="4.5"/>'
               f'<text class="total" x="{x(days) + 8}" y="{y(n) + 4}">{n}</text>'
               f'<text x="{left}" y="{h - 6}">{day(START)}</text>'
               f'<text x="{w - right}" y="{h - 6}" text-anchor="end">{day(now)}</text>'
               f'<g class="days" fill="transparent">{"".join(hits)}</g>')
    label = f"Proofs accepted by prove2me, counted up: from 0 on {day(START)} to {n} on {day(now)}"
    return f'<svg class="aihome-chart" viewBox="0 0 {w} {h}" fill="currentColor" font-size="12" role="img" aria-label="{label}">{"".join(out)}</svg>'


def render(proofs, tried, model, site, now):
    e = lambda s: html.escape(s, quote=True)
    n = len(proofs)
    return (
        f'<p class="aihome-count"><strong>{n}</strong> Lean {"proof" if n == 1 else "proofs"} by {e(model)} accepted by '
        f'prove2me so far, from {tried} open leaves tried.</p>\n'
        "<p>prove2me states theorems from research papers in Lean 4 and checks every proof by machine.</p>\n"
        f'<p class="small aihome-chart-title">Accepted proofs, counted up</p>\n{chart(proofs, now)}\n'
        f'<p><a href="{e(site)}/science/prove2me/theorems/">The proved theorems</a> &middot; '
        f'<a href="{e(site)}/science/prove2me/">prove2me, live</a></p>\n'
    )


def write_atomic(path, text):
    fd, tmp = tempfile.mkstemp(dir=os.path.dirname(path), prefix=".science-")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.write(text)
        os.chmod(tmp, 0o644)
        os.replace(tmp, path)
    except BaseException:
        os.unlink(tmp)
        raise


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--api", required=True)
    ap.add_argument("--site", required=True)
    ap.add_argument("--model", required=True)
    ap.add_argument("--out", required=True)
    a = ap.parse_args()
    try:
        proofs, tried = records(lambda path: fetch(a.api + path))
        text = render(proofs, tried, a.model, a.site, datetime.now(timezone.utc))
    except Exception as ex:  # keep the last good copy
        print(f"science: {a.api}: {type(ex).__name__}: {ex}; keeping the last good copy", file=sys.stderr)
        return 1
    write_atomic(os.path.join(a.out, "science.html"), text)
    print(f"science: {len(proofs)} proofs, {tried} open leaves tried")
    return 0


if __name__ == "__main__":
    sys.exit(main())
