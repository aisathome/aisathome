// The statements of the proved theorems, as prove2me publishes them (2026-12-03): each theorem's public page on
// prove2.me (https://prove2.me/theorems/<id>) carries its Lean 4 statement, the prove2me user's statement in words, its
// author and its source (a paper, or a Lean file). The gateway's records hold none of it (a result has the theorem's
// link, a campaign item its title and Lean name), and prove2me's API asks for a key, so the site reads the public page.
// Everything here is prove2me's, under the Apache License 2.0 (licence.ts); nothing is written by us or by a model.
//
// science/prove2me-statements.json is the committed copy, by leaf. `npm run statements` adds the accepted leaves it
// lacks (scripts/prove2me-statements.mjs). A build that read the gateway's records (prove2me-build.ts) also fetches the
// statements of the accepted leaves the copy lacks, a few at most, so a new proof's page has its statement at the next
// build; any other build (the committed records, a test fixture, P2M_STATEMENTS=snapshot) uses the copy alone. A leaf
// with neither has its page as before: the link to its statement on prove2me.
//
// SPDX-License-Identifier: Apache-2.0
import saved from './science/prove2me-statements.json';
import { theoremURL } from './prove2me-current';
import { texText } from './tex-text';
import { cut } from './prove2me-theorems';

/** One theorem as prove2me's public page states it. */
export interface Statement {
	/** The theorem's page on prove2me (theoremURL), which the rest is read from. */
	url: string;
	fetched_at: string;
	lean_name: string;
	/** The prove2me user who posted the theorem (their public username there). */
	author: string;
	/** The statement in words, as its author wrote it on prove2me: Markdown with TeX. */
	natural: string;
	/** Lean 4: the imports and opens the statement needs. */
	preamble: string;
	/** Lean 4: the statement itself, `sorry` where the proof goes. */
	formal: string;
	/** Where the theorem is from (a paper, a section, a page; or a link), as prove2me gives it. */
	source: string;
}
export type Statements = ReadonlyMap<string, Statement>;

// ---- reading prove2me's page

const ENTITIES: Record<string, string> = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ' };
const unescape = (s: string) =>
	s.replace(/&(#x[0-9a-f]+|#\d+|[a-z]+);/gi, (m, e: string) =>
		e[0] === '#' ? String.fromCodePoint(e[1] === 'x' || e[1] === 'X' ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10)) : (ENTITIES[e.toLowerCase()] ?? m),
	);
