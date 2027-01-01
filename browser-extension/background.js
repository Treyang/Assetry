'use strict';
importScripts('collect.js');

// 先以无凭证 /v1/health?nonce 验明身份，再向该端口发送 Bearer Token。
const DEFAULT_PORT_START = 41627, DEFAULT_PORT_END = 41646, MIN_PORT = 1024, MAX_PORT = 65535, RATE_LIMIT_THRESHOLD = 5;
const MAX_CLIP_IMAGE_BYTES = 50 * 1024 * 1024, MAX_CLIP_VIDEO_BYTES = 200 * 1024 * 1024, MAX_SYNC_BATCH_JSON_BYTES = 3.2 * 1024 * 1024, MAX_INLINE_IMAGE_BYTES = 2.4 * 1024 * 1024;
const IMAGE_DOWNLOAD_CONCURRENCY = 3, IMAGE_FETCH_TIMEOUT_MS = 20000, CLIP_TEXT_TIMEOUT_MS = 35000, CLIP_MEDIA_TIMEOUT_MS = 135000, CONTEXT_MENU_ID = 'assetry-send-to-library', VERIFIED_PORT_TTL_MS = 60000;
const K = { PORT: 'assetry_port', TOKEN: 'assetry_token', LAST_STATUS: 'assetry_last_status', SYNC_STATE: 'assetry_sync_state', RATE_LIMIT: 'assetry_rate_limit', LAST_FEEDBACK: 'assetry_last_feedback', PORT_LOCKED: 'assetry_port_locked' };
const storage = chrome.storage.local, send = (m) => chrome.runtime.sendMessage(m).catch(() => {}), runtimeId = () => chrome.runtime?.id || '';
const toHex = (bytes) => Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join(''), isXUrl = (url) => /^https:\/\/(x|twitter)\.com\//.test(url || '');

function normalizePort(value) {
  const port = Number.parseInt(String(value ?? '').trim(), 10);
  return Number.isInteger(port) && port >= MIN_PORT && port <= MAX_PORT ? port : DEFAULT_PORT_START;
}
const detectClientName = () => `AsseTry 扩展 (${/Edg\//i.test(typeof navigator !== 'undefined' ? navigator.userAgent || '' : '') ? 'Edge' : 'Chrome'})`;
function arrayBufferToBase64(buffer) {
  const bytes = new Uint8Array(buffer); let binary = '';
  for (let i = 0; i < bytes.length; i += 0x8000) binary += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(binary);
}
function inferImageExt(mimeType, urlStr) {
  const mime = String(mimeType || '').toLowerCase().split(';')[0].trim();
  const mimeMap = { 'image/jpeg': 'jpg', 'image/jpg': 'jpg', 'image/png': 'png', 'image/webp': 'webp', 'image/gif': 'gif', 'image/bmp': 'bmp', 'image/tiff': 'tiff', 'image/heic': 'heic', 'image/heif': 'heif' };
  const supported = ['jpg', 'png', 'webp', 'gif', 'bmp', 'tiff', 'heic', 'heif'];
  const clean = (ext) => { const v = String(ext || '').toLowerCase(); const n = v === 'jpeg' ? 'jpg' : v; return supported.includes(n) ? n : ''; };
  try {
    const u = new URL(urlStr);
    return mimeMap[mime] || clean(u.searchParams.get('format')) || clean(u.pathname.match(/\.([a-z\d]{2,5})$/i)?.[1]) || 'jpg';
  } catch (_) { return mimeMap[mime] || 'jpg'; }
}
const sanitizeFilenamePart = (str, fallback = 'item') => String(str || '').replace(/[^\w\u4e00-\u9fa5-]+/g, '_').replace(/^_+|_+$/g, '').slice(0, 48) || fallback;
function inferMediaExt(kind, mimeType, urlStr) {
  if (kind === 'image') return inferImageExt(mimeType, urlStr);
  const mime = String(mimeType || '').toLowerCase().split(';')[0].trim();
  const map = { 'video/mp4': 'mp4', 'video/quicktime': 'mov', 'video/webm': 'webm', 'video/x-m4v': 'm4v' };
  if (map[mime]) return map[mime];
  try {
    const ext = new URL(urlStr).pathname.match(/\.(mp4|mov|m4v|webm)$/i)?.[1]?.toLowerCase();
    if (ext) return ext;
  } catch (_) {}
  return 'mp4';
}
const browserClipExternalID = (mediaUrl) => `web:${mediaUrl}`;
const browserClipKind = (mediaType) => mediaType === 'video' ? 'video' : 'image';

function formatTweetNote(tweet) {
  const lines = [];
  if (tweet.author_name || tweet.author_handle) lines.push(tweet.author_handle ? `${tweet.author_name || tweet.author_handle} (@${tweet.author_handle})` : tweet.author_name);
  if (tweet.text) lines.push(tweet.text);
  const q = tweet.quoted_tweet;
  if (q && (q.text || q.url)) {
    const author = q.author_handle ? `@${q.author_handle}` : q.author_name || '引用推文';
    lines.push(`--- 引用 ${author} ---${q.text ? `\n${q.text}` : ''}${q.url ? `\n${q.url}` : ''}`);
  }
  return lines.join('\n\n').trim();
}

async function runWithConcurrency(items, limit, worker) {
  const results = new Array(items.length); let cursor = 0;
  const next = async () => { while (cursor < items.length) { const i = cursor++; results[i] = await worker(items[i], i); } };
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, next));
  return results;
}

const defaultSyncState = () => ({ active: false, mode: 'incremental', tabId: null, inserted: 0, updated: 0, skipped: 0, failed: 0, batchesProcessed: 0, lastBatch: null, lastFolderName: '', lastSyncAt: 0, message: '等待打开 X 书签页或手动启动同步' });
const defaultRateLimitState = () => ({ limited: false, remaining: null, resetAt: 0, retryAfterSec: 0, reason: '' });

