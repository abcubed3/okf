(function (global) {
  'use strict';

  var PROTOCOL_VERSION = '2026-01-26';
  var MAX_IN_FLIGHT = 4;
  var DEFAULT_REQUEST_TIMEOUT_MS = 30000;

  var nextId = 1;
  var pending = {};
  var hostCapabilities = {};
  var hostContext = {};
  var connected = false;
  var tornDown = false;
  var listenersAttached = false;
  var resizeObserver = null;
  var requestTimeoutMs = DEFAULT_REQUEST_TIMEOUT_MS;
  var appliedHostVarKeys = [];

  var inFlightCount = 0;
  var toolQueue = [];

  var handlers = {
    toolInput: null,
    toolInputPartial: null,
    toolResult: null,
    toolCancelled: null,
    hostContextChanged: null,
  };

  function postToParent(msg) {
    if (global.parent && global.parent !== global) {
      global.parent.postMessage(msg, '*');
    }
  }

  function clearHostThemeOverrides() {
    if (typeof document === 'undefined' || !document.documentElement) return;
    var rootStyle = document.documentElement.style;
    for (var i = 0; i < appliedHostVarKeys.length; i++) {
      rootStyle.removeProperty(appliedHostVarKeys[i]);
    }
    appliedHostVarKeys = [];
  }

  function applyHostContext(ctx) {
    if (!ctx || typeof ctx !== 'object') return;
    hostContext = Object.assign({}, hostContext, ctx);
    if (typeof document === 'undefined' || !document.documentElement) return;

    if (ctx.theme === 'dark' || ctx.theme === 'light') {
      document.documentElement.classList.toggle('dark', ctx.theme === 'dark');
    }

    var rootStyle = document.documentElement.style;
    if (ctx.styles && ctx.styles.variables && typeof ctx.styles.variables === 'object') {
      var vars = ctx.styles.variables;
      for (var key in vars) {
        if (
          Object.prototype.hasOwnProperty.call(vars, key) &&
          key.indexOf('--') === 0 &&
          typeof vars[key] === 'string'
        ) {
          rootStyle.setProperty(key, vars[key]);
          if (appliedHostVarKeys.indexOf(key) === -1) {
            appliedHostVarKeys.push(key);
          }
        }
      }
    }

    if (ctx.containerDimensions && typeof ctx.containerDimensions === 'object') {
      var dims = ctx.containerDimensions;
      if (typeof dims.maxHeight === 'number' && dims.maxHeight > 0) {
        rootStyle.setProperty('--host-max-height', dims.maxHeight + 'px');
        if (document.body && dims.maxHeight < 520) {
          document.body.style.minHeight = '0px';
        }
      }
      if (typeof dims.height === 'number' && dims.height > 0 && document.body) {
        document.body.style.minHeight = '0px';
      }
    }

    if (ctx.safeAreaInsets && typeof ctx.safeAreaInsets === 'object') {
      var insets = ctx.safeAreaInsets;
      var sides = ['top', 'right', 'bottom', 'left'];
      for (var sIdx = 0; sIdx < sides.length; sIdx++) {
        var side = sides[sIdx];
        if (typeof insets[side] === 'number' && insets[side] >= 0) {
          rootStyle.setProperty('--safe-' + side, insets[side] + 'px');
        }
      }
    }
  }

  function sendRequest(method, params) {
    if (tornDown) {
      return Promise.reject(new Error('MCP app resource torn down'));
    }
    if (!global.parent || global.parent === global) {
      return Promise.reject(new Error('No MCP host parent window available'));
    }
    var id = nextId++;
    return new Promise(function (resolve, reject) {
      var timer = setTimeout(function () {
        if (Object.prototype.hasOwnProperty.call(pending, id)) {
          delete pending[id];
          reject(new Error('MCP host request timed out: ' + method));
        }
      }, requestTimeoutMs);
      pending[id] = { resolve: resolve, reject: reject, timer: timer };
      postToParent({
        jsonrpc: '2.0',
        id: id,
        method: method,
        params: params || {},
      });
    });
  }

  function sendNotification(method, params) {
    postToParent({
      jsonrpc: '2.0',
      method: method,
      params: params || {},
    });
  }

  function teardown() {
    tornDown = true;
    if (resizeObserver) {
      resizeObserver.disconnect();
      resizeObserver = null;
    }
    if (listenersAttached && typeof global.removeEventListener === 'function') {
      global.removeEventListener('message', handleMessage);
      listenersAttached = false;
    }
    var err = new Error('MCP app resource torn down');
    var keys = Object.keys(pending);
    for (var i = 0; i < keys.length; i++) {
      var entry = pending[keys[i]];
      delete pending[keys[i]];
      if (entry) {
        if (entry.timer) clearTimeout(entry.timer);
        entry.reject(err);
      }
    }
    while (toolQueue.length > 0) {
      var task = toolQueue.shift();
      if (task && task.reject) task.reject(err);
    }
    inFlightCount = 0;
    connected = false;
  }

  function handleMessage(event) {
    if (global.parent && global.parent !== global && event.source !== global.parent) {
      return;
    }
    var data = event.data;
    if (!data || typeof data !== 'object' || data.jsonrpc !== '2.0') {
      return;
    }

    // Response to an outgoing request
    if (Object.prototype.hasOwnProperty.call(data, 'id') && !data.method) {
      var entry = pending[data.id];
      if (!entry) return;
      delete pending[data.id];
      if (entry.timer) clearTimeout(entry.timer);
      if (data.error) {
        entry.reject(new Error(data.error.message || 'MCP host request failed'));
      } else {
        entry.resolve(data.result);
      }
      return;
    }

    // Incoming request from host
    if (Object.prototype.hasOwnProperty.call(data, 'id') && data.method) {
      if (data.method === 'ping') {
        postToParent({ jsonrpc: '2.0', id: data.id, result: {} });
      } else if (data.method === 'ui/resource-teardown') {
        postToParent({ jsonrpc: '2.0', id: data.id, result: {} });
        teardown();
      } else {
        postToParent({
          jsonrpc: '2.0',
          id: data.id,
          error: { code: -32601, message: 'Method not found: ' + data.method },
        });
      }
      return;
    }

    // Incoming notification from host
    switch (data.method) {
      case 'ui/notifications/tool-input':
        if (handlers.toolInput) handlers.toolInput(data.params || {});
        break;
      case 'ui/notifications/tool-input-partial':
        if (handlers.toolInputPartial) handlers.toolInputPartial(data.params || {});
        break;
      case 'ui/notifications/tool-result':
        if (handlers.toolResult) handlers.toolResult(data.params || {});
        break;
      case 'ui/notifications/tool-cancelled':
        if (handlers.toolCancelled) handlers.toolCancelled(data.params || {});
        break;
      case 'ui/notifications/host-context-changed':
        applyHostContext(data.params || {});
        if (handlers.hostContextChanged) handlers.hostContextChanged(data.params || {});
        break;
      default:
        break;
    }
  }

  function pumpQueue() {
    while (inFlightCount < MAX_IN_FLIGHT && toolQueue.length > 0) {
      var item = toolQueue.shift();
      inFlightCount++;
      (function (task) {
        sendRequest('tools/call', { name: task.name, arguments: task.args || {} })
          .then(function (res) {
            inFlightCount = Math.max(0, inFlightCount - 1);
            pumpQueue();
            task.resolve(res);
          })
          .catch(function (err) {
            inFlightCount = Math.max(0, inFlightCount - 1);
            pumpQueue();
            task.reject(err);
          });
      })(item);
    }
  }

  function setupResizeObserver() {
    if (typeof ResizeObserver === 'undefined' || typeof document === 'undefined' || !document.documentElement) return;
    if (resizeObserver) {
      resizeObserver.disconnect();
      resizeObserver = null;
    }
    var scheduled = false;
    var lastW = 0;
    var lastH = 0;
    resizeObserver = new ResizeObserver(function () {
      if (scheduled) return;
      scheduled = true;
      requestAnimationFrame(function () {
        scheduled = false;
        if (!connected || !resizeObserver || tornDown) return;
        var dims = hostContext && hostContext.containerDimensions;
        if (dims && typeof dims.height === 'number' && dims.height > 0) {
          return;
        }
        var w = Math.ceil(document.documentElement.clientWidth);
        var h = Math.ceil(document.documentElement.scrollHeight);
        if (dims && typeof dims.maxHeight === 'number' && dims.maxHeight > 0) {
          h = Math.min(h, Math.floor(dims.maxHeight));
        }
        if ((w > 0 || h > 0) && (w !== lastW || h !== lastH)) {
          lastW = w;
          lastH = h;
          sendNotification('ui/notifications/size-changed', {
            width: w,
            height: h,
          });
        }
      });
    });
    resizeObserver.observe(document.documentElement);
  }

  function attachListeners() {
    if (listenersAttached) return;
    listenersAttached = true;
    if (typeof global.addEventListener === 'function') {
      global.addEventListener('message', handleMessage);
    }
  }

  function connect() {
    tornDown = false;
    attachListeners();
    if (!global.parent || global.parent === global) {
      connected = true;
      return Promise.resolve({ hostCapabilities: {}, hostContext: {} });
    }
    return sendRequest('ui/initialize', {
      protocolVersion: PROTOCOL_VERSION,
      appInfo: { name: 'okf-mcp-app', version: '1.0.0' },
      appCapabilities: {},
    }).then(function (res) {
      connected = true;
      hostCapabilities = (res && res.hostCapabilities) || {};
      applyHostContext((res && res.hostContext) || {});
      sendNotification('ui/notifications/initialized', {});
      setupResizeObserver();
      return { hostCapabilities: hostCapabilities, hostContext: hostContext };
    });
  }

  function hasCapability(name) {
    if (!global.parent || global.parent === global) return false;
    if (!hostCapabilities || typeof hostCapabilities !== 'object') return false;
    return Boolean(hostCapabilities[name]);
  }

  function callTool(name, args) {
    return new Promise(function (resolve, reject) {
      toolQueue.push({ name: name, args: args || {}, resolve: resolve, reject: reject });
      pumpQueue();
    });
  }

  function readResource(uri) {
    return sendRequest('resources/read', { uri: uri });
  }

  function updateModelContext(text) {
    return sendRequest('ui/update-model-context', {
      content: text ? [{ type: 'text', text: String(text) }] : [],
    });
  }

  function sendMessage(text) {
    return sendRequest('ui/message', {
      role: 'user',
      content: [{ type: 'text', text: String(text) }],
    });
  }

  function openLink(url) {
    var trimmed = String(url || '').trim();
    if (!/^https?:\/\//i.test(trimmed)) {
      return Promise.reject(new Error('Only http:// and https:// URLs are allowed'));
    }
    return sendRequest('ui/open-link', { url: trimmed });
  }

  global.OKFMCPBridge = {
    on: function (eventName, fn) {
      if (Object.prototype.hasOwnProperty.call(handlers, eventName)) {
        handlers[eventName] = fn;
      }
    },
    connect: connect,
    isConnected: function () { return connected; },
    getHostCapabilities: function () { return hostCapabilities; },
    getHostContext: function () { return hostContext; },
    hasCapability: hasCapability,
    clearHostThemeOverrides: clearHostThemeOverrides,
    setRequestTimeoutMs: function (ms) {
      if (typeof ms === 'number' && ms > 0) requestTimeoutMs = ms;
    },
    teardown: teardown,
    callTool: callTool,
    readResource: readResource,
    updateModelContext: updateModelContext,
    sendMessage: sendMessage,
    openLink: openLink,
  };

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = global.OKFMCPBridge;
  }
})(typeof window !== 'undefined' ? window : globalThis);
