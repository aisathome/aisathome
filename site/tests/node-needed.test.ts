// "Is my GPU needed right now?" (node-needed.ts): the line from the gateway's open tasks and nodes online.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { NEEDED_TASKS_URL, neededView } from '../src/data/node-needed';

const golden = (file: string) => JSON.parse(readFileSync(new URL(`../../gateway/testdata/public/${file}`, import.meta.url), 'utf8'));
const tasks = (states: string[], next: string | null = null) => ({ updated: '2026-11-28T13:45:10Z', projects: ['prove2me'], tasks: states.map((state) => ({ state })), next });
const stats = (online: unknown) => ({ nodes: { online } });

test('tasks waiting: yes, with the counts, the nodes online and the time', () => {
	const v = neededView(tasks(['queued', 'queued', 'leased']), stats(12))!;
	assert.equal(v.verdict, 'Yes');
	assert.equal(v.text, '2 science tasks are waiting and 1 is running, as of 13:45 UTC. 12 nodes are online.');
	assert.equal(neededView(tasks(['queued']), stats(1))!.text, '1 science task is waiting and 0 are running, as of 13:45 UTC. 1 node is online.');
});

test('nothing waiting: not this minute, and never a yes', () => {
	const running = neededView(tasks(['leased', 'leased']), stats(3))!;
	assert.equal(running.verdict, 'Not this minute');
	assert.equal(running.text, 'No science task is waiting; 2 are running, as of 13:45 UTC. 3 nodes are online. The work comes in trials, and the next one needs GPUs again.');
	const idle = neededView(tasks([]))!;
	assert.equal(idle.verdict, 'Not this minute');
	assert.match(idle.text, /^No science task is waiting or running, as of 13:45 UTC\. The work comes in trials/);
});

test('a full page gives the sum, as "or more"', () => {
	const v = neededView(tasks(['queued', 'leased', 'queued'], 'cursor'), stats(0))!;
	assert.equal(v.verdict, 'Yes');
	assert.equal(v.text, '3 or more science tasks are waiting or running, as of 13:45 UTC. 0 nodes are online.');
});

test('without usable stats the nodes are left out; without usable tasks there is no line', () => {
	for (const s of [undefined, null, {}, stats('2'), stats(-1), stats(1.5)]) assert.equal(neededView(tasks(['queued']), s)!.text, '1 science task is waiting and 0 are running, as of 13:45 UTC.');
	for (const t of [null, 'no', {}, { tasks: [], updated: 'never' }, { tasks: 'x', updated: '2026-11-28T13:45:10Z' }, tasks(['done'])]) assert.equal(neededView(t, stats(2)), null);
});

test('the gateway\'s own answers give a line', () => {
	// tasks.json lists every state; the page asks for the open ones only
	const all = golden('tasks.json');
	const open = { ...all, tasks: all.tasks.filter((t: { state: string }) => t.state === 'queued' || t.state === 'leased') };
	assert.ok(open.tasks.length > 0);
	const v = neededView(open, golden('stats.json'))!;
	assert.match(v.text, /waiting/);
	assert.match(v.text, /2 nodes are online\.$/);
	assert.match(NEEDED_TASKS_URL, /state=queued,leased/);
});

test('the short line of a leaf\'s page: the proof tasks waiting, in the same counts', () => {
	assert.equal(neededView(tasks(['queued', 'queued', 'leased']), stats(12))!.waiting, '2 proof tasks are waiting for a free GPU.');
	assert.equal(neededView(tasks(['queued']))!.waiting, '1 proof task is waiting for a free GPU.');
	assert.equal(neededView(tasks(['leased', 'leased']))!.waiting, 'No proof task is waiting right now; 2 are running. The next trial needs GPUs again.');
	assert.equal(neededView(tasks(['leased']))!.waiting, 'No proof task is waiting right now; 1 is running. The next trial needs GPUs again.');
	assert.equal(neededView(tasks([]))!.waiting, 'No proof task is waiting right now. The next trial needs GPUs again.');
	assert.equal(neededView(tasks(['queued', 'leased', 'queued'], 'cursor'))!.waiting, '3 or more proof tasks are waiting or running.');
});
