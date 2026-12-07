(() => {
  'use strict';

  const ALLOWED_ORIGINS = new Set(['https://x.com', 'https://twitter.com']);
  const EXPECTED_ORIGIN = window.location.origin;
  if (!ALLOWED_ORIGINS.has(EXPECTED_ORIGIN)) return;
  const BOOKMARK_URL_RE = /\/(?:i\/api\/)?graphql\/[^/]+\/(Bookmarks|BookmarkFolderTimeline)(?:[/?#]|$)/;
  const INIT_ATTR = 'data-assetry-bridge-init';
  const MAX_BODY_CHARS = 16 * 1024 * 1024;

  function generateRandomHex(byteLen) {
    const bytes = new Uint8Array(byteLen);
    crypto.getRandomValues(bytes);
    return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  }

  const CHANNEL_ID = generateRandomHex(24);
  const CHANNEL_SEED = generateRandomHex(32);
  let lastVerifiedSeq = 0;
  let handshakeAcked = false;

  // document_start 下发一次性握手；根节点尚未生成时由 readystatechange 补齐。
  const publishHandshakeAttribute = () => {
    if (!document.documentElement) return false;
    document.documentElement.setAttribute(INIT_ATTR, JSON.stringify({ c: CHANNEL_ID, s: CHANNEL_SEED }));
    return true;
  };
  const clearHandshakeAttribute = () => document.documentElement?.removeAttribute(INIT_ATTR);
  if (!publishHandshakeAttribute()) {
    const onReady = () => {
      if (publishHandshakeAttribute()) document.removeEventListener('readystatechange', onReady);
    };
    document.addEventListener('readystatechange', onReady);
  }
  window.setTimeout(clearHandshakeAttribute, 1500);
  document.addEventListener('DOMContentLoaded', clearHandshakeAttribute, { once: true });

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

  // 同步实现 SHA-256，避免 ISOLATED 与 MAIN 世界之间的异步握手竞态。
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

  function constantTimeEqual(a, b) {
    if (typeof a !== 'string' || typeof b !== 'string' || a.length !== b.length) return false;
    let diff = 0;
    for (let i = 0; i < a.length; i++) diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
    return diff === 0;
  }

  // 无账号权限、路由和文件名等边界由后台统一判定。
  function verifyEnvelope(event) {
    const msg = event.data;
    if (event.source !== window || event.origin !== EXPECTED_ORIGIN || !ALLOWED_ORIGINS.has(event.origin) ||
        !msg || typeof msg !== 'object' || !constantTimeEqual(msg.channel, CHANNEL_ID) ||
        !['HANDSHAKE_ACK', 'X_BOOKMARK_RESPONSE'].includes(msg.type) ||
        !Number.isSafeInteger(msg.seq) || msg.seq <= lastVerifiedSeq) return null;
    const payload = msg.payload;
    if (!payload || typeof payload !== 'object') return null;
    const url = typeof payload.url === 'string' ? payload.url : '';
    const status = typeof payload.status === 'number' ? payload.status : 0;
    const bodyText = typeof payload.bodyText === 'string' ? payload.bodyText : '';
    if (bodyText.length > MAX_BODY_CHARS) return null;
    const proof = `${CHANNEL_SEED}|${CHANNEL_ID}|${msg.seq}|${msg.type}|${url}|${status}|${bodyText.length}|${bodyText.slice(0, 256)}|${bodyText.slice(-128)}`;
    if (!constantTimeEqual(msg.proof, sha256Hex(proof))) return null;
    if (msg.type === 'X_BOOKMARK_RESPONSE') {
      try {
        const parsed = new URL(url);
        if (!ALLOWED_ORIGINS.has(parsed.origin) || !BOOKMARK_URL_RE.test(parsed.pathname)) return null;
      } catch (_) {
        return null;
      }
    }
    lastVerifiedSeq = msg.seq;
    return msg;
  }

  function compareSortIndexDesc(a, b) {
    const left = typeof a === 'string' && /^\d+$/.test(a) ? a : '';
    const right = typeof b === 'string' && /^\d+$/.test(b) ? b : '';
    if (left && right) return BigInt(left) > BigInt(right) ? -1 : BigInt(left) < BigInt(right) ? 1 : 0;
    return left.length !== right.length ? right.length - left.length : left > right ? -1 : left < right ? 1 : 0;
  }

  function findTimelineInstructions(root) {
    if (!root || typeof root !== 'object') return [];
    const direct = [
      root.data?.bookmark_timeline_v2?.timeline?.instructions,
      root.data?.bookmark_collection_timeline?.timeline?.instructions,
      root.data?.bookmark_timeline?.timeline?.instructions
    ];
    const found = direct.find((value) => Array.isArray(value) && value.length);
    if (found) return found;
    const queue = [root.data || root];
    const visited = new Set();
    for (let steps = 0; queue.length && steps < 400; steps++) {
      const node = queue.shift();
      if (!node || typeof node !== 'object' || visited.has(node)) continue;
      visited.add(node);
      if (Array.isArray(node.instructions) && node.instructions.some((ins) =>
        ins && (ins.type === 'TimelineAddEntries' || Array.isArray(ins.entries))
      )) return node.instructions;
      queue.push(...(Array.isArray(node) ? node : Object.values(node)).filter((v) => v && typeof v === 'object'));
    }
    return [];
  }

  function unwrapTweetResult(raw) {
    if (!raw || typeof raw !== 'object' || ['TweetTombstone', 'TweetUnavailable'].includes(raw.__typename)) return null;
    if (raw.__typename === 'TweetWithVisibilityResults' && raw.tweet) return unwrapTweetResult(raw.tweet);
    if (raw.result) return unwrapTweetResult(raw.result);
    return raw.rest_id || raw.legacy ? raw : null;
  }

  function extractUserInfo(tweet) {
    const user = tweet?.core?.user_results?.result;
    if (!user || typeof user !== 'object') return { handle: '', name: '', avatar: '' };
    const legacy = user.legacy || {};
    const core = user.core || {};
    const handle = core.screen_name || legacy.screen_name || '';
    return {
      handle, name: core.name || legacy.name || handle,
      avatar: user.avatar?.image_url || legacy.profile_image_url_https || ''
    };
  }

  function expandTextUrls(rawText, urlEntities, mediaEntities) {
    let text = typeof rawText === 'string' ? rawText : '';
    if (!text) return '';
    for (const item of Array.isArray(urlEntities) ? urlEntities : []) {
      if (item?.url && item.expanded_url) text = text.split(item.url).join(item.expanded_url);
    }
    for (const media of Array.isArray(mediaEntities) ? mediaEntities : []) {
      if (media?.url) text = text.split(media.url).join('');
    }
    return text.replace(/[ \t]+\n/g, '\n').trim();
  }

  function buildOriginalPhotoUrl(rawUrl) {
    if (typeof rawUrl !== 'string' || !rawUrl) return '';
    try {
      const url = new URL(rawUrl);
      if (url.hostname.endsWith('twimg.com')) {
        const match = url.pathname.match(/^(\/media\/[^.?]+)\.([a-z\d]+)$/i);
        if (match) {
          const format = match[2].toLowerCase() === 'jpeg' ? 'jpg' : match[2].toLowerCase();
          return `${url.origin}${match[1]}?format=${format}&name=orig`;
        }
        if (url.searchParams.has('format')) {
          url.searchParams.set('name', 'orig');
          return url.href;
        }
      }
    } catch (_) {
      // 非标准 URL 原样交给桌面端处理
    }
    return rawUrl;
  }

  function extractMediaList(legacy) {
    const rawList = [legacy?.extended_entities?.media, legacy?.entities?.media].find(Array.isArray) || [];
    const items = [];
    for (const media of rawList) {
      if (!media || typeof media !== 'object') continue;
      const rawUrl = media.media_url_https || media.media_url || '';
      const width = media.original_info?.width || media.sizes?.large?.w || 0;
      const height = media.original_info?.height || media.sizes?.large?.h || 0;
      const url = buildOriginalPhotoUrl(rawUrl);
      if (media.type === 'photo' && (url || rawUrl)) {
        items.push({
          type: 'photo', url: url || rawUrl, fallback_url: rawUrl, width, height,
          alt_text: typeof media.ext_alt_text === 'string' ? media.ext_alt_text : ''
        });
      } else if (['video', 'animated_gif'].includes(media.type)) {
        const variants = Array.isArray(media.video_info?.variants) ? media.video_info.variants : [];
        const best = variants.filter((v) => v?.content_type === 'video/mp4' && typeof v.url === 'string')
          .sort((a, b) => (b.bitrate || 0) - (a.bitrate || 0))[0];
        items.push({
          type: media.type, poster_url: url || rawUrl, fallback_poster_url: rawUrl,
          video_url: best?.url || '', duration_ms: media.video_info?.duration_millis || 0, width, height
        });
      }
    }
    return items;
  }

  function parseCreatedAt(rawDate) {
    if (!rawDate) return { iso: '', ms: 0 };
    const ms = Date.parse(rawDate);
    return Number.isFinite(ms) ? { iso: new Date(ms).toISOString(), ms } : { iso: String(rawDate), ms: 0 };
  }

  function extractSingleTweet(tweetRaw, folderName, includeQuoted = true) {
    const tweet = unwrapTweetResult(tweetRaw);
    if (!tweet) return null;
    const legacy = tweet.legacy || {};
    const tweetId = String(tweet.rest_id || legacy.id_str || '').trim();
    if (!tweetId) return null;
    const user = extractUserInfo(tweet);
    const note = tweet.note_tweet?.note_tweet_results?.result;
    const entities = [...(Array.isArray(note?.entity_set?.urls) ? note.entity_set.urls : []),
      ...(Array.isArray(legacy.entities?.urls) ? legacy.entities.urls : [])];
    const created = parseCreatedAt(legacy.created_at);
    const quoted = includeQuoted && tweet.quoted_status_result?.result
      ? extractSingleTweet(tweet.quoted_status_result.result, '', false) : null;
    return {
      tweet_id: tweetId, author_handle: user.handle, author_name: user.name, author_avatar: user.avatar,
      text: expandTextUrls(note?.text || legacy.full_text || legacy.text || '', entities,
        legacy.extended_entities?.media || legacy.entities?.media || []),
      created_at: created.iso, created_at_ms: created.ms,
      url: `https://x.com/${user.handle || 'i/web'}/status/${tweetId}`,
      quoted_tweet: quoted ? {
        tweet_id: quoted.tweet_id, author_handle: quoted.author_handle, author_name: quoted.author_name,
        text: quoted.text, url: quoted.url, created_at: quoted.created_at
      } : null,
      media: extractMediaList(legacy), folder_name: folderName || ''
    };
  }

  function isGenericBookmarkHeading(title) {
    const clean = String(title || '').trim().toLowerCase();
    return !clean || new Set(['bookmarks', 'all bookmarks', 'bookmark folders', '书签',
      '所有书签', '全部书签', '书签文件夹', 'home', '主页', 'x', 'twitter']).has(clean);
  }

  function isFolderBookmarkPage() {
    const match = (window.location.pathname || '').match(/^\/i\/bookmarks\/([^/?#]+)/);
    return Boolean(match && !['all', 'folders'].includes(match[1].toLowerCase()));
  }

  function detectBookmarkFolderName(jsonData, isFolderEndpoint) {
    if (!isFolderEndpoint && !isFolderBookmarkPage()) return '';
    const timeline = jsonData?.data?.bookmark_collection_timeline;
    const gqlName = timeline?.name || timeline?.timeline?.metadata?.title || timeline?.folder_name || '';
    if (typeof gqlName === 'string' && !isGenericBookmarkHeading(gqlName)) return gqlName.trim();
    const selectors = [
      '[data-testid="primaryColumn"] h2[role="heading"] span', '[data-testid="primaryColumn"] h2[role="heading"]',
      'main h2[role="heading"] span', 'main h2[role="heading"]'
    ];
    for (const selector of selectors) {
      for (const el of document.querySelectorAll(selector)) {
        const title = (el.textContent || '').trim();
        if (title && title.length <= 80 && !isGenericBookmarkHeading(title)) return title;
      }
    }
    const title = (document.title || '').replace(/\s*\/\s*(X|Twitter)\s*$/i, '').replace(/^\(\d+\)\s*/, '').trim();
    return title && !isGenericBookmarkHeading(title) ? title : '';
  }

  function parseBookmarkGraphQL(bodyText, requestUrl) {
    if (!bodyText) return { tweets: [], folderName: '', isFolderTimeline: false };
    const isFolderTimeline = /BookmarkFolderTimeline/.test(requestUrl || '');
    let jsonData;
    try {
      jsonData = JSON.parse(bodyText);
    } catch (_) {
      return { tweets: [], folderName: '', isFolderTimeline };
    }
    const folderName = detectBookmarkFolderName(jsonData, isFolderTimeline);
    const entries = [];
    for (const instruction of findTimelineInstructions(jsonData)) {
      if (!instruction || typeof instruction !== 'object') continue;
      if (instruction.type === 'TimelineAddEntries' && Array.isArray(instruction.entries)) {
        entries.push(...instruction.entries.filter((e) => e && typeof e === 'object'));
      } else if (instruction.type === 'TimelineAddToModule' && Array.isArray(instruction.moduleItems)) {
        for (const item of instruction.moduleItems) {
          if (item?.item) entries.push({ entryId: item.entryId || '', sortIndex: item.sortIndex || '0', content: item.item });
        }
      }
    }
    entries.sort((a, b) => compareSortIndexDesc(a.sortIndex, b.sortIndex));
    const tweets = [];
    const seenIds = new Set();
    const collect = (result, sortIndex) => {
      const tweet = extractSingleTweet(result, folderName, true);
      if (tweet && !seenIds.has(tweet.tweet_id)) {
        seenIds.add(tweet.tweet_id);
        tweets.push({ ...tweet, sort_index: String(sortIndex || '') });
      }
    };
    for (const entry of entries) {
      const content = entry.content;
      if (!content || typeof content !== 'object' || String(entry.entryId || '').startsWith('cursor-') ||
          content.entryType === 'TimelineTimelineCursor' || content.__typename === 'TimelineTimelineCursor') continue;
      const direct = content.itemContent?.tweet_results?.result;
      if (direct) collect(direct, entry.sortIndex);
      else if (Array.isArray(content.items)) {
        for (const item of content.items) {
          const result = item?.item?.itemContent?.tweet_results?.result;
          if (result) collect(result, entry.sortIndex);
        }
      }
    }
    return { tweets, folderName, isFolderTimeline };
  }

  // 封闭 Shadow DOM 防止页面样式和脚本读取提示内容。
  let toastHost = null;
  let toastTextEl = null;
  let toastDotEl = null;
  let toastTimer = null;

  function showPageToast(text, level = 'info') {
    if (!document.body || !text) return;
    if (!toastHost) {
      toastHost = document.createElement('div');
      toastHost.setAttribute('data-assetry-toast', '1');
      toastHost.style.cssText = 'position:fixed;right:20px;bottom:20px;z-index:2147483647;pointer-events:none;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;';
      const shadow = toastHost.attachShadow({ mode: 'closed' });
      const style = document.createElement('style');
      style.textContent = `
        .pill { display:inline-flex; align-items:center; gap:8px; max-width:340px; padding:10px 14px;
          border-radius:12px; background:rgba(20,22,26,.94); color:#f4f7f6; font-size:13px; line-height:1.4;
          box-shadow:0 10px 28px rgba(0,0,0,.28); border:1px solid rgba(255,255,255,.12);
          transition:opacity .2s, transform .2s; opacity:0; transform:translateY(8px); }
        .pill.visible { opacity:1; transform:translateY(0); }
        .dot { width:8px; height:8px; border-radius:50%; flex:0 0 auto; background:#2bb3a3; }
        .dot.warn { background:#f59e0b; } .dot.error { background:#ef4444; } .dot.success { background:#10b981; }
      `;
      const pill = document.createElement('div');
      pill.className = 'pill';
      toastDotEl = document.createElement('span');
      toastTextEl = document.createElement('span');
      toastDotEl.className = 'dot';
      pill.append(toastDotEl, toastTextEl);
      shadow.append(style, pill);
      document.body.appendChild(toastHost);
      toastHost._pill = pill;
    }
    toastDotEl.className = `dot ${level}`;
    toastTextEl.textContent = text;
    toastHost._pill.classList.add('visible');
    window.clearTimeout(toastTimer);
    toastTimer = window.setTimeout(() => toastHost?._pill.classList.remove('visible'), 3600);
  }

  const scrollState = {
    active: false, mode: 'incremental', timerId: null, stagnantRounds: 0,
    lastHeight: 0, lastScrollY: 0, lastCaptureAt: 0, batchesCaptured: 0
  };
  const isBookmarksRoute = () => /^\/i\/bookmarks(?:\/|$)/.test(window.location.pathname || '');
  const report = (type, payload) => chrome.runtime.sendMessage({ type, payload }).catch(() => {});

  function stopAutoScroll(reason = 'user_stopped', message = '') {
    window.clearTimeout(scrollState.timerId);
    scrollState.timerId = null;
    const wasActive = scrollState.active;
    Object.assign(scrollState, { active: false, stagnantRounds: 0 });
    if (wasActive) {
      if (message) showPageToast(message, reason === 'rate_limited' ? 'warn' : reason === 'error' ? 'error' : 'success');
      report('AUTO_SCROLL_STATE', {
        active: false, mode: scrollState.mode, reason, message: message || '已停止自动滚动'
      });
    }
  }

  function scheduleNextScrollStep() {
    if (!scrollState.active) return;
    scrollState.timerId = window.setTimeout(() => {
      if (!scrollState.active) return;
      if (!isBookmarksRoute()) {
        stopAutoScroll('route_changed', '已离开书签页，自动滚动已停止');
        return;
      }
      const height = document.documentElement.scrollHeight;
      const y = window.scrollY;
      const viewport = window.innerHeight || 800;
      window.scrollTo({
        top: Math.min(y + Math.round(viewport * (0.75 + Math.random() * 0.2)), Math.max(0, height - viewport)),
        behavior: 'smooth'
      });
      const stagnant = height <= scrollState.lastHeight + 20 && Math.abs(y - scrollState.lastScrollY) <= 10 &&
        Date.now() - scrollState.lastCaptureAt > 8500;
      scrollState.stagnantRounds = stagnant ? scrollState.stagnantRounds + 1 : 0;
      Object.assign(scrollState, { lastHeight: height, lastScrollY: y });
      if (scrollState.stagnantRounds >= 4) {
        stopAutoScroll('reached_bottom', '已滚动至书签底部，同步完成');
      } else {
        scheduleNextScrollStep();
      }
    }, 2500 + Math.floor(Math.random() * 1500));
  }

  function startAutoScroll(mode) {
    if (!isBookmarksRoute()) return { ok: false, error: '当前页面不是 X 书签页（x.com/i/bookmarks）' };
    window.clearTimeout(scrollState.timerId);
    Object.assign(scrollState, {
      active: true, mode: mode === 'full' ? 'full' : 'incremental', stagnantRounds: 0,
      lastHeight: document.documentElement.scrollHeight, lastScrollY: window.scrollY, lastCaptureAt: Date.now()
    });
    showPageToast(`assetry：已开始${scrollState.mode === 'full' ? '全量同步' : '快速增量同步'}（慢速滚动中）`, 'info');
    scheduleNextScrollStep();
    return { ok: true, mode: scrollState.mode };
  }

  window.addEventListener('message', (event) => {
    const verified = verifyEnvelope(event);
    if (!verified) return;
    if (verified.type === 'HANDSHAKE_ACK') {
      handshakeAcked = true;
      clearHandshakeAttribute();
      return;
    }
    const payload = verified.payload;
    Object.assign(scrollState, { lastCaptureAt: Date.now(), stagnantRounds: 0 });
    const parsed = parseBookmarkGraphQL(payload.bodyText, payload.url);
    if (parsed.tweets.length) scrollState.batchesCaptured++;
    report('X_BOOKMARKS_CAPTURED', {
      tweets: parsed.tweets, folderName: parsed.folderName, isFolderTimeline: parsed.isFolderTimeline,
      httpStatus: payload.status, rateLimit: payload.rateLimit || {}, requestUrl: payload.url,
      pageUrl: window.location.href, autoScrollMode: scrollState.active ? scrollState.mode : null
    });
  });

  chrome.runtime.onMessage.addListener((message, _sender, sendResponse) => {
    if (!message || typeof message !== 'object') return false;
    switch (message.type) {
      case 'PING_X_TAB':
        sendResponse({
          ok: true, isBookmarksPage: isBookmarksRoute(), handshakeReady: handshakeAcked,
          folderName: detectBookmarkFolderName(null, false), scrollActive: scrollState.active,
          scrollMode: scrollState.mode, batchesCaptured: scrollState.batchesCaptured, pageUrl: window.location.href
        });
        break;
      case 'START_AUTO_SCROLL':
        sendResponse(startAutoScroll(message.mode));
        break;
      case 'STOP_AUTO_SCROLL':
        stopAutoScroll(message.reason || 'stopped', message.message || '');
        sendResponse({ ok: true });
        break;
      case 'SHOW_PAGE_TOAST':
        showPageToast(message.text || '', message.level || 'info');
        sendResponse({ ok: true });
        break;
    }
    return false;
  });
  if (globalThis.__ASSETRY_EXT_TEST__ === true) {
    globalThis.__assetryXBridge = {
      sha256Hex, compareSortIndexDesc, findTimelineInstructions, unwrapTweetResult,
      extractUserInfo, expandTextUrls, buildOriginalPhotoUrl, extractMediaList,
      parseBookmarkGraphQL, verifyEnvelope
    };
  }
})();