async function getConfig() {
  const d = await storage.get([K.PORT, K.TOKEN, K.PORT_LOCKED]);
  return { port: normalizePort(d[K.PORT]), token: typeof d[K.TOKEN] === 'string' ? d[K.TOKEN].trim() : '', portLocked: Boolean(d[K.PORT_LOCKED]) };
}
async function getAllState() {
  const s = await storage.get(Object.values(K));
  const rateLimit = { ...defaultRateLimitState(), ...(s[K.RATE_LIMIT] || {}) };
  if (rateLimit.limited && rateLimit.resetAt > 0 && Date.now() >= rateLimit.resetAt) Object.assign(rateLimit, { limited: false, reason: '' });
  const paired = Boolean(s[K.TOKEN]);
  return {
    port: normalizePort(s[K.PORT]), portLocked: Boolean(s[K.PORT_LOCKED]), paired,
    lastStatus: s[K.LAST_STATUS] || { bridgeOnline: false, paired, libraryStatus: 'unknown', checkedAt: 0, errorMessage: '' },
    syncState: { ...defaultSyncState(), ...(s[K.SYNC_STATE] || {}) }, rateLimit, lastFeedback: s[K.LAST_FEEDBACK] || null
  };
}
async function updateSyncState(patch) {
  const next = { ...defaultSyncState(), ...((await storage.get(K.SYNC_STATE))[K.SYNC_STATE] || {}), ...patch };
  await storage.set({ [K.SYNC_STATE]: next }); send({ type: 'STATE_UPDATED', payload: { syncState: next } }); return next;
}
async function setRateLimitState(nextRateLimit) {
  const rateLimit = { ...defaultRateLimitState(), ...nextRateLimit };
  await storage.set({ [K.RATE_LIMIT]: rateLimit }); send({ type: 'STATE_UPDATED', payload: { rateLimit } }); return rateLimit;
}
async function setFeedback(level, text, detail = '', options = {}) {
  const feedback = { level, text, detail, at: Date.now(), tabId: options.tabId };
  await storage.set({ [K.LAST_FEEDBACK]: feedback }); send({ type: 'STATE_UPDATED', payload: { lastFeedback: feedback } });
  try {
    await chrome.action.setTitle({ title: `AsseTry：${text}` });
    const [color, badge] = { error: ['#DC2626', '!'], warn: ['#D97706', '限'], success: ['#0D9384', '✓'] }[level] || ['', ''];
    if (color) await chrome.action.setBadgeBackgroundColor({ color });
    await chrome.action.setBadgeText({ text: badge });
  } catch (_) {}
  if (options.tabId && options.showPageToast) chrome.tabs.sendMessage(options.tabId, { type: 'SHOW_PAGE_TOAST', level, text }).catch(() => {});
  if (options.openPopupOnError && ['error', 'warn'].includes(level)) { try { if (typeof chrome.action.openPopup === 'function') await chrome.action.openPopup(); } catch (_) {} }
  return feedback;
}

function describeBridgeError(httpStatus, body, port, context = 'request') {
  const code = String(body?.code || body?.error_code || '').toLowerCase();
  const serverMsg = String(body?.message || body?.error || '').trim();
  const messages = {
    0: `无法连接 AsseTry 桌面端（127.0.0.1:${port}），请确认桌面端已启动且端口一致`,
    401: '配对令牌已失效或被撤销，请在扩展弹窗点击「连接 AsseTry」重新配对',
    403: context === 'pair' ? '桌面端已拒绝配对，或 60 秒内未完成确认' : serverMsg || '无权访问本地桥接服务，请重新配对扩展',
    409: 'AsseTry 当前尚未挂载资产库，请先在桌面端打开或选择库文件夹',
    413: '提交内容超过本地桥接大小限制（单批 JSON ≤ 4MB，单图 ≤ 50MB）',
    423: 'AsseTry 资产库当前处于只读状态，无法写入新条目',
    429: serverMsg || '本地请求过于频繁，请稍候再试',
    503: 'AsseTry 资产库当前离线或不可用，请检查外接磁盘或库目录状态'
  };
  if (['library_unmounted', 'unmounted'].includes(code)) return messages[409];
  if (['library_read_only', 'read_only'].includes(code)) return messages[423];
  if (['library_disconnected', 'disconnected'].includes(code)) return messages[503];
  return messages[httpStatus] || (serverMsg ? `操作失败（HTTP ${httpStatus}）：${serverMsg}` : `本地桥接返回异常状态（HTTP ${httpStatus}）`);
}

async function fetchWithTimeout(url, options, timeoutMs) {
  const c = new AbortController(); const t = setTimeout(() => c.abort(), timeoutMs);
  try { return await fetch(url, { ...options, signal: c.signal }); } finally { clearTimeout(t); }
}
async function parseJsonResponse(resp) {
  if ((resp.headers.get('content-type') || '').includes('application/json')) return resp.json().catch(() => null);
  const text = await resp.text().catch(() => '');
  try { return text ? JSON.parse(text) : null; } catch (_) { return text ? { message: text } : null; }
}

const verifiedBridgePorts = new Map();
const invalidateVerifiedPort = (port) => verifiedBridgePorts.delete(port);
function isPortVerifiedForToken(port, token) {
  const e = token && verifiedBridgePorts.get(port);
  if (!e) return false;
  if (e.token !== token || Date.now() - e.verifiedAt > VERIFIED_PORT_TTL_MS) { verifiedBridgePorts.delete(port); return false; }
  return true;
}
const markPortVerified = (port, token) => { if (port && token) verifiedBridgePorts.set(port, { token, verifiedAt: Date.now() }); };
const sha256Hex = async (text) => toHex(new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(String(text)))));
const generateHealthNonce = () => { const b = new Uint8Array(16); crypto.getRandomValues(b); return toHex(b); };

