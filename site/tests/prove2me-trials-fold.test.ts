// The trials' list on the prove2me page (prove2me-view.ts foldTrials, trialRowsHTML): the trials not finished and the
// newest ten finished ones are listed, the older ones sit under one line, closed, with every row still in the page.
// On the public records of 2026-11-27.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import nov27 from './fixtures/prove2me-records-2026-11-27.json';
import { recordsOf } from '../src/data/prove2me-build';
import { computeFrom, overviewParts } from '../src/data/prove2me-page';
import { TRIALS_SHOWN, foldTrials, olderTrialsLabel, trialRowsHTML, trialsNewestFirst } from '../src/data/prove2me-view';

const t = (number: number, status = 'finished', probe = false) => ({ number, status, probe });

test('the fold: trials not finished and the newest ten finished stay; a probe round goes with its trial', () => {
	assert.equal(TRIALS_SHOWN, 10);
	// 69 and 67 run, 68 to 58 finished (61 has a probe round), and so on down to 1, newest first
	const all = [t(69, 'running'), t(68), t(67, 'running'), ...[66, 65, 64, 63, 62, 61, 60, 59, 58, 57].map((n) => t(n)), t(57, 'finished', true), t(56), t(56, 'finished', true), ...Array.from({ length: 55 }, (_, i) => t(55 - i))];
	const f = foldTrials(all);
	assert.deepEqual(f.shown.filter((x) => !x.probe).map((x) => x.number), [69, 68, 67, 66, 65, 64, 63, 62, 61, 60, 59, 58]);
	assert.deepEqual(f.shown.filter((x) => x.probe), []);
	assert.deepEqual(f.older.slice(0, 4), [t(57), t(57, 'finished', true), t(56), t(56, 'finished', true)]);
	assert.equal(f.shown.length + f.older.length, all.length, 'no row is dropped');
	assert.equal(olderTrialsLabel(f.older), 'Trials 1 to 57');
	// a trial still running stays listed however old, and its probes with it
	const old = foldTrials([...all.filter((x) => x.number !== 3), t(3, 'running'), t(3, 'finished', true)]);
	assert.ok(old.shown.some((x) => x.number === 3 && !x.probe) && old.shown.some((x) => x.number === 3 && x.probe));
	assert.ok(!old.older.some((x) => x.number === 3));
	// ten finished trials or fewer: no fold
	assert.deepEqual(foldTrials(all.filter((x) => x.number >= 58)).older, []);
	assert.deepEqual(foldTrials([]), { shown: [], older: [] });
	assert.equal(olderTrialsLabel([t(1)]), 'Trial 1');
});

test('the page’s trials: every trial’s row once, the older ones in one closed fold after the newest; the record page has no fold', () => {
	const p = computeFrom(recordsOf(nov27)!, 'file');
	const html = overviewParts(p).trials;
	const order = trialsNewestFirst(p.view);
	const parts = foldTrials(order);
	assert.ok(parts.older.length > 0, 'the records of 2026-11-27 have more than ten finished trials');
	const [top, fold, ...more] = html.split('<details class="p2m-trials-older" data-p2m-trials-older>');
	assert.equal(more.length, 0);
	assert.ok(fold.startsWith(`<summary>${olderTrialsLabel(parts.older)}</summary>`) && fold.endsWith('</details>'));
	assert.doesNotMatch(html, /data-p2m-trials-older[^>]* open/);
	const rows = (s: string) => [...s.matchAll(/<(?:details|div) class="p2m-(?:trial|trow)[^"]*"[^>]*? data-trial="([^"]+)"/g)].map((m) => m[1]);
	assert.deepEqual(rows(top), parts.shown.map((x) => x.label));
	assert.deepEqual(rows(fold), parts.older.map((x) => x.label));
	// every trial's anchor is in the page, folded or not
	for (const x of order.filter((y) => !y.probe)) assert.equal(html.split(`id="trial-${x.number}"`).length, 2, `trial ${x.number}`);
	// the record page draws every trial, unfolded
	assert.doesNotMatch(trialRowsHTML(p.view, p.frozen, p.builtDetails, true, true), /data-p2m-trials-older/);
});
