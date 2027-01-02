// The prove2me page's parts that read the gateway's records: the headline numbers, the "Small numbers" text,
// the submissions, the trials table and each trial's own list from trial 6 on, the home page's line and the /science/
// card. One HTML renderer each (every value escaped), for the build (from the build's history) and the browser (with
// the gateway's records, prove2me-records.ts) alike, so the two never say different things.
//
// SPDX-License-Identifier: Apache-2.0
import { esc } from './html';
import { FROZEN_THROUGH, day, hhmm, theoremURL } from './prove2me-current';
import { fromStatic, leafDetail, leafOutcomeLabel, leafOutcomes, leafRoleLabel, taskTableHTML, type Outline, type StaticTask } from './prove2me-live';
import { OVER_CAP_NOTE, leafNumsHTML, leafPlan, leafPlanHTML } from './prove2me-outlines';
import { attemptOf, provesLeaf } from './prove2me-outcomes';
import type { Kpis, LeavesView, ScienceView, ScoreKey, SubRec, TrialDetail, TrialSum } from './prove2me-records';
import { TOKENS_NOTE, shortSpan, tokCellHTML, tokCount, tokWords } from './prove2me-trials';
import { capText } from './prove2me-caps';
import { texText } from './tex-text';

const safe = (u: string | undefined | null) => (u && theoremURL.test(u) ? u : '');
const andList = (xs: string[]) => (xs.length <= 1 ? xs.join('') : `${xs.slice(0, -1).join(', ')} and ${xs.at(-1)}`);
const link = (url: string | null | undefined, text: string, attrs = '') => (safe(url) ? `<a href="${esc(url)}"${attrs}>${esc(text)}</a>` : `<span${attrs}>${esc(text)}</span>`);

/** A prove2me title as plain text, its TeX written in Unicode (tex-text.ts; the site has no TeX renderer). */
export const plainTitle = (t: string) => texText(t);

/** A leaf's theorem cell in a trial's list and in "Working on now" (one design for both): prove2me's title first, in
 * the text's own weight, at most two lines (the whole of it in its tooltip); under it the Lean name, small, on one
 * line, cut with an ellipsis (the whole of it in its tooltip and to a screen reader), linking to prove2me. A leaf
 * without a title has its Lean name as the first line. `hook`: attributes for the line a reader reads first. */
export function thmCellHTML(url: string | null | undefined, theorem: string, title: string | undefined, hook = ''): string {
	const t = title ? plainTitle(title).replace(/\s+/g, ' ').trim() : '';
	const titled = !!t && t !== theorem;
	const lean = `class="thm-lean" title="${esc(theorem)}"${titled ? '' : hook}`;
	return (
		`<td class="thm">` +
		(titled ? `<span class="thm-title" title="${esc(t)}"${hook}>${esc(t)}</span>` : '') +
		(safe(url) ? `<a href="${esc(url)}" ${lean}>${esc(theorem)}</a>` : `<span ${lean}>${esc(theorem)}</span>`) +
		`</td>`
	);
}
/** A trial's dates: "7 November 2026", "9 to 12 November 2026", "since 16 November 2026" while it runs. */
export function span(t: { start: string; end: string | null }) {
	if (!t.end) return `since ${day(t.start)}`;
	if (t.start === t.end) return day(t.start);
	const a = new Date(`${t.start}T00:00:00Z`), b = new Date(`${t.end}T00:00:00Z`);
	if (a.getUTCMonth() === b.getUTCMonth()) return `${a.getUTCDate()} to ${day(t.end)}`;
	return `${day(t.start, false)} to ${day(t.end)}`;
}
/** Plain text (a campaign's text) as HTML paragraphs: blank lines part them, everything escaped, no markup. */
export function plainHTML(s: string): string {
	return s
		.trim()
		.split(/\n\s*\n/)
		.filter((p) => p.trim())
		.map((p) => `<p>${esc(p.trim().replace(/\s*\n\s*/g, ' '))}</p>`)
		.join('');
}
const named = (leaf: string, alias: string) => (alias && alias !== leaf ? `${leaf} (${alias})` : leaf);
/** The leaves the build made a page for (theorems/[leaf].astro): set by the build (prove2me-page.ts) and, in the
 * browser, from the build's known file. A leaf a campaign added after the build (the gateway's records, the data
 * document) has no page until the next build, so it is not linked. null (not set: the unit tests that do not set it):
 * every id of a leaf's form is linked. */
let leafPages: ReadonlySet<string> | null = null;
export function setLeafPages(ids: Iterable<string> | null) {
	leafPages = ids ? new Set(ids) : null;
}
/** A leaf's own page (2026-11-29: every leaf tried or queued at the build has one, prove2me-leaf.ts); null for an id
 * that names none. */
export const leafPagePath = (id: string | null | undefined) =>
	id && /^p2m-[0-9a-f]{6}([0-9a-f]{2})?$/.test(id) && (!leafPages || leafPages.has(id)) ? `/science/prove2me/theorems/${id}/` : null;
/** A leaf's id as the tables write it, linking to its page. */
export const leafIdHTML = (id: string) => {
	const href = leafPagePath(id);
	return href ? `<a href="${href}" data-leaf-link>${esc(id)}</a>` : esc(id);
};
const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

// ---- the headline numbers

/** The KPIs' cells (the dl's children); `--kpis` is their number. The accepted proofs are the headline's number (the
 * reuses in it: no cell of their own, which read as a second count). */
export function kpisHTML(k: Kpis): { html: string; n: number } {
	const cells = [
		`<div data-kpi="accepted"><dt>${k.proofs === 1 ? 'proof' : 'proofs'} accepted by prove2me, of ${k.submitted} submitted</dt><dd>${k.proofs}</dd></div>`,
		`<div data-kpi="open"><dt>open leaves with an accepted proof, of ${k.openTried} tried</dt><dd>${k.openAccepted}</dd></div>`,
		`<div data-kpi="runs"><dt>runs that passed our own check, of ${k.runs} in trials 1 to ${k.lastTrial}</dt><dd>${k.proved}</dd></div>`,
	].filter(Boolean);
	return { html: cells.join(''), n: cells.length };
}

