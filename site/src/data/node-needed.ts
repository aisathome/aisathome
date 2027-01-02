// "Is my GPU needed right now?" on /node/ (components/NodeNeeded.astro) and the short line of it on a leaf's page
// (scripts/leaf-waiting.ts): one line from the gateway's public numbers,
// the open prove2me tasks (GET /v1/tasks, queued and leased) and, when it answers, the nodes online (GET /v1/stats).
// Pure, unit-tested (tests/node-needed.test.ts). Counts only: no task, node or person is named.
// SPDX-License-Identifier: Apache-2.0

/** The open tasks, at most one page of them: a longer queue reads "500 or more". */
export const NEEDED_LIMIT = 500;
export const NEEDED_TASKS_URL = `/v1/tasks?project=prove2me&state=queued,leased&limit=${NEEDED_LIMIT}`;
export const NEEDED_STATS_URL = '/v1/stats';

export interface Needed {
	/** The short answer beside the question. */
	verdict: 'Yes' | 'Not this minute';
	text: string;
	/** The short line of a leaf's page: "78 proof tasks are waiting for a free GPU." */
	waiting: string;
}

const count = (n: number, more: boolean, one: string, many: string) => `${n}${more ? ' or more' : ''} ${n === 1 && !more ? one : many}`;

/** The line from the two answers, or null when the tasks' answer is not one to show (the page keeps its plain text).
 * `stats` may be anything: without a count of nodes online the line leaves them out. */
export function neededView(tasks: unknown, stats?: unknown): Needed | null {
	if (!tasks || typeof tasks !== 'object') return null;
	const { tasks: list, next, updated } = tasks as Record<string, unknown>;
	const at = new Date(typeof updated === 'string' ? updated : NaN);
	if (!Array.isArray(list) || Number.isNaN(at.getTime())) return null;
	let waiting = 0, running = 0;
	for (const t of list) {
		const state = (t as Record<string, unknown> | null)?.state;
		if (state === 'queued') waiting++;
		else if (state === 'leased') running++;
		else return null;
	}
	const more = typeof next === 'string' && next !== '';
	const online = (stats as { nodes?: { online?: unknown } } | null | undefined)?.nodes?.online;
	const nodes = typeof online === 'number' && Number.isInteger(online) && online >= 0 ? ` ${count(online, false, 'node is', 'nodes are')} online.` : '';
	const hhmm = `${String(at.getUTCHours()).padStart(2, '0')}:${String(at.getUTCMinutes()).padStart(2, '0')}`;
	if (!waiting && !more) {
		const now = running ? `No science task is waiting; ${count(running, false, 'is', 'are')} running` : 'No science task is waiting or running';
		const idle = `No proof task is waiting right now${running ? `; ${count(running, false, 'is', 'are')} running` : ''}. The next trial needs GPUs again.`;
		return { verdict: 'Not this minute', text: `${now}, as of ${hhmm} UTC.${nodes} The work comes in trials, and the next one needs GPUs again.`, waiting: idle };
	}
	// A full page: the split between waiting and running is of that page only, so the line gives the sum.
	const open = more
		? `${count(list.length, true, 'science task is', 'science tasks are')} waiting or running`
		: `${count(waiting, false, 'science task is', 'science tasks are')} waiting and ${running} ${running === 1 ? 'is' : 'are'} running`;
	const waitingLine = more
		? `${count(list.length, true, 'proof task is', 'proof tasks are')} waiting or running.`
		: `${count(waiting, false, 'proof task is', 'proof tasks are')} waiting for a free GPU.`;
	return { verdict: 'Yes', text: `${open}, as of ${hhmm} UTC.${nodes}`, waiting: waitingLine };
}
