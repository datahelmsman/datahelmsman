// Completion for the aggregation designer: while you type in a stage's text
// box, a list offers field names of the previous stage and operator names.
// Everything else on the page is plain HTML and htmx.
(function () {
  "use strict";
  var popup = null, items = [], active = 0, area = null, from = 0;

  function close() {
    if (popup) { popup.remove(); popup = null; }
    items = []; area = null;
  }

  function candidates(box) {
    var fields = [], ops = [];
    try { fields = JSON.parse(box.dataset.fields || "[]"); } catch (e) { /* none */ }
    try { ops = JSON.parse(box.dataset.ops || "[]"); } catch (e) { /* none */ }
    var all = [];
    fields.forEach(function (f) { all.push(f); all.push("$" + f); });
    return all.concat(ops);
  }

  function tokenBefore(box) {
    var text = box.value.slice(0, box.selectionStart);
    var match = /[$A-Za-z_][\w.$]*$/.exec(text);
    return match ? { text: match[0], start: match.index } : null;
  }

  function show(box) {
    var token = tokenBefore(box);
    if (!token) { close(); return; }
    var prefix = token.text.toLowerCase();
    var found = [];
    var seen = {};
    candidates(box).forEach(function (candidate) {
      if (found.length < 12 && !seen[candidate] && candidate.toLowerCase().indexOf(prefix) === 0 && candidate !== token.text) {
        seen[candidate] = true; found.push(candidate);
      }
    });
    if (!found.length) { close(); return; }
    items = found; active = 0; area = box; from = token.start;
    if (!popup) {
      popup = document.createElement("ul");
      popup.className = "complete";
      popup.setAttribute("role", "listbox");
      box.parentNode.insertBefore(popup, box.nextSibling);
    }
    popup.textContent = "";
    found.forEach(function (candidate, index) {
      var li = document.createElement("li");
      li.textContent = candidate;
      li.setAttribute("role", "option");
      if (index === active) { li.className = "active"; }
      li.addEventListener("mousedown", function (event) { event.preventDefault(); accept(index); });
      popup.appendChild(li);
    });
  }

  function accept(index) {
    if (!area || !items[index]) { return; }
    var box = area, end = box.selectionStart;
    box.value = box.value.slice(0, from) + items[index] + box.value.slice(end);
    var caret = from + items[index].length;
    box.setSelectionRange(caret, caret);
    close();
    box.focus();
  }

  function highlight() {
    Array.prototype.forEach.call(popup.children, function (li, index) {
      li.className = index === active ? "active" : "";
    });
  }

  document.addEventListener("input", function (event) {
    if (event.target.classList && event.target.classList.contains("stage-body")) { show(event.target); }
  });
  document.addEventListener("keydown", function (event) {
    if (!popup || event.target !== area) { return; }
    if (event.key === "ArrowDown") { active = (active + 1) % items.length; highlight(); event.preventDefault(); }
    else if (event.key === "ArrowUp") { active = (active + items.length - 1) % items.length; highlight(); event.preventDefault(); }
    else if (event.key === "Enter" || event.key === "Tab") { accept(active); event.preventDefault(); }
    else if (event.key === "Escape") { close(); event.preventDefault(); }
  });
  document.addEventListener("focusout", function (event) {
    if (event.target === area) { setTimeout(close, 100); }
  });
})();
