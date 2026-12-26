#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Split docs/gateway.md and boinc/README.md into one page per part, as a pure move of text.

    python3 scripts/split_docs.py split          # from the single pages in the working tree
    python3 scripts/split_docs.py verify <ref>   # the working tree is <ref> split, nothing else

Both pages grew to one long file that nearly every change edited. `split` cuts each into chunks at
the anchors below (a heading or the first words of a paragraph, each found exactly once), writes
every page from its chunks, turns the old file into an index of the pages, and points the other
files' references to a section ('docs/gateway.md, "Held hosts"') at the page that now holds it.
The text itself is moved, never edited: a page is a title, a line back to the index, and its
chunks; a chunk's relative links get one more "../" (the pages sit a folder deeper), and the one
heading a page's title replaces is dropped.

`verify <ref>` checks that against the single pages at <ref>: the pages' chunks, put back in
order with their links and paths as before, are the old file byte for byte (apart from the
index and the headings the titles replaced), the outputs are exactly what `split` writes from
<ref>, and every other changed file differs from <ref> only by those paths and the code edits
listed in EDITS. Run it on a fresh checkout of the old main to redo the split after main moved:
check out the old main's files, run `split`, then `verify`.
"""
from __future__ import annotations

import os
import posixpath
import re
import subprocess
import sys
from dataclasses import dataclass

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
INDEX_LEAD = "The reference is in one page per part; new text goes in the page it belongs to."


@dataclass
class Doc:
    source: str  # the single page, from the repository's root
    outdir: str  # where its pages go
    back: str  # the line under each page's title
    chunks: list[tuple[str, str | None]]  # (anchor, page) in the file's order; page None: the index
    pages: dict[str, str]  # page -> title, in the index's order
    order: dict[str, list[str]]  # page -> its chunks' anchors, where not the file's order


GATEWAY = Doc(
    source="docs/gateway.md",
    outdir="docs/gateway",
    back="Part of [Running a gateway](../gateway.md).",
    chunks=[
        ("# Running a gateway", None),
        ("The config file is JSON", "config"),
        ("## Workload classes and science projects", "tasks"),
        ("### Campaigns and external results", "campaigns"),
        ("**The accounts file and an older release.**", "accounts"),
        ("**The science database.**", "campaigns"),
        ("### Heartbeats", "tasks"),
        ("## Public statistics", "statistics"),
        ("## A chat front end (Open WebUI)", "accounts"),
        ("## Accounts (sign-in, self-service keys)", "accounts"),
        ("### Contact address and notice", "accounts"),
        ("## Volunteer nodes (self-registered)", "nodes"),
        ("Routing and protections:", "routing"),
        ("The account page shows each node", "account-page"),
        ("Operator commands (the gateway applies them", "nodes"),
        ("### Answer checks and node signals", "node-checks"),
        ("**By host class**", "host-classes"),
        ("**Failures per node and tier**", "node-checks"),
        ("## Chat rules: operator terms", "chat-rules"),
        ("## Connectors and pilots", "connectors"),
        ("### The connector API", "connector-api"),
        ("### Which account a pilot serves", "connectors"),
        ("### Linked accounts", "linked-accounts"),
        ("### What a pilot may serve", "connectors"),
        ("### Pilots wanted", "pilots-wanted"),
        ("### Email sign-in (one-time code and link)", "accounts"),
        ("## Endpoints", "endpoints"),
    ],
    pages={
        "config": "Config, keys and requests",
        "accounts": "Accounts (sign-in, self-service keys)",
        "account-page": "The account page",
        "nodes": "Volunteer nodes (self-registered)",
        "routing": "Routing and protections",
        "node-checks": "Answer checks and node signals",
        "host-classes": "Host classes",
        "chat-rules": "Chat rules: operator terms",
        "tasks": "Workload classes and science projects",
        "campaigns": "Campaigns and external results",
        "statistics": "Public statistics",
        "connectors": "Connectors and pilots",
        "connector-api": "The connector API",
        "linked-accounts": "Linked accounts",
        "pilots-wanted": "Pilots wanted",
        "endpoints": "Endpoints",
    },
    order={
        "accounts": [
            "## Accounts (sign-in, self-service keys)",
            "**The accounts file and an older release.**",
            "### Contact address and notice",
            "### Email sign-in (one-time code and link)",
            "## A chat front end (Open WebUI)",
        ],
    },
)

BOINC = Doc(
    source="boinc/README.md",
    outdir="boinc/docs",
    back="Part of [BOINC pilot app](../README.md).",
    chunks=[
        ("# BOINC pilot app", None),
        ("## How a pilot runs", "pilot"),
        ("## Files", "files"),
        ("## AMD cards", "amd"),
        ("## NVIDIA cards older than the RTX 30 series", "older-nvidia"),
        ("## Windows", "windows"),
        ("## Two apps, one set of files", "app-versions"),
        ("## The wrapper (`wrapper/`)", "wrapper"),
        ("## The bridge (`aisathome-bridge`)", "bridge"),
        ("**Tiers.**", "bridge-tiers"),
        ("Optional: `pilot_gateway`", "bridge"),
        ("## The validator (`validator/`)", "validator"),
        ("## Open", "open"),
    ],
    pages={
        "pilot": "How a pilot runs",
        "files": "Files",
        "app-versions": "App versions",
        "windows": "Windows",
        "amd": "AMD cards",
        "older-nvidia": "NVIDIA cards older than the RTX 30 series",
        "wrapper": "The wrapper (`wrapper/`)",
        "bridge": "The bridge (`aisathome-bridge`)",
        "bridge-tiers": "Tiers and chat pilots (the bridge)",
        "validator": "The validator (`validator/`)",
        "open": "Open",
    },
    order={},
)

DOCS = (GATEWAY, BOINC)

# Code that reads the old files, edited by exact replacement (file, old, new).
EDITS = [
    ("gateway/config_doc_test.go",
     '// configDocs are the documents that describe the gateway\'s config file: docs/gateway.md, and\n'
     '// docs/modelcheck.md for model_check.\n'
     'var configDocs = []string{"../docs/gateway.md", "../docs/modelcheck.md"}\n',
     '// configDocs are the documents that describe the gateway\'s config file: the pages of\n'
     '// docs/gateway/, and docs/modelcheck.md for model_check.\n'
     'func configDocs(t *testing.T) []string {\n'
     '\tpages, err := filepath.Glob("../docs/gateway/*.md")\n'
     '\tif err != nil || len(pages) < 10 {\n'
     '\t\tt.Fatalf("the pages of docs/gateway/ are missing (%d found): %v", len(pages), err)\n'
     '\t}\n'
     '\treturn append(pages, "../docs/modelcheck.md")\n'
     '}\n'),
    ("gateway/config_doc_test.go",
     '\t"os"\n\t"reflect"\n',
     '\t"os"\n\t"path/filepath"\n\t"reflect"\n'),
    ("gateway/config_doc_test.go",
     '\tvar code strings.Builder\n\tfor _, path := range configDocs {\n',
     '\tvar code strings.Builder\n\tdocs := configDocs(t)\n\tfor _, path := range docs {\n'),
    ("gateway/config_doc_test.go",
     'strings.Join(configDocs, " or ")',
     '"docs/gateway/ or docs/modelcheck.md"'),
    ("gateway/config.go",
     "docs/gateway.md names every key",
     "the pages of docs/gateway/ name every key"),
    ("gateway/internal/routedoc/main.go",
     "into docs/gateway.md, between its markers,",
     "into docs/gateway/endpoints.md, between its markers,"),
    ("gateway/internal/routedoc/main.go",
     'const doc = "../../../docs/gateway.md"',
     'const doc = "../../../docs/gateway/endpoints.md"'),
    ("gateway/internal/routedoc/main_test.go",
     "the endpoint table in docs/gateway.md is",
     "the endpoint table in docs/gateway/endpoints.md is"),
    ("gateway/internal/routedoc/main_test.go",
     "docs/gateway.md's endpoint table is out of date",
     "docs/gateway/endpoints.md's endpoint table is out of date"),
    ("node/cmd/aisathome-node/boinc_test.go",
     "as boinc/README.md documents it",
     "as boinc/docs/files.md documents it"),
    ("node/cmd/aisathome-node/boinc_test.go",
     'filepath.Join("..", "..", "..", "boinc", "README.md")',
     'filepath.Join("..", "..", "..", "boinc", "docs", "files.md")'),
    ("node/cmd/aisathome-node/boinc_test.go",
     '"boinc/README.md does not give',
     '"boinc/docs/files.md does not give'),
]

# References whose quoted section is not where the text they cite now is: (file, title) -> page.
OVERRIDES = {
    ("protocol/PROTOCOL.md", "Connectors and pilots"): "connector-api",  # "what each call does"
}

# Files whose references stay as they are: released history, and posts already published.
KEEP = re.compile(r"^(CHANGELOG\.md|changelog\.d/|site/src/content/devlog/|scripts/split_docs\.py$)|/testdata/")

LINK = re.compile(r"\]\(([^)\s]+)((?:\s+\"[^\"]*\")?)\)")  # a target, and an optional "title"
HEADING = re.compile(r"^(#{1,6}) (.+)$")


def fail(msg: str) -> None:
    sys.exit(f"split_docs: {msg}")


def read(path: str) -> str:
    with open(os.path.join(ROOT, path), encoding="utf-8") as f:
        return f.read()


def write(path: str, text: str) -> None:
    full = os.path.join(ROOT, path)
    os.makedirs(os.path.dirname(full), exist_ok=True)
    with open(full, "w", encoding="utf-8") as f:
        f.write(text)


def git(*args: str) -> str:
    return subprocess.run(["git", "-C", ROOT, *args], check=True, capture_output=True, text=True).stdout


def outside_fences(lines: list[str]) -> list[bool]:
    out, fence = [], False
    for line in lines:
        if line.startswith("```"):
            fence = not fence
            out.append(False)
        else:
            out.append(not fence)
    return out


def cut(doc: Doc, text: str) -> list[str]:
    """The source's chunks, one per anchor and in its order; each ends without its blank lines."""
    lines = text.split("\n")
    if lines[-1] != "":
        fail(f"{doc.source} does not end with a newline")
    lines.pop()
    prose = outside_fences(lines)
    starts = []
    for anchor, _ in doc.chunks:
        hits = [i for i, line in enumerate(lines)
                if line.startswith(anchor) and prose[i] and (i == 0 or lines[i - 1] == "")]
        if len(hits) != 1:
            fail(f"{doc.source}: anchor {anchor!r} starts {len(hits)} paragraphs, not 1")
        starts.append(hits[0])
    if starts[0] != 0 or starts != sorted(starts):
        fail(f"{doc.source}: the anchors are not in the file's order")
    chunks = []
    for n, s in enumerate(starts):
        part = lines[s:starts[n + 1] if n + 1 < len(starts) else len(lines)]
        last = n + 1 == len(starts)
        blanks = len(part) - len("\n".join(part).rstrip("\n").split("\n"))
        if blanks != (0 if last else 1):
            fail(f"{doc.source}: chunk {doc.chunks[n][0]!r} ends with {blanks} blank lines")
        chunks.append("\n".join(part[:len(part) - blanks]))
    return chunks


