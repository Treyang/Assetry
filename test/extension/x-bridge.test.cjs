'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');

const { loadXBridge } = require('./load.cjs');

const fixtureTimeline = JSON.parse(
  fs.readFileSync(path.join(__dirname, 'fixtures', 'bookmark-timeline.json'), 'utf8')
);
const fixtureFolder = JSON.parse(
  fs.readFileSync(path.join(__dirname, 'fixtures', 'bookmark-folder.json'), 'utf8')
);

// plain 把沙箱里的对象转成本 realm 的普通对象，方便逐字段断言。
function plain(value) {
  return JSON.parse(JSON.stringify(value));
}

// sha256HexInTest 用 node:crypto 计算与脚本同口径的 SHA-256 十六进制摘要。
function sha256HexInTest(input) {
  return crypto.createHash('sha256').update(String(input), 'utf8').digest('hex');
}

// buildEvent 按 x-bridge.js 的防伪报文格式构造一条页面消息事件。
function buildEvent(load, overrides = {}) {
  const { s: seed, c: channelId } = load.channel;
  const type = overrides.type || 'HANDSHAKE_ACK';
  const seq = overrides.seq === undefined ? 1 : overrides.seq;
  const url = overrides.url === undefined ? '' : overrides.url;
  const status = overrides.status === undefined ? 200 : overrides.status;
  const bodyText = overrides.bodyText === undefined ? '' : overrides.bodyText;
  const data = {
    channel: overrides.channel === undefined ? channelId : overrides.channel,
    type,
    seq,
    payload: overrides.payload === undefined
      ? { url, status, bodyText }
      : overrides.payload
  };
  data.proof = overrides.proof === undefined
    ? sha256HexInTest(
        `${seed}|${channelId}|${seq}|${type}|${url}|${status}|${bodyText.length}|` +
          `${bodyText.slice(0, 256)}|${bodyText.slice(-128)}`
      )
    : overrides.proof;
  return {
    source: overrides.source === undefined ? load.window : overrides.source,
    origin: overrides.origin === undefined ? 'https://x.com' : overrides.origin,
    data
  };
}

test('只在允许的 X 域名初始化；测试门控关闭时不导出内部函数', () => {
  const allowed = loadXBridge();
  assert.equal(typeof allowed.bridge, 'object');
  assert.match(allowed.channel.c, /^[0-9a-f]{48}$/);
  assert.match(allowed.channel.s, /^[0-9a-f]{64}$/);

  const denied = loadXBridge({ origin: 'https://example.com' });
  assert.equal(denied.bridge, null);
  assert.equal(denied.channel, null);
});

test('sha256Hex 与 node:crypto 在三类输入上一致', () => {
  const { bridge } = loadXBridge();
  for (const input of ['', 'assetry', '中文摘要 · 混合 ASCII 123', 'x'.repeat(5000)]) {
    assert.equal(bridge.sha256Hex(input), sha256HexInTest(input), `输入: ${input.slice(0, 20)}`);
  }
});

test('compareSortIndexDesc 按数值降序，超长数字走 BigInt', () => {
  const { bridge } = loadXBridge();
  assert.equal(bridge.compareSortIndexDesc('10', '9'), -1);
  assert.equal(bridge.compareSortIndexDesc('9', '10'), 1);
  assert.equal(bridge.compareSortIndexDesc('10', '10'), 0);
  assert.equal(
    bridge.compareSortIndexDesc('18446744073709551616', '18446744073709551615'),
    -1
  );
  assert.equal(bridge.compareSortIndexDesc('18446744073709551615', '18446744073709551616'), 1);
  // 非数字降级为长度比较，不抛异常
  assert.ok(bridge.compareSortIndexDesc('abc', '123') > 0);
});

test('findTimelineInstructions 命中直接路径与兜底 BFS', () => {
  const { bridge } = loadXBridge();
  const direct = bridge.findTimelineInstructions(fixtureTimeline);
  assert.ok(Array.isArray(direct));
  assert.equal(direct[0].type, 'TimelineAddEntries');

  const nested = {
    data: {
      wrapper: {
        inner: {
          instructions: [{ type: 'TimelineAddEntries', entries: [] }]
        }
      }
    }
  };
  const fallback = bridge.findTimelineInstructions(nested);
  assert.equal(fallback.length, 1);
  assert.equal(fallback[0].type, 'TimelineAddEntries');

  assert.deepEqual(plain(bridge.findTimelineInstructions(null)), []);
  assert.deepEqual(plain(bridge.findTimelineInstructions({ data: {} })), []);
});

