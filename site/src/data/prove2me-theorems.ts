// The proved theorems (/science/prove2me/theorems/): every leaf prove2me accepted a proof of, with what it cost, from
// the same records as the prove2me page (prove2me-records.ts: the build's history for trials 1 to 5, the gateway's
// public campaigns, results and tasks from trial 6 on). Nothing here is typed in: the counts, the denominator and the
// three costs are computed from the records, by the build and again by the browser every minute, with the same
// renderers (every value escaped), so the two never say different things.
//
// One definition of a proof runs through the page: a submission of ours that prove2me's machine check accepted
// (`counts.proofs`). The headline is it; the open leaves, the submissions line, the charts, the per-trial bars and the
// all-in costs all count the same proofs. A reuse (the gateway's `reuse` record on a result: the leaf was closed by a
// theorem already proved on prove2me, which our submission pointed to) is one of them, listed and marked as such; it
// has no run, so it has no cost of its own and is not in the median of a proof's own tasks. Our own check passing is not
// prove2me's acceptance and is not counted here (the prove2me page has it, labelled as ours).
//
// SPDX-License-Identifier: Apache-2.0
import { esc } from './html';
import { FROZEN_THROUGH, day, hhmm, theoremURL } from './prove2me-current';
import { compact } from './prove2me-live';
import { acceptedSeries, type AcceptedSeries } from './prove2me-chart';
import { allRuns, openLeavesOf, scienceView, type History, type Records, type RunRec, type SubRec } from './prove2me-records';
import { nice } from './pressure-chart';
import { plainTitle } from './prove2me-view';
import { tokCount } from './prove2me-trials';
import type { TheoremCard } from './og-card';

/** From this trial on, the trials ran only leaves we judged easy or moderate (the page says so beside every count). */
export const SELECTED_FROM = 11;
/** The median per proof counts the proofs whose tasks the gateway holds, from trial 6 on. */
export const MEDIAN_FROM = FROZEN_THROUGH + 1;
export const THEOREMS_PATH = '/science/prove2me/theorems/';
export const theoremPath = (leaf: string) => `${THEOREMS_PATH}${leaf}/`;
/** A leaf id that may name a page (p2m- and 6 or 8 hex digits). */
export const pageLeaf = /^p2m-[0-9a-f]{6}([0-9a-f]{2})?$/;

/** Where "Contribute your GPU" leads, and who can join today: one place to change both (the run-a-node page now; the
 * BOINC join page once that is open). */
export const CONTRIBUTE = {
	url: '/node/',
	label: 'Contribute your GPU →',
	requirement:
		'A GPU with 16 GB or more can help: NVIDIA, or AMD in BOINC. 16 GB cards take the work that fits about 80k tokens of context; the longest proof sessions (about 180k) need 24 GB.',
} as const;

/** One trial's open leaves tried and its proofs prove2me accepted (the per-trial chart). */
export interface TrialBar {
	trial: number;
	/** Open leaves of the trial: those it ran (calibration leaves left out) and those an accepted reuse from it closed. */
	tried: number;
	/** Submissions from the trial that prove2me accepted (reuses included). */
	accepted: number;
}

/** One accepted submission. */
export interface TheoremRow {
	leaf: string;
	alias: string;
	kind: 'proof' | 'reuse';
	/** The Lean name; `title` prove2me's title (it may be the Lean name again). */
	theorem: string;
	title: string;
	/** The theorem's page on prove2me (its statement). */
	url: string;
	trial: number;
	submitted_at: string;
	verdict_at: string | null;
	/** Model hours of the leaf's own tasks in the trial that proved it; null for a reuse (no run). */
	hours: number | null;
	/** Tokens computed by those tasks; `exact` false when a task's count is missing (a lower bound). */
	tokens: number | null;
	/** What those tasks wrote (output tokens) and read without the cache's re-reads (prompt tokens); null for a reuse. */
	output: number | null;
	prompt: number | null;
	exact: boolean;
	reuses?: SubRec['reuses'];
}
/** GPU-hours over proofs: hours / proofs, null with no proof. */
export interface CostLine {
	hours: number;
	proofs: number;
	perProof: number | null;
	/** The trials it covers. */
	from: number;
	to: number;
}
export interface TheoremsView {
	source: 'build' | 'live';
	updated: string;
	/** Accepted, newest verdict first. */
	theorems: TheoremRow[];
	counts: {
		submitted: number;
		/** Every accepted submission; the same number as `proofs`. */
		accepted: number;
		rejected: number;
		pending: number;
		error: number;
		/** The headline: every accepted submission. Of them, those that close their leaf by reuse. */
		proofs: number;
		reused: number;
		openTried: number;
		/** Open leaves tried with an accepted proof. */
		openAccepted: number;
		/** From SELECTED_FROM on: the open leaves tried, and how many of them prove2me accepted a proof of. */
		selected: { from: number; to: number; tried: number; accepted: number };
	};
	costs: {
		/** The median and 90th percentile of a proof's own model hours (MEDIAN_FROM on); null with no proof. `n` of the
		 * `of` proofs: those closed by reuse (`reused`: no run, so no cost of their own), those of trials before
		 * MEDIAN_FROM (`early`, their trials) and those without a recorded run (`noRun`) are left out.
		 * `output`: the median of the same proofs' output tokens (null when none has a count). */
		median: { value: number; p90: number; output: number | null; n: number; of: number; reused: number; early: { n: number; trials: number[] }; noRun: number; from: number; to: number } | null;
		/** All-in from SELECTED_FROM on: every model hour of those trials over their accepted proofs. */
		recent: CostLine;
		/** All-in over every trial and outline probe round. */
		overall: CostLine;
	};
	lastTrial: number;
	/** Accepted proofs, counted up over time (prove2me-chart.ts; reuses included, as in the headline). */
	series: AcceptedSeries | null;
	/** Every trial with a run, oldest first. */
	perTrial: TrialBar[];
}

