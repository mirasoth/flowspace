/* ============================================================================
 * flowspace dashboard client — core module (build-less, dependency-free)
 * ============================================================================
 *
 * This file is the FOUNDATION for the workspace-first SPA. It owns:
 *   - API_BASE / request() / typed errors / api convenience methods
 *   - central state, escapeHtml, toast(), dialog (input + confirm)
 *   - identity + health, workspace CRUD (create/rename/delete/select)
 *   - 4-tab switching, event delegation
 *   - refreshActive() dispatcher + documented EXTENSION POINTS
 *
 * DOM CONTRACT (see index.html / style.css produced by the design subtask):
 *   Header : #owner-badge, #health-badge, #active-ws-badge (toggle .is-empty),
 *            #active-ws-name
 *   Aside  : #ws-list, #new-ws-btn, #ws-count, #ws-empty-hint
 *   Main   : #ws-detail (.hidden), #empty-state, .tab[data-tab] x4,
 *            #tab-sessions / #tab-files / #tab-tasks / #tab-memory (.tab-panel)
 *   Shared : #toast-region (.toast + .toast-success/.toast-info/.toast-error,
 *            .toast-out), #input-dialog (+ #input-dialog-form, -title,
 *            -message, -label(.dialog-field, toggle .is-hidden), -input,
 *            -error(.hidden), -close, -cancel, -confirm(.dialog-confirm-danger))
 *   State classes: .hidden, .is-hidden, .is-empty, .active, .list-empty,
 *            .status-pill + .idle/.running/.queued/.completed/.failed/.aborted
 *
 * EXTENSION POINTS for downstream feature subtasks (files / sessions / tasks /
 * memory). These are deliberately registered at runtime so this core never has
 * to reference feature functions that do not exist yet:
 *
 *   App.registerLoader('files',    loadFilesFn)   // async () => void
 *   App.registerLoader('sessions', loadSessionsFn)
 *   App.registerLoader('tasks',    loadTasksFn)
 *   App.registerLoader('memory',   loadMemoryFn)
 *       -> refreshActive() calls every registered loader on workspace change.
 *          Also aliases the function onto App.loadFiles / App.loadSessions / ...
 *
 *   App.reload('files')          // refresh ONE region after a mutation
 *   App.registerReset('sessions', fn)  // teardown/clear hook on context switch
 *   App.onBind('files', fn)      // attach extra delegated event listeners
 *
 *   App.api.get/post/patch/put/del/upload/download  (paths are relative to
 *          API_BASE, i.e. do NOT include the /v1 prefix)
 *   App.request(path, { silent:true })  // silent suppresses the auto-toast
 *   App.state, App.escapeHtml, App.toast, App.dialog.prompt/confirm,
 *   App.renderStatusPill, App.query, App.wsUrl, App.closeEventSource,
 *   App.refreshActive, App.activateTab, App.selectWorkspace, App.loadWorkspaces
 *
 * NOTE: request() reports non-2xx / network failures to #toast-region and
 * rethrows a typed error. Callers should catch to update UI but need NOT
 * re-toast the failure. For expected non-2xx (e.g. memory 503) pass
 * { silent:true } and inspect err.status (ApiError) to render a custom state.
 * ==========================================================================*/
