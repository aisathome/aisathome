// A running task's tokens against its cap: a scaffold that caps its tasks in completion tokens writes the cap on each
// task as the label `budget_tokens` (a decimal number, public in GET /v1/tasks like every label), and the gateway counts
// what the task wrote (`live.completion_tokens`). Both task tables show "120k of 360k tokens" on the running task's row:
// the table of every task in its Work cell, a leaf's table in its Result cell. A task without the label (a cap in
// minutes) renders exactly as before, and a label that is not a whole positive number is none.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { budgetOf, parseCurrent, parseTasks, taskTableRows, trialQueue, type PublicTask } from '../src/data/prove2me-current';
import { liveLeaves, taskTableHTML as leafTableHTML } from '../src/data/prove2me-live';
import { p2mTaskOptions } from '../src/data/prove2me-tasks';
import { budgetText, taskTableHTML } from '../src/data/task-table';

const L = 'p2m-abc123', S = `t48-${L}-s1`;
const live = { requests: 30, prompt_tokens: 900000, cached_tokens: 850000, completion_tokens: 120400, model_s: 1800, updated_at: '2026-12-21T10:00:00Z' };

/** One task of GET /v1/tasks of the leaf's outline 1. */
function task(id: string, role: string, state: PublicTask['state'], more: Partial<PublicTask> & { labels?: Record<string, string> } = {}): PublicTask {
	const { labels, ...rest } = more;
	return {
		project: 'prove2me', id, kind: 'p2m-v28', role, state, outcome: null, try: 1, parent: null, needs: [], retry_of: null, replaces: null,
		closed_by: null, labels: { trial: 't48', leaf: L, alias: 'N01', group: 'open', scaffold: 'v28', outline: '1', ...labels },
		steps: null, model_min: null, prompt_tokens: null, cached_tokens: null, completion_tokens: null,
		created_at: '2026-12-21T09:00:00Z', started_at: '2026-12-21T09:10:00Z', finished_at: null, updated_at: '2026-12-21T10:00:00Z', live: null, ...rest,
	};
}
const doc = parseCurrent({
	schema: 'prove2me-current/2', project: 'prove2me', updated_at: '2026-12-21T10:00:00Z',
	trial: { id: 't48', number: 48, scaffold: 'v28', start: '2026-12-21', status: 'running', description: '', budget: '' },
	leaves: [{ id: L, alias: 'N01', role: 'open', theorem: 'Example.theorem_one', url: 'https://prove2.me/theorems/abc12300-0000-4000-8000-000000000000' }],
	submissions: [],
})!;

const outline = task(S, 'outline', 'done', { outcome: 'outline', steps: 40, model_min: 20, prompt_tokens: 50000, cached_tokens: 400000, completion_tokens: 30000, finished_at: '2026-12-21T09:05:00Z' });
const hole = (budget?: string) =>
	task(`${S}-h02`, 'hole', 'leased', { parent: S, labels: { hole: '2', ...(budget === undefined ? {} : { budget_tokens: budget }) }, live });

/** The tasks as the page reads them from the gateway (parseTasks, as the browser and the build do). */
const read = (tasks: PublicTask[]) => {
	const v = parseTasks({ updated: '2026-12-21T10:00:00Z', tasks });
	assert.ok(v);
	assert.equal(v.dropped, 0, 'no task is dropped for its budget');
	return v;
};
const allTasksHTML = (tasks: PublicTask[]) => taskTableHTML(taskTableRows(read(tasks), doc), p2mTaskOptions({}));
const leafHTML = (tasks: PublicTask[]) => {
	const [leaf] = liveLeaves(trialQueue(read(tasks), doc), 't48');
	return leafTableHTML('N01', leaf.detail, 'Every task');
};
const strip = (html: string) => html.replace(/<span class="(?:tt-budget|sub)" data-budget="[^"]*"[^>]*>[^<]*<\/span>/g, '');

test('the words: k and M as the page writes token counts', () => {
	assert.equal(budgetText(120400, 360000), '120k of 360k tokens');
	assert.equal(budgetText(0, 360000), '0 of 360k tokens');
	assert.equal(budgetText(1_249_000, 1_500_000), '1.2M of 1.5M tokens');
});

test('a running task with a cap: "120k of 360k tokens" on its row in both tables, its exact numbers on hover', () => {
	const tasks = [outline, hole('360000')];
	const all = allTasksHTML(tasks);
	const row = /<tr [^>]*data-task-id="t48-p2m-abc123-s1-h02"[^>]*>[\s\S]*?<\/tr>/.exec(all)?.[0] ?? '';
	assert.match(row, /<td data-cell="work" class="tt-work"[^>]*>[^<]*<span class="tt-budget" data-budget="360000" data-used="120400" title="120,400 tokens written so far, of the task’s budget of 360,000">120k of 360k tokens<\/span><\/td>/);
	assert.equal((all.match(/data-budget=/g) ?? []).length, 1, 'only the running task has one');

	const leaf = leafHTML(tasks);
	const lrow = /<tr data-task="t48-p2m-abc123-s1-h02"[\s\S]*?<\/tr>/.exec(leaf)?.[0] ?? '';
	assert.match(lrow, /<td data-label="Result" class="result running">Running<span class="sub" data-budget="360000" data-used="120400" title="[^"]+">120k of 360k tokens<\/span><\/td>/);
	assert.equal((leaf.match(/data-budget=/g) ?? []).length, 1);
	// beside the budget, both tables are what they were without it
	assert.equal(strip(all), allTasksHTML([outline, hole()]));
	assert.equal(strip(leaf), leafHTML([outline, hole()]));
});

test('a running task before its first counted call: 0 of its budget', () => {
	const t = { ...hole('360000'), live: null };
	assert.match(allTasksHTML([outline, t]), /<span class="tt-budget" data-budget="360000" data-used="0"[^>]*>0 of 360k tokens<\/span>/);
	assert.match(leafHTML([outline, t]), /<span class="sub" data-budget="360000" data-used="0"[^>]*>0 of 360k tokens<\/span>/);
});

test('no label, a label that is not a whole positive number, or a task that no longer runs: nothing extra', () => {
	const plain = [allTasksHTML([outline, hole()]), leafHTML([outline, hole()])];
	for (const bad of [undefined, '', '0', '-5', '1.5', '360k', ' 360000', '0360000', '1e6', '9'.repeat(16)]) {
		const t = hole(bad);
		assert.equal(budgetOf(t), undefined, `budget ${JSON.stringify(bad)}`);
		assert.deepEqual([allTasksHTML([outline, t]), leafHTML([outline, t])], plain, `budget ${JSON.stringify(bad)} renders as before`);
	}
	// a finished task shows no budget, though its label stays
	const done = { ...hole('360000'), state: 'done' as const, outcome: 'proved', finished_at: '2026-12-21T10:30:00Z' };
	assert.equal(budgetOf(done), undefined);
	assert.doesNotMatch(allTasksHTML([outline, done]) + leafHTML([outline, done]), /data-budget|tokens<\/span>/);
});
