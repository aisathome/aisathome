// "N proof tasks are waiting for a free GPU." in a leaf page's call to contribute (components/LeafPage.astro): the
// short line of /node/'s "Is my GPU needed right now?" (data/node-needed.ts neededView, the same open tasks of the
// gateway), read on load and every minute while the tab is visible. The build leaves the line empty and hidden; it
// shows only with real numbers and hides again on any failure: never a dash, a zero by default or an error text.
// Also the call's sentence on what the proof took (prove2me-theorems.ts ctaCost), which the pages' scripts keep in step
// with the box's figure when they draw it again from the gateway's records.
// SPDX-License-Identifier: Apache-2.0
import { NEEDED_TASKS_URL, neededView } from '../data/node-needed';
import { getJSON } from '../data/prove2me-records';

export function liveWaiting() {
	const line = document.querySelector<HTMLElement>('[data-th-waiting]');
	if (!line || !window.fetch) return;
	const load = async () => {
		const v = neededView(await getJSON(NEEDED_TASKS_URL).catch(() => null));
		if (v) line.textContent = v.waiting;
		line.hidden = !v;
	};
	load();
	setInterval(() => document.visibilityState === 'visible' && load(), 60000);
}

/** The call to contribute's sentence on what the proof took, under its heading: set to `text`, or taken away when there
 * is none (a leaf without an accepted proof, a reuse, a proof without a count). */
export function showProofCost(text: string | null) {
	const head = document.querySelector<HTMLElement>('[data-th-cta] [data-th-cta-head]');
	if (!head) return;
	let line = head.parentElement!.querySelector<HTMLElement>('[data-th-cta-cost]');
	if (!text) return line?.remove();
	if (!line) {
		line = document.createElement('p');
		line.className = 'th-cta-hours';
		line.dataset.thCtaCost = '';
		head.after(line);
	}
	line.textContent = text;
}
