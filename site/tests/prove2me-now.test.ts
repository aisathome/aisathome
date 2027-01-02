// "Working on now" (prove2me-now.ts): a block per trial not finished and per open bench, on the records of 2026-11-18
// (trial 8 running) with a bench added as the gateway served bench-v13's tasks on 2026-11-23 (trial bench-v13, scaffold
// v13, leaf, alias, group, outline; no campaign).
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fixture from './fixtures/prove2me-records-2026-11-18.json';
import type { PublicTask } from '../src/data/prove2me-current';
import { parseCampaigns, parseResults, type Records } from '../src/data/prove2me-records';
import { NOW_CAP, NOW_COLS, benchDocs, nowAll, nowBlocksHTML, nowCount, nowHead, shortTitle } from '../src/data/prove2me-now';
import { holesDone } from '../src/data/prove2me-outlines';
import { thmCellHTML, trialListHTML } from '../src/data/prove2me-view';
import { historyOf, trialDetails } from '../src/data/prove2me-records';
import raw from '../src/data/science/prove2me.json';
import type { Prove2me } from '../src/data/prove2me';

const records = (): Records => ({
	updated: fixture.tasks.updated,
	campaigns: parseCampaigns(fixture.campaigns)!.items,
	results: parseResults(fixture.results)!.items,
	tasks: { updated: fixture.tasks.updated, tasks: structuredClone(fixture.tasks.tasks) as unknown as PublicTask[] },
});

/** bench-v13 on two leaves trial 8 lists (N11 p2m-754bbc, N14 p2m-580c57): one done, one running, one waiting. */
const withBench = (open = true) => {
	const r = records();
	const base = r.tasks.tasks.find((t) => t.labels.trial === 't8')!;
	const mk = (id: string, leaf: string, alias: string, state: PublicTask['state'], role = 'hole'): PublicTask => ({
		...base, id: `bench-v13-${leaf}-${id}`, role, state, outcome: state === 'done' ? 'proved' : null, parent: null, needs: [], retry_of: null, replaces: null, closed_by: null,
		labels: { alias, group: 'open', leaf, outline: '1', scaffold: 'v13', trial: 'bench-v13', ...(role === 'hole' ? { hole: id.slice(-1) } : {}) },
		created_at: `2026-11-18T14:0${id.slice(-1)}:00Z`, started_at: state === 'queued' ? null : '2026-11-18T14:30:00Z', finished_at: null,
	});
	r.tasks.tasks.push(mk('s1-h1', 'p2m-754bbc', 'N11', 'done'), mk('s1-h2', 'p2m-580c57', 'N14', open ? 'leased' : 'done'), mk('s1-h3', 'p2m-580c57', 'N14', open ? 'queued' : 'cancelled'));
	return r;
};

test('an open bench is a block as a trial is, after the trials; its leaves from its tasks, theorems from the campaigns', () => {
	const live = withBench();
	const bs = benchDocs(live);
	assert.equal(bs.length, 1);
	const b = bs[0];
	assert.deepEqual([b.schema, b.trial.id, b.trial.scaffold, b.trial.start, b.submissions], ['bench', 'bench-v13', 'v13', '2026-11-18', []]);
	assert.deepEqual(b.leaves.map((l) => [l.id, l.alias]), [['p2m-754bbc', 'N11'], ['p2m-580c57', 'N14']]);
	const t8 = live.campaigns.find((c) => c.id === 't8')!;
	assert.equal(b.leaves[0].theorem, t8.items.find((i) => i.id === 'p2m-754bbc')!.labels.theorem);
	assert.deepEqual(nowAll(null, live).map((d) => d.trial.id), ['t8', 'bench-v13']);
	assert.equal(nowHead(b), 'Bench v13, since 18 November 2026 · scaffold v13');
	// ended: no block; a test's or a trial's tasks are no bench
	assert.deepEqual(nowAll(null, withBench(false)).map((d) => d.trial.id), ['t8']);
	assert.deepEqual(benchDocs(records()), []);
});

