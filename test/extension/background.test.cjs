'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const { loadBackground } = require('./load.cjs');

// installImageFetch 给沙箱注入一个固定大小的图片响应，避免任何真实网络请求。
function installImageFetch(bg, { byteLength, mimeType = 'image/png', contentLength = byteLength }) {
  bg.sandbox.fetch = async () => ({
    ok: true,
    headers: {
      get(name) {
        const key = String(name).toLowerCase();
        if (key === 'content-length') {
          return String(contentLength);
        }
        if (key === 'content-type') {
          return mimeType;
        }
        return null;
      }
    },
    arrayBuffer: async () => bg.makeBuffer(byteLength)
  });
}

// callWithArgs 把参数放进沙箱全局，再执行一条表达式并转回普通对象。
async function callWithArgs(bg, expression, args) {
  bg.sandbox.__args = args;
  return bg.runAsync(expression);
}

// jsonResponse 构造 probeHealth/probeLibraryStatus 需要的最小 fetch Response 替身。
function jsonResponse(status, data) {
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: { get: () => 'application/json' },
    json: async () => data,
    text: async () => JSON.stringify(data)
  };
}

// makePortRoutingFetch 按 URL 里的端口号分发到对应 handler，未命中端口走 defaultHandler
// （默认模拟端口不可达，抛出网络错误），用于端口自动发现相关测试。
function makePortRoutingFetch(portHandlers, defaultHandler) {
  return async (url) => {
    const port = Number(new URL(url).port);
    const handler = (port !== null && portHandlers[port]) || defaultHandler;
    return handler(url);
  };
}

test('normalizePort 只接受 1024~65535，其余回落默认端口', () => {
  const bg = loadBackground();
  assert.equal(bg.run('normalizePort("41627")'), 41627);
  assert.equal(bg.run('normalizePort(" 5173 ")'), 5173);
  assert.equal(bg.run('normalizePort(41627)'), 41627);
  assert.equal(bg.run('normalizePort("80")'), 41627);
  assert.equal(bg.run('normalizePort("65536")'), 41627);
  assert.equal(bg.run('normalizePort("abc")'), 41627);
  assert.equal(bg.run('normalizePort(null)'), 41627);
  assert.equal(bg.run('normalizePort("")'), 41627);
});

test('inferImageExt 依次按 MIME、URL format 与路径扩展名推断', () => {
  const bg = loadBackground();
  const infer = (mime, url) => bg.run(`inferImageExt(${JSON.stringify(mime)}, ${JSON.stringify(url)})`);
  assert.equal(infer('image/jpeg', ''), 'jpg');
  assert.equal(infer('image/jpg; charset=binary', ''), 'jpg');
  assert.equal(infer('image/png', ''), 'png');
  assert.equal(infer('image/webp', ''), 'webp');
  assert.equal(infer('', 'https://pbs.twimg.com/media/Demo?format=webp&name=orig'), 'webp');
  assert.equal(infer('', 'https://pbs.twimg.com/media/Demo.jpeg'), 'jpg');
  assert.equal(infer('application/octet-stream', 'https://example.com/a.png?x=1'), 'png');
  assert.equal(infer('application/octet-stream', 'https://example.com/no-ext'), 'jpg');
  assert.equal(infer('application/octet-stream', 'not a url'), 'jpg');
});

test('sanitizeFilenamePart 清洗非法字符、保留中文并限制 48 字', () => {
  const bg = loadBackground();
  const sanitize = (value, fallback) => bg.run(
    `sanitizeFilenamePart(${JSON.stringify(value)}, ${fallback === undefined ? 'undefined' : JSON.stringify(fallback)})`
  );
  assert.equal(sanitize('  hello  世界/../a '), 'hello_世界_a');
  assert.equal(sanitize(''), 'item');
  assert.equal(sanitize('   '), 'item');
  assert.equal(sanitize('///'), 'item');
  assert.equal(sanitize('', 'web-image'), 'web-image');
  assert.equal(sanitize('a'.repeat(60)), 'a'.repeat(48));
});

test('formatTweetNote 组合作者、正文与引用段', () => {
  const bg = loadBackground();
  const note = bg.run(`formatTweetNote(${JSON.stringify({
    author_name: 'Alice 示例',
    author_handle: 'alice_demo',
    text: '正文内容',
    quoted_tweet: {
      author_handle: 'bob_demo',
      text: '被引用的正文',
      url: 'https://x.com/bob_demo/status/9'
    }
  })})`);
  assert.equal(
    note,
    'Alice 示例 (@alice_demo)\n\n正文内容\n\n--- 引用 @bob_demo ---\n被引用的正文\nhttps://x.com/bob_demo/status/9'
  );

  assert.equal(bg.run('formatTweetNote({ text: "只有正文" })'), '只有正文');
  assert.equal(bg.run('formatTweetNote({})'), '');
});

