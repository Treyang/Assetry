(() => {
  'use strict';

  const ALLOWED_ORIGINS = new Set(['https://x.com', 'https://twitter.com']);
  const EXPECTED_ORIGIN = window.location.origin;
  if (!ALLOWED_ORIGINS.has(EXPECTED_ORIGIN)) {
    return;
  }

  const BOOKMARK_URL_RE = /\/(?:i\/api\/)?graphql\/[^/]+\/(Bookmarks|BookmarkFolderTimeline)(?:[/?#]|$)/;
  const INIT_ATTR = 'data-assetry-bridge-init';
  const MAX_BODY_CHARS = 16 * 1024 * 1024;

  // ========================== 1. 防伪信道初始化与签名校验 ==========================

  function generateRandomHex(byteLen) {
    const bytes = new Uint8Array(byteLen);
    crypto.getRandomValues(bytes);
    let out = '';
    for (let i = 0; i < bytes.length; i += 1) {
      out += bytes[i].toString(16).padStart(2, '0');
    }
    return out;
  }

  const CHANNEL_ID = generateRandomHex(24);
  const CHANNEL_SEED = generateRandomHex(32);
  let lastVerifiedSeq = 0;
  let handshakeAcked = false;

  // 在 document_start（早于任何页面脚本加载）下发一次性握手载体，并设置强制清理兜底
  function publishHandshakeAttribute() {
    const root = document.documentElement;
    if (!root) {
      return false;
    }
    root.setAttribute(INIT_ATTR, JSON.stringify({ c: CHANNEL_ID, s: CHANNEL_SEED }));
    return true;
  }

  function clearHandshakeAttribute() {
    const root = document.documentElement;
    if (root && root.hasAttribute(INIT_ATTR)) {
      root.removeAttribute(INIT_ATTR);
    }
  }

  if (!publishHandshakeAttribute()) {
    const onReady = () => {
      if (publishHandshakeAttribute()) {
        document.removeEventListener('readystatechange', onReady);
      }
    };
    document.addEventListener('readystatechange', onReady);
  }
  // 无论握手是否完成，超时或 DOM 解析完成前强制擦除，杜绝泄露给页面脚本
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

    let h0 = 0x6a09e667;
    let h1 = 0xbb67ae85;
    let h2 = 0x3c6ef372;
    let h3 = 0xa54ff53a;
    let h4 = 0x510e527f;
    let h5 = 0x9b05688c;
    let h6 = 0x1f83d9ab;
    let h7 = 0x5be0cd19;

    const w = new Uint32Array(64);
    for (let offset = 0; offset < paddedLen; offset += 64) {
      for (let i = 0; i < 16; i += 1) {
        w[i] = view.getUint32(offset + i * 4, false);
      }
      for (let i = 16; i < 64; i += 1) {
        const w15 = w[i - 15];
        const s0 = ((w15 >>> 7) | (w15 << 25)) ^ ((w15 >>> 18) | (w15 << 14)) ^ (w15 >>> 3);
        const w2 = w[i - 2];
        const s1 = ((w2 >>> 17) | (w2 << 15)) ^ ((w2 >>> 19) | (w2 << 13)) ^ (w2 >>> 10);
        w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
      }

      let a = h0;
      let b = h1;
      let c = h2;
      let d = h3;
      let e = h4;
      let f = h5;
      let g = h6;
      let h = h7;

      for (let i = 0; i < 64; i += 1) {
        const S1 = ((e >>> 6) | (e << 26)) ^ ((e >>> 11) | (e << 21)) ^ ((e >>> 25) | (e << 7));
        const ch = (e & f) ^ (~e & g);
        const temp1 = (h + S1 + ch + SHA256_K[i] + w[i]) >>> 0;
        const S0 = ((a >>> 2) | (a << 30)) ^ ((a >>> 13) | (a << 19)) ^ ((a >>> 22) | (a << 10));
        const maj = (a & b) ^ (a & c) ^ (b & c);
        const temp2 = (S0 + maj) >>> 0;

        h = g;
        g = f;
        f = e;
        e = (d + temp1) >>> 0;
        d = c;
        c = b;
        b = a;
        a = (temp1 + temp2) >>> 0;
      }

      h0 = (h0 + a) >>> 0;
      h1 = (h1 + b) >>> 0;
      h2 = (h2 + c) >>> 0;
      h3 = (h3 + d) >>> 0;
      h4 = (h4 + e) >>> 0;
      h5 = (h5 + f) >>> 0;
      h6 = (h6 + g) >>> 0;
      h7 = (h7 + h) >>> 0;
    }

    return [h0, h1, h2, h3, h4, h5, h6, h7].map((v) => v.toString(16).padStart(8, '0')).join('');
  }

  function constantTimeEqual(a, b) {
    if (typeof a !== 'string' || typeof b !== 'string' || a.length !== b.length) {
      return false;
    }
    let diff = 0;
    for (let i = 0; i < a.length; i += 1) {
      diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
    }
    return diff === 0;
  }

  function verifyEnvelope(event) {
    if (event.source !== window) {
      return null;
    }
    if (event.origin !== EXPECTED_ORIGIN || !ALLOWED_ORIGINS.has(event.origin)) {
      return null;
    }
    const msg = event.data;
    if (!msg || typeof msg !== 'object') {
      return null;
    }
    if (!constantTimeEqual(msg.channel, CHANNEL_ID)) {
      return null;
    }
    if (msg.type !== 'HANDSHAKE_ACK' && msg.type !== 'X_BOOKMARK_RESPONSE') {
      return null;
    }
    if (!Number.isSafeInteger(msg.seq) || msg.seq <= lastVerifiedSeq) {
      return null;
    }
    const payload = msg.payload;
    if (!payload || typeof payload !== 'object') {
      return null;
    }
    const url = typeof payload.url === 'string' ? payload.url : '';
    const status = typeof payload.status === 'number' ? payload.status : 0;
    const bodyText = typeof payload.bodyText === 'string' ? payload.bodyText : '';
    if (bodyText.length > MAX_BODY_CHARS) {
      return null;
    }

    const expectedProof = sha256Hex(
      `${CHANNEL_SEED}|${CHANNEL_ID}|${msg.seq}|${msg.type}|${url}|${status}|${bodyText.length}|${bodyText.slice(0, 256)}|${bodyText.slice(-128)}`
    );
    if (!constantTimeEqual(msg.proof, expectedProof)) {
      return null;
    }

    if (msg.type === 'X_BOOKMARK_RESPONSE') {
      try {
        const parsed = new URL(url);
        if (!ALLOWED_ORIGINS.has(parsed.origin) || !BOOKMARK_URL_RE.test(parsed.pathname)) {
          return null;
        }
      } catch (_) {
        return null;
      }
    }

    lastVerifiedSeq = msg.seq;
    return msg;
  }

  // ========================== 2. X GraphQL 书签解析 ==========================

  function compareSortIndexDesc(a, b) {
    const sa = typeof a === 'string' && /^\d+$/.test(a) ? a : '';
    const sb = typeof b === 'string' && /^\d+$/.test(b) ? b : '';
    if (sa && sb) {
      try {
        const ba = BigInt(sa);
        const bb = BigInt(sb);
        if (ba > bb) return -1;
        if (ba < bb) return 1;
        return 0;
      } catch (_) {
        // 降级为按长度与字典序比较
      }
    }
    if (sa.length !== sb.length) {
      return sb.length - sa.length;
    }
    if (sa > sb) return -1;
    if (sa < sb) return 1;
    return 0;
  }

  function findTimelineInstructions(root) {
    if (!root || typeof root !== 'object') {
      return [];
    }
    const directCandidates = [
      root?.data?.bookmark_timeline_v2?.timeline?.instructions,
      root?.data?.bookmark_collection_timeline?.timeline?.instructions,
      root?.data?.bookmark_timeline?.timeline?.instructions
    ];
    for (const candidate of directCandidates) {
      if (Array.isArray(candidate) && candidate.length > 0) {
        return candidate;
      }
    }

    // 兜底广度优先查找含 TimelineAddEntries 的 instructions 数组
    const queue = [root.data || root];
    const visited = new Set();
    let steps = 0;
    while (queue.length > 0 && steps < 400) {
      steps += 1;
      const node = queue.shift();
      if (!node || typeof node !== 'object' || visited.has(node)) {
        continue;
      }
      visited.add(node);
      if (Array.isArray(node.instructions)) {
        const hasEntries = node.instructions.some(
          (ins) => ins && (ins.type === 'TimelineAddEntries' || Array.isArray(ins.entries))
        );
        if (hasEntries) {
          return node.instructions;
        }
      }
      const values = Array.isArray(node) ? node : Object.values(node);
      for (const val of values) {
        if (val && typeof val === 'object') {
          queue.push(val);
        }
      }
    }
    return [];
  }

  function unwrapTweetResult(raw) {
    if (!raw || typeof raw !== 'object') {
      return null;
    }
    if (raw.__typename === 'TweetTombstone' || raw.__typename === 'TweetUnavailable') {
      return null;
    }
    if (raw.__typename === 'TweetWithVisibilityResults' && raw.tweet) {
      return unwrapTweetResult(raw.tweet);
    }
    if (raw.result) {
      return unwrapTweetResult(raw.result);
    }
    if (!raw.rest_id && !raw.legacy) {
      return null;
    }
    return raw;
  }

  function extractUserInfo(tweet) {
    const userRes = tweet?.core?.user_results?.result;
    if (!userRes || typeof userRes !== 'object') {
      return { handle: '', name: '', avatar: '' };
    }
    const legacy = userRes.legacy || {};
    const core = userRes.core || {};
    const handle = core.screen_name || legacy.screen_name || '';
    const name = core.name || legacy.name || handle;
    const avatar = userRes?.avatar?.image_url || legacy.profile_image_url_https || '';
    return { handle, name, avatar };
  }

  function expandTextUrls(rawText, urlEntities, mediaEntities) {
    let text = typeof rawText === 'string' ? rawText : '';
    if (!text) {
      return '';
    }
    if (Array.isArray(urlEntities)) {
      for (const item of urlEntities) {
        if (item && item.url && item.expanded_url) {
          text = text.split(item.url).join(item.expanded_url);
        }
      }
    }
    // 清理推文正文末尾冗余的媒体自引用 t.co 短链
    if (Array.isArray(mediaEntities)) {
      for (const media of mediaEntities) {
        if (media && media.url) {
          text = text.split(media.url).join('');
        }
      }
    }
    return text.replace(/[ \t]+\n/g, '\n').trim();
  }

  function buildOriginalPhotoUrl(rawUrl) {
    if (!rawUrl || typeof rawUrl !== 'string') {
      return '';
    }
    try {
      const parsed = new URL(rawUrl);
      if (parsed.hostname.endsWith('twimg.com')) {
        const pathMatch = parsed.pathname.match(/^(\/media\/[^.?]+)\.([a-zA-Z0-9]+)$/);
        if (pathMatch) {
          const format = pathMatch[2].toLowerCase() === 'jpeg' ? 'jpg' : pathMatch[2].toLowerCase();
          return `${parsed.origin}${pathMatch[1]}?format=${format}&name=orig`;
        }
        if (parsed.searchParams.has('format')) {
          parsed.searchParams.set('name', 'orig');
          return parsed.href;
        }
      }
      return rawUrl;
    } catch (_) {
      return rawUrl;
    }
  }

  function extractMediaList(legacy) {
    const rawList =
      (legacy?.extended_entities && Array.isArray(legacy.extended_entities.media) && legacy.extended_entities.media) ||
      (legacy?.entities && Array.isArray(legacy.entities.media) && legacy.entities.media) ||
      [];

    const mediaItems = [];
    for (const m of rawList) {
      if (!m || typeof m !== 'object') {
        continue;
      }
      const rawImgUrl = m.media_url_https || m.media_url || '';
      const width = m.original_info?.width || m.sizes?.large?.w || 0;
      const height = m.original_info?.height || m.sizes?.large?.h || 0;

      if (m.type === 'photo') {
        const origUrl = buildOriginalPhotoUrl(rawImgUrl);
        if (!origUrl && !rawImgUrl) {
          continue;
        }
        mediaItems.push({
          type: 'photo',
          url: origUrl || rawImgUrl,
          fallback_url: rawImgUrl,
          width,
          height,
          alt_text: typeof m.ext_alt_text === 'string' ? m.ext_alt_text : ''
        });
      } else if (m.type === 'video' || m.type === 'animated_gif') {
        const variants = Array.isArray(m.video_info?.variants) ? m.video_info.variants : [];
        const mp4Variants = variants
          .filter((v) => v && v.content_type === 'video/mp4' && typeof v.url === 'string')
          .sort((a, b) => (b.bitrate || 0) - (a.bitrate || 0));
        mediaItems.push({
          type: m.type,
          poster_url: buildOriginalPhotoUrl(rawImgUrl) || rawImgUrl,
          fallback_poster_url: rawImgUrl,
          video_url: mp4Variants[0]?.url || '',
          duration_ms: m.video_info?.duration_millis || 0,
          width,
          height
        });
      }
    }
    return mediaItems;
  }

  function parseCreatedAt(rawDate) {
    if (!rawDate) {
      return { iso: '', ms: 0 };
    }
    const ms = Date.parse(rawDate);
    if (Number.isFinite(ms)) {
      return { iso: new Date(ms).toISOString(), ms };
    }
    return { iso: String(rawDate), ms: 0 };
  }

  function extractSingleTweet(tweetRaw, folderName, includeQuoted = true) {
    const tweet = unwrapTweetResult(tweetRaw);
    if (!tweet) {
      return null;
    }
    const legacy = tweet.legacy || {};
    const tweetId = String(tweet.rest_id || legacy.id_str || '').trim();
    if (!tweetId) {
      return null;
    }

    const user = extractUserInfo(tweet);
    const noteResult = tweet.note_tweet?.note_tweet_results?.result;
    const rawText = noteResult?.text || legacy.full_text || legacy.text || '';
    const urlEntities = [
      ...(Array.isArray(noteResult?.entity_set?.urls) ? noteResult.entity_set.urls : []),
      ...(Array.isArray(legacy?.entities?.urls) ? legacy.entities.urls : [])
    ];
    const mediaEntities =
      legacy?.extended_entities?.media || legacy?.entities?.media || [];
    const text = expandTextUrls(rawText, urlEntities, mediaEntities);
    const created = parseCreatedAt(legacy.created_at);
    const tweetUrl = user.handle
      ? `https://x.com/${user.handle}/status/${tweetId}`
      : `https://x.com/i/web/status/${tweetId}`;

    let quotedTweet = null;
    if (includeQuoted && tweet.quoted_status_result?.result) {
      const q = extractSingleTweet(tweet.quoted_status_result.result, '', false);
      if (q) {
        quotedTweet = {
          tweet_id: q.tweet_id,
          author_handle: q.author_handle,
          author_name: q.author_name,
          text: q.text,
          url: q.url,
          created_at: q.created_at
        };
      }
    }

    return {
      tweet_id: tweetId,
      author_handle: user.handle,
      author_name: user.name,
      author_avatar: user.avatar,
      text,
      created_at: created.iso,
      created_at_ms: created.ms,
      url: tweetUrl,
      quoted_tweet: quotedTweet,
      media: extractMediaList(legacy),
      folder_name: folderName || ''
    };
  }

  function isGenericBookmarkHeading(title) {
    const clean = String(title || '').trim().toLowerCase();
    if (!clean) {
      return true;
    }
    const ignored = new Set([
      'bookmarks',
      'all bookmarks',
      'bookmark folders',
      '书签',
      '所有书签',
      '全部书签',
      '书签文件夹',
      'home',
      '主页',
      'x',
      'twitter'
    ]);
    return ignored.has(clean);
  }

  function isFolderBookmarkPage() {
    const path = window.location.pathname || '';
    const match = path.match(/^\/i\/bookmarks\/([^/?#]+)/);
    if (!match) {
      return false;
    }
    const seg = match[1].toLowerCase();
    return seg !== 'all' && seg !== 'folders';
  }

  function detectBookmarkFolderName(jsonData, isFolderEndpoint) {
    if (!isFolderEndpoint && !isFolderBookmarkPage()) {
      return '';
    }

    // 1. 优先从 GraphQL 响应元数据中尝试提取文件夹名
    const gqlName =
      jsonData?.data?.bookmark_collection_timeline?.name ||
      jsonData?.data?.bookmark_collection_timeline?.timeline?.metadata?.title ||
      jsonData?.data?.bookmark_collection_timeline?.folder_name ||
      '';
    if (typeof gqlName === 'string' && !isGenericBookmarkHeading(gqlName)) {
      return gqlName.trim();
    }

    // 2. 从当前 X 主栏顶部标题 DOM 提取文件夹名
    const selectors = [
      '[data-testid="primaryColumn"] h2[role="heading"] span',
      '[data-testid="primaryColumn"] h2[role="heading"]',
      'main h2[role="heading"] span',
      'main h2[role="heading"]'
    ];
    for (const sel of selectors) {
      const nodes = document.querySelectorAll(sel);
      for (const el of nodes) {
        const candidate = (el.textContent || '').trim();
        if (candidate && candidate.length <= 80 && !isGenericBookmarkHeading(candidate)) {
          return candidate;
        }
      }
    }

    // 3. 兜底解析页面标题（如 "设计灵感 / X"）
    const docTitle = (document.title || '')
      .replace(/\s*\/\s*(X|Twitter)\s*$/i, '')
      .replace(/^\(\d+\)\s*/, '')
      .trim();
    if (docTitle && !isGenericBookmarkHeading(docTitle)) {
      return docTitle;
    }

    return '';
  }

  function parseBookmarkGraphQL(bodyText, requestUrl) {
    if (!bodyText) {
      return { tweets: [], folderName: '', isFolderTimeline: false };
    }
    const isFolderTimeline = /BookmarkFolderTimeline/.test(requestUrl || '');
    let jsonData;
    try {
      jsonData = JSON.parse(bodyText);
    } catch (_) {
      return { tweets: [], folderName: '', isFolderTimeline };
    }

    const folderName = detectBookmarkFolderName(jsonData, isFolderTimeline);
    const instructions = findTimelineInstructions(jsonData);
    const rawEntries = [];

    for (const instruction of instructions) {
      if (!instruction || typeof instruction !== 'object') {
        continue;
      }
      if (instruction.type === 'TimelineAddEntries' && Array.isArray(instruction.entries)) {
        for (const entry of instruction.entries) {
          if (entry && typeof entry === 'object') {
            rawEntries.push(entry);
          }
        }
      } else if (instruction.type === 'TimelineAddToModule' && Array.isArray(instruction.moduleItems)) {
        for (const modItem of instruction.moduleItems) {
          if (modItem && modItem.item) {
            rawEntries.push({
              entryId: modItem.entryId || '',
              sortIndex: modItem.sortIndex || '0',
              content: modItem.item
            });
          }
        }
      }
    }

    // 按 sortIndex 降序重排，保证与书签时间线顺序一致
    rawEntries.sort((a, b) => compareSortIndexDesc(a.sortIndex, b.sortIndex));

    const tweets = [];
    const seenIds = new Set();

    const collectFromTweetResult = (tweetResult, sortIndex) => {
      const parsed = extractSingleTweet(tweetResult, folderName, true);
      if (parsed && !seenIds.has(parsed.tweet_id)) {
        seenIds.add(parsed.tweet_id);
        parsed.sort_index = String(sortIndex || '');
        tweets.push(parsed);
      }
    };

    for (const entry of rawEntries) {
      const entryId = String(entry.entryId || '');
      const content = entry.content;
      if (!content || typeof content !== 'object') {
        continue;
      }
      if (
        entryId.startsWith('cursor-') ||
        content.entryType === 'TimelineTimelineCursor' ||
        content.__typename === 'TimelineTimelineCursor'
      ) {
        continue;
      }

      if (content.itemContent?.tweet_results?.result) {
        collectFromTweetResult(content.itemContent.tweet_results.result, entry.sortIndex);
      } else if (Array.isArray(content.items)) {
        for (const sub of content.items) {
          const subResult = sub?.item?.itemContent?.tweet_results?.result;
          if (subResult) {
            collectFromTweetResult(subResult, entry.sortIndex);
          }
        }
      }
    }

    return { tweets, folderName, isFolderTimeline };
  }

  // ========================== 3. 页面内轻量 Toast（封闭 Shadow DOM） ==========================

  let toastHost = null;
  let toastTextEl = null;
  let toastDotEl = null;
  let toastTimer = null;

  function showPageToast(text, level = 'info') {
    if (!document.body || !text) {
      return;
    }
    if (!toastHost) {
      toastHost = document.createElement('div');
      toastHost.setAttribute('data-assetry-toast', '1');
      toastHost.style.cssText =
        'position:fixed;right:20px;bottom:20px;z-index:2147483647;pointer-events:none;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;';
      const shadow = toastHost.attachShadow({ mode: 'closed' });
      const style = document.createElement('style');
      style.textContent = `
        .pill {
          display: inline-flex;
          align-items: center;
          gap: 8px;
          max-width: 340px;
          padding: 10px 14px;
          border-radius: 12px;
          background: rgba(20, 22, 26, 0.94);
          color: #f4f7f6;
          font-size: 13px;
          line-height: 1.4;
          box-shadow: 0 10px 28px rgba(0, 0, 0, 0.28);
          border: 1px solid rgba(255, 255, 255, 0.12);
          transition: opacity 0.2s ease, transform 0.2s ease;
          opacity: 0;
          transform: translateY(8px);
        }
        .pill.visible {
          opacity: 1;
          transform: translateY(0);
        }
        .dot {
          width: 8px;
          height: 8px;
          border-radius: 50%;
          flex: 0 0 auto;
          background: #2bb3a3;
        }
        .dot.warn { background: #f59e0b; }
        .dot.error { background: #ef4444; }
        .dot.success { background: #10b981; }
      `;
      const pill = document.createElement('div');
      pill.className = 'pill';
      toastDotEl = document.createElement('span');
      toastDotEl.className = 'dot';
      toastTextEl = document.createElement('span');
      pill.appendChild(toastDotEl);
      pill.appendChild(toastTextEl);
      shadow.appendChild(style);
      shadow.appendChild(pill);
      document.body.appendChild(toastHost);
      toastHost._pill = pill;
    }

    toastDotEl.className = `dot ${level}`;
    toastTextEl.textContent = text;
    toastHost._pill.classList.add('visible');

    if (toastTimer) {
      window.clearTimeout(toastTimer);
    }
    toastTimer = window.setTimeout(() => {
      if (toastHost && toastHost._pill) {
        toastHost._pill.classList.remove('visible');
      }
    }, 3600);
  }

  // ========================== 4. 可选慢速自动滚动控制 ==========================

  const scrollState = {
    active: false,
    mode: 'incremental', // 'incremental' | 'full'
    timerId: null,
    stagnantRounds: 0,
    lastHeight: 0,
    lastScrollY: 0,
    lastCaptureAt: 0,
    batchesCaptured: 0
  };

  function isBookmarksRoute() {
    return /^\/i\/bookmarks(?:\/|$)/.test(window.location.pathname || '');
  }

  function stopAutoScroll(reason = 'user_stopped', message = '') {
    if (scrollState.timerId) {
      window.clearTimeout(scrollState.timerId);
      scrollState.timerId = null;
    }
    const wasActive = scrollState.active;
    scrollState.active = false;
    scrollState.stagnantRounds = 0;

    if (wasActive) {
      if (message) {
        const level = reason === 'rate_limited' ? 'warn' : reason === 'error' ? 'error' : 'success';
        showPageToast(message, level);
      }
      chrome.runtime.sendMessage({
        type: 'AUTO_SCROLL_STATE',
        payload: {
          active: false,
          mode: scrollState.mode,
          reason,
          message: message || '已停止自动滚动'
        }
      }).catch(() => {});
    }
  }

  function scheduleNextScrollStep() {
    if (!scrollState.active) {
      return;
    }
    // 2.5 ~ 4.0 秒随机抖动间隔，贴近自然浏览节奏
    const delayMs = 2500 + Math.floor(Math.random() * 1500);
    scrollState.timerId = window.setTimeout(() => {
      if (!scrollState.active) {
        return;
      }
      if (!isBookmarksRoute()) {
        stopAutoScroll('route_changed', '已离开书签页，自动滚动已停止');
        return;
      }

      const currentHeight = document.documentElement.scrollHeight;
      const currentY = window.scrollY;
      const viewportH = window.innerHeight || 800;
      const stepDistance = Math.round(viewportH * (0.75 + Math.random() * 0.2));
      const targetY = Math.min(currentY + stepDistance, Math.max(0, currentHeight - viewportH));

      window.scrollTo({
        top: targetY,
        behavior: 'smooth'
      });

      const heightUnchanged = currentHeight <= scrollState.lastHeight + 20;
      const scrollUnchanged = Math.abs(currentY - scrollState.lastScrollY) <= 10;
      const noRecentData = Date.now() - scrollState.lastCaptureAt > 8500;

      if (heightUnchanged && scrollUnchanged && noRecentData) {
        scrollState.stagnantRounds += 1;
      } else {
        scrollState.stagnantRounds = 0;
      }

      scrollState.lastHeight = currentHeight;
      scrollState.lastScrollY = currentY;

      if (scrollState.stagnantRounds >= 4) {
        stopAutoScroll('reached_bottom', '已滚动至书签底部，同步完成');
        return;
      }

      scheduleNextScrollStep();
    }, delayMs);
  }

  function startAutoScroll(mode) {
    if (!isBookmarksRoute()) {
      return { ok: false, error: '当前页面不是 X 书签页（x.com/i/bookmarks）' };
    }
    if (scrollState.timerId) {
      window.clearTimeout(scrollState.timerId);
      scrollState.timerId = null;
    }
    scrollState.active = true;
    scrollState.mode = mode === 'full' ? 'full' : 'incremental';
    scrollState.stagnantRounds = 0;
    scrollState.lastHeight = document.documentElement.scrollHeight;
    scrollState.lastScrollY = window.scrollY;
    scrollState.lastCaptureAt = Date.now();

    const modeLabel = scrollState.mode === 'full' ? '全量同步' : '快速增量同步';
    showPageToast(`assetry：已开始${modeLabel}（慢速滚动中）`, 'info');
    scheduleNextScrollStep();
    return { ok: true, mode: scrollState.mode };
  }

  // ========================== 5. 监听 MAIN 世界响应并转发后台 ==========================

  window.addEventListener('message', (event) => {
    const verified = verifyEnvelope(event);
    if (!verified) {
      return;
    }

    if (verified.type === 'HANDSHAKE_ACK') {
      handshakeAcked = true;
      clearHandshakeAttribute();
      return;
    }

    if (verified.type === 'X_BOOKMARK_RESPONSE') {
      const payload = verified.payload;
      scrollState.lastCaptureAt = Date.now();
      scrollState.stagnantRounds = 0;

      const parsed = parseBookmarkGraphQL(payload.bodyText, payload.url);
      if (parsed.tweets.length > 0) {
        scrollState.batchesCaptured += 1;
      }

      chrome.runtime.sendMessage({
        type: 'X_BOOKMARKS_CAPTURED',
        payload: {
          tweets: parsed.tweets,
          folderName: parsed.folderName,
          isFolderTimeline: parsed.isFolderTimeline,
          httpStatus: payload.status,
          rateLimit: payload.rateLimit || {},
          requestUrl: payload.url,
          pageUrl: window.location.href,
          autoScrollMode: scrollState.active ? scrollState.mode : null
        }
      }).catch(() => {});
    }
  });

  // 响应来自 background.js / popup.js 的控制指令
  chrome.runtime.onMessage.addListener((message, _sender, sendResponse) => {
    if (!message || typeof message !== 'object') {
      return false;
    }

    if (message.type === 'PING_X_TAB') {
      sendResponse({
        ok: true,
        isBookmarksPage: isBookmarksRoute(),
        handshakeReady: handshakeAcked,
        folderName: detectBookmarkFolderName(null, false),
        scrollActive: scrollState.active,
        scrollMode: scrollState.mode,
        batchesCaptured: scrollState.batchesCaptured,
        pageUrl: window.location.href
      });
      return false;
    }

    if (message.type === 'START_AUTO_SCROLL') {
      const result = startAutoScroll(message.mode);
      sendResponse(result);
      return false;
    }

    if (message.type === 'STOP_AUTO_SCROLL') {
      stopAutoScroll(message.reason || 'stopped', message.message || '');
      sendResponse({ ok: true });
      return false;
    }

    if (message.type === 'SHOW_PAGE_TOAST') {
      showPageToast(message.text || '', message.level || 'info');
      sendResponse({ ok: true });
      return false;
    }

    return false;
  });
  if (globalThis.__ASSETRY_EXT_TEST__ === true) { globalThis.__assetryXBridge = { sha256Hex, compareSortIndexDesc, findTimelineInstructions, unwrapTweetResult, extractUserInfo, expandTextUrls, buildOriginalPhotoUrl, extractMediaList, parseBookmarkGraphQL, verifyEnvelope }; }
})();