test('the blocks: the bench’s leaves and tasks as a trial’s; a leaf’s anchors on its first row, the trial’s', () => {
	const live = withBench();
	const html = nowBlocksHTML(nowAll(null, live), live.tasks);
	const [trial, bench] = html.split('<div class="now-trial"').slice(1);
	assert.match(trial, /^ data-now-trial="t8" data-status="running">/);
	assert.match(trial, /id="leaf-p2m-754bbc"/);
	assert.match(bench, /^ data-now-trial="bench-v13" data-status="running">/);
	assert.match(bench, /data-now-head>Bench v13, since 18 November 2026 · scaffold v13</);
	assert.match(bench, /data-current-leaf="N14"[^>]*data-state="running"/);
	assert.ok(!bench.includes('id="leaf-'));
	// no description of the trial or its budget
	assert.ok(!html.includes('data-now-about') && !html.includes('data-now-budget') && !html.includes('Budget:'));
});

test('every value is escaped', () => {
	const live = withBench();
	live.campaigns.find((c) => c.id === 't8')!.items.find((i) => i.id === 'p2m-754bbc')!.labels.theorem = '<img src=x onerror=alert(1)>';
	for (const t of live.tasks.tasks) if (t.labels.trial === 'bench-v13') t.labels.scaffold = '<b>v13</b>';
	const html = nowBlocksHTML(nowAll(null, live), live.tasks);
	assert.ok(!html.includes('<img') && !html.includes('<b>'));
	assert.ok(html.includes('&lt;img src=x onerror=alert(1)&gt;'));
});

test('a leaf is one row: id, short title, its line, holes solved and output tokens; the rest opens under it, closed', () => {
	const live = records();
	const t8 = live.campaigns.find((c) => c.id === 't8')!;
	const titles = Object.fromEntries(t8.items.map((i) => [i.id, i.title]));
	const html = nowBlocksHTML(nowAll(null, live), live.tasks, { titles });
	const rows = html.split(/<li(?=[^>]*data-current-leaf)/).slice(1);
	assert.equal(rows.length, 6);
	for (const r of rows) {
		assert.match(r, /<details class="now-leaf" data-leaf-detail="[^"]+"><summary class="now-row"><span class="leaf">p2m-[0-9a-f]{6}<\/span><span class="now-title" data-now-title/);
		assert.ok(!/<details class="now-leaf"[^>]* open/.test(r), 'closed until opened');
		// the outlines, the holes and the task table sit after the row, not in it
		const [summary] = r.split('</summary>');
		assert.ok(!summary.includes('data-leaf-plan') && !summary.includes('data-leaf-tasks') && !summary.includes('<a '));
	}
	// trial 8's p2m-527634 (N12), proved by outline 1 with its 8 holes: all solved, its output tokens from its tasks
	const n12 = rows.find((r) => r.includes('data-current-leaf="N12"'))!;
	assert.match(n12, /data-leaf-summary>Proved: outline 1 assembled</);
	assert.match(n12, /data-now-holes="8\/8">8 of 8 holes solved</);
	assert.match(n12, /<span data-now-output="652148">652,000 output tokens<\/span>/);
	assert.doesNotMatch(html, /GPU-h|data-now-hours|data-now-cap/); // trial 8's record states no cap per leaf
	assert.match(n12, new RegExp(`data-now-title title="[^"]+">${shortTitle(titles['p2m-527634'], '').replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}<`));
	// a running leaf says "so far"
	assert.match(rows.find((r) => r.includes('data-state="running"'))!, /output tokens so far</);
});

test('a short title: prove2me’s title without TeX, cut; else the Lean name', () => {
	assert.equal(shortTitle('Lemma $x \\le y$', 'T.x'), 'Lemma x ≤ y');
	assert.equal(shortTitle('', 'Some.lean_name'), 'Some.lean_name');
	const long = shortTitle('a'.repeat(100), 'T', 70);
	assert.equal(long.length, 70);
	assert.ok(long.endsWith('…'));
	assert.equal(holesDone(null), null);
	assert.equal(holesDone({ summary: '', outlines: [{ gen: 1, state: 'writing', text: '', reason: '', cost: '', holes: [] }] }), null);
	assert.deepEqual(
		holesDone({
			summary: '',
			outlines: [
				{
					gen: 2, state: 'in_progress', text: '', reason: '', cost: '',
					holes: [
						{ hole: 1, label: 'Hole 1', kind: 'lemma', state: 'solved', text: '', title: '' },
						{ hole: 2, label: 'Hole 2', kind: 'lemma', state: 'working', text: '', title: '' },
						{ hole: null, label: 'Assembly', kind: 'assembly', state: 'queued', text: '', title: '' },
					],
				},
			],
		}),
		{ solved: 1, total: 2, text: '1 of 2 holes solved' },
	);
});

