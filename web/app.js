const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => [...root.querySelectorAll(sel)];

const state = {
	targets: [],
	selected: null,
	editing: null,
	jobTimer: null,
	modalTestVisible: false,
};

async function api(path, options = {}) {
	const response = await fetch(path, {
		headers: { 'Content-Type': 'application/json' },
		...options,
	});
	if (!response.ok) {
		const text = await response.text();
		throw new Error(text || `HTTP ${response.status}`);
	}
	const type = response.headers.get('content-type') || '';
	if (type.includes('application/json')) return response.json();
	return response.text();
}

function toast(message, kind = '') {
	const el = $('#toast');
	el.textContent = message;
	el.className = 'toast' + (kind ? ' ' + kind : '');
	clearTimeout(toast.timer);
	toast.timer = setTimeout(() => el.classList.add('hidden'), 4500);
}

function esc(text) {
	return String(text).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
}

/* ---------------- targets ---------------- */

async function loadTargets() {
	try {
		state.targets = await api('/api/targets');
	} catch (e) {
		toast('Failed to load targets: ' + e.message, 'error');
		state.targets = [];
	}
	renderTargets();
	if (!state.selected && state.targets.length) {
		selectTarget(state.targets[0]);
	}
}

function renderTargets() {
	const list = $('#targetList');
	if (!state.targets.length) {
		list.innerHTML = '<div class="target-empty">No targets yet.<br/>Add the vulnbox over SSH (or a local shell) to start deploying.</div>';
		return;
	}
	list.innerHTML = state.targets.map(t => {
		const where = t.mode === 'local' ? 'local shell' : `${t.user || 'root'}@${t.host || '?'}:${t.port || 22}`;
		const active = state.selected && state.selected.id === t.id ? ' active' : '';
		return `<div class="target${active}" data-id="${esc(t.id)}">
			<div class="target-row">
				<span class="target-name">${esc(t.name || t.host || 'target')}</span>
				<span class="target-mode">${t.mode === 'local' ? 'LOCAL' : 'SSH'}</span>
				<span class="target-edit icon-btn" data-edit="${esc(t.id)}" title="Edit"><svg class="icon"><use href="#i-more"/></svg></span>
			</div>
			<div class="target-meta">${esc(where)}</div>
		</div>`;
	}).join('');

	$$('.target', list).forEach(el => {
		el.addEventListener('click', ev => {
			if (ev.target.dataset.edit) return;
			const target = state.targets.find(t => t.id === el.dataset.id);
			if (target) selectTarget(target);
		});
	});
	$$('.target-edit', list).forEach(el => {
		el.addEventListener('click', ev => {
			ev.stopPropagation();
			const target = state.targets.find(t => t.id === el.dataset.edit);
			if (target) openTargetModal(target);
		});
	});
}

function selectTarget(target) {
	state.selected = target;
	$$('.target').forEach(el => el.classList.toggle('active', el.dataset.id === target.id));
	const where = target.mode === 'local' ? 'local shell' : `${target.user || 'root'}@${target.host}:${target.port || 22}`;
	$('#pageSub').textContent = `${target.name || 'target'} · ${where}`;
}

/* ---------------- target modal ---------------- */

function openTargetModal(target = null) {
	state.editing = target;
	$('#modalTitle').textContent = target ? 'Edit target' : 'New target';
	$('#tName').value = target?.name || '';
	$('#tMode').value = target?.mode || 'ssh';
	$('#tHost').value = target?.host || '';
	$('#tPort').value = target?.port || 22;
	$('#tUser').value = target?.user || 'root';
	$('#tPassword').value = '';
	$('#tKey').value = target?.keyPath || '';
	$('#tSudo').checked = target?.useSudo ?? true;
	$('#deleteTarget').style.display = target ? '' : 'none';
	$('#testTarget').style.display = target ? '' : 'none';
	toggleSshFields();
	$('#targetModal').classList.remove('hidden');
	setTimeout(() => $('#tName').focus(), 30);
}