def rebase_links(text: str, src_dir: str, dst_dir: str) -> str:
    """Relative link targets of text, written in src_dir, as dst_dir sees them."""
    def one(m: re.Match[str]) -> str:
        target = m.group(1)
        if re.match(r"^[a-z][a-z0-9+.-]*:|^[#/]", target):
            return m.group(0)
        path, _, frag = target.partition("#")
        new = posixpath.relpath(posixpath.normpath(posixpath.join(src_dir, path)), dst_dir)
        return "](" + new + ("#" + frag if frag else "") + m.group(2) + ")"
    return LINK.sub(one, text)


def slug(title: str) -> str:
    return re.sub(r"[^\w\- ]", "", title.lower()).replace(" ", "-")


def homes(doc: Doc, chunks: list[str]) -> dict[str, str | None]:
    """The page (None: the index) of each heading of the single page, by its anchor."""
    out: dict[str, str | None] = {}
    for (_, page), chunk in zip(doc.chunks, chunks):
        lines = chunk.split("\n")
        for line, prose in zip(lines, outside_fences(lines)):
            if prose and (m := HEADING.match(line)):
                out[slug(m.group(2))] = page
    return out


def fix_anchors(doc: Doc, text: str, here: str | None, home: dict[str, str | None]) -> str:
    """text's links to a heading of the single page ("#x") pointed at the page now holding it."""
    def one(m: re.Match[str]) -> str:
        frag = m.group(1)[1:]
        page = home.get(frag, here)
        if page == here:
            return m.group(0)
        if page is None:
            fail(f"{doc.source}: a page links to #{frag}, which stays in the index")
        src = posixpath.dirname(doc.source) if here is None else doc.outdir
        rel = posixpath.relpath(f"{doc.outdir}/{page}.md", src)
        target = rel if frag == slug(doc.pages[page]) else f"{rel}#{frag}"
        return f"]({target}{m.group(2)})"
    return re.sub(r"\]\((#[^)\s]+)((?:\s+\"[^\"]*\")?)\)", one, text)


