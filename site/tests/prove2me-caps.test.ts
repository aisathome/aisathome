// A trial's cap per leaf (prove2me-caps.ts), read from the campaign's own text and shown in the unit the trial states
// it in: the trials table's "Cap per leaf" column, and in "Working on now" a leaf's output tokens against its own cap,
// where its class is known from its tasks' label `rubric_class`. On the public records of 2026-11-18 (trial 8
// running), with trial 8's text and labels changed to those of a capped trial.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import raw from '../src/data/science/prove2me.json';
import fixture from './fixtures/prove2me-records-2026-11-18.json';
import type { Prove2me } from '../src/data/prove2me';
import type { PublicTask } from '../src/data/prove2me-current';
import { capOf, capText, capWords, leafCap, leafCaps } from '../src/data/prove2me-caps';
import { historyOf, nowDocs, parseCampaigns, parseResults, scienceView, trialDetails, type Records } from '../src/data/prove2me-records';
import { nowBlocksHTML } from '../src/data/prove2me-now';
import { OVER_CAP_NOTE, leafTokensHTML } from '../src/data/prove2me-outlines';
import { trialListHTML, trialSummaryHTML, trialsHeadHTML } from '../src/data/prove2me-view';

const h = historyOf(raw as unknown as Prove2me);
const TOKENS = 'Trial 51 runs 30 leaves on scaffold v28: 5 easy or moderate with a hard cap of 360,000 completion tokens a leaf and 25 moderate-hard with a hard cap of 450,000 (converted at 3,000 completion tokens a budget-minute).';
const GPU_H = 'Trial 47 runs 30 leaves on scaffold v22: 9 easy or moderate with a hard 2.0 GPU-h per-leaf cap and 21 moderate-hard or hard with a hard 2.5 GPU-h cap.';

/** The records with trial 8's text set, and each of its leaves' tasks given a class (none: no label, as before). */
const records = (text: string, classes: Record<string, string> = {}): Records => {
	const tasks = structuredClone(fixture.tasks.tasks) as unknown as PublicTask[];
	for (const t of tasks) if (t.labels.trial === 't8' && classes[t.labels.leaf]) t.labels.rubric_class = classes[t.labels.leaf];
	return {
		updated: fixture.tasks.updated,
		campaigns: parseCampaigns(fixture.campaigns)!.items.map((c) => (c.id === 't8' ? { ...c, text } : c)),
		results: parseResults(fixture.results)!.items,
		tasks: { updated: fixture.tasks.updated, tasks },
	};
};
const t8 = (r: Records) => scienceView(h, r).trials.find((t) => t.label === '8')!;

test('the cap a trial’s text states: output tokens or GPU-hours, each class’s; any other wording is no cap', () => {
	assert.deepEqual(capOf(TOKENS), { unit: 'tokens', low: { n: 5, cap: 360000 }, high: { n: 25, cap: 450000 }, hard: false });
	assert.deepEqual(capOf(GPU_H), { unit: 'gpu_h', low: { n: 9, cap: 2 }, high: { n: 21, cap: 2.5 }, hard: true });
	assert.deepEqual(capOf(TOKENS.replace(/ /g, '\n '))?.low, { n: 5, cap: 360000 }, 'a line break in it is a space');
	for (const other of ['', null, undefined, 'Budget per leaf: 1.5 GPU-h.', 'A cap of 360,000 completion tokens a leaf.', 'one round of 110 steps / 110 min', TOKENS.replace('360,000', '0,000')])
		assert.equal(capOf(other), null, String(other));
	// in the unit the trial states it in, never converted
	assert.equal(capText(capOf(TOKENS)), '360,000 or 450,000 output tokens');
	assert.equal(capText(capOf(GPU_H)), '2.0 or 2.5 GPU-hours');
	assert.equal(capText(null), '');
	assert.equal(capWords(capOf(TOKENS)), '360,000 output tokens (450,000 for a moderate-hard one)');
	assert.equal(capWords(capOf(GPU_H)), '2.0 GPU-hours (2.5 for a moderate-hard or hard one)');
	// a trial with leaves of one class only names that class's cap
	const one = capOf(TOKENS.replace('5 easy', '0 easy'));
	assert.deepEqual([capText(one), capWords(one)], ['450,000 output tokens', '450,000 output tokens']);
});