test('unwrapTweetResult 支持可见性包装、result 包装，并跳过墓碑', () => {
  const { bridge } = loadXBridge();
  const wrapped = bridge.unwrapTweetResult({
    __typename: 'TweetWithVisibilityResults',
    tweet: { rest_id: '11', legacy: {} }
  });
  assert.equal(wrapped.rest_id, '11');

  const nested = bridge.unwrapTweetResult({ result: { result: { rest_id: '12', legacy: {} } } });
  assert.equal(nested.rest_id, '12');

  assert.equal(bridge.unwrapTweetResult({ __typename: 'TweetTombstone' }), null);
  assert.equal(bridge.unwrapTweetResult({ __typename: 'TweetUnavailable' }), null);
  assert.equal(bridge.unwrapTweetResult({ rest_id: '' }), null);
  assert.equal(bridge.unwrapTweetResult(null), null);
});

test('extractUserInfo 优先 core 字段，兼容旧 legacy 字段', () => {
  const { bridge } = loadXBridge();
  const modern = bridge.extractUserInfo({
    core: {
      user_results: {
        result: {
          core: { screen_name: 'new_handle', name: '新名字' },
          avatar: { image_url: 'https://pbs.twimg.com/avatar_new.jpg' },
          legacy: { screen_name: 'old_handle', name: '旧名字', profile_image_url_https: 'old.jpg' }
        }
      }
    }
  });
  assert.deepEqual(plain(modern), {
    handle: 'new_handle',
    name: '新名字',
    avatar: 'https://pbs.twimg.com/avatar_new.jpg'
  });

  const legacyOnly = bridge.extractUserInfo({
    core: {
      user_results: {
        result: {
          legacy: {
            screen_name: 'legacy_handle',
            name: '旧派名字',
            profile_image_url_https: 'https://pbs.twimg.com/legacy.jpg'
          }
        }
      }
    }
  });
  assert.equal(legacyOnly.handle, 'legacy_handle');
  assert.equal(legacyOnly.name, '旧派名字');
  assert.equal(legacyOnly.avatar, 'https://pbs.twimg.com/legacy.jpg');

  // 名字缺省时退回 handle
  const noName = bridge.extractUserInfo({
    core: { user_results: { result: { core: { screen_name: 'only_handle' } } } }
  });
  assert.equal(noName.name, 'only_handle');

  assert.deepEqual(plain(bridge.extractUserInfo({})), { handle: '', name: '', avatar: '' });
});

test('expandTextUrls 展开 t.co 链接并清理媒体自引用短链', () => {
  const { bridge } = loadXBridge();
  const text = bridge.expandTextUrls(
    '看这个 https://t.co/abc 和 https://t.co/media\n',
    [{ url: 'https://t.co/abc', expanded_url: 'https://example.com/design?x=1' }],
    [{ url: 'https://t.co/media' }]
  );
  assert.equal(text, '看这个 https://example.com/design?x=1 和');

  assert.equal(bridge.expandTextUrls('', [], []), '');
  assert.equal(bridge.expandTextUrls('纯文字', null, null), '纯文字');
});

test('buildOriginalPhotoUrl 取原图，并保留非 twimg 链接', () => {
  const { bridge } = loadXBridge();
  assert.equal(
    bridge.buildOriginalPhotoUrl('https://pbs.twimg.com/media/DemoPhoto1?format=jpg&name=small'),
    'https://pbs.twimg.com/media/DemoPhoto1?format=jpg&name=orig'
  );
  assert.equal(
    bridge.buildOriginalPhotoUrl('https://pbs.twimg.com/media/DemoPhoto2.jpeg'),
    'https://pbs.twimg.com/media/DemoPhoto2?format=jpg&name=orig'
  );
  assert.equal(
    bridge.buildOriginalPhotoUrl('https://example.com/photo.jpg'),
    'https://example.com/photo.jpg'
  );
  assert.equal(bridge.buildOriginalPhotoUrl(''), '');
  assert.equal(bridge.buildOriginalPhotoUrl(null), '');
});