def unfix_anchors(doc: Doc, text: str, here_dir: str) -> str:
    """The reverse of fix_anchors: links to a page of doc back to "#x"."""
    def one(m: re.Match[str]) -> str:
        path, _, frag = m.group(1).partition("#")
        page = posixpath.normpath(posixpath.join(here_dir, path))
        name = posixpath.basename(page)[:-3]
        if posixpath.dirname(page) != doc.outdir or name not in doc.pages:
            return m.group(0)
        return f"](#{frag or slug(doc.pages[name])}{m.group(2)})"
    return LINK.sub(one, text)


def page_chunks(doc: Doc, page: str) -> list[int]:
    mine = [i for i, (_, p) in enumerate(doc.chunks) if p == page]
    if page not in doc.order:
        return mine
    want = [next(i for i, (a, _) in enumerate(doc.chunks) if a == anchor) for anchor in doc.order[page]]
    if sorted(want) != mine:
        fail(f"{doc.source}: the order of {page} does not name its chunks")
    return want


def dropped_heading(doc: Doc, page: str, first: str) -> bool:
    m = HEADING.match(first.split("\n", 1)[0])
    return bool(m) and m.group(2) == doc.pages[page] and len(m.group(1)) >= 2


def render(doc: Doc, text: str) -> dict[str, str]:
    """Every output of doc from the single page's text: path -> content."""
    chunks = cut(doc, text)
    src_dir = posixpath.dirname(doc.source)
    pages = {p for _, p in doc.chunks if p}
    if pages != set(doc.pages):
        fail(f"{doc.source}: the pages and the chunks' pages differ")
    home = homes(doc, chunks)
    out, index = {}, [fix_anchors(doc, chunks[0], None, home), "", INDEX_LEAD, ""]
    for page, title in doc.pages.items():
        parts = [chunks[i] for i in page_chunks(doc, page)]
        if dropped_heading(doc, page, parts[0]):
            heading, blank, rest = parts[0].split("\n", 2)
            if blank:
                fail(f"{doc.source}: no blank line under {heading!r}")
            parts[0] = rest
        body = fix_anchors(doc, rebase_links("\n\n".join(parts), src_dir, doc.outdir), page, home)
        path = f"{doc.outdir}/{page}.md"
        out[path] = f"# {title}\n\n{doc.back}\n\n{body}\n"
        if body.count("`") % 2:
            fail(f"{path} has an odd number of backticks")
        rel = posixpath.relpath(path, src_dir)
        index.append(f"- [{title}]({rel})")
        lines = body.split("\n")
        for line, prose in zip(lines, outside_fences(lines)):
            m = HEADING.match(line)
            if prose and m and len(m.group(1)) in (2, 3):
                index.append(f"  - [{m.group(2)}]({rel}#{slug(m.group(2))})")
    out[doc.source] = "\n".join(index) + "\n"
    return out