test('a leaf’s own cap: its class’s in a trial capped in tokens; none without a class, or in a trial capped in GPU-hours', () => {
	const c = capOf(TOKENS);
	assert.deepEqual(['easy', 'moderate', 'moderate-hard'].map((k) => leafCap(c, k)), [360000, 360000, 450000]);
	assert.equal(leafCap(c, 'hard'), null, 'the text does not say which cap a hard leaf has');
	assert.equal(leafCap(capOf(TOKENS.replace('moderate-hard with', 'moderate-hard or hard with')), 'hard'), 450000);
	assert.equal(leafCap(c, undefined), null);
	assert.equal(leafCap(c, 'odd'), null);
	assert.equal(leafCap(capOf(GPU_H), 'easy'), null);
	assert.equal(leafCap(null, 'easy'), null);
});

test('the trials table: a "Cap per leaf" column, in the trial’s own unit, a dash without one', () => {
	assert.match(trialsHeadHTML(), /<span class="tr-c">Scaffold<\/span><span class="tr-c tr-cap">Cap per leaf<\/span><span class="tr-c">Leaves run<\/span>/);
	const cell = (text: string) => /<span class="tr-c tr-cap" data-cell="cap"[^>]*>(.*?)<\/span>(?=<span class="tr-c tr-leaves")/.exec(trialSummaryHTML(t8(records(text)), 1))![1].replace(/<[^>]+>/g, '');
	assert.equal(cell(TOKENS), 'cap per leaf: 360,000 or 450,000 output tokens');
	assert.equal(cell(GPU_H), 'cap per leaf: 2.0 or 2.5 GPU-hours');
	assert.equal(cell('Trial 8 runs scaffold v9.'), 'cap per leaf: –');
	// the build's own trials (1 to 5) state none, and a probe round has none
	const v = scienceView(h, records(TOKENS));
	assert.ok(v.trials.filter((t) => t.source === 'build' || t.probe).every((t) => t.cap === null));
});

test('output tokens against a cap: "388,000 of 450,000", the "of" part apart, a bar; above it, marked', () => {
	assert.equal(leafTokensHTML(388214, null, true), '<span data-now-output="388214">388,000 output tokens so far</span>');
	const under = leafTokensHTML(388214, 450000, true);
	assert.match(under, /^<span class="now-cap" data-now-output="388214" data-now-cap="450000">388,000 <span class="of">of 450,000 output tokens<\/span><span class="cap-bar" aria-hidden="true"><i style="width: 86%"><\/i><\/span><\/span>$/);
	const over = leafTokensHTML(512000, 450000, false);
	assert.match(over, /data-now-cap="450000" data-over>512,000 <span class="of">of 450,000 output tokens<\/span><span class="over" aria-hidden="true">\*<\/span><span class="u"> \(above its cap\)<\/span>/);
	assert.match(over, /<i style="width: 100%">/);
});

test('"Working on now": a leaf with a known class shows its cap, the others none; above a cap, one footnote', () => {
	// trial 8's leaves: N12 used 652,148 output tokens, N14 282,879 so far; C07 (calibration) has no class
	const classes = { 'p2m-527634': 'easy', 'p2m-03d4b4': 'hard' };
	const n14 = (fixture.tasks.tasks as unknown as PublicTask[]).find((t) => t.labels.trial === 't8' && t.labels.alias === 'N14')!.labels.leaf;
	const r = records(TOKENS, { ...classes, [n14]: 'moderate-hard' });
	const html = nowBlocksHTML(nowDocs(null, r), r.tasks, {});
	const row = (alias: string) => new RegExp(`<li[^>]*data-current-leaf="${alias}".*?</summary>`, 's').exec(html)![0];
	assert.match(row('N12'), /data-now-output="652148" data-now-cap="360000" data-over>652,000 <span class="of">of 360,000 output tokens<\/span>/);
	assert.match(row('N14'), /data-now-output="282879" data-now-cap="450000">283,000 <span class="of">of 450,000 output tokens<\/span>/);
	// a hard leaf in a trial whose text names no cap for hard ones, and a leaf without a class: its tokens alone
	assert.match(row('N13'), /<span data-now-output="1114649">1\.1 M output tokens so far<\/span>/);
	assert.doesNotMatch(row('C07'), /data-now-cap/);
	assert.equal((html.match(/data-now-cap=/g) ?? []).length, 2);
	// the footnote says that a cap can be extended, and of no leaf that it was
	assert.equal((html.match(/data-now-over/g) ?? []).length, 1);
	assert.ok(html.includes(`<p class="meta" data-now-over>${OVER_CAP_NOTE}</p>`));
	assert.doesNotMatch(html, /was extended|has been extended/);
	// no leaf above its cap: no footnote; no cap in the trial's text: no cap figure anywhere
	const calm = records(TOKENS, { [n14]: 'moderate-hard' });
	assert.doesNotMatch(nowBlocksHTML(nowDocs(null, calm), calm.tasks, {}), /data-now-over|data-over/);
	const none = records('Trial 8 runs scaffold v9.', classes);
	assert.doesNotMatch(nowBlocksHTML(nowDocs(null, none), none.tasks, {}), /data-now-cap|data-now-over/);
	// a trial capped in GPU-hours: no figure is converted to tokens
	const gpu = records(GPU_H, classes);
	assert.doesNotMatch(nowBlocksHTML(nowDocs(null, gpu), gpu.tasks, {}), /data-now-cap|data-now-over/);
});

