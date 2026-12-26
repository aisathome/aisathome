// "Every attempt on this leaf" on a leaf's page (/science/prove2me/theorems/<leaf>/, components/LeafPage.astro), and
// the page's status line and facts for a leaf without an accepted proof. One section and one renderer for both kinds of
// leaf: one prove2me accepted a proof of (what happened before the proof, and the run that proved it) and one it has
// not (what has been tried so far, a run still going on shown as running with what has finished).
//
// An attempt is all the work on the leaf in one trial. The section lists every attempt, oldest first, each with its
// trial, scaffold, how it ended and its output and prompt tokens; under it its outlines with what became of every hole,
// and its tasks in the order they finished, with who served each. The tasks are listed here and nowhere else on the page.
//
// Nothing new is computed here. The runs are the leaf's runs (prove2me-leaf.ts leafRuns), the outlines the prove2me
// page's (prove2me-outlines.ts leafPlanHTML), the task's name the table of every task's (prove2me-tasks.ts taskLabel),
// its result and its cells the per-leaf task table's (prove2me-live.ts resultLabel, tokCell, servedCellHTML).
//
// What counts as an attempt: a trial's run of the leaf, up to the run that proved it on a proved leaf. A comparison
// run (an open leaf run again to compare scaffolds) and a bench run are shown as what they are, without a number, and
// are not counted; so is a trial that lists the leaf but has not started it (queued). On a proved leaf, runs after the
// proof (the leaf run again as a calibration or comparison leaf, a bench) are left out and the section says so; the
// run that proved the leaf is the one with the task the accepted result names: a bench's run when that is where the
// proof came from, said so. A run the records keep only as a whole (trials before the tasks were recorded one by one)
// shows its totals and says the split is not recorded. A leaf closed by reuse had no run of its own: a sentence, no
// empty list.
//
// The build draws the section in full; on a leaf without an accepted proof the browser draws it again every minute
// from the gateway's records (scripts/leaf-live.ts). Who served a task is left to the browser on both
// (scripts/attempts-served.ts): the build's HTML never holds a name (prove2me-build.ts withoutServed).
//
// SPDX-License-Identifier: Apache-2.0
import { esc } from './html';
import { day } from './prove2me-current';
import { leafState, leafStateWord, type LeafRun, type LeafState } from './prove2me-leaf';
import { outlineNote, plural, promptTokens, resultLabel, servedCellHTML, tokCell, type TaskRow } from './prove2me-live';
import { kindOf } from './prove2me-outcomes';
import { leafPlanHTML } from './prove2me-outlines';
import { servedSummaryHTML } from './prove2me-proof';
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

/** A run in the section: an attempt with its number, or a run shown without one (`n` null: a comparison or bench run,
 * or a trial that has not started the leaf). */
export interface AttemptGroup {
	n: number | null;
	run: LeafRun;
	/** The run whose proof prove2me accepted. */
	proving: boolean;
}

export interface AttemptsView {
	/** A leaf with an accepted proof, one closed by an accepted reuse, or `open`: neither yet. */
	kind: 'proof' | 'reuse' | 'open';
	/** The proof's trial; 0 for an open leaf. */
	trial: number;
	/** An open leaf's state over its runs (one going on first); `proved` or `reused` for an accepted one. */
	state: LeafState;
	/** Oldest first: the attempts and, between them, the runs shown without a number. */
	groups: AttemptGroup[];
	/** The attempts counted: started, in a trial, not a comparison run. */
	attempts: number;
	/** The run that proved it; null for a reuse or an open leaf, or when the records have no run that did. */
	proved: AttemptGroup | null;
	/** An open leaf's runs going on: running first, then those queued. */
	now: AttemptGroup[];
	/** An open leaf that every run so far took as a calibration leaf: one someone else had already proved when it was
	 * chosen, run to see whether the setup works; no proof of it is ever submitted. */
	calibration: boolean;
	/** Output and prompt tokens of the attempts and of the run that proved it (not of the other runs shown without a number). */
	output: number;
	prompt: number;
	/** The runs shown without a number, the one that proved the leaf and those not started left out. */
	comparisons: number;
	benches: number;
	/** Runs after the proof, left out: the trials, and how many benches. */
	later: { trials: number[]; benches: number };
}

// a run that did something: not one still queued, nor a bench none of whose tasks ever started
const started = (r: LeafRun) => r.state !== 'queued' && (r.kind === 'trial' || !!r.start);
const sum = (gs: AttemptGroup[], f: (r: LeafRun) => number) => gs.reduce((a, g) => a + f(g.run), 0);

