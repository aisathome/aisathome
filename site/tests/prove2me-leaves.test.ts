// "Every leaf" (prove2me-records.ts leavesView): from the build's history alone its leaves must be the export's own,
// and with the gateway's records it takes trials 6 on from them (the records of 2026-11-18, trial 8 running) and never
// a benchmark's tasks. Its scorecard counts open leaves as the headline does (scienceView): the Open row is the
// headline's open leaves tried and those of them with an accepted proof, a leaf closed by reuse that no trial ran has
// a row of its own, and the rows add up to All.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import raw from '../src/data/science/prove2me.json';
import fixture from './fixtures/prove2me-records-2026-11-18.json';
import later from './fixtures/prove2me-records-2026-11-27.json';
import type { Prove2me } from '../src/data/prove2me';
import type { PublicTask } from '../src/data/prove2me-current';
import { historyOf, leavesView, parseCampaigns, parseResults, scienceView, type Records } from '../src/data/prove2me-records';
import { leafFiltersHTML, leafRowsHTML, leafScoreHTML, leafScoreNote } from '../src/data/prove2me-view';

const p = raw as unknown as Prove2me;
const h = historyOf(p);
const records = (f: typeof fixture = fixture): Records => ({
	updated: f.tasks.updated,
	campaigns: parseCampaigns(f.campaigns)!.items,
	results: parseResults(f.results)!.items,
	tasks: { updated: f.tasks.updated, tasks: structuredClone(f.tasks.tasks) as unknown as PublicTask[] },
});

test('from the build alone: the export’s own leaves, row for row, with their output and prompt tokens', () => {
	const v = leavesView(h, null);
	assert.deepEqual(
		v.leaves.map((l) => [l.id, l.aliases, l.trials, l.runs, l.provedRuns, l.outcome, l.first]),
		p.leaves.map((l) => [l.id, l.aliases, l.trials, l.runs, l.proved_runs, l.outcome, l.first_tried]),
	);
	for (const l of p.leaves) {
		const row = v.leaves.find((x) => x.id === l.id)!;
		assert.equal(row.theorem, l.theorem);
		// a leaf closed by reuse that no trial ran has no role, no run and no tokens
		assert.deepEqual(row.roles, l.runs ? l.roles : []);
		assert.equal(row.output, l.prompt_tokens === null ? null : l.output_tokens);
		assert.equal(row.prompt, l.prompt_tokens === null ? null : l.prompt_tokens - l.cached_tokens!);
	}
	const t = p.totals;
	assert.deepEqual([v.all.leaves, v.all.runs, v.all.proved, v.all.reused], [t.leaves, t.runs, t.proved, t.reused]);
	assert.equal(v.probes!.leaves, 11);
	assert.equal(v.notScored, t.runs - t.scored);
});

// One definition of an open leaf: the scorecard's Open row and its row of leaves closed by reuse without a run are
// together the headline's numbers, on every set of records.
for (const [name, live] of [['the build alone', null], ['the records of 2026-11-18', records()], ['the records of 2026-11-27', records(later as unknown as typeof fixture)]] as const)
	test(`the scorecard’s Open and no-run rows are the headline’s open leaves tried and accepted, and the rows add up: ${name}`, () => {
		const v = leavesView(h, live);
		const k = scienceView(h, live).kpis;
		const open = v.rows.find((r) => r.key === 'open')!, noRunRow = v.rows.find((r) => r.key === 'reuse_only');
		assert.deepEqual([open.leaves + (noRunRow?.leaves ?? 0), open.accepted + (noRunRow?.accepted ?? 0)], [k.openTried, k.openAccepted]);
		// the accepted are the headline's proofs, a leaf closed by reuse among them
		assert.equal(v.all.accepted, k.proofs);
		assert.equal(v.all.reused, k.reused);
		// every leaf is in one row: leaves, runs and tokens add up to All, and All's runs are the headline's
		for (const f of ['leaves', 'runs', 'proved', 'accepted', 'reused', 'output', 'prompt'] as const)
			assert.equal(v.rows.reduce((a, r) => a + r[f], 0), v.all[f], f);
		assert.equal(v.all.leaves, v.leaves.length);
		assert.deepEqual([v.all.runs, v.all.proved, v.all.output], [k.runs, k.proved, k.output]);
		// a leaf closed by reuse that no trial ran: its own row, no run
		const only = v.rows.find((r) => r.key === 'reuse_only');
		const noRun = v.leaves.filter((l) => l.runs === 0).length;
		assert.deepEqual([only?.leaves ?? 0, only?.runs ?? 0, only?.accepted ?? 0, only?.reused ?? 0], [noRun, 0, noRun, noRun]);
		// a proof from a comparison run is an open leaf's proof (it used to be filed under a row of its own)
		assert.ok(!v.rows.some((r) => (r.key as string) === 'comparison'));
		assert.equal(v.comparison, v.leaves.filter((l) => l.roles.includes('comparison')).length);
	});

