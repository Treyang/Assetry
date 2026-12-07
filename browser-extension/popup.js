'use strict';

(() => {
  const IDS = [
    'librarySubtitle', 'statusPill', 'refreshBtn',
    'rateLimitBanner', 'rateLimitCountdown', 'rateLimitReason',
    'feedbackBanner', 'feedbackText',
    'disconnectBtn', 'pairArea', 'pairHint', 'pairBtn',
    'portForm', 'portInput', 'savePortBtn', 'autoPortBtn',
    'folderTag', 'xTabHint', 'openBookmarksBtn',
    'incrementalSyncBtn', 'fullSyncBtn', 'stopSyncBtn',
    'statInserted', 'statUpdated', 'statSkipped', 'statFailed',
    'syncMessage', 'resetStatsBtn', 'clipPageBtn', 'shortcutKey'
  ];
  const el = Object.fromEntries(IDS.map((id) => [id, document.getElementById(id)]));

  const LIB_STATUS_PILL = {
    token_invalid: ['令牌失效', 'status-error'],
    ready: ['已就绪', 'status-ready'],
    unmounted: ['库未挂载', 'status-warn'],
    read_only: ['库只读', 'status-warn'],
    disconnected: ['库离线', 'status-error']
  };
  const LIB_FEEDBACK = {
    unmounted: ['warn', 'assetry 尚未挂载资产库，请先在桌面端选择库文件夹'],
    read_only: ['warn', 'assetry 资产库当前为只读状态，无法写入新条目'],
    disconnected: ['error', 'assetry 资产库当前离线，请检查磁盘或目录状态']
  };

  let currentState = null;
  let activeTabInfo = { tabId: null, isXBookmarks: false, folderName: '', scrollActive: false, scrollMode: 'incremental' };
  let isPairing = false;
  let countdownTimer = null;

  const send = (msg) => chrome.runtime.sendMessage(msg);
  const formatSeconds = (sec) => {
    const n = Math.max(0, Math.floor(sec));
    return `${String(Math.floor(n / 60)).padStart(2, '0')}:${String(n % 60).padStart(2, '0')}`;
  };

  async function withBusy(btn, fn) {
    btn.disabled = true;
    try {
      return await fn();
    } finally {
      btn.disabled = false;
    }
  }

  function showInlineFeedback(level, text) {
    if (!text) {
      el.feedbackBanner.classList.add('hidden');
      return;
    }
    el.feedbackBanner.className = `alert-banner alert-${level || 'info'}`;
    el.feedbackText.textContent = text;
  }

  function renderStatus(state) {
    const status = state.lastStatus || {};
    const lib = status.libraryStatus || 'unknown';
    let pillText;
    let pillClass;
    let subtitle = `127.0.0.1:${state.port}`;

    if (!status.bridgeOnline) {
      [pillText, pillClass] = ['桌面端未启动', 'status-error'];
    } else if (!status.paired || lib === 'unpaired') {
      [pillText, pillClass] = ['未配对', 'status-warn'];
    } else {
      [pillText, pillClass] = LIB_STATUS_PILL[lib] || ['状态异常', 'status-error'];
      if (lib === 'ready') {
        subtitle = status.libraryName ? `库：${status.libraryName} · :${state.port}` : `127.0.0.1:${state.port} · 已连接`;
      }
    }

    el.statusPill.textContent = pillText;
    el.statusPill.className = `status-pill ${pillClass}`;
    el.librarySubtitle.textContent = subtitle;

    if (document.activeElement !== el.portInput) {
      el.portInput.value = String(state.port);
    }

    const showPairButton = !status.paired || lib === 'token_invalid';
    el.pairArea.classList.toggle('hidden', !showPairButton);
    el.disconnectBtn.classList.toggle('hidden', showPairButton);

    if (isPairing) {
      el.pairBtn.disabled = true;
      el.pairBtn.textContent = '等待桌面端确认（60 秒内）…';
      el.pairHint.textContent = '请切到 assetry 主窗口点击「允许配对」。';
    } else {
      el.pairBtn.disabled = false;
      el.pairBtn.textContent = lib === 'token_invalid' ? '重新连接 assetry' : '连接 assetry';
      el.pairHint.textContent = !status.bridgeOnline
        ? `未检测到 127.0.0.1:${state.port}，请先启动 assetry 桌面端。`
        : lib === 'token_invalid'
          ? '配对令牌已失效或被撤销，请重新配对。'
          : '首次使用需在 assetry 桌面端点击确认配对。';
    }
  }

  function renderRateLimit(rateLimit) {
    if (countdownTimer) {
      window.clearInterval(countdownTimer);
      countdownTimer = null;
    }
    const updateBanner = () => {
      const leftSec = rateLimit?.limited ? Math.ceil((rateLimit.resetAt - Date.now()) / 1000) : 0;
      if (leftSec <= 0) {
        el.rateLimitBanner.classList.add('hidden');
        return false;
      }
      el.rateLimitBanner.classList.remove('hidden');
      el.rateLimitCountdown.textContent = formatSeconds(leftSec);
      el.rateLimitReason.textContent = rateLimit.reason || 'X 触发限流保护，已暂停自动滚动。';
      return true;
    };
    if (updateBanner()) {
      countdownTimer = window.setInterval(() => {
        if (!updateBanner()) {
          window.clearInterval(countdownTimer);
          countdownTimer = null;
          renderSyncSection(currentState);
        }
      }, 1000);
    }
  }

  function renderSyncSection(state) {
    if (!state) return;
    const sync = state.syncState || {};
    const status = state.lastStatus || {};
    const rateLimited = Boolean(state.rateLimit?.limited && state.rateLimit.resetAt > Date.now());
    const running = Boolean(sync.active || activeTabInfo.scrollActive);
    const canWrite = Boolean(status.bridgeOnline && status.paired && status.libraryStatus === 'ready');

    const effectiveFolder = activeTabInfo.folderName || sync.lastFolderName || '';
    el.folderTag.classList.toggle('hidden', !effectiveFolder);
    if (effectiveFolder) {
      el.folderTag.textContent = `x/${effectiveFolder}`;
      el.folderTag.title = `将附加标签 x/${effectiveFolder}`;
    }

    el.openBookmarksBtn.classList.toggle('hidden', activeTabInfo.isXBookmarks);
    el.xTabHint.textContent = activeTabInfo.isXBookmarks
      ? (running
          ? '慢速自动滚动运行中（每 2.5~4 秒滚动一次），可随时停止。'
          : '当前已在 X 书签页：正常浏览即可被动捕获，或手动触发滚动。')
      : '请先打开 X 书签页再使用自动滚动同步。';

    const disableStart = !canWrite || !activeTabInfo.isXBookmarks || rateLimited || running;
    el.incrementalSyncBtn.disabled = disableStart;
    el.fullSyncBtn.disabled = disableStart;
    el.incrementalSyncBtn.classList.toggle('hidden', running);
    el.fullSyncBtn.classList.toggle('hidden', running);
    el.stopSyncBtn.classList.toggle('hidden', !running);

    el.statInserted.textContent = String(sync.inserted || 0);
    el.statUpdated.textContent = String(sync.updated || 0);
    el.statSkipped.textContent = String(sync.skipped || 0);
    el.statFailed.textContent = String(sync.failed || 0);
    el.syncMessage.textContent = sync.message || '等待捕获 X 书签数据…';
    el.syncMessage.title = sync.message || '';
  }

  function renderAll(state) {
    currentState = state;
    renderStatus(state);
    renderRateLimit(state.rateLimit);
    renderSyncSection(state);

    const status = state.lastStatus || {};
    const lib = status.libraryStatus || 'unknown';
    const fb = state.lastFeedback;
    const hasRecentFeedback = Boolean(fb?.text) && Date.now() - Number(fb.at || 0) < 15000;
    const libNotice = status.bridgeOnline && status.paired ? LIB_FEEDBACK[lib] : null;

    if (hasRecentFeedback) {
      showInlineFeedback(fb.level, fb.text);
    } else if (status.errorMessage) {
      showInlineFeedback('error', status.errorMessage);
    } else if (libNotice) {
      showInlineFeedback(libNotice[0], libNotice[1]);
    } else if (fb?.text) {
      showInlineFeedback(fb.level, fb.text);
    } else {
      showInlineFeedback('', '');
    }
  }

  async function inspectActiveTab() {
    try {
      const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
      if (!tab?.id) return;
      activeTabInfo.tabId = tab.id;
      const url = tab.url || '';
      if (!/^https:\/\/(x|twitter)\.com\//.test(url)) {
        Object.assign(activeTabInfo, { isXBookmarks: false, folderName: '', scrollActive: false });
        return;
      }
      const ping = await chrome.tabs.sendMessage(tab.id, { type: 'PING_X_TAB' }).catch(() => null);
      if (ping?.ok) {
        Object.assign(activeTabInfo, {
          isXBookmarks: Boolean(ping.isBookmarksPage),
          folderName: ping.folderName || '',
          scrollActive: Boolean(ping.scrollActive),
          scrollMode: ping.scrollMode || 'incremental'
        });
      } else {
        Object.assign(activeTabInfo, {
          isXBookmarks: /^https:\/\/(x|twitter)\.com\/i\/bookmarks(?:\/|$|\?)/.test(url),
          folderName: '',
          scrollActive: false
        });
      }
    } catch (_) {
      activeTabInfo.isXBookmarks = false;
    }
  }

  const refreshAll = () => withBusy(el.refreshBtn, async () => {
    await inspectActiveTab();
    const resp = await send({ type: 'REFRESH_STATUS' });
    if (resp?.ok && resp.state) renderAll(resp.state);
  });

  async function startSync(mode) {
    if (!activeTabInfo.tabId || !activeTabInfo.isXBookmarks) {
      showInlineFeedback('warn', '请先切换到 X 书签页（x.com/i/bookmarks）');
      return;
    }
    const resp = await send({ type: 'START_X_SYNC', tabId: activeTabInfo.tabId, mode });
    if (!resp?.ok) {
      showInlineFeedback('error', resp?.error || '启动同步失败');
      return;
    }
    Object.assign(activeTabInfo, { scrollActive: true, scrollMode: mode });
    if (currentState) {
      currentState.syncState = resp.syncState;
      renderSyncSection(currentState);
    }
    showInlineFeedback('info', mode === 'full' ? '已启动全量慢速同步' : '已启动快速增量同步');
  }

  el.refreshBtn.addEventListener('click', refreshAll);

  el.pairBtn.addEventListener('click', async () => {
    if (isPairing) return;
    isPairing = true;
    if (currentState) renderStatus(currentState);
    showInlineFeedback('info', '正在请求配对，请在 assetry 桌面端主窗点击确认（60 秒超时）…');
    try {
      const resp = await send({ type: 'PAIR_START' });
      isPairing = false;
      if (resp?.state) renderAll(resp.state);
      if (!resp?.ok) showInlineFeedback('error', resp?.error || '配对失败');
    } catch (err) {
      isPairing = false;
      if (currentState) renderStatus(currentState);
      showInlineFeedback('error', err instanceof Error ? err.message : '配对过程发生异常');
    }
  });

  el.disconnectBtn.addEventListener('click', async () => {
    const resp = await send({ type: 'PAIR_DISCONNECT' });
    if (resp?.state) renderAll(resp.state);
  });

  el.portForm.addEventListener('submit', (event) => {
    event.preventDefault();
    withBusy(el.savePortBtn, async () => {
      const resp = await send({ type: 'SET_PORT', port: el.portInput.value });
      if (!resp?.ok) {
        showInlineFeedback('error', resp?.error || '端口号无效');
        return;
      }
      if (resp.state) renderAll(resp.state);
      showInlineFeedback('success', `已切换本地端口为 ${resp.port}`);
    });
  });

  el.autoPortBtn.addEventListener('click', () => withBusy(el.autoPortBtn, async () => {
    const resp = await send({ type: 'AUTO_DETECT_PORT' });
    if (resp?.state) renderAll(resp.state);
    if (!resp?.ok) {
      showInlineFeedback('error', resp?.error || '未检测到 assetry 桌面端，请确认已启动');
      return;
    }
    showInlineFeedback('success', `已自动发现并切换到端口 ${resp.port}`);
  }));

  el.openBookmarksBtn.addEventListener('click', async () => {
    await chrome.tabs.create({ url: 'https://x.com/i/bookmarks' });
    window.close();
  });

  el.incrementalSyncBtn.addEventListener('click', () => startSync('incremental'));
  el.fullSyncBtn.addEventListener('click', () => startSync('full'));

  el.stopSyncBtn.addEventListener('click', async () => {
    const resp = await send({ type: 'STOP_X_SYNC', tabId: activeTabInfo.tabId });
    activeTabInfo.scrollActive = false;
    if (resp?.ok && currentState) {
      currentState.syncState = resp.syncState;
      renderSyncSection(currentState);
    }
  });

  el.resetStatsBtn.addEventListener('click', async () => {
    const resp = await send({ type: 'RESET_SYNC_STATS' });
    if (resp?.ok && currentState) {
      currentState.syncState = resp.syncState;
      renderSyncSection(currentState);
    }
  });

  el.clipPageBtn.addEventListener('click', () => withBusy(el.clipPageBtn, async () => {
    const resp = await send({ type: 'CLIP_ACTIVE_TAB' });
    if (resp?.state) renderAll(resp.state);
    if (resp && !resp.ok) showInlineFeedback('error', resp.error || '收集当前页失败');
  }));

  chrome.runtime.onMessage.addListener((message) => {
    if (message?.type !== 'STATE_UPDATED' || !currentState) return;
    const partial = message.payload || {};
    if (partial.port) currentState.port = partial.port;
    if (partial.lastStatus) currentState.lastStatus = partial.lastStatus;
    if (partial.syncState) {
      currentState.syncState = partial.syncState;
      if (!partial.syncState.active) activeTabInfo.scrollActive = false;
    }
    if (partial.rateLimit) currentState.rateLimit = partial.rateLimit;
    if (partial.lastFeedback) currentState.lastFeedback = partial.lastFeedback;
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