const sum = <T>(xs: T[], f: (x: T) => number) => xs.reduce((a, x) => a + f(x), 0);
/** The q-quantile of sorted values (linear between neighbours). */
export function quantile(sorted: number[], q: number): number {
	if (!sorted.length) return NaN;
	const i = (sorted.length - 1) * q;
	const lo = Math.floor(i), hi = Math.ceil(i);
	return sorted[lo] + (sorted[hi] - sorted[lo]) * (i - lo);
}

/** The run that proved a submission's leaf in its trial (the proof's own tasks), if the records have one. */
function runOf(runs: RunRec[], s: SubRec): RunRec | undefined {
	const rs = runs.filter((r) => r.leaf === s.leaf && r.trial === s.trial);
	return rs.find((r) => r.proved) ?? rs[0];
}

/** The page's model: the build's history alone (`live` null) or with the gateway's records. */
export function theoremsView(h: History, live: Records | null): TheoremsView {
	const v = scienceView(h, live);
	const runs = live ? allRuns(h, live) : h.runs;
	const subs = v.submissions;
	const accepted = subs.filter((s) => s.verdict === 'accepted');
	const theorems = accepted
		.map((s): TheoremRow => {
			const run = s.kind === 'proof' ? runOf(runs, s) : undefined;
			return {
				leaf: s.leaf, alias: s.alias, kind: s.kind, theorem: s.theorem, title: s.title, url: theoremURL.test(s.url) ? s.url : '', trial: s.trial,
				submitted_at: s.submitted_at, verdict_at: s.verdict_at, hours: run ? run.model_min / 60 : null, tokens: run ? run.computed : null, output: run ? run.output : null, prompt: run ? run.prompt : null,
				exact: run?.exact ?? true, ...(s.reuses ? { reuses: s.reuses } : {}),
			};
		})
		.sort((a, b) => (b.verdict_at ?? b.submitted_at).localeCompare(a.verdict_at ?? a.submitted_at) || b.leaf.localeCompare(a.leaf));
	const proofs = theorems.filter((t) => t.kind === 'proof');
	const lastTrial = v.kpis.lastTrial;
	const real = v.trials.filter((t) => !t.probe && t.all.runs > 0);
	const firstTrial = Math.min(...real.map((t) => t.number), lastTrial);

	const counted = proofs.filter((t) => t.trial >= MEDIAN_FROM && t.hours !== null);
	const own = counted.map((t) => t.hours!).sort((a, b) => a - b);
	const ownOutput = counted.filter((t) => t.output !== null && Number.isFinite(t.output)).map((t) => t.output!).sort((a, b) => a - b);
	const ownTrials = counted.map((t) => t.trial);
	const early = proofs.filter((t) => t.trial < MEDIAN_FROM);
	const line = (from: number): CostLine => {
		const hours = sum(v.trials.filter((t) => t.number >= from), (t) => t.model_min) / 60;
		// all-in: every accepted proof from those trials, the reuses too (their probes' and trials' hours are in `hours`)
		const n = theorems.filter((t) => t.trial >= from).length;
		return { hours, proofs: n, perProof: n ? hours / n : null, from, to: lastTrial };
	};
	const selectedOpen = openLeavesOf(runs, subs, SELECTED_FROM);
	const reuses = accepted.filter((s) => s.kind === 'reuse');
	return {
		source: v.source,
		updated: v.updated,
		theorems,
		counts: {
			submitted: subs.length,
			accepted: accepted.length,
			rejected: subs.filter((s) => s.verdict === 'rejected').length,
			pending: subs.filter((s) => s.verdict === 'pending').length,
			error: subs.filter((s) => s.verdict === 'error').length,
			proofs: theorems.length,
			reused: theorems.length - proofs.length,
			openTried: v.kpis.openTried,
			openAccepted: v.kpis.openAccepted,
			selected: { from: SELECTED_FROM, to: lastTrial, tried: selectedOpen.size, accepted: theorems.filter((t) => t.trial >= SELECTED_FROM && selectedOpen.has(t.leaf)).length },
		},
		costs: {
			median: own.length
				? {
						value: quantile(own, 0.5), p90: quantile(own, 0.9), output: ownOutput.length ? quantile(ownOutput, 0.5) : null, n: own.length, of: theorems.length, reused: theorems.length - proofs.length,
						early: { n: early.length, trials: [...new Set(early.map((t) => t.trial))].sort((a, b) => a - b) },
						noRun: proofs.length - own.length - early.length, from: Math.min(...ownTrials), to: Math.max(...ownTrials),
					}
				: null,
			recent: line(SELECTED_FROM),
			overall: line(firstTrial),
		},
		lastTrial,
		series: acceptedSeries(v),
		perTrial: real
			.map((t) => ({
				trial: t.number,
				tried: new Set([...runs.filter((r) => r.trial === t.number && r.group === 'open').map((r) => r.leaf), ...reuses.filter((s) => s.trial === t.number).map((s) => s.leaf)]).size,
				accepted: theorems.filter((p) => p.trial === t.number).length,
			}))
			.sort((a, b) => a.trial - b.trial),
	};
}

