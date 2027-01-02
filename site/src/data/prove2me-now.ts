// "Working on now" on /science/prove2me/: what runs or waits now, a block each (since
// 2026-11-23, a trial or a bench): every trial that has not finished (prove2me-records.ts nowDocs), then every bench with
// open tasks (prove2me-status.ts isBench; no campaign, its tasks name it), shown as a trial is.
//
// On the prove2me page (compact) a block is a group that folds: its head with the tasks running and waiting, and a table
// of its leaves in the cells of a trial's own list (prove2me-view.ts trialListHTML): Leaf, Theorem, Now, Holes solved,
// Output tokens. The record page keeps the rows that open, described next.
//
// A block names the trial or bench, its start and scaffold, then one row per leaf (2026-11-28: the block had grown to
// every outline, hole and task of every leaf at once): the leaf, a short title, its line in words, holes solved of its
// newest outline's and the output tokens its tasks wrote so far, against the leaf's cap where the records give one
// (the trial's cap for the leaf's class: prove2me-caps.ts). The row opens to the rest: role, earlier trials, tokens, submissions, the
// theorem's link, the outlines with every hole, and the task table. One HTML renderer for the build (from the records
// the build fetched) and the browser (live, every minute), so the two never say different things. Every value is
// escaped.
//
// SPDX-License-Identifier: Apache-2.0
import { esc } from './html';
import { tokCount } from './prove2me-trials';
import { day, submissionText, theoremURL, trialQueue, type CurrentDoc, type TasksView } from './prove2me-current';
import { leafTokensText, liveLeaves, taskTableHTML, type LiveLeaf } from './prove2me-live';
import { OVER_CAP_NOTE, holesDone, leafNumsHTML, leafPlan, leafPlanHTML, type LeafPlan } from './prove2me-outlines';
import { capOf, leafCaps } from './prove2me-caps';
import { texText } from './tex-text';
import { lazyHTML, leafIdHTML, thmCellHTML } from './prove2me-view';
import { nowDocs, type Records } from './prove2me-records';
import { benchName, isBench } from './prove2me-status';

const andList = (xs: string[]) => (xs.length <= 1 ? xs.join('') : `${xs.slice(0, -1).join(', ')} and ${xs.at(-1)}`);
const roleLabel: Record<string, string> = { calibration: 'Calibration', open: 'Open', comparison: 'Comparison' };

/** The bench documents: one per bench with tasks running or waiting (with `all`, every bench the tasks name, a bench
 * with none left "finished"), its leaves in the order its tasks were made, each leaf's theorem and page from the
 * campaign that listed it. */
export function benchDocs(live: Records, all = false): CurrentDoc[] {
	const byBench = new Map<string, Records['tasks']['tasks']>();
	for (const t of [...live.tasks.tasks].sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id)))
		if (isBench(t.labels.trial)) byBench.set(t.labels.trial, [...(byBench.get(t.labels.trial) ?? []), t]);
	const items = new Map(live.campaigns.flatMap((c) => c.items.map((i) => [i.id, i] as const)));
	return [...byBench]
		.filter(([, ts]) => all || ts.some((t) => t.state === 'queued' || t.state === 'leased'))
		.sort(([a], [b]) => a.localeCompare(b))
		.map(([id, ts]) => {
			const starts = ts.map((t) => t.started_at).filter((s): s is string => !!s).sort();
			const leaves = [...new Map(ts.filter((t) => t.labels.leaf).map((t) => [t.labels.leaf, t])).values()].map((t) => {
				const i = items.get(t.labels.leaf);
				return {
					id: t.labels.leaf, alias: t.labels.alias || t.labels.leaf, role: (t.labels.group === 'calibration' ? 'calibration' : 'open') as 'open',
					theorem: i?.labels.theorem ?? '', url: i?.url ?? '',
				};
			});
			return {
				schema: 'bench',
				project: 'prove2me',
				updated_at: live.updated,
				trial: {
					id, number: 0, scaffold: ts.find((t) => t.labels.scaffold)?.labels.scaffold ?? '', start: starts[0]?.slice(0, 10) ?? null,
					status: ts.some((t) => t.state === 'queued' || t.state === 'leased') ? 'running' : 'finished', description: '', budget: '',
				},
				leaves,
				submissions: [],
			} as CurrentDoc;
		});
}

/** Every block of "Working on now": the trials (nowDocs), then the open benches. */
export const nowAll = (doc: CurrentDoc | null, live: Records | null) => [...nowDocs(doc, live), ...(live ? benchDocs(live) : [])];

