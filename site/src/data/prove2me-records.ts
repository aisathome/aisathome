// The prove2me page's trials, submissions and headline numbers from the gateway's records:
// its public campaigns (prove2me's trials and outline probe rounds), external results (prove2me's verdicts on our
// submissions) and tasks, read live in the browser:
//
//   GET /v1/projects/prove2me/campaigns   every campaign, its items (the leaves) and labels (kind, scaffold, budget)
//   GET /v1/projects/prove2me/results     every submission and its verdict
//   GET /v1/tasks?project=prove2me        every task (prove2me-current.ts)
//
// Trials 1 to 5 are frozen history: they always come from the build's data (science/prove2me.json), as do submissions
// the gateway does not hold. From trial 6 on, a trial with a campaign comes from the gateway; one without (a gateway
// that lacks it) keeps the build's row. Without the gateway the page is the build's (History alone), so the same
// function makes the build's numbers and the live ones. O04 (trial 3) has no campaign: its result, if the gateway
// holds it, joins the build's run.
//
// Pure functions, no data: the page's script and the home page's import them without the build's JSON.
//
// SPDX-License-Identifier: Apache-2.0
import { FROZEN_THROUGH, TRIAL_LABEL, fetchAllTasks, theoremURL, trialQueue, walkPages, type CurrentDoc, type Walk, type PublicTask, type TasksView } from './prove2me-current';
import { fromStatic, leafDetail, liveLeaves, type LeafDetail, type Outline, type StaticTask } from './prove2me-live';
import { leafPlan } from './prove2me-outlines';
import { provesLeaf } from './prove2me-outcomes';
import { capOf, leafCaps, type LeafCap } from './prove2me-caps';
import type { Prove2me } from './prove2me';
import type { TaskTableRow } from './task-table';

export const CAMPAIGNS_URL = '/v1/projects/prove2me/campaigns?limit=200';
export const RESULTS_URL = '/v1/projects/prove2me/results?limit=500';
/** The home page and /science/ need only the tasks that can decide a leaf, and their starts: an outline (one without
 * holes proves it), an assembly, and the in-place task, which proves the leaf when its own file passes the full check
 * (prove2me-outcomes.ts provesLeaf). Hole tasks prove only their hole. */
export const DECIDING_TASKS_URL = '/v1/tasks?project=prove2me&role=outline,assembly,rest&limit=500';

// ---- the gateway's records (docs/gateway/campaigns.md, "Campaigns and external results")

export interface CampaignItem {
	id: string;
	title: string;
	url: string;
	role: string;
	labels: Record<string, string>;
}
export interface Campaign {
	id: string;
	title: string;
	status: 'preparing' | 'running' | 'finished';
	started_at: string | null;
	ended_at: string | null;
	labels: Record<string, string>;
	text: string;
	items: CampaignItem[];
	updated_at: string;
}
/** What a result reused instead of the model's own work (the gateway's `reuse`): the proved prove2me theorem, its
 * page, its author and how the leaf relates to it. */
export interface Reuse {
	name: string;
	url?: string;
	author?: string;
	relation?: string;
}
export interface ExtResult {
	id: string;
	campaign: string | null;
	item: string | null;
	task: string | null;
	url: string | null;
	state: 'pending' | 'accepted' | 'rejected' | 'error';
	verdict: string;
	labels: Record<string, string>;
	/** The gateway's record of a reuse; null for a proof by the model (or a gateway from before the field). */
	reuse: Reuse | null;
	submitted_at: string;
	verdict_at: string | null;
}
export interface Records {
	updated: string;
	campaigns: Campaign[];
	results: ExtResult[];
	tasks: TasksView;
}

const isStr = (v: unknown): v is string => typeof v === 'string';
const isTime = (v: unknown): v is string => isStr(v) && !Number.isNaN(Date.parse(v));
const optTime = (v: unknown) => v === null || v === undefined || isTime(v);
const isLabels = (v: unknown): v is Record<string, string> => !!v && typeof v === 'object' && !Array.isArray(v) && Object.values(v).every(isStr);
const leafID = /^p2m-[0-9a-f]{6}([0-9a-f]{2})?$/;
const campaignID = /^[A-Za-z0-9._-]{1,64}$/;
const resultStates = ['pending', 'accepted', 'rejected', 'error'];

/** One page of GET .../campaigns, or null when it is not one; a campaign that is not what it should be is left out. */
export function parseCampaigns(d: unknown): { items: Campaign[]; dropped: number } | null {
	const v = d as { campaigns?: unknown };
	if (!v || !Array.isArray(v.campaigns)) return null;
	const all = v.campaigns as Campaign[];
	const items = all
		.filter(
			(c) =>
				c && isStr(c.id) && campaignID.test(c.id) && ['preparing', 'running', 'finished'].includes(c.status) && optTime(c.started_at) &&
				optTime(c.ended_at) && isLabels(c.labels) && (c.text === undefined || c.text === null || isStr(c.text)) && Array.isArray(c.items),
		)
		.map((c) => ({
			id: c.id,
			title: isStr(c.title) ? c.title : c.id,
			status: c.status,
			started_at: c.started_at ?? null,
			ended_at: c.ended_at ?? null,
			labels: c.labels,
			text: c.text ?? '',
			updated_at: isTime(c.updated_at) ? c.updated_at : '',
			items: c.items
				.filter((i) => i && isStr(i.id) && isLabels(i.labels ?? {}))
				.map((i) => ({ id: i.id, title: isStr(i.title) ? i.title : '', url: theoremURL.test(i.url ?? '') ? i.url : '', role: isStr(i.role) ? i.role : 'open', labels: i.labels ?? {} })),
		}));
	return { items, dropped: all.length - items.length };
}

const author = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const relation = /^[a-z][a-z0-9_-]{0,31}$/;
/** A result's `reuse` as the gateway records it, or null (none, or not what it should be). */
function reuseOf(v: unknown): Reuse | null {
	const u = v as Partial<Reuse> | null;
	if (!u || typeof u !== 'object' || !isStr(u.name) || !u.name) return null;
	return {
		name: u.name,
		...(isStr(u.url) && theoremURL.test(u.url) ? { url: u.url } : {}),
		...(isStr(u.author) && author.test(u.author) ? { author: u.author } : {}),
		...(isStr(u.relation) && relation.test(u.relation) ? { relation: u.relation } : {}),
	};
}