function toggleSshFields() {
	const local = $('#tMode').value === 'local';
	$$('.ssh-only').forEach(el => el.classList.toggle('hidden', local));
}

async function saveTarget() {
	const target = {
		id: state.editing?.id || '',
		name: $('#tName').value.trim(),
		mode: $('#tMode').value,
		host: $('#tHost').value.trim(),
		port: parseInt($('#tPort').value, 10) || 22,
		user: $('#tUser').value.trim(),
		password: $('#tPassword').value,
		keyPath: $('#tKey').value.trim(),
		useSudo: $('#tSudo').checked,
	};
	if (!target.name) return toast('Give the target a name', 'error');
	if (target.mode === 'ssh' && (!target.host || !target.user)) return toast('Host and user are required for SSH', 'error');
	try {
		const saved = await api('/api/targets', { method: 'POST', body: JSON.stringify(target) });
		$('#targetModal').classList.add('hidden');
		await loadTargets();
		const fresh = state.targets.find(t => t.id === saved.id);
		if (fresh) selectTarget(fresh);
		toast('Target saved');
	} catch (e) {
		toast('Save failed: ' + e.message, 'error');
	}
}

async function deleteTarget() {
	if (!state.editing) return;
	if (!confirm(`Delete target "${state.editing.name}"?`)) return;
	try {
		await api('/api/targets/' + state.editing.id, { method: 'DELETE' });
		$('#targetModal').classList.add('hidden');
		state.selected = null;
		$('#pageSub').textContent = 'select a target on the left';
		await loadTargets();
		toast('Target deleted');
	} catch (e) {
		toast('Delete failed: ' + e.message, 'error');
	}
}

/* ---------------- jobs ---------------- */

function setConsoleStatus(text) {
	$('#consoleStatus').textContent = text;
}

function appendConsole(lines) {
	const log = $('#consoleLog');
	const shouldScroll = log.scrollHeight - log.scrollTop - log.clientHeight < 80;
	log.textContent = lines.join('\n');
	if (shouldScroll) log.scrollTop = log.scrollHeight;
}

function switchTab(name) {
	$$('.tab').forEach(t => t.classList.toggle('active', t.dataset.tab === name));
	$$('.tab-panel').forEach(p => p.classList.toggle('hidden', p.id !== 'tab-' + name));
}

async function startJob(path, payload, onDone) {
	if (!state.selected) return toast('Select a target first', 'error');

	let job;
	try {
		job = await api(path, {
			method: 'POST',
			body: JSON.stringify({ ...payload, targetId: state.selected.id }),
		});
	} catch (e) {
		return toast('Request failed: ' + e.message, 'error');
	}

	switchTab('console');
	$('#consoleLog').textContent = '';
	setConsoleStatus('running…');
	clearInterval(state.jobTimer);

	const poll = async () => {
		try {
			const data = await api('/api/jobs/' + job.job);
			appendConsole(data.lines || []);
			if (data.status === 'running') {
				setConsoleStatus('running…');
				return;
			}
			clearInterval(state.jobTimer);
			setConsoleStatus(data.status === 'done' ? 'done' : 'failed');
			if (data.status === 'failed') {
				toast('Job failed: ' + (data.error || 'unknown error'), 'error');
			} else if (onDone) {
				onDone(data.result);
			}
		} catch (e) {
			clearInterval(state.jobTimer);
			setConsoleStatus('lost connection');
			toast('Job polling failed: ' + e.message, 'error');
		}
	};

	poll();
	state.jobTimer = setInterval(poll, 900);
}

/* ---------------- deploy forms ---------------- */

function selectValue(id) { return $(id).value.trim(); }

function deployPackmate() {
	const login = selectValue('#pmLogin');
	const password = selectValue('#pmPassword');
	const localIp = selectValue('#pmLocalIp');
	if (!login || !password || !localIp) return toast('Login, password and local IP are required', 'error');
	startJob('/api/deploy', {
		tool: 'packmate',
		variant: selectValue('#pmVariant'),
		webPort: parseInt($('#pmPort').value, 10) || 65000,
		localIp,
		interface: selectValue('#pmIface') || 'game',
		login,
		password,
		dir: selectValue('#pmDir'),
		usePrebuilt: $('#pmPrebuilt').checked,
	});
}

