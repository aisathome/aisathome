// The proved theorems' statements as prove2me's public pages give them (prove2me-statements.ts): read from a page made
// here in the markup prove2me serves (2026-12-03), shown as text with every value escaped, and loaded by the build from
// the committed copy, fetching only what the copy lacks and only when asked.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { BUILD_FETCHES, loadStatements, naturalHTML, parseTheoremPage, savedStatements, sourceHTML, statementLead, statementsOf, type Statement } from '../src/data/prove2me-statements';
import { DESCRIPTION_MAX, TITLE_MAX, headTitle, headTitles, pageDescription, pageTitle } from '../src/data/prove2me-theorems';
import { theoremURL } from '../src/data/prove2me-current';

const URL1 = 'https://prove2.me/theorems/7f145aaf-e97f-4d4f-bd5a-1b6d57c5d1fa';
const NATURAL =
	'Let $\\nu$ be a regular value distribution and let $p=F^{-1}(1-q)$ be the quantile price for $q$. An agent with value $v\\sim\\nu$ accepts with probability exactly $q$:\n\n' +
	'$$\n\\Pr_{v\\sim\\nu}[v\\ge p]=q .\n$$\n\nDifferences from the source:\n- encoding: agent i accepts → `v ≥ p`\n- a [link](https://example.org) and **bold** <b>tag</b>';
const FORMAL = 'namespace SeqPostedPricing\n\ntheorem accept_prob_eq_quantile (q p : ℝ) (h : 0 < q) : q ≤ p → p ≥ q := by sorry\n\nend SeqPostedPricing';
const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
const push = (s: string) => `<script>self.__next_f.push([1,${JSON.stringify(s)}])</script>`;
/** A theorem page in prove2me's markup; `inline` puts the statement in words in its React node, not a text row. */
function page({ inline = false, formal = FORMAL } = {}) {
	const bytes = new TextEncoder().encode(NATURAL).length.toString(16);
	const node = `6:["$","$L13",null,{"className":"h-mh-nl","text":${JSON.stringify(inline ? NATURAL : '$14')}}]\n`;
	// the text row split over two pushes, as the page sends it
	const row = `14:T${bytes},${NATURAL}`;
	return (
		`<html><body><code class="h-pedia-leanname">SeqPostedPricing.accept_prob_eq_quantile</code>` +
		`<p class="h-pedia-meta">by<!-- --> <a href="/users/cefe8406">mikedeng1</a> · <!-- -->Oct 30, 2026</p>` +
		`<section class="h-mh-block"><div class="h-mh-block-label">Preamble</div><pre class="h-mh-statement">import Mathlib\nopen MeasureTheory</pre></section>` +
		(formal ? `<section class="h-mh-block"><div class="h-mh-block-label">Formal statement</div><pre class="h-mh-statement">${esc(formal)}</pre></section>` : '') +
		`<section class="h-mh-block"><div class="h-mh-block-label">Source</div><div class="h-thm-prov-text"><span><span>Chawla et al., arXiv:0907.2435v2, §4, &#x27;p. 6&#x27;</span></span></div></section>` +
		push('0:["$","html"]\n') + push(node) + (inline ? '' : push(row.slice(0, 40)) + push(row.slice(40) + '\n7:null\n')) +
		`</body></html>`
	);
}

test('a prove2me page gives its statement: in Lean, in words (a text row or inline), its author and source', () => {
	for (const inline of [false, true]) {
		const s = parseTheoremPage(page({ inline }), URL1, '2026-12-03T10:00:00Z')!;
		assert.equal(s.formal, FORMAL);
		assert.equal(s.preamble, 'import Mathlib\nopen MeasureTheory');
		assert.equal(s.natural, NATURAL);
		assert.equal(s.author, 'mikedeng1');
		assert.equal(s.lean_name, 'SeqPostedPricing.accept_prob_eq_quantile');
		assert.equal(s.source, "Chawla et al., arXiv:0907.2435v2, §4, 'p. 6'");
	}
	// no Lean statement, or a link that is not a prove2me theorem: nothing
	assert.equal(parseTheoremPage(page({ formal: '' }), URL1, ''), null);
	assert.equal(parseTheoremPage(page(), 'https://example.org/theorems/x', ''), null);
	assert.equal(parseTheoremPage('<html>not found</html>', URL1, ''), null);
});

test('the statement in words reads as text: TeX plain, Markdown dropped, lists kept, every value escaped', () => {
	const html = naturalHTML(NATURAL);
	assert.match(html, /^<p>Let ν be a regular value distribution/);
	assert.match(html, /<p>Pr_\(v∼ν\)\[v ≥ p\] = q\.<\/p>/);
	assert.match(html, /<p>Differences from the source:<\/p><ul><li>encoding: agent i accepts → <code>v ≥ p<\/code><\/li><li>a link and bold &lt;b&gt;tag&lt;\/b&gt;<\/li><\/ul>$/);
	assert.doesNotMatch(html, /<b>|\$|\*\*|https:\/\/example/);
	assert.equal(naturalHTML('Then:\n\n1. one $a$;\n2) two'), '<p>Then:</p><ol><li>one a;</li><li>two</li></ol>');
	const s = { natural: NATURAL } as Statement;
	assert.match(statementLead(s)!, /^Let ν be a regular value distribution and let p = .+ be the quantile price for q\. An agent with value v ∼ ν accepts with probability exactly q\.$/);
	assert.ok(statementLead(s, 60)!.length <= 60 && statementLead(s, 60)!.endsWith('…'));
	assert.equal(statementLead(undefined), null);
	assert.equal(statementLead({ natural: '' } as Statement), null);
	assert.equal(
		sourceHTML('Botero, arXiv:quant-ph/0404176v3, eq. (5) <x>; https://github.com/a/b.lean'),
		'Botero, <a href="https://arxiv.org/abs/quant-ph/0404176v3" rel="nofollow">arXiv:quant-ph/0404176v3</a>, eq. (5) &lt;x&gt;; <a href="https://github.com/a/b.lean" rel="nofollow">https://github.com/a/b.lean</a>',
	);
});

