"""The prove2me science page (/science/prove2me/), the science overview (/science/) and the home page's science line,
in a browser, against fixed documents: no staging and no gateway needed.

The site is the build in site/dist, built from the same fixed records (the build fetches the gateway's records itself
otherwise: site/src/data/prove2me-build.ts), so the page without JavaScript is theirs:

  cd site && npm ci && P2M_RECORDS=tests/fixtures/prove2me-records-2026-11-18.json npm run build

CI builds it so first. It is served here by a small static server. Every request the pages make to the gateway (/v1/...)
is answered by the test: a fixed document, an HTTP error, or the gateway's public records as they were on 2026-11-18
(site/tests/fixtures). Checked here: "Working on now" live from the trial campaigns not finished (a block each) and the
tasks; each leaf's outlines and holes in words (on its page); the headline numbers, the submissions,
the trials table, each trial's list from trial 6 on and every leaf live from the records, with
tokens computed leading; a bench in the status block and in "Working on now", shown as a trial; the home page's line and the
/science/ card; and the build's copy (the records at the build) when a source fails. Since 2026-11-28 what starts closed
(each trial's list, every leaf, every task) is drawn when it opens, the same rows as the record page's
(/science/prove2me/record/); and until the first read of the gateway has run the build's copy says so. Since 2026-11-29
"Working on now" is one line per leaf, linking to the leaf's own page (/science/prove2me/theorems/<leaf>/), which has
its runs with their outlines, holes and tasks, live from the same records: checked there.

  cd e2e/browser && uv run --with-requirements requirements.txt pytest -q test_site_prove2me.py

SPDX-License-Identifier: Apache-2.0
"""
import functools
import json
import os
import re
import threading
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse

import pytest
from conftest import gateway_answer
from playwright.sync_api import expect

SRC = Path(__file__).resolve().parents[2]
DIST = Path(os.environ.get("SITE_DIST", SRC / "site" / "dist"))
DATA = SRC / "site/src/data/science/prove2me.json"
RECORDS = SRC / "site/tests/fixtures/prove2me-records-2026-11-18.json"
PAGE = "/science/prove2me/"


class _Quiet(SimpleHTTPRequestHandler):
    def log_message(self, *a):
        pass


@pytest.fixture(scope="module")
def site():
    if not (DIST / "science/prove2me/index.html").exists():
        if os.environ.get("CI"):
            pytest.fail(f"no site build in {DIST}")
        pytest.skip(f"no site build in {DIST} (cd site && npm ci && npm run build)")
    srv = ThreadingHTTPServer(("127.0.0.1", 0), functools.partial(_Quiet, directory=str(DIST)))
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    yield f"http://127.0.0.1:{srv.server_address[1]}"
    srv.shutdown()


@pytest.fixture
def pages(browser):
    opened = []

    def make(js=True):
        ctx = browser.new_context(viewport={"width": 1400, "height": 900}, java_script_enabled=js)
        ctx.set_default_timeout(15_000)
        opened.append(ctx)
        return ctx.new_page()

    yield make
    for c in opened:
        c.close()


@pytest.fixture(scope="module")
def data() -> dict:
    return json.loads(DATA.read_text())


@pytest.fixture(scope="module")
def records() -> dict:
    return json.loads(RECORDS.read_text())


def _serve(page, url, what):
    if isinstance(what, int):
        page.route(url, lambda r: r.fulfill(status=what, body="no"))
    else:
        body = json.dumps(what)
        page.route(url, lambda r: r.fulfill(status=200, content_type="application/json", body=body))


def _page(pages, width=None, live="fail", records=None, js=True):
    """A page whose gateway answers as given. `live`: GET /v1/tasks, "fail" (HTTP 500), or a dict or an int status.
    `records`: the campaigns and results (a dict with "campaigns" and "results", each a dict or an int status), else HTTP
    500. Any other request to the gateway fails (/v1/stats among them). Nothing is asked of /data/ any more: a request
    there fails the test."""
    page = pages(js)
    if width:
        page.set_viewport_size({"width": width, "height": 844})
    page.route("**/v1/**", lambda r: r.fulfill(status=500, body="no"))
    page.route("**/data/**", lambda r: pytest.fail(f"the page asked for {r.request.url}"))
    _serve(page, "**/v1/tasks?*", 500 if live == "fail" else live)
    rec = records or {}
    _serve(page, "**/v1/projects/prove2me/campaigns?*", rec.get("campaigns", 500))
    _serve(page, "**/v1/projects/prove2me/results?*", rec.get("results", 500))
    return page


def _trial(records, trial, leaves, tasks, status="running", started_at="2026-11-15T09:07:31Z", text="", results=(), alone=False):
    """The gateway's records of 2026-11-18 and beside them a trial campaign of the fixtures' own (`trial`: t96, t98) that
    lists `leaves` (id, alias, role, theorem, url) and has `tasks` and `results` (GET .../results entries); as _page's
    `live` and `records`. `alone`: that campaign, its results and its tasks only (_tasks), so "Working on now" is its
    block alone."""
    rec = json.loads(json.dumps(records))
    if alone:
        rec["campaigns"]["campaigns"], rec["results"]["results"], rec["tasks"] = [], [], _tasks([])
    items = [{"id": l["id"], "title": "", "url": l["url"], "role": l["role"],
              "labels": {"alias": l["alias"], "group": l["role"], "theorem": l["theorem"]}} for l in leaves]
    rec["campaigns"]["campaigns"].insert(0, {
        "project": "prove2me", "id": trial, "title": f"Trial {trial[1:]}", "status": status,
        "started_at": started_at, "ended_at": None, "labels": {"kind": "trial", "scaffold": "v7"}, "text": text,
        "items": items, "results": {"accepted": 0, "error": 0, "pending": 0, "rejected": 0},
        "created_at": "2026-11-15T09:00:00Z", "updated_at": "2026-11-15T09:00:00Z"})
    rec["results"]["results"] = list(results) + rec["results"]["results"]
    rec["tasks"]["tasks"] += tasks
    return {"live": rec["tasks"], "records": {"campaigns": rec["campaigns"], "results": rec["results"]}}


def _result(trial, leaf, alias, kind, state, submitted_at, verdict_at, url, **labels):
    """One entry of GET .../results."""
    return {"project": "prove2me", "id": f"r-{leaf}-{trial}", "source": "prove2me", "campaign": trial, "item": leaf, "task": None,
            "url": url, "state": state, "verdict": state.upper(), "labels": {"alias": alias, "kind": kind, "trial": trial, **labels},
            "submitted_at": submitted_at, "verdict_at": verdict_at, "created_at": verdict_at, "updated_at": verdict_at}


def _ptask(id_, trial, alias, leaf, role, state, outline="1", hole=None, try_=1, **kw):
    """One task of GET /v1/tasks (the gateway's tasks_public.go schema)."""
    t = {"project": "prove2me", "id": id_, "kind": "p2m-v7", "role": role, "state": state, "outcome": None, "try": try_,
         "parent": None, "needs": [], "retry_of": None, "replaces": None, "closed_by": None, "hole_id": None,
         "labels": {"trial": trial, "leaf": leaf, "alias": alias, "group": "open", "scaffold": "v7", "outline": outline,
                    **({"hole": str(hole)} if hole else {})},
         "steps": None, "model_min": None, "tokens": None, "prompt_tokens": None, "cached_tokens": None,
         "completion_tokens": None, "created_at": "2026-11-15T09:07:31Z", "started_at": None, "finished_at": None,
         "updated_at": "2026-11-15T10:00:00Z", "node_classes": []}
    t.update(kw)
    return t


def _tasks(tasks):
    return {"updated": "2026-11-15T10:21:00Z", "projects": ["prove2me"], "tasks": tasks, "next": None}


# A trial of the fixtures' own (96: the build never has it, so nothing of the build's trial merges in) and three leaves.
FIX_LEAVES = [{"id": f"p2m-e2e00{i}", "alias": a, "role": r, "theorem": f"E2eFixture.leaf_{a.lower()}",
               "url": f"https://prove2.me/theorems/e2e00{i}00-0000-4000-8000-00000000000{i}"}
              for i, (a, r) in enumerate((("X01", "calibration"), ("X02", "open"), ("X03", "open")), 1)]


def _fix_live():
    """GET /v1/tasks for trial 96: X01's outline done, its hole 1 running with the gateway's live counters, its assembly
    queued; X02's outline running without them; X03 no task; and tasks the page must leave out: an outline probe (t96p)
    and a task of trial 5."""
    x1, x2 = FIX_LEAVES[0]["id"], FIX_LEAVES[1]["id"]
    s1 = f"t96-{x1}-s1"
    return [
        _ptask(s1, "t96", "X01", x1, "outline", "done", outcome="outline", steps=40, model_min=50.0, prompt_tokens=2_000_000,
               cached_tokens=8_000_000, completion_tokens=100_000, tokens=2_100_000, started_at="2026-11-15T09:08:00Z",
               finished_at="2026-11-15T10:00:00Z"),
        _ptask(f"{s1}-h01", "t96", "X01", x1, "hole", "leased", hole=1, parent=s1, started_at="2026-11-15T10:05:00Z",
               live={"requests": 12, "prompt_tokens": 1_500_000, "cached_tokens": 1_200_000, "completion_tokens": 20_000,
                     "model_s": 600, "updated_at": "2026-11-15T10:20:30Z"}),   # live prompt_tokens include the cache reads
        _ptask(f"{s1}-asm", "t96", "X01", x1, "assembly", "queued", parent=s1, needs=[f"{s1}-h01"]),
        _ptask(f"t96-{x2}-s1", "t96", "X02", x2, "outline", "leased", started_at="2026-11-15T10:01:00Z"),
        _ptask("t96p-N09", "t96p", "N09", "N09", "skeleton", "leased", kind="other"),
        _ptask("t5-F01-s2", "t5", "F01", "F01", "skeleton", "done", kind="other", outcome="outline"),
    ]


# A leaf's own page (2026-11-29): "Working on now" is one line per leaf that links there; the page has the leaf's runs,
# each with its outlines, holes and tasks, drawn from the gateway's campaigns, results and tasks (scripts/leaf-live.ts).
LEAF_PAGE = "/science/prove2me/theorems/{}/"
# A leaf with a page of the build's own (tried in trial 1 only, no accepted proof). A fixtures' leaf without one (the e2e
# ids; N03 and N05, whose pages are their accepted proofs') is moved onto it to show its run there.
SPARE_LEAF = "p2m-35e2da"


def _leaf_page(pages, site, records, trial, leaves, tasks, leaf, move=None, width=None):
    """The built page of `leaf`, with the gateway's records of 2026-11-18 and beside them a running trial campaign of the
    fixtures' own (`trial`: t96, t98) that lists `leaves` (id, alias, role, theorem, url) and has `tasks`; `move` maps a leaf id
    to the one whose page shows it (in the leaves and the tasks). Returned once the page has drawn the records."""
    moved = json.dumps([leaves, tasks])
    for old, new in (move or {}).items():
        moved = moved.replace(old, new)
    leaves, tasks = json.loads(moved)
    page = _page(pages, width=width, **_trial(records, trial, leaves, tasks))
    page.goto(site + LEAF_PAGE.format(leaf))
    expect(page.locator("[data-lf-history][data-source=live]")).to_be_attached()
    return page


# ---- "Working on now" (moved here from the staging tests, 2026-11-18: they need no staging)

def test_working_on_now_is_live_from_the_campaign_and_the_tasks(pages, site, records):
    """With the trial's campaign and GET /v1/tasks, "Working on now" is theirs (data-source=live): the campaign's trial,
    start and scaffold in the heading, no text and no budget; its leaves in its order, one line each: the id linking to
    the leaf's page, the state from the trial's tasks (another trial's or a probe's never count), GPU-hours; a leaf with
    no task yet "Not started yet"; a submission of another leaf under the list; #leaf-<id> and #leaf-<alias> both find
    the leaf. The fixtures' leaves have no page in this build (their ids are the e2e's own), so each id is plain text: a
    leaf links only a page the build made (a built leaf’s link and its focus: test_an_address_opens_and_draws_its_section).
    On the leaf's page (here X01's run moved onto a built leaf's page), its outline and holes, a running task's steps
    and tokens from the gateway's live counters."""
    leaves = [dict(l) for l in FIX_LEAVES]
    ids = {l["alias"]: l["id"] for l in leaves}
    live = _fix_live()     # X03: no task yet
    results = [
        _result("t96", ids["X02"], "X02", "proof", "accepted", "2026-11-15T10:10:00Z", "2026-11-15T10:12:00Z", leaves[1]["url"]),
        _result("t96", "p2m-b1d59e", "N02", "reuse", "accepted", "2026-11-14T21:54:16Z", "2026-11-14T21:55:33Z",
                "https://prove2.me/theorems/b1d59eba-4373-4046-8d79-4f717dd511ca")]
    page = _page(pages, **_trial(records, "t96", leaves, live, text="Scaffold v7. Holes are `sorry`; <b>no html</b>.", results=results, alone=True))
    page.goto(f"{site}{PAGE}#leaf-{ids['X01']}")
    box = page.locator("[data-p2m-now][data-source=live][data-trial=t96]")
    expect(box).to_be_visible()
    expect(box.locator("[data-now-head]")).to_have_text("Trial 96, since 15 November 2026")
    # one row per leaf: its id (linking to its page when the build made one), theorem, state, holes solved, output
    # tokens; nothing opens under it (the block itself folds)
    expect(box.locator("details")).to_have_count(1)
    expect(box.locator("[data-current-leaf] details")).to_have_count(0)
    row1 = box.locator("[data-current-leaf=X01]")
    expect(row1.locator(".leaf")).to_have_text(ids["X01"] + "X01")      # the id, and under it the id the trials used
    expect(row1.locator("[data-leaf-summary]")).to_have_text("Running: outline 1, hole 1")
    expect(row1.locator("[data-now-output]")).to_have_text(re.compile(r"^[\d,.]+( M)? output tokens so far$"))
    expect(box.locator("[data-current-leaf=X03] [data-now-output]")).to_have_count(0)
    expect(box.locator("[data-now-hours], [data-now-cap], [data-now-over]")).to_have_count(0)   # the trial's text states no cap
    # the block states what is worked on: no description of the trial, no budget
    expect(box.locator("[data-now-about], [data-now-budget]")).to_have_count(0)
    assert "no html" not in box.inner_text() and "Budget" not in box.inner_text()
    items = box.locator("[data-current-leaf]")
    expect(items).to_have_count(3)
    assert [i.get_attribute("data-current-leaf") for i in items.all()] == ["X01", "X02", "X03"]
    for l in leaves:
        li = box.locator(f"[data-current-leaf={l['alias']}]")
        expect(li).to_have_attribute("data-leaf-id", l["id"])
        expect(li).to_have_attribute("id", f"leaf-{l['id']}")
        expect(li.locator(".leaf")).to_have_text(l["id"] + l["alias"])    # the id, and under it the id the trials used
        expect(li.locator("a[data-leaf-link]")).to_have_count(0)     # no page of its own in this build
        expect(li.locator("[data-now-title]")).to_have_text(l["theorem"])    # no prove2me title known: the theorem's name
        # as in a trial's own list, the theorem links to prove2me
        expect(li.locator("td.thm a")).to_have_attribute("href", l["url"])
    x1 = box.locator("[data-current-leaf=X01]")
    expect(x1).to_have_class(re.compile(r"\btarget\b"))
    expect(x1).to_have_attribute("data-state", "running")
    expect(x1.locator(".state")).to_have_text("Running: outline 1, hole 1")
    expect(x1.locator("[data-leaf-plan], details[data-leaf-tasks]")).to_have_count(0)
    x2 = box.locator("[data-current-leaf=X02]")
    expect(x2).to_have_attribute("data-state", "running")
    x3 = box.locator("[data-current-leaf=X03]")
    expect(x3).to_have_attribute("data-state", "planned")
    expect(x3.locator(".state")).to_have_text("Not started yet")
    expect(box.locator("[data-now-subs]")).to_have_text(
        "Also from this trial: p2m-b1d59e (N02), closed by reuse, accepted by prove2me on 14 November.")
    expect(box.locator("[data-now-asof]")).to_have_text("Live, updated 10:21 UTC.")
    assert "N09" not in box.inner_text() and "F01" not in box.inner_text(), "a probe's or another trial's task counts"
    page.goto(f"{site}{PAGE}#leaf-X02")
    expect(page.locator("[data-p2m-now][data-source=live] [data-current-leaf=X02]")).to_have_class(re.compile(r"\btarget\b"))

    # X01's outline, holes and tasks are on its page: the trial's run there, from the same tasks
    page = _leaf_page(pages, site, records, "t96", leaves, live, SPARE_LEAF, move={ids["X01"]: SPARE_LEAF})
    run = page.locator("[data-lf-history] [data-at-run=t96]")
    expect(run).to_have_attribute("data-state", "running")
    expect(run.locator(".at-end")).to_have_text("Running: outline 1, hole 1")
    o1 = run.locator("[data-leaf-plan=X01] .p2m-outline[data-outline='1']")
    expect(o1.locator("[data-outline-text]")).to_have_text("in progress")
    expect(o1.locator("[data-outline-cost]")).to_have_text("written in 40 steps · 100,000 output tokens")
    expect(o1.locator("li[data-hole='1'] .p2m-htext")).to_have_text("Working (try 1, 12 steps so far)")   # the live counters
    expect(o1.locator("li[data-hole=asm] .p2m-htext")).to_have_text("queued")
    tasks = run.locator("details[data-leaf-tasks=X01]")
    expect(tasks).to_have_attribute("open", "")     # the attempt going on shows its tasks
    hole = tasks.locator(f"tr[data-task='t96-{SPARE_LEAF}-s1-h01']")
    expect(hole).to_have_attribute("data-steps", "12")
    expect(hole.locator("td[data-label=Finished]")).to_have_text("–")
    expect(hole.locator("td[data-label='How it ended']")).to_have_text("Running")
    expect(hole.locator("td[data-label='Model min']")).to_have_count(0)     # output tokens are the cost, not model time
    expect(hole.locator("td[data-label='Output tokens']")).to_have_attribute("data-output", str(20_000))
    expect(hole.locator("td[data-label='Prompt tokens']")).to_have_attribute("data-prompt", str(300_000))    # without the cache re-reads
    assert "N09" not in run.inner_text() and "F01" not in run.inner_text(), "a probe's or another trial's task counts"


# ---- a leaf's outlines in words (2026-11-15: the task table and its one-line count were hard to follow)

# Trial 6's three leaves as they stood on 15 November 2026 (GET /v1/tasks of that day), moved to
# the fixtures' trial 98 so that nothing of the build's trial merges in: N03 (p2m-dbd69f), whose outline 1 was refuted
# by a false hole that our check first failed on and a re-judgment then found disproved, and whose outline 2 runs;
# C07 (p2m-3ad60f), proved by assembly after the index and the pre-pass closed two of its three holes; N05
# (p2m-f181df), closed by reuse (its outline was one line using a proved theorem; a second outline was cancelled).
OUT_LEAVES = [
    {"id": "p2m-dbd69f", "alias": "N03", "role": "open", "theorem": "PerturbedWF.eq_2_3",
     "url": "https://prove2.me/theorems/dbd69f70-c8c7-4b16-b27d-a8ea3d7ac435"},
    {"id": "p2m-3ad60f", "alias": "C07", "role": "calibration",
     "theorem": "WilliamsonShmoys.planar_drawing_maximal_supergraph__p2m_97829890_428d_4657_a899_f7e200a68a7c_a4",
     "url": "https://prove2.me/theorems/3ad60fc3-1bed-4725-aaf6-264d650d407f"},
    {"id": "p2m-f181df", "alias": "N05", "role": "open", "theorem": "NestedSeatAlloc.IntPolicy.expRevenue_one_right_derivative",
     "url": "https://prove2.me/theorems/f181dfe1-72dd-485a-90a4-331ac8998977"},
]
REJUDGED = "try 1: our check failed first (fixed), re-judged: disproved"


