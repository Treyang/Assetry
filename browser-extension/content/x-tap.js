(() => {
  'use strict';

  const ALLOWED_ORIGINS = new Set(['https://x.com', 'https://twitter.com']), TARGET_ORIGIN = window.location.origin;
  if (!ALLOWED_ORIGINS.has(TARGET_ORIGIN)) return;
  const nativeFetch = typeof window.fetch === 'function' ? window.fetch.bind(window) : null;
  const nativePostMessage = window.postMessage.bind(window), NativeURL = window.URL, XHRProto = window.XMLHttpRequest?.prototype;
  const nativeXHROpen = XHRProto?.open, nativeXHRSend = XHRProto?.send, nativeXHRGetHeader = XHRProto?.getResponseHeader, nativeXHRAddEventListener = XHRProto?.addEventListener;
  const nativeSetTimeout = window.setTimeout.bind(window), nativeClearTimeout = window.clearTimeout.bind(window);
  const BOOKMARK_URL_RE = /\/(?:i\/api\/)?graphql\/[^/]+\/(Bookmarks|BookmarkFolderTimeline)(?:[/?#]|$)/;
  const INIT_ATTR = 'data-assetry-bridge-init', MAX_BODY_CHARS = 16 * 1024 * 1024, MAX_PENDING_QUEUE = 10;
  let channelId = '', channelSeed = '', handshakeReady = false, messageSeq = 0;
  const pendingQueue = [], xhrMetaMap = new WeakMap();

  const SHA256_K = new Uint32Array([
    0x428a2f98,0x71374491,0xb5c0fbcf,0xe9b5dba5,0x3956c25b,0x59f111f1,0x923f82a4,0xab1c5ed5,
    0xd807aa98,0x12835b01,0x243185be,0x550c7dc3,0x72be5d74,0x80deb1fe,0x9bdc06a7,0xc19bf174,
    0xe49b69c1,0xefbe4786,0x0fc19dc6,0x240ca1cc,0x2de92c6f,0x4a7484aa,0x5cb0a9dc,0x76f988da,
    0x983e5152,0xa831c66d,0xb00327c8,0xbf597fc7,0xc6e00bf3,0xd5a79147,0x06ca6351,0x14292967,
    0x27b70a85,0x2e1b2138,0x4d2c6dfc,0x53380d13,0x650a7354,0x766a0abb,0x81c2c92e,0x92722c85,
    0xa2bfe8a1,0xa81a664b,0xc24b8b70,0xc76c51a3,0xd192e819,0xd6990624,0xf40e3585,0x106aa070,
    0x19a4c116,0x1e376c08,0x2748774c,0x34b0bcb5,0x391c0cb3,0x4ed8aa4a,0x5b9cca4f,0x682e6ff3,
    0x748f82ee,0x78a5636f,0x84c87814,0x8cc70208,0x90befffa,0xa4506ceb,0xbef9a3f7,0xc67178f2
  ]);
  function sha256Hex(input) {
    const data = new TextEncoder().encode(String(input)), bitLen = data.length * 8, paddedLen = (((data.length + 9 + 63) >> 6) << 6);
    const buf = new Uint8Array(paddedLen); buf.set(data); buf[data.length] = 0x80;
    const view = new DataView(buf.buffer); view.setUint32(paddedLen - 8, Math.floor(bitLen / 0x100000000), false); view.setUint32(paddedLen - 4, bitLen >>> 0, false);
    const hash = new Uint32Array([0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19]);
    const w = new Uint32Array(64), rotr = (x, n) => (x >>> n) | (x << (32 - n));
    for (let off = 0; off < paddedLen; off += 64) {
      for (let i = 0; i < 16; i++) w[i] = view.getUint32(off + i * 4, false);
      for (let i = 16; i < 64; i++) { const a = w[i - 15], b = w[i - 2]; w[i] = (w[i - 16] + (rotr(a, 7) ^ rotr(a, 18) ^ (a >>> 3)) + w[i - 7] + (rotr(b, 17) ^ rotr(b, 19) ^ (b >>> 10))) >>> 0; }
      let [a, b, c, d, e, f, g, h] = hash;
      for (let i = 0; i < 64; i++) {
        const t1 = (h + (rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)) + ((e & f) ^ (~e & g)) + SHA256_K[i] + w[i]) >>> 0;
        const t2 = ((rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)) + ((a & b) ^ (a & c) ^ (b & c))) >>> 0;
        [a, b, c, d, e, f, g, h] = [(t1 + t2) >>> 0, a, b, c, (d + t1) >>> 0, e, f, g];
      }
      [a, b, c, d, e, f, g, h].forEach((v, i) => { hash[i] = (hash[i] + v) >>> 0; });
    }
    return Array.from(hash, (v) => v.toString(16).padStart(8, '0')).join('');
  }
  const buildProof = (seq, type, url, status, bodyText) => {
    const t = typeof bodyText === 'string' ? bodyText : '';
    return sha256Hex(`${channelSeed}|${channelId}|${seq}|${type}|${url}|${status}|${t.length}|${t.slice(0, 256)}|${t.slice(-128)}`);
  };
  function sendSignedMessage(type, payload) {
    if (!handshakeReady) { if (type === 'X_BOOKMARK_RESPONSE' && pendingQueue.length < MAX_PENDING_QUEUE) pendingQueue.push(payload); return; }
    const seq = ++messageSeq, url = typeof payload?.url === 'string' ? payload.url : '', status = typeof payload?.status === 'number' ? payload.status : 0;
    const bodyText = typeof payload?.bodyText === 'string' ? payload.bodyText : '';
    try { nativePostMessage({ channel: channelId, type, seq, proof: buildProof(seq, type, url, status, bodyText), payload }, TARGET_ORIGIN); } catch (_) {}
  }
  function consumeHandshakeAttribute() {
    if (handshakeReady) return true;
    const root = document.documentElement, raw = root?.getAttribute(INIT_ATTR);
    if (!raw) return false;
    root.removeAttribute(INIT_ATTR);
    try {
      const p = JSON.parse(raw);
      if (typeof p?.c !== 'string' || p.c.length < 32 || typeof p?.s !== 'string' || p.s.length < 32) return false;
      [channelId, channelSeed, handshakeReady] = [p.c, p.s, true];
      sendSignedMessage('HANDSHAKE_ACK', { url: window.location.href, status: 200, bodyText: '', capturedAt: Date.now() });
      while (pendingQueue.length) sendSignedMessage('X_BOOKMARK_RESPONSE', pendingQueue.shift());
      return true;
    } catch (_) { return false; }
  }
  if (!consumeHandshakeAttribute() && typeof MutationObserver === 'function' && document.documentElement) {
    const obs = new MutationObserver(() => { if (consumeHandshakeAttribute()) obs.disconnect(); });
    obs.observe(document.documentElement, { attributes: true, attributeFilter: [INIT_ATTR] });
    const timer = nativeSetTimeout(() => { obs.disconnect(); pendingQueue.length = 0; }, 1500);
    if (consumeHandshakeAttribute()) { obs.disconnect(); nativeClearTimeout(timer); }
  }

  function resolveAbsoluteUrl(rawUrl) {
    if (!rawUrl) return '';
    try {
      if (typeof rawUrl === 'string') return new NativeURL(rawUrl, window.location.href).href;
      if (rawUrl instanceof NativeURL) return rawUrl.href;
      if (typeof rawUrl === 'object' && typeof rawUrl.url === 'string') return new NativeURL(rawUrl.url, window.location.href).href;
    } catch (_) {}
    return '';
  }
  function isBookmarkEndpoint(urlStr) {
    if (!urlStr) return false;
    try { const p = new NativeURL(urlStr); return ALLOWED_ORIGINS.has(p.origin) && BOOKMARK_URL_RE.test(p.pathname); } catch (_) { return false; }
  }
  function parseOptionalInt(val) {
    if (val === null || val === undefined || val === '') return null;
    const n = Number.parseInt(String(val).trim(), 10); return Number.isFinite(n) ? n : null;
  }
  const emitCaptured = (url, status, rateLimit = {}, bodyText) => sendSignedMessage('X_BOOKMARK_RESPONSE', {
    url, status: Number.isFinite(status) ? status : 0, rateLimit,
    bodyText: typeof bodyText === 'string' && bodyText.length <= MAX_BODY_CHARS ? bodyText : '', capturedAt: Date.now()
  });
  const hasRateLimit = (rl) => ['remaining', 'reset', 'limit', 'retryAfter'].some((k) => rl[k] !== null);
  const readRateLimit = (get) => ({ remaining: parseOptionalInt(get('x-rate-limit-remaining')), reset: parseOptionalInt(get('x-rate-limit-reset')), limit: parseOptionalInt(get('x-rate-limit-limit')), retryAfter: parseOptionalInt(get('retry-after')) });
  const captureText = (url, status, rl, promise) => promise.then((t) => emitCaptured(url, status, rl, t), () => { if (status === 429 || hasRateLimit(rl)) emitCaptured(url, status, rl, ''); }).catch(() => {});

  if (nativeFetch) {
    window.fetch = function assetryTappedFetch(input, init) {
      const reqUrl = resolveAbsoluteUrl(input), matched = isBookmarkEndpoint(reqUrl), p = nativeFetch(input, init);
      if (matched && typeof p?.then === 'function') {
        p.then((resp) => {
          try {
            const url = resolveAbsoluteUrl(resp.url) || reqUrl;
            if (typeof resp?.clone !== 'function' || !isBookmarkEndpoint(url)) return;
            captureText(url, resp.status, readRateLimit((n) => resp.headers?.get(n)), resp.clone().text());
          } catch (_) {}
        }, () => {});
      }
      return p;
    };
  }
  if (XHRProto && nativeXHROpen && nativeXHRSend && nativeXHRAddEventListener) {
    XHRProto.open = function assetryTappedXHROpen(method, url) {
      try { const abs = resolveAbsoluteUrl(url); if (isBookmarkEndpoint(abs)) xhrMetaMap.set(this, { url: abs, hooked: false }); else xhrMetaMap.delete(this); } catch (_) {}
      return nativeXHROpen.apply(this, arguments);
    };
    XHRProto.send = function assetryTappedXHRSend() {
      const meta = xhrMetaMap.get(this);
      if (meta && !meta.hooked) {
        meta.hooked = true; const xhr = this;
        try {
          nativeXHRAddEventListener.call(xhr, 'readystatechange', () => {
            if (xhr.readyState !== 4) return;
            try {
              const url = resolveAbsoluteUrl(xhr.responseURL) || meta.url;
              if (!isBookmarkEndpoint(url)) return;
              const status = xhr.status, rl = readRateLimit((n) => { try { return nativeXHRGetHeader?.call(xhr, n) ?? null; } catch (_) { return null; } });
              if (xhr.responseType === '' || xhr.responseType === 'text') emitCaptured(url, status, rl, xhr.responseText || '');
              else if (xhr.responseType === 'json') emitCaptured(url, status, rl, xhr.response ? JSON.stringify(xhr.response) : '');
              else if (xhr.responseType === 'arraybuffer' && xhr.response instanceof ArrayBuffer) emitCaptured(url, status, rl, new TextDecoder().decode(xhr.response));
              else if (xhr.responseType === 'blob' && typeof xhr.response?.text === 'function') captureText(url, status, rl, xhr.response.text());
              else if (status === 429 || hasRateLimit(rl)) emitCaptured(url, status, rl, '');
            } catch (_) {}
          }, false);
        } catch (_) {}
      }
      return nativeXHRSend.apply(this, arguments);
    };
  }
  if (globalThis.__ASSETRY_EXT_TEST__ === true) {
    globalThis.__assetryXTap = { sha256Hex, buildProof, resolveAbsoluteUrl, isBookmarkEndpoint, parseOptionalInt };
  }
})();