/** A result whose gateway record says it is a reuse is one, whatever its labels say (a writer that predates the record
 * may have called it a proof): kind reuse, and the theorem, its relation, page and author as the labels the page reads. */
function withReuse(r: ExtResult): ExtResult {
	const u = r.reuse;
	if (!u) return r;
	return {
		...r,
		labels: {
			...r.labels, kind: 'reuse', reuses: u.name, ...(u.relation ? { relation: u.relation } : {}), ...(u.url ? { reuses_url: u.url } : {}),
			...(u.author ? { reuses_author: u.author } : {}),
		},
	};
}

/** One page of GET .../results, or null when it is not one; a result that is not what it should be is left out, one the
 * gateway records as a reuse marked as one (withReuse). */
export function parseResults(d: unknown): { items: ExtResult[]; dropped: number } | null {
	const v = d as { results?: unknown };
	if (!v || !Array.isArray(v.results)) return null;
	const all = v.results as ExtResult[];
	const kept = all.filter((r) => r && isStr(r.id) && resultStates.includes(r.state) && isTime(r.submitted_at) && optTime(r.verdict_at) && isLabels(r.labels));
	const items = kept
		.map((r) => ({
			id: r.id,
			campaign: isStr(r.campaign) ? r.campaign : null,
			item: isStr(r.item) && leafID.test(r.item) ? r.item : null,
			task: isStr(r.task) ? r.task : null,
			url: theoremURL.test(r.url ?? '') ? r.url : null,
			state: r.state,
			verdict: isStr(r.verdict) ? r.verdict : '',
			labels: r.labels,
			reuse: reuseOf(r.reuse),
			submitted_at: r.submitted_at,
			verdict_at: r.verdict_at ?? null,
		}))
		.map(withReuse);
	return { items, dropped: all.length - kept.length };
}

/** Campaigns, results and tasks, every page of each; null when any of them fails (the page keeps what it shows). With
 * `walk.whole` (the build) a list that cannot be read whole throws, naming the page and why (walkPages). */
export async function fetchRecords(get: (url: string) => Promise<unknown>, tasksURL?: string, walk: Walk = {}): Promise<Records | null> {
	const [c, r, t] = await Promise.all([
		walkPages(get, CAMPAIGNS_URL, parseCampaigns, walk),
		walkPages(get, RESULTS_URL, parseResults, walk),
		fetchAllTasks(get, tasksURL, walk),
	]);
	if (!c || !r || !t) return null;
	return { updated: t.updated, campaigns: c.items, results: r.items, tasks: t };
}

// ---- the page's model: the build's history and, when the gateway answers, its records

export type Count = { proved: number; runs: number };
/** A run: one leaf in one trial (not an outline probe). */
export interface RunRec {
	trial: number;
	leaf: string;
	alias: string;
	group: 'calibration' | 'open';
	/** The leaf's role in its trial: calibration, open, or comparison (an open leaf run again to compare scaffolds). */
	role: 'calibration' | 'open' | 'comparison';
	proved: boolean;
	/** False for a run cut short by a fault on our side (the build's; a gateway trial's runs are all scored). */
	scored: boolean;
	/** A run we stopped (not scored, its outcome "cancelled"). */
	stopped: boolean;
	/** The day its trial started. */
	date: string | null;
	model_min: number;
	/** What the model wrote (completion tokens), and what it read without the cache's re-reads (prompt tokens). */
	output: number;
	prompt: number;
	computed: number;
	withCache: number;
	/** False when a task that ran has no cache count: its tokens are then a lower bound. */
	exact: boolean;
}
/** A leaf's theorem, its prove2me title and page. */
export type LeafInfo = { theorem: string; title: string; url: string };
/** A submission to prove2me and its verdict. */
export interface SubRec {
	/** The leaf's id (p2m-...); `alias` the id the trials used. */
	leaf: string;
	alias: string;
	kind: 'proof' | 'reuse';
	theorem: string;
	title: string;
	url: string;
	/** The trial of the run that proved it; for a reuse, the trial whose probes or run found it. */
	trial: number;
	found?: 'probes' | 'trial';
	reuses?: { theorem: string; url?: string; author?: string; relation?: string };
	submitted_at: string;
	verdict: string;
	verdict_at: string | null;
}
/** A row of the trials table (a trial, or the outline probes that chose a trial's leaves). */
export interface TrialSum {
	/** "7", or "7p" for trial 7's outline probes. */
	label: string;
	number: number;
	probe: boolean;
	source: 'build' | 'live';
	status: 'preparing' | 'running' | 'finished';
	start: string | null;
	end: string | null;
	scaffold: string;
	all: Count;
	calibration: Count;
	open: Count;
	model_min: number;
	output: number;
	prompt: number;
	computed: number;
	withCache: number;
	exact: boolean;
	/** The cap per leaf its record states (prove2me-caps.ts); null: none stated there (the build's history has none). */
	cap: LeafCap | null;
}
/** What the page needs of the build's data: every run, submission and trials-table row, and each theorem's leaf id. */
export interface History {
	generated_at: string;
	runs: RunRec[];
	trials: TrialSum[];
	submissions: SubRec[];
	current: { number: number; status: 'preparing' | 'running'; start: string | null; scaffold: string } | null;
	/** Every leaf of the build's data by id: its theorem, title and page (a gateway campaign's items add theirs). */
	leafInfo: Record<string, LeafInfo>;
	/** The leaves of each finished outline probe round of the build's data, by the trials table's label ("6p"). */
	probeLeaves: Record<string, string[]>;
}
/** The headline numbers. One definition of a proof runs through every page: a submission of ours that prove2me's
 * machine check accepted (`proofs`), the ones that close their leaf by reusing a theorem already proved on prove2me
 * included (`reused` of them). Our own check (`openProved`, `proved`) is not prove2me's acceptance. */
