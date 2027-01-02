"""The website's own pages in a browser, from the build in site/dist (conftest.py: dist_url, site_pages): the dev log
(list, posts, feed, the home page's section, the menu link), the privacy notice and the operator terms, the node docs
(the two tiers, the update page, the Windows page, /node/'s sections), the footer and the about page's links, the live
strip's tokens label (with a fixed /v1/stats), the menu at every width, the network page's credit tiles with large
numbers (a fixed /v1/stats/credit), and the theme shared with the account pages (the cookie). What the pages say is
checked here, next to the pages, so a change of wording changes its test in the same pull request.

  cd e2e/browser && uv run --with-requirements requirements.txt pytest -q test_site_pages.py

SPDX-License-Identifier: Apache-2.0
"""
import json
import os
import re
import xml.etree.ElementTree as ET

import pytest
from conftest import DIST, SRC, gateway_answer
from playwright.sync_api import expect

ASSESSMENT = "/devlog/2-cases-for-ai-inference-at-home-for-science/"
GRIDCOIN = "/devlog/1-bringing-ai-into-the-boinc-gridcoin-environment/"
TAUCETI = "/devlog/3-ais-at-home-contributions-to-tau-ceti/"
STOPPING = "/devlog/4-stopping-the-tau-ceti-experiments/"
REDDIT = "https://www.reddit.com/r/aisathome/"
BOINC = "https://boinc.aisathome.org/aisathome/"
BOARDS = BOINC + "forum_index.php"


def list_items(page):
    return [(li.locator("time").get_attribute("datetime"), li.locator("a").first.get_attribute("href"))
            for li in page.locator("[data-devlog-item]").all()]


# ---- the dev log

def test_devlog_lists_posts_newest_first(site_pages, dist_url):
    page = site_pages()
    page.goto(dist_url + "/devlog/")
    expect(page.locator("h1")).to_have_text("Dev log")
    items = list_items(page)
    hrefs = [h for _, h in items]
    assert {TAUCETI, ASSESSMENT, GRIDCOIN} <= set(hrefs), f"posts listed: {hrefs}"
    dates = [d for d, _ in items]
    assert dates == sorted(dates, reverse=True), f"not newest first: {dates}"
    labels = [li.locator("[data-devlog-label]").text_content().strip() for li in page.locator("[data-devlog-item]").all()]
    numbers = [int(x.removeprefix("Dev log #")) for x in labels]
    assert numbers == sorted(numbers, reverse=True) and {1, 2, 3} <= set(numbers), f"labels: {labels}"
    for li in page.locator("[data-devlog-item]").all():  # number, title, date and a one-line summary
        assert li.locator("[data-devlog-summary]").text_content().strip(), "a post without a summary"


def test_devlog_shows_the_newest_post_first_and_larger(site_pages, dist_url):
    """The newest post is a card above the list ("Latest", its number, title, date, summary and a button that opens
    it); the older posts follow as a numbered list; the feed and the community page are one click away. On a phone
    nothing scrolls sideways and each date stays inside its row."""
    page = site_pages()
    page.goto(dist_url + "/devlog/")
    items = page.locator("[data-devlog-item]")
    latest = page.locator("[data-devlog-latest]")
    expect(latest).to_have_count(1)
    assert items.first.get_attribute("data-devlog-latest") is not None, "the card is not the first post"
    expect(latest.locator(".devlog-kicker")).to_contain_text("Latest")
    href = latest.locator("h2 a").get_attribute("href")
    number = href.split("/")[2].split("-")[0]
    expect(latest.locator("[data-devlog-label]")).to_have_text(f"Dev log #{number}")
    expect(latest.get_by_role("link", name=f"Read Dev log #{number}")).to_have_attribute("href", href)
    size = "el => parseFloat(getComputedStyle(el).fontSize)"
    assert latest.locator("h2").evaluate(size) > items.nth(1).locator("h2").evaluate(size), "the newest title is not larger"
    assert latest.bounding_box()["y"] < items.nth(1).bounding_box()["y"]
    expect(page.locator("[data-devlog-feed]")).to_have_attribute("href", "/devlog/rss.xml")
    talk = page.locator("[data-devlog-talk]")
    expect(talk.get_by_role("link", name="Community")).to_have_attribute("href", "/community/")
    expect(talk.get_by_role("link", name="r/aisathome")).to_have_attribute("href", REDDIT)
    latest.get_by_role("link", name=f"Read Dev log #{number}").click()
    page.wait_for_url(dist_url + href)

    phone = site_pages(width=390, height=844)
    phone.goto(dist_url + "/devlog/")
    assert phone.evaluate("document.documentElement.scrollWidth") <= 390, "the dev log scrolls sideways on a phone"
    for li in phone.locator("ol.devlog-list > li").all():
        row, date = li.bounding_box(), li.locator("time").bounding_box()
        assert date["x"] >= row["x"] and date["x"] + date["width"] <= row["x"] + row["width"] + 1, f"date outside its row: {date}"


def test_devlog_posts_link_to_the_posts_before_and_after(site_pages, dist_url):
    """Every post ends with cards to the post before it ("Previous") and after it ("Next") in time; the first post
    has no "Previous" and the newest no "Next". Following "Previous" from the newest reaches every post."""
    page = site_pages()
    page.goto(dist_url + "/devlog/")
    posts = [h for _, h in list_items(page)]  # newest first
    assert len(posts) >= 3
    for i, path in enumerate(posts):
        page.goto(dist_url + path)
        prev, nxt = page.locator(".pagination-links a[rel='prev']"), page.locator(".pagination-links a[rel='next']")
        if i + 1 < len(posts):
            expect(prev).to_have_attribute("href", posts[i + 1])
            expect(prev).to_contain_text(f"Dev log #{posts[i + 1].split('/')[2].split('-')[0]}")
        else:
            expect(prev).to_have_count(0)
        if i > 0:
            expect(nxt).to_have_attribute("href", posts[i - 1])
        else:
            expect(nxt).to_have_count(0)
    page.goto(dist_url + posts[0])
    page.locator(".pagination-links a[rel='prev']").click()
    page.wait_for_url(dist_url + posts[1])
    phone = site_pages(width=390, height=844)
    phone.goto(dist_url + posts[1])
    assert phone.evaluate("document.documentElement.scrollWidth") <= 390, "a post scrolls sideways on a phone"


def test_devlog_post_renders_its_tables(site_pages, dist_url):
    page = site_pages()
    page.goto(dist_url + ASSESSMENT)
    expect(page.locator("h1")).to_have_text("Cases for AI inference at home for science")  # the number is not in the title
    expect(page.locator("[data-devlog-label]")).to_have_text("Dev log #2")
    tables = page.locator(".sl-markdown-content table")
    assert tables.count() >= 3, f"{tables.count()} tables"
    expect(tables.filter(has_text="Total")).to_contain_text("about $57")
    expect(page.locator(".devlog-meta time")).to_have_attribute("datetime", "2026-10-18")
    # The link to the previous post works.
    page.get_by_role("link", name="previous post").click()
    page.wait_for_url(re.compile(re.escape(GRIDCOIN) + "$"))
    expect(page.locator("h1")).to_have_text("AIs@home: Bringing AI into the BOINC/Gridcoin environment?")
    expect(page.locator("[data-devlog-label]")).to_have_text("Dev log #1")
    expect(page.locator(".sl-markdown-content")).not_to_contain_text("Originally posted")


def test_devlog_3_renders_its_tables_and_links(site_pages, dist_url):
    """Dev log #3 (2026-10-25): both tables, the PR links and the live-numbers link."""
    page = site_pages()
    page.goto(dist_url + TAUCETI)
    expect(page.locator("h1")).to_have_text("AIs@home's contributions to Tau Ceti")
    expect(page.locator("[data-devlog-label]")).to_have_text("Dev log #3")
    expect(page.locator(".devlog-meta time")).to_have_attribute("datetime", "2026-10-25")
    content = page.locator(".sl-markdown-content")
    expect(content.locator("h1")).to_have_count(0)  # the source's title line is the page title, not a heading
    tables = content.locator("table")
    expect(tables).to_have_count(2)
    expect(tables.first.locator("tr", has_text="Total")).to_contain_text("12")
    expect(tables.nth(1).locator("tr", has_text="#19781")).to_contain_text("21.1M")
    expect(content.get_by_role("link", name="#19779")).to_have_attribute(
        "href", "https://github.com/TauCetiProject/TauCeti/pull/19779")
    expect(content.get_by_role("link", name="live numbers")).to_have_attribute(
        "href", "https://aisathome.org/science/tauceti/")
    expect(content.get_by_role("link", name="prove2me")).to_have_attribute("href", "https://prove2.me/")


def test_devlog_4_renders_its_table_and_links(site_pages, dist_url):
    """Dev log #4 (2026-11-13): listed in the dev log (newest first, so after any later post), its title and date,
    the table's total of 27 merged (the model's own; the account's hand-made 34th pull request is not counted), and its links to #3, the Tau Ceti numbers and the prove2me page, which this
    site has."""
    page = site_pages()
    page.goto(dist_url + "/devlog/")
    items = list_items(page)
    assert STOPPING in [p for _, p in items], f"#4 is not listed: {items}"
    assert [d for d, _ in items] == sorted((d for d, _ in items), reverse=True), f"not newest first: {items}"
    page.goto(dist_url + STOPPING)
    expect(page.locator("h1")).to_have_text("Stopping the Tau Ceti experiments")
    expect(page.locator("[data-devlog-label]")).to_have_text("Dev log #4")
    expect(page.locator(".devlog-meta time")).to_have_attribute("datetime", "2026-11-13")
    content = page.locator(".sl-markdown-content")
    expect(content.locator("h1")).to_have_count(0)
    expect(content.locator("table")).to_have_count(1)
    expect(content.locator("table tr", has_text="Total")).to_contain_text("27")
    expect(content).to_contain_text("27 of the 33 pull requests Qwen opened have been merged")
    expect(content.get_by_role("link", name="live numbers")).to_have_attribute("href", "https://aisathome.org/science/tauceti/")
    expect(content.locator("a[href='https://aisathome.org/devlog/3-ais-at-home-contributions-to-tau-ceti/']")).to_have_count(1)
    expect(content.locator("a[href='https://aisathome.org/science/prove2me/']")).to_have_count(1)
    expect(content.get_by_role("link", name="prove2me")).to_have_attribute("href", "https://prove2.me/")
    page.goto(dist_url + "/science/prove2me/")
    expect(page.locator("h1")).to_have_text("Science: prove2me")  # the page #4 links exists on this site