async function probeHealth(port, timeoutMs, { token = '', extensionId = '' } = {}) {
  const canChallenge = Boolean(token && extensionId && crypto?.subtle);
  const nonce = canChallenge ? generateHealthNonce() : '';
  try {
    const query = new URLSearchParams();
    if (nonce) query.set('nonce', nonce);
    if (extensionId) query.set('extension_id', extensionId);
    const suffix = query.size ? `?${query}` : '';
    const resp = await fetchWithTimeout(`http://127.0.0.1:${port}/v1/health${suffix}`, {}, timeoutMs);
    if (!resp.ok) return { port, ok: false, verified: false };
    const data = await resp.json().catch(() => null);
    const ok = Boolean(data && data.app === 'assetry' && data.protocol === 'v1');
    let verified = false;
    if (ok && canChallenge && typeof data.auth_proof === 'string' && data.auth_proof) {
      const expected = await sha256Hex(`assetry-health-v1:${await sha256Hex(token)}:${extensionId}:${nonce}`);
      verified = data.auth_proof.toLowerCase() === expected.toLowerCase();
      if (verified) markPortVerified(port, token);
    }
    return { port, ok, verified, data };
  } catch (_) { return { port, ok: false, verified: false }; }
}
async function probeLibraryStatus(port, token, timeoutMs) {
  try {
    const resp = await fetchWithTimeout(`http://127.0.0.1:${port}/v1/status`, { headers: { Authorization: `Bearer ${token}` } }, timeoutMs);
    const data = await resp.json().catch(() => null);
    return { port, httpOk: resp.ok, libraryReady: resp.ok && String(data?.library_status || '').toLowerCase() === 'ready' };
  } catch (_) { return { port, httpOk: false, libraryReady: false }; }
}

// 有 token 时只采信通过 auth_proof 的候选；多实例按 ready > 已验证在线择优。
async function discoverBridgePortDetailed({ preferredPort = null, token = '' } = {}) {
  const preferred = preferredPort ? normalizePort(preferredPort) : null;
  const opts = { token, extensionId: runtimeId() };
  const prefProbe = preferred ? await probeHealth(preferred, 800, opts) : null;
  if (prefProbe?.ok) {
    if (!token) return { port: preferred, verified: false };
    if (prefProbe.verified && (await probeLibraryStatus(preferred, token, 800)).libraryReady) return { port: preferred, verified: true };
  }
  const candidates = Array.from({ length: DEFAULT_PORT_END - DEFAULT_PORT_START + 1 }, (_, i) => DEFAULT_PORT_START + i).filter((p) => p !== preferred);
  const okProbes = [...(prefProbe ? [prefProbe] : []), ...(await Promise.all(candidates.map((p) => probeHealth(p, 600, opts))))].filter((r) => r.ok);
  if (!okProbes.length) return { port: null, verified: false };
  let chosen = okProbes[0].port, chosenVerified = false;
  if (token) {
    const verified = okProbes.filter((r) => r.verified);
    if (!verified.length) return { port: null, verified: false };
    chosenVerified = true; chosen = verified[0].port;
    if (verified.length > 1) {
      const statuses = await Promise.all(verified.map((r) => probeLibraryStatus(r.port, token, 800)));
      chosen = (statuses.find((r) => r.libraryReady) || statuses.find((r) => r.httpOk) || statuses[0]).port;
    }
  }
  await storage.set({ [K.PORT]: chosen }); send({ type: 'STATE_UPDATED', payload: { port: chosen } });
  return { port: chosen, verified: chosenVerified };
}
const discoverBridgePort = async (options = {}) => (await discoverBridgePortDetailed(options)).port;

const ASSETRY_KNOWN_ERROR_CODES = new Set([
  'forbidden_client', 'forbidden_host', 'forbidden_origin', 'unauthorized', 'rate_limited', 'pair_pending', 'pair_rejected',
  'library_unmounted', 'unmounted', 'library_read_only', 'read_only', 'library_disconnected', 'disconnected', 'invalid_request',
  'invalid_parameter', 'invalid_body', 'payload_too_large', 'image_url_rejected', 'image_too_large', 'image_not_supported',
  'image_download_failed', 'image_bytes_required', 'main_thread_timeout', 'main_thread_unavailable', 'bridge_stopped',
  'storage_write_timeout', 'request_canceled', 'internal_error', 'not_paired', 'unverified_bridge'
]);

async function bridgeFetch(path, options = {}) {
  const { method = 'GET', body, headers = {}, requireAuth = true, timeoutMs = 15000, portOverride = null, context = 'request', _autoDiscoverAttempted = false } = options;
  const config = await getConfig();
  const port = portOverride ? normalizePort(portOverride) : config.port, { token } = config;
  if (requireAuth && !token) return { ok: false, status: 401, code: 'not_paired', error: '扩展尚未与 AsseTry 配对，请先点击「连接 AsseTry」' };
  if (requireAuth && !isPortVerifiedForToken(port, token)) {
    const pre = await probeHealth(port, 1200, { token, extensionId: runtimeId() });
    if (!pre.verified) {
      if (!_autoDiscoverAttempted && !config.portLocked) {
        const found = await discoverBridgePortDetailed({ preferredPort: port, token });
        if (found.port && found.verified) return bridgeFetch(path, { ...options, portOverride: found.port, _autoDiscoverAttempted: true });
      }
      return { ok: false, status: pre.ok ? 401 : 0, code: pre.ok ? 'unverified_bridge' : 'unreachable', error: pre.ok ? '未能验证桌面端身份，配对令牌可能已失效或该端口非已配对的 AsseTry，请在弹窗重新配对' : describeBridgeError(0, null, port, context) };
    }
  }
  const finalHeaders = { ...headers, ...(requireAuth ? { Authorization: `Bearer ${token}` } : {}) };
  let finalBody = body;
  if (body !== undefined && !(body instanceof FormData) && typeof body !== 'string') { finalHeaders['Content-Type'] = 'application/json'; finalBody = JSON.stringify(body); }
  let result;
  try {
    const resp = await fetchWithTimeout(`http://127.0.0.1:${port}${path}`, { method, headers: finalHeaders, body: finalBody }, timeoutMs);
    const data = await parseJsonResponse(resp);
    if (!resp.ok) {
      if ([401, 403].includes(resp.status)) invalidateVerifiedPort(port);
      result = { ok: false, status: resp.status, code: String(data?.code || data?.error_code || ''), error: describeBridgeError(resp.status, data, port, context), data, retryAfter: resp.headers.get('retry-after') };
    } else result = { ok: true, status: resp.status, data };
  } catch (err) {
    invalidateVerifiedPort(port);
    const isTimeout = err?.name === 'AbortError';
    result = { ok: false, status: 0, code: isTimeout ? 'timeout' : 'unreachable', error: isTimeout ? (context === 'pair' ? '配对等待超时（60 秒内未收到桌面端确认）' : `连接 AsseTry 桌面端超时（127.0.0.1:${port}）`) : describeBridgeError(0, null, port, context) };
  }
  // 剪藏请求已经发出，连接中断时桌面端可能已经提交。仅允许发送前自动发现。
  if (path === '/v1/items/clip' && method === 'POST') return result;
  const isHealth = path === '/v1/health';
  const healthWrong = isHealth && (!result.ok || result.data?.app !== 'assetry' || result.data?.protocol !== 'v1');
  let nonHealthWrong = false;
  if (!isHealth && !result.ok && result.status > 0 && !ASSETRY_KNOWN_ERROR_CODES.has(result.code.toLowerCase()) && !(await probeHealth(port, 500)).ok) {
    invalidateVerifiedPort(port); nonHealthWrong = true;
  }
  if (!_autoDiscoverAttempted && !config.portLocked && (result.status === 0 || healthWrong || nonHealthWrong)) {
    const found = await discoverBridgePortDetailed({ preferredPort: port, token });
    if (found.port && found.port !== port && (!requireAuth || found.verified)) return bridgeFetch(path, { ...options, portOverride: found.port, _autoDiscoverAttempted: true });
  }
  return result;
}

