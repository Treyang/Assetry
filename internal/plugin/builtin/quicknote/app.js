'use strict';
/* 快捷便签官方样板插件：mini 迷你浮窗 + board 侧栏便签板。
   全部经 window.assetry Host SDK（kv / assets / notch），无内联脚本，满足严格 CSP。 */
(function () {
  var NOTES_KEY = 'notes';
  var COLORS = ['paper', 'amber', 'sage', 'rose', 'sky'];
  var page = document.body && document.body.dataset ? document.body.dataset.page : '';
  var a = window.assetry;

  function nowId() { return 'n' + Date.now().toString(36) + Math.random().toString(36).slice(2, 8); }
  function pad2(n) { return n < 10 ? '0' + n : String(n); }
  function stamp(d) {
    return d.getFullYear() + pad2(d.getMonth() + 1) + pad2(d.getDate()) + '-' +
      pad2(d.getHours()) + pad2(d.getMinutes()) + pad2(d.getSeconds());
  }
  function sortNotes(notes) {
    return notes.slice().sort(function (x, y) {
      if (!!x.pinned !== !!y.pinned) return x.pinned ? -1 : 1;
      return (x.sort || 0) - (y.sort || 0);
    });
  }
  function unsettledCount(notes) {
    return notes.filter(function (n) { return !n.done && !n.settledUid; }).length;
  }
  function applyTheme(theme) {
    if (theme === 'dark' || theme === 'light') document.documentElement.dataset.theme = theme;
  }
  function initTheme() {
    applyTheme(a.context().theme);
    a.host.info().then(function (info) { if (info) applyTheme(info.theme); }).catch(function () {});
    a.on('theme', function (payload) {
      applyTheme(typeof payload === 'string' ? payload : (payload && payload.theme));
    });
    a.on('context', function (payload) { if (payload) applyTheme(payload.theme); });
  }
  function setStatus(text) {
    var el = document.getElementById(page === 'board' ? 'board-status' : 'mini-status');
    if (el) el.textContent = text || '';
  }
  function toastErr(err) {
    var msg = (err && (err.code + ': ' + err.message)) || String(err);
    setStatus(msg);
    a.ui.toast('便签操作失败：' + msg).catch(function () {});
  }

  function loadNotes() {
    return a.kv.get(NOTES_KEY).then(function (res) {
      var value = res && res.found ? res.value : [];
      return { notes: Array.isArray(value) ? value : [], revision: (res && res.revision) || 0 };
    });
  }
  function persistNotes(notes) {
    return a.kv.set(NOTES_KEY, notes).then(function (res) {
      return a.notch.setBadge('compose', unsettledCount(notes)).then(function () { return res; });
    });
  }
  /* 冲突自动重试的事务写：读最新 revision → transact(ifRevision) → conflict 时重读重试。 */
  function transactNotes(mutator, attempt) {
    attempt = attempt || 0;
    return loadNotes().then(function (loaded) {
      var next = mutator(loaded.notes.slice());
      return a.kv.transact([{ op: 'set', key: NOTES_KEY, value: next }], loaded.revision)
        .then(function (res) {
          return a.notch.setBadge('compose', unsettledCount(next)).then(function () {
            return { notes: next, revision: res.revision };
          });
        })
        .catch(function (err) {
          if (err && err.code === 'conflict' && attempt < 5) return transactNotes(mutator, attempt + 1);
          throw err;
        });
    });
  }

  /* ---------------- mini 迷你浮窗 ---------------- */
  function initMini() {
    var input = document.getElementById('mini-input');
    var list = document.getElementById('mini-list');
    var countEl = document.getElementById('mini-count');
    var notes = [];
    var editingId = null;
    var debounceTimer = null;

    function render() {
      list.innerHTML = '';
      sortNotes(notes).forEach(function (note) {
        var li = document.createElement('li');
        li.dataset.done = note.done ? 'true' : 'false';
        var checkbox = document.createElement('input');
        checkbox.type = 'checkbox';
        checkbox.checked = !!note.done;
        checkbox.title = '标记完成';
        checkbox.addEventListener('change', function () {
          note.done = checkbox.checked;
          persistNotes(notes).then(render).catch(toastErr);
        });
        var text = document.createElement('span');
        text.className = 'note-text';
        text.textContent = note.text || '（空便签）';
        li.appendChild(checkbox);
        li.appendChild(text);
        if (note.settledUid) {
          var tag = document.createElement('span');
          tag.className = 'note-settled';
          tag.textContent = '已沉淀';
          li.appendChild(tag);
        }
        li.addEventListener('click', function () {
          editingId = note.id;
          input.value = note.text || '';
          input.focus();
        });
        list.appendChild(li);
      });
      countEl.textContent = '未沉淀 ' + unsettledCount(notes) + ' 条';
    }
    function flushDraft() {
      var text = input.value.trim();
      if (!text) return Promise.resolve();
      var found = null;
      notes.forEach(function (n) { if (n.id === editingId) found = n; });
      if (found) {
        found.text = text;
      } else {
        found = { id: nowId(), text: text, done: false, pinned: false, color: 'paper', sort: Date.now(), settledUid: '', createdAt: Date.now() };
        notes.unshift(found);
        editingId = found.id;
      }
      return persistNotes(notes).then(function () { render(); setStatus('草稿已落盘'); });
    }
    function scheduleSave() {
      setStatus('输入中…');
      if (debounceTimer) clearTimeout(debounceTimer);
      debounceTimer = setTimeout(function () { flushDraft().catch(toastErr); }, 500);
    }

    input.addEventListener('input', scheduleSave);
    input.addEventListener('keydown', function (ev) {
      if ((ev.metaKey || ev.ctrlKey) && ev.key === 'Enter') flushDraft().catch(toastErr);
    });
    document.getElementById('mini-add').addEventListener('click', function () {
      editingId = null;
      input.value = '';
      input.focus();
      render();
    });
    document.getElementById('mini-board-link').addEventListener('click', function () {
      flushDraft().catch(function () {}).finally(function () {
        a.ui.openSidebarPage('board').catch(function () {
          document.getElementById('mini-status').textContent = '请在主窗侧栏打开「便签板」继续整理';
        });
      });
    });
    /* 浮窗收起（visibility:false）立即落盘草稿，不等 500ms 去抖。 */
    document.addEventListener('visibilitychange', function () {
      if (document.hidden) flushDraft().catch(function () {});
    });
    a.on('visibility', function (payload) {
      if (payload && payload.visible === false) flushDraft().catch(function () {});
    });

    loadNotes().then(function (loaded) {
      notes = loaded.notes;
      render();
      input.focus();
    }).catch(toastErr);
  }

  /* ---------------- board 侧栏便签板 ---------------- */
  function initBoard() {
    var grid = document.getElementById('board-grid');
    var notes = [];

    function render() {
      grid.innerHTML = '';
      if (!notes.length) {
        var empty = document.createElement('p');
        empty.className = 'note-meta';
        empty.textContent = '还没有便签，先用迷你浮窗随手记一条，或点「新建便签」。';
        grid.appendChild(empty);
        return;
      }
      sortNotes(notes).forEach(function (note, index) {
        var card = document.createElement('article');
        card.className = 'note-card';
        card.dataset.color = COLORS.indexOf(note.color) >= 0 ? note.color : 'paper';
        var body = document.createElement('div');
        body.className = 'note-body';
        body.textContent = note.text || '（空便签）';
        card.appendChild(body);
        var meta = document.createElement('div');
        meta.className = 'note-meta';
        meta.textContent = note.settledUid ? ('已沉淀 · ' + note.settledUid) : ('#' + note.id);
        card.appendChild(meta);
        var tools = document.createElement('div');
        tools.className = 'note-tools';

        function tool(label, title, pressed, onClick, className) {
          var b = document.createElement('button');
          b.type = 'button';
          b.textContent = label;
          b.title = title || label;
          if (className) b.className = className;
          if (pressed !== undefined) b.setAttribute('aria-pressed', pressed ? 'true' : 'false');
          b.addEventListener('click', onClick);
          tools.appendChild(b);
          return b;
        }
        tool('置顶', '置顶到板首', !!note.pinned, function () {
          transactNotes(function (draft) {
            draft.forEach(function (n) { if (n.id === note.id) n.pinned = !n.pinned; });
            return draft;
          }).then(function (res) { notes = res.notes; render(); }).catch(toastErr);
        });
        tool('颜色', '切换颜色标签', false, function () {
          transactNotes(function (draft) {
            draft.forEach(function (n) {
              if (n.id === note.id) {
                var i = COLORS.indexOf(n.color) >= 0 ? COLORS.indexOf(n.color) : 0;
                n.color = COLORS[(i + 1) % COLORS.length];
              }
            });
            return draft;
          }).then(function (res) { notes = res.notes; render(); }).catch(toastErr);
        });
        tool('上移', '向前排序', false, function () { move(note.id, -1); });
        tool('下移', '向后排序', false, function () { move(note.id, 1); });
        if (!note.settledUid) {
          tool('一键沉淀为资产', '写入收件箱真实文本文件', false, function () { settle(note); }, 'note-settle-btn');
        }
        card.appendChild(tools);
        grid.appendChild(card);
        void index;
      });
    }
    function move(id, delta) {
      transactNotes(function (draft) {
        var ordered = sortNotes(draft);
        var i = ordered.findIndex(function (n) { return n.id === id; });
        var j = i + delta;
        if (i < 0 || j < 0 || j >= ordered.length) return draft;
        var tmp = ordered[i].sort;
        ordered[i].sort = ordered[j].sort;
        ordered[j].sort = tmp;
        return ordered;
      }).then(function (res) { notes = res.notes; render(); }).catch(toastErr);
    }
    function settle(note) {
      var name = '便签-' + stamp(new Date()) + '.md';
      var content = note.text || '';
      a.assets.createText({ target: 'inbox', name: name, content: content, kind: 'text' })
        .then(function (created) {
          return transactNotes(function (draft) {
            draft.forEach(function (n) { if (n.id === note.id) n.settledUid = created.uid; });
            return draft;
          });
        })
        .then(function (res) {
          notes = res.notes;
          render();
          setStatus('已沉淀为收件箱资产，可在主窗全文检索中搜到。');
          a.ui.toast('便签已沉淀为资产').catch(function () {});
        })
        .catch(toastErr);
    }

    document.getElementById('board-add').addEventListener('click', function () {
      transactNotes(function (draft) {
        draft.unshift({ id: nowId(), text: '新便签，点击迷你浮窗继续编辑…', done: false, pinned: false, color: 'paper', sort: Date.now(), settledUid: '', createdAt: Date.now() });
        return draft;
      }).then(function (res) { notes = res.notes; render(); }).catch(toastErr);
    });

    loadNotes().then(function (loaded) { notes = loaded.notes; render(); }).catch(toastErr);
  }

  initTheme();
  if (page === 'board') initBoard(); else initMini();
})();
