'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { createHash } = require('node:crypto');

const { loadBackground } = require('./load.cjs');

function jsonResponse(status, data) {
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: { get: () => 'application/json' },
    json: async () => data,
    text: async () => JSON.stringify(data)
  };
}

function healthProof(token, extensionId, urlStr) {
  const nonce = new URL(urlStr).searchParams.get('nonce') || '';
  if (!nonce) return '';
  const tokenHash = createHash('sha256').update(token).digest('hex');
  return createHash('sha256').update(`assetry-health-v1:${tokenHash}:${extensionId}:${nonce}`).digest('hex');
}

function healthOkFor(token) {
  return (url) => jsonResponse(200, {
    app: 'assetry',
    protocol: 'v1',
    auth_proof: healthProof(token, 'a'.repeat(32), url)
  });
}

test('右键链接读取阶段外网断网：直接失败并清理旧待选草稿，绝不请求 /v1/items/clip', async () => {
  const token = 'offline-link-token';
  const bg = loadBackground({
    storage: { assetry_port: 41627, assetry_token: token, assetry_port_locked: true }
  });
  const tab = { id: 12, url: 'https://example.com/feed', title: '信息流' };
  bg.sandbox.fetch = async (url) => {
    if (url === 'https://other.example/post/1') throw new TypeError('Failed to fetch');
    throw new Error(`读取链接失败时不应发起桥接写请求: ${url}`);
  };
  bg.chrome.permissions.request = async () => true;
  bg.chrome.scripting = { executeScript: async () => { throw new Error('断网时不应降级注入收集'); } };
  await bg.chrome.storage.session.set({
    assetry_pick_12: { data: { items: [{ kind: 'image', mediaUrl: 'https://example.com/stale.png' }] } }
  });

  const result = await bg.sandbox.collectFromTab(tab, 'https://other.example/post/1');
  assert.equal(result.ok, false);
  assert.match(result.error, /无法直接读取链接/);
  assert.equal(bg.storage.data.assetry_last_feedback.level, 'error');
  assert.match(bg.storage.data.assetry_last_feedback.text, /^未收集。/);
  assert.deepEqual(await bg.chrome.storage.session.get('assetry_pick_12'), {}, '失败后不得残留旧待选草稿');
});

test('扩展直取图片断网/超时后交桌面代下载仍失败：如实报失败、不降级建链接卡、不盲目重发', async () => {
  const token = 'offline-media-token';
  for (const failureMode of ['offline', 'timeout']) {
    const bg = loadBackground({
      storage: { assetry_port: 41627, assetry_token: token, assetry_port_locked: true }
    });
    bg.chrome.permissions.contains = async () => true;
    const clipPosts = [];
    let mediaFetches = 0;
    bg.sandbox.fetch = async (url, init = {}) => {
      if (url.includes('/v1/health')) return healthOkFor(token)(url);
      if (url.includes('/v1/status')) return jsonResponse(200, { library_status: 'ready', library_name: '测试库', content_clip: true });
      if (url === 'https://pbs.twimg.com/media/pic.png') {
        mediaFetches += 1;
        if (failureMode === 'offline') throw new TypeError('Failed to fetch');
        throw Object.assign(new Error('The operation timed out.'), { name: 'TimeoutError' });
      }
      if (url.includes('/v1/items/clip')) {
        const body = JSON.parse(init.body);
        clipPosts.push(body);
        return jsonResponse(502, { code: 'image_download_failed', message: '下载超时（单张上限 30s）' });
      }
      throw new Error(`未预期请求: ${url}`);
    };

    const mediaUrl = 'https://pbs.twimg.com/media/pic.png';
    const result = await bg.sandbox.saveContent([
      { kind: 'image', mediaUrl, sourceUrl: 'https://example.com/post', title: '断网收藏图' }
    ], 'asset', []);

    assert.equal(result.ok, false, `${failureMode} 下桌面代下载失败必须整体返回失败`);
    assert.equal(result.failed.length, 1);
    assert.equal(mediaFetches, 1, `${failureMode} 下扩展直取失败只尝试一次`);
    assert.equal(clipPosts.length, 1, '已知业务错误 image_download_failed 不应触发自动重发');
    assert.equal(clipPosts[0].kind, 'image', '图片失败不得降级为 link 链接卡');
    assert.equal(clipPosts[0].url, mediaUrl);
    assert.equal(bg.storage.data.assetry_last_feedback.level, 'error');
    assert.match(bg.storage.data.assetry_last_feedback.text, /失败 1 项/);
    assert.ok(bg.calls.badges.includes('!'));
  }
});

