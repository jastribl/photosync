// Shared quota header: both tracked tallies (Library API today,
// Places this month) with mini usage bars and a link to the API
// quotas page, identical at the top of every page — app steps,
// Manage Albums, Album diff, the quota page itself, and the
// standalone/backup tools. Pages carry a
// <div data-quota-header></div> placeholder and load this script;
// it renders into the placeholder and polls the quota state
// endpoint beside this script (the app serves
// /quotas-header.js + /api/quotas/state, mounted/standalone tools
// quotas-header.js + api/quotas/state), so counts stay live
// without each page wiring its own display. The state response
// carries quotasUrl — where the link opens the management page
// ("/quotas" in the app, the app's URL from standalone tools).
(function () {
  "use strict";
  var script = document.currentScript;
  var stateURL = "/api/quotas/state";
  if (script && script.src) {
    stateURL = script.src.replace(/\/quotas-header\.js(\?.*)?$/, "/api/quotas/state");
  }
  var quotas = null;
  var quotasURL = "/quotas";

  function fmt(n) { return Number(n).toLocaleString(); }
  function esc(s) {
    return String(s == null ? "" : s).replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }
  // Short labels for the compact header; full names live on the
  // management page.
  function shortLabel(q) {
    return q.id === "library" ? "Library API today" : "Places this month";
  }

  function render() {
    document.querySelectorAll("[data-quota-header]").forEach(function (el) {
      el.className = "quota-header";
      el.setAttribute("aria-live", "polite");
      if (!quotas) {
        el.innerHTML = '<span class="quota-header-item">API quotas…</span>';
        return;
      }
      var parts = quotas.map(function (q) {
        var pct = q.limit > 0 ? Math.min(100, (q.count / q.limit) * 100) : 0;
        return '<span class="quota-header-item' + (q.warning ? " warn" : "") + '">' +
          esc(shortLabel(q)) + ": <strong>" + fmt(q.count) + " / " + fmt(q.limit) + "</strong>" +
          '<span class="quota-header-bar" aria-hidden="true"><span class="quota-header-fill' +
            (q.warning ? " warn" : "") + '" style="width:' + pct + '%"></span></span>' +
          "</span>";
      });
      el.innerHTML = parts.join('<span class="quota-header-sep" aria-hidden="true">·</span>') +
        '<a class="quota-header-link" href="' + esc(quotasURL) +
        '" target="_blank" rel="noopener">API quotas ↗</a>';
    });
  }

  function load() {
    fetch(stateURL)
      .then(function (r) { return r.json(); })
      .then(function (body) {
        if (!body.ok) return;
        quotas = body.quotas || [];
        if (body.quotasUrl) quotasURL = body.quotasUrl;
        render();
      })
      .catch(function () { /* keep the last render; next poll retries */ });
  }

  // Pages whose own state already carries quota data may push it
  // here instead of waiting for the poll.
  window.photosyncUpdateQuotas = function (next, url) {
    if (next) quotas = next;
    if (url) quotasURL = url;
    render();
  };

  document.addEventListener("DOMContentLoaded", function () {
    render();
    load();
    setInterval(load, 10000);
  });
})();