def anchors(doc: Doc, pages: dict[str, str]) -> dict[str, list[tuple[int, str]]]:
    """Section names a reference may quote, per page: headings (0), bold labels (1), table rows (2)."""
    names: dict[str, list[tuple[int, str]]] = {}
    for path, text in pages.items():
        page = posixpath.basename(path)[:-3]
        if page not in doc.pages:
            continue
        found = [(0, doc.pages[page])]
        for line in text.split("\n"):
            if m := HEADING.match(line):
                found.append((0, m.group(2)))
            elif m := re.match(r"^\*\*(.+?)\*\*", line):
                found.append((1, m.group(1).rstrip(".:")))
            elif m := re.match(r"^\| ([^|]+?) \|", line):
                found.append((2, m.group(1)))
        names[page] = found
    return names


def resolve(names: dict[str, list[tuple[int, str]]], title: str) -> str | None:
    best: list[tuple[int, str]] = []
    for page, found in names.items():
        for kind, name in found:
            exact = name == title
            prefix = len(name) > len(title) and name.startswith(title) and not name[len(title)].isalnum()
            if exact or prefix:
                best.append((kind * 2 + (0 if exact else 1), page))
    if not best:
        return None
    best.sort()
    top = [p for rank, p in best if rank == best[0][0]]
    return top[0] if len(set(top)) == 1 else None


