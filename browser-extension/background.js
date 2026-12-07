'use strict';

// ========================== 常量与默认配置 ==========================

const DEFAULT_PORT_START = 41627;
const DEFAULT_PORT_END = 41646;
const DEFAULT_PORT = DEFAULT_PORT_START;
const MIN_PORT = 1024;
const MAX_PORT = 65535;
const RATE_LIMIT_THRESHOLD = 5;
const MAX_CLIP_IMAGE_BYTES = 50 * 1024 * 1024; // 与后端 50MB 单图上限对齐
const MAX_SYNC_BATCH_JSON_BYTES = 3.2 * 1024 * 1024; // 低于后端 4MB JSON 上限，留足余量
const MAX_INLINE_IMAGE_BYTES = 2.4 * 1024 * 1024; // Base64 膨胀约 1.33x，单张 ≤2.4MB 保证单包 <4MB
const IMAGE_DOWNLOAD_CONCURRENCY = 3;
const IMAGE_FETCH_TIMEOUT_MS = 20000; // 单个图片地址的连接加正文读取上限，超时就换下一个地址
// 收集链接与笔记的等待上限。桌面端主线程忙时最多等 30 秒才开始写，扩展必须等得比它久，
// 否则会出现「扩展报超时，卡片其实已经写进库」，重发还会多出一张重复卡（收集不去重）
const CLIP_TEXT_TIMEOUT_MS = 35000;
const CONTEXT_MENU_ID = 'assetry-send-to-library';

const STORAGE_KEYS = {
  PORT: 'assetry_port',
  TOKEN: 'assetry_token',
  LAST_STATUS: 'assetry_last_status',
  SYNC_STATE: 'assetry_sync_state',
  RATE_LIMIT: 'assetry_rate_limit',
  LAST_FEEDBACK: 'assetry_last_feedback',
  // 用户手动保存过端口后置位，之后不再被自动发现悄悄改端口。
  PORT_LOCKED: 'assetry_port_locked'
};

// ========================== 工具函数 ==========================

function normalizePort(value) {
  const n = Number.parseInt(String(value ?? '').trim(), 10);
  if (Number.isInteger(n) && n >= MIN_PORT && n <= MAX_PORT) {
    return n;
  }
  return DEFAULT_PORT;
}

function detectClientName() {
  const ua = typeof navigator !== 'undefined' ? navigator.userAgent || '' : '';
  if (/Edg\//i.test(ua)) {
    return 'assetry 扩展 (Edge)';
  }
  return 'assetry 扩展 (Chrome)';
}

function arrayBufferToBase64(buffer) {
  const bytes = new Uint8Array(buffer);
  const chunkSize = 0x8000;
  let binary = '';
  for (let i = 0; i < bytes.length; i += chunkSize) {
    const sub = bytes.subarray(i, Math.min(i + chunkSize, bytes.length));
    binary += String.fromCharCode.apply(null, sub);
  }
  return btoa(binary);
}

function inferImageExt(mimeType, urlStr) {
  const mime = String(mimeType || '').toLowerCase().split(';')[0].trim();
  const mimeMap = {
    'image/jpeg': 'jpg',
    'image/jpg': 'jpg',
    'image/png': 'png',
    'image/webp': 'webp',
    'image/gif': 'gif',
    'image/bmp': 'bmp',
    'image/tiff': 'tiff',
    'image/heic': 'heic',
    'image/heif': 'heif'
  };
  if (mimeMap[mime]) {
    return mimeMap[mime];
  }
  try {
    const u = new URL(urlStr);
    const fmt = (u.searchParams.get('format') || '').toLowerCase();
    if (['jpg', 'jpeg', 'png', 'webp', 'gif'].includes(fmt)) {
      return fmt === 'jpeg' ? 'jpg' : fmt;
    }
    const m = u.pathname.match(/\.([a-zA-Z0-9]{2,5})$/);
    if (m) {
      const ext = m[1].toLowerCase();
      if (['jpg', 'jpeg', 'png', 'webp', 'gif', 'bmp', 'tiff', 'heic', 'heif'].includes(ext)) {
        return ext === 'jpeg' ? 'jpg' : ext;
      }
    }
  } catch (_) {
    // 忽略 URL 解析错误
  }
  return 'jpg';
}

function sanitizeFilenamePart(str, fallback = 'item') {
  const cleaned = String(str || '')
    .replace(/[^\w\u4e00-\u9fa5-]+/g, '_')
    .replace(/^_+|_+$/g, '')
    .slice(0, 48);
  return cleaned || fallback;
}

function formatTweetNote(tweet) {
  const lines = [];
  if (tweet.author_name || tweet.author_handle) {
    const authorLine = tweet.author_handle
      ? `${tweet.author_name || tweet.author_handle} (@${tweet.author_handle})`
      : tweet.author_name;
    lines.push(authorLine);
  }
  if (tweet.text) {
    lines.push(tweet.text);
  }
  if (tweet.quoted_tweet && (tweet.quoted_tweet.text || tweet.quoted_tweet.url)) {
    const qAuthor = tweet.quoted_tweet.author_handle
      ? `@${tweet.quoted_tweet.author_handle}`
      : (tweet.quoted_tweet.author_name || '引用推文');
    const qBody = tweet.quoted_tweet.text ? `\n${tweet.quoted_tweet.text}` : '';
    const qUrl = tweet.quoted_tweet.url ? `\n${tweet.quoted_tweet.url}` : '';
    lines.push(`--- 引用 ${qAuthor} ---${qBody}${qUrl}`);
  }
  return lines.join('\n\n').trim();
}

function isHttpUrl(urlStr) {
  try {
    const u = new URL(urlStr);
    return u.protocol === 'http:' || u.protocol === 'https:';
  } catch (_) {
    return false;
  }
}

async function runWithConcurrency(items, limit, worker) {
  const results = new Array(items.length);
  let cursor = 0;

  async function next() {
    while (cursor < items.length) {
      const idx = cursor;
      cursor += 1;
      results[idx] = await worker(items[idx], idx);
    }
  }

  const runners = [];
  const count = Math.min(limit, items.length);
  for (let i = 0; i < count; i += 1) {
    runners.push(next());
  }
  await Promise.all(runners);
  return results;
}

// ========================== 持久化状态存取 ==========================

async function getConfig() {
  const data = await chrome.storage.local.get([STORAGE_KEYS.PORT, STORAGE_KEYS.TOKEN, STORAGE_KEYS.PORT_LOCKED]);
  return {
    port: normalizePort(data[STORAGE_KEYS.PORT]),
    token: typeof data[STORAGE_KEYS.TOKEN] === 'string' ? data[STORAGE_KEYS.TOKEN].trim() : '',
    portLocked: Boolean(data[STORAGE_KEYS.PORT_LOCKED])
  };
}

function defaultSyncState() {
  return {
    active: false,
    mode: 'incremental',
    tabId: null,
    inserted: 0,
    updated: 0,
    skipped: 0,
    failed: 0,
    batchesProcessed: 0,
    lastFolderName: '',
    lastSyncAt: 0,
    message: '等待打开 X 书签页或手动启动同步'
  };
}

function defaultRateLimitState() {
  return {
    limited: false,
    remaining: null,
    resetAt: 0,
    retryAfterSec: 0,
    reason: ''
  };
}

