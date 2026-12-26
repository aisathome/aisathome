// A leaf's own page (/science/prove2me/theorems/<leaf>/) for every leaf tried or queued (2026-11-29): the proved
// theorems' pages were the only per-leaf pages, so the prove2me page carried every running leaf's outlines, holes and
// tasks, and grew with every campaign. Now the prove2me page lists a leaf in one line that links here, and this page
// has the leaf's status (queued, in progress, not proved, proved) and its history over the trials and benches: each
// run's outlines, holes and how each ended, and its output and prompt tokens. A leaf prove2me accepted a proof of keeps its proof page
// (theorems/[leaf].astro); this is the page of every other leaf, drawn by the build and again in the browser from the
// gateway's records (scripts/leaf-live.ts) with the same functions.
// SPDX-License-Identifier: Apache-2.0
import { esc } from './html';
import { FROZEN_THROUGH, day, trialQueue, type TasksView } from './prove2me-current';
import { fromStatic, leafDetail, liveLeaves, taskTableHTML, type LeafDetail } from './prove2me-live';
import { leafPlan, leafPlanHTML } from './prove2me-outlines';
import { benchDocs } from './prove2me-now';
import { trialDetails, trialOf, type History, type Records, type TrialDetail } from './prove2me-records';
import { benchName } from './prove2me-status';
import { pageLeaf } from './prove2me-theorems';
import { type FrozenTrial } from './prove2me-view';
import { tokCount, tokWords } from './prove2me-trials';


/** A run's state, and a leaf's: the best of its runs, a run going on first. */
export type LeafState = 'running' | 'queued' | 'proved' | 'reused' | 'not_proved' | 'stopped';
export const leafStateWord: Record<LeafState, string> = {
	running: 'In progress',
	queued: 'Queued',
	proved: 'Proved',
	reused: 'Closed by reuse',
	not_proved: 'Not proved within budget',
	stopped: 'Stopped',
};

/** One run of a leaf: a trial's or a bench's. */
export interface LeafRun {
	kind: 'trial' | 'bench';
	/** "Trial 19", "Bench v17p-v16". */
	label: string;
	/** The trial's number; 0 for a bench. */
	trial: number;
	/** The campaign's or bench's id (t19, bench-v17p-v16). */
	campaign: string;
	start: string | null;
	state: LeafState;
	/** The leaf's line ("Proved: outline 1 assembled"). */
	summary: string;
	/** Model hours of its tasks (whether it has started; no cost figure on the page). */
	hours: number;
	/** What its tasks wrote (output tokens) and read without the cache's re-reads (prompt tokens). */
	output: number;
	prompt: number;
	/** The trial's or bench's own place on the prove2me page. */
	href: string;
	/** Its outlines with every hole and its task table (escaped HTML); empty when the run kept none. */
	parts: string;
	/** The scaffold it ran on ("v23"); empty when the records do not say. */
	scaffold?: string;
	/** The leaf's role in the trial or bench: open, calibration, or comparison (an open leaf run again to compare
	 * scaffolds). */
	role?: string;
	/** Its tasks, when the records keep them one by one (trial 5 on); absent for a run recorded as a whole. Not part of
	 * what a page hands its script. */
	detail?: LeafDetail;
}

export interface LeafFacts {
	id: string;
	alias: string;
	theorem: string;
	title: string;
	url: string;
	/** The leaf's statement as text (Lean), when the build has it. The records give the theorem's Lean name only. */
	statement?: string;
}

/** Whether a leaf's page (one without an accepted proof) may be indexed by search engines: when it has the statement as
 * text and at least one finished attempt; else it says noindex and stays out of the sitemap (astro.config.mjs reads the
 * page's robots meta, so this one test decides both). The build's records have the theorem's Lean name, not its
 * statement, so for now no such page is indexed. */
export const leafIndexable = (f: LeafFacts, runs: LeafRun[]) => !!f.statement?.trim() && runs.some((r) => r.state !== 'queued' && r.state !== 'running');

/** What the runs are made from: the build's frozen trials (1 to 5), the build's lists of trial 6 on, and the records
 * (the build's, or the gateway's in the browser). */
export interface LeafSources {
	history: History;
	frozen: FrozenTrial[];
	built: TrialDetail[];
	records: Records | null;
}

/** A run's state from its line: queued only while none of its tasks has run (a hole waiting after work done is a run
 * in progress). */
