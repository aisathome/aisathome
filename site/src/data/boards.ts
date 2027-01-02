// The message boards' preview on /community/: the newest threads and each board's thread count and last post, read by
// the build from the BOINC project's own RSS feeds (forum_rss.php, one feed per board, one item per thread with the time
// of its newest post). The feeds send no CORS headers, so a browser on this site cannot read them: the preview is a copy
// from the site's build, and the page says so with its date. The feeds carry no reply or post counts; none are shown.
//
//   BOARDS_FEED unset or "boinc"   fetch the three feeds from the BOINC project
//   BOARDS_FEED=<path>             a file {"at": "<ISO time>", "feeds": {"<board id>": "<RSS>"}} (the tests, CI, offline)
//   BOARDS_FEED=off                no preview
//
// The preview is all or nothing: when any feed does not answer, or is not a feed, the build goes on without it (a line in
// the build's log says why) and the page names the boards and links to them, as it does with BOARDS_FEED=off. A
// BOARDS_FEED file that is not one fails the build. Only a
// thread's title, number and time are used, never a post's text or its author. Titles are text: the page escapes them.
//
// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from 'node:fs';
import { links } from './home';

/** The project's boards, as the BOINC site lists them. */
export const BOARDS = [
	{ id: 1, name: 'News', about: 'New app versions, outages, changes announced in advance' },
	{ id: 2, name: 'Number crunching', about: 'Credit, performance, GPUs and settings' },
	{ id: 3, name: 'Problems and questions', about: 'Attaching, tasks that fail, anything that does not work' },
] as const;
export type Board = (typeof BOARDS)[number];

export const boardURL = (id: number) => `${links.boincProject}forum_forum.php?id=${id}`;
export const threadURL = (id: number) => `${links.boincProject}forum_thread.php?id=${id}`;
/** A board's feed: every thread that is not hidden, newest post first (`ndays` is how far back the feed looks). */
export const feedURL = (id: number) => `${links.boincProject}forum_rss.php?forumid=${id}&ndays=3650`;

export interface Thread {
	id: number;
	title: string;
	/** When its newest post was written. */
	at: Date;
}
export interface BoardState {
	board: Board;
	threads: number;
	/** The newest post on the board; null when it has no thread. */
	last: Date | null;
}
export interface LatestThread extends Thread {
	board: Board;
}
export interface BoardsPreview {
	/** When the feeds were read. */
	at: Date;
	boards: BoardState[];
	/** The threads with the newest posts, over all boards. */
	latest: LatestThread[];
}

/** How many threads the preview lists. */
export const LATEST = 5;