async function getAllState() {
  const stored = await chrome.storage.local.get([
    STORAGE_KEYS.PORT,
    STORAGE_KEYS.TOKEN,
    STORAGE_KEYS.LAST_STATUS,
    STORAGE_KEYS.SYNC_STATE,
    STORAGE_KEYS.RATE_LIMIT,
    STORAGE_KEYS.LAST_FEEDBACK,
    STORAGE_KEYS.PORT_LOCKED
  ]);

  const rateLimit = {
    ...defaultRateLimitState(),
    ...(stored[STORAGE_KEYS.RATE_LIMIT] || {})
  };
  if (rateLimit.limited && rateLimit.resetAt > 0 && Date.now() >= rateLimit.resetAt) {
    rateLimit.limited = false;
    rateLimit.reason = '';
  }

  return {
    port: normalizePort(stored[STORAGE_KEYS.PORT]),
    portLocked: Boolean(stored[STORAGE_KEYS.PORT_LOCKED]),
    paired: Boolean(stored[STORAGE_KEYS.TOKEN]),
    lastStatus: stored[STORAGE_KEYS.LAST_STATUS] || {
      bridgeOnline: false,
      paired: Boolean(stored[STORAGE_KEYS.TOKEN]),
      libraryStatus: 'unknown',
      checkedAt: 0,
      errorMessage: ''
    },
    syncState: {
      ...defaultSyncState(),
      ...(stored[STORAGE_KEYS.SYNC_STATE] || {})
    },
    rateLimit,
    lastFeedback: stored[STORAGE_KEYS.LAST_FEEDBACK] || null
  };
}

async function updateSyncState(patch) {
  const current = (await chrome.storage.local.get(STORAGE_KEYS.SYNC_STATE))[STORAGE_KEYS.SYNC_STATE];
  const next = {
    ...defaultSyncState(),
    ...(current || {}),
    ...patch
  };
  await chrome.storage.local.set({ [STORAGE_KEYS.SYNC_STATE]: next });
  broadcastStateUpdate({ syncState: next });
  return next;
}

async function setRateLimitState(nextRateLimit) {
  const merged = {
    ...defaultRateLimitState(),
    ...nextRateLimit
  };
  await chrome.storage.local.set({ [STORAGE_KEYS.RATE_LIMIT]: merged });
  broadcastStateUpdate({ rateLimit: merged });
  return merged;
}

async function setFeedback(level, text, detail = '', options = {}) {
  const feedback = {
    level,
    text,
    detail,
    at: Date.now()
  };
  await chrome.storage.local.set({ [STORAGE_KEYS.LAST_FEEDBACK]: feedback });
  broadcastStateUpdate({ lastFeedback: feedback });

  // 更新图标徽标与悬停标题，确保即使 Popup 未打开也有清晰反馈
  try {
    await chrome.action.setTitle({ title: `assetry：${text}` });
    if (level === 'error') {
      await chrome.action.setBadgeBackgroundColor({ color: '#DC2626' });
      await chrome.action.setBadgeText({ text: '!' });
    } else if (level === 'warn') {
      await chrome.action.setBadgeBackgroundColor({ color: '#D97706' });
      await chrome.action.setBadgeText({ text: '限' });
    } else if (level === 'success') {
      await chrome.action.setBadgeBackgroundColor({ color: '#0D9384' });
      await chrome.action.setBadgeText({ text: '✓' });
    } else {
      await chrome.action.setBadgeText({ text: '' });
    }
  } catch (_) {
    // 忽略 badge API 异常
  }

  if (options.tabId && options.showPageToast) {
    chrome.tabs.sendMessage(options.tabId, {
      type: 'SHOW_PAGE_TOAST',
      level,
      text
    }).catch(() => {});
  }

  // 右键菜单/快捷键操作遇到明确错误（如 409/423/503/未配对）时，主动打开弹窗显示中文提示
  if (options.openPopupOnError && (level === 'error' || level === 'warn')) {
    try {
      if (typeof chrome.action.openPopup === 'function') {
        await chrome.action.openPopup();
      }
    } catch (_) {
      // 旧版浏览器或非手势上下文不支持时已通过 Badge + Title + storage 留存提示
    }
  }

  return feedback;
}

function broadcastStateUpdate(partial) {
  chrome.runtime.sendMessage({
    type: 'STATE_UPDATED',
    payload: partial
  }).catch(() => {
    // Popup 未打开时无接收方，属于正常情况
  });
}

// ========================== 本地桥接 HTTP 客户端 ==========================

function describeBridgeError(httpStatus, body, port, context = 'request') {
  const code = String(body?.code || body?.error_code || '').toLowerCase();
  const serverMsg = String(body?.message || body?.error || '').trim();

  if (httpStatus === 0) {
    return `无法连接 assetry 桌面端（127.0.0.1:${port}），请确认桌面端已启动且端口一致`;
  }
  if (httpStatus === 401) {
    return '配对令牌已失效或被撤销，请在扩展弹窗点击「连接 assetry」重新配对';
  }
  if (httpStatus === 403) {
    if (context === 'pair') {
      return '桌面端已拒绝配对，或 60 秒内未完成确认';
    }
    return serverMsg || '无权访问本地桥接服务，请重新配对扩展';
  }
  if (httpStatus === 409 || code === 'library_unmounted' || code === 'unmounted') {
    return 'assetry 当前尚未挂载资产库，请先在桌面端打开或选择库文件夹';
  }
  if (httpStatus === 423 || code === 'library_read_only' || code === 'read_only') {
    return 'assetry 资产库当前处于只读状态，无法写入新条目';
  }
  if (httpStatus === 413) {
    return '提交内容超过本地桥接大小限制（单批 JSON ≤ 4MB，单图 ≤ 50MB）';
  }
  if (httpStatus === 429) {
    return serverMsg || '本地请求过于频繁，请稍候再试';
  }
  if (httpStatus === 503 || code === 'library_disconnected' || code === 'disconnected') {
    return 'assetry 资产库当前离线或不可用，请检查外接磁盘或库目录状态';
  }
  return serverMsg ? `操作失败（HTTP ${httpStatus}）：${serverMsg}` : `本地桥接返回异常状态（HTTP ${httpStatus}）`;
}

// ========================== 端口自动发现与无令牌泄露握手 ==========================

// verifiedBridgePorts 缓存已通过 /v1/health?nonce 密码学 auth_proof 校验的端口，
// 任何 requireAuth=true 的请求在第一跳发出前都必须先命中该缓存或实时校验通过，
// 确保在任何情况下都绝不向未验明身份的本地端口发送 Authorization: Bearer。
const VERIFIED_PORT_TTL_MS = 60 * 1000;
const verifiedBridgePorts = new Map();

function isPortVerifiedForToken(port, token) {
  if (!token) return false;
  const entry = verifiedBridgePorts.get(port);
  if (!entry) return false;
  if (entry.token !== token || Date.now() - entry.verifiedAt > VERIFIED_PORT_TTL_MS) {
    verifiedBridgePorts.delete(port);
    return false;
  }
  return true;
}

function markPortVerified(port, token) {
  if (port && token) {
    verifiedBridgePorts.set(port, { token, verifiedAt: Date.now() });
  }
}

function invalidateVerifiedPort(port) {
  if (port) {
    verifiedBridgePorts.delete(port);
  }
}

async function sha256Hex(text) {
  const bytes = new TextEncoder().encode(String(text));
  const digest = await crypto.subtle.digest('SHA-256', bytes);
  return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, '0')).join('');
}

function generateHealthNonce() {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
}

