// Who served each task of "Every attempt on this leaf" (data/prove2me-attempts.ts), on both kinds of leaf page: the
// build's HTML never holds a name, so the browser fills each task's "Served by" cell from the gateway's records' task of
// the same id, and the line over the attempts from all of them. A task the records do not list says so.
// SPDX-License-Identifier: Apache-2.0
import { setHTML, trusted } from '../data/html';
import { servedCell } from '../data/prove2me-live';
import { servedSummaryHTML, type ServedTask } from '../data/prove2me-proof';
import type { Records } from '../data/prove2me-records';

export function fillServed(box: HTMLElement, live: Records) {
	const served = new Map(live.tasks.tasks.map((t) => [t.id, t.served_by]));
	const tpl = document.createElement('template');
	const tasks: ServedTask[] = [];
	box.querySelectorAll<HTMLElement>('tr[data-task]').forEach((tr) => {
		const cell = tr.querySelector('td.served');
		if (!cell) return;
		const task: ServedTask = { served: served.get(tr.dataset.task ?? '') ?? undefined, role: tr.dataset.role ?? '', steps: Number(tr.dataset.steps) || null };
		tasks.push(task);
		setHTML(tpl, servedCell(task));
		const next = tpl.content.firstElementChild;
		if (next) cell.replaceWith(next);
	});
	const line = box.querySelector<HTMLElement>('[data-th-served]');
	if (line && tasks.length) {
		setHTML(tpl, trusted(servedSummaryHTML(tasks))); // every value escaped (prove2me-proof.ts)
		const next = tpl.content.firstElementChild;
		if (next) line.replaceWith(next);
	}
}
