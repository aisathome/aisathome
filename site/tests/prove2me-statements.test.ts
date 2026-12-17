// The statements of the proved theorems (src/data/prove2me-statements.ts) and what the theorem pages make of them: the
// snapshot's entries are checked, a statement belongs to the prove2me theorem the records link, its text is escaped,
// and the titles, descriptions, breadcrumbs and neighbours of the pages (prove2me-theorems.ts) use the paper's title.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import raw from '../src/data/science/prove2me-statements.json';
import { plainHTML, plainText, statementFor, statementOf, topics, type Statement } from '../src/data/prove2me-statements';
import {
	DESCRIPTION_MAX, TITLE_MAX, headTitles, namespaceOf, pageDescription, pageTitle, resultLabel, theoremCrumbs, theoremNeighbours,
} from '../src/data/prove2me-theorems';
import { origin } from '../src/data/seo';
import { theoremPageJsonLd } from '../src/data/theorems-jsonld';
import { proofPageJsonLdProblems } from '../scripts/seo-checks.mjs';

const url = 'https://prove2.me/theorems/7f145aaf-e97f-4d4f-bd5a-1b6d57c5d1fa';
const entry = { url, statement: 'theorem t : 1 = 1', plain: 'Let $\\nu$ be **regular**.\n\n- one\n- $x<y$', paper: 'A Paper', arxiv: '2401.01234', tags: ['mechanism-design', 'Bad Tag'] };

test('every entry of the snapshot is one the pages take, and none names a prove2me user', () => {
	const all = Object.entries((raw as { theorems: Record<string, unknown> }).theorems);
	assert.ok(all.length > 0);
	for (const [leaf, e] of all) {
		assert.match(leaf, /^p2m-[0-9a-f]{6}([0-9a-f]{2})?$/);
		assert.ok(statementOf(e), leaf);
		assert.doesNotMatch(JSON.stringify(e), /\/users\/|sorry/, leaf);
	}
});

test('a snapshot entry is checked, and a statement belongs only to the theorem the records link', () => {
	const s = statementOf(entry)!;
	assert.deepEqual(s.tags, ['mechanism-design']);
	assert.equal(statementOf({ ...entry, url: 'https://example.com/theorems/x' }), null);
	assert.equal(statementOf({ ...entry, statement: '' }), null);
	assert.equal(statementOf({ ...entry, arxiv: 'javascript:1' })!.arxiv, null);
	const from = new Map([['p2m-7f145a', s]]);
	assert.equal(statementFor({ leaf: 'p2m-7f145a', url }, from), s);
	assert.equal(statementFor({ leaf: 'p2m-7f145a', url: 'https://prove2.me/theorems/00000000-0000-4000-8000-000000000000' }, from), null);
	assert.equal(statementFor({ leaf: 'p2m-000000', url }, from), null);
	assert.deepEqual(topics(s), ['mechanism design']);
});

test('the plain-language statement is escaped HTML, its TeX in Unicode, a list where the lines are items', () => {
	const html = plainHTML(statementOf(entry)!.plain!);
	assert.equal(html, '<p>Let ν be regular.</p><ul><li>one</li><li>x &lt; y</li></ul>');
	assert.doesNotMatch(plainHTML('<script>alert(1)</script>'), /<script/);
	assert.equal(plainText('**A** $x$\n- b'), 'A x b');
});

const row = (leaf: string, title: string, theorem = 'Toy.Paper.lemma') => ({ leaf, title, theorem, kind: 'proof' as const, verdict_at: '2026-11-12T06:51:23Z', submitted_at: '2026-11-12T06:49:21Z' });

test('a page’s title names the result and its paper when the paper is known, in 60 characters', () => {
	assert.equal(resultLabel('Lemma 3.3 — query norms: unit square sum'), 'Lemma 3.3');
	assert.equal(resultLabel('Proposition 4.1(i), p. 934 — K-convex implies L-convex'), 'Proposition 4.1(i)');
	assert.equal(resultLabel('Equation (8), pp. 15–16 (PDF 16–17) — welfare turning point'), 'Equation (8)');
	assert.equal(resultLabel('§4: offered the price'), '§4');
	assert.equal(resultLabel('The restriction $k<p(Z)$ is best possible'), null);
	const t = row('p2m-a374d1', 'Lemma 3.3 — query norms: unit square sum per query, at most $Q^2/\\alpha^2$ heavy inputs');
	const title = pageTitle(t, false, 'Unconditional Certified Randomness without Structure');
	assert.equal(title, 'Lemma 3.3, Unconditional Certified… – Lean 4 proof');
	assert.ok(title.length <= TITLE_MAX);
	// no label, or no paper: the name, as before
	assert.equal(pageTitle(row('p2m-3755f6', 'The restriction is best possible'), false, 'A proof of a conjecture'), 'The restriction is best possible – Lean 4 proof');
	assert.equal(pageTitle(t), pageTitle(t, false, null));
	// two pages of one paper with the same label name their leaf
	const twins = [row('p2m-111111', 'Lemma 4 — one'), row('p2m-222222', 'Lemma 4 — two')];
	const titles = headTitles(twins, () => 'A Paper About Things');
	assert.equal(new Set(titles.values()).size, 2);
	for (const x of titles.values()) assert.ok(x.length <= TITLE_MAX, x);
});

