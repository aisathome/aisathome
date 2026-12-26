// Who served a leaf's tasks (prove2me-proof.ts) on fixed data: the records of 2026-11-27 (tests/fixtures) and the build's
// history. The tasks are those of the leaf's run as its page lists them (prove2me-leaf.ts), counted here from the raw
// records; who served each task comes from the gateway's `served_by` only, by public name or the kind of GPU, a dash
// when it is not recorded, and the build's HTML never holds a name.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import nov27 from './fixtures/prove2me-records-2026-11-27.json';
import type { Records } from '../src/data/prove2me-records';
import { recordsOf, withoutServed } from '../src/data/prove2me-build';
import { parseTasks, servedOf, type ServedRow } from '../src/data/prove2me-current';
import { servedCellHTML, servedLabel } from '../src/data/prove2me-live';
import { servedSummary, servedSummaryHTML } from '../src/data/prove2me-proof';
import { computeFrom } from '../src/data/prove2me-page';
import { attemptsHTML, attemptsView } from '../src/data/prove2me-attempts';

const live = () => recordsOf(nov27)!;
type RawTask = { id: string; role: string | null; steps: number | null; labels: Record<string, string> };
const rawTasks = (nov27 as unknown as { tasks: { tasks: RawTask[] } }).tasks.tasks;
const LEAF = 'p2m-057d7f';
const TRIAL = 15;
const mine = rawTasks.filter((t) => t.labels.trial === `t${TRIAL}` && t.labels.leaf === LEAF);

/** The leaf's run in its trial, with its tasks, as its page has it from `rec`. */
const runOf = (rec: Records) => computeFrom(rec, 'file').leaves.get(LEAF)!.runs.find((r) => r.campaign === `t${TRIAL}`)!;

/** The records with served_by set on tasks by id. */
function withServed(by: Record<string, unknown>): Records {
	const r = live();
	return { ...r, tasks: { ...r.tasks, tasks: r.tasks.tasks.map((t) => (t.id in by ? { ...t, served_by: servedOf(by[t.id]) } : t)) } };
}

test('served_by is read as the gateway sends it; anything else is dropped, the task kept', () => {
	const ok = [{ name: 'ada', class: 'volunteer', nodes: 2, requests: 30 }, { name: null, class: 'pilot', nodes: 1, requests: 3 }];
	assert.deepEqual(servedOf(ok), ok);
	assert.deepEqual(servedOf([{ name: "O'Neil", class: 'trusted', nodes: 1, requests: 1, extra: 'x' }]), [{ name: "O'Neil", class: 'trusted', nodes: 1, requests: 1 }]);
	for (const bad of [null, [], {}, 'ada', [{ name: '<b>x</b>', class: 'volunteer', nodes: 1, requests: 1 }], [{ name: 'ada', class: 'gpu', nodes: 1, requests: 1 }],
		[{ name: 'ada', class: 'volunteer', nodes: 0, requests: 1 }], [{ name: 'ada', class: 'volunteer', nodes: 1, requests: -1 }], [{ name: 'ab', class: 'volunteer', nodes: 1, requests: 1 }],
		[{ name: 7, class: 'volunteer', nodes: 1, requests: 1 }], [{ class: 'volunteer', nodes: 1, requests: 1 }]])
		assert.equal(servedOf(bad), null, JSON.stringify(bad));
	const page = { updated: '2026-11-28T10:00:00Z', tasks: [
		{ ...nov27.tasks.tasks[0], id: 'a', served_by: ok },
		{ ...nov27.tasks.tasks[0], id: 'b', served_by: [{ name: 'x<y', class: 'volunteer', nodes: 1, requests: 1 }] },
		{ ...nov27.tasks.tasks[0], id: 'c' },
	] };
	const v = parseTasks(page)!;
	assert.deepEqual(v.tasks.map((t) => [t.id, t.served_by]), [['a', ok], ['b', null], ['c', undefined]]);
});

test('a GPU in words: its owner’s public name, else only the kind of GPU', () => {
	const row = (r: Partial<ServedRow>): ServedRow => ({ name: null, class: 'volunteer', nodes: 1, requests: 1, ...r });
	assert.equal(servedLabel(row({ name: 'ada' })), 'ada');
	assert.equal(servedLabel(row({ name: 'ada', nodes: 3 })), 'ada (3 GPUs)');
	assert.equal(servedLabel(row({})), 'a volunteer’s GPU');
	assert.equal(servedLabel(row({ nodes: 2 })), '2 volunteers’ GPUs');
	assert.equal(servedLabel(row({ class: 'pilot' })), 'a volunteer’s GPU through BOINC');
	assert.equal(servedLabel(row({ class: 'trusted' })), 'a GPU of the maintainer');
});

