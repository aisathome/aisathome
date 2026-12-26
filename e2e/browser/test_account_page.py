"""The gateway's account page (gateway/account_http.go), in a browser: its three tabs, the table of nodes, the
BOINC card that folds to one line, forms that come back to their tab and old #links.

No GPU, GitHub or BOINC needed: e2e/cmd/account-harness serves the real gateway with made-up accounts (stand-ins
for GitHub sign-in, the BOINC connector and the nodes' engines) and prints a session cookie for each. The page runs
no script, so most of this runs with JavaScript off. The test builds the harness from this checkout with Go.

  cd e2e/browser && uv run --with-requirements requirements.txt pytest -q test_account_page.py

ACCOUNT_SHOTS=<folder> also writes pictures of every state there (wide and phone, light and dark).

SPDX-License-Identifier: Apache-2.0
"""
import json
import os
import re
import shutil
import subprocess
from pathlib import Path

import pytest
from playwright.sync_api import expect

SRC = Path(__file__).resolve().parents[2]
WIDE, PHONE = (1400, 900), (390, 844)
TABS = ("", "use", "account")


def _go() -> str:
    for g in (os.environ.get("GO"), shutil.which("go"), str(Path.home() / ".local/go/bin/go")):
        if g and Path(g).exists():
            return g
    if os.environ.get("CI"):
        pytest.fail("no Go to build the account harness")
    pytest.skip("no Go to build the account harness")


@pytest.fixture(scope="module")
def harness(tmp_path_factory):
    tmp = tmp_path_factory.mktemp("account")
    exe = tmp / "account-harness"
    subprocess.run([_go(), "build", "-o", str(exe), "./e2e/cmd/account-harness"], cwd=SRC, check=True,
                   env={**os.environ, "CGO_ENABLED": "0"}, timeout=600)
    data = tmp / "data"
    data.mkdir()
    proc = subprocess.Popen([str(exe), "-dir", str(data)], stdout=subprocess.PIPE, stderr=open(tmp / "harness.log", "w"),
                            text=True)
    line = proc.stdout.readline()
    assert line.startswith("{"), f"harness did not start: {line!r}, see {tmp / 'harness.log'}"
    yield json.loads(line)
    proc.terminate()
    proc.wait(timeout=10)


@pytest.fixture
def account(browser, harness):
    """account(state, size=WIDE, js=False, scheme=None) -> a page signed in as the harness's account in that state
    (None: signed out), with relative URLs on the harness."""
    opened = []

    def make(state, size=WIDE, js=False, scheme=None):
        ctx = browser.new_context(base_url=harness["base"], viewport={"width": size[0], "height": size[1]},
                                  java_script_enabled=js, color_scheme=scheme)
        ctx.set_default_timeout(15_000)
        opened.append(ctx)
        if state:
            name, value = harness["sessions"][state].split("=", 1)
            ctx.add_cookies([{"name": name, "value": value, "url": harness["base"]}])
        return ctx.new_page()

    yield make
    for c in opened:
        c.close()


def url(tab: str) -> str:
    return "/account" + (f"?tab={tab}" if tab else "")


