// @ts-check
// Website for aisathome.org: landing page and docs (Astro + Starlight, static output).
// Build: see README.md. SPDX-License-Identifier: Apache-2.0
import { defineConfig, passthroughImageService } from 'astro/config';
import starlight from '@astrojs/starlight';
import tailwindcss from '@tailwindcss/vite';
import sitemap from '@astrojs/sitemap';
import { existsSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

// Shares the theme choice with the account pages (see the file); inlined before Starlight's
// theme script. The file's leading comment stays in the repo, not in every page.
const themeSync = readFileSync(new URL('./src/scripts/theme-sync.js', import.meta.url), 'utf8')
	.replace(/^(\/\/.*\n)+/, '')
	.trim();

const site = `https://${process.env.PUBLIC_DOMAIN || 'aisathome.org'}`;
// Each proved theorem's page and when prove2me accepted its proof, read once from the built list (for the sitemap).
/** @type {Map<string, string> | undefined} */
let accepted;
const acceptedAt = () => {
	if (accepted) return accepted;
	accepted = new Map();
	const file = fileURLToPath(new URL('./dist/science/prove2me/theorems.json', import.meta.url));
	if (!existsSync(file)) return accepted;
	try {
		for (const t of JSON.parse(readFileSync(file, 'utf8')).theorems ?? []) {
			if (typeof t?.page === 'string' && typeof t.accepted_at === 'string' && !Number.isNaN(Date.parse(t.accepted_at))) {
				accepted.set(new URL(t.page).pathname, t.accepted_at);
			}
		}
	} catch {
		// no dates: the pages are listed without <lastmod>
	}
	return accepted;
};
// The share image of every page (scripts/share-image.mjs draws it; npm run check compares its size).
const shareImage = [
	['og:image', `${site}/og.png`],
	['og:image:type', 'image/png'],
	['og:image:width', '1200'],
	['og:image:height', '630'],
	['og:image:alt', 'AIs@home: open-weight AI on volunteers’ GPUs. Non-commercial, open source.'],
].map(([property, content]) => ({ tag: /** @type {const} */ ('meta'), attrs: { property, content } }));

export default defineConfig({
	site,
	// Scoped styles as :where(.astro-HASH) (no added specificity), as Starlight forced before 0.43. Astro's
	// default, [data-astro-cid-HASH], is more specific and can change which of the site's rules win.
	scopedStyleStrategy: 'where',
	// No image processing (no native sharp dependency); the site has almost no images.
	image: { service: passthroughImageService() },
	integrations: [
		// The sitemap (Starlight adds this integration itself unless the config has it): a page that asks not to be indexed
		// (<meta name="robots" content="noindex">: a prove2me leaf without an accepted proof, components/LeafPage.astro)
		// is left out of it. Read from the built page, so the page alone decides.
		// <lastmod> only from a page's own date: a dev log post's (its article:published_time) and a proved theorem's
		// (when prove2me accepted it, from the build's science/prove2me/theorems.json); pages without one get none.
		sitemap({
			serialize(item) {
				const path = new URL(item.url).pathname;
				const file = fileURLToPath(new URL(`./dist${path}${path.endsWith('/') ? 'index.html' : ''}`, import.meta.url));
				const html = existsSync(file) ? readFileSync(file, 'utf8') : '';
				if (/<meta name="robots" content="noindex"/.test(html)) return undefined;
				const lastmod = html.match(/<meta property="article:published_time" content="(\d{4}-\d\d-\d\d)"/)?.[1] ?? acceptedAt().get(path);
				return lastmod ? { ...item, lastmod } : item;
			},
		}),
		starlight({
			title: 'AIs@home',
			description: 'Open-weight AI on volunteers’ GPUs. Non-commercial and open source.',
			logo: { src: './src/assets/logo.svg', alt: 'AIs@home' },
			favicon: '/favicon.svg',
			head: [
				{ tag: 'script', content: themeSync },
				{
					tag: 'link',
					attrs: { rel: 'alternate', type: 'application/rss+xml', title: 'AIs@home dev log', href: '/devlog/rss.xml' },
				},
				...shareImage,
				{ tag: 'meta', attrs: { name: 'twitter:image:alt', content: shareImage[4].attrs.content } },
			],
			// global.css wires Tailwind 4 and Starlight to one theme (fonts, accent, grays).
			customCss: ['./src/styles/global.css', './src/styles/brand.css'],
			// /node/'s JSON-LD (src/route-data.ts).
			routeMiddleware: './src/route-data.ts',
			components: {
				SocialIcons: './src/components/HeaderLinks.astro',
				Footer: './src/components/Footer.astro',
				Hero: './src/components/Hero.astro',
				PageTitle: './src/components/PageTitle.astro',
				Header: './src/components/Header.astro',
				Sidebar: './src/components/Sidebar.astro',
			},
			// The header's icons (HeaderLinks.astro; the gateway's account pages draw the same, gateway/page.go). Discord goes
			// to the site's own /discord/ (src/data/discord.ts), so its clicks show in the visitor statistics.
			social: [
				{ icon: 'github', label: 'GitHub', href: 'https://github.com/aisathome/aisathome' },
				{ icon: 'discord', label: 'Discord', href: '/discord/' },
			],
			editLink: { baseUrl: 'https://github.com/aisathome/aisathome/edit/main/site/' },
			sidebar: [
				{ label: 'Docs overview', slug: 'docs' },
				{
					label: 'Use it',
					items: [
						{ label: 'Chat', slug: 'use/chat' },
						{ label: 'API and opencode', slug: 'use/api' },
					],
				},
				{
					label: 'Run a node',
					items: [
						{ label: 'Overview', slug: 'node' },
						{ label: 'Install on Linux', slug: 'node/install' },
						{ label: 'Install on Windows', slug: 'node/windows' },
						{ label: 'Run in BOINC', slug: 'node/boinc' },
						{ label: 'Model settings', slug: 'node/presets' },
						{ label: 'Day to day', slug: 'node/operate' },
						{ label: 'Update your node', slug: 'node/update' },
						{ label: 'About the binaries', slug: 'node/binaries' },
						{ label: 'Credit', slug: 'node/credit' },
						{ label: 'Leaderboard', link: '/leaderboard/' },
					],
				},
				{
					label: 'Science',
					items: [
						{ label: 'Overview', link: '/science/' },
						{ label: 'prove2me', link: '/science/prove2me/' },
						{ label: 'Proved theorems', link: '/science/prove2me/theorems/' },
						{ label: 'Tau Ceti', link: '/science/tauceti/' },
					],
				},
				{
					label: 'About',
					items: [
						{ label: 'Mission', slug: 'about' },
						{ label: 'FAQ', slug: 'about/faq' },
						{ label: 'Community', link: '/community/' },
						{ label: 'Privacy', slug: 'about/privacy' },
						{ label: 'Terms of use', slug: 'about/terms' },
						{ label: 'Contribute', link: 'https://github.com/aisathome/aisathome/blob/main/CONTRIBUTING.md' },
					],
				},
			],
		}),
	],
	vite: { plugins: [tailwindcss()] },
});
