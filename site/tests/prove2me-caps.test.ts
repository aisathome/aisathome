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
import { capOf, capText, capWords, leafCap } from '../src/data/prove2me-caps';
import { historyOf, nowDocs, parseCampaigns, parseResults, scienceView, type Records } from '../src/data/prove2me-records';
import { nowBlocksHTML } from '../src/data/prove2me-now';
import { OVER_CAP_NOTE, leafTokensHTML } from '../src/data/prove2me-outlines';
import { trialSummaryHTML, trialsHeadHTML } from '../src/data/prove2me-view';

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
	assert.match(trialsHeadHTML(), /<span class="tr-c">Scaffold<\/span><span class="tr-c tr-cap">Cap per leaf<\/span><span class="tr-c">Leaves<\/span>/);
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

test('no cap per task: a task’s own budget label shows nowhere', () => {
	const r = records(TOKENS, { 'p2m-527634': 'easy' });
	for (const t of r.tasks.tasks) if (t.labels.trial === 't8') t.labels.budget_tokens = '123456';
	const html = nowBlocksHTML(nowDocs(null, r), r.tasks, { full: () => true });
	assert.doesNotMatch(html, /123,456|123456|123k|data-budget/);
});
