// Tabs of the IDE layout. The server marks the page it just rendered with
// data-* attributes on #ctx (connection and, for tables, collections, the
// console and diagrams, a tab); this script remembers the opened tabs in
// sessionStorage and draws the two tab bars. Without it the server-rendered
// bars show the current tab only.
(function () {
  'use strict';
  var KEY = 'datacraft.tabs.v1';
  var MAX_PER_CONN = 12;

  function load() {
    try {
      var data = JSON.parse(sessionStorage.getItem(KEY));
      if (data && Array.isArray(data.conns)) return data;
    } catch (e) { /* damaged or unavailable: start over */ }
    return { conns: [], active: '' };
  }
  function save(data) {
    try { sessionStorage.setItem(KEY, JSON.stringify(data)); } catch (e) { /* private mode */ }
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

  // update records the page that was just shown.
  function update(data, ctx) {
    var id = ctx.getAttribute('data-conn');
    if (!id) return;
    var conn = find(data.conns, 'id', id);
    if (!conn) {
      conn = { id: id, tabs: [], active: '' };
      data.conns.push(conn);
    }
    conn.name = ctx.getAttribute('data-conn-name') || id;
    conn.icon = ctx.getAttribute('data-conn-icon');
    conn.home = ctx.getAttribute('data-home');
    data.active = id;
    var key = ctx.getAttribute('data-tab-key');
    if (!key) return;
    var tab = find(conn.tabs, 'key', key);
    if (!tab) {
      tab = { key: key };
      conn.tabs.push(tab);
      if (conn.tabs.length > MAX_PER_CONN) {
        for (var i = 0; i < conn.tabs.length; i++) {
          if (conn.tabs[i].key !== key) { conn.tabs.splice(i, 1); break; }
        }
      }
    }
    tab.url = ctx.getAttribute('data-tab-url');
    tab.title = ctx.getAttribute('data-tab-title');
    tab.hint = ctx.getAttribute('data-tab-hint');
    tab.icon = ctx.getAttribute('data-tab-icon');
    conn.active = key;
  }

  function icon(name) {
    var span = document.createElement('span');
    span.className = 'ico';
    span.setAttribute('aria-hidden', 'true');
    name = safeIcon(name);
    span.innerHTML = '<svg class="ico-l"><use href="#l-' + name + '"/></svg><svg class="ico-d"><use href="#d-' + name + '"/></svg>';
    return span;
  }

  function tabNode(url, title, hint, iconName, active, closeKey) {
    var wrap = document.createElement('span');
    wrap.className = 'tab' + (active ? ' active' : '');
    var a = document.createElement('a');
    url = safeURL(url);
    a.setAttribute('href', url);
    a.setAttribute('hx-get', url);
    a.setAttribute('hx-target', '#content');
    a.setAttribute('hx-push-url', 'true');
    if (hint) a.title = hint;
    a.appendChild(icon(iconName));
    a.appendChild(document.createTextNode(' ' + (title || '')));
    wrap.appendChild(a);
    if (closeKey) {
      var x = document.createElement('button');
      x.type = 'button';
      x.className = 'tab-x';
      x.setAttribute('data-close', closeKey);
      x.setAttribute('aria-label', 'Close ' + (title || 'tab'));
      x.textContent = '×';
      wrap.appendChild(x);
    }
    return wrap;
  }

  function render(data) {
    var connBar = document.getElementById('conn-tabs');
    var itemBar = document.getElementById('item-tabs');
    if (!connBar || !itemBar) return;
    connBar.textContent = '';
    itemBar.textContent = '';
    var current = find(data.conns, 'id', data.active);
    data.conns.forEach(function (conn) {
      var last = find(conn.tabs, 'key', conn.active);
      var node = tabNode(last ? last.url : conn.home, conn.name, conn.name, conn.icon, conn === current, '');
      var x = document.createElement('button');
      x.type = 'button';
      x.className = 'tab-x';
      x.setAttribute('data-close-conn', conn.id);
      x.setAttribute('aria-label', 'Close ' + conn.name);
      x.textContent = '×';
      node.appendChild(x);
      connBar.appendChild(node);
    });
    if (current) {
      current.tabs.forEach(function (tab) {
        itemBar.appendChild(tabNode(tab.url, tab.title, tab.hint, tab.icon, tab.key === current.active, tab.key));
      });
    }
    if (window.htmx) { htmx.process(connBar); htmx.process(itemBar); }
  }

  function open(url) {
    if (window.htmx) htmx.ajax('GET', url, { target: '#content', swap: 'innerHTML' }).then(function () {
      try { history.pushState({}, '', url); } catch (e) { /* ignore */ }
    });
    else window.location.assign(url);
  }

  function sync() {
    var ctx = document.getElementById('ctx');
    if (!ctx) return;
    var data = load();
    update(data, ctx);
    save(data);
    render(data);
  }

  function close(connId, key, all) {
    var data = load();
    var conn = find(data.conns, 'id', connId);
    if (!conn) return;
    var next = '';
    if (all) {
      data.conns.splice(data.conns.indexOf(conn), 1);
      save(data);
      var other = data.conns.length ? data.conns[data.conns.length - 1] : null;
      next = other ? (find(other.tabs, 'key', other.active) || { url: other.home }).url : '/';
      open(next);
      return;
    }
    var index = conn.tabs.indexOf(find(conn.tabs, 'key', key));
    if (index < 0) return;
    var wasActive = conn.active === key;
    conn.tabs.splice(index, 1);
    if (wasActive) {
      var neighbour = conn.tabs[Math.min(index, conn.tabs.length - 1)];
      conn.active = neighbour ? neighbour.key : '';
      next = neighbour ? neighbour.url : conn.home;
    }
    save(data);
    if (wasActive) open(next); else render(data);
  }

  document.addEventListener('DOMContentLoaded', sync);
  document.addEventListener('htmx:afterSettle', function (event) {
    if (event.target && (event.target.id === 'content' || event.target.id === 'ctx')) sync();
  });
  document.addEventListener('htmx:historyRestore', sync);
  // Searches inside a page push a new URL without replacing #ctx: the active
  // tab should reopen with them.
  document.addEventListener('htmx:pushedIntoHistory', function () {
    var data = load();
    var conn = find(data.conns, 'id', data.active);
    var tab = conn && find(conn.tabs, 'key', conn.active);
    if (tab && location.pathname === tab.key) {
      tab.url = location.pathname + location.search;
      save(data);
    }
  });
  document.addEventListener('click', function (event) {
    var x = event.target.closest && event.target.closest('.tab-x');
    if (!x) return;
    event.preventDefault();
    var data = load();
    if (x.hasAttribute('data-close-conn')) close(x.getAttribute('data-close-conn'), '', true);
    else if (data.active) close(data.active, x.getAttribute('data-close'), false);
  });
  document.addEventListener('auxclick', function (event) {
    if (event.button !== 1) return;
    var tab = event.target.closest && event.target.closest('#item-tabs .tab');
    if (!tab) return;
    var x = tab.querySelector('.tab-x');
    if (x) { event.preventDefault(); x.click(); }
  });
})();