/** The page where every accepted proof has its line and its cost. */
const THEOREMS = '/science/prove2me/theorems/';

/** The prove2me page's headline (the block's children): the proved theorems page's number in its words, what it is out of,
 * and the way to that page. */
export function headlineStripHTML(v: ScienceView, model: string): string {
	const n = v.kpis.proofs; // the proved theorems page's headline number (prove2me-records.ts Kpis)
	return (
		`<p class="p2m-hl-n" data-p2m-hl-n>${n}</p>` +
		`<div class="p2m-hl-text"><p class="p2m-hl-what">Lean 4 ${n === 1 ? 'proof' : 'proofs'} done by AIs@home with ${esc(model)} and accepted by prove2me’s machine check, ` +
		`out of ${esc(plural(v.kpis.openTried, 'open leaf', 'open leaves'))} tried.</p>` +
		`<p class="p2m-hl-go"><a href="${THEOREMS}" data-p2m-theorems-link="headline">The proved theorems, and what each cost <span aria-hidden="true">→</span></a></p></div>`
	);
}

/** "Small numbers": what the counts show and what they do not, and what the whole effort took in output tokens (the
 * outline probes included, as in the trials' All line). Every count comes from the view. */
export function smallNumbersHTML(v: ScienceView, _f01Tasks?: number, _idOf?: (alias: string) => string): string {
	const k = v.kpis;
	const output = k.output + k.probeOutput;
	// passed our own check, not (yet) accepted by prove2me: by leaf (a leaf closed by reuse is accepted without such a run)
	const accepted = new Set(v.submissions.filter((s) => s.verdict === 'accepted').map((s) => s.leaf));
	const ours = k.openProvedLeaves.filter((l) => !accepted.has(l.leaf)).length;
	return esc(
		`Small numbers: ${k.openAccepted} open leaves with an accepted proof so far` +
			`${ours ? ` (${ours} more passed our own check without an accepted proof)` : ''}. ` +
			`That shows the model can do it, not yet how often. ` +
			`On calibration leaves, which others had proved before, ${k.calibrationProved} of ${k.calibrationRuns} runs succeeded. ` +
			`All runs together took ${k.exact ? '' : 'at least '}${tokCount(output)} output tokens${k.proofs ? `, about ${tokCount(output / k.proofs)} per accepted proof` : ''}.`,
	);
}

// ---- the submissions

const verdictWord: Record<string, string> = { accepted: 'Accepted', pending: 'Pending', rejected: 'Rejected', error: 'Not judged: an error' };

/** One submission as a row of the table. */
export function submissionRowHTML(s: SubRec): string {
	const r = s.reuses;
	const reuse = r?.theorem
		? `<span class="sub" data-reuses>${r.relation === 'part' ? 'part of' : r.relation === 'import' ? 'imports' : 'same statement as'} ${link(r.url, r.theorem)}${r.author ? ` by ${esc(r.author)}` : ''}</span>`
		: '';
	const from = s.kind === 'reuse'
		? `<td data-label="From">Closed by reuse<span class="sub">${s.found === 'trial' ? `found during trial ${s.trial}` : `found while preparing trial ${s.trial}`}</span></td>`
		: `<td data-label="From">Trial ${s.trial}</td>`;
	return (
		`<tr data-submission="${esc(s.alias || s.leaf)}" data-leaf-id="${esc(s.leaf)}" data-verdict="${esc(s.verdict)}" data-kind="${esc(s.kind)}">` +
		`<th scope="row">${leafIdHTML(s.leaf)}${s.alias ? `<span class="sub" data-alias title="The id the trials used">${esc(s.alias)}</span>` : ''}</th>` +
		`<td class="thm">${link(s.url, s.theorem, ' data-theorem')}${s.title && plainTitle(s.title) !== s.theorem ? `<span class="sub">${esc(plainTitle(s.title))}</span>` : ''}${reuse}</td>` +
		from +
		`<td data-label="Submitted"><time datetime="${esc(s.submitted_at)}">${esc(day(s.submitted_at))}, ${esc(hhmm(s.submitted_at))}</time></td>` +
		`<td data-label="Verdict" class="verdict verdict-${esc(s.verdict)}">${esc(verdictWord[s.verdict] ?? s.verdict)}${s.verdict_at ? `<span class="sub">${esc(hhmm(s.verdict_at))}</span>` : ''}</td>` +
		`</tr>`
	);
}

/** The submissions as the table lists them: newest trial first, the newest submission first within a trial. */
export const newestFirst = (subs: SubRec[]) => [...subs].sort((a, b) => b.trial - a.trial || b.submitted_at.localeCompare(a.submitted_at));

/** The table's rows, newest trial first; the prove2me page shows the newest `n` (2026-11-29: SUBS_SHOWN, so the page
 * does not grow with every proof), the record page all. */
export const submissionRowsHTML = (v: ScienceView, n = Infinity) => newestFirst(v.submissions).slice(0, n).map(submissionRowHTML).join('');
export const SUBS_SHOWN = 5;

/** Under the newest submissions: all of them with their split, linking to the record page's table of them. */
export function submissionsAllHTML(v: ScienceView): string {
	const n = (f: (s: SubRec) => boolean) => v.submissions.filter(f).length;
	const parts = [
		[n((s) => s.verdict === 'accepted'), 'accepted'],
		[n((s) => s.verdict === 'rejected'), 'rejected'],
		[n((s) => s.verdict !== 'accepted' && s.verdict !== 'rejected'), 'not judged yet'],
	].filter(([k]) => k) as [number, string][];
	return `<a href="${RECORD_PATH}#submissions" data-p2m-record-link="submissions">All ${v.submissions.length} submissions</a>${parts.length ? ` (${esc(parts.map(([k, w]) => `${k} ${w}`).join(', '))})` : ''} →`;
}

// ---- the trials (2026-11-28: one list, newest first; each trial one row that opens to its own list, instead of a
// table of eight columns above a second list of the same trials)

