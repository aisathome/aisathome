// What the prove2me page's script needs to redraw the page from the gateway's records (prove2me-page.ts knownFile): the
// frozen history, the model's name, the build's status, and the theorem pages, reuses and titles "Working on now" uses.
// Named by its content's hash (/science/prove2me/known-<hash>.json), so each build's page reads its own copy; it was
// inline JSON in the page until 2026-11-29. Public fields only: the same as the page and the gateway's public records.
// SPDX-License-Identifier: Apache-2.0
import type { APIRoute, GetStaticPaths } from 'astro';
import { prove2mePage } from '../../../data/prove2me-page';

export const getStaticPaths = (async () => [{ params: { known: (await prove2mePage()).knownFile.name } }]) satisfies GetStaticPaths;

export const GET: APIRoute = async () =>
	new Response((await prove2mePage()).knownFile.body, { headers: { 'Content-Type': 'application/json; charset=utf-8' } });
