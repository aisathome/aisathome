#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The BOINC project's news is aisathome.org's dev log: no forum, one source.

    news.py --feed https://aisathome.org/devlog/rss.xml --link-prefix https://aisathome.org/devlog/ \
            --master-url https://boinc.aisathome.org/aisathome/ --out <project>/news

Fetches the dev log's RSS feed and writes two files into --out, each atomically (temporary file,
then rename), and only after the whole feed parsed and every item checked:
  news.xml   RSS 2.0 for rss_main.php, which the BOINC client also reads as a notices feed
             (gui_urls.xml): per item title, link, guid, pubDate ("%a, %d %b %Y %H:%M:%S GMT",
             what client/cs_notice.cpp parses) and description; the client drops items older
             than 30 days itself;
  news.html  the front page's news panel (index.php includes it): the latest entries as escaped
             HTML, each title linking to the post on aisathome.org.
On any failure (network, size, XML, an item without title, date or a link outside --link-prefix)
it exits 1 and leaves the last good files in place. Standard library only.
"""
import argparse
import html
import os
import sys
import tempfile
import urllib.request
import xml.etree.ElementTree as ET
from email.utils import format_datetime, parsedate_to_datetime
from datetime import timezone

MAX_BYTES = 1 << 20
RSS_ITEMS = 10
PANEL_ITEMS = 5


def fetch(url):
    req = urllib.request.Request(url, headers={"User-Agent": "aisathome-boinc-news"})
    with urllib.request.urlopen(req, timeout=30) as r:
        if r.status != 200:
            raise ValueError(f"HTTP {r.status}")
        data = r.read(MAX_BYTES + 1)
    if len(data) > MAX_BYTES:
        raise ValueError("feed larger than 1 MB")
    return data


def items_of(data, link_prefix):
    root = ET.fromstring(data)
    channel = root.find("channel")
    if root.tag != "rss" or channel is None:
        raise ValueError("not an RSS 2.0 feed")
    out = []
    for it in channel.findall("item"):
        title = (it.findtext("title") or "").strip()
        link = (it.findtext("link") or "").strip()
        date = (it.findtext("pubDate") or "").strip()
        desc = (it.findtext("description") or "").strip()
        if not title or not date:
            raise ValueError(f"item without title or date: {link!r}")
        if not link.startswith(link_prefix) or any(c in link for c in "\"'<> "):
            raise ValueError(f"link outside {link_prefix}: {link!r}")
        when = parsedate_to_datetime(date)
        if when.tzinfo is None:
            when = when.replace(tzinfo=timezone.utc)
        out.append({"title": title, "link": link, "when": when.astimezone(timezone.utc), "desc": desc})
    if not out:
        raise ValueError("no items")
    out.sort(key=lambda i: i["when"], reverse=True)
    return out


def rfc822(when):
    return when.strftime("%a, %d %b %Y %H:%M:%S GMT")


def render_rss(items, master_url, feed_url):
    # The client shows title and description as HTML (stock forum_rss.inc sends them as CDATA):
    # plain text goes in as escaped HTML inside CDATA (escaping removes any "]]>").
    e = lambda s: html.escape(s, quote=False)
    cdata = lambda s: "<![CDATA[" + html.escape(s, quote=True) + "]]>"
    rows = []
    for i in items[:RSS_ITEMS]:
        rows.append(
            "  <item>\n"
            f"    <title>{cdata(i['title'])}</title>\n"
            f"    <link>{e(i['link'])}</link>\n"
            f"    <guid isPermaLink=\"true\">{e(i['link'])}</guid>\n"
            f"    <pubDate>{rfc822(i['when'])}</pubDate>\n"
            f"    <description>{cdata(i['desc'])}</description>\n"
            "  </item>\n"
        )
    return (
        '<?xml version="1.0" encoding="UTF-8"?>\n<rss version="2.0">\n<channel>\n'
        "  <title>AIs@home news</title>\n"
        f"  <link>{e(master_url)}</link>\n"
        f"  <description>The AIs@home dev log ({e(feed_url)})</description>\n"
        "  <language>en</language>\n"
        f"  <lastBuildDate>{rfc822(items[0]['when'])}</lastBuildDate>\n"
        + "".join(rows)
        + "</channel>\n</rss>\n"
    )


def render_panel(items):
    e = lambda s: html.escape(s, quote=True)
    rows = []
    for i in items[:PANEL_ITEMS]:
        day = f"{i['when'].day} {i['when'].strftime('%B %Y')}"
        rows.append(
            f'<p><span class="lead"><a href="{e(i["link"])}">{e(i["title"])}</a></span><br>\n'
            f"{e(i['desc'])}<br>\n"
            f'<span class="small">{e(day)}</span></p>\n<hr>\n'
        )
    return "".join(rows)


def write_atomic(path, text):
    d = os.path.dirname(path)
    fd, tmp = tempfile.mkstemp(dir=d, prefix=".news-")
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
    ap.add_argument("--feed", required=True)
    ap.add_argument("--link-prefix", required=True)
    ap.add_argument("--master-url", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--file", help="read the feed from this file instead of --feed (tests)")
    a = ap.parse_args()
    try:
        data = open(a.file, "rb").read() if a.file else fetch(a.feed)
        items = items_of(data, a.link_prefix)
    except Exception as ex:  # keep the last good copy
        print(f"news: {a.feed}: {ex}; keeping the last good copy", file=sys.stderr)
        return 1
    write_atomic(os.path.join(a.out, "news.xml"), render_rss(items, a.master_url, a.feed))
    write_atomic(os.path.join(a.out, "news.html"), render_panel(items))
    print(f"news: {len(items)} items, latest {items[0]['link']}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