def _out_tasks():
    """The three leaves' tasks with their states, outcomes, counts and relations as GET /v1/tasks gave them."""
    t = lambda id_, alias, leaf, role, state, outline="1", **kw: _ptask(f"t98-{leaf}-{id_}", "t98", alias, leaf, role, state, outline, **kw)
    n, c, f = "p2m-dbd69f", "p2m-3ad60f", "p2m-f181df"
    s1, s2 = f"t98-{n}-s1", f"t98-{n}-s2"
    return [
        t("s1", "N03", n, "outline", "done", outcome="outline", steps=59, model_min=27.0, prompt_tokens=49574,
          cached_tokens=2476007, completion_tokens=56678, tokens=106252, started_at="2026-11-15T09:57:00Z", finished_at="2026-11-15T10:36:37Z"),
        t("s1-h02", "N03", n, "hole", "done", hole=2, parent=s1, outcome="check_error", steps=19, model_min=7.0,
          prompt_tokens=24950, cached_tokens=346971, completion_tokens=14304, tokens=39254, hole_id="h-3ad4181432a9",
          started_at="2026-11-15T10:45:06Z", finished_at="2026-11-15T10:57:33Z"),
        t("s1-h02-a2", "N03", n, "hole", "cancelled", hole=2, try_=2, parent=s1, retry_of=f"{s1}-h02", hole_id="h-3ad4181432a9",
          finished_at="2026-11-15T11:00:43Z"),
        t("s1-rest", "N03", n, "rest", "cancelled", parent=s1, started_at="2026-11-15T10:57:44Z", finished_at="2026-11-15T11:15:41Z"),
        t("s2", "N03", n, "outline", "done", "2", outcome="outline", replaces=s1, steps=28, model_min=12.8, prompt_tokens=20614,
          cached_tokens=1017441, completion_tokens=29579, tokens=50193, started_at="2026-11-15T11:26:26Z", finished_at="2026-11-15T12:02:35Z"),
        t("s2-h01", "N03", n, "hole", "leased", "2", hole=1, parent=s2, hole_id="h-64bc841c37be", started_at="2026-11-15T12:02:53Z",
          live={"requests": 14, "prompt_tokens": 323843, "cached_tokens": 305523, "completion_tokens": 5681, "model_s": 106.2,
                "updated_at": "2026-11-15T12:11:06Z"}),
        t("s2-h03", "N03", n, "hole", "queued", "2", hole=3, parent=s2, hole_id="h-cac3ab8ef3b6"),
        t("s2-h04", "N03", n, "hole", "queued", "2", hole=4, parent=s2, hole_id="h-b308af8d430c"),
        t("s2-rest", "N03", n, "rest", "queued", "2", parent=s2),
        t("s1", "C07", c, "outline", "done", outcome="outline", steps=19, model_min=6.6, prompt_tokens=32651, cached_tokens=385762,
          completion_tokens=21944, tokens=54595, started_at="2026-11-15T09:12:22Z", finished_at="2026-11-15T09:49:47Z"),
        t("s1-h02", "C07", c, "hole", "done", hole=2, parent=f"t98-{c}-s1", outcome="proved", steps=6, model_min=1.7,
          prompt_tokens=11460, cached_tokens=71893, completion_tokens=2754, tokens=14214, hole_id="h-08fd942211ba",
          started_at="2026-11-15T09:50:00Z", finished_at="2026-11-15T09:55:38Z"),
        t("s1-asm", "C07", c, "assembly", "done", parent=f"t98-{c}-s1", needs=[f"t98-{c}-s1-h02"], outcome="proved", steps=0,
          model_min=0, prompt_tokens=0, cached_tokens=0, completion_tokens=0, tokens=0, started_at="2026-11-15T09:55:50Z",
          finished_at="2026-11-15T09:56:57Z"),
        t("s1", "N05", f, "outline", "done", outcome="proved", steps=11, model_min=2.9, prompt_tokens=22119, cached_tokens=212163,
          completion_tokens=6854, tokens=28973, started_at="2026-11-15T10:36:56Z", finished_at="2026-11-15T10:44:59Z"),
        t("s2", "N05", f, "outline", "cancelled", "2", replaces=f"t98-{f}-s1", finished_at="2026-11-15T10:49:45Z"),
    ]


def _outline(li, gen):
    return li.locator(f"[data-leaf-plan] .p2m-outline[data-outline='{gen}']")


def _n03_run(pages, site, records, tasks, width=None):
    """Trial 98's run of N03 on a leaf's page (N03 moved onto SPARE_LEAF: its own page is its accepted proof's), drawn
    from the gateway's tasks: every outline and hole comes from the tasks."""
    page = _leaf_page(pages, site, records, "t98", OUT_LEAVES, tasks, SPARE_LEAF, move={"p2m-dbd69f": SPARE_LEAF}, width=width)
    return page, page.locator("[data-lf-history] [data-at-run=t98]")


def _holes(o) -> list[tuple[str, str, str, str]]:
    """Each hole's name, state (waiting, working, solved, failed, cancelled; the assembly's own), text and tooltip."""
    return [(h.locator(".p2m-hname").inner_text(), h.get_attribute("data-hole-state"), h.locator(".p2m-htext").inner_text(),
             h.get_attribute("title") or "") for h in o.locator("li[data-hole]").all()]


def _fits(page, sel, width):
    for el in page.locator(sel).all():
        b = el.bounding_box()
        assert b and b["x"] >= 0 and b["x"] + b["width"] <= width, f"{sel} on a phone: {b}"
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"


@pytest.mark.parametrize("theme", ("dark", "light"))
def test_a_leafs_page_shows_each_outline_and_hole_in_words(pages, site, records, theme):
    """On a leaf's page, at 390 px in both themes: its outlines newest first, each with its state and the outline task's
    steps and minutes, one row per hole, a running try's live steps in its row, and its tasks below, open while the
    attempt is going on; the page fits the phone."""
    page, run = _n03_run(pages, site, records, _out_tasks(), width=390)
    page.evaluate("t => { document.documentElement.dataset.theme = t }", theme)
    expect(run.locator(".at-end")).to_have_text("Running: outline 2, hole 1")
    assert [o.get_attribute("data-outline") for o in run.locator(".p2m-outline").all()] == ["2", "1"], "newest outline first"
    o2, o1 = _outline(run, 2), _outline(run, 1)
    expect(o2).to_have_attribute("data-outline-state", "in_progress")
    expect(o2.locator("[data-outline-text]")).to_have_text("in progress")
    expect(o2.locator("[data-outline-cost]")).to_have_text("written in 28 steps · 30,000 output tokens")
    expect(o2.locator("li[data-hole='1'] .p2m-htext")).to_have_text("Working (try 1, 14 steps so far)")
    expect(o2.locator("li[data-hole='3'] .p2m-htext")).to_have_text("Working (queued)")
    expect(o1.locator("[data-outline-cost]")).to_have_text("written in 59 steps · 57,000 output tokens")
    assert "check_error" not in run.inner_text()
    # every task under the outlines, open while the attempt is going on
    table = run.locator("details[data-leaf-tasks=N03]")
    expect(table).to_have_attribute("open", "")
    expect(table.locator("summary")).to_have_text("Tasks (9), in the order they finished")
    expect(table.locator("tbody tr")).to_have_count(9)
    for sel in ("[data-at-run] .p2m-ohead", "[data-at-run] .p2m-holes li", "[data-at-run] .at-line", "[data-at-run] details[data-leaf-tasks] tbody tr"):
        _fits(page, sel, 390)


def test_the_outlines_come_from_the_tasks(pages, site, data, records):
    """"Working on now" from the trial's campaign and a leaf's page: the outlines come from the tasks, a hole number without a task of its own waits, "not known yet" in its tooltip (nothing is
    guessed), the false hole is not claimed (the task list only knows our check's failure: the hole failed for that), and
    the reuse leaf's imported theorem comes from the build when it knows the leaf, else the line says a proved theorem."""
    reuse = _result("t98", "p2m-f181df", "N05", "reuse", "accepted", "2026-11-15T10:50:29Z", "2026-11-15T10:51:45Z", OUT_LEAVES[2]["url"])
    page = _page(pages, **_trial(records, "t98", OUT_LEAVES, _out_tasks(), results=[reuse], alone=True))
    page.goto(site + PAGE)
    box = page.locator("[data-p2m-now][data-source=live][data-trial=t98]")
    expect(box).to_be_visible()
    expect(box.locator("[data-current-leaf=N03] .state")).to_have_text("Running: outline 2, hole 1")
    reused = next((s["reuses"]["theorem"] for s in data["submissions"] if s["theorem"] == OUT_LEAVES[2]["theorem"] and s.get("reuses")),
                  "a theorem already proved on prove2me")
    expect(box.locator("[data-current-leaf=N05] .state")).to_have_text(f"Closed by reuse: imports {reused}")
    # N03's outlines and holes, on its page
    page, n03 = _n03_run(pages, site, records, _out_tasks())
    expect(n03.locator(".at-end")).to_have_text("Running: outline 2, hole 1")
    o1 = _outline(n03, 1)
    expect(o1).to_have_attribute("data-outline-state", "abandoned")
    expect(o1.locator("li[data-hole='2'] .p2m-htext")).to_have_text("Failed: our check failed")
    expect(o1.locator("li[data-hole='2']")).to_have_attribute(
        "title", "try 1: our check failed; try 2 not tried (outline abandoned); a new outline is being made")
    expect(_outline(n03, 2).locator("li[data-hole='2'] .p2m-htext")).to_have_text("Waiting")
    expect(_outline(n03, 2).locator("li[data-hole='2']")).to_have_attribute("title", "not known yet")


def test_every_hole_waits_works_or_is_solved_the_detail_in_a_tooltip(pages, site, data, records):
    """From 2026-11-25 every task of an outline carries the label `hole_states` (set by the prove2me runner): every
    hole shows, the ones after the last hole task too, each Waiting, Working or Solved (or Failed, Cancelled); why it
    waits and how it was solved only in its tooltip (trial 11's p2m-dabfa9: holes held back behind the riskiest one had been shown as
    "closed before the hole tasks, or left in place", hole 4 not at all). On the leaf's page, at 390 px."""
    states = "1=task 2=prepass:simp 3=task 4=task 5=inplace 6=wait:1"
    tasks = [{**x, "labels": {**x["labels"], "hole_states": states}} if x["id"].startswith("t98-p2m-dbd69f-s2-") else x
             for x in _out_tasks()]
    page, n03 = _n03_run(pages, site, records, tasks, width=390)
    o2 = _outline(n03, 2)
    expect(o2).to_have_attribute("data-outline-state", "in_progress")
    expect(o2.locator("li[data-hole='6']")).to_be_visible()
    assert _holes(o2) == [("Hole 1", "working", "Working (try 1, 14 steps so far)", ""),
                          ("Hole 2", "solved", "Solved", "solved automatically: simp"),
                          ("Hole 3", "working", "Working (queued)", ""), ("Hole 4", "working", "Working (queued)", ""),
                          ("Hole 5", "working", "Working (queued)", "in place"),
                          ("Hole 6", "waiting", "Waiting", "starts when hole 1 is done")], _holes(o2)
    assert "starts when" not in o2.inner_text(), "the reason is in the tooltip only"
    assert page.evaluate("document.documentElement.scrollWidth") <= 390, "the page scrolls sideways"


def _n03_finished(asm_state="done", asm_outcome="proved"):
    """N03 as trial 6 ended it: outline 2's holes 1, 3 and 4 proved as lemmas, hole 2 left in place and filled in by
    the in-place task (`rest_done`: that task never says proved), then the assembly."""
    t = lambda id_, role, state, **kw: _ptask(f"t98-p2m-dbd69f-{id_}", "t98", "N03", "p2m-dbd69f", role, state, "2", **kw)
    s2 = "t98-p2m-dbd69f-s2"
    keep = [x for x in _out_tasks() if not x["id"].startswith(s2)]
    done = dict(started_at="2026-11-15T12:02:53Z", finished_at="2026-11-15T13:00:00Z", steps=20, model_min=5.0)
    tasks = keep + [
        t("s2", "outline", "done", outcome="outline", replaces="t98-p2m-dbd69f-s1", steps=28, model_min=12.8,
          started_at="2026-11-15T11:26:26Z", finished_at="2026-11-15T12:02:35Z"),
        *[t(f"s2-h0{h}", "hole", "done", hole=h, parent=s2, outcome="proved", **done) for h in (1, 3, 4)],
        t("s2-rest", "rest", "done", parent=s2, outcome="rest_done", **{**done, "steps": 118, "model_min": 62.2}),
        t("s2-asm", "assembly", asm_state, parent=s2, outcome=asm_outcome if asm_state == "done" else None,
          needs=[f"{s2}-h01", f"{s2}-h03", f"{s2}-h04", f"{s2}-rest"]),
    ]
    return tasks


@pytest.mark.parametrize("asm_state,asm_outcome,line,outline_state,want", (
    ("done", "proved", "Proved: outline 2 assembled", "proved", ("solved", "Solved", "with the outline")),
    ("queued", None, "Queued: outline 2, the assembly", "in_progress", ("working", "Working (the assembly checks it)", "")),
    ("done", "compile_error", "Not proved: outline 2 ended (the assembly did not check)", "ended",
     ("failed", "Failed: the assembly did not check", "")),
))
def test_a_hole_in_place_is_decided_by_the_assembly(pages, site, records, asm_state, asm_outcome, line, outline_state, want):
    """Trial 6's N03: the in-place task ends `rest_done` (it fills the holes in, the assembly's full check decides), so
    its hole is proved when the assembly is, waits for the assembly before, and failed when the assembly fails;
    never "not proved: rest done" on a proved leaf. In "Working on now"'s line and on the leaf's page (from the tasks:
    the in-place task's row)."""
    tasks = _n03_finished(asm_state, asm_outcome)
    page = _page(pages, **_trial(records, "t98", OUT_LEAVES, tasks, alone=True))
    page.goto(site + PAGE)
    row = page.locator("[data-p2m-now][data-source=live][data-trial=t98] [data-current-leaf=N03]")
    expect(row.locator("[data-leaf-summary]")).to_have_text(line)
    assert "rest done" not in row.inner_text()
    page, n03 = _n03_run(pages, site, records, tasks)
    o2 = _outline(n03, 2)
    expect(o2).to_have_attribute("data-outline-state", outline_state)
    found = _holes(o2)
    assert ("In place", *want) in found, found
    assert all("rest done" not in " ".join(h) for h in found), found


@pytest.mark.parametrize("broken", ["tasks 500", "tasks not a list", "no campaigns"])
def test_working_on_now_keeps_the_build_copy_when_a_source_fails(pages, site, data, broken):
    """When the task list fails or is not what it should be, or there are no campaigns, the build's copy stays as it
    was."""
    live = {"tasks 500": 500, "tasks not a list": {"updated": "2026-11-15T10:21:00Z", "tasks": {}}, "no campaigns": _tasks([])}[broken]
    page = _page(pages, live=live)
    page.goto(site + PAGE)
    box = page.locator("[data-p2m-now]")
    built = box.locator("[data-now-head]").inner_text()
    page.wait_for_timeout(1500)       # every fetch has answered
    expect(box).to_have_attribute("data-source", "build")
    expect(box.locator("[data-now-head]")).to_have_text(built)
    cur = data["current"]
    if cur and cur.get("state") != "preparing":
        expect(box.locator("[data-current-leaf]")).to_have_count(len(cur["leaves"]))
        expect(box.locator("[data-now-asof]")).to_contain_text("copy from the site’s last build")


def test_working_on_now_stays_live_when_only_the_results_fail(pages, site, records):
    """The campaigns and the tasks answer, the results fail: "Working on now" is still the trial campaign's, live."""
    leaves = [dict(l) for l in FIX_LEAVES]
    kw = _trial(records, "t96", leaves, _fix_live(), alone=True)
    page = _page(pages, live=kw["live"], records={"campaigns": kw["records"]["campaigns"], "results": 500})
    page.goto(site + PAGE)
    box = page.locator("[data-p2m-now][data-source=live][data-trial=t96]")
    expect(box).to_be_visible()
    expect(box.locator("[data-current-leaf=X01] [data-leaf-summary]")).to_have_text("Running: outline 1, hole 1")


@pytest.mark.parametrize("width", (1280, 390))
def test_working_on_now_shows_every_trial_not_finished(pages, site, records, width):
    """Bug: trial 10 was posted while trial 9 still ran, and "Working on now" showed trial 10 only.
    Every trial campaign not finished has its own block, oldest first, each with its head, its own text and budget and
    its leaves with their tasks; a leaf both trials list keeps its #leaf- anchor on its first row only. When trial 8
    ends, the next minute's refresh shows trial 9 alone. At 390 px nothing scrolls sideways."""
    rec = _two_open(records)
    t9 = rec["campaigns"]["campaigns"][0]
    t9["text"] = "Trial nine's own text."
    t9["labels"]["budget"] = "one round of 120 steps / 120 min"
    page = _page(pages, width=width, live=rec["tasks"], records={"campaigns": rec["campaigns"], "results": rec["results"]})
    page.clock.install()     # time runs as usual; the end moves it on to the page's minute refresh
    page.goto(site + PAGE)
    now = page.locator("[data-p2m-now][data-source=live][data-trial='t8 t9']")
    expect(now).to_be_visible()
    blocks = now.locator("[data-now-trial]")
    expect(blocks).to_have_count(2)
    assert [b.get_attribute("data-now-trial") for b in blocks.all()] == ["t8", "t9"]
    b8, b9 = now.locator("[data-now-trial=t8]"), now.locator("[data-now-trial=t9]")
    expect(b8.locator("[data-now-head]")).to_have_text("Trial 8, since 16 November 2026")
    expect(b9.locator("[data-now-head]")).to_have_text("Trial 9, since 18 November 2026")
    assert "Trial nine's own text." not in now.inner_text()
    expect(b8.locator("[data-current-leaf]")).to_have_count(6)
    expect(b9.locator("[data-current-leaf]")).to_have_count(6)
    leaf = b8.locator("[data-current-leaf]").first.get_attribute("data-leaf-id")
    expect(page.locator(f"#leaf-{leaf}")).to_have_count(1)
    expect(b8.locator(f"#leaf-{leaf}")).to_have_count(1)
    expect(now.locator("[data-now-asof]")).to_have_text("Live, updated 14:58 UTC.")
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"
    # trial 8 ends: the next refresh shows trial 9 alone
    for c in rec["campaigns"]["campaigns"]:
        if c["id"] == "t8":
            c["status"] = "finished"
    page.unroute("**/v1/projects/prove2me/campaigns?*")
    _serve(page, "**/v1/projects/prove2me/campaigns?*", rec["campaigns"])
    page.clock.run_for(60_000)
    one = page.locator("[data-p2m-now][data-source=live][data-trial=t9]")
    expect(one.locator("[data-now-trial]")).to_have_count(1, timeout=15_000)
    expect(one.locator("[data-now-head]")).to_have_text("Trial 9, since 18 November 2026")
    expect(page.locator(f"[data-now-trial=t9] #leaf-{leaf}")).to_have_count(1)


# ---- the gateway's records: numbers, submissions, trials

def _records_page(pages, records, campaigns=None, results=None, width=None, path=PAGE, site=""):
    page = _page(pages, width=width, live=records["tasks"],
                 records={"campaigns": records["campaigns"] if campaigns is None else campaigns,
                          "results": records["results"] if results is None else results})
    page.goto(site + path)
    return page


