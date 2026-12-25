// The status block at the top of /science/prove2me/: where the work stands now, from the gateway's public records.
//
//  - the queue: every prove2me task running or waiting now, whatever trial it belongs to (2026-11-19: a new trial
//    can start while the last one still has tasks), as one bar in parts per trial, from GET /v1/tasks?project=prove2me;
//  - one table row per open trial (a trial or probe-round campaign that is running or being prepared, or a trial label with
//    open tasks and no campaign yet): its tasks by state (proved, ended otherwise, stopped, running, waiting) and, for a
//    trial, its leaves proved (a run that proved its leaf, as the trials table counts it), from the campaigns and tasks;
//  - a bench (a task label bench-<name>, e.g. bench-v13; no campaign) is shown as a trial is while it has open tasks:
//    a part of the queue, a line, named "Bench v13" (since 2026-11-23: a bench is shown as a trial is). It
//    replays leaves of earlier trials, so its runs count in no proof, leaf or submission number;
//  - the numbers: the network's nodes online and GPU slots busy (GET /v1/stats `nodes`: the whole network, not only
//    prove2me) and the proofs submitted and accepted (GET /v1/projects/prove2me/results).
//
// There is no fixed total of work (a trial's leaves are chosen when it is prepared, and a leaf's tasks grow with its
// outlines), so the block shows counts, never a percentage of a whole. Pure functions; the page draws them.
//
// SPDX-License-Identifier: Apache-2.0
import { esc, html, join, type Html } from './html';
import { isLiveTrial, type PublicTask } from './prove2me-current';
import { campaignRuns, trialOf, type Campaign, type History, type Records } from './prove2me-records';
import { capOf, capWords, type LeafCap } from './prove2me-caps';

/** The network's nodes now, as GET /v1/stats gives them. */
export interface Nodes {
	online: number;
	busy: number;
	slots: number;
	updated: string;
}

/** A trial's tasks by state, in this order. */
export const BAR_PARTS = ['proved', 'ended', 'stopped', 'running', 'queued'] as const;
export type BarPart = (typeof BAR_PARTS)[number];
/** The table's column heads. */
export const BAR_HEAD: Record<BarPart, string> = { proved: 'Proved', ended: 'Ended otherwise', stopped: 'Stopped', running: 'In progress', queued: 'Waiting' };
export type Counts = Record<BarPart, number> & { total: number };

/** One open trial: its campaign's facts, its tasks by state and (a trial, not a probe round) its leaves. */
export interface OpenTrial {
	label: string;
	number: number;
	probe: boolean;
	status: 'preparing' | 'running';
	scaffold: string;
	start: string | null;
	counts: Counts;
	/** Leaves proved by a run, of those it tries (leaves closed by reuse left out); null for a probe round or a trial
	 * with no campaign yet. */
	leaves: { proved: number; of: number } | null;
	/** A bench (label bench-<name>): shown as a trial, counted in no result. */
	bench: boolean;
	/** The cap per leaf the trial's record states (prove2me-caps.ts); null or absent: none stated there. */
	cap?: LeafCap | null;
}

/** A bench's label on a task: bench-<name> (bench-v13, bench-v12b); never a trial's t<N>. */
export const BENCH_LABEL = /^bench-[A-Za-z0-9._-]+$/;
export const isBench = (label: string | undefined) => BENCH_LABEL.test(label ?? '');
/** A bench's name: "Bench v13". */
export const benchName = (label: string) => `Bench ${label.replace(/^bench-/, '')}`;

export interface StatusView {
	/** live: the browser's, from the gateway now; build: the records the site's build fetched, else the build's history
	 * alone (no queue). */
	source: 'build' | 'live';
	/** The newest time of the data shown (ISO). */
	updated: string;
	/** Every open trial, oldest first; empty when none is open. */
	trials: OpenTrial[];
	/** The newest trial that has ended, when no trial is open. */
	lastEnded: { number: number; end: string | null } | null;
	/** The whole queue now: tasks running and waiting per open trial or bench (every one with any), oldest trial first,
	 * the benches after; null without the gateway's task list. */
	queue: { label: string; running: number; queued: number }[] | null;
	/** `accepted`: the model's proofs prove2me accepted (reuses left out, as on the rest of the page). */
	submissions: { submitted: number; accepted: number; pending: number };
	nodes: Nodes | null;
}