async function saveBridgeStatus(status) { await storage.set({ [K.LAST_STATUS]: status }); send({ type: 'STATE_UPDATED', payload: { lastStatus: status } }); return status; }
async function checkBridgeStatus(portOverride = null) {
  const config = await getConfig(), initialPort = portOverride ? normalizePort(portOverride) : config.port, paired = Boolean(config.token);
  const opts = { requireAuth: false, timeoutMs: 4000, context: 'health', portOverride: portOverride ? initialPort : null };
  const health = await bridgeFetch('/v1/health', opts), activePort = portOverride ? initialPort : (await getConfig()).port;
  if (!health.ok || health.data?.app !== 'assetry' || health.data?.protocol !== 'v1') return saveBridgeStatus({ bridgeOnline: false, paired, libraryStatus: 'offline_app', checkedAt: Date.now(), errorMessage: health.ok ? `127.0.0.1:${activePort} 响应的服务不是 assetry v1` : health.error });
  if (!paired) return saveBridgeStatus({ bridgeOnline: true, paired: false, libraryStatus: 'unpaired', checkedAt: Date.now(), errorMessage: '' });
  const lib = await bridgeFetch('/v1/status', { requireAuth: true, timeoutMs: 5000, context: 'status', portOverride: opts.portOverride });
  if (!lib.ok) { const inv = [401, 403].includes(lib.status); return saveBridgeStatus({ bridgeOnline: lib.status !== 0, paired: !inv, libraryStatus: lib.status === 0 ? 'offline_app' : inv ? 'token_invalid' : 'error', checkedAt: Date.now(), errorMessage: lib.error }); }
  return saveBridgeStatus({ bridgeOnline: true, paired: true, libraryStatus: String(lib.data?.library_status || lib.data?.status || 'ready').toLowerCase(), libraryName: typeof lib.data?.library_name === 'string' ? lib.data.library_name : '', contentClip: lib.data?.content_clip === true, platforms: Array.isArray(lib.data?.platforms) ? lib.data.platforms : [], checkedAt: Date.now(), errorMessage: '' });
}
async function pairWithDesktop() {
  const { port } = await getConfig(), health = await bridgeFetch('/v1/health', { requireAuth: false, timeoutMs: 4000, context: 'health' });
  if (!health.ok || health.data?.app !== 'assetry' || health.data?.protocol !== 'v1') { const msg = health.ok ? `端口 ${port} 上的服务不是 AsseTry，请确认端口号是否正确` : health.error; await setFeedback('error', msg); return { ok: false, error: msg }; }
  const resp = await bridgeFetch('/v1/pair', { method: 'POST', requireAuth: false, timeoutMs: 65000, context: 'pair', body: { client_name: detectClientName(), extension_id: runtimeId() } });
  if (!resp.ok) { await setFeedback('error', resp.error); return { ok: false, error: resp.error }; }
  const token = String(resp.data?.token || resp.data?.access_token || '').trim();
  if (!token) { const msg = '桌面端未返回有效配对令牌，请重试'; await setFeedback('error', msg); return { ok: false, error: msg }; }
  await storage.set({ [K.TOKEN]: token }); const status = await checkBridgeStatus(); if (!status.paired) {
    const error = status.errorMessage || '配对后连接验证失败，请重新加载扩展';
    await setFeedback('error', error);
    return { ok: false, error, status };
  }
  await setFeedback('success', '已成功连接 AsseTry 桌面端');
  return { ok: true, status };
}
async function disconnectPair() { await storage.remove(K.TOKEN); const status = await checkBridgeStatus(); await setFeedback('info', '已清除本地配对令牌，可随时重新连接'); return { ok: true, status }; }

async function fetchImageBlobSafe(imageUrl, fallbackUrl = '', maxBytes = MAX_CLIP_IMAGE_BYTES) {
  for (const url of [...new Set([imageUrl, fallbackUrl].filter(Boolean))]) {
    try {
      if (!publicSitePattern(url)) continue;
      const resp = await fetch(url, { credentials: 'omit', redirect: 'error', signal: AbortSignal.timeout(IMAGE_FETCH_TIMEOUT_MS) });
      if (!resp.ok) continue;
      const size = Number.parseInt(resp.headers.get('content-length') || '0', 10);
      if (size > maxBytes) return { ok: false, tooLarge: true, size, url };
      const buffer = await resp.arrayBuffer();
      if (!buffer.byteLength) continue;
      if (buffer.byteLength > maxBytes) return { ok: false, tooLarge: true, size: buffer.byteLength, url };
      return { ok: true, buffer, size: buffer.byteLength, url, mimeType: (resp.headers.get('content-type') || 'image/jpeg').split(';')[0].trim() };
    } catch (_) {}
  }
  return { ok: false, tooLarge: false, size: 0, url: imageUrl };
}

