// A leaf's page in the browser (components/LeafPage.astro): the gateway's public records read on load and every minute
// while the tab is visible; the runs they have (trial 6 on, the benches, a trial's leaves not started) drawn again with
// the build's functions (prove2me-leaf.ts), each in place of the build's copy of it; the runs they do not have stay as
// built. The status line from all of them. When the gateway does not answer, the page keeps what it shows.
// SPDX-License-Identifier: Apache-2.0
import { setHTML, trusted } from '../data/html';
import { fetchRecords, getJSON, type History } from '../data/prove2me-records';
import { leafHistoryHTML, leafRuns, leafStatusHTML, type LeafRun } from '../data/prove2me-leaf';
import { hhmm } from '../data/prove2me-current';
import { showBuiltDays } from '../data/prove2me-view';

type Known = { leaf: string; src: string; runs: Omit<LeafRun, 'parts' | 'detail'>[] };

export function liveLeaf() {
	let known: Known | null = null;
	try {
		known = JSON.parse(document.querySelector('[data-lf-known]')?.textContent || 'null');
	} catch {
		known = null;
	}
	showBuiltDays();
	if (!known || !window.fetch) return;
	const k = known;
	let history: History | null = null;
	const box = document.querySelector<HTMLElement>('[data-lf-history]');
	const status = document.querySelector<HTMLElement>('[data-lf-status]');
	const load = async () => {
		try {
			history ??= ((await getJSON(k.src, 20000)) as { records?: { history?: History } } | null)?.records?.history ?? null;
			if (!history) return;
			const live = await fetchRecords(getJSON);
			if (!live) return;
			const mine = leafRuns({ history, frozen: [], built: [], records: live }).get(k.leaf)?.runs ?? [];
			const liveIds = new Set(mine.map((r) => r.campaign));
			// the build's runs the records do not have, and the records' runs, in the build's order (oldest first)
			const runs: LeafRun[] = [...k.runs.filter((r) => !liveIds.has(r.campaign)).map((r) => ({ ...r, parts: '' })), ...mine].sort(
				(a, b) => (a.start ?? '').localeCompare(b.start ?? '') || a.trial - b.trial,
			);
			if (status) {
				setHTML(status, trusted(leafStatusHTML(runs))); // every value escaped (prove2me-leaf.ts)
				status.dataset.source = 'live';
			}
			if (box) {
				// a run the records have drawn again; the build's kept as they are; the reader's open task tables stay open
				const open = new Set([...box.querySelectorAll<HTMLDetailsElement>('details[data-leaf-tasks]')].filter((d) => d.open).map((d) => d.closest<HTMLElement>('[data-lf-run]')?.dataset.lfRun));
				const old = new Map([...box.querySelectorAll<HTMLElement>(':scope > [data-lf-run]')].map((s) => [s.dataset.lfRun, s]));
				const tpl = document.createElement('template');
				const parts = [...runs].reverse().map((r) => {
					if (!liveIds.has(r.campaign) && old.has(r.campaign)) return old.get(r.campaign)!;
					setHTML(tpl, trusted(leafHistoryHTML([r]))); // escaped (prove2me-leaf.ts)
					const s = tpl.content.firstElementChild as HTMLElement;
					if (open.has(r.campaign)) s.querySelectorAll<HTMLDetailsElement>('details[data-leaf-tasks]').forEach((d) => (d.open = true));
					return s;
				});
				if (parts.length) box.replaceChildren(...parts);
				box.dataset.source = 'live';
			}
			const up = document.querySelector<HTMLElement>('[data-lf-updated]');
			if (up) {
				up.textContent = `Live, updated ${hhmm(live.updated)}.`;
				up.dataset.source = 'live';
			}
		} catch {
			// keep what the page shows
		} finally {
			document.documentElement.setAttribute('data-p2m-read', '');
		}
	};
	load();
	setInterval(() => document.visibilityState === 'visible' && load(), 60000);
}