const isNum = (n: unknown): n is number => typeof n === 'number' && Number.isFinite(n) && n >= 0;

/** GET /v1/stats's nodes, or null when the answer is not what it should be. */
export function parseNodes(d: unknown): Nodes | null {
	const v = d as { nodes?: { online?: unknown; busy?: unknown; slots?: unknown }; updated?: unknown };
	const n = v?.nodes;
	if (!n || ![n.online, n.busy, n.slots].every(isNum)) return null;
	if (typeof v.updated !== 'string' || Number.isNaN(Date.parse(v.updated))) return null;
	return { online: n.online as number, busy: Math.min(n.busy as number, n.slots as number), slots: n.slots as number, updated: v.updated };
}

/** A task's state as the block counts it. */
export function barPart(t: Pick<PublicTask, 'state' | 'outcome'>): BarPart {
	if (t.state === 'queued') return 'queued';
	if (t.state === 'leased') return 'running';
	if (t.state === 'done') return t.outcome === 'proved' ? 'proved' : 'ended';
	return 'stopped'; // failed or cancelled
}

const isOpen = (t: PublicTask) => t.state === 'queued' || t.state === 'leased';
/** Trials in order: by number, a probe round before the trial it chose leaves for; the benches after, by label. */
const order = (a: OpenTrial, b: OpenTrial) =>
	Number(a.bench) - Number(b.bench) || (a.bench ? a.label.localeCompare(b.label) : a.number - b.number || Number(b.probe) - Number(a.probe));

function countsOf(tasks: PublicTask[]): Counts {
	const c = { proved: 0, ended: 0, stopped: 0, running: 0, queued: 0, total: tasks.length };
	for (const t of tasks) c[barPart(t)]++;
	return c;
}

/** The block from the gateway's records (campaigns, results, tasks) and its nodes; either may be missing. Without the
 * records, the trials and submissions stay `fallback`'s (the build's). Null with neither: the page keeps what it shows. */
