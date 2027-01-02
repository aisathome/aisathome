"""The leaderboard (/leaderboard/), the home page's blocks around it (the top volunteers, "The network now", the line
naming the newest dev log post, the community links) and what the network page keeps, against site/dist with fixed
answers of the gateway's public GET /v1/stats/credit and /v1/stats. The names below are made up.

SPDX-License-Identifier: Apache-2.0
"""
import json
import re

import pytest
from conftest import gateway_answer
from playwright.sync_api import expect

BOINC = "https://boinc.aisathome.org/aisathome/"
CREDIT = "**/v1/stats/credit"
HTML_NAME = '<img src=x onerror="document.title=1"> & <b>Tinkerhale</b>'
NAMES = ["nordlys_gpu", "quietfan_no", HTML_NAME, "volt_and_vim", "OldRig42", "marrow.pine", "Kestrel-9", "a" * 32]


def row(i: int, name) -> dict:
    return {"rank": i + 1, "name": name, "total_credit": round(16_520_077.3 / (i + 1), 1), "today": 0 if i == 6 else 40_035.5 - i,
            "recent_average": 38_900.4 - i, "nodes": 1 if i else 3}


def credit(top: list | None = None, anonymous: int = 20) -> str:
    """The gateway's answer (its own test's file) with these volunteers."""
    top = [row(i, n) for i, n in enumerate(NAMES)] if top is None else top
    return json.dumps(gateway_answer("credit.json", {"top": top, "updated": "2026-11-28T13:45:10Z",
                                                     "anonymous.count": anonymous, "anonymous.credit": 11_099_945}))


def board_page(site_pages, url: str, body: str | None, status: int = 200, **kw):
    page = site_pages(**kw)
    if body is not None:
        page.route(CREDIT, lambda r: r.fulfill(status=status, content_type="application/json", body=body))
    page.goto(url)
    return page


def test_leaderboard_lists_the_named_volunteers(site_pages, dist_url):
    """/leaderboard/ lists every volunteer the gateway names, in its order: rank, name, nodes, credit today, the recent
    average and the total. A name is text, never HTML. Under the list: how many more have credit and no username, and the
    time of the numbers."""
    page = board_page(site_pages, dist_url + "/leaderboard/", credit())
    expect(page.locator("h1")).to_have_text("Leaderboard")
    board = page.locator("[data-leaderboard]")
    expect(board).to_be_visible()
    assert [t.strip() for t in board.locator("thead th").all_inner_texts()] == [
        "#", "VOLUNTEER", "NODES", "CREDIT TODAY", "RECENT AVERAGE A DAY", "CREDIT IN TOTAL"]
    rows = board.locator("[data-rows] tr")
    expect(rows).to_have_count(len(NAMES))
    assert [r.locator("th").text_content() for r in rows.all()] == NAMES
    assert [c.text_content() for c in rows.first.locator("th, td").all()] == ["1", "nordlys_gpu", "3", "40,036", "38,900", "16,520,077"]
    expect(rows.nth(2).locator("th[scope=row]")).to_have_text(HTML_NAME)
    expect(board.locator("[data-rows] :is(img, b)")).to_have_count(0)
    assert page.title() != "1", "a name ran as HTML"
    expect(board.locator("[data-anon]")).to_have_text(
        "20 more volunteers have credit and no username: 11,099,945 credit together, counted and not named.")
    expect(board.locator("[data-updated]")).to_have_text("13:45")
    expect(board.locator("[data-updated]")).to_have_attribute("datetime", "2026-11-28T13:45:10.000Z")
    expect(board.locator("[data-empty]")).to_be_hidden()


def test_leaderboard_lists_only_entries_with_a_name(site_pages, dist_url):
    """An entry without a name (the gateway sends none; a list that did would not be shown) is no row, and with
    nobody named the page says so instead of an empty table."""
    top = [row(0, "nordlys_gpu"), row(1, ""), row(2, None), {k: v for k, v in row(3, "x").items() if k != "name"}, row(4, "OldRig42")]
    page = board_page(site_pages, dist_url + "/leaderboard/", credit(top, anonymous=0))
    rows = page.locator("[data-leaderboard] [data-rows] tr")
    expect(rows).to_have_count(2)
    assert [r.locator("th").text_content() for r in rows.all()] == ["nordlys_gpu", "OldRig42"]
    expect(page.locator("[data-leaderboard] [data-anon]")).to_be_hidden()
    page = board_page(site_pages, dist_url + "/leaderboard/", credit([]))
    expect(page.locator("[data-leaderboard] [data-empty]")).to_have_text("No volunteer has chosen a username yet.")
    expect(page.locator("[data-leaderboard] table")).to_be_hidden()


