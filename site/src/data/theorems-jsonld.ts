// Structured data (JSON-LD, schema.org) of the proved theorems, for search engines and AI answer engines: the list
// (/science/prove2me/theorems/) as a Dataset whose download is theorems.json, and each proof's page
// (/science/prove2me/theorems/<leaf>/) as a CreativeWork with the page's BreadcrumbList beside it, in one @graph. Built
// from the same records the pages render, at build time (prove2me-theorems-build.ts), and the statements' snapshot
// (prove2me-statements.ts); src/route-data.ts puts them in the pages' heads.
//
// A proof's page is a CreativeWork, not a SoftwareSourceCode: the page shows the theorem's Lean statement, not the
// proof's source. schema.org's author and creator are a Person or an Organization, so the creator is AIs@home, whose
// network ran the model; the description names the model that wrote the proof. It is based on the statement on prove2me
// and, when the snapshot names it, on the source paper (a ScholarlyArticle by its title and arXiv page; no authors: the
// site names no person). Titles come from prove2me's users through the gateway: jsonLdScript (seo.ts) escapes every
// "<" when this goes in a script.
// Both carry the Apache License 2.0 (licence.ts): prove2me licenses every public contribution under it, statements and
// proofs included, and the site publishes the records under it.
// SPDX-License-Identifier: Apache-2.0
import { RECORDS_LICENSE_URL } from './licence';
import { breadcrumbJsonLd, origin } from './seo';
import { THEOREMS_PATH, cut, nameOf, theoremCrumbs, theoremPath, type TheoremRow, type TheoremsView } from './prove2me-theorems';
import { arxivURL, paperName, plainText, statementFor, topics, type Statement } from './prove2me-statements';

/** prove2me's theorem pages, the only statement links the JSON-LD carries (as prove2me.ts's theoremURL). */
const statementURL = /^https:\/\/prove2\.me\/theorems\/[0-9a-f-]{36}$/;
const statement = (url?: string | null) => (url && statementURL.test(url) ? url : undefined);

const organization = (base: string) => ({ '@type': 'Organization', '@id': `${base}/#organization`, name: 'AIs@home', url: `${base}/` });
export const datasetId = (base = origin) => `${base}${THEOREMS_PATH}#dataset`;
export const THEOREMS_JSON = '/science/prove2me/theorems.json';

/** The list's Dataset: what the page and theorems.json hold, made by AIs@home from the gateway's public records. */
export function theoremsDatasetJsonLd(view: Pick<TheoremsView, 'updated'>, model: string, description: string, base = origin) {
	return {
		'@context': 'https://schema.org',
		'@type': 'Dataset',
		'@id': datasetId(base),
		name: `Lean theorems ${model} proved on prove2me`,
		description,
		url: `${base}${THEOREMS_PATH}`,
		creator: organization(base),
		license: RECORDS_LICENSE_URL,
		isAccessibleForFree: true,
		keywords: ['Lean 4', 'formal proof', 'automated theorem proving', 'prove2me', 'open-weight model', model],
		// theorems.json's fields: the counts, a proof's GPU-hours and the tokens its tasks computed
		variableMeasured: ['accepted proofs', 'GPU-hours per proof', 'tokens computed per proof'],
		isBasedOn: 'https://prove2.me/',
		dateModified: view.updated,
		distribution: [{ '@type': 'DataDownload', encodingFormat: 'application/json', contentUrl: `${base}${THEOREMS_JSON}` }],
	};
}

type ProofOf = Pick<TheoremRow, 'leaf' | 'kind' | 'theorem' | 'title' | 'url' | 'submitted_at' | 'reuses'>;

/** The source as the snapshot names it: a ScholarlyArticle on arXiv, else a CreativeWork by its title (a paper, a
 * book or lecture notes: the source line does not say which), or null. */