def test_devlog_feed_is_rss_and_the_list_page_names_it(site_pages, dist_url):
    """The feed is well-formed RSS 2.0 whose every item has a title, a date and a description, and the list page
    names it in its head. (That it lists exactly the list page's posts: site/scripts/check-dist.mjs.)"""
    root = ET.fromstring((DIST / "devlog/rss.xml").read_bytes())  # raises on malformed XML
    assert root.tag == "rss" and root.get("version") == "2.0"
    items = root.findall("./channel/item")
    assert items and all(i.findtext("title") and i.findtext("pubDate") and i.findtext("description") for i in items)
    page = site_pages()
    page.goto(dist_url + "/devlog/")
    assert page.locator('head link[rel="alternate"][type="application/rss+xml"]').get_attribute("href") == "/devlog/rss.xml"


def test_home_page_shows_the_newest_posts(site_pages, dist_url):
    """The home page's "Dev log" section (after the hero) lists the newest posts of the dev log in its order, as rows
    of number, date, title and summary; the title opens the post and "All dev log posts" opens the dev log. On a phone
    it is below the hero."""
    page = site_pages()
    page.goto(dist_url + "/devlog/")
    order = [h for _, h in list_items(page)]
    page.goto(dist_url + "/")
    section = page.locator("[data-home-devlog]")
    expect(section.locator("h2")).to_have_text("Dev log")
    rows = section.locator("[data-home-post]")
    shown = [r.locator("[data-home-post-link]").get_attribute("href") for r in rows.all()]
    assert shown == order[:3], f"home {shown} vs dev log {order}"
    newest = rows.first
    number = shown[0].split("/")[2].split("-")[0]
    expect(newest).to_contain_text(f"#{number}")
    assert newest.locator("time").get_attribute("datetime"), "no date"
    assert newest.locator("p").text_content().strip(), "no summary"
    hero = page.locator("h1#_top").bounding_box()
    assert section.bounding_box()["y"] > hero["y"] + hero["height"], "the section is not after the hero"
    newest.locator("[data-home-post-link]").click()
    page.wait_for_url(dist_url + shown[0])
    expect(page.locator("[data-devlog-label]")).to_have_text(f"Dev log #{number}")
    page.goto(dist_url + "/")
    section.get_by_role("link", name="All dev log posts").click()  # a link text that names its place
    page.wait_for_url(dist_url + "/devlog/")
    page.set_viewport_size({"width": 390, "height": 844})
    page.goto(dist_url + "/")
    box = page.locator("[data-home-devlog]").bounding_box()
    assert box["width"] > 300 and box["x"] + box["width"] <= 390, f"section on a phone: {box}"


def test_footer_links_to_the_devlog(site_pages, dist_url):
    page = site_pages()
    page.goto(dist_url + "/")
    page.locator(".site-footer").get_by_role("link", name="Dev log").click()
    page.wait_for_url(dist_url + "/devlog/")
    expect(page.locator("h1")).to_have_text("Dev log")


def test_every_devlog_post_ends_with_where_to_discuss_it(site_pages, dist_url):
    page = site_pages()
    page.goto(dist_url + "/devlog/")
    posts = [h for _, h in list_items(page)]
    assert posts, "no posts"
    for path in posts:
        page.goto(dist_url + path)
        line = page.locator("[data-devlog-discuss]")
        expect(line).to_have_text(re.compile(r"^\s*Discuss this post on the message boards, r/aisathome or Discord\s*$"))
        expect(line.get_by_role("link", name="message boards")).to_have_attribute("href", BOARDS)
        expect(line.get_by_role("link", name="r/aisathome")).to_have_attribute("href", REDDIT)
        expect(line.get_by_role("link", name="Discord")).to_have_attribute("href", "/discord/")
        # The last thing of the post, after its text.
        assert page.evaluate("document.querySelector('[data-devlog-discuss]').nextElementSibling === null"), \
            f"{path}: the line is not at the end of the post"


# ---- the privacy notice and the operator terms

def test_privacy_page_says_what_the_statistics_keep(site_pages, dist_url):
    """The privacy page describes the visitor statistics as tools/sitestats/doc.go does, including the referring
    domain per page."""
    page = site_pages()
    page.goto(dist_url + "/about/privacy/")
    main = page.locator("main")
    expect(main).to_contain_text("Visitor statistics (this website only).")
    expect(main).to_contain_text("never the full address), also per page")
    expect(main).to_contain_text("never on disk or in backups")
    expect(main).to_contain_text("visits on different days cannot be linked, not even by us")
    expect(main.get_by_role("link", name="tools/sitestats")).to_have_attribute(
        "href", "https://github.com/aisathome/aisathome/tree/main/tools/sitestats")


def test_privacy_page_says_what_email_notices_keep(site_pages, dist_url):
    """The privacy page describes the opt-in contact address as gateway/contact.go keeps it: the sign-in box's own
    label (the gateway's, quoted exactly), consent, deletion, the mail service and the notice cookie; the legal basis
    in its table."""
    box = "Email me about important changes and outages"
    gateway = "".join(p.read_text() for p in (SRC / "gateway").glob("*.go") if not p.name.endswith("_test.go"))
    assert box in gateway, "the sign-in box's label is not the gateway's any more: quote the new one"
    page = site_pages()
    page.goto(dist_url + "/about/privacy/")
    main = page.locator("main")
    expect(main).to_contain_text("your verified email address only if you ask for email notices")
    expect(main).to_contain_text("Email about important changes (only if you ask).")
    expect(main).to_contain_text(f"“{box}”")
    expect(main).to_contain_text("Amazon SES")
    expect(main).to_contain_text("the address is deleted at once")
    expect(main.get_by_role("row", name="Opt-in email about changes and outages")).to_contain_text("(a) your consent")
    expect(main).to_contain_text("aisathome_notice_…")


def test_privacy_page_names_the_controller_and_links_the_operator_terms(site_pages, dist_url):
    """The privacy notice: the controller line, "hardened, not confidential", the guard evidence it keeps, no
    overclaims, and its link to the operator terms lands on that section of the terms page."""
    page = site_pages()
    page.goto(dist_url + "/about/privacy/")
    main = page.locator("main")
    expect(main).to_contain_text("JFR Holding AS (org. no. 937 566 042), contact@aisathome.org.")
    expect(main).to_contain_text("Hardened, not confidential.")
    # Guard evidence: what is kept of a stopped or flagged answer, and for how long.
    expect(main).to_contain_text("never the conversation itself")
    expect(main).to_contain_text("at most 300 characters, with known secret formats removed) for 14 days")
    evidence = main.get_by_role("row", name=re.compile(r"^Evidence of a safety check"))
    expect(evidence).to_have_count(2)  # its legal basis and its retention
    expect(evidence.filter(has_text="legitimate interest")).to_contain_text(
        "protecting users from malicious nodes and telling a real attack from a false alarm")
    expect(evidence.filter(has_not_text="legitimate interest")).to_contain_text("14 days")
    expect(main).not_to_contain_text("Your aisathome.org account made from your BOINC account")
    # No overclaims, and never the shareable weak key as proof of ownership.
    expect(main).to_contain_text("never accept the weak account key as proof")
    expect(main).to_contain_text("with your full BOINC account key")
    expect(main).to_contain_text("but that is not a guarantee")
    expect(main).to_contain_text("A conversation can therefore reach more than one node.")
    expect(main).to_contain_text("The cache has a size limit but no time limit")
    expect(main).not_to_contain_text("only while the node computes the answer")
    page.locator("main").get_by_role("link", name="terms for operators").click()
    expect(page).to_have_url(re.compile(r"/about/terms/#6-requests-your-node-answers$"))
    expect(page.get_by_role("heading", name="6. Requests your node answers")).to_be_visible()
    expect(page.locator("main")).to_contain_text(  # no apostrophe: the site prints curly ones
        "only after you have accepted these terms; until then it does science work only")


# ---- the docs overview

DOCS_GROUPS = {
    "use": ("Use it", ["/use/chat/", "/use/api/"]),
    "science": ("Science", ["/science/", "/science/prove2me/", "/science/prove2me/theorems/", "/science/tauceti/"]),
    "node": ("Run a node", ["/node/", "/node/boinc/", "/node/install/", "/node/windows/", "/node/presets/",
                            "/node/operate/", "/node/update/", "/node/binaries/", "/node/credit/", "/leaderboard/",
                            "/network/"]),
    "about": ("About", ["/about/", "/about/faq/", "/community/", "/devlog/", "/about/privacy/", "/about/terms/",
                        "https://github.com/aisathome/aisathome/blob/main/CONTRIBUTING.md",
                        "https://github.com/aisathome/aisathome/blob/main/docs/architecture.md"]),
}