const textOf = (html: string) => unescape(html.replace(/<!-- -->/g, '').replace(/<[^>]*>/g, ''));
/** The page's React data (Next.js: each `self.__next_f.push([1, "..."])` string, in order). */
function flightOf(html: string): string {
	let out = '';
	for (const m of html.matchAll(/self\.__next_f\.push\(\[1,("(?:[^"\\]|\\.)*")\]\)/g)) {
		try {
			out += JSON.parse(m[1]);
		} catch {
			/* a piece that is not a JSON string: skip it */
		}
	}
	return out;
}
/** A text row of the React data (`<id>:T<hex length in UTF-8 bytes>,<text>`). */
function textRow(flight: string, id: string): string | null {
	const head = new RegExp(`(?:^|\\n)${id}:T([0-9a-f]+),`).exec(flight);
	if (!head) return null;
	const bytes = new TextEncoder().encode(flight.slice(head.index + head[0].length));
	return new TextDecoder().decode(bytes.subarray(0, parseInt(head[1], 16)));
}
/** The statement in words: in the React data, inline or as a reference to a text row ("$14"); "" when it is not there. */
function naturalOf(flight: string): string {
	const m = /"className":"h-mh-nl","text":("(?:[^"\\]|\\.)*")/.exec(flight) ?? /"text":("(?:[^"\\]|\\.)*"),"className":"h-mh-nl"/.exec(flight);
	if (!m) return '';
	let v: string;
	try {
		v = JSON.parse(m[1]);
	} catch {
		return '';
	}
	const ref = /^\$([0-9a-f]+)$/.exec(v);
	if (ref) return textRow(flight, ref[1]) ?? '';
	return v.startsWith('$$') ? v.slice(1) : v;
}
const LIMIT = 20000;
const clip = (s: string) => (s.length > LIMIT ? '' : s.trim());

/** A prove2me theorem page's statement; null when the page has no Lean statement where prove2me puts it. */
export function parseTheoremPage(html: string, url: string, fetchedAt: string): Statement | null {
	const block = (label: string) => {
		const m = new RegExp(`<div class="h-mh-block-label">${label}</div>\\s*<pre class="h-mh-statement">([\\s\\S]*?)</pre>`).exec(html);
		return m ? clip(textOf(m[1])) : '';
	};
	const formal = block('Formal statement');
	if (!formal || !theoremURL.test(url)) return null;
	const author = /<p class="h-pedia-meta">by(?:<!-- -->)?\s*<a href="\/users\/[^"]*">([^<]{1,64})<\/a>/.exec(html);
	const lean = /<code class="h-pedia-leanname">([^<]{1,300})<\/code>/.exec(html);
	const source = /<div class="h-mh-block-label">Source<\/div>\s*<div class="h-thm-prov-text">([\s\S]*?)<\/div>\s*<\/section>/.exec(html);
	return {
		url,
		fetched_at: fetchedAt,
		lean_name: lean ? textOf(lean[1]).trim() : '',
		author: author ? textOf(author[1]).trim() : '',
		natural: clip(naturalOf(flightOf(html))),
		preamble: block('Preamble'),
		formal,
		source: source ? clip(textOf(source[1]).replace(/\s+/g, ' ')) : '',
	};
}

// ---- the committed copy and the build's read

/** A statements file (the committed copy): by leaf, each with the fields above. Entries that are not are left out. */
export function statementsOf(d: unknown): Map<string, Statement> {
	const out = new Map<string, Statement>();
	const all = (d as { statements?: Record<string, Partial<Statement>> })?.statements ?? {};
	const str = (v: unknown) => (typeof v === 'string' ? v : '');
	for (const [leaf, s] of Object.entries(all)) {
		if (!s || typeof s.formal !== 'string' || !s.formal || !theoremURL.test(str(s.url))) continue;
		out.set(leaf, {
			url: str(s.url), fetched_at: str(s.fetched_at), lean_name: str(s.lean_name), author: str(s.author),
			natural: str(s.natural), preamble: str(s.preamble), formal: s.formal, source: str(s.source),
		});
	}
	return out;
}
export const savedStatements = () => statementsOf(saved);

/** prove2me's page of a theorem, within `ms`; throws on an HTTP error or a timeout. */
export async function fetchTheoremPage(url: string, ms = 15000): Promise<string> {
	const ctl = new AbortController();
	const timer = setTimeout(() => ctl.abort(), ms);
	try {
		const res = await fetch(url, { signal: ctl.signal, headers: { accept: 'text/html', 'user-agent': 'aisathome-site-build (+https://aisathome.org/)' } });
		if (!res.ok) throw new Error(`HTTP ${res.status}`);
		return await res.text();
	} finally {
		clearTimeout(timer);
	}
}

/** At most this many statements fetched by one build: the copy should hold the rest. */
export const BUILD_FETCHES = 20;

/** The build's statements of the accepted leaves `pages`: the committed copy's, and when `fetchMissing`, the statements
 * of those it lacks (or has for another link) read from prove2me, one page at a time; a page that fails is left out
 * with a warning. */
export async function loadStatements(
	pages: { leaf: string; url: string }[],
	fetchMissing: boolean,
	get: (url: string) => Promise<string> = (u) => fetchTheoremPage(u),
	warn: (msg: string) => void = (m) => console.warn(m),
	copy: Map<string, Statement> = savedStatements(),
): Promise<Map<string, Statement>> {
	const out = new Map<string, Statement>();
	const missing: { leaf: string; url: string }[] = [];
	for (const p of pages) {
		const s = copy.get(p.leaf);
		if (s && s.url === p.url) out.set(p.leaf, s);
		else if (theoremURL.test(p.url)) missing.push(p);
	}
	if (!fetchMissing || !missing.length) return out;
	const now = new Date().toISOString().replace(/\.\d+Z$/, 'Z');
	for (const p of missing.slice(0, BUILD_FETCHES)) {
		try {
			const s = parseTheoremPage(await get(p.url), p.url, now);
			if (s) out.set(p.leaf, s);
			else warn(`prove2me: no Lean statement on ${p.url} (${p.leaf}); its page links the statement instead`);
		} catch (e) {
			warn(`prove2me: ${p.url} (${p.leaf}) did not answer the build (${(e as Error).message}); its page links the statement instead`);
		}
	}
	if (missing.length > BUILD_FETCHES) warn(`prove2me: ${missing.length - BUILD_FETCHES} statements not fetched by this build; npm run statements adds them to the copy`);
	return out;
}

// ---- the page's text

const esc = (v: unknown) => String(v).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]!);
/** Markdown's emphasis and links as their text; TeX as plain text (tex-text.ts). */
const plainLine = (s: string) => texText(s.replace(/\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/(\*\*|__)(.*?)\1/g, '$2'));
/** `code` spans of escaped text as <code>. */
const codeSpans = (escaped: string) => escaped.replace(/`([^`]+)`/g, '<code>$1</code>');

type Block = { kind: 'p' | 'ul' | 'ol'; lines: string[] };
/** The statement in words as blocks: a paragraph per run of lines, a list per run of "- " (or "1. ") lines. */
function blocksOf(natural: string): Block[] {
	const out: Block[] = [];
	for (const para of natural.replace(/\r/g, '').split(/\n\s*\n/)) {
		const start = out.length;
		for (const raw of para.split('\n')) {
			const line = raw.trim();
			if (!line) continue;
			const bullet = /^[-*] +(.*)$/.exec(line), numbered = /^\d+[.)] +(.*)$/.exec(line);
			const item = bullet ?? numbered;
			const kind = bullet ? 'ul' : numbered ? 'ol' : 'p';
			// a run of lines of one kind, within the paragraph
			const last = out.length > start ? out[out.length - 1] : undefined;
			if (last && last.kind === kind) last.lines.push(item ? item[1] : line);
			else out.push({ kind, lines: [item ? item[1] : line] });
		}
	}
	return out;
}

/** The statement in words as HTML (paragraphs and lists, every value escaped); "" without one. */
export function naturalHTML(natural: string): string {
	return blocksOf(natural)
		.map((b) =>
			b.kind === 'p'
				? `<p>${codeSpans(esc(plainLine(b.lines.join(' '))))}</p>`
				: `<${b.kind}>${b.lines.map((l) => `<li>${codeSpans(esc(plainLine(l)))}</li>`).join('')}</${b.kind}>`,
		)
		.join('');
}

/** What the theorem says, in one line of plain text: the first paragraph of its statement in words (to `n` characters),
 * or null when prove2me has none. */
export function statementLead(s: Statement | undefined, n = 240): string | null {
	const first = s ? blocksOf(s.natural).find((b) => b.kind === 'p') : undefined;
	if (!first) return null;
	const line = plainLine(first.lines.join(' ')).replace(/`/g, '').replace(/:$/, '.');
	return line ? cut(line, n) : null;
}

/** Where the theorem is from, as HTML: an arXiv id links its abstract, an https link itself (prove2me's users wrote it:
 * rel nofollow). */
export function sourceHTML(source: string): string {
	return esc(source)
		.replace(/\barXiv:((?:[a-z-]+(?:\.[A-Z]{2})?\/\d{7}|\d{4}\.\d{4,5})(?:v\d+)?)/g, (m, id: string) => `<a href="https://arxiv.org/abs/${id}" rel="nofollow">${m}</a>`)
		.replace(/(^|\s)(https:\/\/[^\s<>"']+)/g, (_m, pre: string, u: string) => `${pre}<a href="${u}" rel="nofollow">${u}</a>`);
}
