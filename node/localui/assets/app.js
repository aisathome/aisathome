// Local node UI: polls /api/status and drives the controls. Data from the agent (and from the
// gateway, such as close reasons in events) is only ever set as text, never as HTML.
'use strict';
(() => {
	const $ = (id) => document.getElementById(id);
	const el = (tag, cls, text) => {
		const e = document.createElement(tag);
		if (cls) e.className = cls;
		if (text !== undefined) e.textContent = text;
		return e;
	};
	const num = new Intl.NumberFormat();
	const compact = new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 });
	const big = (n) => (n >= 100000 ? compact.format(n) : num.format(n));
	const dur = (ms) => {
		if (ms > 0 && ms < 1000) return '<1s'; // served, but less than a second in total
		const s = Math.floor(ms / 1000);
		if (s < 60) return `${s}s`;
		if (s < 3600) return `${Math.floor(s / 60)}m`;
		if (s < 172800) return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
		return `${Math.floor(s / 86400)}d`;
	};
	const words = { serving: 'Serving', connected: 'Connected', paused: 'Paused', disconnected: 'Disconnected', offline: 'No agent' };
	const badKinds = new Set(['disconnected', 'refused', 'rejected', 'engine_unhealthy', 'engine_exited', 'request_failed', 'watchdog']);

	let last = null;
	let timer = null;

	async function api(path, body) {
		const res = await fetch(path, {
			method: body === undefined ? 'GET' : 'POST',
			headers: body === undefined ? { accept: 'application/json' } : { 'content-type': 'application/json' },
			body: body === undefined ? undefined : JSON.stringify(body),
			credentials: 'same-origin',
			cache: 'no-store',
		});
		let data = {};
		try { data = await res.json(); } catch { /* empty body */ }
		return { ok: res.ok, status: res.status, data };
	}

	function setState(state, line) {
		$('state').dataset.state = state;
		$('state-word').textContent = words[state] || state;
		const sl = $('state-line');
		sl.replaceChildren(...line);
		document.title = `${words[state] || state} · AIs@home node`;
	}

	function stateLine(s) {
		const out = [];
		const add = (t, cls) => out.push(cls ? el('span', cls, t) : document.createTextNode(t));
		if (s.connected) {
			add('Connected to ');
			out.push(el('strong', '', s.gateway || 'the gateway'));
			if (s.connected_since) add(` for ${dur(Date.now() - new Date(s.connected_since).getTime())}`);
			add('. ');
		} else {
			add('Not connected to ', 'bad');
			out.push(el('strong', '', s.gateway || 'the gateway'));
			add('. ');
			if (s.refused) add(`The gateway refused this node agent: ${s.refused}. `, 'bad');
			if (s.rejected) {
				add(`The gateway refused this node: ${s.rejected}. `, 'bad');
				// A revoked or unknown token: link the node again (Windows: the setup page; Linux: the command).
				add(s.setup ? 'Link it to your account again on the setup page. ' : 'Link it to your account again: sudo aisathome-node link. ', 'bad');
			}
		}
		if (s.paused) add(s.slots_in_use > 0 ? `Paused: finishing ${s.slots_in_use} request(s), taking no new ones. ` : 'Paused: taking no new requests. ');
		const ep = s.engine_process;
		if (s.engine === 'stopped' || (ep && ep.state === 'stopped')) add('Engine stopped: the GPU is free. ');
		else if (ep && ep.state === 'restarting') add(`The engine ended (${ep.last_exit || 'no reason'}); it starts again shortly. `, 'bad');
		else if (s.engine === 'unhealthy') add(ep && ep.state === 'running' ? 'The engine is loading the model or does not answer yet. ' : 'The engine does not answer its health check. ', 'bad');
		else if (s.engine === 'healthy') add('Engine healthy.');
		return out;
	}

	function counts(target, c) {
		const items = [
			['Requests', big(c.requests)],
			['Tokens in', big(c.prompt_tokens)],
			['Tokens out', big(c.completion_tokens)],
			['Time serving', dur(c.busy_ms)],
		];
		if (c.failed > 0) items.push(['Failed', big(c.failed)]);
		$(target).replaceChildren(...items.map(([k, v]) => {
			const d = el('div');
			d.append(el('dt', '', k), el('dd', '', v));
			return d;
		}));
	}

	function gpus(g) {
		const box = $('gpus');
		box.replaceChildren(...(g.gpus || []).map((x) => {
			const d = el('div', 'gpu');
			d.append(el('p', 'name', x.name));
			if (x.mem_used_mib != null && x.mem_total_mib != null && x.mem_total_mib > 0) {
				const bar = el('div', 'bar');
				const fill = el('span');
				fill.style.width = `${Math.min(100, (100 * x.mem_used_mib) / x.mem_total_mib).toFixed(1)}%`;
				bar.append(fill);
				d.append(bar);
			}
			const facts = el('p', 'facts');
			const fact = (v, unit, cls) => {
				const s = el('span', cls || '');
				s.append(el('b', '', v), document.createTextNode(unit));
				facts.append(s);
			};
			if (x.mem_used_mib != null && x.mem_total_mib != null) fact((x.mem_used_mib / 1024).toFixed(1), ` of ${(x.mem_total_mib / 1024).toFixed(1)} GiB`);
			if (x.temp_c != null) fact(x.temp_c.toFixed(0), ' °C', x.temp_c >= 83 ? 'hot' : '');
			if (x.util_pct != null) fact(x.util_pct.toFixed(0), '% busy');
			if (x.power_w != null) fact(x.power_w.toFixed(0), x.power_limit_w != null ? ` of ${x.power_limit_w.toFixed(0)} W` : ' W');
			d.append(facts);
			return d;
		}));
		$('gpu-note').textContent = g.note || '';
	}

	function events(list) {
		const ol = $('events');
		if (!list || list.length === 0) {
			ol.replaceChildren(el('li', 'empty', 'Nothing yet.'));
			return;
		}
		ol.replaceChildren(...list.slice(0, 25).map((e) => {
			const li = el('li');
			const t = new Date(e.time);
			const tm = el('time', '', t.toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false }));
			tm.dateTime = t.toISOString();
			const body = el('span');
			body.append(el('span', badKinds.has(e.kind) ? 'kind bad' : 'kind', e.kind.replace(/_/g, ' ')));
			if (e.text) body.append(document.createTextNode(': '), el('span', 'text', e.text));
			if (e.count > 1) body.append(el('span', 'count', `×${e.count}`));
			li.append(tm, body);
			return li;
		}));
	}

	function controls(s) {
		const c = s.controls;
		$('controls-off').hidden = c.enabled;
		$('controls-off').textContent = c.note || '';
		$('login').hidden = !c.enabled || c.signed_in;
		$('unlocked').hidden = !c.enabled || !c.signed_in;
		const p = $('pause');
		p.textContent = s.paused ? 'Resume' : 'Pause';
		p.dataset.action = s.paused ? 'resume' : 'pause';
		$('restart').hidden = !s.can_restart;
		if (!s.can_restart) showCommand(c.restart_command);
		if (c.password_hint) $('pw-hint').textContent = c.password_hint;
		const ep = s.engine_process;
		const eng = !!c.engine_control && !!ep;
		const stopped = eng && (ep.state === 'stopped' || s.engine === 'stopped');
		$('engine-toggle').hidden = !eng;
		$('engine-toggle').textContent = stopped ? 'Start engine' : 'Stop engine';
		$('engine-toggle').dataset.action = stopped ? 'start-engine' : 'stop-engine';
		$('help-linux').hidden = eng;
		// Linux: stop the node and uninstall it through the installer's root control unit when the agent
		// can ask for it (can_control); otherwise the buttons answer with the command to run.
		const nodeCtl = !eng && !!c.stop_command;
		$('node-ctl').hidden = !nodeCtl;
		if (!nodeCtl) $('uninstall-confirm').hidden = true;
		if (c.start_command) { $('start-cmd-text').textContent = c.start_command; $('start-cmd-help').textContent = c.start_command; }
		if (c.uninstall_command) $('uninstall-cmd-help').textContent = c.uninstall_command;
		$('help-engine').hidden = !eng;
		$('setup-link').hidden = !s.setup;
	}

	// A node without an account: what the gateway says of it (admitted by the model check, still being
	// checked, held). Text only.
	const anonWords = {
		checking: 'Being checked: the gateway sends a few test prompts first.',
		admitted: 'Admitted: the model check passed, and this node gets science work.',
		held: 'Held: it gets no work.',
		offline: 'Not connected to the gateway.',
		no_check: 'The gateway cannot check this node\'s model, so it gets no work.',
	};
	function anon(a, s) {
		$('anon').hidden = !a;
		if (!a) return;
		let t;
		if (!s.connected) t = anonWords.offline; // the agent's own view first: the gateway's may lag it
		else if (!a.state || a.state === 'offline') t = 'Connected; asking the gateway about this node…';
		else if (a.state === 'held') t = a.message || anonWords.held; // why, and what to do (the gateway's words)
		else t = anonWords[a.state] || a.message || a.state;
		if (s.connected && a.state === 'checking' && a.checks_needed) t += ` ${a.checks_passed} of ${a.checks_needed} checks passed.`;
		$('anon-state').textContent = t;
		$('anon-link-cmd').textContent = s.setup ? 'the setup page: Link to my account' : 'sudo aisathome-node link';
	}

	// A newer release: what is out, its notes, and how to update (Linux: the one-line install, to copy into a
	// terminal; Windows: the installer's download page). Links only to the project's own pages.
	function release(r) {
		const show = !!r && r.available;
		$('update-panel').hidden = !show;
		if (!show) return;
		$('update-text').textContent = `${r.latest} is out (you run ${r.current}).`;
		const win = r.platform === 'windows';
		const cmd = typeof r.command === 'string' ? r.command : ''; // none on Windows
		$('update-cmd').hidden = !cmd;
		$('update-cmd-note').hidden = !cmd;
		if (cmd) $('update-cmd-text').textContent = cmd;
		const link = $('update-link');
		const docs = typeof r.docs_url === 'string' && r.docs_url.startsWith('https://aisathome.org/') ? r.docs_url : '';
		link.hidden = !docs;
		if (docs) link.href = docs;
		link.textContent = win ? 'Download the new installer' : 'How to update';
		const notes = $('update-notes');
		const url = typeof r.url === 'string' && r.url.startsWith('https://github.com/aisathome/aisathome/releases/') ? r.url : '';
		notes.hidden = !url;
		if (url) notes.href = url;
	}

	// Automatic updates (the updater's status file, node/updater): on or off, what it plans, the last
	// update's outcome. Text only.
	const str = (v) => (typeof v === 'string' ? v : '');
	const when = (t) => {
		const d = new Date(t);
		return Number.isNaN(d.getTime()) ? '' : d.toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' });
	};
	function autoUpdate(u) {
		const p = $('auto-update');
		p.hidden = !u;
		if (!u) return;
		let t;
		if (str(u.busy)) t = `Updating: ${str(u.busy)}.`;
		else if (!u.enabled) t = `Automatic updates are off${str(u.off) ? `: ${str(u.off)}` : ''}.`;
		else if (u.scheduled && str(u.scheduled.version)) t = `Automatic updates are on: ${str(u.scheduled.version)} installs by itself at about ${when(u.scheduled.at)}.`;
		else if (str(u.waiting)) t = `Automatic updates are on; not installed by itself: ${str(u.waiting)}.`;
		else t = 'Automatic updates are on.';
		const l = u.last;
		if (l && str(l.to)) {
			t += l.ok ? ` Last update: ${str(l.to)}, ${when(l.at)}.` : ` The update to ${str(l.to)} failed: ${str(l.text)}.`;
		}
		p.textContent = t;
	}

	function showCommand(cmd, label) {
		$('restart-cmd-label').textContent = label || 'Restart the engine yourself:';
		$('restart-cmd-text').textContent = cmd;
		$('restart-cmd').hidden = false;
	}

	function render(s) {
		last = s;
		setState(s.state, stateLine(s));
		$('node-id').textContent = s.node_id || 'node';
		$('agent-version').textContent = s.agent ? `${s.agent}${s.protocol ? ` · protocol ${s.protocol}` : ''}` : '';
		if (s.account_url) $('account').href = s.account_url;
		$('slots-used').textContent = s.slots_in_use;
		$('slots-total').textContent = s.slots_total;
		$('slots-bar').style.width = s.slots_total > 0 ? `${(100 * s.slots_in_use) / s.slots_total}%` : '0';
		$('slots-note').textContent = s.paused ? 'Paused: no new requests.' : s.updating ? 'Paused for an update: no new requests.' : '';
		$('models').replaceChildren(...(s.models || []).map((m) => {
			const li = el('li');
			li.append(el('span', 'name', m.name), document.createTextNode(
				`${m.slots} slot${m.slots === 1 ? '' : 's'}${m.ctx ? ` × ${num.format(m.ctx)} tokens` : ''}${m.roles && m.roles.length ? ` · ${m.roles.join(', ')}` : ''}`));
			return li;
		}));
		$('preset').textContent = s.preset ? `Preset: ${s.preset}` : '';
		gpus(s.gpu || {});
		counts('today', s.today);
		counts('total', s.total);
		events(s.events);
		controls(s);
		anon(s.anonymous, s);
		release(s.release);
		autoUpdate(s.updates);
	}

	async function refresh() {
		clearTimeout(timer);
		try {
			const r = await api('/api/status');
			if (!r.ok) throw new Error(`HTTP ${r.status}`);
			render(r.data);
		} catch {
			const cmd = last && last.controls && last.controls.status_command ? last.controls.status_command : 'systemctl status aisathome-node';
			setState('offline', [el('span', 'bad', 'The node agent does not answer. '),
				document.createTextNode(`It may be restarting; this page keeps trying. Check: ${cmd}`)]);
		}
		timer = setTimeout(refresh, document.visibilityState === 'visible' ? 2000 : 15000);
	}

	function message(id, text, bad) {
		const m = $(id);
		m.textContent = text;
		m.classList.toggle('bad', !!bad);
	}

	$('login').addEventListener('submit', async (ev) => {
		ev.preventDefault();
		const pw = $('password').value;
		const r = await api('/api/login', { password: pw });
		if (r.ok) {
			$('password').value = '';
			message('login-msg', '');
		} else {
			message('login-msg', r.data.error || `Failed (HTTP ${r.status})`, true);
		}
		refresh();
	});

	$('pause').addEventListener('click', async (ev) => {
		const b = ev.currentTarget;
		const action = b.dataset.action || 'pause';
		b.disabled = true;
		const r = await api(`/api/${action}`, {});
		b.disabled = false;
		message('control-msg', r.ok ? (action === 'pause' ? 'Paused. Requests in flight finish.' : 'Resumed.') : (r.data.error || `Failed (HTTP ${r.status})`), !r.ok);
		refresh();
	});

	$('restart').addEventListener('click', async (ev) => {
		if (last && last.slots_in_use > 0 && !window.confirm(`${last.slots_in_use} request(s) are in flight and will fail. Restart the engine anyway?`)) return;
		if (!(last && last.slots_in_use > 0) && !window.confirm('Restart llama-server? The node is away until the model is loaded again.')) return;
		const b = ev.currentTarget;
		b.disabled = true;
		const r = await api('/api/restart-engine', {});
		b.disabled = false;
		if (r.data.command) showCommand(r.data.command);
		message('control-msg', r.ok ? r.data.message : (r.data.error || `Failed (HTTP ${r.status})`), !r.ok);
		refresh();
	});

	$('engine-toggle').addEventListener('click', async (ev) => {
		const b = ev.currentTarget;
		const action = b.dataset.action || 'stop-engine';
		if (action === 'stop-engine' && !window.confirm(last && last.slots_in_use > 0
			? `${last.slots_in_use} request(s) are in flight and will fail. Stop the engine and free the GPU?`
			: 'Stop the engine and free the GPU? The node leaves the network until you start it again.')) return;
		b.disabled = true;
		const r = await api(`/api/${action}`, {});
		b.disabled = false;
		message('control-msg', r.ok ? r.data.message : (r.data.error || `Failed (HTTP ${r.status})`), !r.ok);
		refresh();
	});

	// A node action (stop, uninstall): the node and this page go away when it works.
	async function nodeAction(path, body) {
		const r = await api(path, body);
		if (r.data.command) showCommand(r.data.command, 'Run this yourself:');
		message('control-msg', r.ok ? r.data.message : (r.data.error || `Failed (HTTP ${r.status})`), !r.ok);
		if (r.ok && path === '/api/stop-node') $('start-cmd').hidden = false;
		return r.ok;
	}

	$('stop-node').addEventListener('click', async (ev) => {
		if (!window.confirm(last && last.slots_in_use > 0
			? `${last.slots_in_use} request(s) are in flight and will fail. Stop the node and free the GPU? This page goes away until you start it again.`
			: 'Stop the node and free the GPU? This page goes away until you start it again.')) return;
		const b = ev.currentTarget;
		b.disabled = true;
		await nodeAction('/api/stop-node', {});
		b.disabled = false;
	});

	$('uninstall').addEventListener('click', () => {
		$('uninstall-purge').checked = false;
		$('uninstall-confirm').hidden = false;
	});
	$('uninstall-cancel').addEventListener('click', () => { $('uninstall-confirm').hidden = true; });
	$('uninstall-go').addEventListener('click', async (ev) => {
		const b = ev.currentTarget;
		b.disabled = true;
		if (await nodeAction('/api/uninstall', { confirm: 'uninstall', purge: $('uninstall-purge').checked })) $('uninstall-confirm').hidden = true;
		b.disabled = false;
	});

	$('logout').addEventListener('click', async () => {
		await api('/api/logout', {});
		message('control-msg', '');
		refresh();
	});

	$('update-copy').addEventListener('click', async () => {
		try {
			await navigator.clipboard.writeText($('update-cmd-text').textContent);
			$('update-copy').textContent = 'Copied';
		} catch {
			$('update-copy').textContent = 'Select and copy';
		}
	});

	$('copy').addEventListener('click', async () => {
		try {
			await navigator.clipboard.writeText($('restart-cmd-text').textContent);
			$('copy').textContent = 'Copied';
		} catch {
			$('copy').textContent = 'Select and copy';
		}
	});

	document.addEventListener('visibilitychange', () => document.visibilityState === 'visible' && refresh());
	refresh();
})();
