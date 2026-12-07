'use strict';

(() => {
  const el = {
    librarySubtitle: document.getElementById('librarySubtitle'),
    statusPill: document.getElementById('statusPill'),
    refreshBtn: document.getElementById('refreshBtn'),
    rateLimitBanner: document.getElementById('rateLimitBanner'),
    rateLimitCountdown: document.getElementById('rateLimitCountdown'),
    rateLimitReason: document.getElementById('rateLimitReason'),
    feedbackBanner: document.getElementById('feedbackBanner'),
    feedbackText: document.getElementById('feedbackText'),
    disconnectBtn: document.getElementById('disconnectBtn'),
    pairArea: document.getElementById('pairArea'),
    pairHint: document.getElementById('pairHint'),
    pairBtn: document.getElementById('pairBtn'),
    portForm: document.getElementById('portForm'),
    portInput: document.getElementById('portInput'),
    savePortBtn: document.getElementById('savePortBtn'),
    autoPortBtn: document.getElementById('autoPortBtn'),
    folderTag: document.getElementById('folderTag'),
    xTabHint: document.getElementById('xTabHint'),
    openBookmarksBtn: document.getElementById('openBookmarksBtn'),
    incrementalSyncBtn: document.getElementById('incrementalSyncBtn'),
    fullSyncBtn: document.getElementById('fullSyncBtn'),
    stopSyncBtn: document.getElementById('stopSyncBtn'),
    statInserted: document.getElementById('statInserted'),
    statUpdated: document.getElementById('statUpdated'),
    statSkipped: document.getElementById('statSkipped'),
    statFailed: document.getElementById('statFailed'),
    syncMessage: document.getElementById('syncMessage'),
    resetStatsBtn: document.getElementById('resetStatsBtn'),
    clipPageBtn: document.getElementById('clipPageBtn'),
    shortcutKey: document.getElementById('shortcutKey')
  };

  let currentState = null;
  let activeTabInfo = {
    tabId: null,
    isXBookmarks: false,
    folderName: '',
    scrollActive: false,
    scrollMode: 'incremental'
  };
  let isPairing = false;
  let countdownTimer = null;

  function detectShortcutLabel() {
    const isMac = /Mac/i.test(navigator.platform || navigator.userAgent || '');
    el.shortcutKey.textContent = isMac ? '⌘⇧A' : 'Ctrl+Shift+A';
  }

  function formatSeconds(sec) {
    const clamped = Math.max(0, Math.floor(sec));
    const m = Math.floor(clamped / 60);
    const s = clamped % 60;
    return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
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

    let pillText = '桌面端离线';
    let pillClass = 'status-error';
    let subtitle = `127.0.0.1:${state.port}`;

    if (!status.bridgeOnline) {
      pillText = '桌面端未启动';
      pillClass = 'status-error';
    } else if (!status.paired || lib === 'unpaired') {
      pillText = '未配对';
      pillClass = 'status-warn';
    } else if (lib === 'token_invalid') {
      pillText = '令牌失效';
      pillClass = 'status-error';
    } else if (lib === 'ready') {
      pillText = '已就绪';
      pillClass = 'status-ready';
      subtitle = status.libraryName ? `库：${status.libraryName} · :${state.port}` : `127.0.0.1:${state.port} · 已连接`;
    } else if (lib === 'unmounted') {
      pillText = '库未挂载';
      pillClass = 'status-warn';
    } else if (lib === 'read_only') {
      pillText = '库只读';
      pillClass = 'status-warn';
    } else if (lib === 'disconnected') {
      pillText = '库离线';
      pillClass = 'status-error';
    } else {
      pillText = '状态异常';
      pillClass = 'status-error';
    }

    el.statusPill.textContent = pillText;
    el.statusPill.className = `status-pill ${pillClass}`;
    el.librarySubtitle.textContent = subtitle;

    // 端口输入（不覆盖用户正在编辑的值）
    if (document.activeElement !== el.portInput) {
      el.portInput.value = String(state.port);
    }

    // 配对区显示控制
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
      if (!rateLimit || !rateLimit.limited) {
        el.rateLimitBanner.classList.add('hidden');
        return false;
      }
      const leftSec = Math.ceil((rateLimit.resetAt - Date.now()) / 1000);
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
    if (!state) {
      return;
    }
    const sync = state.syncState || {};
    const status = state.lastStatus || {};
    const rateLimited = Boolean(state.rateLimit?.limited && state.rateLimit.resetAt > Date.now());
    const running = Boolean(sync.active || activeTabInfo.scrollActive);
    const canWrite = Boolean(status.bridgeOnline && status.paired && status.libraryStatus === 'ready');

    const effectiveFolder = activeTabInfo.folderName || sync.lastFolderName || '';
    if (effectiveFolder) {
      el.folderTag.textContent = `x/${effectiveFolder}`;
      el.folderTag.title = `将附加标签 x/${effectiveFolder}`;
      el.folderTag.classList.remove('hidden');
    } else {
      el.folderTag.classList.add('hidden');
    }

    if (activeTabInfo.isXBookmarks) {
      el.xTabHint.textContent = running
        ? '慢速自动滚动运行中（每 2.5~4 秒滚动一次），可随时停止。'
        : '当前已在 X 书签页：正常浏览即可被动捕获，或手动触发滚动。';
      el.openBookmarksBtn.classList.add('hidden');
    } else {
      el.xTabHint.textContent = '请先打开 X 书签页再使用自动滚动同步。';
      el.openBookmarksBtn.classList.remove('hidden');
    }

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
    const hasRecentFeedback =
      Boolean(state.lastFeedback?.text) &&
      Date.now() - Number(state.lastFeedback.at || 0) < 15000;

    if (hasRecentFeedback) {
      showInlineFeedback(state.lastFeedback.level, state.lastFeedback.text);
    } else if (status.errorMessage) {
      showInlineFeedback('error', status.errorMessage);
    } else if (status.bridgeOnline && status.paired && lib === 'unmounted') {
      showInlineFeedback('warn', 'assetry 尚未挂载资产库，请先在桌面端选择库文件夹');
    } else if (status.bridgeOnline && status.paired && lib === 'read_only') {
      showInlineFeedback('warn', 'assetry 资产库当前为只读状态，无法写入新条目');
    } else if (status.bridgeOnline && status.paired && lib === 'disconnected') {
      showInlineFeedback('error', 'assetry 资产库当前离线，请检查磁盘或目录状态');
    } else if (state.lastFeedback && state.lastFeedback.text) {
      showInlineFeedback(state.lastFeedback.level, state.lastFeedback.text);
    } else {
      showInlineFeedback('', '');
    }
  }

  async function inspectActiveTab() {
    try {
      const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
      if (!tab || !tab.id) {
        return;
      }
      activeTabInfo.tabId = tab.id;
      const url = tab.url || '';
      const isXOrigin = /^https:\/\/(x|twitter)\.com\//.test(url);

      if (!isXOrigin) {
        activeTabInfo.isXBookmarks = false;
        activeTabInfo.folderName = '';
        activeTabInfo.scrollActive = false;
        return;
      }

      const ping = await chrome.tabs.sendMessage(tab.id, { type: 'PING_X_TAB' }).catch(() => null);
      if (ping && ping.ok) {
        activeTabInfo.isXBookmarks = Boolean(ping.isBookmarksPage);
        activeTabInfo.folderName = ping.folderName || '';
        activeTabInfo.scrollActive = Boolean(ping.scrollActive);
        activeTabInfo.scrollMode = ping.scrollMode || 'incremental';
      } else {
        activeTabInfo.isXBookmarks = /^https:\/\/(x|twitter)\.com\/i\/bookmarks(?:\/|$|\?)/.test(url);
        activeTabInfo.folderName = '';
        activeTabInfo.scrollActive = false;
      }
    } catch (_) {
      activeTabInfo.isXBookmarks = false;
    }
  }

  async function refreshAll() {
    el.refreshBtn.disabled = true;
    try {
      await inspectActiveTab();
      const resp = await chrome.runtime.sendMessage({ type: 'REFRESH_STATUS' });
      if (resp && resp.ok && resp.state) {
        renderAll(resp.state);
      }
    } finally {
      el.refreshBtn.disabled = false;
    }
  }

  async function startSync(mode) {
    if (!activeTabInfo.tabId || !activeTabInfo.isXBookmarks) {
      showInlineFeedback('warn', '请先切换到 X 书签页（x.com/i/bookmarks）');
      return;
    }
    const resp = await chrome.runtime.sendMessage({
      type: 'START_X_SYNC',
      tabId: activeTabInfo.tabId,
      mode
    });
    if (!resp || !resp.ok) {
      showInlineFeedback('error', resp?.error || '启动同步失败');
      return;
    }
    activeTabInfo.scrollActive = true;
    activeTabInfo.scrollMode = mode;
    if (currentState) {
      currentState.syncState = resp.syncState;
      renderSyncSection(currentState);
    }
    showInlineFeedback('info', mode === 'full' ? '已启动全量慢速同步' : '已启动快速增量同步');
  }

  // ========================== 事件绑定 ==========================

  el.refreshBtn.addEventListener('click', () => {
    refreshAll();
  });

  el.pairBtn.addEventListener('click', async () => {
    if (isPairing) {
      return;
    }
    isPairing = true;
    if (currentState) {
      renderStatus(currentState);
    }
    showInlineFeedback('info', '正在请求配对，请在 assetry 桌面端主窗点击确认（60 秒超时）…');

    try {
      const resp = await chrome.runtime.sendMessage({ type: 'PAIR_START' });
      isPairing = false;
      if (resp && resp.state) {
        renderAll(resp.state);
      }
      if (!resp || !resp.ok) {
        showInlineFeedback('error', resp?.error || '配对失败');
      }
    } catch (err) {
      isPairing = false;
      if (currentState) {
        renderStatus(currentState);
      }
      showInlineFeedback('error', err instanceof Error ? err.message : '配对过程发生异常');
    }
  });

  el.disconnectBtn.addEventListener('click', async () => {
    const resp = await chrome.runtime.sendMessage({ type: 'PAIR_DISCONNECT' });
    if (resp && resp.state) {
      renderAll(resp.state);
    }
  });

  el.portForm.addEventListener('submit', async (event) => {
    event.preventDefault();
    el.savePortBtn.disabled = true;
    try {
      const resp = await chrome.runtime.sendMessage({
        type: 'SET_PORT',
        port: el.portInput.value
      });
      if (!resp || !resp.ok) {
        showInlineFeedback('error', resp?.error || '端口号无效');
        return;
      }
      if (resp.state) {
        renderAll(resp.state);
      }
      showInlineFeedback('success', `已切换本地端口为 ${resp.port}`);
    } finally {
      el.savePortBtn.disabled = false;
    }
  });

  el.autoPortBtn.addEventListener('click', async () => {
    el.autoPortBtn.disabled = true;
    try {
      const resp = await chrome.runtime.sendMessage({ type: 'AUTO_DETECT_PORT' });
      if (!resp || !resp.ok) {
        showInlineFeedback('error', resp?.error || '未检测到 assetry 桌面端，请确认已启动');
        if (resp && resp.state) {
          renderAll(resp.state);
        }
        return;
      }
      if (resp.state) {
        renderAll(resp.state);
      }
      showInlineFeedback('success', `已自动发现并切换到端口 ${resp.port}`);
    } finally {
      el.autoPortBtn.disabled = false;
    }
  });

  el.openBookmarksBtn.addEventListener('click', async () => {
    await chrome.tabs.create({ url: 'https://x.com/i/bookmarks' });
    window.close();
  });

  el.incrementalSyncBtn.addEventListener('click', () => {
    startSync('incremental');
  });

  el.fullSyncBtn.addEventListener('click', () => {
    startSync('full');
  });

  el.stopSyncBtn.addEventListener('click', async () => {
    const resp = await chrome.runtime.sendMessage({
      type: 'STOP_X_SYNC',
      tabId: activeTabInfo.tabId
    });
    activeTabInfo.scrollActive = false;
    if (resp && resp.ok && currentState) {
      currentState.syncState = resp.syncState;
      renderSyncSection(currentState);
    }
  });

  el.resetStatsBtn.addEventListener('click', async () => {
    const resp = await chrome.runtime.sendMessage({ type: 'RESET_SYNC_STATS' });
    if (resp && resp.ok && currentState) {
      currentState.syncState = resp.syncState;
      renderSyncSection(currentState);
    }
  });

  el.clipPageBtn.addEventListener('click', async () => {
    el.clipPageBtn.disabled = true;
    try {
      const resp = await chrome.runtime.sendMessage({ type: 'CLIP_ACTIVE_TAB' });
      if (resp && resp.state) {
        renderAll(resp.state);
      }
      if (resp && !resp.ok) {
        showInlineFeedback('error', resp.error || '收集当前页失败');
      }
    } finally {
      el.clipPageBtn.disabled = false;
    }
  });

  // 实时接收后台状态与限流推送
  chrome.runtime.onMessage.addListener((message) => {
    if (!message || message.type !== 'STATE_UPDATED' || !currentState) {
      return;
    }
    const partial = message.payload || {};
    if (partial.port) currentState.port = partial.port;
    if (partial.lastStatus) currentState.lastStatus = partial.lastStatus;
    if (partial.syncState) {
      currentState.syncState = partial.syncState;
      if (!partial.syncState.active) {
        activeTabInfo.scrollActive = false;
      }
    }
    if (partial.rateLimit) currentState.rateLimit = partial.rateLimit;
    if (partial.lastFeedback) currentState.lastFeedback = partial.lastFeedback;
    renderAll(currentState);
  });

  // 启动加载：先展示缓存状态，再并行刷新桌面端实时状态
  (async () => {
    detectShortcutLabel();
    await inspectActiveTab();
    const cached = await chrome.runtime.sendMessage({ type: 'GET_STATE' }).catch(() => null);
    if (cached && cached.ok && cached.state) {
      renderAll(cached.state);
    }
    await refreshAll();
  })();
})();
