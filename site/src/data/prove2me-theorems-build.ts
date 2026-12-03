// The proved theorems as the build sees them (pages/science/prove2me/theorems/): the same records the prove2me page
// builds from (prove2me-build.ts: the gateway's, or the committed copy when the build cannot reach it), so the list,
// each theorem's page, its share card and the JSON export are made from one read. The browser reads the records again.
// Each page's statement is prove2me's (prove2me-statements.ts): the committed copy's, and for a build that read the
// gateway, fetched from prove2me for the few leaves the copy lacks.
// SPDX-License-Identifier: Apache-2.0
import { buildRecords, type RecordsFrom } from './prove2me-build';
import { p2m } from './prove2me';
import { historyOf, type History, type Records } from './prove2me-records';
import { theoremsView, type TheoremRow, type TheoremsView } from './prove2me-theorems';
import { loadStatements, type Statements } from './prove2me-statements';

import { pageLeaf } from './prove2me-theorems';
export { pageLeaf };

export interface BuildTheorems {
	history: History;
	/** The records the build read (each proof page's tasks: prove2me-proof.ts). */
	records: Records;
	view: TheoremsView;
	from: RecordsFrom;
	/** The accepted leaves that get a page of their own. */
	pages: TheoremRow[];
	/** prove2me's statements of those leaves, by leaf (a leaf without one is not in it). */
	statements: Statements;
}

let once: Promise<BuildTheorems> | null = null;
/** The build's view of the proved theorems, made once per build. */
export const buildTheorems = () =>
	(once ??= buildRecords().then(async ({ records, from }) => {
		const history = historyOf(p2m);
		const view = theoremsView(history, records);
		const pages = view.theorems.filter((t) => pageLeaf.test(t.leaf));
		const statements = await loadStatements(pages, from === 'gateway' && process.env.P2M_STATEMENTS !== 'snapshot');
		return { history, records, view, from, pages, statements };
	}));