def test_three_tabs_without_a_script(account):
    """Contribute is the default and what an unknown tab shows; Use and Account are links to pages of their own, and
    each part of the page is on one of them."""
    p = account("two")
    p.goto("/account")
    tabs = p.get_by_role("navigation", name="Account sections")
    expect(tabs.get_by_role("link")).to_have_text(["Contribute", "Use", "Account"])
    expect(tabs.locator("[aria-current]")).to_have_text("Contribute")
    expect(p.get_by_role("heading", name="Your nodes", exact=True)).to_be_visible()
    expect(p.locator("#keys, #contact")).to_have_count(2)  # only the notes for old links, unseen
    expect(p.locator("#keys")).to_be_hidden()

    tabs.get_by_role("link", name="Use").click()
    expect(p).to_have_url(re.compile(r"/account\?tab=use$"))
    expect(tabs.locator("[aria-current]")).to_have_text("Use")
    expect(p.locator("#use")).to_contain_text("of 5,000,000 tokens")
    expect(p.locator("#use").get_by_role("link", name="Open the chat")).to_be_visible()
    expect(p.locator("#routing").get_by_role("radio", name="My nodes first, then any")).to_be_checked()
    expect(p.locator("#keys tr")).to_have_count(2)
    expect(p.locator("#nodes")).to_have_count(0)

    tabs.get_by_role("link", name="Account", exact=True).click()
    expect(p).to_have_url(re.compile(r"/account\?tab=account$"))
    expect(p.get_by_label("Username")).to_have_value("nordlys_gpu")
    expect(p.locator("#contact strong.addr")).to_have_text("nordlys@example.org")
    rows = p.locator("#sign-in tr")
    expect(rows.nth(1)).to_contain_text("GitHub")
    expect(rows.nth(2)).to_contain_text("BOINC user 218")
    expect(p.get_by_role("button", name="Sign out")).to_be_visible()

    p.goto("/account?tab=nonsense")
    expect(tabs.locator("[aria-current]")).to_have_text("Contribute")
    expect(p.get_by_role("button", name="Sign out")).to_have_count(0)


def test_two_boinc_computers_on_one_screen(account):
    """A linked account with two BOINC computers reads its nodes without scrolling: the summary and the table are in
    the first screen, the BOINC card is one line, and a computer's tasks and the attach command open on a click."""
    p = account("two", js=True)  # only for the checks' own evaluate: the page has no script here
    p.goto("/account")
    expect(p.locator("#summary")).to_contain_text("1 of 2 nodes are working")
    expect(p.locator("#summary dl")).to_contain_text("997,985")
    table = p.locator("#nodes table.nodes")
    rows = table.locator("tr.node-main")
    expect(rows).to_have_count(2)
    expect(rows.nth(0)).to_contain_text("NVIDIA GeForce RTX 4090, 24 GB")
    expect(rows.nth(0)).to_contain_text("BOINC, computer 412")
    expect(rows.nth(0).locator(".badge")).to_have_text("working")
    expect(rows.nth(0)).to_contain_text("802,115")
    expect(rows.nth(1).locator(".badge")).to_have_text("waiting")
    expect(rows.nth(1)).to_contain_text("Last task ended")
    box = table.bounding_box()
    assert box["y"] + box["height"] <= WIDE[1], f"the nodes end at {box['y'] + box['height']:.0f} px, below the first screen"
    assert p.locator("#nodes").bounding_box()["y"] < p.locator("#connector-boinc").bounding_box()["y"]

    tasks = p.locator('[data-host-now="boinc:412"]')
    expect(tasks.locator("[data-pilot-id]").first).to_be_hidden()
    tasks.locator("summary").click()
    expect(tasks.locator("[data-pilot-id]")).to_have_count(3)
    expect(tasks.locator("th").first).to_have_text("BOINC task")
    expect(tasks).to_contain_text("Its credit is final 6 hours after that")

    card = p.locator("#connector-boinc")
    expect(card.locator("[data-connector-set-up]")).to_have_text(re.compile(r"^BOINC is set up\. Linked to BOINC user 218 \(claimed\)\.\s*$"))
    expect(card.locator("[data-attach-command]")).to_be_hidden()
    expect(card.get_by_label("BOINC account key")).to_be_hidden()
    card.locator("details.manage > summary").click()
    expect(card.locator("[data-attach-command]")).to_have_text(re.compile(r"^boinccmd --project_attach https://boinc\.example\.org/proj/ 218_"))
    expect(card.locator("details.more > summary")).to_have_text("Changed your BOINC password or email? Update the key")
    card.locator("[data-credit-note] summary").click()
    expect(card.locator("[data-credit-note]")).to_contain_text("997,985 credit here")
    expect(p.locator("#serve")).to_contain_text("hardened, not confidential")
    expect(p.locator("#serve").get_by_role("radio").first).to_be_hidden()
    p.locator("#serve [data-serve-change] > summary").click()
    expect(p.locator("#serve").get_by_role("radio", name=re.compile("^Science only"))).to_be_checked()