test('a trial’s list: a leaf still going shows its line’s numbers, its tokens once and against its cap; over it, one footnote', () => {
	// trial 8: N14 (running, 282,879 so far) and N13 (running, 1,114,649) get a class, and N12 (proved, 652,148) too
	const id = (alias: string) => (fixture.tasks.tasks as unknown as PublicTask[]).find((t) => t.labels.trial === 't8' && t.labels.alias === alias)!.labels.leaf;
	const classes = { [id('N14')]: 'moderate-hard', [id('N13')]: 'moderate-hard', [id('N12')]: 'easy' };
	const list = (r: Records) => trialListHTML(trialDetails([], r, h).find((d) => d.sum.number === 8)!, false);
	const r = records(TOKENS, classes);
	assert.deepEqual([...leafCaps(capOf(TOKENS), 't8', r.tasks.tasks)].sort(), [[id('N12'), 360000], [id('N13'), 450000], [id('N14'), 450000]].sort());
	assert.equal(leafCaps(capOf(GPU_H), 't8', r.tasks.tasks).size, 0);
	const html = list(r);
	const row = (alias: string, of = html) => new RegExp(`<tr data-leaf="${alias}" .*?</tr>`, 's').exec(of)![0];
	const now = nowBlocksHTML(nowDocs(null, r), r.tasks, { compact: true });
	const line = (alias: string) => new RegExp(`<tr[^>]*data-current-leaf="${alias}".*?</tr>`, 's').exec(now)![0];
	// the same span as the leaf's line in "Working on now", under the leaf's line; the row says its output tokens once,
	// and its tokens' column keeps the prompt tokens
	for (const alias of ['N14', 'N13']) {
		// (the table of "Working on now" keeps the words its column's head says for a screen reader: the same text)
		const span = (html: string) => /<span class="now-cap".*?<\/i><\/span><\/span>/.exec(html)![0];
		const said = (html: string) => [/^<span class="now-cap" [^>]*>/.exec(html)![0], html.replace(/<[^>]+>/g, '')];
		assert.deepEqual(said(span(row(alias))), said(span(line(alias))), alias);
		assert.ok(row(alias).includes(`<span class="sub" data-leaf-now>${span(row(alias))}</span></td>`), alias);
		assert.equal((row(alias).match(/output tokens/g) ?? []).length, 1, `${alias}: its tokens once`);
		assert.match(row(alias), /<td data-label="Tokens" class="num" data-cell="tokens"><span class="sub" data-prompt="\d+">[\d,.]+( M)? prompt<\/span><\/td><\/tr>$/);
	}
	assert.match(row('N14'), /data-now-output="282879" data-now-cap="450000">283,000 <span class="of">of 450,000 output tokens<\/span>/);
	assert.match(row('N14'), /data-cell="result">Running<span class="sub" data-leaf-line>Running: outline 1, hole 2<\/span><span class="sub" data-leaf-now><span data-now-holes="0\/3">0 of 3 holes solved<\/span><\/span><span class="sub" data-leaf-now><span class="now-cap"/);
	assert.match(row('N13'), /data-now-output="1114649" data-now-cap="450000" data-over>/);
	// a finished leaf is as it was, whatever its class; a leaf going without a class has its tokens alone
	assert.equal(row('N12'), row('N12', list(records('Trial 8 runs scaffold v9.'))));
	assert.doesNotMatch(row('N12'), /data-now-/);
	assert.match(row('N11'), /<span class="sub" data-leaf-now><span data-now-output="884365">884,000 output tokens so far<\/span><\/span><\/td>/);
	// one footnote under the table for the leaf above its cap; none with no leaf above, no cap, or a cap in GPU-hours
	assert.equal((html.match(/data-trial-over/g) ?? []).length, 1);
	assert.ok(html.includes(`</table></div><p class="caps" data-trial-over>${OVER_CAP_NOTE}</p>`));
	const calm = list(records(TOKENS, { [id('N14')]: 'moderate-hard', [id('N12')]: 'easy' }));
	assert.match(calm, /data-now-cap="450000"/);
	assert.doesNotMatch(calm, /data-trial-over|data-over/);
	for (const text of ['Trial 8 runs scaffold v9.', GPU_H]) assert.doesNotMatch(list(records(text, classes)), /data-now-cap|data-trial-over|data-over/, text);
	// a finished trial: no cap on any row, whatever its text and its tasks' classes
	const ended = records(TOKENS, classes);
	ended.campaigns = ended.campaigns.map((c) => (c.id === 't8' ? { ...c, status: 'finished' as const } : c));
	assert.ok(trialDetails([], ended, h).find((d) => d.sum.number === 8)!.leaves.every((l) => l.cap === undefined));
});