/** The trial whose proof of each leaf prove2me accepted (not a reuse), by leaf id. */
export const acceptedLeaves = (v: ScienceView): Record<string, number> =>
	Object.fromEntries(v.submissions.filter((s) => s.kind !== 'reuse' && s.verdict === 'accepted').map((s) => [s.leaf, s.trial]));
/** The submissions from trial `n` that prove2me accepted (the reuses included, as in the headline). */
export const acceptedOf = (v: ScienceView, n: number) => v.submissions.filter((s) => s.trial === n && s.verdict === 'accepted').length;
/** Of those, the ones that closed their leaf by reuse: no run, so not among the trial's leaves (the row says so). */
export const reusedOf = (v: ScienceView, n: number) => v.submissions.filter((s) => s.trial === n && s.verdict === 'accepted' && s.kind === 'reuse').length;

/** A trial's dates for its row: "7 Nov", "9–12 Nov", "16 Nov–" while it runs; '' before it starts. */
function rowDates(t: TrialSum): string {
	if (!t.start) return '';
	return `<time datetime="${esc(t.start)}">${esc(shortSpan({ start: t.start, end: t.end ?? t.start }))}${t.end ? '' : '–'}</time>`;
}

/** A cell of a trial's row. `unit` is said after the value (before it with `before`): read aloud everywhere, shown on a
 * phone, where the row wraps and the list's head is hidden; on a wide screen the head names the columns. */
const cell = (key: string, value: string, unit: string, attrs = '', before = false) =>
	`<span class="tr-c tr-${key}" data-cell="${key}"${attrs}>${before ? `<span class="u">${esc(unit)} </span>${value}` : `${value}<span class="u"> ${esc(unit)}</span>`}</span>`;

/** A trial's cap per leaf for its row, in the unit its record states it in; '–' where the record states none. */
const capCell = (t: TrialSum) => {
	const text = capText(t.cap);
	return text
		? cell('cap', esc(text), 'cap per leaf:', '', true)
		: `<span class="tr-c tr-cap" data-cell="cap" title="The trial’s record states no cap per leaf in words this page reads"><span class="u">cap per leaf: </span>–</span>`;
};
const overProofs = (accepted: number) => (accepted ? ` over ${plural(accepted, 'accepted proof')}` : ', no proof accepted');

/** What a trial's count of leaves holds, for the cell's tooltip: every leaf it ran, its calibration leaf among them. */
const leavesTitle = (t: TrialSum) =>
	t.calibration.runs && t.open.runs
		? `Every leaf the trial ran: ${t.open.runs} open and ${t.calibration.runs} calibration. Only a proof of an open leaf is submitted.`
		: '';

/** A trial's row (its list's summary): trial, dates, scaffold, cap per leaf, leaves run (the calibration leaf among
 * them), the proofs from it that prove2me accepted (a leaf closed by reuse among them, as in the headline), output
 * tokens per accepted proof (all its runs' over them; – when none was accepted, its tokens in the tooltip). */
export function trialSummaryHTML(t: TrialSum, accepted: number, reused = 0): string {
	// a leaf closed by reuse is accepted without a run: the row's leaves are its runs, so the cell says where the rest is from
	const byReuse = reused ? ` title="${esc(`${reused} of them closed by reusing a theorem already proved on prove2me: no run, so not among the trial’s leaves`)}"` : '';
	const ran = leavesTitle(t);
	const state = t.status === 'running' ? ' <span class="tr-run">running</span>' : t.status === 'preparing' ? ' <span class="tr-run">being prepared</span>' : '';
	return (
		`<span class="tr-name">Trial ${t.number}${state}</span>` +
		`<span class="tr-c tr-dates" data-cell="dates">${rowDates(t) || '–'}</span>` +
		cell('scaffold', esc(t.scaffold || '–'), 'scaffold', '', true) +
		capCell(t) +
		cell('leaves', String(t.all.runs), t.all.runs === 1 ? 'leaf run' : 'leaves run', ran ? ` title="${esc(ran)}"` : '') +
		cell('accepted', String(accepted), accepted === 1 ? 'proof accepted' : 'proofs accepted', byReuse) +
		cell('per-proof', accepted ? esc(tokCount(t.output / accepted)) : '–', accepted ? 'output tokens per proof' : 'output tokens per proof:', ` data-output="${t.output}" title="${esc(`${tokWords(t.output, t.prompt, !t.exact)}${overProofs(accepted)}`)}"`, !accepted)
	);
}

/** The list's head on a wide screen: the columns' names (the rows say them themselves to a screen reader). */
export const trialsHeadHTML = () =>
	`<span class="tr-name">Trial</span><span class="tr-c">Dates</span><span class="tr-c">Scaffold</span><span class="tr-c tr-cap">Cap per leaf</span><span class="tr-c">Leaves run</span>` +
	`<span class="tr-c">Proofs accepted</span><span class="tr-c tr-per-proof">Output tokens per proof</span>`;

/** Output tokens and, after them, prompt tokens, in a line of counts. */
const tokLine = (output: number, prompt: number, exactCount: boolean) =>
	`Output tokens: <span data-cell="output" data-output="${output}">${exactCount ? '' : '≥ '}${esc(tokCount(output))}</span>` +
	` · prompt tokens: <span data-cell="prompt" data-prompt="${prompt}">${exactCount ? '' : '≥ '}${esc(tokCount(prompt))}</span>`;

/** The counts a trial's row leaves out (our own check's, by role; its output and prompt tokens), as one line: under a
 * trial's row and in the All line. */
function runCounts(all: { proved: number; runs: number }, cal: { proved: number; runs: number }, open: { proved: number; runs: number }, output: number, prompt: number, exactCount: boolean, note = '') {
	const c = (key: string, x: { proved: number; runs: number }) => `<span data-cell="${key}">${x.proved} of ${x.runs}</span>`;
	return (
		`Runs that passed our own check: ${c('proved', all)}` +
		(cal.runs ? ` (calibration ${c('calibration', cal)}, open ${c('open', open)})` : ` (open ${c('open', open)})`) +
		` · ${tokLine(output, prompt, exactCount)}${esc(note)}`
	);
}

/** Under a trial's row: its counts the row leaves out. */
export const trialNumbersHTML = (t: TrialSum) =>
	`<p class="caps" data-trial-numbers>${runCounts(t.all, t.calibration, t.open, t.output, t.prompt, t.exact)}</p>`;

