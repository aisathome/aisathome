// The page of a leaf without an accepted proof, in the browser (components/LeafPage.astro): the gateway's public
// records read on load and every minute while the tab is visible; the status line, the facts, the call to action and
// "Every attempt on this leaf" drawn again with the build's functions (prove2me-attempts.ts). A run the records have
// (trial 6 on, the benches, a trial's leaves not started) is drawn from them, in place of the build's copy of it; a run
// they do not have (trials 1 to 5, older lists) stays as built. When the records say prove2me has accepted a proof of
// the leaf since the build, the page says so, and counts the attempts up to that proof; the next build makes it the
// proof's page. When the gateway does not answer, the page keeps what it shows.
// SPDX-License-Identifier: Apache-2.0
import { setHTML, trusted } from '../data/html';
import { fetchRecords, getJSON, type History } from '../data/prove2me-records';
import { leafRuns, type LeafRun } from '../data/prove2me-leaf';
import { attemptsHTML, attemptsView, leafFactsHTML, leafStatusHTML, noProofText, openCta } from '../data/prove2me-attempts';
import { ctaCost, helpHead, theoremFactsHTML, theoremsView } from '../data/prove2me-theorems';
import { hhmm } from '../data/prove2me-current';
import { showBuiltDays } from '../data/prove2me-view';
import { fillServed } from './attempts-served';
import { showProofCost } from './leaf-waiting';

type Known = { leaf: string; alias: string; topics?: string[]; src: string; runs: Omit<LeafRun, 'detail' | 'plan'>[] };

export function liveLeaf() {
	let known: Known | null = null;
	try {
		known = JSON.parse(document.querySelector('[data-lf-known]')?.textContent || 'null');
	} catch {
		known = null;
	}
	showBuiltDays();
	const read = () => document.documentElement.setAttribute('data-p2m-read', '');
	if (!known || !window.fetch) return read();
	const k = known;
	let history: History | null = null;
	const set = (sel: string, html: string) => {
		const e = document.querySelector<HTMLElement>(sel);
		if (!e) return;
		setHTML(e, trusted(html)); // every value escaped (prove2me-attempts.ts, prove2me-theorems.ts)
		e.dataset.source = 'live';
	};
	const load = async () => {
		try {
			history ??= ((await getJSON(k.src, 20000)) as { records?: { history?: History } } | null)?.records?.history ?? null;
			if (!history) return;
			const live = await fetchRecords(getJSON);
			if (!live) return;
			const mine = leafRuns({ history, frozen: [], built: [], records: live }).get(k.leaf)?.runs ?? [];
			const liveIds = new Set(mine.map((r) => r.campaign));
			// the build's runs the records do not have, and the records' runs, oldest first
			const runs: LeafRun[] = [...k.runs.filter((r) => !liveIds.has(r.campaign)), ...mine].sort((a, b) => (a.start ?? '').localeCompare(b.start ?? '') || a.trial - b.trial);
			// accepted since the build: the attempts up to the proof, as its proof page will have them
			const view = theoremsView(history, live);
			const t = view.theorems.find((x) => x.leaf === k.leaf) ?? null;
			const task = t && live.results.find((r) => r.item === k.leaf && r.state === 'accepted' && r.labels.kind !== 'reuse')?.task;
			const at = t ? (t.verdict_at ?? t.submitted_at) : null;
			const v = attemptsView(runs, t ? { kind: t.kind, trial: t.trial, task } : null);
			set('[data-lf-status]', leafStatusHTML(v, at));
			const more = { median: view.costs.median?.output ?? null, attempts: v.proved?.n ?? null, topics: k.topics ?? [] };
			set('[data-th-facts]', t ? theoremFactsHTML(t, more) : leafFactsHTML(v, { id: k.leaf, alias: k.alias }, more));
			const head = document.querySelector<HTMLElement>('[data-th-cta-head]');
			if (head) head.textContent = helpHead(!t && openCta(v).proved !== true);
			showProofCost(t ? ctaCost(t) : null);
			const none = document.querySelector<HTMLElement>('[data-lf-noproof]');
			if (none) none.textContent = noProofText(at, v.calibration);
			const box = document.querySelector<HTMLElement>('[data-th-attempts]');
			if (box) {
				const finished = new Map(live.tasks.tasks.map((x) => [x.id, x.finished_at]));
				const tpl = document.createElement('template');
				setHTML(tpl, trusted(attemptsHTML(v, (id) => finished.get(id)))); // escaped (prove2me-attempts.ts)
				// a run the records do not have keeps the build's copy; the reader's opened and closed task tables stay so
				const old = new Map([...box.querySelectorAll<HTMLElement>('[data-at-run]')].map((s) => [s.dataset.atRun, s]));
				tpl.content.querySelectorAll<HTMLElement>('[data-at-run]').forEach((s) => {
					const was = old.get(s.dataset.atRun);
					if (!was) return;
					if (!liveIds.has(s.dataset.atRun ?? '')) return s.replaceWith(was);
					const open = was.querySelector<HTMLDetailsElement>('details[data-leaf-tasks]')?.open;
					const table = s.querySelector<HTMLDetailsElement>('details[data-leaf-tasks]');
					if (table && open !== undefined) table.open = open;
				});
				box.replaceChildren(tpl.content);
				fillServed(box, live);
				box.dataset.source = 'live';
			}
			const up = document.querySelector<HTMLElement>('[data-th-updated]');
			if (up) {
				up.textContent = `Live, updated ${hhmm(live.updated)}.`;
				up.dataset.source = 'live';
			}
		} catch {
			// keep what the page shows
		} finally {
			read();
		}
	};
	load();
	setInterval(() => document.visibilityState === 'visible' && load(), 60000);
}