// ---- the renderers (HTML strings, every value escaped)

/** GPU-hours as the page writes them: two decimals under 10, one above. */
export const gpuH = (h: number | null) => (h === null || !Number.isFinite(h) ? '–' : h < 10 ? h.toFixed(2) : h.toFixed(1));
const trials = (a: number, b: number) => (a === b ? `trial ${a}` : `trials ${a} to ${b}`);
const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;
/** A theorem's name for people: prove2me's title without TeX, else the Lean name. */
export const nameOf = (t: Pick<TheoremRow, 'title' | 'theorem' | 'leaf'>) => plainTitle(t.title || '') || t.theorem || t.leaf;
/** A theorem's name cut to 70 characters, for its page's title, description and share card text. */
export const shortName = (t: Pick<TheoremRow, 'title' | 'theorem' | 'leaf'>) => {
	const name = nameOf(t);
	return name.length > 70 ? `${name.slice(0, 69)}…` : name;
};
/** Cut to `n` characters at a word, with "…". */
export function cut(s: string, n: number): string {
	if (s.length <= n) return s;
	const head = s.slice(0, n - 1);
	const space = head.lastIndexOf(' ');
	return `${(space > n * 0.6 ? head.slice(0, space) : head).replace(/[\s,;:.—–-]+$/, '')}…`;
}
/** A theorem page's <title> is at most this long (what a search result shows before it cuts the title). */
export const TITLE_MAX = 60;
type TitleOf = Pick<TheoremRow, 'title' | 'theorem' | 'leaf' | 'kind'>;
/** The source paper's title of a theorem, when the build knows it (prove2me-statements.ts). */
export type PaperOf<T extends TitleOf = TitleOf> = (t: T) => string | null | undefined;
// no " | AIs@home": the name of the theorem is what people search for, and every character of it counts (search results
// name the site beside the title anyway)
const titleTail = (t: TitleOf) => (t.kind === 'reuse' ? ' – Lean 4 theorem' : ' – Lean 4 proof');
/** What a prove2me title names the result by in its paper ("Lemma 3.3", "§4", "Eq. (139)"): the part before its " — "
 * or ": ", page references dropped; null when the title has none, or the part is long (then it is the statement). */
export function resultLabel(title: string): string | null {
	const m = /^(.{2,70}?)(?: — | – |: )/.exec(plainTitle(title || ''));
	if (!m) return null;
	const label = m[1]
		.replace(/\s*\((?:PDF |continued )[^)]*\)/g, '')
		.replace(/,?\s*\(?(?:PDF )?pp?\. ?[\w.]+(?:[–-][\w.]+)?\)?/g, '')
		.replace(/[\s,;]+$/, '')
		.trim();
	return label.length >= 2 && label.length <= 40 && !/[=<>≤≥∈]/.test(label) ? label : null;
}
/** A theorem page's <title>, not escaped. With the source paper's title known and a result label in prove2me's title:
 * "Lemma 3.3, <the paper's title, cut> – Lean 4 proof", which names what people search for; else the theorem's name,
 * cut to fit TITLE_MAX. `withLeaf` names the leaf too (for two theorems whose titles would be the same). */
export function pageTitle(t: TitleOf, withLeaf = false, paper?: string | null): string {
	const tail = withLeaf ? ` (${t.leaf})${titleTail(t)}` : titleTail(t);
	const label = paper ? resultLabel(t.title) : null;
	if (paper && label) {
		const room = TITLE_MAX - tail.length - label.length - 2;
		if (room >= 20) return `${label}, ${cut(paper, room)}${tail}`;
	}
	return `${cut(nameOf(t), TITLE_MAX - tail.length)}${tail}`;
}
/** A theorem page's <title>, escaped: Starlight writes a head entry's content as raw HTML, and the title comes from
 * prove2me's users through the gateway. */
export const headTitle = (t: TitleOf, withLeaf = false, paper?: string | null) => esc(pageTitle(t, withLeaf, paper));
/** Every theorem page's <title> (escaped), by leaf: each its own, the leaf named where two would be the same. */
export function headTitles<T extends TitleOf>(pages: T[], paperOf: PaperOf<T> = () => null): Map<string, string> {
	const seen = new Map<string, number>();
	const plain = (t: T) => pageTitle(t, false, paperOf(t));
	for (const t of pages) seen.set(plain(t), (seen.get(plain(t)) ?? 0) + 1);
	return new Map(pages.map((t) => [t.leaf, headTitle(t, seen.get(plain(t))! > 1, paperOf(t))]));
}
/** The most a page's meta description holds before search results cut it. */
export const DESCRIPTION_MAX = 155;
/** A theorem page's description, in DESCRIPTION_MAX characters: what the theorem is, then who proved it and when
 * prove2me accepted it. With the source paper known it leads with the result and its paper ("Lemma 3.3 of “Paper”",
 * prove2me's statement after it where there is room), or the name (45 characters at least) and the paper (20), else
 * the name alone. */