/** A row with no list under it: an outline probe round (its tokens count in the totals), or a trial whose list the
 * page does not have. */
export function trialPlainRowHTML(t: TrialSum, accepted = 0, reused = 0): string {
	if (!t.probe)
		return `<div class="p2m-trow" id="trial-${t.number}" data-p2m-trial="${t.number}" data-trial="${esc(t.label)}" data-source="${t.source}">${trialSummaryHTML(t, accepted, reused)}</div>`;
	return (
		`<div class="p2m-trow p2m-tprobe" data-trial="${esc(t.label)}" data-probes data-source="${t.source}">` +
		`<span class="tr-name">Trial ${t.number} probes</span>` +
		`<span class="tr-c tr-dates" data-cell="dates">${rowDates(t) || '–'}</span>` +
		`<span class="tr-c tr-wide">Outline probes to choose its leaves: <span data-cell="output" data-output="${t.output}">${t.exact ? '' : '≥ '}${esc(tokCount(t.output))}</span> output tokens, ` +
		`<span data-cell="prompt" data-prompt="${t.prompt}">${esc(tokCount(t.prompt))}</span> prompt tokens</span>` +
		`</div>`
	);
}

/** The order of the list: newest trial first, a trial's outline probes under it (they ran before it). */
export const trialsNewestFirst = (v: ScienceView) => [...v.trials].reverse();

/** The list's All line: every trial and probe round together. */
export function trialsFootHTML(v: ScienceView): string {
	const k = v.kpis;
	const trials = v.trials.filter((t) => !t.probe && t.all.runs > 0);
	const output = k.output + k.probeOutput, prompt = k.prompt + k.probePrompt;
	const proofs = k.proofs;
	const open = trials.reduce((a, t) => ({ proved: a.proved + t.open.proved, runs: a.runs + t.open.runs }), { proved: 0, runs: 0 });
	return (
		`<span class="tr-name">All</span>` +
		cell('trials', String(trials.length), trials.length === 1 ? 'trial' : 'trials') +
		`<span class="tr-c tr-scaffold"></span><span class="tr-c tr-cap"></span>` +
		cell('leaves', String(k.runs), k.runs === 1 ? 'leaf run' : 'leaves run') +
		cell('accepted', String(proofs), proofs === 1 ? 'proof accepted' : 'proofs accepted') +
		cell('per-proof', proofs ? esc(tokCount(output / proofs)) : '–', 'output tokens per proof', ` data-output="${output}" title="${esc(`${tokWords(output, prompt, !k.exact)}, outline probes included${proofs ? `, over ${plural(proofs, 'accepted proof')}` : ''}`)}"`) +
		`<span class="tr-more" data-trials-numbers>${runCounts({ proved: k.proved, runs: k.runs }, { proved: k.calibrationProved, runs: k.calibrationRuns }, open, output, prompt, k.exact, ', outline probes included')}</span>`
	);
}

// ---- a trial's own list (trial 6 on)

/** The trial's facts in one sentence, made from its records. */
export function trialFacts(d: TrialDetail): string {
	const t = d.sum;
	// the runs: a leaf closed by reuse is none (it is named after them)
	const ran = d.leaves.filter((l) => !l.reuse);
	const roles = (['calibration', 'open', 'comparison'] as const)
		.map((r) => [r, ran.filter((l) => l.role === r || (r === 'open' && !['calibration', 'comparison'].includes(l.role))).length] as const)
		.filter(([, n]) => n > 0)
		.map(([r, n]) => `${n} ${r}`);
	const when = !t.start
		? 'is being prepared'
		: t.status === 'running'
			? `has run since ${day(t.start)}`
			: t.end && t.end !== t.start
				? `ran from ${span({ start: t.start, end: t.end })}`
				: `ran on ${day(t.start)}`;
	const leaves = ran.length ? `: ${plural(ran.length, 'leaf', 'leaves')}${roles.length ? ` (${roles.join(', ')})` : ''}` : '';
	const proved = ran.length ? `, ${t.status === 'running' ? 'so far ' : ''}${t.all.proved} of ${t.all.runs} ${t.all.runs === 1 ? 'run' : 'runs'} proved` : '';
	const acc = d.accepted ? `; prove2me accepted ${plural(d.accepted, 'proof')} from it` : '';
	const reuse = d.reused ? ` (${d.reused === d.accepted ? '' : `${d.reused} of them `}by reusing a theorem already proved there)` : '';
	return `Trial ${t.number} ${when} on scaffold ${t.scaffold || '?'}${leaves}${proved}${acc}${reuse}.`;
}

/** A trial's list (opened, 2026-11-28 drawn only then: lazyHTML): a row per leaf and, under them with `plans` (the record
 * page), each leaf's outlines and tasks; the prove2me page leaves those to each leaf's own page (2026-11-29), which the
 * leaf's id links to. */
