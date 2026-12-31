'use strict';

/* =========================================================
   hq-IPlauncher · 内嵌管理界面脚本
   零依赖，纯 DOM API。所有来自 API 的字符串一律走 textContent，
   innerHTML 仅用于脚本内自有的 SVG 图标常量。
   ========================================================= */

(function () {
  /* -------------------------------------------------------
     常量
     ------------------------------------------------------- */
  var STATUS_TEXT = { idle: '未运行', running: '运行中', connecting: '连接中', error: '出错' };
  var PROTO_TEXT = { tcp: 'TCP', udp: 'UDP', both: 'TCP+UDP' };
  var BADGE_TEXT = { tcp: 'TCP', udp: 'UDP', both: 'BOTH' };
  var ACCENTS = ['indigo', 'violet', 'cyan', 'green', 'orange', 'red'];
  var PRESETS = [
    { name: '远程桌面', port: 3389, proto: 'tcp' },
    { name: 'SSH', port: 22, proto: 'tcp' },
    { name: 'VNC', port: 5900, proto: 'tcp' },
    { name: 'HTTP', port: 80, proto: 'tcp' },
    { name: 'HTTPS', port: 443, proto: 'tcp' },
    { name: 'Minecraft', port: 25565, proto: 'both' }
  ];

  var SVG_OPEN = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">';
  var ICONS = {
    check: SVG_OPEN + '<path d="M4.5 12.5l5 5 10-11"/></svg>',
    alert: SVG_OPEN + '<path d="M12 4.5 21 19.5H3z"/><path d="M12 10v4.5"/><circle cx="12" cy="17.4" r="0.9" fill="currentColor" stroke="none"/></svg>',
    info: SVG_OPEN + '<circle cx="12" cy="12" r="8.4"/><path d="M12 11v5.4"/><circle cx="12" cy="7.9" r="0.9" fill="currentColor" stroke="none"/></svg>',
    copy: SVG_OPEN + '<rect x="9" y="9" width="11.5" height="11.5" rx="2.6"/><path d="M15.2 5.6A2.6 2.6 0 0 0 12.6 3H6.1A2.6 2.6 0 0 0 3.5 5.6v6.5a2.6 2.6 0 0 0 2.6 2.6"/></svg>',
    edit: SVG_OPEN + '<path d="M4 20h4L19 9a2.6 2.6 0 0 0-3.7-3.7L4.3 16.3 4 20Z"/><path d="M14.5 6.5 17.5 9.5"/></svg>',
    trash: SVG_OPEN + '<path d="M4.5 7h15"/><path d="M9.5 7V5.2A1.2 1.2 0 0 1 10.7 4h2.6a1.2 1.2 0 0 1 1.2 1.2V7"/><path d="M6.5 7l.9 12a2 2 0 0 0 2 1.9h5.2a2 2 0 0 0 2-1.9L17.5 7"/></svg>',
    plus: SVG_OPEN + '<path d="M12 5v14M5 12h14"/></svg>',
    close: SVG_OPEN + '<path d="M6 6l12 12M18 6L6 18"/></svg>',
    play: '<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M8.5 5.4c0-.9 1-1.5 1.8-1l8.4 5.3a1.2 1.2 0 0 1 0 2l-8.4 5.4c-.8.5-1.8-.1-1.8-1z"/></svg>',
    stop: '<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><rect x="6.2" y="6.2" width="11.6" height="11.6" rx="2.2"/></svg>',
    refresh: SVG_OPEN + '<path d="M20 11.5a8 8 0 1 0-2.4 6.1"/><path d="M20 5.5v6h-6"/></svg>',
    download: SVG_OPEN + '<path d="M12 4v10.5"/><path d="M7.8 10.8 12 15l4.2-4.2"/><path d="M5 19h14"/></svg>',
    eye: SVG_OPEN + '<path d="M2.6 12S6 6.2 12 6.2 21.4 12 21.4 12 18 17.8 12 17.8 2.6 12 2.6 12Z"/><circle cx="12" cy="12" r="2.8"/></svg>',
    eyeOff: SVG_OPEN + '<path d="M4 4l16 16"/><path d="M9.6 5.6A9.6 9.6 0 0 1 12 5.4c6 0 9.4 6.6 9.4 6.6a17 17 0 0 1-3 3.8"/><path d="M6.4 7.6A16.6 16.6 0 0 0 2.6 12S6 18.6 12 18.6a9.7 9.7 0 0 0 3.4-.6"/><path d="M9.9 9.9a3 3 0 0 0 4.2 4.2"/></svg>',
    link: SVG_OPEN + '<path d="M10.5 13.5a3.6 3.6 0 0 0 5.1 0l2.4-2.4a3.6 3.6 0 0 0-5.1-5.1l-1 1"/><path d="M13.5 10.5a3.6 3.6 0 0 0-5.1 0L6 12.9a3.6 3.6 0 0 0 5.1 5.1l1-1"/></svg>',
    gear: SVG_OPEN + '<circle cx="12" cy="12" r="3.1"/><path d="M19.2 14.6a1.6 1.6 0 0 0 .32 1.76l.06.06a1.9 1.9 0 1 1-2.69 2.69l-.06-.06a1.6 1.6 0 0 0-1.76-.32 1.6 1.6 0 0 0-.96 1.46v.18a1.9 1.9 0 1 1-3.8 0v-.1a1.6 1.6 0 0 0-1.05-1.46 1.6 1.6 0 0 0-1.76.32l-.06.06a1.9 1.9 0 1 1-2.69-2.69l.06-.06a1.6 1.6 0 0 0 .32-1.76 1.6 1.6 0 0 0-1.46-.96H4.1a1.9 1.9 0 1 1 0-3.8h.1a1.6 1.6 0 0 0 1.46-1.05 1.6 1.6 0 0 0-.32-1.76l-.06-.06a1.9 1.9 0 1 1 2.69-2.69l.06.06a1.6 1.6 0 0 0 1.76.32h.08A1.6 1.6 0 0 0 10.83 4.1V3.9a1.9 1.9 0 1 1 3.8 0v.1a1.6 1.6 0 0 0 .96 1.46 1.6 1.6 0 0 0 1.76-.32l.06-.06a1.9 1.9 0 1 1 2.69 2.69l-.06.06a1.6 1.6 0 0 0-.32 1.76v.08a1.6 1.6 0 0 0 1.46.96h.18a1.9 1.9 0 1 1 0 3.8h-.1a1.6 1.6 0 0 0-1.46.96Z"/></svg>'
  };

  /* -------------------------------------------------------
     运行时状态
     ------------------------------------------------------- */
  var store = {
    data: null,
    csrf: '',
    panel: null,
    tunnelItems: new Map(),
    roleSig: '',
    logsOpen: false,
    refreshing: false,
    refreshPromise: null,
    netError: '',
    netFails: 0,
    pollStopped: false,
    panels: null,
    pending: { theme: '', accent: '' },
    lastFocused: null,
    logBusy: false
  };

  var ui = {
    p2pProto: 'both',
    relayRole: 'server',
    relayRoleTouched: false
  };

  /* -------------------------------------------------------
     DOM 工具
     ------------------------------------------------------- */
  function $id(id) {
    return document.getElementById(id);
  }

  function append(node, child) {
    if (child === null || child === undefined || child === false) return;
    if (Array.isArray(child)) {
      child.forEach(function (c) { append(node, c); });
      return;
    }
    if (child instanceof Node) {
      node.appendChild(child);
      return;
    }
    node.appendChild(document.createTextNode(String(child)));
  }

  function el(tag, attrs) {
    var node = document.createElement(tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (key) {
        var val = attrs[key];
        if (val === null || val === undefined || val === false) return;
        if (key === 'class') { node.className = val; return; }
        if (key === 'text') { node.textContent = String(val); return; }
        if (key === 'html') { node.innerHTML = val; return; }
        if (key === 'dataset') {
          Object.keys(val).forEach(function (dk) { node.dataset[dk] = val[dk]; });
          return;
        }
        if (key === 'style') { node.style.cssText = String(val); return; }
        if (key.indexOf('on') === 0 && typeof val === 'function') {
          node.addEventListener(key.slice(2).toLowerCase(), val);
          return;
        }
        if (val === true) { node.setAttribute(key, ''); return; }
        node.setAttribute(key, String(val));
      });
    }
    for (var i = 2; i < arguments.length; i++) append(node, arguments[i]);
    return node;
  }

  function iconEl(name, extra) {
    var span = document.createElement('span');
    span.className = 'ico' + (extra ? ' ' + extra : '');
    span.setAttribute('aria-hidden', 'true');
    span.innerHTML = ICONS[name] || '';
    return span;
  }

  function sleep(ms) {
    return new Promise(function (resolve) { setTimeout(resolve, ms); });
  }

  /* -------------------------------------------------------
     API
     ------------------------------------------------------- */
  function csrfToken() {
    return store.csrf || (store.data && store.data.csrf) || '';
  }

  function apiGet(path) {
    return fetch(path, {
      method: 'GET',
      cache: 'no-store',
      headers: { 'Accept': 'application/json' }
    }).then(parseResponse);
  }

  function apiSend(method, path, body) {
    var headers = { 'Accept': 'application/json', 'X-HQ-Token': csrfToken() };
    var init = { method: method, headers: headers };
    if (body !== undefined && body !== null) {
      headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(body);
    }
    return fetch(path, init).then(parseResponse);
  }

  function parseResponse(res) {
    return res.text().then(function (text) {
      var data = null;
      if (text) {
        try { data = JSON.parse(text); } catch (e) { data = null; }
      }
      if (!res.ok) {
        var msg = (data && data.error) ? data.error : ('请求失败（HTTP ' + res.status + '）');
        throw new Error(msg);
      }
      if (data && data.error) throw new Error(data.error);
      return data || {};
    });
  }

  function refresh() {
    // 并发调用方（1 秒轮询与 runPrimary 操作后的刷新）复用同一个在途请求：
    // 旧实现直接返回 Promise.resolve()，会让操作成功后的状态回填拿到旧快照。
    if (store.refreshing && store.refreshPromise) return store.refreshPromise;
    store.refreshing = true;
    store.refreshPromise = apiGet('/api/state').then(function (data) {
      store.data = data || {};
      store.csrf = store.data.csrf || store.csrf;
      store.netError = '';
      store.netFails = 0;
      hideConsoleHint();
      removeOfflineOverlay();
      applyServerPrefs(store.data);
      render();
    }).catch(function (err) {
      store.netFails = (store.netFails || 0) + 1;
      store.netError = (err && err.message) ? err.message : '无法连接本地服务';
      showConsoleHint('无法连接本地服务，请确认 hq-IPlauncher 仍在运行；如已退出请重新启动程序', store.netError);
      renderStatus(store.data);
      if (store.netFails >= 3) showOfflineOverlay();
    }).then(function () {
      store.refreshing = false;
      store.refreshPromise = null;
    });
    return store.refreshPromise;
  }

  /* -------------------------------------------------------
     主题 / 强调色
     ------------------------------------------------------- */
  function applyTheme(theme) {
    var t = theme === 'light' ? 'light' : 'dark';
    document.documentElement.dataset.theme = t;
    try { localStorage.setItem('hq.theme', t); } catch (e) { /* 忽略 */ }
  }

  function applyAccent(accent) {
    var a = ACCENTS.indexOf(accent) >= 0 ? accent : 'indigo';
    document.documentElement.dataset.accent = a;
    var dots = document.querySelectorAll('.accent-dot');
    Array.prototype.forEach.call(dots, function (dot) {
      dot.setAttribute('aria-pressed', dot.dataset.accent === a ? 'true' : 'false');
    });
    try { localStorage.setItem('hq.accent', a); } catch (e) { /* 忽略 */ }
  }

  function applyServerPrefs(s) {
    if (!s) return;
    if (store.pending.theme) {
      if (s.theme === store.pending.theme) store.pending.theme = '';
    } else if (s.theme && document.documentElement.dataset.theme !== s.theme) {
      applyTheme(s.theme);
    }
    if (store.pending.accent) {
      if (s.accent === store.pending.accent) store.pending.accent = '';
    } else if (s.accent && document.documentElement.dataset.accent !== s.accent) {
      applyAccent(s.accent);
    }
  }

  /* -------------------------------------------------------
     Toast
     ------------------------------------------------------- */
  function toast(message, type) {
    var box = $id('toasts');
    if (!box) return;
    var kind = type === 'error' ? 'error' : (type === 'info' ? 'info' : 'success');
    var iconName = kind === 'error' ? 'alert' : (kind === 'info' ? 'info' : 'check');
    var node = el('div', { class: 'toast toast-' + kind, role: kind === 'error' ? 'alert' : 'status' },
      el('span', { class: 'toast-ico' }, iconEl(iconName)),
      el('span', { class: 'toast-text', text: String(message == null ? '' : message) })
    );
    box.appendChild(node);
    while (box.children.length > 4) box.firstElementChild.remove();
    setTimeout(function () {
      node.classList.add('is-leaving');
      setTimeout(function () { node.remove(); }, 220);
    }, 3200);
  }

  /* -------------------------------------------------------
     剪贴板
     ------------------------------------------------------- */
  function copyText(value) {
    var text = String(value == null ? '' : value);
    if (!text) return Promise.resolve(false);
    if (navigator.clipboard && navigator.clipboard.writeText) {
      return navigator.clipboard.writeText(text).then(function () {
        return true;
      }).catch(function () {
        return legacyCopy(text);
      });
    }
    return Promise.resolve(legacyCopy(text));
  }

  function legacyCopy(text) {
    try {
      var ta = document.createElement('textarea');
      ta.value = text;
      ta.setAttribute('readonly', '');
      ta.style.position = 'fixed';
      ta.style.top = '-1000px';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      ta.setSelectionRange(0, text.length);
      var ok = document.execCommand('copy');
      ta.remove();
      return ok;
    } catch (e) {
      return false;
    }
  }

  function copyWithToast(value, okText) {
    copyText(value).then(function (ok) {
      if (ok) toast(okText || '已复制', 'success');
      else toast('复制失败，请手动选中后复制', 'error');
    });
  }

  /* -------------------------------------------------------
     格式化
     ------------------------------------------------------- */
  function num(value, fallback) {
    var n = Number(value);
    return isFinite(n) && n > 0 ? n : (fallback || 0);
  }

  function formatBytes(bytes) {
    var v = Number(bytes);
    if (!isFinite(v) || v < 0) v = 0;
    if (v < 1024) return v.toFixed(1) + ' B';
    var units = ['KB', 'MB', 'GB', 'TB'];
    var i = -1;
    do {
      v = v / 1024;
      i += 1;
    } while (v >= 1024 && i < units.length - 1);
    return v.toFixed(1) + ' ' + units[i];
  }

  function formatDuration(seconds) {
    var total = Number(seconds);
    if (!isFinite(total) || total < 0) total = 0;
    total = Math.floor(total);
    var h = Math.floor(total / 3600);
    var m = Math.floor((total % 3600) / 60);
    var s = total % 60;
    if (h > 0) return h + ' 小时 ' + m + ' 分';
    if (m > 0) return m + ' 分 ' + s + ' 秒';
    return s + ' 秒';
  }

  function formatAddr(ip, start, end) {
    var host = ip || '公网 IP 待探测';
    var s = start === undefined || start === null || start === '' ? '—' : start;
    if (end && end !== start) return host + ':' + s + '-' + end;
    return host + ':' + s;
  }

  function tunnelPortText(t) {
    if (!t) return '—';
    if (t.portMode === 'range' && t.portStart !== t.portEnd) return t.portStart + ' - ' + t.portEnd;
    if (t.portStart) return String(t.portStart);
    if (t.port) return String(t.port);
    return '—';
  }

  function countdownText(expiresAt) {
    var at = Number(expiresAt);
    if (!isFinite(at) || at <= 0) return null;
    var left = at * 1000 - Date.now();
    if (left <= 0) return { text: '已过期，请重新生成', expired: true };
    var total = Math.floor(left / 1000);
    var mm = String(Math.floor(total / 60)).padStart(2, '0');
    var ss = String(total % 60).padStart(2, '0');
    return { text: '有效期剩余 ' + mm + ':' + ss, expired: false };
  }

  function checkPort(raw) {
    var v = String(raw === null || raw === undefined ? '' : raw).trim();
    if (!v) return '请输入端口';
    if (!/^[0-9]+$/.test(v)) return '端口必须是数字';
    var n = Number(v);
    if (!(n >= 1 && n <= 65535)) return '端口需在 1-65535 之间';
    return '';
  }

  /* -------------------------------------------------------
     表单控件工厂
     ------------------------------------------------------- */
  function portField(opts) {
    var attrs = {
      type: 'number',
      class: 'input mono',
      inputmode: 'numeric',
      min: '1',
      max: '65535',
      step: '1',
      placeholder: opts.placeholder || '25565',
      value: opts.value === null || opts.value === undefined || opts.value === '' ? '' : String(opts.value)
    };
    if (opts.id) attrs.id = opts.id;
    var input = el('input', attrs);
    var err = el('p', { class: 'field-error', hidden: true });
    var node = el('div', { class: 'field' });
    if (opts.label) node.appendChild(el('label', { class: 'label', for: opts.id || '', text: opts.label }));
    node.appendChild(input);
    if (opts.hint) node.appendChild(el('p', { class: 'hint', text: opts.hint }));
    node.appendChild(err);

    var api = {
      node: node,
      input: input,
      err: err,
      setError: function (msg) {
        if (msg) {
          input.classList.add('is-invalid');
          input.setAttribute('aria-invalid', 'true');
          err.textContent = msg;
          err.hidden = false;
        } else {
          input.classList.remove('is-invalid');
          input.removeAttribute('aria-invalid');
          err.textContent = '';
          err.hidden = true;
        }
      },
      validate: function () {
        var msg = checkPort(input.value);
        api.setError(msg);
        return msg === '';
      }
    };
    input.addEventListener('input', function () { api.validate(); });
    input.addEventListener('blur', function () {
      if (String(input.value).trim() !== '') api.validate();
    });
    return api;
  }

  function inputField(opts) {
    var attrs = {
      type: opts.type || 'text',
      class: 'input' + (opts.mono ? ' mono' : ''),
      placeholder: opts.placeholder || ''
    };
    if (opts.id) attrs.id = opts.id;
    if (opts.value !== null && opts.value !== undefined) attrs.value = String(opts.value);
    if (opts.autocomplete) attrs.autocomplete = opts.autocomplete;
    attrs.spellcheck = 'false';
    var input = el('input', attrs);
    var control = input;
    if (opts.reveal) {
      var eye = el('button', {
        type: 'button',
        class: 'input-suffix-btn',
        title: '显示 / 隐藏',
        'aria-label': '显示或隐藏输入内容'
      }, iconEl('eye'));
      eye.addEventListener('click', function () {
        var hidden = input.type === 'password';
        input.type = hidden ? 'text' : 'password';
        eye.replaceChildren(iconEl(hidden ? 'eyeOff' : 'eye'));
      });
      control = el('div', { class: 'input-suffix-wrap' }, input, eye);
    }
    var node = el('div', { class: 'field' });
    if (opts.label) node.appendChild(el('label', { class: 'label', for: opts.id || '', text: opts.label }));
    node.appendChild(control);
    if (opts.hint) node.appendChild(el('p', { class: 'hint', text: opts.hint }));
    return { node: node, input: input };
  }

  function choiceGroup(opts) {
    var wrap = el('div', { class: 'choice', role: 'radiogroup', 'aria-label': opts.label || '选项' });
    var buttons = [];
    var value = opts.value;

    function set(v) {
      value = v;
      buttons.forEach(function (btn) {
        var checked = btn.dataset.value === v;
        btn.setAttribute('aria-checked', checked ? 'true' : 'false');
        btn.tabIndex = checked ? 0 : -1;
      });
    }

    (opts.options || []).forEach(function (opt) {
      var btn = el('button', {
        type: 'button',
        class: 'choice-item',
        role: 'radio',
        'aria-checked': 'false',
        dataset: { value: opt.v }
      }, opt.t);
      btn.addEventListener('click', function () {
        if (btn.disabled) return;
        set(opt.v);
        if (opts.onChange) opts.onChange(opt.v);
      });
      buttons.push(btn);
      wrap.appendChild(btn);
    });
    // 方向键在选项间移动并选中（radiogroup 键盘可达性）。
    wrap.addEventListener('keydown', function (event) {
      var step = 0;
      if (event.key === 'ArrowRight' || event.key === 'ArrowDown') step = 1;
      else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') step = -1;
      if (!step || !buttons.length) return;
      event.preventDefault();
      var current = buttons.indexOf(document.activeElement);
      if (current < 0) current = buttons.findIndex(function (b) { return b.dataset.value === value; });
      var n = buttons.length;
      for (var i = 1; i <= n; i++) {
        var idx = ((current + step * i) % n + n) % n;
        var b = buttons[idx];
        if (b && !b.disabled) {
          b.focus();
          set(b.dataset.value);
          if (opts.onChange) opts.onChange(b.dataset.value);
          break;
        }
      }
    });
    set(opts.value);

    return {
      node: wrap,
      set: set,
      get: function () { return value; },
      buttons: buttons
    };
  }

  function metaItem(key, valueEl) {
    return el('div', { class: 'meta-item' },
      el('span', { class: 'meta-k', text: key }),
      valueEl
    );
  }

  /* -------------------------------------------------------
     历史趋势（连接数 / 吞吐）
     ------------------------------------------------------- */
  var SVG_NS = 'http://www.w3.org/2000/svg';

  function svgEl(tag, attrs) {
    var node = document.createElementNS(SVG_NS, tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (k) { node.setAttribute(k, attrs[k]); });
    }
    return node;
  }

  // sparklineSvg 根据数值序列生成无依赖的内联 SVG 折线 + 面积图。
  function sparklineSvg(values, label) {
    var W = 240, H = 40, P = 3;
    var max = Math.max.apply(null, values.concat([1]));
    var min = Math.min.apply(null, values);
    var span = max - min || 1;
    var step = values.length > 1 ? (W - P * 2) / (values.length - 1) : 0;
    var pts = values.map(function (v, i) {
      var x = P + step * i;
      var y = H - P - ((v - min) / span) * (H - P * 2);
      return x.toFixed(1) + ' ' + y.toFixed(1);
    });
    var line = 'M' + pts[0] + pts.slice(1).map(function (p) { return ' L' + p; }).join('');
    var area = line + ' L' + (W - P).toFixed(1) + ' ' + (H - P) + ' L' + P + ' ' + (H - P) + ' Z';
    var svg = svgEl('svg', {
      class: 'sparkline', viewBox: '0 0 ' + W + ' ' + H,
      preserveAspectRatio: 'none', role: 'img', 'aria-label': label || '趋势图'
    });
    svg.appendChild(svgEl('path', { class: 'spark-area', d: area }));
    svg.appendChild(svgEl('path', { class: 'spark-line', d: line }));
    return svg;
  }

  // renderHistory 将 /api/state 中的 history 采样渲染为近 3 分钟趋势：
  // 连接数折线 + 吞吐速率折线（累计字节差分/时间差）。数据不足两点时隐藏，
  // 采样签名未变化时不重建 DOM（1 秒轮询下避免无谓重绘）。
  function renderHistory(block, points) {
    var list = Array.isArray(points) ? points.filter(function (p) {
      return p && typeof p === 'object' && isFinite(Number(p.time));
    }) : [];
    if (list.length < 2) {
      block.hidden = true;
      return;
    }
    var sig = JSON.stringify(list);
    if (block.dataset.sig === sig) {
      block.hidden = false;
      return;
    }
    block.dataset.sig = sig;
    var conns = [];
    var rates = [];
    var peakConns = 0;
    var peakRate = 0;
    var lastClients = 0;
    for (var i = 0; i < list.length; i++) {
      var cur = list[i];
      var c = Number(cur.conns) || 0;
      conns.push(c);
      if (c > peakConns) peakConns = c;
      lastClients = Number(cur.clients) || 0;
      if (i === 0) {
        rates.push(0);
        continue;
      }
      var prev = list[i - 1];
      var dt = Math.max(1, (Number(cur.time) || 0) - (Number(prev.time) || 0));
      var totalCur = (Number(cur.bytesIn) || 0) + (Number(cur.bytesOut) || 0);
      var totalPrev = (Number(prev.bytesIn) || 0) + (Number(prev.bytesOut) || 0);
      var rate = totalCur >= totalPrev ? (totalCur - totalPrev) / dt : 0;
      rates.push(rate);
      if (rate > peakRate) peakRate = rate;
    }
    var nowConns = conns[conns.length - 1];
    var nowRate = rates[rates.length - 1];

    function row(label, summary, values) {
      return el('div', { class: 'history-row' },
        el('div', { class: 'history-head' },
          el('span', { class: 'history-k', text: label }),
          el('span', { class: 'history-v', text: summary })
        ),
        sparklineSvg(values, label + ' 近 3 分钟趋势')
      );
    }
    var connsSummary = (lastClients ? '在线客户端 ' + lastClients + ' · ' : '') +
      '当前 ' + nowConns + ' · 峰值 ' + peakConns;
    block.replaceChildren(
      el('span', { class: 'section-label', text: '近 3 分钟趋势' }),
      row('连接数', connsSummary, conns),
      row('吞吐速率', '当前 ' + formatBytes(nowRate) + '/s · 峰值 ' + formatBytes(peakRate) + '/s', rates)
    );
    block.hidden = false;
  }

  // natTone 根据 NAT 类型给出语义色调：NAT4 对称 → 危险，NAT3 端口受限 → 警告
  function natTone(text) {
    var v = String(text || '');
    if (v.indexOf('NAT4') === 0 || v.indexOf('对称') === 0) return 'danger';
    if (v.indexOf('NAT3') === 0 || v.indexOf('端口受限') === 0) return 'warn';
    return '';
  }

  function setNatTone(node, text) {
    var tone = natTone(text);
    node.classList.toggle('is-danger', tone === 'danger');
    node.classList.toggle('is-warn', tone === 'warn');
  }

  // errorNotice 创建带图标的错误提示条；set('') 时自动隐藏
  function errorNotice() {
    var text = el('span', { class: 'notice-text' });
    var node = el('div', { class: 'notice notice-danger', role: 'alert', hidden: true },
      iconEl('alert'),
      text
    );
    return {
      node: node,
      set: function (msg) {
        text.textContent = msg || '';
        node.hidden = !msg;
      }
    };
  }

  function fillTunnelSelect(select, tunnels) {
    var list = Array.isArray(tunnels) ? tunnels : [];
    var sig = JSON.stringify(list.map(function (t) { return [t.id, t.name, t.proto]; }));
    if (select.dataset.sig === sig) return;
    select.dataset.sig = sig;
    var current = select.value;
    select.replaceChildren();
    select.appendChild(el('option', { value: '', text: '不套用预设（手动填写）' }));
    list.forEach(function (t) {
      select.appendChild(el('option', {
        value: t.id,
        text: (t.name || '未命名隧道') + ' · ' + (PROTO_TEXT[t.proto] || 'TCP')
      }));
    });
    var exists = list.some(function (t) { return t.id === current; });
    select.value = exists ? current : '';
  }

  function setFormDisabled(root, disabled) {
    var nodes = root.querySelectorAll('input, select, textarea, .choice-item, .switch');
    Array.prototype.forEach.call(nodes, function (node) {
      node.disabled = !!disabled;
    });
  }

  function updatePrimary(btn, running, idleText, runText) {
    if (btn.dataset.loading === '1') return;
    btn.dataset.running = running ? '1' : '0';
    btn.dataset.label = running ? runText : idleText;
    btn.classList.toggle('btn-primary', !running);
    btn.classList.toggle('btn-danger', running);
    btn.replaceChildren(iconEl(running ? 'stop' : 'play'), el('span', { text: btn.dataset.label }));
  }

  function setBtnLoading(btn, loading) {
    if (loading) {
      btn.dataset.loading = '1';
      btn.disabled = true;
      btn.classList.add('is-loading');
      btn.setAttribute('aria-busy', 'true');
      btn.replaceChildren(el('span', { class: 'spinner', 'aria-hidden': 'true' }), el('span', { text: '处理中…' }));
    } else {
      btn.dataset.loading = '0';
      btn.disabled = false;
      btn.classList.remove('is-loading');
      btn.setAttribute('aria-busy', 'false');
    }
  }

  // runSaveAction 统一弹窗保存按钮流程：loading → 执行 → 恢复图标与文案；
  // 成功走 onDone，失败统一 toast（替换原先两处手写的重复恢复序列）。
  function runSaveAction(btn, iconName, label, action, onDone) {
    if (btn.dataset.loading === '1') return;
    setBtnLoading(btn, true);
    Promise.resolve()
      .then(action)
      .then(function (res) {
        setBtnLoading(btn, false);
        btn.replaceChildren(iconEl(iconName), el('span', { text: label }));
        if (onDone) onDone(res);
      })
      .catch(function (err) {
        setBtnLoading(btn, false);
        btn.replaceChildren(iconEl(iconName), el('span', { text: label }));
        toast((err && err.message) ? err.message : '保存失败，请稍后重试', 'error');
      });
  }

  function runPrimary(btn, okText, action) {
    if (btn.dataset.loading === '1') return Promise.resolve();
    setBtnLoading(btn, true);
    return Promise.resolve()
      .then(action)
      .then(function () { return sleep(160); })
      .then(function () { return refresh(); })
      .then(function () {
        if (okText) toast(okText, 'success');
      })
      .catch(function (err) {
        toast((err && err.message) ? err.message : '操作失败，请稍后重试', 'error');
      })
      .then(function () {
        setBtnLoading(btn, false);
        if (store.data && store.panel) store.panel.update(store.data);
      });
  }

  function validateAll(validators) {
    var ok = true;
    (validators || []).forEach(function (fn) {
      if (!fn()) ok = false;
    });
    return ok;
  }

  /* -------------------------------------------------------
     顶栏渲染
     ------------------------------------------------------- */
  function errorOf(s) {
    if (!s) return '';
    var p2p = s.p2p || {};
    var rs = s.relayServer || {};
    var rc = s.relayClient || {};
    return p2p.error || rs.error || rc.error || '';
  }

  function computeStatus(s) {
    if (store.netError) return 'error';
    if (!s) return 'idle';
    // 失败后后端会清空 activeMode 并保留 error 文案，错误态必须先于 active 判断，
    // 否则顶栏“出错”状态永远不可达。
    if (errorOf(s)) return 'error';
    var active = s.activeMode || '';
    if (!active) return s.busy ? 'connecting' : 'idle';
    var p2p = s.p2p || {};
    var rc = s.relayClient || {};
    if (active === 'p2p-access' && p2p.phase === 'connecting') return 'connecting';
    if (active === 'relay-client' && (rc.phase === 'connecting' || rc.phase === 'reconnecting')) return 'connecting';
    return 'running';
  }

  function renderStatus(s) {
    var status = computeStatus(s);
    var pill = $id('statusPill');
    if (!pill) return;
    pill.dataset.status = status;
    $id('statusLabel').textContent = STATUS_TEXT[status];

    var dotClass = 'bar-dot';
    if (status === 'running') dotClass += ' is-running';
    else if (status === 'connecting') dotClass += ' is-connecting';
    else if (status === 'error') dotClass += ' is-error';
    $id('barDot').className = dotClass;
    $id('barRunState').textContent = STATUS_TEXT[status];

    var tls = '未连接';
    if (status === 'running') tls = 'TLS 1.3';
    else if (status === 'connecting') tls = 'TLS 握手中';
    $id('barTls').textContent = tls;
  }

  function renderModeSwitch(s) {
    var sw = $id('modeSwitch');
    var mode = s.mode === 'relay' ? 'relay' : 'p2p';
    var active = s.activeMode || '';
    sw.dataset.mode = mode;
    var p2pLocked = active.indexOf('relay') === 0;
    var relayLocked = active.indexOf('p2p') === 0;
    var tabs = sw.querySelectorAll('.mode-btn');
    Array.prototype.forEach.call(tabs, function (tab) {
      var isP2P = tab.dataset.mode === 'p2p';
      tab.setAttribute('aria-selected', (isP2P ? mode === 'p2p' : mode === 'relay') ? 'true' : 'false');
      var locked = isP2P ? p2pLocked : relayLocked;
      tab.classList.toggle('is-locked', locked);
      tab.setAttribute('aria-disabled', locked ? 'true' : 'false');
    });
  }

  function currentRole(s) {
    if (!s) return 'share';
    if (s.mode === 'relay') return ui.relayRole === 'client' ? 'client' : 'server';
    return s.role === 'access' ? 'access' : 'share';
  }

  // 中转模式下角色没有独立接口，运行时以后端 activeMode 为准
  function syncRelayRole(s) {
    if (!s || s.mode !== 'relay') return;
    var next = '';
    if (s.activeMode === 'relay-client') next = 'client';
    else if (s.activeMode === 'relay-server') next = 'server';
    else if (!ui.relayRoleTouched) next = s.role === 'access' ? 'client' : 'server';
    if (next && next !== ui.relayRole) {
      ui.relayRole = next;
      store.roleSig = '';
    }
  }

  function renderConfigHead(s) {
    var relay = s.mode === 'relay';
    var role = currentRole(s);
    var title = '';
    var sub = '';
    if (!relay && role === 'share') {
      title = 'P2P 直连 · 共享端';
      sub = '把本机端口通过连接码分享给对端';
    } else if (!relay) {
      title = 'P2P 直连 · 访问端';
      sub = '粘贴对方的连接码，与本机服务建立直连';
    } else if (role === 'server') {
      title = '公网 IP 中转 · 服务端';
      sub = '在有公网 IP 的机器上启动中转服务';
    } else {
      title = '公网 IP 中转 · 客户端';
      sub = '连接服务端，把本地隧道映射到公网';
    }
    $id('configTitle').textContent = title;
    $id('configSub').textContent = sub;
  }

  function renderRoleSwitch(s) {
    var container = $id('roleSwitch');
    var relay = s.mode === 'relay';
    var role = currentRole(s);
    var locked = !!s.activeMode;
    var sig = [relay ? 'relay' : 'p2p', role, locked ? '1' : '0'].join('|');
    container.dataset.role = role;
    if (store.roleSig === sig) return;
    store.roleSig = sig;

    var items = relay
      ? [{ v: 'server', t: '服务端' }, { v: 'client', t: '客户端' }]
      : [{ v: 'share', t: '共享端' }, { v: 'access', t: '访问端' }];

    container.replaceChildren(el('span', { class: 'role-slider', 'aria-hidden': 'true' }));
    items.forEach(function (item) {
      container.appendChild(el('button', {
        type: 'button',
        role: 'tab',
        class: 'role-btn' + (locked ? ' is-locked' : ''),
        'aria-selected': role === item.v ? 'true' : 'false',
        'aria-disabled': locked ? 'true' : 'false',
        dataset: { role: item.v }
      }, item.t));
    });
  }

  function renderFooter(s) {
    var pathBtn = $id('btnCopyConfig');
    var path = s.configPath || '获取中…';
    if (pathBtn.textContent !== path) pathBtn.textContent = path;
    pathBtn.title = path + '（点击复制）';
    // 版本号唯一来源是后端 /api/state 的 version（config.Version），
    // 静态 HTML 只留占位节点，避免两处硬编码版本号漂移。
    var verEl = $id('appVersion');
    if (verEl && s.version) {
      var verText = 'v' + s.version;
      if (verEl.textContent !== verText) verEl.textContent = verText;
    }
  }

  function tickCountdown(s) {
    var node = $id('shareCountdown');
    if (!node) return;
    var p2p = (s && s.p2p) || {};
    var res = countdownText(p2p.expiresAt);
    if (!res) {
      node.textContent = '有效期 10 分钟';
      node.classList.remove('is-expired');
      return;
    }
    node.textContent = res.text;
    node.classList.toggle('is-expired', res.expired);
  }

  /* -------------------------------------------------------
     主渲染
     ------------------------------------------------------- */
  function render() {
    var s = store.data;
    if (!s) return;
    syncRelayRole(s);
    renderModeSwitch(s);
    renderStatus(s);
    renderConfigHead(s);
    renderRoleSwitch(s);
    ensurePanel(s);
    if (store.panel) store.panel.update(s);
    renderTunnels(s);
    renderFooter(s);
    tickCountdown(s);
  }

  function ensurePanel(s) {
    var key = (s.mode === 'relay' ? 'relay' : 'p2p') + ':' + currentRole(s);
    if (store.panel && store.panel.key === key) return;
    // 面板按 key 缓存实例：切换模式/角色只替换挂载节点、不销毁重建，
    // 未提交的表单草稿与焦点上下文得以保留；动态数据由各组 update(state) 刷新。
    if (!store.panels) store.panels = {};
    var built = store.panels[key];
    if (!built) {
      if (key === 'p2p:share') built = buildSharePanel(s);
      else if (key === 'p2p:access') built = buildAccessPanel(s);
      else if (key === 'relay:server') built = buildRelayServerPanel(s);
      else built = buildRelayClientPanel(s);
      built.key = key;
      store.panels[key] = built;
    }
    $id('panelHost').replaceChildren(built.node);
    store.panel = built;
  }

  /* -------------------------------------------------------
     面板：P2P 共享端
     ------------------------------------------------------- */
  function buildSharePanel(s) {
    var validators = [];
    var form = el('div', { class: 'panel-form' });

    var select = el('select', { class: 'input select', id: 'shareTunnel' });
    form.appendChild(el('div', { class: 'field' },
      el('label', { class: 'label', for: 'shareTunnel', text: '使用隧道预设' }),
      select,
      el('p', { class: 'hint', text: '选择隧道后自动填充端口与协议，仍可手动调整（手动调整只影响本次共享，不会改动隧道预设）' })
    ));

    var port = portField({
      id: 'sharePort',
      label: '本机端口',
      value: s.sharePort || 25565,
      placeholder: '25565',
      hint: '要被分享的本机端口（1-65535）'
    });
    validators.push(port.validate);

    var proto = choiceGroup({
      label: '协议',
      options: [{ v: 'tcp', t: 'TCP' }, { v: 'udp', t: 'UDP' }, { v: 'both', t: 'TCP+UDP' }],
      value: ui.p2pProto,
      onChange: function (v) { ui.p2pProto = v; }
    });
    var protoField = el('div', { class: 'field' },
      el('span', { class: 'label', text: '协议' }),
      proto.node
    );
    form.appendChild(el('div', { class: 'form-grid' }, port.node, protoField));

    select.addEventListener('change', function () {
      var list = (store.data && store.data.tunnels) || [];
      var found = null;
      for (var i = 0; i < list.length; i++) {
        if (list[i].id === select.value) { found = list[i]; break; }
      }
      if (!found) return;
      var portValue = found.portStart || found.port;
      if (portValue) {
        port.input.value = String(portValue);
        port.validate();
      }
      ui.p2pProto = found.proto || 'both';
      proto.set(ui.p2pProto);
    });

    var primary = el('button', { type: 'button', class: 'btn btn-primary btn-block' }, iconEl('play'), el('span', { text: '生成连接码' }));
    var regenerateBtn = el('button', { type: 'button', class: 'btn btn-ghost', title: '重新生成连接码（会断开当前已连接设备）', hidden: true },
      iconEl('refresh'), el('span', { text: '重新生成' }));
    var actions = el('div', { class: 'panel-actions' }, primary, regenerateBtn);

    var codeArea = el('textarea', {
      class: 'code-area mono',
      id: 'shareCode',
      readonly: true,
      rows: '2',
      'aria-label': '连接码'
    });
    var copyBtn = el('button', { type: 'button', class: 'btn btn-ghost btn-sm' }, iconEl('copy'), el('span', { text: '复制连接码' }));
    copyBtn.addEventListener('click', function () {
      if (!codeArea.value) {
        toast('暂时没有可复制的连接码', 'error');
        return;
      }
      copyWithToast(codeArea.value, '连接码已复制');
    });

    var countdown = el('span', { class: 'countdown', id: 'shareCountdown', text: '有效期 10 分钟' });
    var natVal = el('span', { class: 'meta-v' });
    var peerVal = el('span', { class: 'meta-v mono' });
    var candVal = el('span', { class: 'meta-v mono' });
    var upnpVal = el('span', { class: 'meta-v' });

    var message = el('p', { class: 'hint', hidden: true });
    var errorEl = errorNotice();

    // 已连接设备：同一个连接码允许接入多台访问端，逐台展示校验码与路径。
    // 优先取 p2p.peers；旧字段只有 p2p.sas 时按 1 台回退渲染。
    var peersTitle = el('span', { class: 'section-label' });
    var peersList = el('div', { class: 'peers-list' });
    var peersBlock = el('div', { class: 'peers-block', hidden: true },
      peersTitle,
      peersList,
      el('p', { class: 'hint', text: '请分别与每台设备的对方核对 6 位校验码，不一致说明连接不可信' })
    );

    // 回执打洞：启动 P2P 共享后该区域常驻（preparing / waiting / connected 都显示），
    // 直到关闭 P2P 隧道才隐藏；每提交一份回执即可多接入一台新设备。
    var receiptInput = el('textarea', {
      class: 'input mono',
      id: 'shareReceipt',
      rows: '3',
      placeholder: 'HQ2-XXXX-XXXX-XXXX',
      spellcheck: 'false',
      autocapitalize: 'off'
    });
    var receiptBtn = el('button', { type: 'button', class: 'btn btn-primary btn-sm', id: 'btnShareReceipt' },
      iconEl('link'), el('span', { text: '提交回执码' }));
    var receiptHintText = '有新设备直连失败时，把它显示的回执码粘贴到这里并提交；每提交一份即可多接入一台设备。';
    var receiptHint = el('p', { class: 'hint', text: receiptHintText });
    var receiptBlock = el('div', { class: 'receipt-apply', hidden: true },
      el('span', { class: 'section-label', text: '回执打洞' }),
      el('div', { class: 'field' },
        el('label', { class: 'label', for: 'shareReceipt', text: '访问端回执码' }),
        receiptInput,
        receiptHint
      ),
      el('div', { class: 'inline-actions' }, receiptBtn)
    );

    var receiptBusy = false;
    var receiptReady = false;
    var peerSig = '';

    receiptInput.addEventListener('input', function () {
      if (receiptInput.classList.contains('is-invalid') && String(receiptInput.value || '').trim()) {
        receiptInput.classList.remove('is-invalid');
      }
    });

    receiptBtn.addEventListener('click', function () {
      if (receiptBusy) return;
      var text = String(receiptInput.value || '').trim();
      if (!text) {
        receiptInput.classList.add('is-invalid');
        toast('请先粘贴访问端显示的回执码', 'error');
        receiptInput.focus();
        return;
      }
      receiptInput.classList.remove('is-invalid');
      receiptBusy = true;
      receiptBtn.disabled = true;
      receiptBtn.classList.add('is-loading');
      receiptBtn.replaceChildren(el('span', { class: 'spinner', 'aria-hidden': 'true' }), el('span', { text: '提交中…' }));
      apiSend('POST', '/api/p2p/share/receipt', { receipt: text })
        .then(function () {
          receiptInput.value = '';
          return sleep(160).then(function () { return refresh(); });
        })
        .then(function () {
          toast('回执码已提交，正在为这台设备打洞…', 'success');
        })
        .catch(function (err) {
          toast((err && err.message) ? err.message : '提交回执码失败，请稍后重试', 'error');
        })
        .then(function () {
          receiptBusy = false;
          receiptBtn.disabled = false;
          receiptBtn.classList.remove('is-loading');
          receiptBtn.replaceChildren(iconEl('link'), el('span', { text: '提交回执码' }));
          if (store.data && store.panel) store.panel.update(store.data);
        });
    });

    var result = el('div', { class: 'result-card', hidden: true },
      el('div', { class: 'result-head' },
        el('span', { class: 'result-title' }, el('span', { class: 'dot' }), el('span', { text: '连接码' })),
        countdown
      ),
      el('div', { class: 'code-box' }, codeArea),
      el('div', { class: 'inline-actions' }, copyBtn),
      el('div', { class: 'meta-grid' },
        metaItem('NAT 类型', natVal),
        metaItem('公网映射', peerVal),
        metaItem('UPnP 映射', upnpVal),
        metaItem('候选地址', candVal)
      ),
      message,
      peersBlock
    );

    // 回执输入区独立于结果卡：P2P 共享启动后常驻展示，关闭隧道才隐藏。
    var node = el('div', { class: 'panel' }, form, actions, errorEl.node, result, receiptBlock);

    primary.addEventListener('click', function () {
      var state = store.data;
      if (!state) return;
      if (primary.dataset.running === '1') {
        runPrimary(primary, '共享端已停止', function () {
          return apiSend('POST', '/api/p2p/share/stop');
        });
        return;
      }
      if (!validateAll(validators)) {
        toast('请检查本机端口填写', 'error');
        return;
      }
      var body = {
        tunnelId: select.value || '',
        port: Number(port.input.value),
        proto: ui.p2pProto
      };
      runPrimary(primary, '连接码已生成', function () {
        return apiSend('POST', '/api/p2p/share/start', body);
      });
    });

    regenerateBtn.addEventListener('click', function () {
      if (regenerateBtn.disabled) return;
      var body = {
        tunnelId: select.value || '',
        port: Number(port.input.value),
        proto: ui.p2pProto
      };
      openConfirm({
        title: '重新生成连接码',
        message: '重新生成会立即断开当前所有已连接设备，原连接码失效，确定继续吗？',
        confirmText: '重新生成',
        danger: true,
        onConfirm: function () {
          return apiSend('POST', '/api/p2p/share/stop')
            .then(function () { return sleep(200); })
            .then(function () { return apiSend('POST', '/api/p2p/share/start', body); })
            .then(function () { return sleep(160); })
            .then(function () {
              return refresh().then(function () { toast('连接码已重新生成', 'success'); });
            });
        }
      });
    });

    return {
      node: node,
      update: function (state) {
        var p2p = state.p2p || {};
        var running = state.activeMode === 'p2p-share';
        updatePrimary(primary, running, '生成连接码', '停止服务');
        setFormDisabled(form, running);
        fillTunnelSelect(select, state.tunnels);

        var show = !!p2p.code && p2p.phase !== 'stopped' && p2p.phase !== 'error';
        // 准备阶段（NAT 探测/收集候选）也展示结果卡并给出进度占位，避免点击后界面长时间无变化。
        var preparing = running && p2p.phase === 'preparing';
        result.hidden = !(show || preparing);
        result.dataset.phase = p2p.phase || '';
        var isWaiting = p2p.phase === 'waiting';
        var isConnected = p2p.phase === 'connected';
        codeArea.placeholder = preparing ? '正在探测 NAT 并收集候选地址…' : '';
        regenerateBtn.hidden = !(running && show);
        if (show) {
          if (codeArea.value !== p2p.code) codeArea.value = p2p.code;
          natVal.textContent = p2p.natLabel || '识别中…';
          setNatTone(natVal, p2p.natKind);
          peerVal.textContent = p2p.publicAddr || '—';
          upnpVal.textContent = p2p.upnp ? '已建立' : '未建立';
          candVal.textContent = (p2p.candidates && p2p.candidates.length)
            ? p2p.candidates.length + ' 个'
            : '—';
        } else if (preparing) {
          codeArea.value = '';
          natVal.textContent = p2p.natLabel || '探测中';
          setNatTone(natVal, p2p.natKind);
          peerVal.textContent = '—';
          upnpVal.textContent = '—';
          candVal.textContent = '—';
        }

        // 回执码输入区常驻规则：P2P 共享启动后（activeMode=p2p-share，含准备阶段）始终显示，
        // 关闭隧道后隐藏；尚未生成连接码或连接码已过期时禁用提交并给出原因提示。
        var codeExpired = !!(p2p.expiresAt && Date.now() / 1000 > Number(p2p.expiresAt));
        receiptReady = show && (isWaiting || isConnected) && !codeExpired;
        receiptBlock.hidden = !running;
        receiptBtn.disabled = receiptBusy || !receiptReady;
        if (receiptReady) {
          receiptHint.textContent = receiptHintText;
        } else if (codeExpired) {
          receiptHint.textContent = '连接码已过期，无法再接入新设备（已连接设备不受影响）。';
        } else if (show && (isWaiting || isConnected)) {
          receiptHint.textContent = '当前状态暂不可提交回执码，请稍后重试。';
        } else {
          receiptHint.textContent = '正在准备连接码…生成后即可粘贴访问端回执码。';
        }

        // 已连接设备：优先 p2p.peers；旧字段 p2p.sas 回退为 1 台
        var peers = Array.isArray(p2p.peers)
          ? p2p.peers.filter(function (item) { return item && typeof item === 'object'; })
          : [];
        if (!peers.length && p2p.sas) {
          peers = [{ sas: p2p.sas, path: p2p.path || '', peerAddr: p2p.peerAddr || '' }];
        }
        peersBlock.hidden = peers.length === 0;
        if (peers.length) {
          var total = Number(p2p.peerCount) > 0 ? Number(p2p.peerCount) : peers.length;
          peersTitle.textContent = '已连接 ' + total + ' 台设备';
          var sig = JSON.stringify(peers);
          if (sig !== peerSig) {
            peerSig = sig;
            peersList.replaceChildren();
            peers.forEach(function (item) {
              var parts = [];
              if (item.path) parts.push(String(item.path));
              if (item.peerAddr) parts.push(String(item.peerAddr));
              peersList.appendChild(el('div', { class: 'peer-card' },
                el('div', { class: 'sas-digits', text: String(item.sas || '—') }),
                el('div', { class: 'peer-meta', text: parts.join(' · ') || '—' })
              ));
            });
          }
        }

        message.textContent = p2p.message || '';
        message.hidden = !message.textContent;

        errorEl.set(p2p.error || '');

        tickCountdown(state);
      }
    };
  }

  /* -------------------------------------------------------
     面板：P2P 访问端
     ------------------------------------------------------- */
  function buildAccessPanel(s) {
    var validators = [];
    var form = el('div', { class: 'panel-form' });

    var p2p = s.p2p || {};
    var codeInput = el('textarea', {
      class: 'input mono',
      id: 'accessCode',
      rows: '3',
      placeholder: 'HQ1-XXXX-XXXX-XXXX',
      spellcheck: 'false',
      autocapitalize: 'off',
      maxlength: '8192',
      'aria-describedby': 'accessCodeErr'
    });
    codeInput.value = p2p.code || s.accessCode || '';

    var codeErr = el('p', { class: 'field-error', id: 'accessCodeErr', hidden: true });
    form.appendChild(el('div', { class: 'field' },
      el('label', { class: 'label', for: 'accessCode', text: '连接码' }),
      codeInput,
      el('p', { class: 'hint', text: '粘贴对方共享端生成的连接码' }),
      codeErr
    ));

    function validateCode() {
      var v = String(codeInput.value).trim();
      var msg = '';
      if (!v) msg = '请粘贴连接码';
      else if (!/^HQ1-/i.test(v)) msg = '连接码格式不正确，应以 HQ1- 开头';
      else if (v.length < 10) msg = '连接码过短，请重新复制完整内容';
      else if (v.length > 8192) msg = '连接码过长';
      if (msg) {
        codeInput.classList.add('is-invalid');
        codeInput.setAttribute('aria-invalid', 'true');
        codeErr.textContent = msg;
        codeErr.hidden = false;
        return false;
      }
      codeInput.classList.remove('is-invalid');
      codeInput.removeAttribute('aria-invalid');
      codeErr.hidden = true;
      return true;
    }
    codeInput.addEventListener('input', function () {
      if (codeErr.hidden === false) validateCode();
    });
    validators.push(validateCode);

    var port = portField({
      id: 'accessPort',
      label: '本机监听端口',
      value: s.accessPort || 25565,
      placeholder: '25565',
      hint: '把对端服务映射到本机的哪个端口'
    });
    validators.push(port.validate);
    form.appendChild(port.node);

    var primary = el('button', { type: 'button', class: 'btn btn-primary btn-block' }, iconEl('play'), el('span', { text: '连接' }));
    var actions = el('div', { class: 'panel-actions' }, primary);

    var msgEl = el('p', { class: 'result-status', hidden: true });
    var errEl = errorNotice();
    var localNat = el('span', { class: 'meta-v' });
    var peerNat = el('span', { class: 'meta-v' });
    var rounds = el('span', { class: 'meta-v mono' });
    var pathVal = el('span', { class: 'meta-v' });
    var sasDigits = el('div', { class: 'sas-digits' });
    var sasBlock = el('div', { class: 'sas-block', hidden: true },
      el('span', { class: 'sas-caption', text: '校验码' }),
      sasDigits,
      el('p', { class: 'sas-hint', text: '请与对方核对这 6 位数字，不一致说明连接不可信' })
    );

    // 回执打洞：直连未成功时访问端生成 HQ2- 回执码，需发回共享端粘贴
    var receiptArea = el('textarea', {
      class: 'code-area mono',
      id: 'accessReceipt',
      readonly: true,
      rows: '3',
      'aria-label': '回执码'
    });
    var copyReceiptBtn = el('button', { type: 'button', class: 'btn btn-ghost btn-sm' }, iconEl('copy'), el('span', { text: '复制回执码' }));
    copyReceiptBtn.addEventListener('click', function () {
      if (!receiptArea.value) {
        toast('暂时没有可复制的回执码', 'error');
        return;
      }
      copyWithToast(receiptArea.value, '回执码已复制');
    });
    var receiptBlock = el('div', { class: 'receipt-block', hidden: true },
      el('span', { class: 'section-label', text: '回执码' }),
      el('div', { class: 'code-box' }, receiptArea),
      el('div', { class: 'inline-actions' }, copyReceiptBtn),
      el('p', { class: 'hint', text: '双方都在端口受限 NAT 后时，把回执码发给共享端粘贴即可继续打通。' })
    );

    var result = el('div', { class: 'result-card', hidden: true },
      el('div', { class: 'result-head' },
        el('span', { class: 'result-title' }, el('span', { class: 'dot' }), el('span', { text: '连接状态' }))
      ),
      msgEl,
      receiptBlock,
      el('div', { class: 'meta-grid' },
        metaItem('本机 NAT', localNat),
        metaItem('对端 NAT', peerNat),
        metaItem('打洞轮次', rounds),
        metaItem('连接路径', pathVal)
      ),
      sasBlock
    );

    var node = el('div', { class: 'panel' }, form, actions, errEl.node, result);

    primary.addEventListener('click', function () {
      var state = store.data;
      if (!state) return;
      if (primary.dataset.running === '1') {
        runPrimary(primary, '已断开连接', function () {
          return apiSend('POST', '/api/p2p/access/disconnect');
        });
        return;
      }
      if (!validateAll(validators)) {
        toast('请检查连接码与端口', 'error');
        return;
      }
      var body = {
        code: String(codeInput.value).trim(),
        port: Number(port.input.value)
      };
      runPrimary(primary, '正在连接对端…', function () {
        return apiSend('POST', '/api/p2p/access/connect', body);
      });
    });

    return {
      node: node,
      update: function (state) {
        var p = state.p2p || {};
        var running = state.activeMode === 'p2p-access';
        updatePrimary(primary, running, '连接', '断开连接');
        setFormDisabled(form, running);

        result.hidden = !(running || (p.phase && p.phase !== 'stopped' && p.phase !== 'waiting'));
        result.dataset.phase = p.phase || '';
        localNat.textContent = p.natLabel || '—';
        peerNat.textContent = p.peerNAT || '—';
        setNatTone(localNat, p.natKind);
        setNatTone(peerNat, p.peerNAT);
        rounds.textContent = p.rounds ? String(p.rounds) : '—';
        pathVal.textContent = p.path || '—';

        var sas = String(p.sas || '');
        sasBlock.hidden = !(sas && p.phase === 'connected');
        if (!sasBlock.hidden) sasDigits.textContent = sas;

        msgEl.textContent = p.message || '';
        msgEl.hidden = !p.message;

        var awaiting = p.phase === 'await_receipt' && !!p.receipt;
        receiptBlock.hidden = !awaiting;
        if (awaiting && receiptArea.value !== p.receipt) receiptArea.value = p.receipt;

        errEl.set(p.error || '');
      }
    };
  }

  /* -------------------------------------------------------
     面板：中转服务端
     ------------------------------------------------------- */
  function buildRelayServerPanel(s) {
    var validators = [];
    var cfg = s.serverSettings || {};
    var form = el('div', { class: 'panel-form' });

    var publicIP = inputField({
      id: 'rsPublicIP',
      label: '公网 IP',
      value: cfg.publicIP || '',
      placeholder: '留空自动探测',
      mono: true,
      hint: '留空时启动后自动探测公网地址'
    });
    form.appendChild(publicIP.node);

    var controlPort = portField({
      id: 'rsControlPort',
      label: '控制端口',
      value: cfg.controlPort || 7000,
      placeholder: '7000'
    });
    var dataPort = portField({
      id: 'rsDataPort',
      label: '数据端口',
      value: cfg.dataPort || 7002,
      placeholder: '7002'
    });
    validators.push(controlPort.validate, dataPort.validate);
    form.appendChild(el('div', { class: 'form-grid' }, controlPort.node, dataPort.node));

    var token = inputField({
      id: 'rsToken',
      label: '访问令牌',
      type: 'password',
      value: '',
      placeholder: '留空自动生成',
      mono: true,
      reveal: true,
      hint: '留空自动生成，客户端需填写相同令牌',
      autocomplete: 'new-password'
    });
    form.appendChild(token.node);

    var portStart = portField({
      id: 'rsPortStart',
      label: '外网端口范围 · 起始',
      value: cfg.portStart || 25565,
      placeholder: '1'
    });
    var portEnd = portField({
      id: 'rsPortEnd',
      label: '外网端口范围 · 结束',
      value: cfg.portEnd || 25565,
      placeholder: '100'
    });
    validators.push(portStart.validate, portEnd.validate);
    form.appendChild(el('div', { class: 'form-grid' }, portStart.node, portEnd.node));

    portEnd.input.addEventListener('input', function () {
      var a = Number(portStart.input.value);
      var b = Number(portEnd.input.value);
      if (a && b && b < a) portEnd.setError('结束端口不能小于起始端口');
    });

    var primary = el('button', { type: 'button', class: 'btn btn-primary btn-block' }, iconEl('play'), el('span', { text: '启动服务' }));
    var actions = el('div', { class: 'panel-actions' }, primary);
    var errEl = errorNotice();

    var tokenVal = el('span', { class: 'notice-val mono' });
    var tokenCopy = el('button', { type: 'button', class: 'btn btn-ghost btn-sm' }, iconEl('copy'), el('span', { text: '复制' }));
    tokenCopy.addEventListener('click', function () { copyWithToast(tokenVal.textContent, '令牌已复制'); });
    var tokenNotice = el('div', { class: 'notice notice-warn', hidden: true },
      iconEl('alert'),
      el('div', { class: 'notice-body' },
        el('span', { class: 'notice-key', text: '本次生成的令牌（仅显示一次）' }),
        tokenVal
      ),
      tokenCopy
    );

    var addrList = el('div', { class: 'addr-list' });
    var addrSig = null;
    var addrSection = el('div', { class: 'field', hidden: true },
      el('span', { class: 'section-label', text: '给访问者的地址' }),
      addrList
    );

    var clientBody = el('tbody');
    var clientSig = null;
    var clientDurEls = [];
    var clientSection = el('div', { class: 'field', hidden: true },
      el('span', { class: 'section-label', text: '在线客户端' }),
      el('div', { class: 'table-wrap' },
        el('table', { class: 'table' },
          el('thead', {}, el('tr', {},
            el('th', { text: '客户端' }),
            el('th', { text: '连接数' }),
            el('th', { text: '流量' }),
            el('th', { text: '在线时长' })
          )),
          clientBody
        )
      )
    );

    var historyBlock = el('div', { class: 'history-block', hidden: true });

    var node = el('div', { class: 'panel' }, form, actions, errEl.node, tokenNotice, addrSection, clientSection, historyBlock);

    primary.addEventListener('click', function () {
      var state = store.data;
      if (!state) return;
      if (primary.dataset.running === '1') {
        runPrimary(primary, '服务端已停止', function () {
          return apiSend('POST', '/api/relay/server/stop');
        });
        return;
      }
      if (!validateAll(validators)) {
        toast('请检查端口填写', 'error');
        return;
      }
      var cp = Number(controlPort.input.value);
      var dp = Number(dataPort.input.value);
      controlPort.setError(cp < 100 ? '控制端口需在 100-65535 之间' : '');
      dataPort.setError(dp < 100 ? '数据端口需在 100-65535 之间' : (dp === cp ? '数据端口不能与控制端口相同' : ''));
      if (cp < 100 || dp < 100 || dp === cp) {
        toast('请检查控制/数据端口填写', 'error');
        return;
      }
      var a = Number(portStart.input.value);
      var b = Number(portEnd.input.value);
      if (a < 100) {
        portStart.setError('起始端口需在 100-65535 之间');
        toast('外网端口范围无效', 'error');
        return;
      }
      if (b < a) {
        portEnd.setError('结束端口不能小于起始端口');
        toast('外网端口范围无效', 'error');
        return;
      }
      var body = {
        publicIP: String(publicIP.input.value).trim(),
        controlPort: Number(controlPort.input.value),
        dataPort: Number(dataPort.input.value),
        token: String(token.input.value),
        portStart: a,
        portEnd: b
      };
      runPrimary(primary, '中转服务已启动', function () {
        return apiSend('POST', '/api/relay/server/start', body);
      });
    });

    // 列表按内容签名增量更新：1 秒轮询下结构未变时不重建 DOM，避免闪烁与点击丢失。
    function renderAddresses(state) {
      var rs = state.relayServer || {};
      var ip = rs.publicIP || (state.serverSettings && state.serverSettings.publicIP) || '';
      var rows = [];
      (rs.clients || []).forEach(function (client) {
        (client.tunnels || []).forEach(function (t) {
          rows.push({
            name: t.name || '隧道',
            addr: formatAddr(ip, t.remoteStart, t.remoteEnd),
            pending: false
          });
        });
      });
      if (!rows.length) {
        (state.tunnels || []).forEach(function (t) {
          rows.push({
            name: t.name || '隧道',
            addr: formatAddr(ip, t.remoteStart, t.remoteEnd),
            pending: true
          });
        });
      }
      var sig = JSON.stringify(rows);
      if (sig === addrSig) return;
      addrSig = sig;
      if (!rows.length) {
        addrList.replaceChildren(el('p', { class: 'hint', text: '还没有隧道，新建隧道后这里会显示公网地址。' }));
        return;
      }
      addrList.replaceChildren();
      rows.forEach(function (row) {
        var copy = el('button', { type: 'button', class: 'mini-btn', title: '复制地址', 'aria-label': '复制地址' }, iconEl('copy'));
        copy.addEventListener('click', function () { copyWithToast(row.addr, '地址已复制'); });
        addrList.appendChild(el('div', { class: 'addr-row' },
          el('div', { class: 'addr-label' },
            el('span', { class: 'addr-name', text: row.name }),
            el('span', { class: 'addr-value mono' + (row.pending ? ' is-pending' : ''), text: row.addr })
          ),
          row.pending ? el('span', { class: 'tag tag-warn', text: '等待客户端登记' }) : null,
          copy
        ));
      });
    }

    function renderClients(state) {
      var rs = state.relayServer || {};
      var clients = rs.clients || [];
      var rows = clients.map(function (c) {
        var conns = 0;
        var bytes = 0;
        (c.tunnels || []).forEach(function (t) {
          conns += Number(t.conns) || 0;
          bytes += (Number(t.bytesIn) || 0) + (Number(t.bytesOut) || 0);
        });
        return { name: c.name || '客户端', remote: c.remoteAddr || '—', conns: conns, bytes: bytes, duration: c.duration };
      });
      // 在线时长每秒都在变，不参与结构签名：结构稳定时只更新时长单元格。
      var sig = JSON.stringify(rows.map(function (r) { return [r.name, r.remote, r.conns, r.bytes]; }));
      if (sig === clientSig) {
        rows.forEach(function (r, i) {
          if (clientDurEls[i]) clientDurEls[i].textContent = formatDuration(r.duration);
        });
        return;
      }
      clientSig = sig;
      clientDurEls = [];
      clientBody.replaceChildren();
      if (!rows.length) {
        clientBody.appendChild(el('tr', {}, el('td', { class: 'empty-cell', colspan: '4', text: '暂无在线客户端' })));
        return;
      }
      rows.forEach(function (r) {
        var dur = el('td', { class: 'num', text: formatDuration(r.duration) });
        clientDurEls.push(dur);
        clientBody.appendChild(el('tr', {},
          el('td', {},
            el('span', { class: 'cell-strong', text: r.name }),
            el('span', { class: 'cell-sub mono', text: r.remote })
          ),
          el('td', { class: 'num', text: String(r.conns) }),
          el('td', { class: 'num', text: formatBytes(r.bytes) }),
          dur
        ));
      });
    }

    return {
      node: node,
      update: function (state) {
        var rs = state.relayServer || {};
        var running = state.activeMode === 'relay-server';
        updatePrimary(primary, running, '启动服务', '停止服务端');
        setFormDisabled(form, running);

        if (!publicIP.input.value && rs.publicIP) publicIP.input.value = rs.publicIP;

        var generated = running ? String(state.serverToken || '') : '';
        tokenNotice.hidden = !generated;
        if (generated) tokenVal.textContent = generated;

        addrSection.hidden = !running;
        clientSection.hidden = !running;
        if (running) {
          renderAddresses(state);
          renderClients(state);
          renderHistory(historyBlock, rs.history);
        } else {
          historyBlock.hidden = true;
        }

        errEl.set(rs.error || '');
      }
    };
  }

  /* -------------------------------------------------------
     面板：中转客户端
     ------------------------------------------------------- */
  function buildRelayClientPanel(s) {
    var validators = [];
    var form = el('div', { class: 'panel-form' });

    var server = inputField({
      id: 'rcServer',
      label: '服务端地址',
      value: s.relayServerAddr || '',
      placeholder: '1.2.3.4 或域名',
      mono: true,
      hint: '中转服务端的公网 IP 或域名'
    });
    var controlPort = portField({
      id: 'rcPort',
      label: '控制端口',
      value: s.relayControlPort || 7000,
      placeholder: '7000'
    });
    validators.push(controlPort.validate);
    form.appendChild(el('div', { class: 'form-grid' }, server.node, controlPort.node));

    var token = inputField({
      id: 'rcToken',
      label: '访问令牌',
      type: 'password',
      value: s.relayToken || '',
      placeholder: '服务端要求的访问令牌',
      mono: true,
      reveal: true,
      autocomplete: 'off'
    });
    form.appendChild(token.node);

    var primary = el('button', { type: 'button', class: 'btn btn-primary btn-block' }, iconEl('play'), el('span', { text: '连接服务端' }));
    var actions = el('div', { class: 'panel-actions' }, primary);

    var msgEl = el('p', { class: 'result-status', hidden: true });
    var errEl = errorNotice();
    var fpVal = el('span', { class: 'meta-v mono' });
    var statusVal = el('span', { class: 'meta-v' });
    var tunnelList = el('div', { class: 'addr-list' });
    var tunnelSig = null;
    var historyBlock = el('div', { class: 'history-block', hidden: true });

    var result = el('div', { class: 'result-card', hidden: true },
      el('div', { class: 'result-head' },
        el('span', { class: 'result-title' }, el('span', { class: 'dot' }), el('span', { text: '服务端连接' }))
      ),
      msgEl,
      el('div', { class: 'meta-grid' },
        metaItem('连接状态', statusVal),
        metaItem('服务端指纹', fpVal)
      ),
      el('span', { class: 'section-label', text: '隧道公网地址' }),
      tunnelList
    );

    var node = el('div', { class: 'panel' }, form, actions, errEl.node, result, historyBlock);

    primary.addEventListener('click', function () {
      var state = store.data;
      if (!state) return;
      if (primary.dataset.running === '1') {
        runPrimary(primary, '已断开连接', function () {
          return apiSend('POST', '/api/relay/client/stop');
        });
        return;
      }
      var host = String(server.input.value).trim();
      if (!host) {
        server.input.classList.add('is-invalid');
        toast('请填写服务端地址', 'error');
        return;
      }
      server.input.classList.remove('is-invalid');
      if (!String(token.input.value).trim()) {
        token.input.classList.add('is-invalid');
        toast('请填写访问令牌', 'error');
        return;
      }
      token.input.classList.remove('is-invalid');
      if (!validateAll(validators)) {
        toast('请检查端口填写', 'error');
        return;
      }
      var body = {
        server: host,
        port: Number(controlPort.input.value),
        token: String(token.input.value).trim()
      };
      runPrimary(primary, '已发起连接', function () {
        return apiSend('POST', '/api/relay/client/start', body);
      });
    });

    return {
      node: node,
      update: function (state) {
        var rc = state.relayClient || {};
        var running = state.activeMode === 'relay-client';
        updatePrimary(primary, running, '连接服务端', '断开连接');
        setFormDisabled(form, running);

        result.hidden = !(running || (rc.phase && rc.phase !== 'stopped'));
        result.dataset.phase = rc.phase || '';
        var phaseText = rc.phase === 'connected' ? '已连接' : (rc.phase === 'connecting' ? '连接中' : (rc.phase === 'reconnecting' ? '重连中' : (rc.phase || '未连接')));
        statusVal.textContent = phaseText;
        fpVal.textContent = rc.serverFP || '—';

        msgEl.textContent = rc.message || '';
        msgEl.hidden = !rc.message;

        errEl.set(rc.error || '');
        if (result.hidden) {
          historyBlock.hidden = true;
        } else {
          renderHistory(historyBlock, rc.history);
        }

        var list = rc.tunnels || [];
        var tunnelRows = list.map(function (t) {
          return {
            name: t.name || '隧道',
            addr: t.publicAddr || formatAddr(rc.publicIP, t.remoteStart, t.remoteEnd),
            conns: Number(t.conns) || 0,
            bytes: (Number(t.bytesIn) || 0) + (Number(t.bytesOut) || 0),
            error: t.error || ''
          };
        });
        var sigNow = JSON.stringify(tunnelRows);
        if (sigNow !== tunnelSig) {
          tunnelSig = sigNow;
          tunnelList.replaceChildren();
          if (!tunnelRows.length) {
            tunnelList.appendChild(el('p', { class: 'hint', text: '服务端尚未下发隧道或尚未连接。' }));
          } else {
            tunnelRows.forEach(function (row) {
              var copy = el('button', { type: 'button', class: 'mini-btn', title: '复制地址', 'aria-label': '复制地址' }, iconEl('copy'));
              copy.addEventListener('click', function () { copyWithToast(row.addr, '地址已复制'); });
              tunnelList.appendChild(el('div', { class: 'addr-row' },
                el('div', { class: 'addr-label' },
                  el('span', { class: 'addr-name', text: row.name }),
                  el('span', { class: 'addr-value mono', text: row.addr })
                ),
                row.error ? el('span', { class: 'tag tag-warn', title: row.error, text: '登记失败' }) : null,
                el('span', { class: 'tag', text: '连接 ' + row.conns }),
                el('span', { class: 'tag', text: formatBytes(row.bytes) }),
                copy
              ));
            });
          }
        }
      }
    };
  }

  /* -------------------------------------------------------
     隧道列表
     ------------------------------------------------------- */
  function tunnelStats(s) {
    var map = {};
    function add(id, conns, bytesIn, bytesOut) {
      if (!id) return;
      if (!map[id]) map[id] = { conns: 0, bytes: 0 };
      map[id].conns += Number(conns) || 0;
      map[id].bytes += (Number(bytesIn) || 0) + (Number(bytesOut) || 0);
    }
    var rc = s.relayClient;
    if (rc && Array.isArray(rc.tunnels)) {
      rc.tunnels.forEach(function (t) { add(t.id, t.conns, t.bytesIn, t.bytesOut); });
    }
    var rs = s.relayServer;
    if (rs && Array.isArray(rs.clients)) {
      rs.clients.forEach(function (c) {
        (c.tunnels || []).forEach(function (t) { add(t.id, t.conns, t.bytesIn, t.bytesOut); });
      });
    }
    return map;
  }

  function buildTunnelCard(t) {
    var name = el('div', { class: 'tunnel-name', title: t.name || '' });
    var badge = el('span', { class: 'badge' });
    var port = el('div', { class: 'tunnel-port mono' });
    var connsVal = el('span', { class: 'tunnel-stat-v' });
    var bytesVal = el('span', { class: 'tunnel-stat-v' });
    var enabled = el('span', { class: 'enabled-tag' });

    var item = { node: null, tunnel: t, refs: { name: name, badge: badge, port: port, conns: connsVal, bytes: bytesVal, enabled: enabled } };

    var editBtn = el('button', { type: 'button', class: 'mini-btn', title: '编辑隧道', 'aria-label': '编辑隧道' }, iconEl('edit'));
    var delBtn = el('button', { type: 'button', class: 'mini-btn is-danger', title: '删除隧道', 'aria-label': '删除隧道' }, iconEl('trash'));
    editBtn.addEventListener('click', function () { openTunnelModal(item.tunnel); });
    delBtn.addEventListener('click', function () { confirmDeleteTunnel(item.tunnel); });

    item.node = el('article', { class: 'tunnel-card' },
      el('div', { class: 'tunnel-top' }, name, badge),
      port,
      el('div', { class: 'tunnel-stats' },
        el('div', {}, el('span', { class: 'tunnel-stat-k', text: '连接数' }), connsVal),
        el('div', {}, el('span', { class: 'tunnel-stat-k', text: '流量' }), bytesVal)
      ),
      el('div', { class: 'tunnel-foot' }, enabled, el('div', { class: 'tunnel-actions' }, editBtn, delBtn))
    );
    return item;
  }

  function updateTunnelCard(item, t, stat) {
    item.tunnel = t;
    item.refs.name.textContent = t.name || '未命名隧道';
    item.refs.name.title = t.name || '';
    var proto = t.proto === 'udp' ? 'udp' : (t.proto === 'both' ? 'both' : 'tcp');
    item.refs.badge.className = 'badge badge-' + proto;
    item.refs.badge.textContent = BADGE_TEXT[proto];
    item.refs.port.textContent = tunnelPortText(t);
    item.refs.conns.textContent = String(stat ? stat.conns : 0);
    item.refs.bytes.textContent = formatBytes(stat ? stat.bytes : 0);
    item.node.classList.toggle('is-disabled', t.enabled === false);
    item.refs.enabled.textContent = t.enabled === false ? '已停用' : '已启用';
    item.refs.enabled.classList.toggle('is-on', t.enabled !== false);
  }

  function renderTunnels(s) {
    var grid = $id('tunnelGrid');
    if (!grid) return;
    var list = Array.isArray(s.tunnels) ? s.tunnels : [];
    $id('tunnelCount').textContent = String(list.length);
    $id('tunnelEmpty').hidden = list.length > 0;
    grid.hidden = list.length === 0;

    var stats = tunnelStats(s);
    var seen = {};

    list.forEach(function (t, index) {
      if (!t.id) return;
      seen[t.id] = true;
      var item = store.tunnelItems.get(t.id);
      if (!item) {
        item = buildTunnelCard(t);
        store.tunnelItems.set(t.id, item);
      }
      updateTunnelCard(item, t, stats[t.id]);
      var currentNode = grid.children[index];
      if (currentNode !== item.node) grid.insertBefore(item.node, currentNode || null);
    });

    Array.from(store.tunnelItems.keys()).forEach(function (id) {
      if (!seen[id]) {
        var stale = store.tunnelItems.get(id);
        if (stale && stale.node) stale.node.remove();
        store.tunnelItems.delete(id);
      }
    });
  }

  /* -------------------------------------------------------
     弹窗系统
     ------------------------------------------------------- */
  // trapFocus 在容器内维持 Tab 焦点循环（模态框/日志抽屉可访问性）。
  function trapFocus(container) {
    if (!container) return;
    container.addEventListener('keydown', function (event) {
      if (event.key !== 'Tab') return;
      var selector = 'a[href], button:not([disabled]), input:not([disabled]), textarea:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])';
      var nodes = Array.prototype.filter.call(container.querySelectorAll(selector), function (n) {
        return !n.hidden && n.getClientRects().length > 0;
      });
      if (!nodes.length) return;
      var first = nodes[0];
      var last = nodes[nodes.length - 1];
      var active = document.activeElement;
      if (event.shiftKey) {
        if (active === first || !container.contains(active)) {
          event.preventDefault();
          last.focus();
        }
      } else if (active === last) {
        event.preventDefault();
        first.focus();
      }
    });
  }

  function openModal(opts) {
    closeModal();
    store.lastFocused = document.activeElement;
    var layer = $id('modalLayer');

    var closeBtn = el('button', { type: 'button', class: 'icon-btn icon-btn-sm', 'aria-label': '关闭' }, iconEl('close'));
    closeBtn.addEventListener('click', closeModal);

    var dialog = el('div', {
      class: 'modal' + (opts.small ? ' modal-sm' : ''),
      role: 'dialog',
      'aria-modal': 'true',
      'aria-labelledby': 'modalTitle'
    });
    trapFocus(dialog);

    var head = el('header', { class: 'modal-head' },
      el('div', { class: 'modal-head-main' },
        el('h2', { class: 'modal-title', id: 'modalTitle', text: opts.title || '' }),
        opts.subtitle ? el('p', { class: 'modal-sub', text: opts.subtitle }) : null
      ),
      closeBtn
    );

    var body = el('div', { class: 'modal-body' });
    if (opts.body !== null && opts.body !== undefined) {
      append(body, opts.body);
      dialog.appendChild(head);
      dialog.appendChild(body);
    } else {
      dialog.appendChild(head);
    }

    var foot = el('footer', { class: 'modal-foot' });
    append(foot, opts.footer);
    dialog.appendChild(foot);

    layer.replaceChildren(dialog);
    layer.hidden = false;
    document.body.style.overflow = 'hidden';

    var firstInput = dialog.querySelector('input:not([type="hidden"]), textarea, select');
    var focusTarget = firstInput || dialog.querySelector('.modal-foot .btn') || closeBtn;
    if (focusTarget) {
      setTimeout(function () { focusTarget.focus(); }, 30);
    }
    return dialog;
  }

  function closeModal() {
    var layer = $id('modalLayer');
    if (!layer || layer.hidden) return;
    layer.hidden = true;
    layer.replaceChildren();
    if ($id('logDrawer').hidden) document.body.style.overflow = '';
    if (store.lastFocused && typeof store.lastFocused.focus === 'function') {
      try { store.lastFocused.focus(); } catch (e) { /* 忽略 */ }
    }
    store.lastFocused = null;
  }

  function openConfirm(opts) {
    var confirmBtn = el('button', { type: 'button', class: 'btn ' + (opts.danger ? 'btn-danger' : 'btn-primary') },
      el('span', { text: opts.confirmText || '确定' }));
    var cancelBtn = el('button', { type: 'button', class: 'btn btn-ghost' }, el('span', { text: '取消' }));
    cancelBtn.addEventListener('click', closeModal);

    confirmBtn.addEventListener('click', function () {
      if (confirmBtn.dataset.loading === '1') return;
      setBtnLoading(confirmBtn, true);
      Promise.resolve()
        .then(opts.onConfirm)
        .then(function () {
          setBtnLoading(confirmBtn, false);
          closeModal();
        })
        .catch(function (err) {
          setBtnLoading(confirmBtn, false);
          confirmBtn.replaceChildren(el('span', { text: opts.confirmText || '确定' }));
          toast((err && err.message) ? err.message : '操作失败', 'error');
        });
    });

    openModal({
      title: opts.title,
      subtitle: opts.message,
      small: true,
      body: opts.body || null,
      footer: [cancelBtn, confirmBtn]
    });
  }

  /* -------------------------------------------------------
     隧道编辑 / 新建
     ------------------------------------------------------- */
  function openTunnelModal(tunnel) {
    var isEdit = !!(tunnel && tunnel.id);
    var t = tunnel || {};
    var model = {
      proto: t.proto === 'udp' ? 'udp' : (t.proto === 'both' ? 'both' : 'tcp'),
      portMode: t.portMode === 'range' ? 'range' : 'single',
      enabled: t.enabled !== false
    };

    var body = el('div', { class: 'panel-form' });

    var nameInput = el('input', {
      type: 'text',
      class: 'input',
      id: 'tunnelName',
      placeholder: '例如：家里的远程桌面',
      value: t.name || '',
      maxlength: '48',
      spellcheck: 'false'
    });
    var nameErr = el('p', { class: 'field-error', hidden: true });
    body.appendChild(el('div', { class: 'field' },
      el('label', { class: 'label', for: 'tunnelName', text: '隧道名称' }),
      nameInput,
      nameErr
    ));

    var proto = choiceGroup({
      label: '协议',
      options: [{ v: 'tcp', t: 'TCP' }, { v: 'udp', t: 'UDP' }, { v: 'both', t: 'TCP+UDP' }],
      value: model.proto,
      onChange: function (v) { model.proto = v; }
    });
    body.appendChild(el('div', { class: 'field' },
      el('span', { class: 'label', text: '协议' }),
      proto.node,
      el('p', { class: 'hint', text: '选择 TCP+UDP 时两者使用相同端口' })
    ));

    var startValue = t.portMode === 'range' ? (t.portStart || t.port) : (t.port || t.portStart);
    var single = portField({
      id: 'tunnelPort',
      label: '端口',
      value: startValue || 25565,
      placeholder: '25565'
    });
    var rangeStart = portField({
      id: 'tunnelPortStart',
      label: '起始端口',
      value: t.portStart || 25565,
      placeholder: '1'
    });
    var rangeEnd = portField({
      id: 'tunnelPortEnd',
      label: '结束端口',
      value: t.portEnd || 25565,
      placeholder: '100'
    });

    var singleWrap = el('div', { class: 'field' }, single.node);
    var rangeWrap = el('div', { class: 'form-grid' }, rangeStart.node, rangeEnd.node);
    body.appendChild(singleWrap);
    body.appendChild(rangeWrap);

    var modeChoice = choiceGroup({
      label: '端口模式',
      options: [{ v: 'single', t: '单端口' }, { v: 'range', t: '端口范围' }],
      value: model.portMode,
      onChange: function (v) {
        model.portMode = v;
        syncMode();
      }
    });
    body.insertBefore(el('div', { class: 'field' },
      el('span', { class: 'label', text: '端口模式' }),
      modeChoice.node
    ), singleWrap);

    var localHost = el('input', {
      type: 'text',
      class: 'input mono',
      id: 'tunnelLocalHost',
      placeholder: '127.0.0.1',
      value: t.localHost || '127.0.0.1',
      spellcheck: 'false'
    });
    body.appendChild(el('div', { class: 'field' },
      el('label', { class: 'label', for: 'tunnelLocalHost', text: '内网地址' }),
      localHost,
      el('p', { class: 'hint', text: '通常保持 127.0.0.1，也可填写局域网内其它主机' })
    ));

    var remoteSingle = portField({
      id: 'tunnelRemote',
      label: '外网端口（中转用）',
      value: t.remoteStart || startValue || 25565,
      placeholder: '25565'
    });
    var remoteStart = portField({
      id: 'tunnelRemoteStart',
      label: '外网起始端口',
      value: t.remoteStart || t.portStart || 25565,
      placeholder: '1'
    });
    var remoteEnd = portField({
      id: 'tunnelRemoteEnd',
      label: '外网结束端口',
      value: t.remoteEnd || t.portEnd || 25565,
      placeholder: '100'
    });
    var remoteSingleWrap = el('div', { class: 'field' }, remoteSingle.node);
    var remoteRangeWrap = el('div', { class: 'form-grid' }, remoteStart.node, remoteEnd.node);
    body.appendChild(remoteSingleWrap);
    body.appendChild(remoteRangeWrap);

    var enabledSwitch = el('button', {
      type: 'button',
      class: 'switch',
      role: 'switch',
      'aria-checked': model.enabled ? 'true' : 'false',
      'aria-label': '启用隧道'
    });
    var enabledText = el('span', { text: model.enabled ? '已启用' : '已停用' });
    enabledSwitch.addEventListener('click', function () {
      model.enabled = enabledSwitch.getAttribute('aria-checked') !== 'true';
      enabledSwitch.setAttribute('aria-checked', model.enabled ? 'true' : 'false');
      enabledText.textContent = model.enabled ? '已启用' : '已停用';
    });
    body.appendChild(el('div', { class: 'switch-row' },
      el('span', { class: 'switch-label' },
        el('strong', { text: '启用该隧道' }),
        el('span', { text: '停用后中转模式不会开放这条隧道' })
      ),
      el('div', { class: 'inline-actions' }, enabledText, enabledSwitch)
    ));

    var chips = el('div', { class: 'chips' });
    PRESETS.forEach(function (preset) {
      var chip = el('button', { type: 'button', class: 'chip', text: preset.name });
      chip.title = preset.name + ' · ' + preset.port;
      chip.addEventListener('click', function () {
        if (!nameInput.value.trim()) nameInput.value = preset.name;
        model.proto = preset.proto;
        proto.set(preset.proto);
        if (model.portMode === 'single') {
          single.input.value = String(preset.port);
          remoteSingle.input.value = String(preset.port);
          single.validate();
          remoteSingle.validate();
        } else {
          rangeStart.input.value = String(preset.port);
          rangeEnd.input.value = String(preset.port);
          remoteStart.input.value = String(preset.port);
          remoteEnd.input.value = String(preset.port);
        }
      });
      chips.appendChild(chip);
    });
    body.appendChild(el('div', { class: 'field' },
      el('span', { class: 'label', text: '常用服务预设' }),
      chips
    ));

    function syncMode() {
      singleWrap.hidden = model.portMode !== 'single';
      rangeWrap.hidden = model.portMode !== 'range';
      remoteSingleWrap.hidden = model.portMode !== 'single';
      remoteRangeWrap.hidden = model.portMode !== 'range';
    }
    syncMode();

    var cancelBtn = el('button', { type: 'button', class: 'btn btn-ghost' }, el('span', { text: '取消' }));
    cancelBtn.addEventListener('click', closeModal);
    var saveBtn = el('button', { type: 'button', class: 'btn btn-primary' },
      iconEl('check'), el('span', { text: isEdit ? '保存修改' : '创建隧道' }));

    saveBtn.addEventListener('click', function () {
      if (saveBtn.dataset.loading === '1') return;
      var name = String(nameInput.value).trim();
      if (!name) {
        nameInput.classList.add('is-invalid');
        nameErr.textContent = '请输入隧道名称';
        nameErr.hidden = false;
        nameInput.focus();
        return;
      }
      nameInput.classList.remove('is-invalid');
      nameErr.hidden = true;

      var payload = {
        name: name,
        proto: model.proto,
        portMode: model.portMode,
        localHost: String(localHost.value).trim() || '127.0.0.1',
        enabled: model.enabled
      };

      if (model.portMode === 'single') {
        if (!single.validate()) { toast('端口需在 1-65535 之间', 'error'); return; }
        if (!remoteSingle.validate()) { toast('外网端口需在 1-65535 之间', 'error'); return; }
        var p = Number(single.input.value);
        var rp = Number(remoteSingle.input.value || p);
        payload.port = p;
        payload.portStart = p;
        payload.portEnd = p;
        payload.remoteStart = rp;
        payload.remoteEnd = rp;
      } else {
        var okStart = rangeStart.validate();
        var okEnd = rangeEnd.validate();
        if (!okStart || !okEnd) { toast('端口需在 1-65535 之间', 'error'); return; }
        var a = Number(rangeStart.input.value);
        var b = Number(rangeEnd.input.value);
        if (b < a) {
          rangeEnd.setError('结束端口不能小于起始端口');
          toast('端口范围无效', 'error');
          return;
        }
        if (b - a > 1024) {
          rangeEnd.setError('端口范围最多支持 1024 个端口');
          toast('单条隧道最多支持 1024 个端口', 'error');
          return;
        }
        var ra = Number(remoteStart.input.value || a);
        var rb = Number(remoteEnd.input.value || b);
        if (rb < ra) {
          remoteEnd.setError('结束端口不能小于起始端口');
          toast('外网端口范围无效', 'error');
          return;
        }
        if ((b - a) !== (rb - ra)) {
          remoteEnd.setError('外网端口数量需与内网端口数量一致');
          toast('外网端口数量需与内网端口数量一致', 'error');
          return;
        }
        payload.port = a;
        payload.portStart = a;
        payload.portEnd = b;
        payload.remoteStart = ra;
        payload.remoteEnd = rb;
      }

      if (isEdit) payload.id = t.id;

      runSaveAction(saveBtn, 'check', isEdit ? '保存修改' : '创建隧道', function () {
        return apiSend('POST', '/api/tunnels', payload);
      }, function () {
        closeModal();
        toast(isEdit ? '隧道已保存' : '隧道已创建', 'success');
        sleep(150).then(refresh);
      });
    });

    openModal({
      title: isEdit ? '编辑隧道' : '新建隧道',
      subtitle: isEdit ? '修改后需重启中转服务才会生效' : '隧道决定中转模式对外暴露的端口',
      body: body,
      footer: [cancelBtn, saveBtn]
    });
  }

  function confirmDeleteTunnel(t) {
    if (!t || !t.id) return;
    openConfirm({
      title: '删除隧道',
      message: '确定要删除「' + (t.name || '未命名隧道') + '」吗？此操作不可撤销。',
      confirmText: '删除隧道',
      danger: true,
      onConfirm: function () {
        return apiSend('DELETE', '/api/tunnels?id=' + encodeURIComponent(t.id)).then(function () {
          toast('隧道已删除', 'success');
          return sleep(150).then(refresh);
        });
      }
    });
  }

  /* -------------------------------------------------------
     高级设置（STUN）
     ------------------------------------------------------- */
  function openAdvancedModal() {
    var s = store.data || {};
    var servers = Array.isArray(s.stun) ? s.stun : [];
    var ta = el('textarea', {
      class: 'input mono',
      id: 'stunList',
      rows: '5',
      placeholder: 'stun.example.com:3478',
      spellcheck: 'false'
    });
    ta.value = servers.join('\n');

    var body = el('div', { class: 'panel-form' },
      el('div', { class: 'field' },
        el('label', { class: 'label', for: 'stunList', text: 'STUN 服务器列表' }),
        ta,
        el('p', { class: 'hint', text: '每行一个，格式 host:port。用于 P2P 探测本机 NAT 类型与公网映射。' })
      )
    );

    var cancelBtn = el('button', { type: 'button', class: 'btn btn-ghost' }, el('span', { text: '取消' }));
    cancelBtn.addEventListener('click', closeModal);
    var saveBtn = el('button', { type: 'button', class: 'btn btn-primary' }, iconEl('check'), el('span', { text: '保存设置' }));

    saveBtn.addEventListener('click', function () {
      if (saveBtn.dataset.loading === '1') return;
      var list = String(ta.value).split('\n').map(function (line) {
        return line.trim();
      }).filter(function (line) {
        return line.length > 0;
      });
      if (list.length < 1 || list.length > 16) {
        toast('STUN 服务器数量必须在 1-16 之间', 'error');
        return;
      }
      for (var si = 0; si < list.length; si++) {
        var m = /^(.+):(\d{1,5})$/.exec(list[si]);
        if (!m || Number(m[2]) < 1 || Number(m[2]) > 65535) {
          toast('STUN 服务器地址不合法：' + list[si], 'error');
          return;
        }
      }
      runSaveAction(saveBtn, 'check', '保存设置', function () {
        return apiSend('POST', '/api/stun', { servers: list });
      }, function () {
        closeModal();
        toast('STUN 设置已保存', 'success');
        sleep(150).then(refresh);
      });
    });

    openModal({
      title: '高级设置',
      subtitle: 'P2P 打洞依赖 STUN 服务器探测本机网络环境',
      body: body,
      footer: [cancelBtn, saveBtn]
    });
  }

  /* -------------------------------------------------------
     日志抽屉
     ------------------------------------------------------- */
  function openLogs() {
    $id('logDrawer').hidden = false;
    $id('logBackdrop').hidden = false;
    store.logsOpen = true;
    document.body.style.overflow = 'hidden';
    loadLogs();
  }

  function closeLogs() {
    $id('logDrawer').hidden = true;
    $id('logBackdrop').hidden = true;
    store.logsOpen = false;
    if ($id('modalLayer').hidden) document.body.style.overflow = '';
  }

  function loadLogs() {
    var listEl = $id('logList');
    if (!listEl || store.logBusy) return;
    store.logBusy = true;
    var hasList = listEl.children.length > 0;
    // 已有列表时刷新不替换成 loading，避免 1 秒轮询/手动刷新导致抽屉闪烁。
    if (!hasList) {
      listEl.replaceChildren(el('div', { class: 'log-loading' },
        el('span', { class: 'spinner' }),
        el('span', { text: '正在读取日志…' })
      ));
    }
    apiGet('/api/logs').then(function (data) {
      var entries = (data && data.entries) || [];
      var path = (data && data.path) || (store.data && store.data.logPath) || '';
      $id('logPath').textContent = path;
      $id('logCount').textContent = entries.length + ' 条';
      listEl.replaceChildren();
      if (!entries.length) {
        listEl.appendChild(el('div', { class: 'log-empty' }, el('span', { text: '暂无日志' })));
        return;
      }
      var frag = document.createDocumentFragment();
      entries.forEach(function (entry) {
        var level = String(entry.level || 'INFO').toUpperCase();
        frag.appendChild(el('div', { class: 'log-row', dataset: { level: level } },
          el('span', { class: 'log-time', text: entry.time || '' }),
          el('span', { class: 'log-level', text: level }),
          el('span', { class: 'log-msg', text: entry.msg || '' })
        ));
      });
      listEl.appendChild(frag);
      listEl.scrollTop = listEl.scrollHeight;
    }).catch(function (err) {
      var msg = '日志读取失败：' + ((err && err.message) ? err.message : '未知错误');
      if (hasList && listEl.children.length) {
        toast(msg, 'error');
      } else {
        listEl.replaceChildren(el('div', { class: 'log-empty' }, el('span', { text: msg })));
      }
    }).then(function () {
      store.logBusy = false;
    });
  }

  function clearLogs() {
    if (store.logBusy) return;
    // 清空日志不可恢复：复用自绘确认框，不再静默直接删除。
    openConfirm({
      title: '清空日志',
      message: '确定要清空全部运行日志吗？此操作不可撤销（已导出的文件不受影响）。',
      confirmText: '清空日志',
      danger: true,
      onConfirm: function () {
        return apiSend('DELETE', '/api/logs').then(function () {
          toast('日志已清空', 'success');
          loadLogs();
        });
      }
    });
  }

  function exportLogs() {
    var btn = $id('btnLogExport');
    if (btn && btn.disabled) return;
    if (btn) btn.disabled = true;
    // 用 fetch 下载：HTTP 错误/断网时能给出明确提示，而不是静默失败。
    fetch('/api/logs/export', { cache: 'no-store' }).then(function (res) {
      if (!res.ok) throw new Error('请求失败（HTTP ' + res.status + '）');
      return res.blob();
    }).then(function (blob) {
      var url = URL.createObjectURL(blob);
      var a = document.createElement('a');
      a.href = url;
      a.download = 'hq-iplauncher-logs.txt';
      a.style.display = 'none';
      document.body.appendChild(a);
      a.click();
      setTimeout(function () { a.remove(); URL.revokeObjectURL(url); }, 0);
      toast('日志已导出', 'success');
    }).catch(function (err) {
      toast('日志导出失败：' + ((err && err.message) ? err.message : '未知错误'), 'error');
    }).then(function () {
      if (btn) btn.disabled = false;
    });
  }

  /* -------------------------------------------------------
     控制台提示
     ------------------------------------------------------- */
  function showConsoleHint(text, detail) {
    var box = $id('consoleHint');
    if (!box) return;
    $id('consoleHintText').textContent = text;
    box.title = detail || '';
    box.hidden = false;
  }

  function hideConsoleHint() {
    var box = $id('consoleHint');
    if (box) box.hidden = true;
  }

  /* -------------------------------------------------------
     事件绑定
     ------------------------------------------------------- */
  function bindTopbar() {
    $id('modeSwitch').addEventListener('click', function (event) {
      var btn = event.target.closest ? event.target.closest('.mode-btn') : null;
      if (!btn) return;
      var s = store.data;
      if (!s) return;
      var target = btn.dataset.mode;
      var active = s.activeMode || '';
      var sameModeRunning = (target === 'p2p' && active.indexOf('p2p') === 0) ||
        (target === 'relay' && active.indexOf('relay') === 0);
      if (active && !sameModeRunning) {
        toast('请先停止当前运行的模式', 'error');
        return;
      }
      if (s.mode === target) return;
      apiSend('POST', '/api/mode', { mode: target }).then(function () {
        store.roleSig = '';
        return refresh();
      }).catch(function (err) {
        toast((err && err.message) ? err.message : '切换模式失败', 'error');
      });
    });

    $id('roleSwitch').addEventListener('click', function (event) {
      var btn = event.target.closest ? event.target.closest('.role-btn') : null;
      if (!btn) return;
      var s = store.data;
      if (!s) return;
      if (s.activeMode) {
        toast('请先停止当前运行的模式', 'error');
        return;
      }
      var role = btn.dataset.role;
      if (s.mode === 'relay') {
        if (ui.relayRole === role) return;
        ui.relayRole = role;
        ui.relayRoleTouched = true;
        try { localStorage.setItem('hq.relayRole', role); } catch (e) { /* 忽略 */ }
        store.roleSig = '';
        if (store.data) render();
        return;
      }
      var current = s.role === 'access' ? 'access' : 'share';
      if (current === role) return;
      apiSend('POST', '/api/p2p/role', { role: role }).then(function () {
        store.roleSig = '';
        return refresh();
      }).catch(function (err) {
        toast((err && err.message) ? err.message : '切换角色失败', 'error');
      });
    });

    $id('themeToggle').addEventListener('click', function () {
      var next = document.documentElement.dataset.theme === 'light' ? 'dark' : 'light';
      applyTheme(next);
      store.pending.theme = next;
      apiSend('POST', '/api/theme', { theme: next }).catch(function () {
        store.pending.theme = '';
      });
    });

    var dots = document.querySelectorAll('.accent-dot');
    Array.prototype.forEach.call(dots, function (dot) {
      dot.addEventListener('click', function () {
        var accent = dot.dataset.accent;
        if (document.documentElement.dataset.accent === accent) return;
        applyAccent(accent);
        store.pending.accent = accent;
        apiSend('POST', '/api/accent', { accent: accent }).catch(function () {
          store.pending.accent = '';
        });
      });
    });

    $id('btnAdvanced').addEventListener('click', function () {
      if (store.data && store.data.activeMode) {
        toast('请先停止当前运行的模式', 'error');
        return;
      }
      openAdvancedModal();
    });
  }

  function showQuitOverlay() {
    // 主动退出后不再轮询本地接口，避免退出遮罩后还持续报错刷提示。
    store.pollStopped = true;
    if (store.pollTimer) clearInterval(store.pollTimer);
    removeOfflineOverlay();
    var overlay = el('div', { class: 'quit-overlay' },
      el('div', { class: 'quit-card' },
        el('div', { class: 'quit-mark', text: 'H' }),
        el('h2', { text: 'hq-IPlauncher 已退出' }),
        el('p', { text: '所有隧道已停止，现在可以关闭此页面。再次双击 hq-IPlauncher.exe 即可重新打开控制台。' })
      )
    );
    document.body.appendChild(overlay);
  }

  // removeOfflineOverlay 在本地服务恢复响应后移除离线遮罩。
  function removeOfflineOverlay() {
    var node = $id('offlineOverlay');
    if (node) node.remove();
  }

  // showOfflineOverlay 在连续多次无法连接本地服务时展示可重试的引导遮罩，
  // 避免只显示开发者向的请求错误，让用户明确知道程序已退出/无响应且可重试。
  function showOfflineOverlay() {
    if (store.pollStopped || $id('offlineOverlay')) return;
    var retryBtn = el('button', { type: 'button', class: 'btn btn-primary btn-sm', text: '重试连接' });
    retryBtn.addEventListener('click', function () {
      if (retryBtn.disabled) return;
      retryBtn.disabled = true;
      retryBtn.textContent = '正在重试…';
      refresh().then(function () {
        if ($id('offlineOverlay')) {
          retryBtn.disabled = false;
          retryBtn.textContent = '重试连接';
        }
      });
    });
    var overlay = el('div', {
      class: 'quit-overlay',
      id: 'offlineOverlay',
      role: 'alertdialog',
      'aria-label': '无法连接本地服务'
    },
      el('div', { class: 'quit-card' },
        el('div', { class: 'quit-mark', text: '!' }),
        el('h2', { text: '无法连接本地服务' }),
        el('p', { text: 'hq-IPlauncher 可能已退出或本地服务暂时无响应。请确认程序仍在运行；如已退出，请重新启动 hq-IPlauncher。' }),
        el('div', { class: 'inline-actions' }, retryBtn)
      )
    );
    document.body.appendChild(overlay);
  }

  function bindFooter() {
    $id('btnCopyConfig').addEventListener('click', function () {
      var path = store.data && store.data.configPath;
      if (!path) {
        toast('尚未获取到配置路径', 'error');
        return;
      }
      copyWithToast(path, '配置路径已复制');
    });

    $id('btnLogs').addEventListener('click', openLogs);
    var quitBtn = $id('btnQuit');
    if (quitBtn) {
      quitBtn.addEventListener('click', function () {
        // 与其他危险操作一致，使用自绘确认框而不是浏览器原生 confirm。
        openConfirm({
          title: '退出 hq-IPlauncher',
          message: '退出后正在运行的隧道会立即断开，确定要退出吗？',
          confirmText: '退出',
          danger: true,
          onConfirm: function () {
            return apiSend('POST', '/api/quit').then(function () {
              closeModal();
              showQuitOverlay();
            });
          }
        });
      });
    }
    $id('btnNewTunnel').addEventListener('click', function () { openTunnelModal(null); });
    $id('btnEmptyNew').addEventListener('click', function () { openTunnelModal(null); });

    $id('btnLogClose').addEventListener('click', closeLogs);
    $id('logBackdrop').addEventListener('click', closeLogs);
    $id('btnLogRefresh').addEventListener('click', loadLogs);
    $id('btnLogClear').addEventListener('click', clearLogs);
    $id('btnLogExport').addEventListener('click', exportLogs);
  }

  function bindGlobal() {
    var layer = $id('modalLayer');
    trapFocus($id('logDrawer'));
    // 只有「在遮罩上按下、也在遮罩上释放」才算点击外部。
    // 在输入框内拖选文字到弹窗外释放时，浏览器同样会把 click 派发到遮罩，
    // 仅凭 event.target 判断会误关弹窗。
    var pressedOnLayer = false;
    layer.addEventListener('mousedown', function (event) {
      pressedOnLayer = (event.target === layer);
    });
    layer.addEventListener('click', function (event) {
      if (event.target === layer && pressedOnLayer) closeModal();
      pressedOnLayer = false;
    });

    document.addEventListener('keydown', function (event) {
      if (event.key !== 'Escape' && event.key !== 'Esc') return;
      if (!layer.hidden) {
        closeModal();
        return;
      }
      if (!$id('logDrawer').hidden) closeLogs();
    });
  }

  /* -------------------------------------------------------
     启动
     ------------------------------------------------------- */
  function bootstrapPrefs() {
    try {
      var theme = localStorage.getItem('hq.theme');
      if (theme === 'light' || theme === 'dark') document.documentElement.dataset.theme = theme;
      var accent = localStorage.getItem('hq.accent');
      if (accent) applyAccent(accent);
      var savedRole = localStorage.getItem('hq.relayRole');
      if (savedRole === 'server' || savedRole === 'client') {
        ui.relayRole = savedRole;
        ui.relayRoleTouched = true;
      }
    } catch (e) {
      applyAccent(document.documentElement.dataset.accent || 'indigo');
    }
  }

  function init() {
    bootstrapPrefs();
    bindTopbar();
    bindFooter();
    bindGlobal();
    refresh();
    store.pollTimer = setInterval(function () {
      if (store.pollStopped) return;
      refresh();
    }, 1000);
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
