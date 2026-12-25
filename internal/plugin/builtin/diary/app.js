'use strict';
(function () {
  var API = '/__diary';
  var SVG_NS = 'http://www.w3.org/2000/svg';
  var WEEK = ['星期一', '星期二', '星期三', '星期四', '星期五', '星期六', '星期日'];
  var WEEK_SHORT = ['一', '二', '三', '四', '五', '六', '日'];
  var FULL = '\u3000\u3000';
  var LABEL_RE = /^【[^】]*】\s*$/;
  var IMG_RE = /^!\[\[.*\]\]$/;
  var CARD_SECTION_RE = /^##\s*卡片\s*$/;

  var LS = {
    granularity: 'assetry-diary.granularity',
    calCollapsed: 'assetry-diary.cal.collapsed',
    statsCollapsed: 'assetry-diary.stats.collapsed',
    statsView: 'assetry-diary.stats.view',
    statsScope: 'assetry-diary.stats.scope',
    sideW: 'assetry-diary.side.width',
    todoCollapsed: 'assetry-diary.todo.collapsed'
  };

  function lsGet(key, dflt) {
    try {
      var v = window.localStorage.getItem(key);
      return v === null ? dflt : JSON.parse(v);
    } catch (e) {
      return dflt;
    }
  }
  function lsSet(key, value) {
    try {
      window.localStorage.setItem(key, JSON.stringify(value));
    } catch (e) {}
  }

  function applyHostPrefs(info) {
    if (!info || typeof info !== 'object') return;
    var root = document.documentElement;
    if (info.theme) {
      var t = info.theme;
      if (t === 'system') {
        t = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
      }
      root.dataset.theme = t === 'dark' ? 'dark' : 'light';
    }
    var sz = Number(info.fontSizePx) || 13;
    var scale = Number(info.fontScale);
    if (Number.isFinite(scale) && scale > 0) {
      // fontSizePx 已由宿主按 fontScale 计算过，直接使用 fontSizePx 避免重复缩放
      if (!info.fontSizePx) sz = 13 * scale;
    }
    sz = Math.min(20, Math.max(10, sz));
    root.style.setProperty('--dd-font-size', sz + 'px');
    var fam = String(info.fontFamily || '').replace(/"/g, '').trim();
    root.style.setProperty(
      '--dd-font-family',
      fam
        ? '"' + fam + '", ui-sans-serif, system-ui, -apple-system, "SF Pro Text", "PingFang SC", "Segoe UI", sans-serif'
        : 'ui-sans-serif, system-ui, -apple-system, "SF Pro Text", "PingFang SC", "Segoe UI", sans-serif'
    );
  }

  function pad2(n) { return (n < 10 ? '0' : '') + n; }
  function dateStr(y, m, d) { return y + '-' + pad2(m) + '-' + pad2(d); }
  function ymd(dt) { return dateStr(dt.getFullYear(), dt.getMonth() + 1, dt.getDate()); }
  function parseDate(str) {
    var p = String(str).split('-').map(Number);
    return { y: p[0], m: p[1], d: p[2] };
  }
  function weekdayOf(str) {
    var p = parseDate(str);
    return WEEK[(new Date(p.y, p.m - 1, p.d).getDay() + 6) % 7];
  }
  function daysInMonth(y, m) { return new Date(y, m, 0).getDate(); }
  function firstWeekdayOffset(y, m) { return (new Date(y, m - 1, 1).getDay() + 6) % 7; }
  function addDays(str, delta) {
    var p = parseDate(str);
    var dt = new Date(p.y, p.m - 1, p.d);
    dt.setDate(dt.getDate() + delta);
    return ymd(dt);
  }
  function mondayOf(str) {
    var p = parseDate(str);
    var dt = new Date(p.y, p.m - 1, p.d);
    dt.setDate(dt.getDate() - ((dt.getDay() + 6) % 7));
    return ymd(dt);
  }
  function fmtNum(n) { return String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ','); }

  function countChars(body) {
    var n = 0;
    String(body || '').split('\n').forEach(function (line) {
      if (LABEL_RE.test(line.trim())) return;
      n += line.replace(/[\s\u3000]/g, '').length;
    });
    return n;
  }
  function countParagraphs(body) {
    var n = 0;
    String(body || '').split('\n').forEach(function (line) {
      var t = line.trim();
      if (!t || LABEL_RE.test(t)) return;
      n += 1;
    });
    return n;
  }
  function normalizeIndent(body) {
    return String(body || '').split('\n').map(function (line) {
      if (!line.trim() || line.indexOf(FULL) === 0) return line;
      var t = line.trimStart();
      if (IMG_RE.test(t) || LABEL_RE.test(t)) return line;
      return FULL + line;
    }).join('\n');
  }
  function splitLegacy(body) {
    var lines = String(body || '').split('\n');
    var idx = -1;
    for (var i = 0; i < lines.length; i += 1) {
      if (CARD_SECTION_RE.test(lines[i].trim())) { idx = i; break; }
    }
    if (idx < 0) return { hasCards: false, legacy: String(body || '').trim() };
    return { hasCards: true, legacy: lines.slice(0, idx).join('\n').trim() };
  }
  function parseLegacyBlocks(text) {
    var blocks = [];
    var cur = null;
    String(text || '').split('\n').forEach(function (raw) {
      var line = raw.replace(/\s+$/, '');
      var m = /^【([^】]*)】\s*$/.exec(line.trim());
      if (m) {
        cur = { label: m[1], lines: [] };
        blocks.push(cur);
        return;
      }
      if (cur === null) {
        cur = { label: '', lines: [] };
        blocks.push(cur);
      }
      cur.lines.push(line);
    });
    return blocks
      .map(function (b) { return { label: b.label, text: b.lines.join('\n').trim() }; })
      .filter(function (b) { return b.text !== '' || b.label !== ''; });
  }
  function splitCardContent(content) {
    var parts = [];
    var re = /!\[([^\]]*)\]\(([^)\s]+)\)/g;
    var last = 0;
    var m;
    while ((m = re.exec(content)) !== null) {
      var before = content.slice(last, m.index).trim();
      if (before) parts.push({ type: 'text', text: before });
      var alt = m[1] || '';
      var w = parseInt((alt.split('|')[1] || '').replace(/px$/i, ''), 10);
      parts.push({ type: 'img', path: m[2], width: Number.isFinite(w) && w > 0 ? w : null });
      last = m.index + m[0].length;
    }
    var rest = content.slice(last).trim();
    if (rest) parts.push({ type: 'text', text: rest });
    return parts;
  }
  function withImageWidth(content, rel, width) {
    return content.replace(/!\[([^\]]*)\]\(([^)\s]+)\)/g, function (all, alt, src) {
      if (src !== rel) return all;
      var name = String(alt || '').split('|')[0].trim();
      return width ? '![' + name + '|' + width + '](' + src + ')' : '![' + name + '](' + src + ')';
    });
  }
  function assetUrl(rel) {
    return API + '/asset?path=' + encodeURIComponent(rel);
  }
  function readFileBase64(file) {
    return new Promise(function (resolve, reject) {
      var fr = new FileReader();
      fr.onload = function () {
        var str = String(fr.result || '');
        var i = str.indexOf(',');
        resolve(i >= 0 ? str.slice(i + 1) : str);
      };
      fr.onerror = function () { reject(new Error('读取文件失败')); };
      fr.readAsDataURL(file);
    });
  }
  var IMAGE_EXT_RE = /\.(png|jpe?g|gif|webp|svg|bmp|avif|heic|heif|tiff?)$/i;
  var IMAGE_MIME_EXT = {
    'image/png': '.png',
    'image/jpeg': '.jpg',
    'image/jpg': '.jpg',
    'image/gif': '.gif',
    'image/webp': '.webp',
    'image/svg+xml': '.svg',
    'image/bmp': '.bmp',
    'image/avif': '.avif',
    'image/heic': '.heic',
    'image/heif': '.heif',
    'image/tiff': '.tiff'
  };
  function isSupportedImageFile(file) {
    if (!file) return false;
    var mime = String(file.type || '').toLowerCase().trim();
    if (IMAGE_MIME_EXT[mime]) return true;
    var name = String(file.name || '').trim();
    if (IMAGE_EXT_RE.test(name)) return !mime || mime === 'application/octet-stream' || mime.indexOf('image/') === 0;
    return false;
  }
  function normalizeImageFilename(file) {
    var name = String((file && file.name) || '').trim();
    if (IMAGE_EXT_RE.test(name)) return name;
    var mime = String((file && file.type) || '').toLowerCase().trim();
    var ext = IMAGE_MIME_EXT[mime] || '.png';
    return (name || 'image') + ext;
  }
  function hasDroppedFiles(ev) {
    var dt = ev && ev.dataTransfer;
    if (!dt) return false;
    if (dt.files && dt.files.length > 0) return true;
    if (dt.types && Array.prototype.slice.call(dt.types).indexOf('Files') >= 0) return true;
    if (dt.items && dt.items.length > 0) {
      for (var i = 0; i < dt.items.length; i += 1) {
        if (dt.items[i] && dt.items[i].kind === 'file') return true;
      }
    }
    return false;
  }
  function shouldClearDragHighlight(ev) {
    var cur = ev && ev.currentTarget;
    var rel = ev && ev.relatedTarget;
    return !(cur && rel && cur.contains && cur.contains(rel));
  }
  function computeStats(days) {
    var dates = Object.keys(days).sort();
    var withContent = dates.filter(function (d) { return days[d].chars > 0; });
    var chars = 0, streak = 0, run = 0, prev = null, best = null;
    withContent.forEach(function (d) {
      chars += days[d].chars;
      run = prev !== null && addDays(prev, 1) === d ? run + 1 : 1;
      if (run > streak) streak = run;
      prev = d;
      if (best === null || days[d].chars > best.chars) best = { date: d, chars: days[d].chars };
    });
    var n = withContent.length;
    return { days: n, totalFiles: dates.length, chars: chars, avg: n ? Math.round(chars / n) : 0, streak: streak, best: best };
  }
  function trendPoints(granularity, anchor, days) {
    var out = [], i, d, ds, rec, p, total, y, m, sum;
    if (granularity === 'week') {
      var start = mondayOf(anchor);
      for (i = 0; i < 7; i += 1) {
        ds = addDays(start, i);
        rec = days[ds];
        out.push({ label: WEEK_SHORT[i], value: rec ? rec.chars : 0, current: ds === anchor });
      }
      return out;
    }
    if (granularity === 'month') {
      p = parseDate(anchor);
      total = daysInMonth(p.y, p.m);
      for (d = 1; d <= total; d += 1) {
        ds = dateStr(p.y, p.m, d);
        rec = days[ds];
        out.push({ label: d % 5 === 1 ? String(d) : '', value: rec ? rec.chars : 0, current: ds === anchor });
      }
      return out;
    }
    p = parseDate(anchor);
    y = p.y;
    for (m = 1; m <= 12; m += 1) {
      sum = 0;
      total = daysInMonth(y, m);
      for (d = 1; d <= total; d += 1) {
        rec = days[dateStr(y, m, d)];
        if (rec) sum += rec.chars;
      }
      out.push({ label: String(m), value: sum, current: m === p.m });
    }
    return out;
  }
  function trendPointsAll(days) {
    var dates = Object.keys(days).filter(function (d) { return days[d].chars > 0; }).sort();
    if (!dates.length) return [];
    var first = parseDate(dates[0]);
    var last = parseDate(dates[dates.length - 1]);
    var months = (last.y - first.y) * 12 + (last.m - first.m) + 1;
    var out = [], y, m, i, sum, total, d, rec;
    if (months > 24) {
      for (y = first.y; y <= last.y; y += 1) {
        sum = 0;
        dates.forEach(function (dt) { if (parseDate(dt).y === y) sum += days[dt].chars; });
        out.push({ label: String(y).slice(2), value: sum, current: y === last.y });
      }
      return out;
    }
    y = first.y;
    m = first.m;
    for (i = 0; i < months; i += 1) {
      sum = 0;
      total = daysInMonth(y, m);
      for (d = 1; d <= total; d += 1) {
        rec = days[dateStr(y, m, d)];
        if (rec) sum += rec.chars;
      }
      out.push({ label: m === 1 || i === 0 ? y + '/' + m : String(m), value: sum, current: false });
      m += 1;
      if (m > 12) { m = 1; y += 1; }
    }
    return out;
  }
  function heatGrid(scope, anchor, days) {
    var map = days || {};
    var cells = [], y, m, a, z, sum, n, d, rec, p, list = [], start, i, total, first;
    if (scope === 'all') {
      var written = Object.keys(map).filter(function (dt) { return (map[dt].chars || 0) > 0; }).sort();
      a = parseDate(written.length ? written[0] : anchor);
      z = parseDate(anchor);
      y = a.y; m = a.m;
      while (y < z.y || (y === z.y && m <= z.m)) {
        sum = 0;
        n = daysInMonth(y, m);
        for (d = 1; d <= n; d += 1) {
          rec = map[dateStr(y, m, d)];
          if (rec) sum += rec.chars || 0;
        }
        cells.push({ label: y + ' 年 ' + m + ' 月', value: sum });
        m += 1;
        if (m > 12) { m = 1; y += 1; }
      }
      return { cells: cells, unit: 'month' };
    }
    p = parseDate(anchor);
    if (scope === 'week') {
      start = mondayOf(anchor);
      for (i = 0; i < 7; i += 1) list.push(addDays(start, i));
    } else if (scope === 'year') {
      total = daysInMonth(p.y, 2) === 29 ? 366 : 365;
      first = dateStr(p.y, 1, 1);
      for (i = 0; i < total; i += 1) list.push(addDays(first, i));
    } else {
      n = daysInMonth(p.y, p.m);
      for (d = 1; d <= n; d += 1) list.push(dateStr(p.y, p.m, d));
    }
    cells = list.map(function (ds) {
      var r = map[ds];
      return { label: ds + ' ' + weekdayOf(ds), value: r ? r.chars || 0 : 0 };
    });
    return { cells: cells, unit: 'day' };
  }
  function periodLabel(granularity, anchor) {
    var p = parseDate(anchor);
    if (granularity === 'year') return p.y + ' 年';
    if (granularity === 'month') return p.y + ' 年 ' + p.m + ' 月';
    var start = mondayOf(anchor);
    var end = addDays(start, 6);
    var a = parseDate(start), b = parseDate(end);
    return a.m + ' 月 ' + a.d + ' 日 – ' + b.m + ' 月 ' + b.d + ' 日';
  }
  function fitClamp(el) {
    if (!el || !el.closest) return;
    var card = el.closest('.dd-ev');
    var main = el.closest('.dd-ev-main');
    if (!card || !main) return;
    var side = card.querySelector('.dd-ev-side');
    var lh = parseFloat(window.getComputedStyle(el).lineHeight) || 24;
    var ms = window.getComputedStyle(main);
    var padY = (parseFloat(ms.paddingTop) || 0) + (parseFloat(ms.paddingBottom) || 0);
    var sideH = 0;
    if (side) {
      var ss = window.getComputedStyle(side);
      var sp = (parseFloat(ss.paddingTop) || 0) + (parseFloat(ss.paddingBottom) || 0);
      var gap = parseFloat(ss.rowGap) || 0;
      var inner = 0;
      for (var i = 0; i < side.children.length; i += 1) inner += side.children[i].getBoundingClientRect().height;
      if (side.children.length > 1) inner += gap * (side.children.length - 1);
      sideH = inner + sp;
    }
    var avail = Math.max(sideH, lh + padY) - padY;
    var n = String(Math.max(1, Math.floor(avail / lh + 0.02)));
    if (el.style.getPropertyValue('-webkit-line-clamp') !== n) el.style.setProperty('-webkit-line-clamp', n);
  }
  function growEl(el) {
    if (!el) return;
    if (el.scrollHeight > el.offsetHeight) el.style.height = el.scrollHeight + 'px';
  }
  function el(tag, attrs, children) {
    var node = document.createElement(tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (k) {
        var v = attrs[k];
        if (v === null || v === undefined || v === false) return;
        if (k === 'className') node.className = v;
        else if (k === 'text') node.textContent = v;
        else if (k === 'style' && typeof v === 'object') Object.assign(node.style, v);
        else if (k.indexOf('on') === 0 && typeof v === 'function') node.addEventListener(k.slice(2).toLowerCase(), v);
        else if (v === true) node.setAttribute(k, '');
        else node.setAttribute(k, String(v));
      });
    }
    if (Array.isArray(children)) {
      children.forEach(function (ch) {
        if (ch === null || ch === undefined || ch === false) return;
        node.appendChild(typeof ch === 'string' || typeof ch === 'number' ? document.createTextNode(String(ch)) : ch);
      });
    }
    return node;
  }
  function svgEl(tag, attrs, children) {
    var node = document.createElementNS(SVG_NS, tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (k) {
        var v = attrs[k];
        if (v !== null && v !== undefined) node.setAttribute(k, String(v));
      });
    }
    if (Array.isArray(children)) {
      children.forEach(function (ch) { if (ch) node.appendChild(ch); });
    }
    return node;
  }
  function viewIcon(kind) {
    var common = { width: 13, height: 13, viewBox: '0 0 16 16', fill: 'none', stroke: 'currentColor', 'stroke-width': 1.4, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true' };
    if (kind === 'line') return svgEl('svg', common, [svgEl('polyline', { points: '2,12 6,7 9,9.5 14,3.5' })]);
    if (kind === 'heat') {
      return svgEl('svg', common, [
        svgEl('rect', { x: 2, y: 2, width: 4.4, height: 4.4, rx: 1 }),
        svgEl('rect', { x: 9.6, y: 2, width: 4.4, height: 4.4, rx: 1 }),
        svgEl('rect', { x: 2, y: 9.6, width: 4.4, height: 4.4, rx: 1 }),
        svgEl('rect', { x: 9.6, y: 9.6, width: 4.4, height: 4.4, rx: 1, fill: 'currentColor', stroke: 'none' })
      ]);
    }
    return svgEl('svg', common, [
      svgEl('line', { x1: 3.2, y1: 13, x2: 3.2, y2: 8.4 }),
      svgEl('line', { x1: 8, y1: 13, x2: 8, y2: 3.6 }),
      svgEl('line', { x1: 12.8, y1: 13, x2: 12.8, y2: 6.4 })
    ]);
  }
  function deferIcon() {
    return svgEl('svg', { width: 13, height: 13, viewBox: '0 0 16 16', fill: 'none', stroke: 'currentColor', 'stroke-width': 1.5, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true' }, [
      svgEl('line', { x1: 2.6, y1: 8, x2: 12.2, y2: 8 }),
      svgEl('polyline', { points: '8.4,4.2 12.2,8 8.4,11.8' })
    ]);
  }

  function isIMEComposing(ev) {
    return Boolean(ev && (ev.isComposing || ev.keyCode === 229));
  }
  function api(path, init) {
    return fetch(API + path, Object.assign({ credentials: 'same-origin' }, init || {})).then(function (res) {
      return res.json().catch(function () { return { ok: false, error: '响应不是 JSON' }; }).then(function (data) {
        if (!res.ok || data.ok === false) throw new Error(data.error || ('HTTP ' + res.status));
        return data;
      });
    });
  }

  var rootEl = document.getElementById('diary-app');
  var state = {
    granularity: (function () { var g = lsGet(LS.granularity, 'month'); return g === 'year' || g === 'week' ? g : 'month'; })(),
    anchor: null,
    today: null,
    range: null,
    statsRange: null,
    date: null,
    body: '',
    status: { kind: 'idle', text: '' },
    error: null,
    ready: false,
    calOpen: !lsGet(LS.calCollapsed, false),
    statsOpen: !lsGet(LS.statsCollapsed, false),
    statsView: lsGet(LS.statsView, 'bar'),
    statsScope: (function () {
      var v = lsGet(LS.statsScope, null);
      if (v === 'all' || v === 'year' || v === 'month' || v === 'week') return v;
      var g = lsGet(LS.granularity, 'month');
      return g === 'year' || g === 'week' ? g : 'month';
    })(),
    todoOpen: !lsGet(LS.todoCollapsed, false),
    sideW: (function () {
      var v = lsGet(LS.sideW, 268);
      return typeof v === 'number' && v >= 200 && v <= 720 ? v : 268;
    })(),
    dragging: false,
    cards: [],
    legacyText: '',
    rawMode: false,
    editingCard: null,
    cardDraft: null,
    tagPop: null,
    tagPos: null,
    tagPool: [],
    cardError: null,
    weather: '',
    weatherEdit: false,
    weatherDraft: '',
    dropCard: null,
    todoItems: [],
    todoDraft: '',
    todoError: null,
    todoAdding: false,
    editingTodo: null,
    editText: '',
    deferHint: null
  };

  var cardSeq = 0;
  var dirty = false;
  var cardDirty = false;
  var saveTimer = null;
  var cardTimer = null;
  var deferTimer = null;
  var weatherSkip = false;
  var isRendering = false;
  var isCardComposing = false;
  var isRawComposing = false;
  var cardSaveDeferred = false;
  var rawSaveDeferred = false;
  var lastHtml5DropAt = 0;
  var pendingSideRender = false;
  var currentSideEl = null;
  var errorNode = null;
  var weatherSlotEl = null;
  var statusNode = null;
  var meterNode = null;
  var cardInputEl = null;
  var rawInputEl = null;
  var todoDraftEl = null;
  var todoEditEl = null;
  var weatherInputRef = null;

  function updateStatusDOM() {
    if (!statusNode) return;
    statusNode.className = 'dd-status' + (state.status.kind === 'dirty' ? ' is-dirty' : state.status.kind === 'error' ? ' is-error' : '');
    statusNode.textContent = state.status.text;
  }
  function setStatus(kind, text) {
    state.status = { kind: kind, text: text };
    updateStatusDOM();
  }
  function updateErrorDOM() {
    if (!errorNode) return;
    var msg = state.cardError
      ? ('保存失败：' + state.cardError + '（内容还在，可稍后再试）')
      : (state.error || '');
    errorNode.textContent = msg;
    errorNode.hidden = !msg;
  }
  function showError() {
    if (errorNode && state.anchor) updateErrorDOM();
    else render();
  }
  function isSideInputFocused() {
    if (!state.todoAdding && state.editingTodo === null) return false;
    var ae = document.activeElement;
    return Boolean(ae && currentSideEl && currentSideEl.contains(ae) && (ae.tagName === 'INPUT' || ae.tagName === 'TEXTAREA'));
  }
  function updateMeterDOM() {
    if (!meterNode) return;
    if (state.rawMode) {
      meterNode.textContent = fmtNum(countChars(state.body)) + ' 字 · ' + countParagraphs(state.body) + ' 段';
    } else {
      var cc = state.cards.reduce(function (n, c) { return n + c.content.replace(/\s/g, '').length; }, 0);
      meterNode.textContent = state.cards.length + ' 条 · ' + fmtNum(cc) + ' 字';
    }
  }

  function applyEntry(r) {
    var text = String((r && r.body) || '');
    var sp = splitLegacy(text);
    state.cards = (sp.hasCards && Array.isArray(r.cards) ? r.cards : []).map(function (c) {
      return {
        id: 'c' + (++cardSeq),
        content: String((c && c.content) || ''),
        tags: Array.isArray(c && c.tags) ? c.tags.slice() : []
      };
    });
    state.legacyText = sp.legacy;
    state.body = text;
    state.rawMode = false;
    state.editingCard = null;
    state.cardDraft = null;
    state.tagPop = null;
    state.weatherEdit = false;
    state.weather = String((r && r.weather) || '');
    cardDirty = false;
    dirty = false;
    isCardComposing = false;
    isRawComposing = false;
    cardSaveDeferred = false;
    rawSaveDeferred = false;
    pendingSideRender = false;
  }

  function saveRaw(normalizeNow) {
    if (!dirty || !state.date) return Promise.resolve();
    var d = state.date;
    var text = normalizeNow ? normalizeIndent(state.body) : state.body;
    if (normalizeNow && text !== state.body && (!rawInputEl || document.activeElement !== rawInputEl)) {
      state.body = text;
    }
    dirty = false;
    setStatus('saving', '保存中…');
    return api('/entry', {
      method: 'PUT',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ date: d, body: text })
    }).then(function (r) {
      if (state.date === d) {
        if (!dirty) setStatus('saved', '已保存 ' + r.savedAt);
        state.error = null;
        updateErrorDOM();
      }
      if (state.range && d >= state.range.start && d <= state.range.end) {
        if (r.chars > 0) state.range.days[d] = { date: d, chars: r.chars, mtime: r.mtime };
        else delete state.range.days[d];
      }
      return loadRange(state.granularity, state.anchor || d).then(loadStatsRange);
    }).catch(function (e) {
      if (state.date === d) {
        dirty = true;
        setStatus('error', '保存失败');
        state.error = String((e && e.message) || e);
        showError();
      }
    });
  }

  function scheduleRawSave() {
    dirty = true;
    setStatus('dirty', '未保存…');
    if (saveTimer !== null) window.clearTimeout(saveTimer);
    saveTimer = window.setTimeout(function () {
      saveTimer = null;
      if (isRawComposing) {
        rawSaveDeferred = true;
        return;
      }
      saveRaw(true);
    }, 900);
  }

  function saveCards() {
    if (!cardDirty || !state.date) return Promise.resolve();
    var d = state.date;
    var payload = state.cards.map(function (c) { return { content: c.content, tags: c.tags.slice() }; });
    cardDirty = false;
    setStatus('saving', '保存中…');
    return api('/cards', {
      method: 'PUT',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ date: d, cards: payload })
    }).then(function () {
      if (state.date === d) {
        if (!cardDirty) setStatus('saved', '已保存');
        state.cardError = null;
        updateErrorDOM();
      }
      return api('/entry?date=' + d);
    }).then(function (r) {
      var chars = r.chars || 0;
      if (state.range && d >= state.range.start && d <= state.range.end) {
        if (chars > 0) state.range.days[d] = { date: d, chars: chars, mtime: r.mtime };
        else delete state.range.days[d];
      }
      if (state.date === d) state.legacyText = splitLegacy(r.body).legacy;
      return loadRange(state.granularity, state.anchor || d).then(loadStatsRange);
    }).catch(function (e) {
      if (state.date === d) {
        cardDirty = true;
        setStatus('error', '保存失败');
        state.cardError = String((e && e.message) || e);
        showError();
      }
    });
  }

  function scheduleCardSave() {
    cardDirty = true;
    setStatus('dirty', '未保存…');
    if (cardTimer !== null) window.clearTimeout(cardTimer);
    cardTimer = window.setTimeout(function () {
      cardTimer = null;
      if (isCardComposing) {
        cardSaveDeferred = true;
        return;
      }
      saveCards();
    }, 900);
  }

  function flush() {
    if (saveTimer !== null) { window.clearTimeout(saveTimer); saveTimer = null; }
    if (cardTimer !== null) { window.clearTimeout(cardTimer); cardTimer = null; }
    cardSaveDeferred = false;
    rawSaveDeferred = false;
    return Promise.all([saveRaw(true), saveCards()]);
  }

  function loadRange(g, a) {
    return api('/range?granularity=' + g + '&anchor=' + a).then(function (r) {
      state.range = r;
      renderSide(false);
    }).catch(function (e) {
      state.error = String((e && e.message) || e);
      showError();
    });
  }

  function loadStatsRange() {
    if (!state.ready || !state.anchor) return Promise.resolve();
    if (state.statsScope === state.granularity) return Promise.resolve();
    if (state.statsScope !== 'all') {
      return api('/range?granularity=' + state.statsScope + '&anchor=' + state.anchor).then(function (r) {
        state.statsRange = r;
        renderSide(false);
      }).catch(function () {});
    }
    var base = state.today || state.anchor;
    var y0 = base ? parseDate(base).y : new Date().getFullYear();
    var merged = {};
    var empty = 0;
    function step(y) {
      if (y < 2000 || empty >= 3) {
        state.statsRange = { days: merged, stats: computeStats(merged) };
        renderSide(false);
        return Promise.resolve();
      }
      return api('/range?granularity=year&anchor=' + y + '-01-01').then(function (r) {
        var ks = Object.keys((r && r.days) || {});
        if (!ks.length) empty += 1;
        else {
          empty = 0;
          ks.forEach(function (k) { merged[k] = r.days[k]; });
        }
        return step(y - 1);
      }).catch(function () {
        empty += 1;
        return step(y - 1);
      });
    }
    return step(y0);
  }

  function reloadTodo(d) {
    if (!d) return Promise.resolve();
    return api('/todo?date=' + d).then(function (r) {
      if (state.date !== d) return;
      state.todoItems = Array.isArray(r.items) ? r.items : [];
      state.todoError = null;
      renderSide(false);
    }).catch(function (e) {
      if (state.date !== d) return;
      state.todoItems = [];
      state.todoError = String((e && e.message) || e);
      renderSide(false);
    });
  }

  function todoPost(path, payload, d) {
    return api(path, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify(payload)
    }).then(function () { return reloadTodo(d); }).catch(function (e) {
      state.todoError = String((e && e.message) || e);
      renderSide(false);
    });
  }

  function openDate(d) {
    if (d === state.date) return Promise.resolve();
    return flush().then(function () {
      state.date = d;
      state.editingTodo = null;
      state.todoAdding = false;
      state.deferHint = null;
      state.status = { kind: 'idle', text: '' };
      state.cardError = null;
      return api('/entry?date=' + d);
    }).then(function (r) {
      applyEntry(r);
      state.error = null;
      render();
      return reloadTodo(d);
    }).catch(function (e) {
      state.error = String((e && e.message) || e);
      render();
    });
  }

  function dropEmpty(list, id) {
    var cur = list.filter(function (c) { return c.id === id; })[0];
    if (cur && !cur.content.trim() && cur.tags.length === 0) {
      return list.filter(function (c) { return c.id !== id; });
    }
    return list;
  }

  function commitCard(id) {
    if (state.editingCard !== id) return;
    state.cards = dropEmpty(state.cards, id);
    state.editingCard = null;
    state.cardDraft = null;
    isCardComposing = false;
    cardSaveDeferred = false;
    scheduleCardSave();
    render();
  }

  function addCard() {
    if (state.editingCard !== null) state.cards = dropEmpty(state.cards, state.editingCard);
    var id = 'c' + (++cardSeq);
    state.cards.push({ id: id, content: '', tags: [] });
    state.editingCard = id;
    state.cardDraft = id;
    state.tagPop = null;
    isCardComposing = false;
    cardSaveDeferred = false;
    render();
    focusEditingCard();
    return id;
  }

  function insertAssetPathsIntoCard(id, relPaths, errs) {
    var tokens = (Array.isArray(relPaths) ? relPaths : []).filter(Boolean).map(function (rel) { return '![](' + rel + ')'; });
    var errList = (Array.isArray(errs) ? errs : []).filter(Boolean);
    if (!tokens.length) {
      if (errList.length) {
        state.error = errList.join('；');
        showError();
      }
      return;
    }
    var targetId = id;
    var exists = state.cards.some(function (c) { return c.id === targetId; });
    if (!exists) targetId = addCard();
    state.cards = state.cards.map(function (c) {
      if (c.id !== targetId) return c;
      var head = c.content.replace(/\s+$/, '');
      return { id: c.id, content: (head ? head + '\n' : '') + tokens.join('\n'), tags: c.tags.slice() };
    });
    state.cardDraft = null;
    state.editingCard = targetId;
    state.cardError = null;
    state.error = errList.length ? errList.join('；') : null;
    scheduleCardSave();
    render();
    focusEditingCard();
  }

  function handleHostDropAssets(payload) {
    if (!payload || typeof payload !== 'object') return;
    if (Date.now() - lastHtml5DropAt < 800) return;
    var paths = Array.isArray(payload.paths) ? payload.paths.filter(Boolean) : [];
    var errs = Array.isArray(payload.errors) ? payload.errors.filter(Boolean) : [];
    if (!paths.length && !errs.length) return;
    if (!state.ready) {
      state.cardError = '日记还在加载，请稍后再拖入图片';
      showError();
      return;
    }
    if (state.rawMode) {
      state.error = '请返回卡片视图后再拖入图片';
      showError();
      return;
    }
    var targetId = null;
    if (typeof payload.x === 'number' && typeof payload.y === 'number' && document.elementFromPoint) {
      var hit = document.elementFromPoint(payload.x, payload.y);
      var cardEl = hit && hit.closest ? hit.closest('.dd-ev[data-card-id]') : null;
      if (cardEl && cardEl.getAttribute) targetId = cardEl.getAttribute('data-card-id');
    }
    if (!targetId) {
      if (!paths.length) {
        state.error = errs.join('；');
        showError();
        return;
      }
      targetId = addCard();
    }
    insertAssetPathsIntoCard(targetId, paths, errs);
  }

  function uploadImages(id, files, createdNew) {
    var all = Array.prototype.slice.call(files || []);
    var list = all.filter(isSupportedImageFile);
    if (!list.length) {
      if (createdNew && state.cardDraft === id) {
        state.cards = dropEmpty(state.cards, id);
        if (state.editingCard === id) state.editingCard = null;
        state.cardDraft = null;
        render();
      }
      if (all.length > 0) {
        state.error = '暂仅支持 png / jpg / gif / webp / svg / bmp / avif / heic / tiff 图片';
        showError();
      }
      return;
    }
    lastHtml5DropAt = Date.now();
    state.cardError = null;
    var relPaths = [];
    var chain = Promise.resolve();
    list.forEach(function (f) {
      var uploadName = normalizeImageFilename(f);
      chain = chain.then(function () { return readFileBase64(f); }).then(function (data) {
        return api('/asset', {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({ name: uploadName, data: data })
        });
      }).then(function (r) { relPaths.push(r.path); });
    });
    chain.then(function () {
      insertAssetPathsIntoCard(id, relPaths, []);
    }).catch(function (e) {
      if (createdNew && state.cardDraft === id) {
        state.cards = dropEmpty(state.cards, id);
        if (state.editingCard === id) state.editingCard = null;
        state.cardDraft = null;
        render();
      }
      state.cardError = String((e && e.message) || e);
      showError();
    });
  }

  function commitWeather(value) {
    state.weatherEdit = false;
    if (weatherSkip) { weatherSkip = false; updateWeatherDOM(false); return; }
    var v = String(value == null ? '' : value).replace(/\s+/g, ' ').trim();
    state.weather = v;
    updateWeatherDOM(false);
    if (!state.date) return;
    var d = state.date;
    api('/weather', {
      method: 'PUT',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ date: d, text: v })
    }).then(function (r) {
      if (state.date === d && !state.weatherEdit) {
        state.weather = String((r && r.weather) || '');
        updateWeatherDOM(false);
      }
    }).catch(function (e) {
      if (state.date === d) {
        state.error = '天气没存上：' + String((e && e.message) || e);
        showError();
      }
    });
  }

  function deferTodo(i) {
    var d = state.date, t = state.today, it = state.todoItems[i];
    if (!d || !t || !it || it.completed || d >= t) return;
    var text = String(it.text || '').trim();
    if (!text) return;
    function showHint(msg, err) {
      state.deferHint = { text: msg, err: !!err };
      if (deferTimer !== null) window.clearTimeout(deferTimer);
      deferTimer = window.setTimeout(function () {
        deferTimer = null;
        state.deferHint = null;
        renderSide(false);
      }, 2800);
      renderSide(false);
    }
    api('/todo?date=' + t).then(function (r) {
      var list = Array.isArray(r.items) ? r.items : [];
      if (list.some(function (x) { return String((x && x.text) || '').trim() === text; })) {
        showHint('今天清单里已经有这条了', false);
        return;
      }
      return api('/todo', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ date: t, text: text })
      }).then(function () { showHint('已推迟到今天（' + t + '）', false); });
    }).catch(function (e) {
      showHint('推迟失败：' + String((e && e.message) || e), true);
    });
  }

  function focusEditingCard() {
    if (!cardInputEl) return;
    var card = cardInputEl.closest('.dd-ev');
    var scroller = card ? card.closest('.dd-cards') : null;
    var before = card && scroller ? card.getBoundingClientRect().top : 0;
    try { cardInputEl.focus({ preventScroll: true }); } catch (e) { cardInputEl.focus(); }
    var n = cardInputEl.value.length;
    try { cardInputEl.setSelectionRange(n, n); } catch (e) {}
    growEl(cardInputEl);
    if (card && scroller) {
      var after = card.getBoundingClientRect().top;
      if (after !== before) scroller.scrollTop += after - before;
    }
  }

  function renderCardShell(title, sub, open, onToggle, extra, bodyChildren) {
    var head = el('header', { className: 'dd-card-head', onClick: onToggle }, [
      el('span', { className: 'dd-card-caret' + (open ? ' is-open' : ''), text: '▶' }),
      el('span', { className: 'dd-card-title', text: title }),
      sub ? el('span', { className: 'dd-card-sub', text: sub }) : null,
      extra ? el('span', { className: 'dd-card-extra', onClick: function (e) { e.stopPropagation(); } }, [extra]) : null
    ]);
    return el('section', { className: 'dd-card' }, [
      head,
      open ? el('div', { className: 'dd-card-body' }, bodyChildren) : null
    ]);
  }

  function renderTrendChart(points, mode, heat) {
    var H = 34;
    if (mode === 'heat' && heat) {
      var vals = heat.cells.filter(Boolean).map(function (c) { return c.value; });
      var hmax = Math.max(1, vals.length ? Math.max.apply(null, vals) : 0);
      var total = heat.cells.filter(Boolean).length;
      var cols = ! (heat.unit === 'month') && total <= 7
        ? 'repeat(auto-fit, minmax(12px, 24px))'
        : heat.unit === 'month'
          ? 'repeat(auto-fit, minmax(14px, 26px))'
          : total <= 31
            ? 'repeat(auto-fit, minmax(12px, 22px))'
            : 'repeat(auto-fit, minmax(4px, 8px))';
      return el('div', { className: 'dd-heat', style: { gridTemplateColumns: cols, gap: '2px', justifyContent: 'center' } },
        heat.cells.map(function (c) {
          return el('span', {
            className: 'dd-heat-cell' + (c.value > 0 ? '' : ' is-zero'),
            style: { opacity: c.value > 0 ? String(0.25 + 0.75 * (c.value / hmax)) : '1' },
            title: c.label + ' · ' + fmtNum(c.value) + ' 字'
          });
        })
      );
    }
    var values = points.map(function (p) { return p.value; });
    var max = Math.max(1, values.length ? Math.max.apply(null, values) : 0);
    var n = points.length || 1;
    if (mode === 'line') {
      var pts = points.map(function (p, i) {
        return {
          x: n === 1 ? 50 : (i * 100) / (n - 1),
          y: H - (p.value > 0 ? Math.max(1.2, (p.value / max) * H) : 0.8)
        };
      });
      var lineD = pts.map(function (pt, i) { return (i === 0 ? 'M' : 'L') + pt.x.toFixed(2) + ' ' + pt.y.toFixed(2); }).join(' ');
      var areaD = lineD + ' L' + pts[pts.length - 1].x.toFixed(2) + ' ' + H + ' L' + pts[0].x.toFixed(2) + ' ' + H + ' Z';
      return el('div', { className: 'dd-trend' }, [
        svgEl('svg', { class: 'dd-trend-svg', viewBox: '0 0 100 ' + H, preserveAspectRatio: 'none', 'aria-hidden': 'true' }, [
          svgEl('path', { d: areaD, fill: 'var(--dsw-alias-state-business-primary)', opacity: 0.12 }),
          svgEl('path', { d: lineD, fill: 'none', stroke: 'var(--dsw-alias-state-business-primary)', 'stroke-width': 1.6, 'stroke-linejoin': 'round', 'stroke-linecap': 'round', 'vector-effect': 'non-scaling-stroke' })
        ]),
        el('div', { className: 'dd-trend-labels' }, points.map(function (p) { return el('span', { text: p.label || '' }); }))
      ]);
    }
    var gap = n > 20 ? 0.6 : n > 10 ? 1.2 : 2.4;
    var barW = Math.max(0.8, 100 / n - gap);
    var bars = points.map(function (p, i) {
      var v = p.value;
      var hgt = v > 0 ? Math.max(1.2, (v / max) * H) : 0.8;
      var x = (i * 100) / n + gap / 2;
      return svgEl('rect', {
        x: x, y: H - hgt, width: barW, height: hgt, rx: 0.6,
        fill: v > 0 ? 'var(--dsw-alias-state-business-primary)' : 'var(--dsw-alias-border-l2)',
        opacity: v > 0 ? (p.current ? 1 : 0.72) : 0.5
      });
    });
    return el('div', { className: 'dd-trend' }, [
      svgEl('svg', { class: 'dd-trend-svg', viewBox: '0 0 100 ' + H, preserveAspectRatio: 'none', 'aria-hidden': 'true' }, bars),
      el('div', { className: 'dd-trend-labels' }, points.map(function (p) { return el('span', { text: p.label || '' }); }))
    ]);
  }

  function renderTagPop(c) {
    var inputEl = el('input', {
      className: 'dd-taginput',
      placeholder: '输入新标签，回车添加',
      spellcheck: 'false',
      onKeydown: function (ev) {
        if (isIMEComposing(ev)) return;
        if (ev.key === 'Enter') {
          ev.preventDefault();
          var name = String(ev.currentTarget.value || '').trim().replace(/^#+/, '');
          ev.currentTarget.value = '';
          if (!name) return;
          if (state.tagPool.indexOf(name) < 0) state.tagPool.push(name);
          api('/tags/name', {
            method: 'POST',
            headers: { 'content-type': 'application/json' },
            body: JSON.stringify({ name: name })
          }).catch(function () {});
          if (c.tags.indexOf(name) < 0) c.tags.push(name);
          state.cardDraft = null;
          scheduleCardSave();
          render();
        } else if (ev.key === 'Escape') {
          ev.preventDefault();
          state.tagPop = null;
          render();
        }
      }
    });
    var pop = el('div', {
      className: 'dd-tagpop',
      style: state.tagPos
        ? { top: state.tagPos.top + 'px', left: state.tagPos.left + 'px' }
        : { top: '80px', left: '80px' },
      onClick: function (ev) { ev.stopPropagation(); }
    }, [
      el('div', { className: 'dd-tagpool' }, state.tagPool.map(function (t) {
        var on = c.tags.indexOf(t) >= 0;
        return el('button', {
          type: 'button',
          className: 'dd-chip' + (on ? ' on' : ''),
          title: on ? '点标签从这张卡移除' : '点一下加到这张卡',
          onClick: function () {
            if (on) c.tags = c.tags.filter(function (x) { return x !== t; });
            else c.tags.push(t);
            state.cardDraft = null;
            scheduleCardSave();
            render();
          }
        }, [
          t,
          el('span', {
            className: 'dd-chip-x',
            text: '×',
            title: on ? '从这张卡移除' : '从全局预设删除',
            onClick: function (ev) {
              ev.stopPropagation();
              if (on) c.tags = c.tags.filter(function (x) { return x !== t; });
              else {
                state.tagPool = state.tagPool.filter(function (x) { return x !== t; });
                api('/tags/name', {
                  method: 'DELETE',
                  headers: { 'content-type': 'application/json' },
                  body: JSON.stringify({ name: t })
                }).catch(function () {});
              }
              scheduleCardSave();
              render();
            }
          })
        ]);
      })),
      inputEl,
      el('div', { className: 'dd-taghint', text: '新标签会进全局预设；可多选；× 从本卡移除或删预设' })
    ]);
    window.requestAnimationFrame(function () { try { inputEl.focus(); } catch (e) {} });
    return pop;
  }

  function renderCardItem(c) {
    var editing = state.editingCard === c.id;
    var draft = state.cardDraft === c.id;
    var cardParts = splitCardContent(c.content);
    var textParts = cardParts.filter(function (p) { return p.type === 'text'; });
    var imgParts = cardParts.filter(function (p) { return p.type === 'img'; });
    var viewNodes = [];
    if (editing) {
      var ta = el('textarea', {
        className: 'dd-ev-input',
        rows: 1,
        placeholder: '写点什么…（图片直接拖进来）',
        spellcheck: 'false',
        onCompositionstart: function () { isCardComposing = true; },
        onCompositionend: function (ev) {
          isCardComposing = false;
          c.content = ev.target.value;
          if (c.content.trim() && state.cardDraft === c.id) {
            state.cardDraft = null;
            var box = ev.target.closest('.dd-ev');
            if (box) box.classList.remove('is-draft');
          }
          updateMeterDOM();
          if (cardSaveDeferred || cardDirty) {
            cardSaveDeferred = false;
            scheduleCardSave();
          }
        },
        onInput: function (ev) {
          growEl(ev.target);
          c.content = ev.target.value;
          if (c.content.trim() && state.cardDraft === c.id) {
            state.cardDraft = null;
            var box = ev.target.closest('.dd-ev');
            if (box) box.classList.remove('is-draft');
          }
          scheduleCardSave();
          updateMeterDOM();
        },
        onBlur: function (ev) {
          if (isRendering) return;
          var to = ev.relatedTarget;
          var box = ev.currentTarget.closest('.dd-ev');
          if (to && box && box.contains(to)) return;
          commitCard(c.id);
        },
        onKeydown: function (ev) {
          if (isIMEComposing(ev)) return;
          if (ev.key === 'Escape' || (ev.key === 'Enter' && (ev.metaKey || ev.ctrlKey))) {
            ev.preventDefault();
            commitCard(c.id);
          }
        }
      });
      ta.value = c.content;
      cardInputEl = ta;
      viewNodes.push(ta);
    } else if (textParts.length) {
      textParts.forEach(function (p) { viewNodes.push(el('div', { className: 'dd-ev-text', text: p.text })); });
    } else if (imgParts.length) {
      viewNodes.push(el('div', { className: 'dd-ev-text dd-ev-imgph', text: '（图 ×' + imgParts.length + '）' }));
    } else {
      viewNodes.push(el('div', { className: 'dd-ev-text', text: '' }));
    }
    imgParts.forEach(function (p) {
      var img = el('img', { className: 'dd-ev-img', src: assetUrl(p.path), alt: '', draggable: 'false', style: p.width ? { width: p.width + 'px' } : null });
      var handle = el('span', {
        className: 'dd-ev-imghandle',
        title: '拖动改大小',
        onMousedown: function (ev) {
          ev.preventDefault();
          ev.stopPropagation();
          var wrap = ev.currentTarget.parentNode;
          var startX = ev.clientX;
          var startW = img.getBoundingClientRect().width;
          var boxW = (wrap && wrap.clientWidth) || startW;
          var w = startW;
          var move = function (e) {
            w = Math.max(60, Math.min(boxW, startW + (e.clientX - startX)));
            img.style.width = Math.round(w) + 'px';
          };
          var up = function () {
            window.removeEventListener('mousemove', move);
            window.removeEventListener('mouseup', up);
            document.body.style.userSelect = '';
            c.content = withImageWidth(c.content, p.path, w >= boxW - 6 ? null : Math.round(w));
            scheduleCardSave();
            render();
          };
          document.body.style.userSelect = 'none';
          window.addEventListener('mousemove', move);
          window.addEventListener('mouseup', up);
        }
      });
      viewNodes.push(el('div', {
        className: 'dd-ev-imgwrap',
        title: '拖右下角圆点改大小；双击恢复整宽',
        onClick: function (ev) { ev.stopPropagation(); },
        onDblclick: function (ev) {
          ev.stopPropagation();
          c.content = withImageWidth(c.content, p.path, null);
          scheduleCardSave();
          render();
        }
      }, [img, handle]));
    });

    var article = el('article', {
      'data-card-id': c.id,
      className: 'dd-ev' + (editing ? ' is-editing' : '') + (draft ? ' is-draft' : '') + (state.dropCard === c.id ? ' is-drop' : ''),
      onClick: function (ev) { ev.stopPropagation(); },
      onDragover: function (ev) {
        if (!hasDroppedFiles(ev)) return;
        ev.preventDefault();
        ev.stopPropagation();
        if (ev.dataTransfer) ev.dataTransfer.dropEffect = 'copy';
        if (state.dropCard !== c.id) { state.dropCard = c.id; article.classList.add('is-drop'); }
      },
      onDragleave: function (ev) {
        if (state.dropCard === c.id && shouldClearDragHighlight(ev)) { state.dropCard = null; article.classList.remove('is-drop'); }
      },
      onDrop: function (ev) {
        if (!hasDroppedFiles(ev)) return;
        ev.preventDefault();
        ev.stopPropagation();
        var droppedFiles = Array.prototype.slice.call((ev.dataTransfer && ev.dataTransfer.files) || []);
        state.dropCard = null;
        article.classList.remove('is-drop');
        uploadImages(c.id, droppedFiles, false);
      }
    }, [
      el('div', {
        className: 'dd-ev-main',
        onClick: editing ? null : function () {
          state.tagPop = null;
          state.editingCard = c.id;
          state.cardDraft = !c.content.trim() && c.tags.length === 0 ? c.id : null;
          render();
          focusEditingCard();
        }
      }, [el('div', { className: 'dd-ev-view' }, viewNodes)]),
      el('div', {
        className: 'dd-ev-side',
        title: '选择分类标签',
        onClick: function (ev) {
          if (state.tagPop === c.id) { state.tagPop = null; render(); return; }
          if (state.editingCard !== null && state.editingCard !== c.id) {
            state.cards = dropEmpty(state.cards, state.editingCard);
            state.editingCard = null;
            state.cardDraft = null;
            scheduleCardSave();
          }
          var r = article.getBoundingClientRect();
          var w = 232, hgt = 150;
          var left = Math.max(12, Math.min(window.innerWidth - w - 12, r.right - w - 46));
          var top = r.top;
          if (top + hgt > window.innerHeight - 12) top = Math.max(12, window.innerHeight - hgt - 12);
          state.tagPos = { top: top, left: left };
          state.tagPop = c.id;
          render();
        }
      }, c.tags.length ? c.tags.map(function (t) { return el('span', { className: 'dd-ev-tag', text: t }); }) : [el('span', { className: 'dd-ev-add', text: '#' })]),
      state.tagPop === c.id ? renderTagPop(c) : null
    ]);
    return article;
  }

  function buildSideEl() {
    var days = (state.range && state.range.days) || {};
    var stats = (state.range && state.range.stats) || { days: 0, chars: 0, avg: 0, streak: 0, best: null };
    var p = parseDate(state.anchor);
    var calBody;

    if (state.granularity === 'year') {
      var yCells = [];
      for (var m = 1; m <= 12; m += 1) {
        (function (month) {
          var sum = 0, cnt = 0, tot = daysInMonth(p.y, month);
          for (var d = 1; d <= tot; d += 1) {
            var rec = days[dateStr(p.y, month, d)];
            if (rec && rec.chars > 0) { sum += rec.chars; cnt += 1; }
          }
          var pct = stats.chars > 0 ? Math.round((sum / stats.chars) * 100) : 0;
          yCells.push(el('button', {
            type: 'button',
            className: 'dd-ycell' + (month === p.m ? ' is-current' : ''),
            title: p.y + ' 年 ' + month + ' 月 · ' + cnt + ' 天 · ' + fmtNum(sum) + ' 字',
            onClick: function () {
              var next = dateStr(p.y, month, 1);
              state.anchor = next;
              state.granularity = 'month';
              lsSet(LS.granularity, 'month');
              loadRange('month', next).then(loadStatsRange);
            }
          }, [
            el('span', { className: 'dd-ymonth', text: month + ' 月' }),
            el('span', { className: 'dd-ymeta', text: cnt + ' 天 · ' + fmtNum(sum) + ' 字' }),
            el('span', { className: 'dd-ybar' }, [el('i', { style: { width: Math.max(2, pct) + '%' } })])
          ]));
        })(m);
      }
      calBody = el('div', { className: 'dd-years' }, yCells);
    } else if (state.granularity === 'week') {
      var startW = mondayOf(state.anchor);
      var wCells = [];
      for (var wi = 0; wi < 7; wi += 1) {
        (function (idx) {
          var ds = addDays(startW, idx);
          var rec = days[ds];
          wCells.push(el('button', {
            type: 'button',
            className: 'dd-wcell' + (ds === state.date ? ' is-selected' : '') + (ds === state.today ? ' is-today' : ''),
            title: ds + (rec ? ' · ' + rec.chars + ' 字' : ''),
            onClick: function () {
              state.anchor = ds;
              if (state.range && (ds < state.range.start || ds > state.range.end)) loadRange(state.granularity, ds);
              openDate(ds);
            }
          }, [
            el('span', { className: 'dd-wday', text: WEEK_SHORT[idx] }),
            el('span', { className: 'dd-wnum', text: String(parseDate(ds).d) }),
            el('span', { className: 'dd-wchars', text: rec ? String(rec.chars) : '—' })
          ]));
        })(wi);
      }
      calBody = el('div', { className: 'dd-weeks' }, wCells);
    } else {
      var offset = firstWeekdayOffset(p.y, p.m);
      var total = daysInMonth(p.y, p.m);
      var gCells = [];
      for (var pi = 0; pi < offset; pi += 1) gCells.push(el('button', { type: 'button', className: 'dd-cell is-empty', disabled: true }));
      for (var di = 1; di <= total; di += 1) {
        (function (day) {
          var ds = dateStr(p.y, p.m, day);
          var rec = days[ds];
          var cls = ['dd-cell', rec ? 'has-entry' : '', ds === state.today ? 'is-today' : '', ds === state.date ? 'is-selected' : ''].filter(Boolean).join(' ');
          gCells.push(el('button', {
            type: 'button',
            className: cls,
            title: rec ? ds + ' · ' + rec.chars + ' 字' : ds,
            onClick: function () {
              state.anchor = ds;
              if (state.range && (ds < state.range.start || ds > state.range.end)) loadRange(state.granularity, ds);
              openDate(ds);
            }
          }, [String(day), rec ? el('span', { className: 'dd-dot' }) : null]));
        })(di);
      }
      calBody = el('div', null, [
        el('div', { className: 'dd-weekhead' }, WEEK_SHORT.map(function (w) { return el('span', { text: w }); })),
        el('div', { className: 'dd-grid' }, gCells)
      ]);
    }

    function shiftPeriod(delta) {
      var a = state.anchor;
      var next;
      if (state.granularity === 'year') {
        var yp = parseDate(a);
        next = dateStr(yp.y + delta, yp.m, Math.min(yp.d, daysInMonth(yp.y + delta, yp.m)));
      } else if (state.granularity === 'month') {
        var mp = parseDate(a);
        var y = mp.y, m = mp.m + delta;
        if (m < 1) { m = 12; y -= 1; }
        if (m > 12) { m = 1; y += 1; }
        next = dateStr(y, m, Math.min(mp.d, daysInMonth(y, m)));
      } else {
        next = addDays(a, delta * 7);
      }
      state.anchor = next;
      loadRange(state.granularity, next).then(loadStatsRange);
    }

    var calCard = renderCardShell(
      '日记日历',
      stats.days + ' 天',
      state.calOpen,
      function () { state.calOpen = !state.calOpen; lsSet(LS.calCollapsed, !state.calOpen); renderSide(true); },
      null,
      [
        el('div', { className: 'dd-seg' }, [['year', '年'], ['month', '月'], ['week', '周']].map(function (pair) {
          return el('button', {
            type: 'button',
            className: state.granularity === pair[0] ? 'on' : '',
            text: pair[1],
            onClick: function () {
              if (state.granularity === pair[0]) return;
              state.granularity = pair[0];
              lsSet(LS.granularity, pair[0]);
              loadRange(pair[0], state.anchor).then(loadStatsRange);
            }
          });
        })),
        el('div', { className: 'dd-period' }, [
          el('button', { type: 'button', className: 'dd-navbtn', text: '‹', title: '上一段', onClick: function () { shiftPeriod(-1); } }),
          el('span', { className: 'dd-period-label', text: periodLabel(state.granularity, state.anchor) }),
          el('button', { type: 'button', className: 'dd-navbtn', text: '›', title: '下一段', onClick: function () { shiftPeriod(1); } }),
          el('button', {
            type: 'button',
            className: 'dd-today-btn',
            text: '今天',
            title: '回到今天',
            onClick: function () {
              if (!state.today) return;
              state.anchor = state.today;
              loadRange(state.granularity, state.today).then(loadStatsRange);
              openDate(state.today);
            }
          })
        ]),
        calBody
      ]
    );

    var scoped = state.statsScope === state.granularity ? state.range : state.statsRange;
    var scopedDays = (scoped && scoped.days) || {};
    var scopedStats = (scoped && scoped.stats) || { days: 0, chars: 0, avg: 0, streak: 0, best: null };
    var points = state.statsScope === 'all' ? trendPointsAll(scopedDays) : trendPoints(state.statsScope, state.anchor, scopedDays);
    var hasTrend = points.some(function (pt) { return pt.value > 0; });

    var statsCard = renderCardShell(
      '统计',
      fmtNum(scopedStats.chars) + ' 字',
      state.statsOpen,
      function () { state.statsOpen = !state.statsOpen; lsSet(LS.statsCollapsed, !state.statsOpen); renderSide(true); },
      el('span', { className: 'dd-viewseg' }, [['bar', '柱状'], ['line', '折线'], ['heat', '热力']].map(function (pair) {
        return el('button', {
          type: 'button',
          className: 'dd-viewbtn' + (state.statsView === pair[0] ? ' on' : ''),
          title: pair[1] + '视图',
          'aria-pressed': state.statsView === pair[0] ? 'true' : 'false',
          onClick: function () { state.statsView = pair[0]; lsSet(LS.statsView, pair[0]); renderSide(true); }
        }, [viewIcon(pair[0])]);
      })),
      [
        el('div', { className: 'dd-scopebar' }, [
          el('div', { className: 'dd-seg' }, [['all', '全部'], ['year', '年'], ['month', '月'], ['week', '周']].map(function (pair) {
            return el('button', {
              type: 'button',
              className: state.statsScope === pair[0] ? 'on' : '',
              title: pair[1] + '口径',
              text: pair[1],
              onClick: function () {
                state.statsScope = pair[0];
                lsSet(LS.statsScope, pair[0]);
                renderSide(true);
                loadStatsRange();
              }
            });
          }))
        ]),
        el('div', { className: 'dd-stats' }, [
          el('div', { className: 'dd-stat' }, [el('div', { className: 'dd-stat-k', text: '写了' }), el('div', { className: 'dd-stat-v' }, [String(scopedStats.days), el('small', { text: '天' })])]),
          el('div', { className: 'dd-stat' }, [el('div', { className: 'dd-stat-k', text: '总字数' }), el('div', { className: 'dd-stat-v', text: fmtNum(scopedStats.chars) })]),
          el('div', { className: 'dd-stat' }, [el('div', { className: 'dd-stat-k', text: '日均' }), el('div', { className: 'dd-stat-v', text: fmtNum(scopedStats.avg) })]),
          el('div', { className: 'dd-stat' }, [el('div', { className: 'dd-stat-k', text: '最长连续' }), el('div', { className: 'dd-stat-v' }, [String(scopedStats.streak), el('small', { text: '天' })])])
        ]),
        (hasTrend || state.statsView === 'heat')
          ? renderTrendChart(points, state.statsView, state.statsView === 'heat' ? heatGrid(state.statsScope, state.anchor, scopedDays) : null)
          : el('div', { className: 'dd-trend-empty', text: '这段还没有内容' })
      ]
    );

    var todoRows = [];
    var todoDraftInput = null;
    if (state.todoAdding) {
      todoDraftInput = el('input', {
        className: 'dd-todo-edit',
        placeholder: '写点什么…',
        spellcheck: 'false',
        onInput: function (ev) { state.todoDraft = ev.target.value; },
        onBlur: function () {
          if (isRendering) return;
          var text = state.todoDraft.trim();
          state.todoAdding = false;
          state.todoDraft = '';
          if (text && state.date) todoPost('/todo', { date: state.date, text: text }, state.date);
          else renderSide(false);
        },
        onKeydown: function (ev) {
          if (isIMEComposing(ev)) return;
          if (ev.key === 'Enter') { ev.preventDefault(); ev.currentTarget.blur(); }
          else if (ev.key === 'Escape') { ev.preventDefault(); state.todoAdding = false; state.todoDraft = ''; renderSide(true); }
        }
      });
      todoDraftInput.value = state.todoDraft;
      todoRows.push(el('div', { className: 'dd-todo-row is-draft' }, [el('span', { className: 'dd-todo-radio' }), todoDraftInput]));
    }
    var todoEditInput = null;
    state.todoItems.forEach(function (it, i) {
      var isEdit = state.editingTodo === i;
      var canDefer = !it.completed && !isEdit && state.date && state.today && state.date < state.today;
      var rowContent;
      if (isEdit) {
        todoEditInput = el('input', {
          className: 'dd-todo-edit',
          spellcheck: 'false',
          onInput: function (ev) { state.editText = ev.target.value; },
          onBlur: function () {
            if (isRendering) return;
            var text = state.editText.trim();
            state.editingTodo = null;
            if (text === it.text) { renderSide(false); return; }
            if (!text) todoPost('/todo/delete', { date: state.date, index: i }, state.date);
            else todoPost('/todo/update', { date: state.date, index: i, text: text }, state.date);
          },
          onKeydown: function (ev) {
            if (isIMEComposing(ev)) return;
            if (ev.key === 'Enter') { ev.preventDefault(); ev.currentTarget.blur(); }
            else if (ev.key === 'Escape') { ev.preventDefault(); state.editingTodo = null; renderSide(true); }
            else if (ev.key === 'Backspace' && state.editText === '') { ev.preventDefault(); state.editingTodo = null; todoPost('/todo/delete', { date: state.date, index: i }, state.date); }
          }
        });
        todoEditInput.value = state.editText;
        rowContent = todoEditInput;
      } else {
        rowContent = el('span', { className: 'dd-todo-text', text: it.text });
      }
      todoRows.push(el('div', {
        className: 'dd-todo-row' + (it.completed ? ' is-done' : ''),
        onClick: isEdit ? null : function () {
          state.todoAdding = false;
          state.editingTodo = i;
          state.editText = it.text;
          renderSide(true);
        }
      }, [
        el('span', {
          className: 'dd-todo-radio',
          title: it.completed ? '标记为未完成' : '标记为已完成',
          onClick: function (ev) {
            ev.stopPropagation();
            if (isEdit || !state.date) return;
            todoPost('/todo/toggle', { date: state.date, index: i }, state.date);
          }
        }),
        rowContent,
        canDefer ? el('button', {
          type: 'button',
          className: 'dd-todo-defer',
          title: '推迟到今天（' + state.today + '）：复制到今天的清单',
          'aria-label': '推迟到今天',
          onClick: function (ev) { ev.stopPropagation(); deferTodo(i); }
        }, [deferIcon()]) : null
      ]));
    });

    var todoCard = renderCardShell(
      '待办',
      '',
      state.todoOpen,
      function () { state.todoOpen = !state.todoOpen; lsSet(LS.todoCollapsed, !state.todoOpen); renderSide(true); },
      el('button', {
        type: 'button',
        className: 'dd-todo-add',
        text: '＋',
        title: '添加待办',
        onClick: function () {
          state.todoOpen = true;
          state.editingTodo = null;
          state.todoAdding = true;
          renderSide(true);
        }
      }),
      [
        state.todoError ? el('div', { className: 'dd-todo-err', text: '待办加载失败：' + state.todoError }) : null,
        (state.todoItems.length === 0 && !state.todoAdding) ? el('div', { className: 'dd-todo-empty', text: state.date ? '这一天还没有待办' : '先选一个日期' }) : null,
        el('div', { className: 'dd-todo-list' }, todoRows),
        state.deferHint ? el('div', { className: 'dd-todo-hint' + (state.deferHint.err ? ' is-err' : ''), text: state.deferHint.text }) : null
      ]
    );

    var sideEl = el('aside', { className: 'dd-side', style: { flexBasis: state.sideW + 'px' } }, [calCard, statsCard, todoCard]);
    return { sideEl: sideEl, todoDraftInput: todoDraftInput, todoEditInput: todoEditInput };
  }

  function renderSide(force) {
    if (!state.anchor || !currentSideEl || !currentSideEl.parentNode) {
      render();
      return;
    }
    if (!force && isSideInputFocused()) {
      pendingSideRender = true;
      return;
    }
    pendingSideRender = false;
    var prevScroll = currentSideEl.scrollTop;
    var built = buildSideEl();
    isRendering = true;
    try {
      if (typeof currentSideEl.replaceWith === 'function') currentSideEl.replaceWith(built.sideEl);
      else currentSideEl.parentNode.replaceChild(built.sideEl, currentSideEl);
      currentSideEl = built.sideEl;
    } finally {
      isRendering = false;
    }
    if (prevScroll) currentSideEl.scrollTop = prevScroll;
    todoDraftEl = built.todoDraftInput;
    todoEditEl = built.todoEditInput;
    if (force) {
      if (todoDraftEl) try { todoDraftEl.focus(); } catch (e) {}
      if (todoEditEl) try { todoEditEl.focus(); } catch (e) {}
    }
  }

  function buildWeatherNode() {
    if (state.weatherEdit) {
      var input = el('input', {
        className: 'dd-weather-input',
        placeholder: '晴 6~17°',
        spellcheck: 'false',
        onBlur: function (ev) {
          if (isRendering) return;
          commitWeather(ev.target.value);
        },
        onKeydown: function (ev) {
          if (isIMEComposing(ev)) return;
          if (ev.key === 'Enter') { ev.preventDefault(); ev.currentTarget.blur(); }
          else if (ev.key === 'Escape') { ev.preventDefault(); weatherSkip = true; ev.currentTarget.blur(); }
        }
      });
      input.value = state.weatherDraft;
      weatherInputRef = input;
      return input;
    }
    weatherInputRef = null;
    return el('button', {
      type: 'button',
      className: 'dd-weather' + (state.weather ? '' : ' is-empty'),
      title: state.weather ? '点一下改天气（存进这篇的 frontmatter）' : '记录这一天的天气',
      text: state.weather || '＋ 天气',
      onClick: function () {
        if (!state.ready) return;
        state.weatherDraft = state.weather;
        state.weatherEdit = true;
        updateWeatherDOM(true);
      }
    });
  }

  function updateWeatherDOM(shouldFocus) {
    if (!weatherSlotEl) return;
    var next = buildWeatherNode();
    isRendering = true;
    try {
      weatherSlotEl.textContent = '';
      weatherSlotEl.appendChild(next);
    } finally {
      isRendering = false;
    }
    if (shouldFocus && weatherInputRef) {
      try { weatherInputRef.focus(); weatherInputRef.select(); } catch (e) {}
    }
  }

  function render() {
    var prevScroll = {};
    var prevCardsEl = rootEl.querySelector('.dd-cards');
    if (prevCardsEl) prevScroll.cards = prevCardsEl.scrollTop;
    var prevSideEl = rootEl.querySelector('.dd-side');
    if (prevSideEl) prevScroll.side = prevSideEl.scrollTop;

    var activeFocus = null;
    var ae = document.activeElement;
    if (ae && rootEl.contains(ae)) {
      if (cardInputEl && ae === cardInputEl && state.editingCard !== null) {
        activeFocus = {
          kind: 'card',
          id: state.editingCard,
          start: typeof ae.selectionStart === 'number' ? ae.selectionStart : null,
          end: typeof ae.selectionEnd === 'number' ? ae.selectionEnd : null,
          dir: ae.selectionDirection || 'none'
        };
      } else if (rawInputEl && ae === rawInputEl && state.rawMode) {
        activeFocus = {
          kind: 'raw',
          start: typeof ae.selectionStart === 'number' ? ae.selectionStart : null,
          end: typeof ae.selectionEnd === 'number' ? ae.selectionEnd : null,
          dir: ae.selectionDirection || 'none'
        };
      }
    }

    cardInputEl = null;
    rawInputEl = null;
    todoDraftEl = null;
    todoEditEl = null;
    weatherInputRef = null;
    currentSideEl = null;
    errorNode = null;
    weatherSlotEl = null;

    if (!state.anchor) {
      isRendering = true;
      try {
        rootEl.textContent = '';
        rootEl.appendChild(el('div', { className: 'dd-loading', text: state.error ? ('打开日记失败：' + state.error) : '正在打开日记…' }));
      } finally {
        isRendering = false;
      }
      return;
    }

    var builtSide = buildSideEl();
    var sideEl = builtSide.sideEl;
    todoDraftEl = builtSide.todoDraftInput;
    todoEditEl = builtSide.todoEditInput;
    var splitEl = el('div', {
      className: 'dd-split' + (state.dragging ? ' is-drag' : ''),
      title: '拖动调整左右栏宽度（双击复位）',
      onDblclick: function () { state.sideW = 268; lsSet(LS.sideW, 268); renderSide(false); },
      onMousedown: function (ev) {
        ev.preventDefault();
        var startX = ev.clientX;
        var startW = state.sideW;
        var hostW = rootEl.clientWidth || window.innerWidth || 1000;
        state.dragging = true;
        splitEl.classList.add('is-drag');
        document.body.style.cursor = 'col-resize';
        document.body.style.userSelect = 'none';
        var move = function (e) {
          var maxW = Math.max(200, Math.min(720, hostW - 320));
          var w = Math.max(200, Math.min(maxW, startW + (e.clientX - startX)));
          state.sideW = w;
          if (currentSideEl) currentSideEl.style.flexBasis = w + 'px';
        };
        var up = function () {
          window.removeEventListener('mousemove', move);
          window.removeEventListener('mouseup', up);
          window.removeEventListener('blur', up);
          document.body.style.cursor = '';
          document.body.style.userSelect = '';
          state.dragging = false;
          splitEl.classList.remove('is-drag');
          lsSet(LS.sideW, state.sideW);
        };
        window.addEventListener('mousemove', move);
        window.addEventListener('mouseup', up);
        window.addEventListener('blur', up);
      }
    });

    statusNode = el('span', { className: 'dd-status' });
    updateStatusDOM();
    weatherSlotEl = el('span', { className: 'dd-weather-slot' }, [buildWeatherNode()]);

    var headEl = el('div', { className: 'dd-editor-head' }, [
      el('span', { className: 'dd-title' }, [state.date || '—', el('small', { text: state.date ? weekdayOf(state.date) : '' })]),
      state.rawMode ? el('button', {
        type: 'button',
        className: 'dd-rawbtn',
        text: '返回卡片',
        onClick: function () {
          flush().then(function () {
            if (!state.date) return;
            return api('/entry?date=' + state.date).then(function (r) {
              applyEntry(r);
              state.error = null;
              render();
            });
          }).catch(function (e) {
            state.error = String((e && e.message) || e);
            showError();
          });
        }
      }) : null,
      statusNode,
      weatherSlotEl
    ]);

    var contentArea;
    if (state.rawMode) {
      var rawTa = el('textarea', {
        className: 'dd-textarea',
        placeholder: '整篇原文在这里，改完离开自动保存。',
        spellcheck: 'false',
        disabled: !state.ready,
        onCompositionstart: function () { isRawComposing = true; },
        onCompositionend: function (ev) {
          isRawComposing = false;
          state.body = ev.target.value;
          updateMeterDOM();
          if (rawSaveDeferred || dirty) {
            rawSaveDeferred = false;
            scheduleRawSave();
          }
        },
        onInput: function (ev) {
          state.body = ev.target.value;
          scheduleRawSave();
          updateMeterDOM();
        },
        onKeydown: function (ev) {
          if ((ev.metaKey || ev.ctrlKey) && ev.key === 's') { ev.preventDefault(); flush(); return; }
          if (ev.key === 'Enter' && !ev.metaKey && !ev.ctrlKey && !ev.shiftKey && !isIMEComposing(ev)) {
            ev.preventDefault();
            var t = ev.target;
            var start = t.selectionStart, end = t.selectionEnd;
            var insert = '\n' + FULL;
            state.body = state.body.slice(0, start) + insert + state.body.slice(end);
            t.value = state.body;
            t.selectionStart = t.selectionEnd = start + insert.length;
            scheduleRawSave();
            updateMeterDOM();
          }
        }
      });
      rawTa.value = state.body;
      rawInputEl = rawTa;
      contentArea = rawTa;
    } else {
      var legacyBlocks = parseLegacyBlocks(state.legacyText);
      var cardsNodes = [];
      if (state.legacyText) {
        cardsNodes.push(el('div', { className: 'dd-legacy', onClick: function (ev) { ev.stopPropagation(); } }, [
          el('div', { className: 'dd-legacy-head' }, [
            el('span', { text: '旧正文 · 只读 · 按【区块】展示' }),
            el('button', {
              type: 'button',
              className: 'dd-rawbtn',
              text: '编辑原文',
              onClick: function () {
                state.rawMode = true;
                state.editingCard = null;
                state.cardDraft = null;
                state.tagPop = null;
                setStatus('idle', '');
                render();
              }
            })
          ])
        ].concat(legacyBlocks.map(function (b) {
          return el('div', null, [
            b.label ? el('div', { className: 'dd-legacy-label', text: '【' + b.label + '】' }) : null,
            el('div', { className: 'dd-legacy-text', text: b.text })
          ]);
        }))));
      }
      state.cards.forEach(function (c) { cardsNodes.push(renderCardItem(c)); });
      if (!state.cards.length) {
        cardsNodes.push(el('div', { className: 'dd-cards-empty' }, [
          el('b', { text: '这一天还没有记录' }),
          el('span', { text: '点这块空白处，直接开始写第一条' })
        ]));
      }
      var cardsWrap = el('div', {
        className: 'dd-cards' + (state.dropCard === '__blank' ? ' is-drop' : ''),
        onScroll: function () { if (state.tagPop !== null) { state.tagPop = null; render(); } },
        onClick: function () {
          if (state.tagPop !== null) { state.tagPop = null; render(); return; }
          addCard();
        },
        onDragover: function (ev) {
          if (!hasDroppedFiles(ev)) return;
          ev.preventDefault();
          ev.stopPropagation();
          if (ev.dataTransfer) ev.dataTransfer.dropEffect = 'copy';
          if (state.dropCard !== '__blank') { state.dropCard = '__blank'; cardsWrap.classList.add('is-drop'); }
        },
        onDragleave: function (ev) {
          if (state.dropCard === '__blank' && shouldClearDragHighlight(ev)) { state.dropCard = null; cardsWrap.classList.remove('is-drop'); }
        },
        onDrop: function (ev) {
          if (!hasDroppedFiles(ev)) return;
          ev.preventDefault();
          ev.stopPropagation();
          var droppedFiles = Array.prototype.slice.call((ev.dataTransfer && ev.dataTransfer.files) || []);
          state.dropCard = null;
          cardsWrap.classList.remove('is-drop');
          var id = addCard();
          uploadImages(id, droppedFiles, true);
        }
      }, cardsNodes);
      contentArea = cardsWrap;
    }

    meterNode = el('div', { className: 'dd-meter' });
    updateMeterDOM();

    errorNode = el('p', { className: 'dd-err' });
    updateErrorDOM();

    var mainCard = el('div', {
      className: 'dd-main-card',
      onDragover: function (ev) {
        if (!hasDroppedFiles(ev)) return;
        ev.preventDefault();
        ev.stopPropagation();
        if (ev.dataTransfer) ev.dataTransfer.dropEffect = 'copy';
      },
      onDrop: function (ev) {
        if (!hasDroppedFiles(ev)) return;
        ev.preventDefault();
        ev.stopPropagation();
        var droppedFiles = Array.prototype.slice.call((ev.dataTransfer && ev.dataTransfer.files) || []);
        if (state.rawMode) {
          state.error = '请返回卡片视图后再拖入图片';
          showError();
          return;
        }
        var id = addCard();
        uploadImages(id, droppedFiles, true);
      }
    }, [
      headEl,
      errorNode,
      contentArea,
      meterNode
    ]);

    isRendering = true;
    try {
      rootEl.textContent = '';
      rootEl.appendChild(sideEl);
      rootEl.appendChild(splitEl);
      rootEl.appendChild(el('main', { className: 'dd-editor' }, [mainCard]));
      currentSideEl = sideEl;
    } finally {
      isRendering = false;
    }

    var nextCardsEl = rootEl.querySelector('.dd-cards');
    if (nextCardsEl && prevScroll.cards) nextCardsEl.scrollTop = prevScroll.cards;
    var nextSideEl = rootEl.querySelector('.dd-side');
    if (nextSideEl && prevScroll.side) nextSideEl.scrollTop = prevScroll.side;

    var textNodes = rootEl.querySelectorAll('.dd-ev-text');
    for (var ti = 0; ti < textNodes.length; ti += 1) fitClamp(textNodes[ti]);

    if (activeFocus) {
      var target = activeFocus.kind === 'card' ? cardInputEl : activeFocus.kind === 'raw' ? rawInputEl : null;
      if (target && target !== document.activeElement) {
        try { target.focus({ preventScroll: true }); } catch (e) { try { target.focus(); } catch (e2) {} }
        if (activeFocus.start !== null && activeFocus.end !== null) {
          try { target.setSelectionRange(activeFocus.start, activeFocus.end, activeFocus.dir); } catch (e) {}
        }
        if (activeFocus.kind === 'card') growEl(target);
      }
    } else {
      if (todoDraftEl) try { todoDraftEl.focus(); } catch (e) {}
      if (todoEditEl) try { todoEditEl.focus(); } catch (e) {}
      if (weatherInputRef) try { weatherInputRef.focus(); weatherInputRef.select(); } catch (e) {}
    }
  }

  document.addEventListener('mousedown', function (ev) {
    if (state.tagPop === null) return;
    var target = ev.target;
    if (target && target.closest && (target.closest('.dd-tagpop') || target.closest('.dd-ev-side'))) return;
    state.tagPop = null;
    render();
  });
  document.addEventListener('dragover', function (ev) {
    if (!hasDroppedFiles(ev)) return;
    ev.preventDefault();
    if (ev.dataTransfer) ev.dataTransfer.dropEffect = state.rawMode ? 'none' : 'copy';
  });
  document.addEventListener('drop', function (ev) {
    if (!hasDroppedFiles(ev)) return;
    ev.preventDefault();
    state.dropCard = null;
  });
  document.addEventListener('keydown', function (ev) {
    if ((ev.metaKey || ev.ctrlKey) && ev.key === 's') {
      ev.preventDefault();
      flush();
    }
  });
  window.addEventListener('pagehide', function () { flush(); });
  window.addEventListener('beforeunload', function () { flush(); });

  function bootstrapHost() {
    if (window.assetry && window.assetry.on) {
      window.assetry.on('theme', applyHostPrefs);
      window.assetry.on('context', applyHostPrefs);
      window.assetry.on('diary.drop-assets', handleHostDropAssets);
    }
    if (window.assetry && window.assetry.host && window.assetry.host.info) {
      window.assetry.host.info().then(applyHostPrefs).catch(function () {});
    }
  }

  function init() {
    bootstrapHost();
    api('/meta').then(function (meta) {
      state.today = meta.today;
      state.anchor = meta.today;
      state.date = meta.today;
      return Promise.all([
        api('/range?granularity=' + state.granularity + '&anchor=' + meta.today),
        api('/entry?date=' + meta.today),
        api('/tags').catch(function () { return { tags: [] }; }),
        api('/todo?date=' + meta.today).catch(function () { return { items: [] }; })
      ]);
    }).then(function (res) {
      state.range = res[0];
      applyEntry(res[1]);
      state.tagPool = (Array.isArray(res[2].tags) ? res[2].tags : []).map(function (t) { return String(t).replace(/^#+/, ''); }).filter(Boolean);
      state.todoItems = Array.isArray(res[3].items) ? res[3].items : [];
      state.ready = true;
      render();
      loadStatsRange();
    }).catch(function (e) {
      state.error = String((e && e.message) || e);
      render();
    });
  }

  init();
})();