export function pageDescription(t: TitleOf & Pick<TheoremRow, 'verdict_at' | 'submitted_at'>, model: string, paper?: string | null): string {
	const at = day(t.verdict_at ?? t.submitted_at);
	const reuse = t.kind === 'reuse';
	const tail = reuse ? ` Closed by reuse of a theorem already proved on prove2me, ${at}.` : ` Lean 4 proof by ${model} on AIs@home, accepted by prove2me on ${at}.`;
	const ended = (h: string) => (/[.…!?]$/.test(h) ? h : `${h}.`);
	const name = nameOf(t).trim();
	if (paper) {
		const room = DESCRIPTION_MAX - tail.length - 1;
		const label = resultLabel(t.title);
		if (label) {
			const lead = `${label} of “${cut(paper, Math.max(20, room - label.length - 6))}”`;
			const plain = plainTitle(t.title), at0 = plain.indexOf(label);
			// prove2me's statement after the label and its separator ("Lemma 4 — <this>")
			const rest = at0 < 0 ? '' : plain.slice(at0 + label.length).replace(/^[^—–:]*[—–:]\s*/, '').trim();
			const left = room - lead.length - 2;
			const head = rest && left >= 20 ? `${lead}: ${cut(rest, left)}` : lead;
			if (head.length <= room) return `${ended(head)}${tail}`;
		}
		const frame = ' From “”.'.length;
		const nameRoom = Math.min(name.length, Math.max(45, room - frame - paper.length));
		const paperRoom = room - nameRoom - frame;
		if (paperRoom >= 20) return `${ended(cut(name, nameRoom))} From “${cut(paper, paperRoom)}”.${tail}`;
	}
	return `${ended(cut(name, DESCRIPTION_MAX - tail.length - 1))}${tail}`;
}
const relationWord = (r?: string) => (r === 'part' ? 'part of' : r === 'import' ? 'imports' : 'same statement as');

/** "64 submissions: 62 accepted, 1 rejected, 1 not judged": every submission once, by what became of it. */
export function submissionsText(c: TheoremsView['counts']): string {
	const parts = [
		`${c.proofs} accepted`,
		c.rejected ? `${c.rejected} rejected` : '',
		c.error ? `${c.error} not judged` : '',
		c.pending ? `${c.pending} waiting` : '',
	].filter(Boolean);
	return `${plural(c.submitted, 'submission')}: ${parts.join(', ')}`;
}

/** The number under the headline (the dl's children; the headline has the proofs): the open leaves with an accepted
 * proof, of those tried. The submissions and the reuses have no cell: beside the headline they read as a second count
 * of proofs. `--kpis` is the number of cells. */
export function theoremKpisHTML(v: TheoremsView): { html: string; n: number } {
	const c = v.counts;
	const cells = [
		`<div data-kpi="open"><dt>open leaves with an accepted proof, of ${c.openTried} tried</dt><dd>${c.openAccepted}</dd></div>`,
	].filter(Boolean);
	return { html: cells.join(''), n: cells.length };
}

/** What the counts mean: the denominator and the selection from trial 11 on, in words. */
export function selectionText(v: TheoremsView): string {
	const s = v.counts.selected;
	const tail = s.tried
		? ` In ${trials(s.from, s.to)}, prove2me accepted proofs of ${s.accepted} of the ${plural(s.tried, 'open leaf', 'open leaves')} tried.`
		: '';
	return (
		`From trial ${s.from} on, the trials ran only leaves we judged easy or moderate, so the faster count and the lower cost since then reflect that choice, not only the model.` +
		tail +
		` Every attempt counts, the failed ones too: the prove2me page lists every leaf and every run.`
	);
}

/** The one sentence on reuse, under "What the count means": how many of the proofs close their leaf with a theorem
 * already proved on prove2me, in the records' own terms (a result's `reuse`: relation same, part or import). '' with
 * none. */
export function reuseText(v: TheoremsView): string {
	const n = v.counts.reused;
	if (!n) return '';
	return (
		`${n} of the ${plural(v.counts.proofs, 'proof')} ${n === 1 ? 'closes its leaf' : 'close their leaf'} with a theorem already proved on prove2me: the leaf has the same statement as that theorem, ` +
		`is a part of it or follows by importing it, our submission pointed to it, and prove2me accepted it. Each is marked in the list below; it had no run of its own, so it has no cost of its own.`
	);
}

/** Which proofs the median counts, and why that is fewer than the headline when it is: "57 of the 59 proofs, trials 6 to
 * 16 (the 2 of trials 3 and 5 are left out: before trial 6 the gateway’s task records are not the source)". */
export function medianScope(m: NonNullable<TheoremsView['costs']['median']>): string {
	const out = [
		m.reused ? `the ${m.reused} closed by reusing a theorem ${m.reused === 1 ? 'has' : 'have'} no run` : '',
		m.early.n ? `the ${plural(m.early.n, 'proof')} of ${m.early.trials.length === 1 ? 'trial' : 'trials'} ${m.early.trials.join(m.early.trials.length === 2 ? ' and ' : ', ')} ${m.early.n === 1 ? 'is' : 'are'} left out: before trial ${MEDIAN_FROM} the gateway’s task records are not the source` : '',
		m.noRun ? `${plural(m.noRun, 'proof')} without a recorded run` : '',
	].filter(Boolean);
	const n = m.n === m.of ? plural(m.n, 'proof') : `${m.n} of the ${plural(m.of, 'proof')}`;
	return `${n}, ${trials(m.from, m.to)}${out.length ? ` (${out.join('; ')})` : ''}`;
}

