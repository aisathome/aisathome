// What search engines and AI answer engines read: the home page's title and structured data
// (JSON-LD, schema.org), /robots.txt and /llms.txt (llmstxt.org). The share image's tags are in
// astro.config.mjs (every page); the image itself is drawn by scripts/share-image.mjs.
// Facts here must match the pages they summarise. SPDX-License-Identifier: Apache-2.0
import { domain } from './site';
import { anonCommand, needs, nodeRelease, repoURL } from './node-release';

export const origin = `https://${domain}`;
export const githubOrg = 'https://github.com/aisathome';
// The project's public repositories: the code (gateway, node, site, BOINC app) and the proof agent.
export const githubRepos = [`${githubOrg}/aisathome`, `${githubOrg}/prove2me-agent`];
// The BOINC project, as BOINC Manager's "Add project" takes it.
export const boincProjectURL = 'https://boinc.aisathome.org/aisathome/';
// Its message boards: where volunteers ask for help and compare credit and settings.
export const boincBoardsURL = `${boincProjectURL}forum_index.php`;
export const tagline = 'Open-weight AI on volunteers’ GPUs';
export const description = 'Open-weight AI on volunteers’ GPUs. Non-commercial and open source.';
// The home page's own description (search results show it under the title): what you can do there.
export const homeDescription =
	'Volunteer computing for open-weight LLMs, BOINC-style: Qwen3.8 27B on volunteers’ GPUs. Free chat and OpenAI-compatible API. Non-commercial, open source.';
// How the name is written where "@" cannot go (the domain, the GitHub organisation): for search engines
// and AI answers, in the JSON-LD and llms.txt.
export const alternateName = 'aisathome';
// The home page's <title> (others are "<page> | AIs@home", Starlight's own).
export const homeTitle = `AIs@home: open-weight AI on volunteers’ GPUs`;

// Served by the gateway, not the static site: kept out of search results. /account is not here: it says noindex
// itself (<meta name="robots" content="noindex">), and a crawler blocked by robots.txt never reads that, so Google
// listed the bare URL (Search Console, 2026-12-03). /__login is gone (404).
export const privatePaths = ['/v1/', '/stats/'];

/** The home page's schema.org graph: the project and its website. The node software is described on /node/
 * (nodeJsonLd), the page about it, once. */
export function homeJsonLd(base = origin) {
	const org = `${base}/#organization`;
	return {
		'@context': 'https://schema.org',
		'@graph': [
			{
				'@type': 'Organization',
				'@id': org,
				name: 'AIs@home',
				alternateName: alternateName,
				url: `${base}/`,
				logo: { '@type': 'ImageObject', url: `${base}/logo-512.png`, width: 512, height: 512 },
				description,
				sameAs: [githubOrg, ...githubRepos, 'https://www.reddit.com/r/aisathome/'],
			},
			{
				'@type': 'WebSite',
				'@id': `${base}/#website`,
				name: 'AIs@home',
				alternateName: alternateName,
				url: `${base}/`,
				description,
				inLanguage: 'en',
				publisher: { '@id': org },
			},
		],
	};
}

/** /node/'s schema.org graph: the node software (its @id is /node/#software), published by the project
 * (the Organization, defined on the home page and referred to by its @id). */
export function nodeJsonLd(base = origin) {
	const org = `${base}/#organization`;
	return {
		'@context': 'https://schema.org',
		'@graph': [
			{ '@type': 'Organization', '@id': org, name: 'AIs@home', url: `${base}/` },
			{
				'@type': 'SoftwareApplication',
				'@id': `${base}/node/#software`,
				name: 'AIs@home node',
				alternateName: 'aisathome-node',
				description:
					'Lets a volunteer’s NVIDIA GPU (16 GB or more) serve the open-weight model Qwen3.8 27B to AIs@home users and science projects. One command on Linux, an installer on Windows; no account needed to start. Voluntary and unpaid.',
				url: `${base}/node/`,
				installUrl: `${base}/node/`,
				downloadUrl: `${repoURL}/releases/latest`,
				operatingSystem: 'Linux, Windows 10, Windows 11',
				applicationCategory: 'UtilitiesApplication',
				softwareVersion: nodeRelease.version.replace(/^v/, ''),
				releaseNotes: `${repoURL}/releases/tag/${nodeRelease.version}`,
				softwareRequirements: `NVIDIA GPU with 16 GB of memory or more; NVIDIA driver ${needs.linuxDriver} or newer (Linux) or ${needs.windowsDriver} or newer (Windows)`,
				license: 'https://www.apache.org/licenses/LICENSE-2.0',
				isAccessibleForFree: true,
				offers: { '@type': 'Offer', price: '0', priceCurrency: 'USD' },
				publisher: { '@id': org },
				sameAs: repoURL,
			},
		],
	};
}