export const isBenchDoc = (d: CurrentDoc) => d.schema === 'bench';

/** "Working on now"'s lines a block at most on the prove2me page (compact) until a reader asks for the rest, so the
 * page does not grow with a campaign. */
export const NOW_CAP = 8;

/** A block's head line. */
export function nowHead(d: CurrentDoc): string {
	const t = d.trial;
	if (isBenchDoc(d)) return `${benchName(t.id)}${t.start ? `, since ${day(t.start)}` : ''} · scaffold ${t.scaffold}`;
	// a trial's scaffold is named once, in the status block and the trials' list
	return t.status === 'preparing' ? `Trial ${t.number} is being prepared` : t.status === 'finished' ? `Trial ${t.number} has ended` : `Trial ${t.number}${t.start ? `, since ${day(t.start)}` : ''}`;
}

export interface NowCtx {
	/** The build's theorem pages by theorem (a leaf the document lists without one). */
	theorems?: Record<string, string>;
	/** The trials before `n` that ran a leaf (every trial for a bench: `n` is Infinity). */
	earlier?: (leaf: string, n: number) => number[];
	/** The build's reuses: theorem -> the proved theorem its one-line proof imports. */
	reuses?: Record<string, string>;
	/** prove2me's title of a leaf by its id (the campaigns' items and the build's leaves), for the row's short title. */
	titles?: Record<string, string>;
	/** One line per leaf (the prove2me page, 2026-11-29): its id linking to its own page (prove2me-leaf.ts), its title,
	 * its state and output tokens, nothing under it: the leaf's page has its outlines, holes and tasks. */
	compact?: boolean;
	/** The trial whose proof of a leaf prove2me accepted, by leaf id: a bench's line for such a leaf says so. */
	accepted?: Record<string, number>;
	/** Whether a leaf's outlines and task table are drawn in its row (by the trial's id and the leaf's alias); without
	 * it every row's are. The page draws them for the rows that are open only (2026-11-28), the rest when opened
	 * (nowLeafPartsHTML); the record page draws them all. */
	full?: (trial: string, alias: string) => boolean;
	/** In the browser, with compact: a block's leaves past NOW_CAP can be shown in place, and whether they are for the
	 * block of this trial's id. The link to the rest is then a button that shows or hides them. Without it (the build)
	 * the rest is a link. */
	rest?: (trial: string) => boolean;
	/** In the browser, with compact: whether a reader opened or closed the block of this trial's id (undefined: not
	 * touched, so the block is open when it has a task running, or when no block has one). */
	open?: (trial: string) => boolean | undefined;
}

/** The compact table's columns (its head, and each cell's name on a phone, where a row is stacked). */
export const NOW_COLS = ['Leaf', 'Theorem', 'Now', 'Holes solved', 'Output tokens'] as const;

/** A block's tasks running and waiting, for its head: "10 tasks running, 4 waiting". */
export function nowCount(doc: CurrentDoc, tasks: TasksView): { running: number; waiting: number; text: string } {
	const own = tasks.tasks.filter((t) => t.labels.trial === doc.trial.id);
	const running = own.filter((t) => t.state === 'leased').length, waiting = own.filter((t) => t.state === 'queued').length;
	const text = running
		? `${running} ${running === 1 ? 'task' : 'tasks'} running${waiting ? `, ${waiting} waiting` : ''}`
		: waiting
			? `${waiting} ${waiting === 1 ? 'task' : 'tasks'} waiting`
			: 'no task running or waiting';
	return { running, waiting, text };
}

/** A leaf's output tokens for its cell of the compact table, as leafTokensHTML says them (prove2me-outlines.ts: the
 * same hooks, text and bar), with the words the column's head already says kept for a screen reader and a phone, where
 * a row is stacked: "388,000 of 450,000", "388,000". */
function tokensCellHTML(output: number, cap: number | null, going: boolean): string {
	if (cap === null) return `<span data-now-output="${output}">${esc(tokCount(output))}<span class="u"> output tokens${going ? ' so far' : ''}</span></span>`;
	const over = output > cap;
	const pct = Math.min(100, Math.round((100 * output) / cap));
	return (
		`<span class="now-cap" data-now-output="${output}" data-now-cap="${cap}"${over ? ' data-over' : ''}>${esc(tokCount(output))} ` +
		`<span class="of">of ${esc(tokCount(cap))}<span class="u"> output tokens</span></span>${over ? '<span class="over" aria-hidden="true">*</span><span class="u"> (above its cap)</span>' : ''}` +
		`<span class="cap-bar" aria-hidden="true"><i style="width: ${pct}%"></i></span></span>`
	);
}