// probeHealth 免鉴权探测单个端口的 /v1/health（绝不发送 Authorization 头）。
// 若本地已有配对 token 且有 extensionId，则附带随机 nonce 质询，只有对端返回正确的 auth_proof
// （证明其持有相同的 tokenHash）才标记 verified=true，杜绝向伪造本地服务泄露 Bearer Token。
async function probeHealth(port, timeoutMs, { token = '', extensionId = '' } = {}) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  const canChallenge = Boolean(token && extensionId && typeof crypto !== 'undefined' && crypto.subtle);
  const nonce = canChallenge ? generateHealthNonce() : '';
  const query = nonce ? `?nonce=${encodeURIComponent(nonce)}` : '';
  try {
    const resp = await fetch(`http://127.0.0.1:${port}/v1/health${query}`, {
      method: 'GET',
      signal: controller.signal
    });
    if (!resp.ok) {
      return { port, ok: false, verified: false };
    }
    const data = await resp.json().catch(() => null);
    const valid = Boolean(data && data.app === 'assetry' && data.protocol === 'v1');
    let verified = false;
    if (valid && canChallenge && typeof data.auth_proof === 'string' && data.auth_proof) {
      const tokenHash = await sha256Hex(token);
      const expected = await sha256Hex(`assetry-health-v1:${tokenHash}:${extensionId}:${nonce}`);
      verified = data.auth_proof.toLowerCase() === expected.toLowerCase();
      if (verified) {
        markPortVerified(port, token);
      }
    }
    return { port, ok: valid, verified, data };
  } catch (_) {
    return { port, ok: false, verified: false };
  } finally {
    clearTimeout(timer);
  }
}

// probeLibraryStatus 仅对已通过 auth_proof 身份校验的端口查询 /v1/status，用于多实例择优。
async function probeLibraryStatus(port, token, timeoutMs) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const resp = await fetch(`http://127.0.0.1:${port}/v1/status`, {
      method: 'GET',
      headers: { Authorization: `Bearer ${token}` },
      signal: controller.signal
    });
    const data = await resp.json().catch(() => null);
    return {
      port,
      httpOk: resp.ok,
      libraryReady: resp.ok && String(data?.library_status || '').toLowerCase() === 'ready'
    };
  } catch (_) {
    return { port, httpOk: false, libraryReady: false };
  } finally {
    clearTimeout(timer);
  }
}

// discoverBridgePortDetailed 探测并择优本机 assetry 桥接端口：
// 1. 有 token 时必须先通过无凭证 /v1/health?nonce 密码学 auth_proof 校验，绝不把 Bearer Token 发给未验明身份的候选端口；
// 2. 即使 preferredPort 健康，若已有 token 但尚未 ready，仍扫描全区间按 ready > 已验证在线 择优；
// 3. 有 token 但没有任何候选通过 auth_proof 时，绝不覆盖已存储端口，避免污染已配对配置；
// 4. 命中后持久化端口并 broadcastStateUpdate 同步弹窗。
async function discoverBridgePortDetailed({ preferredPort = null, token = '' } = {}) {
  const preferred = preferredPort ? normalizePort(preferredPort) : null;
  const extensionId = typeof chrome !== 'undefined' && chrome.runtime && chrome.runtime.id ? chrome.runtime.id : '';
  const probeOpts = { token, extensionId };

  let preferredProbe = null;
  if (preferred) {
    preferredProbe = await probeHealth(preferred, 800, probeOpts);
    if (preferredProbe.ok) {
      if (!token) {
        return { port: preferred, verified: false };
      }
      if (preferredProbe.verified) {
        const st = await probeLibraryStatus(preferred, token, 800);
        if (st.libraryReady) {
          return { port: preferred, verified: true };
        }
      }
    }
  }

  const candidatePorts = [];
  for (let p = DEFAULT_PORT_START; p <= DEFAULT_PORT_END; p += 1) {
    if (p !== preferred) {
      candidatePorts.push(p);
    }
  }
  const scanned = await Promise.all(candidatePorts.map((p) => probeHealth(p, 600, probeOpts)));
  const allProbes = preferredProbe ? [preferredProbe, ...scanned] : scanned;
  const okProbes = allProbes.filter((r) => r.ok);
  if (okProbes.length === 0) {
    return { port: null, verified: false };
  }

  let chosen = okProbes[0].port;
  let chosenVerified = false;
  if (token) {
    const verifiedProbes = okProbes.filter((r) => r.verified);
    if (verifiedProbes.length === 0) {
      // 有配对 token 但无任何候选通过 auth_proof：绝不覆盖存储端口、绝不发 Token
      return { port: null, verified: false };
    }
    chosenVerified = true;
    if (verifiedProbes.length === 1) {
      chosen = verifiedProbes[0].port;
    } else {
      const statusProbes = await Promise.all(verifiedProbes.map((r) => probeLibraryStatus(r.port, token, 800)));
      const ready = statusProbes.find((r) => r.libraryReady);
      const httpOk = statusProbes.find((r) => r.httpOk);
      chosen = (ready || httpOk || statusProbes[0]).port;
    }
  }

  await chrome.storage.local.set({ [STORAGE_KEYS.PORT]: chosen });
  broadcastStateUpdate({ port: chosen });
  return { port: chosen, verified: chosenVerified };
}

// discoverBridgePort 兼容入口：返回发现的最佳端口或 null。
async function discoverBridgePort(options = {}) {
  const { port } = await discoverBridgePortDetailed(options);
  return port;
}

const ASSETRY_KNOWN_ERROR_CODES = new Set([
  'forbidden_client',
  'forbidden_host',
  'forbidden_origin',
  'unauthorized',
  'rate_limited',
  'pair_pending',
  'pair_rejected',
  'library_unmounted',
  'unmounted',
  'library_read_only',
  'read_only',
  'library_disconnected',
  'disconnected',
  'invalid_request',
  'payload_too_large',
  'image_url_rejected',
  'image_too_large',
  'image_not_supported',
  'image_download_failed',
  'main_thread_timeout',
  'main_thread_unavailable',
  'bridge_stopped',
  'not_paired',
  'unverified_bridge'
]);

