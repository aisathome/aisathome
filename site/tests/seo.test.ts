// What search engines and AI answer engines read (seo.ts): the JSON-LD of the home page and /node/, /robots.txt and
// /llms.txt, against the checks the built site gets too (scripts/seo-checks.mjs).
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { blogPostingJsonLd, breadcrumbJsonLd, docsTrail, faqJsonLd, homeDescription, homeJsonLd, homeTitle, jsonLdScript, llmsTxt, nodeJsonLd, origin, robotsTxt, searchCrawlers, trainingCrawlers } from '../src/data/seo';
import { readFileSync } from 'node:fs';
import { nodeRelease } from '../src/data/node-release';
import { blogPostingProblems, breadcrumbProblems, faqJsonLdProblems, jsonLdProblems, llmsProblems, nodeJsonLdProblems, robotsGroups, robotsProblems } from '../scripts/seo-checks.mjs';

test('the home JSON-LD is an Organization and a WebSite, on the given domain', () => {
	assert.deepEqual(jsonLdProblems(homeJsonLd(), origin), []);
	const staging = 'https://staging.aisathome.org';
	assert.deepEqual(jsonLdProblems(homeJsonLd(staging), staging), []);
	assert.deepEqual(JSON.parse(jsonLdScript(homeJsonLd())), homeJsonLd());
});

test('/node/ describes the node software once: the release, the GitHub download, its publisher by @id', () => {
	assert.deepEqual(nodeJsonLdProblems(nodeJsonLd(), origin), []);
	const staging = 'https://staging.aisathome.org';
	assert.deepEqual(nodeJsonLdProblems(nodeJsonLd(staging), staging), []);
	const app = nodeJsonLd()['@graph'].find((n) => n['@type'] === 'SoftwareApplication') as Record<string, unknown>;
	assert.equal(app.softwareVersion, nodeRelease.version.replace(/^v/, ''));
	assert.equal(app.releaseNotes, `https://github.com/aisathome/aisathome/releases/tag/${nodeRelease.version}`);
	assert.ok(!jsonLdProblems(homeJsonLd(), origin).length && !homeJsonLd()['@graph'].some((n) => n['@type'] === 'SoftwareApplication'));
	const moved = nodeJsonLd();
	(moved['@graph'][1] as Record<string, unknown>).downloadUrl = `${origin}/node/`;
	assert.ok(nodeJsonLdProblems(moved, origin).some((p) => p.includes('downloadUrl')));
	const paid = nodeJsonLd();
	(paid['@graph'][1] as { offers: { price: string } }).offers.price = '5';
	assert.ok(nodeJsonLdProblems(paid, origin).some((p) => p.includes('free Offer')));
});

test('the JSON-LD checks catch a wrong shape', () => {
	const bad = homeJsonLd();
	bad['@graph'] = bad['@graph'].filter((n) => n['@type'] !== 'WebSite');
	assert.ok(jsonLdProblems(bad, origin).includes('not exactly one WebSite'));
	const person = homeJsonLd();
	(person['@graph'][0] as Record<string, unknown>).founder = { '@type': 'Person', name: 'Someone' };
	assert.ok(jsonLdProblems(person, origin).includes('names a person or contact'));
	const both = homeJsonLd();
	both['@graph'].push(nodeJsonLd()['@graph'][1] as never);
	assert.ok(jsonLdProblems(both, origin).some((p) => p.includes('SoftwareApplication')));
});

test('a "</script>" in the JSON-LD cannot close its script element', () => {
	assert.equal(jsonLdScript({ a: '</script><b>' }), '{"a":"\\u003c/script>\\u003cb>"}');
});

test('robots.txt lets every crawler in, AI crawlers too, and names the sitemap', () => {
	assert.deepEqual(robotsProblems(robotsTxt(), origin), []);
	assert.ok(robotsProblems('User-agent: GPTBot\nDisallow: /\n', origin).length > 0);
	assert.ok(robotsProblems(robotsTxt().replace('Disallow: /stats/', 'Disallow: /science/'), origin).includes('disallows /science/ for ' + searchCrawlers.join(', ')));
});

