// "Every attempt on this leaf" on a proved theorem's page (/science/prove2me/theorems/<leaf>/): what happened before
// the proof. An attempt is all the work on the leaf in one trial; the section lists every attempt, oldest first, each
// with its trial, scaffold, how it ended and its output and prompt tokens, and under it its tasks in the order they
// finished, with who served each.
//
// Nothing new is computed here. The runs are the leaf's runs as its own page has them (prove2me-leaf.ts leafRuns), the
// task's name is the table of every task's (prove2me-tasks.ts taskLabel), its result and its cells the per-leaf task
// table's (prove2me-live.ts resultLabel, tokCell, servedCellHTML).
//
// What counts as an attempt: a trial's run of the leaf up to the run that proved it. A comparison run (an open leaf
// run again to compare scaffolds) and a bench run before the proof are shown as what they are, without a number, and
// are not counted; runs after the proof (the leaf run again as a calibration or comparison leaf, a bench) are left out
// and the section says so. The run that proved the leaf is the one with the task the accepted result names: a bench's
// run when that is where the proof came from, said so. A run the records keep only as a whole (trials before the tasks were recorded one by one)
// shows its totals and says the split is not recorded. A leaf closed by reuse had no run of its own: a sentence, no
// empty table.
//
// The build draws the section in full: a proved leaf's attempts do not change. Who served a task is the one part left
// to the browser (scripts/theorems-live.ts): the build's HTML never holds a name (prove2me-build.ts withoutServed).
//
// SPDX-License-Identifier: Apache-2.0
import { esc } from './html';
import { day } from './prove2me-current';
import { leafStateWord, type LeafRun } from './prove2me-leaf';
import { plural, promptTokens, resultLabel, servedCellHTML, tokCell, type TaskRow } from './prove2me-live';
import { kindOf } from './prove2me-outcomes';
import { taskLabel } from './prove2me-tasks';
import { TOKENS_NOTE, tokCount } from './prove2me-trials';
import { shortTime } from './task-table';

/** What the section needs of the accepted leaf (a TheoremRow has it, and the accepted result its task). */
export interface ProvedLeaf {
	kind: 'proof' | 'reuse';
	/** The trial the records file the proof under; for a reuse, the trial whose probes or run found it. */
	trial: number;
	/** The task whose proof was submitted, when the accepted result names it: it says which run proved the leaf (a
	 * bench's run of a trial's leaf is filed under that trial). */
	task?: string | null;
}

/** A run in the section: an attempt with its number, or a run shown without one (`n` null: a comparison or bench run). */
export interface AttemptGroup {
	n: number | null;
	run: LeafRun;
	/** The run whose proof prove2me accepted. */
	proving: boolean;
}

export interface AttemptsView {
	kind: 'proof' | 'reuse';
	trial: number;
	/** Oldest first: the attempts and, between them, the runs shown without a number. */
	groups: AttemptGroup[];
	attempts: number;
	/** The run that proved it; null for a reuse, or when the records have no run that did. */
	proved: AttemptGroup | null;
	/** Output tokens of the attempts and of the run that proved it (not of the other runs shown without a number). */
	output: number;
	/** The runs shown without a number, the one that proved the leaf left out. */
	comparisons: number;
	benches: number;
	/** Runs after the proof, left out: the trials, and how many benches. */
	later: { trials: number[]; benches: number };
}

// a run that did something: not one still queued, nor a bench none of whose tasks ever started
const started = (r: LeafRun) => r.state !== 'queued' && (r.kind === 'trial' || !!r.start);