/** The three costs (the dl's children). */
export function costsHTML(v: TheoremsView): string {
	const m = v.costs.median, r = v.costs.recent, o = v.costs.overall;
	const cell = (key: string, value: string, label: string, sub: string) =>
		`<div data-cost="${key}"><dt>${esc(label)}<span class="sub">${esc(sub)}</span></dt><dd>${esc(value)}</dd></div>`;
	return [
		cell(
			'median', m ? gpuH(m.value) : '–', 'GPU-hours per proof, median',
			m ? `Each accepted proof’s own tasks in the trial that proved it; ${medianScope(m)}; 90% took at most ${gpuH(m.p90)}.` : 'No accepted proof yet.',
		),
		cell(
			'recent', gpuH(r.perProof), `GPU-hours per proof, all-in, ${trials(r.from, r.to)}`,
			`Every task of those trials, failed leaves and calibration leaves included: ${gpuH(r.hours)} GPU-hours over ${plural(r.proofs, 'accepted proof')}.`,
		),
		cell(
			'overall', gpuH(o.perProof), `GPU-hours per proof, all-in, ${trials(o.from, o.to)}`,
			`Every trial and outline probe since the first: ${gpuH(o.hours)} GPU-hours over ${plural(o.proofs, 'accepted proof')}.`,
		),
	].join('');
}

const pageLink = (t: TheoremRow, pages: ReadonlySet<string>, text: string) =>
	pages.has(t.leaf) ? `<a href="${esc(theoremPath(t.leaf))}">${esc(text)}</a>` : esc(text);
/** What a reuse reused, as HTML: "imports <a>Name</a> by author". */
const reuseWhat = (t: TheoremRow) => {
	const r = t.reuses;
	return r?.theorem
		? `${relationWord(r.relation)} ${r.url && theoremURL.test(r.url) ? `<a href="${esc(r.url)}">${esc(r.theorem)}</a>` : esc(r.theorem)}${r.author ? ` by ${esc(r.author)}` : ''}`
		: 'a theorem already proved on prove2me';
};
const reuseLine = (t: TheoremRow) => (t.kind === 'reuse' ? `<span class="sub" data-reuses>Closed by reuse: ${reuseWhat(t)}.</span>` : '');
/** prove2me's page of the theorem: its statement, until this page has its own. */
const statementLink = (t: TheoremRow) => (t.url ? `<a href="${esc(t.url)}" data-statement>statement on prove2me →</a>` : '–');

/** The table's rows, newest accepted first. `pages`: the leaves with a page of their own (built ones). */
export function theoremRowsHTML(v: TheoremsView, pages: ReadonlySet<string>): string {
	return v.theorems
		.map((t) => {
			const at = t.verdict_at ?? t.submitted_at;
			return (
				`<tr data-theorem-leaf="${esc(t.leaf)}" data-kind="${t.kind}">` +
				`<th scope="row">${pageLink(t, pages, t.leaf)}${t.alias ? `<span class="sub" title="The id the trials used">${esc(t.alias)}</span>` : ''}</th>` +
				`<td class="thm"><span class="name">${pageLink(t, pages, nameOf(t))}</span>${t.theorem && t.theorem !== nameOf(t) ? `<code class="lean">${esc(t.theorem)}</code>` : ''}${reuseLine(t)}` +
				`<span class="sub">${statementLink(t)}</span></td>` +
				`<td data-label="Accepted" class="when"><time datetime="${esc(at)}">${esc(day(at))}</time><span class="sub"><a href="/science/prove2me/#trial-${t.trial}">Trial ${t.trial}</a></span></td>` +
				`<td data-label="GPU-hours" class="num" data-cell="hours">${t.kind === 'reuse' ? 'reuse' : gpuH(t.hours)}` +
				`<span class="sub" data-cell="tokens" title="Tokens computed">${t.tokens === null ? '' : `${t.exact ? '' : '≥ '}${esc(compact(t.tokens))} tok`}</span></td>` +
				`</tr>`
			);
		})
		.join('');
}

/** Where the page's numbers are from, short (2026-11-28): the browser's live read or the build's read of the gateway. */
export function updatedText(v: TheoremsView, from: 'live' | 'build' = 'live'): string {
	if (from === 'live') return `Live, updated ${hhmm(v.updated)}.`;
	return `As of the site’s build, ${day(v.updated)}, ${hhmm(v.updated)}.`;
}

// ---- the headline, the call to action and the per-trial chart

/** The headline: the number, what it is, and the one line under it that says what it is out of. */
export function headline(v: TheoremsView, model: string): { number: number; what: string; scope: string } {
	const c = v.counts;
	return {
		number: c.proofs,
		what: `Lean 4 ${c.proofs === 1 ? 'proof' : 'proofs'} done by AIs@home, with ${model}, an open-weight model on consumer GPUs, and accepted by prove2me’s machine check.`,
		scope:
			`Proofs of ${c.openAccepted} of the ${c.openTried} open leaves tried. ${submissionsText(c)}. ` +
			`From trial ${c.selected.from} on, we chose only leaves we judged easy or moderate.`,
	};
}