TOKENS = {
    "docs/gateway.md": r"(?<![\w.-])(?:(?:\.\./)*docs/)?gateway\.md",
    "boinc/README.md": r"(?<![\w.-])(?:\.\./)*boinc/README\.md",
}


def ref_pattern(token: str) -> tuple[re.Pattern[str], re.Pattern[str]]:
    path = rf"(?:\[{token}\]\({token}\)|`{token}`|{token})"
    gap = r"[ \t]*(?:\n[ \t]*(?://|#|\*|--)?[ \t]*)?"
    title = r"(?P<q>\\?\")(?P<title>(?:(?!\\?\").){1,90}?)(?P=q)"
    after = re.compile(rf"(?P<path>{path})(?:[ \t]*,)?{gap}{title}", re.S)
    before = re.compile(rf"{title}{gap}in{gap}(?P<path>{path})", re.S)
    return after, before


def rewrite_refs(doc: Doc, text: str, in_docs_dir: bool, names: dict[str, list[tuple[int, str]]],
                 where: str, log: list[str]) -> str:
    """text with each reference to a section of doc's single page pointed at the page holding it."""
    key = doc.source
    token = TOKENS[key]
    for pattern in ref_pattern(token):
        def one(m: re.Match[str]) -> str:
            path = m.group("path")
            if key == "docs/gateway.md" and not in_docs_dir and "docs/gateway.md" not in path:
                return m.group(0)  # a bare gateway.md outside docs/ is some other file
            title = re.sub(r"\s*\n\s*(?://|#|\*|--)?\s*", " ", m.group("title"))
            page = OVERRIDES.get((where, title)) or resolve(names, title)
            if page is None:
                log.append(f"left: {where}: {key}, {title!r}")
                return m.group(0)
            new_path = re.sub(token, lambda t: t.group(0).replace(
                posixpath.basename(key), f"{posixpath.basename(doc.outdir)}/{page}.md"), path)
            return m.group(0).replace(path, new_path, 1)
        text = pattern.sub(one, text)
    return text


