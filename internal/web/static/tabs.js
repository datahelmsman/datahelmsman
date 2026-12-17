// Tabs of the IDE layout, one bar per pane. The server marks the page it just
// rendered with data-* attributes on .ctx (connection and, for tables,
// collections, the console and diagrams, a tab); this script remembers the
// panes and their tabs in sessionStorage and draws the bars. Without it the
// server-rendered bar shows the current tab only.
(function () {
  'use strict';
  var KEY = 'datacraft.tabs.v2';
  var MAX_PER_PANE = 16;
  var state = { panes: [{ tabs: [], active: '', home: '' }], focus: 0 };

  function load() {
    try {
      var data = JSON.parse(sessionStorage.getItem(KEY));
      if (data && Array.isArray(data.panes) && data.panes.length) return data;
    } catch (e) { /* damaged or unavailable: start over */ }
    return { panes: [{ tabs: [], active: '', home: '' }], focus: 0 };
  }
  function save() {
    try { sessionStorage.setItem(KEY, JSON.stringify(state)); } catch (e) { /* private mode */ }
  }
  function safeURL(url) {
    return typeof url === 'string' && url.charAt(0) === '/' && url.charAt(1) !== '/' ? url : '/';
  }
  function safeIcon(name) {
    return typeof name === 'string' && /^[a-z-]+$/.test(name) ? name : 'db';
  }
  function find(list, key, value) {
    for (var i = 0; i < list.length; i++) if (list[i][key] === value) return list[i];
    return null;
  }
  function panes() { return window.DCPanes.all(); }
  function ctxOf(pane) { return pane.querySelector('.ctx'); }
  function here() { return location.pathname + location.search; }

  // update records the page that was just shown in a pane.
  function update(ps, ctx) {
    if (!ctx.getAttribute('data-conn')) return;
    ps.home = ctx.getAttribute('data-home') || ps.home;
    var key = ctx.getAttribute('data-tab-key');
    if (!key) return;
    var tab = find(ps.tabs, 'key', key);
    if (!tab) {
      tab = { key: key };
      ps.tabs.push(tab);
      if (ps.tabs.length > MAX_PER_PANE) {
        for (var i = 0; i < ps.tabs.length; i++) {
          if (ps.tabs[i].key !== key) { ps.tabs.splice(i, 1); break; }
        }
      }
    }
    tab.url = ctx.getAttribute('data-tab-url');
    tab.title = ctx.getAttribute('data-tab-title');
    tab.hint = ctx.getAttribute('data-tab-hint');
    tab.icon = ctx.getAttribute('data-tab-icon');
    tab.conn = ctx.getAttribute('data-conn-name');
    ps.active = key;
  }

  function icon(name) {
    var span = document.createElement('span');
    span.className = 'ico';
    span.setAttribute('aria-hidden', 'true');
    name = safeIcon(name);
    span.innerHTML = '<svg class="ico-l"><use href="#l-' + name + '"/></svg><svg class="ico-d"><use href="#d-' + name + '"/></svg>';
    return span;
  }

  function tabNode(tab, active) {
    var wrap = document.createElement('span');
    wrap.className = 'tab' + (active ? ' active' : '');
    var a = document.createElement('a');
    var url = safeURL(tab.url);
    a.setAttribute('href', url);
    a.setAttribute('hx-get', url);
    a.setAttribute('hx-target', '#content');
    a.setAttribute('hx-push-url', 'true');
    a.title = (tab.conn ? tab.conn + ' · ' : '') + (tab.hint || tab.title || '');
    a.appendChild(icon(tab.icon));
    a.appendChild(document.createTextNode(' ' + (tab.title || '')));
    if (tab.conn) {
      var small = document.createElement('small');
      small.className = 'tab-conn';
      small.textContent = tab.conn;
      a.appendChild(small);
    }
    wrap.appendChild(a);
    var x = document.createElement('button');
    x.type = 'button';
    x.className = 'tab-x';
    x.setAttribute('data-close', tab.key);
    x.setAttribute('aria-label', 'Close ' + (tab.title || 'tab'));
    x.textContent = '×';
    wrap.appendChild(x);
    return wrap;
  }

  function render() {
    var list = panes();
    list.forEach(function (pane, i) {
      var bar = pane.querySelector('.pane-tabs');
      var ps = state.panes[i];
      if (!bar || !ps) return;
      bar.textContent = '';
      ps.tabs.forEach(function (tab) { bar.appendChild(tabNode(tab, tab.key === ps.active)); });
      if (window.htmx) htmx.process(bar);
    });
  }

  function setStatus(pane) {
    var ctx = pane && ctxOf(pane);
    var el = document.getElementById('status-conn');
    var text = ctx && ctx.getAttribute('data-status');
    if (el && text) el.textContent = text;
  }

  // sync records what a pane shows. A pane that is not focused shows the page
  // it was last asked for; the focused one the address of the window.
  function sync(pane) {
    var i = window.DCPanes.index(pane);
    var ctx = ctxOf(pane);
    if (i < 0 || !ctx || !state.panes[i]) return;
    update(state.panes[i], ctx);
    if (pane.classList.contains('focused') && !window.DCPanes.busy()) {
      pane.setAttribute('data-url', here());
      state.focus = i;
      setStatus(pane);
    }
    save();
    render();
  }

  function open(pane, url) {
    if (!window.htmx) { window.location.assign(url); return Promise.resolve(); }
    window.DCPanes.focus(pane);
    return htmx.ajax('GET', url, { target: '#content', swap: 'innerHTML' }).then(function () {
      try { history.pushState({}, '', url); } catch (e) { /* ignore */ }
      pane.setAttribute('data-url', url);
    });
  }

  function indexURL() {
    var link = document.querySelector('.menu-items a');
    return link ? link.getAttribute('href') : '/';
  }

  function closeTab(pane, key) {
    var i = window.DCPanes.index(pane);
    var ps = state.panes[i];
    if (!ps) return;
    var at = ps.tabs.indexOf(find(ps.tabs, 'key', key));
    if (at < 0) return;
    var wasActive = ps.active === key;
    ps.tabs.splice(at, 1);
    if (!wasActive) { save(); render(); return; }
    var next = ps.tabs[Math.min(at, ps.tabs.length - 1)];
    ps.active = next ? next.key : '';
    save();
    if (next) { open(pane, next.url); return; }
    if (panes().length > 1) { closePane(pane); return; }
    if (ps.home) open(pane, ps.home); else window.location.assign(indexURL());
  }

  function splitPane(pane) {
    var i = window.DCPanes.index(pane);
    var ps = state.panes[i];
    if (!ps) return;
    var fresh = window.DCPanes.create(pane);
    if (!fresh) return;
    var tab = find(ps.tabs, 'key', ps.active);
    var copy = { tabs: tab ? [JSON.parse(JSON.stringify(tab))] : [], active: tab ? tab.key : '', home: ps.home };
    state.panes.splice(i + 1, 0, copy);
    state.focus = i + 1;
    save();
    render();
    window.DCPanes.focus(fresh);
    if (tab) open(fresh, tab.url);
    else if (ps.home) open(fresh, ps.home);
  }

  function closePane(pane) {
    var i = window.DCPanes.index(pane);
    if (i < 0 || panes().length < 2) return;
    state.panes.splice(i, 1);
    window.DCPanes.remove(pane);
    var now = window.DCPanes.focused();
    state.focus = window.DCPanes.index(now);
    save();
    render();
  }

  // restore builds the panes of this browser tab. The page the server
  // rendered belongs to the pane that had the focus; the others reload the
  // page they last showed.
  function restore() {
    state = load();
    var host = document.querySelector('.panes');
    var server = panes()[0];
    if (!host || !server) return;
    if (state.focus < 0 || state.focus >= state.panes.length) state.focus = 0;
    for (var n = 1; n < state.panes.length; n++) window.DCPanes.create(panes()[panes().length - 1]);
    if (state.focus > 0) host.insertBefore(server, panes()[state.focus] ? panes()[state.focus].nextSibling : null);
    window.DCPanes.mark();
    server.setAttribute('data-url', here());
    sync(server);
    var chain = Promise.resolve();
    panes().forEach(function (pane, i) {
      if (pane === server) return;
      var ps = state.panes[i];
      var tab = ps && find(ps.tabs, 'key', ps.active);
      var url = tab ? tab.url : ps && ps.home;
      if (!url) return;
      chain = chain.then(function () {
        pane.setAttribute('data-url', url);
        return window.DCPanes.loadIn(pane, url);
      });
    });
    chain.then(function () { render(); document.dispatchEvent(new CustomEvent('dc:panes-ready')); });
  }

  document.addEventListener('DOMContentLoaded', function () {
    if (document.querySelector('.panes')) restore();
  });

  function paneOf(target) { return target && target.closest && target.closest('.pane'); }
  document.addEventListener('htmx:afterSettle', function (event) {
    var target = event.target;
    if (!target || !target.classList) return;
    if (target.classList.contains('pane-content') || target.classList.contains('ctx')) {
      var pane = paneOf(target);
      if (pane) sync(pane);
    }
  });
  document.addEventListener('htmx:historyRestore', function () {
    state.panes.length = Math.max(1, Math.min(state.panes.length, panes().length));
    var pane = window.DCPanes.focused();
    if (pane) sync(pane);
  });
  // Searches inside a page push a new URL without replacing .ctx: the active
  // tab should reopen with them.
  document.addEventListener('htmx:pushedIntoHistory', function () {
    var pane = window.DCPanes.focused();
    if (!pane) return;
    pane.setAttribute('data-url', here());
    var ps = state.panes[window.DCPanes.index(pane)];
    var tab = ps && find(ps.tabs, 'key', ps.active);
    if (tab && location.pathname === tab.key) {
      tab.url = here();
      save();
    }
  });
  // The URL of the window follows the focus.
  document.addEventListener('dc:pane-focus', function (event) {
    var pane = event.detail.pane;
    state.focus = window.DCPanes.index(pane);
    setStatus(pane);
    if (window.DCPanes.busy()) return;
    var url = pane.getAttribute('data-url');
    if (url) { try { history.replaceState(history.state, '', url); } catch (e) { /* ignore */ } }
    save();
  });

  document.addEventListener('click', function (event) {
    var target = event.target;
    var action = target.closest && target.closest('[data-pane-action]');
    if (action) {
      event.preventDefault();
      var pane = paneOf(action) || window.DCPanes.focused();
      if (action.getAttribute('data-pane-action') === 'split') splitPane(pane); else closePane(pane);
      return;
    }
    var x = target.closest && target.closest('.tab-x[data-close]');
    if (!x) return;
    event.preventDefault();
    closeTab(paneOf(x), x.getAttribute('data-close'));
  });
  document.addEventListener('auxclick', function (event) {
    if (event.button !== 1) return;
    var tab = event.target.closest && event.target.closest('.pane-tabs .tab');
    if (!tab) return;
    var x = tab.querySelector('.tab-x');
    if (x) { event.preventDefault(); x.click(); }
  });
})();