export interface Kpis {
	/** Every accepted submission; the same number as `proofs` (kept for readers of the JSON). */
	accepted: number;
	/** The headline: every submission prove2me accepted, the reuses included. */
	proofs: number;
	submitted: number;
	/** Of `proofs`: the accepted submissions that close their leaf by reusing a theorem already proved on prove2me. */
	reused: number;
	/** Open leaves tried with a submission that prove2me accepted. */
	openAccepted: number;
	/** Open leaves tried whose run passed our own full check, accepted by prove2me or not; `openProvedLeaves` them. */
	openProved: number;
	/** Open leaves tried: every leaf a trial ran as an open leaf, and every leaf closed by an accepted reuse (it has no
	 * run of its own, and it is an open leaf we took on). */
	openTried: number;
	openProvedLeaves: { leaf: string; alias: string }[];
	runs: number;
	/** Runs that passed our own full check. */
	proved: number;
	calibrationRuns: number;
	calibrationProved: number;
	/** Model hours of the runs; of the outline probes. */
	hours: number;
	probeHours: number;
	/** The newest trial with a run. */
	lastTrial: number;
	/** Output and prompt tokens of the runs; of the outline probes. */
	output: number;
	prompt: number;
	probeOutput: number;
	probePrompt: number;
	/** False when a task that ran has no count: the tokens are then a lower bound. */
	exact: boolean;
	computed: number;
	withCache: number;
}
export interface ScienceView {
	source: 'build' | 'live';
	updated: string;
	kpis: Kpis;
	submissions: SubRec[];
	trials: TrialSum[];
	current: History['current'];
}

/** A leaf's id from its prove2me page: p2m- and the start of the theorem's id. */
export const idFromURL = (url: string) => (theoremURL.test(url) ? `p2m-${url.slice(-36).replace(/-/g, '').slice(0, 6)}` : '');
const day = (iso: string | null | undefined) => (iso ? iso.slice(0, 10) : null);
const sum = <T>(xs: T[], f: (x: T) => number) => xs.reduce((a, x) => a + f(x), 0);
/** "t7" -> 7 and false; "t7p" -> 7 and true; null for a label that is no trial. */
export function trialOf(label: string | null | undefined): { number: number; probe: boolean } | null {
	const m = TRIAL_LABEL.exec(label ?? '');
	return m ? { number: Number(m[1]), probe: m[2] === 'p' } : null;
}

type Tok = { prompt_tokens: number; cached_tokens: number; output_tokens: number };
/** The build's counts: prompt tokens with the cache re-reads in them. */
export const computedOf = (t: Tok) => t.prompt_tokens - t.cached_tokens + t.output_tokens;
export const withCacheOf = (t: Tok) => t.prompt_tokens + t.output_tokens;
/** The build's prompt tokens without the cache re-reads. */
export const promptOf = (t: Tok) => t.prompt_tokens - t.cached_tokens;

/** The build's data as History (the build runs this; the page embeds the result for its script). */
export function historyOf(p: Prove2me): History {
	const ids: Record<string, string> = Object.fromEntries(p.leaves.map((l) => [l.theorem, l.id]));
	const idOf = (theorem: string, url: string) => ids[theorem] ?? idFromURL(url);
	const runs: RunRec[] = p.trials.flatMap((tr) =>
		tr.leaves.map((r) => ({
			trial: tr.trial, leaf: idOf(r.theorem, r.url), alias: r.leaf, group: r.group === 'calibration' ? 'calibration' : 'open',
			role: r.role ?? (r.group === 'calibration' ? 'calibration' : 'open'), proved: r.outcome === 'proved', scored: r.scored,
			stopped: !r.scored && r.outcome === 'cancelled', date: tr.start, model_min: r.model_minutes, output: r.output_tokens, prompt: promptOf(r), computed: computedOf(r), withCache: withCacheOf(r), exact: true,
		})),
	);
	const count = (rs: RunRec[]): Count => ({ proved: rs.filter((r) => r.proved).length, runs: rs.length });
	const trials: TrialSum[] = p.trials.map((tr) => {
		const rs = runs.filter((r) => r.trial === tr.trial);
		return {
			label: String(tr.trial), number: tr.trial, probe: false, source: 'build', status: 'finished', start: tr.start, end: tr.end, scaffold: tr.scaffold,
			all: count(rs), calibration: count(rs.filter((r) => r.group === 'calibration')), open: count(rs.filter((r) => r.group === 'open')),
			model_min: sum(rs, (r) => r.model_min), output: sum(rs, (r) => r.output), prompt: sum(rs, (r) => r.prompt), computed: sum(rs, (r) => r.computed),
			withCache: sum(rs, (r) => r.withCache), exact: true, cap: null,
		};
	});
	for (const pr of p.probes ?? []) {
		if (pr.state !== 'finished' || pr.prompt_tokens === null) continue;
		const tok = { prompt_tokens: pr.prompt_tokens, cached_tokens: pr.cached_tokens ?? 0, output_tokens: pr.output_tokens ?? 0 };
		trials.push({
			label: pr.trial.slice(1), number: pr.for_trial, probe: true, source: 'build', status: 'finished', start: pr.start, end: pr.end ?? pr.start,
			scaffold: pr.scaffold, all: { proved: 0, runs: 0 }, calibration: { proved: 0, runs: 0 }, open: { proved: 0, runs: 0 },
			model_min: pr.model_minutes ?? 0, output: tok.output_tokens, prompt: promptOf(tok), computed: computedOf(tok), withCache: withCacheOf(tok), exact: true, cap: null,
		});
	}
	const submissions: SubRec[] = p.submissions.map((s) => ({
		leaf: idOf(s.theorem, s.url), alias: s.leaf, kind: s.kind, theorem: s.theorem, title: s.title, url: s.url, trial: s.trial, found: s.found,
		reuses: s.reuses, submitted_at: s.submitted_at, verdict: s.verdict, verdict_at: s.verdict_at,
	}));
	const cur = p.current;
	const running = !!cur && cur.state !== 'preparing' && cur.leaves.some((l) => l.state === 'running' || l.state === 'queued');
	return {
		generated_at: p.generated_at,
		runs,
		trials: sortTrials(trials),
		submissions,
		current: cur && (cur.state === 'preparing' || running) ? { number: cur.trial, status: cur.state === 'preparing' ? 'preparing' : 'running', start: cur.start, scaffold: cur.scaffold } : null,
		leafInfo: Object.fromEntries(p.leaves.map((l) => [l.id, { theorem: l.theorem, title: l.title, url: l.url }])),
		probeLeaves: Object.fromEntries((p.probes ?? []).filter((r) => r.state === 'finished').map((r) => [r.trial.slice(1), r.leaves.map((l) => l.id)])),
	};
}