test('extractMediaList 覆盖图片原图与视频最高码率变体', () => {
  const { bridge } = loadXBridge();
  const media = bridge.extractMediaList({
    extended_entities: {
      media: [
        {
          type: 'photo',
          media_url_https: 'https://pbs.twimg.com/media/DemoPhoto3?format=png&name=small',
          original_info: { width: 900, height: 600 },
          ext_alt_text: '示例图'
        },
        {
          type: 'video',
          media_url_https: 'https://pbs.twimg.com/poster/DemoPoster?format=jpg&name=small',
          original_info: { width: 1280, height: 720 },
          video_info: {
            duration_millis: 42000,
            variants: [
              { content_type: 'video/mp4', bitrate: 256000, url: 'https://video.example/low.mp4' },
              { content_type: 'video/mp4', bitrate: 2176000, url: 'https://video.example/high.mp4' },
              { content_type: 'application/x-mpegURL', url: 'https://video.example/playlist.m3u8' }
            ]
          }
        }
      ]
    }
  });
  const list = plain(media);
  assert.equal(list.length, 2);
  assert.equal(list[0].type, 'photo');
  assert.equal(list[0].url, 'https://pbs.twimg.com/media/DemoPhoto3?format=png&name=orig');
  assert.equal(list[0].fallback_url, 'https://pbs.twimg.com/media/DemoPhoto3?format=png&name=small');
  assert.equal(list[0].width, 900);
  assert.equal(list[0].alt_text, '示例图');
  assert.equal(list[1].type, 'video');
  assert.equal(list[1].video_url, 'https://video.example/high.mp4');
  assert.equal(list[1].duration_ms, 42000);

  assert.deepEqual(plain(bridge.extractMediaList(null)), []);
  assert.deepEqual(plain(bridge.extractMediaList({ entities: { media: 'bad' } })), []);
});

test('parseBookmarkGraphQL 按 sortIndex 降序、去重并展开正文', () => {
  const { bridge } = loadXBridge();
  const parsed = plain(
    bridge.parseBookmarkGraphQL(
      JSON.stringify(fixtureTimeline),
      'https://x.com/i/api/graphql/demoHash/Bookmarks?variables=%7B%7D'
    )
  );
  assert.equal(parsed.isFolderTimeline, false);
  assert.equal(parsed.folderName, '');
  assert.equal(parsed.tweets.length, 2, '重复 tweet 应被去重');

  const [first, second] = parsed.tweets;
  assert.equal(first.tweet_id, '1800000000000000002');
  assert.equal(first.author_handle, 'alice_demo');
  assert.equal(first.author_name, 'Alice 示例');
  assert.equal(first.text, '示例书签二：设计参考 https://example.com/design-reference');
  assert.equal(first.url, 'https://x.com/alice_demo/status/1800000000000000002');
  assert.equal(first.sort_index, '1800000000000000002');
  assert.equal(first.created_at, new Date('Tue Dec 02 08:00:00 +0000 2025').toISOString());

  assert.equal(second.tweet_id, '1800000000000000001');
  assert.equal(second.author_handle, 'bob_demo');
  assert.equal(second.text, '示例书签一：配图');
  assert.equal(second.media.length, 1);
  assert.equal(second.media[0].type, 'photo');
  assert.equal(second.media[0].url, 'https://pbs.twimg.com/media/DemoPhoto1?format=jpg&name=orig');

  // 非 JSON / 空响应不抛异常
  assert.deepEqual(plain(bridge.parseBookmarkGraphQL('not json', 'https://x.com/x')), {
    tweets: [],
    folderName: '',
    isFolderTimeline: false
  });
  assert.deepEqual(plain(bridge.parseBookmarkGraphQL('', '')), {
    tweets: [],
    folderName: '',
    isFolderTimeline: false
  });
});

