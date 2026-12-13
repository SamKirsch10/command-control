// command-control UI enhancements. Every page works without JavaScript
// except the live log; this file only adds to server-rendered HTML.
(function () {
  "use strict";

  function ready(fn) {
    if (document.readyState !== "loading") fn();
    else document.addEventListener("DOMContentLoaded", fn);
  }

  // YAML tab: CodeMirror over the textarea (the form still posts the textarea).
  function initYAMLEditors() {
    if (typeof window.CodeMirror === "undefined") return;
    document.querySelectorAll("textarea[data-yaml-editor]").forEach(function (ta) {
      var cm = window.CodeMirror.fromTextArea(ta, {
        mode: "yaml", lineNumbers: true, indentUnit: 2, tabSize: 2, indentWithTabs: false,
        extraKeys: { Tab: function (c) { c.replaceSelection("  "); } },
      });
      cm.setSize(null, "36rem");
      ta.form.addEventListener("submit", function () { cm.save(); });
    });
  }

  // Job editor: show only the command or the script fields of each step.
  // Show the parts of a step or form that belong to the selected kind;
  // data-kind may list several kinds separated by spaces.
  function initStepKinds() {
    document.querySelectorAll("[data-step], form").forEach(function (scope) {
      var sel = scope.querySelector("[data-kind-select]");
      if (!sel) return;
      function apply() {
        scope.querySelectorAll("[data-kind]").forEach(function (el) {
          var owner = el.closest("[data-step], form");
          if (owner !== scope) return; // a nested step has its own select
          el.hidden = el.getAttribute("data-kind").split(" ").indexOf(sel.value) < 0;
        });
      }
      sel.addEventListener("change", apply);
      apply();
    });
  }

  // Execution page: stream output with Server-Sent Events.
  // initCombo turns a text input, a toggle button and a <ul> into a combo
  // box whose list is exactly as wide as the input. onChange runs whenever
  // the text changes. It returns add(value) for options found later.
  function initCombo(input, onChange) {
    var box = input.closest(".combo");
    var list = document.getElementById(input.getAttribute("aria-controls"));
    var toggle = box && box.querySelector(".combo-toggle");
    if (!box || !list) return function () {};
    var empty = document.createElement("li");
    empty.className = "combo-empty";
    empty.textContent = "No matching nodes";
    empty.hidden = true;
    list.appendChild(empty);

    function options() { return Array.prototype.slice.call(list.querySelectorAll("li[data-value]")); }
    function shown() { return options().filter(function (li) { return !li.hidden; }); }
    function setActive(li) {
      options().forEach(function (o) { o.classList.toggle("active", o === li); o.setAttribute("aria-selected", o === li ? "true" : "false"); });
      if (li) li.scrollIntoView({ block: "nearest" });
    }
    function render(all) {
      var q = all ? "" : input.value.trim().toLowerCase();
      options().forEach(function (li) { li.hidden = q !== "" && li.dataset.value.toLowerCase().indexOf(q) < 0; });
      empty.hidden = shown().length > 0;
    }
    function open(all) {
      render(all);
      list.hidden = false;
      input.setAttribute("aria-expanded", "true");
    }
    function close() {
      list.hidden = true;
      input.setAttribute("aria-expanded", "false");
      setActive(null);
    }
    function pick(value) {
      input.value = value;
      close();
      onChange();
    }

    input.addEventListener("input", function () { open(false); setActive(null); onChange(); });
    input.addEventListener("focus", function () { if (!input.value) open(true); });
    input.addEventListener("keydown", function (e) {
      var items = shown();
      var i = items.indexOf(list.querySelector("li.active"));
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        if (list.hidden) open(!input.value);
        items = shown();
        if (!items.length) return;
        i = e.key === "ArrowDown" ? Math.min(i + 1, items.length - 1) : Math.max(i - 1, 0);
        setActive(items[i]);
      } else if (e.key === "Enter" && !list.hidden && i >= 0) {
        e.preventDefault();
        pick(items[i].dataset.value);
      } else if (e.key === "Escape" && !list.hidden) {
        e.preventDefault();
        close();
      }
    });
    // mousedown keeps focus in the input while choosing.
    list.addEventListener("mousedown", function (e) {
      e.preventDefault();
      var li = e.target.closest("li[data-value]");
      if (li) pick(li.dataset.value);
    });
    if (toggle) {
      toggle.addEventListener("mousedown", function (e) { e.preventDefault(); });
      toggle.addEventListener("click", function () {
        if (list.hidden) { input.focus(); open(true); } else { close(); }
      });
    }
    box.addEventListener("focusout", function (e) { if (!box.contains(e.relatedTarget)) close(); });

    return function add(value) {
      var li = document.createElement("li");
      li.setAttribute("role", "option");
      li.dataset.value = value;
      li.textContent = value;
      list.insertBefore(li, empty);
      if (!list.hidden) render(false);
    };
  }

  function initLog() {
    var log = document.getElementById("log");
    if (!log || !log.dataset.streamUrl || typeof EventSource === "undefined") return;
    log.textContent = "";
    var follow = document.getElementById("log-follow");
    var nodeFilter = document.getElementById("log-node");
    var known = {};
    document.querySelectorAll("#log-nodes li[data-value]").forEach(function (li) { known[li.dataset.value] = true; });
    var addNode = function () {};
    // Steps whose lines already name their host (Ansible) get no node prefix.
    var selfLabeled = {};
    (log.dataset.selfLabeledSteps || "").split(" ").forEach(function (s) { if (s) selfLabeled[s] = true; });
    var pending = null;

    function refreshSummary() {
      var summary = document.getElementById("exec-summary");
      if (!summary || !window.htmx) return;
      if (pending) return; // coalesce bursts of progress events
      pending = setTimeout(function () {
        pending = null;
        window.htmx.trigger(document.getElementById("exec-summary"), "refresh");
      }, 300);
    }

    // The filter shows one node when it names one exactly (one was picked), otherwise every node whose name contains the text. Lines that
    // belong to no node (headers, system messages) always show.
    function visible(line) {
      var q = nodeFilter ? nodeFilter.value.trim() : "";
      var node = line.dataset.node;
      if (!q || !node) return true;
      if (known[q]) return node === q;
      return node.toLowerCase().indexOf(q.toLowerCase()) >= 0;
    }

    // The page can load before the worker has resolved the nodes (a run
    // redirects here while it is queued), so nodes are added as output
    // for them arrives.
    function addNodeOption(node) {
      if (!node || known[node]) return;
      known[node] = true;
      addNode(node);
    }

    function buildLine(chunk) {
      addNodeOption(chunk.node);
      var stream = (chunk.stream === "stderr" || chunk.stream === "system") ? chunk.stream : "stdout";
      var line = document.createElement("span");
      line.className = "line " + stream;
      if (chunk.node) line.dataset.node = chunk.node;
      var prefix = document.createElement("span");
      prefix.className = "prefix";
      if (stream === "system") {
        prefix.textContent = "· ";
      } else if (chunk.node && !selfLabeled[chunk.step]) {
        prefix.textContent = chunk.node + " ";
      }
      line.appendChild(prefix);
      line.appendChild(document.createTextNode(chunk.data));
      line.hidden = !visible(line);
      return line;
    }

    var maxLogLines = 50000;
    var queued = [];
    var rafPending = false;

    function flush() {
      rafPending = false;
      if (!queued.length) return;
      var batch = queued;
      queued = [];
      var frag = document.createDocumentFragment();
      for (var i = 0; i < batch.length; i++) {
        frag.appendChild(buildLine(batch[i]));
      }
      log.appendChild(frag);
      while (log.childElementCount > maxLogLines) {
        log.removeChild(log.firstChild);
      }
      if (!follow || follow.checked) log.scrollTop = log.scrollHeight;
    }

    function append(chunk) {
      queued.push(chunk);
      if (typeof requestAnimationFrame === "undefined") {
        flush();
        return;
      }
      if (!rafPending) {
        rafPending = true;
        requestAnimationFrame(flush);
      }
    }

    if (nodeFilter) {
      addNode = initCombo(nodeFilter, function () {
        log.querySelectorAll(".line").forEach(function (l) { l.hidden = !visible(l); });
      });
    }

    var es = new EventSource(log.dataset.streamUrl);
    es.addEventListener("output", function (e) {
      append(JSON.parse(e.data));
    });
    es.addEventListener("progress", refreshSummary);
    es.addEventListener("status", function (e) {
      var badge = document.getElementById("exec-status");
      if (badge) {
        badge.textContent = e.data.replace("_", " ");
        badge.className = "status status-" + e.data;
      }
      if (["succeeded", "failed", "canceled", "timed_out", "lost"].indexOf(e.data) >= 0) {
        es.close();
        // Final render: replaces the polling summary with the finished one.
        if (window.htmx) {
          window.htmx.ajax("GET", log.dataset.summaryUrl, { target: "#exec-summary", swap: "outerHTML" });
        }
      } else {
        refreshSummary();
      }
    });
  }

  // The top-right menu closes on Escape and on a click outside it.
  function initMenus() {
    var menus = document.querySelectorAll("details[data-menu]");
    if (!menus.length) return;
    document.addEventListener("click", function (e) {
      menus.forEach(function (m) {
        if (m.open && !m.contains(e.target)) m.open = false;
      });
    });
    document.addEventListener("keydown", function (e) {
      if (e.key !== "Escape") return;
      menus.forEach(function (m) {
        if (m.open) {
          m.open = false;
          m.querySelector("summary").focus();
        }
      });
    });
  }

  // An input with data-selects="<radio id>" chooses that radio when someone
  // clicks or tabs into it (not when a browser autofills it): the Settings
  // page's "Replace it with:" secret.
  function initSelects() {
    document.querySelectorAll("[data-selects]").forEach(function (input) {
      input.addEventListener("focus", function () {
        var radio = document.getElementById(input.dataset.selects);
        if (radio) radio.checked = true;
      });
    });
  }

  // An input with data-filter-rows="<selector>" hides the rows under it whose
  // data-filter-text doesn't contain what's typed: a node's attributes.
  function initRowFilters() {
    document.querySelectorAll("[data-filter-rows]").forEach(function (input) {
      var rows = document.querySelectorAll(input.dataset.filterRows + " [data-filter-text]");
      input.addEventListener("input", function () {
        var q = input.value.trim().toLowerCase();
        rows.forEach(function (row) {
          row.hidden = q !== "" && row.dataset.filterText.toLowerCase().indexOf(q) < 0;
        });
      });
    });
  }

  // A button with data-browser-timezone="<input id>" offers the browser's
  // time zone for that input: the Account page.
  function initBrowserTimezone() {
    var zone;
    try { zone = Intl.DateTimeFormat().resolvedOptions().timeZone; } catch (e) { return; }
    if (!zone) return;
    document.querySelectorAll("[data-browser-timezone]").forEach(function (btn) {
      var input = document.getElementById(btn.dataset.browserTimezone);
      if (!input || input.value === zone) return;
      btn.querySelector("span").textContent = zone;
      btn.hidden = false;
      btn.addEventListener("click", function () { input.value = zone; input.focus(); });
    });
  }

  ready(function () {
    initYAMLEditors();
    initRowFilters();
    initStepKinds();
    initLog();
    initMenus();
    initSelects();
    initBrowserTimezone();
  });
})();
