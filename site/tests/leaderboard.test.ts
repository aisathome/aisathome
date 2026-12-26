// The leaderboard's rows (leaderboard.ts) from GET /v1/stats/credit: the gateway's own answer (gateway/testdata/public,
// which its test builds through the real handler), who is listed and who is not, and how the numbers are written.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { COLUMNS, anonymousLine, cells, creditText, hhmm, parseBoard } from '../src/data/leaderboard';

const golden = () => JSON.parse(readFileSync(new URL('../../gateway/testdata/public/credit.json', import.meta.url), 'utf8'));

test('the gateway’s answer: every named volunteer in its order, and the count of those without a name', () => {
	const d = golden();
	const b = parseBoard(d)!;
	assert.equal(b.rows.length, d.top.length);
	assert.deepEqual(b.rows[0], { rank: 1, name: 'Alice', nodes: 2, today: 1500, recentAverage: 149.5, total: 1500 });
	assert.deepEqual(b.rows.map((r) => r.name), d.top.map((r: { name: string }) => r.name));
	assert.deepEqual(b.anonymous, { count: d.anonymous.count, credit: d.anonymous.credit });
	assert.equal(b.updated.toISOString(), '2026-11-28T12:00:00.000Z');
	// Every key the rows read is in the answer: a key the gateway renames empties the board here, not on the site.
	assert.deepEqual(Object.keys(d.top[0]).sort(), ['name', 'nodes', 'rank', 'recent_average', 'today', 'total_credit']);
});

test('only an entry with a name is a row: no name, an empty one or a missing number leaves it out', () => {
	const row = { rank: 1, name: 'quietfan', total_credit: 10, today: 1, recent_average: 2, nodes: 1 };
	const d = {
		updated: '2026-11-28T12:00:00Z',
		top: [row, { ...row, rank: 2, name: '' }, { ...row, rank: 3, name: '   ' }, { ...row, rank: 4, name: null }, { ...row, rank: 5, name: undefined },
			{ ...row, rank: 6, name: 42 }, { ...row, rank: 7, name: 'tallowbyte', today: undefined }, { ...row, rank: 8, name: 'hexfern', nodes: -1 }, null, 'x',
			{ ...row, rank: 9, name: 'OldRig42' }],
	};
	assert.deepEqual(parseBoard(d)!.rows.map((r) => r.name), ['quietfan', 'OldRig42']);
	assert.equal(parseBoard(d)!.anonymous, null);
});

test('an answer that is not the gateway’s is no board', () => {
	for (const d of [null, undefined, 'x', {}, { top: [] }, { updated: 'soon', top: [] }, { updated: '2026-11-28T12:00:00Z' }, { updated: '2026-11-28T12:00:00Z', top: {} }]) {
		assert.equal(parseBoard(d), null, JSON.stringify(d));
	}
	assert.deepEqual(parseBoard({ updated: '2026-11-28T12:00:00Z', top: [] })!.rows, []);
});

test('a name is passed on as it is: the page writes it as text', () => {
	const name = '<img src=x onerror=alert(1)> & "Bob\'s"';
	const b = parseBoard({ updated: '2026-11-28T12:00:00Z', top: [{ rank: 1, name, total_credit: 1286440, today: 40035, recent_average: 38900.4, nodes: 3 }] })!;
	assert.deepEqual(cells(b.rows[0]!), ['1', name, '3', '40,035', '38,900', '1,286,440']);
	assert.equal(cells(b.rows[0]!).length, COLUMNS.length);
});

test('credit: one decimal under 100, whole from there; the time is UTC', () => {
	assert.deepEqual([0, 0.04, 12.55, 99.94, 100, 1234.5, 16520077.3].map(creditText), ['0', '0', '12.6', '99.9', '100', '1,235', '16,520,077']);
	assert.equal(hhmm(new Date('2026-11-28T03:07:59Z')), '03:07');
});

test('the line on volunteers without a username: a count and their credit, or nothing', () => {
	assert.equal(anonymousLine(null), null);
	assert.equal(anonymousLine({ count: 0, credit: 0 }), null);
	assert.equal(anonymousLine({ count: 1, credit: 50 }), '1 more volunteer has credit and no username: 50 credit together, counted and not named.');
	assert.equal(anonymousLine({ count: 20, credit: 11099945 }), '20 more volunteers have credit and no username: 11,099,945 credit together, counted and not named.');
});
