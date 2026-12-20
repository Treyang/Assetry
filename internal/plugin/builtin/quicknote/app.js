'use strict';
(function () {
  var NOTES_KEY = 'notes', COLORS = ['paper', 'amber', 'sage', 'rose', 'sky'], a = window.assetry;
  var page = document.body && document.body.dataset ? document.body.dataset.page : '';
  var $ = function (id) { return document.getElementById(id); };
  var el = function (tag, cls, txt) { var e = document.createElement(tag); if (cls) e.className = cls; if (txt != null) e.textContent = txt; return e; };
  var nowId = function () { return 'n' + Date.now().toString(36) + Math.random().toString(36).slice(2, 8); };
  var pad2 = function (n) { return n < 10 ? '0' + n : String(n); };
  var stamp = function (d) { return d.getFullYear() + pad2(d.getMonth() + 1) + pad2(d.getDate()) + '-' + pad2(d.getHours()) + pad2(d.getMinutes()) + pad2(d.getSeconds()); };
  var sortNotes = function (ns) { return ns.slice().sort(function (x, y) { return !!x.pinned !== !!y.pinned ? (x.pinned ? -1 : 1) : (x.sort || 0) - (y.sort || 0); }); };
  var unsettledCount = function (ns) { return ns.filter(function (n) { return !n.done && !n.settledUid; }).length; };
  var newNote = function (text) { return { id: nowId(), text: text, done: false, pinned: false, color: 'paper', sort: Date.now(), settledUid: '', createdAt: Date.now() }; };
  var applyTheme = function (t) { if (t === 'dark' || t === 'light') document.documentElement.dataset.theme = t; };
  var setStatus = function (t) { var s = $(page === 'board' ? 'board-status' : 'mini-status'); if (s) s.textContent = t || ''; };
  var toastErr = function (err) { var m = (err && (err.code + ': ' + err.message)) || String(err); setStatus(m); a.ui.toast('便签操作失败：' + m).catch(function () {}); };
  var loadNotes = function () { return a.kv.get(NOTES_KEY).then(function (r) { var v = r && r.found ? r.value : []; return { notes: Array.isArray(v) ? v : [], revision: (r && r.revision) || 0 }; }); };
  var persistNotes = function (ns) { return a.kv.set(NOTES_KEY, ns).then(function (r) { return a.notch.setBadge('compose', unsettledCount(ns)).then(function () { return r; }); }); };
  function transactNotes(mutator, attempt) {
    attempt = attempt || 0;
    return loadNotes().then(function (l) {
      var next = mutator(l.notes.slice());
      return a.kv.transact([{ op: 'set', key: NOTES_KEY, value: next }], l.revision)
        .then(function (res) { return a.notch.setBadge('compose', unsettledCount(next)).then(function () { return { notes: next, revision: res.revision }; }); })
        .catch(function (err) { if (err && err.code === 'conflict' && attempt < 5) return transactNotes(mutator, attempt + 1); throw err; });
    });
  }
  applyTheme(a.context().theme);
  a.host.info().then(function (i) { if (i) applyTheme(i.theme); }).catch(function () {});
  a.on('theme', function (p) { applyTheme(typeof p === 'string' ? p : (p && p.theme)); });
  a.on('context', function (p) { if (p) applyTheme(p.theme); });

  function initMini() {
    var input = $('mini-input'), list = $('mini-list'), countEl = $('mini-count'), notes = [], editingId = null, timer = null;
    function render() {
      list.innerHTML = '';
      sortNotes(notes).forEach(function (note) {
        var li = el('li'), cb = el('input');
        li.dataset.done = note.done ? 'true' : 'false'; cb.type = 'checkbox'; cb.checked = !!note.done; cb.title = '标记完成';
        cb.addEventListener('change', function () { note.done = cb.checked; persistNotes(notes).then(render).catch(toastErr); });
        li.appendChild(cb); li.appendChild(el('span', 'note-text', note.text || '（空便签）'));
        if (note.settledUid) li.appendChild(el('span', 'note-settled', '已沉淀'));
        li.addEventListener('click', function () { editingId = note.id; input.value = note.text || ''; input.focus(); });
        list.appendChild(li);
      });
      countEl.textContent = '未沉淀 ' + unsettledCount(notes) + ' 条';
    }
    function flushDraft() {
      var text = input.value.trim();
      if (!text) return Promise.resolve();
      var found = notes.find(function (n) { return n.id === editingId; });
      if (found) found.text = text; else { found = newNote(text); notes.unshift(found); editingId = found.id; }
      return persistNotes(notes).then(function () { render(); setStatus('草稿已落盘'); });
    }
    input.addEventListener('input', function () { setStatus('输入中…'); if (timer) clearTimeout(timer); timer = setTimeout(function () { flushDraft().catch(toastErr); }, 500); });
    input.addEventListener('keydown', function (ev) { if ((ev.metaKey || ev.ctrlKey) && ev.key === 'Enter') flushDraft().catch(toastErr); });
    $('mini-add').addEventListener('click', function () { editingId = null; input.value = ''; input.focus(); render(); });
    $('mini-board-link').addEventListener('click', function () {
      flushDraft().catch(function () {}).finally(function () {
        a.ui.openSidebarPage('board').catch(function () { $('mini-status').textContent = '请在主窗侧栏打开「便签板」继续整理'; });
      });
    });
    document.addEventListener('visibilitychange', function () { if (document.hidden) flushDraft().catch(function () {}); });
    a.on('visibility', function (p) { if (p && p.visible === false) flushDraft().catch(function () {}); });
    loadNotes().then(function (l) { notes = l.notes; render(); input.focus(); }).catch(toastErr);
  }

  function initBoard() {
    var grid = $('board-grid'), notes = [];
    var mutate = function (fn) { return transactNotes(fn).then(function (r) { notes = r.notes; render(); }).catch(toastErr); };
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
        .then(function (r) { notes = r.notes; render(); setStatus('已沉淀为收件箱资产，可在主窗全文检索中搜到。'); a.ui.toast('便签已沉淀为资产').catch(function () {}); })
        .catch(toastErr);
    }
    function render() {
      grid.innerHTML = '';
      if (!notes.length) { grid.appendChild(el('p', 'note-meta', '还没有便签，先用迷你浮窗随手记一条，或点「新建便签」。')); return; }
      sortNotes(notes).forEach(function (note) {
        var card = el('article', 'note-card'), tools = el('div', 'note-tools');
        card.dataset.color = COLORS.indexOf(note.color) >= 0 ? note.color : 'paper';
        card.appendChild(el('div', 'note-body', note.text || '（空便签）'));
        card.appendChild(el('div', 'note-meta', note.settledUid ? ('已沉淀 · ' + note.settledUid) : ('#' + note.id)));
        var addBtn = function (label, title, pressed, fn, cls) {
          var b = el('button', cls, label); b.type = 'button'; b.title = title;
          b.setAttribute('aria-pressed', pressed ? 'true' : 'false'); b.addEventListener('click', fn); tools.appendChild(b);
        };
        addBtn('置顶', '置顶到板首', !!note.pinned, function () { mutate(function (d) { d.forEach(function (n) { if (n.id === note.id) n.pinned = !n.pinned; }); return d; }); });
        addBtn('颜色', '切换颜色标签', false, function () { mutate(function (d) { d.forEach(function (n) { if (n.id === note.id) n.color = COLORS[(Math.max(0, COLORS.indexOf(n.color)) + 1) % COLORS.length]; }); return d; }); });
        addBtn('上移', '向前排序', false, function () { move(note.id, -1); });
        addBtn('下移', '向后排序', false, function () { move(note.id, 1); });
        if (!note.settledUid) addBtn('一键沉淀为资产', '写入收件箱真实文本文件', false, function () { settle(note); }, 'note-settle-btn');
        card.appendChild(tools); grid.appendChild(card);
      });
    }
    $('board-add').addEventListener('click', function () { mutate(function (d) { d.unshift(newNote('新便签，点击迷你浮窗继续编辑…')); return d; }); });
    loadNotes().then(function (l) { notes = l.notes; render(); }).catch(toastErr);
  }
  if (page === 'board') initBoard(); else initMini();
})();