/** Markdown to the plain text a question's answer is in JSON-LD: links keep their text, emphasis and code marks go,
 * lines are joined. */
export const plainText = (md: string) =>
	md
		.replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
		.replace(/[*_`]+/g, '')
		.replace(/\s+/g, ' ')
		.trim();

/** The FAQ's schema.org FAQPage, from the page's own Markdown: every "### " heading is a question and the text under
 * it, to the next heading of any level, its answer (the "## " headings group the questions). So the structured data
 * says what the page says, never more. */
export function faqJsonLd(markdown: string, url: string) {
	const entries = markdown
		.split(/^### /m)
		.slice(1)
		.map((part) => {
			const [q, ...rest] = part.split(/^#{1,6} /m)[0].split('\n');
			return { q: plainText(q), a: plainText(rest.join('\n')) };
		})
		.filter((e) => e.q && e.a);
	return {
		'@context': 'https://schema.org',
		'@type': 'FAQPage',
		'@id': `${url}#faq`,
		url,
		mainEntity: entries.map((e) => ({ '@type': 'Question', name: e.q, acceptedAnswer: { '@type': 'Answer', text: e.a } })),
	};
}

/** A page's schema.org BreadcrumbList: the home page, then each step to the page (`trail`: name and path), the page
 * last. */
export function breadcrumbJsonLd(trail: { name: string; path: string }[], base = origin) {
	return {
		'@context': 'https://schema.org',
		'@type': 'BreadcrumbList',
		itemListElement: [{ name: 'AIs@home', path: '/' }, ...trail].map((t, i) => ({
			'@type': 'ListItem',
			position: i + 1,
			name: t.name,
			item: `${base}${t.path}`,
		})),
	};
}

// The docs' sections, for their breadcrumbs: a page under one of these paths sits below the section's own page.
const docSections: { prefix: string; name: string; path: string }[] = [
	{ prefix: 'node/', name: 'Run a node', path: '/node/' },
	{ prefix: 'about/', name: 'About', path: '/about/' },
	{ prefix: 'use/', name: 'Use it', path: '/docs/' },
];

/** The breadcrumb trail of a docs page (its Starlight route id, such as "node/install"), or null for a page that is no
 * doc (the home page, the science pages, the dev log). Home > Docs > its section > the page. */
export function docsTrail(id: string, title: string): { name: string; path: string }[] | null {
	const docs = { name: 'Docs', path: '/docs/' };
	if (id === 'docs') return [docs];
	if (id === 'node' || id === 'about') return [docs, { name: title, path: `/${id}/` }];
	const section = docSections.find((s) => id.startsWith(s.prefix));
	if (!section) return null;
	const page = { name: title, path: `/${id}/` };
	return section.path === docs.path ? [docs, page] : [docs, { name: section.name, path: section.path }, page];
}

/** A dev log post's schema.org BlogPosting: headline, dates, publisher (the Organization, by its @id), the share image;
 * no author line, as on the page. */
export function blogPostingJsonLd(p: { title: string; summary: string; date: string; path: string }, base = origin) {
	const url = `${base}${p.path}`;
	return {
		'@context': 'https://schema.org',
		'@type': 'BlogPosting',
		'@id': `${url}#post`,
		headline: p.title,
		description: p.summary,
		datePublished: p.date,
		url,
		mainEntityOfPage: url,
		image: `${base}/og.png`,
		inLanguage: 'en',
		isPartOf: { '@type': 'Blog', '@id': `${base}/devlog/#blog`, name: 'AIs@home dev log', url: `${base}/devlog/` },
		publisher: { '@type': 'Organization', '@id': `${base}/#organization`, name: 'AIs@home', url: `${base}/` },
	};
}

/** JSON for a <script type="application/ld+json">: "<" escaped so no text can close the script. */
export const jsonLdScript = (data: unknown) => JSON.stringify(data).replace(/</g, '\\u003c');

// The crawlers of the search engines and AI answer engines, named in robots.txt so they are allowed explicitly, with the
// same rules as every other crawler: the search indexes (Google, Bing, which ChatGPT search and Copilot also read), the
// AI search indexes and the fetches a person's question makes (OpenAI, Perplexity, Anthropic), and ClaudeBot, which the
// site welcomed by name before.
export const searchCrawlers = [
	'Googlebot', 'Bingbot', 'OAI-SearchBot', 'ChatGPT-User', 'PerplexityBot', 'Perplexity-User', 'Claude-SearchBot', 'Claude-User', 'ClaudeBot',
];
// Crawlers that collect text to train models. They fall under "User-agent: *" (allowed, like every crawler) and are
// not named: changing that is a decision of its own, so robots.txt's checks refuse a group that names one.
export const trainingCrawlers = ['GPTBot', 'Google-Extended', 'CCBot'];