def test_docs_overview_groups_the_pages_by_what_you_want_to_do(site_pages, dist_url):
    """/docs/ has one block per thing a visitor wants to do (use it, science, run a node, about); each block has a
    heading, a line on what it is for and its pages, every link followed by what the page holds; every page of the
    site linked there exists. A block ends under its last link, also the short one beside a longer one. On a phone the blocks are one column and nothing scrolls sideways."""
    page = site_pages()
    page.goto(dist_url + "/docs/")
    expect(page.locator("h1")).to_have_text("Docs")
    groups = page.locator("[data-docs-groups] > section")
    assert [g.get_attribute("data-docs-group") for g in groups.all()] == list(DOCS_GROUPS)
    for key, (title, hrefs) in DOCS_GROUPS.items():
        g = page.locator(f"[data-docs-group='{key}']")
        expect(g.locator("h2")).to_have_text(title)
        assert g.locator("p").first.text_content().strip(), f"{key}: no line on what the block is for"
        items = g.locator("li").all()
        assert [li.locator("a").first.get_attribute("href") for li in items] == hrefs
        for li in items:
            name = li.locator("a").first.text_content()
            rest = li.text_content().strip().removeprefix(name).lstrip(": ")
            assert len(rest) > 15, f"{name}: no line on what the page holds"
        for href in hrefs:
            if href.startswith("/"):
                assert page.request.get(dist_url + href, max_redirects=0).status == 200, href
    use, science = (page.locator(f"[data-docs-group='{k}']").bounding_box() for k in ("use", "science"))
    assert abs(use["y"] - science["y"]) < 2 and science["x"] > use["x"] + use["width"], "the two short blocks are not side by side"
    for g in groups.all():
        box, last = g.bounding_box(), g.locator("li").last.bounding_box()
        slack = box["y"] + box["height"] - (last["y"] + last["height"])
        assert slack < 40, f"{g.get_attribute('data-docs-group')}: {slack:.0f} px of empty space under its links"

    phone = site_pages(width=390, height=844)
    phone.goto(dist_url + "/docs/")
    assert phone.evaluate("document.documentElement.scrollWidth") <= 390, "/docs/ scrolls sideways on a phone"
    boxes = [g.bounding_box() for g in phone.locator("[data-docs-groups] > section").all()]
    assert all(b["x"] >= 0 and b["x"] + b["width"] <= 390 for b in boxes), boxes
    assert [b["y"] for b in boxes] == sorted(b["y"] for b in boxes) and len({b["x"] for b in boxes}) == 1, "not one column"


# ---- the node docs

def test_update_page_reachable_from_node_docs(site_pages, dist_url):
    """"Update your node" is linked from the node pages' text, the docs index and the sidebar, and gives the short
    update command and the container route."""
    page = site_pages()
    for path in ("/node/operate/", "/node/install/", "/docs/"):
        page.goto(dist_url + path)
        link = page.locator(".sl-markdown-content").get_by_role("link", name="Update your node")
        expect(link.first).to_have_attribute("href", "/node/update/")
        expect(page.locator("nav.sidebar a[href='/node/update/']")).to_have_count(1)
    page.goto(dist_url + "/node/operate/")
    page.locator(".sl-markdown-content").get_by_role("link", name="Update your node").first.click()
    page.wait_for_url(dist_url + "/node/update/")
    expect(page.locator("h1")).to_have_text("Update your node")
    expect(page.locator("main")).to_contain_text("sudo ./install.sh --keep-token")
    expect(page.get_by_role("heading", name="Without systemd (containers)")).to_be_visible()


def test_node_docs_name_both_tiers(site_pages, dist_url):
    """Two tiers, two model files: the model settings page gives each tier's file, model name and free memory, says
    what the 16 GB file costs, and that a conversation stays on one model; the API page lists both names; the node page
    no longer asks 16 GB cards to run headless."""
    page = site_pages()
    page.goto(dist_url + "/node/presets/")
    content = page.locator(".sl-markdown-content")
    row = content.locator("tr", has_text="Standard").first
    for want in ("UD-Q3_K_XL", "qwen3.8-27b-q3", "81,920", "14,300 MiB free"):
        expect(row).to_contain_text(want)
    row = content.locator("tr", has_text="Big").first
    for want in ("UD-IQ4_XS", "qwen3.8-27b", "196,608", "18,500 MiB free"):
        expect(row).to_contain_text(want)
    expect(content).to_contain_text("HumanEval 92.7% against 96.3%")
    expect(content).to_contain_text("A conversation stays on one model.")
    expect(content).not_to_contain_text("15,200")
    page.goto(dist_url + "/use/api/")
    content = page.locator(".sl-markdown-content")
    for name in ("qwen3.8-27b", "qwen3.8-27b-q3"):
        expect(content.locator("td code", has_text=re.compile("^" + re.escape(name) + "$"))).to_have_count(1)
    expect(content).to_contain_text("A conversation stays on the file it started on")
    page.goto(dist_url + "/node/")
    content = page.locator(".sl-markdown-content")
    expect(content).to_contain_text("light desktop")
    expect(content).not_to_contain_text("headless")


WINDOWS = "/node/windows/"
GATEWAY_PATHS = ("/account", "/v1/", "/__login", "/stats/", "/link")  # served by the gateway, not the build


BOINC_PAGE = "/node/boinc/"
BOINC_URL = "https://boinc.aisathome.org/aisathome/"


def test_boinc_page(site_pages, dist_url):
    """"Run AIs@home in BOINC": how to join first, with the project URL to attach, then what a task does and what it
    needs (one table of cards, as on /node/: Linux or Windows; AMD cards are new; no card named that has not passed),
    the table of BOINC against the standalone node; in the sidebar and linked from the home page, /node/, the
    docs index and the FAQ; its links within the site resolve, anchors included."""
    page = site_pages()
    page.goto(dist_url + BOINC_PAGE)
    expect(page.locator("h1")).to_have_text("Run AIs@home in BOINC")
    content = page.locator(".sl-markdown-content")
    expect(content.locator("pre").first).to_contain_text(BOINC_URL)
    for want in ("anyone can join", "Windows 10 or 11", "BOINC 7.20 or newer", "hardened, not confidential", "No, new user",
                 "about 4 hours"):
        expect(content).to_contain_text(re.compile(r"\s+".join(map(re.escape, want.split()))))
    expect(content).not_to_contain_text("up to 4 hours")
    expect(content).not_to_contain_text("4060")
    for name in ("What a task does", "What you need", "How to join", "BOINC or the standalone node"):
        expect(content.get_by_role("heading", name=name, exact=True)).to_be_visible()
    tops = [content.get_by_role("heading", name=n, exact=True).bounding_box()["y"] for n in ("How to join", "What a task does", "What you need")]
    assert tops == sorted(tops), f"the steps do not come first: {tops}"
    cards, compare = content.locator("table").nth(0), content.locator("table").nth(1)
    expect(content.locator("table")).to_have_count(2)
    expect(cards.locator("th")).to_have_text(["Your card", "BOINC on Linux", "BOINC on Windows"])
    expect(cards.locator("tbody tr")).to_have_count(6)
    expect(cards.locator("tr", has_text="AMD Radeon").locator("td")).to_have_text(
        [re.compile("16 GB or more"), "Yes", "Yes, but no card has been confirmed yet"])
    expect(cards.locator("tr", has_text="Older NVIDIA").locator("td")).to_have_text(
        [re.compile("16 GB or more"), "Yes, but no such card has run here yet", "No"])
    expect(content.get_by_role("link", name="what you need to run a node")).to_have_attribute("href", "/node/#what-you-need")
    needs = content.locator("ul", has_text="BOINC 7.20 or newer")
    expect(needs).to_contain_text("a CPU with AVX2")
    expect(needs).to_contain_text(re.compile(r"glibc 2\.35 or newer with an NVIDIA card, 2\.34 or newer with\s+an AMD card"))
    expect(compare.locator("tr")).to_have_count(8)
    expect(page.locator("nav.sidebar a[href='/node/boinc/']")).to_have_attribute("aria-current", "page")
    hrefs = sorted({h for h in content.locator("a").evaluate_all("els => els.map(e => e.getAttribute('href'))")
                    if h and h.startswith("/") and not h.startswith(GATEWAY_PATHS)})
    for href in hrefs:
        path, _, frag = href.partition("#")
        r = page.request.get(dist_url + path, max_redirects=0)
        assert r.status == 200, f"{href}: HTTP {r.status}"
        if frag:
            assert re.search(rf'id="{re.escape(frag)}"', r.text()), f"{href}: no element with that id"
    for path in ("/node/", "/docs/", "/about/faq/"):
        page.goto(dist_url + path)
        expect(page.locator(".sl-markdown-content a[href='/node/boinc/']:visible").first).to_be_visible()
    page.goto(dist_url + "/")
    boinc = page.locator("[data-home-boinc]")
    expect(boinc).to_contain_text(BOINC_URL)
    boinc.get_by_role("link", name="Run AIs@home in BOINC").click()
    page.wait_for_url(dist_url + BOINC_PAGE)