def unrewrite(text: str) -> str:
    """The reverse of rewrite_refs: every path to a page back to the single page."""
    text = re.sub(r"(?<![\w.-])((?:\.\./)*(?:docs/)?)gateway/[a-z-]+\.md", r"\1gateway.md", text)
    return re.sub(r"(?<![\w.-])((?:\.\./)*boinc/)docs/[a-z-]+\.md", r"\1README.md", text)


def tracked_text(paths: list[str]) -> dict[str, str]:
    out = {}
    for p in paths:
        if KEEP.search(p) or not os.path.isfile(os.path.join(ROOT, p)):
            continue
        try:
            out[p] = read(p)
        except UnicodeDecodeError:
            continue
    return out


def build(sources: dict[str, str], files: dict[str, str]) -> tuple[dict[str, str], list[str]]:
    """Every file the split writes or changes, from the single pages and the other files' text."""
    log: list[str] = []
    out: dict[str, str] = {}
    rendered = {doc.source: render(doc, sources[doc.source]) for doc in DOCS}
    names = {doc.source: anchors(doc, rendered[doc.source]) for doc in DOCS}
    for doc in DOCS:
        for path, text in rendered[doc.source].items():
            out[path] = text
    edited = dict(files)
    for path, old, new in EDITS:
        if edited.get(path, "").count(old) != 1:
            fail(f"{path}: the text to edit is not there exactly once: {old[:60]!r}")
        edited[path] = edited[path].replace(old, new)
    for path in sorted(set(edited) | set(out)):
        if path in (d.source for d in DOCS):
            continue  # an index: no references to rewrite
        text = out.get(path, edited.get(path))
        if text is None:
            continue
        new = text
        for doc in DOCS:
            new = rewrite_refs(doc, new, path.startswith("docs/") and "/" not in path[5:],
                               names[doc.source], path, log)
        if new != files.get(path):
            out[path] = new
    return out, log


def outputs_of(doc: Doc) -> list[str]:
    return [doc.source] + [f"{doc.outdir}/{p}.md" for p in doc.pages]


def cmd_split() -> None:
    sources = {doc.source: read(doc.source) for doc in DOCS}
    for doc in DOCS:
        if INDEX_LEAD in sources[doc.source]:
            fail(f"{doc.source} is already an index: start from the single page")
        for p in outputs_of(doc)[1:]:
            if os.path.exists(os.path.join(ROOT, p)):
                fail(f"{p} exists already")
    files = tracked_text(git("ls-files").split("\n")[:-1])
    out, log = build(sources, files)
    for path, text in sorted(out.items()):
        write(path, text)
        print(f"wrote {path} ({text.count(chr(10))} lines)")
    for line in log:
        print(line)


def reassemble(doc: Doc, files: dict[str, str], original: str) -> tuple[str, str]:
    """The single page rebuilt from its pages in files, and original less the headings titles replaced."""
    chunks: dict[int, str] = {}
    head, _, _ = files[doc.source].partition("\n\n" + INDEX_LEAD + "\n")
    chunks[0] = unfix_anchors(doc, head, posixpath.dirname(doc.source))
    drop: list[str] = []
    src_dir = posixpath.dirname(doc.source)
    for page, title in doc.pages.items():
        text = files[f"{doc.outdir}/{page}.md"]
        lead = f"# {title}\n\n{doc.back}\n\n"
        if not text.startswith(lead) or not text.endswith("\n"):
            fail(f"{doc.outdir}/{page}.md does not start with its title and the line back")
        body = unrewrite(rebase_links(unfix_anchors(doc, text[len(lead):-1], doc.outdir), doc.outdir, src_dir))
        order = page_chunks(doc, page)
        starts = [0]
        if not body.startswith(doc.chunks[order[0]][0]):
            drop.append(doc.chunks[order[0]][0])  # cut where the heading was: it must be the title's
        for i in order[1:]:
            anchor = doc.chunks[i][0]
            at = body.find("\n\n" + anchor, starts[-1])
            if at < 0:
                fail(f"{doc.outdir}/{page}.md: anchor {anchor!r} not found")
            starts.append(at + 2)
        for n, i in enumerate(order):
            end = starts[n + 1] - 2 if n + 1 < len(starts) else len(body)
            chunks[i] = body[starts[n]:end]
    rebuilt = "\n\n".join(chunks[i] for i in range(len(doc.chunks))) + "\n"
    expected = original
    for anchor in drop:
        page = next(p for a, p in doc.chunks if a == anchor)
        m = HEADING.match(anchor)
        if not m or m.group(2) != doc.pages[page]:
            fail(f"{doc.source}: a page dropped {anchor!r}, which is not its title")
        expected = expected.replace(anchor + "\n\n", "", 1)
    return rebuilt, expected


