// Completion for text boxes: in the aggregation designer (.stage-body) a list
// offers field names of the previous stage and operator names; in the SQL
// console (.sql-console) it offers keywords, table names and, after "table.",
// that table's columns. Everything else on the pages is plain HTML and htmx.
(function () {
  "use strict";
  var popup = null, items = [], active = 0, area = null, from = 0;

  function close() {
    if (popup) { popup.remove(); popup = null; }
    items = []; area = null;
  }

  var KEYWORDS = ("SELECT FROM WHERE GROUP BY ORDER HAVING LIMIT OFFSET JOIN INNER LEFT RIGHT FULL OUTER CROSS ON AS AND OR NOT NULL IS IN " +
    "LIKE BETWEEN EXISTS DISTINCT UNION ALL CASE WHEN THEN ELSE END INSERT INTO VALUES UPDATE SET DELETE CREATE TABLE ALTER DROP INDEX VIEW " +
    "PRIMARY KEY FOREIGN REFERENCES DEFAULT COUNT SUM AVG MIN MAX ASC DESC WITH EXPLAIN").split(" ");

  function load(box) {
    if (box._words || box._loading || !box.dataset.wordsUrl) { return; }
    box._loading = true;
    fetch(box.dataset.wordsUrl, { credentials: "same-origin", headers: { Accept: "application/json" } })
      .then(function (response) { return response.ok ? response.json() : null; })
      .then(function (words) {
        box._words = words || { tables: [], columns: {} };
        var seen = {}, flat = [];
        Object.keys(box._words.columns || {}).forEach(function (table) {
          box._words.columns[table].forEach(function (column) {
            if (!seen[column] && flat.length < 3000) { seen[column] = true; flat.push(column); }
          });
        });
        box._words.flat = flat;
        if (document.activeElement === box) { show(box); }
      })
      .catch(function () { box._words = { tables: [], columns: {}, flat: [] }; });
  }

  function sqlCandidates(box, token) {
    load(box);
    var words = box._words;
    if (!words) { return []; }
    var dot = token.lastIndexOf(".");
    if (dot >= 0) {
      var columns = words.columns[token.slice(0, dot)] || [];
      return columns.map(function (column) { return token.slice(0, dot + 1) + column; });
    }
    var lower = token === token.toLowerCase();
    var keywords = KEYWORDS.map(function (word) { return lower ? word.toLowerCase() : word; });
    return (words.tables || []).concat(words.flat || [], keywords);
  }

  function candidates(box, token) {
    if (box.classList.contains("sql-console")) { return sqlCandidates(box, token); }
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
    var minimum = box.classList.contains("sql-console") ? 2 : 1;
    if (!token || token.text.length < minimum) { close(); return; }
    var prefix = token.text.toLowerCase();
    var found = [];
    var seen = {};
    candidates(box, token.text).forEach(function (candidate) {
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
    var cl = event.target.classList;
    if (cl && (cl.contains("stage-body") || cl.contains("sql-console"))) { show(event.target); }
  });
  document.addEventListener("keydown", function (event) {
    if (!popup || event.target !== area) { return; }
    // Ctrl+Enter runs the script; it must not accept a suggestion first.
    if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) { close(); return; }
    if (event.key === "ArrowDown") { active = (active + 1) % items.length; highlight(); event.preventDefault(); }
    else if (event.key === "ArrowUp") { active = (active + items.length - 1) % items.length; highlight(); event.preventDefault(); }
    else if (event.key === "Enter" || event.key === "Tab") { accept(active); event.preventDefault(); }
    else if (event.key === "Escape") { close(); event.preventDefault(); }
  });
  document.addEventListener("focusout", function (event) {
    if (event.target === area) { setTimeout(close, 100); }
  });
})();