export function statusView(live: Records | null, nodes: Nodes | null, fallback: StatusView | null = null): StatusView | null {
	if (!live && !nodes) return null;
	const updated = [live?.updated, nodes?.updated].filter((x): x is string => !!x).sort().at(-1)!;
	if (!live) {
		const none: StatusView = { source: 'build', updated, trials: [], lastEnded: null, queue: null, submissions: { submitted: 0, accepted: 0, pending: 0 }, nodes: null };
		return { ...(fallback ?? none), nodes };
	}
	const tasks = live.tasks.tasks.filter((t) => isLiveTrial(t.labels.trial)); // a test's tasks are no trial's
	const benchTasks = new Map<string, PublicTask[]>();
	for (const t of live.tasks.tasks) if (isBench(t.labels.trial)) benchTasks.set(t.labels.trial, [...(benchTasks.get(t.labels.trial) ?? []), t]);
	const byTrial = new Map<string, PublicTask[]>();
	for (const t of tasks) byTrial.set(t.labels.trial, [...(byTrial.get(t.labels.trial) ?? []), t]);
	const camps = new Map(live.campaigns.filter((c) => isLiveTrial(c.id)).map((c) => [c.id, c]));
	// open: a campaign running or being prepared, or a label with open tasks (its campaign finished, or none yet)
	const labels = new Set([...camps.values()].filter((c) => c.status !== 'finished').map((c) => c.id));
	for (const t of tasks) if (isOpen(t)) labels.add(t.labels.trial);
	const trials: OpenTrial[] = [...labels]
		.map((label) => {
			const n = trialOf(label)!;
			const c: Campaign | undefined = camps.get(label);
			let leaves: OpenTrial['leaves'] = null;
			if (c && !n.probe) {
				const reused = new Set(live.results.filter((r) => r.campaign === c.id && r.labels.kind === 'reuse' && r.item).map((r) => r.item));
				leaves = { proved: campaignRuns(c, tasks, live.results).filter((r) => r.proved).length, of: c.items.filter((i) => !reused.has(i.id)).length };
			}
			return {
				label, number: n.number, probe: n.probe, status: c?.status === 'preparing' ? 'preparing' : 'running', scaffold: c?.labels.scaffold ?? '',
				start: c?.started_at ?? null, counts: countsOf(byTrial.get(label) ?? []), leaves, bench: false, cap: c && !n.probe ? capOf(c.text) : null,
			} as OpenTrial;
		});
	// a bench with open tasks, as a trial is shown: its scaffold from its tasks, its start their first start, no leaves
	for (const [label, ts] of benchTasks)
		if (ts.some(isOpen))
			trials.push({
				label, number: 0, probe: false, status: 'running', scaffold: ts.find((x) => x.labels.scaffold)?.labels.scaffold ?? '',
				start: ts.map((x) => x.started_at).filter((x): x is string => !!x).sort()[0] ?? null, counts: countsOf(ts), leaves: null, bench: true,
			});
	trials.sort(order);
	const queue = trials.map((t) => ({ label: t.label, running: t.counts.running, queued: t.counts.queued })).filter((q) => q.running + q.queued > 0);
	const ended = trials.length
		? null
		: [...camps.values()].filter((c) => !trialOf(c.id)!.probe && c.status === 'finished').sort((a, b) => trialOf(b.id)!.number - trialOf(a.id)!.number)[0];
	const rs = live.results; // a bench submits nothing
	return {
		source: 'live',
		updated,
		trials,
		lastEnded: ended ? { number: trialOf(ended.id)!.number, end: ended.ended_at } : null,
		queue,
		submissions: { submitted: rs.length, accepted: rs.filter((r) => r.state === 'accepted' && r.labels.kind !== 'reuse').length, pending: rs.filter((r) => r.state === 'pending').length },
		nodes,
	};
}

/** The build's copy (no JavaScript, or before the gateway answers): its trial and submissions, no queue and no nodes. */
export function builtStatus(h: History): StatusView {
	const c = h.current;
	const last = h.trials.filter((t) => !t.probe && t.status === 'finished').sort((a, b) => b.number - a.number)[0];
	const subs = h.submissions;
	const none = { proved: 0, ended: 0, stopped: 0, running: 0, queued: 0, total: 0 };
	return {
		source: 'build',
		updated: h.generated_at,
		trials: c ? [{ label: `t${c.number}`, number: c.number, probe: false, status: c.status, scaffold: c.scaffold, start: c.start, counts: none, leaves: null, bench: false }] : [],
		lastEnded: c || !last ? null : { number: last.number, end: last.end },
		queue: null,
		submissions: { submitted: subs.length, accepted: subs.filter((s) => s.verdict === 'accepted' && s.kind !== 'reuse').length, pending: subs.filter((s) => s.verdict === 'pending').length },
		nodes: null,
	};
}

const months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const shortDay = (iso: string) => {
	const d = new Date(iso.length === 10 ? `${iso}T00:00:00Z` : iso);
	return `${d.getUTCDate()} ${months[d.getUTCMonth()]}`;
};
const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;
const and = (xs: string[]) => (xs.length < 2 ? xs.join('') : `${xs.slice(0, -1).join(', ')} and ${xs.at(-1)}`);

/** A trial's name: "Trial 9", "Outline probes for trial 10", or a bench's, "Bench v13". */
export const trialName = (t: { number: number; probe: boolean; bench?: boolean; label?: string }) =>
	t.bench ? benchName(t.label ?? '') : t.probe ? `Outline probes for trial ${t.number}` : `Trial ${t.number}`;
