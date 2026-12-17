// /llms.txt (https://llmstxt.org, src/data/seo.ts): what AIs@home is, for language models and AI answer engines. Its counts
// come from the records the build read, as the home page's science line does (prove2me-build.ts), and from the frozen
// Tau Ceti data, so they never go stale between builds.
import type { APIRoute } from 'astro';
import { llmsTxt, origin } from '../data/seo';
import { p2m } from '../data/prove2me';
import { historyOf, scienceView } from '../data/prove2me-records';
import { buildRecords } from '../data/prove2me-build';
import { science } from '../data/science';

export const GET: APIRoute = async () => {
	const view = scienceView(historyOf(p2m), (await buildRecords()).records);
	const facts = { proofs: view.kpis.proofs, openTried: view.kpis.openTried, asOf: view.updated, tauCetiMerged: science.merged };
	return new Response(llmsTxt(origin, facts), { headers: { 'Content-Type': 'text/plain; charset=utf-8' } });
};
