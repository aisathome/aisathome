// Checks the built site (dist/) in CI: internal links resolve, nothing loads from a third
// party, the live network strip, the credit totals and the leaderboard start hidden (they show themselves
// only with real data, and no volunteer's name is in the build), and every page shares the theme choice with the account pages (the
// theme script runs before Starlight's). Also the dev log: drafts and the feed (below), and the Discord link.
// And the science data: public fields only, matching the page and the home page. And what search
// engines read: robots.txt, the sitemap, llms.txt, titles, descriptions, the share image, the JSON-LD.
// SPDX-License-Identifier: Apache-2.0
import { readdirSync, readFileSync, existsSync, statSync } from 'node:fs';
import { join, relative } from 'node:path';
import { createHash } from 'node:crypto';
import { blogPostingProblems, breadcrumbProblems, datasetJsonLdProblems, faqJsonLdProblems, jsonLdProblems, jsonLdScripts, llmsProblems, nodeJsonLdProblems, pngSize, proofPageJsonLdProblems, robotsProblems } from './seo-checks.mjs';

const dist = new URL('../dist/', import.meta.url).pathname;
const files = (dir) => readdirSync(dir).flatMap((f) => {
	const p = join(dir, f);
	return statSync(p).isDirectory() ? files(p) : [p];
});
const all = files(dist);
const html = all.filter((f) => f.endsWith('.html'));
const css = all.filter((f) => f.endsWith('.css'));
// Served by the gateway or Caddy, not by the static site.
const dynamic = ['/account', '/v1/', '/__login', '/stats/'];
const ownHosts = /^https:\/\/([a-z.]*\.)?aisathome\.org(\/|$)/;
const errors = [];
// As astro.config.mjs inlines it.
const themeSync = readFileSync(new URL('../src/scripts/theme-sync.js', import.meta.url), 'utf8').replace(/^(\/\/.*\n)+/, '').trim();