test('who served: named by username only, otherwise the kind of GPU; summed over the tasks listed; escaped', () => {
	const [a, b, c] = mine.filter((t) => t.role !== 'assembly');
	const asm = mine.find((t) => t.role === 'assembly')!;
	const rec = withServed({
		[a.id]: [{ name: "O'Neil", class: 'volunteer', nodes: 1, requests: 20 }, { name: null, class: 'pilot', nodes: 1, requests: 2 }],
		[b.id]: [{ name: "O'Neil", class: 'volunteer', nodes: 2, requests: 5 }],
		[c.id]: [{ name: null, class: 'volunteer', nodes: 1, requests: 4 }],
	});
	const rows = runOf(rec).detail!.rows;
	assert.deepEqual(rows.map((r) => r.id).sort(), mine.map((t) => t.id).sort());
	const s = servedSummary(rows);
	assert.deepEqual(s.rows, [
		{ name: "O'Neil", class: 'volunteer', nodes: 2, requests: 25 },
		{ name: null, class: 'volunteer', nodes: 1, requests: 4 },
		{ name: null, class: 'pilot', nodes: 1, requests: 2 },
	]);
	assert.equal(s.calls, 31);
	const ran = mine.filter((t) => t.role !== 'assembly' && (t.steps ?? 0) > 0 && ![a.id, b.id, c.id].includes(t.id)).length;
	assert.equal(s.unknown, ran);
	// over several tasks one GPU and two look alike: the summary counts no GPUs
	const line = servedSummaryHTML(rows);
	assert.match(line, /^<p class="th-served" data-th-served="31">Served by <strong data-named>O&#39;Neil<\/strong> \(25 calls\), <strong>volunteers’ GPUs<\/strong> \(4\) and <strong>volunteers’ GPUs through BOINC<\/strong> \(2\)/);
	const cell = (id: string) => servedCellHTML(rows.find((r) => r.id === id)!);
	assert.match(cell(a.id), /^<td data-label="Served by" class="served" data-served="22" title="O&#39;Neil: 20 model calls; a volunteer’s GPU through BOINC: 2 model calls"><span class="srv" data-named>O&#39;Neil <span class="calls">\(20\)<\/span><\/span><span class="srv">a volunteer’s GPU through BOINC <span class="calls">\(2\)<\/span><\/span><\/td>$/);
	assert.match(cell(b.id), /<span class="srv" data-named>O&#39;Neil \(2 GPUs\)<\/span><\/td>$/);
	assert.match(cell(asm.id), /class="served none" data-served="" title="The assembly runs no model">–/);
	// nothing but the public fields reaches the page
	assert.doesNotMatch(line + rows.map((r) => servedCellHTML(r)).join(''), /acct-|"nodes"|undefined|null/);
});

test('records from before served_by: a dash for every task, never a guess, and the line says so', () => {
	const rows = runOf(live()).detail!.rows;
	assert.ok(rows.length > 0 && rows.every((r) => !r.served));
	assert.equal(servedSummaryHTML(rows), '<p class="th-served" data-th-served="none">No record of which GPU served these tasks.</p>');
	assert.equal(servedSummaryHTML([{ role: 'asm', steps: null }]), '<p class="th-served" data-th-served="none">No model calls recorded.</p>');
	for (const r of rows) assert.match(servedCellHTML(r), /class="served none" data-served=""/);
});

test('the build never names anyone: its records lose served_by, and the section it draws waits for the browser', () => {
	const [a] = mine.filter((t) => t.role === 'outline');
	const rec = withServed({ [a.id]: [{ name: 'ada', class: 'volunteer', nodes: 1, requests: 3 }] });
	assert.ok(rec.tasks.tasks.some((t) => t.served_by));
	const built = withoutServed(rec);
	assert.ok(built.tasks.tasks.every((t) => !('served_by' in t)));
	assert.ok(rec.tasks.tasks.some((t) => t.served_by), 'the records it was given are left as they were');
	// the section's HTML holds no name even from records that have them: the browser's script puts them in
	for (const from of [built, rec]) {
		const html = attemptsHTML(attemptsView([runOf(from)], { kind: 'proof', trial: TRIAL }), () => null);
		assert.doesNotMatch(html, /ada/);
		assert.equal([...html.matchAll(/data-th-served="later">Which GPU served each task shows here once the page has read the gateway’s records\./g)].length, 1);
		assert.equal([...html.matchAll(/class="served none" data-served="" title="Shown once the page has read the gateway’s records">–/g)].length, mine.filter((t) => t.role !== 'assembly').length);
	}
	// the fixed records hold none either
	assert.ok((nov27 as unknown as { tasks: { tasks: object[] } }).tasks.tasks.every((t) => !('served_by' in t)));
});