export function trialListHTML(d: TrialDetail, plans = true): string {
	const rows = d.leaves
		.map((l) => {
			// as the build's earlier trials: the outcome first (the outline that proved it), the leaf's line under it
			// a leaf still going says so in the word its line starts with (leafSummary: "Running" with a task running, else
			// "Queued"), then what "Working on now" says of it, from the same renderer (leafNumsHTML), a line each: the
			// holes solved, and its output tokens so far against its cap where the trial's record gives one. The row says
			// them once: the tokens' column (the table's last, past the edge of a narrow box) keeps the prompt tokens only
			// (on a phone, where a cell says its column, "Tokens: 1.2 M prompt")
			const going = l.reuse || l.proved ? null : /^(Running|Queued)/.exec(l.summary);
			const res = l.reuse ? 'reused' : l.proved ? 'proved' : going ? 'running' : 'not_proved';
			const nums = going ? leafNumsHTML(leafPlan(l.detail, [], l.reuse), l.detail, true, l.cap ?? null) : [];
			const prompt = l.detail.computed - l.detail.output;
			const outlines = new Set(l.detail.rows.map((r) => r.gen)).size;
			const won = l.detail.rows.find((r) => provesLeaf(attemptOf(r)));
			const word = { reused: 'Closed by reuse', proved: won && outlines > 1 ? `Proved with outline ${won.gen}` : 'Proved', running: going?.[1] ?? 'Running', not_proved: 'Not proved' }[res];
			return (
				`<tr data-leaf="${esc(l.alias)}" data-leaf-id="${esc(l.id)}" data-outcome="${res}">` +
				`<th scope="row">${leafIdHTML(l.id)}${l.alias && l.alias !== l.id ? `<span class="sub" data-alias title="The id the trials used">${esc(l.alias)}</span>` : ''}</th>` +
				thmCellHTML(l.url, l.theorem, l.title) +
				`<td data-label="Kind">${esc(leafRoleLabel[l.role] ?? 'Open')}${l.earlier.length ? `<span class="sub">tried before in trial${l.earlier.length > 1 ? 's' : ''} ${esc(andList(l.earlier.map(String)))}</span>` : ''}</td>` +
				`<td data-label="Result" class="result ${res === 'proved' ? 'proved' : res === 'not_proved' ? 'failed' : ''}" data-cell="result">${esc(word)}<span class="sub" data-leaf-line>${esc(l.summary)}</span>${nums.map((n) => `<span class="sub" data-leaf-now>${n}</span>`).join('')}</td>` +
				`<td data-label="Tasks" class="num">${l.detail.rows.length}<span class="sub">${outlines === 1 ? '1 outline' : `${outlines} outlines`}</span></td>` +
				(going && l.detail.rows.length
					? `<td data-label="Tokens" class="num" data-cell="tokens"><span class="sub" data-prompt="${prompt}">${tokCount(prompt)} prompt</span></td>`
					: `<td data-label="Output tokens" class="num" data-cell="tokens">${tokCellHTML(l.detail.output, prompt)}</td>`) +
				`</tr>`
			);
		})
		.join('');
	// a leaf still going above its cap is marked in its row: what the mark means, under the table
	const over = d.leaves.some((l) => !l.reuse && !l.proved && /^(Running|Queued)/.test(l.summary) && l.cap != null && l.detail.output > l.cap);
	const parts = d.leaves
		.filter((l) => plans && l.detail.rows.length)
		.map(
			(l) =>
				`<div class="p2m-trial-leaf" data-trial-leaf="${esc(l.alias)}"><p class="p2m-tleaf">${esc(named(l.id, l.alias))}</p>` +
				leafPlanHTML(l.alias, leafPlan(l.detail, [], l.reuse), true) +
				taskTableHTML(l.alias, l.detail, `${named(l.id, l.alias)}: every task`) +
				`</div>`,
		)
		.join('');
	return (
		(rows
			? `<div class="p2m-wrap not-content"><table class="p2m-table p2m-leaves"><thead><tr><th scope="col">Leaf</th><th scope="col">Theorem</th><th scope="col">Kind</th><th scope="col">Result</th><th scope="col" class="num">Tasks</th><th scope="col" class="num">Output tokens</th></tr></thead><tbody>${rows}</tbody></table></div>` +
				(over ? `<p class="caps" data-trial-over>${esc(OVER_CAP_NOTE)}</p>` : '')
			: '') +
		(parts
			? `<div class="p2m-trial-tasks not-content" data-p2m-trial-tasks="${d.sum.number}"><p class="caps">Each leaf’s outlines, newest first, with what became of every hole; under each, every task (outline, hole, try and assembly) with its counts, as in “Working on now”.</p>${parts}</div>`
			: '')
	);
}

/** What a trial's row opens to: its facts and text, its budget, and its list (`plans`: see trialListHTML). */
export const trialInnerHTML = (d: TrialDetail, plans = true) =>
	`<p data-trial-facts>${esc(trialFacts(d))}</p>` +
	trialNumbersHTML(d.sum) +
	(d.text.trim() ? `<div data-trial-text>${plainHTML(d.text)}</div>` : '') +
	(d.budget ? `<p class="caps" data-trial-rounds>Rounds per task: ${esc(d.budget)}.</p>` : '') +
	trialListHTML(d, plans);

/** A trial's row and what it opens to (trialInnerHTML) with `list`; else (2026-11-29: the facts and text too, so the
 * prove2me page does not grow with every trial) the place the browser draws it in when the row opens. */
export function trialDetailHTML(d: TrialDetail, list = true, open = false, plans = true): string {
	const t = d.sum;
	return (
		`<details${open ? ' open' : ''} class="p2m-trial" id="trial-${t.number}" data-p2m-trial="${t.number}" data-trial="${esc(t.label)}" data-source="${t.source}"${t.status !== 'finished' ? ` data-status="${t.status}"` : ''}>` +
		`<summary class="p2m-trow">${trialSummaryHTML(t, d.accepted, d.reused)}</summary>` +
		(list ? trialInnerHTML(d, plans) : trialLazyHTML(t.number)) +
		`</details>`
	);
}

// ---- the parts the browser draws when they are opened (2026-11-28: the page was 2.4 MB of HTML, 1.9 MB of it in
// sections that start closed). Without JavaScript each such place links the same part on the record page
// (/science/prove2me/record/), which the build draws in full with the same renderers.

export const RECORD_PATH = '/science/prove2me/record/';

/** Until the page's first read of the gateway has run: "As of the last build, 10:21 UTC · updating…", the build's day
 * in it when that is not today (the browser shows it: showBuiltDays). */
export const builtLabelHTML = (iso: string) =>
	`As of the last build, <span data-p2m-built-day="${esc(iso.slice(0, 10))}" hidden>${esc(day(iso, false))}, </span>${esc(hhmm(iso))} · updating…`;

/** In the browser: the build's day in its "As of the last build" labels, when that day is not today (UTC). */
export function showBuiltDays(root: ParentNode = document, now = new Date()) {
	const today = now.toISOString().slice(0, 10);
	root.querySelectorAll<HTMLElement>('[data-p2m-built-day]').forEach((e) => (e.hidden = e.dataset.p2mBuiltDay === today));
}
/** The build's data for those parts (pages/science/prove2me/record.json.ts). */
export const RECORD_JSON = '/science/prove2me/record.json';