test('the leaves past the first lines: a link in the build, in the browser a button that shows them in place as the same lines', () => {
	const live = records();
	const [doc] = nowAll(null, live);
	// trial 8 with five leaves more than its six, none started: eleven, three past the first lines
	const extra = Array.from({ length: 5 }, (_, i) => ({ id: `p2m-0000a${i}`, alias: `X0${i}`, role: 'open' as const, theorem: `E2e.<extra>_${i}`, url: '' }));
	const big = { ...doc, leaves: [...doc.leaves, ...extra] };
	const more = big.leaves.length - NOW_CAP;
	const lines = (html: string) => [...html.matchAll(/<(?:li|tr) [^>]*data-current-leaf="([^"]+)"[^>]*>.*?<\/(?:li|tr)>/gs)];
	const ctl = (html: string) => /<tr class="now-more-leaves".*?<\/tr>/.exec(html)![0];
	// the build: the first lines and a link to the trial's row
	const built = nowBlocksHTML([big], live.tasks, { compact: true });
	assert.equal(lines(built).length, NOW_CAP);
	assert.equal(ctl(built), `<tr class="now-more-leaves" data-now-more="${more}"><td colspan="5"><a href="#trial-8">+${more} more leaves in trial 8 →</a></td></tr>`);
	// the browser, not asked: the same lines, the link a button
	const closed = nowBlocksHTML([big], live.tasks, { compact: true, rest: () => false });
	assert.deepEqual(lines(closed).map((m) => m[0]), lines(built).map((m) => m[0]));
	assert.equal(ctl(closed), `<tr class="now-more-leaves" data-now-more="${more}"><td colspan="5"><button type="button" data-now-toggle="t8" aria-expanded="false">+${more} more leaves in trial 8</button></td></tr>`);
	// asked for this trial: the first lines as they were, then the rest in the trial's order, each the same line it
	// would have among the first; the button hides them again
	const asked: string[] = [];
	const open = nowBlocksHTML([big], live.tasks, { compact: true, rest: (t) => (asked.push(t), t === 't8') });
	assert.deepEqual(asked, ['t8']);
	assert.deepEqual(lines(open).slice(0, NOW_CAP).map((m) => m[0]), lines(built).map((m) => m[0]));
	const first = new Set(lines(built).map((m) => m[1]));
	assert.deepEqual(lines(open).slice(NOW_CAP).map((m) => m[1]), big.leaves.map((l) => l.alias).filter((a) => !first.has(a)));
	assert.equal(lines(open).length, big.leaves.length);
	for (const m of lines(open).slice(NOW_CAP)) assert.match(m[0], /^<tr [^>]*class="now-line"[^>]*><th scope="row" class="leaf">.*<td class="num" data-cell="tokens">.*<\/td><\/tr>$/s);
	assert.equal(ctl(open), `<tr class="now-more-leaves" data-now-more="${more}" data-now-rest><td colspan="5"><button type="button" data-now-toggle="t8" aria-expanded="true">Show the first ${NOW_CAP} leaves only</button></td></tr>`);
	assert.ok(open.indexOf('now-more-leaves') > open.lastIndexOf('data-current-leaf='), 'the button is under the last line');
	// every value escaped, in the lines shown on request too
	assert.ok(open.includes('E2e.&lt;extra&gt;_4') && !open.includes('<extra>'));
	// a block within the first lines has no button, asked or not; the record page (not compact) draws every leaf
	assert.doesNotMatch(nowBlocksHTML([doc], live.tasks, { compact: true, rest: () => true }), /now-more-leaves|data-now-toggle/);
	const record = nowBlocksHTML([big], live.tasks, { rest: () => true });
	assert.equal(lines(record).length, big.leaves.length);
	assert.doesNotMatch(record, /now-more-leaves|data-now-toggle/);
});

