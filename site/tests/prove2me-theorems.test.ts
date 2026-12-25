// The proved theorems page (prove2me-theorems.ts) on fixed data: the records of 2026-11-27 (the gateway's public
// records with the reuse backfill applied, tests/fixtures) and the build's history. The expected numbers are counted from the raw
// records here, not from the page's own functions.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { fileURLToPath } from 'node:url';
import raw from '../src/data/science/prove2me.json';
import nov27 from './fixtures/prove2me-records-2026-11-27.json';
import type { Prove2me } from '../src/data/prove2me';
import { historyOf, type Records } from '../src/data/prove2me-records';
import { loadRecords, recordsOf } from '../src/data/prove2me-build';
import {
	CONTRIBUTE, MEDIAN_FROM, SELECTED_FROM, cardOf, headTitle, ctaHTML, ctaCost, trialBarsSVG, costsHTML, listCardOf, quantile, selectionText, theoremFactsHTML, theoremKpisHTML, theoremRowsHTML, theoremsJSON,
	theoremsView, updatedText, DESCRIPTION_MAX, TITLE_MAX, headTitles, pageDescription, pageTitle,
} from '../src/data/prove2me-theorems';
import { theoremCardPNG } from '../src/data/og-card';
import { tokCount } from '../src/data/prove2me-trials';
import { pngSize } from '../scripts/seo-checks.mjs';

const h = historyOf(raw as unknown as Prove2me);
type RawResult = { item: string; campaign: string | null; state: string; labels: Record<string, string>; reuse?: { name: string } | null };
type RawTask = { labels: Record<string, string>; model_min?: number | null; started_at?: string | null; steps?: number | null };
const snap = nov27 as unknown as { results: { results: RawResult[] }; tasks: { tasks: RawTask[] } };
const live = () => recordsOf(nov27)!;
const trialNo = (c: string | null) => Number(/^t(\d+)/.exec(c ?? '')?.[1] ?? 0);

test('a reuse is a reuse: listed and marked, never a proof by the model nor in the costs', () => {
	const v = theoremsView(h, live());
	const reuses = v.theorems.filter((t) => t.kind === 'reuse');
	assert.deepEqual(reuses.map((t) => t.alias).sort(), ['N02', 'N05', 'N18']);
	assert.ok(reuses.every((t) => t.hours === null && t.tokens === null));
	// counted from the raw records: accepted results without a reuse record
	const acceptedRaw = snap.results.results.filter((r) => r.state === 'accepted');
	const ownRaw = acceptedRaw.filter((r) => !r.reuse && r.labels.kind !== 'reuse');
	assert.equal(v.counts.reused, 3);
	assert.equal(v.counts.proofs + v.counts.reused, v.counts.accepted);
	// the build's history adds O04 (trial 3), which the gateway's records hold too or not
	assert.ok(v.counts.proofs >= ownRaw.length && v.counts.proofs <= ownRaw.length + 1, `${v.counts.proofs} vs ${ownRaw.length}`);
	const rows = theoremRowsHTML(v, new Set(['p2m-faf1e3']));
	assert.match(rows, /data-theorem-leaf="p2m-faf1e3" data-kind="reuse"/);
	assert.match(rows, /Closed by reuse: imports <a href="https:\/\/prove2\.me\/theorems\/896d696c[^"]*">WilliamsonShmoys\./);
	assert.match(rows, /<a href="\/science\/prove2me\/theorems\/p2m-faf1e3\/">p2m-faf1e3<\/a>/);
	// a leaf without a page of its own (accepted since the build) links to prove2me only
	assert.doesNotMatch(rows, /href="\/science\/prove2me\/theorems\/p2m-f181df\/"/);
	assert.match(theoremKpisHTML(v).html, /leaves closed by reuse \(not counted as proofs\)<\/dt><dd>3</);
	assert.match(theoremKpisHTML(v).html, new RegExp(`<dt>submissions: ${v.counts.proofs} accepted proofs, 3 reuses, `));
	// the same result without its reuse record counts as a proof (the gateway's record decides, not a file of ours)
	const noRecord: Records = { ...live(), results: live().results.map((r) => (r.item === 'p2m-faf1e3' ? { ...r, reuse: null, labels: { alias: 'N18', kind: 'proof', trial: 't9' } } : r)) };
	assert.equal(theoremsView(h, noRecord).counts.reused, 2);
});

