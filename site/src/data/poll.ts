// SPDX-License-Identifier: Apache-2.0
// The pages' reads of the gateway: at once, then every interval while the page is visible. A read that fails is
// tried again soon (RETRY_MS) before the interval takes over: the browser drops a page's requests when the
// reader's network changes or the machine wakes, and the page then showed the build's copy, or nothing, for a
// whole minute.

/** The waits before the next read after a read that failed, one after another; then the regular interval. */
export const RETRY_MS = [5000, 15000];

export interface Clock {
	setTimeout(f: () => void, ms: number): unknown;
	clearTimeout(t: unknown): void;
	setInterval(f: () => void, ms: number): unknown;
	visible(): boolean;
}

const browser: Clock = {
	setTimeout: (f, ms) => window.setTimeout(f, ms),
	clearTimeout: (t) => window.clearTimeout(t as number),
	setInterval: (f, ms) => window.setInterval(f, ms),
	visible: () => document.visibilityState === 'visible',
};

/**
 * Runs load at once and every `every` ms while the page is visible. load says whether the read worked: false (or
 * an exception) is a failed read, retried after each of RETRY_MS in turn until one works. Returns the first read.
 */
export function poll(load: () => Promise<boolean>, every: number, clock: Clock = browser): Promise<void> {
	let step = 0;
	let retry: unknown;
	const run = async () => {
		let ok = false;
		try {
			ok = await load();
		} catch {
			// a failed read
		}
		clock.clearTimeout(retry);
		retry = undefined;
		if (ok) step = 0;
		else if (step < RETRY_MS.length) retry = clock.setTimeout(() => clock.visible() && run(), RETRY_MS[step++]);
	};
	const first = run();
	clock.setInterval(() => clock.visible() && run(), every);
	return first;
}
