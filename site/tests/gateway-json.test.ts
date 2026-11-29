// The gateway's public JSON against the site's parsers. Each file in gateway/testdata/public/ is an answer the
// gateway's own test builds through the real handler (gateway/public_json_test.go keeps it true); here it goes through
// the parser the pages use. A test fails when the parser refuses the answer or drops an item, when the answer has a key
// the site neither names nor lists below as ignored (with the reason), or when the site names a key the answer lacks.
// A new field in the gateway therefore needs a decision here: the site reads it (its type names it), or it is ignored.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fetchAllTasks, parseTasks, type LiveCounters, type PublicTask, type ServedRow, type TasksView } from '../src/data/prove2me-current';

const golden = (file: string) => JSON.parse(readFileSync(new URL(`../../gateway/testdata/public/${file}`, import.meta.url), 'utf8'));

type Obj = Record<string, unknown>;
/** One level of an answer: its objects (every task, every live counter, ...), the keys the site names there, and the
 * keys it leaves on purpose, each with its reason. */
interface Level {
	at: string;
	objects: Obj[];
	names: string[];
	ignored: Record<string, string>;
}

/** What is wrong between the answer and the site, one line each. */
function drift(levels: Level[]): string[] {
	const out: string[] = [];
	for (const { at, objects, names, ignored } of levels) {
		const sent = new Set(objects.flatMap((o) => Object.keys(o)));
		for (const k of sent) {
			if (!names.includes(k) && !(k in ignored)) out.push(`${at}.${k}: sent, but the site neither reads it nor lists it as ignored`);
		}
		for (const k of names) if (!sent.has(k)) out.push(`${at}.${k}: the site reads it, the gateway does not send it`);
		for (const k of Object.keys(ignored)) if (!sent.has(k)) out.push(`${at}.${k}: listed as ignored, no longer sent`);
	}
	return out;
}

// The keys each TypeScript type names, written out; `satisfies` makes the typecheck fail when a list and its type
// differ, so a key added to a type is checked here too.
const taskKeys = Object.keys({
	project: 1, id: 1, kind: 1, role: 1, state: 1, outcome: 1, try: 1, parent: 1, needs: 1, retry_of: 1, replaces: 1, closed_by: 1, labels: 1,
	steps: 1, model_min: 1, prompt_tokens: 1, cached_tokens: 1, completion_tokens: 1, uncached_prompt_tokens: 1, tokens_computed: 1,
	tokens_with_cache: 1, created_at: 1, started_at: 1, finished_at: 1, updated_at: 1, live: 1, served_by: 1,
} satisfies Record<keyof PublicTask, 1>);
const liveKeys = Object.keys({ requests: 1, prompt_tokens: 1, cached_tokens: 1, completion_tokens: 1, model_s: 1, updated_at: 1 } satisfies Record<keyof LiveCounters, 1>);
const servedKeys = Object.keys({ name: 1, class: 1, nodes: 1, requests: 1 } satisfies Record<keyof ServedRow, 1>);
const pageKeys = [...Object.keys({ updated: 1, tasks: 1 } satisfies Record<keyof TasksView, 1>), 'next' /* walkPages */];

test('GET /v1/tasks: parseTasks takes the gateway answer whole', async () => {
	const d = golden('tasks.json');
	const v = parseTasks(d);
	assert.ok(v, 'parseTasks refused the answer');
	assert.equal(v.updated, d.updated);
	assert.deepEqual(v.tasks.map((t) => t.id), d.tasks.map((t: Obj) => t.id), 'parseTasks dropped a task');
	// a served_by that is not what it should be becomes null without a word; live is kept as sent
	v.tasks.forEach((t, i) => {
		assert.deepEqual(t.served_by, d.tasks[i].served_by, `${t.id}: served_by`);
		assert.deepEqual(t.live, d.tasks[i].live, `${t.id}: live`);
	});
	// the cursor: the next page is asked for after it
	const urls: string[] = [];
	const all = await fetchAllTasks(async (url) => (urls.push(url), urls.length === 1 ? d : { ...d, next: null }));
	assert.equal(all?.tasks.length, d.tasks.length);
	assert.ok(urls[1]?.endsWith(`&after=${encodeURIComponent(d.next)}`), `the second page: ${urls[1]}`);
});

test('GET /v1/tasks: every key the gateway sends is read or ignored, every key the site reads is sent', () => {
	const d = golden('tasks.json');
	const tasks: Obj[] = d.tasks;
	const live = tasks.map((t) => t.live).filter((l): l is Obj => !!l);
	const served = tasks.flatMap((t) => (Array.isArray(t.served_by) ? (t.served_by as Obj[]) : []));
	assert.deepEqual(
		drift([
			{ at: 'page', objects: [d], names: pageKeys, ignored: { projects: 'the site asks for project=prove2me only' } },
			{
				at: 'task',
				objects: tasks,
				names: taskKeys,
				ignored: {
					hole_id: 'the pages name a hole by its outline and hole labels',
					tokens: 'prompt + completion of mixed meaning (cache reads in or out); the site reads the explicit counts',
					node_classes: 'served_by gives the class of each row of who served the task, and is what the pages show',
				},
			},
			{
				at: 'task.live',
				objects: live,
				names: liveKeys,
				ignored: {
					uncached_prompt_tokens: 'counts() works it out from prompt_tokens and cached_tokens',
					tokens_computed: 'counts() works it out from prompt_tokens, cached_tokens and completion_tokens',
					tokens_with_cache: 'counts() works it out from prompt_tokens and completion_tokens',
					in_flight: 'not shown: a running task shows its counted calls',
				},
			},
			{ at: 'task.served_by[]', objects: served, names: servedKeys, ignored: {} },
		]),
		[],
	);
});