test('no cap per task: a task’s own budget label shows nowhere', () => {
	const r = records(TOKENS, { 'p2m-527634': 'easy' });
	for (const t of r.tasks.tasks) if (t.labels.trial === 't8') t.labels.budget_tokens = '123456';
	const html = nowBlocksHTML(nowDocs(null, r), r.tasks, { full: () => true });
	assert.doesNotMatch(html, /123,456|123456|123k|data-budget/);
});

// ---- one cap for every leaf ("each with a hard cap of ..."), and the wordings the page does not read

const EACH_HARD = 'Trial 59 runs scaffold v28 on 30 hard leaves (hand-picked, one per source), each with a hard cap of 450,000 completion tokens (case_cap 2.5 GPU-h, converted at 3,000 completion tokens a budget-minute).\n\nTrial 59 also runs the calibration leaf on scaffold v22 at 1.5 GPU-h, the control across trials.';
const EACH_FALSE = 'Trial 57 runs 12 leaves on scaffold v28 whose statements a check judged false as written, each with a hard cap of 450,000 completion tokens (case_cap 2.5 GPU-h, converted at 3,000 completion tokens a budget-minute). A disproof our full check verifies is submitted to prove2me as a disproof.\n\nTrial 57 also runs the calibration leaf on scaffold v22 at 1.5 GPU-h, the control across trials.';
const BOTH_HARD = 'Trial 56 runs 30 leaves on scaffold v28, filled easy first, then moderate, then moderate-hard: 12 easy or moderate with a hard cap of 360,000 completion tokens a leaf and 18 moderate-hard or hard with a hard cap of 450,000 (case_cap 2.0 and 2.5 GPU-h, converted at 3,000 completion tokens a budget-minute).';
const CASE_CAPS = 'Trial 60 runs 30 leaves on scaffold v28: 15 new leaves from the theorem catalog, filled easy first, then moderate, then moderate-hard, and 15 leaves an earlier trial failed, still open, retried with carry in the continuation lane. Case caps: 0 easy or moderate at 2.0 GPU-h, the others at 2.5 GPU-h.\n\nTrial 60 also runs the calibration leaf on scaffold v22 at 1.5 GPU-h, the control across trials.';

test('“each with a hard cap of N completion tokens”: one cap for every leaf of the trial', () => {
	for (const text of [EACH_HARD, EACH_FALSE]) {
		const c = capOf(text);
		assert.deepEqual(c, { unit: 'tokens', low: { n: 0, cap: 450000 }, high: { n: 0, cap: 450000 }, hard: true, each: true }, text);
		assert.equal(capText(c), '450,000 output tokens');
		assert.equal(capWords(c), '450,000 output tokens');
		// every leaf with a class has it; the calibration leaf's tasks name none, and its cap is its own
		assert.deepEqual(['easy', 'moderate', 'moderate-hard', 'hard'].map((k) => leafCap(c, k)), [450000, 450000, 450000, 450000]);
		assert.equal(leafCap(c, undefined), null);
	}
	// the sentence as the earlier trials wrote it still reads as it did
	assert.deepEqual(capOf(BOTH_HARD), { unit: 'tokens', low: { n: 12, cap: 360000 }, high: { n: 18, cap: 450000 }, hard: true });
	// strict: "each" must be the leaves of the same sentence, and the cap a count of completion tokens
	for (const other of [
		'Each with a hard cap of 450,000 completion tokens.',
		'Trial 59 runs 30 hard leaves. Its tasks run in lanes, each with a hard cap of 450,000 completion tokens.',
		'Trial 59 runs 30 hard leaves, each with a hard cap of 2.5 GPU-h.',
		'Trial 59 runs 30 hard leaves, each with a cap of 450,000 completion tokens.',
	])
		assert.equal(capOf(other), null, other);
});