def test_the_numbers_submissions_and_trials_come_live_from_the_records(pages, site, data, records):
    """With the gateway's campaigns, results and tasks (as on 2026-11-18): the headline numbers count trials 1 to 5 from
    the build and trial 6 on from the records (8 of 8 accepted, the 2 that close their leaf by reuse included; 8 of 28
    open leaves with an accepted proof, no cell for the reuses; 17 of 54 runs passed our own check); the submissions
    list gains trial 8's (the newest five shown, all of them counted in the line under it); the trials table's rows from
    trial 6 on are live, trial 8 running, tokens computed leading, the All row counting them; each trial's row from
    trial 6 on opens to its generated facts, the campaign's own text as plain text and every leaf, each linking to its
    page; "Working on now" is the newest trial campaign (no data document)."""
    page = _records_page(pages, records, site=site)
    kpis = page.locator("[data-p2m-kpis][data-source=live]")
    expect(kpis).to_be_visible()
    expect(kpis.locator("[data-kpi=accepted] dd")).to_have_text("8")
    expect(kpis.locator("[data-kpi=accepted] dt")).to_have_text("proofs accepted by prove2me, of 8 submitted")
    expect(kpis.locator("[data-kpi=open] dd")).to_have_text("8")
    expect(kpis.locator("[data-kpi=open] dt")).to_have_text("open leaves with an accepted proof, of 28 tried")
    expect(kpis.locator("[data-kpi=reused]")).to_have_count(0)
    expect(kpis).not_to_contain_text("reuse")
    expect(kpis.locator("[data-kpi=runs] dt")).to_have_text("runs that passed our own check, of 54 in trials 1 to 8")
    expect(kpis.locator("[data-kpi=runs] dd")).to_have_text("17")
    expect(page.locator("[data-p2m-small]")).to_contain_text("Small numbers: 8 open leaves with an accepted proof so far.")
    # the headline: the proved theorems page's number, what it is out of, and the way there
    head = page.locator("[data-p2m-headline][data-source=live]")
    expect(head.locator("[data-p2m-hl-n]")).to_have_text("8")
    expect(head).to_contain_text("Lean 4 proofs done by AIs@home with Qwen3.8 27B and accepted by prove2me’s machine check, out of 28 open leaves tried.")
    expect(head.get_by_role("link", name="The proved theorems, and what each cost")).to_have_attribute("href", "/science/prove2me/theorems/")

    subs = page.locator("[data-p2m-submissions][data-source=live] tbody tr")
    expect(subs).to_have_count(5)
    # newest trial first, the newest five (2026-11-29); all of them on the record page
    assert [s.get_attribute("data-submission") for s in subs.all()] == ["N12", "N07", "N10", "N03", "N05"]
    every = page.locator("[data-p2m-subs-all]")
    expect(every).to_have_text("All 8 submissions (8 accepted) →")
    expect(every.locator("a")).to_have_attribute("href", "/science/prove2me/record/#submissions")
    n12 = page.locator("[data-p2m-submissions] tr[data-submission=N12]")
    expect(n12.locator("th a[data-leaf-link]")).to_have_text("p2m-527634")
    expect(n12.locator("th a[data-leaf-link]")).to_have_attribute("href", LEAF_PAGE.format("p2m-527634"))
    expect(n12.get_by_role("link", name="DistLTLSynth.Char.lemma_2_3")).to_have_attribute(
        "href", "https://prove2.me/theorems/527634e2-60a9-4cb8-8ef0-24b370af85f5")
    expect(n12.locator("td[data-label=From]")).to_have_text("Trial 8")
    expect(n12.locator("td[data-label=Verdict]")).to_have_text("Accepted07:22 UTC")

    # the trials: one row each, newest first, a trial's outline probes under it; from trial 6 on live
    table = page.locator("[data-p2m-trials][data-source=live]")
    rows = table.locator("[data-p2m-trial-lists] > [data-trial]")
    assert [r.get_attribute("data-trial") for r in rows.all()] == ["8", "7", "7p", "6", "6p", "5", "4", "3", "2", "1"]
    assert [r.get_attribute("data-source") for r in rows.all()][:6] == ["live", "live", "live", "live", "live", "build"]
    d7 = table.locator("details#trial-7[data-source=live]")
    t7 = d7.locator(":scope > summary")
    expect(t7.locator("[data-cell=dates]")).to_have_text("15–17 Nov")
    expect(t7.locator("[data-cell=scaffold]")).to_have_text("scaffold v8")
    expect(t7.locator("[data-cell=leaves]")).to_have_text("4 leaves run")
    expect(t7.locator("[data-cell=accepted]")).to_have_text("2 proofs accepted")
    expect(t7.locator("[data-cell=per-proof]")).to_have_text("1.5 M output tokens per proof")
    expect(t7.locator("[data-cell=cap]")).to_have_text("cap per leaf: –")      # trial 7's record states none
    # closed, a trial's row from trial 6 on is its summary only (2026-11-29): its facts are drawn when it opens
    expect(d7.locator("[data-trial-facts], [data-trial-numbers], table")).to_have_count(0)
    d8 = table.locator("details#trial-8[data-source=live]")
    expect(d8).to_have_attribute("data-status", "running")
    expect(d8.locator(":scope > summary .tr-name")).to_have_text("Trial 8 running")
    expect(d8.locator(":scope > summary [data-cell=accepted]")).to_have_text("1 proof accepted")
    expect(table.locator("[data-trial='7p']")).to_contain_text("Outline probes to choose its leaves")
    all_ = table.locator("[data-p2m-trials-all]")
    expect(all_.locator("[data-cell=leaves]")).to_have_text("54 leaves run")
    expect(all_.locator("[data-cell=accepted]")).to_have_text("8 proofs accepted")
    # trial 6: its accepted count is the headline's (one run's proof and two leaves closed by reuse), and says which
    # of them had no run, so are not among its leaves
    t6 = table.locator("details#trial-6 > summary")
    expect(t6.locator("[data-cell=leaves]")).to_have_text("2 leaves run")
    expect(t6.locator("[data-cell=accepted]")).to_have_text("3 proofs accepted")
    expect(t6.locator("[data-cell=accepted]")).to_have_attribute(
        "title", "2 of them closed by reusing a theorem already proved on prove2me: no run, so not among the trial’s leaves")
    expect(t7.locator("[data-cell=accepted][title]")).to_have_count(0)
    expect(all_).to_contain_text("Runs that passed our own check: 17 of 54 (calibration 11 of 16, open 6 of 38)")
    assert "Qwen tokens" not in page.locator("[data-p2m-trials]").inner_text()
    # a trial's row opens to its facts and list; so does its address (the theorems page links #trial-N)
    t7.click()
    expect(d7).to_have_attribute("open", "")
    # its output tokens lead, its prompt tokens beside them: together the tokens its four leaves' tasks computed
    out7, prompt7 = (int(d7.locator(f"[data-trial-numbers] [data-cell={c}]").get_attribute(f"data-{c}")) for c in ("output", "prompt"))
    assert out7 + prompt7 == 201793 + 138170 + 270465 + 5776280 and 0 < out7 < prompt7, (out7, prompt7)
    expect(d7.locator("[data-trial-numbers]")).to_contain_text("Output tokens: 3.1 M · prompt tokens: 3.3 M")
    expect(d7.locator("[data-trial-numbers]")).to_contain_text("Runs that passed our own check: 3 of 4 (calibration 1 of 1, open 2 of 3)")
    expect(d7.locator("[data-trial-facts]")).to_have_text(
        "Trial 7 ran from 15 to 17 November 2026 on scaffold v8: 4 leaves (1 calibration, 3 open), 3 of 4 runs proved; prove2me accepted 2 proofs from it.")
    expect(d7.locator("[data-trial-text] p").first).to_contain_text("Scaffold v8: v7 with what trial 6 taught.")
    expect(d7.locator("tr[data-leaf=N10]")).to_have_attribute("data-outcome", "proved")
    page.evaluate("location.hash = '#trial-6'")
    expect(table.locator("details#trial-6")).to_have_attribute("open", "")
    expect(table.locator("details#trial-6 [data-trial-facts]")).to_contain_text("Trial 6 ")
    # a trial's list: a row per leaf, its id linking to its page; the outlines and tasks are on that page
    d8.locator(":scope > summary").click()
    expect(d8.locator("tr[data-leaf=N13] th a[data-leaf-link]")).to_have_attribute("href", LEAF_PAGE.format("p2m-03d4b4"))
    expect(d8.locator("[data-trial-leaf], [data-leaf-plan], details[data-leaf-tasks]")).to_have_count(0)

    now = page.locator("[data-p2m-now][data-source=live][data-trial=t8]")
    expect(now.locator("[data-now-head]")).to_have_text("Trial 8, since 16 November 2026")
    expect(now.locator("[data-current-leaf]")).to_have_count(6)
    # a leaf still going says in the trial's list what "Working on now" says of it, under its line, a line each: the
    # holes solved of its newest outline (none before an outline has holes) and the output tokens so far. The row says
    # its output tokens once: the tokens' column keeps the prompt tokens. One with every open task waiting reads
    # "Queued"; a finished leaf's cells are as they were
    going = {"N14": ("Running", "Running: outline 1, hole 2", ["0 of 3 holes solved", "283,000 output tokens so far"]),
             "N13": ("Running", "Running: outline 2 (being written)", ["1.1 M output tokens so far"]),
             "N11": ("Queued", "Queued: outline 2, holes 1, 2, 3, 4, 5, 6 and 7", ["0 of 7 holes solved", "884,000 output tokens so far"])}
    for alias, (word, line, nums) in going.items():
        tr = d8.locator(f"tr[data-leaf={alias}][data-outcome=running]")
        cell = tr.locator("td[data-cell=result]")
        expect(cell).to_have_text(word + line + "".join(nums))
        expect(cell.locator("[data-leaf-line]")).to_have_text(line)
        expect(cell.locator("[data-leaf-now]")).to_have_text(nums)
        expect(tr.locator("td[data-cell=tokens]")).to_have_text(re.compile(r"^[\d,.]+( M)? prompt$"))
        assert tr.inner_text().count("output tokens") == 1, tr.inner_text()
        row = now.locator(f"[data-current-leaf={alias}]")
        # the same figures in the leaf's row of "Working on now" (its table's head says the words once; they stay for
        # a screen reader)
        for sel in ("[data-now-holes]", "[data-now-output]"):
            assert cell.locator(sel).all_text_contents() == row.locator(sel).all_text_contents(), (alias, sel)
    expect(d8.locator("tr[data-leaf=N13] [data-now-holes]")).to_have_count(0)
    n12 = d8.locator("tr[data-leaf=N12]")
    expect(n12.locator("td[data-cell=result]")).to_have_text("ProvedProved: outline 1 assembled")
    expect(n12.locator("td[data-cell=tokens]")).to_have_text(re.compile(r"^652,000[\d,.]+( M)? prompt$"))
    expect(n12.locator("[data-leaf-now], [data-now-output]")).to_have_count(0)
    expect(d7.locator("[data-leaf-now], [data-now-output]")).to_have_count(0)
    expect(d8.locator("[data-trial-over]")).to_have_count(0)
    assert d8.locator("table.p2m-leaves thead th").all_text_contents() == ["Leaf", "Theorem", "Kind", "Result", "Tasks", "Output tokens"]
    expect(now.locator("[data-now-asof]")).to_have_text("Live, updated 14:58 UTC.")
    # every task: trial 8's cancelled try says why
    page.locator("[data-p2m-alltasks] > summary").click()
    row = page.locator("[data-p2m-alltasks] tr[data-task-id='t8-p2m-03d4b4-s1-h02-a2']")
    expect(row.locator("[data-cell=result]")).to_have_text("Cancelled: outline abandoned after hole 1 failed")
    # the wording fix (2026-11-18), on the leaf's page from the same records: trial 8's p2m-03d4b4, outline 1's second
    # tries cancelled when the outline was abandoned
    page.goto(site + LEAF_PAGE.format("p2m-03d4b4"))
    run = page.locator("[data-lf-history][data-source=live] [data-at-run=t8]")
    n13 = run.locator("[data-leaf-plan=N13] .p2m-outline[data-outline='1']")
    expect(n13.locator("li[data-hole='2'] .p2m-htext")).to_have_text("Cancelled")
    expect(n13.locator("li[data-hole='2']")).to_have_attribute(
        "title", re.compile(r"^try 1: a sorry left; try 2 cancelled: outline abandoned after hole 1 failed"))
    assert "closed by another task" not in run.inner_text()


def test_a_campaigns_text_is_plain_text(pages, site, records):
    """The campaign's closing text (the project's words) is plain text: paragraphs, nothing as markup or a link."""
    camps = json.loads(json.dumps(records["campaigns"]))
    for c in camps["campaigns"]:
        if c["id"] == "t7":
            c["text"] = "First paragraph.\n\n<img src=x onerror=alert(1)> and [a link](https://example.org) *not em* `not code`"
    page = _records_page(pages, records, campaigns=camps, site=site)
    page.locator("details#trial-7[data-source=live] > summary").click()     # its facts and text are drawn when it opens
    text = page.locator("details#trial-7[data-source=live] [data-trial-text]")
    expect(text.locator("p")).to_have_count(2)
    expect(text.locator("p").nth(1)).to_have_text("<img src=x onerror=alert(1)> and [a link](https://example.org) *not em* `not code`")
    expect(text.locator("img, a, em, code")).to_have_count(0)


@pytest.mark.parametrize("broken", ["campaigns", "results", "campaigns not a list"])
def test_the_numbers_stay_the_builds_when_the_records_fail(pages, site, data, records, broken):
    """When the campaigns or the results fail (the tasks answer), the headline numbers, the submissions, the trials
    table and every leaf stay the build's (the records at the build: 8 accepted of 8, 2 of them by reuse, 17 runs passed
    our own check); the task table
    still takes the tasks."""
    kw = {"campaigns": 500} if broken == "campaigns" else {"results": 500} if broken == "results" else {"campaigns": {"campaigns": {}}}
    page = _records_page(pages, records, site=site, **kw)
    page.wait_for_timeout(1500)
    kpis = page.locator("[data-p2m-kpis]")
    expect(kpis).to_have_attribute("data-source", "build")
    expect(kpis.locator("[data-kpi=accepted] dd")).to_have_text("8")
    expect(kpis.locator("[data-kpi=runs] dd")).to_have_text("17")
    expect(page.locator("[data-p2m-trials]")).to_have_attribute("data-source", "build")
    expect(page.locator("[data-p2m-scorecard]")).to_have_attribute("data-source", "build")
    expect(page.locator("[data-p2m-submissions]")).to_have_attribute("data-source", "build")
    expect(page.locator("[data-p2m-submissions] tbody tr")).to_have_count(min(5, len(records["results"]["results"])))
    expect(page.locator("[data-p2m-subs-all]")).to_contain_text(f"All {len(records['results']['results'])} submissions")
    expect(page.locator("[data-p2m-headline]")).to_have_attribute("data-source", "build")
    page.locator("[data-p2m-alltasks] > summary").click()
    expect(page.locator("[data-p2m-alltasks] tr[data-task-id='t8-p2m-03d4b4-s1-h02-a2']")).to_have_attribute("data-source", "live")


def test_without_javascript_the_page_is_the_builds(pages, site, data, records):
    """No JavaScript: the numbers, submissions (the newest five, and the line for all of them), trials, leaves and
    "Working on now" as the records were at the build (trials 1 to 5 the frozen data's), with tokens computed in the
    tables; nothing to push by hand. The record page has every submission and what the page leaves closed."""
    page = pages(js=False)
    page.goto(site + PAGE)
    expect(page.locator("[data-p2m-kpis] [data-kpi=accepted] dd")).to_have_text("8")
    expect(page.locator("[data-p2m-kpis] [data-kpi=open] dt")).to_have_text("open leaves with an accepted proof, of 28 tried")
    expect(page.locator("[data-p2m-headline] [data-p2m-hl-n]")).to_have_text("8")
    rows = page.locator("[data-p2m-trials] [data-p2m-trial-lists] > [data-trial]")
    assert [r.get_attribute("data-trial") for r in rows.all()] == ["8", "7", "7p", "6", "6p", "5", "4", "3", "2", "1"]
    expect(page.locator("[data-p2m-trials] .p2m-thead")).to_have_text("TrialDatesScaffoldCap per leafLeaves runProofs acceptedOutput tokens per proof")
    expect(page.locator("details#trial-3 [data-trial-numbers] [data-cell=output]")).to_have_count(1)
    for n in range(1, 9):
        expect(page.locator(f"details#trial-{n}")).to_have_count(1)
    expect(page.locator("[data-p2m-submissions] tbody tr")).to_have_count(5)
    assert [s.get_attribute("data-submission") for s in page.locator("[data-p2m-submissions] tbody tr").all()][:2] == ["N12", "N07"]
    expect(page.locator("[data-p2m-subs-all]")).to_have_text("All 8 submissions (8 accepted) →")
    now = page.locator("[data-p2m-now][data-source=build][data-trial=t8]")
    expect(now.locator("[data-now-head]")).to_have_text("Trial 8, since 16 November 2026")
    expect(now.locator("[data-current-leaf]")).to_have_count(6)
    # what starts closed is not in the page (2026-11-28): each closed part links its place on the record page, which
    # has it all as of the build
    t8 = page.locator("details#trial-8")
    expect(t8.locator("table, [data-trial-leaf], [data-trial-facts]")).to_have_count(0)
    expect(t8.locator("a[data-p2m-record-link=trial]")).to_have_attribute("href", "/science/prove2me/record/#trial-8")
    expect(now.locator(".p2m-holes, [data-leaf-tasks]")).to_have_count(0)
    expect(page.locator("[data-p2m-alltasks] tr, [data-p2m-leaf-table]")).to_have_count(0)
    lst = page.locator("details[data-p2m-list]")
    lst.locator("summary").click()
    lst.locator("a[data-p2m-record-link=leaves]").click()
    expect(page).to_have_url(re.compile(r"/science/prove2me/record/#leaves$"))
    expect(page.locator("[data-p2m-leaf-table] tr[data-leaf-id=p2m-527634]")).to_have_attribute("data-outcome", "accepted")
    expect(page.locator("details#trial-8[open] tr[data-leaf=N12]")).to_have_count(1)
    expect(page.locator("details#trial-3[open] table.p2m-leaves tbody tr").first).to_be_visible()
    expect(page.locator("[data-p2m-alltasks] tr[data-task-id='t8-p2m-03d4b4-s1-h02-a2']")).to_have_count(1)
    expect(page.locator("[data-p2m-now] [data-now-trial=t8] .p2m-holes").first).to_be_attached()
    subs = page.locator("#submissions ~ * [data-p2m-submissions] tbody tr")
    expect(subs).to_have_count(len(records["results"]["results"]))
    assert [s.get_attribute("data-submission") for s in subs.all()] == ["N12", "N07", "N10", "N03", "N05", "N02", "F01", "O04"]


# ---- the sections drawn when they open (2026-11-28: they were 1.9 MB of a 2.4 MB page, all of it closed)

_OPEN_ALL = """() => document.querySelectorAll('details[data-p2m-trial], details[data-p2m-list], details[data-p2m-alltasks]')
    .forEach((d) => { d.open = true; })"""
# Each trial's facts and leaf rows, every leaf's row, every task's row and each leaf's line in "Working on now": their
# ids and their cells' text. (The prove2me page leaves each leaf's outlines and tasks to its own page since 2026-11-29;
# the record page still has them under each trial and in "Working on now": `plans` counts them.)
_ROWS = """() => {
    const txt = (e) => (e?.textContent ?? '').replace(/\\s+/g, ' ').trim();
    const q = (sel) => [...document.querySelectorAll(sel)];
    const cells = (r) => [...r.children].map(txt);
    return {
        trials: Object.fromEntries(q('[data-p2m-trial-lists] > details[data-p2m-trial]').map((d) => [d.dataset.p2mTrial, [
            txt(d.querySelector('[data-trial-facts]')),
            ...[...d.querySelectorAll('table.p2m-leaves tbody tr')].map((r) => [r.dataset.leaf, r.dataset.outcome, ...cells(r)]),
        ]])),
        leaves: q('[data-p2m-leaf-table] tbody tr').map((r) => [r.dataset.leafId, r.dataset.outcome, ...cells(r)]),
        tasks: q('[data-p2m-alltasks] tbody tr').map((r) => [r.dataset.taskId, r.dataset.show, ...cells(r)]),
        now: q('[data-p2m-now] [data-current-leaf]').map((li) => [li.dataset.currentLeaf, li.dataset.leafId, li.dataset.state, txt(li.querySelector('[data-leaf-summary]'))]),
        plans: q('[data-trial-leaf], [data-leaf-plan], details[data-leaf-tasks]').length,
    };
}"""