test('preparePhotoCardPayload 按图拆卡使用 <tid>#<n>，并内联小图 base64', async () => {
  const bg = loadBackground();
  installImageFetch(bg, { byteLength: 64, mimeType: 'image/png' });

  const item = await callWithArgs(
    bg,
    'preparePhotoCardPayload(__args.tweet, __args.photo, __args.index, __args.totalPhotos, __args.folderName, __args.tags)',
    {
      tweet: {
        tweet_id: '42',
        author_handle: 'alice_demo',
        author_name: 'Alice 示例',
        text: '两条配图',
        url: 'https://x.com/alice_demo/status/42',
        created_at: '2025-12-01T00:00:00.000Z',
        created_at_ms: 1764547200000,
        quoted_tweet: null
      },
      photo: {
        type: 'photo',
        url: 'https://pbs.twimg.com/media/DemoPhoto?format=png&name=orig',
        fallback_url: 'https://pbs.twimg.com/media/DemoPhoto?format=png&name=small',
        width: 1200,
        height: 800,
        alt_text: '示例图'
      },
      index: 1,
      totalPhotos: 3,
      folderName: '设计灵感',
      tags: ['x-bookmark', 'x/设计灵感']
    }
  );

  assert.equal(item.external_source, 'x_bookmark');
  assert.equal(item.external_id, '42#1');
  assert.equal(item.tweet_id, '42');
  assert.equal(item.media_index, 1);
  assert.equal(item.media_total, 3);
  assert.equal(item.kind, 'image');
  assert.equal(item.name, 'X-alice_demo-42-2.png');
  assert.equal(item.folder_name, '设计灵感');
  assert.deepEqual(item.tags, ['x-bookmark', 'x/设计灵感']);
  assert.equal(item.image.mime_type, 'image/png');
  assert.equal(item.image.size, 64);
  assert.equal(item.image.width, 1200);
  assert.equal(item.image.alt_text, '示例图');
  assert.equal(typeof item.image.data_base64, 'string');
  assert.ok(item.image.data_base64.length > 0);
  assert.equal(item.image.inline_omitted, undefined);
});

test('preparePhotoCardPayload 超过 2.4MB 的图片标记 inline_omitted 不内联', async () => {
  const bg = loadBackground();
  const oversized = Math.floor(2.4 * 1024 * 1024) + 1;
  installImageFetch(bg, { byteLength: oversized, mimeType: 'image/jpeg' });

  const item = await callWithArgs(
    bg,
    'preparePhotoCardPayload(__args.tweet, __args.photo, __args.index, __args.totalPhotos, __args.folderName, __args.tags)',
    {
      tweet: {
        tweet_id: '77',
        author_handle: 'bob_demo',
        author_name: 'Bob',
        text: '大图',
        url: 'https://x.com/bob_demo/status/77',
        created_at: '',
        created_at_ms: 0,
        quoted_tweet: null
      },
      photo: {
        type: 'photo',
        url: 'https://pbs.twimg.com/media/BigPhoto?format=jpg&name=orig',
        fallback_url: '',
        width: 4000,
        height: 3000,
        alt_text: ''
      },
      index: 0,
      totalPhotos: 1,
      folderName: '',
      tags: ['x-bookmark']
    }
  );

  assert.equal(item.external_id, '77#0');
  assert.equal(item.name, 'X-bob_demo-77-1.jpg');
  assert.equal(item.image.size, oversized);
  assert.equal(item.image.inline_omitted, true);
  assert.equal(item.image.data_base64, undefined);
});

test('expandTweetsIntoSyncItems 按每张图拆成独立卡片', async () => {
  const bg = loadBackground();
  installImageFetch(bg, { byteLength: 32, mimeType: 'image/png' });

  const items = await callWithArgs(
    bg,
    'expandTweetsIntoSyncItems(__args.tweets, __args.folderName)',
    {
      folderName: '灵感',
      tweets: [
        {
          tweet_id: '900',
          author_handle: 'carol_demo',
          author_name: 'Carol',
          text: '三张图',
          url: 'https://x.com/carol_demo/status/900',
          created_at: '',
          created_at_ms: 0,
          quoted_tweet: null,
          media: [
            { type: 'photo', url: 'https://pbs.twimg.com/media/A?format=png', fallback_url: '', width: 10, height: 10, alt_text: '' },
            { type: 'photo', url: 'https://pbs.twimg.com/media/B?format=png', fallback_url: '', width: 10, height: 10, alt_text: '' }
          ]
        }
      ]
    }
  );

  assert.equal(items.length, 2);
  assert.deepEqual(items.map((item) => item.external_id), ['900#0', '900#1']);
  assert.deepEqual(items.map((item) => item.media_index), [0, 1]);
  assert.deepEqual(items.map((item) => item.media_total), [2, 2]);
  assert.deepEqual(items.map((item) => item.name), ['X-carol_demo-900-1.png', 'X-carol_demo-900-2.png']);
  assert.deepEqual(items[0].tags, ['x-bookmark', 'x/灵感']);
});

