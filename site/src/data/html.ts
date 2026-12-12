// Escaping for text that goes into HTML or XML written as a string. Every renderer under src/ uses this one function;
// tests/html.test.ts fails when a second one appears.
//
// SPDX-License-Identifier: Apache-2.0

const ENTITY: Record<string, string> = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };

/** The value as text that is safe between tags and inside a quoted attribute, in HTML and in XML. */
export const esc = (v: unknown): string => String(v).replace(/[&<>"']/g, (c) => ENTITY[c]!);
