'use strict';
(function () {
  const host = window.assetry, root = document.documentElement;
  const media = window.matchMedia('(prefers-color-scheme: dark)');
  let prefs = {}, revision = 0;
  function apply(info) {
    prefs = { ...prefs, ...info };
    const dark = prefs.themeMode === 'system' ? media.matches : prefs.theme === 'dark';
    root.dataset.theme = dark ? 'dark' : 'light';
    root.style.colorScheme = prefs.themeMode === 'system' ? 'light dark' : (dark ? 'dark' : 'light');
    // 与主窗 theme.ts 使用同一基准字号规则：fontSizePx 已折算完毕，禁止再乘 fontScale 造成双倍缩放。
    const rawPx = Number(prefs.fontSizePx);
    const scale = Number(prefs.fontScale);
    const size = Number.isFinite(rawPx) && rawPx > 0
      ? Math.min(18, Math.max(10, Math.round(rawPx)))
      : Math.min(18, Math.max(10, Math.round(13 * (Number.isFinite(scale) && scale > 0 ? scale : 1))));
    root.style.setProperty('--ds-ui-font-size', size + 'px');
    root.style.fontSize = size + 'px';
    const family = (prefs.fontFamily || '').replaceAll('"', '').trim();
    root.style.setProperty('--ds-ui-font-family', family ? '"' + family + '", inter-variable, ui-sans-serif, system-ui, -apple-system, "PingFang SC", sans-serif' : 'inter-variable, ui-sans-serif, system-ui, -apple-system, "SF Pro Text", "PingFang SC", "Segoe UI", sans-serif');
    const tone = prefs.accentTone || 'orange';
    const preset = /^[a-z]+$/.test(tone) && getComputedStyle(root).getPropertyValue('--ds-' + tone + '-contrast');
    const hex = /^#[\da-f]{6}$/i.test(prefs.accentHex) ? prefs.accentHex : '#0078d6';
    root.dataset.accent = preset ? tone : 'custom';
    const custom = { '': hex, '-contrast': '#fff', '-tint': 'color-mix(in oklch, ' + hex + (dark ? ' 16%' : ' 12%') + ', transparent)', '-border': 'color-mix(in oklch, ' + hex + ' 45%, transparent)' };
    for (const suffix in custom) root.style.setProperty('--accent-hue' + suffix, preset ? 'var(--ds-' + tone + suffix + ')' : custom[suffix]);
  }
  function refresh() {
    const seq = ++revision;
    host.host.info().then(info => { if (seq === revision) apply(info); }).catch(err => console.error('读取主窗外观失败', err));
  }
  host.on('theme', info => { revision++; apply(typeof info === 'string' ? { theme: info } : info); });
  host.on('context', info => { if (info && typeof info === 'object' && ('fontSizePx' in info || 'fontFamily' in info || 'theme' in info)) { revision++; apply(info); } });
  window.addEventListener('assetry:mini-visibility', ev => { if (ev.detail.visible) refresh(); });
  media.addEventListener('change', () => apply(prefs));
  refresh();
})();