def test_leaderboard_says_how_to_appear_and_links_boincs_lists(site_pages, dist_url):
    """Around the list, and there without it: what credit and a node are (credit is not money, said once), how to
    appear (the account page), BOINC's own top participants, top computers and teams, and the network's totals. The
    page is in the docs' sidebar and not among the header's links; nothing is loaded from elsewhere."""
    asked = []
    page = site_pages(width=1600)
    page.on("request", lambda r: asked.append(r.url))
    page.goto(dist_url + "/leaderboard/")
    main = page.locator(".sl-markdown-content")
    lead = main.locator("[data-leaderboard-lead]")
    expect(lead).to_contain_text("recognition in BOINC’s unit, not money")
    expect(lead).to_contain_text("A node is any computer whose GPU serves the network, through BOINC or the installer.")
    assert main.inner_text().count("not money") == 1
    how = main.locator("[data-leaderboard-how]")
    expect(how).to_contain_text("volunteers with an aisathome.org username, and nobody else")
    expect(how.locator("a").first).to_have_attribute("href", "https://aisathome.org/account")
    expect(how.locator('a[href="/network/"]')).to_have_count(1)
    boinc = main.locator("[data-leaderboard-boinc]")
    expect(boinc.get_by_role("link", name="Top participants")).to_have_attribute("href", BOINC + "top_users.php")
    expect(boinc.get_by_role("link", name="top computers")).to_have_attribute("href", BOINC + "top_hosts.php")
    teams = main.locator("[data-leaderboard-teams]")
    expect(teams).to_contain_text("Teams are a BOINC feature")
    expect(teams.get_by_role("link", name="BOINC teams")).to_have_attribute("href", BOINC + "team.php")
    expect(page.locator("[data-leaderboard]")).to_be_hidden()  # the gateway fails here: no list, no dashes
    expect(page.locator("header nav.top-links a[href='/leaderboard/']")).to_have_count(0)
    expect(page.locator("nav.sidebar ul.top-level a[href='/leaderboard/']")).to_have_attribute("aria-current", "page")
    elsewhere = [u for u in asked if not u.startswith((dist_url, "data:", "blob:"))]
    assert not elsewhere, elsewhere


@pytest.mark.parametrize("status,body", [(500, "no"), (200, "{}"), (200, '{"updated":"2026-11-28T12:00:00Z"}'), (200, "not json")])
def test_leaderboard_hidden_without_data(site_pages, dist_url, status, body):
    """A failing or broken answer shows no list at all, on the page and on the home page."""
    for path in ("/leaderboard/", "/"):
        page = board_page(site_pages, dist_url + path, body, status)
        page.wait_for_timeout(300)
        expect(page.locator("[data-leaderboard]")).to_be_hidden()
    expect(page.locator("[data-home-top]")).to_be_hidden()  # the home page's heading goes with its list


def test_no_name_is_in_the_build(site_pages, dist_url):
    """Without JavaScript the page has no list (a name is never written into the build, so a cleared username leaves
    with the gateway's next answer): it says where the same numbers are, and keeps its links."""
    page = site_pages(js=False)
    page.goto(dist_url + "/leaderboard/")
    expect(page.locator("[data-leaderboard]")).to_be_hidden()
    expect(page.locator("[data-rows] tr")).to_have_count(0)
    note = page.locator("[data-leaderboard-noscript]")
    expect(note).to_be_visible()
    expect(note.locator('a[href="/stats/"]')).to_have_count(1)
    expect(page.locator("[data-leaderboard-how]")).to_be_visible()
    expect(page.locator("[data-leaderboard-boinc]")).to_be_visible()


