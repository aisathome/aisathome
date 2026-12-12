// The site's HTML helpers (src/data/html.ts): what esc and html`...` do, that no file under src/ or scripts/ writes its
// own escape or assigns innerHTML itself, and how many strings are still passed as HTML on trust.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { esc, html, join, trusted, Html } from '../src/data/html';

const site = new URL('..', import.meta.url).pathname;

test('esc escapes the five characters and nothing else', () => {
	assert.equal(esc(`<a href="x" title='y'>&</a>`), '&lt;a href=&quot;x&quot; title=&#39;y&#39;&gt;&amp;&lt;/a&gt;');
	assert.equal(esc('&amp;'), '&amp;amp;');
	assert.equal(esc('plain text, æøå, 数学, x ≤ y'), 'plain text, æøå, 数学, x ≤ y');
});

test('esc takes any value as its text', () => {
	assert.equal(esc(12), '12');
	assert.equal(esc(null), 'null');
	assert.equal(esc(undefined), 'undefined');
	assert.equal(esc({ toString: () => '<b>' }), '&lt;b&gt;');
});

test('a value cannot leave a quoted attribute or a tag', () => {
	const name = `" onmouseover="alert(1)`;
	assert.equal(`<span title="${esc(name)}">`.match(/"/g)!.length, 2);
	assert.doesNotMatch(esc('</script><img src=x onerror=alert(1)>'), /[<>]/);
});

// A second escape is how the copies began: a renderer that needs one imports esc.
const sources = (): [string, string][] => {
	const out: [string, string][] = [];
	const walk = (dir: string) => {
		for (const e of readdirSync(site + dir, { withFileTypes: true })) {
			const path = `${dir}/${e.name}`;
			if (e.isDirectory()) walk(path);
			else if (/\.(ts|mjs|js|astro)$/.test(e.name) && path !== 'src/data/html.ts') out.push([path, readFileSync(site + path, 'utf8')]);
		}
	};
	walk('src');
	walk('scripts');
	return out;
};

test('no other file writes its own escape', () => {
	const own = sources().filter(([, text]) => /['"`]&(amp|lt|gt|quot|apos|#39|#x27);['"`]/.test(text)).map(([path]) => path);
	assert.deepEqual(own, [], 'these files replace characters with entities themselves; import esc from src/data/html.ts');
});

test('html`...` escapes every value, and takes Html as it is', () => {
	const name = `<img src=x onerror=alert(1)> & "Bob's"`;
	assert.equal(String(html`<b title="${name}">${name}</b>`), `<b title="${esc(name)}">${esc(name)}</b>`);
	assert.equal(String(html`<p>${html`<i>${'a<b'}</i>`}</p>`), '<p><i>a&lt;b</i></p>');
	assert.equal(String(html`<ul>${['<', '>'].map((x) => html`<li>${x}</li>`)}</ul>`), '<ul><li>&lt;</li><li>&gt;</li></ul>');
	assert.equal(String(html`${['<', html`<br>`]}`), '&lt;<br>');
	assert.equal(String(html`a${null}b${undefined}c${false}d${0}e${''}f`), 'abcd0ef');
	assert.equal(String(html`no values`), 'no values');
});

test('a string that looks like HTML is text to html`...`, and only trusted() says otherwise', () => {
	const rendered = '<b>bold</b>';
	assert.equal(String(html`${rendered}`), '&lt;b&gt;bold&lt;/b&gt;');
	assert.equal(String(html`${trusted(rendered)}`), rendered);
	assert.equal(String(html`${{ toString: () => rendered }}`), '&lt;b&gt;bold&lt;/b&gt;');
});

test('join puts Html together and escapes a separator given as a string', () => {
	const items = [html`<i>a</i>`, html`<i>b</i>`];
	assert.equal(String(join(items)), '<i>a</i><i>b</i>');
	assert.equal(String(join(items, ' & ')), '<i>a</i> &amp; <i>b</i>');
	assert.equal(String(join(items, html`<br>`)), '<i>a</i><br><i>b</i>');
	assert.equal(String(join([])), '');
});

test('an Html cannot be made around the module', () => {
	assert.throws(() => (Html as unknown as { of(text: string, key: symbol): Html }).of('<b>', Symbol('html')), TypeError);
	assert.ok(html`x` instanceof Html);
});

// innerHTML takes any string. setHTML takes an Html, so what reaches a page went through html`...` or is counted below.
test('no file assigns HTML to the page itself', () => {
	const sink = /\b(innerHTML|outerHTML|insertAdjacentHTML|document\.write|createContextualFragment|setHTMLUnsafe)\b/;
	const own = sources().filter(([, text]) => sink.test(text)).map(([path]) => path);
	assert.deepEqual(own, [], 'these files write HTML to the page themselves; use setHTML from src/data/html.ts');
});

// Each trusted() passes a string as HTML on the renderer's word that it escaped every value. The count may only go
// down: a renderer that is moved to html`...` returns an Html, and the trusted() around its result goes away.
const TRUSTED = 25;

test('strings passed as HTML on trust: the count only goes down', () => {
	const uses = sources().flatMap(([path, text]) => [...text.matchAll(/\btrusted\(/g)].map(() => path));
	const where = [...new Set(uses)].map((path) => `${path} (${uses.filter((u) => u === path).length})`).join(', ');
	assert.ok(uses.length <= TRUSTED, `${uses.length} uses of trusted(), ${TRUSTED} allowed: write the new HTML with html\`...\` (${where})`);
	assert.equal(uses.length, TRUSTED, `${uses.length} uses of trusted() are left: lower TRUSTED in tests/html.test.ts to ${uses.length}`);
});
