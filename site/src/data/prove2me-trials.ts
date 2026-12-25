// The prove2me page's token and date helpers for its tables. Tokens (2026-11-17): the computed tokens
// lead (what the GPU worked through fresh: the model's reads without the cache, plus its writes); the reads again from
// the cache, most of an agent's reading, show only on hover as "with cache re-reads". Pure functions and no data, so
// the browser's script can import them.
//
// SPDX-License-Identifier: Apache-2.0

/** A trial's dates, short for a table: "7 Nov", "9–12 Nov", "30 Nov–2 Dec" (the year is in the trial's own list). */
export function shortSpan(t: { start: string; end: string }) {
	const m = (iso: string) => ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'][new Date(`${iso}T00:00:00Z`).getUTCMonth()];
	const d = (iso: string) => new Date(`${iso}T00:00:00Z`).getUTCDate();
	if (t.start === t.end) return `${d(t.start)} ${m(t.start)}`;
	return m(t.start) === m(t.end) ? `${d(t.start)}–${d(t.end)} ${m(t.end)}` : `${d(t.start)} ${m(t.start)}–${d(t.end)} ${m(t.end)}`;
}

/** The build's token counts: prompt tokens with the cache re-reads in them, of them from the cache, and written. */
export type Tok = { prompt_tokens: number; cached_tokens: number; output_tokens: number };
/** Tokens computed: read without the cache, plus written. */
export const computedTokens = (r: Tok) => r.prompt_tokens - r.cached_tokens + r.output_tokens;
/** Everything read (the cache re-reads included) and written. */
export const tokensWithCache = (r: Tok) => r.prompt_tokens + r.output_tokens;
export const sumTokens = (rs: Tok[]): Tok => ({
	prompt_tokens: rs.reduce((a, r) => a + r.prompt_tokens, 0),
	cached_tokens: rs.reduce((a, r) => a + r.cached_tokens, 0),
	output_tokens: rs.reduce((a, r) => a + r.output_tokens, 0),
});
const exact = (v: number) => new Intl.NumberFormat('en').format(v);
/** The hover text of a token count: computed, of them written, and the count with the cache re-reads. */
export const tokTitle = (r: Tok) =>
	`${exact(computedTokens(r))} tokens computed, ${exact(r.output_tokens)} of them written; ${exact(tokensWithCache(r))} with ${exact(r.cached_tokens)} cache re-reads`;
/** The same from the two totals (the gateway's tokens_computed and tokens_with_cache). */
export const tokTitleOf = (computed: number, withCache: number, exactCount = true) =>
	`${exactCount ? '' : 'At least: '}${exact(computed)} tokens computed; ${exact(withCache)} with the cache re-reads`;

// ---- output tokens lead (what the model wrote: completion tokens); prompt tokens (what it read, without the text the
// cache served again) are the second, smaller figure. GPU time is no cost figure on these pages.

/** A token count for people: exact under ten thousand, to the thousand below a million ("388,000"), then "1.3 M"
 * and, from a hundred million, "191 M". */
export const tokCount = (v: number) =>
	v >= 1e8 ? `${Math.round(v / 1e6)} M` : v >= 999_500 ? `${(v / 1e6).toFixed(1)} M` : v >= 1e4 ? exact(Math.round(v / 1e3) * 1e3) : exact(Math.round(v));

/** Output tokens and, under them, prompt tokens, as the content of a table cell: `output` null for no run ('–'),
 * `prompt` null where the records have no prompt count; `atLeast` when a task's count is missing. */
export function tokCellHTML(output: number | null, prompt: number | null, atLeast = false): string {
	if (output === null) return '–';
	return (
		`<span data-output="${output}">${atLeast ? '≥ ' : ''}${tokCount(output)}</span>` +
		(prompt === null ? '' : `<span class="sub" data-prompt="${prompt}">${tokCount(prompt)} prompt</span>`)
	);
}

/** The same in a sentence: "1.3 M output tokens (4.1 M prompt tokens)". */
export const tokWords = (output: number, prompt: number | null, atLeast = false) =>
	`${atLeast ? 'at least ' : ''}${tokCount(output)} output tokens${prompt === null ? '' : ` (${tokCount(prompt)} prompt tokens)`}`;

/** Said once where a table has both: what the two counts are. */
export const TOKENS_NOTE =
	'Output tokens are what the model wrote. Prompt tokens are what it read, without the text the cache served again.';