def _drawn(page):
    """Open every closed section and wait until each is drawn."""
    page.evaluate(_OPEN_ALL)
    expect(page.locator(".p2m-lazy:not([data-lazy-state=done])")).to_have_count(0, timeout=15_000)
    return page.evaluate(_ROWS)


@pytest.mark.parametrize("source", ("live", "build"))
def test_an_opened_section_draws_the_rows_the_build_drew(pages, site, records, source):
    """Opened, each trial's facts and list, every leaf and every task have the same rows, cell for cell, as the build
    draws them on the record page (the renderers the page drew them with in its HTML before), and "Working on now" the
    same leaves in the same states: from the gateway's records (here the same as the build's), and from the build's copy
    (record.json) when the gateway does not answer. The record page has each leaf's outlines and tasks too; the
    prove2me page none (they are on each leaf's page)."""
    if source == "live":
        page = _records_page(pages, records, site=site)
        expect(page.locator("[data-p2m-trials][data-source=live]")).to_be_attached()
        expect(page.locator("[data-p2m-now][data-source=live]")).to_be_attached()
    else:
        page = _page(pages)
        page.goto(site + PAGE)
        expect(page.locator("html[data-p2m-read]")).to_be_attached()
        expect(page.locator("[data-p2m-trials]")).to_have_attribute("data-source", "build")
    got = _drawn(page)
    page.goto(site + "/science/prove2me/record/")
    want = page.evaluate(_ROWS)
    assert sorted(got["trials"]) == sorted(want["trials"]) == [str(n) for n in range(1, 9)]
    for n, rows in want["trials"].items():
        assert rows and got["trials"][n] == rows, f"trial {n}"
    assert len(want["leaves"]) > 20 and got["leaves"] == want["leaves"]
    assert len(want["tasks"]) > 100 and got["tasks"] == want["tasks"]
    assert len(want["now"]) == 6 and got["now"] == want["now"]
    assert got["plans"] == 0 and want["plans"] > 0, (got["plans"], want["plans"])


def test_a_closed_section_is_drawn_once_opened_and_stays_live(pages, site, records):
    """A closed trial has no list; opened, "Loading…" holds its place for one line until its data is there, then the
    list. An open trial's list is drawn again with each minute's read (the closed ones are not); every leaf too."""
    rec = json.loads(json.dumps(records))
    page = _page(pages, live=rec["tasks"], records={"campaigns": rec["campaigns"], "results": rec["results"]})
    held = []
    page.route("**/science/prove2me/record.json", lambda r: held.append(r))
    page.clock.install()
    page.goto(site + PAGE)
    expect(page.locator("[data-p2m-trials][data-source=live]")).to_be_attached()
    d3 = page.locator("details#trial-3")
    d3.locator(":scope > summary").click()
    slot = d3.locator(".p2m-lazy")
    expect(slot).to_have_attribute("aria-busy", "true")
    expect(slot.get_by_role("status")).to_have_text("Loading…")
    assert slot.bounding_box()["height"] < 60
    expect(d3.locator(":scope > summary")).to_be_focused()
    page.wait_for_timeout(200)
    for r in held:
        r.continue_()
    page.unroute("**/science/prove2me/record.json")
    expect(d3.locator("table.p2m-leaves tbody tr").first).to_be_visible()
    expect(slot).not_to_have_attribute("aria-busy", "true")
    # trial 7 open, trial 6 closed: the next read draws 7's list again, with its new leaf line; 6 stays undrawn
    page.locator("details#trial-7 > summary").click()
    expect(page.locator("details#trial-7 tr[data-leaf=N10]")).to_have_attribute("data-outcome", "proved")
    page.locator("details[data-p2m-list] > summary").click()
    row = page.locator("[data-p2m-leaf-table] tr[data-leaf-id=p2m-527634]")
    expect(row).to_have_attribute("data-outcome", "accepted")
    for r in rec["results"]["results"]:
        if r["item"] == "p2m-527634":
            r["state"] = "pending"
    page.unroute("**/v1/projects/prove2me/results?*")
    _serve(page, "**/v1/projects/prove2me/results?*", rec["results"])
    page.clock.run_for(60_000)
    expect(row).to_have_attribute("data-outcome", "proved", timeout=15_000)
    expect(page.locator("details#trial-7[open] tr[data-leaf=N10]")).to_have_count(1)
    expect(page.locator("details#trial-6 table")).to_have_count(0)


def test_an_address_opens_and_draws_its_section(pages, site, records):
    """#trial-N opens that trial and draws its list (trials 1 to 5 from the build's copy, the later ones from the
    records, or the build's copy when they do not answer), the reader's focus on its row; #leaf-<id> opens that leaf's
    line in "Working on now", marked and its link focused (its outlines are on its page, the link's target);
    #p2m-task-<id> opens every task at that task."""
    for n, recs in (("3", None), ("8", records), ("8", None)):
        page = _records_page(pages, records, site=site, path=f"{PAGE}#trial-{n}") if recs else _page(pages)
        if not recs:
            page.goto(f"{site}{PAGE}#trial-{n}")
        d = page.locator(f"details#trial-{n}")
        expect(d).to_have_attribute("open", "")
        expect(d.locator("table.p2m-leaves tbody tr").first).to_be_visible()
        # the reader's focus is on its row (to_be_focused also needs the window to have it, which a new page may not)
        assert page.evaluate("document.activeElement?.matches('details > summary') && document.activeElement.parentElement.id") == f"trial-{n}"
    page = _records_page(pages, records, site=site)
    leaf = page.locator("[data-p2m-now] [data-current-leaf]").first.get_attribute("data-leaf-id")
    page.goto(f"{site}{PAGE}#leaf-{leaf}")
    li = page.locator(f"[data-p2m-now][data-source=live] #leaf-{leaf}")
    expect(li).to_have_class(re.compile(r"\btarget\b"))
    expect(li.locator("a[data-leaf-link]")).to_have_attribute("href", LEAF_PAGE.format(leaf))
    page.wait_for_function("id => document.activeElement?.matches('a[data-leaf-link]') && document.activeElement.closest('tr')?.id === `leaf-${id}`", arg=leaf)
    task = "t8-p2m-03d4b4-s1-h02-a2"
    page.goto(f"{site}{PAGE}#p2m-task-{task}")
    expect(page.locator("details[data-p2m-alltasks]")).to_have_attribute("open", "")
    expect(page.locator(f"#p2m-task-{task}")).to_be_in_viewport()


def test_a_leaf_line_links_the_leafs_own_page(pages, site, records):
    """Every leaf's id in "Working on now" and in a trial's opened list links the leaf's own page (2026-11-29): its
    status in plain words, and its attempts oldest first, each linking its trial on the prove2me page and with its
    outlines, holes and tasks; kept out of search engines (noindex) while prove2me has not accepted a proof of it. With the gateway's
    records, and as built without JavaScript."""
    page = _records_page(pages, records, site=site)
    link = page.locator("[data-p2m-now][data-source=live] [data-current-leaf=N13] a[data-leaf-link]")
    expect(link).to_have_text("p2m-03d4b4")
    link.click()
    expect(page).to_have_url(re.compile(r"/science/prove2me/theorems/p2m-03d4b4/$"))
    expect(page.locator("head meta[name=robots]")).to_have_attribute("content", "noindex")
    status = page.locator("[data-lf-status][data-source=live]")
    expect(status).to_have_text(re.compile(r"^Being worked on now in trial 8 · 1st attempt · 1\.1 M output tokens so far$", re.I))
    expect(status.locator("[data-lf-state]")).to_have_attribute("data-lf-state", "running")
    run = page.locator("[data-lf-history][data-source=live] [data-at-run]")
    expect(run).to_have_count(1)
    expect(run).to_have_attribute("data-at-run", "t8")
    expect(run.locator("h3 a")).to_have_attribute("href", "/science/prove2me/#trial-8")
    expect(run.locator("[data-leaf-plan=N13] .p2m-outline").first).to_be_visible()
    expect(run.locator("details[data-leaf-tasks=N13]")).to_have_count(1)
    # from a trial's opened list: trial 7's p2m-115f6c, not proved there
    page.go_back()
    d7 = page.locator("details#trial-7[data-source=live]")
    d7.locator(":scope > summary").click()
    d7.locator("tr[data-leaf-id=p2m-115f6c] a[data-leaf-link]").click()
    expect(page).to_have_url(re.compile(r"/science/prove2me/theorems/p2m-115f6c/$"))
    expect(page.locator("[data-lf-status][data-source=live] [data-lf-state]")).to_have_text(re.compile("^Not proved yet$", re.I))
    expect(page.locator("[data-lf-history] [data-at-run=t7]")).to_have_attribute("data-state", "not_proved")
    expect(page.locator("head meta[name=robots]")).to_have_attribute("content", "noindex")
    # without JavaScript, the build's copy of the same
    still = pages(False)
    still.goto(site + LEAF_PAGE.format("p2m-03d4b4"))
    expect(still.locator("[data-lf-status][data-source=build]")).to_contain_text(re.compile("Being worked on now in trial 8", re.I))
    expect(still.locator("[data-lf-history] [data-at-run=t8] [data-leaf-plan] .p2m-outline").first).to_be_visible()
    expect(still.locator("head meta[name=robots]")).to_have_attribute("content", "noindex")


def test_the_build_copy_is_labelled_until_the_first_read(pages, site, records):
    """Until the page's first read of the gateway has run (it starts as the page loads), the status block and "Working
    on now" say they are the build's copy, updating, in place of their own time line (the same one line: nothing
    moves), dimmed, and no trial is marked running; then the live lines. When the gateway does not answer, the
    build's own lines say what they are."""
    page = _page(pages, live=records["tasks"], records={"campaigns": records["campaigns"], "results": records["results"]})
    held = []
    page.route("**/v1/tasks?*", lambda r: held.append(r))
    page.goto(site + PAGE)
    st, now = page.locator("[data-p2m-status]"), page.locator("[data-p2m-now]")
    for box in (st, now):
        expect(box.locator("[data-p2m-pending]")).to_be_visible()
        # the build was on another day than today: the label names it
        expect(box.locator("[data-p2m-pending]")).to_have_text(re.compile(r"^As of the last build, 18 November, \d\d:\d\d UTC · updating…$"), use_inner_text=True)
    expect(st.locator("[data-st=updated]")).to_be_hidden()
    expect(now.locator("[data-now-asof]")).to_be_hidden()
    expect(page.locator("[data-p2m-trials] .tr-run").first).to_be_hidden()
    assert float(st.locator("[data-st=head]").evaluate("e => getComputedStyle(e).opacity")) < 1
    heights = (st.bounding_box()["height"], now.bounding_box()["height"])
    assert held, "the first read starts as the page loads"
    body = json.dumps(records["tasks"])
    for r in held:
        r.fulfill(status=200, content_type="application/json", body=body)
    page.unroute("**/v1/tasks?*")
    _serve(page, "**/v1/tasks?*", records["tasks"])
    expect(page.locator("html[data-p2m-read]")).to_be_attached()
    expect(st).to_have_attribute("data-source", "live")
    for box in (st, now):
        expect(box.locator("[data-p2m-pending]")).to_be_hidden()
    expect(st.locator("[data-st=updated]")).to_have_text(re.compile(r"^(Live from the gateway|Updated )"))   # the fixture is days old
    expect(now.locator("[data-now-asof]")).to_have_text("Live, updated 14:58 UTC.")
    expect(page.locator("[data-p2m-trials] .tr-run").first).to_be_visible()
    assert abs(st.bounding_box()["height"] - heights[0]) < 2 and abs(now.bounding_box()["height"] - heights[1]) < 2, "the blocks moved"
    # the gateway does not answer: the build's own lines, no "updating…"
    page = _page(pages)
    page.goto(site + PAGE)
    expect(page.locator("html[data-p2m-read]")).to_be_attached()
    expect(page.locator("[data-p2m-pending]:visible")).to_have_count(0)
    expect(page.locator("[data-p2m-status] [data-st=updated]")).to_contain_text("site’s last build")
    expect(page.locator("[data-p2m-now] [data-now-asof]")).to_contain_text("a copy from the site’s last build")


def test_on_the_build_day_the_label_has_the_time_only(pages, site, records):
    """On the day of the build, "As of the last build" gives the time only."""
    page = _page(pages)
    page.clock.set_fixed_time("2026-11-18T20:00:00Z")
    page.route("**/v1/tasks?*", lambda r: None)      # never answers: the label stays
    page.goto(site + PAGE)
    expect(page.locator("[data-p2m-status] [data-p2m-pending]")).to_have_text(re.compile(r"^As of the last build, \d\d:\d\d UTC · updating…$"), use_inner_text=True)


def test_a_bad_address_leaves_the_page_working(pages, site, records):
    """An address that does not decode (#p2m-task-%E0%A4) names nothing; the page's script still runs: the first read,
    the live parts, a trial that opens."""
    errors = []
    page = _records_page(pages, records, site=site, path=f"{PAGE}#p2m-task-%E0%A4")
    page.on("pageerror", lambda e: errors.append(str(e)))
    expect(page.locator("[data-p2m-trials][data-source=live]")).to_be_attached()
    expect(page.locator("html[data-p2m-read]")).to_be_attached()
    page.locator("details#trial-7 > summary").click()
    expect(page.locator("details#trial-7 table.p2m-leaves tbody tr").first).to_be_visible()
    page.locator("details[data-p2m-list] > summary").click()
    expect(page.locator("[data-p2m-leaf-table] tbody tr").first).to_be_visible()
    assert not errors, errors


def test_a_task_address_shows_its_row_without_drawing_the_table_again(pages, site, records):
    """Every task: a task of an older trial (hidden by the default filter, the newest trial) named by the address is
    shown (the filters cleared) and in sight; a relation's link, followed from the keyboard, shows its task without
    drawing the table again; the focus goes to that task's row (not to the page), and a keyboard goes on from there."""
    old = "t6-p2m-dbd69f-s2-asm"
    page = _records_page(pages, records, site=site, path=f"{PAGE}#p2m-task-{old}")
    row = page.locator(f"#p2m-task-{old}")
    expect(row).to_be_visible()
    expect(row).to_be_in_viewport()
    expect(page.locator("select[data-tt-filter='label:trial']")).to_have_value("")
    # a retry's note links the try before it
    retry, before = "t8-p2m-fe7aa1-s1-h02-a2", "t8-p2m-fe7aa1-s1-h02"
    page.evaluate("document.querySelectorAll('[data-p2m-alltasks] tbody tr').forEach((r) => (r.__kept = true))")
    link = page.locator(f"#p2m-task-{retry} a[data-rel-to='{before}']")
    link.focus()
    page.keyboard.press("Enter")
    expect(page).to_have_url(re.compile(f"#p2m-task-{before}$"))
    expect(page.locator(f"#p2m-task-{before}")).to_be_in_viewport()
    page.wait_for_timeout(300)
    assert page.evaluate("[...document.querySelectorAll('[data-p2m-alltasks] tbody tr')].every((r) => r.__kept)"), "the table was drawn again"
    assert page.evaluate("document.activeElement?.dataset.taskId") == before, "the focus is not on the task's row"


def test_the_record_page_is_not_dimmed_with_javascript(pages, site):
    """The record page has no script and never reads the gateway: with JavaScript on, its "Working on now" is not dimmed
    and its trials keep their "running" mark (the live page's "updating" state is the live page's only)."""
    page = pages()
    page.goto(site + "/science/prove2me/record/")
    now = page.locator("[data-p2m-now] [data-now-trial]").first
    expect(now).to_be_visible()
    assert float(now.evaluate("e => getComputedStyle(e).opacity")) == 1
    expect(page.locator("[data-p2m-trials] .tr-run").first).to_be_visible()


@pytest.mark.parametrize("path,line,pending", (
    ("/science/", "[data-project=prove2me] [data-project-status]", "[data-project=prove2me] [data-card-pending]"),
    ("/science/prove2me/theorems/", "[data-th-updated]", "[data-th-pending]"),
))
def test_the_overview_and_theorems_page_label_the_build_copy(pages, site, records, path, line, pending):
    """/science/'s prove2me card (its status, "trial N running" at the build) and the proved theorems page's time line say
    "As of the last build, … · updating…" until the page's first read of the gateway has run, then the live line."""
    page = _page(pages, live=records["tasks"], records={"campaigns": records["campaigns"], "results": records["results"]})
    held = []
    page.route("**/v1/projects/prove2me/campaigns?*", lambda r: held.append(r))
    page.goto(site + path)
    expect(page.locator(pending)).to_be_visible()
    # (the card's status line is set in capitals)
    expect(page.locator(pending)).to_have_text(re.compile(r"^As of the last build, 18 November, \d\d:\d\d UTC · updating…$", re.I), use_inner_text=True)
    expect(page.locator(line)).to_be_hidden()
    body = json.dumps(records["campaigns"])
    page.unroute("**/v1/projects/prove2me/campaigns?*")
    _serve(page, "**/v1/projects/prove2me/campaigns?*", records["campaigns"])
    for r in held:
        r.fulfill(status=200, content_type="application/json", body=body)
    expect(page.locator("html[data-p2m-read]")).to_be_attached()
    expect(page.locator(pending)).to_be_hidden()
    expect(page.locator(line)).to_be_visible()


def test_home_and_science_overview_read_the_records(pages, site, records):
    """The home page's prove2me line and the /science/ card: the records' numbers (8 proofs accepted, the 2 by reuse among them;
    8 of 28 open leaves; trial 8 running); the build's when the gateway fails."""
    page = _records_page(pages, records, path="/", site=site)
    line = page.locator("[data-home-prove2me][data-source=live]")
    expect(line.locator("[data-home-p2m-accepted]")).to_have_text("8")
    expect(line.locator("[data-home-p2m-text]")).to_have_text("Lean proofs done by AIs@home with Qwen3.8 27B and accepted by prove2me so far, from 28 open leaves tried.")
    sci = page.locator("[data-home-science]")
    expect(sci.get_by_role("link", name="The proved theorems")).to_have_attribute("href", "/science/prove2me/theorems/")
    expect(sci.get_by_role("link", name="prove2me, live")).to_have_attribute("href", "/science/prove2me/")
    page = _records_page(pages, records, path="/science/", site=site)
    card = page.locator("[data-project=prove2me][data-source=live]")
    expect(card.locator("[data-number=accepted] dd")).to_have_text("8")
    expect(card.locator("[data-number=open] dd")).to_have_text("8 of 28")
    expect(card.locator("[data-number]")).to_have_count(2)
    expect(card.locator("[data-project-status]")).to_have_text("Active: trial 8 running since 16 November 2026")
    expect(card.locator("[data-card-link=theorems]")).to_have_attribute("href", "/science/prove2me/theorems/")
    # the live numbers keep the card's look: the number large, under it its label (as the Tau Ceti card's)
    dd, dt = card.locator("[data-number=accepted] dd").bounding_box(), card.locator("[data-number=accepted] dt").bounding_box()
    assert dd["y"] < dt["y"], (dd, dt)
    assert card.locator("[data-number=accepted] dd").evaluate("e => getComputedStyle(e).fontWeight") == page.locator(
        "[data-project=tauceti] [data-number] dd").first.evaluate("e => getComputedStyle(e).fontWeight")
    page = _page(pages)
    page.goto(site + "/")
    page.wait_for_timeout(1500)
    expect(page.locator("[data-home-prove2me]")).to_have_attribute("data-source", "build")