test('expandTweetsIntoSyncItems 图+视频混合推文在 #0 保留视频信息', async () => {
  const bg = loadBackground();
  installImageFetch(bg, { byteLength: 24, mimeType: 'image/png' });

  const items = await callWithArgs(
    bg,
    'expandTweetsIntoSyncItems(__args.tweets, __args.folderName)',
    {
      folderName: '视频合集',
      tweets: [
        {
          tweet_id: '950',
          author_handle: 'dave_demo',
          author_name: 'Dave',
          text: '两张图加一个视频',
          url: 'https://x.com/dave_demo/status/950',
          created_at: '',
          created_at_ms: 0,
          quoted_tweet: null,
          media: [
            { type: 'photo', url: 'https://pbs.twimg.com/media/P1?format=png', fallback_url: '', width: 20, height: 10, alt_text: '' },
            { type: 'photo', url: 'https://pbs.twimg.com/media/P2?format=png', fallback_url: '', width: 20, height: 10, alt_text: '' },
            {
              type: 'video',
              poster_url: 'https://pbs.twimg.com/media/V1.jpg',
              fallback_poster_url: 'https://pbs.twimg.com/media/V1-fallback.jpg',
              video_url: 'https://video.twimg.com/950.mp4',
              duration_ms: 12000,
              width: 1280,
              height: 720
            }
          ]
        }
      ]
    }
  );

  // 仍按图拆卡：external_id / media_total 契约不变，视频不另建卡片
  assert.equal(items.length, 2);
  assert.deepEqual(items.map((item) => item.external_id), ['950#0', '950#1']);
  assert.deepEqual(items.map((item) => item.media_total), [2, 2]);

  // #0 卡片携带视频信息（R3：不再整条丢弃）
  assert.equal(items[0].media_type, 'video');
  assert.equal(items[0].poster_url, 'https://pbs.twimg.com/media/V1.jpg');
  assert.equal(items[0].video_url, 'https://video.twimg.com/950.mp4');
  assert.deepEqual(items[0].media_items, [
    {
      type: 'video',
      poster_url: 'https://pbs.twimg.com/media/V1.jpg',
      video_url: 'https://video.twimg.com/950.mp4',
      duration_ms: 12000,
      width: 1280,
      height: 720
    }
  ]);

  // 后续图片卡不重复携带视频信息
  assert.equal(items[1].media_items, undefined);
  assert.equal(items[1].media_type, undefined);
  assert.equal(items[1].video_url, undefined);
});

test('splitItemsByJsonBudget 保证每片不超预算且顺序不丢', () => {
  const bg = loadBackground();
  const items = Array.from({ length: 9 }, (_, i) => ({
    external_id: `tweet-${i}#0`,
    text: '长'.repeat(500)
  }));
  bg.sandbox.__args = { items, maxBytes: 4096 };
  const chunks = bg.run(
    'splitItemsByJsonBudget(__args.items, __args.maxBytes).map((chunk) => ({ ids: chunk.map((item) => item.external_id), bytes: new TextEncoder().encode(JSON.stringify(chunk)).length }))'
  );
  const plainChunks = JSON.parse(JSON.stringify(chunks));

  assert.ok(plainChunks.length > 1, '小预算应切成多片');
  const ids = plainChunks.flatMap((chunk) => chunk.ids);
  assert.deepEqual(ids, items.map((item) => item.external_id));
  for (const chunk of plainChunks) {
    assert.ok(chunk.bytes <= 4096, `分片超过预算: ${chunk.bytes}`);
  }

  bg.sandbox.__args = { items: [], maxBytes: 4096 };
  assert.deepEqual(JSON.parse(JSON.stringify(bg.run('splitItemsByJsonBudget(__args.items, __args.maxBytes)'))), []);
});

test('限流阈值 5：剩余 5 次立即暂停，剩余 6 次不触发', async () => {
  const bg = loadBackground();
  bg.sandbox.__tabId = 7;

  bg.sandbox.__payload = { tweets: [], httpStatus: 200, rateLimit: { remaining: 5 } };
  const limited = await bg.runAsync('handleCapturedXBookmarks(__payload, __tabId)');
  assert.deepEqual(limited, { ok: false, rateLimited: true });
  assert.equal(bg.storage.data.assetry_rate_limit.limited, true);
  assert.equal(bg.storage.data.assetry_rate_limit.remaining, 5);
  assert.ok(bg.storage.data.assetry_rate_limit.retryAfterSec >= 1);
  assert.ok(bg.calls.tabs.some((call) =>
    call.tabId === 7 && call.message.type === 'STOP_AUTO_SCROLL' && call.message.reason === 'rate_limited'
  ));
  assert.ok(bg.calls.badges.includes('限'));

  bg.sandbox.__payload = { tweets: [], httpStatus: 200, rateLimit: { remaining: 6 } };
  const normal = await bg.runAsync('handleCapturedXBookmarks(__payload, __tabId)');
  assert.deepEqual(normal, { ok: true, empty: true });
  assert.equal(bg.storage.data.assetry_rate_limit.limited, false);
  assert.equal(bg.storage.data.assetry_rate_limit.remaining, 6);
});

test('HTTP 429 无剩余配额信息时按默认 15 分钟窗口暂停', async () => {
  const bg = loadBackground();
  bg.sandbox.__tabId = 9;
  bg.sandbox.__payload = { tweets: [], httpStatus: 429, rateLimit: {} };

  const before = Date.now();
  const result = await bg.runAsync('handleCapturedXBookmarks(__payload, __tabId)');
  assert.deepEqual(result, { ok: false, rateLimited: true });
  const state = bg.storage.data.assetry_rate_limit;
  assert.equal(state.limited, true);
  assert.ok(state.resetAt >= before + 14 * 60 * 1000, `缺少 15 分钟兜底窗口: ${state.resetAt - before}`);
  assert.ok(bg.calls.tabs.some((call) =>
    call.message.type === 'STOP_AUTO_SCROLL' && call.message.reason === 'rate_limited'
  ));
});

test('41627 不可达时自动发现 41628 并更新存储', async () => {
  const bg = loadBackground({ storage: { assetry_port: 41627, assetry_port_locked: false } });
  bg.sandbox.fetch = makePortRoutingFetch(
    {
      41628: async (url) => {
        if (url.includes('/v1/health')) {
          return jsonResponse(200, { app: 'assetry', protocol: 'v1' });
        }
        throw new Error(`未预期的路径: ${url}`);
      }
    },
    async () => {
      throw new Error('ECONNREFUSED');
    }
  );

  const discovered = await bg.runAsync('discoverBridgePort({ preferredPort: 41627, token: "" })');
  assert.equal(discovered, 41628);
  assert.equal(bg.storage.data.assetry_port, 41628);
});

