// Copy for the home page (src/pages/index.astro). The installer's command, version and sizes come from
// node-release.ts (components/NodeStart.astro), so a release changes them in one place.
import { accountURL, chatURL } from './site';

// The BOINC project, as BOINC Manager's "Add project" takes it. Its message boards stay on the BOINC site.
const boincProject = 'https://boinc.aisathome.org/aisathome/';

export const links = {
	chat: chatURL,
	account: accountURL,
	node: '/node/',
	nodeAnchor: '#run-a-node',
	// The table of cards on /node/: which cards work, with which software.
	nodeNeeds: '/node/#what-you-need',
	scienceAnchor: '#science',
	useAnchor: '#use',
	api: '/use/api/',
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
	pill: 'Volunteer computing · Non-commercial · Open source',
	// The page's name for Starlight; the headline itself is in index.astro.
	title: 'Volunteers’ GPUs prove theorems',
	lead:
		'AIs@home runs an open-weight AI model on GPUs that people lend from home. Most of the work is science: the model writes proofs of results from research papers, and a machine checks every one.',
};

// "Contribute your GPU": the section's heading and intro. The two cards (the BOINC project, our installer) are
// components/NodeChoice.astro, shared with /node/, which reads the project's URL from here.
export const nodeBlock = {
	title: 'Contribute your GPU',
	intro: 'Two ways in, the same work: the BOINC project, or our own installer. A node is any computer whose GPU serves the network.',
	// The BOINC project's URL, as BOINC Manager takes it.
	boincURL: boincProject,
};

// Three short points under the two cards. The detail is on /node/ and /node/boinc/.
export const guarantees = [
	{
		title: 'No open ports',
		text: 'Your computer only connects outward. No router changes.',
	},
	{
		title: 'Sandboxed',
		text: 'On Linux, a node from our installer runs the model as its own unprivileged user.',
	},
	{
		title: 'Science unless you choose more',
		text: 'In BOINC, tasks answer people’s chats only if you switch that on. A node from our installer does science only until you link it to an account.',
	},
];

// "Use the model": the chat and the API in a few lines, and what to know before typing.
export const use = {
	title: 'Use the model',
	text: 'The same volunteers’ GPUs also answer people. Sign in with GitHub or Google and chat, or call the OpenAI-compatible API from your own tools. Free, with a daily limit; there is a waitlist when it is full.',
	privacyTitle: 'Hardened, not confidential',
	privacyText:
		'The volunteer whose GPU answers you can technically read the conversation. The gateway keeps usage numbers, never the text; only when a safety check stops or flags a node’s answer does it keep a short excerpt of that answer, for 14 days.',
	privacyLink: 'How your data is handled',
};
