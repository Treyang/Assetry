'use strict';
(function () {
  var NOTES_KEY = 'notes', COLORS = ['paper', 'amber', 'sage', 'rose', 'sky'], SVG_NS = 'http://www.w3.org/2000/svg';
  var COLOR_LABELS = { paper: '原纸', amber: '暖黄', sage: '苔绿', rose: '浅粉', sky: '晴蓝' };
  var PATHS = {
    pin: ['M12 17v5', 'M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 1 1 0 0 0 1-1V4a1 1 0 0 0-1-1H8a1 1 0 0 0-1 1v1a1 1 0 0 0 1 1 1 1 0 0 1 1 1z'],
    left: ['M19 12H5', 'M12 19l-7-7 7-7'], right: ['M5 12h14', 'M12 5l7 7-7 7'],
    trash: ['M3 6h18', 'M19 6v14a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V6', 'M8 6V4a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2'],
    check: ['M5 13l4 4L19 7'], plus: ['M12 5v14', 'M5 12h14'],
    inbox: ['M3 12h4l2.5 4h5L17 12h4', 'M4 5h16a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1z']
  };
  var a = window.assetry, page = (document.body && document.body.dataset && document.body.dataset.page) || '';
  var $ = function (id) { return document.getElementById(id); };
  var pad2 = function (n) { return n < 10 ? '0' + n : String(n); };
  var safeColor = function (c) { return COLORS.indexOf(c) >= 0 ? c : 'paper'; };
  var el = function (tag, props) {
    var e = document.createElement(tag);
    if (typeof props === 'string') { if (props) e.className = props; }
    else if (props) Object.keys(props).forEach(function (k) {
      var v = props[k];
      if (v == null || v === false) return;
      if (k === 'cls') e.className = v;
      else if (k === 'text') e.textContent = v;
      else if (k === 'on') Object.keys(v).forEach(function (ev) { e.addEventListener(ev, v[ev]); });
      else if (k === 'data') Object.keys(v).forEach(function (dk) { e.dataset[dk] = v[dk]; });
      else if (k === 'attrs') Object.keys(v).forEach(function (ak) { if (v[ak] != null) e.setAttribute(ak, String(v[ak])); });
      else e[k] = v;
    });
    for (var i = 2; i < arguments.length; i++) {
      var c = arguments[i];
      if (c != null && c !== false) e.appendChild(typeof c === 'string' ? document.createTextNode(c) : c);
    }
    return e;
  };
  var makeIcon = function (name, size) {
    size = size || 14;
    var svg = document.createElementNS(SVG_NS, 'svg');
    [['viewBox', '0 0 24 24'], ['width', size], ['height', size], ['fill', 'none'], ['stroke', 'currentColor'],
      ['stroke-width', size <= 16 ? '1.6' : '2'], ['stroke-linecap', 'round'], ['stroke-linejoin', 'round'], ['aria-hidden', 'true']
    ].forEach(function (kv) { svg.setAttribute(kv[0], String(kv[1])); });
    svg.classList.add('qn-icon');
    (PATHS[name] || []).forEach(function (d) {
      var p = document.createElementNS(SVG_NS, 'path'); p.setAttribute('d', d); svg.appendChild(p);
    });
    return svg;
  };
  var stamp = function (d) {
    return d.getFullYear() + pad2(d.getMonth() + 1) + pad2(d.getDate()) + '-' + pad2(d.getHours()) + pad2(d.getMinutes()) + pad2(d.getSeconds());
  };
  var sortNotes = function (ns) {
    return ns.slice().sort(function (x, y) { return !!x.pinned !== !!y.pinned ? (x.pinned ? -1 : 1) : (x.sort || 0) - (y.sort || 0); });
  };
  var unsettledCount = function (ns) { return ns.filter(function (n) { return !n.done && !n.settledUid; }).length; };
  var newNote = function (text, color) {
    var now = Date.now();
    return { id: 'n' + now.toString(36) + Math.random().toString(36).slice(2, 8), text: text, done: false, pinned: false, color: safeColor(color), sort: now, settledUid: '', createdAt: now };
  };
  var formatTime = function (ms) {
    if (!ms) return '';
    var d = new Date(ms);
    if (isNaN(d.getTime())) return '';
    var now = new Date(), diffMin = Math.floor((now - d) / 60000);
    if (diffMin >= 0 && diffMin < 1) return '刚刚';
    if (diffMin >= 1 && diffMin < 60) return diffMin + ' 分钟前';
    if (d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate()) return '今天 ' + pad2(d.getHours()) + ':' + pad2(d.getMinutes());
    var md = pad2(d.getMonth() + 1) + '-' + pad2(d.getDate());
    return d.getFullYear() === now.getFullYear() ? md : d.getFullYear() + '-' + md;
  };
  var toastTimer = null;
  var setStatus = function (t, isError) {
    var s = $(page === 'board' ? 'board-status' : 'mini-status');
    if (!s) return;
    s.textContent = t || '';
    if (page !== 'board') { s.classList.toggle('is-error', Boolean(isError)); return; }
    s.classList.toggle('is-visible', Boolean(t));
    s.classList.toggle('is-error', Boolean(isError));
    if (toastTimer) clearTimeout(toastTimer);
    if (t && !isError) toastTimer = setTimeout(function () { s.classList.remove('is-visible'); }, 2400);
  };
  var toastErr = function (err) {
    var m = (err && (err.message || err.code)) || String(err);
    setStatus(m, true);
    a.ui.toast('便签操作失败：' + m).catch(function () {});
  };
  var loadNotes = function () {
    return a.kv.get(NOTES_KEY).then(function (r) {
      var v = r && r.found ? r.value : [];
      return { notes: Array.isArray(v) ? v : [], revision: (r && r.revision) || 0 };
    });
  };
  var transactNotes = function (mutator, attempt) {
    attempt = attempt || 0;
    return loadNotes().then(function (l) {
      var next = mutator(l.notes.slice());
      return a.kv.transact([{ op: 'set', key: NOTES_KEY, value: next }], l.revision)
        .then(function (res) { return a.notch.setBadge('compose', unsettledCount(next)).then(function () { return { notes: next, revision: res.revision }; }); })
        .catch(function (err) { if (err && err.code === 'conflict' && attempt < 5) return transactNotes(mutator, attempt + 1); throw err; });
    });
  };
  var autoResize = function (ta) { if (!ta) return; ta.style.height = 'auto'; ta.style.height = Math.max(ta.scrollHeight, 24) + 'px'; };
  var onMetaEnter = function (fn) { return function (ev) { if (!ev.isComposing && (ev.metaKey || ev.ctrlKey) && ev.key === 'Enter') { ev.preventDefault(); fn(); } }; };

  function initMini() {
    var input = $('mini-input'), list = $('mini-list'), countEl = $('mini-count');
    var notes = [], editingId = null, timer = null, pending = null, changed = false;
    function edit(note) {
      flushDraft().then(function () {
        if (changed) return;
        editingId = note ? note.id : null;
        input.value = note ? note.text : '';
        setStatus(note ? '正在编辑 · 自动保存' : '停笔后自动保存');
        render(); input.focus();
      }).catch(toastErr);
    }
    function render() {
      list.innerHTML = '';
      sortNotes(notes).forEach(function (note) {
        var meta = note.settledUid
          ? el('span', 'mini-item-meta', el('span', 'note-settled', makeIcon('check', 12), '已存入收件箱'))
          : (note.createdAt ? el('span', { cls: 'mini-item-meta', text: formatTime(note.createdAt) }) : null);
        list.appendChild(el('li', {
          cls: note.id === editingId ? 'is-editing' : '', data: { done: note.done ? 'true' : 'false', color: safeColor(note.color) },
          on: { click: function () { edit(note); } }
        },
          el('input', {
            type: 'checkbox', checked: !!note.done, attrs: { 'aria-label': note.done ? '取消完成' : '标记完成' },
            on: { click: function (ev) { ev.stopPropagation(); }, change: function (ev) { var done = ev.target.checked;
              transactNotes(function (d) { d.forEach(function (n) { if (n.id === note.id) n.done = done; }); return d; })
                .then(function (r) { notes = r.notes; render(); }).catch(function (err) { render(); toastErr(err); }); } }
          }),
          el('div', 'mini-item-body', el('span', { cls: 'note-text', text: note.text || '（空便签）' }), meta)
        ));
      });
      countEl.textContent = '待整理 ' + unsettledCount(notes) + ' 条';
    }
    function flushDraft() {
      clearTimeout(timer);
      if (pending) return pending.then(flushDraft);
      var text = input.value.trim();
      if (!changed || !text) return Promise.resolve();
      var id = editingId, draft = id ? null : newNote(text, 'paper');
      changed = false;
      pending = transactNotes(function (d) {
        if (draft) d.unshift(draft);
        else {
          var found = d.find(function (n) { return n.id === id; });
          if (!found) throw new Error('这条便签已移除，草稿仍在输入框中');
          found.text = text;
        }
        return d;
      }).then(function (r) {
        if (draft) editingId = draft.id;
        notes = r.notes; render(); if (!changed) setStatus('已保存');
      }).catch(function (err) { changed = true; throw err; }).finally(function () { pending = null; });
      return pending;
    }
    input.addEventListener('input', function (ev) {
      changed = Boolean(input.value.trim());
      setStatus(changed ? '输入中…' : '停笔后自动保存');
      clearTimeout(timer);
      if (!ev.isComposing) timer = setTimeout(function () { flushDraft().catch(toastErr); }, 500);
    });
    input.addEventListener('keydown', onMetaEnter(function () { flushDraft().catch(toastErr); }));
    $('mini-add').addEventListener('click', function () { edit(null); });
    $('mini-board-link').addEventListener('click', function () {
      flushDraft().then(function () {
        a.ui.openSidebarPage('board').catch(function () { setStatus('请在主窗侧栏打开「便签板」', true); });
      }).catch(toastErr);
    });
    document.addEventListener('visibilitychange', function () { if (document.hidden) flushDraft().catch(toastErr); });
    window.addEventListener('assetry:mini-visibility', function (ev) {
      if (!ev.detail.visible) flushDraft().catch(toastErr);
      else if (!changed && !pending) loadNotes().then(function (r) { notes = r.notes; render(); }).catch(toastErr);
    });
    loadNotes().then(function (l) { notes = l.notes; render(); input.focus(); }).catch(toastErr);
  }

  function initBoard() {
    var grid = $('board-grid'), composeInput = $('board-input'), composeColors = $('board-compose-colors'), addBtn = $('board-add');
    var submitting = false, notes = [], composeColor = 'paper', confirmDeleteId = null, confirmDeleteTimer = null;
    var mutate = function (fn) { return transactNotes(fn).then(function (r) { notes = r.notes; render(); return true; }).catch(function (err) { toastErr(err); return false; }); };
    var updateNote = function (id, fn) { return mutate(function (d) { d.forEach(function (n) { if (n.id === id) fn(n); }); return d; }); };
    var resetDeleteConfirm = function () { if (confirmDeleteTimer) { clearTimeout(confirmDeleteTimer); confirmDeleteTimer = null; } confirmDeleteId = null; };

    function renderComposeColors() {
      composeColors.innerHTML = '';
      COLORS.forEach(function (c) {
        composeColors.appendChild(el('button', {
          type: 'button', cls: 'color-dot' + (composeColor === c ? ' is-active' : ''), data: { color: c },
          attrs: { role: 'radio', 'aria-checked': String(composeColor === c), 'aria-label': COLOR_LABELS[c], 'data-tooltip': COLOR_LABELS[c] },
          on: { click: function () { composeColor = c; renderComposeColors(); } }
        }));
      });
    }
    function submitCompose() {
      var text = composeInput.value.trim();
      if (!text) { composeInput.focus(); return; }
      if (submitting) return;
      submitting = true;
      var chosenColor = composeColor;
      addBtn.disabled = true;
      mutate(function (d) { d.unshift(newNote(text, chosenColor)); return d; })
        .then(function (ok) {
          if (!ok) return;
          if (composeInput.value.trim() === text) composeInput.value = '';
          autoResize(composeInput); setStatus('已保存');
        })
        .finally(function () { submitting = false; addBtn.disabled = !composeInput.value.trim(); });
    }
    function move(id, delta) {
      mutate(function (d) {
        var o = sortNotes(d), i = o.findIndex(function (n) { return n.id === id; }), j = i + delta;
        if (i < 0 || j < 0 || j >= o.length) return d;
        var t = o[i].sort; o[i].sort = o[j].sort; o[j].sort = t; return o;
      });
    }
    function settle(note) {
      a.assets.createText({ target: 'inbox', name: '便签-' + stamp(new Date()) + '.md', content: note.text || '', kind: 'text' })
        .then(function (c) { return transactNotes(function (d) { d.forEach(function (n) { if (n.id === note.id) n.settledUid = c.uid; }); return d; }); })
        .then(function (r) { notes = r.notes; render(); setStatus('已写入收件箱'); a.ui.toast('便签已存入收件箱').catch(function () {}); })
        .catch(toastErr);
    }

    function render() {
      grid.innerHTML = '';
      var ordered = sortNotes(notes);
      if (!ordered.length) {
        grid.appendChild(el('div', 'board-empty', makeIcon('inbox', 24), el('p', { text: '还没有便签，在上方输入框随手记一条吧。' })));
        return;
      }
      ordered.forEach(function (note, idx) {
        var color = safeColor(note.color), lastSaved = note.text || '', armed = confirmDeleteId === note.id;
        var editor = el('textarea', {
          cls: 'note-editor', rows: 1, value: lastSaved, placeholder: '输入内容…', attrs: { 'aria-label': '编辑便签' },
          on: {
            input: function () { autoResize(editor); },
            blur: function () {
              var next = editor.value.trim();
              if (next === lastSaved.trim()) return;
              updateNote(note.id, function (n) { n.text = next; }).then(function (ok) { if (ok) setStatus('已更新'); });
            },
            keydown: onMetaEnter(function () { editor.blur(); })
          }
        });
        var iconBtn = function (icon, tip, opts) {
          opts = opts || {};
          return el('button', {
            type: 'button', cls: 'qn-icon-btn' + (opts.cls ? ' ' + opts.cls : ''), disabled: !!opts.disabled,
            attrs: { 'aria-label': tip, 'data-tooltip': tip, 'aria-pressed': opts.pressed != null ? String(!!opts.pressed) : null },
            on: { click: opts.onClick }
          }, makeIcon(icon, 14));
        };
        var tools = el('div', 'note-tools',
          iconBtn('pin', note.pinned ? '取消置顶' : '置顶', {
            pressed: note.pinned, cls: note.pinned ? 'is-pinned-btn' : '',
            onClick: function () { updateNote(note.id, function (n) { n.pinned = !n.pinned; }); }
          }),
          el('button', {
            type: 'button', cls: 'qn-icon-btn qn-color-cycle',
            attrs: { 'aria-label': '切换颜色（当前' + COLOR_LABELS[color] + '）', 'data-tooltip': '颜色：' + COLOR_LABELS[color] },
            on: { click: function () { updateNote(note.id, function (n) { n.color = COLORS[(COLORS.indexOf(color) + 1) % COLORS.length]; }); } }
          }, el('span', { cls: 'color-swatch-inner', data: { color: color } })),
          idx > 0 && !!ordered[idx - 1].pinned === !!note.pinned && iconBtn('left', '前移', { onClick: function () { move(note.id, -1); } }),
          idx + 1 < ordered.length && !!ordered[idx + 1].pinned === !!note.pinned && iconBtn('right', '后移', { onClick: function () { move(note.id, 1); } }),
          iconBtn('trash', armed ? '再点确认删除' : '删除', {
            cls: armed ? 'is-danger-armed' : 'is-danger',
            onClick: function () {
              if (confirmDeleteId === note.id) {
                resetDeleteConfirm();
                mutate(function (d) { return d.filter(function (n) { return n.id !== note.id; }); }).then(function (ok) { if (ok) setStatus('已删除'); });
              } else {
                resetDeleteConfirm(); confirmDeleteId = note.id; render();
                confirmDeleteTimer = setTimeout(function () { resetDeleteConfirm(); render(); }, 3000);
              }
            }
          }),
          !note.settledUid && el('button', {
            type: 'button', cls: 'note-settle-btn', attrs: { 'aria-label': '写入收件箱', 'data-tooltip': '写入收件箱' },
            on: { click: function () { settle(note); } }
          }, makeIcon('inbox', 13), '收件箱')
        );
        var meta = note.settledUid
          ? el('div', 'note-meta', el('span', 'settled-badge', makeIcon('check', 12), '已存入收件箱'))
          : el('div', { cls: 'note-meta', text: formatTime(note.createdAt) || '草稿' });
        grid.appendChild(el('article', { cls: 'note-card' + (note.pinned ? ' is-pinned' : ''), data: { color: color } }, editor, el('div', 'note-foot', meta, tools)));
        requestAnimationFrame(function () { autoResize(editor); });
      });
    }
    composeInput.addEventListener('input', function () { autoResize(composeInput); addBtn.disabled = submitting || !composeInput.value.trim(); });
    composeInput.addEventListener('keydown', onMetaEnter(submitCompose));
    addBtn.addEventListener('click', submitCompose);
    renderComposeColors();
    loadNotes().then(function (l) { notes = l.notes; render(); }).catch(toastErr);
  }

  if (page === 'board') initBoard(); else initMini();
})();