test('桌面明确返回 storage_write_timeout / image_bytes_required / invalid_parameter 时不误判端口占用而跨端口重发', async () => {
  const token = 'known-codes-token';
  const cases = [
    { status: 500, code: 'storage_write_timeout', message: '写入磁盘超时，本次未入库，可重试' },
    { status: 422, code: 'image_bytes_required', message: '图片条目缺少 file 字段里的图片字节' },
    { status: 400, code: 'invalid_parameter', message: '不支持的收容类型' },
    { status: 400, code: 'invalid_body', message: '请求体不是合法的 JSON' }
  ];
  for (const c of cases) {
    const bg = loadBackground({
      storage: { assetry_port: 41627, assetry_token: token, assetry_port_locked: false }
    });
    let primaryHealthCalls = 0;
    let primaryPosts = 0;
    let secondaryPosts = 0;
    bg.sandbox.fetch = async (url, init = {}) => {
      const port = Number(new URL(url).port);
      if (url.includes('/v1/health')) {
        if (port === 41627) {
          primaryHealthCalls += 1;
          // 首次验明身份通过后，后续 health 探测全部失败，模拟瞬时健康探测抖动
          if (primaryHealthCalls > 1) throw new Error('health probe timeout');
          return healthOkFor(token)(url);
        }
        return healthOkFor(token)(url);
      }
      if (url.includes('/v1/status')) return jsonResponse(200, { library_status: 'ready' });
      if (url.includes('/v1/items/clip')) {
        assert.equal(init.method, 'POST');
        if (port === 41627) {
          primaryPosts += 1;
          return jsonResponse(c.status, { code: c.code, message: c.message });
        }
        secondaryPosts += 1;
        return jsonResponse(200, { ok: true, item_id: 'wrong-instance' });
      }
      throw new Error('ECONNREFUSED');
    };

    const res = await bg.runAsync(`bridgeFetch('/v1/items/clip', { method: 'POST', timeoutMs: 2000, body: { kind: 'image', url: 'https://cdn.example.com/a.png' } })`);
    assert.equal(res.ok, false, `${c.code} 必须返回失败`);
    assert.equal(res.code, c.code);
    assert.equal(primaryPosts, 1, `${c.code} 应只在原端口提交一次`);
    assert.equal(secondaryPosts, 0, `${c.code} 是 assetry 自身错误，绝不漂移到其他端口重发`);
  }
});

for (const cause of ['timeout', 'unreachable']) test(`POST /v1/items/clip 结果未知时不向其他端口重投 · ${cause}`, async () => {
  const token = 'write-timeout-token';
  const bg = loadBackground({
    storage: { assetry_port: 41627, assetry_token: token, assetry_port_locked: false }
  });
  let primaryPosts = 0;
  let secondaryPosts = 0;
  let primaryHealthCalls = 0;
  bg.sandbox.fetch = async (url, init = {}) => {
    const port = Number(new URL(url).port);
    if (url.includes('/v1/health')) {
      if (port === 41627) {
        primaryHealthCalls += 1;
        // 首次 token 验明通过后桥接进入假死，health 探测不再响应
        if (primaryHealthCalls > 1) throw new Error('desktop busy / health unreachable');
      }
      return healthOkFor(token)(url);
    }
    if (url.includes('/v1/status')) return jsonResponse(200, { library_status: 'ready' });
    if (url.includes('/v1/items/clip')) {
      assert.equal(init.method, 'POST');
      if (port === 41627) {
        primaryPosts += 1;
        if (cause === 'unreachable') throw new Error('连接意外中断');
        // 模拟桌面端已收到请求但迟迟未返回，直到扩展 AbortController 超时触发
        return new Promise((_, reject) => {
          init.signal.addEventListener('abort', () => {
            reject(Object.assign(new Error('This operation was aborted'), { name: 'AbortError' }));
          }, { once: true });
        });
      }
      secondaryPosts += 1;
      return jsonResponse(200, { ok: true, item_id: 'duplicate-note' });
    }
    throw new Error('ECONNREFUSED');
  };

  const res = await bg.runAsync(`bridgeFetch('/v1/items/clip', { method: 'POST', timeoutMs: 60, context: 'clip', body: { kind: 'note', title: '超时笔记', body: '可能已到达桌面端' } })`);
  assert.equal(res.ok, false);
  assert.equal(res.status, 0);
  assert.equal(res.code, cause);
  if (cause === 'timeout') assert.match(res.error, /超时/);
  assert.equal(primaryPosts, 1);
  assert.equal(secondaryPosts, 0, '写请求超时属于结果未明，不得自动发现新端口重投造成重复落卡');
});

test('单图收集遇到本地桥接不可达时 collectFromTab 返回失败、提示错误且不残留待选', async () => {
  const token = 'unreachable-clip-token';
  const bg = loadBackground({
    storage: { assetry_port: 41627, assetry_token: token, assetry_port_locked: true }
  });
  const tab = { id: 5, url: 'https://example.com/art' };
  bg.sandbox.fetch = async (url) => {
    if (url.includes('/v1/health')) return healthOkFor(token)(url);
    if (url.includes('/v1/status')) {
      return jsonResponse(200, { library_status: 'ready', library_name: '测试库', content_clip: true });
    }
    if (url === 'https://cdn.example.com/art.png') {
      throw new Error('Should not reach extension direct media fetch');
    }
    throw new Error('ECONNREFUSED');
  };
  bg.chrome.permissions.contains = async () => false; // 交桌面代下载 -> 桥接请求抛 ECONNREFUSED
  bg.chrome.scripting = {
    executeScript: async () => [{
      result: { title: '单图', items: [{ kind: 'image', mediaUrl: 'https://cdn.example.com/art.png', sourceUrl: tab.url, title: '单图' }] }
    }]
  };
  bg.chrome.action.openPopup = async () => {};

  const result = await bg.sandbox.collectFromTab(tab);
  assert.equal(result.ok, false);
  assert.equal(result.failed.length, 1);
  assert.equal(bg.storage.data.assetry_last_feedback.level, 'error');
  assert.deepEqual(await bg.chrome.storage.session.get('assetry_pick_5'), {});
});
