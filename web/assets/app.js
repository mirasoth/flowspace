/* ============================================================================
 * flowspace dashboard client — flowspace-ui-redesign
 * ============================================================================
 *
 * Drives the redesign markup (index.html / style.css) against the real
 * flowspace /v1 API. Build-less, dependency-free, single IIFE.
 *
 * The redesign prototype shipped with hard-coded mock data + localStorage.
 * This client replaces that with live data:
 *   - workspaces / sessions / files come from the REST API
 *   - chat streams over the session SSE endpoint
 *   - uploads are real XHR PUTs whose progress drives the upload dock
 *
 * DOM contract: see index.html (ids prefixed below). API paths are relative
 * to API_BASE (from <body data-api-base>, default '/v1').
 * ==========================================================================*/
(function () {
  'use strict';

  const $ = (s, r = document) => r.querySelector(s);
  const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));
  const icon = (n) => `<svg class="ic" aria-hidden="true"><use href="#i-${n}"></use></svg>`;
  const esc = (v = '') =>
    String(v == null ? '' : v).replace(
      /[&<>"']/g,
      (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
    );
  const uid = () => 'x' + Math.random().toString(36).slice(2, 9);
  const fmtSize = (b) =>
    b == null
      ? '—'
      : b < 1024
        ? b + ' B'
        : b < 1048576
          ? (b / 1024).toFixed(1) + ' KB'
          : (b / 1048576).toFixed(1) + ' MB';
  const clock = () =>
    new Date().toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
  function fmtTime(v) {
    if (!v) return '';
    const d = new Date(v);
    if (isNaN(d.getTime())) return '';
    const today = new Date();
    const sameDay = d.toDateString() === today.toDateString();
    return sameDay
      ? d.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' })
      : d.toLocaleDateString('en-GB', { day: '2-digit', month: 'short' });
  }

  // --------------------------------------------------------------------------
  // Markdown rendering (build-less, dependency-free)
  // --------------------------------------------------------------------------
  // A compact, safe renderer for agent responses: headings, bold/italic/strike,
  // inline `code`, fenced ```code blocks```, ordered/unordered lists, task lists,
  // blockquotes, links, hr, and paragraphs. All literal text is HTML-escaped;
  // links are sanitized to http(s) only and forced to open in a new tab.
  function mdEscape(s) {
    return String(s == null ? '' : s).replace(
      /[&<>"']/g,
      (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
    );
  }
  function mdInline(text) {
    // escape first, then apply inline transformations on the escaped text.
    let t = mdEscape(text);
    // inline code: `...` (do first so its contents stay literal)
    t = t.replace(/`([^`]+)`/g, (_, c) => `<code class="md-code">${c}</code>`);
    // bold **...** or __...__
    t = t
      .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
      .replace(/__([^_]+)__/g, '<strong>$1</strong>');
    // italic *...* or _..._
    t = t
      .replace(/(^|[^*])\*([^*\s][^*]*?)\*/g, '$1<em>$2</em>')
      .replace(/(^|[^_])_([^_\s][^_]*?)_/g, '$1<em>$2</em>');
    // strikethrough ~~...~~
    t = t.replace(/~~([^~]+)~~/g, '<del>$1</del>');
    // links [text](url) — sanitize to http(s) only
    t = t.replace(
      /\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g,
      '<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>',
    );
    return t;
  }
  function renderMarkdown(src) {
    const raw = String(src == null ? '' : src);
    if (!raw.trim()) return '';
    const lines = raw.replace(/\r\n?/g, '\n').split('\n');
    const out = [];
    let i = 0;
    let listType = null; // 'ul' | 'ol' | null
    const closeList = () => {
      if (listType) {
        out.push(`</${listType}>`);
        listType = null;
      }
    };
    while (i < lines.length) {
      let line = lines[i];
      // fenced code block ```lang ...
      const fence = line.match(/^```(\w*)\s*$/);
      if (fence) {
        closeList();
        const lang = fence[1] || '';
        const buf = [];
        i++;
        while (i < lines.length && !/^```\s*$/.test(lines[i])) {
          buf.push(lines[i]);
          i++;
        }
        if (i < lines.length) i++; // skip closing fence
        out.push(
          `<pre class="md-pre"${lang ? ` data-lang="${mdEscape(lang)}"` : ''}><code>${mdEscape(
            buf.join('\n'),
          )}</code></pre>`,
        );
        continue;
      }
      // blank line
      if (/^\s*$/.test(line)) {
        closeList();
        i++;
        continue;
      }
      // heading
      const h = line.match(/^(#{1,6})\s+(.*)$/);
      if (h) {
        closeList();
        const lvl = h[1].length;
        out.push(`<h${lvl} class="md-h md-h${lvl}">${mdInline(h[2])}</h${lvl}>`);
        i++;
        continue;
      }
      // hr
      if (/^\s*([-*_])\1{2,}\s*$/.test(line)) {
        closeList();
        out.push('<hr class="md-hr" />');
        i++;
        continue;
      }
      // blockquote
      if (/^\s*>\s?/.test(line)) {
        closeList();
        const buf = [];
        while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
          buf.push(lines[i].replace(/^\s*>\s?/, ''));
          i++;
        }
        out.push(`<blockquote class="md-quote">${mdInline(buf.join(' '))}</blockquote>`);
        continue;
      }
      // task list item
      const task = line.match(/^\s*[-*+]\s+\[([ xX])\]\s+(.*)$/);
      if (task) {
        if (listType !== 'ul') {
          closeList();
          out.push('<ul class="md-ul md-task">');
          listType = 'ul';
        }
        const done = task[1].toLowerCase() === 'x';
        out.push(
          `<li class="md-li md-task-item${done ? ' is-done' : ''}"><span class="md-task-box">${
            done ? '✓' : ''
          }</span><span>${mdInline(task[2])}</span></li>`,
        );
        i++;
        continue;
      }
      // unordered list item
      const ul = line.match(/^\s*[-*+]\s+(.*)$/);
      if (ul) {
        if (listType !== 'ul') {
          closeList();
          out.push('<ul class="md-ul">');
          listType = 'ul';
        }
        out.push(`<li class="md-li">${mdInline(ul[1])}</li>`);
        i++;
        continue;
      }
      // ordered list item
      const ol = line.match(/^\s*\d+\.\s+(.*)$/);
      if (ol) {
        if (listType !== 'ol') {
          closeList();
          out.push('<ol class="md-ol">');
          listType = 'ol';
        }
        out.push(`<li class="md-li">${mdInline(ol[1])}</li>`);
        i++;
        continue;
      }
      // paragraph (gather consecutive non-blank, non-special lines)
      closeList();
      const buf = [line];
      i++;
      while (
        i < lines.length &&
        !/^\s*$/.test(lines[i]) &&
        !/^```/.test(lines[i]) &&
        !/^(#{1,6})\s+/.test(lines[i]) &&
        !/^\s*([-*_])\1{2,}\s*$/.test(lines[i]) &&
        !/^\s*>\s?/.test(lines[i]) &&
        !/^\s*[-*+]\s+/.test(lines[i]) &&
        !/^\s*\d+\.\s+/.test(lines[i])
      ) {
        buf.push(lines[i]);
        i++;
      }
      out.push(`<p class="md-p">${mdInline(buf.join(' '))}</p>`);
    }
    closeList();
    return out.join('\n');
  }

  // --------------------------------------------------------------------------
  // API layer
  // --------------------------------------------------------------------------
  // API base resolution: config.js -> <body data-api-base> -> '/v1'.
  // config.js makes this build-less reference client usable against ANY
  // flowspace deployment, including a cross-origin one or one mounted under
  // FLOWSPACE_BASE_PATH. The API contract itself never depends on this file.
  const configuredBase =
    typeof window !== 'undefined' && window.FLOWSPACE_API_BASE
      ? String(window.FLOWSPACE_API_BASE)
      : '';
  const rawBase =
    configuredBase || (document.body && document.body.getAttribute('data-api-base')) || '';
  const API_BASE = (rawBase.trim() || '/v1').replace(/\/+$/, '') || '/v1';

  function query(params) {
    const q = new URLSearchParams();
    Object.keys(params || {}).forEach((k) => {
      const v = params[k];
      if (v !== undefined && v !== null && v !== '') q.set(k, String(v));
    });
    const s = q.toString();
    return s ? '?' + s : '';
  }
  const wsUrl = (id, suffix) => '/workspaces/' + encodeURIComponent(id) + (suffix || '');
  const sessionBase = () => wsUrl(state.activeWorkspace, '/sessions');
  const sessionUrl = (sid) => sessionBase() + '/' + encodeURIComponent(sid);
  const fileBase = () => wsUrl(state.activeWorkspace, '/files');

  async function request(path, options) {
    options = options || {};
    const method = (options.method || 'GET').toUpperCase();
    const headers = Object.assign({}, options.headers || {});
    const init = { method, headers, signal: options.signal };
    if (options.body !== undefined && options.body !== null) {
      if (!options.raw) {
        headers['Content-Type'] = 'application/json';
        init.body = JSON.stringify(options.body);
      } else {
        init.body = options.body;
      }
    }
    let res;
    try {
      res = await fetch(API_BASE + path, init);
    } catch (cause) {
      throw new Error('Cannot reach the server');
    }
    if (!res.ok) {
      let message = res.status + ' ' + (res.statusText || 'Request failed');
      try {
        const text = await res.text();
        if (text) {
          let payload;
          try {
            payload = JSON.parse(text);
          } catch (_) {
            payload = text;
          }
          if (payload && typeof payload === 'object' && payload.message) message = payload.message;
          else if (typeof payload === 'string' && payload.length < 300) message = payload;
        }
      } catch (_) {
        /* ignore */
      }
      const err = new Error(message);
      err.status = res.status;
      throw err;
    }
    if (res.status === 204) return null;
    if (options.blob) return await res.blob();
    const text = await res.text();
    if (!text) return null;
    try {
      return JSON.parse(text);
    } catch (_) {
      return text;
    }
  }
  const api = {
    get: (p, o) => request(p, Object.assign({}, o, { method: 'GET' })),
    post: (p, b, o) =>
      request(p, Object.assign({}, o, { method: 'POST', body: b === undefined ? {} : b })),
    patch: (p, b, o) => request(p, Object.assign({}, o, { method: 'PATCH', body: b })),
    del: (p, o) => request(p, Object.assign({}, o, { method: 'DELETE' })),
    download: (p, o) => request(p, Object.assign({}, o, { method: 'GET', blob: true })),
  };

  // Server writes `data: strconv.Quote(payload)` (a JSON-quoted string).
  // Accept that, a JSON object, or a raw string defensively.
  function sseData(e) {
    const raw = e && e.data != null ? e.data : '';
    try {
      const parsed = JSON.parse(raw);
      if (parsed && typeof parsed === 'object') {
        return (
          ['message', 'content', 'text', 'delta', 'status']
            .map((k) => (typeof parsed[k] === 'string' ? parsed[k] : null))
            .find((v) => v != null) || JSON.stringify(parsed)
        );
      }
      return String(parsed == null ? '' : parsed);
    } catch (_) {
      return String(raw);
    }
  }

  // --------------------------------------------------------------------------
  // Persistent UI prefs (tab / sidebar / dock / client-only resolved flag)
  // --------------------------------------------------------------------------
  const LS_TAB = 'flowspace.activeTab.v1';
  const LS_SIDEBAR = 'flowspace.sidebarCollapsed.v1';
  const LS_DOCK = 'flowspace.uploadDock.v1';
  const LS_RESOLVED = 'flowspace.resolvedSessions.v1';
  // Client convention only: the API keeps SessionCreate.name optional. The
  // server replaces this default once with an agent-generated title.
  const DEFAULT_SESSION_NAME = 'New Session';
  const MENTION_MAX_RESULTS = 8;
  const MENTION_MAX_REFS = 16;
  // Engine-private directories written into the shared workspace tree by the
  // flowjet/soothe sync plane. The server (FLOWSPACE_HIDDEN_DIRS) is
  // authoritative; these built-ins are filtered client-side as well so an
  // older backend cannot leak them into the file list or the @ picker.
  const HIDDEN_DIR_NAMES = ['.workspace', '.soothe'];
  const isHiddenPath = (p) =>
    String(p || '')
      .split('/')
      .some((seg) => HIDDEN_DIR_NAMES.includes(seg));
  function loadJSON(key, fallback) {
    try {
      const raw = localStorage.getItem(key);
      return raw ? JSON.parse(raw) : fallback;
    } catch (_) {
      return fallback;
    }
  }
  function saveJSON(key, value) {
    try {
      localStorage.setItem(key, JSON.stringify(value));
    } catch (_) {
      /* quota / private */
    }
  }

  // --------------------------------------------------------------------------
  // State
  // --------------------------------------------------------------------------
  const state = {
    tab: 'sessions',
    workspaces: [],
    activeWorkspace: null, // workspace id
    sessions: [],
    activeSession: null, // session id
    // Transcripts are keyed by session id, NOT stored on session objects:
    // loadSessions() replaces `state.sessions` wholesale with API records
    // (which have no `messages` field), so any transcript cached on a session
    // object would be silently dropped on every list refresh.
    transcripts: new Map(), // session id → message array
    files: [],
    path: '',
    search: '',
    filter: 'all',
    sort: { key: 'name', dir: 1 },
    selected: new Set(), // selected file paths (relative to workspace root)
    lastSelectedPath: null, // anchor for shift-range selection
    eventSource: null,
    streamKey: '',
    pendingDelta: '',
    composerRefs: [], // structured workspace-file references for the next prompt
    fileIndex: null, // { workspaceId, files: [path] } cached recursive listing
    mention: null, // { query, start, items, active, loading } when the @ picker is open
    mentionSeq: 0, // invalidates in-flight index fetches when the query changes
    composing: false, // guards the first-message auto-create against double sends
  };
  let dockPrefs = Object.assign({ visible: true, collapsed: false }, loadJSON(LS_DOCK, {}) || {});
  let resolved = new Set(Array.isArray(loadJSON(LS_RESOLVED, [])) ? loadJSON(LS_RESOLVED, []) : []);
  const saveResolved = () => saveJSON(LS_RESOLVED, Array.from(resolved));

  const activeWs = () => state.workspaces.find((w) => w.id === state.activeWorkspace) || null;
  const currentSession = () => state.sessions.find((s) => s.id === state.activeSession) || null;
  const wsSessions = () => state.sessions;
  const messagesFor = (sid) => (sid ? state.transcripts.get(sid) || [] : []);
  const setMessagesFor = (sid, list) => {
    if (sid) state.transcripts.set(sid, Array.isArray(list) ? list : []);
  };
  const appendMessageFor = (sid, msg) => {
    if (!sid) return;
    const list = messagesFor(sid);
    list.push(msg);
    state.transcripts.set(sid, list);
  };
  const bytesUsed = () =>
    state.files.reduce((a, f) => a + (f.type === 'file' ? f.size || 0 : 0), 0);

  // ----- file selection ---------------------------------------------------
  // Selection is keyed by workspace-relative path. It is pruned on every
  // render so items moved/deleted out of view do not linger in the set.
  function sortedFiles() {
    return state.files.slice().sort((a, b) => {
      const ad = a.type === 'directory' ? 0 : 1;
      const bd = b.type === 'directory' ? 0 : 1;
      if (ad !== bd) return ad - bd;
      const r =
        state.sort.key === 'name'
          ? String(a.name).localeCompare(String(b.name))
          : state.sort.key === 'size'
            ? (a.size || 0) - (b.size || 0)
            : (Date.parse(a.lastModified) || 0) - (Date.parse(b.lastModified) || 0);
      return r * state.sort.dir;
    });
  }
  function pruneSelection() {
    const valid = new Set(state.files.map((f) => f.path));
    Array.from(state.selected).forEach((p) => {
      if (!valid.has(p)) state.selected.delete(p);
    });
    if (state.lastSelectedPath && !valid.has(state.lastSelectedPath)) state.lastSelectedPath = null;
  }
  function selectedFiles() {
    return state.files.filter((f) => state.selected.has(f.path));
  }
  function clearSelection() {
    state.selected.clear();
    state.lastSelectedPath = null;
    paintSelection();
  }
  // mode: 'toggle' (ctrl/cmd or checkbox), 'range' (shift), 'only' (plain).
  function toggleSelect(path, mode) {
    if (mode === 'range') {
      const arr = sortedFiles();
      const anchor = arr.findIndex((f) => f.path === state.lastSelectedPath);
      const end = arr.findIndex((f) => f.path === path);
      if (anchor === -1 || end === -1) {
        toggleSelect(path, 'only');
        return;
      }
      const [lo, hi] = anchor < end ? [anchor, end] : [end, anchor];
      for (let i = lo; i <= hi; i++) state.selected.add(arr[i].path);
      return;
    }
    if (mode === 'toggle') {
      if (state.selected.has(path)) state.selected.delete(path);
      else state.selected.add(path);
      state.lastSelectedPath = path;
      return;
    }
    // 'only': select just this item (plain click on a row body).
    state.selected = new Set([path]);
    state.lastSelectedPath = path;
  }
  function paintSelection() {
    const sel = state.selected;
    $$('#fileRows .ft-row').forEach((row) => {
      const on = sel.has(row.dataset.id);
      row.classList.toggle('is-selected', on);
      const cb = $('.ft-check input', row);
      if (cb) cb.checked = on;
    });
    const rows = $$('#fileRows .ft-row');
    const all = $('#selectAll');
    if (all) {
      all.checked = rows.length > 0 && rows.every((r) => sel.has(r.dataset.id));
      all.indeterminate = !all.checked && rows.some((r) => sel.has(r.dataset.id));
    }
    const bar = $('#selectionBar');
    if (bar) bar.hidden = sel.size === 0;
    const count = $('#selCount');
    if (count) {
      const bytes = state.files.reduce(
        (a, f) => a + (sel.has(f.path) && f.type === 'file' ? f.size || 0 : 0),
        0,
      );
      count.textContent = `${sel.size} selected${bytes ? ' · ' + fmtSize(bytes) : ''}`;
    }
  }

  // Backend statuses: idle | running | failed. Client-only: resolved.
  function statusClass(s) {
    const st = (s && s.status) || 'idle';
    if (isResolved(s.id)) return 'resolved';
    if (st === 'running') return 'active';
    return st; // idle | failed
  }
  function statusLabel(s) {
    if (!s) return 'idle';
    return isResolved(s.id) ? 'resolved' : s.status || 'idle';
  }
  function isResolved(sid) {
    return !!sid && resolved.has(sid);
  }

  // --------------------------------------------------------------------------
  // Overlays: toast, modal, popover
  // --------------------------------------------------------------------------
  function toast(msg, opts) {
    opts = opts || {};
    const el = document.createElement('div');
    el.className = 'toast';
    el.innerHTML =
      `<span class="toast-dot"></span><span class="toast-msg">${esc(msg)}</span>` +
      (opts.actionLabel ? `<button class="toast-action">${esc(opts.actionLabel)}</button>` : '') +
      `<button class="toast-x">${icon('x')}</button>`;
    $('#toasts').appendChild(el);
    const kill = () => {
      el.style.opacity = '0';
      el.style.transform = 'translateY(6px)';
      setTimeout(() => el.remove(), 180);
    };
    $('.toast-x', el).onclick = kill;
    if (opts.actionLabel)
      $('.toast-action', el).onclick = () => {
        opts.onAction && opts.onAction();
        kill();
      };
    setTimeout(kill, opts.actionLabel ? 6000 : 3200);
  }
  function reportError(err) {
    toast(err && err.message ? err.message : 'Request failed');
  }

  let modalResolve = null;
  function openModal(opts) {
    return new Promise((res) => {
      modalResolve = res;
      $('#modalTitle').textContent = opts.title;
      $('#modalDesc').textContent = opts.desc || '';
      $('#modalDesc').hidden = !opts.desc;
      $('#modalInput').value = opts.value || '';
      $('#modalInput').placeholder = opts.placeholder || '';
      $('#modalConfirm').textContent = opts.confirm || 'Save';
      $('#modalBackdrop').classList.add('is-open');
      setTimeout(() => {
        $('#modalInput').focus();
        $('#modalInput').select();
      }, 40);
    });
  }
  function closeModal(value) {
    $('#modalBackdrop').classList.remove('is-open');
    if (modalResolve) {
      const r = modalResolve;
      modalResolve = null;
      r(value);
    }
  }
  function confirmAction(message) {
    return window.confirm(message);
  }

  function popover(anchor, items) {
    const p = $('#popover');
    p.innerHTML = items
      .map((it, i) =>
        it.sep
          ? '<div class="pop-sep"></div>'
          : `<button class="pop-item ${it.danger ? 'danger' : ''}" data-i="${i}">${icon(it.icon || 'more')}<span>${esc(it.label)}</span></button>`,
      )
      .join('');
    const r = anchor.getBoundingClientRect();
    p.style.visibility = 'hidden';
    p.classList.add('is-open');
    const w = p.offsetWidth,
      h = p.offsetHeight;
    const left = Math.min(r.right - w + 16, window.innerWidth - w - 12);
    let top = r.bottom + 8;
    if (top + h > window.innerHeight - 12) top = r.top - h - 8;
    p.style.left = Math.max(12, left) + 'px';
    p.style.top = Math.max(12, top) + 'px';
    p.style.visibility = 'visible';
    p._items = items;
  }
  const isMobile = () => window.matchMedia('(max-width:900px)').matches;
  function closeOverlays() {
    $('#sidebar').classList.remove('is-open');
    $('#backdrop').classList.remove('is-open');
    $('#popover').classList.remove('is-open');
    if (state.mention) closeMention();
    if (isMobile()) $('#sidebarToggle').setAttribute('aria-expanded', 'false');
  }
  function copyText(text, label) {
    const done = () => toast(`${label} copied to clipboard`);
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done, () => toast('Copy failed'));
    } else {
      const ta = document.createElement('textarea');
      ta.value = text;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      try {
        document.execCommand('copy');
        done();
      } catch (_) {
        toast('Copy failed');
      }
      ta.remove();
    }
  }
  const folderPath = () =>
    (state.activeWorkspace ? 'workspaces/' + state.activeWorkspace : '') +
    (state.path ? '/' + state.path : '');

  // --------------------------------------------------------------------------
  // Renderers
  // --------------------------------------------------------------------------
  function renderWorkspaces() {
    $('#wsList').innerHTML =
      state.workspaces
        .map((w) => {
          const n = w.sessionCount != null ? w.sessionCount : '';
          return `<button class="ws-item ${w.id === state.activeWorkspace ? 'is-active' : ''}" data-ws="${esc(w.id)}">
        <span class="ws-icon">${icon('home')}</span>
        <span class="ws-text"><strong>${esc(w.name || w.id)}</strong><small>${n !== '' ? n + ' session' + (n === 1 ? '' : 's') + ' · ' : ''}synced</small></span>
        <span class="icon-btn sm ws-more" data-ws-more="${esc(w.id)}" data-pop title="More">${icon('more')}</span>
      </button>`;
        })
        .join('') || '<div class="empty-mini">No workspaces yet — create one to get started.</div>';
    $('#wsCount').textContent = state.workspaces.length;
    const used = bytesUsed();
    $('#storageValue').innerHTML = `<strong>${fmtSize(used)}</strong> <span>/ 2 GB</span>`;
    $('#storageBar').style.width =
      Math.max(4, Math.min(100, (used / (2 * 1024 * 1024 * 1024)) * 100)) + '%';
  }

  function filteredSessions() {
    const q = state.search.trim().toLowerCase();
    return state.sessions.filter((s) => (s.name || s.id).toLowerCase().includes(q));
  }
  function renderSessions() {
    const list = filteredSessions();
    $('#sessionList').innerHTML = list.length
      ? list
          .map(
            (s) => `
      <button class="session-card ${s.id === state.activeSession ? 'is-active' : ''}" data-id="${esc(s.id)}">
        <span class="sc-top"><strong>${esc(s.name || s.id)}</strong><span class="sc-time">${esc(fmtTime(s.lastUsedAt || s.createdAt))}</span></span>
        <span class="sc-preview">${isResolved(s.id) ? 'Resolved · read-only' : 'Open to view the conversation'}</span>
        <span class="sc-bottom">
          <span class="sc-status ${statusClass(s)}"><i></i>${esc(statusLabel(s))}</span>
        </span>
      </button>`,
          )
          .join('')
      : `<div class="empty-mini">${state.sessions.length ? 'No sessions match your search.' : 'Send your first message below to start a session.'}</div>`;
  }

  function msgHtml(m) {
    const isUser = m.role === 'user';
    const cls = m.role === 'error' ? 'msg error' : isUser ? 'msg user' : 'msg assistant';
    const who = m.role === 'error' ? 'error' : isUser ? 'You' : 'flowspace';
    // User messages stay plain text (escaped). Assistant/error responses are
    // rendered as markdown so headings, lists, code blocks, etc. display.
    const body = isUser ? esc(m.content) : renderMarkdown(m.content);
    return `<div class="${cls}">
      ${isUser ? '' : `<div class="msg-avatar">${m.role === 'error' ? '!' : 'FS'}</div>`}
      <div class="msg-body">
        <div class="msg-meta"><strong>${who}</strong><span>${esc(fmtTime(m.createdAt))}</span></div>
        <div class="bubble">${body}</div>
      </div>
    </div>`;
  }
  function setComposerEnabled(enabled) {
    $('#composer').classList.toggle('is-disabled', !enabled);
    $('#composerInput').disabled = !enabled;
    $('#sendBtn').disabled = !enabled;
    $('#attachBtn').disabled = !enabled;
    $('#mentionBtn').disabled = !enabled;
  }
  function setConvActionsEnabled(enabled) {
    ['cancelBtn', 'resetBtn', 'resolveBtn', 'convMore'].forEach((id) => {
      const el = $('#' + id);
      if (el) el.disabled = !enabled;
    });
  }
  function flashConvTitle() {
    const el = $('#convTitle');
    if (!el) return;
    el.classList.remove('title-flash');
    void el.offsetWidth; // restart the animation
    el.classList.add('title-flash');
  }
  function renderThread() {
    const s = currentSession();
    const parts = [];
    const thread = $('#thread');
    // Streaming bubbles / thinking notes / the typing indicator are appended
    // straight to #thread and are not part of the persisted transcript. Detach
    // and re-attach them around a full re-render so a mid-turn refresh cannot
    // wipe an in-progress reply.
    const sid = s ? s.id : null;
    const live = Array.from(thread.children).filter(
      (el) =>
        el.classList.contains('streaming') ||
        el.id === 'thinkingNote' ||
        el.querySelector('.bubble.typing'),
    );
    // Live nodes belong to one session only; never carry a half-written reply
    // into another session's thread (or into the zero-session welcome state).
    const keep = live.filter((el) => sid && el.dataset.sid === sid);
    live.forEach((el) => el.remove());
    if (!s) {
      const hasWs = !!state.activeWorkspace;
      thread.innerHTML = hasWs
        ? `<div class="welcome-thread"><div class="wt-icon">${icon('spark')}</div><h2>What are we working on?</h2><p>Write a message below to start your first session. Type <kbd>@</kbd> to reference a workspace file, or use the paperclip to upload one.</p><div class="wt-hints"><span>${icon('at')} Reference a file</span><span>${icon('attach')} Attach an upload</span></div></div>`
        : `<div class="empty-thread"><div class="et-icon">${icon('spark')}</div><strong>No workspace selected</strong><p>Create a workspace on the left to get started.</p></div>`;
      $('#convTitle').textContent = hasWs ? 'Start a conversation' : 'No workspace';
      $('#convStatus').className = 'status-pill mini idle';
      $('#convStatus').innerHTML = '<i></i> idle';
      // A workspace is enough to start: the first message creates the session.
      setComposerEnabled(hasWs && !state.composing);
      setConvActionsEnabled(false);
      $('#resolvedBanner').hidden = true;
      return;
    }
    setConvActionsEnabled(true);
    parts.push(
      `<div class="sys-note">Session started · ${esc(fmtTime(s.createdAt) || clock())}</div>`,
    );
    const msgs = messagesFor(s.id);
    msgs.forEach((m) => parts.push(msgHtml(m)));
    if (!msgs.length) {
      parts.push(
        `<div class="welcome-thread compact"><div class="wt-icon">${icon('spark')}</div><h2>Start the conversation</h2><p>Describe what you want to work on. Type <kbd>@</kbd> to reference a file in this workspace.</p></div>`,
      );
    }
    thread.innerHTML = parts.join('');
    keep.forEach((el) => thread.appendChild(el));
    thread.scrollTop = thread.scrollHeight;

    $('#convTitle').textContent = s.name || s.id;
    const sc = statusClass(s);
    $('#convStatus').className = 'status-pill mini ' + sc;
    $('#convStatus').innerHTML = `<i></i> ${esc(statusLabel(s))}`;
    const ro = isResolved(s.id);
    setComposerEnabled(!ro && s.status !== 'running' && !state.composing);
    $('#resolvedBanner').hidden = !ro;
    $('#resolveBtn').innerHTML = ro ? `${icon('refresh')} Reopen` : `${icon('check')} Resolve`;
  }

  // --------------------------------------------------------------------------
  // Composer references (@)
  // --------------------------------------------------------------------------
  function invalidateFileIndex() {
    state.fileIndex = null;
  }
  function renderComposerRefs() {
    const box = $('#composerRefs');
    if (!box) return;
    box.hidden = state.composerRefs.length === 0;
    box.innerHTML = state.composerRefs
      .map(
        (ref, i) =>
          `<span class="ref-chip" title="${esc(ref.path)}">${icon('file')}<span class="ref-name">${esc(baseName(ref.path))}</span><button data-ref-i="${i}" title="Remove reference" aria-label="Remove reference">${icon('x')}</button></span>`,
      )
      .join('');
  }
  function clearComposerRefs() {
    state.composerRefs = [];
    renderComposerRefs();
  }
  function addComposerRef(path) {
    const norm = normPath(path);
    if (!norm) return;
    if (state.composerRefs.some((r) => r.path === norm)) return;
    if (state.composerRefs.length >= MENTION_MAX_REFS) {
      toast(`At most ${MENTION_MAX_REFS} references per message`);
      return;
    }
    state.composerRefs.push({ type: 'workspace_file', path: norm });
    renderComposerRefs();
  }
  function closeMention() {
    state.mentionSeq++;
    state.mention = null;
    const panel = $('#mentionPanel');
    if (panel) panel.hidden = true;
  }
  // fileIndex is one recursive listing per workspace, fetched lazily on first
  // `@` and invalidated whenever the workspace or its file tree changes.
  async function ensureFileIndex() {
    const ws = state.activeWorkspace;
    if (!ws) return [];
    if (state.fileIndex && state.fileIndex.workspaceId === ws) return state.fileIndex.files;
    const data = await api.get(fileBase() + query({ recursive: true }), { silent: true });
    const entries = data && Array.isArray(data.entries) ? data.entries : [];
    const files = entries
      .filter((e) => e && e.type !== 'directory' && e.path)
      .map((e) => normPath(e.path))
      .filter((p) => p && !isHiddenPath(p));
    // Guard against a workspace switch while the request was in flight.
    if (state.activeWorkspace !== ws) return [];
    state.fileIndex = { workspaceId: ws, files };
    return files;
  }
  function mentionMatches(files, q) {
    const needle = q.trim().toLowerCase();
    const scored = files
      .map((p) => {
        const lower = p.toLowerCase();
        const idx = lower.indexOf(needle);
        if (idx < 0) return null;
        return { path: p, score: idx * 1000 + p.length };
      })
      .filter(Boolean)
      .sort((a, b) => a.score - b.score)
      .slice(0, MENTION_MAX_RESULTS);
    return scored.map((x) => x.path);
  }
  function renderMention() {
    const panel = $('#mentionPanel');
    const m = state.mention;
    if (!panel || !m) return;
    panel.hidden = false;
    panel.innerHTML =
      `<div class="mention-head"><span>Reference workspace file</span><span>↑↓ · Enter · Esc</span></div>` +
      (m.items.length
        ? m.items
            .map((p, i) => {
              const dir = p.includes('/') ? p.slice(0, p.lastIndexOf('/')) : 'workspace root';
              return `<button class="mention-item ${i === m.active ? 'is-active' : ''}" data-mention-i="${i}">${icon('file')}<span class="mi-path">${esc(p)}</span><span class="mi-dir">${esc(dir)}</span></button>`;
            })
            .join('')
        : `<div class="mention-empty">${m.loading ? 'Loading files…' : 'No matching files in this workspace'}</div>`);
  }
  function mentionContextAtCaret() {
    const el = $('#composerInput');
    const caret = el.selectionStart == null ? el.value.length : el.selectionStart;
    const before = el.value.slice(0, caret);
    // `@` starts a token only at the beginning or after whitespace; the token
    // itself may not contain whitespace or another `@`.
    const match = /(?:^|\s)@([^\s@]*)$/.exec(before);
    if (!match) return null;
    return { start: before.length - match[1].length - 1, query: match[1], caret };
  }
  async function updateMention() {
    const ctx = mentionContextAtCaret();
    if (!ctx || !state.activeWorkspace) {
      closeMention();
      return;
    }
    const prev = state.mention;
    const seq = ++state.mentionSeq;
    const ws = state.activeWorkspace;
    state.mention = {
      start: ctx.start,
      query: ctx.query,
      items: prev && prev.start === ctx.start ? prev.items : [],
      active: 0,
      loading: !prev || !state.fileIndex || state.fileIndex.workspaceId !== ws,
    };
    renderMention();
    try {
      const files = await ensureFileIndex();
      // Only the newest request may paint results; the user may have typed on.
      if (seq !== state.mentionSeq || state.activeWorkspace !== ws || !state.mention) return;
      state.mention.items = mentionMatches(files, state.mention.query);
      state.mention.loading = false;
      state.mention.active = 0;
      renderMention();
    } catch (err) {
      if (seq !== state.mentionSeq || !state.mention) return;
      state.mention.loading = false;
      renderMention();
      reportError(err);
    }
  }
  function openMentionAtCaret() {
    const el = $('#composerInput');
    if (!el || el.disabled) return;
    const caret = el.selectionStart == null ? el.value.length : el.selectionStart;
    const before = el.value.slice(0, caret);
    const needsSpace = before && !/\s$/.test(before);
    const insert = (needsSpace ? ' ' : '') + '@';
    el.value = before + insert + el.value.slice(caret);
    const pos = caret + insert.length;
    el.setSelectionRange(pos, pos);
    el.style.height = 'auto';
    el.style.height = Math.min(120, el.scrollHeight) + 'px';
    el.focus();
    updateMention();
  }
  function moveMention(delta) {
    const m = state.mention;
    if (!m || !m.items.length) return;
    m.active = (m.active + delta + m.items.length) % m.items.length;
    renderMention();
  }
  function chooseMention(i) {
    const m = state.mention;
    if (!m || !m.items[i]) return;
    const path = m.items[i];
    const el = $('#composerInput');
    const caret = el.selectionStart == null ? el.value.length : el.selectionStart;
    // Replace the typed `@query` token with the resolved `@path`; the chip is
    // the canonical reference and removing it also removes this token.
    const left = el.value.slice(0, m.start);
    const right = el.value.slice(caret);
    const insert = '@' + path + ' ';
    el.value = left + insert + right;
    const pos = left.length + insert.length;
    el.setSelectionRange(pos, pos);
    el.style.height = 'auto';
    el.style.height = Math.min(120, el.scrollHeight) + 'px';
    addComposerRef(path);
    closeMention();
    el.focus();
  }
  function renderCrumb() {
    const parts = state.path ? state.path.split('/').filter(Boolean) : [];
    let acc = '';
    let html =
      `${icon('home')}<span class="bc-sep">/</span><span>workspace</span><span class="bc-sep">/</span>` +
      `<button class="bc-crumb" data-path="">${esc(state.activeWorkspace || '')}</button>`;
    parts.forEach((seg) => {
      acc = acc ? acc + '/' + seg : seg;
      html += `<span class="bc-sep">/</span><button class="bc-crumb" data-path="${esc(acc)}">${esc(seg)}</button>`;
    });
    $('#breadcrumb').innerHTML = html;
    $('#fileFootPath').textContent = '/' + folderPath();
  }

  function renderFiles() {
    pruneSelection();
    const arr = sortedFiles();
    $('#fileRows').innerHTML = arr.length
      ? arr
          .map((f) => {
            const isDir = f.type === 'directory';
            return `<div class="ft-row" data-id="${esc(f.path)}" data-type="${esc(f.type)}" data-name="${esc(f.name)}" draggable="true">
        <label class="ft-check" title="Select ${esc(f.name)}"><input type="checkbox" data-role="select"><span class="ft-check-box"></span></label>
        <div class="ft-col name">
          <span class="file-ic ${isDir ? 'folder' : ''}">${icon(isDir ? 'folder' : 'file')}</span>
          <span class="file-name">${esc(f.name)}</span>
          ${isDir ? '<span class="file-tag">folder</span>' : ''}
        </div>
        <div class="ft-col size mono">${isDir ? '—' : fmtSize(f.size)}</div>
        <div class="ft-col mod">${esc(fmtTime(f.lastModified) || '—')}</div>
        <div class="ft-col actions">
          <button class="icon-btn sm" data-act="move" title="Move to folder">${icon('move')}</button>
          <button class="icon-btn sm" data-act="rename" title="Rename">${icon('pencil')}</button>
          <button class="icon-btn sm" data-act="${isDir ? 'open' : 'download'}" title="${isDir ? 'Open folder' : 'Download'}">${icon(isDir ? 'chevron-right' : 'download')}</button>
          <button class="icon-btn sm danger" data-act="delete" title="Delete">${icon('trash')}</button>
        </div>
      </div>`;
          })
          .join('')
      : `<div class="ft-empty" data-role="empty"><span class="fe-ic">${icon('upload')}</span><strong>This folder is empty</strong><span>Drop files here to upload, or click to browse</span></div>`;
    $('#fileSummary').textContent =
      `${arr.length} item${arr.length === 1 ? '' : 's'} · ${fmtSize(bytesUsed())}`;
    $$('.ft-head .sort-caret').forEach((el) => (el.textContent = '↕'));
    const active = $(`.ft-head [data-sort="${state.sort.key}"] .sort-caret`);
    if (active) active.textContent = state.sort.dir === 1 ? '↑' : '↓';
    paintSelection();
    renderCrumb();
  }

  function updateChrome() {
    const w = activeWs();
    const name = w ? w.name || w.id : 'flowspace';
    const n = state.sessions.length;
    $('#crumbWorkspace').textContent = name;
    $('#eyebrowWs').textContent = name.toUpperCase();
    $('#pageTitle').innerHTML = `${esc(name)} <span class="live-dot"></span>`;
    $('#pageSubtitle').textContent = w
      ? `${n} session${n === 1 ? '' : 's'} · synced just now`
      : 'Create a workspace to get started';
    $('#segSessionsCount').textContent = n;
    $('#segFilesCount').textContent = state.files.length;
    $('#primaryAction').innerHTML = !w
      ? `${icon('plus')} New workspace`
      : state.tab === 'sessions'
        ? `${icon('plus')} New session`
        : `${icon('upload')} Upload files`;
    renderWorkspaces();
  }
  function renderAll() {
    renderWorkspaces();
    renderSessions();
    renderThread();
    renderComposerRefs();
    renderFiles();
    updateChrome();
  }

  function switchTab(tab) {
    state.tab = tab;
    closeMention();
    $$('.seg').forEach((b) => {
      const on = b.dataset.tab === tab;
      b.classList.toggle('is-active', on);
      b.setAttribute('aria-selected', String(on));
    });
    $('#view-sessions').classList.toggle('is-hidden', tab !== 'sessions');
    $('#view-files').classList.toggle('is-hidden', tab !== 'files');
    // The session search lives in the tabbar row now; only show it on sessions.
    const tbs = $('#tabbarSessionSearch');
    if (tbs) tbs.hidden = tab !== 'sessions';
    const v = tab === 'sessions' ? $('#view-sessions') : $('#view-files');
    v.classList.remove('view-enter');
    void v.offsetWidth;
    v.classList.add('view-enter');
    saveJSON(LS_TAB, tab);
    updateChrome();
  }

  // --------------------------------------------------------------------------
  // Data loading
  // --------------------------------------------------------------------------
  async function loadIdentity() {
    const pill = $('#healthPill');
    try {
      await api.get('/me');
      if (pill) {
        pill.className = 'status-pill online';
        pill.innerHTML = '<i></i> online';
      }
    } catch (_) {
      if (pill) {
        pill.className = 'status-pill offline';
        pill.innerHTML = '<i></i> offline';
      }
    }
  }
  async function loadWorkspaces() {
    try {
      const data = await api.get('/workspaces' + query({ limit: 100 }));
      state.workspaces = data && Array.isArray(data.workspaces) ? data.workspaces : [];
    } catch (err) {
      state.workspaces = [];
      reportError(err);
    }
    if (!state.workspaces.find((w) => w.id === state.activeWorkspace)) {
      state.activeWorkspace = state.workspaces.length ? state.workspaces[0].id : null;
    }
    renderWorkspaces();
  }
  async function loadSessions() {
    if (!state.activeWorkspace) {
      state.sessions = [];
      renderSessions();
      return;
    }
    const wsId = state.activeWorkspace;
    try {
      const data = await api.get(sessionBase(), { silent: true });
      if (state.activeWorkspace !== wsId) return; // stale guard
      state.sessions = data && Array.isArray(data.sessions) ? data.sessions : [];
      // Never prune the transcript cache here: a transient empty/failed list
      // must not erase in-memory history. Deletion is handled explicitly by
      // deleteActiveSession(), and the cache is bounded by session count.
    } catch (err) {
      if (state.activeWorkspace === wsId) state.sessions = [];
      reportError(err);
    }
    if (!state.sessions.find((s) => s.id === state.activeSession)) {
      state.activeSession = state.sessions.length ? state.sessions[0].id : null;
    }
    renderSessions();
  }
  async function loadMessages() {
    const sid = state.activeSession;
    if (!sid) return;
    const wsId = state.activeWorkspace;
    try {
      const data = await api.get(sessionUrl(sid) + '/messages', { silent: true });
      if (state.activeWorkspace !== wsId || state.activeSession !== sid) return;
      // Write into the id-keyed cache, never onto a session object: a
      // concurrent loadSessions() may already have replaced that object.
      setMessagesFor(sid, data && Array.isArray(data.messages) ? data.messages : []);
      renderThread();
    } catch (err) {
      reportError(err);
    }
  }
  function normPath(p) {
    return String(p || '')
      .replace(/^\/+/, '')
      .replace(/\/+$/, '');
  }
  function joinPath(base, name) {
    const b = normPath(base);
    return b ? b + '/' + name : name;
  }
  function baseName(p) {
    const s = normPath(p);
    return s.slice(s.lastIndexOf('/') + 1);
  }
  async function loadFiles() {
    // Every file mutation funnels through a listing refresh; the @ index is
    // rebuilt lazily on the next picker open.
    invalidateFileIndex();
    if (!state.activeWorkspace) {
      state.files = [];
      renderFiles();
      return;
    }
    const wsId = state.activeWorkspace,
      path = normPath(state.path);
    try {
      const data = await api.get(fileBase() + query({ path, recursive: false }), { silent: true });
      if (state.activeWorkspace !== wsId || normPath(state.path) !== path) return;
      const entries = data && Array.isArray(data.entries) ? data.entries : [];
      state.files = entries
        .filter((e) => e && e.path && !isHiddenPath(normPath(e.path)))
        .map((e) => ({
          path: normPath(e.path),
          name: baseName(e.path),
          type: e.type,
          size: e.size,
          lastModified: e.lastModified,
        }));
    } catch (err) {
      if (state.activeWorkspace === wsId) state.files = [];
      reportError(err);
    }
    renderFiles();
  }
  async function refreshActive() {
    closeEventSource();
    state.pendingDelta = '';
    await Promise.all([loadSessions(), loadFiles()]);
    const s = currentSession();
    if (s) {
      await loadMessages();
      connectEvents();
    } else renderThread();
    updateChrome();
  }
  async function selectWorkspace(id) {
    if (!state.workspaces.find((w) => w.id === id)) return;
    state.activeWorkspace = id;
    state.path = '';
    state.search = '';
    state.activeSession = null;
    closeMention();
    clearComposerRefs();
    invalidateFileIndex();
    clearSelection();
    state.sessions = [];
    state.files = [];
    $('#sessionSearch').value = '';
    $('#pathInput').value = '';
    renderAll();
    closeOverlays();
    await refreshActive();
  }

  // --------------------------------------------------------------------------
  // SSE streaming
  // --------------------------------------------------------------------------
  function closeEventSource() {
    if (state.eventSource) {
      try {
        state.eventSource.close();
      } catch (_) {}
      state.eventSource = null;
    }
  }
  function finishStream() {
    const div = $('#thread .msg.streaming');
    if (div) div.classList.remove('streaming');
    const note = $('#thinkingNote');
    if (note) note.remove();
    state.pendingDelta = '';
  }
  function appendDelta(text) {
    const thread = $('#thread');
    let div = thread.querySelector('.msg.streaming');
    if (!div) {
      div = document.createElement('div');
      div.className = 'msg assistant streaming';
      div.dataset.sid = state.activeSession || '';
      div.innerHTML = `<div class="msg-avatar">FS</div><div class="msg-body"><div class="msg-meta"><strong>flowspace</strong><span>${clock()}</span></div><div class="bubble"></div></div>`;
      thread.appendChild(div);
    }
    state.pendingDelta += String(text);
    // Render the accumulated delta as markdown so formatting appears live.
    // Falls back to escaped text if rendering yields nothing usable.
    const rendered = renderMarkdown(state.pendingDelta);
    $('.bubble', div).innerHTML = rendered || esc(state.pendingDelta);
    thread.scrollTop = thread.scrollHeight;
  }
  function showThinking(text) {
    let note = $('#thinkingNote');
    if (!text) {
      if (note) note.remove();
      return;
    }
    if (!note) {
      note = document.createElement('div');
      note.id = 'thinkingNote';
      note.className = 'sys-note thinking-note';
      note.dataset.sid = state.activeSession || '';
      $('#thread').appendChild(note);
    }
    note.textContent = text;
    $('#thread').scrollTop = $('#thread').scrollHeight;
  }
  function connectEvents() {
    closeEventSource();
    const s = currentSession();
    if (!s || typeof EventSource === 'undefined') return;
    const wsId = state.activeWorkspace,
      sid = s.id;
    const key = wsId + '|' + sid;
    state.streamKey = key;
    finishStream();
    let es;
    try {
      es = new EventSource(API_BASE + sessionUrl(sid) + '/events');
    } catch (err) {
      toast('Cannot open event stream');
      return;
    }
    state.eventSource = es;
    const isCurrent = () =>
      state.streamKey === key && state.activeWorkspace === wsId && state.activeSession === sid;
    es.addEventListener('delta', (e) => {
      if (isCurrent()) appendDelta(sseData(e));
    });
    es.addEventListener('thinking_step', (e) => {
      if (isCurrent()) showThinking(sseData(e));
    });
    es.addEventListener('status', (e) => {
      if (!isCurrent()) return;
      const st = sseData(e);
      const cur = currentSession();
      if (cur) cur.status = st;
      // Do NOT call renderThread() here: status events arrive mid-turn and a
      // full re-render would wipe the streaming .msg.streaming bubble. Update
      // just the status pill + session list instead.
      const pill = $('#convStatus');
      if (pill && cur) {
        pill.className = 'status-pill mini ' + statusClass(cur);
        pill.innerHTML = `<i></i> ${esc(statusLabel(cur))}`;
      }
      renderSessions();
      updateChrome();
    });
    es.addEventListener('session_updated', (e) => {
      if (!isCurrent()) return;
      // Server writes strconv.Quote(JSON string); sseData() unwraps the first
      // JSON layer, so the payload still needs one parse to get the object.
      let name = '';
      try {
        const payload = JSON.parse(sseData(e));
        if (payload && typeof payload === 'object') name = String(payload.name || '');
      } catch (_) {
        /* malformed payload: fall through to the authoritative refresh */
      }
      if (name && isCurrent()) {
        const cur = currentSession();
        if (cur) cur.name = name;
        $('#convTitle').textContent = name;
        renderSessions();
        flashConvTitle();
      }
      // The session resource is authoritative; SSE is best-effort. Reconcile
      // from the server so a stale/manual name cannot disagree with the UI.
      loadSessions().then(() => {
        if (!isCurrent()) return;
        const cur = currentSession();
        if (cur && cur.name) $('#convTitle').textContent = cur.name;
      });
    });
    es.addEventListener('complete', () => {
      if (!isCurrent()) return;
      finishStream();
      const cur = currentSession();
      if (cur) cur.status = 'idle';
      renderSessions();
      updateChrome();
      loadMessages(); // reconcile with the persisted transcript (renders thread)
      // The agent-generated title arrives after `complete` and SSE delivery is
      // non-blocking; a short refresh makes the list authoritative even when
      // the `session_updated` event was dropped.
      setTimeout(() => {
        if (isCurrent()) loadSessions();
      }, 2500);
    });
    es.addEventListener('error', (e) => {
      if (!isCurrent()) return;
      const msg = e && e.data ? sseData(e) : '';
      finishStream();
      const cur = currentSession();
      if (cur) cur.status = 'failed';
      if (msg) toast('Session error: ' + msg);
      renderSessions();
      updateChrome();
      loadMessages();
    });
  }

  // --------------------------------------------------------------------------
  // Actions: workspaces / sessions / chat
  // --------------------------------------------------------------------------
  async function createWorkspace() {
    const v = await openModal({
      title: 'New workspace',
      desc: 'Workspaces keep sessions and files isolated.',
      placeholder: 'e.g. research-q4',
      confirm: 'Create workspace',
    });
    if (!v) return;
    try {
      const ws = await api.post('/workspaces', { name: v });
      toast(`Workspace “${ws.name || ws.id}” created`);
      await loadWorkspaces();
      if (ws && ws.id) await selectWorkspace(ws.id);
    } catch (err) {
      reportError(err);
    }
  }
  async function renameWorkspace(id) {
    const w = state.workspaces.find((x) => x.id === id);
    if (!w) return;
    const v = await openModal({
      title: 'Rename workspace',
      value: w.name || w.id,
      confirm: 'Rename',
    });
    if (!v || v === (w.name || w.id)) return;
    try {
      await api.patch(wsUrl(id), { name: v });
      toast('Workspace renamed');
      await loadWorkspaces();
      updateChrome();
    } catch (err) {
      reportError(err);
    }
  }
  async function deleteWorkspace(id) {
    const w = state.workspaces.find((x) => x.id === id);
    if (!w) return;
    if (
      !confirmAction(
        `Delete "${w.name || w.id}"? This cancels active sessions and permanently removes its files. This cannot be undone.`,
      )
    )
      return;
    try {
      await api.del(wsUrl(id));
      toast('Workspace deleted');
      state.activeWorkspace = null;
      await loadWorkspaces();
      if (state.activeWorkspace) await selectWorkspace(state.activeWorkspace);
      else {
        renderAll();
      }
    } catch (err) {
      reportError(err);
    }
  }

  // createSession creates a default-named session. No modal: the name is
  // generated by the agent after the first turn (or renamed manually later).
  // `quiet` suppresses the toast for the first-message auto-create path.
  async function createSession(quiet) {
    if (!state.activeWorkspace) return null;
    try {
      const s = await api.post(sessionBase(), { name: DEFAULT_SESSION_NAME });
      if (!s || !s.id) return null;
      if (!quiet) toast(`Session “${s.name || s.id}” created`);
      state.activeSession = s.id;
      await loadSessions();
      await selectSession(s.id);
      return s;
    } catch (err) {
      reportError(err);
      return null;
    }
  }
  async function newSession() {
    if (!state.activeWorkspace) {
      await createWorkspace();
      return;
    }
    closeMention();
    clearComposerRefs();
    await createSession(false);
  }
  async function renameSession() {
    const s = currentSession();
    if (!s) return;
    const current = s.name || s.id;
    const v = await openModal({
      title: 'Rename session',
      desc: 'A custom name is never overwritten by the automatic title.',
      value: current,
      placeholder: 'Session name',
      confirm: 'Rename',
    });
    if (!v || v === current) return;
    try {
      const updated = await api.patch(sessionUrl(s.id), { name: v });
      s.name = (updated && updated.name) || v;
      renderSessions();
      renderThread();
      toast('Session renamed');
      await loadSessions();
    } catch (err) {
      reportError(err);
    }
  }
  async function selectSession(id) {
    if (!state.activeWorkspace) return;
    state.activeSession = id;
    state.pendingDelta = '';
    closeEventSource();
    renderSessions();
    const s = currentSession();
    if (s) {
      // Keep the cached transcript visible while the authoritative copy loads;
      // clearing it here would blank the thread on every session switch.
      renderThread();
      await loadMessages();
      connectEvents();
    }
  }
  function deleteActiveSession() {
    const s = currentSession();
    if (!s) return;
    if (!confirmAction(`Delete "${s.name || s.id}"? This removes its transcript permanently.`))
      return;
    (async () => {
      try {
        await api.del(sessionUrl(s.id));
        toast('Session deleted');
        closeEventSource();
        state.transcripts.delete(s.id);
        state.pendingDelta = '';
        resolved.delete(s.id);
        saveResolved();
        state.activeSession = null;
        await loadSessions();
        const first = state.sessions[0];
        if (first) await selectSession(first.id);
        else renderThread();
        updateChrome();
      } catch (err) {
        reportError(err);
      }
    })();
  }
  async function sendMessage() {
    if (state.composing || !state.activeWorkspace) return;
    const el = $('#composerInput'),
      text = el.value.trim();
    if (!text) return;
    const refs = state.composerRefs.map((r) => ({ type: r.type, path: r.path }));
    state.composing = true;
    setComposerEnabled(false);
    let sent = false;
    try {
      // ChatGPT-style start: the first message creates the session itself.
      let s = currentSession();
      if (!s) {
        const created = await createSession(true);
        if (!created) return;
        s = currentSession();
        if (!s) return;
      }
      if (isResolved(s.id) || s.status === 'running') return;
      el.value = '';
      el.style.height = 'auto';
      clearComposerRefs();
      closeMention();
      appendMessageFor(s.id, {
        role: 'user',
        content: text,
        createdAt: new Date().toISOString(),
      });
      s.status = 'running';
      sent = true;
      renderThread();
      renderSessions();
      updateChrome();
      // typing indicator
      const typing = document.createElement('div');
      typing.className = 'msg assistant';
      typing.dataset.sid = s.id;
      typing.innerHTML = `<div class="msg-avatar">FS</div><div class="msg-body"><div class="msg-meta"><strong>flowspace</strong><span>typing</span></div><div class="bubble typing"><i></i><i></i><i></i></div></div>`;
      $('#thread').appendChild(typing);
      $('#thread').scrollTop = $('#thread').scrollHeight;
      try {
        const body = { message: text };
        if (refs.length) body.references = refs;
        await api.post(sessionUrl(s.id) + '/prompt', body);
        typing.remove();
        if (!state.eventSource) connectEvents();
      } catch (err) {
        typing.remove();
        s.status = 'failed';
        appendMessageFor(s.id, {
          role: 'error',
          content: (err && err.message) || 'Prompt failed',
          createdAt: new Date().toISOString(),
        });
        renderThread();
        renderSessions();
        reportError(err);
      }
    } finally {
      state.composing = false;
      if (!sent)
        renderThread(); // pre-send failure: restore the welcome state
      else {
        // A running turn stays disabled; a failed prompt re-enables editing.
        const cur = currentSession();
        setComposerEnabled(!!cur && !isResolved(cur.id) && cur.status !== 'running');
      }
    }
  }
  async function cancelTurn() {
    const s = currentSession();
    if (!s) return;
    try {
      await api.post(sessionUrl(s.id) + '/cancel', {});
      s.status = 'idle';
      finishStream();
      renderThread();
      renderSessions();
      updateChrome();
      toast('Run cancelled');
    } catch (err) {
      reportError(err);
    }
  }
  async function resetSession() {
    const s = currentSession();
    if (!s) return;
    if (
      !confirmAction(
        'Reset this session? The transcript is cleared, but workspace files are preserved.',
      )
    )
      return;
    try {
      await api.post(sessionUrl(s.id) + '/reset', {});
      setMessagesFor(s.id, []);
      s.status = 'idle';
      closeEventSource();
      finishStream();
      renderThread();
      renderSessions();
      toast('Session transcript cleared');
      connectEvents();
    } catch (err) {
      reportError(err);
    }
  }
  function toggleResolve() {
    const s = currentSession();
    if (!s) return;
    if (resolved.has(s.id)) {
      resolved.delete(s.id);
      toast('Session reopened');
    } else {
      resolved.add(s.id);
      toast('Session marked as resolved');
    }
    saveResolved();
    renderSessions();
    renderThread();
    updateChrome();
  }
  function copyTranscript() {
    const s = currentSession();
    if (!s) {
      toast('No transcript to copy');
      return;
    }
    const text = messagesFor(s.id)
      .filter((m) => m.role !== 'system')
      .map(
        (m) => `${m.role === 'user' ? 'You' : 'flowspace'} (${fmtTime(m.createdAt)}): ${m.content}`,
      )
      .join('\n\n');
    copyText(text || s.name || s.id, 'Transcript');
  }

  // --------------------------------------------------------------------------
  // Files actions
  // --------------------------------------------------------------------------
  async function navigateTo(path) {
    state.path = normPath(path);
    clearSelection();
    $('#pathInput').value = state.path ? state.path + '/' : '';
    await loadFiles();
  }
  async function newFolder() {
    if (!state.activeWorkspace) {
      await createWorkspace();
      return;
    }
    const v = await openModal({
      title: 'New folder',
      desc: 'Created inside the current workspace folder.',
      placeholder: 'e.g. references',
      confirm: 'Create folder',
    });
    if (!v) return;
    try {
      await api.post(wsUrl(state.activeWorkspace, '/files/mkdir'), {
        path: joinPath(state.path, v),
      });
      toast(`Folder “${v}” created`);
      await loadFiles();
      updateChrome();
    } catch (err) {
      reportError(err);
    }
  }
  async function downloadFile(path) {
    try {
      const blob = await api.download(
        wsUrl(state.activeWorkspace, '/files/content') + query({ path }),
      );
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = baseName(path) || 'download';
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (err) {
      reportError(err);
    }
  }

  async function renameFile(row) {
    const from = row.dataset.id;
    const v = await openModal({
      title: 'Rename item',
      desc: 'Enter a new name (or a path to move it).',
      value: from,
      confirm: 'Rename',
    });
    if (!v) return;
    const to = normPath(v);
    if (!to || to === from) return;
    try {
      await api.post(wsUrl(state.activeWorkspace, '/files/move'), { from, to });
      toast('Renamed to ' + to);
      clearSelection();
      await loadFiles();
    } catch (err) {
      reportError(err);
    }
  }

  // Move a set of source paths into a destination folder ('' = workspace root).
  // Each item keeps its base name; collisions are reported per item.
  async function movePaths(paths, destDir) {
    const dest = normPath(destDir);
    const ok = [],
      fail = [];
    for (const from of paths) {
      const to = joinPath(dest, baseName(from));
      if (to === from) continue;
      // Refuse to move a folder into itself / its own subtree.
      if (to === from || to.startsWith(from + '/')) {
        fail.push(from);
        continue;
      }
      try {
        await api.post(wsUrl(state.activeWorkspace, '/files/move'), { from, to });
        ok.push(from);
      } catch (err) {
        fail.push(from);
        reportError(err);
      }
    }
    if (ok.length)
      toast(`Moved ${ok.length} item${ok.length === 1 ? '' : 's'} to ${dest || 'workspace root'}`);
    if (fail.length && !ok.length)
      toast(`Could not move ${fail.length} item${fail.length === 1 ? '' : 's'}`);
    clearSelection();
    await loadFiles();
    updateChrome();
    return { ok, fail };
  }

  async function deleteSelected() {
    await deletePaths(selectedFiles());
  }

  async function deletePaths(items) {
    if (!items.length) return;
    const hasDir = items.some((f) => f.type === 'directory');
    const label =
      items.length === 1
        ? `"${items[0].path}"${hasDir ? ' and ALL of its contents' : ''}`
        : `${items.length} selected items${hasDir ? ' (including folders and ALL their contents)' : ''}`;
    if (!confirmAction(`Delete ${label}? This cannot be undone.`)) return;
    let ok = 0;
    for (const f of items) {
      try {
        await api.del(fileBase() + query({ path: f.path, recursive: f.type === 'directory' }));
        ok++;
      } catch (err) {
        reportError(err);
      }
    }
    if (ok) toast(`Deleted ${ok} item${ok === 1 ? '' : 's'}`);
    clearSelection();
    await loadFiles();
    updateChrome();
  }

  // ----- move-to dialog ----------------------------------------------------
  // A small folder browser backed by the non-recursive listing endpoint. It
  // lets the user pick any destination folder in the workspace without typing
  // a raw path, and supports creating a new folder in place.
  const moveDialog = {
    paths: [],
    dir: '',
    isOpen: false,
    resolve: null,
    reqId: 0,
    open(paths) {
      this.paths = paths.slice();
      this.dir = normPath(state.path);
      this.isOpen = true;
      const n = this.paths.length;
      $('#moveTitle').textContent = n === 1 ? 'Move item' : `Move ${n} items`;
      $('#moveDesc').textContent =
        n === 1
          ? `Choose a destination folder for “${baseName(this.paths[0])}”.`
          : `Choose a destination folder for the ${n} selected items.`;
      $('#moveBackdrop').classList.add('is-open');
      this.render();
      return new Promise((res) => {
        this.resolve = res;
      });
    },
    close(value) {
      this.isOpen = false;
      $('#moveBackdrop').classList.remove('is-open');
      if (this.resolve) {
        const r = this.resolve;
        this.resolve = null;
        r(value);
      }
    },
    render() {
      const dir = this.dir;
      const reqId = ++this.reqId;
      // breadcrumb
      const parts = dir ? dir.split('/').filter(Boolean) : [];
      let acc = '';
      let html = `<button data-mc="">${icon('home')} workspace</button>`;
      parts.forEach((seg, i) => {
        acc = acc ? acc + '/' + seg : seg;
        if (i === parts.length - 1)
          html += `<span class="mc-sep">/</span><span class="mc-cur">${esc(seg)}</span>`;
        else
          html += `<span class="mc-sep">/</span><button data-mc="${esc(acc)}">${esc(seg)}</button>`;
      });
      $('#moveCrumb').innerHTML = html;
      $('#moveDest').textContent = dir || 'workspace root';
      // A non-recursive listing of the current dir yields its immediate child
      // folders (both explicit markers and virtual key-prefix directories).
      const list = $('#moveList');
      list.innerHTML = '<div class="move-empty">Loading folders…</div>';
      api
        .get(fileBase() + query({ path: dir, recursive: false }), { silent: true })
        .then((data) => {
          if (!this.isOpen || reqId !== this.reqId) return; // closed / navigated away
          const entries = data && Array.isArray(data.entries) ? data.entries : [];
          // Exclude directories that are the items being moved or live inside
          // them (moving a folder into its own subtree is invalid).
          const childDirs = entries.filter(
            (e) =>
              e.type === 'directory' &&
              !this.paths.some((p) => e.path === p || e.path.startsWith(p + '/')),
          );
          childDirs.sort((a, b) => String(a.path).localeCompare(String(b.path)));
          list.innerHTML = childDirs.length
            ? childDirs
                .map(
                  (e) =>
                    `<button class="move-row" data-mp="${esc(normPath(e.path))}">${icon('folder')}<span class="mr-name">${esc(baseName(e.path))}</span><span class="mr-go">open ${icon('chevron-right')}</span></button>`,
                )
                .join('')
            : '<div class="move-empty">No subfolders here — you can move to this folder.</div>';
        })
        .catch((err) => {
          if (this.isOpen && reqId === this.reqId)
            list.innerHTML = `<div class="move-empty">${esc(err.message || 'Failed to load')}</div>`;
        });
    },
    async newFolder() {
      const v = await openModal({
        title: 'New folder',
        desc: `Created inside ${this.dir || 'the workspace root'}.`,
        placeholder: 'e.g. references',
        confirm: 'Create folder',
      });
      if (!v) return;
      try {
        await api.post(wsUrl(state.activeWorkspace, '/files/mkdir'), {
          path: joinPath(this.dir, v),
        });
        toast(`Folder “${v}” created`);
        this.render();
      } catch (err) {
        reportError(err);
      }
    },
  };

  function openMoveDialog(paths) {
    if (!paths.length) return Promise.resolve(null);
    return moveDialog.open(paths).then((dest) => {
      if (dest == null) return null;
      return movePaths(paths, dest);
    });
  }

  // --------------------------------------------------------------------------
  // Upload dock — real XHR PUTs with live progress
  // --------------------------------------------------------------------------
  let uploads = [];
  const udNodes = new Map();
  function persistDock() {
    saveJSON(LS_DOCK, dockPrefs);
  }
  function udStatusText(u) {
    if (u.status === 'done') return 'Uploaded · ' + fmtSize(u.size);
    if (u.status === 'canceled') return 'Cancelled at ' + Math.floor(u.progress) + '%';
    if (u.status === 'error') return u.error || 'Upload failed';
    return (
      'Uploading · ' + fmtSize(Math.round((u.size * u.progress) / 100)) + ' / ' + fmtSize(u.size)
    );
  }
  function paintUdNode(u) {
    let node = udNodes.get(u.id);
    if (!node) {
      node = document.createElement('div');
      node.className = 'ud-item';
      node.dataset.id = u.id;
      node.innerHTML = `<span class="ud-file-ic">${icon('file')}</span>
        <div class="ud-item-main">
          <div class="ud-item-top"><span class="ud-name"></span><span class="ud-pct"></span></div>
          <div class="ud-track"><i></i></div>
          <div class="ud-item-bot"><span class="ud-status"></span><span class="ud-ws"></span></div>
        </div>
        <button class="ud-item-btn" data-ud-act=""></button>`;
      udNodes.set(u.id, node);
    }
    node.className = 'ud-item is-' + u.status;
    $('.ud-name', node).textContent = u.name;
    $('.ud-pct', node).textContent =
      u.status === 'done'
        ? '100%'
        : u.status === 'canceled' || u.status === 'error'
          ? '—'
          : Math.floor(u.progress) + '%';
    $('.ud-track i', node).style.width = u.progress + '%';
    $('.ud-status', node).textContent = udStatusText(u);
    $('.ud-ws', node).textContent = u.ws;
    const btn = $('.ud-item-btn', node);
    const act =
      u.status === 'uploading'
        ? 'cancel'
        : u.status === 'canceled' || u.status === 'error'
          ? 'retry'
          : 'remove';
    if (btn.dataset.udAct !== act) {
      btn.dataset.udAct = act;
      btn.title =
        act === 'cancel' ? 'Cancel upload' : act === 'retry' ? 'Retry upload' : 'Remove from list';
      btn.innerHTML = icon(act === 'retry' ? 'refresh' : 'x');
    }
    return node;
  }
  function renderDock() {
    const dock = $('#uploadDock'),
      cap = $('#udCapsule'),
      list = $('#udList');
    const has = uploads.length > 0;
    const running = uploads.filter((u) => u.status === 'uploading').length;
    const overall = uploads.length
      ? Math.round(
          uploads.reduce((a, u) => a + (u.status === 'uploading' ? u.progress : 100), 0) /
            uploads.length,
        )
      : 0;
    $('#udSub').textContent = has
      ? `${uploads.length} file${uploads.length > 1 ? 's' : ''} · ${running ? running + ' uploading' : 'settled'}`
      : 'No active uploads';
    $('#udOverallBar').style.width = overall + '%';
    const alive = new Set(uploads.map((u) => u.id));
    udNodes.forEach((node, id) => {
      if (!alive.has(id)) {
        node.remove();
        udNodes.delete(id);
      }
    });
    uploads.forEach((u) => {
      const node = paintUdNode(u);
      if (node.parentNode !== list) list.appendChild(node);
    });
    const emptyEl = list.querySelector('.empty-mini');
    if (!has && !emptyEl) list.innerHTML = '<div class="empty-mini">No uploads yet.</div>';
    if (has && emptyEl) emptyEl.remove();
    dock.classList.toggle('is-collapsed', !!dockPrefs.collapsed);
    const cIcon = dockPrefs.collapsed ? 'chevron-up' : 'chevron-down';
    if ($('#udCollapse').dataset.ic !== cIcon) {
      $('#udCollapse').innerHTML = icon(cIcon);
      $('#udCollapse').dataset.ic = cIcon;
    }
    $('#udClear').hidden = !uploads.some((u) => u.status !== 'uploading');
    const showDock = has && dockPrefs.visible !== false;
    dock.hidden = !showDock;
    document.body.classList.toggle('dock-open', showDock);
    document.body.classList.toggle('dock-min', has && !showDock);
    $('#udCapText').textContent = running
      ? `${running} uploading`
      : `${uploads.length} upload${uploads.length > 1 ? 's' : ''} settled`;
    $('#udCapPct').textContent = running ? overall + '%' : '';
    cap.hidden = !has || showDock;
  }
  function uploadOne(u) {
    u.status = 'uploading';
    u.progress = 0;
    u.error = '';
    renderDock();
    const path = wsUrl(u.ws, '/files/content') + query({ path: joinPath(u.dir, u.name) });
    const xhr = new XMLHttpRequest();
    u.xhr = xhr;
    xhr.open('PUT', API_BASE + path);
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) {
        u.progress = Math.min(99, Math.round((e.loaded / e.total) * 100));
        renderDock();
      }
    };
    xhr.onload = () => {
      u.xhr = null;
      if (xhr.status >= 200 && xhr.status < 300) {
        u.status = 'done';
        u.progress = 100;
        toast(`Upload complete · ${u.name}`);
        renderDock();
        loadFiles();
        updateChrome();
      } else {
        let msg = xhr.status + ' upload failed';
        try {
          const p = JSON.parse(xhr.responseText);
          if (p && p.message) msg = p.message;
        } catch (_) {}
        u.status = 'error';
        u.error = msg;
        renderDock();
        reportError(new Error(msg));
      }
    };
    xhr.onerror = () => {
      u.xhr = null;
      u.status = 'error';
      u.error = 'Network error';
      renderDock();
    };
    xhr.onabort = () => {
      u.xhr = null;
    };
    xhr.send(u.file);
  }
  function enqueueUploads(fileList, destDir) {
    const arr = Array.from(fileList || []);
    if (!arr.length) return;
    if (!state.activeWorkspace) {
      toast('Create a workspace first');
      return;
    }
    const dir = destDir === undefined ? normPath(state.path) : normPath(destDir);
    arr.forEach((f) =>
      uploads.unshift({
        id: uid(),
        name: f.name,
        size: f.size || 0,
        ws: state.activeWorkspace,
        dir,
        file: f,
        progress: 0,
        status: 'uploading',
        xhr: null,
        error: '',
      }),
    );
    dockPrefs.visible = true;
    dockPrefs.collapsed = false;
    persistDock();
    renderDock();
    toast(
      `${arr.length} file${arr.length > 1 ? 's' : ''} queued · uploading to ${dir || 'workspace root'}`,
    );
    // start each upload (newest first)
    arr
      .slice()
      .reverse()
      .forEach((f) => {
        const u = uploads.find((x) => x.file === f);
        if (u) uploadOne(u);
      });
  }

  // --------------------------------------------------------------------------
  // Sidebar collapse
  // --------------------------------------------------------------------------
  function setSidebarCollapsed(collapsed) {
    $('.app').classList.toggle('sidebar-collapsed', collapsed);
    const t = $('#sidebarToggle');
    t.classList.toggle('is-active', collapsed && !isMobile());
    t.setAttribute(
      'aria-expanded',
      String(isMobile() ? $('#sidebar').classList.contains('is-open') : !collapsed),
    );
    t.title = isMobile() ? 'Toggle sidebar' : collapsed ? 'Expand sidebar' : 'Collapse sidebar';
    saveJSON(LS_SIDEBAR, collapsed);
  }

  // --------------------------------------------------------------------------
  // Event bindings
  // --------------------------------------------------------------------------
  $$('.seg').forEach((b) => b.addEventListener('click', () => switchTab(b.dataset.tab)));

  $('#udList').addEventListener('click', (e) => {
    const btn = e.target.closest('[data-ud-act]');
    if (!btn) return;
    const id = btn.closest('.ud-item').dataset.id;
    const u = uploads.find((x) => x.id === id);
    if (!u) return;
    const act = btn.dataset.udAct;
    if (act === 'cancel') {
      if (u.xhr) u.xhr.abort();
      u.status = 'canceled';
      toast(`Cancelled · ${u.name}`);
    } else if (act === 'retry') {
      uploadOne(u);
      toast(`Retrying · ${u.name}`);
    } else if (act === 'remove') {
      uploads = uploads.filter((x) => x.id !== id);
    }
    renderDock();
  });
  $('#udClear').onclick = () => {
    uploads = uploads.filter((u) => u.status === 'uploading');
    renderDock();
  };
  $('#udCollapse').onclick = () => {
    dockPrefs.collapsed = !dockPrefs.collapsed;
    persistDock();
    renderDock();
  };
  $('#udClose').onclick = () => {
    dockPrefs.visible = false;
    persistDock();
    renderDock();
  };
  $('#udCapsule').onclick = () => {
    dockPrefs.visible = true;
    dockPrefs.collapsed = false;
    persistDock();
    renderDock();
  };

  $('#primaryAction').onclick = () => {
    if (!state.activeWorkspace) {
      createWorkspace();
      return;
    }
    state.tab === 'sessions' ? newSession() : $('#fileInput').click();
  };
  $('#backdrop').onclick = closeOverlays;

  $('#sidebarToggle').onclick = () => {
    if (isMobile()) {
      const on = $('#sidebar').classList.toggle('is-open');
      $('#backdrop').classList.toggle('is-open', on);
      $('#sidebarToggle').setAttribute('aria-expanded', String(on));
      return;
    }
    setSidebarCollapsed(!$('.app').classList.contains('sidebar-collapsed'));
  };
  window.addEventListener('resize', () => {
    const collapsed = $('.app').classList.contains('sidebar-collapsed');
    $('#sidebarToggle').classList.toggle('is-active', collapsed && !isMobile());
    $('#sidebarToggle').setAttribute(
      'aria-expanded',
      String(isMobile() ? $('#sidebar').classList.contains('is-open') : !collapsed),
    );
    $('#sidebarToggle').title = isMobile()
      ? 'Toggle sidebar'
      : collapsed
        ? 'Expand sidebar'
        : 'Collapse sidebar';
    if (!isMobile()) {
      $('#sidebar').classList.remove('is-open');
      $('#backdrop').classList.remove('is-open');
    }
  });

  $('#modalCancel').onclick = () => closeModal(null);
  $('#modalConfirm').onclick = () => closeModal($('#modalInput').value.trim() || null);
  $('#modalBackdrop').onclick = (e) => {
    if (e.target === $('#modalBackdrop')) closeModal(null);
  };
  $('#modalInput').addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      $('#modalConfirm').click();
    }
  });

  $('#popover').addEventListener('click', (e) => {
    const b = e.target.closest('.pop-item');
    if (!b) return;
    const it = $('#popover')._items[Number(b.dataset.i)];
    $('#popover').classList.remove('is-open');
    it && it.onClick && it.onClick();
  });
  document.addEventListener('click', (e) => {
    if (!e.target.closest('#popover') && !e.target.closest('[data-pop]'))
      $('#popover').classList.remove('is-open');
  });

  $('#wsList').addEventListener('click', (e) => {
    const more = e.target.closest('[data-ws-more]');
    if (more) {
      const id = more.dataset.wsMore;
      popover(more, [
        { label: 'Rename workspace', icon: 'pencil', onClick: () => renameWorkspace(id) },
        {
          label: 'Copy workspace path',
          icon: 'copy',
          onClick: () => copyText('workspaces/' + id, 'Workspace path'),
        },
        { sep: true },
        {
          label: 'Delete workspace',
          icon: 'trash',
          danger: true,
          onClick: () => deleteWorkspace(id),
        },
      ]);
      return;
    }
    const item = e.target.closest('.ws-item');
    if (!item) return;
    const id = item.dataset.ws;
    if (id === state.activeWorkspace) return;
    selectWorkspace(id);
    toast(`Switched to “${id}”`);
  });
  $('#newWsBtn').onclick = createWorkspace;

  $('#sessionList').addEventListener('click', (e) => {
    const card = e.target.closest('.session-card');
    if (!card) return;
    selectSession(card.dataset.id);
  });
  $('#sessionSearch').addEventListener('input', (e) => {
    state.search = e.target.value;
    renderSessions();
  });
  $('#addSessionBtn').onclick = newSession;
  $('#newSessionFoot').onclick = newSession;

  $('#cancelBtn').onclick = cancelTurn;
  $('#resetBtn').onclick = resetSession;
  $('#resolveBtn').onclick = toggleResolve;
  $('#reopenLink').onclick = toggleResolve;
  $('#sendBtn').onclick = sendMessage;
  $('#composerInput').addEventListener('keydown', (e) => {
    const m = state.mention;
    if (m && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
      e.preventDefault();
      moveMention(e.key === 'ArrowDown' ? 1 : -1);
      return;
    }
    if (m && (e.key === 'Enter' || e.key === 'Tab') && !e.shiftKey) {
      e.preventDefault();
      if (m.items.length) chooseMention(m.active);
      else closeMention();
      return;
    }
    if (e.key === 'Escape' && m) {
      e.preventDefault();
      e.stopPropagation();
      closeMention();
      return;
    }
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      sendMessage();
    }
  });
  $('#composerInput').addEventListener('input', (e) => {
    e.target.style.height = 'auto';
    e.target.style.height = Math.min(120, e.target.scrollHeight) + 'px';
    updateMention();
  });
  $('#composerInput').addEventListener('click', () => updateMention());
  $('#mentionBtn').onclick = openMentionAtCaret;
  $('#mentionPanel').addEventListener('mousedown', (e) => {
    const item = e.target.closest('[data-mention-i]');
    if (item) {
      e.preventDefault(); // keep the textarea caret/selection intact
      chooseMention(Number(item.dataset.mentionI));
    }
  });
  $('#composerRefs').addEventListener('click', (e) => {
    const btn = e.target.closest('[data-ref-i]');
    if (!btn) return;
    const i = Number(btn.dataset.refI);
    const ref = state.composerRefs[i];
    if (!ref) return;
    state.composerRefs.splice(i, 1);
    // Keep the visible text and the structured chip in sync.
    const el = $('#composerInput');
    const token = '@' + ref.path;
    const at = el.value.indexOf(token);
    if (at >= 0) {
      const tail = at + token.length;
      const drop = el.value.slice(tail).startsWith(' ') ? 1 : 0;
      el.value = el.value.slice(0, at) + el.value.slice(tail + drop);
    }
    renderComposerRefs();
    el.focus();
  });
  document.addEventListener('click', (e) => {
    if (
      state.mention &&
      !e.target.closest('#mentionPanel') &&
      !e.target.closest('#mentionBtn') &&
      !e.target.closest('#composerInput')
    ) {
      closeMention();
    }
  });
  $('#attachBtn').onclick = () => $('#fileInput').click();

  $('#convMore').onclick = (e) =>
    popover(e.currentTarget, [
      { label: 'Rename session', icon: 'pencil', onClick: renameSession },
      { label: 'Copy transcript', icon: 'copy', onClick: copyTranscript },
      { label: 'Reset session', icon: 'refresh', onClick: resetSession },
      { sep: true },
      { label: 'Delete session', icon: 'trash', danger: true, onClick: deleteActiveSession },
    ]);
  $('#headMore').onclick = (e) =>
    popover(e.currentTarget, [
      {
        label: 'Copy workspace path',
        icon: 'copy',
        onClick: () => copyText('workspaces/' + (state.activeWorkspace || ''), 'Workspace path'),
      },
      {
        label: 'Refresh view',
        icon: 'refresh',
        onClick: () => {
          refreshActive();
          toast('View refreshed');
        },
      },
    ]);
  $('#filesMore').onclick = (e) =>
    popover(e.currentTarget, [
      {
        label: 'Select all',
        icon: 'check-square',
        onClick: () => {
          state.files.forEach((f) => state.selected.add(f.path));
          paintSelection();
        },
      },
      {
        label: 'Copy folder path',
        icon: 'copy',
        onClick: () => copyText(folderPath(), 'Folder path'),
      },
      {
        label: 'Refresh listing',
        icon: 'refresh',
        onClick: () => {
          loadFiles();
          toast('Listing refreshed');
        },
      },
    ]);

  $('#uploadBtn').onclick = () => $('#fileInput').click();
  $('#fileInput').addEventListener('change', (e) => {
    enqueueUploads(e.target.files);
    e.target.value = '';
  });
  // ----- drag-drop upload onto the file table -------------------------------
  // The file table itself acts as the drop zone. When external files are
  // dragged over the table (but not over a specific folder row), a drop
  // overlay appears prompting "Drop to upload into this folder". Row-level
  // highlighting for folder-targeted uploads is handled by the fileRows
  // dragover listener below.
  const fdz = $('#fileDropZone');
  const dropOverlay = $('#dropOverlay');
  let dragDepth = 0;
  fdz.addEventListener('dragenter', (e) => {
    if (!isExternalDrag(e)) return;
    e.preventDefault();
    dragDepth++;
    // Only show the overlay if not hovering directly over a file row —
    // row-level highlights handle folder-targeted drops.
    if (!e.target.closest('.ft-row')) dropOverlay.hidden = false;
  });
  fdz.addEventListener('dragover', (e) => {
    if (!isExternalDrag(e)) return;
    e.preventDefault();
  });
  fdz.addEventListener('dragleave', (e) => {
    if (!isExternalDrag(e)) return;
    e.preventDefault();
    dragDepth = Math.max(0, dragDepth - 1);
    if (dragDepth > 0) return;
    dropOverlay.hidden = true;
  });
  fdz.addEventListener('drop', (e) => {
    if (!isExternalDrag(e)) return;
    e.preventDefault();
    dragDepth = 0;
    dropOverlay.hidden = true;
    // If the drop target is a folder row, the fileRows drop handler will
    // route the upload into that folder. Only enqueue here for non-row drops.
    if (!e.target.closest('.ft-row')) enqueueUploads(e.dataTransfer.files);
  });
  window.addEventListener('dragover', (e) => e.preventDefault());
  window.addEventListener('drop', (e) => e.preventDefault());

  $('#newFolderBtn').onclick = newFolder;

  // ----- multi-select ------------------------------------------------------
  $('#selectAll').addEventListener('change', (e) => {
    if (e.target.checked) state.files.forEach((f) => state.selected.add(f.path));
    else clearSelection();
    paintSelection();
  });
  $('#selClear').onclick = () => clearSelection();
  $('#selMove').onclick = () => openMoveDialog(Array.from(state.selected));
  $('#selDownload').onclick = () => {
    const files = selectedFiles().filter((f) => f.type === 'file');
    if (!files.length) {
      toast('No files in selection to download');
      return;
    }
    files.forEach((f, i) => setTimeout(() => downloadFile(f.path), i * 250));
    toast(`Downloading ${files.length} file${files.length === 1 ? '' : 's'}`);
  };
  $('#selDelete').onclick = deleteSelected;

  // ----- move-to dialog bindings -------------------------------------------
  $('#moveCancel').onclick = () => moveDialog.close(null);
  $('#moveConfirm').onclick = () => moveDialog.close(moveDialog.dir);
  $('#moveNewFolder').onclick = () => moveDialog.newFolder();
  $('#moveBackdrop').onclick = (e) => {
    if (e.target === $('#moveBackdrop')) moveDialog.close(null);
  };
  $('#moveCrumb').addEventListener('click', (e) => {
    const b = e.target.closest('[data-mc]');
    if (!b) return;
    moveDialog.dir = normPath(b.dataset.mc);
    moveDialog.render();
  });
  $('#moveList').addEventListener('click', (e) => {
    const r = e.target.closest('[data-mp]');
    if (!r) return;
    moveDialog.dir = normPath(r.dataset.mp);
    moveDialog.render();
  });

  // ----- file rows: click (select / actions) --------------------------------
  $('#fileRows').addEventListener('click', async (e) => {
    // The empty-folder state doubles as a browse-to-upload affordance.
    if (e.target.closest('.ft-empty')) {
      $('#fileInput').click();
      return;
    }
    const row = e.target.closest('.ft-row');
    if (!row) return;
    const id = row.dataset.id;
    // Action buttons take priority and never change the selection.
    const btn = e.target.closest('[data-act]');
    if (btn) {
      const act = btn.dataset.act;
      if (act === 'open') {
        await navigateTo(id);
        toast(`Opened ${row.dataset.name}/`);
      } else if (act === 'download') downloadFile(id);
      else if (act === 'move') openMoveDialog([id]);
      else if (act === 'rename') renameFile(row);
      else if (act === 'delete') deletePaths([{ path: id, type: row.dataset.type }]);
      return;
    }
    // Checkbox (or its label/box) toggles an individual item (shift = range).
    const cb = e.target.closest('.ft-check');
    if (cb) {
      e.preventDefault(); // we own the checked state via paintSelection()
      toggleSelect(id, e.shiftKey ? 'range' : 'toggle');
      paintSelection();
      return;
    }
    // Clicking the row body: ctrl/cmd toggles, shift extends range, plain selects.
    if (e.metaKey || e.ctrlKey) toggleSelect(id, 'toggle');
    else if (e.shiftKey) toggleSelect(id, 'range');
    else toggleSelect(id, 'only');
    paintSelection();
  });

  // ----- double-click: open folder / download file --------------------------
  $('#fileRows').addEventListener('dblclick', (e) => {
    if (e.target.closest('.ft-check') || e.target.closest('[data-act]')) return;
    const row = e.target.closest('.ft-row');
    if (!row) return;
    e.preventDefault(); // avoid selecting the row text on double-click
    if (row.dataset.type === 'directory') navigateTo(row.dataset.id);
    else downloadFile(row.dataset.id);
  });

  // ----- right-click context menu -------------------------------------------
  // popover() only needs getBoundingClientRect; a synthetic anchor positions
  // the menu at the pointer.
  const pointerAnchor = (x, y) => ({
    getBoundingClientRect: () => ({
      left: x,
      top: y,
      right: x + 2,
      bottom: y + 2,
      width: 0,
      height: 0,
    }),
  });
  $('#fileRows').addEventListener('contextmenu', (e) => {
    e.preventDefault();
    const row = e.target.closest('.ft-row');
    if (!row) {
      popover(pointerAnchor(e.clientX, e.clientY), [
        { label: 'New folder', icon: 'plus', onClick: newFolder },
        { label: 'Upload files', icon: 'upload', onClick: () => $('#fileInput').click() },
        { sep: true },
        {
          label: 'Select all',
          icon: 'check-square',
          onClick: () => {
            state.files.forEach((f) => state.selected.add(f.path));
            paintSelection();
          },
        },
        { label: 'Refresh listing', icon: 'refresh', onClick: () => loadFiles() },
      ]);
      return;
    }
    // Right-clicking an unselected row makes it the sole selection (like the
    // desktop convention); otherwise the whole selection is acted on.
    const id = row.dataset.id;
    if (!state.selected.has(id)) {
      toggleSelect(id, 'only');
      paintSelection();
    }
    const isDir = row.dataset.type === 'directory';
    popover(row, [
      isDir
        ? { label: 'Open folder', icon: 'chevron-right', onClick: () => navigateTo(id) }
        : { label: 'Download', icon: 'download', onClick: () => downloadFile(id) },
      {
        label: 'Move to…',
        icon: 'move',
        onClick: () => openMoveDialog(Array.from(state.selected)),
      },
      { label: 'Rename', icon: 'pencil', onClick: () => renameFile(row) },
      {
        label: 'Copy path',
        icon: 'copy',
        onClick: () => copyText(folderPath() + '/' + baseName(id), 'Path'),
      },
      { sep: true },
      { label: 'Delete', icon: 'trash', danger: true, onClick: () => deletePaths(selectedFiles()) },
    ]);
  });

  // ----- drag & drop -------------------------------------------------------
  // Three flavours:
  //   * internal: dragging one or more selected rows onto a folder row or a
  //     breadcrumb crumb moves them there.
  //   * external: dragging OS files onto a folder row, a breadcrumb crumb, the
  //     empty-folder state (or the dropzone) uploads them into that folder.
  //   * multi-item drags show a "N items" badge as the drag image.
  let dragPaths = null;
  let dragBadge = null;
  const clearDropTargets = () =>
    $$('.is-drop-target').forEach((el) => el.classList.remove('is-drop-target'));
  function removeDragBadge() {
    if (dragBadge) {
      dragBadge.remove();
      dragBadge = null;
    }
  }
  function isExternalDrag(e) {
    const types = e.dataTransfer && e.dataTransfer.types;
    return types && Array.from(types).indexOf('Files') !== -1;
  }
  $('#fileRows').addEventListener('dragstart', (e) => {
    const row = e.target.closest('.ft-row');
    if (!row) return;
    const id = row.dataset.id;
    if (!state.selected.has(id)) {
      clearSelection();
      state.selected.add(id);
      state.lastSelectedPath = id;
      paintSelection();
    }
    dragPaths = Array.from(state.selected);
    e.dataTransfer.effectAllowed = 'move';
    try {
      e.dataTransfer.setData('text/plain', dragPaths.join('\n'));
    } catch (_) {}
    row.classList.add('is-dragging');
    // A count badge beats the default single-row drag image for multi-select.
    if (dragPaths.length > 1) {
      const badge = document.createElement('div');
      badge.className = 'drag-badge';
      badge.textContent = dragPaths.length + ' item' + (dragPaths.length === 1 ? '' : 's');
      badge.style.left = e.clientX + 'px';
      badge.style.top = e.clientY + 'px';
      document.body.appendChild(badge);
      dragBadge = badge;
      try {
        e.dataTransfer.setDragImage(badge, 16, 16);
      } catch (_) {}
    }
  });
  $('#fileRows').addEventListener('dragend', () => {
    dragPaths = null;
    clearDropTargets();
    removeDragBadge();
    $$('#fileRows .is-dragging').forEach((el) => el.classList.remove('is-dragging'));
  });
  $('#fileRows').addEventListener('dragover', (e) => {
    const row = e.target.closest('.ft-row');
    if (!row) {
      // Empty area of the table (incl. the empty-folder state): accept
      // external uploads into the current folder.
      if (isExternalDrag(e)) {
        e.preventDefault();
        e.dataTransfer.dropEffect = 'copy';
        clearDropTargets();
        const empty = $('#fileRows .ft-empty');
        if (empty) empty.classList.add('is-drop-target');
      }
      return;
    }
    if (isExternalDrag(e)) {
      // External files may be dropped on a folder (upload into it) or on any
      // row (upload into the current folder) — the row is just a highlight.
      e.preventDefault();
      e.dataTransfer.dropEffect = 'copy';
      clearDropTargets();
      row.classList.add('is-drop-target');
      return;
    }
    if (!dragPaths) return;
    const target = row.dataset.id;
    const valid =
      row.dataset.type === 'directory' &&
      !dragPaths.includes(target) &&
      !dragPaths.some((p) => target.startsWith(p + '/'));
    if (!valid) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    clearDropTargets();
    row.classList.add('is-drop-target');
  });
  $('#fileRows').addEventListener('dragleave', (e) => {
    const row = e.target.closest('.ft-row');
    if (row && !row.contains(e.relatedTarget)) row.classList.remove('is-drop-target');
  });
  $('#fileRows').addEventListener('drop', (e) => {
    const row = e.target.closest('.ft-row');
    if (!row) {
      if (isExternalDrag(e) && e.dataTransfer.files && e.dataTransfer.files.length) {
        e.preventDefault();
        e.stopPropagation();
        clearDropTargets();
        enqueueUploads(e.dataTransfer.files, normPath(state.path));
      }
      return;
    }
    e.preventDefault();
    e.stopPropagation();
    clearDropTargets();
    if (isExternalDrag(e) && e.dataTransfer.files && e.dataTransfer.files.length) {
      const dest = row.dataset.type === 'directory' ? row.dataset.id : normPath(state.path);
      enqueueUploads(e.dataTransfer.files, dest);
      return;
    }
    if (dragPaths && row.dataset.type === 'directory') {
      const dest = row.dataset.id;
      const paths = dragPaths.filter((p) => p !== dest && !dest.startsWith(p + '/'));
      dragPaths = null;
      if (paths.length) movePaths(paths, dest);
    }
  });
  // Dropping selected rows onto a breadcrumb crumb moves them up/into that
  // folder; dropping OS files uploads them into it.
  $('#breadcrumb').addEventListener('dragover', (e) => {
    const b = e.target.closest('.bc-crumb');
    if (!b) return;
    if (isExternalDrag(e)) {
      e.preventDefault();
      e.dataTransfer.dropEffect = 'copy';
      clearDropTargets();
      b.classList.add('is-drop-target');
      return;
    }
    if (!dragPaths) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    clearDropTargets();
    b.classList.add('is-drop-target');
  });
  $('#breadcrumb').addEventListener('dragleave', (e) => {
    const b = e.target.closest('.bc-crumb');
    if (b && !b.contains(e.relatedTarget)) b.classList.remove('is-drop-target');
  });
  $('#breadcrumb').addEventListener('drop', (e) => {
    const b = e.target.closest('.bc-crumb');
    if (!b) return;
    e.preventDefault();
    e.stopPropagation();
    clearDropTargets();
    const dest = normPath(b.dataset.path);
    if (isExternalDrag(e) && e.dataTransfer.files && e.dataTransfer.files.length) {
      enqueueUploads(e.dataTransfer.files, dest);
      return;
    }
    if (!dragPaths) return;
    const paths = dragPaths.filter((p) => p !== dest && !dest.startsWith(p + '/'));
    dragPaths = null;
    if (paths.length) movePaths(paths, dest);
  });
  document.addEventListener('dragend', () => {
    dragPaths = null;
    clearDropTargets();
    removeDragBadge();
    $$('#fileRows .is-dragging').forEach((el) => el.classList.remove('is-dragging'));
  });

  $('#breadcrumb').addEventListener('click', (e) => {
    const b = e.target.closest('.bc-crumb');
    if (!b) return;
    navigateTo(b.dataset.path);
  });
  $('#pathInput').addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      const v = e.target.value.trim();
      navigateTo(v);
      toast(v ? `Navigated to ${v}` : 'Back to workspace root');
      e.target.blur();
    }
  });
  $$('.ft-head [data-sort]').forEach((b) =>
    b.addEventListener('click', () => {
      const k = b.dataset.sort;
      if (state.sort.key === k) state.sort.dir *= -1;
      else {
        state.sort.key = k;
        state.sort.dir = 1;
      }
      renderFiles();
    }),
  );

  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      if ($('#modalBackdrop').classList.contains('is-open')) closeModal(null);
      else if ($('#moveBackdrop').classList.contains('is-open')) moveDialog.close(null);
      else if ($('#popover').classList.contains('is-open'))
        $('#popover').classList.remove('is-open');
      else if (state.mention) closeMention();
      else if (state.tab === 'files' && state.selected.size) clearSelection();
      else closeOverlays();
    }
    // Enter confirms the move-to dialog (the generic modal handles its own
    // Enter while its input is focused).
    if (
      e.key === 'Enter' &&
      $('#moveBackdrop').classList.contains('is-open') &&
      !$('#modalBackdrop').classList.contains('is-open') &&
      !(document.activeElement && document.activeElement.tagName === 'INPUT')
    ) {
      e.preventDefault();
      moveDialog.close(moveDialog.dir);
    }
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      (state.tab === 'sessions' ? $('#sessionSearch') : $('#pathInput')).focus();
    }
    // Ctrl/Cmd+A selects all files when the files tab is focused (and no text
    // input is being edited).
    if (
      (e.metaKey || e.ctrlKey) &&
      e.key.toLowerCase() === 'a' &&
      state.tab === 'files' &&
      !$('#moveBackdrop').classList.contains('is-open') &&
      !$('#modalBackdrop').classList.contains('is-open') &&
      !/^(INPUT|TEXTAREA)$/.test(document.activeElement.tagName)
    ) {
      e.preventDefault();
      state.files.forEach((f) => state.selected.add(f.path));
      paintSelection();
    }
    // Files-tab keyboard navigation: arrows move the selection (shift
    // extends), Enter opens/downloads, Backspace goes up one level.
    const filesNav =
      state.tab === 'files' &&
      !$('#moveBackdrop').classList.contains('is-open') &&
      !$('#modalBackdrop').classList.contains('is-open') &&
      !$('#popover').classList.contains('is-open') &&
      !/^(INPUT|TEXTAREA)$/.test(document.activeElement.tagName);
    if (filesNav && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
      e.preventDefault();
      const arr = sortedFiles();
      if (!arr.length) return;
      const cur = arr.findIndex((f) => f.path === state.lastSelectedPath);
      const step = e.key === 'ArrowDown' ? 1 : -1;
      const next =
        cur === -1
          ? step > 0
            ? 0
            : arr.length - 1
          : Math.min(arr.length - 1, Math.max(0, cur + step));
      if (e.shiftKey && cur !== -1) {
        for (let i = Math.min(cur, next); i <= Math.max(cur, next); i++)
          state.selected.add(arr[i].path);
      } else {
        state.selected = new Set([arr[next].path]);
      }
      state.lastSelectedPath = arr[next].path;
      paintSelection();
      const rowEl = $(`#fileRows .ft-row[data-id="${CSS.escape(arr[next].path)}"]`);
      if (rowEl) rowEl.scrollIntoView({ block: 'nearest' });
      return;
    }
    if (filesNav && e.key === 'Enter') {
      const items = selectedFiles();
      if (items.length === 1) {
        e.preventDefault();
        if (items[0].type === 'directory') navigateTo(items[0].path);
        else downloadFile(items[0].path);
      }
      return;
    }
    if (filesNav && e.key === 'Backspace' && state.path) {
      e.preventDefault();
      navigateTo(normPath(state.path.split('/').slice(0, -1).join('/')));
    }
  });

  // --------------------------------------------------------------------------
  // Init
  // --------------------------------------------------------------------------
  (async function init() {
    renderAll();
    renderDock();
    const hashTab =
      location.hash === '#files' || location.hash === '#sessions' ? location.hash.slice(1) : null;
    const savedTab = loadJSON(LS_TAB, null);
    switchTab(hashTab || (savedTab === 'files' ? 'files' : 'sessions'));
    setSidebarCollapsed(loadJSON(LS_SIDEBAR, false) === true);
    loadIdentity();
    await loadWorkspaces();
    if (state.activeWorkspace) await selectWorkspace(state.activeWorkspace);
    else {
      renderAll();
    }
  })();
})();