test('a proof accepted from a comparison run counts in the Open row, as in the headline', () => {
	const hh = structuredClone(h);
	// an open leaf with an accepted proof: make the run that proved it a comparison run
	const sub = hh.submissions.find((s) => s.verdict === 'accepted' && s.kind !== 'reuse' && hh.runs.some((r) => r.leaf === s.leaf && r.proved))!;
	for (const r of hh.runs) if (r.leaf === sub.leaf && r.proved) r.role = 'comparison';
	const before = leavesView(h, null).rows.find((r) => r.key === 'open')!, after = leavesView(hh, null).rows.find((r) => r.key === 'open')!;
	assert.deepEqual([after.leaves, after.accepted, after.runs], [before.leaves, before.accepted, before.runs]);
	const noRun = leavesView(hh, null).rows.find((r) => r.key === 'reuse_only');
	assert.equal(after.accepted + (noRun?.accepted ?? 0), scienceView(hh, null).kpis.openAccepted);
	assert.equal(leavesView(hh, null).comparison, leavesView(h, null).comparison + 1);
});

test('with the gateway’s records: trial 6 on from them, the build’s rows of those trials replaced', () => {
	const live = records();
	const v = leavesView(h, live);
	const s = scienceView(h, live);
	assert.equal(v.all.runs, s.kpis.runs); // 54: as the headline numbers
	assert.equal(v.all.proved, s.kpis.proved);
	assert.equal(v.all.reused, s.kpis.reused);
	// trial 8's leaves are in, with their theorems from the campaign's items; N12 accepted from the results
	const n12 = v.leaves.find((l) => l.aliases.includes('N12'))!;
	assert.deepEqual([n12.id, n12.outcome, n12.trials, n12.first], ['p2m-527634', 'accepted', [8], '2026-11-16']);
	assert.equal(n12.theorem, 'DistLTLSynth.Char.lemma_2_3');
	// a leaf run in trials 3, 6, 7 and 8 (the calibration leaf C07): one row, every trial
	const c07 = v.leaves.find((l) => l.id === 'p2m-3ad60f')!;
	assert.deepEqual([c07.trials, c07.roles], [[3, 6, 7, 8], ['calibration']]); // its role in each campaign
	// the outline probes: trial 6's and 7's rounds from the records (11 leaves), not counted twice with the build's
	assert.equal(v.probes!.leaves, 11);
	// the order: first tried, the leaves closed by reuse last
	assert.deepEqual(v.leaves.slice(-2).map((l) => l.outcome), ['reused', 'reused']);
	assert.equal(new Set(v.leaves.map((l) => l.id)).size, v.leaves.length);
});

test('a benchmark’s tasks are no leaf’s run', () => {
	const live = records();
	const base = live.tasks.tasks.find((t) => t.labels.trial === 't8')!;
	live.tasks.tasks.push({ ...base, id: 'bench-v13-x', state: 'done', outcome: 'proved', role: 'assembly', started_at: '2026-11-18T14:00:00Z', labels: { ...base.labels, trial: 'bench-v13', leaf: 'p2m-fe7aa1', scaffold: 'v13' } });
	assert.deepEqual(leavesView(h, live), leavesView(h, records()));
});

test('the HTML: every value escaped, the filters for the roles and outcomes there are', () => {
	const v = leavesView(h, records());
	v.leaves[0].theorem = '<img src=x>';
	const rows = leafRowsHTML(v);
	assert.ok(!rows.includes('<img') && rows.includes('&lt;img src=x&gt;'));
	assert.equal((rows.match(/<tr /g) ?? []).length, v.leaves.length);
	assert.match(rows, /data-leaf-id="p2m-527634"[^>]*data-outcome="accepted"/);
	const score = leafScoreHTML(v);
	assert.match(score.body, /data-role="calibration"/);
	assert.match(score.body, /data-role="open"><th scope="row">Open</);
	assert.match(score.body, /data-role="reuse_only"><th scope="row">Closed by reuse, no run</);
	// the outline probes are no row: the note under the table has them, and the comparison leaves
	assert.ok(!score.body.includes('data-role="probes"') && !score.body.includes('data-role="comparison"'));
	assert.match(score.foot, new RegExp(`data-cell="leaves">${v.all.leaves}<`));
	// output tokens lead, prompt tokens beside them; no model hours
	assert.match(score.foot, new RegExp(`data-cell="output" data-output="${v.all.output}"`));
	assert.match(score.foot, new RegExp(`data-cell="prompt" data-prompt="${v.all.prompt}"`));
	assert.ok(!/hours|GPU/i.test(score.body + score.foot + rows));
	const note = leafScoreNote(v);
	assert.match(note, /rows add up to All/);
	assert.match(note, /outline probe is one short outline task/);
	assert.match(note, new RegExp(`^.*${v.comparison} of the open leaves (was|were) also run again as comparison leaves`));
	const f = leafFiltersHTML(v);
	assert.match(f, /data-filter="role" data-value="comparison"/);
	assert.ok(!f.includes('data-value="stopped"')); // no leaf was stopped
});

test('a leaf whose only runs were stopped by us is "stopped", one cut short by a fault "not scored"', () => {
	const hh = structuredClone(h);
	for (const r of hh.runs) if (r.alias === 'B02') Object.assign(r, { scored: false, stopped: true });
	const v = leavesView(hh, null);
	assert.equal(v.leaves.find((l) => l.aliases.includes('B02'))!.outcome, 'stopped');
	assert.equal(v.leaves.find((l) => l.aliases.includes('B05'))!.outcome, 'not_scored');
});