def test_windows_install_page(site_pages, dist_url):
    """"Install on Windows": the download button, the unsigned installer's warning, the setup steps, the hash check and
    the privacy line; in the sidebar and linked from the node pages, the docs index and the FAQ (which no longer says
    "not yet"); its links within the site resolve, anchors included; it fits a phone."""
    page = site_pages()
    page.goto(dist_url + WINDOWS)
    expect(page.locator("h1")).to_have_text("Install on Windows")
    content = page.locator(".sl-markdown-content")
    button = content.get_by_role("link", name="Download for Windows")
    expect(button).to_be_visible()
    assert re.fullmatch(r"https://github\.com/aisathome/aisathome/releases/(latest/download|download/v[^/]+)/AIsAtHome-node-setup(-v[^/]+)?\.exe",
                        button.get_attribute("href")), button.get_attribute("href")
    for want in ("Get-FileHash .\\AIsAtHome-node-setup*.exe", "not code-signed yet",
                 "More info → Run anyway", "http://127.0.0.1:7381/", "12 tokens/s", "Other gateway",
                 "Stop engine", "Collect diagnostics", "aisathome-node.exe\" diagnose",
                 "Settings → Apps → AIs@home node", "151 requests", "hardened, not confidential"):
        expect(content).to_contain_text(re.compile(r"\s+".join(map(re.escape, want.split()))))
    expect(content.locator("a[href='https://github.com/aisathome/aisathome/releases/latest']").first).to_be_visible()
    for name in ("What you need", "1. Download and run the installer", "2. Set up on the node’s page",
                 "The tray icon", "When something goes wrong", "Update and uninstall", "Tested so far",
                 "Check the download", "Privacy"):
        expect(content.get_by_role("heading", name=name, exact=True)).to_be_visible()
    expect(page.locator("nav.sidebar a[href='/node/windows/']")).to_have_attribute("aria-current", "page")

    # Every link within the site resolves; an anchor names an element on its page. (The gateway's pages, such as
    # /account, are not in the build.)
    hrefs = sorted({h for h in content.locator("a").evaluate_all("els => els.map(e => e.getAttribute('href'))")
                    if h and h.startswith("/") and not h.startswith(GATEWAY_PATHS)})
    assert hrefs, "no links within the site"
    for href in hrefs:
        path, _, frag = href.partition("#")
        r = page.request.get(dist_url + path, max_redirects=0)
        assert r.status == 200, f"{href}: HTTP {r.status}"
        if frag:
            assert re.search(rf'id="{re.escape(frag)}"', r.text()), f"{href}: no element with that id"

    # Linked from the node docs, the docs index and the FAQ.
    for path in ("/node/", "/node/binaries/", "/node/update/", "/docs/", "/about/faq/"):
        page.goto(dist_url + path)
        expect(page.locator(".sl-markdown-content a[href^='/node/windows/']:visible").first).to_be_visible()
    expect(page.locator(".sl-markdown-content")).not_to_contain_text("Windows: not yet")
    page.goto(dist_url + "/node/")
    page.locator("[data-node-start]").get_by_role("link", name="Windows install in detail").click()
    page.wait_for_url(dist_url + WINDOWS)

    page.set_viewport_size({"width": 390, "height": 844})
    page.goto(dist_url + WINDOWS)
    assert page.evaluate("document.documentElement.scrollWidth") <= 390, "the page scrolls sideways"
    box = content.locator("pre").first.bounding_box()
    assert box["x"] >= 0 and box["x"] + box["width"] <= 390, f"a code block on a phone: {box}"


def test_node_page_sections_and_the_update_notes(site_pages, dist_url):
    """/node/'s sections in their words (what is gone stays gone), the engine's name, the picture of the node's own
    page with its controls; the node software's JSON-LD on /node/ only; /node/update/ warns that the update turns MTP
    on. (The one-liner and the Windows button: test_site_node_download.py.)"""
    page = site_pages()
    page.goto(dist_url + "/")
    assert not any(n.get("@type") == "SoftwareApplication"
                   for n in json.loads(page.locator('script[type="application/ld+json"]').inner_text())["@graph"])
    page.goto(dist_url + "/node/")
    main = page.locator("main")
    for heading in ("What you need", "Your node’s own page", "Link it to an account", "How the node runs"):
        expect(main.get_by_role("heading", name=heading, exact=True)).to_be_visible()
    for gone in ("Stop, remove, link later", "Tested systems", "Three steps", "Answers are not stopped"):
        expect(main).not_to_contain_text(gone)
    expect(main).to_contain_text("aisathome-llama")
    shot = page.locator("img[data-node-shot='controls']:visible")
    expect(shot).to_have_count(1)
    assert "Uninstall" in shot.get_attribute("alt")
    ld = [json.loads(t) for t in page.locator('script[type="application/ld+json"]').all_inner_texts()]
    apps = [n for d in ld for n in d.get("@graph", []) if n.get("@type") == "SoftwareApplication"]
    assert len(apps) == 1 and apps[0]["@id"].endswith("/node/#software"), apps
    assert apps[0]["releaseNotes"].endswith("/releases/tag/v" + apps[0]["softwareVersion"]), apps[0]
    page.goto(dist_url + "/node/update/")
    expect(page.locator("main")).to_contain_text("turns MTP on")
    expect(page.locator("main")).to_contain_text("--speculation off")


OPEN_TASKS = {"updated": "2026-11-28T13:45:10Z", "projects": ["prove2me"], "next": None,
              "tasks": [{"state": "queued"}, {"state": "queued"}, {"state": "leased"}]}


@pytest.mark.parametrize("width", [390, 1400])
def test_node_page_opens_on_the_choice_and_says_whether_a_gpu_is_needed(site_pages, dist_url, width):
    """/node/ opens on the one decision, before anything else: attach the BOINC project, or install the node (the
    start the home page has). Then "Is my GPU needed right now?": plain text and two links while the gateway does not
    answer, the open tasks and the nodes online once it does, and the plain text again when it stops. One table of
    cards, which names no card that has not passed; nothing scrolls sideways on a phone."""
    page = site_pages(width=width)
    page.goto(dist_url + "/node/")
    main = page.locator("main")
    choice = main.locator("[data-node-choice]")
    boinc, install = choice.locator("[data-node-choice-boinc]"), choice.locator("[data-node-choice-install]")
    expect(boinc.locator("pre")).to_contain_text(BOINC_URL)
    expect(boinc.get_by_role("link", name="Run AIs@home in BOINC")).to_have_attribute("href", BOINC_PAGE)
    expect(install.locator("[data-node-start] pre")).to_contain_text("node.sh | sh")
    expect(install.get_by_role("link", name="Download for Windows")).to_be_visible()
    b, i = boinc.bounding_box(), install.bounding_box()
    assert b["y"] < 900, "the choice is not on the first screen"
    if width > 1000:
        assert abs(b["y"] - i["y"]) <= 1 and b["x"] + b["width"] <= i["x"], f"the two choices are not side by side: {b} {i}"
    else:
        assert b["y"] + b["height"] <= i["y"], f"the two choices are not stacked on a phone: {b} {i}"
    first = main.locator("#what-you-need").bounding_box()
    assert i["y"] + i["height"] <= first["y"], "a section comes before the choice"

    needed = main.locator("[data-node-needed]")
    expect(needed).to_contain_text("Is my GPU needed right now?")
    expect(needed.locator("[data-needed-plain]")).to_be_visible()   # the gateway fails: plain text, no number
    expect(needed.locator("[data-needed-live]")).to_be_hidden()
    expect(needed.locator("[data-needed-verdict]")).to_be_hidden()
    expect(needed.get_by_role("link", name="See the work")).to_have_attribute("href", "/science/prove2me/")
    assert not re.search(r"\b\d", needed.inner_text()), needed.inner_text()   # no count ("prove2me" is a name)

    asked = []
    page.route(re.compile(r"/v1/tasks\?"), lambda r: (asked.append(r.request.url), r.fulfill(status=200, content_type="application/json", body=json.dumps(OPEN_TASKS))))
    page.route("**/v1/stats", lambda r: r.fulfill(status=200, content_type="application/json", body=json.dumps(STATS)))
    page.reload()
    needed = page.locator("[data-node-needed]")
    expect(needed.locator("[data-needed-live]")).to_have_text("2 science tasks are waiting and 1 is running, as of 13:45 UTC. 2 nodes are online.")
    expect(needed.locator("[data-needed-verdict]")).to_have_text("Yes")
    expect(needed.locator("[data-needed-plain]")).to_be_hidden()
    assert asked and all("project=prove2me" in u and "state=queued,leased" in u for u in asked), asked

    table = page.locator(".sl-markdown-content table")
    expect(table).to_have_count(1)
    compat_table(page, table, width)
    sizes = page.locator(".sl-markdown-content li", has_text="Card memory")
    expect(sizes).to_contain_text(re.compile(r"24 GB or more.*16 GB card.*Smaller cards get no work today", re.S))
    expect(page.locator(".sl-markdown-content li", has_text="Speed")).to_contain_text("RTX 5060 Ti")
    expect(page.locator("main")).not_to_contain_text("4060")
    expect(page.locator("main")).not_to_contain_text("A node is a computer")   # "node" is defined once, at the top
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"


COMPAT_COLUMNS = ["BOINC on Linux", "BOINC on Windows", "Linux installer", "Windows app"]
# The table of cards on /node/, row by row: the card, then one answer per software column.
COMPAT_ROWS = [
    ("NVIDIA RTX 30 or 40", ["Yes", "Yes", "Yes", "Yes"]),
    ("NVIDIA RTX 50", ["Yes, driver 570.26 or newer", "Yes, driver 570.65 or newer", "Yes, driver 570.26 or newer", "Yes, driver 570.65 or newer"]),
    ("Older NVIDIA", ["Yes, but no such card has run here yet", "No", "Yes, untested", "Yes, untested"]),
    ("NVIDIA GTX 10 and older", ["No", "No", "No", "No"]),
    ("AMD Radeon", ["Yes", "Yes, but no card has been confirmed yet", "No", "No"]),
    ("AMD integrated graphics, Intel Arc, Apple, CPU only", ["No", "No", "No", "No"]),
]


def compat_table(page, table, width):
    """/node/'s table of cards: the card and the four software columns, every answer as published, and no size or model
    the site does not serve. On a phone each answer stands under its column's name and nothing reaches past the window."""
    expect(table.locator("th")).to_have_text(["Your card", *COMPAT_COLUMNS])
    rows = table.locator("tbody tr")
    expect(rows).to_have_count(len(COMPAT_ROWS))
    for row, (card, answers) in zip(rows.all(), COMPAT_ROWS):
        expect(row.locator("td").first).to_contain_text(card)
        expect(row.locator("td:not(:first-child)")).to_have_text(answers)
    expect(table).not_to_contain_text("12 GB")
    cells = rows.nth(1).locator("td")
    labels = [cells.nth(i).evaluate("e => getComputedStyle(e, '::before').content") for i in range(1, 5)]
    if width < 960:   # stacked until the table has room beside the sidebar
        assert labels == [f'"{c}"' for c in COMPAT_COLUMNS], labels
        expect(table.locator("thead")).to_be_hidden()
    else:
        assert labels == ["none"] * 4, labels
        expect(table.locator("thead")).to_be_visible()
    for cell in table.locator("tbody td").all():
        box = cell.bounding_box()
        assert box["x"] >= 0 and box["x"] + box["width"] <= width, f"a cell reaches past the window at {width} px: {box}"