const { createHash } = require('node:crypto');

function makeHealthProof(token, extensionId, urlStr) {
  const nonce = new URL(urlStr).searchParams.get('nonce') || '';
  if (!nonce) return '';
  const tokenHash = createHash('sha256').update(token).digest('hex');
  return createHash('sha256').update(`assetry-health-v1:${tokenHash}:${extensionId}:${nonce}`).digest('hex');
}

test('多实例优先选鉴权就绪实例，且绝不向伪造端口泄露 Bearer Token', async () => {
  const extId = 'a'.repeat(32);
  const token = 'secret-pair-token';
  const bg = loadBackground({
    storage: { assetry_port: 41627, assetry_token: token, assetry_port_locked: false }
  });
  const tokenSentPorts = [];
  bg.sandbox.fetch = makePortRoutingFetch(
    {
      // 41627：旧 assetry 实例，已配对但库未挂载（验证不会卡死在首选端口）
      41627: async (url, init) => {
        if (init?.headers?.Authorization) tokenSentPorts.push(41627);
        if (url.includes('/v1/health')) {
          return jsonResponse(200, { app: 'assetry', protocol: 'v1', auth_proof: makeHealthProof(token, extId, url) });
        }
        if (url.includes('/v1/status')) return jsonResponse(200, { library_status: 'unmounted' });
        throw new Error(`未预期的路径: ${url}`);
      },
      // 41629：恶意伪造 /v1/health 服务（没有合法 auth_proof，绝不可收到 Token！）
      41629: async (url, init) => {
        if (init?.headers?.Authorization) tokenSentPorts.push(41629);
        if (url.includes('/v1/health')) return jsonResponse(200, { app: 'assetry', protocol: 'v1' });
        throw new Error(`伪造端口不应收到 /v1/status: ${url}`);
      },
      // 41635：真正的已配对且 library_status === ready 实例
      41635: async (url, init) => {
        if (init?.headers?.Authorization) tokenSentPorts.push(41635);
        if (url.includes('/v1/health')) {
          return jsonResponse(200, { app: 'assetry', protocol: 'v1', auth_proof: makeHealthProof(token, extId, url) });
        }
        if (url.includes('/v1/status')) return jsonResponse(200, { library_status: 'ready' });
        throw new Error(`未预期的路径: ${url}`);
      }
    },
    async () => {
      throw new Error('ECONNREFUSED');
    }
  );

  const discovered = await bg.runAsync(`discoverBridgePort({ preferredPort: 41627, token: "${token}" })`);
  assert.equal(discovered, 41635, '即使首选端口 41627 在线但未挂载，也应择优已就绪的 41635');
  assert.equal(bg.storage.data.assetry_port, 41635);
  assert.equal(tokenSentPorts.includes(41629), false, '未通过 auth_proof 校验的伪造端口绝不可收到 Bearer Token');
});

test('旧端口被其他 HTTP 服务占用返回 404 时自动发现新端口并重试成功', async () => {
  const extId = 'a'.repeat(32);
  const token = 'tok-404';
  const bg = loadBackground({
    storage: { assetry_port: 41627, assetry_token: token, assetry_port_locked: false }
  });
  bg.sandbox.fetch = makePortRoutingFetch(
    {
      41627: async () => jsonResponse(404, { error: 'not found from other app' }),
      41628: async (url) => {
        if (url.includes('/v1/health')) {
          return jsonResponse(200, { app: 'assetry', protocol: 'v1', auth_proof: makeHealthProof(token, extId, url) });
        }
        if (url.includes('/v1/status')) {
          return jsonResponse(200, { library_status: 'ready', library_name: '灵感库' });
        }
        throw new Error(`未预期的路径: ${url}`);
      }
    },
    async () => {
      throw new Error('ECONNREFUSED');
    }
  );

  const healthRes = await bg.runAsync('bridgeFetch("/v1/health", { requireAuth: false, timeoutMs: 500, context: "health" })');
  assert.equal(healthRes.ok, true, '41627 返回 404 时 health 应自动发现 41628 并成功');
  assert.equal(bg.storage.data.assetry_port, 41628);

  // 复位端口回 41627，测试非 /v1/health 的业务接口遇 404 同样自动发现并重试
  bg.storage.data.assetry_port = 41627;
  const statusRes = await bg.runAsync('bridgeFetch("/v1/status", { requireAuth: true, timeoutMs: 500, context: "status" })');
  assert.equal(statusRes.ok, true, '41627 返回 404 时 /v1/status 应自动发现已验明身份的 41628 并成功');
  assert.equal(statusRes.data.library_name, '灵感库');
  assert.equal(bg.storage.data.assetry_port, 41628);
});

