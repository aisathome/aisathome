// "Every attempt on this leaf" on a proved theorem's page (prove2me-attempts.ts) on fixed data: the records of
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
import { theoremsView } from '../src/data/prove2me-theorems';
import { ATTEMPTS_NOTE, attemptsHTML, attemptsOtherRuns, attemptsSummary, attemptsView, ordinal, type AttemptsView } from '../src/data/prove2me-attempts';
import type { LeafRun } from '../src/data/prove2me-leaf';
import { leafDetail, servedCell, servedCellHTML, type TaskRow } from '../src/data/prove2me-live';
import { tokCount } from '../src/data/prove2me-trials';

const p2m = raw as unknown as Prove2me;
const rawTasks = (nov27 as unknown as { tasks: { tasks: PublicTask[] } }).tasks.tasks;

/** The section of `leaf` as the build makes it from `rec` (components/TheoremProofPage.astro). */
function section(leaf: string, rec: Records = recordsOf(nov27)!) {
	const page = computeFrom(withoutServed(rec), 'file');
	const t = theoremsView(page.hist, page.rec).theorems.find((x) => x.leaf === leaf)!;
	assert.ok(t, `${leaf} is an accepted leaf`);
	const finished = new Map<string, string | null>([...page.rec.tasks.tasks.map((x) => [x.id, x.finished_at] as const), ...page.builtRows.map((x) => [x.id, x.finished_at] as const)]);
	const task = page.rec.results.find((r) => r.item === leaf && r.state === 'accepted' && r.labels.kind !== 'reuse')?.task;
	const view = attemptsView(page.leaves.get(leaf)?.runs ?? [], { kind: t.kind, trial: t.trial, task });
	return { t, view, html: attemptsHTML(view, (id) => finished.get(id)) };
}
const groupsOf = (html: string) => [...html.matchAll(/<tbody ([^>]*)>(.*?)<\/tbody>/gs)].map((m) => ({ attrs: m[1], body: m[2], tasks: [...m[2].matchAll(/<tr data-task="([^"]+)"/g)].map((x) => x[1]) }));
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
	assert.match(html, /<p class="at-sum" data-at-sum data-at-attempts="1" data-at-proved-on="1"><strong>Proved on the 1st attempt\.<\/strong> There were no earlier attempts\./);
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

test('a leaf closed by reuse: a sentence and no empty table; a run a trial made of it is listed, never as a proof', () => {
	const none = section('p2m-b1d59e'); // closed while its trial was prepared: no run
	assert.equal(none.t.kind, 'reuse');
	assert.equal(none.view.groups.length, 0);
	assert.equal(none.html, '<p class="at-sum" data-at-sum data-at-attempts="0"><strong>Closed by reuse, without a run.</strong> A theorem already proved on prove2me closes this leaf, so there is no attempt to list.</p>');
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
	assert.ok(g.body.includes(`data-output="${run.output_tokens}">${tokCount(run.output_tokens)}<`));
	assert.ok(g.body.includes(`data-prompt="${run.prompt_tokens - run.cached_tokens}"`));
	assert.deepEqual(g.tasks, []);
	assert.match(g.body, /<tr class="at-whole" data-at-whole><td colspan="6">The records keep this run as a whole: its totals, with no split per task\.<\/td><\/tr>$/);
	// no task row, so no number and no node is made up
	assert.doesNotMatch(html, /data-task=|data-label="Served by"/);
	// the earlier attempts of trials 1 to 3 on another leaf: counted, each as a whole
	const f01 = groupsOf(section('p2m-a146ce').html);
	assert.match(f01[0].body, /data-at-whole/);
	assert.ok(f01[2].tasks.length > 0, 'trial 5 kept its tasks');
});

test('the proof’s trial without a run in the records is said so; the attempt of a later trial is not the proof', () => {
	const run = (trial: number, state: LeafRun['state']): LeafRun => ({ kind: 'trial', label: `Trial ${trial}`, trial, campaign: `t${trial}`, start: null, state, summary: '', hours: 1, output: 10, prompt: 20, href: `/science/prove2me/#trial-${trial}`, parts: '', role: 'open' });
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
	const bad: LeafRun = { kind: 'trial', label: 'Trial <9>', trial: 9, campaign: 't9"x', start: '2026-11-20', state: 'proved', summary: 'Proved: <script>alert(1)</script> & more', hours: 1, output: 30, prompt: 60, href: '/science/prove2me/#trial-9"><b>', parts: '', scaffold: 'v<9>', role: 'open', detail };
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
