// The build's records (prove2me-build.ts): from the gateway, or a file. A gateway that does not answer with its records
// fails the build, naming the URL and the cause; there is no copy to fall back on. No network here: the gateway is a
// stand-in.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { fileURLToPath } from 'node:url';
import fixture from './fixtures/prove2me-records-2026-11-18.json';
import { causeOf, gatewayOf, loadRecords, recordsOf } from '../src/data/prove2me-build';

const fixturePath = fileURLToPath(new URL('./fixtures/prove2me-records-2026-11-18.json', import.meta.url));
/** A stand-in gateway answering from the fixture, page by page as the real one (one page each here). */
const gateway = async (url: string) => {
	if (url.startsWith('/v1/projects/prove2me/campaigns')) return fixture.campaigns;
	if (url.startsWith('/v1/projects/prove2me/results')) return fixture.results;
	if (url.startsWith('/v1/tasks')) return fixture.tasks;
	throw new Error(`unexpected ${url}`);
};

test('from the gateway: every list', async () => {
	const r = await loadRecords({}, gateway);
	assert.equal(r.from, 'gateway');
	assert.equal(r.records.updated, fixture.tasks.updated);
	assert.equal(r.records.tasks.tasks.length, fixture.tasks.tasks.length);
	assert.equal(r.records.campaigns.length, fixture.campaigns.campaigns.length);
	assert.equal((await loadRecords({ P2M_RECORDS: 'gateway' }, gateway)).from, 'gateway');
});

test('the gateway the build reads: the API host of the domain it builds for', () => {
	assert.equal(gatewayOf({}), 'https://api.aisathome.org');
	assert.equal(gatewayOf({ PUBLIC_DOMAIN: 'staging.aisathome.org' }), 'https://api.staging.aisathome.org');
});

test('the gateway down: the build fails, naming the URL and the cause', async () => {
	const network = Object.assign(new TypeError('fetch failed'), { cause: Object.assign(new Error('getaddrinfo ENOTFOUND api.aisathome.org'), { code: 'ENOTFOUND' }) });
	await assert.rejects(
		loadRecords({}, async () => { throw network; }),
		(e: Error) => {
			assert.match(e.message, /^prove2me: the build could not read the gateway's public records from https:\/\/api\.aisathome\.org\/v1\/[^ ]+: fetch failed \(ENOTFOUND\)\./);
			assert.match(e.message, /P2M_RECORDS/);
			return true;
		},
	);
	// one list failing is enough, and its URL is the one named
	const noTasks = async (url: string) => {
		if (url.startsWith('/v1/tasks')) throw new Error('HTTP 502');
		return gateway(url);
	};
	await assert.rejects(loadRecords({ PUBLIC_DOMAIN: 'staging.aisathome.org' }, noTasks), /from https:\/\/api\.staging\.aisathome\.org\/v1\/tasks\?project=prove2me&limit=500: HTTP 502\./);
});

test('the gateway answering nonsense: the build fails and says what it got', async () => {
	await assert.rejects(loadRecords({}, async () => ({ nope: true })), /from https:\/\/api\.aisathome\.org\/v1\/[^ ]+: not a page of the gateway's list\./);
});

/** The fixture's tasks as pages of one task, each pointing at the next (`next`), from `cursor` on. */
const pagedTasks = (cursor: (i: number) => string | null) => async (url: string) => {
	if (!url.startsWith('/v1/tasks')) return gateway(url);
	const i = Number(new URL(url, 'https://x').searchParams.get('after') ?? 0);
	const tasks = fixture.tasks.tasks.slice(i, i + 1);
	return { ...fixture.tasks, tasks, next: i + 1 < fixture.tasks.tasks.length ? cursor(i + 1) : null };
};

test('the build reads every page, and fails rather than publish part of a list', async () => {
	const n = fixture.tasks.tasks.length;
	assert.ok(n > 3, 'the fixture has more than three tasks');
	const all = await loadRecords({}, pagedTasks((i) => String(i)));
	assert.equal(all.records.tasks.tasks.length, n, 'every page read');
	// a cursor that comes back: a loop on the gateway's side, not the end of the list
	await assert.rejects(loadRecords({}, pagedTasks(() => '1')), /\/v1\/tasks\?project=prove2me&limit=500&after=1: the cursor 1 came back again\./);
});

test('the build fails on a row it would leave out, naming the page', async () => {
	const broken = async (url: string) => {
		if (!url.startsWith('/v1/projects/prove2me/results')) return gateway(url);
		const [first, ...rest] = fixture.results.results;
		return { ...fixture.results, results: [{ ...first, submitted_at: 'yesterday' }, ...rest] };
	};
	await assert.rejects(loadRecords({}, broken), /\/v1\/projects\/prove2me\/results[^ ]*: 1 row\(s\) not as the gateway's records should be\./);
});

test('P2M_RECORDS=<path>: a file, without asking the gateway', async () => {
	const f = await loadRecords({ P2M_RECORDS: fixturePath }, async () => assert.fail('the gateway was asked'));
	assert.equal(f.from, 'file');
	assert.equal(f.records.updated, fixture.tasks.updated);
	await assert.rejects(loadRecords({ P2M_RECORDS: fileURLToPath(new URL('../package.json', import.meta.url)) }), /is not a records file/);
	// the old mode is gone: "snapshot" is a path like any other, and there is no such file
	await assert.rejects(loadRecords({ P2M_RECORDS: 'snapshot' }, async () => assert.fail('the gateway was asked')), /ENOENT/);
});

test('a fetch error in a line: its message and the cause Node gives', () => {
	assert.equal(causeOf(new Error('HTTP 503')), 'HTTP 503');
	assert.equal(causeOf(Object.assign(new TypeError('fetch failed'), { cause: Object.assign(new Error('connect ECONNREFUSED 1.2.3.4:443'), { code: 'ECONNREFUSED' }) })), 'fetch failed (ECONNREFUSED)');
	assert.equal(causeOf(Object.assign(new Error('This operation was aborted'), { cause: new Error('no answer within 20 s') })), 'This operation was aborted (no answer within 20 s)');
	assert.equal(causeOf('down'), 'down');
});

test('a records file is one, anything else is not', () => {
	assert.ok(recordsOf(fixture));
	assert.equal(recordsOf({ campaigns: {}, results: {}, tasks: {} }), null);
});
