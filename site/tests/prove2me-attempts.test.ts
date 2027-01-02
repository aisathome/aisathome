// "Every attempt on this leaf" on a leaf's page, proved or not (prove2me-attempts.ts), on fixed data: the records of
// 2026-11-27 (tests/fixtures) and the build's history, as the build puts them together (prove2me-page.ts computeFrom).
// The expected tasks, times and tokens are read from the raw records here, not from the page's own functions.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import raw from '../src/data/science/prove2me.json';
import nov27 from './fixtures/prove2me-records-2026-11-27.json';
import type { Prove2me } from '../src/data/prove2me';
import { recordsOf, withoutServed } from '../src/data/prove2me-build';
import type { PublicTask } from '../src/data/prove2me-current';
import { computeFrom } from '../src/data/prove2me-page';
import type { Records } from '../src/data/prove2me-records';
import { ctaHTML, theoremsView } from '../src/data/prove2me-theorems';
import { ATTEMPTS_NOTE, attemptsHTML, attemptsOtherRuns, attemptsSummary, attemptsView, leafFactsHTML, leafStatusHTML, noProofText, openCta, ordinal, type AttemptsView } from '../src/data/prove2me-attempts';
import type { LeafRun } from '../src/data/prove2me-leaf';
import { leafDetail, servedCell, servedCellHTML, type TaskRow } from '../src/data/prove2me-live';
import { tokCount } from '../src/data/prove2me-trials';

const p2m = raw as unknown as Prove2me;
const rawTasks = (nov27 as unknown as { tasks: { tasks: PublicTask[] } }).tasks.tasks;