/** The trials table's order: by trial, trial N's outline probes just before trial N. */
export const sortTrials = (ts: TrialSum[]) => [...ts].sort((a, b) => a.number - (a.probe ? 0.5 : 0) - (b.number - (b.probe ? 0.5 : 0)));

/** A campaign that is a trial or a probe round after the frozen ones: its number and kind. */
function liveCampaign(c: Campaign): { number: number; probe: boolean } | null {
	const t = trialOf(c.id);
	if (!t || t.number <= FROZEN_THROUGH) return null;
	const kind = c.labels.kind;
	if (kind && kind !== (t.probe ? 'probes' : 'trial')) return null;
	return t;
}

/** A campaign's tasks of one leaf: by its leaf id, else its alias (a task made before v7 names the alias "leaf"). */
const leafTasks = (ts: PublicTask[], item: CampaignItem) =>
	ts.filter((t) => t.labels.leaf === item.id || (!!item.labels.alias && (t.labels.alias === item.labels.alias || t.labels.leaf === item.labels.alias)));
const started = (t: PublicTask) => !!t.started_at || (t.steps ?? 0) > 0;
/** A task's tokens: the explicit fields, else (an older gateway) from the result's own fields. */
const tokensOf = (t: PublicTask) => {
	if (t.tokens_computed !== undefined) return { computed: t.tokens_computed, withCache: t.tokens_with_cache ?? null };
	if (t.cached_tokens === null) return { computed: null, withCache: null };
	const p = t.prompt_tokens ?? 0, o = t.completion_tokens ?? 0;
	return { computed: p + o, withCache: p + t.cached_tokens + o };
};
/** A task's output tokens (what it wrote) and prompt tokens (what it read without the cache's re-reads); the prompt
 * count null when the worker did not say what the cache served. */
const splitOf = (t: PublicTask) => {
	const output = t.completion_tokens ?? 0;
	if (t.uncached_prompt_tokens !== undefined && t.uncached_prompt_tokens !== null) return { output, prompt: t.uncached_prompt_tokens };
	const k = tokensOf(t);
	return { output, prompt: k.computed === null ? null : Math.max(k.computed - output, 0) };
};
const tokSum = (ts: PublicTask[]) => {
	let computed = 0, withCache = 0, output = 0, prompt = 0, exact = true;
	for (const t of ts) {
		const k = tokensOf(t), sp = splitOf(t);
		output += sp.output;
		prompt += sp.prompt ?? 0;
		if (k.computed === null || k.withCache === null) {
			if (started(t)) exact = false;
			computed += k.computed ?? 0;
			continue;
		}
		computed += k.computed;
		withCache += k.withCache;
	}
	return { output, prompt, computed, withCache, exact };
};

/** The leaves closed by reuse in a campaign (an accepted reuse result): credited in the reuse note, never as a run. */
const reusedIn = (rs: ExtResult[], c: string) => new Set(rs.filter((r) => r.campaign === c && r.labels.kind === 'reuse' && r.item).map((r) => r.item!));

/** A trial campaign's runs: each leaf with a task that started, its outcome and counts from its tasks. */
export function campaignRuns(c: Campaign, tasks: PublicTask[], results: ExtResult[]): RunRec[] {
	const t = trialOf(c.id)!;
	const mine = tasks.filter((x) => x.labels.trial === c.id);
	const reused = reusedIn(results, c.id);
	const out: RunRec[] = [];
	for (const item of c.items) {
		if (reused.has(item.id)) continue;
		const ts = leafTasks(mine, item);
		if (!ts.some(started)) continue;
		const tok = tokSum(ts);
		out.push({
			trial: t.number, leaf: item.id, alias: item.labels.alias ?? '', group: item.role === 'calibration' ? 'calibration' : 'open',
			role: item.role === 'calibration' || item.role === 'comparison' ? item.role : 'open', scored: true, stopped: false, date: day(c.started_at),
			proved: ts.some((x) => provesLeaf({ kind: x.role ?? '', state: x.state, outcome: x.outcome })),
			model_min: sum(ts, (x) => x.model_min ?? 0), ...tok,
		});
	}
	return out;
}

/** A campaign as a trials-table row. */
export function campaignSum(c: Campaign, tasks: PublicTask[], results: ExtResult[]): TrialSum {
	const t = trialOf(c.id)!;
	const count = (rs: RunRec[]): Count => ({ proved: rs.filter((r) => r.proved).length, runs: rs.length });
	const base = {
		label: c.id.slice(1), number: t.number, probe: t.probe, source: 'live' as const, status: c.status, start: day(c.started_at), end: day(c.ended_at),
		scaffold: c.labels.scaffold ?? '', cap: t.probe ? null : capOf(c.text),
	};
	if (t.probe) {
		const ts = tasks.filter((x) => x.labels.trial === c.id);
		const none = { proved: 0, runs: 0 };
		return { ...base, all: none, calibration: none, open: none, model_min: sum(ts, (x) => x.model_min ?? 0), ...tokSum(ts) };
	}
	const rs = campaignRuns(c, tasks, results);
	return {
		...base, all: count(rs), calibration: count(rs.filter((r) => r.group === 'calibration')), open: count(rs.filter((r) => r.group === 'open')),
		model_min: sum(rs, (r) => r.model_min), output: sum(rs, (r) => r.output), prompt: sum(rs, (r) => r.prompt), computed: sum(rs, (r) => r.computed),
		withCache: sum(rs, (r) => r.withCache), exact: rs.every((r) => r.exact),
	};
}