/** The headline as HTML (the block's children): the number, the line under it, and the scope line linked to the detail. */
export function headlineHTML(v: TheoremsView, model: string): string {
	const h = headline(v, model);
	return (
		`<p class="th-hero-n" data-th-headline-n>${h.number}</p>` +
		`<p class="th-hero-what">${esc(h.what)}</p>` +
		`<p class="th-hero-scope" data-th-scope>${esc(h.scope)} <a href="#counts">What the count means →</a></p>`
	);
}

/** A proof page's own number for the call to action: "This proof took 23,000 output tokens."; null for a reuse or a
 * proof without a recorded run. */
export function ctaCost(t: Pick<TheoremRow, 'kind' | 'output' | 'exact'>): string | null {
	if (t.kind !== 'proof' || t.output === null || !Number.isFinite(t.output)) return null;
	return `This proof took ${t.exact ? '' : 'at least '}${tokCount(t.output)} output tokens.`;
}

/** The call to action (the block's children): an opening line, the proof's own number on a proof page, the link and
 * who can join today (CONTRIBUTE). `open`: on the page of a leaf without an accepted proof, the call is to help prove
 * this one (unless a run `proved` it already), with what its attempts took so far. */
export function ctaHTML(t?: Pick<TheoremRow, 'kind' | 'output' | 'exact'>, open?: { output: number; proved?: boolean }): string {
	const cost = open ? (open.output > 0 ? `Its attempts so far took ${tokCount(open.output)} output tokens.` : null) : t ? ctaCost(t) : null;
	return (
		`<p class="th-cta-head">${open && !open.proved ? 'Your GPU could help prove this one.' : 'Your GPU could help prove the next lemma.'}</p>` +
		(cost ? `<p class="th-cta-hours" data-th-cta-cost>${esc(cost)}</p>` : '') +
		`<p class="th-cta-go"><a href="${esc(CONTRIBUTE.url)}" data-th-contribute>${esc(CONTRIBUTE.label)}</a> <span class="th-cta-req">${esc(CONTRIBUTE.requirement)}</span></p>`
	);
}

/** The line over the list: every accepted leaf, one per proof. */
export function listCountText(v: TheoremsView): string {
	const c = v.counts;
	return `${plural(v.theorems.length, 'leaf', 'leaves')}, newest first, one per accepted proof${c.reused ? ` (${c.reused} closed by reuse, marked)` : ''}.`;
}

/** What the per-trial chart says, for its aria-label. */
export function trialBarsSummary(bars: TrialBar[]): string {
	if (!bars.length) return 'No trial yet.';
	const tried = bars.reduce((a, b) => a + b.tried, 0), acc = bars.reduce((a, b) => a + b.accepted, 0);
	return `Per trial, open leaves tried and proofs prove2me accepted, trials ${bars[0].trial} to ${bars[bars.length - 1].trial}: ${acc} accepted of ${tried} open leaves tried in all.`;
}

/** The per-trial chart as SVG, `W` pixels wide: a bar of the open leaves tried per trial, the accepted proofs over it,
 * a dashed line where the easy and moderate leaves begin (SELECTED_FROM). In the look of the site's other charts. */
export function trialBarsSVG(bars: TrialBar[], W = 640, from = SELECTED_FROM): string {
	W = Math.max(Math.round(W), 240);
	const H = 170, L = 30, R = 8, T = 18, B = 22;
	const top = nice(Math.max(1, ...bars.map((b) => b.tried)));
	const y = (v: number) => T + (H - T - B) * (1 - v / top);
	const slot = (W - L - R) / Math.max(1, bars.length);
	const bw = Math.max(4, Math.min(28, slot * 0.7));
	const out: string[] = [];
	for (const f of [0, 0.5, 1]) {
		const yy = y(top * f);
		out.push(`<line x1="${L}" x2="${W - R}" y1="${yy}" y2="${yy}" class="${f ? 'grid' : 'base'}"/>`, `<text x="${L - 6}" y="${yy + 4}" class="tick" text-anchor="end">${Math.round(top * f)}</text>`);
	}
	const every = Math.ceil(bars.length / Math.max(1, Math.floor((W - L - R) / 22)));
	bars.forEach((b, i) => {
		const cx = L + slot * (i + 0.5), x0 = (cx - bw / 2).toFixed(1);
		if (b.trial === from && i > 0) out.push(`<line x1="${(cx - slot / 2).toFixed(1)}" x2="${(cx - slot / 2).toFixed(1)}" y1="${T - 12}" y2="${H - B}" class="trial"/>`, `<text x="${(cx - slot / 2 + 4).toFixed(1)}" y="${T - 4}" class="tick">easy and moderate leaves from here</text>`);
		const title = `<title>${esc(`Trial ${b.trial}: ${b.accepted} accepted of ${b.tried} open leaves tried`)}</title>`;
		out.push(`<rect x="${x0}" y="${y(b.tried).toFixed(1)}" width="${bw.toFixed(1)}" height="${(y(0) - y(b.tried)).toFixed(1)}" class="bar-tried">${title}</rect>`);
		if (b.accepted) out.push(`<rect x="${x0}" y="${y(b.accepted).toFixed(1)}" width="${bw.toFixed(1)}" height="${(y(0) - y(b.accepted)).toFixed(1)}" class="bar-acc">${title}</rect>`);
		if (i % every === 0 || i === bars.length - 1) out.push(`<text x="${cx.toFixed(1)}" y="${H - 6}" class="tick" text-anchor="middle">${b.trial}</text>`);
	});
	return `<svg viewBox="0 0 ${W} ${H}" width="${W}" height="${H}" role="img" aria-label="${esc(trialBarsSummary(bars))}" xmlns="http://www.w3.org/2000/svg">${out.join('')}</svg>`;
}