/** /robots.txt: everything public is open to every crawler, AI crawlers included; the search and answer engines'
 * crawlers are named, with the same rules. */
export function robotsTxt(base = origin) {
	const rules = [...privatePaths.map((p) => `Disallow: ${p}`), 'Allow: /'];
	return [
		'# aisathome.org: every crawler is welcome, search engines and AI crawlers alike. Search and AI answer engines',
		'# are named so they are allowed explicitly; every other crawler (GPTBot, Google-Extended, CCBot, ...) has the',
		'# same rules under "*". Only the gateway (API, statistics) is left out; the account page says noindex itself.',
		'# A summary for language models: /llms.txt',
		...searchCrawlers.map((a) => `User-agent: ${a}`),
		...rules,
		'',
		'User-agent: *',
		...rules,
		'',
		`Sitemap: ${base}/sitemap-index.xml`,
		'',
	].join('\n');
}

/** What llms.txt states that changes with the records: filled in by the build (src/pages/llms.txt.ts) from the same
 * records the pages render, so the file never carries a stale count. */
export interface LlmsFacts {
	/** The proofs prove2me accepted (reuses included, as on every page), the open leaves tried, and the time of the data they come from. */
	proofs: number;
	openTried: number;
	asOf: string;
	/** Tau Ceti pull requests by the model that were merged (the frozen data of /science/tauceti/). */
	tauCetiMerged: number;
}

const longDay = (iso: string) =>
	new Date(iso).toLocaleDateString('en-GB', { day: 'numeric', month: 'long', year: 'numeric', timeZone: 'UTC' });
const count = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

/** /llms.txt (https://llmstxt.org): what AIs@home is, and where to read more. The counts come from `facts`; without
 * them (the unit tests) the lines that need them are left out. */
export function llmsTxt(base = origin, facts: LlmsFacts | null = null) {
	const api = base.replace('https://', 'https://api.');
	const chat = base.replace('https://', 'https://chat.');
	const link = (title: string, path: string, about: string) => `- [${title}](${path.startsWith('http') ? path : base + path}): ${about}`;
	const science = facts
		? [
				`- Science result: ${Number.isNaN(Date.parse(facts.asOf)) ? 'so far' : `as of ${longDay(facts.asOf)}`}, prove2me has accepted ${count(facts.proofs, 'Lean 4 proof', 'Lean 4 proofs')}`,
				`  done by AIs@home with the model, from ${count(facts.openTried, 'open leaf', 'open leaves')} tried. Every attempt is published, failed ones included.`,
				`- Earlier: ${count(facts.tauCetiMerged, 'pull request', 'pull requests')} by the model were merged into Tau Ceti, a library of formal mathematics;`,
				'  that work stopped on 7 November 2026 at the maintainers’ request.',
			].join('\n') + '\n'
		: '';
	return `# AIs@home

> AIs@home is a volunteer computing project that runs the open-weight language model Qwen3.8 27B on volunteers'
> GPUs and offers it as a free chat and a free OpenAI-compatible API. It is also a BOINC project. It is
> non-commercial and open source (Apache-2.0), run by one volunteer maintainer: no investors, no token, no ads. The
> terms of use name the maintainer's own holding company as the legal operator; it does not run AIs@home as a
> business. The name is written "AIs@home"; in web addresses it is "aisathome" (aisathome.org).

Status: an early experiment with a small network, not a production service.

Mission: open-weight models made it possible for anyone to run good AI; AIs@home tries to serve them from volunteers' GPUs
to people who do not have expensive GPUs themselves, so that AI does not have to go through a handful of big companies.

Key facts:

- What it does: volunteers' GPUs run Qwen3.8 27B. The network uses the model for science (Lean 4 proofs that a
  machine checks) and serves a free chat and API.
- The model is Qwen3.8 27B, an open-weight model, quantised to fit one GPU (about 4 bits on 24 GB cards with 192k
  context, about 3 bits on 16 GB cards with 80k context).
- Using the chat and the API is free, with a daily limit per account (sign in with GitHub or Google).
- Two ways to contribute a GPU with 16 GB of memory or more (NVIDIA; AMD in BOINC only):
  - The AIs@home node, on Linux with systemd or Windows 10 or 11 (64-bit). Windows: one installer, not code-signed
    yet. Linux: \`${anonCommand}\`
  - BOINC: attach the project URL ${boincProjectURL} in BOINC Manager (BOINC 7.20 or newer), on
    64-bit Linux or Windows 10 or 11. Status: alpha; anyone can join. AMD cards are new here: none has
    passed the speed test on Windows yet.
- Running a node is voluntary and unpaid. Nodes earn credit in BOINC's unit (the cobblestone): recognition, not money;
  there is no token and no payment.
- Privacy: hardened, not confidential. The volunteer whose GPU answers can technically read the conversation. For each
  request the gateway keeps usage numbers, never the text; when a safety check stops or flags a node's answer, it keeps
  the part that triggered the check (at most 300 characters, known secret formats removed, admins only) for 14 days,
  which can quote the conversation. Chats are temporary unless you save them. Do not send secrets.
${science}- How it differs from Petals: in Petals each participant serves part of a model; on AIs@home one volunteer's GPU runs
  the whole model and answers a request by itself. Nobody is paid and there is no token; as on BOINC projects,
  volunteers earn credit and part of the work is science that a machine checks.

## Use it

${link('Chat', chat, 'the chat (Open WebUI); sign in with GitHub or Google')}
${link('API and opencode', '/use/api/', `an OpenAI-compatible API at ${api}/v1 with a personal key, for your own tools and coding agents`)}

## Contribute a GPU

${link('Run a node', '/node/', `what a node needs and does. Linux: \`${anonCommand}\` (no account needed; science only until linked); Windows: one installer`)}
${link('Install on Windows', '/node/windows/', 'one installer for Windows 10 or 11, step by step')}
${link('Install on Linux', '/node/install/', 'the systemd install, step by step')}
${link('Run in BOINC', '/node/boinc/', `AIs@home as a BOINC project: attach ${boincProjectURL}, what you need, and how it differs from the node`)}
${link('BOINC project', boincProjectURL, 'the BOINC project itself: join, server status, message boards')}
${link('BOINC requirements and FAQ', `${boincProjectURL}about.php`, 'the BOINC project’s requirements, how to join, credit and FAQ')}
${link('Day to day', '/node/operate/', 'stop, start, update and remove a node; its local page; troubleshooting')}
${link('Credit', '/node/credit/', 'how GPU time is counted in BOINC’s unit, and what credit is not')}