test('the leaves shown on request: their cap as the first lines’, and the footnote when one of them is above it', () => {
	const live = records();
	const text = 'Trial 8 runs 6 leaves: 0 easy or moderate with a hard cap of 360,000 completion tokens a leaf and 6 moderate-hard with a hard cap of 450,000.';
	live.campaigns = live.campaigns.map((c) => (c.id === 't8' ? { ...c, text } : c));
	// N12 is proved (652,148 output tokens, above 450,000). With eight leaves not started listed before it, it is past
	// the first lines: those are the four leaves at work and the first four of the others
	for (const t of live.tasks.tasks) if (t.labels.trial === 't8' && t.labels.alias === 'N12') t.labels.rubric_class = 'moderate-hard';
	const [doc] = nowAll(null, live);
	const n12 = doc.leaves.find((l) => l.alias === 'N12')!;
	const extra = Array.from({ length: NOW_CAP }, (_, i) => ({ id: `p2m-0000b${i}`, alias: `Y0${i}`, role: 'open' as const, theorem: `E2e.first_${i}`, url: '' }));
	const big = { ...doc, leaves: [...extra, ...doc.leaves.filter((l) => l !== n12), n12] };
	const closed = nowBlocksHTML([big], live.tasks, { compact: true, rest: () => false });
	assert.doesNotMatch(closed, /data-current-leaf="N12"|data-now-over/);
	const open = nowBlocksHTML([big], live.tasks, { compact: true, rest: () => true });
	assert.match(open, /data-current-leaf="N12".*?data-now-output="652148" data-now-cap="450000" data-over>/s);
	assert.equal((open.match(/data-now-over/g) ?? []).length, 1);
});