/** The leaf's runs (oldest first, prove2me-leaf.ts leafRuns) as the section's attempts. */
export function attemptsView(runs: LeafRun[], t: ProvedLeaf): AttemptsView {
	const tried = runs.filter(started);
	// a trial's place is its number; a bench's the day it started, after the trials that had started by then
	const place = (r: LeafRun) => (r.kind === 'trial' ? r.trial : Math.max(0, ...tried.filter((x) => x.kind === 'trial' && (x.start ?? '') <= (r.start ?? '')).map((x) => x.trial)) + 0.5);
	// the run that proved it: the one with the task the accepted result names, else the proof's trial's run when it
	// ended proved (a run that did not is not called the proof)
	const prover =
		t.kind !== 'proof' ? undefined
		: (t.task ? tried.find((r) => r.detail?.rows.some((x) => x.id === t.task)) : undefined) ?? tried.find((r) => r.kind === 'trial' && r.trial === t.trial && r.state === 'proved');
	const limit = prover ? place(prover) : t.trial;
	const before = (r: LeafRun) => r === prover || (prover ? place(r) < limit : place(r) <= limit);
	const shown = tried.filter(before).sort((a, b) => place(a) - place(b) || (a === prover ? 1 : 0) - (b === prover ? 1 : 0));
	let n = 0;
	const groups = shown.map((run): AttemptGroup => {
		const counted = run.kind === 'trial' && (run.role !== 'comparison' || run === prover);
		return { n: counted ? ++n : null, run, proving: run === prover };
	});
	const rest = tried.filter((r) => !before(r));
	return {
		kind: t.kind,
		trial: t.trial,
		groups,
		attempts: n,
		proved: groups.find((g) => g.proving) ?? null,
		output: groups.filter((g) => g.n !== null || g.proving).reduce((a, g) => a + g.run.output, 0),
		comparisons: groups.filter((g) => g.n === null && !g.proving && g.run.kind === 'trial').length,
		benches: groups.filter((g) => !g.proving && g.run.kind === 'bench').length,
		later: { trials: [...new Set(rest.filter((r) => r.kind === 'trial').map((r) => r.trial))].sort((a, b) => a - b), benches: rest.filter((r) => r.kind === 'bench').length },
	};
}

/** 1st, 2nd, 3rd, 4th, 11th, 21st. */
export function ordinal(n: number): string {
	const t = n % 100;
	return `${n}${t >= 11 && t <= 13 ? 'th' : (['th', 'st', 'nd', 'rd'][n % 10] ?? 'th')}`;
}

const list = (xs: (string | number)[]) => (xs.length > 1 ? `${xs.slice(0, -1).join(', ')} and ${xs.at(-1)}` : String(xs[0] ?? ''));

/** The section's summary: the sentence that leads ("Proved on the 3rd attempt.") and the rest, as plain text. */
export function attemptsSummary(v: AttemptsView): { lead: string; rest: string } {
	const tokens = v.attempts || v.proved ? ` ${tokCount(v.output)} output tokens in all.` : '';
	const failed = (k: number, what = 'earlier attempt') => `${plural(k, what)} ended without a proof.`;
	if (v.kind === 'reuse') {
		if (!v.attempts) return { lead: 'Closed by reuse, without a run.', rest: 'A theorem already proved on prove2me closes this leaf, so there is no attempt to list.' };
		return {
			lead: 'Closed by reuse.',
			rest: `A theorem already proved on prove2me closes this leaf; no run wrote a proof of its own for it. The leaf’s ${v.attempts === 1 ? 'run in the trials is' : `${v.attempts} runs in the trials are`} listed here.${tokens}`,
		};
	}
	if (!v.proved)
		return {
			lead: `Proved in trial ${v.trial}.`,
			rest: `The records have no run of this leaf that ended proved.${v.attempts ? ` ${failed(v.attempts, 'attempt')}${tokens}` : ''}`,
		};
	if (v.proved.n === null)
		return {
			lead: 'Proved in a bench run.',
			rest: `A bench runs leaves of earlier trials again on another scaffold; this one’s proof is the one prove2me accepted. ${v.attempts ? failed(v.attempts, 'attempt in the trials') : 'No trial had tried the leaf before.'}${tokens}`,
		};
	return { lead: `Proved on the ${ordinal(v.proved.n)} attempt.`, rest: `${v.proved.n === 1 ? 'There were no earlier attempts.' : failed(v.proved.n - 1)}${tokens}` };
}

