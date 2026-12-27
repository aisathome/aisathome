"""The gateway's operations page (gateway/ops_http.go), in a browser: its four tabs, "Needs you" at the top of the
first one, the held node first on Nodes and checks, old #links, the reload on the open tab, and the form that clears
a hold coming back to the tab it is on. Only an admin gets any tab.

No GPU or runner needed: e2e/cmd/account-harness serves the real gateway with a made-up admin and a node of its own
that a guard holds (with what matched). The page runs no script, so this runs with JavaScript off. The test builds the harness from this checkout with Go.

  cd e2e/browser && uv run --with-requirements requirements.txt pytest -q test_ops_page.py

OPS_SHOTS=<folder> also writes pictures of every tab there (wide and phone, light and dark).

SPDX-License-Identifier: Apache-2.0
"""
import os
import re
from pathlib import Path

import pytest
from playwright.sync_api import expect

from test_account_page import PHONE, WIDE, account, harness  # noqa: F401 (the harness and its signed-in pages)

TABS = {"now": "Now", "nodes": "Nodes and checks", "science": "Science", "growth": "Growth"}
# The hold's age grows while the harness runs, and no test pins it.


def url(tab: str) -> str:
    return "/account/ops" + ("" if tab == "now" else f"?tab={tab}")


@pytest.mark.parametrize("size", [WIDE, PHONE], ids=["wide", "phone"])
def test_what_needs_the_operator_comes_first(account, harness, size):  # noqa: F811
    """The held node is the first thing below the tabs, in view without scrolling, with its reason, since when and its
    action; then the summary."""
    p = account("admin", size=size)
    assert p.goto("/account/ops").status == 200
    expect(p.get_by_role("heading", name="Needs you (1)")).to_be_visible()
    cards = p.locator("#warnings li.need")
    expect(cards).to_have_count(1)
    held = cards.nth(0)
    assert held.get_attribute("data-rule") == "node-held" and held.get_attribute("data-subject") == harness["held"]
    expect(held).to_contain_text("is held: a guard stopped one of its answers, netcat sending a file to a host and port (rule file-upload).")
    expect(held).to_contain_text(re.compile(r"Held since \d\d-\d\d \d\d:\d\d UTC, [\d.]+ (min|h) ago\. It serves nothing until the hold is cleared\."))
    expect(held.get_by_role("link", name="See the evidence")).to_have_attribute("href", "/account/ops?tab=nodes#holds")
    expect(held.get_by_role("button", name=f"Clear the file-upload hold of {harness['held']}")).to_be_visible()
    expect(held).to_be_in_viewport(ratio=1)
    # Nothing but the page's head and the tabs is above them, and the rest follows in order.
    tops = [p.locator(s).first.bounding_box()["y"] for s in ("h1", "nav.tabs", "#warnings li.need", "#summary")]
    assert tops == sorted(tops), tops
    above = p.evaluate("""() => { const first = document.querySelector('#warnings li.need').getBoundingClientRect().top;
        return [...document.querySelectorAll('main .card')].filter(c => c.offsetParent && c.getBoundingClientRect().top < first).length }""")
    assert above == 0, "a card is above what needs the operator"
    # The summary links into the other tabs.
    tiles = p.locator("#summary .tiles a")
    assert [t.get_attribute("href") for t in tiles.all()] == [
        "/account/ops?tab=science#tasks", "/account/ops?tab=nodes#nodes", "/account/ops?tab=nodes#rules", "/account/ops?tab=growth"]
    expect(tiles.nth(1)).to_contain_text("8 online, 1 held")
    # The counts are nodes allowed to serve each kind of request, not people or requests.
    expect(tiles.nth(1)).to_contain_text(re.compile(r"Nodes allowed: chat \d+ · agents \d+ · science \d+$"))
    # Nothing of a runner's status report is on the page, and no link leads to one of its cards.
    for gone in ("#runner", "#attempts", "#queue", "#candidates", "#finished", "a[href$='#runner']", "a[href$='#attempts']",
                 "a[href$='#queue']", "a[href$='#candidates']", "a[href$='#finished']"):
        assert p.locator(gone).count() == 0, gone


