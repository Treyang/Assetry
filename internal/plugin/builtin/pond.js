'use strict';
(function () {
  const host = window.assetry, root = document.documentElement;
  const media = window.matchMedia('(prefers-color-scheme: dark)');
  let prefs = {}, revision = 0;
  function apply(info) {
    prefs = { ...prefs, ...info };
    const dark = prefs.themeMode === 'system' ? media.matches : prefs.theme === 'dark';
    root.dataset.theme = dark ? 'dark' : 'light';
    const size = Math.min(18, Math.max(10, Number(prefs.fontSizePx) || 13)) * (Number(prefs.fontScale) || 1);
    root.style.setProperty('--ds-ui-font-size', size + 'px');
    root.style.fontSize = size + 'px';
    const family = (prefs.fontFamily || '').replaceAll('"', '').trim();
    root.style.setProperty('--ds-ui-font-family', (family ? '"' + family + '", ' : '') + 'inter-variable, system-ui, -apple-system, "PingFang SC", sans-serif');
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
  window.addEventListener('assetry:mini-visibility', ev => { if (ev.detail.visible) refresh(); });
  media.addEventListener('change', () => apply(prefs));
  refresh();
})();
