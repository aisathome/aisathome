// The prove2me page does not grow with the work (2026-11-29): its HTML went over its 300 kB budget as campaigns and
// proofs accrued, because it carried every running leaf's detail, every trial's facts, every submission and a row per
// accepted proof. Now what comes from the records is fixed in size but for one short row per trial and a point per
// accepted proof in the chart: "Working on now" is at most NOW_CAP lines a campaign, the submissions the newest few.
// Here the page's parts from the records (prove2me-page.ts overviewParts, what the page carries) are measured with the
// committed records, and with those records twice over: every trial from trial 6 on run again as a new trial, with new
// leaves, tasks and results (a running one running again, so twice the campaigns at work).
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import snapshot from '../src/data/science/prove2me-records.json';
import { recordsOf } from '../src/data/prove2me-build';
import { computeFrom, overviewParts } from '../src/data/prove2me-page';
import { NOW_CAP } from '../src/data/prove2me-now';
import { trialOf, type Records } from '../src/data/prove2me-records';

/** The records with every trial campaign from trial 6 on again as trial n + k, its leaves new (p2m- and two more hex
 * digits), its tasks and results with them. */
function twice(r: Records): { rec: Records; trials: number; leaves: number } {
	const camps = r.campaigns.filter((c) => {
		const t = trialOf(c.id);
		return t && !t.probe && t.number > 5;
	});
	const k = Math.max(...camps.map((c) => trialOf(c.id)!.number)) - 5;
	const leaf = (id: string) => (/^p2m-[0-9a-f]{6}$/.test(id) ? `${id}0f` : id);
	const cid = (id: string) => `t${trialOf(id)!.number + k}`;
	const ids = new Set(camps.map((c) => c.id));
	const campaigns = camps.map((c) => ({
		...c,
		id: cid(c.id),
		title: c.title.replace(/\d+/, String(trialOf(c.id)!.number + k)),
		items: c.items.map((i) => ({ ...i, id: leaf(i.id), labels: { ...i.labels, theorem: `${i.labels.theorem ?? ''}_again`, alias: `${i.labels.alias ?? i.id}x` } })),
	}));
	const tasks = r.tasks.tasks
		.filter((t) => ids.has(t.labels.trial))
		.map((t) => ({ ...t, id: `${t.id}x`, labels: { ...t.labels, trial: cid(t.labels.trial), leaf: leaf(t.labels.leaf ?? ''), alias: `${t.labels.alias ?? ''}x` } }));
	const results = r.results
		.filter((x) => x.campaign && ids.has(x.campaign))
		.map((x) => ({ ...x, id: `${x.id}x`, campaign: cid(x.campaign!), item: x.item ? leaf(x.item) : null, task: x.task ? `${x.task}x` : null, labels: { ...x.labels, alias: `${x.labels.alias ?? ''}x` } }));
	return {
		rec: { ...r, campaigns: [...campaigns, ...r.campaigns], results: [...results, ...r.results], tasks: { ...r.tasks, tasks: [...tasks, ...r.tasks.tasks] } },
		trials: campaigns.length,
		leaves: campaigns.reduce((a, c) => a + c.items.length, 0),
	};
}

const bytes = (rec: Records) => {
	const p = overviewParts(computeFrom(rec, 'file'));
	const html = [p.headline, p.now, p.kpis.html, p.small, p.submissions, p.submissionsAll, p.trials, p.trialsFoot, p.score.body, p.score.foot, p.chartSVG].join('');
	return { size: Buffer.byteLength(html), now: p.now, proofs: (p.chartSVG.match(/<circle /g) ?? []).length, trialRows: (p.trials.match(/class="p2m-trial"|class="p2m-trow"/g) ?? []).length };
};

test('the prove2me page: a row per trial and a point per proof more with twice the trials, nothing per leaf', () => {
	const one = recordsOf(snapshot)!;
	const two = twice(one);
	const a = bytes(one);
	const b = bytes(two.rec);
	assert.ok(two.trials >= 5 && two.leaves >= 50, `the doubled records add ${two.trials} trials, ${two.leaves} leaves`);
	assert.ok(b.proofs > a.proofs, 'the doubled records have more proofs accepted');
	// a trial's row is about 650 bytes, a point of the chart about 260; nothing else may grow with the work (a few
	// bytes for longer numbers and a second running campaign's capped block aside)
	const allowed = two.trials * 800 + (b.proofs - a.proofs) * 320 + NOW_CAP * 450 + 3000;
	assert.ok(b.size - a.size <= allowed, `grew ${b.size - a.size} bytes (${a.size} -> ${b.size}) for ${two.trials} trials, ${two.leaves} leaves, ${b.proofs - a.proofs} proofs; at most ${allowed}`);
	// and per leaf: far under one short line (a few hundred bytes) each
	assert.ok(b.size - a.size < two.leaves * 400, `grew ${b.size - a.size} bytes for ${two.leaves} leaves`);
	// "Working on now": at most NOW_CAP lines a campaign, the rest one link
	for (const block of b.now.split('<div class="now-trial"').slice(1)) assert.ok((block.match(/<li [^>]*data-current-leaf=/g) ?? []).length <= NOW_CAP);
});

test('"Working on now" on the prove2me page: a line per leaf linking to its page, which has its runs', () => {
	const p = computeFrom(recordsOf(snapshot)!, 'file');
	const now = overviewParts(p).now;
	const lines = [...now.matchAll(/<li [^>]*data-leaf-id="(p2m-[0-9a-f]+)"[^>]*>([\s\S]*?)<\/li>/g)];
	assert.ok(lines.length > 0);
	for (const [, id, line] of lines) {
		assert.ok(line.includes(`<a href="/science/prove2me/theorems/${id}/" data-leaf-link>${id}</a>`), `${id}: links its page`);
		assert.ok(!/<details|data-leaf-plan|data-leaf-tasks/.test(line), `${id}: no detail inline`);
		assert.ok(p.leaves.get(id)?.runs.length, `${id}: its page has its runs`);
	}
});
