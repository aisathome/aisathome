// The live network strip's numbers (components/LiveStats.astro). Pure, unit-tested (tests/live-stats.test.ts).
// SPDX-License-Identifier: Apache-2.0

const plain = new Intl.NumberFormat('en', { maximumFractionDigits: 0 });
const short = new Intl.NumberFormat('en', { notation: 'compact', minimumSignificantDigits: 3, maximumSignificantDigits: 3 });

/** Under 1000 as is (2, 999); from 1000 on short with three digits: 1.00K, 19.7K, 1.25B, 12.5B, 125B. */
export const liveNumber = (n: number) => (n < 1000 ? plain : short).format(n);

const nat = (n: unknown): n is number => typeof n === 'number' && Number.isInteger(n) && n >= 0;

/** "8 of 9": the GPU slots in use of those on the nodes online (/v1/stats `nodes.busy` and `nodes.slots`), or '' when
 * the answer has no such counts or no slot is online. */
export function slotsBusy(nodes: unknown): string {
	const { busy, slots } = (nodes ?? {}) as { busy?: unknown; slots?: unknown };
	return nat(busy) && nat(slots) && slots > 0 && busy <= slots ? `${busy} of ${slots}` : '';
}

const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];

/** The heading over the totals: "Since 6 October 2026" from /v1/stats `total.since` (a UTC day, YYYY-MM-DD), or
 * "Since the network started" without one. */
export function sinceLabel(since: unknown): string {
	const m = typeof since === 'string' ? /^(\d{4})-(\d\d)-(\d\d)$/.exec(since) : null;
	const month = m ? MONTHS[Number(m[2]) - 1] : undefined;
	const day = m ? Number(m[3]) : 0;
	return m && month && day >= 1 && day <= 31 ? `Since ${day} ${month} ${m[1]}` : 'Since the network started';
}

/** The label of the tokens total where it stands alone: "Tokens since 6 October 2026", or "Tokens processed" when the
 * answer names no first day. */
export function tokensSince(since: unknown): string {
	const s = sinceLabel(since);
	return s === sinceLabel(undefined) ? 'Tokens processed' : `Tokens since ${s.slice('Since '.length)}`;
}