/** The place of a part drawn when opened: `what` and a link to it on the record page (`anchor`). */
export function lazyHTML(kind: 'trial' | 'now' | 'leaves' | 'tasks', key: string, anchor: string, what: string): string {
	return (
		`<div class="p2m-lazy" data-lazy="${kind}" data-lazy-key="${esc(key)}">` +
		`<p class="p2m-lazy-note">${esc(what)}: <a href="${RECORD_PATH}#${esc(anchor)}" data-p2m-record-link="${kind}">on the record page</a>.</p></div>`
	);
}
export const trialLazyHTML = (n: number) => lazyHTML('trial', String(n), `trial-${n}`, `Trial ${n}’s facts and leaves, with each leaf’s outlines and tasks`);

/** A frozen trial's leaf (trials 1 to 5, from the build's history; prove2me-page.ts frozenTrials), as its list shows it. */
export interface FrozenLeaf {
	leaf: string;
	/** The leaf's id (p2m-...), when the build knows it. */
	id: string | null;
	theorem: string;
	url: string;
	title: string;
	group: string;
	earlier: number[];
	outcome: string;
	scored: boolean;
	/** The result in words (prove2me.ts outcomeLabel) and, for a run not scored, why. */
	result: string;
	why: string;
	rounds: number;
	minutes: number;
	/** Output tokens, and prompt tokens without the cache re-reads. */
	output: number;
	prompt: number;
	/** From trial 5 (v5): the run's tasks and outlines; null before. */
	tasks: StaticTask[] | null;
	outlines: Outline[];
	/** A leaf closed by reuse: the theorem it imports. */
	reuse?: string;
}
export interface FrozenTrial {
	trial: number;
	/** The trial in the history's words, and its budget per leaf. */
	summary: string;
	caps: string;
	v5: boolean;
	leaves: FrozenLeaf[];
}
const groupLabel: Record<string, string> = { calibration: 'Calibration', open: 'Open' };

/** A frozen trial's row and what stays under it closed (its words, counts and budget); its list only with `list`. */
export function frozenTrialHTML(f: FrozenTrial, t: TrialSum, accepted: number, list = true, open = false): string {
	return (
		`<details${open ? ' open' : ''} class="p2m-trial" id="trial-${f.trial}" data-p2m-trial="${f.trial}" data-trial="${esc(t.label)}" data-source="build">` +
		`<summary class="p2m-trow">${trialSummaryHTML(t, accepted)}</summary>` +
		`<p>${esc(f.summary)}</p>` +
		trialNumbersHTML(t) +
		`<p class="caps" data-trial-rounds>Rounds per task: ${esc(f.caps)}.</p>` +
		(list ? frozenListHTML(f) : trialLazyHTML(f.trial)) +
		`</details>`
	);
}

/** The finished trials the prove2me page lists before the fold of the older ones. */
export const TRIALS_SHOWN = 10;

/** The list's rows in two parts (given newest first, kept in that order): shown are the trials not finished and the
 * newest TRIALS_SHOWN finished ones, `older` the rest, which the page folds under one line. A probe round goes with
 * its trial. */
export function foldTrials<T extends { number: number; probe: boolean; status: string }>(ts: T[], shown = TRIALS_SHOWN): { shown: T[]; older: T[] } {
	const old = new Set<number>();
	let finished = 0;
	for (const t of ts) {
		if (t.probe || t.status !== 'finished') continue;
		if (finished++ >= shown) old.add(t.number);
	}
	const kept = new Set(ts.filter((t) => !t.probe && !old.has(t.number)).map((t) => t.number));
	const top = Math.max(0, ...old);
	const isOld = (t: T) => (t.probe ? old.has(t.number) || (!kept.has(t.number) && t.number <= top) : old.has(t.number));
	return { shown: ts.filter((t) => !isOld(t)), older: ts.filter(isOld) };
}

/** The fold's line: "Trials 1 to 42". */
export function olderTrialsLabel(older: { number: number; probe: boolean }[]): string {
	const ns = older.filter((t) => !t.probe).map((t) => t.number);
	const [a, b] = [Math.min(...ns), Math.max(...ns)];
	return a === b ? `Trial ${a}` : `Trials ${a} to ${b}`;
}

/** The fold of the older trials: closed, every row in it (a #trial-N address of one opens it: the page's script, and a
 * browser that opens a folded part for the address it is sent to). */
export const olderTrialsHTML = (label: string, rows: string) =>
	`<details class="p2m-trials-older" data-p2m-trials-older><summary>${esc(label)}</summary>${rows}</details>`;

/** Every trial's row, newest first (trialsNewestFirst): trials 1 to 5 from the history (`frozen`), the later ones from
 * their records (`details`), a trial with neither and a probe round as a plain row. Their lists drawn with `list`
 * (the record page; the page draws a list when it opens), and open with `open`. With `fold` (the prove2me page) the
 * trials past the newest ones are under one line (foldTrials). */
export function trialRowsHTML(v: ScienceView, frozen: FrozenTrial[], details: TrialDetail[], list: boolean, open = false, fold = false): string {
	const row = (t: TrialSum) => {
		if (t.probe) return trialPlainRowHTML(t);
		const built = details.find((d) => d.sum.number === t.number);
		if (built) return trialDetailHTML(built, list, open);
		const f = t.number <= FROZEN_THROUGH ? frozen.find((x) => x.trial === t.number) : undefined;
		return f ? frozenTrialHTML(f, t, acceptedOf(v, t.number), list, open) : trialPlainRowHTML(t, acceptedOf(v, t.number), reusedOf(v, t.number));
	};
	const all = trialsNewestFirst(v);
	const parts = fold ? foldTrials(all) : { shown: all, older: [] };
	return parts.shown.map(row).join('') + (parts.older.length ? olderTrialsHTML(olderTrialsLabel(parts.older), parts.older.map(row).join('')) : '');
}