def test_home_chart_of_accepted_proofs(pages, site, records):
    """The home page's science section comes before the live strip and the node block, and carries a chart of the
    proofs prove2me accepted: one point per accepted proof (8 with the records of 2026-11-18, the 2 that close their leaf by
    reuse among them), its total at the end, a text alternative, and the same proofs in its table, newest first (at most
    10, with a link to every proof). Without JavaScript the build's chart is there."""
    page = _records_page(pages, records, path="/", site=site)
    expect(page.locator("[data-home-prove2me][data-source=live]")).to_be_attached()
    fig = page.locator("[data-home-p2m-chart]")
    expect(fig).to_have_attribute("data-source", "live")
    svg = fig.locator("svg[role=img]")
    assert svg.get_attribute("aria-label").startswith("8 proofs accepted by prove2me from ")
    expect(svg.locator("circle")).to_have_count(8)
    expect(svg.locator("text.end-n")).to_have_text("8")
    fig.locator("summary").click()
    rows = fig.locator("tbody tr")
    expect(rows).to_have_count(8)
    expect(rows.first.locator("td").last).to_have_text("8")
    expect(fig).to_have_attribute("data-p2m-chart-limit", "10")
    expect(fig.locator("p.p2m-chart-numbers a")).to_have_attribute("href", "/science/prove2me/theorems/#theorems")
    order = page.evaluate("""() => [...document.querySelectorAll('[data-home-science], [data-live-stats], [data-home-node], [data-home-devlog]')]
        .map((e) => e.matches('[data-home-science]') ? 'science' : e.matches('[data-live-stats]') ? 'live' : e.matches('[data-home-node]') ? 'node' : 'devlog')""")
    assert order == ["science", "live", "node", "devlog"], order
    page.set_viewport_size({"width": 360, "height": 800})
    page.wait_for_timeout(200)
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    box = svg.bounding_box()
    assert box["x"] >= 0 and box["x"] + box["width"] <= 360
    still = pages(False)
    still.goto(site + "/")
    expect(still.locator("[data-home-p2m-chart] svg[role=img] circle").first).to_be_attached()


def test_prove2me_page_chart_of_accepted_proofs(pages, site, records):
    """/science/prove2me/ has the home page's chart of accepted proofs right under its headline numbers (before the
    submissions): with the gateway's records (8 proofs accepted on 2026-11-18, 2 of them by reuse) it
    redraws to 8 points, the same count as the headline number; in place of its table of the numbers (2026-11-29) a
    link to the proved theorems list, whose table has the 8 rows; it fits a phone; without JavaScript the build's chart
    is there."""
    page = _records_page(pages, records, site=site)
    expect(page.locator("[data-p2m-kpis][data-source=live]")).to_be_attached()
    fig = page.locator("figure[data-p2m-chart]")
    expect(fig).to_have_count(1)
    expect(fig).to_have_attribute("data-source", "live")
    svg = fig.locator("svg[role=img]")
    assert svg.get_attribute("aria-label").startswith("8 proofs accepted by prove2me from ")
    expect(svg.locator("circle")).to_have_count(8)
    expect(svg.locator("text.end-n")).to_have_text("8")
    expect(fig.locator("details, table, [data-p2m-chart-rows]")).to_have_count(0)
    numbers = fig.locator("p.p2m-chart-numbers a")
    expect(numbers).to_have_text("Every proof accepted, with its date →")
    expect(numbers).to_have_attribute("href", "/science/prove2me/theorems/#theorems")
    order = page.evaluate("""() => [...document.querySelectorAll('[data-p2m-kpis], figure[data-p2m-chart], [data-p2m-submissions]')]
        .map((e) => e.matches('[data-p2m-kpis]') ? 'kpis' : e.matches('figure') ? 'chart' : 'submissions')""")
    assert order == ["kpis", "chart", "submissions"], order
    page.set_viewport_size({"width": 360, "height": 800})
    page.wait_for_timeout(200)
    box = svg.bounding_box()
    assert box["x"] >= 0 and box["x"] + box["width"] <= 360, box
    still = pages(False)
    still.goto(site + PAGE)
    expect(still.locator("figure[data-p2m-chart] svg[role=img] circle").first).to_be_attached()
    numbers.click()
    expect(page).to_have_url(re.compile(r"/science/prove2me/theorems/#theorems$"))
    expect(page.locator("figure[data-p2m-chart][data-source=live] [data-p2m-chart-rows] tr")).to_have_count(8)



# ---- the home page and /science/: live, every minute, with the leaves the in-place task proved

def _serve_tasks(page, tasks):
    """GET /v1/tasks as the gateway answers it (tasks_public.go): a `role` list keeps only the tasks of those roles."""
    def answer(route):
        roles = parse_qs(urlparse(route.request.url).query).get("role")
        keep = set(roles[0].split(",")) if roles else None
        body = dict(tasks, tasks=[t for t in tasks["tasks"] if keep is None or t.get("role") in keep])
        route.fulfill(status=200, content_type="application/json", body=json.dumps(body))
    page.unroute("**/v1/tasks?*")
    page.route("**/v1/tasks?*", answer)


def _with_inplace_proof(records):
    """The records with trial 11's p2m-a5e581 shape added to trial 8: an outline with its holes in place and the in-place
    task proved (its own file passed the full check), no assembly, nothing submitted yet. Open leaves tried: 29 instead
    of 28; with an accepted proof: still 8 (our own check is not prove2me's acceptance)."""
    rec = json.loads(json.dumps(records))
    t8 = next(c for c in rec["campaigns"]["campaigns"] if c["id"] == "t8")
    t8["items"].append({"id": "p2m-a5e581", "title": "Alice’s marginal is uniform", "role": "open",
                        "url": "https://prove2.me/theorems/a5e5811e-f6e9-43fa-a118-efc1aa39a5d4",
                        "labels": {"alias": "N32", "group": "open", "theorem": "RelativisticZK205.ThreeCol.pr_no_signalling"}})
    base = next(t for t in rec["tasks"]["tasks"] if t["labels"].get("trial") == "t8" and t.get("role") == "hole" and t.get("started_at"))
    labels = {"alias": "N32", "group": "open", "leaf": "p2m-a5e581", "outline": "1", "scaffold": "v9", "trial": "t8"}
    for id_, role, outcome in (("t8-p2m-a5e581-s1", "outline", "outline"), ("t8-p2m-a5e581-s1-rest", "rest", "proved")):
        rec["tasks"]["tasks"].append(dict(base, id=id_, role=role, state="done", outcome=outcome, closed_by=None,
                                          parent="t8-p2m-a5e581-s1" if role == "rest" else None, labels=labels))
    return rec


def test_home_and_science_count_a_leaf_its_in_place_task_proved(pages, site, records):
    """Code review: the home page and /science/ asked the gateway for outline and assembly tasks only, so a leaf proved
    by its in-place task (outcome `proved` on a `rest` task, as trial 11's p2m-a5e581) dropped out of their count of open
    leaves proved while the prove2me page counted it. With a gateway that filters by role as the real one does, all three
    count it as tried (29); none counts it as proved, which takes prove2me's acceptance (8 of 29), and the prove2me
    page says it passed our own check."""
    rec = _with_inplace_proof(records)
    for path, sel, want in (("/", "[data-home-prove2me][data-source=live] [data-home-p2m-text]", re.compile(r"from 29 open leaves tried")),
                            ("/science/", "[data-project=prove2me][data-source=live] [data-number=open] dd", "8 of 29"),
                            (PAGE, "[data-p2m-kpis][data-source=live] [data-kpi=open] dt", "open leaves with an accepted proof, of 29 tried"),
                            (PAGE, "[data-p2m-small]", re.compile(r"^Small numbers: 8 open leaves with an accepted proof so far \(1 more passed our own check without an accepted proof\)\."))):
        page = _page(pages, live=rec["tasks"], records={"campaigns": rec["campaigns"], "results": rec["results"]})
        _serve_tasks(page, rec["tasks"])
        page.goto(site + path)
        expect(page.locator(sel)).to_have_text(want)


def _pending(records, n=None):
    """The results with every verdict (or all but the first n) pending: nothing accepted counts."""
    res = json.loads(json.dumps(records["results"]))
    for r in res["results"][n or 0:]:
        r["state"], r["verdict_at"] = "pending", None
    return res


def test_home_and_science_refresh_every_minute(pages, site, records):
    """The home page's prove2me line and chart and the /science/ card read the gateway's records again every minute
    (as the live strip and the prove2me page do): a proof prove2me accepts after the page opened shows without a reload. The first 7 results
    accepted are 7 proofs (2 of them by reuse); the 8th makes 8."""
    for path, sel in (("/", "[data-home-prove2me][data-source=live] [data-home-p2m-accepted]"),
                      ("/science/", "[data-project=prove2me][data-source=live] [data-number=accepted] dd")):
        page = _page(pages, live=records["tasks"], records={"campaigns": records["campaigns"], "results": _pending(records, 7)})
        page.clock.install()
        page.goto(site + path)
        expect(page.locator(sel)).to_have_text("7")
        page.unroute("**/v1/projects/prove2me/results?*")
        _serve(page, "**/v1/projects/prove2me/results?*", records["results"])
        page.clock.run_for(60_000)
        expect(page.locator(sel)).to_have_text("8", timeout=15_000)
        if path == "/":
            expect(page.locator("[data-home-p2m-chart] svg[role=img] circle")).to_have_count(8)


@pytest.mark.parametrize("path", ("/", PAGE))
def test_the_chart_hides_when_nothing_is_accepted_and_comes_back(pages, site, records, path):
    """Code review (low): a live read with no accepted proof dropped the headline to zero while the chart and its table
    kept the build's proofs. Now the chart hides with the zero, and the next read that has proofs shows it again, drawn
    and with its table (the path a page built before any acceptance takes); on the prove2me page, which has a link in
    place of the table (2026-11-29), with that link."""
    head = "[data-home-p2m-accepted]" if path == "/" else "[data-p2m-kpis] [data-kpi=accepted] dd"
    page = _page(pages, live=records["tasks"], records={"campaigns": records["campaigns"], "results": _pending(records)})
    page.clock.install()
    page.goto(site + path)
    fig = page.locator("figure[data-p2m-chart]")
    expect(fig).to_have_attribute("data-source", "live")
    expect(page.locator(head)).to_have_text("0")
    expect(fig).to_be_hidden()
    expect(fig.locator("svg circle, tbody tr")).to_have_count(0)
    page.unroute("**/v1/projects/prove2me/results?*")
    _serve(page, "**/v1/projects/prove2me/results?*", records["results"])
    page.clock.run_for(60_000)
    expect(page.locator(head)).to_have_text("8", timeout=15_000)
    expect(fig).to_be_visible()
    expect(fig.locator("svg[role=img] circle")).to_have_count(8)
    if path == "/":
        expect(fig.locator("tbody tr")).to_have_count(8)
    else:
        expect(fig.locator("p.p2m-chart-numbers a")).to_be_visible()
    assert fig.locator("svg").bounding_box()["width"] > 200, "drawn at its real width once shown"

# ---- the status block at the top: the whole queue as one bar in parts per trial, a line per open trial, the numbers

STATS = gateway_answer("stats.json", {
    "updated": "2026-11-18T14:58:00Z", "nodes.online": 2, "nodes.busy": 1, "nodes.slots": 2, "today.requests": 10,
    "today.projects.prove2me.requests": 4, "total.requests": 100, "total.projects.prove2me.requests": 40,
    "total.projects.prove2me.prompt_tokens": 1000, "total.projects.prove2me.cached_tokens": 100,
    "total.projects.prove2me.uncached_prompt_tokens": 900, "total.projects.prove2me.completion_tokens": 50,
    "total.projects.prove2me.node_seconds": 3600})


def _two_open(records):
    """The records with trial 9 started beside trial 8 (as on 2026-11-19): 2 of its tasks done, 1 running, 4 waiting."""
    rec = json.loads(json.dumps(records))
    t8 = next(c for c in rec["campaigns"]["campaigns"] if c["id"] == "t8")
    rec["campaigns"]["campaigns"].insert(0, dict(t8, id="t9", title="Trial 9", started_at="2026-11-18T20:46:49Z",
                                                  labels={"kind": "trial", "scaffold": "v10"}))
    base = next(t for t in rec["tasks"]["tasks"] if t["labels"].get("trial") == "t8")
    for i, (state, outcome) in enumerate([("done", "outline"), ("done", "refused"), ("leased", None)] + [("queued", None)] * 4):
        rec["tasks"]["tasks"].append(dict(base, id=f"t9-n{i}", state=state, outcome=outcome, labels=dict(base["labels"], trial="t9")))
    return rec


def _st_head(box):
    """The status block's table of open trials: its column names."""
    return box.locator("[data-st-trials] thead th").all_text_contents()


def _st_rows(box):
    """The same table's rows as their cells' text, a row per open trial."""
    return [r.locator("th, td").all_text_contents() for r in box.locator("[data-st-trials] tbody tr").all()]


def _status_page(pages, site, records, width=None):
    page = _page(pages, width=width, live=records["tasks"], records={"campaigns": records["campaigns"], "results": records["results"]})
    _serve(page, "**/v1/stats", STATS)
    page.clock.set_fixed_time("2026-11-18T15:00:00Z")  # the fixtures' time: their data is fresh
    page.goto(site + PAGE)
    return page


@pytest.mark.parametrize("width,theme", ((1280, "dark"), (390, "light"), (390, "dark")))
def test_the_status_block_shows_the_whole_queue(pages, site, records, width, theme):
    """Trials 8 and 9 open: the head names both with their scaffolds; the bar is the whole queue, a part per trial named
    under it (Trial 8 · 11, Trial 9 · 5), each part's running and waiting tasks; the sentence above says it in words; a
    line per trial with every state and its leaves; 2 nodes online, 1 of 2 slots busy, 6 proofs accepted of 8 submitted (the 2 reuses are not proofs). No
    percentage; at 390 px nothing scrolls sideways."""
    page = _status_page(pages, site, _two_open(records), width)
    page.evaluate("t => { document.documentElement.dataset.theme = t }", theme)
    box = page.locator("[data-p2m-status][data-source=live][data-trials='t8 t9']")
    expect(box).to_be_visible()
    expect(box.locator("[data-st=head]")).to_have_text("Trials 8 (scaffold v9) and 9 (scaffold v10) are running.")
    expect(box.locator("[data-st=queue]")).to_have_text(
        "16 tasks in the queue: 3 in progress, 13 waiting (Trial 8: 2 in progress, 9 waiting; Trial 9: 1 in progress, 4 waiting).")
    # "in progress" is a task a runner has claimed, not a GPU slot busy: one line says so, beside the slots' number
    expect(box.locator("[data-st=progress]")).to_have_text(
        "A task in progress alternates between the model on a GPU and a Lean check on our servers, "
        "so more tasks can be in progress than GPU slots are busy.")
    assert [" ".join(x.text_content().split()) for x in box.locator(".p2m-legend li").all()] == ["in progress", "waiting"]
    assert "running," not in box.locator("[data-st=queue]").inner_text()
    q = box.locator("[data-st-queue]")
    expect(q).to_be_visible()
    expect(q).to_have_attribute("aria-hidden", "true")
    expect(q.locator("[data-st-bar] > .grp")).to_have_count(2)
    assert [" ".join(x.text_content().split()) for x in q.locator("[data-st-qlabels] > span").all()] == ["Trial 8 · 11", "Trial 9 · 5"]
    w8 = q.locator(".grp[data-trial=t8]").bounding_box()["width"]
    w9 = q.locator(".grp[data-trial=t9]").bounding_box()["width"]
    assert w8 > w9, (w8, w9)
    expect(q.locator(".grp[data-trial=t9] [data-part]")).to_have_count(2)
    # a compact table, a row per open trial: its leaves proved and its tasks by state
    assert _st_head(box) == ["Trial", "Leaves proved", "Tasks", "Proved", "Ended otherwise", "Stopped", "In progress", "Waiting"]
    assert _st_rows(box) == [["Trial 8", "2 of 6", "46", "14", "18", "3", "2", "9"], ["Trial 9", "0 of 6", "7", "0", "2", "0", "1", "4"]]
    expect(box.locator("[data-st=cap]")).to_be_hidden()      # neither trial's record states a cap per leaf
    expect(box.locator("[data-num=nodes] dd")).to_have_text("2")
    expect(box.locator("[data-num=slots] dd")).to_have_text("1 of 2")
    expect(box.locator("[data-num=accepted]")).to_have_count(0)  # the headline above has the proofs
    expect(box.locator("[data-st=updated]")).to_contain_text("updated 14:58 UTC")
    assert "%" not in box.inner_text()
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"
    b = box.bounding_box()
    assert b["x"] >= 0 and b["x"] + b["width"] <= width, b


def test_the_status_block_with_one_trial_and_with_none(pages, site, records):
    """One trial open (the fixtures): one part, one line. Then nothing open (trial 8 ended, its tasks closed): no bar,
    "Nothing in the queue now.", the last trial that ended, no lines."""
    page = _status_page(pages, site, records)
    box = page.locator("[data-p2m-status][data-source=live][data-trials=t8]")
    expect(box.locator("[data-st=head]")).to_have_text("Trial 8 is running, scaffold v9, since 16 Nov.")
    expect(box.locator("[data-st=queue]")).to_have_text("11 tasks in the queue: 2 in progress, 9 waiting.")
    expect(box.locator("[data-st-bar] > .grp")).to_have_count(1)
    assert _st_rows(box) == [["Trial 8", "2 of 6", "46", "14", "18", "3", "2", "9"]]
    rec = json.loads(json.dumps(records))
    for c in rec["campaigns"]["campaigns"]:
        if c["id"] == "t8":
            c.update(status="finished", ended_at="2026-11-18T12:00:00Z")
    for t in rec["tasks"]["tasks"]:
        if t["state"] in ("queued", "leased"):
            t["state"] = "cancelled"
    page = _status_page(pages, site, rec)
    box = page.locator("[data-p2m-status][data-source=live][data-trials='']")
    expect(box.locator("[data-st=head]")).to_have_text("No trial is running. Trial 8 ended on 18 Nov.")
    expect(box.locator("[data-st=queue]")).to_have_text("Nothing in the queue now.")
    expect(box.locator("[data-st-queue]")).to_be_hidden()
    expect(box.locator("[data-st=progress]")).to_be_hidden()
    expect(box.locator("[data-st-trials]")).to_be_hidden()


def test_a_capped_trial_shows_its_cap_per_leaf(pages, site, records):
    """Trial 8's record states a cap per leaf in output tokens, and its tasks name each leaf's class: the status block
    says the cap in one sentence, the trials table has it in "Cap per leaf", and "Working on now" sets a leaf's output
    tokens against its own cap, with a thin bar. A leaf above its cap is marked, with one footnote that a cap can be
    extended; a leaf whose class no task names shows its tokens alone. A trial whose record states none: a dash."""
    rec = json.loads(json.dumps(records))
    for c in rec["campaigns"]["campaigns"]:
        if c["id"] == "t8":
            c["text"] = ("Trial 8 runs 6 leaves on scaffold v9: 1 easy or moderate with a hard cap of 360,000 completion tokens a leaf "
                         "and 4 moderate-hard with a hard cap of 450,000.")
    classes = {"N12": "easy", "N14": "moderate-hard"}
    for t in rec["tasks"]["tasks"]:
        if t["labels"].get("trial") == "t8" and t["labels"].get("alias") in classes:
            t["labels"]["rubric_class"] = classes[t["labels"]["alias"]]
    page = _status_page(pages, site, rec)
    box = page.locator("[data-p2m-status][data-source=live][data-trials=t8]")
    expect(box.locator("[data-st=cap]")).to_have_text("Each leaf may use up to 360,000 output tokens (450,000 for a moderate-hard one).")
    now = page.locator("[data-p2m-now][data-source=live]")
    n12 = now.locator("[data-current-leaf=N12] .now-cap")
    expect(n12).to_have_attribute("data-now-cap", "360000")
    expect(n12).to_have_attribute("data-over", "")
    expect(n12).to_contain_text("652,000 of 360,000 output tokens")
    n14 = now.locator("[data-current-leaf=N14] .now-cap")
    expect(n14).to_have_text("283,000 of 450,000 output tokens")
    assert n14.get_attribute("data-over") is None
    bar, fill = n14.locator(".cap-bar").bounding_box(), n14.locator(".cap-bar i").bounding_box()
    assert bar["height"] <= 4 and abs(fill["width"] / bar["width"] - 0.63) < 0.03, (bar, fill)
    # the "of" part is muted
    assert n14.locator(".of").evaluate("e => getComputedStyle(e).color") != n14.evaluate("e => getComputedStyle(e).color")
    expect(now.locator("[data-now-cap]")).to_have_count(2)       # the other leaves: no class named, so no cap figure
    expect(now.locator("[data-current-leaf=N13] [data-now-output]")).to_have_text("1.1 M output tokens so far")
    expect(now.locator("[data-now-over]")).to_have_text("* Above its cap: a leaf’s cap can be extended so that it can finish.")
    assert "was extended" not in now.inner_text()
    trials = page.locator("[data-p2m-trials][data-source=live]")
    expect(trials.locator("details#trial-8 > summary [data-cell=cap]")).to_have_text("cap per leaf: 360,000 or 450,000 output tokens")
    expect(trials.locator("details#trial-7 > summary [data-cell=cap]")).to_have_text("cap per leaf: –")
    assert "GPU" not in trials.locator("details#trial-8 > summary").inner_text()