/** The short name a queue part carries: "Trial 9", "Probes 10", "Bench v13". */
export const shortName = (label: string) => {
	const t = trialOf(label);
	return t ? (t.probe ? `Probes ${t.number}` : `Trial ${t.number}`) : isBench(label) ? benchName(label) : label;
};
const facts = (t: OpenTrial) => [t.scaffold ? `scaffold ${t.scaffold}` : '', t.start ? `since ${shortDay(t.start)}` : ''].filter(Boolean).join(', ');

/** The head line: every open trial, and its scaffold. Trials on one scaffold name it once ("Trials 53 and 54 are
 * running on scaffold v28"); else each names its own. */
function headText(v: StatusView): string {
	if (!v.trials.length) {
		const e = v.lastEnded;
		return e ? `No trial is running. Trial ${e.number} ended${e.end ? ` on ${shortDay(e.end)}` : ''}.` : 'No trial is running.';
	}
	const part = (ts: OpenTrial[], verb: [string, string]) => {
		if (!ts.length) return '';
		if (ts.length === 1) {
			const f = facts(ts[0]);
			return `${trialName(ts[0])} ${ts[0].probe ? verb[1] : verb[0]}${f ? `, ${f}` : ''}`;
		}
		const shared = ts.every((t) => t.scaffold && t.scaffold === ts[0].scaffold) ? ts[0].scaffold : '';
		const own = (t: OpenTrial) => (!shared && t.scaffold ? ` (scaffold ${t.scaffold})` : '');
		// "Trials 8 (scaffold v9) and 9 (scaffold v10)" when every one is a trial
		const plain = ts.every((t) => !t.probe && !t.bench)
			? `Trials ${and(ts.map((t) => `${t.number}${own(t)}`))}`
			: and(ts.map((t) => `${trialName(t)}${own(t)}`).map((n, i) => (i ? n.replace(/^(Trial|Outline|Bench)/, (w) => w.toLowerCase()) : n)));
		return `${plain} ${verb[1]}${shared ? ` on scaffold ${shared}` : ''}`;
	};
	const running = part(v.trials.filter((t) => t.status === 'running'), ['is running', 'are running']);
	const preparing = part(v.trials.filter((t) => t.status === 'preparing'), ['is being prepared', 'are being prepared']);
	return [running, preparing].filter(Boolean).join('; ') + '.';
}

/** The open trials' cap per leaf in one sentence, each in the unit its record states it in (output tokens, or
 * GPU-hours for a trial capped in those; never converted): "Each leaf may use up to 360,000 output tokens (450,000 for
 * a moderate-hard or hard one)."; trials with different caps each name theirs. '' when no open trial's record states one. */
export function capLine(v: StatusView): string {
	const by = new Map<string, number[]>();
	for (const t of v.trials) {
		const w = t.probe || t.bench ? '' : capWords(t.cap ?? null);
		if (w) by.set(w, [...(by.get(w) ?? []), t.number]);
	}
	if (!by.size) return '';
	if (by.size === 1) return `Each leaf may use up to ${[...by.keys()][0]}.`;
	return `Each leaf may use up to ${[...by].map(([w, ns]) => `${w} in ${ns.length > 1 ? 'trials' : 'trial'} ${and(ns.map(String))}`).join('; ')}.`;
}

/** The open trials as a table's rows (the tbody's children): each one's leaves proved and its tasks by state. Empty
 * without the records (no task counts). */
export function statusRows(v: StatusView): Html {
	if (v.queue === null) return html``;
	const num = (key: string, label: string, n: number | string) => html`<td class="num" data-label="${label}" data-cell="${key}">${n}</td>`;
	return join(
		v.trials.map((t) => {
			const c = t.counts;
			return html`<tr data-trial="${t.label}"><th scope="row">${trialName(t)}</th>${num('leaves', 'Leaves proved', t.leaves ? `${t.leaves.proved} of ${t.leaves.of}` : '–')}${num('tasks', 'Tasks', c.total)}${BAR_PARTS.map((p) => num(p, BAR_HEAD[p], c[p]))}</tr>`;
		}),
	);
}
export const statusHeadHTML = () =>
	`<tr><th scope="col">Trial</th><th scope="col" class="num">Leaves proved</th><th scope="col" class="num">Tasks</th>` +
	BAR_PARTS.map((p) => `<th scope="col" class="num">${BAR_HEAD[p]}</th>`).join('') +
	`</tr>`;

