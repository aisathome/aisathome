// The site's one HTML escape (src/data/html.ts): what it does, and that no file under src/ or scripts/ writes its own.
// SPDX-License-Identifier: Apache-2.0
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { esc } from '../src/data/html';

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
test('no other file writes its own escape', () => {
	const own: string[] = [];
	const walk = (dir: string) => {
		for (const e of readdirSync(site + dir, { withFileTypes: true })) {
			const path = `${dir}/${e.name}`;
			if (e.isDirectory()) walk(path);
			else if (/\.(ts|mjs|js|astro)$/.test(e.name) && path !== 'src/data/html.ts') {
				const text = readFileSync(site + path, 'utf8');
				if (/['"`]&(amp|lt|gt|quot|apos|#39|#x27);['"`]/.test(text)) own.push(path);
			}
		}
	};
	walk('src');
	walk('scripts');
	assert.deepEqual(own, [], 'these files replace characters with entities themselves; import esc from src/data/html.ts');
});