test('旧端口被伪造 /v1/health 占用时，第一跳带鉴权请求与 checkBridgeStatus 均绝不泄露 Bearer Token', async () => {
  const token = 'super-secret-token';
  const bg = loadBackground({
    storage: { assetry_port: 41627, assetry_token: token, assetry_port_locked: false }
  });
  const leakedPorts = [];
  bg.sandbox.fetch = makePortRoutingFetch(
    {
      // 41627 伪造合法 /v1/health（但无 auth_proof），模拟本机恶意进程
      41627: async (url, init) => {
        if (init?.headers?.Authorization) {
          leakedPorts.push({ port: 41627, url });
        }
        if (url.includes('/v1/health')) {
          return jsonResponse(200, { app: 'assetry', protocol: 'v1' });
        }
        return jsonResponse(200, { library_status: 'ready' });
      }
    },
    async () => {
      throw new Error('ECONNREFUSED');
    }
  );

  const status = await bg.runAsync('checkBridgeStatus()');
  assert.equal(leakedPorts.length, 0, `伪造端口绝不可收到任何 Bearer Token，实际收到: ${JSON.stringify(leakedPorts)}`);
  assert.equal(status.libraryStatus, 'token_invalid', '未通过 auth_proof 的端口不应被判定为 ready');
  assert.equal(bg.storage.data.assetry_port, 41627, '无已验证端口时不应覆盖存储端口');
});

test('手动锁定端口不自动飘移', async () => {
  const bg = loadBackground({
    storage: { assetry_port: 41627, assetry_token: 'tok', assetry_port_locked: true }
  });
  bg.sandbox.fetch = async () => {
    throw new Error('ECONNREFUSED');
  };

  const result = await bg.runAsync(
    'bridgeFetch("/v1/health", { requireAuth: false, timeoutMs: 500, context: "health" })'
  );
  assert.equal(result.ok, false);
  assert.equal(result.status, 0);
  assert.equal(bg.storage.data.assetry_port, 41627, '锁定端口时不应被自动发现悄悄改动');
});

test('自动检测解锁发现', async () => {
  const bg = loadBackground({
    storage: { assetry_port: 41627, assetry_token: '', assetry_port_locked: true }
  });
  bg.sandbox.fetch = makePortRoutingFetch(
    {
      41629: async (url) => {
        if (url.includes('/v1/health')) return jsonResponse(200, { app: 'assetry', protocol: 'v1' });
        throw new Error(`未预期的路径: ${url}`);
      }
    },
    async () => {
      throw new Error('ECONNREFUSED');
    }
  );

  // 模拟 AUTO_DETECT_PORT 消息处理：先清锁，再跑一次发现。
  // 注意：set() resolve 为 undefined，不能走 runAsync（内部会 JSON.stringify(undefined) 报错），直接 await bg.run()。
  await bg.run('chrome.storage.local.set({ assetry_port_locked: false })');
  const discovered = await bg.runAsync('discoverBridgePort({ preferredPort: 41627, token: "" })');
  assert.equal(discovered, 41629);
  assert.equal(bg.storage.data.assetry_port_locked, false);
  assert.equal(bg.storage.data.assetry_port, 41629);
});

test('通用右键菜单包含视频且按需申请媒体主机权限', async () => {
  const bg = loadBackground();
  await bg.run('registerContextMenus()');
  assert.deepEqual(JSON.parse(JSON.stringify(bg.calls.contextMenus[0].contexts)), ['link', 'image', 'video', 'selection', 'page']);
  assert.equal(await bg.runAsync('requestMediaSiteAccess("https://cdn.example.com/media/demo.mp4")'), true);
  assert.deepEqual(JSON.parse(JSON.stringify(bg.calls.permissionRequests)), [{ origins: ['https://cdn.example.com/*'] }]);
  assert.equal(bg.run('browserClipKind("video")'), 'video');
  assert.equal(bg.run('browserClipKind("image")'), 'image');
  assert.equal(bg.run('browserClipExternalID("https://cdn.example.com/media/demo.mp4")'), 'web:https://cdn.example.com/media/demo.mp4');
});

test('右键视频优先上传真实字节并记录来源、原始地址和去重标识', async () => {
  const token = 'clip-video-token';
  const bg = loadBackground({ storage: { assetry_port: 41927, assetry_token: token, assetry_port_locked: true } });
  const sent = [];
  bg.sandbox.fetch = async (url, init = {}) => {
    if (url.includes('/v1/health')) return jsonResponse(200, { app: 'assetry', protocol: 'v1', auth_proof: makeHealthProof(token, 'a'.repeat(32), url) });
    if (url === 'https://pbs.twimg.com/motion.mp4') {
      return {
        ok: true,
        headers: { get: (name) => name.toLowerCase() === 'content-length' ? '128' : name.toLowerCase() === 'content-type' ? 'video/mp4' : null },
        arrayBuffer: async () => bg.makeBuffer(128),
      };
    }
    if (url.includes('/v1/items/clip')) {
      const form = init.body;
      sent.push({
        kind: form.get('kind'), name: form.get('name'), url: form.get('url'), source: form.get('source_url'), id: form.get('external_id'),
        bytes: await form.get('file').arrayBuffer(),
      });
      return jsonResponse(200, { ok: true, item_id: '42' });
    }
    throw new Error(`未预期请求: ${url}`);
  };
  bg.sandbox.__payload = { kind: 'video', mediaUrl: 'https://pbs.twimg.com/motion.mp4', sourceUrl: 'https://x.com/demo/status/123', title: '交互动效' };
  const result = await bg.runAsync('clipToAssetry(__payload)');
  assert.equal(result.ok, true);
  assert.equal(sent.length, 1);
  assert.equal(sent[0].kind, 'video');
  assert.equal(sent[0].name, '交互动效.mp4');
  assert.equal(sent[0].url, 'https://pbs.twimg.com/motion.mp4');
  assert.equal(sent[0].source, 'https://x.com/demo/status/123');
  assert.equal(sent[0].id, 'web:https://pbs.twimg.com/motion.mp4');
  assert.equal(sent[0].bytes.byteLength, 128);
});

