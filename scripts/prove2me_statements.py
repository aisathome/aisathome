#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Snapshot the statements of the proved prove2me theorems for the site's theorem pages.

Each proved theorem's page (/science/prove2me/theorems/<leaf>/) shows the theorem as prove2me states
it: the Lean statement, the plain-language statement, the source paper's title and arXiv id, and the
theorem's tags. None of that is in the gateway's records, and prove2me's API needs an account, so this
reads each theorem's public page on prove2.me (robots.txt allows /theorems/) and writes what the pages
need to site/src/data/science/prove2me-statements.json, which the build reads. A theorem missing from
the file keeps a link to its statement on prove2me, as before.

    python3 scripts/prove2me_statements.py                    # fetch the theorems the file lacks
    python3 scripts/prove2me_statements.py --refresh          # fetch every theorem again
    python3 scripts/prove2me_statements.py --from FILE        # the leaves from a local theorems.json

The leaves come from the site's own list (theorems.json, live by default). One request a second.

What is kept, and what is not:
- Only theorems prove2me dates after its licence terms took effect (https://prove2.me/terms): public
  contributions from then on are under the Apache License 2.0, statements included; earlier ones keep
  their own status, so they are left out and keep the link.
- Comments are taken out of the Lean statement (they cite the paper's authors and quote it), and so is
  the closing `:= by sorry`. The plain-language statement stops before prove2me's "Differences from
  the source" list.
- No person's name: not the theorem's prove2me author, not the paper's authors. The paper is named by
  its title, and only when the statement's own comment names that title in the source line.
Standard library only.
"""

from __future__ import annotations

import argparse
import html
import json
import re
import sys
import time
import urllib.request
from datetime import date, datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
OUT = ROOT / "site" / "src" / "data" / "science" / "prove2me-statements.json"
LIST_URL = "https://aisathome.org/science/prove2me/theorems.json"
THEOREM_URL = re.compile(r"^https://prove2\.me/theorems/[0-9a-f-]{36}$")
LEAF = re.compile(r"^p2m-[0-9a-f]{6}([0-9a-f]{2})?$")
# prove2me's terms: public contributions are under Apache-2.0 from 24 September 2026, 15:55 UTC. A
# theorem dated that day may be from before the time, so the first day kept is the next one.
LICENSED_FROM = date(2026, 9, 25)
AGENT = "aisathome-site-statements/1 (+https://aisathome.org/)"
MAX_STATEMENT = 6000
MAX_PLAIN = 2000


def strip_comments(lean: str) -> str:
    """Lean source without its comments: `--` to the end of the line, and `/- -/` blocks (nested,
    doc comments included). Strings are kept as they are."""
    out: list[str] = []
    i, n, depth, in_str = 0, len(lean), 0, False
    while i < n:
        c, two = lean[i], lean[i : i + 2]
        if depth:
            if two == "/-":
                depth, i = depth + 1, i + 2
            elif two == "-/":
                depth, i = depth - 1, i + 2
            else:
                i += 1
            continue
        if in_str:
            out.append(c)
            if c == "\\" and i + 1 < n:
                out.append(lean[i + 1])
                i += 2
                continue
            in_str = c != '"'
            i += 1
            continue
        if c == '"':
            in_str = True
            out.append(c)
            i += 1
        elif two == "/-":
            depth, i = 1, i + 2
        elif two == "--":
            while i < n and lean[i] != "\n":
                i += 1
        else:
            out.append(c)
            i += 1
    return "".join(out)


def clean_statement(lean: str) -> str:
    """The formal statement as the page shows it: no comments, no closing `:= by sorry`, no blank runs."""
    s = strip_comments(lean)
    s = re.sub(r"\s*:=\s*(by\s+)?sorry\b", "", s)
    lines = [ln.rstrip() for ln in s.splitlines()]
    s = re.sub(r"\n{3,}", "\n\n", "\n".join(lines)).strip()
    return s


def _text(fragment: str) -> str:
    """An HTML fragment as text (tags dropped, entities decoded)."""
    return html.unescape(re.sub(r"<[^>]+>", "", fragment))


def block(page: str, label: str) -> str | None:
    """The <pre> of a labelled block ("Formal statement") of a prove2me theorem page, as text."""
    m = re.search(
        r'<div class="h-mh-block-label">' + re.escape(label) + r'</div><pre class="h-mh-statement">(.*?)</pre>',
        page,
        re.S,
    )
    return _text(m.group(1)) if m else None


def source_line(page: str) -> str | None:
    m = re.search(r'<div class="h-thm-prov-text">(.*?)</div>', page, re.S)
    return _text(m.group(1)).strip() if m else None


def published(page: str) -> date | None:
    """The date prove2me shows beside the theorem's Lean name ("Oct 30, 2026")."""
    m = re.search(r'<p class="h-pedia-meta">(.*?)</p>', page, re.S)
    if not m:
        return None
    d = re.search(r"\b([A-Z][a-z]{2}) (\d{1,2}), (\d{4})\b", _text(m.group(1)))
    if not d:
        return None
    try:
        return datetime.strptime(" ".join(d.groups()), "%b %d %Y").date()
    except ValueError:
        return None


_WORKFLOW_TAGS = {"candidate-decomposition"}


def tags(page: str) -> list[str]:
    m = re.search(r'<div class="uf-tag-chips-row">(.*?)</div>', page, re.S)
    if not m:
        return []
    out = [_text(t).strip() for t in re.findall(r"<span[^>]*>(.*?)</span>", m.group(1), re.S)]
    # the topics only: prove2me's formalization pipeline marks its own work with p2o- tags
    return [t for t in out if re.fullmatch(r"[a-z0-9][a-z0-9-]{0,47}", t) and not t.startswith("p2o-") and t not in _WORKFLOW_TAGS][:12]


def _payload(page: str) -> str:
    """The page's React Server Components payload (self.__next_f), joined."""
    chunks = re.findall(r'self\.__next_f\.push\(\[1,"(.*?)"\]\)</script>', page, re.S)
    out = []
    for c in chunks:
        try:
            out.append(json.loads(f'"{c}"'))
        except json.JSONDecodeError:
            continue
    return "".join(out)


def plain_statement(page: str) -> str | None:
    """prove2me's plain-language statement as its author wrote it (Markdown with TeX), up to the
    "Differences from the source" list. Read from the payload, where it is not rendered."""
    p = _payload(page)
    ref = re.search(r'"className":"h-mh-nl","text":"\$([0-9a-f]+)"', p)
    if not ref:
        return None
    m = re.search(r"(?:^|\n)" + ref.group(1) + r":T([0-9a-f]+),", p)
    if not m:
        return None
    raw = p[m.end() :].encode("utf-8")[: int(m.group(1), 16)].decode("utf-8", "ignore")
    text = re.split(r"\n\s*Differences from the source:", raw, maxsplit=1)[0].strip()
    return text or None


_PARTICLES = {"van", "von", "de", "der", "den", "di", "da", "du", "le", "la", "del", "dos", "ter"}
_VENUE = re.compile(
    r"arXiv|SSRN|\bHAL\b|\bDOI\b|doi:|\bSTOC\b|\bFOCS\b|\bSODA\b|NBER|Working Paper|manuscript|Technical Report|"
    r"\bProc\.|Proceedings|\bJ\. |Journal|Oper\. Res\.|Management Science|Econometrica|SIAM|\bvol\.|https?:|\d+\(\d+\)|"
    r"\b(?:19|20)\d\d\b|\bversion\b|\baccepted\b|\bsubmission\b|\bpreprint\b"
)


def _is_person(name: str) -> bool:
    """A person's name as a source line writes it: one to three name words ("Y. Hao", "von Stengel", "Gradwohl–Hahn")."""
    words = [w for w in name.split() if w not in _PARTICLES]
    if not 1 <= len(words) <= 3:
        return False
    return all(re.fullmatch(r"(?:[^\W\d_]\.)+|[^\W\d_a-z][\w'’.–-]*", w) for w in words)


def _is_authors(seg: str) -> bool:
    """A comma-separated piece of a source line that is only names: "Raskhodnikova and Smith", "Adida & Mamani"."""
    return all(_is_person(p) for p in re.split(r"\s+(?:and|&)\s+", seg.strip()) if p) and bool(seg.strip())


def _split(source: str) -> list[str]:
    """A source line's comma-separated pieces; a comma inside brackets does not separate ("(s, S) policies")."""
    out, depth, cur = [], 0, ""
    for i, c in enumerate(source):
        depth += c in "([{"
        depth -= c in ")]}" and depth > 0
        if c == "," and not depth and source[i + 1 : i + 2] == " ":
            out.append(cur)
            cur = ""
            continue
        cur += c
    return [*out, cur]


def paper_from_source(source: str | None) -> str | None:
    """The paper's title from a source line in prove2me's usual form "Authors, Title, venue, place": the first piece
    after the names, with the pieces after it that carry on its words (lower case: "Job matching, coalition formation,
    and gross substitutes"). None unless it reads as a title: three words or more, and no venue, date or page in it."""
    if not source or re.match(r"Wikipedia\b", source):
        return None
    segs = [x.strip().strip("*").strip() for x in _split(source)]
    i = 0
    while i < len(segs) and _is_authors(segs[i]):
        i += 1
    if i == 0 or i >= len(segs):
        return None
    title = [segs[i]]
    for seg in segs[i + 1 :]:
        if seg[:1].islower() and not _VENUE.search(seg) and not re.match(r"pp?\.|proof\b|printed\b|display\b|unnumbered\b|eq\.", seg):
            title.append(seg)
        else:
            break
    t = ", ".join(title).strip()
    if len(t.split()) < 3 or len(t) > 200 or re.match(r"(?:and|&|or)\b", t) or _VENUE.search(t) or re.search(r"\bpp?\. ?\d|§|\b(?:Lemma|Theorem|Proposition|Eq\.) \d", t):
        return None
    return t


def paper_title(formal: str, source: str | None) -> str | None:
    """The paper's title: an *italic* span of the statement's comment that the source line names too, else the source
    line's own title piece (paper_from_source)."""
    if not source:
        return None
    for t in re.findall(r"(?<![*\w])\*([^*\n]{8,200})\*(?![*\w])", formal):
        t = t.strip()
        if t in source and not re.search(r"[`$\\]", t) and not re.match(r"Wikipedia\b", source):
            return t
    return paper_from_source(source)


def arxiv_id(source: str | None) -> str | None:
    m = re.search(r"arXiv:\s*(\d{4}\.\d{4,5})(v\d+)?\b", source or "")
    return m.group(1) if m else None


def entry(url: str, page: str) -> dict | None:
    """What the site keeps of one theorem page, or None when it may not keep it or cannot read it."""
    when = published(page)
    formal = block(page, "Formal statement")
    if not when or when < LICENSED_FROM or not formal:
        return None
    statement = clean_statement(formal)
    if not statement or len(statement) > MAX_STATEMENT:
        return None
    source = source_line(page)
    plain = plain_statement(page)
    return {
        "url": url,
        "published": when.isoformat(),
        "statement": statement,
        "plain": plain if plain and len(plain) <= MAX_PLAIN else None,
        "paper": paper_title(formal, source),
        "arxiv": arxiv_id(source),
        "tags": tags(page),
    }


def fetch(url: str) -> str:
    req = urllib.request.Request(url, headers={"User-Agent": AGENT, "Accept": "text/html,application/json"})
    with urllib.request.urlopen(req, timeout=30) as r:  # noqa: S310 (a fixed https host)
        return r.read().decode("utf-8")


def leaves(src: str) -> list[tuple[str, str]]:
    """(leaf, prove2me url) of every accepted leaf in a theorems.json (a URL or a file)."""
    data = json.loads(fetch(src) if src.startswith("https://") else Path(src).read_text())
    out = []
    for t in data.get("theorems", []):
        leaf, url = t.get("leaf"), t.get("prove2me_url")
        if isinstance(leaf, str) and LEAF.match(leaf) and isinstance(url, str) and THEOREM_URL.match(url):
            out.append((leaf, url))
    return out


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--from", dest="src", default=LIST_URL, help="theorems.json: a URL or a file")
    ap.add_argument("--out", type=Path, default=OUT)
    ap.add_argument("--refresh", action="store_true", help="fetch every theorem, not only the missing ones")
    ap.add_argument("--delay", type=float, default=1.0, help="seconds between requests")
    ap.add_argument("--cache", type=Path, help="a directory to keep the fetched pages in, and read them from")
    a = ap.parse_args(argv)
    have = json.loads(a.out.read_text())["theorems"] if a.out.exists() else {}
    todo = leaves(a.src)
    kept = skipped = failed = 0
    for i, (leaf, url) in enumerate(todo):
        if not a.refresh and leaf in have and have[leaf].get("url") == url:
            continue
        cached = a.cache / f"{leaf}.html" if a.cache else None
        try:
            if cached and cached.exists():
                page = cached.read_text()
            else:
                if i:
                    time.sleep(a.delay)
                page = fetch(url)
                if cached:
                    cached.parent.mkdir(parents=True, exist_ok=True)
                    cached.write_text(page)
            e = entry(url, page)
        except Exception as err:  # noqa: BLE001 (one page's failure skips that page)
            print(f"{leaf}: {err}", file=sys.stderr)
            failed += 1
            continue
        if e:
            have[leaf] = e
            kept += 1
        else:
            have.pop(leaf, None)
            skipped += 1
    doc = {
        "about": "The statements of the proved prove2me theorems, as prove2me's public theorem pages state them "
        "(scripts/prove2me_statements.py). Apache-2.0, as prove2me licenses public contributions (https://prove2.me/terms).",
        "theorems": dict(sorted(have.items())),
    }
    a.out.write_text(json.dumps(doc, ensure_ascii=False, indent=1) + "\n")
    print(f"{len(have)} statements in {a.out.name}: {kept} fetched, {skipped} left out, {failed} failed", file=sys.stderr)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