async function bridgeFetch(path, options = {}) {
  const {
    method = 'GET',
    body = undefined,
    headers = {},
    requireAuth = true,
    timeoutMs = 15000,
    portOverride = null,
    context = 'request',
    // 内部递归防护标记：由 bridgeFetch 自动发现重试时置 true，调用方不应传入。
    _autoDiscoverAttempted = false
  } = options;

  const config = await getConfig();
  let port = portOverride ? normalizePort(portOverride) : config.port;
  const token = config.token;

  if (requireAuth && !token) {
    return {
      ok: false,
      status: 401,
      code: 'not_paired',
      error: '扩展尚未与 assetry 配对，请先点击「连接 assetry」'
    };
  }

  // 安全前置门控：任何带 Bearer Token 的请求在发出前，必须确保目标端口已通过无凭证 auth_proof 验明身份，
  // 防止旧端口被非 assetry 进程顶替时第一跳就泄露 Token。
  if (requireAuth && !isPortVerifiedForToken(port, token)) {
    const extensionId = typeof chrome !== 'undefined' && chrome.runtime && chrome.runtime.id ? chrome.runtime.id : '';
    const preCheck = await probeHealth(port, 1200, { token, extensionId });
    if (!preCheck.verified) {
      if (!_autoDiscoverAttempted && !config.portLocked) {
        const discovered = await discoverBridgePortDetailed({ preferredPort: port, token });
        if (discovered.port && discovered.verified) {
          return bridgeFetch(path, { ...options, portOverride: discovered.port, _autoDiscoverAttempted: true });
        }
      }
      return {
        ok: false,
        status: preCheck.ok ? 401 : 0,
        code: preCheck.ok ? 'unverified_bridge' : 'unreachable',
        error: preCheck.ok
          ? '未能验证桌面端身份，配对令牌可能已失效或该端口非已配对的 assetry，请在弹窗重新配对'
          : describeBridgeError(0, null, port, context)
      };
    }
  }

  const finalHeaders = { ...headers };
  if (requireAuth) {
    finalHeaders.Authorization = `Bearer ${token}`;
  }

  let finalBody = body;
  if (body !== undefined && !(body instanceof FormData) && typeof body !== 'string') {
    finalHeaders['Content-Type'] = 'application/json';
    finalBody = JSON.stringify(body);
  }

  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);

  let result;
  try {
    const resp = await fetch(`http://127.0.0.1:${port}${path}`, {
      method,
      headers: finalHeaders,
      body: finalBody,
      signal: controller.signal
    });

    let data = null;
    const contentType = resp.headers.get('content-type') || '';
    if (contentType.includes('application/json')) {
      data = await resp.json().catch(() => null);
    } else {
      const text = await resp.text().catch(() => '');
      try {
        data = text ? JSON.parse(text) : null;
      } catch (_) {
        data = text ? { message: text } : null;
      }
    }

    if (!resp.ok) {
      if (resp.status === 401 || resp.status === 403) {
        invalidateVerifiedPort(port);
      }
      result = {
        ok: false,
        status: resp.status,
        code: String(data?.code || data?.error_code || ''),
        error: describeBridgeError(resp.status, data, port, context),
        data,
        retryAfter: resp.headers.get('retry-after')
      };
    } else {
      result = { ok: true, status: resp.status, data };
    }
  } catch (err) {
    invalidateVerifiedPort(port);
    const isTimeout = err && err.name === 'AbortError';
    result = {
      ok: false,
      status: 0,
      code: isTimeout ? 'timeout' : 'unreachable',
      error: isTimeout
        ? context === 'pair'
          ? '配对等待超时（60 秒内未收到桌面端确认）'
          : `连接 assetry 桌面端超时（127.0.0.1:${port}）`
        : describeBridgeError(0, null, port, context)
    };
  } finally {
    clearTimeout(timer);
  }

  const isHealthPath = path === '/v1/health';
  const healthWrongService =
    isHealthPath && (!result.ok || result.data?.app !== 'assetry' || result.data?.protocol !== 'v1');
  let nonHealthWrongService = false;
  if (!isHealthPath && !result.ok && result.status > 0 && !ASSETRY_KNOWN_ERROR_CODES.has(result.code.toLowerCase())) {
    const check = await probeHealth(port, 500);
    if (!check.ok) {
      invalidateVerifiedPort(port);
      nonHealthWrongService = true;
    }
  }
  const shouldAutoDiscover =
    !_autoDiscoverAttempted &&
    !config.portLocked &&
    (result.status === 0 || healthWrongService || nonHealthWrongService);

  if (shouldAutoDiscover) {
    const discovered = await discoverBridgePortDetailed({ preferredPort: port, token });
    if (discovered.port && discovered.port !== port) {
      if (!requireAuth || discovered.verified) {
        return bridgeFetch(path, { ...options, portOverride: discovered.port, _autoDiscoverAttempted: true });
      }
    }
  }

  return result;
}

async function checkBridgeStatus(portOverride = null) {
  const config = await getConfig();
  const initialPort = portOverride ? normalizePort(portOverride) : config.port;
  const paired = Boolean(config.token);

  // 1. 先查免鉴权健康探针（不显式传 portOverride 时允许自动发现并更新端口）
  const health = await bridgeFetch('/v1/health', {
    method: 'GET',
    requireAuth: false,
    timeoutMs: 4000,
    portOverride: portOverride ? initialPort : null,
    context: 'health'
  });

  const latestConfig = await getConfig();
  const activePort = portOverride ? initialPort : latestConfig.port;

  if (!health.ok || health.data?.app !== 'assetry' || health.data?.protocol !== 'v1') {
    const statusObj = {
      bridgeOnline: false,
      paired,
      libraryStatus: 'offline_app',
      checkedAt: Date.now(),
      errorMessage: health.ok
        ? `127.0.0.1:${activePort} 响应的服务不是 assetry v1`
        : health.error
    };
    await chrome.storage.local.set({ [STORAGE_KEYS.LAST_STATUS]: statusObj });
    broadcastStateUpdate({ lastStatus: statusObj });
    return statusObj;
  }

  // 2. 在线但未配对
  if (!paired) {
    const statusObj = {
      bridgeOnline: true,
      paired: false,
      libraryStatus: 'unpaired',
      checkedAt: Date.now(),
      errorMessage: ''
    };
    await chrome.storage.local.set({ [STORAGE_KEYS.LAST_STATUS]: statusObj });
    broadcastStateUpdate({ lastStatus: statusObj });
    return statusObj;
  }

  // 3. 已配对，查库状态（bridgeFetch 内置 auth_proof 前置门控，未验证端口绝不发 Token）
  const lib = await bridgeFetch('/v1/status', {
    method: 'GET',
    requireAuth: true,
    timeoutMs: 5000,
    portOverride: portOverride ? initialPort : null,
    context: 'status'
  });

  if (!lib.ok) {
    const tokenInvalid = lib.status === 401 || lib.status === 403;
    const statusObj = {
      bridgeOnline: lib.status !== 0,
      paired: !tokenInvalid,
      libraryStatus: lib.status === 0 ? 'offline_app' : tokenInvalid ? 'token_invalid' : 'error',
      checkedAt: Date.now(),
      errorMessage: lib.error
    };
    await chrome.storage.local.set({ [STORAGE_KEYS.LAST_STATUS]: statusObj });
    broadcastStateUpdate({ lastStatus: statusObj });
    return statusObj;
  }

  const rawLibStatus = String(lib.data?.library_status || lib.data?.status || 'ready').toLowerCase();
  const statusObj = {
    bridgeOnline: true,
    paired: true,
    libraryStatus: rawLibStatus,
    libraryName: typeof lib.data?.library_name === 'string' ? lib.data.library_name : '',
    checkedAt: Date.now(),
    errorMessage: ''
  };
  await chrome.storage.local.set({ [STORAGE_KEYS.LAST_STATUS]: statusObj });
  broadcastStateUpdate({ lastStatus: statusObj });
  return statusObj;
}

async function pairWithDesktop() {
  const { port } = await getConfig();

  // 先探测桌面端是否在线，避免用户空等
  const health = await bridgeFetch('/v1/health', {
    method: 'GET',
    requireAuth: false,
    timeoutMs: 4000,
    context: 'health'
  });
  if (!health.ok || health.data?.app !== 'assetry' || health.data?.protocol !== 'v1') {
    const msg = health.ok
      ? `端口 ${port} 上的服务不是 assetry，请确认端口号是否正确`
      : health.error;
    await setFeedback('error', msg);
    return { ok: false, error: msg };
  }

  const pairResp = await bridgeFetch('/v1/pair', {
    method: 'POST',
    requireAuth: false,
    timeoutMs: 65000, // 桌面端人工确认超时 60s，客户端留 5s 缓冲
    context: 'pair',
    body: {
      client_name: detectClientName(),
      extension_id: chrome.runtime.id
    }
  });

  if (!pairResp.ok) {
    await setFeedback('error', pairResp.error);
    return { ok: false, error: pairResp.error };
  }

  const token = String(pairResp.data?.token || pairResp.data?.access_token || '').trim();
  if (!token) {
    const msg = '桌面端未返回有效配对令牌，请重试';
    await setFeedback('error', msg);
    return { ok: false, error: msg };
  }

  await chrome.storage.local.set({ [STORAGE_KEYS.TOKEN]: token });
  const status = await checkBridgeStatus();
  await setFeedback('success', '已成功连接 assetry 桌面端');
  return { ok: true, status };
}

