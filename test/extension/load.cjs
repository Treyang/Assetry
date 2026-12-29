'use strict';

// 浏览器扩展纯逻辑单测的加载器：用 node:vm 沙箱提供最小浏览器替身，
// 直接加载 browser-extension 下的原脚本（零改动、零依赖、不建 package.json）。

const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { randomBytes } = require('node:crypto');

const REPO_ROOT = path.resolve(__dirname, '..', '..');
const X_BRIDGE_PATH = path.join(REPO_ROOT, 'browser-extension', 'content', 'x-bridge.js');
const BACKGROUND_PATH = path.join(REPO_ROOT, 'browser-extension', 'background.js');
const MANIFEST_PATH = path.join(REPO_ROOT, 'browser-extension', 'manifest.json');
const REAL_MANIFEST = JSON.parse(fs.readFileSync(MANIFEST_PATH, 'utf8'));

// makeAttributeElement 构造只支持 set/get/remove/hasAttribute 的 documentElement 替身。
function makeAttributeElement() {
  const attributes = new Map();
  return {
    attributes,
    setAttribute(name, value) {
      attributes.set(name, String(value));
    },
    getAttribute(name) {
      return attributes.has(name) ? attributes.get(name) : null;
    },
    removeAttribute(name) {
      attributes.delete(name);
    },
    hasAttribute(name) {
      return attributes.has(name);
    }
  };
}

// makeDocument 构造 x-bridge.js 初始化路径需要的最小 document 替身。
function makeDocument() {
  const documentElement = makeAttributeElement();
  return {
    documentElement,
    body: null,
    title: '',
    addEventListener() {},
    removeEventListener() {},
    querySelectorAll() {
      return [];
    },
    createElement() {
      return {
        style: { cssText: '' },
        classList: { add() {}, remove() {} },
        setAttribute() {},
        appendChild() {},
        attachShadow() {
          return { appendChild() {}, querySelector() { return null; } };
        }
      };
    }
  };
}

// makeChromeStub 构造扩展 API 替身：所有监听注册为无操作，消息发送返回已决议 Promise。
function makeChromeStub() {
  return {
    runtime: {
      id: 'a'.repeat(32),
      sendMessage: () => Promise.resolve(),
      onMessage: { addListener() {} }
    },
    tabs: {
      sendMessage: () => Promise.resolve({ ok: true }),
      query: () => Promise.resolve([])
    }
  };
}

// loadXBridge 加载 content/x-bridge.js，返回受控导出与握手信道参数。
function loadXBridge(options = {}) {
  const origin = options.origin || 'https://x.com';
  const document = makeDocument();
  const windowStub = {
    location: {
      origin,
      pathname: options.pathname || '/i/bookmarks',
      href: `${origin}${options.pathname || '/i/bookmarks'}`
    },
    setTimeout() {
      return 0;
    },
    clearTimeout() {},
    addEventListener() {},
    scrollY: 0,
    innerHeight: 800,
    scrollTo() {}
  };

  const sandbox = {
    console,
    window: windowStub,
    document,
    chrome: makeChromeStub(),
    TextEncoder,
    URL,
    URLSearchParams,
    btoa,
    crypto: {
      getRandomValues(view) {
        view.set(randomBytes(view.length));
        return view;
      }
    },
    // 测试门控必须在脚本执行前打开，脚本末尾才会导出内部纯函数。
    __ASSETRY_EXT_TEST__: true
  };
  const context = vm.createContext(sandbox);
  vm.runInContext(fs.readFileSync(X_BRIDGE_PATH, 'utf8'), context, { filename: 'x-bridge.js' });

  let channel = null;
  const handshake = document.documentElement.getAttribute('data-assetry-bridge-init');
  if (handshake) {
    channel = JSON.parse(handshake);
  }
  return {
    bridge: sandbox.__assetryXBridge || null,
    channel,
    context,
    sandbox,
    window: windowStub,
    document
  };
}