/** What the section shows without counting, and what it leaves out, in a sentence each; empty with neither. */
export function attemptsOtherRuns(v: AttemptsView): string {
	const shown = [
		v.comparisons ? `${plural(v.comparisons, 'comparison run')} (the leaf run again to compare scaffolds)` : '',
		v.benches ? `${plural(v.benches, 'bench run')} (leaves of earlier trials run again on a newer scaffold)` : '',
	].filter(Boolean);
	const later = [
		v.later.trials.length ? `in ${v.later.trials.length === 1 ? 'trial' : 'trials'} ${list(v.later.trials)}, as a calibration or comparison leaf` : '',
		v.later.benches ? `in ${plural(v.later.benches, 'bench', 'benches')}` : '',
	].filter(Boolean);
	return [
		shown.length ? `Also shown, without a number: ${shown.join(' and ')}. ${v.comparisons + v.benches > 1 ? 'They are not counted as attempts' : 'It is not counted as an attempt'}, nor in the tokens above.` : '',
		later.length ? `After the proof the leaf was run again ${later.join(' and ')}. Those runs are not attempts and are not listed here${v.later.trials.length ? '; the trials’ lists on the prove2me page have them' : ''}.` : '',
	]
		.filter(Boolean)
		.join(' ');
}

/** When each task finished (ISO), by task id: `get` answers for the tasks the build or the records have. */
export type FinishedAt = (id: string) => string | null | undefined;

/** A task's name as the table of every task writes it: "Outline 2", "Hole 4 (outline 2) · try 2", "Assembly (outline 1)". */
export const attemptTaskLabel = (r: TaskRow): string =>
	taskLabel({ kind: kindOf(r.role), try: r.attempt, labels: { outline: String(r.gen), ...(r.hole === null ? {} : { hole: String(r.hole) }) } });

/** The attempt's tasks in the order they finished; a task without a time (never run, or not in the records) after them,
 * in the outline's order. */
export function tasksInOrder(rows: TaskRow[], finished: FinishedAt): { row: TaskRow; at: string | null }[] {
	return rows
		.map((row, i) => ({ row, at: finished(row.id) ?? null, i }))
		.sort((a, b) => (a.at === null ? 1 : 0) - (b.at === null ? 1 : 0) || (a.at ?? '').localeCompare(b.at ?? '') || a.i - b.i)
		.map(({ row, at }) => ({ row, at }));
}

const COLS = 6;

function taskRowHTML(r: TaskRow, at: string | null): string {
	const cls = r.state === 'finished' && r.outcome === 'proved' ? 'proved' : r.state === 'cancelled' ? 'cancelled' : r.state === 'running' ? 'running' : '';
	return (
		`<tr data-task="${esc(r.id)}" data-role="${esc(r.role)}" data-gen="${r.gen}" data-state="${esc(r.state)}"${r.outcome ? ` data-outcome="${esc(r.outcome)}"` : ''}${r.steps ? ` data-steps="${r.steps}"` : ''}>` +
		`<td data-label="Finished" class="when">${at ? `<time datetime="${esc(at)}">${esc(shortTime(at))}</time>` : '–'}</td>` +
		`<th scope="row">${esc(attemptTaskLabel(r))}</th>` +
		`<td data-label="How it ended" class="result ${cls}">${esc(resultLabel(r))}</td>` +
		tokCell('Output tokens', r.output, 'data-output') +
		tokCell('Prompt tokens', promptTokens(r), 'data-prompt') +
		servedCellHTML(r, true) +
		`</tr>`
	);
}

/** What a run is, in the head of its group: "Attempt 2", "Comparison run", "Bench run". */
const groupName = (g: AttemptGroup) => (g.n !== null ? `Attempt ${g.n}` : g.run.kind === 'bench' ? 'Bench run' : 'Comparison run');