test('parseBookmarkGraphQL 从文件夹时间线识别文件夹名', () => {
  const { bridge } = loadXBridge({ pathname: '/i/bookmarks/demo-folder' });
  const parsed = plain(
    bridge.parseBookmarkGraphQL(
      JSON.stringify(fixtureFolder),
      'https://x.com/i/api/graphql/demoHash/BookmarkFolderTimeline?variables=%7B%7D'
    )
  );
  assert.equal(parsed.isFolderTimeline, true);
  assert.equal(parsed.folderName, '设计灵感');
  assert.equal(parsed.tweets.length, 1);
  assert.equal(parsed.tweets[0].folder_name, '设计灵感');
  assert.equal(parsed.tweets[0].text, '文件夹里的纯文字书签');
  assert.equal(parsed.tweets[0].media.length, 0);
});

test('verifyEnvelope 校验收件来源、Origin、信道与单调 seq', () => {
  const load = loadXBridge();
  const { bridge } = load;

  const first = bridge.verifyEnvelope(buildEvent(load, { seq: 1 })) ;
  assert.ok(first, '合法首帧应通过');
  assert.equal(first.seq, 1);

  assert.equal(bridge.verifyEnvelope(buildEvent(load, { seq: 1 })), null, '重复 seq 必须拒绝');
  assert.equal(bridge.verifyEnvelope(buildEvent(load, { seq: 0 })), null, 'seq 必须为正');
  assert.equal(
    bridge.verifyEnvelope(buildEvent(load, { seq: 2, origin: 'https://example.com' })),
    null,
    '非 X Origin 必须拒绝'
  );
  assert.equal(
    bridge.verifyEnvelope(buildEvent(load, { seq: 2, source: {} })),
    null,
    '非当前窗口来源必须拒绝'
  );
  assert.equal(
    bridge.verifyEnvelope(buildEvent(load, { seq: 2, channel: 'deadbeef'.repeat(6) })),
    null,
    '错误信道必须拒绝'
  );

  // 合法第二帧通过并推进单调水位
  const second = bridge.verifyEnvelope(buildEvent(load, { seq: 2 }));
  assert.ok(second);
  assert.equal(bridge.verifyEnvelope(buildEvent(load, { seq: 1 })), null);
});

test('verifyEnvelope 拒绝篡改 proof 与失败状态报文', () => {
  const load = loadXBridge();
  const { bridge } = load;

  assert.equal(
    bridge.verifyEnvelope(buildEvent(load, { seq: 1, proof: 'f'.repeat(64) })),
    null,
    '篡改 proof 必须拒绝'
  );

  // 报文体被改写但 proof 仍是旧内容时同样拒绝
  const tampered = buildEvent(load, { seq: 1 });
  tampered.data.payload.bodyText = '被中间人改写的内容';
  assert.equal(bridge.verifyEnvelope(tampered), null);
});

test('verifyEnvelope 只接受 X 书签 GraphQL 响应 URL', () => {
  const load = loadXBridge();
  const { bridge } = load;
  const bodyText = '{"data":{}}';

  assert.equal(
    bridge.verifyEnvelope(buildEvent(load, {
      seq: 1,
      type: 'X_BOOKMARK_RESPONSE',
      url: 'https://x.com/home',
      bodyText
    })),
    null,
    '非书签页 URL 必须拒绝'
  );

  const okEvent = buildEvent(load, {
    seq: 2,
    type: 'X_BOOKMARK_RESPONSE',
    url: 'https://x.com/i/api/graphql/demoHash/Bookmarks?variables=%7B%7D',
    bodyText
  });
  const verified = bridge.verifyEnvelope(okEvent);
  assert.ok(verified, '书签 GraphQL 响应应通过');
  assert.equal(verified.type, 'X_BOOKMARK_RESPONSE');

  // 文件夹时间线 URL 同样放行
  const twitterLoad = loadXBridge({ origin: 'https://twitter.com' });
  assert.ok(twitterLoad.bridge.verifyEnvelope(buildEvent(twitterLoad, {
    seq: 1,
    type: 'X_BOOKMARK_RESPONSE',
    url: 'https://twitter.com/i/api/graphql/demoHash/BookmarkFolderTimeline',
    bodyText,
    origin: 'https://twitter.com'
  })));
});