def test_four_tabs_without_a_script(account, harness):  # noqa: F811
    """Each tab is a page of its own (no script), shows only its own cards, reloads itself, and its label counts what
    needs attention on it."""
    p = account("admin")
    seen = {}
    for tab, label in TABS.items():
        resp = p.goto(url(tab))
        assert resp.status == 200
        csp = resp.headers["content-security-policy"]
        assert "script-src" not in csp and "default-src 'none'" in csp, csp
        assert p.locator("script").count() == 0
        nav = p.get_by_role("navigation", name="Operations sections")
        assert [a.get_attribute("data-tab") for a in nav.get_by_role("link").all()] == list(TABS)
        current = nav.locator("[aria-current]")
        expect(current).to_have_count(1)
        assert current.get_attribute("data-tab") == tab and current.inner_text().startswith(label.upper())
        assert p.locator('meta[http-equiv="refresh"]').get_attribute("content") == "60"  # no address: the open tab
        counts = {a.get_attribute("data-tab"): a.locator("[data-count]").inner_text() if a.locator("[data-count]").count() else ""
                  for a in nav.get_by_role("link").all()}
        assert counts == {"now": "1", "nodes": "1", "science": "", "growth": ""}, counts
        seen[tab] = set(p.locator("main [id]").evaluate_all("els => els.filter(e => e.offsetParent).map(e => e.id)"))
    assert {"warnings", "summary"} <= seen["now"] and not seen["now"] & {"holds", "nodes", "tasks", "funnel", "rules"}
    assert {"flag-summary", "holds", "nodes", "rules", "checks", "host-classes"} <= seen["nodes"]
    assert "tasks" in seen["science"] and not seen["science"] & {"runner", "attempts", "queue", "candidates", "finished"}
    assert "funnel" in seen["growth"]
    for tab in ("nodes", "science", "growth"):
        assert "warnings" not in seen[tab] and "summary" not in seen[tab], tab
    # A click on a tab opens it; an unknown tab is the first one.
    p.goto("/account/ops")
    p.get_by_role("navigation", name="Operations sections").get_by_role("link", name=re.compile("^Science")).click()
    expect(p).to_have_url(re.compile(r"/account/ops\?tab=science$"))
    expect(p.get_by_role("heading", name="Task queue")).to_be_visible()
    p.goto("/account/ops?tab=nope")
    expect(p.locator(".tabs [aria-current]")).to_have_attribute("data-tab", "now")