/** The per-trial chart's numbers as table rows, oldest first. */
export const trialBarRowsHTML = (bars: TrialBar[]) =>
	bars.map((b) => `<tr><td class="num">${b.trial}</td><td class="num">${b.tried}</td><td class="num">${b.accepted}</td></tr>`).join('');

// ---- one theorem's page

/** What a leaf's box adds to the leaf's own numbers: the median proof's output tokens (TheoremsView costs.median),
 * which attempt proved it, and prove2me's tags as words (prove2me-statements.ts topics). */
export interface FactsMore {
	median?: number | null;
	attempts?: number | null;
	topics?: readonly string[];
}

export const factRow = (key: string, label: string, value: string) => `<div data-fact="${key}"><dt>${esc(label)}</dt><dd>${value}</dd></div>`;

/** The box of a leaf's page (the children of [data-th-facts]), the same two parts on both kinds of leaf. "What it
 * cost": output tokens as the figure, prompt tokens second, the median proof's output tokens to set them against, and
 * GPU-hours as one small line. "Record": the rows given, then the leaf's id and its topics. Every value escaped by the
 * caller or here. */
export function factsBoxHTML(cost: { output: string; prompt: string | null; hours?: number | null; title?: string }, record: string[], leaf: { id: string; alias?: string }, more: FactsMore = {}): string {
	const median = more.median !== null && more.median !== undefined && Number.isFinite(more.median) ? more.median : null;
	const topics = more.topics ?? [];
	return (
		`<h3 class="th-box-h">${esc(cost.title ?? 'What it cost')}</h3>` +
		`<dl class="th-cost">${factRow('output', 'Output tokens', cost.output)}${cost.prompt === null ? '' : factRow('prompt', 'Prompt tokens', cost.prompt)}</dl>` +
		(median === null ? '' : `<p class="th-cost-line" data-fact="median">The median proof took ${esc(tokCount(median))} output tokens.</p>`) +
		(cost.hours && cost.hours > 0 ? `<p class="th-cost-line th-cost-small" data-fact="hours">About ${esc(gpuH(cost.hours))} GPU-hours on the nodes that served it.</p>` : '') +
		`<h3 class="th-box-h">Record</h3>` +
		`<dl class="th-record">${record.join('')}` +
		factRow('leaf', 'Leaf', `<code>${esc(leaf.id)}</code>${leaf.alias && leaf.alias !== leaf.id ? ` (${esc(leaf.alias)} in the trials)` : ''}`) +
		(topics.length ? factRow('topics', 'Topics', esc(topics.join(', '))) : '') +
		`</dl>`
	);
}

/** The box of one accepted leaf: what its proof cost and its record (factsBoxHTML). */
export function theoremFactsHTML(t: TheoremRow, more: FactsMore = {}): string {
	const at = t.verdict_at ?? t.submitted_at;
	const reuse = t.kind === 'reuse';
	const trial = `<a href="/science/prove2me/#trial-${t.trial}">${more.attempts ? 'trial' : 'Trial'} ${t.trial}</a>`;
	return factsBoxHTML(
		{
			output: reuse ? '– (no run: closed by reuse)' : t.output === null ? '–' : `${t.exact ? '' : '≥ '}${esc(tokCount(t.output))}`,
			prompt: t.prompt === null ? null : esc(tokCount(t.prompt)),
			hours: reuse ? null : t.hours,
		},
		[
			factRow('accepted', 'Accepted', `<time datetime="${esc(at)}">${esc(day(at))}, ${esc(hhmm(at))}</time>`),
			...(reuse ? [factRow('kind', 'Proof', 'Closed by reuse of a theorem already proved on prove2me')] : []),
			more.attempts && !reuse ? factRow('attempts', 'Attempts', `${more.attempts}, in ${trial}`) : factRow('trial', 'Trial', trial),
		],
		{ id: t.leaf, alias: t.alias },
		reuse ? { ...more, median: null } : more,
	);
}

/** The heading of a leaf page's call to contribute: to help prove this one on the page of a leaf still open. */
export const helpHead = (open = false) => (open ? 'Help prove this one' : 'Help prove the next one');

/** Where a theorem's page sits, for its visible breadcrumbs and their JSON-LD (theorems-jsonld.ts): Science, prove2me,
 * the proved theorems, the theorem. */
export const theoremCrumbs = (t: Pick<TheoremRow, 'title' | 'theorem' | 'leaf'>) => [
	{ name: 'Science', path: '/science/' },
	{ name: 'prove2me', path: '/science/prove2me/' },
	{ name: 'Proved theorems', path: THEOREMS_PATH },
	{ name: shortName(t), path: theoremPath(t.leaf) },
];

/** A theorem's paper by its Lean name, when nothing better is known: the name's first namespace ("GeneralQPA" of
 * "GeneralQPA.lemma_S4_8"), which prove2me's users give each paper's statements. */