def test_setup_shows_until_a_first_task(account):
    """Linked but no task yet: the BOINC card shows the attach command; no account at BOINC: the form to make one.
    Neither has a table of nodes yet."""
    p = account("linked")
    p.goto("/account")
    card = p.locator("#connector-boinc")
    expect(card).to_contain_text("Linked to BOINC user 211")
    expect(card.locator("[data-attach-command]")).to_be_visible()
    expect(card.locator("[data-connector-set-up], details.manage")).to_have_count(0)
    expect(card.locator("[data-no-tasks]")).to_be_visible()
    expect(p.locator("#nodes")).to_contain_text("No nodes yet.")
    expect(p.locator("#summary")).to_have_count(0)

    p = account("new")
    p.goto("/account")
    expect(p.locator("#connector-boinc [data-run-form]").get_by_role("button", name="Run on BOINC")).to_be_visible()
    expect(p.locator("#nodes").get_by_role("button", name="Add a node")).to_be_visible()


def test_many_nodes_in_one_table(account):
    """Installer nodes and BOINC computers are rows of the same table; an installer node's id and its Delete are
    under its Details."""
    p = account("many")
    p.goto("/account")
    expect(p.locator("#summary")).to_contain_text("5 of 10 nodes are working")
    expect(p.locator("#nodes tr.node-main")).to_have_count(10)
    expect(p.locator("#nodes tr[data-node-id]")).to_have_count(3)
    expect(p.locator("#nodes tr[data-host]")).to_have_count(7)
    first = p.locator("#nodes tr.node-now").first
    expect(first.get_by_role("button", name="Delete this node")).to_be_hidden()
    first.locator("details.node-details > summary").click()
    expect(first.locator("[data-node-details] code")).to_be_visible()
    expect(first.locator("[data-node-work]")).to_contain_text("Working on now: nothing")
    first.locator("summary", has_text="Delete").click()
    expect(first.get_by_role("button", name="Delete this node")).to_be_visible()


def test_forms_come_back_to_their_tab(account):
    """A saved form lands on the tab it is on, at its card; a refused one shows the error on that tab."""
    p = account("new")
    p.goto("/account?tab=use")
    routing = p.locator("#routing")
    routing.get_by_role("radio", name="Any node").check()
    routing.get_by_role("button", name="Save").click()
    expect(p).to_have_url(re.compile(r"/account\?tab=use#routing$"))
    expect(routing.get_by_role("radio", name="Any node")).to_be_checked()

    p.get_by_role("button", name="Create a key").click()
    expect(p.get_by_text("You will not see this again")).to_be_visible()
    expect(p.get_by_role("navigation", name="Account sections")).to_have_count(0)
    p.get_by_role("button", name="Done").click()
    expect(p).to_have_url(re.compile(r"/account\?tab=use#keys$"))
    p.locator("#keys").get_by_role("button", name="Revoke").click()
    expect(p).to_have_url(re.compile(r"/account\?tab=use#keys$"))
    expect(p.get_by_text("No keys yet.")).to_be_visible()

    p.goto("/account?tab=account")
    p.get_by_label("Username").fill("see https://example.org")
    p.locator("form[action='/account/username'] button").click()
    expect(p.locator(".card.err")).to_be_visible()
    expect(p.locator(".tabs [aria-current]")).to_have_text("Account")
    p.get_by_label("Username").fill("ada-harness")
    p.locator("form[action='/account/username'] button").click()
    expect(p).to_have_url(re.compile(r"/account\?tab=account#username-card$"))
    expect(p.get_by_label("Username")).to_have_value("ada-harness")

    p.goto("/account")
    serve = p.locator("#serve")
    serve.locator("[data-serve-change] > summary").click()
    serve.get_by_role("button", name="Save").click()
    expect(p).to_have_url(re.compile(r"/account#serve$"))
    p.locator("#nodes").get_by_role("button", name="Add a node").click()
    expect(p.get_by_text("You will not see this again")).to_be_visible()
    p.get_by_role("button", name="Done").click()
    expect(p).to_have_url(re.compile(r"/account\??#nodes$"))
    expect(p.locator("#nodes tr[data-node-id]")).to_have_count(1)

    # The theme control returns to the tab it was used on.
    p.goto("/account?tab=use")
    p.locator(".head-right details.theme summary").click()
    p.locator(".head-right button[value=light]").click()
    expect(p).to_have_url(re.compile(r"/account\?tab=use$"))
    assert p.locator("html").get_attribute("data-theme") == "light"