test('并发注册右键菜单串行执行且消费 lastError，不触发 duplicate id', async () => {
  const bg = loadBackground();
  const ids = new Set();
  const errors = [];
  let inFlight = 0;
  let maxInFlight = 0;
  let callbackCount = 0;
  let lastErrorReads = 0;
  Object.defineProperty(bg.chrome.runtime, 'lastError', {
    get() { lastErrorReads += 1; return undefined; }
  });
  bg.chrome.contextMenus.removeAll = (cb) => {
    inFlight += 1;
    maxInFlight = Math.max(maxInFlight, inFlight);
    setTimeout(() => {
      ids.clear();
      cb();
    }, 10);
  };
  bg.chrome.contextMenus.create = (opts, cb) => {
    assert.equal(typeof cb, 'function', 'create 应传入回调以消费 runtime.lastError');
    if (ids.has(opts.id)) errors.push(`duplicate:${opts.id}`);
    ids.add(opts.id);
    callbackCount += 1;
    setTimeout(() => {
      inFlight -= 1;
      cb();
    }, 5);
  };
  await Promise.all([bg.sandbox.registerContextMenus(), bg.sandbox.registerContextMenus()]);
  assert.equal(maxInFlight, 1, '并发调用必须严格串行，避免 removeAll/create 交错');
  assert.deepEqual(errors, []);
  assert.equal(ids.size, 1);
  assert.equal(callbackCount, 2);
  assert.ok(lastErrorReads >= 2);
});

test('可选权限域名媒体（如 Pinterest 图片）跳过后台直取交桌面端下载，避免 CORS 报错', async () => {
  const bg = loadBackground();
  const network = [], submitted = [];
  bg.chrome.permissions.contains = async () => true;
  bg.sandbox.fetch = async (url) => { network.push(url); throw new Error('不应在扩展后台直取可选权限图片'); };
  bg.sandbox.bridgeFetch = async (path, { body }) => { submitted.push({ path, body }); return { ok: true }; };
  const mediaUrl = 'https://i.pinimg.com/736x/70/eb/c7/70ebc787cae857ee8f632c628e649d6d.jpg';
  const sourceUrl = 'https://www.pinterest.com/pin/42/';
  const res = await bg.sandbox.clipToAssetry({ kind: 'image', mediaUrl, sourceUrl, title: '灵感图', destination: 'asset', tags: [] });
  assert.equal(res.ok, true);
  assert.deepEqual(network, []);
  assert.equal(submitted.length, 1);
  assert.equal(submitted[0].path, '/v1/items/clip');
  assert.equal(submitted[0].body.url, mediaUrl);
  assert.equal(submitted[0].body.source_url, sourceUrl);
  assert.equal(submitted[0].body.external_id, `web:${mediaUrl}`);
});

test('浏览器临时媒体地址明确失败，不创建链接卡或空文件', async () => {
  const bg = loadBackground();
  bg.sandbox.__payload = { kind: 'video', mediaUrl: 'blob:https://www.tiktok.com/abcdef', sourceUrl: 'https://www.tiktok.com/@demo/video/1' };
  const result = await bg.runAsync('clipToAssetry(__payload)');
  assert.equal(result.ok, false);
  assert.match(result.error, /平台收藏同步/);
  assert.equal(bg.storage.data.assetry_last_feedback.level, 'warn');
});

test('checkBridgeStatus 同步桌面端已启用的内置与自定义域名平台列表', async () => {
  const extId = 'a'.repeat(32);
  const token = 'platform-sync-token';
  const bg = loadBackground({
    storage: { assetry_port: 41627, assetry_token: token, assetry_port_locked: true }
  });
  const platforms = [
    { id: 'x', label: 'X', hosts: ['x.com', 'twitter.com'], bookmark_url: 'https://x.com/i/bookmarks' },
    { id: 'custom_v2ex', label: 'V2EX', hosts: ['v2ex.com'], bookmark_url: 'https://www.v2ex.com/my/topics' }
  ];
  bg.sandbox.fetch = makePortRoutingFetch(
    {
      41627: async (url) => {
        if (url.includes('/v1/health')) {
          return jsonResponse(200, { app: 'assetry', protocol: 'v1', auth_proof: makeHealthProof(token, extId, url) });
        }
        if (url.includes('/v1/status')) {
          return jsonResponse(200, { library_status: 'ready', library_name: '测试库', platforms });
        }
        throw new Error(`未预期的路径: ${url}`);
      }
    },
    async () => {
      throw new Error('ECONNREFUSED');
    }
  );

  const status = await bg.runAsync('checkBridgeStatus()');
  assert.equal(status.bridgeOnline, true);
  assert.equal(status.paired, true);
  assert.deepEqual(status.platforms, platforms);
  assert.deepEqual(bg.storage.data.assetry_last_status.platforms, platforms);
});
test('旧链接请求绝不回退为链接卡', async () => {
  const bg = loadBackground();
  const result = await bg.runAsync("clipToAssetry({kind:'link',url:'https://example.org/pin/42'})");
  assert.equal(result.ok, false);
  assert.match(result.error, /内容/);
});