export const namespaceOf = (t: Pick<TheoremRow, 'theorem'>) => (/^([A-Za-z][\w']*)\.\S/.exec(t.theorem ?? '')?.[1] ?? null);

/** The neighbours of a theorem's page: the next newer and the next older accepted leaf with a page of their own, and
 * the others from the same paper (`paperOf`: the paper's key, else the Lean namespace), newest first, at most `max`. */
export function theoremNeighbours<T extends Pick<TheoremRow, 'leaf' | 'theorem'>>(pages: T[], leaf: string, paperOf: (t: T) => string | null = namespaceOf, max = 12) {
	const i = pages.findIndex((t) => t.leaf === leaf);
	if (i < 0) return { newer: null, older: null, samePaper: [] as T[] };
	const key = paperOf(pages[i]);
	return {
		newer: i > 0 ? pages[i - 1] : null,
		older: i < pages.length - 1 ? pages[i + 1] : null,
		samePaper: key ? pages.filter((t, j) => j !== i && paperOf(t) === key).slice(0, max) : [],
	};
}

/** On a reused leaf's own page: what the accepted proof reused ("imports <a>Name</a> by author"). */
export const theoremReuseHTML = (t: TheoremRow) => reuseWhat(t);

/** One theorem's share card. */
export function cardOf(t: TheoremRow): TheoremCard {
	const at = t.verdict_at ?? t.submitted_at;
	return {
		kicker: t.kind === 'reuse' ? `Closed by reuse · ${day(at)}` : `Accepted by prove2me · ${day(at)}`,
		title: nameOf(t),
		mono: t.theorem !== nameOf(t) ? t.theorem : t.leaf,
		facts: t.kind === 'reuse'
			? [{ label: 'Trial', value: String(t.trial) }, { label: 'Model run', value: 'none' }, { label: 'Leaf', value: t.leaf }]
			: [
					{ label: 'Output tokens', value: t.output === null ? '–' : tokCount(t.output) },
					{ label: 'Trial', value: String(t.trial) },
					{ label: 'Prompt tokens', value: t.prompt === null ? '–' : tokCount(t.prompt) },
				],
	};
}

/** The list's share card. */
export function listCardOf(v: TheoremsView): TheoremCard {
	return {
		kicker: `Proved theorems · as of ${day(v.updated)}`,
		title: `${v.counts.proofs} Lean proofs done by AIs@home, accepted by prove2me`,
		mono: `${v.counts.proofs} of ${v.counts.submitted} submissions accepted`,
		facts: [
			{ label: 'GPU-h per proof, median', value: gpuH(v.costs.median?.value ?? null) },
			{ label: `All-in, trials ${v.costs.recent.from}+`, value: gpuH(v.costs.recent.perProof) },
			{ label: 'All-in, every trial', value: gpuH(v.costs.overall.perProof) },
		],
	};
}

// ---- the JSON export

/** The page's data as JSON: the counts, the costs with what they cover, and every accepted leaf. */
export function theoremsJSON(v: TheoremsView, site: string, model: string) {
	return {
		about:
			`Leaves of prove2me (theorems from research papers, stated in Lean 4) that AIs@home proved with ${model}, an open model on its network, and that prove2me accepted. ` +
			`Computed from the gateway's public records (${site}/v1/projects/prove2me/results, /campaigns and /v1/tasks?project=prove2me) at the site's build; the page reads them live.`,
		updated: v.updated,
		source: v.source === 'live' ? 'gateway' : 'build',
		definitions: {
			gpu_hours: 'The time the model spent generating, summed over a run’s tasks (model minutes / 60). Lean checks and runner time are not counted; tasks cancelled before they finished are missing from the counts.',
			median: `The median of each accepted proof’s own model hours (the leaf’s tasks in the trial that proved it), trial ${MEDIAN_FROM} on; "output" is the median of the same proofs’ output tokens. A proof that closes its leaf by reuse has no run and is not in it.`,
			all_in: 'Every model hour of the trials in range (failed leaves, calibration leaves and outline probes included) over the proofs accepted from them, those by reuse included.',
			selection: `From trial ${SELECTED_FROM} on, the trials ran only leaves judged easy or moderate.`,
			reuse: 'A leaf closed by reuse: it has the same statement as a theorem already proved on prove2me, is a part of it or follows by importing it; our submission pointed to that theorem and prove2me accepted it. Counted as a proof (kind "reuse" in the list); it has no run, so no cost of its own.',
			counts: 'proofs: submissions that prove2me accepted, reuses included (the headline); accepted: the same number; reused: how many of them close their leaf by reuse; openTried: leaves a trial ran as open leaves, and leaves closed by an accepted reuse; openAccepted: those of them with an accepted proof; submitted = proofs + rejected + error + pending.',
		},
		counts: v.counts,
		costs: v.costs,
		theorems: v.theorems.map((t) => ({
			leaf: t.leaf, alias: t.alias || null, kind: t.kind, theorem: t.theorem, title: t.title, prove2me_url: t.url || null, page: `${site}${theoremPath(t.leaf)}`,
			trial: t.trial, submitted_at: t.submitted_at, accepted_at: t.verdict_at, gpu_hours: t.hours === null ? null : Math.round(t.hours * 1000) / 1000,
			tokens_computed: t.tokens, tokens_exact: t.exact, ...(t.reuses ? { reuses: t.reuses } : {}),
		})),
	};
}