export function paperJsonLd(s: Pick<Statement, 'paper' | 'arxiv'> | null) {
	if (!s || (!s.paper && !s.arxiv)) return null;
	const name = paperName(s);
	return {
		'@type': s.arxiv ? 'ScholarlyArticle' : 'CreativeWork',
		...(name ? { name } : {}),
		...(s.arxiv ? { url: arxivURL(s.arxiv), identifier: `arXiv:${s.arxiv}` } : {}),
	};
}

/** One accepted leaf's proof: about the prove2me theorem, based on its statement there (and on the paper, when the
 * statement names it), dated when it was submitted. */
export function theoremJsonLd(t: ProofOf, model: string, description: string, base = origin, s: Statement | null = null) {
	const name = nameOf(t);
	const url = `${base}${theoremPath(t.leaf)}`;
	const reuse = t.kind === 'reuse';
	const paper = paperJsonLd(s);
	const basedOn: (string | NonNullable<typeof paper>)[] = [statement(t.url), reuse ? statement(t.reuses?.url) : undefined, paper ?? undefined].filter(
		(u): u is NonNullable<typeof u> => !!u,
	);
	const keywords = reuse ? ['Lean 4', 'formal proof', 'prove2me'] : ['Lean 4', 'formal proof', 'prove2me', model];
	return {
		'@context': 'https://schema.org',
		'@type': 'CreativeWork',
		'@id': `${url}#proof`,
		name: reuse ? `prove2me leaf closed by reuse: ${name}` : `Lean 4 proof of ${name}`,
		description,
		...(s?.plain ? { abstract: cut(plainText(s.plain), 1000) } : {}),
		url,
		about: { '@type': 'Thing', name, alternateName: t.theorem, identifier: t.leaf, ...(statement(t.url) ? { url: statement(t.url) } : {}) },
		...(basedOn.length ? { isBasedOn: basedOn.length === 1 ? basedOn[0] : basedOn } : {}),
		creator: organization(base),
		dateCreated: t.submitted_at,
		license: RECORDS_LICENSE_URL,
		keywords: [...keywords, ...topics(s)],
		isAccessibleForFree: true,
		isPartOf: { '@id': datasetId(base) },
	};
}

/** A proof page's breadcrumbs as a BreadcrumbList (seo.ts breadcrumbJsonLd: the home page, then theoremCrumbs: Science,
 * prove2me, the proved theorems, the theorem). */
export function theoremBreadcrumbsJsonLd(t: Pick<TheoremRow, 'leaf' | 'title' | 'theorem'>, base = origin) {
	const { '@context': _, ...list } = breadcrumbJsonLd(theoremCrumbs(t), base);
	return { ...list, '@id': `${base}${theoremPath(t.leaf)}#breadcrumbs` };
}

/** A proof page's JSON-LD: its CreativeWork and its BreadcrumbList, in one @graph. */
export function theoremPageJsonLd(t: ProofOf, model: string, description: string, base = origin, s: Statement | null = null) {
	const { '@context': context, ...work } = theoremJsonLd(t, model, description, base, s);
	return { '@context': context, '@graph': [work, theoremBreadcrumbsJsonLd(t, base)] };
}

const LIST_ID = THEOREMS_PATH.replace(/^\/|\/$/g, '');

/** The JSON-LD of a Starlight route (src/route-data.ts), by its id: the list's or a proof page's, else null. The
 * description is the page's own, so the two never differ. */
export async function theoremsJsonLdForRoute(id: string, description: string, base = origin) {
	if (id !== LIST_ID && !id.startsWith(`${LIST_ID}/`)) return null;
	const [{ buildTheorems }, { p2m }] = await Promise.all([import('./prove2me-theorems-build'), import('./prove2me')]);
	const { view, pages } = await buildTheorems();
	if (id === LIST_ID) return theoremsDatasetJsonLd(view, p2m.model, description, base);
	const t = pages.find((x) => id === `${LIST_ID}/${x.leaf}`);
	return t ? theoremPageJsonLd(t, p2m.model, description, base, statementFor(t)) : null;
}
