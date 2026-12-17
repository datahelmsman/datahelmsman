// Panes of the main area. Each pane has its own tabs, content and query
// panel. The server renders pages for "#content", "#panel-body" and so on, so
// the focused pane owns those ids: when the focus moves, the ids of the old
// pane are parked in data-sid and the new pane gets them back. Clicking into a
// pane focuses it before htmx handles the click.
(function () {
  'use strict';
  var busy = 0;

  function all() { return Array.prototype.slice.call(document.querySelectorAll('.pane')); }
  function focused() { return document.querySelector('.pane.focused') || all()[0] || null; }
  function index(pane) { return all().indexOf(pane); }

  function suspend(pane) {
    var els = pane.querySelectorAll('[id]');
    for (var i = 0; i < els.length; i++) {
      els[i].setAttribute('data-sid', els[i].id);
      els[i].removeAttribute('id');
    }
    pane.classList.remove('focused');
  }
  function resume(pane) {
    var els = pane.querySelectorAll('[data-sid]');
    for (var i = 0; i < els.length; i++) {
      els[i].id = els[i].getAttribute('data-sid');
      els[i].removeAttribute('data-sid');
    }
    pane.classList.add('focused');
  }
  function mark() {
    var host = document.querySelector('.panes');
    if (host) host.classList.toggle('multi', all().length > 1);
  }

  function focus(pane) {
    if (!pane || pane.classList.contains('focused')) return;
    var old = document.querySelector('.pane.focused');
    if (old) suspend(old);
    resume(pane);
    document.dispatchEvent(new CustomEvent('dc:pane-focus', { detail: { pane: pane } }));
  }

  // create adds an empty pane after another one; it starts without ids.
  function create(after) {
    var tpl = document.getElementById('pane-template');
    var host = document.querySelector('.panes');
    if (!tpl || !host) return null;
    var node = tpl.content.firstElementChild.cloneNode(true);
    suspend(node);
    host.insertBefore(node, after ? after.nextSibling : null);
    if (window.htmx) htmx.process(node);
    mark();
    document.dispatchEvent(new CustomEvent('dc:pane-created', { detail: { pane: node } }));
    return node;
  }

  function remove(pane) {
    var list = all();
    if (list.length < 2) return;
    var i = list.indexOf(pane);
    if (pane.classList.contains('focused')) focus(list[i + 1] || list[i - 1]);
    pane.parentNode.removeChild(pane);
    mark();
    document.dispatchEvent(new CustomEvent('dc:pane-removed'));
  }

  // request loads url into an element and settles when htmx has swapped it
  // (htmx.ajax resolves earlier than that).
  function request(url, target) {
    return new Promise(function (resolve) {
      var timer = setTimeout(finish, 10000);
      function finish() {
        clearTimeout(timer);
        document.removeEventListener('htmx:afterSettle', on);
        document.removeEventListener('htmx:responseError', fail);
        document.removeEventListener('htmx:sendError', fail);
        resolve();
      }
      function on(event) { if (event.target === target) finish(); }
      function fail(event) { if (event.detail && event.detail.target === target) finish(); }
      document.addEventListener('htmx:afterSettle', on);
      document.addEventListener('htmx:responseError', fail);
      document.addEventListener('htmx:sendError', fail);
      if (!window.htmx) { finish(); return; }
      var call = htmx.ajax('GET', url, { target: target, swap: 'innerHTML' });
      if (call && call.catch) call.catch(finish);
    });
  }

  // loadIn shows url in a pane: the pane takes the focus while the page and
  // its panel are loaded, then the focus goes back.
  function loadIn(pane, url) {
    var previous = focused();
    busy++;
    focus(pane);
    return request(url, pane.querySelector('.pane-content')).then(function () {
      return window.DCPanel && window.DCPanel.sync(pane);
    }).then(function () {
      if (previous && previous !== pane) focus(previous);
    }).then(function () { busy--; }, function () { busy--; });
  }

  function focusFrom(event) {
    var target = event.target;
    var pane = target && target.closest && target.closest('.pane');
    if (pane) focus(pane);
  }
  document.addEventListener('pointerdown', focusFrom, true);
  document.addEventListener('focusin', focusFrom, true);

  // Content swapped into a pane that is not focused (a restored pane) brings
  // ids with it; park them so that they stay unique.
  document.addEventListener('htmx:afterSettle', function (event) {
    var pane = event.target && event.target.closest && event.target.closest('.pane');
    if (pane && !pane.classList.contains('focused')) suspend(pane);
  });

  window.DCPanes = {
    all: all, focused: focused, index: index, focus: focus, create: create, remove: remove, loadIn: loadIn, request: request, mark: mark,
    busy: function () { return busy > 0; },
  };
})();