/** A leaf's short title for its row: prove2me's title in plain text, cut to `max` characters; else its Lean name. */
export function shortTitle(title: string | undefined, theorem: string, max = 70): string {
	const t = texText(title ?? '').replace(/\s+/g, ' ').trim() || theorem;
	return t.length > max ? `${t.slice(0, max - 1).trimEnd()}…` : t;
}

/** A leaf's outlines and holes (leafPlan): closed by reuse, the theorem its accepted proof imports (the document's,
 * else the build's). */
function planOf(doc: CurrentDoc, l: CurrentDoc['leaves'][number] | undefined, live: LiveLeaf | undefined, ctx: NowCtx): LeafPlan | null {
	if (!live) return null;
	const theorem = l?.theorem || live.theorem || '';
	const reuseSub = doc.submissions.find((s) => s.leaf === l?.id && s.kind === 'reuse');
	const reuse = reuseSub ? reuseSub.reuses?.theorem ?? ctx.reuses?.[theorem] ?? 'a theorem already proved on prove2me' : undefined;
	return leafPlan(live.detail, l?.outlines ?? [], reuse);
}

/** What a leaf's row opens to besides its line: the outlines with every hole, and the task table. */
const partsHTML = (alias: string, plan: LeafPlan, live: LiveLeaf) => leafPlanHTML(alias, plan) + taskTableHTML(alias, live.detail, 'Every task');

/** The leaves of a block with their tasks (liveLeaves over the block's trial). */
const liveOf = (doc: CurrentDoc, tasks: TasksView) => liveLeaves(trialQueue(tasks, doc), doc.trial.id, doc.leaves.map((l) => l.alias));

function leafHTML(doc: CurrentDoc, l: CurrentDoc['leaves'][number] | undefined, live: LiveLeaf | undefined, ctx: NowCtx, taken: Set<string>, cap: number | null = null): string {
	const bench = isBenchDoc(doc);
	const alias = l?.alias ?? live!.leaf;
	const id = (x: string) => (taken.has(x) ? '' : (taken.add(x), ` id="${esc(x)}"`));
	const state = live?.state ?? 'planned';
	const leafID = l?.id ?? alias;
	const theorem = l?.theorem || live?.theorem || '';
	const url = l?.url || ctx.theorems?.[theorem] || '';
	const role = l?.role ?? (live?.group === 'calibration' ? 'calibration' : 'open');
	const earlier = l?.id ? (ctx.earlier?.(l.id, bench ? Infinity : doc.trial.number) ?? []) : [];
	const meta = [`<span>${esc(roleLabel[role] ?? 'Open')} leaf</span>`];
	if (earlier.length) meta.push(`<span>tried before in trial${earlier.length > 1 ? 's' : ''} ${esc(andList(earlier.map(String)))}</span>`);
	const d = live?.detail;
	if (d && (d.total > 0 || d.computed > 0))
		meta.push(`<span data-tokens="${d.total}" data-computed="${d.computed}" data-exact="${d.exact}">${esc(leafTokensText(d, state === 'running' || state === 'queued'))}</span>`);
	for (const s of doc.submissions.filter((s) => s.leaf === l?.id))
		meta.push(`<span data-submission="${esc(s.verdict)}">${esc(`${submissionText(s)} (${day(s.verdict_at ?? s.submitted_at, false)})`)}</span>`);
	const plan = planOf(doc, l, live, ctx);
	const words = state === 'planned' || !plan ? 'Not started yet' : plan.summary;
	const nums = leafNumsHTML(plan, d, state === 'running' || state === 'queued', cap);
	const title = shortTitle(ctx.titles?.[leafID], theorem || leafID);
	if (ctx.compact) {
		// a row of the block's table, in the cells of a trial's list: the id (linking to the leaf's page) with the id the
		// trials used under it, the theorem (its title, its Lean name under it: thmCellHTML), the leaf's line, and its
		// two numbers
		const done = bench ? ctx.accepted?.[leafID] : undefined;
		const line = done ? `Already proved (trial ${done}) · ${words}` : words;
		const holes = holesDone(plan);
		const going = state === 'running' || state === 'queued';
		return (
			`<tr${id(`leaf-${leafID}`)} class="now-line" data-current-leaf="${esc(alias)}"${l ? ` data-leaf-id="${esc(l.id)}"` : ''} data-state="${esc(state)}">` +
			`<th scope="row" class="leaf">${leafIdHTML(leafID)}${l && alias !== leafID ? `<span class="sub" data-alias title="The id the trials used"${id(`leaf-${alias}`)}>${esc(alias)}</span>` : ''}</th>` +
			thmCellHTML(url, theorem || leafID, ctx.titles?.[leafID], ' data-now-title') +
			`<td data-label="${NOW_COLS[2]}" class="result" data-cell="now"><span class="state state-${esc(state)}" data-progress="${esc(plan?.summary ?? '')}" data-leaf-summary${done ? ` data-already="${done}"` : ''}>${esc(line)}</span></td>` +
			`<td${holes ? ` data-label="${NOW_COLS[3]}"` : ''} class="num" data-cell="holes">${holes ? `<span data-now-holes="${holes.solved}/${holes.total}">${holes.solved} of ${holes.total}<span class="u"> ${holes.total === 1 ? 'hole' : 'holes'} solved</span></span>` : ''}</td>` +
			`<td class="num" data-cell="tokens">${d && d.rows.length ? tokensCellHTML(d.output, cap, going) : ''}</td>` +
			`</tr>`
		);
	}
	// the row: what a reader scans; the rest opens under it
	const row =
		`<summary class="now-row">` +
		`<span class="leaf">${esc(leafID)}</span>` +
		`<span class="now-title" data-now-title${title !== theorem ? ` title="${esc(theorem)}"` : ''}>${esc(title)}</span>` +
		`<span class="state state-${esc(state)}" data-progress="${esc(plan?.summary ?? '')}" data-leaf-summary>${esc(words)}</span>` +
		`<span class="now-nums">` +
		nums.join('') +
		`</span>` +
		`</summary>`;
	const more =
		`<div class="now-more">` +
		`<p class="now-id">` +
		(l ? `<span class="alias"${id(`leaf-${alias}`)} title="The id the trials used" data-alias>${esc(alias)}</span>` : '') +
		(theorem ? (theoremURL.test(url) ? `<a class="thm-name" href="${esc(url)}">${esc(theorem)}</a>` : `<span class="thm-name">${esc(theorem)}</span>`) : '') +
		`</p>` +
		`<span class="meta">${meta.join('')}</span>` +
		(live && plan ? (ctx.full?.(doc.trial.id, alias) ?? true ? partsHTML(alias, plan, live) : lazyHTML('now', alias, `leaf-${leafID}`, `${leafID}’s outlines, holes and tasks`)) : '') +
		`</div>`;
	return (
		`<li${id(`leaf-${leafID}`)} data-current-leaf="${esc(alias)}"${l ? ` data-leaf-id="${esc(l.id)}"` : ''} data-state="${esc(state)}">` +
		`<details class="now-leaf" data-leaf-detail="${esc(alias)}">${row}${more}</details>` +
		`</li>`
	);
}

