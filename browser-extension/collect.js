'use strict';

const isHttpUrl = (s) => { try { return ['http:', 'https:'].includes(new URL(s).protocol); } catch (_) { return false; } };

// 仅对公开域名申请单站权限，禁止把网页提供的地址当成本机服务读取。
function publicSitePattern(raw) {
  if (!isHttpUrl(raw)) return '';
  const u = new URL(raw), host = u.hostname.replace(/\.$/, '');
  if (u.username || u.password || !host.includes('.') || /(^|\.)(localhost|local|internal|lan|home|localdomain)$|^\[|^\d+\.\d+\.\d+\.\d+$/i.test(host)) return '';
  return u.protocol + '//' + u.hostname + '/*';
}

function isPlatformHost(host, platforms) {
  const h = String(host || '').toLowerCase().replace(/\.$/, '');
  if (!h || !Array.isArray(platforms)) return false;
  return platforms.some((p) => Array.isArray(p?.hosts) && p.hosts.some((d) => {
    const base = String(d || '').toLowerCase().replace(/\.$/, '');
    return base && (h === base || h.endsWith('.' + base));
  }));
}

function findPlatformForHost(host, platforms) {
  const h = String(host || '').toLowerCase().replace(/\.$/, '');
  if (!h || !Array.isArray(platforms)) return null;
  return platforms.find((p) => Array.isArray(p?.hosts) && p.hosts.some((d) => {
    const base = String(d || '').toLowerCase().replace(/\.$/, '');
    return base && (h === base || h.endsWith('.' + base));
  })) || null;
}

// 以独立函数注入当前标签页的隔离环境。链接 HTML 只在惰性模板中读取，不挂入页面。
function readPageContent(expected, source, html, allowVideoCover = false) {
  if (location.href !== expected) return { error: '页面已切换，请重新收集' };
  let doc = document;
  if (html !== null) {
    const template = document.createElement('template');
    template.innerHTML = html;
    doc = template.content;
  }
  const clean = (v) => (v || '').replace(/\s+/g, ' ').trim();
  const meta = (name) => clean(doc.querySelector('meta[property="' + name + '"],meta[name="' + name + '"]')?.content);
  const title = (meta('og:title') || clean(doc.querySelector('h1')?.textContent) || clean(doc.querySelector('title')?.textContent) || new URL(source).hostname).slice(0, 240);
  const url = (raw) => {
    if (!raw) return '';
    try {
      const u = new URL(raw, source);
      return /^https?:$/.test(u.protocol) && !u.username && !u.password ? u.href : '';
    } catch { return ''; }
  };
  const articles = doc.querySelectorAll('article');
  const root = doc.querySelector('[itemprop="articleBody"]') || (articles.length === 1 && articles[0]) || doc.querySelector('main,[role="main"]') || doc.body || doc;
  const ignored = 'header,footer,nav,aside,form,script,style,noscript,[hidden],[aria-hidden="true"],[contenteditable],.advertisement,.related,.comments,[role="navigation"]';
  const visible = (el) => !el.closest(ignored) && (html !== null || el.getClientRects().length > 0);
  const text = [...root.querySelectorAll('p,h2,h3,pre,blockquote,li')].filter((el) =>
    visible(el) && !el.querySelector('p,pre,blockquote,li') && (!el.closest('li') || root.matches?.('article')) && !el.matches('li:has(a:only-child)')
  ).map((el) => clean(html === null ? el.innerText : el.textContent)).filter(Boolean).join('\n\n');
  const isPin = /(^|\.)pinterest\.[a-z.]+$/i.test(new URL(source).hostname) && /^\/pin\//.test(new URL(source).pathname);
  const denied = /^(access denied|just a moment|sign in|log in|登录|安全验证)/i.test(title) || doc.querySelector('input[type="password"]') && !doc.querySelector('article');
  if (denied) return { error: '页面需要登录或验证，请打开目标页后再试' };
  const items = [], seen = new Set();
  let unsupported = false;
  const cover = meta('og:image:secure_url') || meta('og:image') || meta('twitter:image');
  const coverUrl = url(cover);
  function add(kind, raw, label, posterRaw = '') {
    const isStreamOrTemp = /^(blob:|data:video)|\.(m3u8|mpd)([?#]|$)/i.test(raw || '');
    if (kind === 'video' && allowVideoCover) {
      const posterUrl = url(posterRaw) || coverUrl;
      const coverKey = 'video-cover:' + (posterUrl || source);
      if (seen.has(coverKey)) return;
      seen.add(coverKey);
    }
    if (kind === 'video' && (isStreamOrTemp || !raw)) {
      if (allowVideoCover) {
        const posterUrl = url(posterRaw) || coverUrl;
        items.push({ kind: 'video', mediaUrl: '', posterUrl, title: clean(label).slice(0, 160) || title, sourceUrl: source });
        return;
      }
      unsupported = true;
      return;
    }
    const mediaUrl = url(raw);
    if (!mediaUrl || seen.has(mediaUrl) || /\.(m3u8|mpd|svg|ico)([?#]|$)/i.test(mediaUrl)) return;
    seen.add(mediaUrl);
    const entry = { kind, mediaUrl, title: clean(label).slice(0, 160) || new URL(mediaUrl).pathname.split('/').pop() || title, sourceUrl: source };
    if (kind === 'video') {
      const posterUrl = url(posterRaw) || coverUrl;
      if (posterUrl) entry.posterUrl = posterUrl;
    }
    items.push(entry);
  }
  const video = meta('og:video:secure_url') || meta('og:video');
  if (video && (/^video\//.test(meta('og:video:type')) || /\.(mp4|mov|webm|m4v|m3u8|mpd)([?#]|$)/i.test(video))) add('video', video, '', cover);
  if (isPin && !items.length && cover && /\.pinimg\.com$/i.test(new URL(coverUrl || source).hostname)) add('image', cover);
  if (isPin && !items.length) {
    const image = doc.querySelector('[data-test-id="pin-closeup-image"] img, img[data-test-id="pin-closeup-image"]');
    if (image) add('image', image.currentSrc || image.getAttribute('src'));
    if (!items.length) return { error: '未能读取这件作品，请打开作品详情后再试' };
  }
  if (!isPin) {
    for (const el of root.querySelectorAll('img,video')) {
      if (!visible(el) || el.closest('[class*="avatar" i],[class*="logo" i],[role="banner"]')) continue;
      if (el.localName === 'video') {
        add('video', el.currentSrc || el.getAttribute('src') || el.querySelector('source')?.getAttribute('src'), el.title, el.getAttribute?.('poster') || cover);
        continue;
      }
      const w = el.naturalWidth || Number(el.getAttribute('width')), h = el.naturalHeight || Number(el.getAttribute('height'));
      if ((w && w < 96) || (h && h < 80)) continue;
      const largest = (el.getAttribute('srcset') || '').split(',').map((x) => x.trim().split(/\s+/)).sort((a, b) => parseFloat(b[1]) - parseFloat(a[1]))[0][0];
      const raw = largest || el.getAttribute('data-original') || el.getAttribute('data-src') || el.currentSrc || el.getAttribute('src');
      if (!/(?:^|[\/_-])(logo|avatar|favicon|sprite|tracking|pixel|icon)[._/-]/i.test(raw || '')) add('image', raw, el.alt);
      if (items.length > 80) return { error: '页面内容较多，请打开具体作品后再收集' };
    }
  }
  if (!unsupported && !items.length && cover && !text && !/logo|favicon|avatar/i.test(cover) && (meta('og:title') || meta('og:description') || /^(photo|image)/.test(meta('og:type')))) add('image', cover);
  let body = isPin ? meta('og:description') : text;
  if (!isPin && !body && items.length <= 1 && root.matches?.('article,main,[itemprop="articleBody"]')) {
    const copy = root.cloneNode(true);
    copy.querySelectorAll(ignored + ',h1,button,a').forEach((n) => n.remove());
    body = clean(copy.textContent);
  }
  if (!body && items.length === 1) body = meta('og:description') || meta('description');
  if (unsupported && !items.length) return { error: '页面媒体使用临时地址或流媒体，无法直接保存。可选中文字后右键收集' };
  if (body.length > 240000) return { error: '正文过长，请选中需要的部分收集' };
  if (items.length === 1) Object.assign(items[0], { title, note: body });
  else if (body) items.unshift({ kind: 'note', title, body, sourceUrl: source });
  return { title, items, source };
}

// 只读取用户点选的目标，不携带站点凭据，不跟随到未授权的其他来源。
async function inspectContent(tab, target, options = {}) {
  if (!tab?.id || !isHttpUrl(tab.url)) throw new Error('此页面不支持收集，请切换到普通网页');
  let html = null;
  const source = target || tab.url;
  if (target) {
    const u = new URL(target);
    if (!publicSitePattern(target)) throw new Error('请选择公开的网页链接');
    if (u.origin !== new URL(tab.url).origin && !await requestMediaSiteAccess(target)) throw new Error('未授权读取目标网站，请打开目标页后收集');
    let r;
    try { r = await fetch(target, { credentials: 'omit', redirect: 'error', signal: AbortSignal.timeout(15000) }); }
    catch { throw new Error('无法直接读取链接，请打开目标页后收集'); }
    if (!r.ok) throw new Error('目标页返回 HTTP ' + r.status + '，请打开目标页后再收集');
    const type = (r.headers.get('content-type') || '').split(';')[0].trim().toLowerCase();
    if (/^(image|video)\//.test(type)) {
      await r.body?.cancel();
      const title = u.pathname.split('/').pop() || u.hostname;
      return { title, source, items: [{ kind: type.split('/')[0], title, mediaUrl: source, sourceUrl: source }] };
    }
    if (type !== 'text/html' && type !== 'application/xhtml+xml') throw new Error('链接没有指向可收集的网页、图片或视频');
    const reader = r.body.getReader(), decoder = new TextDecoder();
    let size = 0;
    html = '';
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      if ((size += value.length) > 4 * 1024 * 1024) {
        await reader.cancel();
        throw new Error('目标页过大，请打开后收集');
      }
      html += decoder.decode(value, { stream: true });
    }
    html += decoder.decode();
  }
  const scriptArgs = options.allowVideoCover ? [tab.url, source, html, true] : [tab.url, source, html];
  const [frame] = await chrome.scripting.executeScript({ target: { tabId: tab.id }, func: readPageContent, args: scriptArgs });
  const result = frame?.result;
  if (result?.error || !result?.items?.length) throw new Error(result?.error || '未找到可保存的正文、图片或视频，请打开具体作品后重试');
  return result;
}

async function saveContent(items, destination = 'asset', tags = [], options = {}) {
  if (!items?.length) throw new Error('请先选择内容');
  const status = await checkBridgeStatus();
  if (!status.paired || status.libraryStatus !== 'ready') throw new Error(status.errorMessage || '请先连接可写的资产库');
  if (!status.contentClip) throw new Error('桌面端需要更新才能收集内容，请安装新版 assetry');
  const failed = [];
  let error = '';
  for (const item of items) {
    const result = await clipToAssetry({ ...item, destination, tags }, { quiet: true });
    if (!result.ok) {
      failed.push(item);
      error = result.error;
    }
  }
  const count = items.length - failed.length;
  const message = failed.length ? '成功 ' + count + ' 项，失败 ' + failed.length + ' 项。' + error :
    '已' + (destination === 'collection' ? '收藏' : '收集') + ' ' + count + ' 项';
  await setFeedback(failed.length ? 'error' : 'success', message, '', options);
  return { ok: !failed.length, error: failed.length ? message : '', failed };
}

const pendingKey = (tabId) => 'assetry_pick_' + tabId;
async function collectFromTab(tab, target = '') {
  const options = { tabId: tab?.id, showPageToast: isXUrl(tab?.url), openPopupOnError: true };
  try {
    // 跨站授权要在右键手势内发起，不能先等待存储操作。
    const data = await inspectContent(tab, target);
    await chrome.storage.session.remove(pendingKey(tab.id));
    if (data.items.length === 1) return await saveContent(data.items, 'asset', [], options);
    await chrome.storage.session.set({ [pendingKey(tab.id)]: { data, url: tab.url, at: Date.now() } });
    await setFeedback('info', '请选择要收集的内容');
    try { await chrome.action.openPopup(); }
    catch { await setFeedback('warn', '请点击扩展图标选择要收集的内容'); }
    return { ok: true, choosing: true };
  } catch (err) {
    if (tab?.id) await chrome.storage.session.remove(pendingKey(tab.id));
    await setFeedback('error', '未收集。' + err.message, '', options);
    return { ok: false, error: err.message };
  }
}
