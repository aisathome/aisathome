// The statements of the proved theorems, as prove2me states them: the Lean statement, the plain-language statement, the
// source paper's title and arXiv id, and prove2me's tags, for each proof's page (components/TheoremProofPage.astro)
// and its JSON-LD (theorems-jsonld.ts). The gateway's records do not carry them, so they come from a snapshot of
// prove2me's public theorem pages (science/prove2me-statements.json, scripts/prove2me_statements.py), which keeps only
// theorems under prove2me's Apache-2.0 terms and names no person. A theorem the snapshot lacks, or whose prove2me page
// is not the one the records link, keeps its link to prove2me alone.
//
// The snapshot is text from prove2me's users: every value is checked here and escaped wherever it is shown.
// SPDX-License-Identifier: Apache-2.0
import raw from './science/prove2me-statements.json';
import { esc } from './html';
import { texText } from './tex-text';

export interface Statement {
	/** prove2me's page of the theorem: the records' link must be the same. */
	url: string;
	/** The Lean statement without its comments and without `:= by sorry`. */
	lean: string;
	/** The plain-language statement (Markdown with TeX), or null. */
	plain: string | null;
	/** The source paper's title, or null. */
	paper: string | null;
	/** Its arXiv id (2401.01234), or null. */
	arxiv: string | null;
	/** prove2me's tags ("mechanism-design"). */
	tags: string[];
}

const THEOREM_URL = /^https:\/\/prove2\.me\/theorems\/[0-9a-f-]{36}$/;
const ARXIV = /^\d{4}\.\d{4,5}$/;
const TAG = /^[a-z0-9][a-z0-9-]{0,47}$/;
const str = (v: unknown, max: number) => (typeof v === 'string' && v.trim() && v.length <= max ? v : null);

/** One snapshot entry, or null when it is not what it should be. */
export function statementOf(v: unknown): Statement | null {
	const e = v as Record<string, unknown> | null;
	if (!e || typeof e !== 'object') return null;
	const url = str(e.url, 200), lean = str(e.statement, 6000);
	if (!url || !THEOREM_URL.test(url) || !lean) return null;
	const arxiv = str(e.arxiv, 20);
	return {
		url,
		lean,
		plain: str(e.plain, 2000),
		paper: str(e.paper, 200),
		arxiv: arxiv && ARXIV.test(arxiv) ? arxiv : null,
		tags: Array.isArray(e.tags) ? e.tags.filter((t): t is string => typeof t === 'string' && TAG.test(t) && !t.startsWith('p2o-')).slice(0, 12) : [],
	};
}

const all = new Map(
	Object.entries((raw as { theorems?: Record<string, unknown> }).theorems ?? {})
		.map(([leaf, e]) => [leaf, statementOf(e)] as const)
		.filter((x): x is readonly [string, Statement] => !!x[1]),
);

/** A proved leaf's statement, when the snapshot has it for the same prove2me theorem the records link. */
export function statementFor(t: { leaf: string; url: string }, from: ReadonlyMap<string, Statement> = all): Statement | null {
	const s = from.get(t.leaf);
	return s && s.url === t.url ? s : null;
}

/** The paper's title as text (TeX written in Unicode). */
export const paperName = (s: Pick<Statement, 'paper'> | null) => (s?.paper ? texText(s.paper) : null);
export const arxivURL = (id: string) => `https://arxiv.org/abs/${id}`;
/** prove2me's tags as words: "mechanism-design" reads "mechanism design". */
export const topics = (s: Pick<Statement, 'tags'> | null) => (s?.tags ?? []).map((t) => t.replace(/-/g, ' '));

/** The plain-language statement as HTML: a paragraph per block, a list where every line of a block is "- item"; TeX as
 * Unicode text (the site has no TeX renderer), Markdown's emphasis and code marks dropped, every value escaped. */
export function plainHTML(plain: string): string {
	const line = (s: string) => esc(texText(s.replace(/\*\*|__|`/g, '')));
	return plain
		.split(/\n\s*\n/)
		.map((b) => b.trim())
		.filter(Boolean)
		.map((b) => {
			const lines = b.split('\n').map((l) => l.trim()).filter(Boolean);
			if (lines.every((l) => /^[-*] /.test(l))) return `<ul>${lines.map((l) => `<li>${line(l.slice(2))}</li>`).join('')}</ul>`;
			return `<p>${line(b)}</p>`;
		})
		.join('');
}

/** The plain-language statement as one line of text (the JSON-LD's abstract). */
export const plainText = (plain: string) => texText(plain.replace(/\*\*|__|`/g, '').replace(/^\s*[-*] /gm, ''));