function blockHTML(doc: CurrentDoc, tasks: TasksView, ctx: NowCtx, taken: Set<string>, shown = true): string {
	const t = doc.trial;
	const live = liveOf(doc, tasks);
	let rows = [
		...doc.leaves.map((l) => ({ l, x: live.find((x) => x.leaf === l.alias) })),
		...live.filter((x) => !doc.leaves.some((l) => l.alias === x.leaf)).map((x) => ({ l: undefined, x })),
	];
	// compact (the prove2me page): at most NOW_CAP lines a block, the leaves at work first. The rest is a link to the
	// trial's row (every leaf, a line each) or, for a bench, to the record page; in the browser (ctx.rest) a button
	// that shows them here, under the first lines, as the same lines
	const more = ctx.compact ? Math.max(0, rows.length - NOW_CAP) : 0;
	const open = more > 0 && !!ctx.rest?.(t.id);
	if (more) {
		const rank = (s: string | undefined) => (s === 'running' ? 0 : s === 'queued' ? 1 : 2);
		const order = rows.map((r, i) => ({ r, i })).sort((a, b) => rank(a.r.x?.state) - rank(b.r.x?.state) || a.i - b.i);
		const inOrder = (xs: typeof order) => xs.sort((a, b) => a.i - b.i).map((a) => a.r);
		rows = [...inOrder(order.slice(0, NOW_CAP)), ...(open ? inOrder(order.slice(NOW_CAP)) : [])];
	}
	// a leaf's cap: the trial's (its campaign's text) for the leaf's class (its tasks' label rubric_class); none for a
	// bench, a calibration leaf, or a trial whose record states its cap in another unit or not at all
	const caps = leafCaps(isBenchDoc(doc) ? null : capOf(t.description), t.id, tasks.tasks);
	const capFor = (l: CurrentDoc['leaves'][number] | undefined) => (l ? caps.get(l.id) ?? null : null);
	const items = rows.map(({ l, x }) => leafHTML(doc, l, x, ctx, taken, capFor(l)));
	const over = rows.some(({ l, x }) => {
		const c = capFor(l);
		return c !== null && !!x && x.detail.output > c;
	});
	// the trial's submissions of leaves it does not list (a leaf closed by reuse while the trial was prepared)
	const others = doc.submissions.filter((s) => !doc.leaves.some((l) => l.id === s.leaf));
	const subs = others.map((s) => `${s.leaf} (${s.alias}), ${submissionText(s)} on ${day(s.verdict_at ?? s.submitted_at, false)}`).join('; ');
	const foot =
		(over ? `<p class="meta" data-now-over>${esc(OVER_CAP_NOTE)}</p>` : '') +
		`<p class="meta" data-now-subs${others.length ? '' : ' hidden'}>${others.length ? esc(`Also from this trial: ${subs}.`) : ''}</p>`;
	const href = isBenchDoc(doc) ? '/science/prove2me/record/#working-on-now' : `#trial-${t.number}`;
	const where = isBenchDoc(doc) ? benchName(t.id) : `trial ${t.number}`;
	const text = `+${more} more ${more === 1 ? 'leaf' : 'leaves'} in ${where}`;
	const moreHTML = !more
		? ''
		: ctx.rest
			? `<button type="button" data-now-toggle="${esc(t.id)}" aria-expanded="${open}">${esc(open ? `Show the first ${NOW_CAP} leaves only` : text)}</button>`
			: `<a href="${esc(href)}">${esc(text)} →</a>`;
	if (ctx.compact) {
		// the prove2me page: a group that folds, its leaves as a table in the cells of the trial's own list
		const count = nowCount(doc, tasks);
		const head = NOW_COLS.map((c, i) => `<th scope="col"${i > 2 ? ' class="num"' : ''}>${c}</th>`).join('');
		return (
			`<details class="now-trial" data-now-trial="${esc(t.id)}" data-status="${esc(t.status)}" data-running="${count.running}"${shown ? ' open' : ''}>` +
			`<summary class="now-sum"><span class="head" data-now-head>${esc(nowHead(doc))}</span><span class="now-count" data-now-count>${esc(count.text)}</span></summary>` +
			`<div class="p2m-wrap"><table class="p2m-table p2m-leaves p2m-now-table"><thead><tr>${head}</tr></thead>` +
			`<tbody data-now-leaves>${items.join('')}` +
			(more ? `<tr class="now-more-leaves" data-now-more="${more}"${open ? ' data-now-rest' : ''}><td colspan="${NOW_COLS.length}">${moreHTML}</td></tr>` : '') +
			`</tbody></table></div>` +
			foot +
			`</details>`
		);
	}
	return (
		`<div class="now-trial" data-now-trial="${esc(t.id)}" data-status="${esc(t.status)}">` +
		`<p class="head" data-now-head>${esc(nowHead(doc))}</p>` +
		`<ul data-now-leaves>${items.join('')}</ul>` +
		foot +
		`</div>`
	);
}