@pytest.mark.parametrize("width,theme", ((1280, "dark"), (390, "light")))
def test_a_trials_list_sets_a_going_leaf_against_its_cap(pages, site, records, width, theme):
    """A capped trial's opened row: a leaf still running says there what its line in "Working on now" says, under its
    line: its output tokens against its own cap with the thin bar, once in the row; the tokens' column keeps its
    prompt tokens. A leaf above its cap is marked, with one footnote under the table. A finished leaf of the same
    trial is as in a finished trial. The table is no wider for it, and at 390 px nothing scrolls sideways."""
    rec = json.loads(json.dumps(records))
    for c in rec["campaigns"]["campaigns"]:
        if c["id"] == "t8":
            c["text"] = ("Trial 8 runs 6 leaves on scaffold v9: 1 easy or moderate with a hard cap of 360,000 completion tokens a leaf "
                         "and 4 moderate-hard with a hard cap of 450,000.")
    classes = {"N12": "easy", "N14": "moderate-hard", "N13": "moderate-hard"}
    for t in rec["tasks"]["tasks"]:
        if t["labels"].get("trial") == "t8" and t["labels"].get("alias") in classes:
            t["labels"]["rubric_class"] = classes[t["labels"]["alias"]]
    page = _records_page(pages, rec, site=site, width=width)
    page.evaluate("t => { document.documentElement.dataset.theme = t }", theme)
    now = page.locator("[data-p2m-now][data-source=live]")
    expect(now.locator("[data-current-leaf=N14] .now-cap")).to_have_text("283,000 of 450,000 output tokens")
    trials = page.locator("[data-p2m-trials][data-source=live]")
    d8 = trials.locator("details#trial-8")
    d8.locator(":scope > summary").click()
    for alias, text, over in (("N14", "283,000 of 450,000 output tokens", False), ("N13", "1.1 M of 450,000 output tokens* (above its cap)", True)):
        tr = d8.locator(f"tr[data-leaf={alias}][data-outcome=running]")
        cap = tr.locator("td[data-cell=result] [data-leaf-now] .now-cap")
        expect(cap).to_have_text(text)
        expect(cap).to_have_attribute("data-now-cap", "450000")
        assert (cap.get_attribute("data-over") is not None) == over, alias
        # the same figures in the leaf's row of "Working on now" (its table's head says "output tokens" once)
        line = now.locator(f"[data-current-leaf={alias}] .now-cap")
        expect(line).to_have_text(text)
        assert [cap.get_attribute(a) for a in ("data-now-output", "data-now-cap", "data-over")] == [line.get_attribute(a) for a in ("data-now-output", "data-now-cap", "data-over")], alias
        expect(tr.locator("[data-now-output]")).to_have_count(1)
        expect(tr.locator("td[data-cell=tokens]")).to_have_text(re.compile(r"^[\d,.]+( M)? prompt$"))
        bar, fill = cap.locator(".cap-bar").bounding_box(), cap.locator(".cap-bar i").bounding_box()
        assert bar["height"] <= 4 and bar["width"] > 40 and abs(fill["width"] / bar["width"] - (1 if over else 0.63)) < 0.03, (bar, fill)
        # the "of" part is muted; the words "(above its cap)" are for a screen reader, not on the screen
        assert cap.locator(".of").evaluate("e => getComputedStyle(e).color") != cap.evaluate("e => getComputedStyle(e).color")
        if over:
            assert cap.locator(".u").bounding_box()["width"] <= 1
    expect(d8.locator("tr[data-leaf=N14] td[data-cell=result] [data-leaf-now]")).to_have_text(["0 of 3 holes solved", "283,000 of 450,000 output tokens"])
    expect(d8.locator("[data-trial-over]")).to_have_text("* Above its cap: a leaf’s cap can be extended so that it can finish.")
    # a finished leaf, whatever its class, and a leaf going whose class no task names
    n12 = d8.locator("tr[data-leaf=N12]")
    expect(n12.locator("td[data-cell=tokens]")).to_have_text(re.compile(r"^652,000[\d,.]+( M)? prompt$"))
    expect(n12.locator("[data-now-cap], .cap-bar")).to_have_count(0)
    expect(d8.locator("tr[data-leaf=N11] td[data-cell=result] [data-now-output]")).to_have_text("884,000 output tokens so far")
    expect(d8.locator("tr[data-leaf=N11] [data-now-cap]")).to_have_count(0)
    # the list of a running trial is as wide as a finished trial's
    d7 = trials.locator("details#trial-7")
    d7.locator(":scope > summary").click()
    w8, w7 = (d.locator("table.p2m-leaves").bounding_box()["width"] for d in (d8, d7))
    assert w8 <= w7 + 8, (w8, w7)
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"


def _many_leaves(records, more=5):
    """The records with `more` leaves added to trial 8, none started: more than "Working on now" shows at first."""
    rec = json.loads(json.dumps(records))
    t8 = next(c for c in rec["campaigns"]["campaigns"] if c["id"] == "t8")
    for i in range(more):
        t8["items"].append({"id": f"p2m-0000a{i}", "title": f"An added leaf <{i}>", "url": "", "role": "open",
                            "labels": {"alias": f"X0{i}", "group": "open", "theorem": f"E2e.added_{i}"}})
    return rec


@pytest.mark.parametrize("width,theme", ((1280, "dark"), (390, "light")))
def test_the_rest_of_a_trials_leaves_show_in_place(pages, site, records, width, theme):
    """A trial with more leaves than "Working on now" shows at first: "+N more leaves in trial 8" is a button that
    shows the rest under the first lines, as the same lines, and hides them again; the reader's choice and focus stay
    over the minute's refresh, and the page does not go to the trial's row. At 390 px nothing scrolls sideways."""
    rec = _many_leaves(records)
    page = _page(pages, width=width, live=rec["tasks"], records={"campaigns": rec["campaigns"], "results": rec["results"]})
    page.clock.install()
    page.goto(site + PAGE)
    page.evaluate("t => { document.documentElement.dataset.theme = t }", theme)
    block = page.locator("[data-p2m-now][data-source=live] [data-now-trial=t8]")
    lines = block.locator("[data-current-leaf]")
    expect(lines).to_have_count(8)
    first = [li.get_attribute("data-current-leaf") for li in lines.all()]
    more = block.locator("[data-now-more]")
    expect(more).to_have_attribute("data-now-more", "3")
    expect(more.locator("a")).to_have_count(0)
    button = more.get_by_role("button")
    expect(button).to_have_text("+3 more leaves in trial 8")
    expect(button).to_have_attribute("aria-expanded", "false")
    # by the keyboard: the rest under the first lines, in the trial's order, the same line each
    button.focus()
    page.keyboard.press("Enter")
    expect(lines).to_have_count(11)
    shown = [li.get_attribute("data-current-leaf") for li in lines.all()]
    assert shown[:8] == first and shown[8:] == [a for a in ("C07", "N11", "N12", "N13", "N14", "N15", "X00", "X01", "X02", "X03", "X04") if a not in first], shown
    for li in lines.all():
        expect(li.locator(":scope > th.leaf")).to_have_count(1)
        expect(li.locator(":scope > td[data-cell=now] > [data-leaf-summary]")).to_have_count(1)
    expect(lines.last.locator("[data-now-title]")).to_have_text("An added leaf <4>")
    expect(lines.last.locator("[data-leaf-summary]")).to_have_text("Not started yet")
    expect(more).to_have_attribute("data-now-rest", "")
    expect(button).to_have_text("Show the first 8 leaves only")
    expect(button).to_have_attribute("aria-expanded", "true")
    expect(button).to_be_focused()
    assert page.evaluate("location.hash") == "" and not page.locator("details#trial-8").get_attribute("open")
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"
    # the minute's refresh draws the blocks again: the rest stays, with what the gateway says now
    for t in rec["tasks"]["tasks"]:
        if t["labels"].get("trial") == "t8" and t["labels"].get("alias") == "N14" and t["state"] == "leased":
            t["state"], t["outcome"] = "done", "proved"
    _serve_tasks(page, rec["tasks"])
    with page.expect_response("**/v1/tasks?*"):
        page.clock.run_for(60_000)
    expect(lines).to_have_count(11)
    expect(button).to_have_attribute("aria-expanded", "true")
    expect(button).to_be_focused()
    # hidden again: the first lines only, and the button where the reader's pointer is
    button.scroll_into_view_if_needed()      # the rows above it may have pushed it out of a phone's window
    y = button.bounding_box()["y"]
    button.click()
    expect(lines).to_have_count(8)
    expect(button).to_have_text("+3 more leaves in trial 8")
    expect(button).to_have_attribute("aria-expanded", "false")
    assert abs(button.bounding_box()["y"] - y) <= 2, (button.bounding_box()["y"], y)
    page.clock.run_for(60_000)
    expect(lines).to_have_count(8)


def test_the_rest_of_a_trials_leaves_is_a_link_in_the_build_copy(pages, site, records):
    """The build's copy has no button (the lines are drawn in the browser from the gateway's records): a block within
    the first lines has no control at all, live or not."""
    page = _page(pages)
    page.goto(site + PAGE)
    page.wait_for_timeout(1000)
    expect(page.locator("[data-p2m-now][data-source=build] [data-now-toggle]")).to_have_count(0)
    live = _records_page(pages, records, site=site)
    expect(live.locator("[data-p2m-now][data-source=live] [data-current-leaf]")).to_have_count(6)
    expect(live.locator("[data-p2m-now] :is([data-now-toggle], [data-now-more])")).to_have_count(0)


def test_the_status_block_keeps_the_builds_copy_when_the_gateway_fails(pages, site, data):
    """The gateway down (every /v1 request fails), and without JavaScript: the build's copy, as the records were at the
    build: the trial, the queue and its bar, the trial's line and the proofs; no nodes; and a line that says when."""
    for js in (True, False):
        page = _page(pages, js=js)
        page.goto(site + PAGE)
        page.wait_for_timeout(1500 if js else 0)
        box = page.locator("[data-p2m-status]")
        expect(box).to_have_attribute("data-source", "build")
        expect(box.locator("[data-st=head]")).to_have_text("Trial 8 is running, scaffold v9, since 16 Nov.")
        expect(box.locator("[data-st=queue]")).to_have_text("11 tasks in the queue: 2 in progress, 9 waiting.")
        expect(box.locator("[data-st-bar] > .grp[data-trial=t8]")).to_have_count(1)
        assert _st_rows(box) == [["Trial 8", "2 of 6", "46", "14", "18", "3", "2", "9"]]
        expect(box.locator("[data-num=nodes]")).to_be_hidden()
        expect(box.locator("[data-num=accepted]")).to_have_count(0)  # the headline above has the proofs
        expect(box.locator("[data-st=updated]")).to_have_text(
            "As of the gateway’s records at the site’s last build, 18 Nov, 14:58 UTC. The page refreshes it every minute when it can reach the gateway.")


# ---- a bench (2026-11-23: bench-v13 ran beside trial 10 and the page showed "0 running"; a bench is shown as
# a trial is)

def _with_bench(records):
    """The records with a bench as the gateway served bench-v13 on 2026-11-23 (label trial=bench-v13, scaffold v13, no
    campaign): on two of trial 8's leaves, 1 task done, 2 running and 1 waiting."""
    rec = json.loads(json.dumps(records))
    leaves = {"p2m-754bbc": "N11", "p2m-580c57": "N14"}
    for i, (leaf, state) in enumerate([("p2m-754bbc", "done"), ("p2m-754bbc", "leased"), ("p2m-580c57", "leased"), ("p2m-580c57", "queued")], 1):
        rec["tasks"]["tasks"].append(_ptask(f"bench-v13-{leaf}-s1-h0{i}", "bench-v13", leaves[leaf], leaf, "hole", state, hole=i,
                                            outcome="proved" if state == "done" else None, created_at=f"2026-11-18T14:0{i}:00Z",
                                            started_at=None if state == "queued" else "2026-11-18T14:30:00Z")
                                     | {"labels": {"trial": "bench-v13", "leaf": leaf, "alias": leaves[leaf], "group": "open", "scaffold": "v13",
                                                   "outline": "1", "hole": str(i)}})
    return rec


def test_a_bench_is_shown_as_a_trial(pages, site, records):
    """Every open task counts in the queue: the bench is a part of the bar and has a line, as a trial does, named after
    its label; "Working on now" has its block after the trial's, its leaves and their tasks. The bench counts in no
    number, trial or task row of the results."""
    page = _status_page(pages, site, _with_bench(records))
    box = page.locator("[data-p2m-status][data-source=live][data-trials='t8 bench-v13']")
    expect(box).to_be_visible()
    expect(box.locator("[data-st=head]")).to_have_text("Trial 8 (scaffold v9) and bench v13 (scaffold v13) are running.")
    expect(box.locator("[data-st=queue]")).to_have_text(
        "14 tasks in the queue: 4 in progress, 10 waiting (Trial 8: 2 in progress, 9 waiting; Bench v13: 2 in progress, 1 waiting).")
    q = box.locator("[data-st-queue]")
    expect(q.locator("[data-st-bar] > .grp[data-trial=bench-v13] [data-part]")).to_have_count(2)
    assert [" ".join(x.text_content().split()) for x in q.locator("[data-st-qlabels] > span").all()] == ["Trial 8 · 11", "Bench v13 · 3"]
    assert _st_rows(box)[1] == ["Bench v13", "–", "4", "1", "0", "0", "2", "1"]
    expect(box.locator("[data-num=accepted]")).to_have_count(0)  # the headline above has the proofs

    now = page.locator("[data-p2m-now][data-source=live][data-trial='t8 bench-v13']")
    expect(now).to_be_visible()
    bench = now.locator("[data-now-trial=bench-v13]")
    expect(bench.locator("[data-now-head]")).to_have_text("Bench v13, since 18 November 2026 · scaffold v13")
    expect(bench.locator("[data-current-leaf]")).to_have_count(2)
    expect(bench.locator("[data-current-leaf=N11]")).to_have_attribute("data-state", "running")
    expect(now.locator("[data-now-trial=t8] #leaf-p2m-754bbc")).to_have_count(1)
    expect(page.locator("[data-p2m-kpis][data-source=live] [data-kpi=runs] dd")).to_have_text("17")
    expect(page.locator("[data-p2m-trials] [data-trial^=bench]")).to_have_count(0)
    page.locator("[data-p2m-alltasks] > summary").click()
    expect(page.locator("[data-p2m-alltasks] tr[data-task-id^=bench]")).to_have_count(0)


def test_every_leaf_comes_live_from_the_records(pages, site, records):
    """"Every leaf": the scorecard, the filters and the list from the records (trial 8's leaves among them, N12 accepted),
    trials 1 to 5 the frozen data's; the reader's filter stays across the refresh; the counts in "How to read this" too."""
    rec = json.loads(json.dumps(records))
    for r in rec["results"]["results"]:
        if r["item"] == "p2m-527634":
            r["state"] = "pending"      # differs from the build's copy, so the live one shows
    page = _records_page(pages, rec, site=site)
    card = page.locator("[data-p2m-scorecard][data-source=live]")
    expect(card).to_be_visible()
    expect(card.locator("tfoot [data-cell=accepted]")).to_have_text("7")      # the 2 closed by reuse among them
    page.locator("[data-p2m-list] > summary").click()
    row = page.locator("[data-p2m-leaf-table] tr[data-leaf-id=p2m-527634]")
    expect(row).to_have_attribute("data-outcome", "proved")
    expect(row.locator("[data-cell=trials]")).to_have_text("8")
    page.locator("[data-p2m-filters] [data-filter=outcome][data-value=accepted]").click()
    expect(row).to_be_hidden()
    expect(page.locator("[data-p2m-list-count]")).to_have_text(re.compile(r"^Showing 5 of \d+$"))
    expect(page.locator("[data-p2m-not-scored]")).to_have_text("4")


@pytest.mark.parametrize("width", (1280, 390))
def test_the_submissions_show_the_newest_five_and_link_all(pages, site, records, width):
    """The submissions table shows the five newest (newest trial first; 2026-11-29: the page does not grow with every
    proof), all of them in its area with nothing to scroll; the line under it counts every submission by verdict and
    links the record page's table of them all; at 390 px the page does not scroll sideways."""
    page = _records_page(pages, records, site=site, width=width)
    expect(page.locator("[data-p2m-submissions][data-source=live]")).to_be_visible()
    box = page.locator("[data-p2m-subs-scroll]")
    expect(box).to_have_attribute("tabindex", "0")
    rows = box.locator("tbody tr")
    expect(rows).to_have_count(5)
    assert [r.get_attribute("data-submission") for r in rows.all()] == ["N12", "N07", "N10", "N03", "N05"]
    # every row in the area: nothing scrolls inside it (layout settles as the fonts arrive)
    page.wait_for_function("""() => { const b = document.querySelector('[data-p2m-subs-scroll]');
        const l = b.querySelector('tbody tr:last-child').getBoundingClientRect(), r = b.getBoundingClientRect();
        return b.scrollHeight <= b.clientHeight + 2 && l.bottom <= r.bottom + 3; }""")
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"
    caption = page.locator("h2#submissions ~ p.caps").first
    expect(caption).to_have_text("Closed by reuse: the leaf was closed by a theorem already proved on prove2me, which our submission pointed to and prove2me accepted.")
    expect(page.locator("[data-p2m-theorems-link=submissions]")).to_have_attribute("href", "/science/prove2me/theorems/")
    every = page.locator("[data-p2m-subs-all]")
    expect(every).to_have_text("All 8 submissions (8 accepted) →")
    every.locator("a").click()
    expect(page).to_have_url(re.compile(r"/science/prove2me/record/#submissions$"))
    expect(page.locator("#submissions")).to_be_in_viewport()
    expect(page.locator("#submissions ~ * [data-p2m-submissions] tbody tr")).to_have_count(len(records["results"]["results"]))
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the record page scrolls sideways"


# ---- the proved theorems page: one count of proofs, as built and as redrawn live

THEOREMS = "/science/prove2me/theorems/"