async function disconnectPair() {
  await chrome.storage.local.remove(STORAGE_KEYS.TOKEN);
  const status = await checkBridgeStatus();
  await setFeedback('info', '已清除本地配对令牌，可随时重新连接');
  return { ok: true, status };
}

// ========================== 通用网页收集（右键菜单 + 快捷键） ==========================

async function fetchImageBlobSafe(imageUrl, fallbackUrl = '', maxBytes = MAX_CLIP_IMAGE_BYTES) {
  const candidates = [imageUrl, fallbackUrl].filter((u, i, arr) => u && arr.indexOf(u) === i);
  for (const url of candidates) {
    // 每个候选地址单独计时：对方连上后不回数据或正文一直传不完时，到点中止并换下一个地址，
    // 否则这一步永远不结束，X 书签同步队列里排在后面的批次也会全部卡住
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), IMAGE_FETCH_TIMEOUT_MS);
    try {
      const resp = await fetch(url, { credentials: 'omit', signal: controller.signal });
      if (!resp.ok) {
        continue;
      }
      const lenHeader = Number.parseInt(resp.headers.get('content-length') || '0', 10);
      if (lenHeader > maxBytes) {
        return { ok: false, tooLarge: true, size: lenHeader, url };
      }
      const buffer = await resp.arrayBuffer();
      if (buffer.byteLength === 0) {
        continue;
      }
      if (buffer.byteLength > maxBytes) {
        return { ok: false, tooLarge: true, size: buffer.byteLength, url };
      }
      const mimeType = (resp.headers.get('content-type') || 'image/jpeg').split(';')[0].trim();
      return {
        ok: true,
        buffer,
        size: buffer.byteLength,
        mimeType,
        url
      };
    } catch (_) {
      // 网络错误或超时中止：尝试下一个备选 URL
    } finally {
      clearTimeout(timer);
    }
  }
  return { ok: false, tooLarge: false, size: 0, url: imageUrl };
}

async function clipToAssetry(payload, options = {}) {
  const { kind } = payload;

  let resp;
  if (kind === 'image' && payload.imageUrl) {
    const downloaded = await fetchImageBlobSafe(payload.imageUrl, '', MAX_CLIP_IMAGE_BYTES);
    if (downloaded.tooLarge) {
      const msg = '图片超过 50MB 上限，已跳过收容';
      await setFeedback('error', msg, '', { ...options, openPopupOnError: true });
      return { ok: false, error: msg };
    }

    if (downloaded.ok) {
      const ext = inferImageExt(downloaded.mimeType, downloaded.url);
      const baseName = sanitizeFilenamePart(payload.title || 'web-image', 'web-image');
      const filename = `${baseName}.${ext}`;
      const form = new FormData();
      form.append('kind', 'image');
      form.append('file', new Blob([downloaded.buffer], { type: downloaded.mimeType }), filename);
      form.append('name', filename);
      form.append('url', payload.imageUrl);
      if (payload.sourceUrl) form.append('source_url', payload.sourceUrl);
      if (payload.title) form.append('title', payload.title);
      if (payload.note) form.append('note', payload.note);

      resp = await bridgeFetch('/v1/items/clip', {
        method: 'POST',
        body: form,
        timeoutMs: 45000,
        context: 'clip'
      });
    } else {
      // 跨域原图无法由 SW 直接拉取字节时，只提交图片地址，由桌面端代下载（单张最长 30 秒）后入库，
      // 这里的等待时间要覆盖下载与入库，避免桌面端还没入库扩展就先报超时
      resp = await bridgeFetch('/v1/items/clip', {
        method: 'POST',
        body: {
          kind: 'image',
          url: payload.imageUrl,
          source_url: payload.sourceUrl || '',
          title: payload.title || '',
          note: payload.note || ''
        },
        timeoutMs: 65000,
        context: 'clip'
      });
    }
  } else if (kind === 'note') {
    resp = await bridgeFetch('/v1/items/clip', {
      method: 'POST',
      body: {
        kind: 'note',
        title: payload.title || '网页摘录',
        body: payload.body || '',
        note: payload.note || '',
        url: payload.sourceUrl || '',
        source_url: payload.sourceUrl || ''
      },
      timeoutMs: CLIP_TEXT_TIMEOUT_MS,
      context: 'clip'
    });
  } else {
    resp = await bridgeFetch('/v1/items/clip', {
      method: 'POST',
      body: {
        kind: 'link',
        url: payload.url || '',
        title: payload.title || payload.url || '',
        note: payload.note || '',
        source_url: payload.sourceUrl || payload.url || ''
      },
      timeoutMs: CLIP_TEXT_TIMEOUT_MS,
      context: 'clip'
    });
  }

  if (!resp.ok) {
    await setFeedback('error', resp.error, '', { ...options, openPopupOnError: true });
    return { ok: false, error: resp.error };
  }

  const labelMap = { image: '图片', note: '文本片段', link: '链接' };
  const okMsg = `已发送${labelMap[kind] || '内容'}到 assetry`;
  await setFeedback('success', okMsg, payload.title || payload.url || '', options);
  return { ok: true, data: resp.data, message: okMsg };
}

async function clipActiveTab(tabCandidate = null) {
  let tab = tabCandidate;
  if (!tab || !tab.url) {
    const [activeTab] = await chrome.tabs.query({ active: true, currentWindow: true });
    tab = activeTab || tab;
  }

  if (!tab || !tab.url || !isHttpUrl(tab.url)) {
    const msg = '当前页面不是可收集的网页地址（仅支持 http/https 页面）';
    await setFeedback('warn', msg, '', { openPopupOnError: true });
    return { ok: false, error: msg };
  }

  const isXTab = /^https:\/\/(x|twitter)\.com\//.test(tab.url);
  return clipToAssetry(
    {
      kind: 'link',
      url: tab.url,
      sourceUrl: tab.url,
      title: tab.title || tab.url
    },
    {
      tabId: tab.id,
      showPageToast: isXTab
    }
  );
}

function registerContextMenus() {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({
      id: CONTEXT_MENU_ID,
      title: '发送到 assetry',
      contexts: ['link', 'image', 'selection', 'page']
    });
  });
}

chrome.runtime.onInstalled.addListener(() => {
  registerContextMenus();
});

chrome.runtime.onStartup.addListener(() => {
  registerContextMenus();
});

chrome.contextMenus.onClicked.addListener((info, tab) => {
  if (info.menuItemId !== CONTEXT_MENU_ID) {
    return;
  }
  (async () => {
    const pageUrl = info.pageUrl || tab?.url || '';
    const pageTitle = tab?.title || '';
    const isXTab = /^https:\/\/(x|twitter)\.com\//.test(pageUrl);
    const toastOpts = { tabId: tab?.id, showPageToast: isXTab };

    if (info.mediaType === 'image' && info.srcUrl) {
      await clipToAssetry(
        {
          kind: 'image',
          imageUrl: info.srcUrl,
          sourceUrl: pageUrl,
          title: pageTitle || '网页图片'
        },
        toastOpts
      );
      return;
    }

    if (info.linkUrl) {
      await clipToAssetry(
        {
          kind: 'link',
          url: info.linkUrl,
          sourceUrl: pageUrl,
          title: (info.selectionText || '').trim() || pageTitle || info.linkUrl
        },
        toastOpts
      );
      return;
    }

    if (info.selectionText && info.selectionText.trim()) {
      await clipToAssetry(
        {
          kind: 'note',
          title: pageTitle ? `摘录 · ${pageTitle}` : '网页摘录',
          body: info.selectionText.trim(),
          sourceUrl: pageUrl
        },
        toastOpts
      );
      return;
    }

    await clipActiveTab(tab);
  })();
});