test('a page’s description names the paper when there is room, in 155 characters', () => {
	const t = row('p2m-a374d1', 'Lemma 3.3 — query norms');
	const d = pageDescription(t, 'Qwen3.8 27B', 'Unconditional Certified Randomness without Structure');
	assert.ok(d.length <= DESCRIPTION_MAX, d);
	assert.equal(d, 'Lemma 3.3 of “Unconditional Certified Randomness without Structure”. Lean 4 proof by Qwen3.8 27B on AIs@home, accepted by prove2me on 12 November 2026.');
	assert.match(pageDescription(row('p2m-3755f6', 'The restriction is best possible'), 'Qwen3.8 27B', 'A proof of a conjecture'), /^The restriction is best possible\. From “A proof of a conjecture”\. Lean 4 proof/);
	const long = row('p2m-52fd8c', 'x'.repeat(30) + ' ' + 'y'.repeat(200));
	assert.ok(pageDescription(long, 'Qwen3.8 27B', 'A'.repeat(90)).length <= DESCRIPTION_MAX);
});

test('breadcrumbs lead from Science to the page; the neighbours are the next newer, the next older and the same namespace', () => {
	const pages = [row('p2m-000001', 'A', 'Paper.a'), row('p2m-000002', 'B', 'Other.b'), row('p2m-000003', 'C', 'Paper.c'), row('p2m-000004', 'D', 'Paper.d')];
	assert.deepEqual(theoremCrumbs(pages[2]).map((c) => c.path), ['/science/', '/science/prove2me/', '/science/prove2me/theorems/', '/science/prove2me/theorems/p2m-000003/']);
	const n = theoremNeighbours(pages, 'p2m-000003');
	assert.equal(n.newer?.leaf, 'p2m-000002');
	assert.equal(n.older?.leaf, 'p2m-000004');
	assert.deepEqual(n.samePaper.map((x) => x.leaf), ['p2m-000001', 'p2m-000004']);
	assert.equal(theoremNeighbours(pages, 'p2m-000001').newer, null);
	assert.equal(namespaceOf({ theorem: 'GeneralQPA.lemma_S4_8' }), 'GeneralQPA');
	assert.equal(namespaceOf({ theorem: 'lemma_alone' }), null);
});

test('a proof page’s JSON-LD: the CreativeWork based on the statement and the paper, and the breadcrumbs, pass the checks', () => {
	const t = { ...row('p2m-7f145a', 'Lemma 2 — a toy'), url };
	const s = statementOf(entry) as Statement;
	const d = theoremPageJsonLd(t, 'Qwen3.8 27B', 'x'.repeat(80), origin, s);
	assert.deepEqual(proofPageJsonLdProblems(d, origin, t.leaf), []);
	const [work, crumbs] = d['@graph'] as unknown as [Record<string, unknown>, { itemListElement: { item: string }[] }];
	assert.deepEqual(work.isBasedOn, [url, { '@type': 'ScholarlyArticle', name: 'A Paper', url: 'https://arxiv.org/abs/2401.01234', identifier: 'arXiv:2401.01234' }]);
	assert.ok((work.keywords as string[]).includes('mechanism design'));
	assert.equal(work.abstract, 'Let ν be regular. one x < y');
	assert.equal(crumbs.itemListElement.at(-1)!.item, `${origin}/science/prove2me/theorems/p2m-7f145a/`);
	// without a statement: the statement link alone, still a graph with breadcrumbs
	const bare = theoremPageJsonLd(t, 'Qwen3.8 27B', 'x'.repeat(80), origin, null);
	assert.deepEqual(proofPageJsonLdProblems(bare, origin, t.leaf), []);
	assert.ok(proofPageJsonLdProblems({ ...d, '@graph': [work] }, origin, t.leaf).length > 0);
});
