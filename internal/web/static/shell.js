// Helpers for the IDE layout: dropdown menus, the explorer and the query
// panel below the content. State lives in localStorage; without this script
// everything still works (the panel stays empty and the pages have their
// own links).
(function () {
  'use strict';
  var EXPLORER = 'datahelmsman.explorer';
  var PANEL = 'datahelmsman.panel';
  var PANEL_HEIGHT = 'datahelmsman.panel.height';

  function shell() { return document.querySelector('.ide-shell'); }
  function narrow() { return window.matchMedia && window.matchMedia('(max-width: 900px)').matches; }
  function read(key) {
    try { return localStorage.getItem(key); } catch (e) { return null; }
  }
  function write(key, value) {
    try { localStorage.setItem(key, value); } catch (e) { /* private mode */ }
  }

  function pane() { return window.DCPanes ? window.DCPanes.focused() : null; }

  function applyLayout() {
    var el = shell();
    if (!el) return;
    var explorer = read(EXPLORER);
    el.classList.toggle('explorer-hidden', explorer === null ? narrow() : explorer === 'hidden');
    var height = parseInt(read(PANEL_HEIGHT), 10);
    if (height >= 80) el.style.setProperty('--panel-h', height + 'px');
  }

  // --- the query panel ----------------------------------------------------
  // Every pane has one. The page says what the panel shows (data-panel-url on
  // .ctx). It is loaded when the panel is visible and the wanted content
  // changed; browsing tables of one SQL connection keeps the console as it is.
  function panelVisible(p) {
    return !!p && !p.classList.contains('panel-hidden');
  }
  // syncPanel returns a promise that settles when the panel shows what the
  // page wants.
  function syncPanel(p) {
    p = p || pane();
    if (!p) return Promise.resolve();
    var ctx = p.querySelector('.ctx');
    var body = p.querySelector('.panel-body');
    if (!ctx || !body || !panelVisible(p)) return Promise.resolve();
    var want = ctx.getAttribute('data-panel-url') || '';
    var title = p.querySelector('.panel-title');
    if (title) title.textContent = ctx.getAttribute('data-panel-title') || 'Queries';
    if (want === body.getAttribute('data-loaded')) return body._loading || Promise.resolve();
    body.setAttribute('data-loaded', want);
    if (!want) {
      body.innerHTML = '<p class="hint">Nothing to query on this page.</p>';
      return Promise.resolve();
    }
    if (!window.htmx) return Promise.resolve();
    body._loading = window.DCPanes.request(want, body);
    return body._loading;
  }
  function setPanel(visible) {
    var p = pane();
    if (!p) return;
    p.classList.toggle('panel-hidden', !visible);
    write(PANEL, visible ? 'shown' : 'hidden');
    var body = p.querySelector('.panel-body');
    if (visible) { if (body) body.removeAttribute('data-loaded'); syncPanel(p); }
  }
  function openPanelWith(url) {
    var p = pane();
    if (!p) return;
    p.classList.remove('panel-hidden');
    write(PANEL, 'shown');
    var body = p.querySelector('.panel-body');
    if (body) body.setAttribute('data-loaded', url);
    if (window.htmx) {
      htmx.ajax('GET', url, { target: '#panel-body', swap: 'innerHTML' }).then(function () {
        var area = document.getElementById('sql-text');
        if (area) area.focus();
      });
    }
  }
  window.DCPanel = { sync: syncPanel };

  // New panes start with the panel as the user left it last.
  function initialPanel(p) {
    p.classList.toggle('panel-hidden', read(PANEL) === 'hidden');
  }
  document.addEventListener('dc:pane-created', function (event) { initialPanel(event.detail.pane); });
  document.addEventListener('DOMContentLoaded', function () {
    applyLayout();
    var panes = document.querySelectorAll('.pane');
    for (var i = 0; i < panes.length; i++) initialPanel(panes[i]);
    var p = pane();
    var ctx = p && p.querySelector('.ctx');
    if (ctx && ctx.hasAttribute('data-panel-open')) setPanel(true); else syncPanel(p);
  });
  document.addEventListener('htmx:afterSettle', function (event) {
    var target = event.target;
    if (!target || !target.classList || !(target.classList.contains('ctx') || target.classList.contains('pane-content'))) return;
    var p = target.closest('.pane');
    if (!p || p !== pane()) return;
    var ctx = p.querySelector('.ctx');
    if (ctx && ctx.hasAttribute('data-panel-open')) setPanel(true); else syncPanel(p);
  });
  document.addEventListener('htmx:historyRestore', function () { syncPanel(); });
  document.addEventListener('dc:pane-focus', function (event) {
    if (!window.DCPanes.busy()) syncPanel(event.detail.pane);
  });
  document.addEventListener('dc:panes-ready', function () {
    var p = pane();
    if (p) syncPanel(p);
  });
    // --- resizing -----------------------------------------------------------
  document.addEventListener('pointerdown', function (event) {
    var grip = event.target.closest && event.target.closest('[data-panel-grip]');
    var el = shell();
    if (!grip || !el) return;
    event.preventDefault();
    var panel = grip.closest('.ide-panel');
    var startY = event.clientY;
    var startHeight = panel.getBoundingClientRect().height;
    var height = startHeight;
    function move(e) {
      height = Math.max(80, Math.min(window.innerHeight * 0.8, startHeight + (startY - e.clientY)));
      el.style.setProperty('--panel-h', height + 'px');
    }
    function up() {
      document.removeEventListener('pointermove', move);
      document.removeEventListener('pointerup', up);
      write(PANEL_HEIGHT, String(Math.round(height)));
    }
    document.addEventListener('pointermove', move);
    document.addEventListener('pointerup', up);
  });

  // --- the explorer -------------------------------------------------------
  // Top: connections. Bottom: the tree of the selected one, which is also the
  // one of the page being shown.
  var EX_HEIGHT = 'datahelmsman.explorer.height';

  function loadTree(link) {
    var body = document.getElementById('explorer-tree');
    if (!body || !link || !window.htmx) return;
    var list = document.querySelectorAll('.ex-conn.active');
    for (var i = 0; i < list.length; i++) list[i].classList.remove('active');
    link.classList.add('active');
    var title = document.getElementById('ex-tree-title');
    if (title) title.textContent = link.getAttribute('data-tree-title') || '';
    body.setAttribute('data-conn', link.getAttribute('data-conn'));
    body.removeAttribute('hx-trigger');
    var filter = document.querySelector('[data-filter="#explorer-tree"]');
    if (filter) filter.value = '';
    htmx.ajax('GET', link.getAttribute('data-tree'), { target: '#explorer-tree', swap: 'innerHTML' });
  }
  function activeLink() { return document.querySelector('.ex-conn.active'); }
  function followPage() {
    var ctx = document.getElementById('ctx');
    var conn = ctx && ctx.getAttribute('data-conn');
    var body = document.getElementById('explorer-tree');
    if (!conn || !body || body.getAttribute('data-conn') === conn) return;
    var links = document.querySelectorAll('.ex-conn');
    for (var i = 0; i < links.length; i++) {
      if (links[i].getAttribute('data-conn') === conn) { loadTree(links[i]); return; }
    }
  }
  function applyFilter(input) {
    var target = document.querySelector(input.getAttribute('data-filter'));
    if (!target) return;
    var q = input.value.trim().toLowerCase();
    var rows = target.querySelectorAll('li, details');
    for (var i = 0; i < rows.length; i++) {
      rows[i].hidden = q !== '' && rows[i].textContent.toLowerCase().indexOf(q) < 0;
    }
  }
  document.addEventListener('input', function (event) {
    if (event.target.matches && event.target.matches('[data-filter]')) applyFilter(event.target);
  });
  document.addEventListener('dblclick', function (event) {
    var link = event.target.closest && event.target.closest('.ex-conn');
    if (link) window.location.href = link.getAttribute('href');
  });
  document.addEventListener('htmx:afterSettle', function (event) {
    var target = event.target;
    if (target && (target.id === 'ctx' || target.id === 'content')) followPage();
  });
  document.addEventListener('pointerdown', function (event) {
    var grip = event.target.closest && event.target.closest('[data-ex-grip]');
    var pane = document.querySelector('.ex-conns');
    if (!grip || !pane) return;
    event.preventDefault();
    var box = document.getElementById('explorer').getBoundingClientRect();
    var startY = event.clientY;
    var startHeight = pane.getBoundingClientRect().height;
    var height = startHeight;
    function move(e) {
      height = Math.max(60, Math.min(box.height - 100, startHeight + (e.clientY - startY)));
      pane.style.setProperty('--ex-h', height + 'px');
    }
    function up() {
      document.removeEventListener('pointermove', move);
      document.removeEventListener('pointerup', up);
      write(EX_HEIGHT, String(Math.round(height)));
    }
    document.addEventListener('pointermove', move);
    document.addEventListener('pointerup', up);
  });
  document.addEventListener('DOMContentLoaded', function () {
    var h = parseInt(read(EX_HEIGHT), 10);
    var pane = document.querySelector('.ex-conns');
    if (pane && h >= 60) pane.style.setProperty('--ex-h', h + 'px');
  });

  // --- clicks and keys ----------------------------------------------------
  document.addEventListener('click', function (event) {
    var target = event.target;
    var closest = function (selector) { return target.closest && target.closest(selector); };
    var el = shell();
    var toggle = closest('[data-toggle]');
    if (toggle && el) {
      if (toggle.getAttribute('data-toggle') === 'explorer') {
        var hidden = !el.classList.contains('explorer-hidden');
        el.classList.toggle('explorer-hidden', hidden);
        write(EXPLORER, hidden ? 'hidden' : 'shown');
      } else if (toggle.getAttribute('data-toggle') === 'panel') {
        setPanel(!panelVisible(pane()));
      }
    }
    var exConn = closest('.ex-conn');
    if (exConn && window.htmx) {
      event.preventDefault();
      loadTree(exConn);
    }
    var reload = closest('[data-ex-reload]');
    if (reload) {
      if (reload.getAttribute('data-ex-reload') === 'conns') window.location.reload();
      else loadTree(activeLink());
    }
    var open = closest('[data-open-panel]');
    if (open && window.htmx) {
      event.preventDefault();
      openPanelWith(open.getAttribute('data-open-panel'));
    }
    var menus = document.querySelectorAll('details.menu[open]');
    for (var i = 0; i < menus.length; i++) {
      if (!menus[i].contains(target) || toggle || closest('[data-theme-set]') || closest('[data-pane-action]') || closest('.menu-items a')) menus[i].removeAttribute('open');
    }
  });
  document.addEventListener('keydown', function (event) {
    if (event.key === 'Escape') {
      var menus = document.querySelectorAll('details.menu[open]');
      for (var i = 0; i < menus.length; i++) menus[i].removeAttribute('open');
    }
    if ((event.ctrlKey || event.metaKey) && event.key === '`') {
      event.preventDefault();
      var el = shell();
      if (el) setPanel(!panelVisible(pane()));
    }
  });
})();
