// Refresh the committed copy of the proved theorems' statements (src/data/science/prove2me-statements.json) from their
// public pages on prove2.me (src/data/prove2me-statements.ts): adds every accepted leaf of the gateway's records that the
// copy lacks, or has for another link; --all reads every one again. One page at a time, a second apart. A build also
// fetches the few the copy lacks, so this is never a step of a deploy. `npm run statements [-- --all]`
// (PUBLIC_DOMAIN picks the gateway whose records list the leaves).
// SPDX-License-Identifier: Apache-2.0
import { readFileSync, writeFileSync } from 'node:fs';
import { createServer } from 'vite';

const root = new URL('..', import.meta.url).pathname;
const out = new URL('../src/data/science/prove2me-statements.json', import.meta.url).pathname;
const all = process.argv.includes('--all');
// the build's records only: this script reads prove2me itself, below
process.env.P2M_STATEMENTS = 'snapshot';

const vite = await createServer({
	root,
	configFile: false,
	logLevel: 'error',
	appType: 'custom',
	server: { middlewareMode: true, hmr: false, watch: null },
	optimizeDeps: { noDiscovery: true, include: [] },
});
try {
	const { statementsOf, parseTheoremPage, fetchTheoremPage } = await vite.ssrLoadModule('/src/data/prove2me-statements.ts');
	const { buildTheorems } = await vite.ssrLoadModule('/src/data/prove2me-theorems-build.ts');
	const { pages, from } = await buildTheorems();
	if (from !== 'gateway') throw new Error(`the gateway's records did not answer (the build would use: ${from})`);
	const copy = statementsOf(JSON.parse(readFileSync(out, 'utf8')));
	const todo = pages.filter((t) => t.url && (all || copy.get(t.leaf)?.url !== t.url));
	let added = 0;
	for (const [i, t] of todo.entries()) {
		if (i) await new Promise((r) => setTimeout(r, 1000));
		const now = new Date().toISOString().replace(/\.\d+Z$/, 'Z');
		try {
			const s = parseTheoremPage(await fetchTheoremPage(t.url), t.url, now);
			if (s) {
				copy.set(t.leaf, s);
				added++;
			} else console.warn(`${t.leaf}: no Lean statement on ${t.url}`);
		} catch (e) {
			console.warn(`${t.leaf}: ${t.url}: ${e.message}`);
		}
	}
	const statements = Object.fromEntries([...copy].sort(([a], [b]) => a.localeCompare(b)));
	const source =
		'The public theorem pages on https://prove2.me (each entry\'s url), read by the site\'s npm run statements: statement, statement in words, author and source as prove2me publishes them, under the Apache License 2.0.';
	writeFileSync(out, `${JSON.stringify({ source, statements }, null, '\t')}\n`);
	console.log(`${out}: ${copy.size} statements (${added} read now, ${todo.length - added} failed) for ${pages.length} accepted leaves`);
} finally {
	await vite.close();
}
