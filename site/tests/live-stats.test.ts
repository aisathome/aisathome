// The live network strip's number format (live-stats.ts): plain under 1000, three digits from there.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { liveNumber, sinceLabel, slotsBusy, tokensSince } from '../src/data/live-stats';

test('under 1000 a number stays plain; from 1000 on it is short with three digits', () => {
	const want: [number, string][] = [
		[0, '0'], [2, '2'], [999, '999'], [1000, '1.00K'], [19_700, '19.7K'], [999_999, '1.00M'],
		[1_000_000_000, '1.00B'], [1_250_000_000, '1.25B'], [12.5e9, '12.5B'], [125e9, '125B'],
	];
	for (const [n, s] of want) assert.equal(liveNumber(n), s, String(n));
});

test('the slots in use read "8 of 9", and nothing without both counts or without a slot', () => {
	assert.equal(slotsBusy({ busy: 8, slots: 9, online: 9 }), '8 of 9');
	assert.equal(slotsBusy({ busy: 0, slots: 3 }), '0 of 3');
	for (const bad of [null, undefined, {}, { busy: 1 }, { slots: 2 }, { busy: 0, slots: 0 }, { busy: 3, slots: 2 }, { busy: '1', slots: 2 }, { busy: 1.5, slots: 2 }]) {
		assert.equal(slotsBusy(bad), '', JSON.stringify(bad));
	}
});

test('the totals are headed by the day they start, when the answer names it', () => {
	assert.equal(sinceLabel('2026-10-06'), 'Since 6 October 2026');
	assert.equal(sinceLabel('2027-01-31'), 'Since 31 January 2027');
	for (const bad of [undefined, null, '', 'yesterday', '2026-13-01', '2026-10-00', 20261006, '2026-10-06T00:00:00Z']) {
		assert.equal(sinceLabel(bad), 'Since the network started', String(bad));
	}
});

test('the tokens total standing alone is labelled with its first day, or plainly without one', () => {
	assert.equal(tokensSince('2026-10-06'), 'Tokens since 6 October 2026');
	for (const bad of [undefined, null, '', '2026-13-01']) assert.equal(tokensSince(bad), 'Tokens processed', String(bad));
});