/** How a run ended, in the records' words: the leaf's line of that run ("Not proved: outline 2 was refuted (hole 2 is
 * false)"), else its state; the run that proved the leaf adds prove2me's acceptance. */
export function attemptEnd(g: AttemptGroup): string {
	const r = g.run;
	// a run that ended proved whose line says otherwise (an outline taken over from an earlier run reads "ended"): its state
	const line = r.summary && !(r.state === 'proved' && !/^Proved/.test(r.summary)) ? r.summary : leafStateWord[r.state];
	return `${line}${g.proving ? '; accepted by prove2me' : ''}`;
}

function groupHTML(g: AttemptGroup, finished: FinishedAt): string {
	const r = g.run;
	const where = [`<a href="${esc(r.href)}">${esc(r.label)}</a>`, r.scaffold ? `scaffold ${esc(r.scaffold)}` : '', r.start ? esc(day(r.start)) : ''].filter(Boolean).join(', ');
	const head =
		`<tr class="at-head"><th colspan="3" scope="rowgroup"><span class="at-name">${esc(groupName(g))}</span> <span class="at-where">${where}</span>` +
		`<span class="at-end lf-state lf-${r.state}">${esc(attemptEnd(g))}</span></th>` +
		tokCell('Output tokens', r.output, 'data-output') +
		tokCell('Prompt tokens', r.prompt, 'data-prompt') +
		`<td></td></tr>`;
	const rows = r.detail?.rows.length
		? tasksInOrder(r.detail.rows, finished).map(({ row, at }) => taskRowHTML(row, at)).join('')
		: `<tr class="at-whole" data-at-whole><td colspan="${COLS}">The records keep this run as a whole: its totals, with no split per task.</td></tr>`;
	return (
		`<tbody data-at-run="${esc(r.campaign)}" data-at-kind="${g.n !== null ? 'attempt' : r.kind === 'bench' ? 'bench' : 'comparison'}"${g.n !== null ? ` data-at-n="${g.n}"` : ''} data-state="${r.state}"${g.proving ? ' data-at-proving' : ''}>` +
		head +
		rows +
		`</tbody>`
	);
}

/** What an attempt, an outline, a hole and the two token counts are, under the table. */
export const ATTEMPTS_NOTE =
	'An attempt is all the work on a leaf in one trial. The model first writes an outline with gaps, called holes; each hole gets a task of its own, and a new try when one fails; ' +
	`the assembly puts the proof together for our full check. ${TOKENS_NOTE}`;

/** The section's body (the block's children): the summary, the table with a group per run, and the notes. `finished`
 * gives each task's time. Every value escaped. */
export function attemptsHTML(v: AttemptsView, finished: FinishedAt): string {
	const s = attemptsSummary(v);
	const sum = `<p class="at-sum" data-at-sum data-at-attempts="${v.attempts}"${v.proved?.n ? ` data-at-proved-on="${v.proved.n}"` : ''}><strong>${esc(s.lead)}</strong> ${esc(s.rest)}</p>`;
	const other = attemptsOtherRuns(v);
	const otherHTML = other ? `<p class="th-note" data-at-other>${esc(other)}</p>` : '';
	if (!v.groups.length) return sum + otherHTML;
	return (
		sum +
		`<div class="p2m-tasks"><div class="p2m-tasks-wrap"><table data-at-table><thead><tr><th scope="col">Finished (UTC)</th><th scope="col">Task</th><th scope="col">How it ended</th>` +
		`<th scope="col" class="num">Output tokens</th><th scope="col" class="num">Prompt tokens</th><th scope="col">Served by</th></tr></thead>` +
		v.groups.map((g) => groupHTML(g, finished)).join('') +
		`</table></div></div>` +
		otherHTML +
		`<p class="th-note" data-at-note>${esc(ATTEMPTS_NOTE)}</p>`
	);
}