def _theorems_counts(page) -> dict:
    """Every number the proved theorems page shows, read from the page, checked against each other: the headline is the
    list's rows (every accepted proof, the ones that close their leaf by reuse included), and the scope line, the one
    cell under it, the chart, the per-trial bars, the all-in cost and the line over the list count the same proofs.
    Nothing shows a second count (no cell for the submissions or the reuses) or says a reuse is not counted; the one
    sentence on reuse is under "What the count means"."""
    n = int(page.locator("[data-th-headline-n]").inner_text())
    expect(page.locator("[data-th-headline] .th-hero-what")).to_have_text(
        re.compile(r"^Lean 4 proofs? done by AIs@home, with .+, an open-weight model on consumer GPUs, and accepted by prove2me’s machine check\.$"))
    scope = " ".join(page.locator("[data-th-scope]").inner_text().split())
    m = re.search(r"Proofs of (\d+) of the (\d+) open leaves tried\. (\d+) submissions?: (.*?)\. From trial", scope)
    assert m, scope
    open_acc, tried, submitted, parts = int(m[1]), int(m[2]), int(m[3]), m[4]
    got = {k: 0 for k in ("accepted", "rejected", "not judged", "waiting")}
    for p in parts.split(", "):
        pm = re.fullmatch(r"(\d+) (accepted|rejected|not judged|waiting)", p)
        assert pm, p
        got[pm[2]] = int(pm[1])
    proofs = page.locator("[data-th-rows] tr[data-kind=proof]").count()
    reuses = page.locator("[data-th-rows] tr[data-kind=reuse]").count()
    assert n == proofs + reuses == got["accepted"], (n, proofs, reuses, got)
    assert sum(got.values()) == submitted, (got, submitted)
    kpis = page.locator("[data-th-kpis]")
    expect(kpis.locator("[data-kpi]")).to_have_count(1)
    expect(kpis.locator("[data-kpi=open] dd")).to_have_text(str(open_acc))
    expect(kpis.locator("[data-kpi=open] dt")).to_have_text(f"open leaves with an accepted proof, of {tried} tried")
    main = page.locator("main")
    expect(main).not_to_contain_text(re.compile(r"not counted as|by the model", re.I))
    note = page.locator("[data-th-reuse]")
    if reuses:
        expect(note).to_be_visible()
        expect(note).to_have_text(re.compile(
            rf"^{reuses} of the {n} proofs? closes? (its|their) leaf with a theorem already proved on prove2me: the leaf has the same statement as that "
            r"theorem, is a part of it or follows by importing it, our submission pointed to it, and prove2me accepted it\."))
        assert page.evaluate("document.querySelector('[data-th-reuse]').compareDocumentPosition(document.querySelector('#counts')) & 2"), "under What the count means"
    else:
        expect(note).to_be_hidden()
    chart = page.locator("[data-p2m-chart] svg[role=img]")
    expect(chart.locator("circle")).to_have_count(n)
    expect(chart.locator("text.end-n")).to_have_text(str(n))
    assert chart.get_attribute("aria-label").startswith(f"{n} proof"), chart.get_attribute("aria-label")
    bars = page.locator("[data-th-bars] svg[role=img]").get_attribute("aria-label")
    assert re.search(rf": {n} accepted of \d+ open leaves tried in all\.$", bars), bars
    overall = page.locator("[data-th-costs] [data-cost=overall] .sub").inner_text()
    assert re.search(rf"over {n} accepted proofs?\.$", overall), overall
    if reuses:      # a proof closed by reuse has no run: the median of a proof's own tasks leaves it out and says so
        expect(page.locator("[data-th-costs] [data-cost=median] .sub")).to_contain_text(re.compile(rf"the {reuses} closed by reusing a theorem ha(s|ve) no run"))
    expect(page.locator("[data-th-count]")).to_have_text(
        f"{n} leaves, newest first, one per accepted proof" + (f" ({reuses} closed by reuse, marked)." if reuses else "."))
    return {"proofs": n, "reuses": reuses, "open": open_acc, "tried": tried, "submitted": submitted}


def test_the_theorems_page_has_one_count_of_proofs_as_built_and_live(pages, site, records):
    """The page's numbers did not agree (a headline that left the reuses out beside cells that counted them and the
    submissions, which read as a second count of proofs). One count now, every submission prove2me accepted: without
    JavaScript (the build's, from the records of 2026-11-18: 8 accepted, 2 of them by reuse) and after the live redraw
    from newer records (one proof since recorded as a reuse, as N18's backfill was), every number on the page agrees
    with the headline, and a proof recorded as a reuse stays in the count."""
    still = pages(js=False)
    still.goto(site + THEOREMS)
    built = _theorems_counts(still)
    assert built == {"proofs": 8, "reuses": 2, "open": 8, "tried": 28, "submitted": 8}, built
    res = json.loads(json.dumps(records["results"]))
    r = next(x for x in res["results"] if x["item"] == "p2m-d00cfc")
    r["reuse"] = {"name": "Someone.else_theorem", "author": "someone", "relation": "same"}
    page = _records_page(pages, records, results=res, path=THEOREMS, site=site)
    expect(page.locator("[data-th-rows]")).to_have_attribute("data-source", "live")
    expect(page.locator("[data-p2m-chart]")).to_have_attribute("data-source", "live")
    live = _theorems_counts(page)
    # the leaf now closed by reuse has no run any more, and stays an open leaf tried with an accepted proof
    assert live == {"proofs": 8, "reuses": 3, "open": 8, "tried": 28, "submitted": 8}, live


PROOF_LEAF = "p2m-527634"  # accepted from trial 8, ten tasks in the records of 2026-11-18


def _served(records, by):
    """The records' tasks with `served_by` set by task id (the gateway's public field, tasks_served.go)."""
    tasks = json.loads(json.dumps(records["tasks"]))
    for t in tasks["tasks"]:
        if t["id"] in by:
            t["served_by"] = by[t["id"]]
    return tasks


@pytest.mark.parametrize("width", (1400, 390))
def test_a_proof_page_shows_its_tasks_and_who_served_them(pages, site, records, width):
    """A proved theorem's page lists the leaf's tasks once, under "Every attempt on this leaf" (there is no section
    "The tasks" beside it): the attempt that proved it with its outlines, every hole and its tasks, open, with who
    served each task's model calls. Without JavaScript the build's, which never names anyone (a dash each, and the
    line says the GPUs show live); live, a GPU is named by its owner's public username only, any other by its kind,
    and the reader's closed table stays closed through the minute's refresh."""
    mine = [t for t in records["tasks"]["tasks"] if t["labels"].get("trial") == "t8" and t["labels"].get("leaf") == PROOF_LEAF]
    assert len(mine) == 10
    still = pages(js=False)
    still.set_viewport_size({"width": width, "height": 844})
    still.goto(f"{site}{THEOREMS}{PROOF_LEAF}/")
    expect(still.locator("h2#tasks")).to_have_count(0)
    assert still.locator("main h2").evaluate_all("hs => hs.map(h => h.id)")[:5] == ["plain", "statement", "proof", "attempts", "more"]
    box = still.locator("[data-th-tasks][data-source=build]")
    expect(box.locator("details[data-leaf-tasks][open] tbody tr")).to_have_count(10)
    expect(box.locator("td.served.none")).to_have_count(10)
    expect(box.locator("[data-th-served]")).to_have_text("Which GPU served each task shows here once the page has read the gateway’s records.")
    expect(box.locator("[data-at-proving] [data-leaf-plan] [data-outline]")).not_to_have_count(0)
    expect(box.locator("[data-at-proving] [data-leaf-plan] li[data-hole]")).not_to_have_count(0)
    ids = sorted(box.locator("tbody tr").evaluate_all("rs => rs.map(r => r.dataset.task)"))
    assert ids == sorted(t["id"] for t in mine)
    # the tasks are listed once on the page
    assert sorted(still.locator("tr[data-task]").evaluate_all("rs => rs.map(r => r.dataset.task)")) == ids
    # the box: what it cost (output tokens lead, the median proof beside them) and the record; the call to contribute
    # under it, with no count of waiting tasks before the gateway answers
    expect(still.locator("[data-th-facts] [data-fact=output] dd")).to_have_text(re.compile(r"^(≥ )?[\d,.]+( M)?$"))
    expect(still.locator("[data-th-facts] [data-fact=median]")).to_have_text(re.compile(r"^The median proof took [\d,.]+( M)? output tokens\.$"))
    expect(still.locator("[data-th-facts] [data-fact=attempts] dd")).to_have_text(re.compile(r"^\d+, in trial 8$"))
    expect(still.locator("[data-th-cta] [data-th-cta-head]")).to_have_text("Help prove the next one")
    expect(still.locator("[data-th-cta] [data-th-waiting]")).to_be_hidden()
    expect(still.locator("[data-th-json]")).to_have_attribute("href", f"{THEOREMS}{PROOF_LEAF}.json")

    outline = next(t for t in mine if t["role"] == "outline")
    hole = next(t for t in mine if t["role"] == "hole")
    tasks = _served(records, {outline["id"]: [{"name": "ada", "class": "volunteer", "nodes": 1, "requests": 40},
                                              {"name": None, "class": "pilot", "nodes": 1, "requests": 2}],
                              hole["id"]: [{"name": "<b>bad</b>", "class": "volunteer", "nodes": 1, "requests": 9}]})
    page = _page(pages, width=width, live=tasks, records={"campaigns": records["campaigns"], "results": records["results"]})
    page.clock.install()
    page.goto(f"{site}{THEOREMS}{PROOF_LEAF}/")
    box = page.locator("[data-th-tasks][data-source=live]")
    expect(box.locator("[data-th-served]")).to_have_text(re.compile(r"^Served by ada \(40 calls\) and volunteers’ GPUs through BOINC \(2\); \d+ tasks that ran the model have no record of the GPU\.$"))
    cell = box.locator(f"tr[data-task='{outline['id']}'] td.served")
    expect(cell.locator(".srv")).to_have_count(2)
    expect(cell.locator(".srv[data-named]")).to_have_text("ada (40)")
    expect(cell).to_have_attribute("title", "ada: 40 model calls; a volunteer’s GPU through BOINC: 2 model calls")
    # a name that is not what the gateway sends is not shown: that task counts as not recorded
    expect(box.locator(f"tr[data-task='{hole['id']}'] td.served.none")).to_have_count(1)
    assert "<b>" not in box.inner_html() and "bad" not in box.inner_text()
    # the reader closes the table; the minute's refresh leaves it closed
    box.locator("details[data-leaf-tasks] > summary").click()
    expect(box.locator("details[data-leaf-tasks]")).not_to_have_attribute("open", "")
    page.unroute("**/v1/tasks?*")
    _serve(page, "**/v1/tasks?*", _served(records, {outline["id"]: [{"name": "ada", "class": "volunteer", "nodes": 1, "requests": 41}]}))
    page.clock.run_for(60_000)
    expect(box.locator("[data-th-served]")).to_contain_text("Served by ada (41 calls)", timeout=15_000)
    expect(box.locator("details[data-leaf-tasks]")).not_to_have_attribute("open", "")
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth + 1")


def test_a_reused_leaf_has_no_tasks_section(pages, site, records):
    """A leaf closed by reuse had no proof of its own: its page has no section "The tasks", says it was closed by
    reuse, and marks no run as the one that proved it; one no trial ran lists no task at all."""
    page = pages(js=False)
    page.goto(f"{site}{THEOREMS}p2m-f181df/")
    expect(page.locator("h2#tasks")).to_have_count(0)
    expect(page.locator(".th-kicker [data-lf-state]")).to_have_attribute("data-lf-state", "reused")
    expect(page.locator("[data-th-attempts] [data-at-sum]")).to_have_attribute("data-at-state", "reused")
    expect(page.locator("[data-at-proving]")).to_have_count(0)
    page.goto(f"{site}{THEOREMS}p2m-b1d59e/")
    expect(page.locator("[data-th-tasks] table, [data-th-tasks] tr[data-task], [data-th-served], [data-at-run]")).to_have_count(0)


@pytest.mark.parametrize("width", (1400, 390))
def test_a_proof_page_lists_every_attempt_on_the_leaf(pages, site, records, width):
    """A proved theorem's page ends with "Every attempt on this leaf": a part per trial that tried the leaf, oldest
    first, its head naming the trial and how the attempt ended, and under it the attempt's outlines and its tasks in
    the order they finished. It is the build's (the same without JavaScript); the browser only adds who served each task, by public
    username or the kind of GPU, since the build's HTML never names anyone. A phone shows it without the page
    scrolling sideways."""
    mine = [t for t in records["tasks"]["tasks"] if t["labels"].get("trial") == "t8" and t["labels"].get("leaf") == PROOF_LEAF]
    still = pages(js=False)
    still.set_viewport_size({"width": width, "height": 844})
    still.goto(f"{site}{THEOREMS}{PROOF_LEAF}/")
    expect(still.locator("h2#attempts")).to_have_text("Every attempt on this leaf")
    box = still.locator("[data-th-attempts][data-source=build]")
    expect(box.locator("[data-at-sum]")).to_have_text(re.compile(r"^Proved on the 1st attempt\. There were no earlier attempts\. [\d,.]+( M)? output tokens in all\.$"))
    group = box.locator("section[data-at-run]")
    expect(group).to_have_count(1)
    expect(group).to_have_attribute("data-at-run", "t8")
    expect(box.locator("[data-at-proving] .at-head .at-name")).to_have_text("Attempt 1")
    expect(box.locator(".at-head .at-where a")).to_have_attribute("href", "/science/prove2me/#trial-8")
    expect(box.locator("[data-at-proving] .at-end")).to_contain_text("accepted by prove2me")
    ids = box.locator("tr[data-task]").evaluate_all("rs => rs.map(r => r.dataset.task)")
    assert ids == [t["id"] for t in sorted(mine, key=lambda t: t["finished_at"] or "~")], ids
    expect(box.locator("td.served.none[data-served='']")).to_have_count(len(mine))
    expect(box.locator("[data-at-note]")).to_contain_text("An attempt is all the work on a leaf in one trial.")

    # a leaf tried before it was proved (trial 3, a comparison run in trial 4, proved in trial 5): the runs of trials 3
    # and 4 are recorded as a whole, and the comparison run has no number
    still.goto(f"{site}{THEOREMS}p2m-a146ce/")
    box = still.locator("[data-th-attempts]")
    expect(box.locator("[data-at-sum]")).to_contain_text("Proved on the 2nd attempt. 1 earlier attempt ended without a proof.")
    assert box.locator("section[data-at-run]").evaluate_all("gs => gs.map(g => [g.dataset.atRun, g.dataset.atKind, g.dataset.atN ?? ''])") == [
        ["t3", "attempt", "1"], ["t4", "comparison", ""], ["t5", "attempt", "2"]]
    expect(box.locator("[data-at-whole]")).to_have_count(2)
    expect(box.locator("[data-at-run=t3] tr[data-task]")).to_have_count(0)
    expect(box.locator("[data-at-run=t5] tr[data-task]")).not_to_have_count(0)
    expect(box.locator("[data-at-run=t5] [data-leaf-plan] [data-outline]")).not_to_have_count(0)
    expect(box.locator("[data-at-other]")).to_contain_text("1 comparison run")
    # a leaf closed by reuse without a run: a sentence, no table
    still.goto(f"{site}{THEOREMS}p2m-b1d59e/")
    box = still.locator("[data-th-attempts]")
    expect(box.locator("[data-at-sum]")).to_have_text("Closed by reuse, without a run. A theorem already proved on prove2me closes this leaf, so there is no attempt to list.")
    expect(box.locator("table")).to_have_count(0)

    outline = next(t for t in mine if t["role"] == "outline")
    hole = next(t for t in mine if t["role"] == "hole")
    asm = next(t for t in mine if t["role"] == "assembly")
    tasks = _served(records, {outline["id"]: [{"name": "ada", "class": "volunteer", "nodes": 1, "requests": 40}],
                              hole["id"]: [{"name": "<b>bad</b>", "class": "volunteer", "nodes": 1, "requests": 9}]})
    page = _page(pages, width=width, live=tasks, records={"campaigns": records["campaigns"], "results": records["results"]})
    page.goto(f"{site}{THEOREMS}{PROOF_LEAF}/")
    box = page.locator("[data-th-attempts][data-source=live]")
    cell = box.locator(f"tr[data-task='{outline['id']}'] td.served")
    expect(cell.locator(".srv[data-named]")).to_have_text("ada")
    expect(cell).to_have_attribute("title", "ada: 40 model calls")
    # a name that is not what the gateway sends is not shown; the assembly ran no model
    expect(box.locator(f"tr[data-task='{hole['id']}'] td.served.none")).to_have_attribute("title", "Not recorded for this task")
    expect(box.locator(f"tr[data-task='{asm['id']}'] td.served.none")).to_have_attribute("title", "The assembly runs no model")
    assert "<b>" not in box.inner_html() and "bad" not in box.inner_text()
    # the rows are the build's: the same tasks in the same order
    assert box.locator("tr[data-task]").evaluate_all("rs => rs.map(r => r.dataset.task)") == ids
    expect(box.locator("td.served")).to_have_count(len(mine))
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth + 1")


# ---- one layout for a leaf's page, proved or not (components/LeafPage.astro)

FAILED_LEAF = "p2m-115f6c"     # tried in trial 7, not proved
RUNNING_LEAF = "p2m-03d4b4"    # being worked on in trial 8 in the records of 2026-11-18
PARTS = ("[data-th-crumbs]", ".th-kicker [data-lf-state]", "[data-th-cta] [data-th-contribute]", "[data-statement]", "[data-th-facts] [data-fact=leaf]",
         "[data-th-attempts] [data-at-sum]", "[data-th-attempts] [data-at-note]", "[data-th-pager] a")


@pytest.mark.parametrize("width", (1400, 390))
def test_a_leaf_without_a_proof_has_the_proof_pages_layout(pages, site, records, width):
    """The page of a leaf prove2me has not accepted a proof of has the parts of a proved theorem's page, in the same
    order: breadcrumbs, a status line in plain words, the box with the call to contribute, In plain words, The statement
    in Lean, The proof, Every attempt on this leaf, and the links onward. A leaf with one failed attempt says "Not proved yet", with the
    attempt's outlines, what became of every hole, and its tasks once, in the order they finished; nothing names a GPU's
    owner without the gateway. A phone shows it without scrolling sideways."""
    mine = [t for t in records["tasks"]["tasks"] if t["labels"].get("trial") == "t7" and t["labels"].get("leaf") == FAILED_LEAF]
    assert mine
    shape = {}
    for leaf in (PROOF_LEAF, FAILED_LEAF):
        page = pages(js=False)
        page.set_viewport_size({"width": width, "height": 844})
        page.goto(f"{site}{THEOREMS}{leaf}/")
        shape[leaf] = page.locator("main h2").evaluate_all("hs => hs.map(h => h.id)")
        for sel in PARTS:
            expect(page.locator(sel).first).to_be_visible()
        expect(page.locator("h2#tasks, h2#runs, [data-lf-run], .lf-runs")).to_have_count(0)
        expect(page.locator("h2#attempts")).to_have_text("Every attempt on this leaf")
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth + 1"), leaf
    assert shape[PROOF_LEAF] == shape[FAILED_LEAF] == ["plain", "statement", "proof", "attempts", "more"]
    expect(page.locator("head meta[name=robots]")).to_have_attribute("content", "noindex")
    status = page.locator("[data-lf-status][data-source=build]")
    expect(status).to_have_text(re.compile(r"^Not proved yet · 1 attempt · [\d,.]+( M)? output tokens$", re.I))
    expect(status.locator("[data-lf-state]")).to_have_attribute("data-lf-state", "not_proved")
    expect(page.locator("[data-th-cta] [data-th-cta-head]")).to_have_text("Help prove this one")
    expect(page.locator("[data-th-cta] [data-th-cta-cost]")).to_have_count(0)     # a proof's sentence only
    expect(page.locator("[data-th-cta] [data-th-waiting]")).to_be_hidden()
    expect(page.locator("[data-th-plain=none]")).to_have_text(re.compile(r"^This leaf has no statement in plain words here yet\."))
    expect(page.locator("[data-th-cta] [data-th-contribute]")).to_have_attribute("href", "/node/")
    expect(page.locator("[data-lf-noproof]")).to_have_text(
        "There is no accepted proof of this leaf yet. When prove2me accepts one from us, this page becomes the leaf’s proof page, at the same address.")
    facts = page.locator("[data-th-facts]")
    assert facts.locator("[data-fact]").evaluate_all("es => es.map(e => e.dataset.fact)") == ["output", "prompt", "median", "state", "attempts", "trial", "leaf"]
    expect(facts.locator("[data-fact=state] dd")).to_have_text("Not proved yet")
    expect(facts.locator("[data-fact=attempts] dd")).to_have_text("1")
    expect(facts.locator("[data-fact=trial] a")).to_have_attribute("href", "/science/prove2me/#trial-7")
    expect(facts.locator("[data-fact=leaf]")).to_contain_text(FAILED_LEAF)
    box = page.locator("[data-th-attempts][data-lf-history][data-source=build]")
    expect(box.locator("[data-at-sum]")).to_have_text(re.compile(r"^Not proved yet\. 1 attempt, [\d,.]+( M)? output tokens in all\.$"))
    run = box.locator("section[data-at-run]")
    expect(run).to_have_count(1)
    expect(run).to_have_attribute("data-at-run", "t7")
    expect(run).to_have_attribute("data-state", "not_proved")
    expect(run.locator(".at-name")).to_have_text("Attempt 1")
    expect(run.locator(".at-where a")).to_have_attribute("href", "/science/prove2me/#trial-7")
    expect(run.locator(".at-end")).to_have_text(re.compile(r"^Not proved"))
    expect(box.locator("[data-at-proving]")).to_have_count(0)
    # the outlines with what became of every hole; the tasks once, closed (the attempt is over), in the order they finished
    expect(run.locator("[data-leaf-plan] .p2m-outline").first).to_be_visible()
    expect(run.locator("[data-leaf-plan] li[data-hole]").first).to_be_visible()
    table = run.locator("details[data-leaf-tasks]")
    expect(table).not_to_have_attribute("open", "")
    expect(table.locator("summary")).to_have_text(f"Tasks ({len(mine)}), in the order they finished")
    ids = page.locator("tr[data-task]").evaluate_all("rs => rs.map(r => r.dataset.task)")
    assert ids == [t["id"] for t in sorted(mine, key=lambda t: t["finished_at"] or "~")], ids
    assert table.locator("thead th").all_text_contents() == ["Finished (UTC)", "Task", "How it ended", "Output tokens", "Prompt tokens", "Served by"]
    expect(box.locator("td.served.none[data-served='']")).to_have_count(len(mine))
    expect(box.locator("[data-th-served]")).to_have_attribute("data-th-served", "later")
    # the links onward: the work going on, the proved theorems, its trial
    pager = page.locator("[data-th-pager] a")
    assert pager.evaluate_all("as => as.map(a => a.getAttribute('href'))") == ["/science/prove2me/#working-on-now", THEOREMS]
    expect(page.locator("[data-lf-places] a").first).to_have_attribute("href", "/science/prove2me/#trial-7")
    table.locator("summary").click()
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth + 1")