/** A result as a submission, its theorem and title from its campaign's item or the build's submission of the leaf. */
function resultSub(r: ExtResult, campaigns: Campaign[], built: SubRec[]): SubRec | null {
	if (!r.item) return null;
	const c = campaigns.find((x) => x.id === r.campaign);
	const item = c?.items.find((i) => i.id === r.item) ?? campaigns.flatMap((x) => x.items).find((i) => i.id === r.item);
	const b = built.find((s) => s.leaf === r.item);
	const t = trialOf(r.labels.trial ?? r.campaign);
	const kind = r.labels.kind === 'reuse' ? 'reuse' : 'proof';
	const reuses = kind === 'reuse' && (r.labels.reuses || b?.reuses)
		? {
				...(b?.reuses ?? { theorem: '' }),
				...(r.labels.reuses ? { theorem: r.labels.reuses } : {}),
				...(r.labels.relation ? { relation: r.labels.relation } : {}),
				...(r.labels.reuses_url && theoremURL.test(r.labels.reuses_url) ? { url: r.labels.reuses_url } : {}),
				...(r.labels.reuses_author ? { author: r.labels.reuses_author } : {}),
			}
		: undefined;
	return {
		leaf: r.item,
		alias: r.labels.alias ?? item?.labels.alias ?? b?.alias ?? '',
		kind,
		theorem: item?.labels.theorem ?? b?.theorem ?? r.item,
		title: item?.title ?? b?.title ?? '',
		url: r.url ?? item?.url ?? b?.url ?? '',
		trial: t?.number ?? b?.trial ?? 0,
		...(kind === 'reuse' ? { found: t?.probe ? 'probes' : 'trial' } : {}),
		...(reuses ? { reuses } : {}),
		submitted_at: r.submitted_at,
		verdict: r.state,
		verdict_at: r.verdict_at,
	} as SubRec;
}

/** Trials 1 to 5 and any later trial the gateway has no campaign of stay the build's (by the trials table's label). */
const keepBuilt = (h: History, live: Records) => {
	const have = new Set(live.campaigns.filter((c) => liveCampaign(c)).map((c) => c.id.slice(1)));
	return (label: string, n: number) => n <= FROZEN_THROUGH || !have.has(label);
};

/** Every run: the build's that stand and the gateway's trials'. */
export function allRuns(h: History, live: Records): RunRec[] {
	const keep = keepBuilt(h, live);
	const camps = live.campaigns.filter((c) => liveCampaign(c) && !trialOf(c.id)!.probe);
	const runs = [...h.runs.filter((r) => keep(String(r.trial), r.trial)), ...camps.flatMap((c) => campaignRuns(c, live.tasks.tasks, live.results))];
	return runs.sort((a, b) => a.trial - b.trial); // stable: a trial's leaves in their order
}

/** The open leaves tried, as every page counts them: the leaves with a run in the open group, and the leaves an accepted
 * reuse closed (no run of their own). `from`: only the trials from that one on. */
export const openLeavesOf = (runs: RunRec[], submissions: SubRec[], from = 0) =>
	new Set([
		...runs.filter((r) => r.group === 'open' && r.trial >= from).map((r) => r.leaf),
		...submissions.filter((s) => s.kind === 'reuse' && s.verdict === 'accepted' && s.trial >= from).map((s) => s.leaf),
	]);

/** The page's numbers and rows: the build's history alone (`live` null), or with the gateway's records. */
export function scienceView(h: History, live: Records | null): ScienceView {
	let runs = h.runs, trials = h.trials, submissions = h.submissions, current = h.current;
	if (live) {
		const camps = live.campaigns.filter((c) => liveCampaign(c));
		const ts = live.tasks.tasks;
		const keep = keepBuilt(h, live);
		runs = allRuns(h, live);
		trials = sortTrials([
			...h.trials.filter((t) => keep(t.label, t.number)),
			...camps.map((c) => campaignSum(c, ts, live.results)).filter((t) => t.start !== null || t.status !== 'preparing'),
		]);
		const fromGateway = live.results.map((r) => resultSub(r, live.campaigns, h.submissions)).filter((s): s is SubRec => !!s);
		const got = new Set(fromGateway.map((s) => s.leaf));
		submissions = [...h.submissions.filter((s) => !got.has(s.leaf)), ...fromGateway].sort((a, b) => a.submitted_at.localeCompare(b.submitted_at));
		const newest = camps.filter((c) => !trialOf(c.id)!.probe).sort((a, b) => trialOf(b.id)!.number - trialOf(a.id)!.number)[0];
		current = newest && newest.status !== 'finished'
			? { number: trialOf(newest.id)!.number, status: newest.status, start: day(newest.started_at), scaffold: newest.labels.scaffold ?? '' }
			: newest ? null : h.current;
	}
	const open = runs.filter((r) => r.group === 'open');
	const openProvedLeaves = [...new Map(open.filter((r) => r.proved).map((r) => [r.leaf, { leaf: r.leaf, alias: r.alias }])).values()];
	const probes = trials.filter((t) => t.probe);
	const real = trials.filter((t) => !t.probe && t.all.runs > 0);
	const accepted = submissions.filter((s) => s.verdict === 'accepted');
	const acceptedLeaves = new Set(accepted.map((s) => s.leaf));
	const openLeaves = openLeavesOf(runs, submissions);
	const kpis: Kpis = {
		accepted: accepted.length,
		proofs: accepted.length,
		submitted: submissions.length,
		reused: accepted.filter((s) => s.kind === 'reuse').length,
		openAccepted: [...openLeaves].filter((l) => acceptedLeaves.has(l)).length,
		openProved: openProvedLeaves.length,
		openTried: openLeaves.size,
		openProvedLeaves,
		runs: runs.length,
		proved: runs.filter((r) => r.proved).length,
		calibrationRuns: runs.filter((r) => r.group === 'calibration').length,
		calibrationProved: runs.filter((r) => r.group === 'calibration' && r.proved).length,
		hours: sum(runs, (r) => r.model_min) / 60,
		probeHours: sum(probes, (t) => t.model_min) / 60,
		lastTrial: Math.max(0, ...real.map((t) => t.number)),
		output: sum(runs, (r) => r.output),
		prompt: sum(runs, (r) => r.prompt),
		probeOutput: sum(probes, (t) => t.output),
		probePrompt: sum(probes, (t) => t.prompt),
		exact: trials.every((t) => t.exact),
		computed: sum(trials, (t) => t.computed),
		withCache: sum(trials, (t) => t.withCache),
	};
	return { source: live ? 'live' : 'build', updated: live?.updated ?? h.generated_at, kpis, submissions, trials, current };
}