function hasStaticHostPermission(rawUrl) {
  const pattern = publicSitePattern(rawUrl);
  if (!pattern) return false;
  const hosts = chrome.runtime?.getManifest?.().host_permissions;
  return Array.isArray(hosts) && hosts.includes(pattern);
}

async function clipToAssetry(payload, options = {}) {
  const { kind, destination = 'asset', tags = [] } = payload; let body, timeoutMs = CLIP_TEXT_TIMEOUT_MS;
  if (kind === 'video' && destination === 'collection') {
    const pageUrl = isHttpUrl(payload.sourceUrl) ? payload.sourceUrl : (isHttpUrl(payload.mediaUrl) ? payload.mediaUrl : '');
    if (!pageUrl) {
      const msg = '未找到可跳转的视频网页原链接，无法收藏';
      if (!options.quiet) await setFeedback('error', msg, '', { ...options, openPopupOnError: true });
      return { ok: false, error: msg };
    }
    const posterUrl = isHttpUrl(payload.posterUrl) && publicSitePattern(payload.posterUrl) ? payload.posterUrl : '';
    body = { kind: 'link', url: pageUrl, source_url: pageUrl, title: payload.title || '视频收藏', note: payload.note || '', poster_url: posterUrl, media_type: 'video', destination, tags };
    const resp = await bridgeFetch('/v1/items/clip', { method: 'POST', body, timeoutMs, context: 'clip' });
    if (!resp.ok) { if (!options.quiet) await setFeedback('error', resp.error, '', { ...options, openPopupOnError: true }); return { ok: false, error: resp.error }; }
    const message = '已收藏视频封面与网页链接到 AsseTry 收藏夹';
    if (!options.quiet) await setFeedback('success', message, payload.title || pageUrl, options);
    return { ok: true, data: resp.data, message };
  }
  if ((kind === 'image' || kind === 'video') && payload.mediaUrl) {
    if (!isHttpUrl(payload.mediaUrl)) {
      const msg = '这个媒体使用浏览器临时地址或流媒体分片，暂时无法直接收容；请使用平台收藏同步';
      if (!options.quiet) await setFeedback('warn', msg, '', { ...options, openPopupOnError: true }); return { ok: false, error: msg };
    }
    const maxBytes = kind === 'video' ? MAX_CLIP_VIDEO_BYTES : MAX_CLIP_IMAGE_BYTES;
    const pattern = publicSitePattern(payload.mediaUrl);
    if (!pattern) return { ok: false, error: '无法收集本机、内网或含凭据的媒体地址' };
    // 仅对静态 host_permissions 站点在扩展后台直取字节；可选权限站点交桌面端安全代下载，避免 Chromium/ego lite 在 SW 触发 CORS 错误。
    const canFetchInExtension = hasStaticHostPermission(payload.mediaUrl) && await chrome.permissions.contains({ origins: [pattern] });
    const dl = canFetchInExtension ? await fetchImageBlobSafe(payload.mediaUrl, '', maxBytes) : { ok: false };
    timeoutMs = CLIP_MEDIA_TIMEOUT_MS;
    if (dl.tooLarge) { const msg = `${kind === 'video' ? '视频超过 200MB' : '图片超过 50MB'}上限，已跳过收容`; if (!options.quiet) await setFeedback('error', msg, '', { ...options, openPopupOnError: true }); return { ok: false, error: msg }; }
    const externalID = browserClipExternalID(payload.mediaUrl);
    if (dl.ok) {
      const ext = inferMediaExt(kind, dl.mimeType, dl.url), filename = `${sanitizeFilenamePart(payload.title || `web-${kind}`, `web-${kind}`)}.${ext}`;
      body = new FormData(); body.append('kind', kind); body.append('file', new Blob([dl.buffer], { type: dl.mimeType }), filename); body.append('name', filename); body.append('url', payload.mediaUrl); body.append('external_id', externalID);
      for (const [k, v] of [['source_url', payload.sourceUrl], ['title', payload.title], ['note', payload.note]]) if (v) body.append(k, v);
    } else body = { kind, url: payload.mediaUrl, source_url: payload.sourceUrl || '', title: payload.title || '', note: payload.note || '', external_id: externalID };
  } else if (kind === 'note') {
    body = { kind: 'note', title: payload.title || '网页摘录', body: payload.body || '', note: payload.note || '', url: payload.sourceUrl || '', source_url: payload.sourceUrl || '' };
  } else return { ok: false, error: '未找到可收集的内容，未创建链接卡' };
  if (body instanceof FormData) {
    body.append('destination', destination);
    for (const tag of tags) body.append('tags', tag);
  } else Object.assign(body, { destination, tags });
  const resp = await bridgeFetch('/v1/items/clip', { method: 'POST', body, timeoutMs, context: 'clip' });
  if (!resp.ok) { if (!options.quiet) await setFeedback('error', resp.error, '', { ...options, openPopupOnError: true }); return { ok: false, error: resp.error }; }
  const message = `已发送${{ image: '图片', video: '视频', note: '文本片段', link: '链接' }[kind] || '内容'}到 AsseTry 全部`;
  if (!options.quiet) await setFeedback('success', message, payload.title || payload.mediaUrl || payload.url || '', options);
  return { ok: true, data: resp.data, message };
}

