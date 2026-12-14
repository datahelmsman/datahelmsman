// Small helpers for the IDE layout: dropdown menus close on outside clicks and
// the explorer can be hidden. State lives in localStorage; without this script
// everything still works.
(function () {
  var key = 'datacraft.explorer';
  function shell() { return document.querySelector('.ide-shell'); }
  function narrow() { return window.matchMedia && window.matchMedia('(max-width: 900px)').matches; }
  function stored() {
    try { return localStorage.getItem(key); } catch (e) { return null; }
  }
  function applyExplorer() {
    var el = shell();
    if (!el) return;
    var state = stored();
    var hidden = state === null ? narrow() : state === 'hidden';
    el.classList.toggle('explorer-hidden', hidden);
  }
  document.addEventListener('DOMContentLoaded', applyExplorer);
  document.addEventListener('click', function (event) {
    var toggle = event.target.closest && event.target.closest('[data-toggle=explorer]');
    if (toggle) {
      var el = shell();
      if (el) {
        var hidden = !el.classList.contains('explorer-hidden');
        el.classList.toggle('explorer-hidden', hidden);
        try { localStorage.setItem(key, hidden ? 'hidden' : 'shown'); } catch (e) { /* private mode */ }
      }
    }
    var menus = document.querySelectorAll('details.menu[open]');
    for (var i = 0; i < menus.length; i++) {
      if (!menus[i].contains(event.target) || toggle || (event.target.closest && event.target.closest('.menu-items a'))) {
        menus[i].removeAttribute('open');
      }
    }
  });
  document.addEventListener('keydown', function (event) {
    if (event.key !== 'Escape') return;
    var menus = document.querySelectorAll('details.menu[open]');
    for (var i = 0; i < menus.length; i++) menus[i].removeAttribute('open');
  });
})();
