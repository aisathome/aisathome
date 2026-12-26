// The leaderboard's rows (components/VolunteerBoard.astro, on /leaderboard/ and the home page), from the gateway's
// public GET /v1/stats/credit (gateway credit_http.go). The gateway lists an account only when it has a username on
// aisathome.org, which is the person's consent to appear; an account without one counts in `anonymous` and is never
// sent by name. A BOINC account that is not linked to an aisathome.org account has no row at all: its BOINC name never
// reaches this answer. Rows are drawn with textContent, never as HTML. Pure, unit-tested (tests/leaderboard.test.ts).
// SPDX-License-Identifier: Apache-2.0

/** One named volunteer, as the gateway ranks them (by credit in total). */
export interface BoardRow {
	rank: number;
	name: string;
	nodes: number;
	today: number;
	recentAverage: number;
	total: number;
}
export interface Board {
	updated: Date;
	rows: BoardRow[];
	/** Volunteers with credit and no username: counted, never named. Null when the answer has no such count. */
	anonymous: { count: number; credit: number } | null;
}

export const CREDIT_URL = '/v1/stats/credit';

const ok = (n: unknown): n is number => typeof n === 'number' && Number.isFinite(n) && n >= 0;

/** The answer as a board, or null when it is not the gateway's (no time, no list). A row without a name, or with a
 * number missing, is left out: a row is shown whole or not at all. */
export function parseBoard(d: unknown): Board | null {
	const v = d as { updated?: unknown; top?: unknown; anonymous?: { count?: unknown; credit?: unknown } } | null;
	const updated = new Date(typeof v?.updated === 'string' ? v.updated : NaN);
	if (!v || !Array.isArray(v.top) || Number.isNaN(updated.getTime())) return null;
	const rows: BoardRow[] = [];
	for (const r of v.top as Record<string, unknown>[]) {
		if (typeof r?.name !== 'string' || !r.name.trim()) continue;
		const { rank, nodes, today, recent_average: recentAverage, total_credit: total } = r;
		if (![rank, nodes, today, recentAverage, total].every(ok)) continue;
		rows.push({ rank, name: r.name, nodes, today, recentAverage, total } as BoardRow);
	}
	const a = v.anonymous;
	return { updated, rows, anonymous: ok(a?.count) && ok(a?.credit) ? { count: a.count, credit: a.credit } : null };
}

const whole = new Intl.NumberFormat('en', { maximumFractionDigits: 0 });
const small = new Intl.NumberFormat('en', { maximumFractionDigits: 1 });

/** Credit as the site writes it: one decimal under 100, whole numbers from there (1,286,440). */
export const creditText = (n: number) => (n < 100 ? small : whole).format(n);

/** The line on who is counted and not named, or null when there is nobody. */
export function anonymousLine(a: Board['anonymous']): string | null {
	if (!a || a.count <= 0) return null;
	return `${whole.format(a.count)} more volunteer${a.count === 1 ? ' has' : 's have'} credit and no username: ${creditText(a.credit)} credit together, counted and not named.`;
}

/** "13:45": the time of the numbers, UTC. */
export const hhmm = (at: Date) => `${String(at.getUTCHours()).padStart(2, '0')}:${String(at.getUTCMinutes()).padStart(2, '0')}`;

/** The cells of a row, in the table's column order, each with the label a phone shows beside it. */
export const COLUMNS = ['#', 'Volunteer', 'Nodes', 'Credit today', 'Recent average a day', 'Credit in total'] as const;
export const cells = (r: BoardRow): string[] => [
	String(r.rank), r.name, whole.format(r.nodes), creditText(r.today), creditText(r.recentAverage), creditText(r.total),
];
