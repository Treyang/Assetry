'use strict';
(function () {
  var NOTES_KEY = 'notes';
  var COLORS = ['paper', 'amber', 'sage', 'rose', 'sky'];
  var COLOR_LABELS = { paper: '原纸', amber: '暖黄', sage: '苔绿', rose: '浅粉', sky: '晴蓝' };
  var SVG_NS = 'http://www.w3.org/2000/svg';
  var a = window.assetry;
  var page = document.body && document.body.dataset ? document.body.dataset.page : '';
  var $ = function (id) { return document.getElementById(id); };
  var el = function (tag, cls, txt) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (txt != null) e.textContent = txt;
    return e;
  };
  var nowId = function () { return 'n' + Date.now().toString(36) + Math.random().toString(36).slice(2, 8); };
  var pad2 = function (n) { return n < 10 ? '0' + n : String(n); };
  var stamp = function (d) {
    return d.getFullYear() + pad2(d.getMonth() + 1) + pad2(d.getDate()) + '-' + pad2(d.getHours()) + pad2(d.getMinutes()) + pad2(d.getSeconds());
  };
  var sortNotes = function (ns) {
    return ns.slice().sort(function (x, y) {
      return !!x.pinned !== !!y.pinned ? (x.pinned ? -1 : 1) : (x.sort || 0) - (y.sort || 0);
    });
  };
  var unsettledCount = function (ns) {
    return ns.filter(function (n) { return !n.done && !n.settledUid; }).length;
  };
  var newNote = function (text, color) {
    return {
      id: nowId(),
      text: text,
      done: false,
      pinned: false,
      color: COLORS.indexOf(color) >= 0 ? color : 'paper',
      sort: Date.now(),
      settledUid: '',
      createdAt: Date.now()
    };
  };
  var formatTime = function (ms) {
    if (!ms) return '';
    var d = new Date(ms);
    if (isNaN(d.getTime())) return '';
    var now = new Date();
    var diffMin = Math.floor((now.getTime() - d.getTime()) / 60000);
    if (diffMin >= 0 && diffMin < 1) return '刚刚';
    if (diffMin >= 1 && diffMin < 60) return diffMin + ' 分钟前';
    var sameDay = d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate();
    if (sameDay) return '今天 ' + pad2(d.getHours()) + ':' + pad2(d.getMinutes());
    if (d.getFullYear() === now.getFullYear()) return pad2(d.getMonth() + 1) + '-' + pad2(d.getDate());
    return d.getFullYear() + '-' + pad2(d.getMonth() + 1) + '-' + pad2(d.getDate());
  };

  function makeIcon(name, size) {
    size = size || 14;
    var svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('width', String(size));
    svg.setAttribute('height', String(size));
    svg.setAttribute('fill', 'none');
    svg.setAttribute('stroke', 'currentColor');
    svg.setAttribute('stroke-width', size <= 16 ? '1.6' : '2');
    svg.setAttribute('stroke-linecap', 'round');
    svg.setAttribute('stroke-linejoin', 'round');
    svg.setAttribute('aria-hidden', 'true');
    svg.classList.add('qn-icon');
    var paths = {
      pin: ['M12 17v5', 'M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 1 1 0 0 0 1-1V4a1 1 0 0 0-1-1H8a1 1 0 0 0-1 1v1a1 1 0 0 0 1 1 1 1 0 0 1 1 1z'],
      left: ['M19 12H5', 'M12 19l-7-7 7-7'],
      right: ['M5 12h14', 'M12 5l7 7-7 7'],
      trash: ['M3 6h18', 'M19 6v14a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V6', 'M8 6V4a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2'],
      check: ['M5 13l4 4L19 7'],
      inbox: ['M3 12h4l2.5 4h5L17 12h4', 'M4 5h16a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1z'],
      plus: ['M12 5v14', 'M5 12h14']
    };
    (paths[name] || []).forEach(function (d) {
      var p = document.createElementNS(SVG_NS, 'path');
      p.setAttribute('d', d);
      svg.appendChild(p);
    });
    return svg;
  }

  function applyHostPrefs(info) {
    if (!info || typeof info !== 'object') return;
    var root = document.documentElement;
    var t = info.theme;
    if (t === 'system') {
      t = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
    }
    if (t === 'dark' || t === 'light') root.dataset.theme = t;
    if (info.fontSizePx) {
      var sz = Math.min(20, Math.max(10, Number(info.fontSizePx) || 13));
      root.style.setProperty('--qn-font-size', sz + 'px');
    }
    var fam = String(info.fontFamily || '').replace(/"/g, '').trim();
    if (fam) {
      root.style.setProperty('--qn-font-family', '"' + fam + '", ui-sans-serif, system-ui, -apple-system, "SF Pro Text", "PingFang SC", sans-serif');
    }
  }

  var toastTimer = null;
  var setStatus = function (t, isError) {
    var s = $(page === 'board' ? 'board-status' : 'mini-status');
    if (!s) return;
    s.textContent = t || '';
    if (page === 'board') {
      s.classList.toggle('is-visible', Boolean(t));
      s.classList.toggle('is-error', Boolean(isError));
      if (toastTimer) clearTimeout(toastTimer);
      if (t && !isError) {
        toastTimer = setTimeout(function () { s.classList.remove('is-visible'); }, 2400);
      }
    }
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
  var persistNotes = function (ns) {
    return a.kv.set(NOTES_KEY, ns).then(function (r) {
      return a.notch.setBadge('compose', unsettledCount(ns)).then(function () { return r; });
    });
  };
  function transactNotes(mutator, attempt) {
    attempt = attempt || 0;
    return loadNotes().then(function (l) {
      var next = mutator(l.notes.slice());
      return a.kv.transact([{ op: 'set', key: NOTES_KEY, value: next }], l.revision)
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

  function autoResize(ta) {
    if (!ta) return;
    ta.style.height = 'auto';
    ta.style.height = Math.max(ta.scrollHeight, 24) + 'px';
  }

  applyHostPrefs(a.context());
  a.host.info().then(applyHostPrefs).catch(function () {});
  a.on('theme', function (p) { applyHostPrefs(typeof p === 'string' ? { theme: p } : p); });
  a.on('context', applyHostPrefs);

  function initMini() {
    var input = $('mini-input'), list = $('mini-list'), countEl = $('mini-count');
    var notes = [], editingId = null, timer = null;
    function render() {
      list.innerHTML = '';
      sortNotes(notes).forEach(function (note) {
        var li = el('li');
        var color = COLORS.indexOf(note.color) >= 0 ? note.color : 'paper';
        li.dataset.done = note.done ? 'true' : 'false';
        li.dataset.color = color;
        var cb = el('input');
        cb.type = 'checkbox';
        cb.checked = !!note.done;
        cb.setAttribute('aria-label', note.done ? '取消完成' : '标记完成');
        cb.addEventListener('click', function (ev) { ev.stopPropagation(); });
        cb.addEventListener('change', function () {
          note.done = cb.checked;
          persistNotes(notes).then(render).catch(toastErr);
        });
        li.appendChild(cb);
        var body = el('div', 'mini-item-body');
        body.appendChild(el('span', 'note-text', note.text || '（空便签）'));
        var meta = el('span', 'mini-item-meta');
        if (note.settledUid) {
          var badge = el('span', 'note-settled');
          badge.appendChild(makeIcon('check', 12));
          badge.appendChild(document.createTextNode('已沉淀'));
          meta.appendChild(badge);
        } else if (note.createdAt) {
          meta.textContent = formatTime(note.createdAt);
        }
        if (meta.childNodes.length) body.appendChild(meta);
        li.appendChild(body);
        li.addEventListener('click', function () {
          editingId = note.id;
          input.value = note.text || '';
          input.focus();
        });
        list.appendChild(li);
      });
      countEl.textContent = '待整理 ' + unsettledCount(notes) + ' 条';
    }
    function flushDraft() {
      var text = input.value.trim();
      if (!text) return Promise.resolve();
      var found = notes.find(function (n) { return n.id === editingId; });
      if (found) found.text = text;
      else { found = newNote(text, 'paper'); notes.unshift(found); editingId = found.id; }
      return persistNotes(notes).then(function () { render(); setStatus('已保存'); });
    }
    input.addEventListener('input', function () {
      setStatus('输入中…');
      if (timer) clearTimeout(timer);
      timer = setTimeout(function () { flushDraft().catch(toastErr); }, 500);
    });
    input.addEventListener('keydown', function (ev) {
      if ((ev.metaKey || ev.ctrlKey) && ev.key === 'Enter') {
        ev.preventDefault();
        flushDraft().catch(toastErr);
      }
    });
    $('mini-add').addEventListener('click', function () { editingId = null; input.value = ''; input.focus(); render(); });
    $('mini-board-link').addEventListener('click', function () {
      flushDraft().catch(function () {}).finally(function () {
        a.ui.openSidebarPage('board').catch(function () { setStatus('请在主窗侧栏打开「便签板」', true); });
      });
    });
    document.addEventListener('visibilitychange', function () { if (document.hidden) flushDraft().catch(function () {}); });
    a.on('visibility', function (p) { if (p && p.visible === false) flushDraft().catch(function () {}); });
    loadNotes().then(function (l) { notes = l.notes; render(); input.focus(); }).catch(toastErr);
  }

  function initBoard() {
    var grid = $('board-grid');
    var composeInput = $('board-input');
    var composeColors = $('board-compose-colors');
    var addBtn = $('board-add');
    var notes = [];
    var composeColor = 'paper';
    var confirmDeleteId = null;
    var confirmDeleteTimer = null;

    var mutate = function (fn) {
      return transactNotes(fn).then(function (r) { notes = r.notes; render(); }).catch(toastErr);
    };

    function renderComposeColors() {
      composeColors.innerHTML = '';
      COLORS.forEach(function (c) {
        var b = el('button', 'color-dot' + (composeColor === c ? ' is-active' : ''));
        b.type = 'button';
        b.dataset.color = c;
        b.setAttribute('role', 'radio');
        b.setAttribute('aria-checked', composeColor === c ? 'true' : 'false');
        b.setAttribute('aria-label', COLOR_LABELS[c]);
        b.setAttribute('data-tooltip', COLOR_LABELS[c]);
        b.addEventListener('click', function () { composeColor = c; renderComposeColors(); });
        composeColors.appendChild(b);
      });
    }

    function submitCompose() {
      var text = composeInput.value.trim();
      if (!text) { composeInput.focus(); return; }
      var chosenColor = composeColor;
      addBtn.disabled = true;
      mutate(function (d) { d.unshift(newNote(text, chosenColor)); return d; })
        .then(function () {
          composeInput.value = '';
          autoResize(composeInput);
          setStatus('已保存');
        })
        .finally(function () { addBtn.disabled = false; });
    }

    function move(id, delta) {
      mutate(function (d) {
        var o = sortNotes(d), i = o.findIndex(function (n) { return n.id === id; }), j = i + delta;
        if (i < 0 || j < 0 || j >= o.length) return d;
        var t = o[i].sort; o[i].sort = o[j].sort; o[j].sort = t;
        return o;
      });
    }

    function settle(note) {
      a.assets.createText({ target: 'inbox', name: '便签-' + stamp(new Date()) + '.md', content: note.text || '', kind: 'text' })
        .then(function (c) {
          return transactNotes(function (d) {
            d.forEach(function (n) { if (n.id === note.id) n.settledUid = c.uid; });
            return d;
          });
        })
        .then(function (r) {
          notes = r.notes;
          render();
          setStatus('已沉淀至收件箱');
          a.ui.toast('便签已沉淀为资产').catch(function () {});
        })
        .catch(toastErr);
    }

    function resetDeleteConfirm() {
      if (confirmDeleteTimer) { clearTimeout(confirmDeleteTimer); confirmDeleteTimer = null; }
      confirmDeleteId = null;
    }

    function render() {
      grid.innerHTML = '';
      var ordered = sortNotes(notes);
      if (!ordered.length) {
        var empty = el('div', 'board-empty');
        empty.appendChild(makeIcon('inbox', 24));
        empty.appendChild(el('p', '', '还没有便签，在上方输入框随手记一条吧。'));
        grid.appendChild(empty);
        return;
      }
      ordered.forEach(function (note, idx) {
        var color = COLORS.indexOf(note.color) >= 0 ? note.color : 'paper';
        var card = el('article', 'note-card' + (note.pinned ? ' is-pinned' : ''));
        card.dataset.color = color;

        var editor = el('textarea', 'note-editor');
        editor.rows = 1;
        editor.value = note.text || '';
        editor.placeholder = '输入内容…';
        editor.setAttribute('aria-label', '编辑便签');
        var lastSaved = note.text || '';
        var commitEdit = function () {
          var next = editor.value.trim();
          if (next === lastSaved.trim()) return;
          lastSaved = next;
          mutate(function (d) {
            d.forEach(function (n) { if (n.id === note.id) n.text = next; });
            return d;
          }).then(function () { setStatus('已更新'); });
        };
        editor.addEventListener('input', function () { autoResize(editor); });
        editor.addEventListener('blur', commitEdit);
        editor.addEventListener('keydown', function (ev) {
          if ((ev.metaKey || ev.ctrlKey) && ev.key === 'Enter') {
            ev.preventDefault();
            editor.blur();
          }
        });
        card.appendChild(editor);

        var foot = el('div', 'note-foot');
        var meta = el('div', 'note-meta');
        if (note.settledUid) {
          var pill = el('span', 'settled-badge');
          pill.appendChild(makeIcon('check', 12));
          pill.appendChild(document.createTextNode('已沉淀'));
          meta.appendChild(pill);
        } else {
          meta.textContent = formatTime(note.createdAt) || '草稿';
        }
        foot.appendChild(meta);

        var tools = el('div', 'note-tools');
        var addIconBtn = function (iconName, tip, opts) {
          opts = opts || {};
          var b = el('button', 'qn-icon-btn' + (opts.cls ? ' ' + opts.cls : ''));
          b.type = 'button';
          b.setAttribute('aria-label', tip);
          b.setAttribute('data-tooltip', tip);
          if (opts.pressed != null) b.setAttribute('aria-pressed', opts.pressed ? 'true' : 'false');
          if (opts.disabled) b.disabled = true;
          b.appendChild(makeIcon(iconName, 14));
          b.addEventListener('click', opts.onClick);
          tools.appendChild(b);
          return b;
        };

        addIconBtn('pin', note.pinned ? '取消置顶' : '置顶', {
          pressed: !!note.pinned,
          cls: note.pinned ? 'is-pinned-btn' : '',
          onClick: function () {
            mutate(function (d) { d.forEach(function (n) { if (n.id === note.id) n.pinned = !n.pinned; }); return d; });
          }
        });

        var colorBtn = el('button', 'qn-icon-btn qn-color-cycle');
        colorBtn.type = 'button';
        colorBtn.setAttribute('aria-label', '切换颜色（当前' + COLOR_LABELS[color] + '）');
        colorBtn.setAttribute('data-tooltip', '颜色：' + COLOR_LABELS[color]);
        var swatch = el('span', 'color-swatch-inner');
        swatch.dataset.color = color;
        colorBtn.appendChild(swatch);
        colorBtn.addEventListener('click', function () {
          var nextColor = COLORS[(COLORS.indexOf(color) + 1) % COLORS.length];
          mutate(function (d) { d.forEach(function (n) { if (n.id === note.id) n.color = nextColor; }); return d; });
        });
        tools.appendChild(colorBtn);

        addIconBtn('left', '前移', { disabled: idx === 0, onClick: function () { move(note.id, -1); } });
        addIconBtn('right', '后移', { disabled: idx === ordered.length - 1, onClick: function () { move(note.id, 1); } });

        var armed = confirmDeleteId === note.id;
        addIconBtn('trash', armed ? '再点确认删除' : '删除', {
          cls: armed ? 'is-danger-armed' : 'is-danger',
          onClick: function () {
            if (confirmDeleteId === note.id) {
              resetDeleteConfirm();
              mutate(function (d) { return d.filter(function (n) { return n.id !== note.id; }); })
                .then(function () { setStatus('已删除'); });
            } else {
              resetDeleteConfirm();
              confirmDeleteId = note.id;
              render();
              confirmDeleteTimer = setTimeout(function () { resetDeleteConfirm(); render(); }, 3000);
            }
          }
        });

        if (!note.settledUid) {
          var settleBtn = el('button', 'note-settle-btn');
          settleBtn.type = 'button';
          settleBtn.setAttribute('aria-label', '沉淀到收件箱');
          settleBtn.setAttribute('data-tooltip', '写入收件箱');
          settleBtn.appendChild(makeIcon('inbox', 13));
          settleBtn.appendChild(document.createTextNode('沉淀'));
          settleBtn.addEventListener('click', function () { settle(note); });
          tools.appendChild(settleBtn);
        }

        foot.appendChild(tools);
        card.appendChild(foot);
        grid.appendChild(card);
        requestAnimationFrame(function () { autoResize(editor); });
      });
    }

    composeInput.addEventListener('input', function () { autoResize(composeInput); });
    composeInput.addEventListener('keydown', function (ev) {
      if ((ev.metaKey || ev.ctrlKey) && ev.key === 'Enter') {
        ev.preventDefault();
        submitCompose();
      }
    });
    addBtn.addEventListener('click', submitCompose);
    renderComposeColors();
    loadNotes().then(function (l) { notes = l.notes; render(); }).catch(toastErr);
  }

  if (page === 'board') initBoard(); else initMini();
})();
