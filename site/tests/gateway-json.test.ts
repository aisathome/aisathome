// The gateway's public JSON against the site's parsers. Each file in gateway/testdata/public/ is an answer the
// gateway's own test builds through the real handler (gateway/public_json_test.go keeps it true); here it goes through
// the parser the pages use. A test fails when the parser refuses the answer or drops an item, when the answer has a key
// the site neither names nor lists below as ignored (with the reason), when the site names a key the answer lacks, or
// when a value is of another kind than the site takes (an array where it takes a string, ...).
// A new field in the gateway therefore needs a decision here: the site reads it (its type names it), or it is ignored.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fetchAllTasks, parseTasks, type LiveCounters, type PublicTask, type ServedRow, type TasksView } from '../src/data/prove2me-current';

const golden = (file: string) => JSON.parse(readFileSync(new URL(`../../gateway/testdata/public/${file}`, import.meta.url), 'utf8'));

type Obj = Record<string, unknown>;
/** A key the site leaves on purpose, with the reason. */
class Ignored {
	constructor(readonly why: string) {}
}
const ignored = (why: string) => new Ignored(why);
/** What the site takes at a key: a plain value's kinds ('string|null'); an object's keys (a nested spec); an array's
 * items ([spec]); or a key it leaves (ignored). A nested object or array may also be null. '*' as an object's only
 * key stands for any key (a map, such as labels); '...' says the keys not named are read elsewhere, and where. */
type Spec = string | Ignored | [Spec] | { [k: string]: Spec };
const kindOf = (v: unknown) => (v === null ? 'null' : Array.isArray(v) ? 'array' : typeof v);

/** What is wrong between the answer's values at `at` and the site's spec of them, one line each: a key sent that the
 * site neither names nor ignores, a key it names that is never sent, an ignored key no longer sent, a value of another
 * kind than the site takes. */
function drift(spec: Spec, values: unknown[], at: string, out: string[] = []): string[] {
	if (spec instanceof Ignored) return out;
	if (typeof spec === 'string') {
		for (const v of values) if (!spec.split('|').includes(kindOf(v))) out.push(`${at}: sent as ${kindOf(v)}, the site takes ${spec}`);
		return out;
	}
	const want = Array.isArray(spec) ? 'array' : 'object';
	const vs = values.filter((v) => v !== null);
	for (const v of vs) if (kindOf(v) !== want) out.push(`${at}: sent as ${kindOf(v)}, the site takes an ${want}`);
	const ok = vs.filter((v) => kindOf(v) === want);
	if (Array.isArray(spec)) return drift(spec[0], (ok as unknown[][]).flat(), `${at}[]`, out);
	const objs = ok as Obj[];
	if (Object.hasOwn(spec, '*')) return drift(spec['*'], objs.flatMap((o) => Object.values(o)), `${at}.*`, out);
	const sent = new Set(objs.flatMap((o) => Object.keys(o)));
	if (!Object.hasOwn(spec, '...')) {
		for (const k of sent) if (!Object.hasOwn(spec, k)) out.push(`${at}.${k}: sent, but the site neither reads it nor lists it as ignored`);
	}
	for (const [k, s] of Object.entries(spec)) {
		if (k === '...') continue;
		if (!sent.has(k)) out.push(`${at}.${k}: ${s instanceof Ignored ? 'listed as ignored, no longer sent' : 'the site reads it, the gateway does not send it'}`);
		else drift(s, objs.filter((o) => Object.hasOwn(o, k)).map((o) => o[k]), `${at}.${k}`, out);
	}
	return out;
}
/** The keys of o that spec names (not the ignored ones): what a parser that passes values on should give back. */
const named = (spec: Record<string, Spec>, o: Obj) => Object.fromEntries(Object.keys(spec).filter((k) => !(spec[k] instanceof Ignored) && Object.hasOwn(o, k)).map((k) => [k, o[k]]));

// The keys each TypeScript type names, with the kinds the site takes; `satisfies` makes the typecheck fail when a spec
// and its type differ, so a key added to a type is checked here too.
const labels = { '*': 'string' };
const served = { name: 'string|null', class: 'string', nodes: 'number', requests: 'number' } satisfies Record<keyof ServedRow, Spec>;
const live = {
	...({ requests: 'number', prompt_tokens: 'number', cached_tokens: 'number', completion_tokens: 'number', model_s: 'number', updated_at: 'string' } satisfies Record<keyof LiveCounters, Spec>),
	uncached_prompt_tokens: ignored('counts() works it out from prompt_tokens and cached_tokens'),
	tokens_computed: ignored('counts() works it out from prompt_tokens, cached_tokens and completion_tokens'),
	tokens_with_cache: ignored('counts() works it out from prompt_tokens and completion_tokens'),
	in_flight: ignored('not shown: a running task shows its counted calls'),
};
const num = 'number|null', str = 'string|null';
const task = {
	...({
		project: 'string', id: 'string', kind: 'string', role: str, state: 'string', outcome: str, try: num, parent: str, needs: ['string'], retry_of: str,
		replaces: str, closed_by: str, labels, steps: num, model_min: num, prompt_tokens: num, cached_tokens: num, completion_tokens: num,
		uncached_prompt_tokens: num, tokens_computed: num, tokens_with_cache: num, created_at: 'string', started_at: str, finished_at: str,
		updated_at: 'string', live, served_by: [served],
	} satisfies Record<keyof PublicTask, Spec>),
	hole_id: ignored('the pages name a hole by its outline and hole labels'),
	tokens: ignored('prompt + completion of mixed meaning (cache reads in or out); the site reads the explicit counts'),
	node_classes: ignored('served_by gives the class of each row of who served the task, and is what the pages show'),
};
const tasksPage = {
	...({ updated: 'string', tasks: [task] } satisfies Record<keyof TasksView, Spec>),
	next: str, // walkPages
	projects: ignored('the site asks for project=prove2me only'),
};

test('GET /v1/tasks: parseTasks takes the gateway answer whole', async () => {
	const d = golden('tasks.json');
	const v = parseTasks(d);
	assert.ok(v, 'parseTasks refused the answer');
	assert.equal(v.updated, d.updated);
	assert.deepEqual(v.tasks.map((t) => t.id), d.tasks.map((t: Obj) => t.id), 'parseTasks dropped a task');
	// a served_by that is not what it should be becomes null without a word; live is kept as sent
	v.tasks.forEach((t, i) => {
		assert.deepEqual(t.served_by, d.tasks[i].served_by?.map((r: Obj) => named(served, r)) ?? d.tasks[i].served_by, `${t.id}: served_by`);
		assert.deepEqual(t.live, d.tasks[i].live, `${t.id}: live`);
	});
	// the cursor: the next page is asked for after it
	const urls: string[] = [];
	const all = await fetchAllTasks(async (url) => (urls.push(url), urls.length === 1 ? d : { ...d, next: null }));
	assert.equal(all?.tasks.length, d.tasks.length);
	assert.ok(urls[1]?.endsWith(`&after=${encodeURIComponent(d.next)}`), `the second page: ${urls[1]}`);
});

test('GET /v1/tasks: every key the gateway sends is read or ignored, every key the site reads is sent, as the kind it takes', () => {
	assert.deepEqual(drift(tasksPage, [golden('tasks.json')], 'tasks'), []);
});