/** The section of `leaf` as the build makes it from `rec` (components/LeafPage.astro). */
function section(leaf: string, rec: Records = recordsOf(nov27)!) {
	const page = computeFrom(withoutServed(rec), 'file');
	const t = theoremsView(page.hist, page.rec).theorems.find((x) => x.leaf === leaf)!;
	assert.ok(t, `${leaf} is an accepted leaf`);
	const finished = new Map<string, string | null>([...page.rec.tasks.tasks.map((x) => [x.id, x.finished_at] as const), ...page.builtRows.map((x) => [x.id, x.finished_at] as const)]);
	const task = page.rec.results.find((r) => r.item === leaf && r.state === 'accepted' && r.labels.kind !== 'reuse')?.task;
	const view = attemptsView(page.leaves.get(leaf)?.runs ?? [], { kind: t.kind, trial: t.trial, task });
	return { t, view, html: attemptsHTML(view, (id) => finished.get(id)) };
}
const groupsOf = (html: string) => [...html.matchAll(/<section class="at-run" ([^>]*)>(.*?)<\/section>/gs)].map((m) => ({ attrs: m[1], body: m[2], tasks: [...m[2].matchAll(/<tr data-task="([^"]+)"/g)].map((x) => x[1]) }));
/** The records with tasks added, each a copy of `like` with its own id, labels and times. */
function withTasks(extra: (Partial<PublicTask> & { id: string })[], like: PublicTask): Records {
	const rec = recordsOf(nov27)!;
	return { ...rec, tasks: { ...rec.tasks, tasks: [...rec.tasks.tasks, ...extra.map((x) => ({ ...like, parent: null, needs: [], retry_of: null, replaces: null, ...x }))] } };
}

test('a leaf proved on its first attempt: one attempt, its tasks in the order they finished, tokens as the page’s facts', () => {
	const LEAF = 'p2m-057d7f'; // accepted from trial 15
	const mine = rawTasks.filter((x) => x.labels.trial === 't15' && x.labels.leaf === LEAF);
	const { t, view, html } = section(LEAF);
	assert.deepEqual([view.attempts, view.proved?.n, view.comparisons, view.benches, view.later], [1, 1, 0, 0, { trials: [], benches: 0 }]);
	assert.equal(view.output, t.output);
	assert.deepEqual(attemptsSummary(view), { lead: 'Proved on the 1st attempt.', rest: `There were no earlier attempts. ${tokCount(t.output!)} output tokens in all.` });
	assert.match(html, /<p class="at-sum" data-at-sum data-at-state="accepted" data-at-attempts="1" data-at-proved-on="1"><strong>Proved on the 1st attempt\.<\/strong> There were no earlier attempts\./);
	const gs = groupsOf(html);
	assert.equal(gs.length, 1);
	assert.match(gs[0].attrs, /data-at-run="t15" data-at-kind="attempt" data-at-n="1" data-state="proved" data-at-proving/);
	// the head: the trial linked to its row on the prove2me page, the scaffold, how it ended, the attempt's tokens
	assert.match(gs[0].body, /<span class="at-name">Attempt 1<\/span> <span class="at-where"><a href="\/science\/prove2me\/#trial-15">Trial 15<\/a>, scaffold v15, \d+ November 2026<\/span>/);
	assert.match(gs[0].body, /<span class="at-end lf-state lf-proved">Proved[^<]*; accepted by prove2me<\/span>/);
	assert.ok(gs[0].body.includes(`data-output="${t.output}"`));
	// every task of the leaf in that trial, by the time it finished (from the raw records)
	const byTime = [...mine].sort((a, b) => (a.finished_at ?? '~').localeCompare(b.finished_at ?? '~')).map((x) => x.id);
	assert.equal(mine.length, 7);
	assert.deepEqual(gs[0].tasks, byTime);
	for (const x of mine) {
		const row = new RegExp(`<tr data-task="${x.id}"[^>]*>(.*?)</tr>`, 's').exec(html)![1];
		assert.ok(row.includes(`<time datetime="${x.finished_at}">`), x.id);
		assert.ok(row.includes(`data-output="${x.completion_tokens}"`), `${x.id}: what it wrote`);
		assert.ok(row.includes(`data-prompt="${x.uncached_prompt_tokens}"`), `${x.id}: what it read without the cache`);
	}
	// the names the table of every task uses, the per-leaf table's results
	assert.match(html, /<th scope="row">Outline 1<\/th><td data-label="How it ended" class="result ">Outline written<\/td>/);
	assert.match(html, /<th scope="row">Hole \d+ \(outline 1\)<\/th><td data-label="How it ended" class="result proved">Proved<\/td>/);
	assert.match(html, /<th scope="row">Assembly \(outline 1\)<\/th>/);
	// the build names nobody: each task's cell waits for the browser
	assert.equal((html.match(/class="served none" data-served=""/g) ?? []).length, mine.length);
	assert.equal((html.match(/data-label="Served by"/g) ?? []).length, mine.length);
	assert.ok(html.endsWith(`<p class="th-note" data-at-note>${ATTEMPTS_NOTE}</p>`));
	assert.match(ATTEMPTS_NOTE, /^An attempt is all the work on a leaf in one trial\..*called holes.*Output tokens are what the model wrote\. Prompt tokens are what it read, without the text the cache served again\.$/);
	assert.doesNotMatch(html, /undefined|null|NaN|GPU-h|cap/);
});

test('a leaf with failed attempts before: each trial its own attempt, oldest first, the failed ones counted', () => {
	const LEAF = 'p2m-54dcaf'; // accepted from trial 11; trial 10 lists it too, and the fixed records hold no task of that run
	const like = rawTasks.find((x) => x.labels.trial === 't11' && x.labels.leaf === LEAF && x.role === 'outline')!;
	const labels = { ...like.labels, trial: 't10', scaffold: 'v12', outline: '1' };
	const rec = withTasks(
		[
			{ id: `t10-${LEAF}-s1`, role: 'outline', state: 'done', outcome: 'outline', labels, started_at: '2026-11-20T10:00:00Z', finished_at: '2026-11-20T10:30:00Z', completion_tokens: 1000, uncached_prompt_tokens: 3000, prompt_tokens: 3000, cached_tokens: 9, tokens_computed: 4000 },
			// the second try finished before the first hole's task did
			{ id: `t10-${LEAF}-s1-h1`, role: 'hole', state: 'done', outcome: 'proved', try: 1, labels: { ...labels, hole: '1' }, started_at: '2026-11-20T10:31:00Z', finished_at: '2026-11-20T13:00:00Z', completion_tokens: 500, uncached_prompt_tokens: 700, prompt_tokens: 700, cached_tokens: 9, tokens_computed: 1200 },
			{ id: `t10-${LEAF}-s1-h2`, role: 'hole', state: 'done', outcome: 'refused', try: 1, labels: { ...labels, hole: '2' }, started_at: '2026-11-20T10:31:00Z', finished_at: '2026-11-20T11:00:00Z', completion_tokens: 2000, uncached_prompt_tokens: 100, prompt_tokens: 100, cached_tokens: 9, tokens_computed: 2100 },
			{ id: `t10-${LEAF}-s1-h2-a2`, role: 'hole', state: 'done', outcome: 'compile_error', try: 2, labels: { ...labels, hole: '2' }, started_at: '2026-11-20T11:01:00Z', finished_at: '2026-11-20T12:00:00Z', completion_tokens: 4000, uncached_prompt_tokens: 200, prompt_tokens: 200, cached_tokens: 9, tokens_computed: 4200 },
		],
		like,
	);
	const { t, view, html } = section(LEAF, rec);
	assert.deepEqual([view.attempts, view.proved?.n ?? null], [2, 2]);
	assert.equal(view.output, 7500 + t.output!);
	assert.deepEqual(attemptsSummary(view), { lead: 'Proved on the 2nd attempt.', rest: `1 earlier attempt ended without a proof. ${tokCount(7500 + t.output!)} output tokens in all.` });
	const gs = groupsOf(html);
	assert.deepEqual(gs.map((g) => /data-at-run="([^"]+)"/.exec(g.attrs)![1]), ['t10', 't11']);
	assert.match(gs[0].attrs, /data-at-kind="attempt" data-at-n="1" data-state="not_proved"$/);
	assert.match(gs[1].attrs, /data-at-n="2" data-state="proved" data-at-proving$/);
	assert.match(gs[0].body, /<span class="at-name">Attempt 1<\/span> <span class="at-where"><a href="\/science\/prove2me\/#trial-10">Trial 10<\/a>, scaffold v\d+/);
	assert.match(gs[0].body, /<span class="at-end lf-state lf-not_proved">Not proved[^<]*<\/span>/);
	assert.doesNotMatch(gs[0].body, /accepted by prove2me/);
	assert.ok(gs[0].body.includes('data-output="7500"') && gs[0].body.includes('data-prompt="4000"'), 'the attempt’s own totals');
	assert.deepEqual(gs[0].tasks, [`t10-${LEAF}-s1`, `t10-${LEAF}-s1-h2`, `t10-${LEAF}-s1-h2-a2`, `t10-${LEAF}-s1-h1`]);
	assert.match(gs[0].body, /<th scope="row">Hole 2 \(outline 1\) · try 2<\/th><td data-label="How it ended" class="result ">Not proved: did not compile<\/td>/);
	assert.match(gs[0].body, /<th scope="row">Hole 2 \(outline 1\)<\/th><td data-label="How it ended" class="result ">Not proved: a sorry left<\/td>/);
	assert.equal(attemptsOtherRuns(view), '');
	assert.doesNotMatch(html, /data-at-other/);
});

test('a comparison run, a bench run and runs after the proof are named as what they are and not counted', () => {
	// in the build's history: tried in trial 3, run again as a comparison leaf in trial 4, proved as one in trial 5
	const f01 = section('p2m-a146ce');
	assert.deepEqual([f01.view.attempts, f01.view.proved?.n ?? null, f01.view.comparisons], [2, 2, 1]);
	const gs = groupsOf(f01.html);
	assert.deepEqual(gs.map((g) => [/data-at-run="([^"]+)"/.exec(g.attrs)![1], /data-at-kind="([^"]+)"/.exec(g.attrs)![1], /data-at-n="(\d+)"/.exec(g.attrs)?.[1] ?? null]), [['t3', 'attempt', '1'], ['t4', 'comparison', null], ['t5', 'attempt', '2']]);
	assert.match(gs[1].body, /<span class="at-name">Comparison run<\/span>/);
	const runs = p2m.trials.flatMap((tr) => tr.leaves.filter((l) => l.leaf === 'F01').map((l) => ({ trial: tr.trial, out: l.output_tokens })));
	assert.equal(f01.view.output, runs.filter((r) => r.trial !== 4).reduce((a, r) => a + r.out, 0), 'the comparison run’s tokens are not in the attempts’');
	assert.match(f01.html, /<p class="th-note" data-at-other>Also shown, without a number: 1 comparison run \(the leaf run again to compare scaffolds\)\. It is not counted as an attempt, nor in the tokens above\.<\/p>/);

	// a bench on the leaf before its proof and one after, and trials that ran it again afterwards
	const LEAF = 'p2m-54dcaf';
	const { t } = section(LEAF);
	const like = rawTasks.find((x) => x.labels.trial === 't11' && x.labels.leaf === LEAF && x.role === 'outline')!;
	const one = (id: string, trial: string, at: string): Partial<PublicTask> & { id: string } => ({
		id, role: 'outline', state: 'done', outcome: 'refused', labels: { ...like.labels, trial, scaffold: 'v20' }, started_at: `${at}T01:00:00Z`, finished_at: `${at}T02:00:00Z`, completion_tokens: 111, uncached_prompt_tokens: 222, prompt_tokens: 222, cached_tokens: 9, tokens_computed: 333,
	});
	const rec = withTasks([one(`bench-a-${LEAF}-s1`, 'bench-a', '2026-11-01'), one(`bench-z-${LEAF}-s1`, 'bench-z', '2026-12-30'), one(`t12-${LEAF}-s1`, 't12', '2026-12-30'), one(`t14-${LEAF}-s1`, 't14', '2026-12-30')], like);
	// trials 12 and 14 list the leaf in this copy of the records (a calibration leaf is listed by every trial)
	for (const c of rec.campaigns) if (c.id === 't12' || c.id === 't14') c.items.push({ ...rec.campaigns.find((x) => x.id === 't11')!.items.find((i) => i.id === LEAF)!, role: 'calibration' });
	const s = section(LEAF, rec);
	assert.deepEqual([s.view.attempts, s.view.proved?.n ?? null, s.view.benches, s.view.later], [1, 1, 1, { trials: [12, 14], benches: 1 }]);
	assert.equal(s.view.output, t.output, 'neither the bench’s nor the later runs’ tokens are the attempts’');
	const bs = groupsOf(s.html);
	assert.deepEqual(bs.map((g) => /data-at-kind="([^"]+)"/.exec(g.attrs)![1]), ['bench', 'attempt']);
	assert.match(bs[0].body, /<span class="at-name">Bench run<\/span> <span class="at-where"><a href="[^"]+">Bench a<\/a>, scaffold v20, 1 November 2026<\/span>/);
	assert.doesNotMatch(s.html, /bench-z|t12-|t14-/);
	assert.equal(
		attemptsOtherRuns(s.view),
		'Also shown, without a number: 1 bench run (leaves of earlier trials run again on a newer scaffold). It is not counted as an attempt, nor in the tokens above. ' +
			'After the proof the leaf was run again in trials 12 and 14, as a calibration or comparison leaf and in 1 bench. Those runs are not attempts and are not listed here; the trials’ lists on the prove2me page have them.',
	);
	assert.deepEqual(attemptsSummary(s.view), { lead: 'Proved on the 1st attempt.', rest: `There were no earlier attempts. ${tokCount(t.output!)} output tokens in all.` });
});

test('a proof that came from a bench run is said to: the trial’s own run is a failed attempt, the bench run the proof', () => {
	// trial 11's leaf run again by a bench the day the trial started; the accepted result names the bench's assembly
	const LEAF = 'p2m-54dcaf';
	const like = rawTasks.find((x) => x.labels.trial === 't11' && x.labels.leaf === LEAF && x.role === 'outline')!;
	const labels = { ...like.labels, trial: 'bench-t11-v14', scaffold: 'v14', outline: '1' };
	const day = like.started_at!.slice(0, 10);
	const bench = (id: string, role: string, outcome: string, hhmm: string, out: number): Partial<PublicTask> & { id: string } => ({
		id, role, state: 'done', outcome, labels, started_at: `${day}T${hhmm}:00Z`, finished_at: `${day}T${hhmm}:30Z`, completion_tokens: out, uncached_prompt_tokens: 5, prompt_tokens: 5, cached_tokens: 0, tokens_computed: out + 5,
	});
	const rec = withTasks([bench(`bench-t11-v14-${LEAF}-s1`, 'outline', 'outline', '23:00', 700), bench(`bench-t11-v14-${LEAF}-s1-asm`, 'assembly', 'proved', '23:30', 0), bench(`bench-zz-${LEAF}-s1`, 'outline', 'refused', '23:40', 9)], like);
	rec.tasks.tasks.find((x) => x.id === `bench-zz-${LEAF}-s1`)!.labels = { ...labels, trial: 'bench-zz' };
	// trial 11's own run did not prove it in this copy
	for (const x of rec.tasks.tasks) if (x.labels.trial === 't11' && x.labels.leaf === LEAF && x.outcome === 'proved' && x.role !== 'hole') x.outcome = 'assembly_failed';
	rec.results.find((r) => r.item === LEAF && r.state === 'accepted')!.task = `bench-t11-v14-${LEAF}-s1-asm`;
	const { view, html } = section(LEAF, rec);
	assert.deepEqual([view.attempts, view.proved?.n, view.proved?.run.campaign, view.benches, view.later.benches], [1, null, 'bench-t11-v14', 0, 1]);
	const t11 = view.groups[0].run;
	assert.deepEqual([t11.campaign, t11.state], ['t11', 'not_proved']);
	assert.equal(view.output, t11.output + 700);
	assert.deepEqual(attemptsSummary(view), {
		lead: 'Proved in a bench run.',
		rest: `A bench runs leaves of earlier trials again on another scaffold; this one’s proof is the one prove2me accepted. 1 attempt in the trials ended without a proof. ${tokCount(t11.output + 700)} output tokens in all.`,
	});
	const gs = groupsOf(html);
	assert.deepEqual(gs.map((g) => /data-at-run="([^"]+)" data-at-kind="([^"]+)"/.exec(g.attrs)!.slice(1)), [['t11', 'attempt'], ['bench-t11-v14', 'bench']]);
	assert.doesNotMatch(gs[0].attrs + gs[0].body, /data-at-proving|accepted by prove2me/);
	assert.match(gs[1].attrs, /data-state="proved" data-at-proving$/);
	assert.match(gs[1].body, /<span class="at-name">Bench run<\/span>.*<span class="at-end lf-state lf-proved">Proved[^<]*; accepted by prove2me<\/span>/);
	assert.doesNotMatch(html, /data-at-proved-on|bench-zz/);
	assert.equal(attemptsOtherRuns(view), 'After the proof the leaf was run again in 1 bench. Those runs are not attempts and are not listed here.');
});

test('a leaf closed by reuse: a sentence and no empty list; a run a trial made of it is listed, never as a proof', () => {
	const none = section('p2m-b1d59e'); // closed while its trial was prepared: no run
	assert.equal(none.t.kind, 'reuse');
	assert.equal(none.view.groups.length, 0);
	assert.equal(none.html, '<p class="at-sum" data-at-sum data-at-state="reused" data-at-attempts="0"><strong>Closed by reuse, without a run.</strong> A theorem already proved on prove2me closes this leaf, so there is no attempt to list.</p>');
	const ran = section('p2m-faf1e3'); // trial 9 ran its outline before the reuse closed it
	assert.deepEqual([ran.t.kind, ran.view.attempts, ran.view.proved?.n ?? null], ['reuse', 1, null]);
	assert.match(ran.html, /<strong>Closed by reuse\.<\/strong> A theorem already proved on prove2me closes this leaf; no run wrote a proof of its own for it\. The leaf’s run in the trials is listed here\. [\d,]+ output tokens in all\./);
	const [g] = groupsOf(ran.html);
	assert.match(g.attrs, /data-at-run="t9" data-at-kind="attempt" data-at-n="1" data-state="reused"$/);
	assert.doesNotMatch(ran.html, /data-at-proving|accepted by prove2me|Proved on the/);
});

test('a run of trials 1 to 3 is recorded as a whole: its totals, and the split per task said to be missing', () => {
	const LEAF = 'p2m-7f145a'; // O04, proved in trial 3
	const run = p2m.trials.find((tr) => tr.trial === 3)!.leaves.find((l) => l.leaf === 'O04')!;
	assert.equal(run.tasks, undefined);
	const { view, html } = section(LEAF);
	assert.deepEqual([view.attempts, view.proved?.n ?? null], [1, 1]);
	const [g] = groupsOf(html);
	assert.match(g.attrs, /data-at-run="t3".* data-at-proving$/);
	assert.ok(g.body.includes(`data-output="${run.output_tokens}">${tokCount(run.output_tokens)} output tokens<`));
	assert.ok(g.body.includes(`data-prompt="${run.prompt_tokens - run.cached_tokens}"`));
	assert.deepEqual(g.tasks, []);
	assert.match(g.body, /<p class="at-none" data-at-whole>The records keep this run as a whole: its totals, with no split per task\.<\/p>$/);
	// no task row, so no number and no node is made up
	assert.doesNotMatch(html, /data-task=|data-label="Served by"/);
	// the earlier attempts of trials 1 to 3 on another leaf: counted, each as a whole
	const f01 = groupsOf(section('p2m-a146ce').html);
	assert.match(f01[0].body, /data-at-whole/);
	assert.ok(f01[2].tasks.length > 0, 'trial 5 kept its tasks');
});

test('the proof’s trial without a run in the records is said so; the attempt of a later trial is not the proof', () => {
	const run = (trial: number, state: LeafRun['state']): LeafRun => ({ kind: 'trial', label: `Trial ${trial}`, trial, campaign: `t${trial}`, start: null, state, summary: '', hours: 1, output: 10, prompt: 20, href: `/science/prove2me/#trial-${trial}`, role: 'open' });
	const v = attemptsView([run(7, 'not_proved'), run(9, 'queued'), run(12, 'not_proved')], { kind: 'proof', trial: 8 });
	assert.deepEqual([v.attempts, v.proved, v.later.trials], [1, null, [12]]);
	assert.deepEqual(attemptsSummary(v), { lead: 'Proved in trial 8.', rest: 'The records have no run of this leaf that ended proved. 1 attempt ended without a proof. 10 output tokens in all.' });
	// the proof's trial ran the leaf without proving it: its run is an attempt that failed, not the proof
	const w = attemptsView([run(8, 'not_proved')], { kind: 'proof', trial: 8 });
	assert.deepEqual([w.attempts, w.proved], [1, null]);
	assert.doesNotMatch(attemptsHTML(w, () => null), /data-at-proving|accepted by prove2me/);
	// a run without the leaf's line says its state
	assert.match(attemptsHTML(v, () => null), /<span class="at-end lf-state lf-not_proved">Not proved within budget<\/span>/);
});

test('every value is escaped; a task without a time comes last with a dash', () => {
	const row = (id: string, o: Partial<TaskRow>): TaskRow => ({ id, leaf: 'X', role: 'hole', gen: 1, hole: 1, attempt: 1, state: 'finished', outcome: 'proved', steps: 3, minutes: 1, total: 30, computed: 30, cached: 0, output: 10, ...o });
	const detail = leafDetail([row('a<b>"1', { outcome: '<i>odd</i>' }), row('never', { hole: 2, state: 'cancelled', outcome: null }), row('first', { hole: 3 })]);
	const bad: LeafRun = { kind: 'trial', label: 'Trial <9>', trial: 9, campaign: 't9"x', start: '2026-11-20', state: 'proved', summary: 'Proved: <script>alert(1)</script> & more', hours: 1, output: 30, prompt: 60, href: '/science/prove2me/#trial-9"><b>', scaffold: 'v<9>', role: 'open', detail };
	const v: AttemptsView = attemptsView([bad], { kind: 'proof', trial: 9 });
	const html = attemptsHTML(v, (id) => ({ 'a<b>"1': '2026-11-20T10:00:00Z', first: '2026-11-20T09:00:00Z' })[id]);
	assert.doesNotMatch(html, /<script|<b>|<i>|<9>|"x"|t9"x/);
	assert.ok(html.includes('Proved: &lt;script&gt;alert(1)&lt;/script&gt; &amp; more; accepted by prove2me'));
	assert.ok(html.includes('data-task="a&lt;b&gt;&quot;1"') && html.includes('scaffold v&lt;9&gt;') && html.includes('Ended: &lt;i&gt;odd&lt;/i&gt;'));
	assert.deepEqual(groupsOf(html)[0].tasks, ['first', 'a&lt;b&gt;&quot;1', 'never']);
	assert.match(html, /<tr data-task="never"[^>]*><td data-label="Finished" class="when">–<\/td><th scope="row">Hole 2 \(outline 1\)<\/th><td data-label="How it ended" class="result cancelled">Cancelled<\/td>/);
});

test('the attempt’s number in words, and the cell the browser fills in is the task table’s', () => {
	assert.deepEqual([1, 2, 3, 4, 11, 12, 13, 21, 22, 23, 101, 111].map(ordinal), ['1st', '2nd', '3rd', '4th', '11th', '12th', '13th', '21st', '22nd', '23rd', '101st', '111th']);
	const served = [{ name: 'a<b>', class: 'volunteer' as const, nodes: 1, requests: 4 }, { name: null, class: 'pilot' as const, nodes: 2, requests: 1 }];
	for (const r of [{ served, role: 'hole', steps: 5 }, { role: 'asm', steps: null }, { role: 'hole', steps: 5 }, { role: 'hole', steps: null }])
		for (const later of [false, true]) assert.equal(servedCell(r, later).toString(), servedCellHTML(r, later));
	assert.equal(
		servedCellHTML({ served, role: 'hole', steps: 5 }),
		'<td data-label="Served by" class="served" data-served="5" title="a&lt;b&gt;: 4 model calls; 2 volunteers’ GPUs through BOINC: 1 model call"><span class="srv" data-named>a&lt;b&gt; <span class="calls">(4)</span></span><span class="srv">2 volunteers’ GPUs through BOINC <span class="calls">(1)</span></span></td>',
	);
	assert.equal(servedCellHTML({ role: 'hole', steps: 5 }), '<td data-label="Served by" class="served none" data-served="" title="Not recorded for this task">–</td>');
});

// ---- a leaf without an accepted proof: the same section, and the page's status line and facts

/** The page's parts for `leaf`, not accepted in `rec`, as the build makes them. */
function open(leaf: string, rec: Records = recordsOf(nov27)!) {
	const page = computeFrom(withoutServed(rec), 'file');
	assert.ok(!theoremsView(page.hist, page.rec).theorems.some((x) => x.leaf === leaf), `${leaf} has no accepted proof`);
	const finished = new Map<string, string | null>(page.rec.tasks.tasks.map((x) => [x.id, x.finished_at] as const));
	const runs = page.leaves.get(leaf)?.runs ?? [];
	const view = attemptsView(runs, null);
	return { page, runs, view, html: attemptsHTML(view, (id) => finished.get(id)), status: leafStatusHTML(view), facts: leafFactsHTML(view, { id: leaf, alias: page.leaves.get(leaf)?.facts.alias }) };
}
const text = (html: string) => html.replace(/<[^>]+>/g, '');

test('a leaf with one failed attempt: "Not proved yet", the attempt with its outlines, every hole, and its tasks once', () => {
	const LEAF = 'p2m-a81d48'; // tried in trial 9, stopped there
	const mine = rawTasks.filter((x) => x.labels.trial === 't9' && x.labels.leaf === LEAF);
	const out = mine.reduce((a, x) => a + (x.completion_tokens ?? 0), 0);
	const { view, html, status, facts } = open(LEAF);
	assert.deepEqual([view.kind, view.state, view.attempts, view.proved, view.now.length, view.output], ['open', 'stopped', 1, null, 0, out]);
	assert.deepEqual(attemptsSummary(view), { lead: 'Not proved yet.', rest: `1 attempt, ${tokCount(out)} output tokens in all.` });
	assert.match(html, /^<p class="at-sum" data-at-sum data-at-state="stopped" data-at-attempts="1"><strong>Not proved yet\.<\/strong> 1 attempt, /);
	const gs = groupsOf(html);
	assert.equal(gs.length, 1);
	assert.match(gs[0].attrs, /^data-at-run="t9" data-at-kind="attempt" data-at-n="1" data-state="stopped"$/);
	assert.match(gs[0].body, /^<h3 class="at-head"><span class="at-name">Attempt 1<\/span> <span class="at-where"><a href="\/science\/prove2me\/#trial-9">Trial 9<\/a>, scaffold v10, 18 November 2026<\/span><\/h3>/);
	assert.match(gs[0].body, /<span class="at-end lf-state lf-stopped">Stopped: [^<]+<\/span> <span class="at-tok"><span data-output="\d+">[\d,.]+( M)? output tokens<\/span> <span class="at-prompt" data-prompt="\d+">\([\d,.]+( M)? prompt tokens\)<\/span>/);
	// the outlines with what became of every hole, as the prove2me page draws them, newest first
	const outlines = [...gs[0].body.matchAll(/<div class="p2m-outline" data-outline="(\d+)"/g)].map((m) => Number(m[1]));
	assert.deepEqual(outlines, [...new Set(mine.map((x) => Number(x.labels.outline ?? 1)))].sort((a, b) => b - a));
	assert.ok((gs[0].body.match(/<li data-hole="/g) ?? []).length > 0);
	// every task of the run once, in the order they finished; the table closed (the attempt is over and proved nothing)
	assert.deepEqual([...gs[0].tasks].sort(), mine.map((x) => x.id).sort());
	assert.equal((html.match(/<tr data-task="/g) ?? []).length, mine.length, 'no task is listed twice');
	const times = gs[0].tasks.map((id) => mine.find((x) => x.id === id)!.finished_at ?? '~');
	assert.deepEqual(times, [...times].sort());
	assert.match(gs[0].body, new RegExp(`<details class="p2m-tasks" data-leaf-tasks="[^"]+"><summary>Tasks \\(${mine.length}\\), in the order they finished</summary>`));
	assert.doesNotMatch(html, /data-at-proving|accepted by prove2me|<tfoot|Every task|data-label="(Steps|Try|Result)"/);
	// the status line and the facts, in the same words
	assert.equal(text(status), `Not proved yet · 1 attempt · ${tokCount(out)} output tokens`);
	assert.match(status, new RegExp(`^<span class="lf-state lf-stopped" data-lf-state="stopped">Not proved yet</span> · 1 attempt · <span data-lf-output="${out}">`));
	assert.deepEqual([...facts.matchAll(/<div data-fact="(\w+)"><dt>([^<]+)<\/dt><dd>(.*?)<\/dd><\/div>/g)].map((m) => [m[1], m[2], text(m[3])]), [
		['output', 'Output tokens', tokCount(out)],
		['prompt', 'Prompt tokens', tokCount(view.prompt)],
		['state', 'State', 'Not proved yet'],
		['attempts', 'Attempts', '1'],
		['trial', 'Tried in', 'Trial 9'],
		['leaf', 'Leaf', `${LEAF} (${open(LEAF).page.leaves.get(LEAF)!.facts.alias} in the trials)`],
	]);
	assert.match(ctaHTML(undefined, openCta(view)), new RegExp(`^<p class="th-cta-head">Your GPU could help prove this one\\.</p><p class="th-cta-hours" data-th-cta-cost>Its attempts so far took ${tokCount(out)} output tokens\\.</p>`));
	assert.equal(noProofText(), 'There is no accepted proof of this leaf yet. When prove2me accepts one from us, this page becomes the leaf’s proof page, at the same address.');
});

test('a leaf being worked on: said so with its trial, the attempt shown as running with what has finished so far', () => {
	const LEAF = 'p2m-77fca9'; // running in trial 16 in these records
	const mine = rawTasks.filter((x) => x.labels.trial === 't16' && x.labels.leaf === LEAF);
	const going = mine.filter((x) => !x.finished_at);
	assert.ok(going.length > 0 && going.length < mine.length, 'some of its tasks have finished, some have not');
	const { view, html, status, facts } = open(LEAF);
	assert.deepEqual([view.state, view.attempts, view.now.map((g) => [g.run.campaign, g.n])], ['running', 1, [['t16', 1]]]);
	assert.deepEqual(attemptsSummary(view), { lead: 'Being worked on now in trial 16.', rest: `This is the first attempt. ${tokCount(view.output)} output tokens so far.` });
	const [g] = groupsOf(html);
	assert.match(g.attrs, /^data-at-run="t16" data-at-kind="attempt" data-at-n="1" data-state="running"$/);
	assert.match(g.body, /<span class="at-end lf-state lf-running">Running: [^<]+<\/span> <span class="at-tok"><span data-output="\d+">[\d,.]+( M)? output tokens so far<\/span>/);
	// its task table is open; the finished tasks first by their time, then those still going on, with a dash
	assert.match(g.body, /<details class="p2m-tasks" data-leaf-tasks="[^"]+" open>/);
	assert.deepEqual(g.tasks.slice(0, mine.length - going.length), mine.filter((x) => x.finished_at).sort((a, b) => a.finished_at!.localeCompare(b.finished_at!)).map((x) => x.id));
	assert.deepEqual([...g.tasks.slice(mine.length - going.length)].sort(), going.map((x) => x.id).sort());
	for (const x of going) assert.match(html, new RegExp(`<tr data-task="${x.id}"[^>]*><td data-label="Finished" class="when">–</td>`));
	assert.match(g.body, /<div class="p2m-plan" data-leaf-plan="[^"]+"><div class="p2m-outline" data-outline="\d+" data-outline-state="in_progress">/);
	assert.equal(text(status), `Being worked on now in trial 16 · 1st attempt · ${tokCount(view.output)} output tokens so far`);
	assert.match(status, /^<span class="lf-state lf-running" data-lf-state="running">Being worked on now<\/span> in <a href="\/science\/prove2me\/#trial-16">trial 16<\/a> · /);
	assert.match(facts, /<div data-fact="state"><dt>State<\/dt><dd>Being worked on now in trial 16<\/dd><\/div><div data-fact="attempts"><dt>Attempts<\/dt><dd>1<\/dd><\/div>/);
	assert.match(facts, /<div data-fact="output"><dt>Output tokens<\/dt><dd>[\d,.]+( M)? so far<\/dd><\/div>/);

	// a second attempt going on after a failed one: both listed, oldest first, the earlier one counted
	const like = mine.find((x) => x.role === 'outline')!;
	const rec = withTasks([{ id: `t14-${LEAF}-s1`, role: 'outline', state: 'done', outcome: 'refused', labels: { ...like.labels, trial: 't14', scaffold: 'v14' }, started_at: '2026-11-25T01:00:00Z', finished_at: '2026-11-25T02:00:00Z', completion_tokens: 1000, uncached_prompt_tokens: 2000, prompt_tokens: 2000, cached_tokens: 0, tokens_computed: 3000 }], like);
	rec.campaigns.find((c) => c.id === 't14')!.items.push({ ...rec.campaigns.find((c) => c.id === 't16')!.items.find((i) => i.id === LEAF)! });
	const two = open(LEAF, rec);
	assert.deepEqual(two.view.groups.map((x) => [x.run.campaign, x.n, x.run.state]), [['t14', 1, 'not_proved'], ['t16', 2, 'running']]);
	assert.deepEqual(attemptsSummary(two.view), { lead: 'Being worked on now in trial 16.', rest: `This is the 2nd attempt; 1 earlier attempt ended without an accepted proof. ${tokCount(view.output + 1000)} output tokens so far.` });
	assert.equal(text(two.status), `Being worked on now in trial 16 · 2nd attempt · ${tokCount(view.output + 1000)} output tokens so far`);
	assert.deepEqual(groupsOf(two.html).map((x) => /<details [^>]*?( open)?>/.exec(x.body)![1] ?? ''), ['', ' open'], 'the attempt going on is open, the finished one closed');
});

test('a leaf never started: queued in its trial, no attempt counted, nothing made up', () => {
	const rec = recordsOf(nov27)!;
	const t16 = rec.campaigns.find((c) => c.id === 't16')!;
	const LEAF = 'p2m-0a1b2c';
	t16.items.push({ ...t16.items[0], id: LEAF, title: 'A leaf <not> started', url: 'https://prove2.me/theorems/0a1b2c00-0000-4000-8000-000000000000', labels: { ...t16.items[0].labels, alias: 'N99', theorem: 'Some.theorem_not_started' } });
	const { view, html, status, facts, runs } = open(LEAF, rec);
	assert.deepEqual(runs.map((r) => [r.campaign, r.state]), [['t16', 'queued']]);
	assert.deepEqual([view.state, view.attempts, view.output, view.groups.map((g) => g.n), view.now.length], ['queued', 0, 0, [null], 1]);
	assert.deepEqual(attemptsSummary(view), { lead: 'Queued in trial 16.', rest: 'No task has started yet, so there is no attempt to list.' });
	const [g] = groupsOf(html);
	assert.match(g.attrs, /^data-at-run="t16" data-at-kind="queued" data-state="queued"$/);
	assert.match(g.body, /^<h3 class="at-head"><span class="at-name">Queued<\/span> <span class="at-where"><a href="\/science\/prove2me\/#trial-16">Trial 16<\/a>, scaffold v15, [^<]+<\/span><\/h3><p class="at-line"><span class="at-end lf-state lf-queued">Not started yet<\/span><\/p><p class="at-none" data-at-queued>No task of this trial has started on the leaf yet\.<\/p>$/);
	// no task, no table, no tokens, no line about who served
	assert.doesNotMatch(html, /<table|data-task=|data-th-served|output tokens<|data-leaf-plan/);
	assert.equal(text(status), 'Queued in trial 16 · no attempt yet');
	assert.deepEqual([...facts.matchAll(/<div data-fact="(\w+)"><dt>([^<]+)<\/dt><dd>(.*?)<\/dd><\/div>/g)].map((m) => [m[1], m[2], text(m[3])]), [
		['output', 'Output tokens', '–'], ['state', 'State', 'Queued in trial 16'], ['attempts', 'Attempts', 'None yet'], ['trial', 'Listed in', 'Trial 16'], ['leaf', 'Leaf', `${LEAF} (N99 in the trials)`],
	]);
	assert.equal(ctaHTML(undefined, openCta(view)).includes('data-th-cta-cost'), false, 'no cost before any attempt');
	// queued again after a failed attempt: the earlier one is counted, the queued one is not
	const again = attemptsView([{ ...runs[0], trial: 12, campaign: 't12', label: 'Trial 12', state: 'not_proved', summary: 'Not proved: outline 1 was refuted', output: 5000, prompt: 9000 }, runs[0]], null);
	assert.deepEqual(attemptsSummary(again), { lead: 'Queued in trial 16.', rest: 'No task of this attempt has started yet. 1 earlier attempt ended without an accepted proof. 5,000 output tokens in all.' });
	assert.equal(text(leafStatusHTML(again)), 'Queued in trial 16 · 1 earlier attempt · 5,000 output tokens');
});

test('a bench or comparison run on a leaf without a proof is shown unnumbered and not counted; a calibration leaf is said to be one', () => {
	const LEAF = 'p2m-a81d48';
	const like = rawTasks.find((x) => x.labels.trial === 't9' && x.labels.leaf === LEAF && x.role === 'outline')!;
	const rec = withTasks([{ id: `bench-b-${LEAF}-s1`, role: 'outline', state: 'done', outcome: 'refused', labels: { ...like.labels, trial: 'bench-b', scaffold: 'v20' }, started_at: '2026-11-26T01:00:00Z', finished_at: '2026-11-26T02:00:00Z', completion_tokens: 111, uncached_prompt_tokens: 222, prompt_tokens: 222, cached_tokens: 0, tokens_computed: 333 }], like);
	const base = open(LEAF);
	const { view, html } = open(LEAF, rec);
	assert.deepEqual([view.attempts, view.benches, view.comparisons, view.output], [1, 1, 0, base.view.output]);
	assert.deepEqual(groupsOf(html).map((g) => /data-at-kind="([^"]+)"/.exec(g.attrs)![1]), ['attempt', 'bench']);
	assert.match(html, /<span class="at-name">Bench run<\/span> <span class="at-where"><a href="[^"]+">Bench b<\/a>, scaffold v20, 26 November 2026<\/span>/);
	assert.equal(attemptsOtherRuns(view), 'Also shown, without a number: 1 bench run (leaves of earlier trials run again on a newer scaffold). It is not counted as an attempt, nor in the tokens above.');
	assert.deepEqual(attemptsSummary(view), attemptsSummary(base.view));
	// the calibration leaf: proved by our check in every run, and never submitted
	const cal = open('p2m-3ad60f');
	assert.ok(cal.view.calibration && cal.view.state === 'proved' && cal.view.attempts >= 2);
	assert.match(attemptsSummary(cal.view).rest, /^This is a calibration leaf: someone else had already proved it on prove2me when we chose it\. It tells us whether the setup works, and we never submit a proof of it\. \d+ attempts, [\d,.]+( M)? output tokens in all\.$/);
	assert.match(text(cal.status), /^Proved by our check · calibration leaf, never submitted · \d+ attempts · /);
	assert.match(ctaHTML(undefined, openCta(cal.view)), /^<p class="th-cta-head">Your GPU could help prove the next lemma\.<\/p>/);
	assert.match(noProofText(null, true), /^This is a calibration leaf: .* So this page has no proof of ours to show\.$/);
	// an open leaf a run proved whose proof prove2me has not accepted
	const own = open('p2m-352a03');
	assert.deepEqual([own.view.calibration, own.view.state], [false, 'proved']);
	assert.deepEqual(attemptsSummary(own.view), { lead: 'Proved by our own check.', rest: `prove2me has not accepted a proof of this leaf from us. 1 attempt, ${tokCount(own.view.output)} output tokens in all.` });
	assert.match(text(own.status), /^Proved by our check, not accepted by prove2me · 1 attempt · /);
});

test('when prove2me accepts the proof, the same address becomes the proof page: same runs, the proved leaf’s section', () => {
	const LEAF = 'p2m-352a03'; // proved by our check in trial 16; prove2me's answer was an error in these records
	const before = open(LEAF);
	assert.ok(before.page.leafPages.includes(LEAF) && !before.page.provedPages.includes(LEAF), 'a page, not a proof page');
	const rec = recordsOf(nov27)!;
	const res = rec.results.find((r) => r.item === LEAF)!;
	Object.assign(res, { state: 'accepted', verdict: 'ACCEPTED' });
	const page = computeFrom(withoutServed(rec), 'file');
	// the build now makes its proof page, at the same address (theorems/[leaf].astro takes the accepted leaves first)
	assert.ok(page.provedPages.includes(LEAF) && page.leafPages.includes(LEAF));
	const t = theoremsView(page.hist, page.rec).theorems.find((x) => x.leaf === LEAF)!;
	assert.deepEqual([t.kind, t.trial], ['proof', 16]);
	const runs = page.leaves.get(LEAF)!.runs;
	assert.deepEqual(runs.map((r) => [r.campaign, r.state, r.output]), before.runs.map((r) => [r.campaign, r.state, r.output]), 'the runs are the same');
	const v = attemptsView(runs, { kind: t.kind, trial: t.trial, task: res.task });
	assert.deepEqual([v.kind, v.attempts, v.proved?.n, v.proved?.run.campaign, v.output], ['proof', 1, 1, 't16', before.view.output]);
	assert.deepEqual(attemptsSummary(v), { lead: 'Proved on the 1st attempt.', rest: `There were no earlier attempts. ${tokCount(v.output)} output tokens in all.` });
	const html = attemptsHTML(v, () => null);
	const [a] = groupsOf(html), [b] = groupsOf(before.html);
	// the same attempt with the same tasks; now marked as the proof, its line saying prove2me accepted it
	assert.deepEqual([...a.tasks].sort(), [...b.tasks].sort());
	assert.match(a.attrs, /data-at-n="1" data-state="proved" data-at-proving$/);
	assert.doesNotMatch(b.attrs, /data-at-proving/);
	assert.match(a.body, /; accepted by prove2me<\/span>/);
	assert.match(leafStatusHTML(v, res.verdict_at), /^<span class="lf-state lf-proved" data-lf-state="accepted">Proved and accepted by prove2me<\/span> · <time datetime="2026-11-27T18:41:53Z">27 November 2026<\/time>$/);
	assert.match(leafStatusHTML(attemptsView([], { kind: 'reuse', trial: 9 }), '2026-11-18T10:00:00Z'), /^<span class="lf-state lf-reused" data-lf-state="reused">Closed by reuse, accepted by prove2me<\/span> · <time/);
	// in the browser, until that build: the page says a proof was accepted
	assert.equal(noProofText(res.verdict_at), 'prove2me accepted a proof of this leaf on 27 November 2026. This page becomes its proof page, with the proof’s own details, at the site’s next build.');
});

test('a proof page lists its tasks once, with the outlines of every attempt that kept its tasks', () => {
	const LEAF = 'p2m-057d7f';
	const mine = rawTasks.filter((x) => x.labels.trial === 't15' && x.labels.leaf === LEAF);
	const { html } = section(LEAF);
	assert.equal((html.match(/<tr data-task="/g) ?? []).length, mine.length);
	assert.equal((html.match(/<table /g) ?? []).length, 1);
	const [g] = groupsOf(html);
	assert.match(g.body, /<div class="p2m-plan" data-leaf-plan="N73"><div class="p2m-outline" data-outline="1" data-outline-state="proved">/);
	assert.equal((g.body.match(/<li data-hole="\d+"/g) ?? []).length, mine.filter((x) => x.role === 'hole').length);
	assert.match(g.body, /<details class="p2m-tasks" data-leaf-tasks="N73" open><summary>Tasks \(7\), in the order they finished<\/summary>/);
	// trial 5's run of F01 kept its tasks: its outlines are there; trials 3 and 4 are recorded as a whole
	const f01 = groupsOf(section('p2m-a146ce').html);
	assert.deepEqual(f01.map((x) => [x.body.includes('data-leaf-plan="F01"'), x.body.includes('data-at-whole')]), [[false, true], [false, true], [true, false]]);
});
