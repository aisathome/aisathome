// The gateway's public prove2me records for the site's build (since 2026-11-23,
// no manual data pushes): every build fetches the campaigns, results and tasks (prove2me-records.ts fetchRecords, every page)
// from the gateway of the domain it builds for, so each deploy's page without JavaScript, and the browser's page before
// the gateway answers, carry the records as they were at the build. The browser then reads the same records live.
//
//   P2M_RECORDS unset or "gateway"   fetch from https://api.<PUBLIC_DOMAIN>; if that fails, the build fails
//   P2M_RECORDS=<path>               a records file of the same shape (the tests, CI and an offline build)
//
// There is no committed copy to fall back on (2026-12-12): one went stale within days and grew the repository's history
// with every refresh, and a deploy that cannot read the gateway keeps the site it serves rather than publish old records.
// The build reads the gateway's API host, not the site's: staging's site sits behind a password, its API does not.
//
// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from 'node:fs';
import { BUILD_PAGES, PageError, TASKS_URL, parseTasks } from './prove2me-current';
import { CAMPAIGNS_URL, RESULTS_URL, fetchRecords, parseCampaigns, parseResults, type Records } from './prove2me-records';
import { domain } from './site';

/** Where the build's records came from: the gateway, or a file named by P2M_RECORDS. */
export type RecordsFrom = 'gateway' | 'file';
export interface BuildRecords {
	records: Records;
	from: RecordsFrom;
}

/** The records without who served each task (`served_by`): a GPU's owner's public username is shown only live, from the
 * gateway's current list, never in the build's HTML, so a username cleared on the gateway leaves the site at once
 * instead of staying in pages built while it was set (prove2me-proof.ts). */
export function withoutServed(r: Records): Records {
	return { ...r, tasks: { ...r.tasks, tasks: r.tasks.tasks.map(({ served_by: _, ...t }) => t) } };
}

/** A records file (a test fixture, an offline build's): each list as one page of the gateway's answer. Null when it is
 * not one. */
export function recordsOf(d: unknown): Records | null {
	const v = d as { campaigns?: unknown; results?: unknown; tasks?: unknown };
	const c = parseCampaigns(v?.campaigns);
	const r = parseResults(v?.results);
	const t = parseTasks(v?.tasks);
	return c && r && t ? { updated: t.updated, campaigns: c.items, results: r.items, tasks: t } : null;
}

/** A URL's JSON from the gateway at `base`, within `ms`; throws on an HTTP error, a timeout or a body that is not JSON. */
const getFrom = (base: string, ms: number) => async (url: string) => {
	const ctl = new AbortController();
	const timer = setTimeout(() => ctl.abort(new Error(`no answer within ${ms / 1000} s`)), ms);
	try {
		const res = await fetch(base + url, { signal: ctl.signal, headers: { accept: 'application/json', 'user-agent': 'aisathome-site-build' } });
		if (!res.ok) throw new Error(`HTTP ${res.status}`);
		return await res.json();
	} finally {
		clearTimeout(timer);
	}
};

/** Why a fetch failed, in a line: its message and, for a network error, the cause Node gives (ENOTFOUND, ECONNREFUSED). */
export function causeOf(e: unknown): string {
	if (!(e instanceof Error)) return String(e);
	const c = e.cause;
	const more = c instanceof Error ? ((c as Error & { code?: string }).code ?? c.message) : c ? String(c) : '';
	return more && more !== e.message ? `${e.message} (${more})` : e.message;
}

/** The gateway the build reads (see above). */
export const gatewayOf = (env: Record<string, string | undefined>) => `https://api.${env.PUBLIC_DOMAIN || domain}`;

/** The build's records as `env` asks (see above); `get` fetches a path from the gateway (tests pass their own). Throws,
 * naming the URL and the cause, when the gateway does not answer with its records: the build fails. */
export async function loadRecords(
	env: Record<string, string | undefined> = process.env,
	get: (url: string) => Promise<unknown> = getFrom(gatewayOf(env), 20000),
): Promise<BuildRecords> {
	const want = env.P2M_RECORDS ?? '';
	if (want && want !== 'gateway') {
		const r = recordsOf(JSON.parse(readFileSync(want, 'utf8')));
		if (!r) throw new Error(`prove2me: P2M_RECORDS=${want} is not a records file`);
		return { records: r, from: 'file' };
	}
	const base = gatewayOf(env);
	let failed: string | null = null;
	// The build reads every page of every list or fails: a record left out (a page cut off, a row that does not parse)
	// would publish history and totals with a gap, where a failed build keeps the site that is up.
	const live = await fetchRecords(
		async (url) => {
			try {
				return await get(url);
			} catch (e) {
				failed ??= `${base}${url}: ${causeOf(e)}`;
				throw e;
			}
		},
		undefined,
		{ whole: true, maxPages: BUILD_PAGES },
	).catch((e) => {
		failed ??= e instanceof PageError ? base + e.message : `${base}: ${causeOf(e)}`;
		return null;
	});
	if (live) return { records: live, from: 'gateway' };
	const what = failed ?? `${base}: an answer that is not the gateway's records (${[CAMPAIGNS_URL, RESULTS_URL, TASKS_URL].join(', ')})`;
	throw new Error(
		`prove2me: the build could not read the gateway's public records from ${what}. ` +
			'The site is built from the gateway it serves: deploy again once it answers, or set P2M_RECORDS to a records file for an offline build (site/README.md).',
	);
}

let once: Promise<BuildRecords> | null = null;
/** The build's records, fetched once per build (every page that shows them reads the same), without who served each task
 * (withoutServed). */
export const buildRecords = () => (once ??= loadRecords().then((b) => ({ ...b, records: withoutServed(b.records) })));