def test_which_cards_work_leads_to_the_table(site_pages, dist_url):
    """The home page's "Which cards work", in the box that asks whether a GPU is needed, opens /node/ at "What you
    need", where the table of cards is."""
    page = site_pages()
    page.goto(dist_url + "/")
    page.locator("[data-home-needed]").get_by_role("link", name="Which cards work").click()
    page.wait_for_url(re.compile(r"/node/#what-you-need$"))
    heading = page.locator("#what-you-need")
    expect(heading).to_have_text("What you need")
    expect(heading).to_be_in_viewport()
    expect(page.locator(".need-table th")).to_have_text(["Your card", *COMPAT_COLUMNS])


@pytest.mark.parametrize("width", [390, 820, 1024, 1280])
def test_node_page_table_of_cards(site_pages, dist_url, width):
    """/node/ "What you need": one table with the four software columns (BOINC on Linux and on Windows, the Linux
    installer, the Windows app), readable from a phone up, and the page never scrolls sideways."""
    page = site_pages(width=width)
    page.goto(dist_url + "/node/")
    compat_table(page, page.locator(".need-table table"), width)
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"


@pytest.mark.parametrize("width", [390, 1280])
def test_home_page_sections_in_order(site_pages, dist_url, width):
    """The home page: the headline, whether a GPU is needed right now (the box /node/ has: plain text while the gateway
    does not answer, the live line once it does), then the proofs, "Contribute your GPU" with the two ways in side by
    side (stacked on a phone) and three short points, the dev log, "Use the model" with "Hardened, not confidential",
    and the community. The long installer text is on /node/, not here."""
    page = site_pages(width=width)
    page.goto(dist_url + "/")
    hero = page.locator("[data-home-hero]")
    expect(hero.locator("h1#_top")).to_have_text("Volunteers’ GPUs prove theorems")
    expect(hero).to_contain_text("Volunteer computing · Non-commercial · Open source")
    expect(hero).to_contain_text("You can also use the model yourself: free chat and API, with a daily limit.")

    needed = page.locator("[data-home-needed] [data-node-needed]")
    expect(needed).to_contain_text("Is my GPU needed right now?")
    expect(needed.locator("[data-needed-plain]")).to_be_visible()   # the gateway fails: plain text, no number
    expect(needed.locator("[data-needed-verdict]")).to_be_hidden()
    which = needed.get_by_role("link", name="Which cards work")   # to the table of cards, not a scroll down this page
    expect(which).to_have_attribute("href", "/node/#what-you-need")
    expect(needed.get_by_role("link")).to_have_count(1)
    expect(hero.get_by_role("link", name="Contribute your GPU")).to_have_attribute("href", "#run-a-node")
    expect(page.locator("[data-node-needed]")).to_have_count(1)

    science = page.locator("[data-home-science]")
    expect(science.locator("h3")).to_have_text("Why a checked proof matters")
    expect(science).to_contain_text("accepted by prove2me so far")
    newest = science.locator("[data-home-p2m-newest]")   # the newest proof, as the first row of the chart's table
    expect(newest).to_contain_text(re.compile(r"^\s*Newest, \d{1,2} [A-Z][a-z]{2}:\s*\S"))
    first = science.locator("[data-home-p2m-chart] tbody tr").first.locator("td.lemma a")
    assert newest.locator("a").get_attribute("href") == first.get_attribute("href")
    assert newest.locator("a").text_content() == first.text_content()

    node = page.locator("[data-home-node]")
    cards = node.locator("[data-node-choice] h3")
    expect(cards).to_have_text(["With BOINC", "With our own installer"])
    boinc = node.locator("[data-home-boinc]")
    expect(boinc).to_contain_text(BOINC_URL)
    expect(boinc).to_contain_text("tasks of about 4 hours")
    b, i = boinc.bounding_box(), node.locator("[data-node-choice-install]").bounding_box()
    if width > 800:
        assert abs(b["y"] - i["y"]) < 2 and b["x"] + b["width"] <= i["x"], f"the two ways in are not side by side: {b} {i}"
    else:
        assert b["y"] + b["height"] <= i["y"], f"the two ways in are not stacked on a phone: {b} {i}"
    expect(node.locator("[data-home-facts] li strong")).to_have_text(["No open ports.", "Sandboxed.", "Science unless you choose more."])
    expect(node.locator("[data-home-needs]")).to_contain_text(re.compile(r"24 GB or more.*16 GB", re.S))
    for gone in ("What you need", "Your node’s own page", "Contribute by running a node"):
        expect(page.locator("main")).not_to_contain_text(re.compile(re.escape(gone), re.I))

    use = page.locator("[data-home-use]")
    expect(use.locator("h2")).to_have_text("Use the model")
    expect(use.get_by_role("link", name="Open the chat")).to_have_attribute("href", re.compile(r"^https://chat\."))
    expect(use.get_by_role("link", name="API and opencode")).to_have_attribute("href", "/use/api/")
    privacy = use.locator("[data-home-privacy]")
    expect(privacy).to_contain_text("Hardened, not confidential.")
    expect(privacy).to_contain_text("can technically read the conversation")
    expect(privacy.get_by_role("link", name="How your data is handled")).to_have_attribute("href", "/about/privacy/")
    expect(page.locator("main")).not_to_contain_text("What happens to your question")

    tops = [page.locator(sel).bounding_box()["y"] for sel in (
        "[data-home-new-post]", "[data-home-hero]", "[data-home-needed]", "[data-home-science]", "[data-home-node]",
        "[data-home-devlog]", "[data-home-use]", "[data-home-community-block]")]
    assert tops == sorted(tops), f"the home page's sections are out of order: {tops}"
    assert page.evaluate("document.documentElement.scrollWidth") <= width, "the page scrolls sideways"

    page.route(re.compile(r"/v1/tasks\?"), lambda r: r.fulfill(status=200, content_type="application/json", body=json.dumps(OPEN_TASKS)))
    page.route("**/v1/stats", lambda r: r.fulfill(status=200, content_type="application/json", body=json.dumps(STATS)))
    page.reload()
    needed = page.locator("[data-home-needed] [data-node-needed]")
    expect(needed.locator("[data-needed-live]")).to_have_text("2 science tasks are waiting and 1 is running, as of 13:45 UTC. 2 nodes are online.")
    expect(needed.locator("[data-needed-verdict]")).to_have_text("Yes")


# ---- the footer and the about page

def test_footer_docs_and_no_subreddit(site_pages, dist_url):
    """The site footer (home, docs, dev log): Docs opens the docs index and Community the community page; no subreddit
    link. The dev log posts, the about page and the community page name it."""
    page = site_pages()
    for path in ("/", "/docs/", "/devlog/"):
        page.goto(dist_url + path)
        footer = page.locator(".site-footer")
        expect(footer.get_by_role("link", name="Docs")).to_have_attribute("href", "/docs/")
        expect(footer.get_by_role("link", name="Community")).to_have_attribute("href", "/community/")
        expect(footer.locator('a[href*="reddit.com"]')).to_have_count(0)


def test_about_page_links_to_the_subreddit(site_pages, dist_url):
    page = site_pages()
    page.goto(dist_url + "/about/")
    item = page.locator(".sl-markdown-content li", has_text="Discuss:")
    expect(item).to_have_count(1)
    expect(item.get_by_role("link", name="r/aisathome")).to_have_attribute("href", REDDIT)


def test_about_page_links_issues_not_discussions(site_pages, dist_url):
    """Discussions is off on the repository (its link was a 404); questions and bug reports go to the Issues."""
    page = site_pages()
    page.goto(dist_url + "/about/")
    item = page.locator(".sl-markdown-content li", has_text="Questions, ideas and bug reports")
    expect(item.get_by_role("link")).to_have_attribute("href", "https://github.com/aisathome/aisathome/issues")
    expect(page.locator('a[href*="/discussions"]')).to_have_count(0)




def test_about_page_says_who_runs_it_and_where_the_community_is(site_pages, dist_url):
    """Who runs it: one volunteer maintainer, and the company the terms name, without "no company" (the terms and the
    privacy notice name one). Contact and community lists the message boards and Discord too, and the community page."""
    page = site_pages()
    page.goto(dist_url + "/about/")
    main = page.locator(".sl-markdown-content")
    expect(main).to_contain_text("One volunteer maintainer")
    expect(main).to_contain_text("no investors, no token, no ads")
    expect(main).to_contain_text("it does not run AIs@home as a business")
    expect(main).not_to_contain_text("no company")
    who = main.locator("p", has_text="holding company")
    expect(who.get_by_role("link", name="terms of use")).to_have_attribute("href", "/about/terms/")
    expect(main.get_by_role("link", name="message boards")).to_have_attribute("href", BOARDS)
    expect(main.locator("li").get_by_role("link", name="Discord")).to_have_attribute("href", "/discord/")
    expect(main.get_by_role("link", name="Community", exact=True)).to_have_attribute("href", "/community/")