/** A frozen trial's list: a row per leaf and, from trial 5 with `plans` (see trialListHTML), each leaf's outlines and tasks. */
export function frozenListHTML(f: FrozenTrial, plans = true): string {
	const rows = f.leaves
		.map((r) => {
			const e = r.earlier;
			return (
				`<tr data-leaf="${esc(r.leaf)}" data-outcome="${esc(r.outcome)}" data-scored="${r.scored}">` +
				`<th scope="row">${r.id ? leafIdHTML(r.id) : esc(r.leaf)}${r.id ? `<span class="sub" data-alias title="The id the trials used">${esc(r.leaf)}</span>` : ''}</th>` +
				thmCellHTML(r.url, r.theorem, r.title) +
				`<td data-label="Kind">${esc(groupLabel[r.group] ?? r.group)}${e.length ? `<span class="sub">tried before in trial${e.length > 1 ? 's' : ''} ${esc(e.join(' and '))}</span>` : ''}</td>` +
				`<td data-label="Result" class="result ${r.outcome === 'proved' ? 'proved' : r.scored ? 'failed' : 'unscored'}">${esc(r.result)}${!r.scored && r.why ? `<span class="sub">${esc(r.why)}</span>` : ''}</td>` +
				(r.tasks
					? `<td data-label="Tasks" class="num">${r.tasks.length}<span class="sub">${r.rounds === 1 ? '1 outline' : `${r.rounds} outlines`}</span></td>`
					: `<td data-label="Rounds" class="num">${r.rounds}</td>`) +
				`<td data-label="Output tokens" class="num" data-cell="tokens">${tokCellHTML(r.output, r.prompt)}</td>` +
				`</tr>`
			);
		})
		.join('');
	const parts = f.v5 && plans
		? f.leaves
				.filter((r) => r.tasks?.length)
				.map((r) => {
					const d = leafDetail(r.tasks!.map(fromStatic), r.outlines);
					const name = named(r.id ?? r.leaf, r.leaf);
					return (
						`<div class="p2m-trial-leaf" data-trial-leaf="${esc(r.leaf)}"><p class="p2m-tleaf">${esc(name)}</p>` +
						leafPlanHTML(r.leaf, leafPlan(d, [], r.reuse), true) +
						taskTableHTML(r.leaf, d, `${name}: every task`) +
						`</div>`
					);
				})
				.join('')
		: '';
	return (
		`<div class="p2m-wrap not-content"><table class="p2m-table p2m-leaves"><thead><tr><th scope="col">Leaf</th><th scope="col">Theorem</th><th scope="col">Kind</th><th scope="col">Result</th>` +
		`<th scope="col" class="num">${f.v5 ? 'Tasks' : 'Rounds'}</th><th scope="col" class="num">Output tokens</th></tr></thead><tbody>${rows}</tbody></table></div>` +
		(parts
			? `<div class="p2m-trial-tasks not-content" data-p2m-trial-tasks="${f.trial}"><p class="caps">Each leaf’s outlines, newest first, with what became of every hole; under each, every task (outline, hole, try and assembly) with its counts, as in “Working on now”.</p>${parts}</div>`
			: '')
	);
}

// ---- every leaf: the scorecard by role, the filters and the list (prove2me-records.ts leavesView)

const numCell = (label: string, cell: string, v: string | number) => `<td data-label="${label}" class="num" data-cell="${cell}">${esc(v)}</td>`;
const scoreTok = (output: number, prompt: number, exactCount: boolean) =>
	`<td data-label="Output tokens" class="num" data-cell="output" data-output="${output}">${exactCount ? '' : '≥ '}${esc(tokCount(output))}</td>` +
	`<td data-label="Prompt tokens" class="num" data-cell="prompt" data-prompt="${prompt}">${exactCount ? '' : '≥ '}${esc(tokCount(prompt))}</td>`;
export const scoreLabel: Record<ScoreKey, string> = { calibration: 'Calibration', open: 'Open', reuse_only: 'Closed by reuse, no run' };

/** The scorecard: a row per kind of leaf (the tbody; the Open row and the row of leaves closed by reuse without a run
 * are together the headline's open leaves tried and those of them with an accepted proof) and the All row, their sum
 * (the tfoot). */
export function leafScoreHTML(v: LeavesView): { body: string; foot: string } {
	const row = (key: string, label: string, r: LeavesView['all'], runs = true) =>
		`<tr data-role="${key}"><th scope="row">${esc(label)}</th>${numCell('Leaves', 'leaves', r.leaves)}${numCell('Runs', 'runs', runs ? r.runs : '–')}` +
		`${numCell('Runs proved', 'proved', runs ? r.proved : '–')}${numCell('Proofs accepted', 'accepted', r.accepted)}${numCell('Of them by reuse', 'reused', r.reused)}` +
		(runs ? scoreTok(r.output, r.prompt, r.exact) : numCell('Output tokens', 'output', '–') + numCell('Prompt tokens', 'prompt', '–')) +
		`</tr>`;
	return { body: v.rows.map((r) => row(r.key, scoreLabel[r.key], r, r.key !== 'reuse_only')).join(''), foot: row('all', 'All', v.all) };
}

/** Under the scorecard, as plain text: what the rows are, where the comparison leaves are counted, and the outline
 * probes (in no row). */
export function leafScoreNote(v: LeavesView): string {
	const p = v.probes;
	return (
		`Every leaf is in one row, so the rows add up to All. Open: a leaf that a trial ran as an open leaf. ` +
			(v.comparison
				? `${v.comparison} of the open leaves ${v.comparison === 1 ? 'was' : 'were'} also run again as comparison leaves, to compare a new scaffold with the trials before it: those runs count in the Open row. `
				: '') +
			`A leaf closed by reuse that no trial ran has no run and no tokens; it counts among the headline’s open leaves tried, with the Open row. ` +
			(p
				? `An outline probe is one short outline task on a candidate leaf, run to choose a trial’s leaves: it is no run and in no row. The probes of ${plural(p.leaves, 'leaf', 'leaves')} took ${tokWords(p.output, p.prompt, !p.exact)}. `
				: '') +
			TOKENS_NOTE
	);
}

