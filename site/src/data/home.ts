// Copy for the home page (src/pages/index.astro). The node block's command, version, sizes and
// driver minimums come from node-release.ts, so a release changes them in one place.
import { accountURL, chatURL } from './site';

// The BOINC project, as BOINC Manager's "Add project" takes it. Its message boards stay on the BOINC site.
const boincProject = 'https://boinc.aisathome.org/aisathome/';

export const links = {
	chat: chatURL,
	account: accountURL,
	node: '/node/',
	nodeAnchor: '#run-a-node',
	nodeOperate: '/node/operate/',
	boinc: '/node/boinc/',
	network: '/network/',
	leaderboard: '/leaderboard/',
	privacy: '/about/privacy/',
	terms: '/about/terms/',
	docs: '/docs/',
	mission: '/about/',
	community: '/community/',
	devlog: '/devlog/',
	boincProject,
	boards: `${boincProject}forum_index.php`,
	// BOINC's own lists: every volunteer and computer of the BOINC project, by BOINC name, and its teams.
	boincTopUsers: `${boincProject}top_users.php`,
	boincTopHosts: `${boincProject}top_hosts.php`,
	boincTeams: `${boincProject}team.php`,
	github: 'https://github.com/aisathome/aisathome',
	issues: 'https://github.com/aisathome/aisathome/issues',
	discussions: 'https://github.com/aisathome/aisathome/discussions',
	reddit: 'https://www.reddit.com/r/aisathome/',
	contact: 'contact@aisathome.org',
};

export const hero = {
	pill: 'Non-commercial · Open source · Early experiment',
	title: 'Open-weight AI on volunteers’ GPUs',
	lead:
		'People run an open-weight LLM on their own GPUs at home, like BOINC volunteer computing. You use it for free, in a chat or through an OpenAI-compatible API, so AI doesn’t have to go through a handful of big companies.',
	privacyTitle: 'Hardened, not confidential',
	privacyText: 'The volunteer whose GPU answers you can technically read the conversation.',
	privacyLink: 'How your data is handled',
};

// The node block's heading and intro. The start itself (the one command and what it does, the Windows
// installer) is src/components/NodeStart.astro, shared with /node/.
export const nodeBlock = {
	kicker: 'Give your GPU',
	title: 'Contribute by running a node',
	intro:
		'No account needed to start. A node without an account does science only: it works on prove2me proofs, never on people’s chats. Link it to an account later and it serves chats too and earns credit (recognition, not money).',
	// The other way in: the BOINC project (its URL, as BOINC Manager takes it), on /node/boinc/.
	boincLead: 'Already run BOINC?',
	boincText: 'AIs@home is a BOINC project too: in BOINC Manager, add the project',
	boincURL: boincProject,
	boincLink: 'Run AIs@home in BOINC',
};

export const steps = [
	{
		title: 'You ask',
		text: 'In the chat, through the API, or as a coding agent in opencode. Open-weight models and open-source software instead of a company’s closed service.',
	},
	{
		title: 'A volunteer’s GPU answers',
		text: 'A node’s GPU runs the model (currently Qwen3.8 27B) and writes the answer.',
	},
	{
		title: 'The answer comes back',
		text: 'Streamed back the same way. The gateway keeps usage numbers, never the text; only when a safety check stops or flags a node’s answer does it keep a short excerpt of that answer, for 14 days.',
	},
];

export const cards = [
	{
		title: 'Chat',
		href: '/use/chat/',
		text: 'Sign in with GitHub or Google and chat. Free, with a daily limit. Chats are temporary unless you save them.',
	},
	{
		title: 'API and opencode',
		href: '/use/api/',
		text: 'An OpenAI-compatible API with a personal key and a daily limit, for your own tools and coding agents.',
	},
	{
		title: 'The network',
		href: '/network/',
		text: 'Nodes online, the work they did day by day, and the credit volunteers earned.',
	},
];

export const guarantees = [
	{
		title: 'No open ports',
		text: 'The node only connects outward to the gateway. No router changes.',
	},
	{
		title: 'Sandboxed',
		text: 'The model runs as its own unprivileged user: no access to /home, a read-only system, no core dumps, no swap.',
	},
	{
		title: 'Users stay anonymous',
		text: 'Your node never learns who sent a request: no name, no email, no account id.',
	},
	{
		title: 'Open source',
		text: 'The node, the gateway and the installer are on GitHub under Apache-2.0; releases are built from the tagged source by GitHub Actions.',
	},
];