@pytest.mark.parametrize("scheme", ["dark", "light"])
@pytest.mark.parametrize("path,shown", [("/leaderboard/", len(NAMES)), ("/", 5)])
def test_the_list_fits_a_phone(site_pages, dist_url, path, shown, scheme):
    """On a phone a volunteer is two lines (rank, name and total; then nodes, today and the average in words), a
    32-character name wraps, and the page never scrolls sideways. Light and dark."""
    page = board_page(site_pages, dist_url + path, credit(), width=390, height=844, scheme=scheme)
    board = page.locator("[data-leaderboard]")
    expect(board).to_be_visible()
    rows = board.locator("[data-rows] tr")
    expect(rows).to_have_count(shown)
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), "the page scrolls sideways"
    for r in rows.all():
        cells = [c.bounding_box() for c in r.locator("th, td").all()]
        assert all(c["x"] >= 0 and c["x"] + c["width"] <= 390.5 for c in cells), f"a cell leaves the screen: {cells}"
        rank, name, nodes, today, avg, total = cells
        assert abs(rank["y"] - name["y"]) < 4 and total["x"] > name["x"], f"rank, name and total are not one line: {cells}"
        assert nodes["y"] >= name["y"] + name["height"] - 1, f"the nodes are not under the name: {cells}"
        assert abs(nodes["y"] - today["y"]) < 2 and abs(today["y"] - avg["y"]) < 2, f"nodes, today and average are not one line: {cells}"
    words = rows.first.evaluate("""tr => [...tr.querySelectorAll('td')].slice(1, 4).map(td =>
        getComputedStyle(td, '::before').content.replace(/^"|"$|none/g, '') + td.textContent + getComputedStyle(td, '::after').content.replace(/^"|"$|none/g, ''))""")
    assert words == ["3 nodes", "today 40,036", "average 38,900 a day"], words
    assert rows.nth(1).locator("td").nth(1).evaluate("td => getComputedStyle(td, '::after').content") == '" node"'


def test_a_wide_list_is_a_table(site_pages, dist_url):
    """On a desktop the list is a table: every row on one line, the numbers right-aligned under their headings."""
    page = board_page(site_pages, dist_url + "/leaderboard/", credit(), width=1600)
    board = page.locator("[data-leaderboard]")
    expect(board.locator("thead")).to_be_visible()
    heads = [h.bounding_box() for h in board.locator("thead th").all()]
    cells = [c.bounding_box() for c in board.locator("[data-rows] tr").first.locator("th, td").all()]
    assert max(c["y"] for c in cells) - min(c["y"] for c in cells) < 4, cells
    for h, c in list(zip(heads, cells))[2:]:
        assert abs((h["x"] + h["width"]) - (c["x"] + c["width"])) < 1.5, f"a number is not under its heading: {h} {c}"
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")


# ---- the home page

STATS = gateway_answer("stats.json", {"updated": "2026-11-13T16:10:23Z", "nodes.online": 9, "total.completed": 167_159, "total.tokens": 6_370_000_000,
                                       "today.prompt_tokens": 150_000_000, "today.completion_tokens": 3_000_000,
                                       "today.completed": 4_433, "nodes.slots": 9, "nodes.busy": 8, "total.since": "2026-10-06"})


def test_home_top_volunteers(site_pages, dist_url):
    """The home page shows the first five of the list under "Top volunteers", after "The network now", with a link to
    the whole leaderboard and one line on who is listed and how to appear."""
    page = board_page(site_pages, dist_url + "/", credit())
    block = page.locator("[data-home-top]")
    expect(block.locator("h2")).to_have_text("Top volunteers")
    rows = block.locator("[data-rows] tr")
    expect(rows).to_have_count(5)
    assert [r.locator("th").text_content() for r in rows.all()] == NAMES[:5]
    expect(block.locator("[data-rows] :is(img, b)")).to_have_count(0)
    whole = block.locator("[data-home-leaderboard]")
    expect(whole).to_contain_text("The whole leaderboard")
    expect(whole).to_have_attribute("href", "/leaderboard/")
    note = block.locator("p", has_text="Volunteers with an aisathome.org username")
    expect(note).to_contain_text("recognition in BOINC’s unit, not money")
    expect(note.get_by_role("link", name="Link your account")).to_have_attribute("href", "https://aisathome.org/account")
    expect(note.get_by_role("link", name="BOINC’s own top list")).to_have_attribute("href", BOINC + "top_users.php")
    expect(block.locator("[data-anon]")).to_have_count(0)
    whole.click()
    page.wait_for_url(dist_url + "/leaderboard/")
    expect(page.locator("[data-leaderboard] [data-rows] tr")).to_have_count(len(NAMES))