def test_community_page_links_every_place(site_pages, dist_url):
    """/community/: one row per thing you may want, each with its place: the message boards on the BOINC site (the
    forum index), Discord through the site's own /discord/ (never Discord itself), GitHub Issues and Discussions, the
    subreddit, the dev log and its feed, and the contact address. The sidebar marks it (the header's links do not list
    it); nothing is loaded from elsewhere."""
    page = site_pages(width=1600)
    asked = []
    page.on("request", lambda r: asked.append(r.url))
    page.goto(dist_url + "/community/")
    expect(page.locator("h1")).to_have_text("Community")
    rows = page.locator("[data-community-places] tbody tr")
    expect(rows).to_have_count(6)
    for place, name, href in [
        ("boards", "Message boards", BOARDS),
        ("discord", "Discord", "/discord/"),
        ("issues", "GitHub Issues", "https://github.com/aisathome/aisathome/issues"),
        ("discussions", "GitHub Discussions", "https://github.com/aisathome/aisathome/discussions"),
        ("follow", "Dev log", "/devlog/"),
        ("follow", "r/aisathome", REDDIT),
        ("follow", "RSS feed", "/devlog/rss.xml"),
        ("email", "contact@aisathome.org", "mailto:contact@aisathome.org"),
    ]:
        row = page.locator(f'[data-community-places] tr[data-place="{place}"]')
        expect(row.get_by_role("link", name=name, exact=True)).to_have_attribute("href", href)
    main = page.locator(".sl-markdown-content")
    for a in main.get_by_role("link", name=re.compile("message boards", re.I)).all():
        assert a.get_attribute("href") == BOARDS
    expect(main.locator('a[href*="discord.gg"], a[href*="discord.com"]')).to_have_count(0)
    expect(main).to_contain_text("no token")
    # The two cards at the end: teams are BOINC's, and how to help without a GPU.
    teams = main.locator("[data-community-teams]")
    expect(teams.get_by_role("heading", name="Crunch with a team")).to_be_visible()
    expect(teams).to_contain_text("Teams are a BOINC feature and stay on the BOINC project")
    expect(teams.get_by_role("link", name="Browse teams")).to_have_attribute("href", BOINC + "team.php")
    expect(main.locator("[data-community-help]").get_by_role("link", name="How to contribute code and docs")).to_have_attribute(
        "href", "https://github.com/aisathome/aisathome/blob/main/CONTRIBUTING.md")
    expect(page.locator("header nav.top-links a[aria-current=page]")).to_have_count(0)
    # The docs sidebar's About group lists it after the FAQ, and marks it here.
    about = [a.inner_text().strip() for a in page.locator("nav.sidebar ul.top-level details", has_text="Mission").locator("a").all()]
    assert about == ["Mission", "FAQ", "Community", "Privacy", "Terms of use", "Contribute"], about
    expect(page.locator("nav.sidebar ul.top-level a[href='/community/']")).to_have_attribute("aria-current", "page")
    elsewhere = [u for u in asked if not u.startswith((dist_url, "data:", "blob:"))]
    assert not elsewhere, elsewhere


def boards_preview(page, dist_url):
    """/community/ with the boards' preview of the tests' fixed feeds (site/tests/fixtures/boards-feed.json, which CI
    builds from: BOARDS_FEED). A local build from the live feeds, or without a preview, skips."""
    page.goto(dist_url + "/community/")
    box = page.locator("[data-community-preview]")
    if not os.environ.get("CI") and (box.count() == 0 or box.get_attribute("data-generated") != "2026-12-05T12:00:00.000Z"):
        pytest.skip("site/dist was not built with BOARDS_FEED=tests/fixtures/boards-feed.json")
    expect(box).to_have_attribute("data-generated", "2026-12-05T12:00:00.000Z")
    return box


def test_community_previews_the_message_boards(site_pages, dist_url):
    """Above "Where to go for what": the five threads with the newest posts (title as text, board, date of the last
    post), each linking to its thread on the BOINC site; when the copy was read; the three boards with their threads
    and last post, a board without a thread saying so; and the note that reading and posting happen on the BOINC
    site. Nothing of a post's text, no reply or post counts (the feeds have none), nothing loaded from elsewhere."""
    page = site_pages(width=1400)
    asked = []
    page.on("request", lambda r: asked.append(r.url))
    box = boards_preview(page, dist_url)
    expect(box.get_by_role("heading", name="Latest on the message boards")).to_be_visible()
    items = box.locator("[data-community-threads] li")
    got = [(li.locator("a").inner_text(), li.locator("a").get_attribute("href"), li.locator("span").inner_text()) for li in items.all()]
    assert got == [
        ("Test thread: a task & its log", BOINC + "forum_thread.php?id=106", "Problems and questions, last post 5 Dec 2026"),
        ("Test thread: app version 9.99", BOINC + "forum_thread.php?id=102", "News, last post 4 Dec 2026"),
        ("Test thread: first task stays at 0%", BOINC + "forum_thread.php?id=103", "Problems and questions, last post 3 Dec 2026"),
        ("Test thread: can't attach", BOINC + "forum_thread.php?id=105", "Problems and questions, last post 2 Dec 2026"),
        ("Test thread: welcome", BOINC + "forum_thread.php?id=101", "News, last post 1 Dec 2026"),
    ], got
    expect(items.locator("b")).to_have_count(0)  # a title is text, never HTML
    asof = box.locator("[data-community-asof]")
    expect(asof).to_contain_text("As of 5 Dec 2026, 12:00 UTC: a copy from the site’s last build.")
    expect(asof.get_by_role("link", name="Open the boards on the BOINC site")).to_have_attribute("href", BOARDS)
    expect(box.get_by_role("heading", name="All three boards")).to_be_visible()
    heads = [th.inner_text() for th in box.locator("[data-community-boards] thead th").all()]
    assert heads == ["Board", "Threads", "Last post"], heads
    rows = [[c.inner_text().replace("\n", " | ") for c in tr.locator("th, td").all()] for tr in box.locator("[data-community-boards] tbody tr").all()]
    assert rows == [
        ["News | New app versions, outages, changes announced in advance", "2", "4 Dec 2026"],
        ["Number crunching | Credit, performance, GPUs and settings", "0", "No posts yet"],
        ["Problems and questions | Attaching, tasks that fail, anything that does not work", "4", "5 Dec 2026"],
    ], rows
    for n in (1, 2, 3):
        expect(box.locator(f'[data-community-boards] tr[data-board="{n}"] a')).to_have_attribute("href", f"{BOINC}forum_forum.php?id={n}")
    note = box.locator("[data-community-note]")
    expect(note).to_contain_text("This is a read-only preview.")
    expect(note).to_contain_text("you read and post there")
    expect(note.get_by_role("link", name="Join the BOINC project")).to_have_attribute("href", "/node/boinc/")
    expect(box).not_to_contain_text("never shows")
    expect(box).not_to_contain_text(re.compile("repl(y|ies)", re.I))
    # The preview comes first; with it, the three boards are not listed a second time in words.
    order = page.locator(".sl-markdown-content :is(h2, h3)").all_inner_texts()
    assert order[:3] == ["Latest on the message boards", "All three boards", "Where to go for what"], order
    expect(page.locator(".sl-markdown-content p", has_text="There are three")).to_have_count(0)
    elsewhere = [u for u in asked if not u.startswith((dist_url, "data:", "blob:"))]
    assert not elsewhere, elsewhere


@pytest.mark.parametrize("js", [True, False])
@pytest.mark.parametrize("width", [390, 1400])
def test_community_preview_fits_and_needs_no_script(site_pages, dist_url, width, js):
    """The preview and the two cards at 390 px and on a desktop, with and without JavaScript: all there, and nothing
    scrolls sideways."""
    page = site_pages(width=width, height=844, js=js)
    box = boards_preview(page, dist_url)
    expect(box.locator("[data-community-threads] li")).to_have_count(5)
    expect(box.locator("[data-community-boards] tbody tr")).to_have_count(3)
    expect(page.locator("[data-community-teams]")).to_be_visible()
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), f"the page scrolls sideways at {width} px"
    for sel in ("[data-community-boards]", "[data-community-threads]", ".com-cards"):
        b = page.locator(sel).bounding_box()
        assert b["x"] >= 0 and b["x"] + b["width"] <= width + 1, (sel, b)


@pytest.mark.parametrize("width", [390, 1400])
def test_community_table_fits_a_phone(site_pages, dist_url, width):
    """"Where to go for what" at 390 px: nothing scrolls sideways, each row is a block of its own (what you want, the
    place, the note, one below the other) and the first row's note is whole inside the window (it was cut off at the
    right edge). On a desktop it is a table: the three cells side by side, under their headings."""
    page = site_pages(width=width, height=844)
    page.goto(dist_url + "/community/")
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), f"the page scrolls sideways at {width} px"
    table = page.locator("[data-community-places]")
    cells = [c.bounding_box() for c in table.locator('tr[data-place="boards"] > *').all()]
    assert len(cells) == 3
    for b in table.locator("tbody tr > *").all():
        box = b.bounding_box()
        assert box["x"] >= 0 and box["x"] + box["width"] <= width, f"a cell reaches past the window at {width} px: {box}"
    note = table.locator('tr[data-place="boards"] td').last
    expect(note).to_contain_text("Posting needs an account on the BOINC project")
    assert page.evaluate("(e) => e.scrollWidth <= e.clientWidth", note.element_handle()), "the note's text is clipped"
    if width == 390:
        assert cells[0]["y"] + cells[0]["height"] <= cells[1]["y"] + 1 and cells[1]["y"] + cells[1]["height"] <= cells[2]["y"] + 1, cells
        assert all(c["width"] > 300 for c in cells), cells
        expect(table.locator("thead")).not_to_have_css("display", "none")  # clipped out of sight, not removed
    else:
        assert cells[0]["x"] < cells[1]["x"] < cells[2]["x"] and abs(cells[0]["y"] - cells[2]["y"]) < 2, cells
        expect(table.locator("thead th", has_text="Good to know")).to_be_visible()


def test_home_faq_and_boinc_page_link_the_message_boards(site_pages, dist_url):
    """The home page's community links (message boards, Discord, the community page), the FAQ's BOINC answers and
    /node/boinc/ all reach the message boards; the FAQ's first answer says GPUs, not one vendor's."""
    page = site_pages()
    page.goto(dist_url + "/")
    links = page.locator("[data-home-community]")
    expect(links.get_by_role("link", name="Message boards")).to_have_attribute("href", BOARDS)
    expect(links.get_by_role("link", name="Discord")).to_have_attribute("href", "/discord/")
    expect(links.get_by_role("link", name="All community places")).to_have_attribute("href", "/community/")
    page.goto(dist_url + "/about/faq/")
    main = page.locator(".sl-markdown-content")
    expect(main.locator(f'a[href="{BOARDS}"]')).to_have_count(1)
    expect(main).to_contain_text("on their own GPUs")
    expect(main).not_to_contain_text("on their own NVIDIA GPUs")
    page.goto(dist_url + "/node/boinc/")
    main = page.locator(".sl-markdown-content")
    expect(main.get_by_role("heading", name="Help and message boards")).to_be_visible()
    expect(main.get_by_role("link", name="message boards", exact=True)).to_have_attribute("href", BOARDS)
    expect(main.get_by_role("link", name="community page", exact=True)).to_have_attribute("href", "/community/")