test('“Case caps: N easy or moderate at 2.0 GPU-h, the others at 2.5 GPU-h” is not read: the trial shows no cap', () => {
	assert.equal(capOf(CASE_CAPS), null);
	assert.equal(capText(capOf(CASE_CAPS)), '');
	const r = records(CASE_CAPS, { 'p2m-527634': 'moderate-hard' });
	assert.match(trialSummaryHTML(t8(r), 0), /data-cell="cap" title="[^"]*"><span class="u">cap per leaf: <\/span>–</);
	assert.doesNotMatch(nowBlocksHTML(nowDocs(null, r), r.tasks, { compact: true }), /data-now-cap/);
});

test('a trial with one cap for every leaf: its row, and each leaf’s output tokens against it in “Working on now”', () => {
	const t8leaves = [...new Set(fixture.tasks.tasks.filter((t) => t.labels.trial === 't8' && t.labels.group !== 'calibration').map((t) => t.labels.leaf))];
	assert.ok(t8leaves.length > 1);
	const r = records(EACH_HARD, Object.fromEntries(t8leaves.map((l) => [l, 'hard'])));
	assert.match(trialSummaryHTML(t8(r), 0), /<span class="u">cap per leaf: <\/span>450,000 output tokens</);
	const caps = leafCaps(capOf(EACH_HARD), 't8', r.tasks.tasks);
	assert.deepEqual([...caps.keys()].sort(), [...t8leaves].sort());
	assert.ok([...caps.values()].every((v) => v === 450000));
	const now = nowBlocksHTML(nowDocs(null, r), r.tasks, { compact: true });
	assert.equal((now.match(/data-now-cap="450000"/g) ?? []).length, (now.match(/data-now-cap=/g) ?? []).length);
	assert.ok((now.match(/data-now-cap="450000"/g) ?? []).length > 0);
});

test('the case-cap sentences of a trial posted by itself: one cap for every leaf, or a cap per class; a third class is not read', () => {
	const ONE = 'Trial 70 runs 30 leaves on scaffold v28: 15 new leaves from the theorem catalog and 15 leaves an earlier trial failed. Case cap: all 30 leaves, each with a hard cap of 450,000 completion tokens. A leaf close to a full proof may go on past its cap, to 630,000 in all.';
	const one = capOf(ONE);
	assert.deepEqual(one, { unit: 'tokens', low: { n: 0, cap: 450000 }, high: { n: 0, cap: 450000 }, hard: true, each: true });
	// what a leaf may use past its cap is not a cap: it is shown nowhere
	assert.deepEqual([capText(one), capWords(one)], ['450,000 output tokens', '450,000 output tokens']);
	assert.deepEqual(['moderate', 'moderate-hard', 'hard', undefined].map((k) => leafCap(one, k)), [450000, 450000, 450000, null]);
	const TWO = 'Case caps: 5 easy or moderate with a hard cap of 360,000 completion tokens a leaf and 25 moderate-hard with a hard cap of 450,000.';
	assert.deepEqual(capOf(TWO), { unit: 'tokens', low: { n: 5, cap: 360000 }, high: { n: 25, cap: 450000 }, hard: false });
	assert.equal(capText(capOf(TWO)), '360,000 or 450,000 output tokens');
	const two = capOf(TWO.replace('25 moderate-hard with', '25 moderate-hard or hard with'));
	assert.deepEqual(two, { unit: 'tokens', low: { n: 5, cap: 360000 }, high: { n: 25, cap: 450000 }, hard: true });
	assert.equal(leafCap(two, 'hard'), 450000);
	// a third class with its own cap: the two-class sentence would leave it out, so the trial shows no cap
	for (const three of [
		'Case caps: 5 easy or moderate with a hard cap of 360,000 completion tokens a leaf and 20 moderate-hard with a hard cap of 450,000 and 5 hard with a hard cap of 540,000.',
		'Case caps: 5 easy or moderate with a hard cap of 360,000 completion tokens a leaf and 20 moderate-hard with a hard cap of 450,000, and 5 hard with a hard cap of 540,000.',
	])
		assert.equal(capOf(three), null, three);
});