def test_home_network_now_shows_tokens(site_pages, dist_url):
    """"The network now": a heading with a link to the network page over the live numbers, which on the home page stand
    in three groups: right now (nodes online, GPU slots busy), today (tokens, prompt and answer together, and requests)
    and since the network's first day. A number the gateway does not send is left out; without numbers the heading is
    gone with the strip; the network page's strip has no groups."""
    page = site_pages()
    page.route("**/v1/stats", lambda r: r.fulfill(status=200, content_type="application/json", body=json.dumps(STATS)))
    page.goto(dist_url + "/")
    block = page.locator("[data-home-network]")
    expect(block.locator("h2")).to_have_text("The network now")
    expect(block.get_by_role("link", name=re.compile("The whole network, day by day"))).to_have_attribute("href", "/network/")
    strip = block.locator("[data-live-stats]")
    expect(strip).to_be_visible()
    groups = strip.locator(".live-group")
    assert [g.locator(".live-k").text_content() for g in groups.all()] == ["Right now", "Today", "Since 6 October 2026"]
    stats = lambda g: [(i.locator("dt").text_content(), i.locator("dd[data-stat]").text_content()) for i in g.locator(".live-item").all()]
    assert stats(groups.nth(0)) == [("Nodes online", "9"), ("GPU slots busy", "8 of 9")]
    assert stats(groups.nth(1)) == [("Tokens processed", "153M"), ("Requests served", "4.43K")]
    assert stats(groups.nth(2)) == [("Tokens processed", "6.37B"), ("Requests served", "167K")]
    top = page.locator("[data-home-top]")
    science, node = page.locator("[data-home-science]").bounding_box(), page.locator("[data-home-node]").bounding_box()
    assert science["y"] < block.bounding_box()["y"] < node["y"], "the network is not between the science and the node blocks"
    assert top.evaluate("e => e.previousElementSibling.matches('[data-home-network]')"), "the top volunteers do not follow the network"
    # An answer without today's numbers, the slots or the first day: the strip without them.
    old = {k: v for k, v in STATS.items() if k != "today"}
    old["nodes"] = {"online": 9}
    old["total"] = {k: v for k, v in STATS["total"].items() if k != "since"}
    page.route("**/v1/stats", lambda r: r.fulfill(status=200, content_type="application/json", body=json.dumps(old)))
    page.goto(dist_url + "/")
    expect(page.locator("[data-home-network] [data-live-stats]")).to_be_visible()
    expect(page.locator("[data-home-network] [data-stat-today]")).to_be_hidden()
    expect(page.locator("[data-home-network] [data-stat-slots]")).to_be_hidden()
    expect(page.locator("[data-home-network] .live-group").last.locator(".live-k")).to_have_text("Since the network started")
    page.unroute("**/v1/stats")
    page.goto(dist_url + "/")
    page.wait_for_timeout(300)
    expect(page.locator("[data-home-network]")).to_be_hidden()
    page.route("**/v1/stats", lambda r: r.fulfill(status=200, content_type="application/json", body=json.dumps(STATS)))
    page.goto(dist_url + "/network/")
    expect(page.locator("[data-live-stats]")).to_be_visible()
    expect(page.locator('[data-stat="tokens_today"]')).to_have_count(0)
    expect(page.locator(".live-group")).to_have_count(0)