FAQ_GROUPS = ["The project", "Contributing a GPU", "Using the model", "Your question is not here?"]
# The anchors the questions had before they were grouped: links to them keep working.
FAQ_ANCHORS = [
    "what-is-aishome", "what-science-does-it-do", "is-aishome-a-boinc-project",
    "how-is-aishome-different-from-petals-or-paid-gpu-networks", "why-aishome",
    "what-do-i-need-to-contribute-a-gpu", "can-i-run-a-node-on-windows-or-a-smaller-gpu",
    "do-volunteers-get-paid-is-there-a-token", "is-it-safe-to-run-on-my-computer",
    "can-i-run-it-next-to-other-boinc-projects", "gridcoin",
    "is-it-free", "is-it-private", "which-model-runs",
]


def test_faq_groups_questions_and_keeps_anchors(site_pages, dist_url):
    """The FAQ groups its questions under three headings, each question keeps its anchor and is in the FAQPage data,
    the answers name only cards that passed, and the page ends with where to ask; Mission points at the FAQ."""
    page = site_pages()
    page.goto(dist_url + "/about/faq/")
    main = page.locator(".sl-markdown-content")
    expect(main.locator("h2")).to_have_text(FAQ_GROUPS)
    assert main.locator("h3").evaluate_all("els => els.map(e => e.id)") == FAQ_ANCHORS
    questions = [t.strip() for t in main.locator("h3").all_inner_texts()]
    ld = [json.loads(t) for t in page.locator('script[type="application/ld+json"]').all_inner_texts()]
    faq = [d for d in ld if d.get("@type") == "FAQPage"]
    assert len(faq) == 1
    assert [q["name"] for q in faq[0]["mainEntity"]] == questions
    assert len(questions) == 14
    for q in faq[0]["mainEntity"]:
        assert not any(g in q["acceptedAnswer"]["text"] for g in FAQ_GROUPS), q["name"]
    expect(main).not_to_contain_text("4060")
    expect(main).to_contain_text("RTX 5060 Ti")
    expect(main).to_contain_text("hardened, not confidential")
    expect(main).to_contain_text("voluntary and unpaid")
    expect(main).to_contain_text("No download is risk-free")
    expect(main).to_contain_text("the installers are NVIDIA only")
    # Every link within the site resolves, anchors included.
    hrefs = sorted({h for h in main.locator("a").evaluate_all("els => els.map(e => e.getAttribute('href'))")
                    if h and h.startswith("/") and not h.startswith(GATEWAY_PATHS)})
    for href in hrefs:
        path, _, frag = href.partition("#")
        r = page.request.get(dist_url + path, max_redirects=0)
        assert r.status == 200, f"{href}: HTTP {r.status}"
        if frag:
            assert re.search(rf'id="{re.escape(frag)}"', r.text()), f"{href}: no element with that id"
    last = main.locator("h2", has_text="Your question is not here?").locator("xpath=following::p[1]")
    assert last.locator("a").evaluate_all("els => els.map(e => e.getAttribute('href'))") == ["/community/", "/about/privacy/", "/about/terms/"]
    # On a phone the grouped page does not scroll sideways.
    page.set_viewport_size({"width": 390, "height": 844})
    page.goto(dist_url + "/about/faq/")
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    page.goto(dist_url + "/about/")
    main = page.locator(".sl-markdown-content")
    expect(main.get_by_role("heading", name="Questions and answers")).to_be_visible()
    expect(main.get_by_role("link", name="FAQ", exact=True)).to_have_attribute("href", "/about/faq/")
    expect(main.get_by_role("link", name="Community", exact=True)).to_have_attribute("href", "/community/")


# ---- the live strip (a fixed /v1/stats)

STATS = gateway_answer("stats.json", {"updated": "2026-11-13T16:10:23Z", "nodes.online": 2, "total.completed": 11_000, "total.tokens": 5_250_000})
TOKENS_LABEL = "Tokens processed"
TOKENS_NOTE = "on consumer GPUs with open models, not OpenAI, Anthropic or Google"


def _live_strip(page, url):
    page.route("**/v1/stats", lambda r: r.fulfill(status=200, content_type="application/json", body=json.dumps(STATS)))
    page.goto(url)
    strip = page.locator("[data-live-stats]").first
    expect(strip).to_be_visible()  # hidden until the /v1/stats numbers arrive
    return strip


def test_live_tokens_stat_and_its_note(site_pages, dist_url):
    """The live strip's token count reads "Tokens processed", with one muted line under that stat only saying
    where (consumer GPUs, open models). The three numbers stay on one line on a desktop; on a phone the note wraps inside the screen.
    The home page; the network page's strip has its own five numbers (test_site_network.py)."""
    page = site_pages()
    for path in ("/",):
        strip = _live_strip(page, dist_url + path)
        item = strip.locator(".live-item").filter(has=page.locator('[data-stat="tokens"]'))
        expect(item.locator('[data-stat="tokens"]')).to_have_text("5.25M")
        expect(item.locator("dt")).to_have_text(TOKENS_LABEL)
        note = strip.locator("[data-stat-note]")
        expect(note).to_have_count(1)  # under the tokens stat only
        expect(item.locator("[data-stat-note]")).to_have_text(TOKENS_NOTE)
        expect(note).to_be_visible()
        number = item.locator('[data-stat="tokens"]').bounding_box()
        label = item.locator("dt").bounding_box()
        below = note.bounding_box()
        assert number["y"] < label["y"] <= below["y"], f"{path}: number {number}, label {label}, note {below}"
        assert float(note.evaluate("e => parseFloat(getComputedStyle(e).fontSize)")) < \
            float(item.locator("dt").evaluate("e => parseFloat(getComputedStyle(e).fontSize)")), f"{path}: the note is not smaller than the label"
        tops = [round(b["y"]) for b in (d.bounding_box() for d in strip.locator("dd[data-stat]").all())]
        assert max(tops) - min(tops) <= 1, f"{path}: the numbers are not on one line: {tops}"
    page.set_viewport_size({"width": 390, "height": 844})
    for path in ("/",):
        strip = _live_strip(page, dist_url + path)
        assert page.evaluate("document.documentElement.scrollWidth") <= 390, f"{path}: the page scrolls sideways"
        box = strip.locator("[data-stat-note]").bounding_box()
        assert box["x"] >= 0 and box["x"] + box["width"] <= 390, f"{path}: the note on a phone: {box}"


# ---- the menu at every width (site/src/components/Header.astro, Sidebar.astro, HeaderLinks.astro): a phone menu
# button on pages without a sidebar, the main links on top of the sidebar's menu, a Menu button from 50rem, and the
# links in the header from 64rem (1024 px) on pages without a sidebar and from 75rem (1200 px) on the others. (The
# gateway's own pages have their own menu.)

MENU = ["Science", "Run a node", "Network", "Docs", "Chat", "Account"]
# What the header's list leaves out: every page's footer links them.
FOOTER_ONLY = [("Community", "/community/"), ("Dev log", "/devlog/"), ("About", "/about/")]
MENU_PAGES = ["/", "/network/", "/docs/", "/science/prove2me/", "/devlog/"]
# The width from which the header shows the links (below it, down to 50rem, the Menu button).
LINKS_FROM = {path: 1024 if path == "/" else 1200 for path in MENU_PAGES + ["/community/", "/node/"]}
# The menu buttons: ours on pages without a sidebar, Starlight's (it opens the sidebar), the header's Menu (from 50rem).
BUTTONS = ["details.phone-menu > summary", "button.sl-menu-button", "header .right-group details.nav-drop > summary"]
# The main links wherever they are (Starlight's sidebar is a nav labelled "Main" too, so by class).
LINKS = "nav.top-links a, nav.nav-drop-pane a, nav.phone-menu-links a, nav.sidebar-main a"


def _visible_links(page) -> list[str]:
    return [a.inner_text().strip() for a in page.locator(LINKS).all() if a.is_visible()]


def _open_menu(page) -> list[str]:
    """Clicks the one visible menu button and returns the main links it shows, in order."""
    shown = [b for b in BUTTONS if page.locator(b).first.is_visible()]
    assert len(shown) == 1, f"menu buttons visible on {page.url}: {shown}"
    assert _visible_links(page) == [], f"main links visible before the menu opened on {page.url}"
    page.locator(shown[0]).first.click()
    page.wait_for_timeout(300)
    return _visible_links(page)


@pytest.mark.parametrize("scheme", ["dark", "light"])
@pytest.mark.parametrize("path", MENU_PAGES)
def test_a_phone_has_a_menu_on_every_page(site_pages, dist_url, path, scheme):
    """At 390 px every page has one menu button that opens all the main links, in the menu's order, in both themes; a
    link in it works; nothing scrolls sideways."""
    page = site_pages(width=390, height=844, scheme=scheme)
    page.goto(dist_url + path)
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), f"{path} scrolls sideways at 390 px"
    assert _open_menu(page) == MENU, f"{path}: the phone menu's links"
    page.locator(LINKS).filter(visible=True).filter(has_text="Science").first.click()
    page.wait_for_url(re.compile(r"/science/$"))


@pytest.mark.parametrize("path", MENU_PAGES)
def test_a_tablet_has_a_menu_on_every_page(site_pages, dist_url, path):
    """From 50rem (820 px) up to the width where the links fit (one pixel below it here too) the header's Menu opens
    the main links, and closes on Escape."""
    for width in (820, LINKS_FROM[path] - 1):
        page = site_pages(width=width, height=844, scheme="dark")
        page.goto(dist_url + path)
        assert _open_menu(page) == MENU, f"{path} at {width} px: the Menu button's links"
        page.keyboard.press("Escape")
        expect(page.locator(LINKS).filter(visible=True)).to_have_count(0)