def test_held_node_first_on_nodes_and_checks(account, harness):  # noqa: F811
    """The tab opens with how many nodes are held or have a failed check, then the held node with its rule, the
    reason, what matched and the button; the nodes online and the checks follow."""
    p = account("admin")
    p.goto("/account/ops?tab=nodes")
    expect(p.locator("#flag-summary")).to_contain_text("1 nodes held, 0 connector hosts or users held, 0 with a failed check, of 9 connected.")
    expect(p.get_by_role("heading", name="Held nodes (1)")).to_be_visible()
    row = p.locator(f'#holds tr[data-hold="{harness["held"]}"]')
    expect(row.locator('td[data-label="Rule"]')).to_contain_text("file-upload")
    expect(row.locator("[data-reason]")).to_have_text("netcat sending a file to a host and port")
    expect(row.locator("[data-fragment]")).to_contain_text("nc files.example.org 443")
    expect(row.get_by_role("button", name=f"Clear the file-upload hold of {harness['held']}")).to_be_visible()
    tops = [p.locator(s).bounding_box()["y"] for s in ("#flag-summary", "#holds", "#nodes", "#rules", "#checks", "#host-classes")]
    assert tops == sorted(tops), tops
    expect(p.locator("#holds")).to_be_in_viewport()
    expect(p.locator(f'#nodes tr[data-node="{harness["held"]}"] .badge.held')).to_be_visible()
    # How many of the nodes online are allowed to serve each kind of request: each number with its kind, as nodes.
    serve = p.locator("#serve")
    chat, tools, science = (serve.locator(f"[data-serve-{k}]").inner_text() for k in ("chat", "tools", "science"))
    assert all(n.isdigit() and int(n) <= 8 for n in (chat, tools, science)), (chat, tools, science)
    expect(serve).to_have_text(f"Nodes allowed to serve: chats and API requests {chat} · agents (tools) {tools} · "
                               f"science {science}. Allowed, not free: a busy node still counts.")
    assert "allowed" in serve.inner_text() and "May serve" not in p.content()
    # The rules stay as they were: observe mode, their limits and the speed what-if.
    expect(p.locator('#rules tr[data-rule="speed"] [data-mode]')).to_have_text("observe")
    # The harness's seven short answers all fit inside the burst: no rate would have failed one.
    expect(p.locator("#rules-speed [data-in-burst]")).to_have_text("7 of 7 (100.0%)")
    expect(p.locator('#rules tr[data-whatif] [data-fail]:text-is("0")')).to_have_count(p.locator("#rules tr[data-whatif]").count())
    assert p.locator("#rules tr[data-whatif]").count() > 0


OLD = {"holds": "nodes", "host-holds": "nodes", "nodes": "nodes", "rules": "nodes", "model-check": "nodes", "capacity-probe": "nodes",
       "replay-check": "nodes", "checks": "nodes", "host-classes": "nodes", "heartbeats": "science", "tasks": "science", "funnel": "growth"}


@pytest.mark.parametrize("old, tab", OLD.items())
def test_old_links_to_cards_that_moved(account, old, tab):  # noqa: F811
    """/account/ops#<id> for a card that is on another tab now shows a note with a link to it; the link opens the tab,
    at the card when the tab has it."""
    p = account("admin")
    p.goto("/account/ops#" + old)
    note = p.locator(f"p.moved#{old}")
    expect(note).to_be_visible()
    expect(p.locator("p.moved:visible")).to_have_count(1)
    note.get_by_role("link").click()
    expect(p).to_have_url(re.compile(rf"/account/ops\?tab={tab}#{old}$"))
    expect(p.locator(".tabs [aria-current]")).to_have_attribute("data-tab", tab)
    expect(p.locator("p.moved")).to_have_count(0)
    if old in ("holds", "nodes", "rules", "checks", "host-classes", "tasks", "funnel"):
        expect(p.locator(f"div.card#{old}")).to_be_in_viewport()  # the others need what the harness has not got


@pytest.mark.parametrize("old", ["warnings", "summary"])
def test_old_links_to_cards_on_the_first_tab(account, old):  # noqa: F811
    p = account("admin")
    p.goto("/account/ops#" + old)
    expect(p.locator("#" + old)).to_be_in_viewport()
    expect(p.locator("p.moved:visible")).to_have_count(0)


@pytest.mark.parametrize("state", [None, "new"], ids=["signed out", "not an admin"])
def test_every_tab_refuses_everyone_else(account, harness, state):  # noqa: F811
    """403 on each tab, with no tabs, no reload and nothing of the nodes."""
    p = account(state)
    for path in [url(t) for t in TABS] + ["/account/ops?tab=nope", "/account/ops?rates=100", "/account/ops#holds"]:
        resp = p.goto(path)
        assert resp.status == 403, path
        expect(p.get_by_role("alert")).to_contain_text("admins")
        html = p.content()
        assert harness["held"] not in html, path
        for gone in (".tabs", "#warnings", "#holds", "#nodes", "#summary", "#funnel", "form[action='/account/ops/clear']",
                     'meta[http-equiv="refresh"]', "p.moved"):
            assert p.locator(gone).count() == 0, f"{path} shows {gone}"