@pytest.mark.parametrize("width", [390, 1400])
def test_home_names_the_newest_post_above_the_hero(site_pages, dist_url, width):
    """One line above the headline names the newest dev log post, with its date, and opens it. It is in the build (no
    gateway needed) and fits a phone."""
    page = site_pages(width=width, js=False)
    page.goto(dist_url + "/devlog/")
    newest = page.locator("[data-devlog-item] a").first.get_attribute("href")
    page.goto(dist_url + "/")
    line = page.locator("[data-home-new-post]")
    expect(line).to_contain_text("New in the dev log")
    assert re.fullmatch(r"\d{4}-\d\d-\d\d", line.locator("time").get_attribute("datetime"))
    link = line.locator("a")
    expect(link).to_have_attribute("href", newest)
    assert link.inner_text().strip(" →\n"), "no title"
    assert line.bounding_box()["y"] + line.bounding_box()["height"] <= page.locator("h1#_top").bounding_box()["y"], "the line is not above the headline"
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"
    assert link.get_attribute("href") == page.locator("[data-home-post-link]").first.get_attribute("href")


def test_home_community_block(site_pages, dist_url):
    """The home page ends with a "Community" block: who runs this in a sentence, and links to the message boards,
    Discord, the leaderboard and the community page."""
    page = site_pages()
    page.goto(dist_url + "/")
    block = page.locator("[data-home-community-block]")
    expect(block.locator("h2")).to_have_text("Community")
    expect(block).to_contain_text("One maintainer runs AIs@home, with volunteers who lend their GPUs.")
    links = block.locator("[data-home-community]")
    assert [a.get_attribute("href") for a in links.locator("a").all()] == [
        BOINC + "forum_index.php", "/discord/", "/leaderboard/", "/community/"]
    assert block.bounding_box()["y"] > page.locator("[data-home-devlog]").bounding_box()["y"]
    assert page.locator("[data-home-community]").count() == 1


# ---- the network page and the other ways in

def test_network_page_keeps_totals_and_points_to_the_leaderboard(site_pages, dist_url):
    """The network page has the credit totals, the corrections and the notes, and no list of volunteers: it links the
    leaderboard in its first lines and where the list was (#board-title, which older links use). The outdated sentence on
    cross-project ids is gone."""
    page = board_page(site_pages, dist_url + "/network/#board-title", credit())
    totals = page.locator("[data-credit-board]")
    expect(totals).to_be_visible()
    expect(totals.locator("h2")).to_have_text("Credit")
    expect(totals.locator("[data-sum]")).to_have_count(4)
    expect(totals.locator("[data-anon]")).to_contain_text("20 anonymous volunteers")
    expect(totals.locator("[data-corrections] li")).to_have_count(1)
    expect(page.locator("[data-rows], [data-leaderboard]")).to_have_count(0)
    main = page.locator(".sl-markdown-content")
    for name in NAMES[:2]:
        expect(main).not_to_contain_text(name)
    expect(page.locator('[data-network-leaderboard="lead"]')).to_have_attribute("href", "/leaderboard/")
    moved = page.locator('#board-title[data-network-leaderboard="moved"]')
    expect(moved).to_be_visible()
    expect(moved).to_contain_text("Looking for the top volunteers?")
    expect(moved.locator("a")).to_have_attribute("href", "/leaderboard/")
    expect(main).not_to_contain_text(re.compile("cross-project|CPID", re.I))
    expect(main.locator('a[href="/stats/"]')).to_have_count(1)


def test_other_pages_link_the_leaderboard(site_pages, dist_url):
    """The community page, the privacy notice and llms.txt name the leaderboard at its own address; the sitemap has it."""
    page = site_pages()
    page.goto(dist_url + "/community/")
    line = page.locator("[data-community-leaderboard]")
    expect(line.get_by_role("link", name="leaderboard")).to_have_attribute("href", "/leaderboard/")
    expect(page.locator("[data-community-teams]").get_by_role("link", name="Browse teams")).to_have_attribute("href", BOINC + "team.php")
    page.goto(dist_url + "/about/privacy/")
    expect(page.locator(".sl-markdown-content").get_by_role("link", name="leaderboard", exact=True)).to_have_attribute("href", "/leaderboard/")
    assert "https://aisathome.org/leaderboard/" in page.request.get(dist_url + "/llms.txt").text()
    assert "https://aisathome.org/leaderboard/</loc>" in page.request.get(dist_url + "/sitemap-0.xml").text()