async function clipActiveTab(tab) {
  if (!tab?.url) [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
  return collectFromTab(tab);
}

async function requestMediaSiteAccess(mediaUrl) {
  const pattern = publicSitePattern(mediaUrl);
  if (!pattern || typeof chrome.permissions?.request !== 'function') return false;
  try {
    return await chrome.permissions.request({ origins: [pattern] });
  } catch (_) { return false; }
}

let contextMenuChain = Promise.resolve();
function registerContextMenus() {
  const task = contextMenuChain.then(() => new Promise((resolve) => {
    chrome.contextMenus.removeAll(() => {
      void chrome.runtime?.lastError;
      chrome.contextMenus.create({ id: CONTEXT_MENU_ID, title: '发送到 AsseTry', contexts: ['link', 'image', 'video', 'selection', 'page'] }, () => {
        void chrome.runtime?.lastError;
        resolve();
      });
    });
  }));
  contextMenuChain = task.catch(() => {});
  return task;
}
chrome.runtime.onInstalled.addListener(registerContextMenus);
chrome.runtime.onStartup.addListener(registerContextMenus);
chrome.contextMenus.onClicked.addListener((info, tab) => {
  if (info.menuItemId !== CONTEXT_MENU_ID) return;
  return (async () => {
    const pageUrl = info.pageUrl || tab?.url || '', opts = { tabId: tab?.id, showPageToast: isXUrl(pageUrl) };
    if (info.linkUrl && !info.selectionText?.trim()) return collectFromTab(tab, info.linkUrl);
    const mediaType = browserClipKind(info.mediaType);
    if ((info.mediaType === 'image' || info.mediaType === 'video') && info.srcUrl) {
      if (!publicSitePattern(info.srcUrl)) throw new Error('无法收集临时地址、本机或内网的媒体');
      if (!await requestMediaSiteAccess(info.srcUrl)) throw new Error('未获媒体网站授权，已取消收集');
      return saveContent([{ kind: mediaType, mediaUrl: info.srcUrl, sourceUrl: pageUrl, title: tab?.title || '网页媒体' }], 'asset', [], opts);
    }
    if (info.selectionText?.trim()) return saveContent([{ kind: 'note', title: tab?.title || '网页摘录', body: info.selectionText.trim(), sourceUrl: pageUrl }], 'asset', [], opts);
    return collectFromTab(tab);
  })().catch(async (err) => {
    await setFeedback('error', err instanceof Error ? err.message : '收容过程发生异常', '', { tabId: tab?.id, openPopupOnError: true });
  });
});
chrome.commands.onCommand.addListener((cmd, tab) => { if (cmd === 'clip-current-page') clipActiveTab(tab); });

const buildXSyncTags = (folderName) => { const f = String(folderName || '').trim(); return ['x-bookmark', ...(f ? [`x/${f}`] : [])]; };
const buildTweetBase = (t, folderName, tags, name, externalId = t.tweet_id) => ({
  external_source: 'x_bookmark', external_id: externalId, tweet_id: t.tweet_id,
  name: name || `X-${sanitizeFilenamePart(t.author_handle || 'x', 'x')}-${t.tweet_id}`,
  text: t.text || '', note: formatTweetNote(t), url: t.url, author_handle: t.author_handle || '', author_name: t.author_name || '',
  created_at: t.created_at || '', created_at_ms: t.created_at_ms || 0, quoted_tweet: t.quoted_tweet || null, folder_name: folderName || '', tags
});
function buildMixedMediaFields(videos) {
  const list = Array.isArray(videos) ? videos.filter((v) => v && ['video', 'animated_gif'].includes(v.type)) : [];
  if (!list.length) return {};
  return {
    media_type: list[0].type, poster_url: list[0].poster_url || list[0].fallback_poster_url || '', video_url: list[0].video_url || '',
    media_items: list.map((v) => ({ type: v.type, poster_url: v.poster_url || v.fallback_poster_url || '', video_url: v.video_url || '', duration_ms: v.duration_ms || 0, width: v.width || 0, height: v.height || 0 }))
  };
}
async function preparePhotoCardPayload(tweet, photo, index, totalPhotos, folderName, tags, videos) {
  let dl = await fetchImageBlobSafe(photo.url, photo.fallback_url, MAX_CLIP_IMAGE_BYTES);
  if (dl.ok && dl.size > MAX_INLINE_IMAGE_BYTES && photo.fallback_url && photo.fallback_url !== dl.url) {
    const smaller = await fetchImageBlobSafe(photo.fallback_url, '', MAX_INLINE_IMAGE_BYTES);
    if (smaller.ok) dl = smaller;
  }
  const ext = inferImageExt(dl.ok ? dl.mimeType : '', photo.url || photo.fallback_url);
  const filename = `X-${sanitizeFilenamePart(tweet.author_handle || 'x', 'x')}-${tweet.tweet_id}-${index + 1}.${ext}`;
  const image = { url: photo.url || photo.fallback_url, fallback_url: photo.fallback_url || '', mime_type: dl.ok ? dl.mimeType : `image/${ext === 'jpg' ? 'jpeg' : ext}`, filename, size: dl.ok ? dl.size : 0, width: photo.width || 0, height: photo.height || 0, alt_text: photo.alt_text || '' };
  if (dl.ok && dl.size <= MAX_INLINE_IMAGE_BYTES) image.data_base64 = arrayBufferToBase64(dl.buffer);
  else if (dl.ok) image.inline_omitted = true;
  return { ...buildTweetBase(tweet, folderName, tags, filename, `${tweet.tweet_id}#${index}`), kind: 'image', media_index: index, media_total: totalPhotos, image, ...buildMixedMediaFields(videos) };
}
async function expandTweetsIntoSyncItems(tweets, folderName) {
  const photoTasks = [], otherItems = [];
  for (const tweet of tweets) {
    const folder = tweet.folder_name || folderName || '', tags = buildXSyncTags(folder), media = Array.isArray(tweet.media) ? tweet.media : [];
    const photos = media.filter((m) => m?.type === 'photo'), videos = media.filter((m) => m && ['video', 'animated_gif'].includes(m.type));
    if (photos.length) photos.forEach((photo, index) => photoTasks.push({ tweet, photo, index, totalPhotos: photos.length, folder, tags, videos: index === 0 ? videos : null }));
    else otherItems.push({ ...buildTweetBase(tweet, folder, tags, null, videos.length ? `${tweet.tweet_id}#0` : tweet.tweet_id), kind: videos.length ? 'link' : 'note', ...buildMixedMediaFields(videos) });
  }
  const photoItems = await runWithConcurrency(photoTasks, IMAGE_DOWNLOAD_CONCURRENCY, (t) => preparePhotoCardPayload(t.tweet, t.photo, t.index, t.totalPhotos, t.folder, t.tags, t.videos));
  return [...photoItems, ...otherItems];
}
function splitItemsByJsonBudget(items, maxBytes) {
  const chunks = []; let current = [], currentBytes = 512;
  const byteLen = (it) => new TextEncoder().encode(JSON.stringify(it)).length + 16;
  for (const item of items) {
    let candidate = item, itemBytes = byteLen(candidate);
    if (itemBytes + 512 > maxBytes && candidate?.image?.data_base64) {
      const image = { ...candidate.image, inline_omitted: true }; delete image.data_base64;
      candidate = { ...candidate, image }; itemBytes = byteLen(candidate);
    }
    if (current.length && currentBytes + itemBytes > maxBytes) { chunks.push(current); current = []; currentBytes = 512; }
    current.push(candidate); currentBytes += itemBytes;
  }
  if (current.length) chunks.push(current);
  return chunks;
}

const stopTabAutoScroll = async (tabId, reason, message) => { if (tabId) chrome.tabs.sendMessage(tabId, { type: 'STOP_AUTO_SCROLL', reason, message }).catch(() => {}); };
async function stopXSyncOnError(tabId, message, level = 'error', patch = {}) {
  await stopTabAutoScroll(tabId, level, message); await updateSyncState({ active: false, message, ...patch });
  await setFeedback(level, message, '', { tabId, showPageToast: true }); return { ok: false, error: message };
}

async function handleCapturedXBookmarks(payload, senderTabId) {
  const tweets = Array.isArray(payload?.tweets) ? payload.tweets : [], folderName = String(payload?.folderName || '').trim();
  const httpStatus = Number(payload?.httpStatus || 0), limit = payload?.rateLimit || {};
  const remaining = typeof limit.remaining === 'number' ? limit.remaining : null;
  const resetSec = typeof limit.reset === 'number' ? limit.reset : null, retryAfterSec = typeof limit.retryAfter === 'number' ? limit.retryAfter : null;
  if (httpStatus === 429 || (remaining !== null && remaining <= RATE_LIMIT_THRESHOLD)) {
    const now = Date.now();
    const resetAt = resetSec && resetSec * 1000 > now ? resetSec * 1000 : retryAfterSec > 0 ? now + retryAfterSec * 1000 : now + 15 * 60 * 1000;
    const waitSec = Math.max(1, Math.ceil((resetAt - now) / 1000));
    const reason = httpStatus === 429 ? `X 接口返回 429 限流，已暂停自动滚动（约 ${waitSec} 秒后恢复）` : `X 剩余请求配额过低（剩余 ${remaining} 次），已暂停自动滚动保护账号`;
    await setRateLimitState({ limited: true, remaining, resetAt, retryAfterSec: waitSec, reason });
    await stopTabAutoScroll(senderTabId, 'rate_limited', reason); await updateSyncState({ active: false, message: reason });
    await setFeedback('warn', reason, '', { tabId: senderTabId, showPageToast: true });
    if (httpStatus === 429 || !tweets.length) return { ok: false, rateLimited: true };
  } else if (remaining !== null && remaining > RATE_LIMIT_THRESHOLD) {
    await setRateLimitState({ limited: false, remaining, resetAt: resetSec ? resetSec * 1000 : 0, retryAfterSec: 0, reason: '' });
  }
  if (!tweets.length) return { ok: true, empty: true };
  if (!(await getConfig()).token) return stopXSyncOnError(senderTabId, `已拦截 ${tweets.length} 条 X 书签，请先点击扩展图标「连接 AsseTry」`, 'warn', { lastFolderName: folderName });
  const checkResp = await bridgeFetch('/v1/x/bookmarks/check', { method: 'POST', body: { tweet_ids: tweets.map((t) => t.tweet_id) }, timeoutMs: 15000, context: 'x_check' });
  if (!checkResp.ok) return stopXSyncOnError(senderTabId, checkResp.error);
  const existingIds = new Set(Array.isArray(checkResp.data?.existing_ids) ? checkResp.data.existing_ids.map(String) : []);
  const newTweets = tweets.filter((t) => !existingIds.has(String(t.tweet_id))), existingCount = tweets.length - newTweets.length;
  const prevState = (await getAllState()).syncState, activeMode = payload?.autoScrollMode || (prevState.active ? prevState.mode : null);
  if (!newTweets.length) {
    const earlyStop = activeMode === 'incremental';
    const message = earlyStop ? '同步完成：本页书签均已归档，已自动早停' : `本页 ${existingCount} 条书签均已存在，继续检查后续记录`;
    if (earlyStop) await stopTabAutoScroll(senderTabId, 'all_existing', message);
    await updateSyncState({ active: earlyStop ? false : prevState.active, lastBatch: { inserted: 0, updated: 0, skipped: existingCount, failed: 0 }, skipped: prevState.skipped + existingCount, batchesProcessed: prevState.batchesProcessed + 1, lastFolderName: folderName || prevState.lastFolderName, lastSyncAt: Date.now(), message });
    if (earlyStop) await setFeedback('success', message, '', { tabId: senderTabId, showPageToast: true });
    return { ok: true, allExisting: true };
  }
  const batches = splitItemsByJsonBudget(await expandTweetsIntoSyncItems(newTweets, folderName), MAX_SYNC_BATCH_JSON_BYTES);
  const totals = { inserted: 0, updated: 0, skipped: existingCount, failed: 0 };
  for (const items of batches) {
    const resp = await bridgeFetch('/v1/x/bookmarks/sync', { method: 'POST', timeoutMs: 60000, context: 'x_sync', body: { source: 'x_bookmark', folder_name: folderName, tags: buildXSyncTags(folderName), items } });
    if (!resp.ok) return stopXSyncOnError(senderTabId, resp.error);
    for (const k of Object.keys(totals)) totals[k] += Number(resp.data?.[k] || 0);
  }
  const state = (await getAllState()).syncState;
  const message = `本批新增 ${totals.inserted}、更新 ${totals.updated}、跳过 ${totals.skipped}${totals.failed ? `、失败 ${totals.failed}` : ''}${folderName ? `（文件夹：${folderName}）` : ''}`;
  const patch = { lastBatch: totals, lastFolderName: folderName || state.lastFolderName, lastSyncAt: Date.now(), message, batchesProcessed: state.batchesProcessed + 1 };
  for (const k of Object.keys(totals)) patch[k] = state[k] + totals[k];
  await updateSyncState(patch);
  if (totals.inserted > 0 || totals.updated > 0) await setFeedback('success', `X 书签已同步：${message}`, '', { tabId: senderTabId, showPageToast: true });
  return { ok: true, ...totals };
}

const withState = async (result) => ({ ...result, state: await getAllState() });
async function startXSync({ tabId, mode }) {
  const status = await checkBridgeStatus(), reasons = { unmounted: 'AsseTry 尚未挂载资产库，请先在桌面端选择库文件夹', read_only: 'AsseTry 资产库当前为只读状态，无法写入', disconnected: 'AsseTry 资产库当前离线，请检查磁盘连接' };
  let error = !status.bridgeOnline ? (status.errorMessage || 'AsseTry 桌面端未启动') : !status.paired ? '扩展尚未配对，请先点击「连接 AsseTry」' : status.libraryStatus !== 'ready' ? (reasons[status.libraryStatus] || `资产库状态不可写（${status.libraryStatus}）`) : '';
  const state = await getAllState();
  if (!error && state.rateLimit.limited && state.rateLimit.resetAt > Date.now()) error = `当前处于 X 限流冷却中，请在 ${Math.ceil((state.rateLimit.resetAt - Date.now()) / 1000)} 秒后再启动自动滚动`;
  if (error) return { ok: false, error };
  const syncMode = mode === 'full' ? 'full' : 'incremental';
  const scroll = await chrome.tabs.sendMessage(tabId, { type: 'START_AUTO_SCROLL', mode: syncMode });
  if (!scroll?.ok) return { ok: false, error: scroll?.error || '无法在当前标签页启动自动滚动，请刷新 X 书签页后重试' };
  const syncState = await updateSyncState({ active: true, mode: syncMode, tabId, inserted: 0, updated: 0, skipped: 0, failed: 0, batchesProcessed: 0, lastBatch: null, message: syncMode === 'full' ? '全量同步运行中（慢速自动滚动）…' : '快速增量同步运行中（整页命中已归档将自动早停）…' });
  return { ok: true, syncState };
}

let bookmarkSyncChain = Promise.resolve();
function enqueueXBookmarksBatch(payload, senderTabId) {
  const task = bookmarkSyncChain.then(() => handleCapturedXBookmarks(payload, senderTabId));
  bookmarkSyncChain = task.catch(() => {}); return task;
}

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (!message || typeof message !== 'object') return false;
  (async () => {
    try {
      switch (message.type) {
        case 'GET_STATE': return sendResponse({ ok: true, state: await getAllState() });
        case 'REFRESH_STATUS': return sendResponse({ ok: true, status: await checkBridgeStatus(), state: await getAllState() });
        case 'SET_PORT': {
          const port = Number.parseInt(String(message.port ?? '').trim(), 10);
          if (!Number.isInteger(port) || port < MIN_PORT || port > MAX_PORT) return sendResponse({ ok: false, error: `端口号须为 ${MIN_PORT} ~ ${MAX_PORT} 之间的整数` });
          await storage.set({ [K.PORT]: port, [K.PORT_LOCKED]: true });
          return sendResponse({ ok: true, port, status: await checkBridgeStatus(port), state: await getAllState() });
        }
        case 'AUTO_DETECT_PORT': {
          await storage.set({ [K.PORT_LOCKED]: false });
          const { port: preferredPort, token } = await getConfig(), p = await discoverBridgePort({ preferredPort, token });
          return sendResponse({ ok: Boolean(p), port: p || preferredPort, status: await checkBridgeStatus(p || preferredPort), state: await getAllState() });
        }
        case 'PAIR_START': return sendResponse(await withState(await pairWithDesktop()));
        case 'PAIR_DISCONNECT': return sendResponse(await withState(await disconnectPair()));
        case 'SAVE_CONTENT':
          if (sender.url !== chrome.runtime.getURL('popup.html')) throw new Error('只接受扩展弹窗的收集操作');
          return sendResponse(await saveContent(message.items, message.destination, message.tags));
        case 'CLIP_ACTIVE_TAB': return sendResponse(await withState(await clipActiveTab()));
        case 'RESET_SYNC_STATS': return sendResponse({ ok: true, syncState: await updateSyncState({ inserted: 0, updated: 0, skipped: 0, failed: 0, batchesProcessed: 0, lastBatch: null, message: '统计已清零，等待新的 X 书签捕获' }) });
        case 'START_X_SYNC': return sendResponse(await startXSync(message));
        case 'STOP_X_SYNC': {
          await stopTabAutoScroll(message.tabId || (await getAllState()).syncState.tabId, 'user_stopped', '已手动停止同步');
          return sendResponse({ ok: true, syncState: await updateSyncState({ active: false, message: '已手动停止自动滚动（被动拦截继续保持监听）' }) });
        }
        case 'AUTO_SCROLL_STATE': {
          const p = message.payload || {};
          await updateSyncState({ active: Boolean(p.active), mode: p.mode || 'incremental', message: p.message || (p.active ? '自动滚动中…' : '自动滚动已停止') });
          return sendResponse({ ok: true });
        }
        case 'X_BOOKMARKS_CAPTURED': return sendResponse(await enqueueXBookmarksBatch(message.payload, sender.tab?.id || null));
        default: return sendResponse({ ok: false, error: `未知消息类型：${String(message.type)}` });
      }
    } catch (err) { sendResponse({ ok: false, error: err instanceof Error ? err.message : '扩展后台处理发生异常' }); }
  })();
  return true;
});

if (globalThis.__ASSETRY_EXT_TEST__ === true) {
  globalThis.__assetryBackground = {
    normalizePort, inferImageExt, sanitizeFilenamePart, formatTweetNote,
    inferMediaExt, browserClipExternalID, browserClipKind, requestMediaSiteAccess, clipToAssetry, registerContextMenus,
    preparePhotoCardPayload, expandTweetsIntoSyncItems, splitItemsByJsonBudget,
    handleCapturedXBookmarks, discoverBridgePort, bridgeFetch, checkBridgeStatus
  };
}