@pytest.mark.parametrize("old, tab", [("use", "use"), ("keys", "use"), ("routing", "use"), ("username-card", "account"),
                                      ("contact", "account")])
def test_old_links_to_parts_that_moved(account, old, tab):
    """/account#<id> for a part that is on another tab now shows a note with a link to it; the link opens the tab at
    the part."""
    p = account("two")
    p.goto("/account#" + old)
    note = p.locator(f"p.moved#{old}")
    expect(note).to_be_visible()
    expect(p.locator("p.moved:visible")).to_have_count(1)
    note.get_by_role("link").click()
    expect(p).to_have_url(re.compile(rf"/account\?tab={tab}#{old}$"))
    expect(p.locator(f"div.card#{old}")).to_be_in_viewport()


@pytest.mark.parametrize("old", ["nodes", "serve", "connector-boinc"])
def test_old_links_to_parts_on_the_default_tab(account, old):
    p = account("two")
    p.goto("/account#" + old)
    expect(p.locator(f"div.card#{old}")).to_be_visible()
    expect(p.locator("p.moved:visible")).to_have_count(0)


def test_signed_out_and_waitlisted_have_no_tabs(account):
    p = account(None)
    p.goto("/account?tab=use")
    expect(p.get_by_role("heading", name="Sign in")).to_be_visible()
    expect(p.locator(".tabs")).to_have_count(0)
    p = account("waitlisted")
    p.goto("/account")
    expect(p.get_by_role("heading", name="You are on the waitlist")).to_be_visible()
    expect(p.locator(".tabs")).to_have_count(0)
    expect(p.get_by_role("button", name="Sign out")).to_be_visible()


STATES = [(None, ("",)), ("new", TABS), ("linked", ("",)), ("two", TABS), ("many", ("",)), ("waitlisted", ("",))]


def test_no_sideways_scroll_on_a_phone(account):
    """At phone width no state of the page is wider than the screen, with every disclosure open."""
    for state, tabs in STATES:
        p = account(state, size=PHONE, js=True)
        for tab in tabs:
            p.goto(url(tab))
            p.evaluate("document.querySelectorAll('main details').forEach(d => d.open = true)")
            wide, view = p.evaluate("[document.documentElement.scrollWidth, document.documentElement.clientWidth]")
            assert wide <= view, f"{state or 'signed out'} {tab or 'contribute'}: the page is {wide} px wide on a {view} px screen"


@pytest.mark.skipif(not os.environ.get("ACCOUNT_SHOTS"), reason="pictures only on request (ACCOUNT_SHOTS=<folder>)")
def test_pictures(account):
    out = Path(os.environ["ACCOUNT_SHOTS"])
    out.mkdir(parents=True, exist_ok=True)
    for size, size_name in ((WIDE, "wide"), (PHONE, "phone")):
        for scheme in ("dark", "light"):
            for state, tabs in STATES:
                p = account(state, size=size, scheme=scheme)
                for tab in tabs:
                    p.goto(url(tab))
                    name = f"{state or 'signed-out'}-{tab or 'contribute'}" if state else "signed-out"
                    p.screenshot(path=str(out / f"{name}-{size_name}-{scheme}.png"), full_page=True)