test('the three costs come from the records: the tasks’ model minutes over the accepted proofs', () => {
	const v = theoremsView(h, live());
	const r = live();
	// independently: each accepted proof's own tasks in its trial (trial 6 on), from the raw task list
	const own = snap.results.results
		.filter((x) => x.state === 'accepted' && !x.reuse && trialNo(x.campaign) >= MEDIAN_FROM)
		.map((x) => snap.tasks.tasks.filter((t) => t.labels.trial === x.campaign && t.labels.leaf === x.item).reduce((a, t) => a + (t.model_min ?? 0), 0) / 60)
		.sort((a, b) => a - b);
	assert.ok(v.costs.median);
	assert.equal(v.costs.median.n, own.length);
	assert.ok(Math.abs(v.costs.median.value - quantile(own, 0.5)) < 0.01, `${v.costs.median.value} vs ${quantile(own, 0.5)}`);
	// all-in from trial 11 on: the proofs from those trials
	const recentProofs = snap.results.results.filter((x) => x.state === 'accepted' && !x.reuse && trialNo(x.campaign) >= SELECTED_FROM).length;
	assert.equal(v.costs.recent.proofs, recentProofs);
	assert.equal(v.costs.recent.from, SELECTED_FROM);
	assert.ok(Math.abs(v.costs.recent.perProof! - v.costs.recent.hours / recentProofs) < 1e-9);
	assert.equal(v.costs.overall.proofs, v.counts.proofs);
	assert.ok(v.costs.overall.hours > v.costs.recent.hours);
	// the records move the numbers: twice the model time on every gateway task is twice the median and the recent all-in
	const twice: Records = { ...r, tasks: { ...r.tasks, tasks: r.tasks.tasks.map((t) => ({ ...t, model_min: t.model_min === null || t.model_min === undefined ? t.model_min : t.model_min * 2 })) } };
	const v2 = theoremsView(h, twice);
	assert.ok(Math.abs(v2.costs.median!.value - 2 * v.costs.median.value) < 1e-9);
	assert.ok(Math.abs(v2.costs.recent.perProof! - 2 * v.costs.recent.perProof!) < 1e-9);
	// and the page shows what was computed, never a number of its own
	const html = costsHTML(v2);
	assert.match(html, new RegExp(`<dd>${(2 * v.costs.median.value).toFixed(2)}</dd>`));
	assert.match(selectionText(v), new RegExp(`of the ${v.counts.selected.tried} open leaves tried`));
});