(function () {
  'use strict';

  // Single module-scope namespace. Feature subtasks extend this object.
  const App = {};
  window.App = App;

  // --------------------------------------------------------------------------
  // Config — API_BASE derived from <body data-api-base>, default '/v1'
  // --------------------------------------------------------------------------
  const rawBase = (document.body && document.body.getAttribute('data-api-base')) || '';
  const API_BASE = (rawBase.trim() || '/v1').replace(/\/+$/, '') || '/v1';
  App.API_BASE = API_BASE;

  // --------------------------------------------------------------------------
  // Typed errors
  // --------------------------------------------------------------------------
  class ApiError extends Error {
    constructor(message, status, code, payload) {
      super(message);
      this.name = 'ApiError';
      this.status = status;
      this.code = code;
      this.payload = payload;
    }
  }
  class NetworkError extends Error {
    constructor(message, cause) {
      super(message);
      this.name = 'NetworkError';
      this.cause = cause;
    }
  }
  App.ApiError = ApiError;
  App.NetworkError = NetworkError;

  // --------------------------------------------------------------------------
  // Central state (single source of truth)
  // --------------------------------------------------------------------------
  const state = {
    workspaces: [],
    activeWorkspaceId: null,
    sessions: [],
    activeSessionId: null,
    files: [],
    activePath: '',
    tasks: [],
    eventSource: null,
  };
  App.state = state;

  // --------------------------------------------------------------------------
  // Small DOM / formatting utilities
  // --------------------------------------------------------------------------
  function el(id) { return document.getElementById(id); }

  function show(id) { const n = el(id); if (n) n.classList.remove('hidden'); }

  function hide(id) { const n = el(id); if (n) n.classList.add('hidden'); }

  function clear(node) { if (node) node.innerHTML = ''; return node; }

  function closestEl(node, selector) {
    while (node && node.nodeType !== 1) node = node.parentNode;
    return node && typeof node.closest === 'function' ? node.closest(selector) : null;
  }

  // Escape ALL dynamic text injected via innerHTML.
  function escapeHtml(value) {
    return String(value == null ? '' : value)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  // Returns a safe status-pill HTML string for the 6 known states.
  function renderStatusPill(status, label) {
    const s = String(status || 'idle').toLowerCase();
    const allowed = ['idle', 'running', 'queued', 'completed', 'failed', 'aborted'];
    const cls = allowed.indexOf(s) !== -1 ? s : 'idle';
    return '<span class="status-pill ' + cls + '">' + escapeHtml(label || s) + '</span>';
  }

  // Build a ?a=b&c=d query string, skipping empty values.
  function query(params) {
    const parts = [];
    Object.keys(params || {}).forEach((k) => {
      const v = params[k];
      if (v === undefined || v === null || v === '') return;
      parts.push(encodeURIComponent(k) + '=' + encodeURIComponent(String(v)));
    });
    return parts.length ? '?' + parts.join('&') : '';
  }

  // Workspace-scoped API path helper (always encodes the id).
  function wsUrl(id, suffix) {
    return '/workspaces/' + encodeURIComponent(id) + (suffix || '');
  }

  // --------------------------------------------------------------------------
  // Toast (#toast-region) + error reporting
  // --------------------------------------------------------------------------
  function toast(message, type, timeout) {
    type = type || 'info';
    const region = el('toast-region');
    if (!region) return null;
    const node = document.createElement('div');
    node.className = 'toast toast-' + type;
    const icon = type === 'success' ? '✓' : (type === 'error' ? '!' : 'ℹ');
    node.innerHTML = '<span class="toast-icon" aria-hidden="true">' + icon +
      '</span><span class="toast-text"></span>';
    node.querySelector('.toast-text').textContent = String(message == null ? '' : message);
    region.appendChild(node);
    let done = false;
    const dismiss = () => {
      if (done) return;
      done = true;
      node.classList.add('toast-out');
      window.setTimeout(() => { if (node.parentNode) node.parentNode.removeChild(node); }, 260);
    };
    node.addEventListener('click', dismiss);
    window.setTimeout(dismiss, timeout || (type === 'error' ? 6000 : 3500));
    return node;
  }

  function reportError(err, context) {
    const message = err && err.message ? err.message : String(err);
    const prefix = context ? context + ': ' : '';
    toast(prefix + message, 'error', 6000);
    if (window.console && console.error) console.error('[flowspace]', err);
    return err;
  }

  // --------------------------------------------------------------------------
  // Dialog helpers — reuse #input-dialog for input + confirmation (no prompt())
  // --------------------------------------------------------------------------
  const D = {
    root: 'input-dialog',
    form: 'input-dialog-form',
    title: 'input-dialog-title',
    message: 'input-dialog-message',
    field: 'input-dialog-label',
    fieldLabel: '.dialog-field-label',
    input: 'input-dialog-input',
    error: 'input-dialog-error',
    confirm: 'input-dialog-confirm',
    cancel: 'input-dialog-cancel',
    close: 'input-dialog-close',
  };

  let dialogResolve = null;
  let dialogAbort = null;

  function closeDialog(result) {
    const root = el(D.root);
    if (dialogAbort) { dialogAbort.abort(); dialogAbort = null; }
    if (root && root.open) { try { root.close(); } catch (_) { /* noop */ } }
    const resolve = dialogResolve;
    dialogResolve = null;
    if (resolve) resolve(result);
  }

  // opts: { title, message, label, value, placeholder, inputType, confirmText,
  //         cancelText, danger, validate(value)->string|null, trim, showField }
  function openDialog(opts) {
    opts = opts || {};
    const showField = opts.showField !== false;
    const root = el(D.root);
    if (!root) return Promise.resolve(null);
    if (dialogResolve) closeDialog(null); // close any prior dialog first

    const form = el(D.form);
    const title = el(D.title);
    const message = el(D.message);
    const field = el(D.field);
    const fieldLabel = field ? field.querySelector(D.fieldLabel) : null;
    const input = el(D.input);
    const error = el(D.error);
    const confirm = el(D.confirm);
    const cancel = el(D.cancel);
    const close = el(D.close);

    if (title) title.textContent = opts.title || (showField ? 'Input' : 'Confirm');
    if (message) message.textContent = opts.message || '';
    if (field) field.classList.toggle('is-hidden', !showField);
    if (fieldLabel) fieldLabel.textContent = opts.label || 'Value';
    if (input) {
      input.value = opts.value != null ? String(opts.value) : '';
      input.placeholder = opts.placeholder || '';
      input.type = opts.inputType || 'text';
      input.required = showField;
    }
    if (error) { error.textContent = ''; error.classList.add('hidden'); }
    if (confirm) {
      confirm.textContent = opts.confirmText || 'Confirm';
      confirm.classList.toggle('dialog-confirm-danger', !!opts.danger);
    }
    if (cancel) cancel.textContent = opts.cancelText || 'Cancel';

    return new Promise((resolve) => {
      dialogResolve = resolve;
      dialogAbort = (typeof AbortController !== 'undefined') ? new AbortController() : null;
      const sig = dialogAbort ? dialogAbort.signal : undefined;

      const onSubmit = (e) => {
        e.preventDefault();
        let value = true;
        if (showField) {
          value = input ? input.value : '';
          if (opts.trim !== false) value = value.trim();
          if (typeof opts.validate === 'function') {
            const problem = opts.validate(value);
            if (problem) {
              if (error) { error.textContent = problem; error.classList.remove('hidden'); }
              if (input) input.focus();
              return;
            }
          }
        }
        closeDialog(value);
      };

      if (form) form.addEventListener('submit', onSubmit, { signal: sig });
      if (cancel) cancel.addEventListener('click', () => closeDialog(null), { signal: sig });
      if (close) close.addEventListener('click', () => closeDialog(null), { signal: sig });
      root.addEventListener('cancel', (e) => { e.preventDefault(); closeDialog(null); }, { signal: sig });
      if (input) input.addEventListener('input', () => {
        if (error) error.classList.add('hidden');
      }, { signal: sig });

      if (typeof root.showModal === 'function') root.showModal();
      else root.setAttribute('open', '');
      window.setTimeout(() => {
        if (showField && input) input.focus();
        else if (confirm) confirm.focus();
      }, 0);
    });
  }

  const dialog = {
    // resolves to a trimmed string, or null when cancelled
    prompt: (opts) => openDialog(Object.assign({ showField: true }, opts)),
    // resolves to true / false
    confirm: async (opts) =>
      (await openDialog(Object.assign({ showField: false, danger: true }, opts))) === true,
    _open: openDialog,
    _close: closeDialog,
  };

  // --------------------------------------------------------------------------
  // request() — validates res.ok, JSON + binary, typed errors, auto-toast
  // --------------------------------------------------------------------------
  function isRawBody(body) {
    if (typeof body === 'string') return true;
    if (typeof FormData !== 'undefined' && body instanceof FormData) return true;
    if (typeof Blob !== 'undefined' && body instanceof Blob) return true;
    if (typeof ArrayBuffer !== 'undefined' && body instanceof ArrayBuffer) return true;
    if (typeof URLSearchParams !== 'undefined' && body instanceof URLSearchParams) return true;
    return false;
  }

  async function request(path, options) {
    options = options || {};
    const method = (options.method || 'GET').toUpperCase();
    const responseType = options.responseType || 'json'; // json | blob | text
    const headers = Object.assign({}, options.headers || {});
    const init = { method: method, headers: headers, signal: options.signal };
    const silent = !!options.silent;
    const context = options.context || '';

    if (options.body !== undefined && options.body !== null) {
      if (options.json !== false && !isRawBody(options.body)) {
        headers['Content-Type'] = 'application/json';
        init.body = JSON.stringify(options.body);
      } else {
        init.body = options.body; // File / Blob / string / FormData (uploads)
      }
    }

    let res;
    try {
      res = await fetch(API_BASE + path, init);
    } catch (cause) {
      const err = new NetworkError('Cannot reach the server', cause);
      if (!silent) reportError(err, context);
      throw err;
    }

    if (!res.ok) {
      let payload = null;
      let message = res.status + ' ' + (res.statusText || 'Request failed');
      try {
        const text = await res.text();
        if (text) {
          try { payload = JSON.parse(text); } catch (_) { payload = text; }
          if (payload && typeof payload === 'object' && payload.message) message = payload.message;
          else if (typeof payload === 'string' && payload.length < 300) message = payload;
        }
      } catch (_) { /* ignore body-read errors */ }
      const err = new ApiError(message, res.status,
        (payload && payload.code) ? payload.code : res.status, payload);
      if (!silent) reportError(err, context);
      throw err;
    }

    if (res.status === 204 || method === 'HEAD') return null;
    if (responseType === 'blob') return await res.blob();
    if (responseType === 'text') return await res.text();
    const text = await res.text();
    if (!text) return null;
    try { return JSON.parse(text); } catch (_) { return text; }
  }

  const api = {
    get: (path, opts) => request(path, Object.assign({}, opts, { method: 'GET' })),
    post: (path, body, opts) => request(path, Object.assign({}, opts, { method: 'POST', body: body })),
    patch: (path, body, opts) => request(path, Object.assign({}, opts, { method: 'PATCH', body: body })),
    put: (path, body, opts) => request(path, Object.assign({}, opts, { method: 'PUT', body: body })),
    del: (path, opts) => request(path, Object.assign({}, opts, { method: 'DELETE' })),
    // raw-body upload (File/Blob) — no JSON encoding
    upload: (path, file, opts) =>
      request(path, Object.assign({}, opts, { method: 'PUT', body: file, json: false })),
    // binary download
    download: (path, opts) =>
      request(path, Object.assign({}, opts, { method: 'GET', responseType: 'blob' })),
  };

  // --------------------------------------------------------------------------
  // EventSource lifecycle (closed on every workspace/context switch)
  // --------------------------------------------------------------------------
  function closeEventSource() {
    if (state.eventSource) {
      try { state.eventSource.close(); } catch (_) { /* noop */ }
      state.eventSource = null;
    }
  }

  // --------------------------------------------------------------------------
  // EXTENSION POINTS — loaders / resetters / binders
  // --------------------------------------------------------------------------
  // Conventional loader keys: 'files', 'sessions', 'tasks', 'memory'.
  // Each loader is async () => void, reads App.state, renders its own region,
  // and is invoked by refreshActive() whenever the active workspace changes.
  const loaders = { files: null, sessions: null, tasks: null, memory: null };
  const resetters = {};
  const binders = {};

  function registerLoader(name, fn) {
    loaders[name] = (typeof fn === 'function') ? fn : null;
    const prop = 'load' + name.charAt(0).toUpperCase() + name.slice(1);
    App[prop] = loaders[name]; // e.g. App.loadFiles
    return loaders[name];
  }

  function registerReset(name, fn) {
    resetters[name] = (typeof fn === 'function') ? fn : null;
    return resetters[name];
  }

  function onBind(name, fn) {
    binders[name] = (typeof fn === 'function') ? fn : null;
    return binders[name];
  }

  // Refresh a single region (use after a mutation).
  async function reload(name) {
    const fn = loaders[name];
    if (typeof fn === 'function') return await fn();
    return undefined;
  }

  // refreshActive() dispatcher — called on select/create/rename/delete of the
  // active workspace. Runs every registered loader sequentially; one failing
  // loader never blocks the others (request() already reports failures).
  async function refreshActive() {
    if (!state.activeWorkspaceId) return;
    const names = Object.keys(loaders);
    for (let i = 0; i < names.length; i++) {
      const fn = loaders[names[i]];
      if (typeof fn !== 'function') continue;
      try {
        await fn();
      } catch (err) {
        if (window.console && console.error) {
          console.error('[flowspace] loader ' + names[i] + ' failed', err);
        }
      }
    }
  }

  // --------------------------------------------------------------------------
  // Render helpers
  // --------------------------------------------------------------------------
  function setActiveWorkspaceBadge(ws) {
    const badge = el('active-ws-badge');
    const nameEl = el('active-ws-name');
    if (!badge || !nameEl) return;
    if (ws) {
      badge.classList.remove('is-empty');
      nameEl.textContent = ws.name || ws.id;
      badge.setAttribute('title', ws.id);
    } else {
      badge.classList.add('is-empty');
      nameEl.textContent = 'none selected';
      badge.removeAttribute('title');
    }
  }

  function setHealth(kind, text) {
    const badge = el('health-badge');
    if (!badge) return;
    badge.className = 'badge status-pill ' + kind;
    badge.textContent = text;
  }

  function renderWorkspaces() {
    const list = el('ws-list');
    if (!list) return;
    const count = el('ws-count');
    const hint = el('ws-empty-hint');
    list.innerHTML = '';
    const items = state.workspaces || [];
    if (!items.length) {
      const empty = document.createElement('li');
      empty.className = 'list-empty';
      empty.textContent = 'No workspaces yet — create one to get started.';
      list.appendChild(empty);
    } else {
      items.forEach((ws) => {
        const id = ws.id;
        const name = ws.name || ws.id;
        const li = document.createElement('li');
        li.dataset.id = id;
        li.setAttribute('tabindex', '0');
        if (id === state.activeWorkspaceId) li.classList.add('active');
        li.innerHTML =
          '<span class="ws-item">' +
            '<span class="ws-item-icon" aria-hidden="true">🍋</span>' +
            '<span class="ws-item-name">' + escapeHtml(name) + '</span>' +
          '</span>' +
          '<span class="ws-actions">' +
            '<button class="btn ws-action-btn ws-rename" type="button" data-action="rename" aria-label="Rename workspace" title="Rename">✎</button>' +
            '<button class="btn ws-action-btn ws-delete" type="button" data-action="delete" aria-label="Delete workspace" title="Delete">🗑</button>' +
          '</span>';
        const renameBtn = li.querySelector('.ws-rename');
        const deleteBtn = li.querySelector('.ws-delete');
        if (renameBtn) {
          renameBtn.setAttribute('aria-label', 'Rename ' + name);
          renameBtn.title = 'Rename ' + name;
        }
        if (deleteBtn) {
          deleteBtn.setAttribute('aria-label', 'Delete ' + name);
          deleteBtn.title = 'Delete ' + name;
        }
        list.appendChild(li);
      });
    }
    if (count) count.textContent = items.length ? String(items.length) : '';
    if (hint) hint.classList.toggle('hidden', items.length > 0);
  }

  // Reset all workspace-dependent state + DOM. Does NOT touch activeWorkspaceId
  // (the caller sets it before/after). Also runs feature reset hooks.
  function clearActiveContext() {
    state.activePath = '';
    state.activeSessionId = null;
    state.files = [];
    state.sessions = [];
    state.tasks = [];
    closeEventSource();

    ['file-list', 'session-list', 'task-list', 'memory-list', 'chat-log',
      'thinking-line', 'file-breadcrumb'].forEach((id) => {
      const node = el(id);
      if (node) node.innerHTML = '';
    });
    hide('chat-box');
    hide('thinking-line');
    ['cancel-session-btn', 'reset-session-btn', 'delete-session-btn'].forEach((id) => {
      const b = el(id);
      if (b) b.disabled = true;
    });
    const status = el('chat-status');
    if (status) { status.className = 'status-pill idle'; status.textContent = 'idle'; }
    const chatName = el('chat-session-name');
    if (chatName) chatName.textContent = 'Session';
    const filePath = el('file-path');
    if (filePath) filePath.value = '';

    Object.keys(resetters).forEach((k) => {
      const fn = resetters[k];
      if (typeof fn === 'function') {
        try { fn(); } catch (e) { if (window.console) console.error(e); }
      }
    });
  }

  function showEmptyState() {
    state.activeWorkspaceId = null;
    setActiveWorkspaceBadge(null);
    clearActiveContext();
    hide('ws-detail');
    show('empty-state');
    renderWorkspaces();
  }

  // --------------------------------------------------------------------------
  // Identity + health (GET /v1/me) — failures are non-fatal toasts
  // --------------------------------------------------------------------------
  async function loadIdentity() {
    const owner = el('owner-badge');
    if (owner) owner.textContent = 'owner: …';
    setHealth('idle', 'checking…');
    try {
      const me = await api.get('/me');
      const ownerId = (me && me.ownerId) || 'unknown';
      if (owner) owner.textContent = 'owner: ' + ownerId;
      setHealth('completed', 'online');
      return me;
    } catch (err) {
      // request() already toasted the failure; keep the app usable.
      if (owner) owner.textContent = 'owner: unknown';
      setHealth('failed', 'offline');
      return null;
    }
  }

  // --------------------------------------------------------------------------
  // Workspace management (list / select / create / rename / delete)
  // --------------------------------------------------------------------------
  async function loadWorkspaces() {
    try {
      const data = await api.get('/workspaces' + query({ limit: 100 }));
      state.workspaces = (data && Array.isArray(data.workspaces)) ? data.workspaces : [];
    } catch (err) {
      state.workspaces = []; // request() already reported the failure
    }
    renderWorkspaces();
    return state.workspaces;
  }

  async function selectWorkspace(id) {
    let ws = state.workspaces.find((w) => w.id === id);
    if (!ws) {
      await loadWorkspaces();
      ws = state.workspaces.find((w) => w.id === id);
    }
    if (!ws) return;

    state.activeWorkspaceId = id;
    clearActiveContext();          // resets activePath/activeSessionId, closes SSE
    setActiveWorkspaceBadge(ws);
    renderWorkspaces();            // refresh the sidebar active highlight
    hide('empty-state');
    show('ws-detail');
    await refreshActive();         // dispatch files/sessions/tasks/memory loaders
  }

  async function createWorkspace() {
    const name = await dialog.prompt({
      title: 'New workspace',
      message: 'Choose a name for the new workspace.',
      label: 'Workspace name',
      placeholder: 'e.g. my-project',
      confirmText: 'Create',
      validate: (v) => (v ? null : 'Please enter a name.'),
    });
    if (name === null) return null;
    try {
      const ws = await api.post('/workspaces', { name: name });
      toast('Workspace created', 'success');
      await loadWorkspaces();
      if (ws && ws.id) await selectWorkspace(ws.id);
      return ws;
    } catch (err) {
      return null; // request() already reported the failure
    }
  }

  async function renameWorkspace(id) {
    const ws = state.workspaces.find((w) => w.id === id);
    if (!ws) return;
    const name = await dialog.prompt({
      title: 'Rename workspace',
      message: 'Update the name of this workspace.',
      label: 'Workspace name',
      value: ws.name || '',
      confirmText: 'Save',
      validate: (v) => (v ? null : 'Please enter a name.'),
    });
    if (name === null || name === (ws.name || '')) return;
    try {
      const updated = await api.patch(wsUrl(id), { name: name });
      toast('Workspace renamed', 'success');
      await loadWorkspaces();
      if (state.activeWorkspaceId === id) {
        setActiveWorkspaceBadge((updated && updated.id) ? updated : { id: id, name: name });
      }
    } catch (err) {
      return; // request() already reported the failure
    }
  }

  async function deleteWorkspace(id) {
    const ws = state.workspaces.find((w) => w.id === id);
    if (!ws) return;
    const ok = await dialog.confirm({
      title: 'Delete workspace',
      message: 'Delete "' + (ws.name || ws.id) + '"? This cancels active sessions ' +
        'and permanently removes its files. This cannot be undone.',
      confirmText: 'Delete',
      danger: true,
    });
    if (!ok) return;
    const wasActive = state.activeWorkspaceId === id;
    try {
      await api.del(wsUrl(id));
      toast('Workspace deleted', 'success');
      await loadWorkspaces();
      if (wasActive) {
        const next = state.workspaces[0];
        if (next) await selectWorkspace(next.id);
        else showEmptyState();
      }
    } catch (err) {
      return; // request() already reported the failure
    }
  }

  // --------------------------------------------------------------------------
  // Tabs — switch all FOUR panels via .tab[data-tab] delegation
  // --------------------------------------------------------------------------
  function activateTab(name) {
    const tabs = Array.prototype.slice.call(document.querySelectorAll('.tab[data-tab]'));
    const valid = tabs.some((t) => t.getAttribute('data-tab') === name);
    if (!valid) name = 'sessions';
    tabs.forEach((t) => {
      const active = t.getAttribute('data-tab') === name;
      t.classList.toggle('active', active);
      t.setAttribute('aria-selected', active ? 'true' : 'false');
    });
    document.querySelectorAll('.tab-panel').forEach((p) => {
      p.classList.toggle('hidden', p.id !== 'tab-' + name);
    });
  }

  // --------------------------------------------------------------------------
  // Event delegation (workspace list, tabs, new-workspace button)
  // Downstream feature subtasks register extra listeners via App.onBind(name, fn).
  // --------------------------------------------------------------------------
  function bindEvents() {
    const newBtn = el('new-ws-btn');
    if (newBtn) newBtn.addEventListener('click', () => { createWorkspace(); });

    const wsList = el('ws-list');
    if (wsList) {
      wsList.addEventListener('click', (e) => {
        const li = closestEl(e.target, 'li[data-id]');
        if (!li) return;
        const id = li.dataset.id;
        const actionBtn = closestEl(e.target, '.ws-action-btn');
        if (actionBtn) {
          e.stopPropagation();
          const action = actionBtn.getAttribute('data-action');
          if (action === 'rename') renameWorkspace(id);
          else if (action === 'delete') deleteWorkspace(id);
          return;
        }
        selectWorkspace(id);
      });
      wsList.addEventListener('keydown', (e) => {
        if (e.key !== 'Enter' && e.key !== ' ') return;
        if (closestEl(e.target, 'button')) return;
        const li = closestEl(e.target, 'li[data-id]');
        if (!li) return;
        e.preventDefault();
        selectWorkspace(li.dataset.id);
      });
    }

    const tablist = document.querySelector('.tabs');
    if (tablist) {
      tablist.addEventListener('click', (e) => {
        const tab = closestEl(e.target, '.tab[data-tab]');
        if (!tab) return;
        activateTab(tab.getAttribute('data-tab'));
      });
    }

    Object.keys(binders).forEach((k) => {
      const fn = binders[k];
      if (typeof fn === 'function') {
        try { fn(); } catch (e) { if (window.console) console.error(e); }
      }
    });
  }

  // --------------------------------------------------------------------------
  // Boot
  // --------------------------------------------------------------------------
  async function init() {
    bindEvents();
    activateTab('sessions');
    showEmptyState();
    await Promise.all([
      loadIdentity(),   // never rejects (handles its own failure)
      loadWorkspaces(), // never rejects (handles its own failure)
    ]);
    // NOTE: no workspace is auto-selected on boot; the user picks one from the
    // sidebar. Selecting one calls refreshActive() -> registered loaders.
  }

  // --------------------------------------------------------------------------
  // Export the namespaced module surface (for downstream feature subtasks)
  // --------------------------------------------------------------------------
  Object.assign(App, {
    // utilities
    el: el, show: show, hide: hide, clear: clear, closestEl: closestEl,
    escapeHtml: escapeHtml, renderStatusPill: renderStatusPill,
    query: query, wsUrl: wsUrl,
    // feedback
    toast: toast, reportError: reportError, dialog: dialog,
    // networking
    request: request, api: api,
    // streams
    closeEventSource: closeEventSource,
    // extension points
    loaders: loaders, resetters: resetters, binders: binders,
    registerLoader: registerLoader, registerReset: registerReset,
    onBind: onBind, reload: reload, refreshActive: refreshActive,
    loadFiles: null, loadSessions: null, loadTasks: null, loadMemory: null,
    // rendering / lifecycle
    setActiveWorkspaceBadge: setActiveWorkspaceBadge, setHealth: setHealth,
    renderWorkspaces: renderWorkspaces, clearActiveContext: clearActiveContext,
    showEmptyState: showEmptyState,
    // core features
    loadIdentity: loadIdentity, loadWorkspaces: loadWorkspaces,
    selectWorkspace: selectWorkspace, createWorkspace: createWorkspace,
    renameWorkspace: renameWorkspace, deleteWorkspace: deleteWorkspace,
    // tabs / events / boot
    activateTab: activateTab, bindEvents: bindEvents, init: init,
  });

  /* ==========================================================================
   * FEATURE MODULES (plan Changes 6, 7, 8)
   * --------------------------------------------------------------------------
   * Everything below is layered on TOP of the core via the documented extension
   * points. It never redefines request()/state/refreshActive()/escapeHtml — it
   * only consumes them. Registration happens at the very bottom of this file,
   * before init() runs (init() is invoked after DOMContentLoaded).
   *
   * Conventions:
   *   - Every API path is relative to API_BASE and scoped to the ACTIVE
   *     workspace: wsUrl(state.activeWorkspaceId, suffix).
   *   - All dynamic text injected via innerHTML goes through escapeHtml().
   *   - request() already toasts non-2xx / network failures; callers catch to
   *     update UI but do NOT re-toast. Use { silent:true } for expected non-2xx
   *     (memory 503) and inspect err.status.
   *   - S3 paths are workspace-relative keys (no leading slash, "/" separated).
   *     state.activePath is the current folder prefix ("" = root).
   * ========================================================================*/

  // All core helpers (api, wsUrl, query, escapeHtml, toast, dialog, el, show,
  // hide, clear, closestEl, renderStatusPill, reload, closeEventSource,
  // registerLoader/registerReset/onBind, state) are already in this IIFE's
  // scope from the core above — use them directly. Two short aliases only:
  const S = state;
  const esc = escapeHtml;

  // Guard every feature action against a missing active workspace.
  function requireWs() {
    if (!S.activeWorkspaceId) {
      toast('Select a workspace first.', 'info');
      return null;
    }
    return S.activeWorkspaceId;
  }

  // ---- shared S3 path helpers ------------------------------------------------
  // Normalize a workspace-relative key: strip leading/trailing slashes,
  // collapse duplicate slashes, drop "." and ".." segments defensively.
  function normPath(p) {
    const segs = String(p == null ? '' : p).split('/').filter((s) => s && s !== '.' && s !== '..');
    return segs.join('/');
  }
  function parentPath(p) {
    const n = normPath(p);
    const i = n.lastIndexOf('/');
    return i < 0 ? '' : n.slice(0, i);
  }
  function joinPath(base, name) {
    const b = normPath(base);
    const n = normPath(name);
    return b ? b + '/' + n : n;
  }
  function baseName(p) {
    const n = normPath(p);
    const i = n.lastIndexOf('/');
    return i < 0 ? n : n.slice(i + 1);
  }
  function formatSize(n) {
    if (n == null || n === '') return '—';
    const v = Number(n);
    if (!isFinite(v)) return '—';
    if (v < 1024) return v + ' B';
    if (v < 1024 * 1024) return (v / 1024).toFixed(1) + ' KB';
    if (v < 1024 * 1024 * 1024) return (v / (1024 * 1024)).toFixed(1) + ' MB';
    return (v / (1024 * 1024 * 1024)).toFixed(1) + ' GB';
  }
  function sseData(e) {
    // Server writes `data: strconv.Quote(payload)` — a JSON-quoted string.
    // Accept both that and a raw/JSON-object payload defensively.
    const raw = (e && e.data != null) ? e.data : '';
    try {
      const parsed = JSON.parse(raw);
      if (parsed && typeof parsed === 'object') {
        if (typeof parsed.message === 'string') return parsed.message;
        if (typeof parsed.content === 'string') return parsed.content;
        if (typeof parsed.text === 'string') return parsed.text;
        if (typeof parsed.delta === 'string') return parsed.delta;
        if (typeof parsed.status === 'string') return parsed.status;
        return JSON.stringify(parsed);
      }
      return String(parsed == null ? '' : parsed);
    } catch (_) {
      return String(raw);
    }
  }

  /* ==========================================================================
   * 6. FILES — S3-backed workspace browser + CRUD
   * ========================================================================*/
  function fileBase() { return wsUrl(S.activeWorkspaceId, '/files'); }

  async function loadFiles() {
    const wsId = S.activeWorkspaceId;
    if (!wsId) return;
    try {
      const path = normPath(S.activePath);
      const data = await api.get(fileBase() + query({ path: path, recursive: false }),
        { context: 'List files' });
      // Ignore a stale response if the context changed mid-flight.
      if (S.activeWorkspaceId !== wsId || normPath(S.activePath) !== path) return;
      S.files = (data && Array.isArray(data.entries)) ? data.entries : [];
    } catch (err) {
      if (S.activeWorkspaceId === wsId) S.files = []; // request() already reported
    }
    renderFiles();
  }

  function renderBreadcrumb() {
    const nav = el('file-breadcrumb');
    if (!nav) return;
    clear(nav);
    const path = normPath(S.activePath);
    const parts = path ? path.split('/') : [];
    const root = document.createElement('button');
    root.type = 'button';
    root.className = 'crumb crumb-root';
    root.dataset.path = '';
    root.textContent = '📁 Workspace';
    nav.appendChild(root);
    let acc = '';
    parts.forEach((seg, idx) => {
      acc = acc ? acc + '/' + seg : seg;
      const sep = document.createElement('span');
      sep.className = 'crumb-sep';
      sep.textContent = '/';
      nav.appendChild(sep);
      const last = idx === parts.length - 1;
      const crumb = document.createElement('button');
      crumb.type = 'button';
      crumb.className = 'crumb' + (last ? ' current' : '');
      crumb.dataset.path = acc;
      crumb.textContent = seg;
      if (last) crumb.disabled = true;
      nav.appendChild(crumb);
    });
  }

  function renderFiles() {
    renderBreadcrumb();
    const list = el('file-list');
    if (!list) return;
    clear(list);
    const entries = S.files || [];
    if (!entries.length) {
      const li = document.createElement('li');
      li.className = 'list-empty';
      li.style.gridColumn = '1 / -1';
      li.textContent = 'This folder is empty.';
      list.appendChild(li);
      return;
    }
    // Folders first, then files; each group alphabetically.
    const sorted = entries.slice().sort((a, b) => {
      const ad = a.type === 'directory' ? 0 : 1;
      const bd = b.type === 'directory' ? 0 : 1;
      if (ad !== bd) return ad - bd;
      return String(a.path).localeCompare(String(b.path));
    });
    sorted.forEach((entry) => {
      const full = normPath(entry.path);
      const isDir = entry.type === 'directory';
      const name = baseName(full) || full;
      const li = document.createElement('li');
      li.dataset.path = full;
      li.dataset.type = isDir ? 'directory' : 'file';
      if (isDir) li.classList.add('is-folder');
      li.innerHTML =
        '<span class="file-name" title="' + esc(full) + '">' +
          '<span class="file-icon" aria-hidden="true">' + (isDir ? '📁' : '📄') + '</span>' +
          '<span class="file-label">' + esc(name) + '</span>' +
        '</span>' +
        '<span class="file-size">' + (isDir ? 'folder' : esc(formatSize(entry.size))) + '</span>' +
        '<span class="file-actions">' +
          (isDir
            ? '<button class="btn btn-xs" type="button" data-action="open" aria-label="Open folder ' + esc(name) + '">Open</button>'
            : '<button class="btn btn-xs" type="button" data-action="download" aria-label="Download ' + esc(name) + '">Download</button>') +
          '<button class="btn btn-xs" type="button" data-action="move" aria-label="Rename or move ' + esc(name) + '">Rename</button>' +
          '<button class="btn btn-xs file-action-danger" type="button" data-action="delete" aria-label="Delete ' + esc(name) + '">Delete</button>' +
        '</span>';
      list.appendChild(li);
    });
  }

  function navigateTo(path) {
    S.activePath = normPath(path);
    const input = el('file-path');
    if (input) input.value = S.activePath ? S.activePath + '/' : '';
    return reload('files');
  }

  async function mkdir() {
    const wsId = requireWs();
    if (!wsId) return;
    const name = await dialog.prompt({
      title: 'New folder',
      message: 'Folder will be created inside: ' + (S.activePath || '/'),
      label: 'Folder name',
      placeholder: 'e.g. assets',
      confirmText: 'Create',
      validate: (v) => (v ? null : 'Please enter a folder name.'),
    });
    if (name === null) return;
    const path = joinPath(S.activePath, name.replace(/\/+$/, ''));
    try {
      await api.post(wsUrl(wsId, '/files/mkdir'), { path: path }, { context: 'Create folder' });
      toast('Folder created', 'success');
      await reload('files');
    } catch (err) { /* request() already reported */ }
  }

  async function uploadFile(file) {
    const wsId = requireWs();
    if (!wsId || !file) return;
    const path = joinPath(S.activePath, file.name);
    try {
      // api.upload sends the raw File/Blob as the request body (no JSON encoding).
      await api.upload(wsUrl(wsId, '/files/content') + query({ path: path }), file,
        { context: 'Upload file' });
      toast('Uploaded ' + file.name, 'success');
      await reload('files');
    } catch (err) { /* request() already reported */ }
  }

  function pickAndUpload() {
    if (!requireWs()) return;
    const input = el('file-upload-input');
    if (!input) return;
    input.value = '';
    input.click(); // change handler (bound below) calls uploadFile
  }

  async function downloadFile(path) {
    const wsId = requireWs();
    if (!wsId) return;
    try {
      const blob = await api.download(wsUrl(wsId, '/files/content') + query({ path: path }),
        { context: 'Download file' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = baseName(path) || 'download';
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (err) { /* request() already reported */ }
  }

  async function moveFile(path, isDir) {
    const wsId = requireWs();
    if (!wsId) return;
    const current = normPath(path);
    const newPath = await dialog.prompt({
      title: isDir ? 'Move / rename folder' : 'Move / rename file',
      message: 'Enter the new workspace-relative path (you can include folders).',
      label: 'New path',
      value: current,
      confirmText: 'Move',
      validate: (v) => (v && normPath(v) ? null : 'Please enter a valid path.'),
    });
    if (newPath === null) return;
    const to = normPath(newPath);
    if (to === current) return;
    try {
      await api.post(wsUrl(wsId, '/files/move'), { from: current, to: to },
        { context: 'Move / rename' });
      toast('Moved to ' + to, 'success');
      await reload('files');
    } catch (err) { /* request() already reported */ }
  }

  async function deleteFile(path, isDir) {
    const wsId = requireWs();
    if (!wsId) return;
    const ok = await dialog.confirm({
      title: isDir ? 'Delete folder' : 'Delete file',
      message: 'Delete "' + path + '"' + (isDir ? ' and ALL of its contents' : '') +
        '? This cannot be undone.',
      confirmText: 'Delete',
      danger: true,
    });
    if (!ok) return;
    try {
      // Directories require recursive=true (server enforces this).
      await api.del(wsUrl(wsId, '/files') + query({ path: path, recursive: isDir ? true : false }),
        { context: 'Delete' });
      toast('Deleted ' + baseName(path), 'success');
      await reload('files');
    } catch (err) { /* request() already reported */ }
  }

  function bindFiles() {
    const list = el('file-list');
    if (list) {
      list.addEventListener('click', (e) => {
        const li = closestEl(e.target, 'li[data-path]');
        if (!li) return;
        const path = li.dataset.path;
        const isDir = li.dataset.type === 'directory';
        const btn = closestEl(e.target, 'button[data-action]');
        if (btn) {
          e.stopPropagation();
          const action = btn.getAttribute('data-action');
          if (action === 'open') navigateTo(path);
          else if (action === 'download') downloadFile(path);
          else if (action === 'move') moveFile(path, isDir);
          else if (action === 'delete') deleteFile(path, isDir);
          return;
        }
        if (isDir) navigateTo(path); // clicking a row opens the folder
      });
    }
    const crumb = el('file-breadcrumb');
    if (crumb) {
      crumb.addEventListener('click', (e) => {
        const c = closestEl(e.target, '.crumb[data-path]');
        if (!c || c.disabled) return;
        navigateTo(c.dataset.path);
      });
    }
    const uploadBtn = el('upload-btn');
    if (uploadBtn) uploadBtn.addEventListener('click', pickAndUpload);
    const mkdirBtn = el('mkdir-btn');
    if (mkdirBtn) mkdirBtn.addEventListener('click', mkdir);
    const refreshBtn = el('refresh-files-btn');
    if (refreshBtn) refreshBtn.addEventListener('click', () => reload('files'));
    const fileInput = el('file-upload-input');
    if (fileInput) {
      fileInput.addEventListener('change', () => {
        const f = fileInput.files && fileInput.files[0];
        if (f) uploadFile(f);
        fileInput.value = '';
      });
    }
    // Enter in the path field navigates to that folder.
    const filePath = el('file-path');
    if (filePath) {
      filePath.addEventListener('keydown', (e) => {
        if (e.key !== 'Enter') return;
        e.preventDefault();
        navigateTo(filePath.value.replace(/\/+$/, ''));
      });
    }
    // Drag & drop upload target.
    const drop = el('file-drop');
    if (drop) {
      ['dragenter', 'dragover'].forEach((ev) => drop.addEventListener(ev, (e) => {
        e.preventDefault();
        drop.classList.add('is-dragover');
      }));
      ['dragleave', 'drop'].forEach((ev) => drop.addEventListener(ev, (e) => {
        e.preventDefault();
        drop.classList.remove('is-dragover');
      }));
      drop.addEventListener('drop', (e) => {
        if (!requireWs()) return;
        const files = (e.dataTransfer && e.dataTransfer.files) || [];
        Array.prototype.forEach.call(files, (f) => uploadFile(f));
      });
      drop.addEventListener('click', pickAndUpload);
    }
  }

  /* ==========================================================================
   * 7. SESSIONS — workspace-scoped list, chat + SSE lifecycle
   * ========================================================================*/
  let pendingDelta = '';
  let streamKey = ''; // "<workspaceId>|<sessionId>" guard against stale streams

  function sessionBase() { return wsUrl(S.activeWorkspaceId, '/sessions'); }
  function sessionUrl(sid) { return sessionBase() + '/' + encodeURIComponent(sid); }

  async function loadSessions() {
    const wsId = S.activeWorkspaceId;
    if (!wsId) return;
    try {
      const data = await api.get(sessionBase(), { context: 'List sessions' });
      if (S.activeWorkspaceId !== wsId) return; // stale response guard
      S.sessions = (data && Array.isArray(data.sessions)) ? data.sessions : [];
    } catch (err) {
      if (S.activeWorkspaceId === wsId) S.sessions = [];
    }
    renderSessions();
  }

  function renderSessions() {
    const list = el('session-list');
    if (!list) return;
    clear(list);
    if (!S.sessions.length) {
      const li = document.createElement('li');
      li.className = 'list-empty';
      li.textContent = 'No sessions yet — create one to start chatting.';
      list.appendChild(li);
      return;
    }
    S.sessions.forEach((s) => {
      const li = document.createElement('li');
      li.dataset.id = s.id;
      if (s.id === S.activeSessionId) li.classList.add('active');
      li.innerHTML =
        '<span class="ws-item"><span class="ws-item-name">' + esc(s.name || s.id) + '</span></span>' +
        renderStatusPill(s.status, s.status || 'idle');
      list.appendChild(li);
    });
  }

  function setSessionToolbarEnabled(enabled) {
    ['cancel-session-btn', 'reset-session-btn', 'delete-session-btn'].forEach((id) => {
      const b = el(id);
      if (b) b.disabled = !enabled;
    });
  }

  function setChatStatus(status) {
    const badge = el('chat-status');
    if (badge) {
      const s = String(status || 'idle').toLowerCase();
      badge.className = 'status-pill ' + (['idle', 'running', 'failed'].indexOf(s) !== -1 ? s : 'idle');
      badge.textContent = s;
    }
  }

  function appendMessage(role, content, extraClass) {
    const log = el('chat-log');
    if (!log) return null;
    const div = document.createElement('div');
    const allowed = ['user', 'assistant', 'system', 'error'];
    const r = allowed.indexOf(role) !== -1 ? role : 'system';
    div.className = 'msg ' + r + (extraClass ? ' ' + extraClass : '');
    div.innerHTML = '<span class="role">' + esc(r) + ':</span> <span class="msg-content"></span>';
    div.querySelector('.msg-content').textContent = String(content == null ? '' : content);
    log.appendChild(div);
    log.scrollTop = log.scrollHeight;
    return div;
  }

  async function loadMessages() {
    const wsId = S.activeWorkspaceId;
    const sid = S.activeSessionId;
    if (!wsId || !sid) return;
    try {
      const data = await api.get(sessionUrl(sid) + '/messages', { context: 'Load messages' });
      if (S.activeWorkspaceId !== wsId || S.activeSessionId !== sid) return; // stale
      const log = el('chat-log');
      if (log) clear(log);
      const msgs = (data && Array.isArray(data.messages)) ? data.messages : [];
      if (!msgs.length) {
        appendMessage('system', 'No messages yet. Send a prompt to start the conversation.');
      } else {
        msgs.forEach((m) => appendMessage(m.role, m.content));
      }
    } catch (err) { /* request() already reported */ }
  }

  function showThinking(text) {
    const line = el('thinking-line');
    if (!line) return;
    if (!text) { line.classList.add('hidden'); return; }
    line.textContent = String(text);
    line.classList.remove('hidden');
  }

  function appendDelta(data) {
    const log = el('chat-log');
    if (!log) return;
    let div = log.querySelector('.msg.streaming');
    if (!div) {
      div = document.createElement('div');
      div.className = 'msg assistant streaming';
      div.innerHTML = '<span class="role">assistant:</span> <span class="msg-content"></span>';
      log.appendChild(div);
    }
    pendingDelta += String(data);
    div.querySelector('.msg-content').textContent = pendingDelta;
    log.scrollTop = log.scrollHeight;
  }

  function finishStream() {
    const log = el('chat-log');
    if (log) {
      const div = log.querySelector('.msg.streaming');
      if (div) div.classList.remove('streaming');
    }
    pendingDelta = '';
    showThinking('');
  }

  // Open (or reopen) the SSE stream. ALWAYS closes any existing EventSource
  // first, and binds handlers to a captured (workspace, session) identity so
  // events can never leak into a different context.
  function connectEvents() {
    closeEventSource(); // core helper — closes state.eventSource
    const wsId = S.activeWorkspaceId;
    const sid = S.activeSessionId;
    if (!wsId || !sid || typeof EventSource === 'undefined') return;
    const key = wsId + '|' + sid;
    streamKey = key;
    finishStream();
    const url = App.API_BASE + sessionUrl(sid) + '/events';
    let es;
    try { es = new EventSource(url); } catch (err) {
      toast('Cannot open event stream: ' + (err && err.message ? err.message : err), 'error');
      return;
    }
    S.eventSource = es;
    const isCurrent = () => streamKey === key &&
      S.activeWorkspaceId === wsId && S.activeSessionId === sid;

    es.addEventListener('delta', (e) => {
      if (!isCurrent()) return;
      setChatStatus('running');
      appendDelta(sseData(e));
    });
    es.addEventListener('thinking_step', (e) => {
      if (!isCurrent()) return;
      showThinking(sseData(e));
    });
    es.addEventListener('status', (e) => {
      if (!isCurrent()) return;
      setChatStatus(sseData(e));
    });
    es.addEventListener('complete', (e) => {
      if (!isCurrent()) return;
      const finalText = sseData(e);
      finishStream();
      setChatStatus('idle');
      if (finalText && !pendingDelta) appendMessage('assistant', finalText);
      loadMessages(); // reconcile with the persisted transcript
      reload('sessions');
    });
    es.addEventListener('error', (e) => {
      if (!isCurrent()) return;
      const msg = (e && e.data) ? sseData(e) : '';
      finishStream();
      setChatStatus('failed');
      if (msg) toast('Session error: ' + msg, 'error');
      loadMessages();
      reload('sessions');
    });
  }

  async function selectSession(id) {
    if (!S.activeWorkspaceId) return;
    S.activeSessionId = id;
    pendingDelta = '';
    closeEventSource();
    streamKey = '';
    renderSessions();
    const s = S.sessions.find((x) => x.id === id);
    const nameEl = el('chat-session-name');
    if (nameEl) nameEl.textContent = (s && (s.name || s.id)) || id;
    setChatStatus(s ? s.status : 'idle');
    setSessionToolbarEnabled(true);
    show('chat-box');
    showThinking('');
    const log = el('chat-log');
    if (log) clear(log);
    await loadMessages();
    connectEvents(); // reopen tied to the NEW (workspace, session) pair
  }

  async function createSession() {
    const wsId = requireWs();
    if (!wsId) return;
    const name = await dialog.prompt({
      title: 'New session',
      message: 'Optional name for this session.',
      label: 'Session name (optional)',
      confirmText: 'Create',
      trim: true,
    });
    if (name === null) return;
    try {
      const s = await api.post(sessionBase(), name ? { name: name } : {}, { context: 'Create session' });
      toast('Session created', 'success');
      await reload('sessions');
      if (s && s.id) await selectSession(s.id);
    } catch (err) { /* request() already reported */ }
  }

  async function sendPrompt() {
    const wsId = S.activeWorkspaceId;
    const sid = S.activeSessionId;
    if (!wsId || !sid) { toast('Select a session first.', 'info'); return; }
    const input = el('prompt-input');
    const msg = input ? input.value.trim() : '';
    if (!msg) return;
    if (input) input.value = '';
    pendingDelta = '';
    finishStream();
    appendMessage('user', msg); // optimistic
    setChatStatus('running');
    try {
      await api.post(sessionUrl(sid) + '/prompt', { message: msg }, { context: 'Send prompt' });
      // A fresh stream is opened on selection; if none is active, reconnect so
      // deltas from this turn are received.
      if (!S.eventSource) connectEvents();
    } catch (err) {
      setChatStatus('failed');
      appendMessage('error', (err && err.message) ? err.message : 'Prompt failed');
    }
  }

  async function cancelSession() {
    const sid = S.activeSessionId;
    if (!sid) return;
    try {
      await api.post(sessionUrl(sid) + '/cancel', {}, { context: 'Cancel turn' });
      toast('Turn cancelled', 'success');
      finishStream();
      setChatStatus('idle');
      await reload('sessions');
    } catch (err) { /* request() already reported (409 = nothing in flight) */ }
  }

  async function resetSession() {
    const sid = S.activeSessionId;
    if (!sid) return;
    const ok = await dialog.confirm({
      title: 'Reset session',
      message: 'Start a fresh agent session? The chat transcript is cleared, ' +
        'but workspace files are preserved.',
      confirmText: 'Reset',
      danger: true,
    });
    if (!ok) return;
    try {
      await api.post(sessionUrl(sid) + '/reset', {}, { context: 'Reset session' });
      toast('Session reset', 'success');
      closeEventSource();
      streamKey = '';
      const log = el('chat-log');
      if (log) clear(log);
      appendMessage('system', 'Session reset. Send a prompt to start a fresh conversation.');
      pendingDelta = '';
      showThinking('');
      setChatStatus('idle');
      await reload('sessions');
      connectEvents();
    } catch (err) { /* request() already reported */ }
  }

  async function deleteSession() {
    const sid = S.activeSessionId;
    if (!sid) return;
    const s = S.sessions.find((x) => x.id === sid);
    const ok = await dialog.confirm({
      title: 'Delete session',
      message: 'Delete "' + ((s && (s.name || s.id)) || sid) + '"? This removes its ' +
        'transcript permanently.',
      confirmText: 'Delete',
      danger: true,
    });
    if (!ok) return;
    try {
      await api.del(sessionUrl(sid), { context: 'Delete session' });
      toast('Session deleted', 'success');
      closeEventSource();
      streamKey = '';
      S.activeSessionId = null;
      pendingDelta = '';
      hide('chat-box');
      setSessionToolbarEnabled(false);
      const log = el('chat-log');
      if (log) clear(log);
      showThinking('');
      setChatStatus('idle');
      await reload('sessions');
    } catch (err) { /* request() already reported */ }
  }

  function bindSessions() {
    const list = el('session-list');
    if (list) {
      list.addEventListener('click', (e) => {
        const li = closestEl(e.target, 'li[data-id]');
        if (!li) return;
        selectSession(li.dataset.id);
      });
    }
    const newBtn = el('new-session-btn');
    if (newBtn) newBtn.addEventListener('click', createSession);
    const cancelBtn = el('cancel-session-btn');
    if (cancelBtn) cancelBtn.addEventListener('click', cancelSession);
    const resetBtn = el('reset-session-btn');
    if (resetBtn) resetBtn.addEventListener('click', resetSession);
    const deleteBtn = el('delete-session-btn');
    if (deleteBtn) deleteBtn.addEventListener('click', deleteSession);
    const sendBtn = el('prompt-send');
    if (sendBtn) sendBtn.addEventListener('click', sendPrompt);
    const prompt = el('prompt-input');
    if (prompt) prompt.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') { e.preventDefault(); sendPrompt(); }
    });
  }

  // Reset hook: tear down the stream + chat when the workspace changes.
  function resetSessions() {
    closeEventSource();
    streamKey = '';
    pendingDelta = '';
    S.activeSessionId = null;
    setSessionToolbarEnabled(false);
    hide('chat-box');
    showThinking('');
    const log = el('chat-log');
    if (log) clear(log);
    setChatStatus('idle');
  }

  /* ==========================================================================
   * 8a. TASKS — list / create / detail / delete / SSE progress
   * ========================================================================*/
  let taskEventSource = null;
  let taskStreamId = '';

  function taskBase() { return wsUrl(S.activeWorkspaceId, '/tasks'); }
  function taskUrl(tid) { return taskBase() + '/' + encodeURIComponent(tid); }

  function closeTaskEvents() {
    if (taskEventSource) {
      try { taskEventSource.close(); } catch (_) { /* noop */ }
      taskEventSource = null;
    }
    taskStreamId = '';
  }

  async function loadTasks() {
    const wsId = S.activeWorkspaceId;
    if (!wsId) return;
    try {
      const data = await api.get(taskBase(), { context: 'List tasks' });
      if (S.activeWorkspaceId !== wsId) return;
      S.tasks = (data && Array.isArray(data.tasks)) ? data.tasks : [];
    } catch (err) {
      if (S.activeWorkspaceId === wsId) S.tasks = [];
    }
    renderTasks();
    scheduleTaskPoll(); // keep status fresh while any task is in flight
  }

  function renderTasks() {
    const list = el('task-list');
    if (!list) return;
    clear(list);
    if (!S.tasks.length) {
      const li = document.createElement('li');
      li.className = 'list-empty';
      li.textContent = 'No tasks yet — create one to run a one-shot agent job.';
      list.appendChild(li);
      return;
    }
    S.tasks.forEach((t) => {
      const li = document.createElement('li');
      li.dataset.id = t.id;
      const prog = (typeof t.progress === 'number') ? ' · ' + t.progress + '%' : '';
      li.innerHTML =
        '<span class="task-label" title="' + esc(t.actionLabel || t.id) + '">' +
          esc(t.actionLabel || t.id) + '</span>' +
        renderStatusPill(t.status, (t.status || 'queued') + prog) +
        '<span class="file-actions">' +
          '<button class="btn btn-xs" type="button" data-action="detail" aria-label="View task detail">Detail</button>' +
          '<button class="btn btn-xs file-action-danger" type="button" data-action="delete" aria-label="Delete task">Delete</button>' +
        '</span>';
      list.appendChild(li);
    });
  }

  async function createTask() {
    const wsId = requireWs();
    if (!wsId) return;
    const input = el('task-label');
    const label = input ? input.value.trim() : '';
    if (!label) { toast('Enter a task instruction first.', 'info'); return; }
    if (input) input.value = '';
    try {
      await api.post(taskBase(), { actionLabel: label }, { context: 'Create task' });
      toast('Task queued', 'success');
      await reload('tasks');
    } catch (err) { /* request() already reported */ }
  }

  async function showTaskDetail(id) {
    const wsId = S.activeWorkspaceId;
    if (!wsId) return;
    try {
      const t = await api.get(taskUrl(id), { context: 'Task detail' });
      if (S.activeWorkspaceId !== wsId) return;
      const body = [
        'Task: ' + (t.actionLabel || t.id),
        'Status: ' + (t.status || 'unknown'),
        (typeof t.progress === 'number') ? 'Progress: ' + t.progress + '%' : '',
        t.result ? '\nResult:\n' + t.result : '',
        t.error ? '\nError:\n' + t.error : '',
      ].filter(Boolean).join('\n');
      await dialog._open({
        title: 'Task detail',
        message: body,
        showField: false,
        confirmText: 'Close',
        cancelText: 'Close',
      });
    } catch (err) { /* request() already reported */ }
  }

  async function deleteTask(id) {
    const wsId = requireWs();
    if (!wsId) return;
    const t = S.tasks.find((x) => x.id === id);
    const ok = await dialog.confirm({
      title: 'Delete task',
      message: 'Delete task "' + ((t && t.actionLabel) || id) + '"? ' +
        'A running task is cancelled first.',
      confirmText: 'Delete',
      danger: true,
    });
    if (!ok) return;
    try {
      await api.del(taskUrl(id), { context: 'Delete task' });
      toast('Task deleted', 'success');
      if (taskStreamId === id) closeTaskEvents();
      await reload('tasks');
    } catch (err) { /* request() already reported */ }
  }

  // Optional SSE progress for a single task; closes any prior task stream.
  function watchTask(id) {
    closeTaskEvents();
    if (!S.activeWorkspaceId || typeof EventSource === 'undefined') return;
    const wsId = S.activeWorkspaceId;
    const key = wsId + '|' + id;
    taskStreamId = id;
    let es;
    try { es = new EventSource(App.API_BASE + taskUrl(id) + '/events'); }
    catch (err) { return; }
    taskEventSource = es;
    const isCurrent = () => taskStreamId === id && S.activeWorkspaceId === wsId;
    const onProgress = () => { if (isCurrent()) reload('tasks'); };
    ['status', 'delta', 'thinking_step', 'event', 'complete', 'error'].forEach((ev) => {
      es.addEventListener(ev, onProgress);
    });
    es.addEventListener('complete', () => { if (isCurrent()) closeTaskEvents(); });
    es.addEventListener('error', () => { if (isCurrent()) closeTaskEvents(); });
  }

  // Lightweight status poll: refresh the task list while any task is in flight.
  let taskPollTimer = null;
  function scheduleTaskPoll() {
    if (taskPollTimer) return;
    taskPollTimer = window.setInterval(() => {
      const active = S.tasks.some((t) => t.status === 'queued' || t.status === 'running');
      if (!S.activeWorkspaceId || !active) {
        window.clearInterval(taskPollTimer);
        taskPollTimer = null;
        return;
      }
      reload('tasks');
    }, 3000);
  }

  function bindTasks() {
    const createBtn = el('create-task-btn');
    if (createBtn) createBtn.addEventListener('click', createTask);
    const label = el('task-label');
    if (label) label.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') { e.preventDefault(); createTask(); }
    });
    const list = el('task-list');
    if (list) {
      list.addEventListener('click', (e) => {
        const li = closestEl(e.target, 'li[data-id]');
        if (!li) return;
        const id = li.dataset.id;
        const btn = closestEl(e.target, 'button[data-action]');
        if (btn) {
          e.stopPropagation();
          const action = btn.getAttribute('data-action');
          if (action === 'detail') showTaskDetail(id);
          else if (action === 'delete') deleteTask(id);
          return;
        }
        // Clicking a row: show detail and (optionally) stream its progress.
        showTaskDetail(id);
        const t = S.tasks.find((x) => x.id === id);
        if (t && (t.status === 'queued' || t.status === 'running')) watchTask(id);
      });
    }
  }

  function resetTasks() {
    window.clearInterval(taskPollTimer);
    taskPollTimer = null;
    closeTaskEvents();
    S.tasks = [];
  }

  /* ==========================================================================
   * 8b. MEMORY — semantic search with graceful 503 handling
   * ========================================================================*/
  function memoryBase() { return wsUrl(S.activeWorkspaceId, '/memory/search'); }

  function renderMemoryMessage(text, variant) {
    const list = el('memory-list');
    if (!list) return;
    clear(list);
    const li = document.createElement('li');
    li.className = variant === 'unavailable' ? 'memory-unavailable' : 'list-empty';
    li.textContent = text;
    list.appendChild(li);
  }

  async function loadMemory() {
    // No automatic search on workspace switch; show a neutral hint so the tab
    // is coherent with the active context.
    renderMemoryMessage('Search the workspace memory to see related messages.', 'hint');
  }

  async function searchMemory() {
    const wsId = requireWs();
    if (!wsId) return;
    const input = el('memory-query');
    const q = input ? input.value.trim() : '';
    if (!q) { toast('Enter a search query first.', 'info'); return; }
    const list = el('memory-list');
    if (list) {
      clear(list);
      const li = document.createElement('li');
      li.className = 'list-empty';
      li.textContent = 'Searching…';
      list.appendChild(li);
    }
    try {
      // silent:true — a 503 is an EXPECTED "not configured" state, not a hard
      // failure; we render a dedicated unavailable state instead of a toast.
      const data = await api.post(memoryBase(), { query: q, limit: 10 },
        { context: 'Search memory', silent: true });
      if (S.activeWorkspaceId !== wsId) return;
      const results = (data && Array.isArray(data.results)) ? data.results : [];
      renderMemoryResults(results);
    } catch (err) {
      if (S.activeWorkspaceId !== wsId) return;
      if (err && err.status === 503) {
        renderMemoryMessage('Vector memory is unavailable on this server ' +
          '(FLOWSPACE_EMBEDDING_URL is not configured).', 'unavailable');
        return;
      }
      // Any other failure: request() already toasted it; show an inline hint.
      toast('Memory search failed: ' + (err && err.message ? err.message : err), 'error');
      renderMemoryMessage('Memory search failed. See the notification for details.', 'hint');
    }
  }

  function renderMemoryResults(results) {
    const list = el('memory-list');
    if (!list) return;
    clear(list);
    if (!results.length) {
      renderMemoryMessage('No matching memories found.', 'hint');
      return;
    }
    results.forEach((r) => {
      const li = document.createElement('li');
      const score = (typeof r.score === 'number') ? r.score.toFixed(3) : String(r.score || '');
      const when = r.createdAt ? new Date(r.createdAt) : null;
      const date = (when && !isNaN(when.getTime())) ? when.toLocaleString() : (r.createdAt || '');
      li.innerHTML =
        '<div class="memory-result-head">' +
          '<span class="memory-result-meta">' + esc(r.role || 'message') +
            ' · session ' + esc(r.sessionId || '') + '</span>' +
          '<span class="memory-result-score">score ' + esc(score) + '</span>' +
        '</div>' +
        '<div class="memory-result-content">' + esc(r.content || '') + '</div>' +
        '<div class="memory-result-meta">' + esc(date) + '</div>';
      list.appendChild(li);
    });
  }

  function bindMemory() {
    const btn = el('memory-search-btn');
    if (btn) btn.addEventListener('click', searchMemory);
    const q = el('memory-query');
    if (q) q.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') { e.preventDefault(); searchMemory(); }
    });
  }

  function resetMemory() {
    renderMemoryMessage('Search the workspace memory to see related messages.', 'hint');
  }

  /* ==========================================================================
   * REGISTRATION — wire all feature modules into the core's extension points.
   * refreshActive() (called by selectWorkspace) invokes every loader below.
   * ========================================================================*/
  registerLoader('files', loadFiles);
  registerLoader('sessions', loadSessions);
  registerLoader('tasks', loadTasks);
  registerLoader('memory', loadMemory);

  registerReset('sessions', resetSessions);
  registerReset('tasks', resetTasks);
  registerReset('memory', resetMemory);

  onBind('files', bindFiles);
  onBind('sessions', bindSessions);
  onBind('tasks', bindTasks);
  onBind('memory', bindMemory);

  // Expose feature functions on App for debugging / future extension.
  Object.assign(App, {
    loadFiles: loadFiles, loadSessions: loadSessions, loadTasks: loadTasks,
    loadMemory: loadMemory, searchMemory: searchMemory,
    navigateTo: navigateTo, selectSession: selectSession,
    sendPrompt: sendPrompt, connectEvents: connectEvents,
    normPath: normPath, joinPath: joinPath, parentPath: parentPath,
    sseData: sseData,
  });

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', () => { init(); });
  } else {
    init();
  }
})();