const row = (leaf: string, title: string, kind: 'proof' | 'reuse' = 'proof') => ({ leaf, title, theorem: 'X.y', kind, verdict_at: '2026-11-12T06:51:23Z', submitted_at: '2026-11-12T06:49:21Z' });

test('a theorem page’s title fits in 60 characters, names what it is and is its own; its description in 155', () => {
	const long = row('p2m-52fd8c', 'The quadratures are Hermitian and the anticommutation relations are the Clifford algebra $\\{\\gamma_\\alpha,\\gamma_\\beta\\}=2\\delta_{\\alpha\\beta}$');
	assert.equal(pageTitle(long), 'The quadratures are Hermitian and the… – Lean 4 proof');
	assert.equal(pageTitle(row('p2m-aec6a2', 'Chapter 5, thm_5_6')), 'Chapter 5, thm_5_6 – Lean 4 proof');
	assert.equal(pageTitle(row('p2m-faf1e3', 'Edge count', 'reuse')), 'Edge count – Lean 4 theorem');
	assert.equal(headTitle(row('p2m-000001', 'A </title><script>')), 'A &lt;/title&gt;&lt;script&gt; – Lean 4 proof');
	// two whose cut names are the same name their leaf
	const twins = [row('p2m-111111', 'Lemma 21 — the number of copies of an edge in the cut'), row('p2m-222222', 'Lemma 21 — the number of copies of an edge in the graph'), long];
	const titles = headTitles(twins);
	assert.equal(new Set(titles.values()).size, 3);
	assert.match(titles.get('p2m-111111')!, /\(p2m-111111\) – Lean 4 proof$/);
	assert.equal(titles.get('p2m-52fd8c'), pageTitle(long));
	for (const t of titles.values()) assert.ok(t.length <= TITLE_MAX, t);

	const lead = statementLead({ natural: NATURAL } as Statement, 200);
	const d = pageDescription(long, lead, 'Qwen3.8 27B');
	assert.ok(d.length <= DESCRIPTION_MAX, d);
	assert.match(d, /^Let ν be a regular value distribution .*… Lean 4 proof by Qwen3\.8 27B on AIs@home, accepted by prove2me on 12 November 2026\.$/);
	assert.equal(pageDescription(row('p2m-aec6a2', 'Chapter 5, thm_5_6'), null, 'Qwen3.8 27B'), 'Chapter 5, thm_5_6. Lean 4 proof by Qwen3.8 27B on AIs@home, accepted by prove2me on 12 November 2026.');
	assert.match(pageDescription(row('p2m-faf1e3', 'Edge count', 'reuse'), null, 'Qwen3.8 27B'), /^Edge count\. Closed by reuse of a theorem already proved on prove2me, 12 November 2026\.$/);
});

test('the build takes the committed copy’s statements and fetches only the ones it lacks, only when asked', async () => {
	const s = parseTheoremPage(page(), URL1, '2026-12-01T00:00:00Z')!;
	const copy = new Map([['p2m-7f145a', s]]);
	const URL2 = 'https://prove2.me/theorems/52fd8c73-8391-4352-9576-89aadc86f51a';
	const pages = [{ leaf: 'p2m-7f145a', url: URL1 }, { leaf: 'p2m-52fd8c', url: URL2 }, { leaf: 'p2m-000000', url: '' }];
	const asked: string[] = [];
	const warns: string[] = [];
	const get = async (u: string) => (asked.push(u), page());
	const none = await loadStatements(pages, false, get, (m) => warns.push(m), copy);
	assert.deepEqual([...none.keys()], ['p2m-7f145a']);
	assert.deepEqual(asked, []);
	const both = await loadStatements(pages, true, get, (m) => warns.push(m), copy);
	assert.deepEqual([...both.keys()].sort(), ['p2m-52fd8c', 'p2m-7f145a']);
	assert.deepEqual(asked, [URL2]);
	assert.equal(both.get('p2m-52fd8c')!.url, URL2);
	// a page that fails is left out, with a warning; the build goes on
	const failed = await loadStatements(pages, true, async () => { throw new Error('HTTP 503'); }, (m) => warns.push(m), copy);
	assert.deepEqual([...failed.keys()], ['p2m-7f145a']);
	assert.match(warns.at(-1)!, /p2m-52fd8c.*HTTP 503/);
	// at most BUILD_FETCHES pages per build
	asked.length = 0;
	const many = Array.from({ length: BUILD_FETCHES + 5 }, (_, i) => ({ leaf: `p2m-${String(i).padStart(6, '0')}`, url: URL2 }));
	await loadStatements(many, true, get, (m) => warns.push(m), new Map());
	assert.equal(asked.length, BUILD_FETCHES);
});

test('the committed copy: every entry a prove2me theorem with a Lean statement', () => {
	const saved = savedStatements();
	for (const [leaf, s] of saved) {
		assert.match(leaf, /^p2m-[0-9a-f]{6}([0-9a-f]{2})?$/);
		assert.ok(theoremURL.test(s.url) && s.url.startsWith(`https://prove2.me/theorems/${leaf.slice(4)}`), `${leaf}: ${s.url}`);
		assert.ok(s.formal.includes('sorry'), `${leaf}: no sorry in its statement`);
	}
	assert.equal(statementsOf({ statements: { 'p2m-x': { url: 'https://example.org', formal: 'x' } } }).size, 0);
});