// ---- a trial's own list (its leaves, each with its outlines and tasks), from trial 6 on

export interface DetailLeaf {
	id: string;
	alias: string;
	theorem: string;
	title: string;
	url: string;
	role: string;
	/** The trials before this one that ran the leaf. */
	earlier: number[];
	/** The leaf's line ("Proved: outline 1 assembled", "Not proved: outline 2 was refuted (hole 2 is false)"). */
	summary: string;
	proved: boolean;
	detail: LeafDetail;
	/** The theorem a leaf closed by reuse imports. */
	reuse?: string;
	/** The leaf's own cap in output tokens, in a trial not finished whose record gives its class one (prove2me-caps.ts). */
	cap?: number;
}
export interface TrialDetail {
	sum: TrialSum;
	budget: string;
	/** The trial's own words: the campaign's text, else the build's summary (plain text). */
	text: string;
	leaves: DetailLeaf[];
	/** Submissions from the trial that prove2me accepted, and how many of them closed their leaf by reuse. */
	accepted: number;
	reused: number;
}

/** A campaign's leaves and tasks as the leaf view's data document (the trial, its leaves and submissions). */
export function docFromCampaign(c: Campaign, results: ExtResult[]): CurrentDoc {
	const t = trialOf(c.id)!;
	return {
		schema: 'campaign',
		project: 'prove2me',
		updated_at: c.updated_at || c.started_at || '',
		trial: { id: c.id, number: t.number, scaffold: c.labels.scaffold ?? '', start: day(c.started_at), status: c.status, description: c.text, budget: c.labels.budget ?? '' },
		leaves: c.items
			.filter((i) => leafID.test(i.id))
			.map((i) => ({ id: i.id, alias: i.labels.alias ?? i.id, role: (['calibration', 'open', 'comparison'].includes(i.role) ? i.role : 'open') as 'open', theorem: i.labels.theorem ?? '', url: i.url })),
		submissions: results
			.filter((r) => r.campaign === c.id && r.item)
			.map((r) => ({
				leaf: r.item!, alias: r.labels.alias ?? '', kind: r.labels.kind === 'reuse' ? 'reuse' : 'proof', theorem: '', url: r.url ?? '', trial: t.number,
				submitted_at: r.submitted_at, verdict: r.state, verdict_at: r.verdict_at,
				...(r.labels.reuses ? { reuses: { theorem: r.labels.reuses, url: '', relation: r.labels.relation as 'same' | 'part' | undefined } } : {}),
			})),
	};
}

const earlierOf = (runs: RunRec[], leaf: string, n: number) => [...new Set(runs.filter((r) => r.leaf === leaf && r.trial < n).map((r) => r.trial))].sort((a, b) => a - b);

/** A trial campaign's own list from the gateway's tasks. */
export function campaignDetail(c: Campaign, live: Records, runs: RunRec[]): TrialDetail {
	const doc = docFromCampaign(c, live.results);
	const sum = campaignSum(c, live.tasks.tasks, live.results);
	const q = trialQueue(live.tasks, doc);
	const leaves = liveLeaves(q, c.id, doc.leaves.map((l) => l.alias));
	const reused = reusedIn(live.results, c.id);
	// a leaf's cap is shown while the trial goes on (a leaf still running or queued: prove2me-view.ts trialListHTML)
	const caps = sum.status === 'finished' ? new Map<string, number>() : leafCaps(sum.cap, c.id, live.tasks.tasks);
	const out: DetailLeaf[] = [];
	for (const item of c.items) {
		const alias = item.labels.alias ?? item.id;
		const l = leaves.find((x) => x.leaf === alias);
		if (!l) continue;
		const sub = live.results.find((r) => r.campaign === c.id && r.item === item.id && r.labels.kind === 'reuse');
		const reuse = reused.has(item.id) ? sub?.labels.reuses || 'a theorem already proved on prove2me' : undefined;
		out.push({
			id: item.id, alias, theorem: item.labels.theorem ?? '', title: item.title, url: item.url, role: item.role, earlier: earlierOf(runs, item.id, sum.number),
			summary: leafPlan(l.detail, [], reuse).summary, proved: l.proved, detail: l.detail, ...(reuse ? { reuse } : {}),
			...(caps.has(item.id) ? { cap: caps.get(item.id)! } : {}),
		});
	}
	// the trial's accepted submissions as the trials' rows and the headline count them (resultSub): by the trial they
	// name, so a leaf closed by reuse while the trial was prepared (its probe round's result) is the trial's too
	const rs = live.results.filter((r) => r.state === 'accepted' && r.item && trialOf(r.labels.trial ?? r.campaign)?.number === sum.number);
	return { sum, budget: c.labels.budget ?? '', text: c.text, leaves: out, accepted: rs.length, reused: rs.filter((r) => r.labels.kind === 'reuse').length };
}

/** A finished trial of the build's data (trial 6 on, v5 tasks) as its own list. */
export function builtDetail(p: Prove2me, h: History, n: number): TrialDetail | null {
	const tr = p.trials.find((t) => t.trial === n);
	const sum = h.trials.find((t) => !t.probe && t.number === n);
	if (!tr || !sum) return null;
	const ids: Record<string, string> = Object.fromEntries(p.leaves.map((l) => [l.theorem, l.id]));
	const reuseOf = Object.fromEntries(p.submissions.filter((s) => s.kind === 'reuse' && s.reuses && s.trial === n).map((s) => [s.theorem, s.reuses!.theorem]));
	const leaves = tr.leaves.filter((r) => r.tasks?.length).map((r): DetailLeaf => {
		const detail = leafDetail((r.tasks as StaticTask[]).map(fromStatic), (r.outlines ?? []) as Outline[]);
		const id = ids[r.theorem] ?? idFromURL(r.url);
		return {
			id, alias: r.leaf, theorem: r.theorem, title: r.title, url: r.url, role: r.group, earlier: r.earlier,
			summary: leafPlan(detail, [], reuseOf[r.theorem]).summary, proved: r.outcome === 'proved', detail,
		};
	});
	const subs = p.submissions.filter((s) => s.trial === n && s.verdict === 'accepted');
	return { sum, budget: tr.caps, text: tr.summary, leaves, accepted: subs.length, reused: subs.filter((s) => s.kind === 'reuse').length };
}