for (const f of html) {
	const page = relative(dist, f);
	const text = readFileSync(f, 'utf8');
	for (const [, url] of text.matchAll(/\s(?:href|src)="(\/[^"#?]*)/g)) {
		if (dynamic.some((d) => url.startsWith(d))) continue;
		const t = join(dist, url);
		if (!(existsSync(t) || existsSync(join(t, 'index.html')) || existsSync(t + '.html'))) {
			errors.push(`${page}: broken link ${url}`);
		}
	}
	// A time is written once with its zone: hhmm (prove2me-current.ts) already ends in UTC.
	if (/\bUTC\s+UTC\b/.test(text)) errors.push(`${page}: "UTC UTC" (hhmm already ends in UTC)`);
	// Absolute links to the dev log on our own domain must resolve too (posts may link that way).
	for (const [, url] of text.matchAll(/\shref="https:\/\/(?:www\.|staging\.)?aisathome\.org(\/devlog\/[^"#?]*)/g)) {
		if (!existsSync(join(dist, url)) && !existsSync(join(dist, url, 'index.html'))) errors.push(`${page}: broken dev log link ${url}`);
	}
	const sync = text.indexOf(`<script>${themeSync}</script>`);
	// Starlight's own theme script in <head> (its ThemeProvider.astro): the line that sets the theme, found nowhere else.
	const starlight = text.indexOf(`dataset.theme = theme === 'light' ? 'light' : 'dark'`);
	if (sync < 0 || !themeSync.includes('aisathome_theme')) errors.push(`${page}: no theme script (src/scripts/theme-sync.js)`);
	else if (starlight < 0) errors.push(`${page}: Starlight's theme script not found (has Starlight's ThemeProvider changed?)`);
	else if (starlight < sync) errors.push(`${page}: the theme script runs after Starlight's`);
	for (const [, url] of text.matchAll(/<(?:script|link|img|iframe|source)\b[^>]*\s(?:src|href)="(https?:\/\/[^"]+)"/g)) {
		const isCanonical = /rel="(canonical|alternate|sitemap)"/.test(text.slice(text.lastIndexOf('<', text.indexOf(url)), text.indexOf(url)));
		if (!ownHosts.test(url) && !isCanonical) errors.push(`${page}: loads from a third party: ${url}`);
	}
}
for (const f of css) {
	for (const [, url] of readFileSync(f, 'utf8').matchAll(/url\((?:["']?)(https?:\/\/[^)"']+)/g)) {
		if (!ownHosts.test(url)) errors.push(`${relative(dist, f)}: CSS loads from a third party: ${url}`);
	}
}
const home = readFileSync(join(dist, 'index.html'), 'utf8');
const strip = home.match(/<section[^>]*data-live-stats[^>]*>/);
if (!strip) errors.push('index.html: no live network strip');
else if (!/\shidden(\s|>|=)/.test(strip[0])) errors.push('index.html: the live strip is not hidden before data arrives');

const network = readFileSync(join(dist, 'network', 'index.html'), 'utf8');
const board = network.match(/<section[^>]*data-credit-board[^>]*>/);
if (!board) errors.push('network/index.html: no credit totals');
else if (!/\shidden(\s|>|=)/.test(board[0])) errors.push('network/index.html: the credit totals are not hidden before data arrives');
// The list of volunteers is on /leaderboard/ (and its first rows on the home page), not on the network page, which
// links to it. Both tables are hidden and empty in the build: names come from the gateway only, so a username that
// is cleared leaves with its next answer. The page links BOINC's own lists and teams, and says how to appear.
if (/data-leaderboard[\s=>]|data-rows[\s=>]/.test(network)) errors.push('network/index.html: the list of volunteers is back (it is on /leaderboard/)');
if (!/<a href="\/leaderboard\/"/.test(network)) errors.push('network/index.html: no link to /leaderboard/');
if (!/id="board-title"/.test(network)) errors.push('network/index.html: no #board-title (older links to the list land there)');
if (/cross-project/i.test(network)) errors.push('network/index.html: the sentence on cross-project ids is back');
const boardFile = join(dist, 'leaderboard', 'index.html');
const boardPage = existsSync(boardFile) ? readFileSync(boardFile, 'utf8') : '';
if (!boardPage) errors.push('leaderboard/index.html: missing');
for (const [name, text] of [['leaderboard/index.html', boardPage], ['index.html', home]]) {
	if (!text) continue;
	const box = text.match(/<div[^>]*data-leaderboard[^>]*>/);
	if (!box) errors.push(`${name}: no leaderboard`);
	else if (!/\shidden(\s|>|=)/.test(box[0])) errors.push(`${name}: the leaderboard is not hidden before data arrives`);
	if (!/<tbody data-rows[^>]*>\s*<\/tbody>/.test(text)) errors.push(`${name}: the leaderboard has rows in the build (names come from the gateway only)`);
}
if (boardPage) {
	const boinc = 'https://boinc.aisathome.org/aisathome/';
	for (const href of [`${boinc}top_users.php`, `${boinc}top_hosts.php`, `${boinc}team.php`, '/network/', '/node/credit/']) {
		if (!boardPage.includes(`<a href="${href}"`)) errors.push(`leaderboard/index.html: no link to ${href}`);
	}
	if (!/<p data-leaderboard-how[^>]*>(?:(?!<\/p>).)*<a href="https:\/\/[^"]+\/account"/s.test(boardPage)) errors.push('leaderboard/index.html: the line on how to appear does not link the account page');
	if ((boardPage.match(/not money/g) ?? []).length !== 1) errors.push('leaderboard/index.html: says "not money" other than once');
	if (/<nav class="top-links"[^>]*>(?:(?!<\/nav>).)*<a href="\/leaderboard\/"/s.test(boardPage)) errors.push('leaderboard/index.html: Leaderboard is in the header’s links (nav.json is the gateway’s list too)');
}
if (!/<a href="\/leaderboard\/" data-home-leaderboard/.test(home)) errors.push('index.html: the top volunteers do not link the leaderboard');
if (!/<p[^>]*data-home-new-post[^>]*>(?:(?!<\/p>).)*<time datetime="\d{4}-\d\d-\d\d"(?:(?!<\/p>).)*<a href="\/devlog\/[^"]+\/"/s.test(home)) errors.push('index.html: no line naming the newest dev log post with its date');
// The home page's own sections: the headline, whether a GPU is needed (plain text in the build, no number), the two
// ways to contribute with the BOINC project's address, and "Use the model" with its sentence on privacy. The long
// installer text is on /node/.
if (!/<h1 id="_top"[^>]*>Volunteers’ GPUs <em[^>]*>prove theorems<\/em><\/h1>/.test(home)) errors.push('index.html: the headline is not "Volunteers’ GPUs prove theorems"');
if (!/data-home-needed[^>]*>\s*<aside[^>]*data-node-needed/.test(home)) errors.push('index.html: no "Is my GPU needed right now?" under the hero');
if (!/data-home-needed(?:(?!<\/aside>).)*<a href="\/node\/#what-you-need"[^>]*>Which cards work<\/a>/s.test(home)) errors.push('index.html: "Which cards work" does not lead to the table of cards on /node/');
if (!/<p[^>]*data-needed-verdict[^>]*\shidden/.test(home)) errors.push('index.html: the verdict on whether a GPU is needed is not hidden before data arrives');
for (const id of ['science', 'run-a-node', 'use']) {
	if (!new RegExp(`<section[^>]* id="${id}"`).test(home)) errors.push(`index.html: no section #${id} (the hero and older links land there)`);
}
if (!/data-home-boinc[^>]*>(?:(?!<\/section>).)*https:\/\/boinc\.aisathome\.org\/(?:<wbr>)?aisathome\/(?:(?!<\/section>).)*tasks of about 4 hours/s.test(home)) errors.push('index.html: the BOINC card does not give the project address and "tasks of about 4 hours"');
if (!/data-home-privacy[^>]*>\s*<strong[^>]*>Hardened, not confidential\.<\/strong>/.test(home)) errors.push('index.html: "Use the model" does not say "Hardened, not confidential"');
if (/What happens to your question|Contribute by running a node|Your node’s own page/.test(home)) errors.push('index.html: a section of the old home page is back');
if (!/<section[^>]*data-live-stats[^>]*\shidden/.test(network)) errors.push('network/index.html: the live strip is not hidden before data arrives');
// The network page's sections: the day-by-day history and "How busy is it" (hidden until their numbers arrive), with the
// operator's measurements in one closed block under the three main charts, and one period menu in place of a row of
// buttons. The ids are what older links and the sections' labels use.
for (const [attr, id] of [['data-history', 'history-title'], ['data-pressure', 'pressure-title']]) {
	const sec = network.match(new RegExp(`<section[^>]*\\s${attr}[\\s=>][^>]*>`));
	if (!sec) errors.push(`network/index.html: no section ${attr}`);
	else if (!/\shidden(\s|>|=)/.test(sec[0])) errors.push(`network/index.html: the section ${attr} is not hidden before data arrives`);
	if (!network.includes(`id="${id}"`)) errors.push(`network/index.html: no #${id}`);
}
for (const id of ['credit-title']) if (!network.includes(`id="${id}"`)) errors.push(`network/index.html: no #${id}`);
if (!/<h2 id="pressure-title"[^>]*>How busy is it<\/h2>/.test(network)) errors.push('network/index.html: the section on how busy the network is has another heading');
{
	// The block holds one <details> of its own (the numbers), so it ends at the second closing tag.
	const from = network.search(/<details[^>]*data-pressure-more/);
	const inner = from < 0 ? -1 : network.indexOf('</details>', from);
	const to = inner < 0 ? -1 : network.indexOf('</details>', inner + 1);
	const more = to < 0 ? '' : network.slice(from, to);
	if (!more) errors.push('network/index.html: no block of further measurements');
	else {
		if (/\sopen[\s=>]/.test(more.slice(0, more.indexOf('>') + 1))) errors.push('network/index.html: the further measurements are open');
		for (const name of ['demand', 'runner', 'lean', 'node']) {
			if (!more.includes(`data-pchart="${name}"`)) errors.push(`network/index.html: the ${name} chart is not in the block of further measurements`);
		}
		for (const name of ['util', 'wait', 'ttft']) {
			if (more.includes(`data-pchart="${name}"`)) errors.push(`network/index.html: the ${name} chart is in the block of further measurements`);
			if (!network.includes(`data-pchart="${name}"`)) errors.push(`network/index.html: no ${name} chart`);
		}
		if (!more.includes('data-pressure-rows')) errors.push('network/index.html: the numbers per hour are not in the block of further measurements');
	}
	const above = more ? network.slice(0, from) + network.slice(to) : network;
	if (/p95/.test(above.replace(/<script[\s\S]*?<\/script>/g, ''))) errors.push('network/index.html: "p95" outside the block of further measurements (say it in words)');
	if (!/<select[^>]*data-pressure-ranges/.test(network)) errors.push('network/index.html: no period menu');
	if (/data-range=/.test(network)) errors.push('network/index.html: the row of range buttons is back');
	if (!network.includes('A node is a computer whose GPU serves the network, through BOINC or our installer.')) errors.push('network/index.html: no sentence on what a node is');
}

// The dev log: unpublished posts only in a build with DEVLOG_DRAFTS=1 (staging), and the feed
// lists exactly the posts of the list page, each of which exists.
const drafts = process.env.DEVLOG_DRAFTS === '1';
for (const f of html) {
	if (!drafts && /\sdata-devlog-draft[\s=>]/.test(readFileSync(f, 'utf8'))) {
		errors.push(`${relative(dist, f)}: an unpublished dev log post in a build without DEVLOG_DRAFTS=1`);
	}
}
// Design previews (/preview/, data-home-variant) are for the local dev server only, never a build.
for (const f of html) {
	if (/\sdata-home-variant[\s=>]/.test(readFileSync(f, 'utf8'))) errors.push(`${relative(dist, f)}: a dev log design candidate in a build`);
}
if (existsSync(join(dist, 'preview'))) errors.push('preview/: dev-only pages in a build');
const rssFile = join(dist, 'devlog', 'rss.xml');
if (!existsSync(rssFile)) errors.push('devlog/rss.xml: missing');
else {
	const rss = readFileSync(rssFile, 'utf8');
	if (!rss.startsWith('<?xml') || !rss.includes('<rss version="2.0"')) errors.push('devlog/rss.xml: not an RSS 2.0 document');
	const fed = [...rss.matchAll(/<item>[\s\S]*?<link>([^<]+)<\/link>/g)].map((m) => new URL(m[1]).pathname);
	const listed = [...readFileSync(join(dist, 'devlog', 'index.html'), 'utf8').matchAll(/data-devlog-item[^>]*>[\s\S]*?<a href="([^"]+)"/g)].map((m) => m[1]);
	if (fed.join() !== listed.join()) errors.push(`devlog: the feed (${fed}) and the list page (${listed}) differ`);
	for (const p of fed) if (!existsSync(join(dist, p, 'index.html'))) errors.push(`devlog/rss.xml: ${p} does not exist`);
	// The home page's dev log section shows the newest three (or fewer) of the same posts.
	const home = [...readFileSync(join(dist, 'index.html'), 'utf8').matchAll(/<a href="([^"]+)" data-home-post-link/g)].map((m) => m[1]);
	if (home.join() !== listed.slice(0, 3).join()) errors.push(`index.html: the dev log section (${home}) is not the newest posts (${listed.slice(0, 3)})`);
}

// Discord (src/data/discord.ts): every page's header and the home page link to /discord/, never to Discord itself
// (the visitor statistics count the clicks as views of /discord/), and the page says the server is coming soon or
// sends visitors on to its invite.
for (const f of html) {
	if (relative(dist, f) !== '404.html' && !/<a href="\/discord\/" rel="me"/.test(readFileSync(f, 'utf8'))) errors.push(`${relative(dist, f)}: no Discord link in the header`);
}
if (!/<a [^>]*href="\/discord\/"[^>]*data-home-discord/.test(home)) errors.push('index.html: no Discord link');
// The community page: it links the BOINC project's message boards, Discord through /discord/, the issues, the
// subreddit and the contact address; the home page and every page's menu link to it.
const boards = 'https://boinc.aisathome.org/aisathome/forum_index.php';
const communityFile = join(dist, 'community', 'index.html');
if (!existsSync(communityFile)) errors.push('community/index.html: missing');
else {
	const page = readFileSync(communityFile, 'utf8');
	for (const href of [boards, '/discord/', 'https://github.com/aisathome/aisathome/issues', 'https://www.reddit.com/r/aisathome/', 'mailto:contact@aisathome.org']) {
		if (!page.includes(`<a href="${href}"`)) errors.push(`community/index.html: no link to ${href}`);
	}
	// Teams are BOINC's: the page links the BOINC project's team pages. The preview of the boards, when the build has
	// one (src/data/boards.ts), says when it was read, and its threads and boards link to the BOINC site only.
	if (!/<section data-community-teams[^>]*>(?:(?!<\/section>).)*<a href="https:\/\/boinc\.aisathome\.org\/aisathome\/team\.php"/s.test(page)) errors.push('community/index.html: the team block does not link the BOINC project’s teams');
	const preview = page.match(/<section[^>]*data-community-preview[^>]*>.*?<\/section>/s)?.[0];
	if (preview) {
		if (!/data-generated="\d{4}-\d\d-\d\dT[\d:.]+Z"/.test(preview) || !preview.includes('a copy from the site’s last build')) errors.push('community/index.html: the boards’ preview does not say when it was read');
		for (const [, href] of preview.matchAll(/<(?:ul|table)\b.*?<\/(?:ul|table)>/gs).flatMap((m) => [...m[0].matchAll(/<a href="([^"]*)"/g)])) {
			if (!/^https:\/\/boinc\.aisathome\.org\/aisathome\/forum_(thread|forum)\.php\?id=\d+$/.test(href)) errors.push(`community/index.html: the boards’ preview links ${href}`);
		}
	} else if (!page.includes('There are three')) errors.push('community/index.html: neither a preview of the message boards nor the three boards by name');
}
const homeLinks = home.match(/<p[^>]*data-home-community[^>]*>.*?<\/p>/s)?.[0] ?? '';
for (const href of [boards, '/community/', '/leaderboard/']) {
	if (!homeLinks.includes(`href="${href}"`)) errors.push(`index.html: no link to ${href} in the home page's community links`);
}
// Community, the dev log and About are not in the header's links: every page's footer carries them.
for (const f of html) {
	const foot = readFileSync(f, 'utf8').match(/<nav aria-label="Footer"[^>]*>.*?<\/nav>/s)?.[0] ?? '';
	for (const href of ['/community/', '/devlog/', '/about/']) {
		if (!foot.includes(`<a href="${href}"`)) errors.push(`${relative(dist, f)}: no link to ${href} in the footer`);
	}
}
const discordFile = join(dist, 'discord', 'index.html');
if (!existsSync(discordFile)) errors.push('discord/index.html: missing');
else {
	const page = readFileSync(discordFile, 'utf8');
	const to = page.match(/<meta http-equiv="refresh" content="0; url=([^"]*)"/)?.[1];
	const invite = readFileSync(new URL('../src/data/discord.ts', import.meta.url), 'utf8').match(/^export const invite = '([^']*)';$/m);
	if (!invite) errors.push('src/data/discord.ts: no `export const invite = \'...\';` line');
	else if (invite[1] === '' && (!/data-discord-soon/.test(page) || to)) errors.push('discord/index.html: no invite, but the page does not say coming soon');
	else if (invite[1] !== '' && (to !== invite[1] || !page.includes(`<a href="${to}">`) || /data-discord-soon/.test(page))) {
		errors.push(`discord/index.html: sends visitors to ${to}, not to the invite ${invite[1]}`);
	}
}
for (const f of html) {
	if (/\shref="https:\/\/(discord\.(gg|com)|discordapp\.com)\//.test(readFileSync(f, 'utf8')) && relative(dist, f) !== join('discord', 'index.html')) {
		errors.push(`${relative(dist, f)}: links to Discord itself, not to /discord/`);
	}
}

// Science (/science/tauceti/, a finished project): the data the build renders holds public fields
// only (the ledger it comes from has internal notes), the page and the home page agree with
// it, and it is published as it is committed, at /science/tauceti.json (the gateway no longer has it).
const sciFile = new URL('../src/data/science/tauceti.json', import.meta.url);
if (!existsSync(sciFile)) errors.push('src/data/science/tauceti.json: missing');
else if (!existsSync(join(dist, 'science', 'tauceti.json'))) errors.push('science/tauceti.json: not published');
else if (JSON.stringify(JSON.parse(readFileSync(join(dist, 'science', 'tauceti.json'), 'utf8'))) !== JSON.stringify(JSON.parse(readFileSync(sciFile, 'utf8'))))
	errors.push('science/tauceti.json: the published data differs from src/data/science/tauceti.json');
if (existsSync(sciFile)) {
	const sci = JSON.parse(readFileSync(sciFile, 'utf8'));
	const allowed = {
		top: ['project', 'project_url', 'repository', 'model', 'generated_at', 'states_as_of', 'methodology', 'type_labels', 'totals', 'project_progress', 'prs',
			'tasks_without_pr'],
		pr: ['number', 'task', 'url', 'title', 'type', 'size', 'state', 'opened', 'merged', 'closed', 'fix_rounds', 'internal_rounds', 'first_review_approved',
			'review_url', 'rounds', 'attempts', 'qwen_tokens', 'qwen_output_tokens', 'gpu_minutes', 'attempts_without_tokens',
			'attempts_without_gpu_time', 'review_qwen_tokens', 'review_gpu_minutes', 'reviews_left_out'],
		round: ['round', 'commit', 'at', 'result', 'changes'],
		change: ['rubric', 'verdict', 'reason', 'url'],
		task: ['task', 'target', 'type', 'size', 'state', 'internal_rounds', 'last_attempt', 'attempts', 'qwen_tokens', 'qwen_output_tokens', 'gpu_minutes',
			'attempts_without_tokens', 'attempts_without_gpu_time', 'review_qwen_tokens', 'review_gpu_minutes', 'reviews_left_out'],
	};
	const only = (obj, keys, what) => { for (const k of Object.keys(obj ?? {})) if (!keys.includes(k)) errors.push(`science/tauceti.json: unexpected ${what} field ${k}`); };
	only(sci, allowed.top, 'top-level');
	for (const p of sci.prs ?? []) {
		only(p, allowed.pr, 'PR');
		for (const r of p.rounds ?? []) {
			only(r, allowed.round, 'round');
			for (const c of r.changes ?? []) {
				only(c, allowed.change, 'change');
				if (!/^https:\/\/github\.com\/[^/]+\/[^/]+\/pull\/\d+#(discussion_r|issuecomment-)\d+$/.test(c.url)) errors.push(`science/tauceti.json: #${p.number} links ${c.url}`);
			}
		}
	}
	for (const t of sci.tasks_without_pr ?? []) only(t, allowed.task, 'task');
	for (const [k, v] of Object.entries(sci.totals ?? {})) if (v !== null && typeof v !== 'number') errors.push(`science/tauceti.json: totals.${k} is not a number`);
	if (/claude|opus|anthropic|codex|gpt-|gemini|\/home\/|raw\/|prompts?\//i.test(JSON.stringify(sci))) errors.push('science/tauceti.json: mentions internal tooling, reviewer models or paths');
	const page = readFileSync(join(dist, 'science', 'tauceti', 'index.html'), 'utf8');
	for (const p of sci.prs ?? []) {
		for (const k of ['qwen_tokens', 'qwen_output_tokens', 'gpu_minutes', 'attempts']) {
			if (p[k] !== null && p[k] !== undefined && (typeof p[k] !== 'number' || p[k] < 0)) errors.push(`science/tauceti.json: #${p.number} ${k} is not a number`);
		}
		if (p.qwen_tokens === 0 || p.gpu_minutes === 0) errors.push(`science/tauceti.json: #${p.number} shows 0 for a value (unknown must be null)`);
	}
	const rows = [...page.matchAll(/<tr data-pr="(\d+)"/g)].map((m) => Number(m[1])).sort();
	if (rows.join() !== sci.prs.map((p) => p.number).sort().join()) errors.push(`science/tauceti/: the table (${rows}) is not the JSON's PRs`);
	const noPR = [...page.matchAll(/<tr data-no-pr/g)].length;
	if (noPR !== (sci.tasks_without_pr ?? []).length) errors.push(`science/tauceti/: ${noPR} rows without a PR, the JSON has ${(sci.tasks_without_pr ?? []).length}`);
	const tokenSum = [...sci.prs, ...(sci.tasks_without_pr ?? [])].reduce((a, p) => a + (p.qwen_tokens ?? 0), 0);
	if (sci.totals?.qwen_tokens !== undefined && tokenSum !== sci.totals.qwen_tokens) errors.push(`science/tauceti.json: row tokens sum to ${tokenSum}, totals say ${sci.totals.qwen_tokens}`);
}

// Search engines and AI answer engines (src/data/seo.ts, astro.config.mjs). The deploy builds with
// PUBLIC_DOMAIN (staging.aisathome.org on staging), and every absolute address follows it.
const origin = `https://${process.env.PUBLIC_DOMAIN || 'aisathome.org'}`;
const exists = (url) => {
	const t = join(dist, new URL(url).pathname);
	return existsSync(t) && (statSync(t).isFile() || existsSync(join(t, 'index.html')));
};
const robotsFile = join(dist, 'robots.txt');
if (!existsSync(robotsFile)) errors.push('robots.txt: missing');
else for (const p of robotsProblems(readFileSync(robotsFile, 'utf8'), origin)) errors.push(`robots.txt: ${p}`);
// The sitemap robots.txt names (Caddy redirects /sitemap.xml to it): every public page, nothing else.
const locs = (f) => [...readFileSync(f, 'utf8').matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]);
const indexFile = join(dist, 'sitemap-index.xml');
if (!existsSync(indexFile)) errors.push('sitemap-index.xml: missing');
else {
	const maps = locs(indexFile);
	if (!maps.length) errors.push('sitemap-index.xml: lists no sitemap');
	const pages = [];
	for (const m of maps) {
		if (!m.startsWith(`${origin}/`) || !exists(m)) errors.push(`sitemap-index.xml: ${m} is not a file of this build`);
		else pages.push(...locs(join(dist, new URL(m).pathname)));
	}
	// every page but one that asks not to be indexed (a prove2me leaf without an accepted proof: astro.config.mjs)
	const want = html.filter((f) => !/<meta name="robots" content="noindex"/.test(readFileSync(f, 'utf8'))).map((f) => relative(dist, f)).filter((f) => f !== '404.html').map((f) => `${origin}/${f.replace(/index\.html$/, '')}`).sort();
	const got = [...pages].sort();
	for (const u of got) if (!want.includes(u)) errors.push(`sitemap: ${u} is not a page of this build`);
	for (const u of want) if (!got.includes(u)) errors.push(`sitemap: ${u} is missing`);
}
const llmsFile = join(dist, 'llms.txt');
if (!existsSync(llmsFile)) errors.push('llms.txt: missing');
else {
	const llms = readFileSync(llmsFile, 'utf8');
	for (const p of llmsProblems(llms, origin)) errors.push(`llms.txt: ${p}`);
	for (const [, u] of llms.matchAll(/\]\((https:\/\/[^)\s]+)\)/g)) if (u.startsWith(`${origin}/`) && !exists(u)) errors.push(`llms.txt: broken link ${u}`);
}
// The share image: on every page (the site's, or a proved theorem's own card), with its true size, and a description of
// its own on each page.
const meta = (text, key) => text.match(new RegExp(`<meta (?:name|property)="${key.replace(/[.:]/g, '\\$&')}" content="([^"]*)"`))?.[1];
const ogFile = join(dist, 'og.png');
const og = existsSync(ogFile) ? pngSize(readFileSync(ogFile)) : null;
if (!og) errors.push('og.png: missing or not a PNG');
else if (statSync(ogFile).size > 1_000_000) errors.push('og.png: over 1 MB');
const titles = new Map();
const descriptions = new Map();
for (const f of html) {
	const page = relative(dist, f);
	if (page === '404.html') continue;
	const text = readFileSync(f, 'utf8');
	// the site's card, or a card of the page's own that the build drew (a proved theorem's: og-card.ts) at the same size
	const image = meta(text, 'og:image') ?? '';
	const own = image !== `${origin}/og.png` && /^\/science\/prove2me\/theorems\/([a-z0-9-]+\/)?og\.png$/.test(image.slice(origin.length)) && image.startsWith(`${origin}/`);
	const ownFile = own ? join(dist, image.slice(origin.length)) : '';
	const size = own ? (existsSync(ownFile) ? pngSize(readFileSync(ownFile)) : null) : og;
	if (image !== `${origin}/og.png` && !own) errors.push(`${page}: og:image is ${image}`);
	if (own && !size) errors.push(`${page}: og:image ${image} is not a PNG in the build`);
	if (size && (meta(text, 'og:image:width') !== String(size.width) || meta(text, 'og:image:height') !== String(size.height))) errors.push(`${page}: og:image size is not the PNG's ${size.width}x${size.height}`);
	if (own && size && statSync(ownFile).size > 1_000_000) errors.push(`${page}: og:image ${image} is over 1 MB`);
	if (!meta(text, 'og:image:alt')) errors.push(`${page}: no og:image:alt`);
	const title = text.match(/<title>([^<]*)<\/title>/)?.[1] ?? '';
	if ((title.match(/AIs@home/g) ?? []).length > 1 && page !== 'index.html') errors.push(`${page}: the title names the brand twice: ${title}`);
	const desc = meta(text, 'description') ?? '';
	if (desc.length < 50) errors.push(`${page}: no description of its own (${desc})`);
	for (const [m, v] of [[titles, title], [descriptions, desc]]) {
		if (m.has(v)) errors.push(`${page}: the same ${m === titles ? 'title' : 'description'} as ${m.get(v)}`);
		m.set(v, page);
	}
}
if (home.match(/<title>([^<]*)<\/title>/)?.[1].match(/AIs@home/g)?.length !== 1) errors.push('index.html: the title does not name the brand exactly once');
const ld = [...home.matchAll(/<script type="application\/ld\+json">([\s\S]*?)<\/script>/g)];
if (ld.length !== 1) errors.push(`index.html: ${ld.length} JSON-LD scripts (one expected)`);
else {
	try {
		const data = JSON.parse(ld[0][1]);
		for (const p of jsonLdProblems(data, origin)) errors.push(`index.html: JSON-LD: ${p}`);
		const logo = data['@graph']?.find((n) => n['@type'] === 'Organization')?.logo?.url;
		if (logo && !exists(logo)) errors.push(`index.html: JSON-LD logo ${logo} is not in the build`);
	} catch (e) {
		errors.push(`index.html: JSON-LD does not parse: ${e.message}`);
	}
}

// /node/: the node software's JSON-LD, once (beside its breadcrumbs), and the page's own start (the one-liner, the
// same as the home page's, and the Windows button).
const nodePage = readFileSync(join(dist, 'node', 'index.html'), 'utf8');
const nodeLd = jsonLdScripts(nodePage);
const nodeGraphs = nodeLd.filter((d) => !(d instanceof Error) && d?.['@type'] !== 'BreadcrumbList');
if (nodeLd.some((d) => d instanceof Error)) errors.push('node/index.html: a JSON-LD script does not parse');
if (nodeGraphs.length !== 1) errors.push(`node/index.html: ${nodeGraphs.length} JSON-LD graphs besides the breadcrumbs (one expected)`);
else for (const p of nodeJsonLdProblems(nodeGraphs[0], origin)) errors.push(`node/index.html: JSON-LD: ${p}`);

// The docs' breadcrumbs, the FAQ's FAQPage and each dev log post's BlogPosting (seo.ts), once each.
const ldOfType = (page, type) => {
	const file = join(dist, page);
	if (!existsSync(file)) return { html: '', found: [] };
	const html = readFileSync(file, 'utf8');
	return { html, found: jsonLdScripts(html).filter((d) => !(d instanceof Error) && d?.['@type'] === type) };
};
for (const page of ['docs/index.html', 'node/index.html', 'node/boinc/index.html', 'node/install/index.html', 'use/api/index.html', 'about/index.html', 'about/faq/index.html']) {
	const { found } = ldOfType(page, 'BreadcrumbList');
	if (found.length !== 1) errors.push(`${page}: ${found.length} BreadcrumbLists (one expected)`);
	else for (const p of breadcrumbProblems(found[0], origin, `${origin}/${page.replace(/index\.html$/, '')}`)) errors.push(`${page}: BreadcrumbList: ${p}`);
}
{
	const { html, found } = ldOfType('about/faq/index.html', 'FAQPage');
	// The page's questions: its H3s (the H2s group them), as text.
	const questions = [...html.matchAll(/<h3 id="[^"]*">([\s\S]*?)<\/h3>/g)].map((m) => m[1].replace(/<[^>]+>/g, '').replace(/&#38;|&amp;/g, '&').trim());
	if (found.length !== 1) errors.push(`about/faq/index.html: ${found.length} FAQPages (one expected)`);
	if (questions.length < 14) errors.push(`about/faq/index.html: ${questions.length} questions (14 or more expected)`);
	else for (const p of faqJsonLdProblems(found[0], questions)) errors.push(`about/faq/index.html: FAQPage: ${p}`);
}
for (const dir of readdirSync(join(dist, 'devlog'), { withFileTypes: true }).filter((d) => d.isDirectory() && /^\d+-/.test(d.name))) {
	const page = `devlog/${dir.name}/index.html`;
	const { html, found } = ldOfType(page, 'BlogPosting');
	const date = html.match(/<meta property="article:published_time" content="([^"]+)"/)?.[1];
	if (found.length !== 1) errors.push(`${page}: ${found.length} BlogPostings (one expected)`);
	else for (const p of blogPostingProblems(found[0], origin, `${origin}/devlog/${dir.name}/`, date)) errors.push(`${page}: BlogPosting: ${p}`);
}
// The proved theorems (src/data/theorems-jsonld.ts): the list's Dataset and each proof page's CreativeWork with its
// breadcrumbs, once each.
const theoremsDir = join(dist, 'science', 'prove2me', 'theorems');
if (existsSync(join(theoremsDir, 'index.html'))) {
	const one = (page, check) => {
		const lds = jsonLdScripts(readFileSync(join(dist, page), 'utf8'));
		if (lds.length !== 1) errors.push(`${page}: ${lds.length} JSON-LD scripts (one expected)`);
		else if (lds[0] instanceof Error) errors.push(`${page}: JSON-LD does not parse: ${lds[0].message}`);
		else for (const p of check(lds[0])) errors.push(`${page}: JSON-LD: ${p}`);
	};
	one('science/prove2me/theorems/index.html', (d) => datasetJsonLdProblems(d, origin));
	// the records' licence (src/data/licence.ts): on the page and in each JSON file the site publishes them in
	if (!readFileSync(join(theoremsDir, 'index.html'), 'utf8').match(/<p data-th-licence>[^<]*Apache License 2\.0/)) errors.push('science/prove2me/theorems/index.html: no licence line');
	const leafJSON = readdirSync(theoremsDir).filter((f) => f.endsWith('.json')).map((f) => `science/prove2me/theorems/${f}`);
	for (const f of ['science/prove2me/theorems.json', 'science/prove2me.json', ...leafJSON]) {
		const lic = existsSync(join(dist, f)) ? JSON.parse(readFileSync(join(dist, f), 'utf8')).license : undefined;
		if (lic?.spdx !== 'Apache-2.0' || lic?.url !== 'https://www.apache.org/licenses/LICENSE-2.0') errors.push(`${f}: no Apache-2.0 license field`);
	}
	// a leaf without an accepted proof has a page too (components/LeafPage.astro, marked data-lf-status): no JSON-LD, and in the
	// sitemap exactly when it does not say noindex (prove2me-leaf.ts leafIndexable)
	const sitemap = all.filter((f) => /sitemap-\d+\.xml$/.test(f)).map((f) => readFileSync(f, 'utf8')).join('');
	for (const leaf of readdirSync(theoremsDir).filter((f) => existsSync(join(theoremsDir, f, 'index.html')))) {
		const f = `science/prove2me/theorems/${leaf}/index.html`;
		const text = readFileSync(join(dist, f), 'utf8');
		const inMap = sitemap.includes(`/science/prove2me/theorems/${leaf}/</loc>`);
		const noindex = /<meta name="robots" content="noindex"/.test(text);
		if (noindex === inMap) errors.push(`${f}: ${noindex ? 'says noindex but is in the sitemap' : 'not in the sitemap'}`);
		if (/\sdata-lf-status[\s=>]/.test(text)) {
			if (jsonLdScripts(text).length) errors.push(`${f}: a leaf page without an accepted proof has JSON-LD`);
		} else one(f, (d) => proofPageJsonLdProblems(d, origin, leaf));
	}
}
const command = (text) => text.match(/data-node-start-linux[\s\S]*?<pre[\s\S]*?<\/pre>/)?.[0].replace(/<[^>]+>/g, '').replace(/\s+/g, ' ');
// The table of cards: the card and the four software columns on /node/, BOINC's two on /node/boinc/.
{
	const columns = (html) => [...(/<div class="need-table[^"]*">\s*<table>\s*<thead>(.*?)<\/thead>/s.exec(html)?.[1] ?? '').matchAll(/<th[^>]*>(.*?)<\/th>/gs)].map((m) => m[1]).join(' | ');
	const boincPage = existsSync(join(dist, 'node/boinc/index.html')) ? readFileSync(join(dist, 'node/boinc/index.html'), 'utf8') : '';
	for (const [name, html, want] of [
		['node/index.html', nodePage, 'Your card | BOINC on Linux | BOINC on Windows | Linux installer | Windows app'],
		['node/boinc/index.html', boincPage, 'Your card | BOINC on Linux | BOINC on Windows'],
	]) {
		if (columns(html) !== want) errors.push(`${name}: the table of cards has the columns "${columns(html)}" (expected "${want}")`);
	}
	if (!/<h2 id="what-you-need">/.test(nodePage)) errors.push('node/index.html: no "What you need" at #what-you-need');
}
if (!command(nodePage)?.includes('node.sh | sh')) errors.push('node/index.html: the start does not show the one-line install');
else if (command(nodePage) !== command(home)) errors.push('node/index.html: the one-line install differs from the home page\'s');

// The proved theorems page is easy to find (2026-11-28): the prove2me page, /science/ and the home page link it, the
// theorems page links back to the work, and the prove2me page leads with the theorems page's headline number.
const page = (f) => (existsSync(join(dist, f)) ? readFileSync(join(dist, f), 'utf8') : '');
const theoremsHref = 'href="/science/prove2me/theorems/"';
for (const [f, sel] of [['science/prove2me/index.html', 'data-p2m-theorems-link="headline"'], ['science/index.html', 'data-card-link="theorems"'], ['index.html', 'data-home-theorems-link']])
	if (!new RegExp(`<a ${theoremsHref} ${sel}`).test(page(f))) errors.push(`${f}: no link to the proved theorems page (${sel})`);
const thPage = page('science/prove2me/theorems/index.html');
if (!/<a href="\/science\/prove2me\/" data-th-work-link/.test(thPage)) errors.push('science/prove2me/theorems/index.html: no link back to the prove2me page');
const lead = (text, re) => text.match(re)?.[1];
const thN = lead(thPage, /data-th-headline-n>(\d+)</), p2mN = lead(page('science/prove2me/index.html'), /data-p2m-hl-n>(\d+)</);
if (!thN || thN !== p2mN) errors.push(`science/prove2me/: its headline (${p2mN}) is not the proved theorems page's (${thN})`);

// The prove2me page's weight (2026-11-28): what starts closed (each trial's list, each leaf's outlines and tasks, every
// leaf, every task) is drawn in the browser when it opens, from the gateway's records and record.json; the page was
// 2.4 MB of HTML. Without JavaScript each closed part links its place on the record page, which has them all.
const P2M_HTML_BUDGET = 300_000;
const p2mFile = join(dist, 'science/prove2me/index.html');
if (existsSync(p2mFile) && statSync(p2mFile).size > P2M_HTML_BUDGET) errors.push(`science/prove2me/index.html: ${statSync(p2mFile).size} bytes, over its budget of ${P2M_HTML_BUDGET}`);
const p2mPage = page('science/prove2me/index.html');
// Every leaf the prove2me page names in a line of its own (Working on now, the trials' lists, the submissions) links its
// page, which exists (2026-11-29: every leaf tried or queued has one).
for (const [row, id] of p2mPage.matchAll(/<(?:li|tr)\b[^>]*\sdata-leaf-id="(p2m-[0-9a-f]+)"[^>]*>[\s\S]*?<\/(?:li|tr)>/g)) {
	if (!row.includes(`href="/science/prove2me/theorems/${id}/"`)) errors.push(`science/prove2me/index.html: leaf ${id} is not a link to its page`);
	else if (!existsSync(join(dist, 'science/prove2me/theorems', id, 'index.html'))) errors.push(`science/prove2me/index.html: leaf ${id} links a page that does not exist`);
}
// What the page's script needs to redraw it (the frozen history, the theorem pages, titles, the build's status, the
// chart's series) is a file beside it named by its content's hash (2026-11-29: inline JSON until then, 54 kB with
// the live records and growing with every trial), not JSON in the HTML.
const knownSrc = p2mPage.match(/\sdata-p2m-known-src="(\/science\/prove2me\/known-[0-9a-f]{12}\.json)"/)?.[1];
if (!knownSrc) errors.push('science/prove2me/index.html: no data-p2m-known-src (the script\'s data file)');
else {
	try {
		const k = JSON.parse(page(knownSrc.slice(1)) || 'null');
		if (!k?.records?.history || !k.known?.titles) errors.push(`${knownSrc}: not the prove2me page's data`);
		// the leaves the script may link (prove2me-view.ts leafPagePath) are exactly the leaf pages built
		const built = readdirSync(theoremsDir).filter((f) => existsSync(join(theoremsDir, f, 'index.html'))).sort();
		const linked = Array.isArray(k?.leafPages) ? [...k.leafPages].sort() : null;
		if (!linked) errors.push(`${knownSrc}: no leafPages (the leaves with a page)`);
		else if (linked.join(' ') !== built.join(' ')) {
			const miss = linked.filter((id) => !built.includes(id)), extra = built.filter((id) => !linked.includes(id));
			errors.push(`${knownSrc}: leafPages is not the leaf pages built (no page: ${miss.slice(0, 5).join(', ') || '-'}; not listed: ${extra.slice(0, 5).join(', ') || '-'})`);
		}
	} catch (e) {
		errors.push(`${knownSrc}: does not parse: ${e.message}`);
	}
}
if (/<script[^>]*type="application\/json"[^>]*data-p2m-(records-known|known|chart-series)/.test(p2mPage)) errors.push('science/prove2me/index.html: the script\'s data inline again (see data-p2m-known-src)');
const recordPage = page('science/prove2me/record/index.html');
if (!recordPage) errors.push('science/prove2me/record/index.html: missing');
else {
	const ids = new Set([...recordPage.matchAll(/\sid="([^"]+)"/g)].map((m) => m[1]));
	for (const [, anchor, kind] of p2mPage.matchAll(/<a href="\/science\/prove2me\/record\/#([^"]+)" data-p2m-record-link="([^"]+)"/g))
		if (!ids.has(anchor)) errors.push(`science/prove2me/: its ${kind} link goes to #${anchor}, which the record page does not have`);
	for (const [, n] of p2mPage.matchAll(/<details class="p2m-trial" id="trial-(\d+)"/g)) if (!ids.has(`trial-${n}`)) errors.push(`science/prove2me/record/: no trial ${n}`);
}
try {
	const rec = JSON.parse(page('science/prove2me/record.json') || 'null');
	if (!rec || !Array.isArray(rec.tasks?.rows) || !Array.isArray(rec.frozen) || !Array.isArray(rec.details) || !rec.leaves || !rec.now) errors.push('science/prove2me/record.json: not the record');
	else if (rec.frozen.length === 0 || rec.tasks.rows.length === 0) errors.push('science/prove2me/record.json: no frozen trials or no tasks');
} catch (e) {
	errors.push(`science/prove2me/record.json: does not parse: ${e.message}`);
}

if (errors.length) {
	console.error(errors.join('\n'));
	console.error(`\n${errors.length} problem(s) in ${html.length} pages`);
	process.exit(1);
}
console.log(`site check ok: ${html.length} pages, ${css.length} stylesheets`);
console.log(`theme script CSP hash: 'sha256-${createHash('sha256').update(themeSync).digest('base64')}'`);