const ENTITIES: Record<string, string> = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ' };
/** A feed's text as plain text: CDATA unwrapped, tags dropped, the common entities decoded, white space folded. */
export function plain(s: string): string {
	const point = (n: number, raw: string) => (Number.isInteger(n) && n > 0 && n <= 0x10ffff ? String.fromCodePoint(n) : raw);
	return s
		.replace(/<!\[CDATA\[([\s\S]*?)\]\]>/g, '$1')
		.replace(/<[^>]*>/g, '')
		.replace(/&(#x[0-9a-f]+|#\d+|[a-z]+);/gi, (raw, e: string) =>
			e[0] === '#' ? point(/^#x/i.test(e) ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10), raw) : (ENTITIES[e.toLowerCase()] ?? raw),
		)
		.replace(/\s+/g, ' ')
		.trim();
}

const tag = (xml: string, name: string) => xml.match(new RegExp(`<${name}\\b[^>]*>([\\s\\S]*?)</${name}>`))?.[1] ?? null;

/** A board's feed as its threads, newest post first; null when the text is not such a feed, or when any item is not a
 * whole thread (a title, a thread link, a time): a feed is read whole or not at all, so a count is never short. */
export function parseFeed(xml: unknown): Thread[] | null {
	if (typeof xml !== 'string' || !/<rss\b[^>]*>[\s\S]*<channel>[\s\S]*<\/channel>\s*<\/rss>\s*$/.test(xml)) return null;
	const threads: Thread[] = [];
	const seen = new Set<number>();
	for (const [, item] of xml.matchAll(/<item>([\s\S]*?)<\/item>/g)) {
		const title = plain(tag(item, 'title') ?? '');
		const id = Number(plain(tag(item, 'link') ?? '').match(/\/forum_thread\.php\?id=(\d+)$/)?.[1] ?? NaN);
		const at = new Date(plain(tag(item, 'pubDate') ?? ''));
		if (!title || !Number.isSafeInteger(id) || Number.isNaN(at.getTime()) || seen.has(id)) return null;
		seen.add(id);
		threads.push({ id, title, at });
	}
	return threads.sort((a, b) => b.at.getTime() - a.at.getTime());
}

/** The preview from every board's feed, read at `at`; null when a board's feed is missing or is not a feed. */
export function previewOf(feeds: Record<string, unknown>, at: Date): BoardsPreview | null {
	if (Number.isNaN(at.getTime())) return null;
	const boards: BoardState[] = [];
	const all: LatestThread[] = [];
	for (const board of BOARDS) {
		const threads = parseFeed(feeds?.[String(board.id)]);
		if (!threads) return null;
		boards.push({ board, threads: threads.length, last: threads[0]?.at ?? null });
		all.push(...threads.map((t) => ({ ...t, board })));
	}
	return { at, boards, latest: all.sort((a, b) => b.at.getTime() - a.at.getTime()).slice(0, LATEST) };
}

/** A URL's text within `ms`; throws on an HTTP error or a timeout. */
const getText = (ms: number) => async (url: string) => {
	const ctl = new AbortController();
	const timer = setTimeout(() => ctl.abort(new Error(`no answer within ${ms / 1000} s`)), ms);
	try {
		const res = await fetch(url, { signal: ctl.signal, headers: { accept: 'application/xml', 'user-agent': 'aisathome-site-build' } });
		if (!res.ok) throw new Error(`HTTP ${res.status}`);
		return await res.text();
	} finally {
		clearTimeout(timer);
	}
};

/** The build's preview as `env` asks (see above), or null for a page without one. A fetch that fails never throws: the
 * boards are another server's, and the site builds the same when they are down. Only a BOARDS_FEED file that is not one
 * fails the build. `get` fetches a URL's text (tests pass their own). */
export async function loadBoards(
	env: Record<string, string | undefined> = process.env,
	get: (url: string) => Promise<string> = getText(10000),
	now: () => Date = () => new Date(),
	log: (line: string) => void = console.warn,
): Promise<BoardsPreview | null> {
	const want = env.BOARDS_FEED ?? '';
	if (want === 'off') return null;
	if (want && want !== 'boinc') {
		// A file that was asked for and is not one is a mistake in the build's settings, not a server that is down.
		const f = JSON.parse(readFileSync(want, 'utf8')) as { at?: unknown; feeds?: Record<string, unknown> };
		const p = previewOf(f?.feeds ?? {}, new Date(typeof f?.at === 'string' ? f.at : NaN));
		if (!p) throw new Error(`boards: BOARDS_FEED=${want} is not a file of the boards' feeds`);
		return p;
	}
	try {
		const feeds: Record<string, unknown> = {};
		await Promise.all(BOARDS.map(async (b) => (feeds[String(b.id)] = await get(feedURL(b.id)))));
		const p = previewOf(feeds, now());
		if (!p) throw new Error('an answer that is not a board’s feed');
		return p;
	} catch (e) {
		const cause = e instanceof Error && e.cause instanceof Error ? ` (${(e.cause as Error & { code?: string }).code ?? e.cause.message})` : '';
		log(`boards: no preview of the message boards in this build: ${e instanceof Error ? e.message : String(e)}${cause}`);
		return null;
	}
}

let once: Promise<BoardsPreview | null> | null = null;
/** The build's preview, read once per build. */
export const buildBoards = () => (once ??= loadBoards());

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
/** "2 Jan 2027", UTC: a date that stays right however old the build is (no "8 hours ago"). */
export const dayText = (d: Date) => `${d.getUTCDate()} ${MONTHS[d.getUTCMonth()]} ${d.getUTCFullYear()}`;