/** Every trial's own list from trial 6 on: the gateway's where it has the campaign, else the build's. */
export function trialDetails(built: TrialDetail[], live: Records | null, h: History): TrialDetail[] {
	if (!live) return built;
	const runs = allRuns(h, live);
	const camps = live.campaigns.filter((c) => liveCampaign(c) && !trialOf(c.id)!.probe && (c.started_at || c.status !== 'preparing'));
	const have = new Set(camps.map((c) => trialOf(c.id)!.number));
	return [...built.filter((d) => !have.has(d.sum.number)), ...camps.map((c) => campaignDetail(c, live, runs))].sort((a, b) => a.sum.number - b.sum.number);
}


/** The build's rows of the table of every task with tokens computed (the export's `tokens` hold the cache re-reads):
 * from each run's or task's own counts; a probe task's are not in the build (its round's sums are), so only the
 * gateway's row of it has them. */
export function builtTaskRows(p: Prove2me): TaskTableRow[] {
	const computed = new Map<string, number>();
	for (const tr of p.trials)
		for (const r of tr.leaves) {
			if (r.tasks?.length) {
				for (const x of r.tasks) if (x.prompt_tokens !== null && x.output_tokens !== null) computed.set(x.id, x.prompt_tokens - (x.cached_tokens ?? 0) + x.output_tokens);
			} else computed.set(`t${tr.trial}-${r.leaf}`, computedOf(r));
		}
	return p.tasks.map((r) => ({ ...r, tokens: computed.get(r.id) ?? null, tokens_with_cache: r.tokens }));
}

/** "Working on now": every trial that has not finished (preparing or running), oldest first (2026-11-20: trial 9
 * dropped out of it when trial 10 was posted, with six of its tasks still open). Each is the gateway's trial campaign as
 * a document (the gateway is the record), or the project's data document instead when it names that
 * trial (it alone has each outline's holes) or a newer one the gateway has no campaign of yet. With no trial open, the
 * newest trial as before (it has ended; the next trial's outline probes show under it). Without the campaigns, the
 * document alone; empty with neither. */
export function nowDocs(doc: CurrentDoc | null, live: Records | null): CurrentDoc[] {
	const num = (c: Campaign) => trialOf(c.id)!.number;
	const camps = (live?.campaigns ?? []).filter((c) => liveCampaign(c) && !trialOf(c.id)!.probe).sort((a, b) => num(a) - num(b));
	const newest = camps[camps.length - 1];
	if (!newest) return doc ? [doc] : [];
	const asDoc = (c: Campaign) => (doc && doc.trial.id === c.id ? doc : docFromCampaign(c, live!.results));
	const open = camps.filter((c) => c.status !== 'finished').map(asDoc);
	if (doc && doc.trial.number > num(newest) && doc.trial.status !== 'finished') open.push(doc);
	if (open.length) return open;
	return [doc && doc.trial.number >= num(newest) ? doc : asDoc(newest)];
}

/** A URL's JSON in the browser, within `ms`; throws on an HTTP error, a timeout or a body that is not JSON. */
export async function getJSON(url: string, ms = 8000): Promise<unknown> {
	const ctl = new AbortController();
	const timer = setTimeout(() => ctl.abort(), ms);
	try {
		const res = await fetch(url, { signal: ctl.signal, headers: { accept: 'application/json' } });
		if (!res.ok) throw new Error(String(res.status));
		return await res.json();
	} finally {
		clearTimeout(timer);
	}
}

/** The home page's and /science/'s numbers, live: the build's history with the gateway's records (only the tasks that
 * decide a leaf); null when the gateway does not answer (the page keeps the build's). */
export async function liveSummary(h: History, get: (url: string) => Promise<unknown> = getJSON): Promise<ScienceView | null> {
	const live = await fetchRecords(get, DECIDING_TASKS_URL);
	return live ? scienceView(h, live) : null;
}

// ---- every leaf: the scorecard and the list of every leaf tried, live like the rest

export type LeafRole = 'calibration' | 'open' | 'comparison';
export type LeafOutcome = 'accepted' | 'reused' | 'proved' | 'not_proved' | 'stopped' | 'not_scored';
/** One leaf over every run of it. */
export interface LeafRow {
	id: string;
	/** The ids the trials used, in the order they first appear. */
	aliases: string[];
	theorem: string;
	title: string;
	url: string;
	/** The roles of its runs; none for a leaf closed by reuse without a run. */
	roles: LeafRole[];
	trials: number[];
	/** The day it was first tried (its first run's trial start; a leaf closed by reuse, the day of that submission). */
	first: string | null;
	runs: number;
	provedRuns: number;
	/** The best of its runs: accepted by prove2me, closed by reuse, proved, not proved, stopped by us, not scored. */
	outcome: LeafOutcome;
	/** Output and prompt tokens of its runs; null for a leaf with no run (closed by reuse). */
	output: number | null;
	prompt: number | null;
	exact: boolean;
}
/** The scorecard's rows. Every leaf is in exactly one, so the rows add up to the All row: `open`, a leaf with a run in
 * the open group (a comparison run is a run of an open leaf); `calibration`, a leaf run only as a calibration leaf;
 * `reuse_only`, an open leaf closed by reuse that no trial ran. The headline's open leaves tried are the `open` and
 * `reuse_only` rows together. */
