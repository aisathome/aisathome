// The message boards' preview (boards.ts): a board's feed as its threads, the preview over all boards, and a build that
// goes on without a preview when the boards do not answer. No network here: the feeds are the fixture's.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { fileURLToPath } from 'node:url';
import fixture from './fixtures/boards-feed.json';
import { BOARDS, LATEST, boardURL, dayText, feedURL, loadBoards, parseFeed, plain, previewOf, threadURL } from '../src/data/boards';

const fixturePath = fileURLToPath(new URL('./fixtures/boards-feed.json', import.meta.url));
const feeds: Record<string, string> = fixture.feeds;
/** A stand-in BOINC site answering each board's feed from the fixture. */
const site = async (url: string) => {
	const b = BOARDS.find((x) => feedURL(x.id) === url);
	if (!b) throw new Error(`unexpected ${url}`);
	return feeds[String(b.id)];
};
const at = new Date('2026-12-06T08:00:00Z');
const silent = () => {};

test('a feed as threads: titles as text, newest post first, nothing of a post', () => {
	const t = parseFeed(feeds['3'])!;
	assert.deepEqual(t.map((x) => x.id), [106, 103, 105, 104]);
	assert.equal(t[0].title, 'Test thread: a task & its log');
	assert.equal(t[2].title, 'Test thread: can\'t attach');
	assert.equal(t[0].at.toISOString(), '2026-12-05T10:15:00.000Z');
	assert.ok(!JSON.stringify(t).includes('never shows'));
	assert.deepEqual(parseFeed(feeds['2']), []);
});

test('not a feed, or an item that is not a whole thread: null, never a short list', () => {
	for (const bad of [undefined, 42, '', '<html><body>Unable to handle request</body></html>', feeds['1'].slice(0, 400)]) assert.equal(parseFeed(bad), null);
	assert.equal(parseFeed(feeds['1'].replace('forum_thread.php?id=101</link>', 'forum_forum.php?id=1</link>')), null);
	assert.equal(parseFeed(feeds['1'].replace('Tue, 01 Dec 2026 08:00:00 GMT', 'soon')), null);
	assert.equal(parseFeed(feeds['1'].replace('<![CDATA[Test thread: welcome]]>', '<![CDATA[ ]]>')), null);
	assert.equal(parseFeed(feeds['1'].replaceAll('id=101', 'id=102')), null);
});

test('plain text: tags dropped, entities decoded, unknown ones left', () => {
	assert.equal(plain('<![CDATA[ a &lt;b&gt;  &amp; &#x41;&#66; &unknown; <i>c</i> ]]>'), 'a <b> & AB &unknown; c');
});

test('the preview: every board with its threads and last post, the newest threads over all boards', () => {
	const p = previewOf(feeds, at)!;
	assert.deepEqual(p.boards.map((b) => [b.board.name, b.threads, b.last?.toISOString() ?? null]), [
		['News', 2, '2026-12-04T09:30:00.000Z'],
		['Number crunching', 0, null],
		['Problems and questions', 4, '2026-12-05T10:15:00.000Z'],
	]);
	assert.equal(p.latest.length, LATEST);
	assert.deepEqual(p.latest.map((t) => [t.id, t.board.id]), [[106, 3], [102, 1], [103, 3], [105, 3], [101, 1]]);
	assert.equal(p.at, at);
});

test('quiet boards: a preview with no thread', () => {
	const empty = Object.fromEntries(BOARDS.map((b) => [String(b.id), feeds['2']]));
	const p = previewOf(empty, at)!;
	assert.deepEqual(p.latest, []);
	assert.ok(p.boards.every((b) => b.threads === 0 && b.last === null));
});

test('a board without a feed: no preview at all', () => {
	assert.equal(previewOf({ '1': feeds['1'], '3': feeds['3'] }, at), null);
	assert.equal(previewOf({ ...feeds, '2': '<html>no such forum</html>' }, at), null);
	assert.equal(previewOf(feeds, new Date(NaN)), null);
});

test('the build: from the BOINC site, from a file, or none', async () => {
	const live = await loadBoards({}, site, () => at, silent);
	assert.equal(live?.at, at);
	assert.equal(live?.boards[2].threads, 4);
	assert.equal((await loadBoards({ BOARDS_FEED: 'boinc' }, site, () => at, silent))?.latest.length, LATEST);
	const file = await loadBoards({ BOARDS_FEED: fixturePath }, async () => { throw new Error('no network'); }, () => at, silent);
	assert.equal(file?.at.toISOString(), '2026-12-05T12:00:00.000Z');
	assert.equal(await loadBoards({ BOARDS_FEED: 'off' }, site, () => at, silent), null);
});

test('the boards down, slow or answering something else: the build goes on without a preview and says why', async () => {
	const lines: string[] = [];
	const network = Object.assign(new TypeError('fetch failed'), { cause: Object.assign(new Error('getaddrinfo ENOTFOUND'), { code: 'ENOTFOUND' }) });
	assert.equal(await loadBoards({}, async () => { throw network; }, () => at, (l) => lines.push(l)), null);
	assert.equal(await loadBoards({}, async (u) => (u === feedURL(2) ? '<html>Unable to handle request</html>' : site(u)), () => at, (l) => lines.push(l)), null);
	assert.equal(await loadBoards({}, async (u) => { if (u === feedURL(3)) throw new Error('HTTP 503'); return site(u); }, () => at, (l) => lines.push(l)), null);
	assert.equal(lines.length, 3);
	assert.match(lines[0], /^boards: no preview of the message boards in this build: fetch failed \(ENOTFOUND\)$/);
	assert.match(lines[1], /not a board’s feed$/);
	assert.match(lines[2], /HTTP 503$/);
});

test('a BOARDS_FEED file that is not one fails the build', async () => {
	await assert.rejects(loadBoards({ BOARDS_FEED: fileURLToPath(new URL('./fixtures/prove2me-records-2026-11-18.json', import.meta.url)) }, site, () => at, silent), /BOARDS_FEED=.* is not a file of the boards' feeds/);
	await assert.rejects(loadBoards({ BOARDS_FEED: '/nonexistent/boards.json' }, site, () => at, silent));
});

test('links and dates', () => {
	assert.equal(boardURL(2), 'https://boinc.aisathome.org/aisathome/forum_forum.php?id=2');
	assert.equal(threadURL(106), 'https://boinc.aisathome.org/aisathome/forum_thread.php?id=106');
	assert.equal(feedURL(1), 'https://boinc.aisathome.org/aisathome/forum_rss.php?forumid=1&ndays=3650');
	assert.equal(dayText(new Date('2027-01-02T23:59:00Z')), '2 Jan 2027');
});