test('robots.txt names the search and AI answer crawlers, with the same rules as every other crawler', () => {
	const groups = robotsGroups(robotsTxt());
	assert.deepEqual(groups.map((g) => g.agents), [searchCrawlers, ['*']]);
	assert.deepEqual(groups[0].rules, groups[1].rules);
	for (const a of ['OAI-SearchBot', 'ChatGPT-User', 'PerplexityBot', 'Perplexity-User', 'Claude-SearchBot', 'Claude-User', 'ClaudeBot', 'Googlebot', 'Bingbot']) {
		assert.ok(searchCrawlers.includes(a), a);
		assert.ok(robotsProblems(robotsTxt().replace(`User-agent: ${a}\n`, ''), origin).includes(`${a} is not named in exactly one group`), a);
	}
	// a named group that forgot the private paths would let those crawlers into the gateway's pages
	const loose = robotsTxt().replace(/^(User-agent: ClaudeBot\n)Disallow: \/v1\/\n/m, '$1');
	assert.ok(robotsProblems(loose, origin).some((p) => p.startsWith('does not disallow /v1/ for Googlebot')));
	// /account says noindex itself: robots.txt must not hide that from crawlers (Search Console, 2026-12-03)
	assert.ok(robotsProblems(`${robotsTxt()}`.replace('Disallow: /stats/', 'Disallow: /stats/\nDisallow: /account'), origin).some((p) => p.startsWith('disallows /account')));
});

test('robots.txt leaves the training crawlers under "*": changing their policy is a decision of its own', () => {
	for (const a of trainingCrawlers) {
		assert.ok(!robotsGroups(robotsTxt()).some((g) => g.agents.includes(a)), a);
		assert.ok(robotsProblems(`${robotsTxt()}\nUser-agent: ${a}\nDisallow: /\n`, origin).some((p) => p.startsWith(`names ${a}`)), a);
	}
});