export type ScoreKey = 'calibration' | 'open' | 'reuse_only';
export interface ScoreRow {
	key: ScoreKey;
	leaves: number;
	/** Runs of the row's group (a run is a calibration run or an open one), and those that passed our own check. */
	runs: number;
	proved: number;
	/** The row's leaves with a submission that prove2me accepted (the open row's and the no-run row's together: the
	 * headline's). */
	accepted: number;
	/** Of `accepted`: the row's leaves closed by reuse. */
	reused: number;
	output: number;
	prompt: number;
	exact: boolean;
}
export interface LeavesView {
	leaves: LeafRow[];
	rows: ScoreRow[];
	/** The roles the list's leaves have, for its filter. */
	roles: LeafRole[];
	/** Open leaves that were also run as comparison leaves (their runs count in the open row). */
	comparison: number;
	/** The outline probe rounds: their leaves and tokens (no runs, in no row); null with none. */
	probes: { leaves: number; output: number; prompt: number; exact: boolean } | null;
	/** The rows together. */
	all: Omit<ScoreRow, 'key'>;
	/** Runs cut short by a fault on our side, or stopped by us because of one. */
	notScored: number;
}

const ROLES: LeafRole[] = ['calibration', 'open', 'comparison'];
const SCORE: ScoreKey[] = ['calibration', 'open', 'reuse_only'];

/** Every leaf tried, from the build's history alone (`live` null) or with the gateway's records: trials 1 to 5 (and any
 * later trial the gateway has no campaign of) from the build, trial 6 on from the gateway. The leaves keep the order
 * they were first tried in; leaves closed by reuse (no run) come last. The scorecard counts open leaves as the headline
 * does (scienceView: `openTried`, `openAccepted`: its open and no-run rows together). */
export function leavesView(h: History, live: Records | null): LeavesView {
	const v = scienceView(h, live);
	const runs = live ? allRuns(h, live) : h.runs;
	const info: Record<string, LeafInfo> = { ...h.leafInfo };
	for (const c of live?.campaigns ?? []) for (const i of c.items) if (leafID.test(i.id)) info[i.id] ??= { theorem: i.labels.theorem ?? '', title: i.title, url: i.url };
	const accepted = v.submissions.filter((s) => s.verdict === 'accepted');
	const proofLeaves = new Set(accepted.filter((s) => s.kind !== 'reuse').map((s) => s.leaf));
	const reuses = accepted.filter((s) => s.kind === 'reuse');
	const reuseLeaves = new Set(reuses.map((s) => s.leaf));
	const ids = [...new Set([...runs.map((r) => r.leaf), ...reuses.map((s) => s.leaf)])];
	const keyOf = new Map<string, ScoreKey>();
	const leaves = ids.map((id): LeafRow => {
		const rs = runs.filter((r) => r.leaf === id);
		const reuse = reuses.find((s) => s.leaf === id);
		const i = info[id] ?? reuse ?? { theorem: id, title: '', url: '' };
		const outcome: LeafOutcome = proofLeaves.has(id)
			? 'accepted'
			: reuse
				? 'reused'
				: rs.some((r) => r.proved)
					? 'proved'
					: rs.some((r) => r.scored)
						? 'not_proved'
						: rs.some((r) => r.stopped)
							? 'stopped'
							: 'not_scored';
		const roles = new Set<LeafRole>(rs.map((r) => r.role));
		keyOf.set(id, rs.some((r) => r.group === 'open') ? 'open' : rs.length ? 'calibration' : 'reuse_only');
		const dates = rs.map((r) => r.date).filter((d): d is string => !!d);
		return {
			id, aliases: [...new Set([...rs.map((r) => r.alias), reuse?.alias ?? ''].filter(Boolean))], theorem: i.theorem, title: i.title, url: i.url,
			roles: ROLES.filter((r) => roles.has(r)), trials: [...new Set(rs.map((r) => r.trial))].sort((a, b) => a - b),
			first: dates.length ? dates.sort()[0] : reuse ? reuse.submitted_at.slice(0, 10) : null,
			runs: rs.length, provedRuns: rs.filter((r) => r.proved).length, outcome,
			output: rs.length ? sum(rs, (r) => r.output) : null, prompt: rs.length ? sum(rs, (r) => r.prompt) : null, exact: rs.every((r) => r.exact),
		};
	});
	const rows = SCORE.map((key): ScoreRow => {
		const mine = leaves.filter((l) => keyOf.get(l.id) === key);
		const rs = key === 'reuse_only' ? [] : runs.filter((r) => r.group === key);
		return {
			key, leaves: mine.length, runs: rs.length, proved: rs.filter((r) => r.proved).length,
			accepted: mine.filter((l) => proofLeaves.has(l.id) || reuseLeaves.has(l.id)).length, reused: mine.filter((l) => reuseLeaves.has(l.id)).length,
			output: sum(rs, (r) => r.output), prompt: sum(rs, (r) => r.prompt), exact: rs.every((r) => r.exact),
		};
	}).filter((r) => r.leaves > 0 || r.runs > 0);
	const probeTrials = v.trials.filter((t) => t.probe);
	const keep = live ? keepBuilt(h, live) : () => true;
	const probeIds = new Set([
		...Object.entries(h.probeLeaves).filter(([label]) => keep(label, Number(label.slice(0, -1)))).flatMap(([, ids]) => ids),
		...(live?.campaigns ?? []).filter((c) => liveCampaign(c)?.probe).flatMap((c) => c.items.map((i) => i.id)),
	]);
	const probes = probeTrials.length
		? { leaves: probeIds.size, output: sum(probeTrials, (t) => t.output), prompt: sum(probeTrials, (t) => t.prompt), exact: probeTrials.every((t) => t.exact) }
		: null;
	const total = (f: (r: ScoreRow) => number) => sum(rows, f);
	return {
		leaves,
		rows,
		roles: ROLES.filter((r) => leaves.some((l) => l.roles.includes(r))),
		comparison: leaves.filter((l) => keyOf.get(l.id) === 'open' && l.roles.includes('comparison')).length,
		probes,
		all: {
			leaves: total((r) => r.leaves), runs: total((r) => r.runs), proved: total((r) => r.proved), accepted: total((r) => r.accepted), reused: total((r) => r.reused),
			output: total((r) => r.output), prompt: total((r) => r.prompt), exact: rows.every((r) => r.exact),
		},
		notScored: runs.filter((r) => !r.scored).length,
	};
}