## Science

${link('Science', '/science/', 'what the open model on the network does for science: work a machine checks, every result counted')}
${link('prove2me', '/science/prove2me/', 'research theorems stated in Lean 4 that the model tries to prove; every run counts')}
${link('Proved theorems', '/science/prove2me/theorems/', 'every proof prove2me accepted, with its GPU-hours')}
${link('Proved theorems (JSON)', '/science/prove2me/theorems.json', 'the same list, machine-readable, Apache-2.0')}
${link('Tau Ceti', '/science/tauceti/', 'pull requests the model opened on a library of formal mathematics (stopped on 7 November 2026 at the maintainers’ request)')}

## Project

${link('Network', '/network/', 'nodes online, the work done day by day and the credit earned in total, live')}
${link('Leaderboard', '/leaderboard/', 'the volunteers with a username, ranked by credit in BOINC’s unit (recognition, not money), live')}
${link('Dev log', '/devlog/', 'dated notes from building AIs@home: what we tried, what it cost, what we learned')}
${link('Mission', '/about/', 'why AIs@home exists and who runs it')}
${link('Community', '/community/', 'where to ask, talk and report: the message boards, Discord, GitHub, Reddit and email, and which to use for what')}
${link('Message boards', boincBoardsURL, 'the BOINC project’s message boards: help, credit, performance and settings, and the project’s news')}
${link('FAQ', '/about/faq/', 'common questions: what it is, cost, privacy, the model, GPUs, BOINC, the science, payment')}
${link('Privacy', '/about/privacy/', 'who handles your data and what a volunteer’s GPU can see')}
${link('Terms of use', '/about/terms/', 'terms for users and for node operators')}
${link('GitHub', githubOrg, 'the source code (Apache-2.0), issues and releases')}
${link('Source code', githubRepos[0], 'the gateway, the node, the BOINC app and this site (Apache-2.0)')}
${link('The proof agent', githubRepos[1], 'the agent that runs the prove2me attempts (Apache-2.0)')}

## Optional

${link('Docs overview', '/docs/', 'every page of the documentation in one place')}
${link('Model settings', '/node/presets/', 'the two model files and their context on 16 GB and 24 GB cards')}
${link('About the binaries', '/node/binaries/', 'what is in a release, how it is built and how to check it')}
`;
}
