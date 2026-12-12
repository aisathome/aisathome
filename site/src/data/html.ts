// HTML written as a string: one escape, a type for HTML that is safe to put in a page, and the one place that puts it
// there. Every renderer under src/ uses these; tests/html.test.ts fails when a file writes its own escape or assigns
// innerHTML itself.
//
// - esc(value) is the value as text. Renderers that still build plain strings call it on every value.
// - html`<b>${value}</b>` builds an Html and escapes every value it is given, unless the value is an Html already.
//   Forgetting to escape is not possible in it.
// - trusted(string) says that a string built elsewhere is escaped HTML. It is the bridge for renderers that still
//   return strings; the test counts its uses, and the count may only go down.
// - setHTML(element, html) is the only assignment to innerHTML. It takes an Html, so a plain string is a type error.
//
// SPDX-License-Identifier: Apache-2.0

const ENTITY: Record<string, string> = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };

/** The value as text that is safe between tags and inside a quoted attribute, in HTML and in XML. */
export const esc = (v: unknown): string => String(v).replace(/[&<>"']/g, (c) => ENTITY[c]!);

const KEY = Symbol('html');

/** HTML that is safe to put in a page: made by html`...`, join() or trusted() only (the constructor is private, and
 * the private field keeps a look-alike object or a string from passing for one). */
export class Html {
	readonly #text: string;
	private constructor(text: string) {
		this.#text = text;
	}
	toString(): string {
		return this.#text;
	}
	/** @internal The module's own way in; use html`...`, join() or trusted(). */
	static of(text: string, key: typeof KEY): Html {
		if (key !== KEY) throw new TypeError('Html is made by html`...`, join() or trusted()');
		return new Html(text);
	}
}
const part = (v: unknown): string =>
	v instanceof Html ? v.toString() : Array.isArray(v) ? v.map(part).join('') : v === null || v === undefined || v === false ? '' : esc(v);

/** HTML from a template: the template's own text is taken as written, every value is escaped. A value that is an Html
 * goes in as it is, a list goes in item by item, and null, undefined and false are nothing (so `${on && html`...`}`
 * works). */
export const html = (strings: TemplateStringsArray, ...values: unknown[]): Html =>
	Html.of(strings.reduce((out, s, i) => out + part(values[i - 1]) + s), KEY);

/** A list of Html as one, with a separator that is escaped like any value. */
export const join = (list: readonly Html[], sep: Html | string = ''): Html => Html.of(list.map(part).join(part(sep)), KEY);

/** A string that is escaped HTML already, from a renderer that still builds strings. Each use is a place where
 * escaping is by convention; tests/html.test.ts counts them. */
export const trusted = (escaped: string): Html => Html.of(escaped, KEY);

/** Puts HTML in an element, in place of what it holds. The only assignment to innerHTML under src/. */
export const setHTML = (el: Element, h: Html): void => {
	el.innerHTML = h.toString();
};