/** Every block in `docs`' order. A leaf's #leaf-<id> and #leaf-<alias> anchors go to its first row (the oldest trial's;
 * the benches come last). With compact a block is open when it has a task running, and every block when none has
 * (ctx.open: what a reader chose instead). */
export function nowBlocksHTML(docs: CurrentDoc[], tasks: TasksView, ctx: NowCtx = {}): string {
	const taken = new Set<string>();
	const anyRunning = docs.some((d) => nowCount(d, tasks).running > 0);
	return docs.map((d) => blockHTML(d, tasks, ctx, taken, ctx.open?.(d.trial.id) ?? (!anyRunning || nowCount(d, tasks).running > 0))).join('');
}

/** A leaf's outlines and task table, drawn when its row opens: the block of trial `trial`, the leaf `alias`; null when
 * the block or the leaf has none (any more). The same parts as a row drawn in full. */
export function nowLeafPartsHTML(docs: CurrentDoc[], tasks: TasksView, ctx: NowCtx, trial: string, alias: string): string | null {
	const doc = docs.find((d) => d.trial.id === trial);
	if (!doc) return null;
	const live = liveOf(doc, tasks).find((x) => x.leaf === alias);
	const plan = planOf(doc, doc.leaves.find((l) => l.alias === alias), live, ctx);
	return live && plan ? partsHTML(alias, plan, live) : null;
}