/** The leaf's runs (oldest first, prove2me-leaf.ts leafRuns) as the section's attempts: up to its proof for the
 * accepted leaf `t`, all of them for a leaf without one (`t` null). */
export function attemptsView(runs: LeafRun[], t: ProvedLeaf | null): AttemptsView {
	const tried = runs.filter(started);
	// a trial's place is its number; a bench's the day it started, after the trials that had started by then
	const place = (r: LeafRun) => (r.kind === 'trial' ? r.trial : Math.max(0, ...tried.filter((x) => x.kind === 'trial' && (x.start ?? '') <= (r.start ?? '')).map((x) => x.trial)) + 0.5);
	if (!t) {
		// every run so far, and the trials that list the leaf without having started it
		const shown = [...tried, ...runs.filter((r) => r.state === 'queued' && r.kind === 'trial')].sort((a, b) => place(a) - place(b));
		let n = 0;
		const groups = shown.map((run): AttemptGroup => ({ n: run.kind === 'trial' && run.role !== 'comparison' && run.state !== 'queued' ? ++n : null, run, proving: false }));
		const counted = groups.filter((g) => g.n !== null);
		const going = (s: LeafState) => groups.filter((g) => g.run.state === s);
		return {
			kind: 'open', trial: 0, state: leafState(shown), groups, attempts: n, proved: null, now: [...going('running'), ...going('queued')],
			calibration: shown.length > 0 && shown.every((r) => r.role === 'calibration'),
			output: sum(counted, (r) => r.output), prompt: sum(counted, (r) => r.prompt),
			comparisons: groups.filter((g) => g.n === null && g.run.kind === 'trial' && g.run.state !== 'queued').length,
			benches: groups.filter((g) => g.run.kind === 'bench').length,
			later: { trials: [], benches: 0 },
		};
	}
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
	const counted = groups.filter((g) => g.n !== null || g.proving);
	return {
		kind: t.kind,
		trial: t.trial,
		state: t.kind === 'reuse' ? 'reused' : 'proved',
		groups,
		attempts: n,
		proved: groups.find((g) => g.proving) ?? null,
		now: [],
		calibration: false,
		output: sum(counted, (r) => r.output),
		prompt: sum(counted, (r) => r.prompt),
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
/** "trial 54", "bench v17p-v16": a run's trial or bench inside a sentence. */
const inWords = (r: LeafRun) => r.label.replace(/^(Trial|Bench)\b/, (w) => w.toLowerCase());
/** The runs going on, each once: the running ones when there are any, else those queued. */
const nowRuns = (v: AttemptsView) => {
	const s = v.now[0]?.run.state;
	return [...new Map(v.now.filter((g) => g.run.state === s).map((g) => [g.run.campaign, g.run])).values()];
};

/** What a calibration leaf is, as the prove2me page says it. */
const CALIBRATION = 'This is a calibration leaf: someone else had already proved it on prove2me when we chose it. It tells us whether the setup works, and we never submit a proof of it.';

/** An open leaf's summary: what is going on now or how far it got, and what the attempts so far took. */
function openSummary(v: AttemptsView): { lead: string; rest: string } {
	const k = v.attempts;
	const tokens = `${tokCount(v.output)} output tokens`;
	const unproved = (n: number, what: string) => `${plural(n, what)} ended without an accepted proof.`;
	const where = list(nowRuns(v).map(inWords));
	const g = v.now[0];
	if (g?.run.state === 'running') {
		if (g.n === null)
			return {
				lead: `Being worked on now in ${where}.`,
				rest: `This run is not counted as an attempt. ${k ? `${plural(k, 'attempt')} in the trials ended without an accepted proof. ${tokens} in all.` : 'No trial has tried the leaf yet.'}`,
			};
		return {
			lead: `Being worked on now in ${where}.`,
			rest: `${g.n === 1 ? 'This is the first attempt.' : `This is the ${ordinal(g.n)} attempt; ${unproved(g.n - 1, 'earlier attempt')}`} ${tokens} so far.`,
		};
	}
	if (g)
		return {
			lead: `Queued in ${where}.`,
			rest: k ? `No task of this attempt has started yet. ${unproved(k, 'earlier attempt')} ${tokens} in all.` : 'No task has started yet, so there is no attempt to list.',
		};
	const total = k ? `${plural(k, 'attempt')}, ${tokens} in all.` : v.groups.length ? 'No trial has tried the leaf; the runs listed are not counted as attempts.' : 'No attempt yet.';
	if (v.calibration) return { lead: v.state === 'proved' ? 'Proved by our own check.' : 'Not proved yet.', rest: `${CALIBRATION} ${total}` };
	if (v.state === 'proved') return { lead: 'Proved by our own check.', rest: `prove2me has not accepted a proof of this leaf from us. ${total}` };
	if (v.state === 'reused') return { lead: 'Closed by reuse in a run.', rest: `prove2me has not accepted it. ${total}` };
	return { lead: 'Not proved yet.', rest: total };
}

/** The section's summary: the sentence that leads ("Proved on the 3rd attempt.", "Not proved yet.") and the rest, as plain text. */
export function attemptsSummary(v: AttemptsView): { lead: string; rest: string } {
	if (v.kind === 'open') return openSummary(v);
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
			rest: `A bench runs leaves of earlier trials again on another scaffold; this one’s proof is the one prove2me accepted. ${v.attempts ? `${plural(v.attempts, 'attempt')} in the trials ended without a proof.` : 'No trial had tried the leaf before.'}${tokens}`,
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

// ---- the page's status line and, for a leaf without an accepted proof, its facts

/** The status line at the head of a leaf's page, in plain words: proved and accepted (with the day, `at`), closed by
 * reuse, being worked on now (in which trial), queued, or not proved yet after so many attempts. */
export function leafStatusHTML(v: AttemptsView, at?: string | null): string {
	const state = (key: string, cls: LeafState, words: string) => `<span class="lf-state lf-${cls}" data-lf-state="${key}">${esc(words)}</span>`;
	const when = at ? ` · <time datetime="${esc(at)}">${esc(day(at))}</time>` : '';
	if (v.kind === 'proof') return state('accepted', 'proved', 'Proved and accepted by prove2me') + when;
	if (v.kind === 'reuse') return state('reused', 'reused', 'Closed by reuse, accepted by prove2me') + when;
	const tokens = `<span data-lf-output="${v.output}">${esc(tokCount(v.output))} output tokens${v.state === 'running' ? ' so far' : ''}</span>`;
	const count = v.attempts ? ` · ${esc(plural(v.attempts, 'attempt'))} · ${tokens}` : ' · no attempt yet';
	const g = v.now[0];
	if (g) {
		const where = nowRuns(v).map((r) => `<a href="${esc(r.href)}">${esc(inWords(r))}</a>`).join(', ');
		if (g.run.state !== 'running') return `${state('queued', 'queued', 'Queued')} in ${where}${v.attempts ? ` · ${esc(plural(v.attempts, 'earlier attempt'))} · ${tokens}` : ' · no attempt yet'}`;
		return `${state('running', 'running', 'Being worked on now')} in ${where}${g.n === null ? count : ` · ${esc(ordinal(g.n))} attempt · ${tokens}`}`;
	}
	const words =
		v.state === 'proved' ? (v.calibration ? 'Proved by our check · calibration leaf, never submitted' : 'Proved by our check, not accepted by prove2me')
		: v.state === 'reused' ? 'Closed by reuse in a run, not accepted by prove2me'
		: 'Not proved yet';
	return state(v.state, v.state, words) + count;
}

/** The facts of a leaf without an accepted proof (the dl's children), in the proof page's box: its state, the attempts
 * and where they ran, what they took, and the leaf's id. */
export function leafFactsHTML(v: AttemptsView, leaf: { id: string; alias?: string }): string {
	const row = (key: string, label: string, value: string) => `<div data-fact="${key}"><dt>${esc(label)}</dt><dd>${value}</dd></div>`;
	const runs = [...new Map(v.groups.map((g) => [g.run.campaign, g.run])).values()];
	const going = v.state === 'running';
	return [
		row('state', 'State', esc(attemptsSummary(v).lead.replace(/\.$/, ''))),
		row('attempts', 'Attempts', v.attempts ? String(v.attempts) : 'None yet'),
		...(runs.length ? [row('trial', v.now.length && !v.attempts ? 'Listed in' : 'Tried in', runs.map((r) => `<a href="${esc(r.href)}">${esc(r.label)}</a>`).join(', '))] : []),
		row('output', 'Output tokens', v.attempts ? `${esc(tokCount(v.output))}${going ? ' so far' : ''}` : '–'),
		...(v.attempts ? [row('prompt', 'Prompt tokens', esc(tokCount(v.prompt)))] : []),
		row('leaf', 'Leaf', `<code>${esc(leaf.id)}</code>${leaf.alias && leaf.alias !== leaf.id ? ` (${esc(leaf.alias)} in the trials)` : ''}`),
	].join('');
}

/** Under "The proof" on a leaf without an accepted proof (the paragraph's text): there is none yet, and what happens
 * to the page when there is. `accepted`: the day prove2me accepted one since the site was built, read by the browser;
 * `calibration`: a calibration leaf, whose proof is never submitted. */
export function noProofText(accepted?: string | null, calibration = false): string {
	if (calibration && !accepted) return `${CALIBRATION} The model is not shown that proof. So this page has no proof of ours to show.`;
	if (accepted) return `prove2me accepted a proof of this leaf on ${day(accepted)}. This page becomes its proof page, with the proof’s own details, at the site’s next build.`;
	return 'There is no accepted proof of this leaf yet. When prove2me accepts one from us, this page becomes the leaf’s proof page, at the same address.';
}

// ---- the section

/** When each task finished (ISO), by task id: `get` answers for the tasks the build or the records have. */
export type FinishedAt = (id: string) => string | null | undefined;

/** A task's name as the table of every task writes it: "Outline 2", "Hole 4 (outline 2) · try 2", "Assembly (outline 1)". */
export const attemptTaskLabel = (r: TaskRow): string =>
	taskLabel({ kind: kindOf(r.role), try: r.attempt, labels: { outline: String(r.gen), ...(r.hole === null ? {} : { hole: String(r.hole) }) } });

/** The attempt's tasks in the order they finished; a task without a time (still running or queued, never run, or not
 * in the records) after them, in the outline's order. */
export function tasksInOrder(rows: TaskRow[], finished: FinishedAt): { row: TaskRow; at: string | null }[] {
	return rows
		.map((row, i) => ({ row, at: finished(row.id) ?? null, i }))
		.sort((a, b) => (a.at === null ? 1 : 0) - (b.at === null ? 1 : 0) || (a.at ?? '').localeCompare(b.at ?? '') || a.i - b.i)
		.map(({ row, at }) => ({ row, at }));
}

function taskRowHTML(r: TaskRow, at: string | null): string {
	const cls = r.state === 'finished' && r.outcome === 'proved' ? 'proved' : r.state === 'cancelled' ? 'cancelled' : r.state === 'running' ? 'running' : '';
	return (
		`<tr data-task="${esc(r.id)}" data-role="${esc(r.role)}" data-gen="${r.gen}" data-state="${esc(r.state)}"${r.outcome ? ` data-outcome="${esc(r.outcome)}"` : ''}${r.steps ? ` data-steps="${r.steps}"` : ''}>` +
		`<td data-label="Finished" class="when">${at ? `<time datetime="${esc(at)}">${esc(shortTime(at))}</time>` : '–'}</td>` +
		`<th scope="row">${esc(attemptTaskLabel(r))}</th>` +
		`<td data-label="How it ended" class="result ${cls}">${esc(resultLabel(r))}</td>` +
		tokCell('Output tokens', r.output, 'data-output') +
		tokCell('Prompt tokens', promptTokens(r), 'data-prompt') +
		// never a name here, whatever the records hold: the browser fills the cell in (scripts/attempts-served.ts)
		servedCellHTML({ role: r.role, steps: r.steps }, true) +
		`</tr>`
	);
}

/** What a run is, in the head of its group: "Attempt 2", "Comparison run", "Bench run", "Queued". */
const groupKind = (g: AttemptGroup) => (g.n !== null ? 'attempt' : g.run.state === 'queued' ? 'queued' : g.run.kind === 'bench' ? 'bench' : 'comparison');
const groupName = (g: AttemptGroup) => (g.n !== null ? `Attempt ${g.n}` : { queued: 'Queued', bench: 'Bench run', comparison: 'Comparison run', attempt: '' }[groupKind(g)]);

/** How a run ended or where it stands, in the records' words: the leaf's line of that run ("Not proved: outline 2 was
 * refuted (hole 2 is false)", "Running: outline 2, hole 1"), else its state; the run that proved the leaf adds
 * prove2me's acceptance. */
export function attemptEnd(g: AttemptGroup): string {
	const r = g.run;
	// a run that ended proved whose line says otherwise (an outline taken over from an earlier run reads "ended"): its state
	const line = r.summary && !(r.state === 'proved' && !/^Proved/.test(r.summary)) ? r.summary : leafStateWord[r.state];
	return `${line}${g.proving ? '; accepted by prove2me' : ''}`;
}

/** One run of the section: its head (what it is, where, how it ended, its tokens), its outlines with every hole, and
 * its tasks in the order they finished, open for the run that proved the leaf and for one going on. Every value escaped. */
export function attemptGroupHTML(g: AttemptGroup, finished: FinishedAt): string {
	const r = g.run;
	const alias = r.alias ?? '';
	const going = r.state === 'running';
	const where = [`<a href="${esc(r.href)}">${esc(r.label)}</a>`, r.scaffold ? `scaffold ${esc(r.scaffold)}` : '', r.start ? esc(day(r.start)) : ''].filter(Boolean).join(', ');
	const tokens =
		r.state === 'queued' ? '' : (
			` <span class="at-tok"><span data-output="${r.output}">${esc(tokCount(r.output))} output tokens${going ? ' so far' : ''}</span>` +
			` <span class="at-prompt" data-prompt="${r.prompt}">(${esc(tokCount(r.prompt))} prompt tokens)</span></span>`
		);
	const head =
		`<h3 class="at-head"><span class="at-name">${esc(groupName(g))}</span> <span class="at-where">${where}</span></h3>` +
		`<p class="at-line"><span class="at-end lf-state lf-${r.state}">${esc(attemptEnd(g))}</span>${tokens}</p>`;
	const rows = r.detail?.rows ?? [];
	const body =
		r.state === 'queued' ? `<p class="at-none" data-at-queued>No task of this trial has started on the leaf yet.</p>`
		: !rows.length ? `<p class="at-none" data-at-whole>The records keep this run as a whole: its totals, with no split per task.</p>`
		: (r.plan ? leafPlanHTML(alias, r.plan) : '') +
			`<details class="p2m-tasks" data-leaf-tasks="${esc(alias)}"${g.proving || going ? ' open' : ''}><summary>Tasks (${rows.length}), in the order they finished</summary>` +
			`<div class="p2m-tasks-wrap"><table data-at-table><thead><tr><th scope="col">Finished (UTC)</th><th scope="col">Task</th><th scope="col">How it ended</th>` +
			`<th scope="col" class="num">Output tokens</th><th scope="col" class="num">Prompt tokens</th><th scope="col">Served by</th></tr></thead>` +
			`<tbody>${tasksInOrder(rows, finished).map(({ row, at }) => taskRowHTML(row, at)).join('')}</tbody></table></div>` +
			(r.detail?.outlines ?? []).map((o) => `<p class="outline-note" data-outline-note="${o.gen}">${esc(outlineNote(o))}</p>`).join('') +
			`</details>`;
	return (
		`<section class="at-run" data-at-run="${esc(r.campaign)}" data-at-kind="${groupKind(g)}"${g.n !== null ? ` data-at-n="${g.n}"` : ''} data-state="${r.state}"${g.proving ? ' data-at-proving' : ''}>` +
		head +
		body +
		`</section>`
	);
}

/** What an attempt, an outline, a hole and the two token counts are, under the list. */
export const ATTEMPTS_NOTE =
	'An attempt is all the work on a leaf in one trial. The model first writes an outline with gaps, called holes; each hole gets a task of its own, and a new try when one fails; ' +
	`the assembly puts the proof together for our full check. ${TOKENS_NOTE}`;

/** The section's body (the block's children): the summary, who served the tasks (left to the browser: the build's copy
 * names nobody), a part per run, and the notes. `finished` gives each task's time. Every value escaped. */
export function attemptsHTML(v: AttemptsView, finished: FinishedAt): string {
	const s = attemptsSummary(v);
	const sum =
		`<p class="at-sum" data-at-sum data-at-state="${v.kind === 'open' ? v.state : v.kind === 'reuse' ? 'reused' : 'accepted'}" data-at-attempts="${v.attempts}"${v.proved?.n ? ` data-at-proved-on="${v.proved.n}"` : ''}>` +
		`<strong>${esc(s.lead)}</strong> ${esc(s.rest)}</p>`;
	const other = attemptsOtherRuns(v);
	const otherHTML = other ? `<p class="th-note" data-at-other>${esc(other)}</p>` : '';
	if (!v.groups.length) return sum + otherHTML;
	const tasks = v.groups.some((g) => g.run.detail?.rows.length);
	return (
		sum +
		(tasks ? servedSummaryHTML([], false) : '') +
		`<div class="at-runs" data-at-runs>${v.groups.map((g) => attemptGroupHTML(g, finished)).join('')}</div>` +
		otherHTML +
		`<p class="th-note" data-at-note>${esc(ATTEMPTS_NOTE)}</p>`
	);
}

/** What the call to action needs of a leaf without an accepted proof (prove2me-theorems.ts ctaHTML). */
export const openCta = (v: AttemptsView) => ({ output: v.output, proved: v.state === 'proved' || v.state === 'reused' });
