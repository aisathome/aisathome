"""The gateway's account page (gateway/account_http.go), in a browser: its three tabs, the table of nodes, the
BOINC card that folds to one line, forms that come back to their tab and old #links; what each node works on and
how fast, and the refresh of those columns.

No GPU, GitHub or BOINC needed: e2e/cmd/account-harness serves the real gateway with made-up accounts (stand-ins
for GitHub sign-in, the BOINC connector and the nodes' engines) and prints a session cookie for each. The page works
without a script (its one script file only refreshes the table of nodes), so most of this runs with JavaScript off. The test builds the harness from this checkout with Go.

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
    p = account("two", js=True)  # only for the checks' own evaluate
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
    expect(first.locator("[data-node-work]")).to_contain_text("Working on now: API request; prove2me · t7-F01")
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


def row(p, key):
    return p.locator(f'#nodes tr[data-live-row="{key}"]')


SPEED = re.compile(r"^\d+\.\d tokens/s$")


def test_working_on_now_and_speed(account):
    """Each node's row says what it works on now and its average speed, an installer node and a BOINC computer
    alike, without a script: a science task by name with a link to its place on the project's page, people's requests
    as a count only, "Nothing" on an idle node and a dash on one that is not connected."""
    p = account("many")
    p.goto("/account")
    expect(p.locator("#nodes tr.node-head th")).to_have_text(["Node", "Status", "Working on now", "Speed", "Credit today", "Credit total"])
    nodes = p.locator("#nodes tr[data-node-id]")
    busy = nodes.nth(0)  # the connected installer node: a science task and a person's request
    expect(busy.locator("[data-live-work]")).to_have_text("prove2me · t7-F01 (Harness.sum_comm); 1 chat or API request")
    expect(busy.locator("[data-live-work] a")).to_have_attribute("href", "/science/prove2me/#leaf-F01")
    expect(busy.locator("[data-live-speed]")).to_have_text(SPEED)
    expect(nodes.nth(1).locator("[data-live-work]")).to_have_text("—")  # offline
    expect(nodes.nth(1).locator("[data-live-speed]")).to_have_text("—")
    expect(row(p, "boinc:501").locator("[data-live-work]")).to_have_text("prove2me · t7-F01 (Harness.sum_comm)")
    expect(row(p, "boinc:501").locator("[data-live-speed]")).to_have_text(SPEED)
    expect(row(p, "boinc:504").locator(".badge")).to_have_text("working")  # connected, and nothing asks for its model
    expect(row(p, "boinc:504").locator("[data-live-work]")).to_have_text("Nothing")
    expect(row(p, "boinc:504").locator("[data-live-speed]")).to_have_text("—")
    expect(row(p, "boinc:505").locator("[data-live-work]")).to_have_text("—")  # its last task ended
    expect(p.locator("[data-nodes-speed]")).to_have_text(re.compile(r"^Together about \d+\.\d tokens/s: the working nodes' average speeds, added up\.$"))
    hint = p.locator("#nodes p.hint").first
    expect(hint).to_contain_text("an average, not a live meter")
    expect(hint).to_contain_text("never what was asked or answered, nor who asked")
    text = p.locator("#nodes").inner_text()
    assert "question" not in text and "harness-runner" not in text, "the table shows a request's content or the project's runner"


def test_use_tab_says_what_my_nodes_are(account):
    """An account whose only node is a BOINC computer sees it working on Contribute; the Use tab says that BOINC
    computers are not "my nodes" for routing, and warns before and after it picks "Only my nodes"."""
    p = account("boinconly")
    p.goto("/account")
    expect(p.locator("#summary .sum-nodes")).to_have_text("Your node is working")
    expect(row(p, "boinc:640").locator("[data-live-work]")).to_contain_text("prove2me · t7-F01")
    p.goto("/account?tab=use")
    routing = p.locator("#routing")
    expect(routing.locator("[data-my-nodes]")).to_contain_text("BOINC computers do not count, yours neither")
    warning = routing.locator("[data-only-warning]")
    expect(warning).to_have_text("With Only my nodes, your requests would not be answered: none of your nodes counts as yours here.")
    assert routing.get_by_role("radio", name="Only my nodes").get_attribute("aria-describedby") == warning.get_attribute("id")
    expect(routing).not_to_contain_text("You have no nodes")
    routing.get_by_role("radio", name="Only my nodes").check()
    routing.get_by_role("button", name="Save").click()
    expect(routing.get_by_role("radio", name="Only my nodes")).to_be_checked()
    expect(warning.locator("strong")).to_have_text("None of your nodes counts as yours here, so your requests cannot be answered.")
    routing.get_by_role("radio", name="My nodes first, then any").check()
    routing.get_by_role("button", name="Save").click()
    expect(warning).to_contain_text("would not be answered")

    p = account("many")  # an installer node of its own: nothing to warn of
    p.goto("/account?tab=use")
    expect(p.locator("#routing [data-only-warning]")).to_have_count(0)
    expect(p.locator("#routing [data-my-nodes]")).to_contain_text("(you have 3)")


def hide(p, hidden):
    p.evaluate("""h => { Object.defineProperty(document, "hidden", {configurable: true, get: () => h});
                         document.dispatchEvent(new Event("visibilitychange")); }""", hidden)


def test_the_table_refreshes_itself(account):
    """With its script, the Contribute tab asks the gateway what the nodes do every 15 seconds, never sooner, and
    rewrites the rows as text: nothing an answer carries becomes markup or a link off the site. It stops while the tab
    is hidden, waits longer after an error and stops for good when signed out. The browser enforces the page's CSP
    here, so the script and its request are the ones the CSP names."""
    p = account("many", js=True)
    blocked, asked = [], []
    p.on("console", lambda m: blocked.append(m.text) if "Content Security Policy" in m.text else None)
    p.on("request", lambda r: asked.append(r.url) if "/account/nodes/live" in r.url else None)
    p.clock.install()
    p.goto("/account")
    state = p.locator("[data-live-state]")
    expect(state).to_have_text("As of this page load.")
    expect(p.locator("[data-live-how]")).to_contain_text("refresh every 15 seconds while this tab is in view")
    before = p.locator("#nodes table.nodes").inner_text()
    p.clock.fast_forward(14_000)
    p.wait_for_timeout(300)
    assert not asked, "the page asked before 15 seconds had passed"
    # The first refresh, from the real gateway: the rows read as they did when the page was rendered.
    p.clock.fast_forward(1_500)
    expect(state).to_have_text(re.compile(r"^Updated .+\.$"))
    assert len(asked) == 1 and p.locator("#nodes table.nodes").inner_text() == before
    assert not blocked, f"the page's CSP blocked something: {blocked}"

    # An answer with markup in every field stays text, and only a path on this site becomes a link.
    evil = '<img src=x onerror="document.title=1">'
    node = p.locator("#nodes tr[data-node-id]").first.get_attribute("data-live-row")
    answer = {"summary": "1 of 10 nodes are working " + evil, "working": 1, "total": 10, "speed": "7.5 tokens/s",
              "nodes": [{"key": node, "status": "busy " + evil, "badge": 'x" onmouseover="1', "note": evil, "connected": True,
                         "science": [{"text": "alpha " + evil, "detail": evil, "href": "javascript:document.title=1"},
                                     {"text": "beta", "href": "//evil.example/x"}, {"text": "tab", "href": "/\t/evil.example/x"},
                                     {"text": "line", "href": "/\n/evil.example/x"}, {"text": "back", "href": "/\\evil.example/x"},
                                     {"text": "gamma", "href": "/science/prove2me/#leaf-F01"}],
                         "people": "2 chat or API requests " + evil, "speed": "7.5 tokens/s " + evil},
                        {"key": "boinc:501", "status": "waiting", "badge": "offline", "connected": False}]}
    p.route("**/account/nodes/live", lambda r: r.fulfill(json=answer))
    p.clock.fast_forward(15_000)
    first = row(p, node)
    expect(first.locator("[data-live-work]")).to_have_text(f"alpha {evil} ({evil}); beta; tab; line; back; gamma; 2 chat or API requests {evil}")
    expect(first.locator("[data-live-work] a")).to_have_count(1)
    expect(first.locator("[data-live-work] a")).to_have_attribute("href", "/science/prove2me/#leaf-F01")
    expect(first.locator("[data-live-status] .badge")).to_have_text("busy " + evil)
    assert first.locator("[data-live-status] .badge").get_attribute("class") == "badge"
    expect(first.locator("[data-live-status] .sub")).to_have_text(evil)
    expect(first.locator("[data-live-speed]")).to_have_text("7.5 tokens/s " + evil)
    expect(row(p, "boinc:501").locator("[data-live-work]")).to_have_text("—")
    expect(row(p, "boinc:501").locator(".badge")).to_have_text("waiting")
    expect(p.locator("#summary .sum-nodes")).to_have_text("1 of 10 nodes are working " + evil)
    assert p.locator("#summary .sum-nodes").get_attribute("data-nodes-working") == "1/10"
    expect(p.locator("[data-speed-sum]")).to_have_text("7.5 tokens/s")
    expect(state).to_contain_text("Your list of nodes has changed: reload the page to see it.")  # 8 rows were not in the answer
    assert p.locator("main img").count() == 0 and p.title() == "Your account · AIs@home"
    assert len(asked) == 2

    # Hidden: nothing is asked. In view again: at once when the last answer is older than 15 seconds.
    hide(p, True)
    p.clock.fast_forward(60_000)
    p.wait_for_timeout(300)
    assert len(asked) == 2, "the page asked while it was hidden"
    hide(p, False)
    for _ in range(50):
        if len(asked) == 3:
            break
        p.wait_for_timeout(100)
    assert len(asked) == 3, "back in view, the page did not ask at once"

    # An error: the wait doubles (30 seconds, then 60), and the page says so; a good answer brings 15 back.
    p.unroute("**/account/nodes/live")
    p.route("**/account/nodes/live", lambda r: r.fulfill(status=500, body="no"))
    p.clock.fast_forward(15_000)
    expect(state).to_have_text(re.compile(r"^Could not refresh \(showing .+\); trying again in 30 seconds\.$"))
    assert len(asked) == 4
    p.clock.fast_forward(29_000)
    p.wait_for_timeout(300)
    assert len(asked) == 4, "the page did not wait longer after an error"
    p.clock.fast_forward(1_500)
    expect(state).to_contain_text("trying again in 60 seconds")
    assert len(asked) == 5

    # A good answer after the errors: the page is back at 15 seconds, not at the longer wait.
    p.unroute("**/account/nodes/live")
    p.route("**/account/nodes/live", lambda r: r.fulfill(json=answer))
    p.clock.fast_forward(60_500)
    expect(state).not_to_contain_text("Could not refresh")
    assert len(asked) == 6
    p.clock.fast_forward(14_000)
    p.wait_for_timeout(300)
    assert len(asked) == 6, "the page asked before 15 seconds had passed after it recovered"
    p.clock.fast_forward(1_500)
    for _ in range(50):
        if len(asked) == 7:
            break
        p.wait_for_timeout(100)
    assert len(asked) == 7, "after a good answer the page did not return to 15 seconds"
    p.wait_for_timeout(300)  # that answer is in before the next one is set up

    # Signed out: it says so and never asks again.
    p.unroute("**/account/nodes/live")
    p.route("**/account/nodes/live", lambda r: r.fulfill(status=401, json={"error": "not signed in"}))
    p.clock.fast_forward(15_500)
    expect(state).to_contain_text("Not refreshing any more")
    p.clock.fast_forward(600_000)
    p.wait_for_timeout(300)
    assert len(asked) == 8
    assert not blocked, f"the page's CSP blocked something: {blocked}"


def test_only_the_table_s_tab_loads_a_script(account):
    """The refresh is on the tab with the table and nowhere else: not on the other tabs, not without a node, and
    not on a page that shows a secret once."""
    def scripts(p):
        return p.locator("script").count(), p.locator("script[src]").count()

    p = account("many", js=True)
    asked = []
    p.on("request", lambda r: asked.append(r.url) if "/account/nodes/live" in r.url or r.url.endswith(".js") else None)
    p.goto("/account")
    assert scripts(p) == (2, 1) and len(asked) == 1  # the attach command's Copy script (in the page), and the refresh
    asked.clear()
    for tab in ("use", "account"):
        p.goto(url(tab))
        assert scripts(p) == (0, 0), f"the {tab} tab has a script"
    p.goto("/account?tab=use")
    p.get_by_role("button", name="Create a key").click()
    expect(p.get_by_text("You will not see this again")).to_be_visible()
    assert scripts(p) == (1, 0), "the page with a new key has more than its Copy script"
    p.get_by_role("button", name="Done").click()
    assert not asked, f"a page without the table loaded the refresh: {asked}"
    p.goto("/account")
    asked.clear()
    p.locator("#nodes").get_by_role("button", name="Add a node").click()
    expect(p.get_by_text("You will not see this again")).to_be_visible()
    assert scripts(p) == (1, 0), "the page with a new node token has more than its Copy script"
    assert not asked, f"the page with a new node token loaded the refresh: {asked}"
    p = account("linked", js=True)  # no node yet: only the attach command's Copy script
    p.goto("/account")
    assert scripts(p) == (1, 0), "an account without a node loads the refresh"


STATES = [(None, ("",)), ("new", TABS), ("linked", ("",)), ("two", TABS), ("many", ("",)), ("waitlisted", ("",)),
          ("boinconly", ("", "use"))]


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


# ---- the header's links and the footer (gateway/page.go), which follow the website's

NAV = ["Science", "Run a node", "Network", "Docs", "Chat", "Account"]


@pytest.mark.parametrize("state", [None, "linked"])
def test_header_links_and_footer_follow_the_site(account, state):
    """From 64rem (1024 px) the header shows the six main links in the site's order, on one line beside the whole
    wordmark, signed in or not; one pixel below, the menu button has them. Community, the dev log and About are in
    the footer."""
    page = account(state, size=(1280, 800))
    page.goto("/account")
    links = page.locator("header nav.head-nav a")
    for width in (1280, 1024):
        page.set_viewport_size({"width": width, "height": 800})
        expect(links).to_have_text(NAV)
        assert all(a.is_visible() for a in links.all()), f"{width} px: the header's links"
        expect(page.locator("details.head-menu > summary")).to_be_hidden()
        row = page.evaluate("""() => {
            const name = document.querySelector('.brand span'), nav = document.querySelector('.head-nav');
            return {cut: name.scrollWidth > name.clientWidth, height: nav.getBoundingClientRect().height,
                line: parseFloat(getComputedStyle(nav.querySelector('a')).lineHeight),
                right: document.querySelector('.head-right').getBoundingClientRect().right, wide: document.documentElement.scrollWidth};
        }""")
        assert not row["cut"] and row["height"] < 2 * row["line"] and row["right"] <= width and row["wide"] <= width, f"{width} px: {row}"
    page.set_viewport_size({"width": 1023, "height": 800})
    assert not any(a.is_visible() for a in links.all()), "1023 px: the links are still in the header"
    page.locator("details.head-menu > summary").click()
    expect(page.locator(".menu-pane nav a")).to_have_text(NAV)
    for label, href in [("Community", "/community/"), ("Dev log", "/devlog/"), ("About", "/about/")]:
        expect(links.filter(has_text=label)).to_have_count(0)
        expect(page.locator("footer.site-foot").get_by_role("link", name=label, exact=True)).to_have_attribute("href", href)
