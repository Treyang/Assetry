'use strict';
(() => {
  const IDS = ['librarySubtitle','statusPill','refreshBtn','rateLimitBanner','rateLimitCountdown','rateLimitReason','feedbackBanner','feedbackText','disconnectBtn','pairArea','pairHint','pairBtn','portForm','portInput','savePortBtn','autoPortBtn','folderTag','xTabHint','openBookmarksBtn','incrementalSyncBtn','fullSyncBtn','stopSyncBtn','statInserted','statUpdated','statSkipped','statFailed','syncMessage','resetStatsBtn','matchedPlatformTag','platformChips','clipPageBtn','shortcutKey'];
  const el = Object.fromEntries(IDS.map((id) => [id, document.getElementById(id)]));
  const LIB_STATUS_PILL = { token_invalid: ['令牌失效', 'status-error'], ready: ['已就绪', 'status-ready'], unmounted: ['库未挂载', 'status-warn'], read_only: ['库只读', 'status-warn'], disconnected: ['库离线', 'status-error'] };
  const LIB_FEEDBACK = { unmounted: ['warn', 'assetry 尚未挂载资产库，请先在桌面端选择库文件夹'], read_only: ['warn', 'assetry 资产库当前为只读状态，无法写入新条目'], disconnected: ['error', 'assetry 资产库当前离线，请检查磁盘或目录状态'] };
  let currentState = null, isPairing = false, countdownTimer = null;
  const tabInfo = { tabId: null, url: '', host: '', isXBookmarks: false, folderName: '', scrollActive: false, scrollMode: 'incremental' };
  const send = (msg) => chrome.runtime.sendMessage(msg);
  const fmtSec = (sec) => { const n = Math.max(0, Math.floor(sec)); return `${String(Math.floor(n / 60)).padStart(2, '0')}:${String(n % 60).padStart(2, '0')}`; };
  const withBusy = async (btn, fn) => { btn.disabled = true; try { return await fn(); } finally { btn.disabled = false; } };
  const showFb = (level, text) => { if (!text) return el.feedbackBanner.classList.add('hidden'); el.feedbackBanner.className = `alert-banner alert-${level || 'info'}`; el.feedbackText.textContent = text; };

  function renderStatus(state) {
    const s = state.lastStatus || {}, lib = s.libraryStatus || 'unknown';
    let sub = `127.0.0.1:${state.port}`, pill = !s.bridgeOnline ? ['桌面端未启动', 'status-error'] : (!s.paired || lib === 'unpaired') ? ['未配对', 'status-warn'] : (LIB_STATUS_PILL[lib] || ['状态异常', 'status-error']);
    if (s.bridgeOnline && s.paired && lib === 'ready') sub = s.libraryName ? `库：${s.libraryName} · :${state.port}` : `127.0.0.1:${state.port} · 已连接`;
    el.statusPill.textContent = pill[0]; el.statusPill.className = `status-pill ${pill[1]}`; el.librarySubtitle.textContent = sub;
    if (document.activeElement !== el.portInput) el.portInput.value = String(state.port);
    const showPair = !s.paired || lib === 'token_invalid';
    el.pairArea.classList.toggle('hidden', !showPair); el.disconnectBtn.classList.toggle('hidden', showPair); el.pairBtn.disabled = isPairing;
    el.pairBtn.textContent = isPairing ? '等待桌面端确认（60 秒内）…' : (lib === 'token_invalid' ? '重新连接 assetry' : '连接 assetry');
    el.pairHint.textContent = isPairing ? '请切到 assetry 主窗口点击「允许配对」。' : !s.bridgeOnline ? `未检测到 127.0.0.1:${state.port}，请先启动 assetry 桌面端。` : lib === 'token_invalid' ? '配对令牌已失效或被撤销，请重新配对。' : '首次使用需在 assetry 桌面端点击确认配对。';
  }
  function renderRateLimit(rl) {
    if (countdownTimer) { window.clearInterval(countdownTimer); countdownTimer = null; }
    const update = () => {
      const left = rl?.limited ? Math.ceil((rl.resetAt - Date.now()) / 1000) : 0;
      if (left <= 0) { el.rateLimitBanner.classList.add('hidden'); return false; }
      el.rateLimitBanner.classList.remove('hidden'); el.rateLimitCountdown.textContent = fmtSec(left);
      el.rateLimitReason.textContent = rl.reason || 'X 触发限流保护，已暂停自动滚动。'; return true;
    };
    if (update()) countdownTimer = window.setInterval(() => { if (!update()) { window.clearInterval(countdownTimer); countdownTimer = null; renderSyncSection(currentState); } }, 1000);
  }
  function renderSyncSection(state) {
    if (!state) return;
    const sync = state.syncState || {}, s = state.lastStatus || {}, rl = Boolean(state.rateLimit?.limited && state.rateLimit.resetAt > Date.now());
    const running = Boolean(sync.active || tabInfo.scrollActive), canWrite = Boolean(s.bridgeOnline && s.paired && s.libraryStatus === 'ready');
    const folder = tabInfo.folderName || sync.lastFolderName || '';
    el.folderTag.classList.toggle('hidden', !folder);
    if (folder) { el.folderTag.textContent = `x/${folder}`; el.folderTag.title = `将附加标签 x/${folder}`; }
    el.openBookmarksBtn.classList.toggle('hidden', tabInfo.isXBookmarks);
    el.xTabHint.textContent = tabInfo.isXBookmarks ? (running ? '慢速自动滚动运行中（每 2.5~4 秒滚动一次），可随时停止。' : '当前已在 X 书签页：正常浏览即可被动捕获，或手动触发滚动。') : '请先打开 X 书签页再使用自动滚动同步。';
    const disableStart = !canWrite || !tabInfo.isXBookmarks || rl || running;
    el.incrementalSyncBtn.disabled = el.fullSyncBtn.disabled = disableStart;
    el.incrementalSyncBtn.classList.toggle('hidden', running); el.fullSyncBtn.classList.toggle('hidden', running); el.stopSyncBtn.classList.toggle('hidden', !running);
    el.statInserted.textContent = String(sync.inserted || 0); el.statUpdated.textContent = String(sync.updated || 0);
    el.statSkipped.textContent = String(sync.skipped || 0); el.statFailed.textContent = String(sync.failed || 0);
    el.syncMessage.textContent = sync.message || '等待捕获 X 书签数据…'; el.syncMessage.title = sync.message || '';
  }
  function matchPlatformForHost(platforms, host) {
    if (!host || !Array.isArray(platforms)) return null;
    const h = host.toLowerCase();
    for (const p of platforms) {
      const hosts = Array.isArray(p?.hosts) ? p.hosts : [];
      if (hosts.some((c) => { const l = String(c || '').toLowerCase().trim(); return l && (h === l || h.endsWith('.' + l)); })) return p;
    }
    return null;
  }
  function renderPlatformsSection(state) {
    const platforms = Array.isArray(state?.lastStatus?.platforms) ? state.lastStatus.platforms : [];
    const matched = matchPlatformForHost(platforms, tabInfo.host);
    if (el.matchedPlatformTag) {
      el.matchedPlatformTag.classList.toggle('hidden', !matched);
      if (matched) { el.matchedPlatformTag.textContent = matched.label || matched.id; el.matchedPlatformTag.title = `当前页将自动归入收藏夹 · ${matched.label || matched.id}`; }
    }
    if (el.clipPageBtn) el.clipPageBtn.textContent = matched ? `收集到 ${matched.label || matched.id}` : '收集此页';
    if (!el.platformChips) return;
    el.platformChips.textContent = '';
    const jumpable = platforms.filter((p) => p && typeof p.bookmark_url === 'string' && /^https?:\/\//i.test(p.bookmark_url));
    el.platformChips.classList.toggle('hidden', jumpable.length === 0);
    for (const p of jumpable) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = `platform-chip${matched?.id === p.id ? ' is-current' : ''}`;
      btn.textContent = `${p.label || p.id} ↗`;
      btn.title = `打开 ${p.label || p.id} 收藏夹页面`;
      btn.addEventListener('click', async () => { await chrome.tabs.create({ url: p.bookmark_url }); window.close(); });
      el.platformChips.appendChild(btn);
    }
  }
  function renderAll(state) {
    currentState = state; renderStatus(state); renderRateLimit(state.rateLimit); renderSyncSection(state); renderPlatformsSection(state);
    const s = state.lastStatus || {}, fb = state.lastFeedback, libNotice = s.bridgeOnline && s.paired ? LIB_FEEDBACK[s.libraryStatus] : null;
    if (fb?.text && Date.now() - Number(fb.at || 0) < 15000) showFb(fb.level, fb.text);
    else if (s.errorMessage) showFb('error', s.errorMessage);
    else if (libNotice) showFb(libNotice[0], libNotice[1]);
    else if (fb?.text) showFb(fb.level, fb.text);
    else showFb('', '');
  }
  async function inspectActiveTab() {
    try {
      const [tab] = await chrome.tabs.query({ active: true, currentWindow: true }); if (!tab?.id) return;
      tabInfo.tabId = tab.id; const url = tab.url || '';
      tabInfo.url = url;
      try { tabInfo.host = url ? new URL(url).hostname.toLowerCase().replace(/\.$/, '') : ''; } catch (_) { tabInfo.host = ''; }
      if (!/^https:\/\/(x|twitter)\.com\//.test(url)) return Object.assign(tabInfo, { isXBookmarks: false, folderName: '', scrollActive: false });
      const ping = await chrome.tabs.sendMessage(tab.id, { type: 'PING_X_TAB' }).catch(() => null);
      Object.assign(tabInfo, ping?.ok ? { isXBookmarks: Boolean(ping.isBookmarksPage), folderName: ping.folderName || '', scrollActive: Boolean(ping.scrollActive), scrollMode: ping.scrollMode || 'incremental' } : { isXBookmarks: /^https:\/\/(x|twitter)\.com\/i\/bookmarks(?:\/|$|\?)/.test(url), folderName: '', scrollActive: false });
    } catch (_) { tabInfo.isXBookmarks = false; }
  }
  const refreshAll = () => withBusy(el.refreshBtn, async () => { await inspectActiveTab(); const r = await send({ type: 'REFRESH_STATUS' }); if (r?.ok && r.state) renderAll(r.state); });
  async function startSync(mode) {
    if (!tabInfo.tabId || !tabInfo.isXBookmarks) return showFb('warn', '请先切换到 X 书签页（x.com/i/bookmarks）');
    const r = await send({ type: 'START_X_SYNC', tabId: tabInfo.tabId, mode });
    if (!r?.ok) return showFb('error', r?.error || '启动同步失败');
    Object.assign(tabInfo, { scrollActive: true, scrollMode: mode });
    if (currentState) { currentState.syncState = r.syncState; renderSyncSection(currentState); }
    showFb('info', mode === 'full' ? '已启动全量慢速同步' : '已启动快速增量同步');
  }

  el.refreshBtn.addEventListener('click', refreshAll);
  el.pairBtn.addEventListener('click', async () => {
    if (isPairing) return; isPairing = true; if (currentState) renderStatus(currentState);
    showFb('info', '正在请求配对，请在 assetry 桌面端主窗点击确认（60 秒超时）…');
    try { const r = await send({ type: 'PAIR_START' }); isPairing = false; if (r?.state) renderAll(r.state); if (!r?.ok) showFb('error', r?.error || '配对失败'); }
    catch (err) { isPairing = false; if (currentState) renderStatus(currentState); showFb('error', err instanceof Error ? err.message : '配对过程发生异常'); }
  });
  el.disconnectBtn.addEventListener('click', async () => { const r = await send({ type: 'PAIR_DISCONNECT' }); if (r?.state) renderAll(r.state); });
  el.portForm.addEventListener('submit', (e) => { e.preventDefault(); withBusy(el.savePortBtn, async () => { const r = await send({ type: 'SET_PORT', port: el.portInput.value }); if (!r?.ok) return showFb('error', r?.error || '端口号无效'); if (r.state) renderAll(r.state); showFb('success', `已切换本地端口为 ${r.port}`); }); });
  el.autoPortBtn.addEventListener('click', () => withBusy(el.autoPortBtn, async () => { const r = await send({ type: 'AUTO_DETECT_PORT' }); if (r?.state) renderAll(r.state); showFb(r?.ok ? 'success' : 'error', r?.ok ? `已自动发现并切换到端口 ${r.port}` : (r?.error || '未检测到 assetry 桌面端，请确认已启动')); }));
  el.openBookmarksBtn.addEventListener('click', async () => { await chrome.tabs.create({ url: 'https://x.com/i/bookmarks' }); window.close(); });
  el.incrementalSyncBtn.addEventListener('click', () => startSync('incremental'));
  el.fullSyncBtn.addEventListener('click', () => startSync('full'));
  el.stopSyncBtn.addEventListener('click', async () => { const r = await send({ type: 'STOP_X_SYNC', tabId: tabInfo.tabId }); tabInfo.scrollActive = false; if (r?.ok && currentState) { currentState.syncState = r.syncState; renderSyncSection(currentState); } });
  el.resetStatsBtn.addEventListener('click', async () => { const r = await send({ type: 'RESET_SYNC_STATS' }); if (r?.ok && currentState) { currentState.syncState = r.syncState; renderSyncSection(currentState); } });
  el.clipPageBtn.addEventListener('click', () => withBusy(el.clipPageBtn, async () => { const r = await send({ type: 'CLIP_ACTIVE_TAB' }); if (r?.state) renderAll(r.state); if (r && !r.ok) showFb('error', r.error || '收集当前页失败'); }));

  chrome.runtime.onMessage.addListener((m) => {
    if (m?.type !== 'STATE_UPDATED' || !currentState) return;
    const p = m.payload || {};
    for (const k of ['port', 'lastStatus', 'syncState', 'rateLimit', 'lastFeedback']) if (p[k]) currentState[k] = p[k];
    if (p.syncState && !p.syncState.active) tabInfo.scrollActive = false;
    renderAll(currentState);
  });
  (async () => {
    el.shortcutKey.textContent = /Mac/i.test(navigator.platform || navigator.userAgent || '') ? '⌘⇧A' : 'Ctrl+Shift+A';
    await inspectActiveTab();
    const cached = await send({ type: 'GET_STATE' }).catch(() => null);
    if (cached?.ok && cached.state) renderAll(cached.state);
    await refreshAll();
  })();
})();