chrome.commands.onCommand.addListener((command, tab) => {
  if (command !== 'clip-current-page') {
    return;
  }
  (async () => {
    await clipActiveTab(tab);
  })();
});

// ========================== X 书签去重、拆卡、原图下载与限流 ==========================

function buildXSyncTags(folderName) {
  const tags = ['x-bookmark'];
  const cleanFolder = String(folderName || '').trim();
  if (cleanFolder) {
    tags.push(`x/${cleanFolder}`);
  }
  return tags;
}

async function preparePhotoCardPayload(tweet, photo, index, totalPhotos, folderName, tags, videos) {
  let downloaded = await fetchImageBlobSafe(photo.url, photo.fallback_url, MAX_CLIP_IMAGE_BYTES);
  // 若高清原图体积超过单包 JSON 内联安全阈值，尝试拉取备用图避免 413
  if (downloaded.ok && downloaded.size > MAX_INLINE_IMAGE_BYTES && photo.fallback_url && photo.fallback_url !== downloaded.url) {
    const smaller = await fetchImageBlobSafe(photo.fallback_url, '', MAX_INLINE_IMAGE_BYTES);
    if (smaller.ok) {
      downloaded = smaller;
    }
  }

  const ext = inferImageExt(downloaded.ok ? downloaded.mimeType : '', photo.url || photo.fallback_url);
  const authorSlug = sanitizeFilenamePart(tweet.author_handle || 'x', 'x');
  const filename = `X-${authorSlug}-${tweet.tweet_id}-${index + 1}.${ext}`;

  const imageMeta = {
    url: photo.url || photo.fallback_url,
    fallback_url: photo.fallback_url || '',
    mime_type: downloaded.ok ? downloaded.mimeType : `image/${ext === 'jpg' ? 'jpeg' : ext}`,
    filename,
    size: downloaded.ok ? downloaded.size : 0,
    width: photo.width || 0,
    height: photo.height || 0,
    alt_text: photo.alt_text || ''
  };

  if (downloaded.ok && downloaded.size <= MAX_INLINE_IMAGE_BYTES) {
    imageMeta.data_base64 = arrayBufferToBase64(downloaded.buffer);
  } else if (downloaded.ok) {
    imageMeta.inline_omitted = true;
  }

  return {
    external_source: 'x_bookmark',
    external_id: `${tweet.tweet_id}#${index}`,
    tweet_id: tweet.tweet_id,
    kind: 'image',
    name: filename,
    text: tweet.text || '',
    note: formatTweetNote(tweet),
    url: tweet.url,
    author_handle: tweet.author_handle || '',
    author_name: tweet.author_name || '',
    created_at: tweet.created_at || '',
    created_at_ms: tweet.created_at_ms || 0,
    quoted_tweet: tweet.quoted_tweet || null,
    folder_name: folderName || '',
    tags,
    media_index: index,
    media_total: totalPhotos,
    image: imageMeta,
    ...buildMixedMediaFields(videos)
  };
}

// buildMixedMediaFields 把图 + 视频混合推文里的视频信息带到 #0 卡片上（R3）：
// 既不拆出新卡、也不改 external_id 契约，只补 media_type / poster_url / video_url / media_items。
function buildMixedMediaFields(videos) {
  const list = Array.isArray(videos) ? videos.filter((v) => v && (v.type === 'video' || v.type === 'animated_gif')) : [];
  if (list.length === 0) {
    return {};
  }
  const primary = list[0];
  return {
    media_type: primary.type,
    poster_url: primary.poster_url || primary.fallback_poster_url || '',
    video_url: primary.video_url || '',
    media_items: list.map((v) => ({
      type: v.type,
      poster_url: v.poster_url || v.fallback_poster_url || '',
      video_url: v.video_url || '',
      duration_ms: v.duration_ms || 0,
      width: v.width || 0,
      height: v.height || 0
    }))
  };
}

async function expandTweetsIntoSyncItems(tweets, folderName) {
  const photoTasks = [];
  const otherItems = [];

  for (const tweet of tweets) {
    const effectiveFolder = tweet.folder_name || folderName || '';
    const tags = buildXSyncTags(effectiveFolder);
    const mediaList = Array.isArray(tweet.media) ? tweet.media : [];
    const photos = mediaList.filter((m) => m && m.type === 'photo');
    const videos = mediaList.filter((m) => m && (m.type === 'video' || m.type === 'animated_gif'));

    if (photos.length > 0) {
      for (let i = 0; i < photos.length; i += 1) {
        photoTasks.push({
          tweet,
          photo: photos[i],
          index: i,
          totalPhotos: photos.length,
          folderName: effectiveFolder,
          tags,
          // R3：图 + 视频混合推文不再丢视频信息，统一挂到 #0 卡片上
          videos: i === 0 ? videos : null
        });
      }
      continue;
    }

    if (videos.length > 0) {
      // 按拍板结果：视频 / GIF 不下载大文件，仅传封面图 URL 与原推链接
      const primary = videos[0];
      otherItems.push({
        external_source: 'x_bookmark',
        external_id: `${tweet.tweet_id}#0`,
        tweet_id: tweet.tweet_id,
        kind: 'link',
        name: `X-${sanitizeFilenamePart(tweet.author_handle || 'x', 'x')}-${tweet.tweet_id}`,
        text: tweet.text || '',
        note: formatTweetNote(tweet),
        url: tweet.url,
        author_handle: tweet.author_handle || '',
        author_name: tweet.author_name || '',
        created_at: tweet.created_at || '',
        created_at_ms: tweet.created_at_ms || 0,
        quoted_tweet: tweet.quoted_tweet || null,
        folder_name: effectiveFolder,
        tags,
        media_type: primary.type,
        poster_url: primary.poster_url || primary.fallback_poster_url || '',
        video_url: primary.video_url || '',
        media_items: videos.map((v) => ({
          type: v.type,
          poster_url: v.poster_url || v.fallback_poster_url || '',
          video_url: v.video_url || '',
          duration_ms: v.duration_ms || 0,
          width: v.width || 0,
          height: v.height || 0
        }))
      });
      continue;
    }

    // 纯文字推文
    otherItems.push({
      external_source: 'x_bookmark',
      external_id: tweet.tweet_id,
      tweet_id: tweet.tweet_id,
      kind: 'note',
      name: `X-${sanitizeFilenamePart(tweet.author_handle || 'x', 'x')}-${tweet.tweet_id}`,
      text: tweet.text || '',
      note: formatTweetNote(tweet),
      url: tweet.url,
      author_handle: tweet.author_handle || '',
      author_name: tweet.author_name || '',
      created_at: tweet.created_at || '',
      created_at_ms: tweet.created_at_ms || 0,
      quoted_tweet: tweet.quoted_tweet || null,
      folder_name: effectiveFolder,
      tags
    });
  }

  const photoItems = await runWithConcurrency(
    photoTasks,
    IMAGE_DOWNLOAD_CONCURRENCY,
    (task) =>
      preparePhotoCardPayload(
        task.tweet,
        task.photo,
        task.index,
        task.totalPhotos,
        task.folderName,
        task.tags,
        task.videos
      )
  );

  return [...photoItems, ...otherItems];
}