/** The list's filters: one per role there is and one per outcome a leaf has. */
export function leafFiltersHTML(v: LeavesView): string {
	const btn = (key: string, value: string, label: string) => `<button type="button" data-filter="${key}" data-value="${esc(value)}" aria-pressed="${value ? 'false' : 'true'}">${esc(label)}</button>`;
	return (
		btn('role', '', 'All roles') +
		v.roles.map((r) => btn('role', r, leafRoleLabel[r])).join('') +
		'<span class="sep"></span>' +
		btn('outcome', '', 'Any outcome') +
		leafOutcomes.filter((o) => v.leaves.some((l) => l.outcome === o)).map((o) => btn('outcome', o, leafOutcomeLabel[o])).join('')
	);
}

/** The list's rows, in the order the leaves were first tried (data-order); the browser filters and sorts them. */
export function leafRowsHTML(v: LeavesView): string {
	return v.leaves
		.map((l, i) => {
			const cls = ['result', ['accepted', 'proved'].includes(l.outcome) ? 'proved' : '', ['not_scored', 'stopped'].includes(l.outcome) ? 'unscored' : ''].filter(Boolean).join(' ');
			const first = l.first ? `<time datetime="${esc(l.first)}">${esc(day(l.first))}</time>` : '–';
			const tok = `<td data-label="Output tokens" class="num" data-cell="tokens"${l.output === null ? ' title="No run: closed by reuse"' : ''}>${tokCellHTML(l.output, l.prompt, !l.exact)}</td>`;
			return (
				`<tr data-leaf-id="${esc(l.id)}" data-roles="${esc(l.roles.join(' '))}" data-outcome="${esc(l.outcome)}" data-order="${i}"` +
				`${l.first ? ` data-sort-first="${Date.parse(`${l.first}T00:00:00Z`)}"` : ''} data-sort-outcome="${leafOutcomes.indexOf(l.outcome)}"` +
				`${l.output !== null ? ` data-sort-tokens="${l.output}"` : ''}>` +
				`<th scope="row">${leafIdHTML(l.id)}<span class="sub" data-alias title="The id the trials used">${esc(l.aliases.join(', '))}</span></th>` +
				`<td class="thm">${link(l.url, l.theorem, `${l.title ? ` title="${esc(plainTitle(l.title))}"` : ''} data-sort-theorem`)}</td>` +
				`<td data-label="Role">${l.roles.length ? esc(l.roles.map((r) => leafRoleLabel[r]).join(', ')) : '–'}</td>` +
				`<td data-label="Trials" data-cell="trials">${l.trials.length ? esc(l.trials.join(', ')) : '–'}</td>` +
				`<td data-label="Outcome" data-cell="outcome" class="${cls}">${esc(leafOutcomeLabel[l.outcome])}${l.runs > 1 ? `<span class="sub">${l.provedRuns} of ${l.runs} runs proved</span>` : ''}</td>` +
				`<td data-label="First tried" class="nowrap">${first}</td>` +
				tok +
				`</tr>`
			);
		})
		.join('');
}

const leafCols: { key: string; label: string; num?: boolean }[] = [
	{ key: 'leaf', label: 'Leaf' },
	{ key: 'theorem', label: 'Theorem' },
	{ key: '', label: 'Role' },
	{ key: '', label: 'Trials' },
	{ key: 'outcome', label: 'Outcome' },
	{ key: 'first', label: 'First tried' },
	{ key: 'tokens', label: 'Output tokens', num: true },
];

/** The list of every leaf as it opens: its filters, "Showing N of M" and the table (the browser filters and sorts it). */
export function leafListHTML(v: LeavesView): string {
	const head = leafCols
		.map((c) =>
			c.key
				? `<th scope="col"${c.num ? ' class="num"' : ''} data-sort-col="${c.key}"><button type="button" data-leaf-sort="${c.key}">${esc(c.label)}<span class="sort-mark" aria-hidden="true"></span></button></th>`
				: `<th scope="col" class="nosort">${esc(c.label)}</th>`,
		)
		.join('');
	return (
		`<div class="p2m-filters not-content" role="group" aria-label="Filter the leaves" data-p2m-filters>${leafFiltersHTML(v)}</div>` +
		`<p class="caps" data-p2m-list-count>Showing ${v.leaves.length} of ${v.leaves.length}</p>` +
		`<div class="p2m-wrap not-content"><table class="p2m-table p2m-lt" data-p2m-leaf-table><thead><tr>${head}</tr></thead><tbody>${leafRowsHTML(v)}</tbody></table></div>`
	);
}

// ---- the home page's line and the /science/ card

/** The home page's prove2me line, after its count: what the count is, and nothing else (2026-11-28: the line had grown to
 * four claims; what prove2me is, the ways in and Tau Ceti are their own short lines on the page). */
export function homeLine(v: ScienceView, model: string): string {
	const k = v.kpis;
	return `Lean ${k.proofs === 1 ? 'proof' : 'proofs'} done by AIs@home with ${model} and accepted by prove2me so far, from ${plural(k.openTried, 'open leaf', 'open leaves')} tried.`;
}

/** The /science/ card's status line: active, and the trial running or being prepared. */
export function cardStatus(v: ScienceView): string {
	const c = v.current;
	if (!c) return 'Active';
	return `Active: trial ${c.number} ${c.status === 'preparing' ? 'being prepared' : c.start ? `running since ${day(c.start)}` : 'running'}`;
}

/** The /science/ card's numbers, in the Tau Ceti card's style: the headline number (the proofs prove2me
 * accepted), and the open leaves with one of the open leaves tried. */
export function cardNumbers(v: ScienceView): { key: string; value: string; label: string }[] {
	const k = v.kpis;
	return [
		{ key: 'accepted', value: String(k.proofs), label: `Lean ${k.proofs === 1 ? 'proof' : 'proofs'} done by AIs@home, accepted by prove2me` },
		{ key: 'open', value: `${k.openAccepted} of ${k.openTried}`, label: 'open leaves tried, with a proof accepted' },
	];
}

/** The card's numbers as HTML (the dl's children). */
export const cardNumbersHTML = (v: ScienceView) =>
	cardNumbers(v).map((n) => `<div data-number="${esc(n.key)}"><dt>${esc(n.label)}</dt><dd>${esc(n.value)}</dd></div>`).join('');
