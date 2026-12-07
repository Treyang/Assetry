(() => {
  'use strict';

  // 仅允许 X / Twitter 顶层安全来源。
  const ALLOWED_ORIGINS = new Set(['https://x.com', 'https://twitter.com']);
  const TARGET_ORIGIN = window.location.origin;
  if (!ALLOWED_ORIGINS.has(TARGET_ORIGIN)) return;
  // 在 document_start 保存原生 API 引用，避免页面脚本覆盖或窃听。
  const nativeFetch = typeof window.fetch === 'function' ? window.fetch.bind(window) : null;
  const nativePostMessage = window.postMessage.bind(window);
  const NativeURL = window.URL;
  const XHRProto = window.XMLHttpRequest?.prototype;
  const nativeXHROpen = XHRProto?.open;
  const nativeXHRSend = XHRProto?.send;
  const nativeXHRGetHeader = XHRProto?.getResponseHeader;
  const nativeXHRAddEventListener = XHRProto?.addEventListener;
  const nativeSetTimeout = window.setTimeout.bind(window);
  const nativeClearTimeout = window.clearTimeout.bind(window);
  const BOOKMARK_URL_RE = /\/(?:i\/api\/)?graphql\/[^/]+\/(Bookmarks|BookmarkFolderTimeline)(?:[/?#]|$)/;
  const INIT_ATTR = 'data-assetry-bridge-init';
  const MAX_BODY_CHARS = 16 * 1024 * 1024;
  const MAX_PENDING_QUEUE = 10;
  // 信道秘密只存在闭包中，不挂载 window 或 DOM。
  let channelId = '';
  let channelSeed = '';
  let handshakeReady = false;
  let messageSeq = 0;
  const pendingQueue = [];
  const xhrMetaMap = new WeakMap();

  const SHA256_K = new Uint32Array([
    0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
    0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
    0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
    0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
    0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
    0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
    0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
    0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2
  ]);

  // 与 ISOLATED 端保持同一同步算法；页面脚本拿不到闭包中的信道种子。
  function sha256Hex(input) {
    const data = new TextEncoder().encode(String(input));
    const bitLen = data.length * 8;
    const paddedLen = (((data.length + 9 + 63) >> 6) << 6);
    const buf = new Uint8Array(paddedLen);
    buf.set(data);
    buf[data.length] = 0x80;
    const view = new DataView(buf.buffer);
    view.setUint32(paddedLen - 8, Math.floor(bitLen / 0x100000000), false);
    view.setUint32(paddedLen - 4, bitLen >>> 0, false);
    const hash = new Uint32Array([0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19]);
    const w = new Uint32Array(64);
    const rotr = (x, n) => (x >>> n) | (x << (32 - n));
    for (let offset = 0; offset < paddedLen; offset += 64) {
      for (let i = 0; i < 16; i++) w[i] = view.getUint32(offset + i * 4, false);
      for (let i = 16; i < 64; i++) {
        const a = w[i - 15];
        const b = w[i - 2];
        const s0 = rotr(a, 7) ^ rotr(a, 18) ^ (a >>> 3);
        const s1 = rotr(b, 17) ^ rotr(b, 19) ^ (b >>> 10);
        w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
      }
      let [a, b, c, d, e, f, g, h] = hash;
      for (let i = 0; i < 64; i++) {
        const s1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25);
        const temp1 = (h + s1 + ((e & f) ^ (~e & g)) + SHA256_K[i] + w[i]) >>> 0;
        const s0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22);
        const temp2 = (s0 + ((a & b) ^ (a & c) ^ (b & c))) >>> 0;
        [a, b, c, d, e, f, g, h] = [(temp1 + temp2) >>> 0, a, b, c, (d + temp1) >>> 0, e, f, g];
      }
      [a, b, c, d, e, f, g, h].forEach((v, i) => { hash[i] = (hash[i] + v) >>> 0; });
    }
    return Array.from(hash, (v) => v.toString(16).padStart(8, '0')).join('');
  }

  function buildProof(seq, type, url, status, bodyText) {
    const text = typeof bodyText === 'string' ? bodyText : '';
    return sha256Hex(`${channelSeed}|${channelId}|${seq}|${type}|${url}|${status}|${text.length}|${text.slice(0, 256)}|${text.slice(-128)}`);
  }

  function sendSignedMessage(type, payload) {
    if (!handshakeReady) {
      if (type === 'X_BOOKMARK_RESPONSE' && pendingQueue.length < MAX_PENDING_QUEUE) pendingQueue.push(payload);
      return;
    }
    const seq = ++messageSeq;
    const url = typeof payload?.url === 'string' ? payload.url : '';
    const status = typeof payload?.status === 'number' ? payload.status : 0;
    const bodyText = typeof payload?.bodyText === 'string' ? payload.bodyText : '';
    try {
      nativePostMessage({
        channel: channelId, type, seq, proof: buildProof(seq, type, url, status, bodyText), payload
      }, TARGET_ORIGIN);
    } catch (_) {
      // 被动采集不向页面抛错
    }
  }

  // 读取握手后立即擦除 DOM 凭据。
  function consumeHandshakeAttribute() {
    if (handshakeReady) return true;
    const root = document.documentElement;
    const raw = root?.getAttribute(INIT_ATTR);
    if (!raw) return false;
    root.removeAttribute(INIT_ATTR);
    try {
      const parsed = JSON.parse(raw);
      if (typeof parsed?.c !== 'string' || parsed.c.length < 32 || typeof parsed?.s !== 'string' || parsed.s.length < 32) return false;
      [channelId, channelSeed, handshakeReady] = [parsed.c, parsed.s, true];
      sendSignedMessage('HANDSHAKE_ACK', { url: window.location.href, status: 200, bodyText: '', capturedAt: Date.now() });
      while (pendingQueue.length) sendSignedMessage('X_BOOKMARK_RESPONSE', pendingQueue.shift());
      return true;
    } catch (_) {
      return false;
    }
  }

  if (!consumeHandshakeAttribute() && typeof MutationObserver === 'function' && document.documentElement) {
    const observer = new MutationObserver(() => {
      if (consumeHandshakeAttribute()) observer.disconnect();
    });
    observer.observe(document.documentElement, { attributes: true, attributeFilter: [INIT_ATTR] });
    const timer = nativeSetTimeout(() => {
      observer.disconnect();
      pendingQueue.length = 0;
    }, 1500);
    if (consumeHandshakeAttribute()) {
      observer.disconnect();
      nativeClearTimeout(timer);
    }
  }

  function resolveAbsoluteUrl(rawUrl) {
    if (!rawUrl) return '';
    try {
      if (typeof rawUrl === 'string') return new NativeURL(rawUrl, window.location.href).href;
      if (rawUrl instanceof NativeURL) return rawUrl.href;
      if (typeof rawUrl === 'object' && typeof rawUrl.url === 'string') return new NativeURL(rawUrl.url, window.location.href).href;
    } catch (_) {
      // 非法地址不进入采集
    }
    return '';
  }

  function isBookmarkEndpoint(urlStr) {
    if (!urlStr) return false;
    try {
      const parsed = new NativeURL(urlStr);
      return ALLOWED_ORIGINS.has(parsed.origin) && BOOKMARK_URL_RE.test(parsed.pathname);
    } catch (_) {
      return false;
    }
  }

  function parseOptionalInt(val) {
    if (val === null || val === undefined || val === '') return null;
    const n = Number.parseInt(String(val).trim(), 10);
    return Number.isFinite(n) ? n : null;
  }

  function emitCapturedResponse(url, status, rateLimit = {}, bodyText) {
    sendSignedMessage('X_BOOKMARK_RESPONSE', {
      url, status: Number.isFinite(status) ? status : 0, rateLimit,
      bodyText: typeof bodyText === 'string' && bodyText.length <= MAX_BODY_CHARS ? bodyText : '',
      capturedAt: Date.now()
    });
  }

  const hasRateLimit = (rateLimit) => ['remaining', 'reset', 'limit', 'retryAfter'].some((key) => rateLimit[key] !== null);
  const readRateLimit = (getHeader) => ({
    remaining: parseOptionalInt(getHeader('x-rate-limit-remaining')),
    reset: parseOptionalInt(getHeader('x-rate-limit-reset')),
    limit: parseOptionalInt(getHeader('x-rate-limit-limit')),
    retryAfter: parseOptionalInt(getHeader('retry-after'))
  });

  const captureResponseText = (url, status, rateLimit, promise) => {
    promise.then(
      (text) => emitCapturedResponse(url, status, rateLimit, text),
      () => {
        if (status === 429 || hasRateLimit(rateLimit)) emitCapturedResponse(url, status, rateLimit, '');
      }
    ).catch(() => {});
  };

  if (nativeFetch) {
    window.fetch = function assetryTappedFetch(input, init) {
      const requestUrl = resolveAbsoluteUrl(input);
      const matched = isBookmarkEndpoint(requestUrl);
      const fetchPromise = nativeFetch(input, init);
      if (matched && typeof fetchPromise?.then === 'function') {
        fetchPromise.then((response) => {
          try {
            const url = resolveAbsoluteUrl(response.url) || requestUrl;
            if (typeof response?.clone !== 'function' || !isBookmarkEndpoint(url)) return;
            const status = response.status;
            const rateLimit = readRateLimit((name) => response.headers?.get(name));
            captureResponseText(url, status, rateLimit, response.clone().text());
          } catch (_) {
            // 采集异常不影响页面
          }
        }, () => {});
      }
      return fetchPromise;
    };
  }

  if (XHRProto && nativeXHROpen && nativeXHRSend && nativeXHRAddEventListener) {
    XHRProto.open = function assetryTappedXHROpen(method, url) {
      try {
        const absUrl = resolveAbsoluteUrl(url);
        if (isBookmarkEndpoint(absUrl)) xhrMetaMap.set(this, { url: absUrl, hooked: false });
        else xhrMetaMap.delete(this);
      } catch (_) {
        // 保留原始 open 行为
      }
      return nativeXHROpen.apply(this, arguments);
    };

    XHRProto.send = function assetryTappedXHRSend() {
      const meta = xhrMetaMap.get(this);
      if (meta && !meta.hooked) {
        meta.hooked = true;
        const xhr = this;
        const onReadyStateChange = () => {
          if (xhr.readyState !== 4) return;
          try {
            const url = resolveAbsoluteUrl(xhr.responseURL) || meta.url;
            if (!isBookmarkEndpoint(url)) return;
            const status = xhr.status;
            const rateLimit = readRateLimit((name) => {
              try {
                return nativeXHRGetHeader?.call(xhr, name) ?? null;
              } catch (_) {
                return null;
              }
            });
            if (xhr.responseType === '' || xhr.responseType === 'text') {
              emitCapturedResponse(url, status, rateLimit, xhr.responseText || '');
            } else if (xhr.responseType === 'json') {
              emitCapturedResponse(url, status, rateLimit, xhr.response ? JSON.stringify(xhr.response) : '');
            } else if (xhr.responseType === 'arraybuffer' && xhr.response instanceof ArrayBuffer) {
              emitCapturedResponse(url, status, rateLimit, new TextDecoder().decode(xhr.response));
            } else if (xhr.responseType === 'blob' && typeof xhr.response?.text === 'function') {
              captureResponseText(url, status, rateLimit, xhr.response.text());
            } else if (status === 429 || hasRateLimit(rateLimit)) {
              emitCapturedResponse(url, status, rateLimit, '');
            }
          } catch (_) {
            // 不干扰页面原 XHR 回调
          }
        };
        try {
          nativeXHRAddEventListener.call(xhr, 'readystatechange', onReadyStateChange, false);
        } catch (_) {
          // 绑定失败只影响采集，不影响原始请求
        }
      }
      return nativeXHRSend.apply(this, arguments);
    };
  }

  if (globalThis.__ASSETRY_EXT_TEST__ === true) {
    globalThis.__assetryXTap = { sha256Hex, buildProof, resolveAbsoluteUrl, isBookmarkEndpoint, parseOptionalInt };
  }
})();