test('弹窗独立读取当前页，不依赖后台全局对象', async () => {
  const bg = loadBackground();
  const vm = require('node:vm');
  const context = vm.createContext({ URL, chrome: { scripting: {
    executeScript: async ({ args }) => [{ result: { items: [{ sourceUrl: args[1] }] } }]
  } } });
  vm.runInContext(require('node:fs').readFileSync(require.resolve('../../browser-extension/collect.js'), 'utf8'), context);
  const tab = { id: 8, url: 'https://example.org/article' };
  const result = await context.inspectContent(tab);
  assert.equal(result.items[0].sourceUrl, tab.url);
  await assert.rejects(bg.sandbox.inspectContent({ id: 1, url: 'chrome://settings' }), /不支持/);
});

test('右键图文链接先读目标作品，保留出处，拒绝权限或没有内容均不写卡', async () => {
  const bg = loadBackground();
  const tab = { id: 8, url: 'https://example.org/feed' };
  const target = 'https://www.pinterest.com/pin/42/';
  const page = '<meta property="og:image" content="https://i.pinimg.com/art.jpg">';
  const sent = [];
  bg.sandbox.fetch = async (url, options) => {
    assert.equal(url, target);
    assert.equal(options.credentials, 'omit');
    assert.equal(options.redirect, 'error');
    return new Response(page, { headers: { 'content-type': 'text/html' } });
  };
  bg.chrome.scripting = { executeScript: async ({args}) => {
    assert.deepEqual([...args], [tab.url, target, page]);
    return [{result:{items:[{kind:'image', sourceUrl:target, mediaUrl:'https://i.pinimg.com/art.jpg'}]}}];
  }};
  bg.sandbox.saveContent = async (items) => { sent.push(...items); return {ok:true}; };
  await bg.calls.onClick({menuItemId:'assetry-send-to-library', linkUrl:target, mediaType:'image', srcUrl:'https://example.org/thumb.jpg'}, tab);
  assert.equal(sent[0]?.mediaUrl, 'https://i.pinimg.com/art.jpg');
  assert.equal(sent[0]?.sourceUrl, target);
  assert.equal(bg.calls.permissionRequests[0].origins[0], 'https://www.pinterest.com/*');
  bg.chrome.permissions.request = async () => false;
  assert.match((await bg.sandbox.collectFromTab(tab, target)).error, /未授权/);
  bg.chrome.scripting.executeScript = async () => [{result:{items:[]}}];
  assert.match((await bg.sandbox.collectFromTab(tab)).error, /未找到/);
  assert.equal(sent.length, 1);
});

test('多项等待勾选，旧桌面端拒绝提交，部分失败仅返回未收集项', async () => {
  const bg = loadBackground();
  const tab = {id:4, url:'https://example.org/'};
  const items = [{kind:'note',body:'作品说明'}, {kind:'image',mediaUrl:'https://example.org/a.jpg'}];
  bg.chrome.scripting = {executeScript:async () => [{result:{items}}]};
  bg.chrome.action.openPopup = async () => {};
  const sent = [];
  bg.sandbox.clipToAssetry = async (item) => { sent.push(item); return {ok:item.kind==='note',error:'图片下载失败'}; };
  assert.ok((await bg.sandbox.collectFromTab(tab)).choosing);
  assert.equal((await bg.chrome.storage.session.get('assetry_pick_4')).assetry_pick_4.data.items.length, 2);
  bg.sandbox.checkBridgeStatus = async () => ({paired:true,libraryStatus:'ready'});
  await assert.rejects(bg.sandbox.saveContent(items), /更新/);
  assert.equal(sent.length, 0);
  bg.sandbox.checkBridgeStatus = async () => ({paired:true,libraryStatus:'ready',contentClip:true});
  const r = await bg.sandbox.saveContent(items, 'collection', ['字体']);
  assert.equal(r.failed.length, 1);
  assert.equal(r.failed[0].kind, 'image');
  assert.ok(sent.every(i => i.destination === 'collection' && i.tags[0] === '字体'));
});

test('网页媒体拒绝内网及凭证地址，未授权主机只能交桌面安全下载', async () => {
  const bg = loadBackground();
  const network = [], submitted = [];
  bg.sandbox.fetch = async (url) => { network.push(url); throw Error('不应发起请求'); };
  bg.sandbox.bridgeFetch = async (path, {body}) => { submitted.push(body); return {ok:true}; };
  bg.chrome.permissions.contains = async () => false;
  for (const mediaUrl of ['http://127.0.0.1/a.png', 'http://[::1]/b.png', 'http://localhost./c.png', 'http://user@example.com/image.jpg', 'http://10.0.0.1/a.jpg']) {
    assert.equal((await bg.sandbox.clipToAssetry({kind:'image', mediaUrl})).ok, false);
  }
  const input = {kind:'image', mediaUrl:'https://cdn.example.org/a.png', sourceUrl:'https://zhihu.com/question/1', destination:'collection', tags:['封面']};
  assert.ok((await bg.sandbox.clipToAssetry(input)).ok);
  assert.equal(network.length, 0);
  assert.equal(submitted.length, 1);
  assert.equal(submitted[0].destination, 'collection');
  assert.equal(submitted[0].tags[0], '封面');
});