def ref_files(ref: str) -> dict[str, str]:
    """Every tracked text file at ref but those KEEP names: path -> content."""
    paths = [p for p in git("ls-tree", "-r", "--name-only", ref).split("\n")[:-1] if not KEEP.search(p)]
    batch = subprocess.run(["git", "-C", ROOT, "cat-file", "--batch"], check=True, capture_output=True,
                           input="".join(f"{ref}:{p}\n" for p in paths).encode()).stdout
    out, at = {}, 0
    for p in paths:
        nl = batch.index(b"\n", at)
        header = batch[at:nl].split()
        if header[-1] == b"missing":
            at = nl + 1
            continue
        size = int(header[2])
        raw = batch[nl + 1:nl + 1 + size]
        at = nl + 1 + size + 1
        if header[1] != b"blob":
            continue
        try:
            out[p] = raw.decode("utf-8")
        except UnicodeDecodeError:
            pass
    return out


def cmd_verify(ref: str) -> None:
    old = ref_files(ref)
    sources = {doc.source: old[doc.source] for doc in DOCS}
    ok = True
    for doc in DOCS:
        files = {p: read(p) for p in outputs_of(doc)}
        rebuilt, original = reassemble(doc, files, sources[doc.source])
        if rebuilt != original:
            ok = False
            print(f"MOVE BROKEN: {doc.source}: the pages put back together differ from {ref}")
        else:
            print(f"ok: {doc.source}: its {len(doc.pages)} pages put back together are {ref}'s text")
    expected, _ = build(sources, old)
    for p, text in sorted(expected.items()):
        if not os.path.isfile(os.path.join(ROOT, p)) or read(p) != text:
            ok = False
            print(f"NOT THE SCRIPT'S OUTPUT: {p}")
    changed = git("diff", "--name-only", ref, "--").split("\n")[:-1]
    changed += git("ls-files", "--others", "--exclude-standard").split("\n")[:-1]
    outputs = {p for doc in DOCS for p in outputs_of(doc)}
    modes = {line.split()[3]: line.split()[0] for line in git("ls-tree", "-r", ref).split("\n")[:-1]}
    for p in sorted(set(changed)):
        if p == "scripts/split_docs.py" or p.startswith("changelog.d/") or p in outputs:
            continue
        if p not in expected:
            ok = False
            print(f"UNEXPECTED CHANGE: {p}")
            continue
        back = read(p)
        for path, before, after in EDITS:
            if path == p:
                back = back.replace(after, before)
        if unrewrite(back) != old.get(p):
            ok = False
            print(f"MORE THAN PATHS CHANGED: {p}")
        if p in modes and os.access(os.path.join(ROOT, p), os.X_OK) != (modes[p] == "100755"):
            ok = False
            print(f"MODE CHANGED: {p}")
    print("ok: every other change is a path to a page or a listed code edit" if ok else "verify FAILED")
    sys.exit(0 if ok else 1)


def main() -> None:
    if sys.argv[1:] == ["split"]:
        cmd_split()
    elif len(sys.argv) == 3 and sys.argv[1] == "verify":
        cmd_verify(sys.argv[2])
    else:
        fail("usage: split_docs.py split | verify <ref>")


if __name__ == "__main__":
    main()
