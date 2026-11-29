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
  function initStepKinds() {
    document.querySelectorAll("[data-step]").forEach(function (step) {
      var sel = step.querySelector("[data-kind-select]");
      if (!sel) return;
      function apply() {
        step.querySelectorAll("[data-kind]").forEach(function (el) {
          el.hidden = el.getAttribute("data-kind") !== sel.value;
        });
      }
      sel.addEventListener("change", apply);
      apply();
    });
  }

  // Execution page: stream output with Server-Sent Events.
  function initLog() {
    var log = document.getElementById("log");
    if (!log || !log.dataset.streamUrl || typeof EventSource === "undefined") return;
    log.textContent = "";
    var follow = document.getElementById("log-follow");
    var nodeFilter = document.getElementById("log-node");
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

    function visible(line) {
      return !nodeFilter || !nodeFilter.value || line.dataset.node === nodeFilter.value || !line.dataset.node;
    }

    function append(chunk) {
      var line = document.createElement("span");
      line.className = "line " + chunk.stream;
      if (chunk.node) line.dataset.node = chunk.node;
      var prefix = document.createElement("span");
      prefix.className = "prefix";
      prefix.textContent = chunk.stream === "system" ? "· " : (chunk.node || "") + " ";
      line.appendChild(prefix);
      line.appendChild(document.createTextNode(chunk.data));
      line.hidden = !visible(line);
      log.appendChild(line);
    }

    if (nodeFilter) {
      nodeFilter.addEventListener("change", function () {
        log.querySelectorAll(".line").forEach(function (l) { l.hidden = !visible(l); });
      });
    }

    var es = new EventSource(log.dataset.streamUrl);
    es.addEventListener("output", function (e) {
      append(JSON.parse(e.data));
      if (!follow || follow.checked) log.scrollTop = log.scrollHeight;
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

  ready(function () {
    initYAMLEditors();
    initStepKinds();
    initLog();
  });
})();