test('from a records file: the page has every number, as of the build; without the gateway the build fails', async () => {
	const b = await loadRecords({ P2M_RECORDS: fileURLToPath(new URL('./fixtures/prove2me-records-2026-11-27.json', import.meta.url)) }, async () => assert.fail('the gateway was asked'));
	assert.equal(b.from, 'file');
	const v = theoremsView(h, b.records);
	assert.ok(v.theorems.length > 50);
	assert.ok(v.costs.median && v.costs.recent.perProof !== null && v.costs.overall.perProof !== null);
	assert.match(updatedText(v, 'build'), /^As of the site’s build, /);
	await assert.rejects(loadRecords({}, async () => { throw new Error('ECONNREFUSED'); }), /could not read the gateway's public records/);
	// the history alone (no records at all) still renders
	const bare = theoremsView(h, null);
	assert.equal(bare.source, 'build');
	assert.ok(theoremRowsHTML(bare, new Set()).length > 0);
});

test('every value is escaped; a theorem’s facts, card and JSON', () => {
	const v = theoremsView(h, live());
	const t = { ...v.theorems.find((x) => x.kind === 'proof')!, title: 'A <script>alert(1)</script> & "x"' };
	const rows = theoremRowsHTML({ ...v, theorems: [t] }, new Set([t.leaf]));
	assert.doesNotMatch(rows, /<script>/);
	assert.match(rows, /A &lt;script&gt;alert\(1\)&lt;\/script&gt; &amp; &quot;x&quot;/);
	// the page's <title> goes to Starlight's head as raw HTML: escaped here, a title cannot close it
	const head = headTitle({ ...t, title: 'A </title><script>alert(1)</script>' });
	assert.doesNotMatch(head, /[<>]/);
	assert.equal(head, 'A &lt;/title&gt;&lt;script&gt;alert(1)&lt;/script&gt; – Lean 4 proof');
	// output tokens lead, prompt tokens after them; GPU-hours are one small line
	assert.match(theoremFactsHTML(t), /data-fact="output"><dt>Output tokens<\/dt><dd>[\d,.]+( M)?<\/dd><\/div><div data-fact="prompt"><dt>Prompt tokens<\/dt><dd>[\d,.]+( M)?<\/dd><\/div><div data-fact="hours"><dt>GPU time<\/dt><dd>about \d+\.\d+ GPU-hours on the nodes that served it</);
	const png = theoremCardPNG(cardOf(t));
	assert.deepEqual(pngSize(png), { width: 1200, height: 630 });
	assert.deepEqual(pngSize(theoremCardPNG(listCardOf(v))), { width: 1200, height: 630 });
	const j = theoremsJSON(v, 'https://aisathome.org', 'Qwen3.8 27B');
	assert.equal(j.theorems.length, v.theorems.length);
	const n18 = j.theorems.find((x) => x.leaf === 'p2m-faf1e3')!;
	assert.equal(n18.kind, 'reuse');
	assert.equal(n18.gpu_hours, null);
	assert.equal(n18.page, 'https://aisathome.org/science/prove2me/theorems/p2m-faf1e3/');
});

test('the headline is the model’s accepted proofs, with what they are out of right under it', async () => {
	const { headline, headlineHTML } = await import('../src/data/prove2me-theorems');
	const v = theoremsView(h, live());
	const own = snap.results.results.filter((r) => r.state === 'accepted' && !r.reuse && r.labels.kind !== 'reuse').length;
	const hl = headline(v, 'Qwen3.8 27B');
	assert.equal(hl.number, v.counts.proofs);
	assert.ok(hl.number >= own && hl.number <= own + 1); // the build's history may add O04 (trial 3)
	assert.match(hl.scope, new RegExp(`^Proofs of ${v.counts.openAccepted} of the ${v.counts.openTried} open leaves tried\\. ${v.counts.submitted} submissions: ${v.counts.proofs} accepted proofs, 3 reuses, 1 rejected(, 1 not judged)?; a reuse is not counted as a proof\\. From trial ${SELECTED_FROM} on, we chose only leaves we judged easy or moderate\\.$`));
	const html = headlineHTML(v, 'Qwen3.8 27B');
	assert.match(html, new RegExp(`<p class="th-hero-n" data-th-headline-n>${v.counts.proofs}</p>`));
	assert.match(html, /<a href="#counts">What the count means →<\/a>/);
	// one more accepted proof in the records is one more in the headline
	const r = live();
	const pending = r.results.find((x) => x.state === 'rejected')!;
	const more: Records = { ...r, results: r.results.map((x) => (x === pending ? { ...x, state: 'accepted', verdict_at: x.verdict_at ?? x.submitted_at } : x)) };
	assert.equal(headline(theoremsView(h, more), 'M').number, hl.number + 1);
});

test('the charts’ series come from the records: the count of accepted proofs over time, and per trial', () => {
	const v = theoremsView(h, live());
	const s = v.series!;
	assert.ok(s);
	// the model's proofs only, oldest first, ending at the headline's number
	assert.equal(s.accepted.length, v.counts.proofs);
	assert.ok(s.accepted.every((a, i) => i === 0 || a.at >= s.accepted[i - 1].at));
	// the gateway's accepted proofs, by verdict time, are all in it
	const rawTimes = snap.results.results.filter((x) => x.state === 'accepted' && !x.reuse).map((x) => (x as unknown as { verdict_at: string }).verdict_at).sort();
	const times = new Set(s.accepted.map((a) => a.at));
	assert.ok(rawTimes.every((t) => times.has(t)));
	// per trial: accepted proofs add up to the headline, and never exceed the open leaves tried
	assert.equal(v.perTrial.reduce((a, b) => a + b.accepted, 0), v.counts.proofs);
	assert.ok(v.perTrial.every((b) => b.accepted <= b.tried));
	const t16 = v.perTrial.find((b) => b.trial === 16)!;
	assert.equal(t16.accepted, snap.results.results.filter((x) => x.state === 'accepted' && !x.reuse && x.campaign === 't16').length);
	// the bars are drawn from it, the selection marked
	const svg = trialBarsSVG(v.perTrial, 640);
	assert.match(svg, /easy and moderate leaves from here/);
	assert.match(svg, new RegExp(`Trial 16: ${t16.accepted} accepted of ${t16.tried} open leaves tried`));
});

test('the call to action: the proof’s own output tokens, the link and who can join', () => {
	const v = theoremsView(h, live());
	const t = v.theorems.find((x) => x.kind === 'proof' && x.output !== null)!;
	assert.equal(ctaCost(t), `This proof took ${t.exact ? '' : 'at least '}${tokCount(t.output!)} output tokens.`);
	assert.equal(ctaCost({ kind: 'proof', output: 388214, exact: true }), 'This proof took 388,000 output tokens.');
	assert.equal(ctaCost({ kind: 'proof', output: 388214, exact: false }), 'This proof took at least 388,000 output tokens.');
	assert.equal(ctaCost({ kind: 'proof', output: null, exact: true }), null);
	const n18 = v.theorems.find((x) => x.leaf === 'p2m-faf1e3')!;
	assert.equal(ctaCost(n18), null);
	const html = ctaHTML(t);
	assert.match(html, /Your GPU could help prove the next lemma\./);
	assert.match(html, new RegExp(`<a href="${CONTRIBUTE.url}" data-th-contribute>Contribute your GPU →</a>`));
	assert.match(html, /24 GB/);
	assert.doesNotMatch(ctaHTML(n18), /output tokens/);
	assert.doesNotMatch(ctaHTML(), /output tokens/);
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

	// the description: the theorem's name, then who proved it and when
	const d = pageDescription(long, 'Qwen3.8 27B');
	assert.ok(d.length <= DESCRIPTION_MAX, d);
	assert.match(d, /^The quadratures are Hermitian .*… Lean 4 proof by Qwen3\.8 27B on AIs@home, accepted by prove2me on 12 November 2026\.$/);
	assert.equal(pageDescription(row('p2m-aec6a2', 'Chapter 5, thm_5_6'), 'Qwen3.8 27B'), 'Chapter 5, thm_5_6. Lean 4 proof by Qwen3.8 27B on AIs@home, accepted by prove2me on 12 November 2026.');
	assert.match(pageDescription(row('p2m-faf1e3', 'Edge count', 'reuse'), 'Qwen3.8 27B'), /^Edge count\. Closed by reuse of a theorem already proved on prove2me, 12 November 2026\.$/);
});
