// A trial's cap per leaf, as its public record states it. The gateway's campaign has no field for it: the cap is in
// the campaign's own text, in one of three sentences the trials have used ("5 easy or moderate with a hard cap of 360,000
// completion tokens a leaf and 25 moderate-hard with a hard cap of 450,000"; before that, the same with "a hard 2.0
// GPU-h per-leaf cap" and "a hard 2.5 GPU-h cap"; and, for a trial with one cap for every leaf, "30 hard leaves (...),
// each with a hard cap of 450,000 completion tokens"). Read strictly: a text that says it any other way has no cap
// here, and the page then shows none. A cap is shown in the unit its trial states it in, never converted.
// A third class joined on ("... and 5 hard with a hard cap of ...") is such another way: the two-class sentence
// would leave its cap out, so the text is not read. What a leaf may use past its cap to finish is not its cap.
//
// A leaf's class (easy, moderate, moderate-hard, hard) is its tasks' public label `rubric_class`; with the trial's
// cap it gives the leaf's own cap. A calibration leaf's tasks carry no class, so it has none here.
//
// SPDX-License-Identifier: Apache-2.0
import { tokCount } from './prove2me-trials';

export interface LeafCap {
	unit: 'tokens' | 'gpu_h';
	/** The cap of easy and moderate leaves, and how many the trial has. */
	low: { n: number; cap: number };
	/** The cap of moderate-hard leaves (and of hard ones with `hard`), and how many the trial has. */
	high: { n: number; cap: number };
	/** Whether the trial's text counts hard leaves with the moderate-hard ones. */
	hard: boolean;
	/** One cap for every leaf, whatever its class ("each with a hard cap of ..."): `low` and `high` both hold it. */
	each?: boolean;
}

const TOKENS = /\b(\d+) easy or moderate(?: leaves)? with a hard cap of (\d{1,3}(?:,\d{3})+) completion tokens a leaf and (\d+) moderate-hard( or hard)?(?: leaves)? with a hard cap of (\d{1,3}(?:,\d{3})+)\b(?!,? and \d)/;
const GPU_H = /\b(\d+) easy or moderate(?: leaves)? with a hard (\d+(?:\.\d+)?) GPU-h per-leaf cap and (\d+) moderate-hard( or hard)?(?: leaves)? with a hard (\d+(?:\.\d+)?) GPU-h cap\b/;
// one cap for every leaf: the sentence names the trial's leaves, then "each with a hard cap of N completion tokens"
const EACH = /\bleaves\b[^.]*?, each with a hard cap of (\d{1,3}(?:,\d{3})+) completion tokens\b/;
const num = (s: string) => Number(s.replace(/,/g, ''));

/** The cap per leaf a campaign's text states, or null when it states none in the sentences above. */
export function capOf(text: string | null | undefined): LeafCap | null {
	const t = (text ?? '').replace(/\s+/g, ' ');
	for (const [re, unit] of [[TOKENS, 'tokens'], [GPU_H, 'gpu_h']] as const) {
		const m = re.exec(t);
		if (!m) continue;
		const cap: LeafCap = { unit, low: { n: Number(m[1]), cap: num(m[2]) }, high: { n: Number(m[3]), cap: num(m[5]) }, hard: !!m[4] };
		if (cap.low.cap > 0 && cap.high.cap > 0) return cap;
	}
	const e = EACH.exec(t);
	if (e && num(e[1]) > 0) return { unit: 'tokens', low: { n: 0, cap: num(e[1]) }, high: { n: 0, cap: num(e[1]) }, hard: true, each: true };
	return null;
}

/** The caps of the classes the trial has leaves of (both when it has none of either), smallest first. */
const capsOf = (c: LeafCap) => {
	const used = [c.low, c.high].filter((x) => x.n > 0);
	return [...new Set((used.length ? used : [c.low, c.high]).map((x) => x.cap))].sort((a, b) => a - b);
};
const amount = (c: LeafCap, v: number) => (c.unit === 'tokens' ? tokCount(v) : v.toFixed(1));
const unitWord = (c: LeafCap) => (c.unit === 'tokens' ? 'output tokens' : 'GPU-hours');

/** A trial's cap per leaf for its row: "360,000 or 450,000 output tokens", "2.0 or 2.5 GPU-hours"; '' without one. */
export const capText = (c: LeafCap | null) => (c ? `${capsOf(c).map((v) => amount(c, v)).join(' or ')} ${unitWord(c)}` : '');

/** The same in a sentence's words: "360,000 output tokens (450,000 for a moderate-hard or hard one)", "450,000 output
 * tokens"; '' without a cap. */
export function capWords(c: LeafCap | null): string {
	if (!c) return '';
	const caps = capsOf(c);
	return caps.length > 1 && c.low.n > 0 && c.high.n > 0
		? `${amount(c, c.low.cap)} ${unitWord(c)} (${amount(c, c.high.cap)} for a moderate-hard${c.hard ? ' or hard' : ''} one)`
		: `${amount(c, caps[0])} ${unitWord(c)}`;
}

/** A leaf's own cap in output tokens: its class's, in a trial capped in tokens (any class's in a trial with one cap for
 * every leaf); null where either is not known. */
export function leafCap(c: LeafCap | null, rubricClass: string | undefined): number | null {
	if (!c || c.unit !== 'tokens') return null;
	if (c.each) return rubricClass ? c.low.cap : null;
	if (rubricClass === 'easy' || rubricClass === 'moderate') return c.low.cap;
	if (rubricClass === 'moderate-hard' || (rubricClass === 'hard' && c.hard)) return c.high.cap;
	return null;
}

/** Each leaf's own cap in a trial, by leaf id: the trial's cap for the leaf's class (its tasks' label rubric_class).
 * Empty without a cap in tokens; a leaf whose tasks name no class has none. */
export function leafCaps(c: LeafCap | null, trial: string, tasks: { labels: Record<string, string> }[]): Map<string, number> {
	const caps = new Map<string, number>();
	if (!c || c.unit !== 'tokens') return caps;
	for (const x of tasks) {
		if (x.labels.trial !== trial || !x.labels.leaf || !x.labels.rubric_class) continue;
		const cap = leafCap(c, x.labels.rubric_class);
		if (cap === null) caps.delete(x.labels.leaf);
		else caps.set(x.labels.leaf, cap);
	}
	return caps;
}