function splitItemsByJsonBudget(items, maxBytes) {
  const chunks = [];
  let current = [];
  let currentBytes = 512; // 预留外层 JSON 包裹开销

  for (const item of items) {
    let candidate = item;
    let itemBytes = new TextEncoder().encode(JSON.stringify(candidate)).length + 16;
    if (itemBytes + 512 > maxBytes && candidate?.image?.data_base64) {
      const strippedImage = { ...candidate.image, inline_omitted: true };
      delete strippedImage.data_base64;
      candidate = { ...candidate, image: strippedImage };
      itemBytes = new TextEncoder().encode(JSON.stringify(candidate)).length + 16;
    }
    if (current.length > 0 && currentBytes + itemBytes > maxBytes) {
      chunks.push(current);
      current = [];
      currentBytes = 512;
    }
    current.push(candidate);
    currentBytes += itemBytes;
  }

  if (current.length > 0) {
    chunks.push(current);
  }
  return chunks;
}

async function stopTabAutoScroll(tabId, reason, message) {
  if (!tabId) {
    return;
  }
  chrome.tabs.sendMessage(tabId, {
    type: 'STOP_AUTO_SCROLL',
    reason,
    message
  }).catch(() => {});
}

async function handleCapturedXBookmarks(payload, senderTabId) {
  const tweets = Array.isArray(payload?.tweets) ? payload.tweets : [];
  const folderName = String(payload?.folderName || '').trim();
  const httpStatus = Number(payload?.httpStatus || 0);
  const rl = payload?.rateLimit || {};
  const remaining = typeof rl.remaining === 'number' ? rl.remaining : null;
  const resetSec = typeof rl.reset === 'number' ? rl.reset : null;
  const retryAfterSec = typeof rl.retryAfter === 'number' ? rl.retryAfter : null;

  // 1. 限流检测：命中 429 或剩余配额 <= 5，立刻暂停自动滚动并推送倒计时，不影响被动监听
  const hitRateLimit = httpStatus === 429 || (remaining !== null && remaining <= RATE_LIMIT_THRESHOLD);
  if (hitRateLimit) {
    const now = Date.now();
    let resetAt = 0;
    if (resetSec && resetSec * 1000 > now) {
      resetAt = resetSec * 1000;
    } else if (retryAfterSec && retryAfterSec > 0) {
      resetAt = now + retryAfterSec * 1000;
    } else {
      resetAt = now + 15 * 60 * 1000; // X 默认窗口 15 分钟兜底
    }
    const waitSec = Math.max(1, Math.ceil((resetAt - now) / 1000));
    const reason =
      httpStatus === 429
        ? `X 接口返回 429 限流，已暂停自动滚动（约 ${waitSec} 秒后恢复）`
        : `X 剩余请求配额过低（剩余 ${remaining} 次），已暂停自动滚动保护账号`;

    await setRateLimitState({
      limited: true,
      remaining,
      resetAt,
      retryAfterSec: waitSec,
      reason
    });
    await stopTabAutoScroll(senderTabId, 'rate_limited', reason);
    await updateSyncState({
      active: false,
      message: reason
    });
    await setFeedback('warn', reason, '', { tabId: senderTabId, showPageToast: true });

    if (httpStatus === 429 || tweets.length === 0) {
      return { ok: false, rateLimited: true };
    }
  } else if (remaining !== null && remaining > RATE_LIMIT_THRESHOLD) {
    await setRateLimitState({
      limited: false,
      remaining,
      resetAt: resetSec ? resetSec * 1000 : 0,
      retryAfterSec: 0,
      reason: ''
    });
  }

  if (tweets.length === 0) {
    return { ok: true, empty: true };
  }

  // 2. 检查配对状态
  const { token } = await getConfig();
  if (!token) {
    const msg = `已拦截 ${tweets.length} 条 X 书签，请先点击扩展图标「连接 assetry」`;
    await stopTabAutoScroll(senderTabId, 'error', msg);
    await updateSyncState({
      active: false,
      lastFolderName: folderName,
      message: msg
    });
    await setFeedback('warn', msg, '', { tabId: senderTabId, showPageToast: true });
    return { ok: false, error: msg };
  }

  // 3. 调用 POST /v1/x/bookmarks/check 批量去重
  const tweetIds = tweets.map((t) => t.tweet_id);
  const checkResp = await bridgeFetch('/v1/x/bookmarks/check', {
    method: 'POST',
    body: { tweet_ids: tweetIds },
    timeoutMs: 15000,
    context: 'x_check'
  });

  if (!checkResp.ok) {
    await stopTabAutoScroll(senderTabId, 'error', checkResp.error);
    await updateSyncState({
      active: false,
      message: checkResp.error
    });
    await setFeedback('error', checkResp.error, '', { tabId: senderTabId, showPageToast: true });
    return { ok: false, error: checkResp.error };
  }

  const existingIds = new Set(
    Array.isArray(checkResp.data?.existing_ids) ? checkResp.data.existing_ids.map(String) : []
  );
  const newTweets = tweets.filter((t) => !existingIds.has(String(t.tweet_id)));
  const alreadyExistingCount = tweets.length - newTweets.length;

  const prevState = (await getAllState()).syncState;
  const activeMode = payload?.autoScrollMode || (prevState.active ? prevState.mode : null);

  // 4. 整页全部命中已归档 ID → 快速增量模式自动早停
  if (newTweets.length === 0) {
    const shouldEarlyStop = activeMode === 'incremental';
    const doneMsg = shouldEarlyStop
      ? '同步完成：本页书签均已归档，已自动早停'
      : `本页 ${alreadyExistingCount} 条书签均已存在，继续检查后续记录`;

    if (shouldEarlyStop) {
      await stopTabAutoScroll(senderTabId, 'all_existing', doneMsg);
    }

    await updateSyncState({
      active: shouldEarlyStop ? false : prevState.active,
      skipped: prevState.skipped + alreadyExistingCount,
      batchesProcessed: prevState.batchesProcessed + 1,
      lastFolderName: folderName || prevState.lastFolderName,
      lastSyncAt: Date.now(),
      message: doneMsg
    });

    if (shouldEarlyStop) {
      await setFeedback('success', doneMsg, '', { tabId: senderTabId, showPageToast: true });
    }
    return { ok: true, allExisting: true };
  }

  // 5. 下载原图字节并按图拆卡组装，分片调用 POST /v1/x/bookmarks/sync
  const syncItems = await expandTweetsIntoSyncItems(newTweets, folderName);
  const batches = splitItemsByJsonBudget(syncItems, MAX_SYNC_BATCH_JSON_BYTES);
  const defaultTags = buildXSyncTags(folderName);

  let batchInserted = 0;
  let batchUpdated = 0;
  let batchSkipped = alreadyExistingCount;
  let batchFailed = 0;

  for (const chunkItems of batches) {
    const syncResp = await bridgeFetch('/v1/x/bookmarks/sync', {
      method: 'POST',
      body: {
        source: 'x_bookmark',
        folder_name: folderName,
        tags: defaultTags,
        items: chunkItems
      },
      timeoutMs: 60000,
      context: 'x_sync'
    });

    if (!syncResp.ok) {
      await stopTabAutoScroll(senderTabId, 'error', syncResp.error);
      await updateSyncState({
        active: false,
        message: syncResp.error
      });
      await setFeedback('error', syncResp.error, '', { tabId: senderTabId, showPageToast: true });
      return { ok: false, error: syncResp.error };
    }

    batchInserted += Number(syncResp.data?.inserted || 0);
    batchUpdated += Number(syncResp.data?.updated || 0);
    batchSkipped += Number(syncResp.data?.skipped || 0);
    batchFailed += Number(syncResp.data?.failed || 0);
  }

  const latestSyncState = (await getAllState()).syncState;
  const folderLabel = folderName ? `（文件夹：${folderName}）` : '';
  const summaryMsg = `本批新增 ${batchInserted}、更新 ${batchUpdated}、跳过 ${batchSkipped}${batchFailed ? `、失败 ${batchFailed}` : ''}${folderLabel}`;

  await updateSyncState({
    inserted: latestSyncState.inserted + batchInserted,
    updated: latestSyncState.updated + batchUpdated,
    skipped: latestSyncState.skipped + batchSkipped,
    failed: latestSyncState.failed + batchFailed,
    batchesProcessed: latestSyncState.batchesProcessed + 1,
    lastFolderName: folderName || latestSyncState.lastFolderName,
    lastSyncAt: Date.now(),
    message: summaryMsg
  });

  if (batchInserted > 0 || batchUpdated > 0) {
    await setFeedback('success', `X 书签已同步：${summaryMsg}`, '', {
      tabId: senderTabId,
      showPageToast: true
    });
  }

  return {
    ok: true,
    inserted: batchInserted,
    updated: batchUpdated,
    skipped: batchSkipped,
    failed: batchFailed
  };
}