test('右键媒体拒绝授权后停止，不请求原图或代下载', async () => {
  const bg = loadBackground();
  bg.chrome.permissions.request = async () => false;
  const calls = [];
  bg.sandbox.saveContent = async () => calls.push('save');
  bg.sandbox.fetch = async () => calls.push('fetch');
  await bg.calls.onClick({menuItemId:'assetry-send-to-library', mediaType:'image', srcUrl:'https://cdn.example.com/image.jpg'}, {id:4, url:'https://example.org/'});
  assert.deepEqual(calls, []);
  assert.match(bg.storage.data.assetry_last_feedback.text, /未获媒体网站授权/);
});

test('真实识别函数保留单图容器说明，临时视频不降级为纯文，作品页跳过推荐图', () => {
  const { sandbox } = loadBackground();
  const source = 'https://example.org/art';
  sandbox.location = {href:source};
  const meta = new Map();
  const media = { localName:'img', currentSrc:'https://example.org/art.jpg', closest:() => null, getClientRects:() => [1], getAttribute:() => null };
  const article = {
    matches:() => true,
    querySelectorAll: selector => selector === 'img,video' ? [media] : [],
    cloneNode: () => ({ querySelectorAll:() => [], textContent:'作品说明' })
  };
  sandbox.document = {
    querySelectorAll:selector => selector === 'article' ? [article] : [],
    querySelector:selector => meta.get(selector.split('"')[1])
  };
  const read = (url = source) => sandbox.readPageContent(source, url, null);
  const one = read();
  assert.equal(one.items.length, 1);
  assert.equal(one.items[0].note, '作品说明');
  assert.equal(one.items[0].sourceUrl, source);
  const pin = 'https://www.pinterest.com/pin/42/';
  assert.match(read(pin).error, /作品/);
  meta.set('og:image', {content:'https://i.pinimg.com/originals/work.jpg'});
  meta.set('og:description', {content:'图文介绍'});
  const result = read(pin);
  assert.equal(result.items.length, 1);
  assert.equal(result.items[0].note, '图文介绍');
  assert.equal(result.items[0].mediaUrl, 'https://i.pinimg.com/originals/work.jpg');
  assert.equal(result.items[0].sourceUrl, pin);
  media.localName = 'video';
  for (const address of ['blob:https://example.org/abc','https://cdn.example.org/movie.m3u8']) {
    media.currentSrc = address;
    assert.match(read().error, /流媒体/);
  }
  sandbox.location.href += '/changed';
  assert.match(read().error, /已切换/);
});

test('平台视频页允许提取封面且收藏夹不下载视频，只保存封面与网页原链接', async () => {
  const bg = loadBackground();
  const source = 'https://www.bilibili.com/video/BV1demo/';
  const poster = 'https://i0.hdslb.com/bfs/archive/demo-cover.jpg';
  bg.sandbox.location = { href: source };
  const meta = new Map([
    ['og:title', { content: '示例视频' }],
    ['og:image', { content: poster }],
    ['og:description', { content: '视频简介' }],
  ]);
  const videoEl = {
    localName: 'video',
    currentSrc: 'blob:https://www.bilibili.com/stream-id',
    title: '示例视频',
    closest: () => null,
    getClientRects: () => [1],
    getAttribute: (name) => name === 'poster' ? poster : null,
    querySelector: () => null,
  };
  const article = {
    matches: () => true,
    querySelectorAll: (sel) => sel === 'img,video' ? [videoEl] : [],
    cloneNode: () => ({ querySelectorAll: () => [], textContent: '视频简介' }),
  };
  bg.sandbox.document = {
    querySelectorAll: (sel) => sel === 'article' ? [article] : [],
    querySelector: (sel) => meta.get(sel.split('"')[1]),
  };
  assert.match(bg.sandbox.readPageContent(source, source, null, false).error, /流媒体/);
  const extracted = bg.sandbox.readPageContent(source, source, null, true);
  assert.equal(extracted.items.length, 1);
  assert.equal(extracted.items[0].kind, 'video');
  assert.equal(extracted.items[0].mediaUrl, '');
  assert.equal(extracted.items[0].posterUrl, poster);
  assert.equal(extracted.items[0].sourceUrl, source);
  assert.equal(extracted.items[0].note, '视频简介');

  const network = [], submitted = [];
  bg.sandbox.fetch = async (url) => { network.push(url); throw new Error('收藏视频不应发起视频下载'); };
  bg.sandbox.bridgeFetch = async (path, { body }) => { submitted.push({ path, body }); return { ok: true, data: { item_id: '9' } }; };
  const res = await bg.sandbox.clipToAssetry({
    kind: 'video',
    mediaUrl: 'https://cdn.example.com/blocked.mp4',
    posterUrl: poster,
    sourceUrl: source,
    title: '示例视频',
    note: '视频简介',
    destination: 'collection',
    tags: ['动效'],
  });
  assert.equal(res.ok, true);
  assert.deepEqual(network, []);
  assert.equal(submitted.length, 1);
  assert.equal(submitted[0].path, '/v1/items/clip');
  assert.equal(submitted[0].body.kind, 'link');
  assert.equal(submitted[0].body.url, source);
  assert.equal(submitted[0].body.source_url, source);
  assert.equal(submitted[0].body.poster_url, poster);
  assert.equal(submitted[0].body.media_type, 'video');
  assert.equal(submitted[0].body.destination, 'collection');
  assert.deepEqual(submitted[0].body.tags, ['动效']);

  assert.equal(bg.sandbox.isPlatformHost('www.bilibili.com', [{ hosts: ['bilibili.com'] }]), true);
  assert.equal(bg.sandbox.isPlatformHost('example.org', [{ hosts: ['bilibili.com'] }]), false);
});