test('the prove2me page’s blocks: a group that folds, its head with the tasks running and waiting, its leaves a table', () => {
	const live = withBench();
	const docs = nowAll(null, live);
	const html = nowBlocksHTML(docs, live.tasks, { compact: true });
	const blocks = html.split('<details class="now-trial"').slice(1);
	assert.equal(blocks.length, docs.length);
	for (const [i, b] of blocks.entries()) {
		const d = docs[i];
		const own = live.tasks.tasks.filter((t) => t.labels.trial === d.trial.id);
		const [running, waiting] = [own.filter((t) => t.state === 'leased').length, own.filter((t) => t.state === 'queued').length];
		assert.deepEqual([nowCount(d, live.tasks).running, nowCount(d, live.tasks).waiting], [running, waiting]);
		// open while it has a task running
		assert.match(b, new RegExp(`^ data-now-trial="${d.trial.id}" data-status="running" data-running="${running}"${running ? ' open' : ''}>`));
		assert.ok(b.includes(`<span class="now-count" data-now-count>${nowCount(d, live.tasks).text}</span></summary>`));
		// the table of a trial's own list, with these columns
		assert.ok(b.includes(`<table class="p2m-table p2m-leaves p2m-now-table"><thead><tr>${NOW_COLS.map((c, k) => `<th scope="col"${k > 2 ? ' class="num"' : ''}>${c}</th>`).join('')}</tr></thead><tbody data-now-leaves>`));
		for (const row of b.split('<tr ').slice(1).filter((r) => r.includes('data-current-leaf=')))
			assert.match(row, /^(id="leaf-[^"]+" )?class="now-line" data-current-leaf="[^"]+"( data-leaf-id="[^"]+")? data-state="[a-z_]+"><th scope="row" class="leaf">.*<\/th><td class="thm">.*<\/td><td data-label="Now" class="result" data-cell="now"><span class="state state-[a-z_]+" [^>]*data-leaf-summary[^>]*>[^<]+<\/span><\/td><td[^>]* class="num" data-cell="holes">.*<\/td><td class="num" data-cell="tokens">.*<\/td><\/tr>/s);
	}
	// the words of the count
	const count = (running: number, waiting: number) =>
		nowCount(docs[0], { updated: live.tasks.updated, tasks: [...Array(running).fill('leased'), ...Array(waiting).fill('queued'), 'done'].map((state, k) => ({ ...live.tasks.tasks[0], id: `x${k}`, state, labels: { trial: docs[0].trial.id } })) as typeof live.tasks.tasks }).text;
	assert.deepEqual([count(10, 4), count(1, 0), count(0, 31), count(0, 1), count(0, 0)], ['10 tasks running, 4 waiting', '1 task running', '31 tasks waiting', '1 task waiting', 'no task running or waiting']);
	// no block with a task running: every block open; a reader's choice (the browser) comes first
	const idle = { updated: live.tasks.updated, tasks: live.tasks.tasks.map((t) => (t.state === 'leased' ? { ...t, state: 'queued' as const } : t)) };
	assert.equal((nowBlocksHTML(docs, idle, { compact: true }).match(/<details class="now-trial"[^>]* open>/g) ?? []).length, docs.length);
	assert.equal((nowBlocksHTML(docs, live.tasks, { compact: true, open: () => false }).match(/<details class="now-trial"[^>]* open>/g) ?? []).length, 0);
	assert.equal((nowBlocksHTML(docs, idle, { compact: true, open: (t) => (t === docs[0].trial.id ? false : undefined) }).match(/<details class="now-trial"[^>]* open>/g) ?? []).length, docs.length - 1);
	// the record page keeps its rows that open
	assert.doesNotMatch(nowBlocksHTML(docs, live.tasks, {}), /<table class="p2m-table|<details class="now-trial"|data-now-count/);
});

test('the theorem cell, one design for "Working on now" and a trial’s list: the title first, the Lean name under it on one line', () => {
	const url = 'https://prove2.me/theorems/3ad60fc3-1bed-4725-aaf6-264d650d407f';
	// the title, whole in its tooltip; the Lean name the link to prove2me, whole in its tooltip
	assert.equal(
		thmCellHTML(url, 'Some.Long.lean_name', 'Lemma 3 — a  <b> bound', ' data-now-title'),
		`<td class="thm"><span class="thm-title" title="Lemma 3 — a &lt;b&gt; bound" data-now-title>Lemma 3 — a &lt;b&gt; bound</span><a href="${url}" class="thm-lean" title="Some.Long.lean_name">Some.Long.lean_name</a></td>`,
	);
	// no title (or one that is the Lean name): the Lean name is the first line; a url that is not prove2me's links nothing
	assert.equal(thmCellHTML(url, 'Some.lean_name', undefined, ' data-now-title'), `<td class="thm"><a href="${url}" class="thm-lean" title="Some.lean_name" data-now-title>Some.lean_name</a></td>`);
	assert.equal(thmCellHTML('javascript:alert(1)', 'Some.lean_name', 'Some.lean_name'), '<td class="thm"><span class="thm-lean" title="Some.lean_name">Some.lean_name</span></td>');
	// both tables draw a leaf's cell with it: the same cell, but for the hook of "Working on now"
	const live = records();
	const now = nowBlocksHTML(nowAll(null, live), live.tasks, { compact: true, titles: Object.fromEntries(live.campaigns.flatMap((c) => c.items.map((i) => [i.id, i.title]))) });
	const list = trialListHTML(trialDetails([], live, historyOf(raw as unknown as Prove2me)).find((d) => d.sum.number === 8)!, false);
	const cells = (html: string) => [...html.matchAll(/<td class="thm">.*?<\/td>/g)].map((m) => m[0].replace(/ data-now-title/g, '')).sort();
	assert.ok(cells(now).length > 0);
	assert.deepEqual(cells(now), cells(list));
	assert.ok(cells(now).every((c) => /^<td class="thm">(<span class="thm-title" title="[^"]+">[^<]+<\/span>)?<a href="https:\/\/prove2\.me\/[^"]+" class="thm-lean" title="[^"]+">[^<]+<\/a><\/td>$/.test(c)));
});