// ========================== 内部消息路由（Popup / Content Script） ==========================

// 单次 Service Worker 唤醒期内串行化 X 书签批次，避免并发读写同步计数器覆盖
let bookmarkSyncChain = Promise.resolve();

function enqueueXBookmarksBatch(payload, senderTabId) {
  const task = bookmarkSyncChain.then(() => handleCapturedXBookmarks(payload, senderTabId));
  bookmarkSyncChain = task.catch(() => {});
  return task;
}

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (!message || typeof message !== 'object') {
    return false;
  }

  (async () => {
    try {
      switch (message.type) {
        case 'GET_STATE': {
          const state = await getAllState();
          sendResponse({ ok: true, state });
          return;
        }

        case 'REFRESH_STATUS': {
          const status = await checkBridgeStatus();
          const state = await getAllState();
          sendResponse({ ok: true, status, state });
          return;
        }

        case 'SET_PORT': {
          const rawPort = Number.parseInt(String(message.port ?? '').trim(), 10);
          if (!Number.isInteger(rawPort) || rawPort < MIN_PORT || rawPort > MAX_PORT) {
            sendResponse({ ok: false, error: `端口号须为 ${MIN_PORT} ~ ${MAX_PORT} 之间的整数` });
            return;
          }
          // 手动保存端口后锁定：自动发现不再悄悄改动，直到用户主动「自动检测」解锁。
          await chrome.storage.local.set({ [STORAGE_KEYS.PORT]: rawPort, [STORAGE_KEYS.PORT_LOCKED]: true });
          const status = await checkBridgeStatus(rawPort);
          const state = await getAllState();
          sendResponse({ ok: true, port: rawPort, status, state });
          return;
        }

        case 'AUTO_DETECT_PORT': {
          await chrome.storage.local.set({ [STORAGE_KEYS.PORT_LOCKED]: false });
          const { port: preferredPort, token } = await getConfig();
          const discoveredPort = await discoverBridgePort({ preferredPort, token });
          const status = await checkBridgeStatus(discoveredPort || preferredPort);
          const state = await getAllState();
          sendResponse({ ok: Boolean(discoveredPort), port: discoveredPort || preferredPort, status, state });
          return;
        }

        case 'PAIR_START': {
          const result = await pairWithDesktop();
          const state = await getAllState();
          sendResponse({ ...result, state });
          return;
        }

        case 'PAIR_DISCONNECT': {
          const result = await disconnectPair();
          const state = await getAllState();
          sendResponse({ ...result, state });
          return;
        }

        case 'CLIP_ACTIVE_TAB': {
          const result = await clipActiveTab();
          const state = await getAllState();
          sendResponse({ ...result, state });
          return;
        }

        case 'RESET_SYNC_STATS': {
          const next = await updateSyncState({
            inserted: 0,
            updated: 0,
            skipped: 0,
            failed: 0,
            batchesProcessed: 0,
            message: '统计已清零，等待新的 X 书签捕获'
          });
          sendResponse({ ok: true, syncState: next });
          return;
        }

        case 'START_X_SYNC': {
          const { tabId, mode } = message;
          const status = await checkBridgeStatus();
          if (!status.bridgeOnline) {
            sendResponse({ ok: false, error: status.errorMessage || 'assetry 桌面端未启动' });
            return;
          }
          if (!status.paired) {
            sendResponse({ ok: false, error: '扩展尚未配对，请先点击「连接 assetry」' });
            return;
          }
          if (status.libraryStatus !== 'ready') {
            const reasonMap = {
              unmounted: 'assetry 尚未挂载资产库，请先在桌面端选择库文件夹',
              read_only: 'assetry 资产库当前为只读状态，无法写入',
              disconnected: 'assetry 资产库当前离线，请检查磁盘连接'
            };
            sendResponse({
              ok: false,
              error: reasonMap[status.libraryStatus] || `资产库状态不可写（${status.libraryStatus}）`
            });
            return;
          }

          const stateNow = await getAllState();
          if (stateNow.rateLimit.limited && stateNow.rateLimit.resetAt > Date.now()) {
            const leftSec = Math.ceil((stateNow.rateLimit.resetAt - Date.now()) / 1000);
            sendResponse({
              ok: false,
              error: `当前处于 X 限流冷却中，请在 ${leftSec} 秒后再启动自动滚动`
            });
            return;
          }

          const scrollResp = await chrome.tabs.sendMessage(tabId, {
            type: 'START_AUTO_SCROLL',
            mode: mode === 'full' ? 'full' : 'incremental'
          });

          if (!scrollResp || !scrollResp.ok) {
            sendResponse({
              ok: false,
              error: scrollResp?.error || '无法在当前标签页启动自动滚动，请刷新 X 书签页后重试'
            });
            return;
          }

          const nextSync = await updateSyncState({
            active: true,
            mode: mode === 'full' ? 'full' : 'incremental',
            tabId,
            inserted: 0,
            updated: 0,
            skipped: 0,
            failed: 0,
            batchesProcessed: 0,
            message: mode === 'full' ? '全量同步运行中（慢速自动滚动）…' : '快速增量同步运行中（整页命中已归档将自动早停）…'
          });
          sendResponse({ ok: true, syncState: nextSync });
          return;
        }

        case 'STOP_X_SYNC': {
          const state = await getAllState();
          const targetTabId = message.tabId || state.syncState.tabId;
          await stopTabAutoScroll(targetTabId, 'user_stopped', '已手动停止同步');
          const nextSync = await updateSyncState({
            active: false,
            message: '已手动停止自动滚动（被动拦截继续保持监听）'
          });
          sendResponse({ ok: true, syncState: nextSync });
          return;
        }

        case 'AUTO_SCROLL_STATE': {
          const p = message.payload || {};
          await updateSyncState({
            active: Boolean(p.active),
            mode: p.mode || 'incremental',
            message: p.message || (p.active ? '自动滚动中…' : '自动滚动已停止')
          });
          sendResponse({ ok: true });
          return;
        }

        case 'X_BOOKMARKS_CAPTURED': {
          const result = await enqueueXBookmarksBatch(message.payload, sender.tab?.id || null);
          sendResponse(result);
          return;
        }

        default:
          sendResponse({ ok: false, error: `未知消息类型：${String(message.type)}` });
      }
    } catch (err) {
      sendResponse({
        ok: false,
        error: err instanceof Error ? err.message : '扩展后台处理发生异常'
      });
    }
  })();

  return true; // 保持异步消息通道打开
});
