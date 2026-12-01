// flowspace dashboard — lightweight SPA for workspace/session/file/task management.
(function() {
  'use strict';

  const api = '';
  let currentWs = null;
  let currentSession = null;
  let eventSource = null;

  async function json(method, url, body) {
    const opts = { method, headers: {} };
    if (body !== undefined) {
      opts.headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
    }
    const res = await fetch(api + url, opts);
    if (res.status === 204) return null;
    const text = await res.text();
    return text ? JSON.parse(text) : null;
  }

  // ---- Identity ----
  async function loadIdentity() {
    const me = await json('GET', '/v1/me');
    document.getElementById('owner-badge').textContent = 'owner: ' + me.ownerId;
  }

  // ---- Workspaces ----
  async function loadWorkspaces() {
    const data = await json('GET', '/v1/workspaces?limit=100');
    const list = document.getElementById('ws-list');
    list.innerHTML = '';
    (data.workspaces || []).forEach(ws => {
      const li = document.createElement('li');
      li.textContent = ws.name;
      li.dataset.id = ws.id;
      if (currentWs === ws.id) li.classList.add('active');
      li.onclick = () => selectWorkspace(ws.id);
      list.appendChild(li);
    });
  }

  async function selectWorkspace(id) {
    currentWs = id;
    currentSession = null;
    document.getElementById('empty-state').classList.add('hidden');
    document.getElementById('ws-detail').classList.remove('hidden');
    document.getElementById('chat-box').classList.add('hidden');
    loadWorkspaces();
    loadSessions();
    loadFiles();
    loadTasks();
  }

  document.getElementById('new-ws-btn').onclick = async () => {
    const name = prompt('Workspace name:');
    if (!name) return;
    await json('POST', '/v1/workspaces', { name });
    loadWorkspaces();
  };

  // ---- Sessions ----
  async function loadSessions() {
    if (!currentWs) return;
    const data = await json('GET', '/v1/workspaces/' + currentWs + '/sessions');
    const list = document.getElementById('session-list');
    list.innerHTML = '';
    (data.sessions || []).forEach(s => {
      const li = document.createElement('li');
      li.innerHTML = `<span>${s.name || s.id}</span> <span class="status-pill ${s.status}">${s.status}</span>`;
      li.onclick = () => selectSession(s.id);
      list.appendChild(li);
    });
  }

  async function selectSession(id) {
    currentSession = id;
    document.getElementById('chat-box').classList.remove('hidden');
    if (eventSource) eventSource.close();
    await loadMessages();
    connectEvents();
  }

  document.getElementById('new-session-btn').onclick = async () => {
    if (!currentWs) return;
    const name = prompt('Session name (optional):') || '';
    await json('POST', '/v1/workspaces/' + currentWs + '/sessions', { name });
    loadSessions();
  };

  async function loadMessages() {
    if (!currentWs || !currentSession) return;
    const data = await json('GET', '/v1/workspaces/' + currentWs + '/sessions/' + currentSession + '/messages');
    const log = document.getElementById('chat-log');
    log.innerHTML = '';
    (data.messages || []).forEach(m => {
      const div = document.createElement('div');
      div.className = 'msg ' + m.role;
      div.innerHTML = `<span class="role">${m.role}:</span> ${escapeHtml(m.content)}`;
      log.appendChild(div);
    });
    log.scrollTop = log.scrollHeight;
  }

  function connectEvents() {
    if (!currentWs || !currentSession) return;
    eventSource = new EventSource('/v1/workspaces/' + currentWs + '/sessions/' + currentSession + '/events');
    const log = document.getElementById('chat-log');
    eventSource.addEventListener('delta', e => appendDelta(e.data));
    eventSource.addEventListener('complete', e => {
      appendDelta('\n');
      loadMessages();
    });
    eventSource.addEventListener('error', e => {
      loadMessages();
    });
  }

  let pendingDelta = '';
  function appendDelta(data) {
    const log = document.getElementById('chat-log');
    let div = log.querySelector('.msg.streaming');
    if (!div) {
      div = document.createElement('div');
      div.className = 'msg assistant streaming';
      div.innerHTML = '<span class="role">assistant:</span> ';
      log.appendChild(div);
    }
    pendingDelta += data;
    div.innerHTML = '<span class="role">assistant:</span> ' + escapeHtml(pendingDelta);
    log.scrollTop = log.scrollHeight;
  }

  document.getElementById('prompt-send').onclick = async () => {
    if (!currentWs || !currentSession) return;
    const input = document.getElementById('prompt-input');
    const msg = input.value.trim();
    if (!msg) return;
    input.value = '';
    pendingDelta = '';
    await json('POST', '/v1/workspaces/' + currentWs + '/sessions/' + currentSession + '/prompt', { message: msg });
  };

  document.getElementById('prompt-input').addEventListener('keydown', e => {
    if (e.key === 'Enter') document.getElementById('prompt-send').click();
  });

  // ---- Files ----
  async function loadFiles() {
    if (!currentWs) return;
    const data = await json('GET', '/v1/workspaces/' + currentWs + '/files');
    const list = document.getElementById('file-list');
    list.innerHTML = '';
    (data.entries || []).forEach(f => {
      const li = document.createElement('li');
      li.innerHTML = `<span>${f.type === 'directory' ? '📁' : '📄'} ${f.path}</span>${f.size ? '<span class="badge">' + f.size + 'B</span>' : ''}`;
      list.appendChild(li);
    });
  }

  document.getElementById('upload-btn').onclick = async () => {
    if (!currentWs) return;
    const path = document.getElementById('file-path').value.trim();
    if (!path) return;
    const input = document.createElement('input');
    input.type = 'file';
    input.onchange = async () => {
      const file = input.files[0];
      const res = await fetch('/v1/workspaces/' + currentWs + '/files/content?path=' + encodeURIComponent(path), {
        method: 'PUT',
        body: file,
      });
      if (res.ok) loadFiles();
    };
    input.click();
  };

  document.getElementById('mkdir-btn').onclick = async () => {
    if (!currentWs) return;
    const path = document.getElementById('file-path').value.trim();
    if (!path) return;
    await json('POST', '/v1/workspaces/' + currentWs + '/files/mkdir', { path });
    loadFiles();
  };

  document.getElementById('refresh-files-btn').onclick = () => loadFiles();

  // ---- Tasks ----
  async function loadTasks() {
    if (!currentWs) return;
    const data = await json('GET', '/v1/workspaces/' + currentWs + '/tasks');
    const list = document.getElementById('task-list');
    list.innerHTML = '';
    (data.tasks || []).forEach(t => {
      const li = document.createElement('li');
      li.innerHTML = `<span>${t.actionLabel}</span> <span class="status-pill ${t.status}">${t.status}</span>`;
      list.appendChild(li);
    });
  }

  document.getElementById('create-task-btn').onclick = async () => {
    if (!currentWs) return;
    const label = document.getElementById('task-label').value.trim();
    if (!label) return;
    document.getElementById('task-label').value = '';
    await json('POST', '/v1/workspaces/' + currentWs + '/tasks', { actionLabel: label });
    loadTasks();
  };

  document.getElementById('task-label').addEventListener('keydown', e => {
    if (e.key === 'Enter') document.getElementById('create-task-btn').click();
  });

  // ---- Tabs ----
  document.querySelectorAll('.tab').forEach(tab => {
    tab.onclick = () => {
      document.querySelectorAll('.tab').forEach(t => t.classList.remove('active'));
      document.querySelectorAll('.tab-panel').forEach(p => p.classList.add('hidden'));
      tab.classList.add('active');
      document.getElementById('tab-' + tab.dataset.tab).classList.remove('hidden');
    };
  });

  function escapeHtml(s) {
    const d = document.createElement('div');
    d.textContent = s;
    return d.innerHTML;
  }

  // ---- Init ----
  loadIdentity();
  loadWorkspaces();
})();