const runState = (summary: string, proved: boolean, reuse: boolean, hours: number): LeafState =>
	reuse ? 'reused' : proved ? 'proved' : /^(Running|Queued|Not started)/.test(summary) ? (hours > 0 || /^Running/.test(summary) ? 'running' : 'queued') : /^Stopped/.test(summary) ? 'stopped' : 'not_proved';

/** Every leaf's runs, oldest first, keyed by leaf id (p2m-...): trials 1 to 5 as recorded, trial 6 on from the
 * records' campaigns (the build's list where the records have none), a leaf a trial lists but has not started as
 * queued, and every bench the tasks name. With the facts of each leaf from the newest run that names them. */
export function leafRuns(src: LeafSources): Map<string, { facts: LeafFacts; runs: LeafRun[] }> {
	const out = new Map<string, { facts: LeafFacts; runs: LeafRun[] }>();
	const add = (f: LeafFacts, r: LeafRun) => {
		if (!pageLeaf.test(f.id)) return;
		const e = out.get(f.id) ?? { facts: f, runs: [] };
		e.runs.push(r);
		e.facts = { ...e.facts, ...Object.fromEntries(Object.entries(f).filter(([, v]) => v)) } as LeafFacts;
		out.set(f.id, e);
	};
	const scaffoldOf = (n: number) => src.history.trials.find((x) => !x.probe && x.number === n)?.scaffold ?? '';
	for (const t of src.frozen)
		for (const l of t.leaves) {
			if (!l.id) continue;
			const role = src.history.runs.find((r) => r.trial === t.trial && r.leaf === l.id)?.role ?? l.group;
			const detail = l.tasks?.length ? { detail: leafDetail(l.tasks.map(fromStatic), l.outlines) } : {};
			const state: LeafState = l.reuse ? 'reused' : l.outcome === 'proved' ? 'proved' : !l.scored ? 'stopped' : 'not_proved';
			add(
				{ id: l.id, alias: l.leaf, theorem: l.theorem, title: l.title, url: l.url },
				{ kind: 'trial', label: `Trial ${t.trial}`, trial: t.trial, campaign: `t${t.trial}`, start: null, state, summary: l.why ? `${l.result}: ${l.why}` : l.result, hours: l.minutes / 60, output: l.output, prompt: l.prompt, href: `/science/prove2me/#trial-${t.trial}`, parts: '', scaffold: scaffoldOf(t.trial), role, ...detail },
			);
		}
	const details = trialDetails(src.built, src.records, src.history).filter((d) => d.sum.number > FROZEN_THROUGH);
	for (const d of details)
		for (const l of d.leaves) {
			const plan = leafPlan(l.detail, [], l.reuse);
			add(
				{ id: l.id, alias: l.alias, theorem: l.theorem, title: l.title, url: l.url },
				{
					kind: 'trial', label: `Trial ${d.sum.number}`, trial: d.sum.number, campaign: `t${d.sum.number}`, start: d.sum.start, state: runState(l.summary, l.proved, !!l.reuse, hoursOf(l.detail)),
					summary: l.summary, hours: hoursOf(l.detail), ...tokensOf(l.detail), href: `/science/prove2me/#trial-${d.sum.number}`,
					parts: l.detail.rows.length ? leafPlanHTML(l.alias, plan, true) + taskTableHTML(l.alias, l.detail, 'Every task') : '',
					scaffold: d.sum.scaffold, role: l.role, ...(l.detail.rows.length ? { detail: l.detail } : {}),
				},
			);
		}
	if (!src.records) return sortRuns(out);
	// a trial's leaves with no task yet: queued
	for (const c of src.records.campaigns) {
		const t = trialOf(c.id);
		if (!t || t.probe || t.number <= FROZEN_THROUGH || c.status === 'finished') continue;
		for (const i of c.items) {
			if (out.get(i.id)?.runs.some((r) => r.campaign === c.id)) continue;
			add(
				{ id: i.id, alias: i.labels.alias ?? i.id, theorem: i.labels.theorem ?? '', title: i.title, url: i.url },
				{ kind: 'trial', label: `Trial ${t.number}`, trial: t.number, campaign: c.id, start: c.started_at ? day(c.started_at) : null, state: 'queued', summary: 'Not started yet', hours: 0, output: 0, prompt: 0, href: `/science/prove2me/#trial-${t.number}`, parts: '', scaffold: c.labels.scaffold ?? '', role: i.role },
			);
		}
	}
	const tasks: TasksView = src.records.tasks;
	const titles = new Map(src.records.campaigns.flatMap((c) => c.items.map((i) => [i.id, i.title] as const)));
	for (const doc of benchDocs(src.records, true)) {
		const live = liveLeaves(trialQueue(tasks, doc), doc.trial.id, doc.leaves.map((l) => l.alias));
		for (const l of doc.leaves) {
			const x = live.find((y) => y.leaf === l.alias);
			if (!x) continue;
			const plan = leafPlan(x.detail, l.outlines ?? []);
			add(
				{ id: l.id, alias: l.alias, theorem: l.theorem || x.theorem || '', title: titles.get(l.id) ?? '', url: l.url },
				{
					kind: 'bench', label: benchName(doc.trial.id), trial: 0, campaign: doc.trial.id, start: doc.trial.start, state: runState(plan.summary, x.proved, false, hoursOf(x.detail)),
					summary: plan.summary, hours: hoursOf(x.detail), ...tokensOf(x.detail),
					href: doc.trial.status === 'finished' ? '/science/prove2me/#trials' : '/science/prove2me/#working-on-now',
					parts: x.detail.rows.length ? leafPlanHTML(l.alias, plan, true) + taskTableHTML(l.alias, x.detail, 'Every task') : '',
					scaffold: doc.trial.scaffold, role: l.role, ...(x.detail.rows.length ? { detail: x.detail } : {}),
				},
			);
		}
	}
	return sortRuns(out);
}