@pytest.mark.parametrize("path", MENU_PAGES)
def test_a_desktop_shows_the_links_in_the_header(site_pages, dist_url, path):
    """From 75rem (1200 px) the main links are in the header, with no menu button; the home page, which has no
    sidebar, shows them from 64rem (1024 px)."""
    page = site_pages(width=LINKS_FROM[path], height=844, scheme="dark")
    page.goto(dist_url + path)
    assert _visible_links(page) == MENU, f"{path}: the header's links"
    assert not [b for b in BUTTONS if page.locator(b).first.is_visible()], f"{path}: a menu button on a desktop"


HEADER_RIGHT = """() => Math.max(...[...document.querySelectorAll('header.header *')]
    .map((e) => e.getBoundingClientRect()).filter((b) => b.width > 0).map((b) => b.right))"""
# The header's parts in a row: the site's name, the search box, the links (null when the Menu button has them).
HEADER_ROW = """() => {
    const box = (s) => { const b = document.querySelector(s).getBoundingClientRect(); return b.width ? b : null; };
    const name = document.querySelector('header .site-title');
    const links = [...document.querySelectorAll('header nav.top-links a')].map((a) => a.getBoundingClientRect());
    return {name: box('header .site-title'), nameCut: name.scrollWidth > name.clientWidth,
        search: box('header site-search button[data-open-modal]'), links: box('header nav.top-links'),
        linkHeight: Math.max(...links.map((b) => b.height)),
        lineHeight: parseFloat(getComputedStyle(document.querySelector('header nav.top-links a')).lineHeight)};
}"""


def _assert_header_row(page, where: str):
    """Nothing in the header is squeezed: the site's name is whole, the search box is its own width or more and stands
    clear of the name and of the links, and the links are on one line."""
    row = page.evaluate(HEADER_ROW)
    assert not row["nameCut"], f"{where}: the site's name is cut"
    assert row["search"] and row["search"]["width"] >= 140, f"{where}: the search box: {row['search']}"
    assert row["search"]["left"] >= row["name"]["right"], f"{where}: the search box is over the site's name"
    if row["links"]:
        assert row["links"]["left"] >= row["search"]["right"] + 8, f"{where}: the links touch the search box"
        assert row["links"]["height"] < 2 * row["lineHeight"] and row["linkHeight"] < 2 * row["lineHeight"], f"{where}: the links wrap: {row}"


@pytest.mark.parametrize("width", [1024, 1100, 1200, 1216, 1280, 1400, 1440, 1560, 1600])
@pytest.mark.parametrize("path", MENU_PAGES + ["/community/"])
def test_the_header_fits_the_window(site_pages, dist_url, path, width):
    """Between a small laptop and a wide screen nothing in the header reaches past the window's edge or is squeezed,
    and the main links are there: in the header from the page's width for them, behind the one Menu button below it."""
    page = site_pages(width=width, height=844, scheme="dark")
    page.goto(dist_url + path)
    assert page.evaluate(HEADER_RIGHT) <= width, f"{path} at {width} px: the header is wider than the window"
    _assert_header_row(page, f"{path} at {width} px")
    in_header = _visible_links(page)
    assert bool(in_header) == (width >= LINKS_FROM[path]), f"{path} at {width} px: links in the header: {in_header}"
    assert (in_header or _open_menu(page)) == MENU, f"{path} at {width} px: the main links"


@pytest.mark.parametrize("path", ["/node/", "/docs/"])
def test_a_laptop_shows_the_six_links_on_a_docs_page(site_pages, dist_url, path):
    """At 1280 px a page with a sidebar shows the six main links in the header, in order and on one line beside the
    search box, with no Menu button; and with room to spare: they still fit 48 px narrower (a scrollbar, a wider
    font). Community, the dev log and About, which the header does not list, are in the footer."""
    page = site_pages(width=1280, height=844, scheme="light")
    page.goto(dist_url + path)
    header = page.locator("header nav.top-links a")
    expect(header).to_have_text(MENU)
    assert all(a.is_visible() for a in header.all())
    assert not [b for b in BUTTONS if page.locator(b).first.is_visible()], f"{path}: a menu button at 1280 px"
    assert page.evaluate(HEADER_RIGHT) <= 1280
    _assert_header_row(page, f"{path} at 1280 px")
    for label, href in FOOTER_ONLY:
        expect(header.filter(has_text=label)).to_have_count(0)
        expect(page.locator(".site-footer").get_by_role("link", name=label, exact=True)).to_have_attribute("href", href)
    # The margin of the breakpoint (1200 px): with the links forced in, the row still holds 48 px below it, also on a
    # page without a table of contents (/docs/), where the header gives the title more room.
    page.set_viewport_size({"width": 1200 - 48, "height": 844})
    page.add_style_tag(content="header .top-links { display: flex !important } header .nav-drop { display: none !important }")
    _assert_header_row(page, f"{path} at 1152 px with the links forced in")
    assert page.evaluate(HEADER_RIGHT) <= 1152


def test_the_home_page_links_have_room_below_their_breakpoint(site_pages, dist_url):
    """The home page (no sidebar) shows the links from 1024 px; with the links forced in, the row still holds 48 px
    below that. Its footer has Community, the dev log and About too."""
    page = site_pages(width=1024 - 48, height=844, scheme="light")
    page.goto(dist_url + "/")
    page.add_style_tag(content="header .top-links { display: flex !important } header .nav-drop { display: none !important }")
    _assert_header_row(page, "/ at 976 px with the links forced in")
    assert page.evaluate(HEADER_RIGHT) <= 976
    for label, href in FOOTER_ONLY:
        expect(page.locator(".site-footer").get_by_role("link", name=label, exact=True)).to_have_attribute("href", href)


def test_the_menu_marks_the_current_section(site_pages, dist_url):
    """The phone menu marks the section the page is in (aria-current)."""
    page = site_pages(width=390, height=844, scheme="dark")
    page.goto(dist_url + "/network/")
    _open_menu(page)
    expect(page.locator(LINKS).filter(visible=True).and_(page.locator("[aria-current=page]"))).to_have_text("Network")


# ---- the network page's credit tiles with large numbers (a fixed /v1/stats/credit)

def _credit(total: float) -> str:
    return json.dumps(gateway_answer("credit.json", {"total.credit": total, "total.today": 48211.3, "volunteers.count": 34, "nodes.with_credit": 12}))


@pytest.mark.parametrize("width", [390, 820, 1400])
@pytest.mark.parametrize("total,shown", [(2259043, "2,259,043"), (1234567890123, "1,234,567,890,123")])
def test_credit_tiles_fit_large_numbers(site_pages, dist_url, width, total, shown):
    """A total of 2,259,043, and a far larger one, stay inside their tiles on a phone, a tablet and a desktop, in two
    or four columns (never three and one). Before the fix 2,259,043 spilled out at 820 and 1400 px, the larger total at
    every width."""
    page = site_pages(width=width, height=844, scheme="dark")
    page.route("**/v1/stats/credit", lambda r: r.fulfill(status=200, content_type="application/json", body=_credit(total)))
    page.goto(dist_url + "/network/")
    tiles = page.locator("[data-credit-board] .board-sums > div")
    expect(tiles.first.locator("dd")).to_have_text(shown)
    boxes = page.evaluate("""() => [...document.querySelectorAll('[data-credit-board] .board-sums > div')].map(d => {
        const dd = d.querySelector('dd'), r = d.getBoundingClientRect();
        const range = document.createRange(); range.selectNodeContents(dd); const w = range.getBoundingClientRect();
        return {left: r.left, top: r.top, right: r.right, textRight: w.right, textLeft: w.left, overflow: dd.scrollWidth > dd.clientWidth + 1};
    })""")
    for b in boxes:
        assert not b["overflow"] and b["textLeft"] >= b["left"] and b["textRight"] <= b["right"] + 0.5, f"a number spills out of its tile: {b}"
    rows = {}
    for b in boxes:
        rows.setdefault(round(b["top"]), []).append(b)
    assert sorted(len(r) for r in rows.values()) in ([2, 2], [4]), f"tiles per row: {[len(r) for r in rows.values()]}"
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), "the page scrolls sideways"


# ---- the theme shared with the account pages (site/src/scripts/theme-sync.js: the aisathome_theme cookie)

THEME_SELECT = "starlight-theme-select select"


def _theme(page) -> dict:
    return page.evaluate("""() => ({doc: document.documentElement.dataset.theme,
        selects: [...document.querySelectorAll('starlight-theme-select select')].map(s => s.value)})""")


def test_the_theme_cookie_sets_the_theme_and_the_select(site_pages, dist_url):
    """A theme chosen on the account pages (the cookie) paints the page and shows in the theme select, over the
    system's scheme; choosing another in the select writes the cookie."""
    page = site_pages(scheme="dark")
    page.context.add_cookies([{"name": "aisathome_theme", "value": "light", "url": dist_url}])
    page.goto(dist_url + "/docs/")
    t = _theme(page)
    assert t["doc"] == "light" and t["selects"] and set(t["selects"]) == {"light"}, t
    page.locator(THEME_SELECT).filter(visible=True).first.select_option("dark")
    assert page.evaluate("document.documentElement.dataset.theme") == "dark"
    assert "aisathome_theme=dark" in page.evaluate("document.cookie")


def test_back_to_a_cached_page_takes_a_newer_theme(site_pages, dist_url):
    """Back to a page kept in the back/forward cache after the account pages changed the theme: the page and its theme
    select follow the cookie (a pageshow with persisted set, as the browser sends it)."""
    page = site_pages(scheme="dark")
    page.context.add_cookies([{"name": "aisathome_theme", "value": "light", "url": dist_url}])
    page.goto(dist_url + "/docs/")
    assert _theme(page)["doc"] == "light"
    page.context.add_cookies([{"name": "aisathome_theme", "value": "dark", "url": dist_url}])
    page.evaluate("dispatchEvent(new PageTransitionEvent('pageshow', {persisted: true}))")
    t = _theme(page)
    assert t["doc"] == "dark" and set(t["selects"]) == {"dark"}, t
