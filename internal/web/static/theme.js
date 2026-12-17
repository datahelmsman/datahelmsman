// Theme switch: "auto" follows the system, "light" is Catppuccin Latte and
// "dark" is Macchiato. Loaded in <head> so the page never flashes.
(function () {
  var key = 'datahelmsman.theme';
  var order = ['auto', 'dark', 'light'];
  var labels = { auto: 'Theme: auto', dark: 'Theme: dark', light: 'Theme: light' };
  function stored() {
    try {
      var v = localStorage.getItem(key);
      return order.indexOf(v) < 0 ? 'auto' : v;
    } catch (e) {
      return 'auto';
    }
  }
  function apply(theme) {
    var root = document.documentElement;
    if (theme === 'auto') root.removeAttribute('data-theme');
    else root.setAttribute('data-theme', theme);
    var buttons = document.querySelectorAll('[data-theme-toggle]');
    for (var i = 0; i < buttons.length; i++) buttons[i].textContent = labels[theme];
  }
  apply(stored());
  document.addEventListener('DOMContentLoaded', function () { apply(stored()); });
  document.addEventListener('click', function (event) {
    var set = event.target.closest && event.target.closest('[data-theme-set]');
    if (set) {
      var chosen = set.getAttribute('data-theme-set');
      try { localStorage.setItem(key, chosen); } catch (e) { /* private mode */ }
      apply(chosen);
      return;
    }
    var button = event.target.closest && event.target.closest('[data-theme-toggle]');
    if (!button) return;
    var next = order[(order.indexOf(stored()) + 1) % order.length];
    try { localStorage.setItem(key, next); } catch (e) { /* private mode */ }
    apply(next);
  });
})();