def test_a_leaf_being_worked_on_is_shown_as_running_and_who_served_shows_live(pages, site, records):
    """A leaf being worked on says so with its trial; its attempt is shown as running, its tasks open, the finished ones
    first and those going on with a dash. The page is drawn again from the gateway's records: who served a task shows
    by public username only, never in the build's HTML; a table the reader closed stays closed through the minute's
    refresh."""
    mine = [t for t in records["tasks"]["tasks"] if t["labels"].get("trial") == "t8" and t["labels"].get("leaf") == RUNNING_LEAF]
    going = [t for t in mine if not t["finished_at"]]
    assert going and len(going) < len(mine)
    outline = next(t for t in mine if t["role"] == "outline" and t["finished_at"])
    tasks = _served(records, {outline["id"]: [{"name": "ada", "class": "volunteer", "nodes": 1, "requests": 7}]})
    assert "ada" not in (DIST / "science/prove2me/theorems" / RUNNING_LEAF / "index.html").read_text().split("<main", 1)[1]
    page = _page(pages, live=tasks, records={"campaigns": records["campaigns"], "results": records["results"]})
    page.clock.install()
    page.goto(site + LEAF_PAGE.format(RUNNING_LEAF))
    box = page.locator("[data-th-attempts][data-lf-history][data-source=live]")
    expect(box.locator("[data-at-sum]")).to_have_text(re.compile(r"^Being worked on now in trial 8\. This is the first attempt\. [\d,.]+( M)? output tokens so far\.$"))
    expect(page.locator("[data-th-facts][data-source=live] [data-fact=state] dd")).to_have_text("Being worked on now in trial 8")
    expect(page.locator("[data-th-updated][data-source=live]")).to_have_text(re.compile(r"^Live, updated "))
    run = box.locator("section[data-at-run=t8]")
    expect(run).to_have_attribute("data-state", "running")
    expect(run.locator(".at-end")).to_have_text(re.compile(r"^Running: "))
    expect(run.locator(".at-tok")).to_contain_text("output tokens so far")
    table = run.locator("details[data-leaf-tasks]")
    expect(table).to_have_attribute("open", "")
    expect(table.locator("tbody tr")).to_have_count(len(mine))
    for t in going:
        expect(table.locator(f"tr[data-task='{t['id']}'] td[data-label=Finished]")).to_have_text("–")
    assert table.locator("tbody tr").evaluate_all("rs => rs.map(r => r.dataset.task)")[:len(mine) - len(going)] == [
        t["id"] for t in sorted((t for t in mine if t["finished_at"]), key=lambda t: t["finished_at"])]
    expect(table.locator(f"tr[data-task='{outline['id']}'] td.served .srv[data-named]")).to_have_text("ada")
    expect(box.locator("[data-th-served]")).to_have_text(re.compile(r"^Served by ada \(7 calls\)"))
    table.locator("summary").click()
    expect(table).not_to_have_attribute("open", "")
    page.clock.run_for(60_000)
    expect(box.locator("[data-th-served]")).to_have_text(re.compile(r"^Served by ada \(7 calls\)"))
    expect(run.locator("details[data-leaf-tasks]")).not_to_have_attribute("open", "")


def test_a_leaf_listed_but_not_started_is_queued_after_its_earlier_attempt(pages, site, records):
    """A leaf a running trial lists without a task yet is queued there: the status says so, the trial is shown without
    a number and with no task, and the earlier attempt (the build's, of a trial the gateway has no list of) stays as
    built and is the one counted."""
    leaf = {"id": SPARE_LEAF, "alias": "Q01", "role": "open", "theorem": "E2e.queued_leaf", "url": ""}
    page = _leaf_page(pages, site, records, "t96", [leaf], [], SPARE_LEAF)
    status = page.locator("[data-lf-status][data-source=live]")
    expect(status).to_have_text(re.compile(r"^Queued in trial 96 · 1 earlier attempt · [\d,.]+( M)? output tokens$", re.I))
    expect(status.locator("[data-lf-state]")).to_have_attribute("data-lf-state", "queued")
    expect(status.locator("a")).to_have_attribute("href", "/science/prove2me/#trial-96")
    box = page.locator("[data-th-attempts][data-source=live]")
    expect(box.locator("[data-at-sum]")).to_have_text(re.compile(
        r"^Queued in trial 96\. No task of this attempt has started yet\. 1 earlier attempt ended without an accepted proof\. [\d,.]+( M)? output tokens in all\.$"))
    assert box.locator("section[data-at-run]").evaluate_all("gs => gs.map(g => [g.dataset.atRun, g.dataset.atKind, g.dataset.atN ?? '', g.dataset.state])") == [
        ["t1", "attempt", "1", "not_proved"], ["t96", "queued", "", "queued"]]
    queued = box.locator("section[data-at-run=t96]")
    expect(queued.locator(".at-name")).to_have_text("Queued")
    expect(queued.locator("[data-at-queued]")).to_have_text("No task of this trial has started on the leaf yet.")
    expect(queued.locator("table, [data-leaf-plan], .at-tok")).to_have_count(0)
    expect(box.locator("section[data-at-run=t1] [data-at-whole]")).to_be_visible()
    expect(page.locator("[data-th-facts] [data-fact=attempts] dd")).to_have_text("1")


def test_a_leafs_page_says_when_its_proof_is_accepted_since_the_build(pages, site, records):
    """A leaf's page becomes its proof page at the same address with the build after prove2me accepts a proof. Until
    then the page the build made for the leaf without a proof says so from the gateway's records: proved and accepted,
    the attempts counted up to the proof, the run that proved it marked, and that the next build makes it the proof's
    page. (That the build then makes the proof page there: site/tests/prove2me-attempts.test.ts.)"""
    rec = json.loads(json.dumps(_with_inplace_proof(records)).replace("p2m-a5e581", SPARE_LEAF))
    accepted = next(r for r in rec["results"]["results"] if r["state"] == "accepted" and r["campaign"] == "t8" and r["labels"].get("kind") == "proof")
    rec["results"]["results"].insert(0, dict(accepted, id="r-e2e-accepted", item=SPARE_LEAF, task=f"t8-{SPARE_LEAF}-s1-rest", url="",
                                             labels={"alias": "N32", "kind": "proof", "trial": "t8"},
                                             submitted_at="2026-11-18T14:00:00Z", verdict_at="2026-11-18T14:10:00Z"))
    still = pages(js=False)
    still.goto(site + LEAF_PAGE.format(SPARE_LEAF))
    expect(still.locator("[data-lf-status] [data-lf-state]")).to_have_attribute("data-lf-state", "not_proved")
    page = _page(pages, live=rec["tasks"], records={"campaigns": rec["campaigns"], "results": rec["results"]})
    page.goto(site + LEAF_PAGE.format(SPARE_LEAF))
    status = page.locator("[data-lf-status][data-source=live]")
    expect(status.locator("[data-lf-state]")).to_have_attribute("data-lf-state", "accepted")
    expect(status).to_have_text(re.compile(r"^Proved and accepted by prove2me · 18 November 2026$", re.I))
    expect(page.locator("[data-lf-noproof]")).to_have_text(
        "prove2me accepted a proof of this leaf on 18 November 2026. This page becomes its proof page, with the proof’s own details, at the site’s next build.")
    box = page.locator("[data-th-attempts][data-source=live]")
    expect(box.locator("[data-at-sum]")).to_have_text(re.compile(r"^Proved on the 2nd attempt\. 1 earlier attempt ended without a proof\. [\d,.]+( M)? output tokens in all\.$"))
    assert box.locator("section[data-at-run]").evaluate_all("gs => gs.map(g => [g.dataset.atRun, g.dataset.atN, 'atProving' in g.dataset])") == [["t1", "1", False], ["t8", "2", True]]
    expect(box.locator("[data-at-proving] .at-end")).to_contain_text("accepted by prove2me")
    expect(box.locator("[data-at-proving] details[data-leaf-tasks]")).to_have_attribute("open", "")
    facts = page.locator("[data-th-facts][data-source=live]")
    expect(facts.locator("[data-fact=accepted] dd")).to_contain_text("18 November 2026")
    expect(facts.locator("[data-fact=attempts] dd")).to_have_text("2, in trial 8")
    expect(facts.locator("[data-fact=attempts] a")).to_have_attribute("href", "/science/prove2me/#trial-8")
    expect(page.locator("[data-th-cta] [data-th-cta-head]")).to_have_text("Help prove the next one")
    # the call to contribute gains the sentence on what the proof took, the box's own figure
    took = facts.locator("[data-fact=output] dd").inner_text().strip().replace("≥ ", "at least ")
    expect(page.locator("[data-th-cta] [data-th-cta-cost]")).to_have_text(f"This proof took {took} output tokens.")


def test_a_leafs_page_counts_the_proof_tasks_waiting(pages, site, records):
    """"Help prove the next one" says how many proof tasks wait for a free GPU, from the gateway's open tasks (the
    figure of /node/'s "Is my GPU needed right now?"). Nothing shows without the gateway, and a failed read hides the
    line again: never a dash, a zero by default or an error text."""
    state = {"fail": False}

    def answer(route):
        if "state=queued,leased" not in route.request.url:
            return route.fulfill(json=records["tasks"])
        if state["fail"]:
            return route.fulfill(status=500, body="no")
        route.fulfill(json={"updated": "2026-11-18T14:00:00Z", "projects": ["prove2me"], "next": None,
                            "tasks": [{"state": "queued"}, {"state": "queued"}, {"state": "leased"}]})

    page = _page(pages, live=records["tasks"], records={"campaigns": records["campaigns"], "results": records["results"]})
    page.route("**/v1/tasks?*", answer)
    page.clock.install()
    for leaf in (PROOF_LEAF, FAILED_LEAF):
        page.goto(f"{site}{THEOREMS}{leaf}/")
        line = page.locator("[data-th-cta] [data-th-waiting]")
        expect(line).to_have_text("2 proof tasks are waiting for a free GPU.")
        expect(page.locator("[data-th-cta] [data-th-contribute]")).to_have_attribute("href", "/node/")
    state["fail"] = True
    page.clock.run_for(61_000)
    expect(line).to_be_hidden()


def _many_trials(records, upto=20):
    """The records with trials 9 to `upto` beside them, each finished and without tasks: more finished trials than the
    list shows before its fold."""
    rec = json.loads(json.dumps(records))
    t7 = next(c for c in rec["campaigns"]["campaigns"] if c["id"] == "t7")
    for n in range(9, upto + 1):
        rec["campaigns"]["campaigns"].insert(0, dict(t7, id=f"t{n}", title=f"Trial {n}", status="finished", items=[],
                                                      started_at="2026-11-19T08:00:00Z", ended_at="2026-11-19T20:00:00Z"))
    return rec


@pytest.mark.parametrize("width", (1280, 390))
def test_the_older_trials_are_under_one_line_and_an_address_opens_it(pages, site, records, width):
    """The trials list shows the trials not finished and the newest ten finished ones; the older ones are under one
    line, closed, every row still in the page, and the All row stays in sight. The line opens on a click and for a
    #trial-N address of a trial under it, which opens that trial too and draws its list, the reader's focus on its row.
    A reader's open fold stays open over the minute's refresh. Nothing scrolls sideways."""
    rec = _many_trials(records)
    page = _page(pages, width=width, live=rec["tasks"], records={"campaigns": rec["campaigns"], "results": rec["results"]})
    page.clock.install()
    page.goto(site + PAGE)
    box = page.locator("[data-p2m-trials][data-source=live]")
    expect(box).to_be_visible()
    lists = box.locator("[data-p2m-trial-lists]")
    shown = [r.get_attribute("data-trial") for r in lists.locator(":scope > [data-trial]").all()]
    assert shown == ["20", "19", "18", "17", "16", "15", "14", "13", "12", "11", "8"], shown    # trial 8 still runs
    fold = lists.locator(":scope > details[data-p2m-trials-older]")
    expect(fold).to_have_count(1)
    assert fold.get_attribute("open") is None
    expect(fold.locator(":scope > summary")).to_have_text("Trials 1 to 10")
    older = [r.get_attribute("data-trial") for r in fold.locator(":scope > [data-trial]").all()]
    assert older == ["10", "9", "7", "7p", "6", "6p", "5", "4", "3", "2", "1"], older
    expect(fold.locator("#trial-3")).to_be_hidden()
    expect(box.locator("[data-p2m-trials-all]")).to_be_visible()
    fold.locator(":scope > summary").click()
    expect(fold.locator("#trial-3")).to_be_visible()
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"
    # open, it stays open over the minute's refresh
    page.clock.run_for(61_000)
    expect(fold).to_have_attribute("open", "")
    # an address of a trial under the line: the line and the trial open, its list is drawn, its row has the focus
    for n in ("3", "7"):
        page = _page(pages, width=width, live=rec["tasks"], records={"campaigns": rec["campaigns"], "results": rec["results"]})
        page.goto(f"{site}{PAGE}#trial-{n}")
        d = page.locator(f"[data-p2m-trials][data-source=live] details[data-p2m-trials-older] details#trial-{n}")
        expect(page.locator("details[data-p2m-trials-older]")).to_have_attribute("open", "")
        expect(d).to_have_attribute("open", "")
        expect(d.locator("table.p2m-leaves tbody tr").first).to_be_visible()
        expect(d.locator(":scope > summary")).to_be_in_viewport()
        page.wait_for_function("n => document.activeElement?.matches('details > summary') && document.activeElement.parentElement.id === `trial-${n}`", arg=n)
    # a link on the page to a trial under the line (as a theorem's page links its trial) does the same
    page = _page(pages, width=width, live=rec["tasks"], records={"campaigns": rec["campaigns"], "results": rec["results"]})
    page.goto(site + PAGE)
    expect(page.locator("[data-p2m-trials][data-source=live]")).to_be_visible()
    page.evaluate("location.hash = '#trial-2'")
    expect(page.locator("details[data-p2m-trials-older]")).to_have_attribute("open", "")
    expect(page.locator("details#trial-2")).to_have_attribute("open", "")


def test_the_older_trials_fold_without_javascript(pages, site, records):
    """Without JavaScript the build's list is as it is with it: with the build's few trials every row is listed and
    there is no fold; the fold, when the build has one, is a details element, which needs no script."""
    page = _page(pages, js=False)
    page.goto(site + PAGE)
    lists = page.locator("[data-p2m-trials] [data-p2m-trial-lists]")
    finished = lists.locator("[data-p2m-trial]:not([data-status])").count()
    assert finished <= 10, "the fixture's build has a fold: check it here"
    expect(lists.locator("[data-p2m-trials-older]")).to_have_count(0)


@pytest.mark.parametrize("width", (1280, 390))
def test_working_on_now_is_a_table_per_trial_that_folds(pages, site, records, width):
    """Each block of "Working on now" is a group that folds: its head names the trial and its tasks running and
    waiting, and under it a table in the cells of a trial's own list (Leaf, Theorem, Now, Holes solved, Output tokens),
    stacked at 390 px. A block with a task running is open, one without is closed while another has one; a block a
    reader closed or opened stays so over the minute's refresh; a #leaf- address opens its block."""
    rec = _two_open(records)
    for t in rec["tasks"]["tasks"]:                       # trial 9: nothing running, five waiting
        if t["labels"].get("trial") == "t9" and t["state"] == "leased":
            t["state"] = "queued"
    page = _page(pages, width=width, live=rec["tasks"], records={"campaigns": rec["campaigns"], "results": rec["results"]})
    page.clock.install()
    page.goto(site + PAGE)
    now = page.locator("[data-p2m-now][data-source=live][data-trial='t8 t9']")
    expect(now).to_be_visible()
    b8, b9 = now.locator("details[data-now-trial=t8]"), now.locator("details[data-now-trial=t9]")
    running = sum(t["labels"].get("trial") == "t8" and t["state"] == "leased" for t in rec["tasks"]["tasks"])
    waiting = sum(t["labels"].get("trial") == "t8" and t["state"] == "queued" for t in rec["tasks"]["tasks"])
    assert running > 0
    expect(b8.locator("[data-now-count]")).to_have_text(f"{running} task{'' if running == 1 else 's'} running" + (f", {waiting} waiting" if waiting else ""))
    expect(b9.locator("[data-now-count]")).to_have_text("5 tasks waiting")
    expect(b8).to_have_attribute("open", "")
    assert b9.get_attribute("open") is None
    # the table: a trial's own list's, with these columns
    table = b8.locator("table.p2m-table.p2m-leaves")
    if width > 640:
        assert [h.inner_text().lower() for h in table.locator("thead th").all()] == ["leaf", "theorem", "now", "holes solved", "output tokens"]
    else:
        expect(table.locator("thead")).to_be_hidden()
    rows = table.locator("tbody tr[data-current-leaf]")
    expect(rows).to_have_count(6)
    for tr in rows.all():
        expect(tr.locator(":scope > th.leaf")).to_have_text(re.compile(r"^p2m-[0-9a-f]{6}"))
        expect(tr.locator(":scope > td.thm")).to_be_visible()
        expect(tr.locator(":scope > td[data-cell=now] [data-leaf-summary]")).to_be_visible()
    box = table.bounding_box()
    wrap = b8.locator(".p2m-wrap")
    assert wrap.evaluate("w => w.scrollWidth <= w.clientWidth"), "the table is wider than its box"
    if width <= 640:     # stacked: each cell under the one before, the full width
        first = rows.first
        ys = [first.locator(f":scope > {c}").bounding_box()["y"] for c in ("th", "td.thm", "td[data-cell=now]")]
        assert ys == sorted(ys) and len(set(ys)) == 3, ys
    assert box["x"] + box["width"] <= width and page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"
    # the reader's choice stays over the minute's refresh
    b8.locator(":scope > summary").click()
    b9.locator(":scope > summary").click()
    assert b8.get_attribute("open") is None
    expect(b9).to_have_attribute("open", "")
    expect(b9.locator("tbody tr[data-current-leaf]")).to_have_count(6)
    page.clock.run_for(61_000)
    expect(now.locator("[data-now-asof]")).to_be_visible()
    assert now.locator("details[data-now-trial=t8]").get_attribute("open") is None
    expect(now.locator("details[data-now-trial=t9]")).to_have_attribute("open", "")
    # an address of a leaf in a closed block opens the block
    leaf = rows.first.get_attribute("data-leaf-id")
    page.evaluate("id => { location.hash = `#leaf-${id}`; }", leaf)
    expect(now.locator("details[data-now-trial=t8]")).to_have_attribute("open", "")
    expect(now.locator(f"details[data-now-trial=t8] #leaf-{leaf}")).to_have_class(re.compile(r"\btarget\b"))