def test_no_sideways_scroll_on_a_phone(account):  # noqa: F811
    p = account("admin", size=PHONE)
    for tab in TABS:
        p.goto(url(tab))
        wide, view = p.evaluate("[document.documentElement.scrollWidth, document.documentElement.clientWidth]")
        assert wide <= view, f"{tab}: the page is {wide} px wide on a {view} px screen"
    # The theme control returns to the open tab.
    p = account("admin")
    p.goto("/account/ops?tab=science")
    p.locator(".head-right details.theme summary").click()
    p.locator(".head-right button[value=light]").click()
    expect(p).to_have_url(re.compile(r"/account/ops\?tab=science$"))
    assert p.locator("html").get_attribute("data-theme") == "light"


@pytest.mark.skipif(not os.environ.get("OPS_SHOTS"), reason="pictures only on request (OPS_SHOTS=<folder>)")
def test_pictures(account):  # noqa: F811
    out = Path(os.environ["OPS_SHOTS"])
    out.mkdir(parents=True, exist_ok=True)
    for size, size_name in ((WIDE, "wide"), (PHONE, "phone")):
        for scheme in ("dark", "light"):
            p = account("admin", size=size, scheme=scheme)
            for tab in TABS:
                p.goto(url(tab))
                p.screenshot(path=str(out / f"ops-{tab}-{size_name}-{scheme}.png"), full_page=True)
                if tab == "now":  # what is in view when the page opens
                    p.screenshot(path=str(out / f"ops-{tab}-{size_name}-{scheme}-first-screen.png"))


def test_clearing_a_hold_comes_back_to_its_tab(account, harness):  # noqa: F811
    """Last, as it changes the harness: a hold that is not the page's is refused with the error on the form's tab; the
    button on Nodes and checks clears the hold and lands on that tab, where the node serves again; Now then has
    nothing left."""
    held = harness["held"]
    p = account("admin", js=True)
    p.goto("/account/ops?tab=nodes")
    form = p.locator(f'#holds tr[data-hold="{held}"] form')
    assert form.locator("input[name=tab]").get_attribute("value") == "nodes"
    real = form.locator("input[name=at]").get_attribute("value")
    form.locator("input[name=at]").evaluate("e => e.value = '2020-01-01T00:00:00Z'")  # not the hold the page showed
    form.get_by_role("button").click()
    expect(p.locator("#ops-error")).to_be_visible()
    expect(p.locator(".tabs [aria-current]")).to_have_attribute("data-tab", "nodes")
    assert p.locator('meta[http-equiv="refresh"]').count() == 0, "the error page would reload the form's address"
    expect(p.locator(f'#holds tr[data-hold="{held}"] input[name=at]')).to_have_value(real)
    # The card on Now has the same form, for its own tab.
    p.goto("/account/ops")
    card = p.locator(f'#warnings li[data-rule="node-held"][data-subject="{held}"]')
    assert card.locator("input[name=tab]").get_attribute("value") == "now"
    card.get_by_role("link", name="See the evidence").click()
    expect(p).to_have_url(re.compile(r"/account/ops\?tab=nodes#holds$"))
    p.locator(f'#holds tr[data-hold="{held}"]').get_by_role("button", name=f"Clear the file-upload hold of {held}").click()
    expect(p).to_have_url(re.compile(r"/account/ops\?tab=nodes$"))
    expect(p.locator("#ops-error")).to_have_count(0)
    expect(p.locator("#holds")).to_have_count(0)
    expect(p.locator("#flag-summary")).to_contain_text("No node is held and none has a failed check, of 9 connected.")
    expect(p.locator(f'#nodes tr[data-node="{held}"] .badge.held')).to_have_count(0)
    expect(p.locator('.tabs [data-tab="nodes"] [data-count]')).to_have_count(0)
    p.goto("/account/ops")
    expect(p.locator("#warnings")).to_contain_text("Nothing needs you")
    expect(p.locator("#warnings li.need")).to_have_count(0)
