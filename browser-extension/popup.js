'use strict';
(() => {
  const $ = (id) => document.getElementById(id);
  const send = (type, args = {}) => chrome.runtime.sendMessage({ type, ...args });
  let state, tab, platform, content, pending, x, noticeTimer, tipTimer, lastFeedbackAt = 0, inspectedAsPlatform = false;
  let view = 'content', collecting = false, errorText = '', saving = false;
  const text = (id, value) => { $(id).textContent = value || ''; };
  const show = (id, visible) => { $(id).hidden = !visible; };
  function icon(name) {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    const use = document.createElementNS(svg.namespaceURI, 'use');
    use.setAttribute('href', 'icons/popup.svg#' + name);
    svg.setAttribute('aria-hidden', 'true');
    svg.append(use);
    return svg;
  }
  for (const b of document.querySelectorAll('[data-icon]')) b.prepend(icon(b.dataset.icon));
  for (const b of document.querySelectorAll('[data-tooltip]')) {
    const hide = () => { clearTimeout(tipTimer); show('tooltip', false); };
    const reveal = () => {
      hide();
      tipTimer = setTimeout(() => {
        const pos = b.getBoundingClientRect();
        if (!pos.width) return;
        text('tooltip', b.dataset.tooltip);
        show('tooltip', true);
        $('tooltip').style.top = pos.bottom + 4 + 'px';
        $('tooltip').style.left = Math.max(8, Math.min(pos.left, innerWidth - $('tooltip').offsetWidth - 8)) + 'px';
      }, 380);
    };
    b.onpointerenter = reveal;
    b.onfocus = () => { if (b.matches(':focus-visible')) reveal(); };
    b.onpointerleave = b.onblur = b.onpointerdown = hide;
  }
  function notice(level, message, duration = 2400) {
    clearTimeout(noticeTimer);
    $('feedback').className = 'row ' + level;
    text('message', message);
    show('feedback', message);
    if (message && level === 'success') noticeTimer = setTimeout(() => show('feedback', false), duration);
  }
  function bind(id, fn) {
    $(id).onclick = async () => {
      $(id).disabled = true;
      try { await fn(); }
      catch (e) { notice('error', e.message); }
      finally { $(id).disabled = false; if (id === 'save') updateSelection(); }
    };
  }
  const statuses = { ready: '已就绪', unpaired: '未配对', token_invalid: '验证失败', unmounted: '库未挂载', read_only: '库只读', disconnected: '库离线', offline_app: '未连接' };
  const guidance = {
    unpaired: '请在桌面端允许配对。', token_invalid: '请重新加载扩展并刷新连接，仍失败时再重新配对。',
    unmounted: '请先在桌面端打开资产库。', read_only: '请切换到可写的资产库。', disconnected: '请检查资产库所在磁盘。',
    offline_app: '请启动桌面端，或在连接设置中检查端口。'
  };
  function render() {
    const s = state?.lastStatus;
    if (!s) return;
    const key = !s.bridgeOnline ? 'offline_app' : s.libraryStatus;
    const ready = key === 'ready' && s.paired, setup = view === 'config';
    text('status', statuses[key] || '连接异常');
    $('status').classList.toggle('ready', ready);
    show('brand', !setup); show('settings', !setup && (!ready || view !== 'picker')); show('backGroup', setup);
    show('config', setup); show('connection', !setup && !ready);
    show('content', !setup && ready && view !== 'picker');
    show('picker', !setup && ready && view === 'picker');
    text('library', s.libraryName || 'AsseTry');
    if (document.activeElement !== $('port') && !$('port').dataset.dirty) $('port').value = state.port;
    show('unpair', state.paired || s.paired);
    text('problem', key === 'unpaired' ? '连接 AsseTry' : (statuses[key] || '连接异常'));
    text('hint', guidance[key] || s.errorMessage || '请刷新连接');
    show('pair', ['unpaired', 'token_invalid'].includes(key));
    if (!$('pair').disabled) text('pair', key === 'token_invalid' ? '重新配对' : '发起配对');
    platform = findPlatformForHost(tab.host, s.platforms);
    const label = platform?.label || platform?.id;
    text('title', content?.title || tab.title || tab.host || '当前页面');
    const list = content?.items || [], one = list[0];
    const assetItems = list.filter((v) => !(v.kind === 'video' && !v.mediaUrl));
    const media = list.filter((v) => v.kind !== 'note');
    const coverOnly = Boolean(platform) && list.length > 0 && !assetItems.length;
    const desc = coverOnly ? '视频帖 · 仅存封面与原链接' : one?.kind === 'note' ? '正文' : one?.note ? '含作品说明' : '';
    text('summary', !s.contentClip ? '请更新 AsseTry 桌面端后再收集' : errorText || (content ? [desc, !coverOnly && media.length && (media.length + ' 项媒体')].filter(Boolean).join(' · ') : '正在识别内容…'));
    show('clip', s.contentClip && assetItems.length);
    const sync = platform?.id === 'x' && x?.isBookmarksPage;
    show('platform', platform && !sync);
    show('bookmarks', /^https?:\/\//i.test(platform?.bookmark_url || ''));
    show('organize', s.contentClip && platform && list.length);
    text('platformName', label ? label + '收藏夹' : '');
    show('sync', sync);
    if (sync) renderSync();
  }
  function renderSync() {
    const st = state.syncState || {}, rl = state.rateLimit;
    const left = rl?.limited ? Math.max(0, Math.ceil((rl.resetAt - Date.now()) / 1000)) : 0;
    const running = st.active || x?.scrollActive;
    text('syncName', x?.folderName ? 'X · ' + x.folderName : 'X 书签');
    text('syncHint', left ? '自动滚动已暂停' : running ? (st.mode === 'full' ? '全量同步中' : '增量同步中') : '浏览时自动收集');
    text('limit', left ? '限流剩余 ' + [Math.floor(left / 60), left % 60].map((n) => String(n).padStart(2, '0')).join(':') : '');
    show('increment', !running && !left); show('full', !running && !left); show('stop', running);
    const keys = ['inserted','updated','skipped','failed'];
    const fill = (id, stats) => $(id).replaceChildren(...keys.map((k) => {
      const el = document.createElement('span');
      el.textContent = String(stats?.[k] ?? '—');
      return el;
    }));
    fill('counts', st); fill('batch', st.lastBatch);
    show('stats', keys.some((k) => st[k]) || st.batchesProcessed);
    $('clear').style.visibility = running ? 'hidden' : '';
    text('syncMessage', st.message && !st.message.startsWith('本批新增') && !st.message.startsWith('等待打开') ? st.message : '');
  }
  function apply(result) {
    if (result?.state) state = result.state;
    if (result?.syncState) state.syncState = result.syncState;
    render();
    if (!result?.ok) throw new Error(result?.error || '操作失败，请重试');
  }
  function setView(next) {
    view = next;
    text('disconnect', '断开配对'); show('cancelDisconnect', false);
    delete $('port').dataset.dirty;
    render();
  }
  function updateSelection() {
    const n = $('choices').querySelectorAll(':checked').length;
    text('save', (collecting ? '收藏 ' : '收集 ') + n + ' 项');
    $('save').disabled = saving || !n;
  }
  let candidates = [];
  function choose(items, collection) {
    notice('', '');
    candidates = items;
    collecting = collection;
    text('pickerTitle', collection ? '收藏并整理' : '选择要收集的内容');
    text('destination', collection ? '存入 ' + platform.label + ' 收藏夹' : '存入资产库');
    show('tagField', collection);
    const counters = { image: 0, video: 0 };
    $('choices').replaceChildren(...items.map((it) => {
      const label = document.createElement('label'), checkbox = document.createElement('input'), value = document.createElement('span');
      label.className = 'choice row';
      checkbox.type = 'checkbox'; checkbox.checked = true; checkbox.onchange = updateSelection;
      value.textContent = it.kind === 'note' ? '正文 · ' + it.body.slice(0, 56) :
        (it.kind === 'video' ? (collection ? '视频封面' : '视频') : '图片') + ' ' + (++counters[it.kind]) + ' · ' + (it.title || it.mediaUrl || it.sourceUrl);
      label.append(checkbox, icon(it.kind === 'image' ? 'gallery' : it.kind), value);
      return label;
    }));
    updateSelection(); setView('picker');
  }
  async function discardPending() {
    if (!pending) return;
    await chrome.storage.session.remove(pendingKey(tab.id));
    pending = null;
  }
  async function save(items, collection) {
    if (saving) return;
    saving = true;
    $('cancel').disabled = $('back').disabled = $('settings').disabled = $('refresh').disabled = $('organize').disabled = true;
    try {
      const tags = collection ? $('tags').value.split(/[,，\n]/).map((t) => t.trim()).filter(Boolean) : [];
      if (tags.length > 10 || tags.some((t) => [...t].length > 64)) throw new Error('最多 10 个标签，每个不超过 64 字');
      const [active] = await chrome.tabs.query({ active: true, currentWindow: true });
      if (active?.id !== tab.id || active.url !== tab.url) throw new Error('页面已切换，请重新打开弹窗');
      const r = await send('SAVE_CONTENT', { items, destination: collection ? 'collection' : 'asset', tags });
      if (r?.failed?.length) {
        choose(r.failed, collection);
        if (pending) {
          pending.data.items = r.failed;
          await chrome.storage.session.set({ [pendingKey(tab.id)]: pending });
        }
      }
      if (!r?.ok) throw new Error(r?.error || '收集失败');
      await discardPending();
      $('tags').value = '';
      setView('content');
    } finally {
      saving = false;
      $('cancel').disabled = $('back').disabled = $('settings').disabled = $('refresh').disabled = $('organize').disabled = false;
      updateSelection();
    }
  }
  async function inspect() {
    [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
    if (!tab?.id) throw new Error('找不到当前标签页');
    tab.host = /^https?:\/\//i.test(tab.url || '') ? new URL(tab.url).hostname.toLowerCase().replace(/\.$/, '') : '';
    x = /^(x|twitter)\.com$/.test(tab.host) ? await chrome.tabs.sendMessage(tab.id, {type:'PING_X_TAB'}).catch(() => null) : null;
    if (!x && /^(x|twitter)\.com$/.test(tab.host) && /^\/i\/bookmarks(\/|$)/.test(new URL(tab.url).pathname)) x = { isBookmarksPage:true };
    content = null; errorText = '';
    if (!tab.host) errorText = '当前页面不支持收集';
    else {
      inspectedAsPlatform = isPlatformHost(tab.host, state?.lastStatus?.platforms);
      try { content = await inspectContent(tab, '', { allowVideoCover: inspectedAsPlatform }); }
      catch (err) { errorText = err.message; }
    }
  }
  async function refresh() {
    if (view === 'content') await inspect();
    apply(await send('REFRESH_STATUS'));
  }
  bind('clip', () => {
    const assetItems = (content?.items || []).filter((v) => !(v.kind === 'video' && !v.mediaUrl));
    return assetItems.length > 1 ? choose(assetItems, false) : save(assetItems, false);
  });
  bind('organize', () => choose(content.items, true));
  bind('save', () => save(candidates.filter((_, i) => $('choices').children[i].querySelector('input').checked), collecting));
  bind('cancel', async () => { await discardPending(); setView('content'); });
  bind('settings', () => { notice('', ''); setView('config'); });
  bind('back', () => setView(pending ? 'picker' : 'content'));
  bind('refresh', refresh);
  bind('dismiss', () => show('feedback', false));
  bind('bookmarks', async () => { await chrome.tabs.create({ url: platform.bookmark_url }); window.close(); });
  bind('pair', async () => {
    text('pair','请在桌面端确认（60 秒内）');
    try { apply(await send('PAIR_START')); }
    finally { text('pair','发起配对'); }
  });
  bind('disconnect', async () => {
    if ($('cancelDisconnect').hidden) { show('cancelDisconnect', true); return text('disconnect', '确认断开配对'); }
    apply(await send('PAIR_DISCONNECT')); setView('content');
  });
  bind('cancelDisconnect', () => setView('config'));
  $('tags').onkeydown = (e) => { if (e.key === 'Enter' && !e.isComposing) $('save').click(); };
  $('port').oninput = () => { $('port').dataset.dirty = '1'; };
  $('portForm').onsubmit = async (e) => {
    e.preventDefault();
    try { delete $('port').dataset.dirty; apply(await send('SET_PORT', { port: $('port').value })); notice('success', '端口已保存'); }
    catch (err) { notice('error', err.message); }
  };
  bind('auto', async () => {
    delete $('port').dataset.dirty;
    const result = await send('AUTO_DETECT_PORT');
    if (!result.ok) result.error ||= '未找到桌面端，请检查连接';
    apply(result); notice('success', '已切换到端口 ' + result.port);
  });
  for (const [id, mode] of [['increment', 'incremental'], ['full', 'full']]) bind(id, async () => {
    const other = $(id === 'increment' ? 'full' : 'increment');
    other.disabled = true;
    try { apply(await send('START_X_SYNC', { tabId: tab.id, mode })); }
    finally { other.disabled = false; }
  });
  bind('stop', async () => { const r = await send('STOP_X_SYNC', { tabId: state.syncState?.tabId || tab.id }); if (r.ok) x.scrollActive = false; apply(r); });
  bind('clear', async () => {
    if ($('clear').textContent === '清零') {
      text('clear','确认清零'); setTimeout(() => text('clear','清零'), 3000); return;
    }
    apply(await send('RESET_SYNC_STATS')); text('clear','清零');
  });
  document.onkeydown = (e) => {
    if (e.key === 'Escape' && view !== 'content' && !saving) { e.preventDefault(); $(view === 'picker' ? 'cancel' : 'back').click(); }
  };
  function feedback(fb) {
    if (!fb?.at || (fb.tabId && fb.tabId !== tab?.id) || fb.at <= lastFeedbackAt || Date.now() - fb.at > (fb.level === 'success' ? 2400 : 15000)) return;
    lastFeedbackAt = fb.at;
    if (fb.level !== 'info') notice(fb.level, fb.text);
  }
  chrome.runtime.onMessage.addListener((m) => {
    if (m.type !== 'STATE_UPDATED' || !state) return;
    Object.assign(state, m.payload);
    if (m.payload.syncState && x) x.scrollActive = m.payload.syncState.active;
    feedback(m.payload.lastFeedback);
    render();
  });
  setInterval(() => { if (state?.rateLimit?.limited && !$('sync').hidden) renderSync(); }, 1000);
  async function start() {
    text('version', 'v' + chrome.runtime.getManifest().version);
    const commands = await chrome.commands.getAll();
    text('shortcut', commands.find((c) => c.name === 'clip-current-page')?.shortcut);
    const cached = await send('GET_STATE');
    if (cached?.state) state = cached.state;
    await inspect();
    const key = pendingKey(tab.id);
    pending = (await chrome.storage.session.get(key))[key];
    if (pending && (pending.url !== tab.url || Date.now() - pending.at > 300000)) await discardPending();
    apply(await send('REFRESH_STATUS'));
    if (view === 'content' && Boolean(platform) !== inspectedAsPlatform) {
      await inspect();
      render();
    }
    if (pending) choose(pending.data.items, false);
    if (state.lastFeedback?.level !== 'success') feedback(state.lastFeedback);
  }
  start().catch((error) => notice('error', error.message));
})();