function deployFarm() {
	startJob('/api/deploy', {
		tool: 'farm',
		farmPass: selectValue('#farmPass'),
		dir: selectValue('#farmDir'),
	});
}

function deployFoxy() {
	startJob('/api/deploy', {
		tool: 'foxy',
		dir: selectValue('#foxyDir'),
	});
}

/* ---------------- services ---------------- */

function renderServices(services) {
	const box = $('#servicesResult');
	if (!services || !services.length) {
		box.innerHTML = '<div class="muted" style="padding:10px 0">No compose files found in that directory.</div>';
		return;
	}
	const rows = services.map(s => {
		const ports = (s.ports || []).map(p => {
			const kind = p.type === 'web' ? 'web' : (p.type === 'closed' ? 'closed' : 'nonweb');
			const code = p.code && p.code !== 'closed' ? ' · ' + p.code : '';
			return `<span class="port-chip ${kind}">:${p.port}${esc(code)}</span>`;
		}).join('') || '<span class="muted">no published ports</span>';
		return `<tr><td>${esc(s.name)}</td><td class="mono">${esc(s.compose)}</td><td>${ports}</td></tr>`;
	}).join('');
	box.innerHTML = `<table><thead><tr><th>Service</th><th>Compose</th><th>Ports</th></tr></thead><tbody>${rows}</tbody></table>`;
}

function scanServices() {
	const dir = selectValue('#svcDir') || '/opt';
	startJob('/api/services/scan', { dir }, result => {
		renderServices(result);
		switchTab('services');
		toast('Scan complete');
	});
}

function archiveServices() {
	const dir = selectValue('#svcDir') || '/opt';
	startJob('/api/services/archive', { dir }, result => {
		if (result && result.url) {
			$('#servicesResult').innerHTML =
				`<div style="padding:6px 0">Archive ready: <a class="download-link" href="${esc(result.url)}">${esc(result.download)}</a></div>`;
			switchTab('services');
			toast('Archive downloaded to witchmail');
		}
	});
}

/* ---------------- wiring ---------------- */

function wire() {
	$('#addTarget').addEventListener('click', () => openTargetModal());
	$('#closeModal').addEventListener('click', () => $('#targetModal').classList.add('hidden'));
	$('#cancelModal').addEventListener('click', () => $('#targetModal').classList.add('hidden'));
	$('#saveTarget').addEventListener('click', saveTarget);
	$('#deleteTarget').addEventListener('click', deleteTarget);
	$('#tMode').addEventListener('change', toggleSshFields);

	$('#testTarget').addEventListener('click', () => {
		if (!state.editing) return;
		$('#targetModal').classList.add('hidden');
		startJob('/api/targets/test/' + state.editing.id, {}, () => toast('Connection check finished'));
	});

	$('#deployPackmate').addEventListener('click', deployPackmate);
	$('#deployFarm').addEventListener('click', deployFarm);
	$('#deployFoxy').addEventListener('click', deployFoxy);
	$('#scanServices').addEventListener('click', scanServices);
	$('#archiveServices').addEventListener('click', archiveServices);
	$('#clearConsole').addEventListener('click', () => {
		$('#consoleLog').textContent = '';
		setConsoleStatus('idle');
	});

	$$('.tab').forEach(tab => tab.addEventListener('click', () => switchTab(tab.dataset.tab)));

	$('#targetModal').addEventListener('click', ev => {
		if (ev.target === $('#targetModal')) $('#targetModal').classList.add('hidden');
	});
	document.addEventListener('keydown', ev => {
		if (ev.key === 'Escape') $('#targetModal').classList.add('hidden');
	});

	$('#svcDir').placeholder = '/opt/services';
}

wire();
loadTargets();