const hoursOf = (d: { rows: { minutes?: number | null }[] }) => d.rows.reduce((a, r) => a + (r.minutes ?? 0), 0) / 60;
const tokensOf = (d: { output: number; computed: number }) => ({ output: d.output, prompt: d.computed - d.output });

const sortRuns = (m: Map<string, { facts: LeafFacts; runs: LeafRun[] }>) => {
	for (const e of m.values()) e.runs.sort((a, b) => (a.start ?? '').localeCompare(b.start ?? '') || a.trial - b.trial);
	return m;
};

/** A leaf's state over its runs: one going on first (in progress, then queued), else the best outcome. */
export function leafState(runs: LeafRun[]): LeafState {
	for (const s of ['running', 'queued', 'proved', 'reused', 'not_proved', 'stopped'] as const) if (runs.some((r) => r.state === s)) return s;
	return 'not_proved';
}

/** The output and prompt tokens of every run of a leaf. */
export const leafTokens = (runs: LeafRun[]) => ({ output: runs.reduce((a, r) => a + r.output, 0), prompt: runs.reduce((a, r) => a + r.prompt, 0) });

/** The status line at the head of a leaf's page. */
export function leafStatusHTML(runs: LeafRun[]): string {
	const s = leafState(runs);
	const now = runs.filter((r) => r.state === 'running' || r.state === 'queued');
	const where = now.length ? ` in ${[...new Map(now.map((r) => [r.campaign, r])).values()].map((r) => `<a href="${esc(r.href)}">${esc(r.label.replace(/^Trial/, 'trial'))}</a>`).join(', ')}` : '';
	const tried = runs.filter((r) => r.state !== 'queued').length;
	return (
		`<span class="lf-state lf-${s}" data-lf-state="${s}">${esc(leafStateWord[s])}</span>${where}` +
		(tried ? ` · ${tried === 1 ? '1 run' : `${tried} runs`} · <span data-lf-output="${leafTokens(runs).output}">${esc(tokCount(leafTokens(runs).output))} output tokens</span>` : '; no attempt yet')
	);
}

/** The leaf's history: a part per run, newest first, its line, tokens and outlines with every hole and task. */
export function leafHistoryHTML(runs: LeafRun[]): string {
	if (!runs.length) return '<p>No run of this leaf yet.</p>';
	return [...runs]
		.reverse()
		.map(
			(r) =>
				`<section class="lf-run" data-lf-run="${esc(r.campaign)}" data-state="${r.state}">` +
				`<h3><a href="${esc(r.href)}">${esc(r.label)}</a>${r.start ? ` <span class="lf-when">${esc(day(r.start))}</span>` : ''}</h3>` +
				`<p class="lf-line"><span class="lf-state lf-${r.state}">${esc(leafStateWord[r.state])}</span> · ${esc(r.summary)} · <span data-lf-run-output="${r.output}">${esc(tokWords(r.output, r.prompt))}</span></p>` +
				r.parts +
				`</section>`,
		)
		.join('');
}