/** Under the counts, while a task is in progress: why that count is not the GPU slots busy now. */
export const IN_PROGRESS_NOTE =
	'A task in progress alternates between the model on a GPU and a Lean check on our servers, so more tasks can be in progress than GPU slots are busy.';

/** The block's texts: the head line, the cap per leaf, the queue in words (the bar's text equivalent), what
 * "in progress" means while a task is, the numbers and the time. The open trials' own counts are a table (statusRowsHTML). */
export function statusTexts(v: StatusView, now: Date = new Date()) {
	const q = v.queue;
	const running = q ? q.reduce((a, x) => a + x.running, 0) : 0;
	const queued = q ? q.reduce((a, x) => a + x.queued, 0) : 0;
	const queue = !q
		? ''
		: running + queued === 0
			? 'Nothing in the queue now.'
			: `${plural(running + queued, 'task')} in the queue: ${running} in progress, ${queued} waiting` +
				(q.length > 1 ? ` (${q.map((x) => `${shortName(x.label)}: ${x.running} in progress, ${x.queued} waiting`).join('; ')})` : '') + '.';
	// "in progress", not "running": a runner has claimed the task, which is on a GPU only while the model writes
	const progress = running > 0 ? IN_PROGRESS_NOTE : '';
	const age = (now.getTime() - Date.parse(v.updated)) / 60000;
	const hm = `${v.updated.slice(11, 16)} UTC`;
	const asOf =
		v.queue === null
			? `As of the site’s last build, ${shortDay(v.updated)}, ${hm}.`
			: `As of the gateway’s records at the site’s last build, ${shortDay(v.updated)}, ${hm}.`;
	const updated =
		v.source === 'build'
			? v.nodes
				? `Trials and proofs as of the site’s last build, ${shortDay(v.updated)}, ${hm}; nodes live from the gateway, updated ${v.nodes.updated.slice(11, 16)} UTC.`
				: `${asOf} The page refreshes it every minute when it can reach the gateway.`
			: age > 10
				? `Updated ${shortDay(v.updated)}, ${hm}; the gateway has not answered since.`
				: `Live from the gateway, updated ${hm}. It refreshes every minute.`;
	const s = v.submissions;
	const nums: Record<string, string> = {
		nodes: v.nodes ? String(v.nodes.online) : '',
		slots: v.nodes ? `${v.nodes.busy} of ${v.nodes.slots}` : '',
		accepted: `${s.accepted} of ${s.submitted}`,
	};
	return { head: headText(v), cap: capLine(v), queue, progress, updated, nums };
}

/** The queue bar's parts (the bar's children) and their names under it: a part per trial or bench, its running tasks
 * then its waiting ones, the parts alternating in tone. Empty with nothing in the queue. */
export function queueBarHTML(v: StatusView): { bar: string; labels: string } {
	const q = (v.queue ?? []).filter((x) => x.running + x.queued > 0);
	const bar = q
		.map((x, i) => {
			const segs = (['running', 'queued'] as const)
				.filter((k) => x[k] > 0)
				.map((k) => `<span class="seg q-${k}" data-part="${k}" style="flex-grow: ${x[k]}"></span>`)
				.join('');
			return `<span class="grp grp-${i % 2}" data-trial="${esc(x.label)}" style="flex-grow: ${x.running + x.queued}">${segs}</span>`;
		})
		.join('');
	const labels = q.map((x) => `<span data-trial="${esc(x.label)}" style="flex-grow: ${x.running + x.queued}">${esc(`${shortName(x.label)} · ${x.running + x.queued}`)}</span>`).join('');
	return { bar, labels };
}
