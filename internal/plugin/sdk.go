package plugin

// HostSDKJS 为插件页同源加载的标准 Host SDK（assetry-plugin://<id>/__host/sdk.js）。
// 暴露 window.assetry：host.info / context / on / kv.* / assets.* / ui.* / notch.*。
// RPC 统一 POST 到同源 /__host/v1/rpc（相对路径，Origin 恒为插件自身源，
// 身份绑定校验由 Go 侧 CallerPage 完成）。
const HostSDKJS = `'use strict';
(function () {
  var handlers = {};
  var ctx = { theme: 'light', locale: 'zh-CN', visible: true };

  function rpc(method, params) {
    return fetch('/__host/v1/rpc', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ method: method, params: params || {} })
    }).then(function (resp) {
      return resp.json().catch(function () { return { ok: false, error: { code: 'host_unavailable', message: 'RPC 响应不可解析' } }; })
        .then(function (body) {
          if (!body || body.ok !== true) {
            var err = (body && body.error) || { code: 'host_unavailable', message: '未知错误' };
            var e = new Error(err.message || err.code);
            e.code = err.code;
            throw e;
          }
          return body.result;
        });
    });
  }

  function emit(name, payload) {
    if (name === 'context' || name === 'theme') {
      if (payload && typeof payload === 'object') {
        for (var k in payload) { if (Object.prototype.hasOwnProperty.call(payload, k)) ctx[k] = payload[k]; }
        if (name === 'theme' && typeof payload === 'string') ctx.theme = payload;
      }
    }
    var list = handlers[name] || [];
    for (var i = 0; i < list.length; i++) {
      try { list[i](payload); } catch (e) { /* 单个订阅者异常不阻断其余订阅者 */ }
    }
  }

  window.addEventListener('assetry:event', function (ev) {
    var d = ev && ev.detail;
    if (d && d.name) emit(d.name, d.payload);
  });
  window.addEventListener('message', function (ev) {
    var d = ev && ev.data;
    if (d && d.__assetryEvent && d.name) emit(d.name, d.payload);
  });
  document.addEventListener('visibilitychange', function () {
    ctx.visible = !document.hidden;
    emit('visibility', { visible: ctx.visible });
  });

  window.assetry = {
    host: {
      info: function () {
        return rpc('host.info', {}).then(function (info) {
          if (info && typeof info === 'object') {
            if (info.theme) ctx.theme = info.theme;
            if (info.locale) ctx.locale = info.locale;
            if (info.hostVersion) ctx.hostVersion = info.hostVersion;
          }
          return info;
        });
      }
    },
    context: function () { return Object.assign({}, ctx); },
    on: function (name, handler) {
      if (!handlers[name]) handlers[name] = [];
      handlers[name].push(handler);
      return function () {
        var list = handlers[name] || [];
        var idx = list.indexOf(handler);
        if (idx >= 0) list.splice(idx, 1);
      };
    },
    kv: {
      get: function (key) { return rpc('kv.get', { key: key }); },
      set: function (key, value, ifRevision) {
        var p = { key: key, value: value };
        if (typeof ifRevision === 'number') p.ifRevision = ifRevision;
        return rpc('kv.set', p);
      },
      delete: function (key) { return rpc('kv.delete', { key: key }); },
      list: function (prefix) { return rpc('kv.list', { prefix: prefix || '' }); },
      transact: function (ops, ifRevision) {
        var p = { ops: ops };
        if (typeof ifRevision === 'number') p.ifRevision = ifRevision;
        return rpc('kv.transact', p);
      }
    },
    assets: {
      search: function (req) { return rpc('assets.search', req || {}); },
      get: function (uid) { return rpc('assets.get', { uid: uid }); },
      readText: function (uid) { return rpc('assets.readText', { uid: uid }); },
      mediaUrl: function (uid, route) {
        return '/__media/' + (route === 'thumb' ? 'thumb' : 'item') + '/' + encodeURIComponent(uid);
      },
      createText: function (req) { return rpc('assets.createText', req || {}); },
      updateText: function (req) { return rpc('assets.updateText', req || {}); }
    },
    ui: {
      toast: function (text) { return rpc('ui.toast', { text: text }); },
      openItem: function (uid) { return rpc('ui.openItem', { uid: uid }); },
      openSidebarPage: function (pageId) { return rpc('ui.openSidebarPage', { pageId: pageId }); },
      close: function () { return rpc('ui.close', {}); },
      resize: function (height) { return rpc('ui.resize', { height: height }); }
    },
    notch: {
      setBadge: function (key, count) { return rpc('notch.setBadge', { key: key, count: count }); },
      setSummary: function (key, summary, progress) {
        var p = { key: key, summary: summary };
        if (typeof progress === 'number') p.progress = progress;
        return rpc('notch.setSummary', p);
      }
    }
  };
})();
`