// makeStorage 构造 chrome.storage.local 的内存替身。
function makeStorage(initial = {}) {
  const data = { ...initial };
  return {
    data,
    api: {
      get: async (keys) => {
        const out = {};
        const list = Array.isArray(keys) ? keys : [keys];
        for (const key of list) {
          if (Object.prototype.hasOwnProperty.call(data, key)) {
            out[key] = data[key];
          }
        }
        return out;
      },
      set: async (patch) => {
        Object.assign(data, patch);
      },
      remove: async (key) => {
        delete data[key];
      }
    }
  };
}

// makeBackgroundChrome 构造 background.js 需要的完整 chrome 替身并记录可断言调用。
function makeBackgroundChrome(storageApi, calls) {
  return {
    runtime: {
      id: 'a'.repeat(32),
      getManifest: () => REAL_MANIFEST,
      sendMessage: () => Promise.resolve(),
      onInstalled: { addListener() {} },
      onStartup: { addListener() {} },
      onMessage: { addListener() {} }
    },
    storage: { local: storageApi, session: makeStorage().api },
    contextMenus: {
      removeAll(callback) {
        if (typeof callback === 'function') {
          callback();
        }
      },
      create(options, callback) {
        calls.contextMenus.push(options);
        if (typeof callback === 'function') {
          callback();
        }
      },
      onClicked: { addListener(fn) { calls.onClick = fn; } }
    },
    commands: { onCommand: { addListener() {} } },
    permissions: {
      contains: async () => true,
      request: async (request) => {
        calls.permissionRequests.push(request);
        return true;
      }
    },
    tabs: {
      query: () => Promise.resolve([]),
      sendMessage: (tabId, message) => {
        calls.tabs.push({ tabId, message });
        return Promise.resolve({ ok: true });
      }
    },
    action: {
      setTitle: async (options) => {
        calls.titles.push(options && options.title);
      },
      setBadgeBackgroundColor: async () => {},
      setBadgeText: async (options) => {
        calls.badges.push(options && options.text);
      },
      openPopup: async () => {}
    }
  };
}

// loadBackground 在沙箱里加载 background.js，并暴露按需执行的 run 帮助方法。
function loadBackground(options = {}) {
  const storage = makeStorage(options.storage);
  const calls = { tabs: [], titles: [], badges: [], contextMenus: [], permissionRequests: [] };
  const sandbox = {
    console,
    chrome: makeBackgroundChrome(storage.api, calls),
    navigator: { userAgent: options.userAgent || 'Mozilla/5.0 Chrome/140' },
    setTimeout,
    clearTimeout,
    AbortController, AbortSignal, TextDecoder,
    TextEncoder,
    URL,
    URLSearchParams,
    btoa,
    Blob,
    FormData,
    crypto: globalThis.crypto,
    fetch: options.fetch || (async () => {
      throw new Error('测试未注入 fetch：不应发生真实网络请求');
    })
  };
  const context = vm.createContext(sandbox);
  sandbox.importScripts = (name) => vm.runInContext(fs.readFileSync(path.join(path.dirname(BACKGROUND_PATH), name), 'utf8'), context, { filename: name });
  vm.runInContext(fs.readFileSync(BACKGROUND_PATH, 'utf8'), context, { filename: 'background.js' });
  return {
    context,
    sandbox,
    storage,
    calls,
    chrome: sandbox.chrome,
    run: (code) => vm.runInContext(code, context),
    // runAsync 在沙箱内执行一条表达式，并把跨 realm 的 Promise 结果转成宿主普通对象。
    runAsync: async (code) => JSON.parse(JSON.stringify(await vm.runInContext(code, context))),
    // 创建沙箱原生 ArrayBuffer，避免跨 realm 的 TypedArray 兼容问题。
    makeBuffer: (byteLength) => vm.runInContext(`new Uint8Array(${Number(byteLength)}).buffer`, context)
  };
}

module.exports = { loadXBridge, loadBackground };