test('llms.txt has the llmstxt.org shape, the main links and only the site’s own claims', () => {
	assert.deepEqual(llmsProblems(llmsTxt(), origin), []);
	assert.ok(llmsProblems(llmsTxt().replace('hardened, not confidential', 'confidential'), origin).includes('claims confidentiality'));
	assert.ok(llmsProblems(llmsTxt() + '\nThe Windows installer is signed.\n', origin).includes('claims a signed installer'));
	assert.ok(llmsProblems(llmsTxt().replace(`${origin}/use/api/`, `${origin}/x/`), origin).includes('no link to /use/api/'));
	assert.ok(llmsProblems(llmsTxt().replace(`${origin}/community/`, `${origin}/x/`), origin).includes('no link to /community/'));
	assert.ok(llmsProblems(llmsTxt().replace(`${origin}/leaderboard/`, `${origin}/x/`), origin).includes('no link to /leaderboard/'));
	assert.ok(llmsProblems(llmsTxt().replace('forum_index.php', 'forum.php'), origin).includes('no link to the message boards'));
	assert.ok(llmsProblems(llmsTxt().replace('no investors', 'no company, no investors'), origin).includes('says "no company"'));
	assert.match(llmsTxt(), /holding company as the legal operator/);
	// AMD cards run in BOINC: the summaries say GPUs, and the vendors are named where the two ways in are listed.
	assert.ok(!/NVIDIA/.test(homeDescription) && !/volunteers'\s+>?\s*NVIDIA/.test(llmsTxt()));
	assert.match(llmsTxt(), /\(NVIDIA; AMD in BOINC only\)/);
});

test('the home page title names the brand once', () => {
	assert.equal(homeTitle.match(/AIs@home/g)?.length, 1);
});

test('llms.txt states the build’s counts, dated, and the BOINC project; without them it leaves those lines out', () => {
	const facts = { proofs: 220, openTried: 337, asOf: '2026-12-16T08:00:00Z', tauCetiMerged: 27 };
	const text = llmsTxt(origin, facts);
	assert.deepEqual(llmsProblems(text, origin), []);
	assert.match(text, /as of 16 December 2026, prove2me has accepted 220 Lean 4 proofs\s+done by AIs@home with the model, from 337 open leaves tried\./);
	assert.match(text, /27 pull requests by the model were merged into Tau Ceti/);
	assert.ok(text.includes('https://boinc.aisathome.org/aisathome/') && text.includes(`${origin}/node/boinc/`));
	assert.match(llmsTxt(origin, { ...facts, proofs: 1, openTried: 1, asOf: '' }), /so far, prove2me has accepted 1 Lean 4 proof\s+done by AIs@home with the model, from 1 open leaf tried/);
	assert.ok(!/Science result|Tau Ceti, a library/.test(llmsTxt()));
});

test('the FAQ’s FAQPage is the page’s own questions and answers, as plain text', () => {
	const md = readFileSync(new URL('../src/content/docs/about/faq.md', import.meta.url), 'utf8').replace(/^---[\s\S]*?\n---\n/, '');
	const d = faqJsonLd(md, `${origin}/about/faq/`);
	const questions = [...md.matchAll(/^### (.+)$/gm)].map((m) => m[1]);
	assert.equal(questions.length, 14);
	assert.deepEqual(faqJsonLdProblems(d, questions), []);
	// A group's heading, and the closing line's, are in no answer.
	assert.deepEqual([...md.matchAll(/^## (.+)$/gm)].map((m) => m[1]), ['The project', 'Contributing a GPU', 'Using the model', 'Your question is not here?']);
	assert.match(d.mainEntity.find((q) => q.name === 'Why “AIs@home”?')!.acceptedAnswer.text, /“aisathome”\.$/);
	assert.match(d.mainEntity.at(-1)!.acceptedAnswer.text, /Model settings\.$/);
	const boinc = d.mainEntity.find((q) => q.name === 'Is AIs@home a BOINC project?');
	assert.match(boinc!.acceptedAnswer.text, /^Yes\. Attach the project URL https:\/\/boinc\.aisathome\.org\/aisathome\/ in BOINC Manager\./);
	assert.ok(!boinc!.acceptedAnswer.text.includes('](/'));
	assert.ok(faqJsonLdProblems(d, questions.slice(1)).length > 0);
});

test('docs pages get breadcrumbs from home through their section; other pages none', () => {
	assert.deepEqual(docsTrail('node/install', 'Install on Linux'), [{ name: 'Docs', path: '/docs/' }, { name: 'Run a node', path: '/node/' }, { name: 'Install on Linux', path: '/node/install/' }]);
	assert.deepEqual(docsTrail('use/api', 'API and opencode'), [{ name: 'Docs', path: '/docs/' }, { name: 'API and opencode', path: '/use/api/' }]);
	assert.deepEqual(docsTrail('node', 'Run a node'), [{ name: 'Docs', path: '/docs/' }, { name: 'Run a node', path: '/node/' }]);
	for (const id of ['', 'index', 'science/prove2me/theorems/p2m-057d7f', 'devlog/6-local-llm-inference-set-up-in-boinc', 'network']) assert.equal(docsTrail(id, 'x'), null, id);
	const d = breadcrumbJsonLd(docsTrail('about/faq', 'FAQ')!);
	assert.deepEqual(breadcrumbProblems(d, origin, `${origin}/about/faq/`), []);
	assert.deepEqual(d.itemListElement.map((i) => i.name), ['AIs@home', 'Docs', 'About', 'FAQ']);
	assert.ok(breadcrumbProblems(d, origin, `${origin}/about/`).length > 0);
});

test('a dev log post is a BlogPosting by the project, never a person', () => {
	const d = blogPostingJsonLd({ title: 'Local LLM inference set up in BOINC', summary: 'A BOINC task that runs Qwen3.8 27B on your GPU for Lean proofs, and how it works.', date: '2026-11-29', path: '/devlog/6-x/' });
	assert.deepEqual(blogPostingProblems(d, origin, `${origin}/devlog/6-x/`, '2026-11-29'), []);
	assert.ok(blogPostingProblems({ ...d, author: { '@type': 'Person', name: 'Someone' } }, origin, `${origin}/devlog/6-x/`, '2026-11-29').includes('names a person or contact'));
	assert.ok(blogPostingProblems(d, origin, `${origin}/devlog/6-x/`, '2026-11-30').length > 0);
});

test('the Organization’s sameAs names the GitHub organisation and its public repositories', () => {
	const org = homeJsonLd()['@graph'][0] as { sameAs: string[] };
	for (const u of ['https://github.com/aisathome', 'https://github.com/aisathome/aisathome', 'https://github.com/aisathome/prove2me-agent']) assert.ok(org.sameAs.includes(u), u);
});
