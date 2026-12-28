// The pages' reads of the gateway (poll.ts): a failed read is tried again soon, then the interval takes over.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { poll, RETRY_MS, type Clock } from '../src/data/poll';

/** A clock that runs nothing by itself: the test fires the timers. */
function fakeClock(visible = true) {
	let next = 1;
	const timeouts = new Map<number, { f: () => void; ms: number }>();
	const intervals: { f: () => void; ms: number }[] = [];
	const clock: Clock = {
		setTimeout: (f, ms) => (timeouts.set(next, { f, ms }), next++),
		clearTimeout: (t) => void timeouts.delete(t as number),
		setInterval: (f, ms) => (intervals.push({ f, ms }), next++),
		visible: () => visible,
	};
	return {
		clock,
		pending: () => [...timeouts.values()].map((t) => t.ms),
		fireTimeout: async () => {
			const [id, t] = [...timeouts.entries()][0];
			timeouts.delete(id);
			t.f();
			await new Promise((r) => setImmediate(r));
		},
		tick: async () => {
			intervals.forEach((i) => i.f());
			await new Promise((r) => setImmediate(r));
		},
		intervals,
	};
}

test('a read that works waits for the interval', async () => {
	const c = fakeClock();
	let reads = 0;
	await poll(async () => (reads++, true), 60000, c.clock);
	assert.equal(reads, 1);
	assert.deepEqual(c.pending(), []);
	assert.deepEqual(c.intervals.map((i) => i.ms), [60000]);
	await c.tick();
	assert.equal(reads, 2);
});

test('a failed first read is tried again after each retry wait, then left to the interval', async () => {
	const c = fakeClock();
	let reads = 0;
	await poll(async () => (reads++, false), 60000, c.clock);
	for (const ms of RETRY_MS) {
		assert.deepEqual(c.pending(), [ms]);
		await c.fireTimeout();
	}
	assert.equal(reads, 1 + RETRY_MS.length);
	assert.deepEqual(c.pending(), [], 'no retry after the last wait');
	await c.tick();
	assert.equal(reads, 2 + RETRY_MS.length);
});

test('an exception is a failed read; a read that works afterwards resets the retries', async () => {
	const c = fakeClock();
	const results = [new Error('dropped'), true, false];
	await poll(async () => {
		const r = results.shift();
		if (r instanceof Error) throw r;
		return r ?? true;
	}, 60000, c.clock);
	assert.deepEqual(c.pending(), [RETRY_MS[0]]);
	await c.fireTimeout(); // works
	assert.deepEqual(c.pending(), []);
	await c.tick(); // fails again: the first wait again, not the second
	assert.deepEqual(c.pending(), [RETRY_MS[0]]);
});

test('a hidden page reads nothing on the timers', async () => {
	const c = fakeClock(false);
	let reads = 0;
	await poll(async () => (reads++, false), 60000, c.clock);
	await c.fireTimeout();
	await c.tick();
	assert.equal(reads, 1, 'only the first read, as the page loads');
});
