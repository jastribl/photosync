// Shared quota header: the header tallies (Library API today;
// Places, Geocoding, and Maps JS this month) with mini usage bars and a link to the API
// quotas page, identical at the top of every page — app steps,
// Manage Albums, Album diff, the quota page itself, and the
// standalone/backup tools. Pages carry a
// <div data-quota-header></div> placeholder and load this script;
// it renders into the placeholder from the quota state
// endpoint beside this script (the app serves
// /quotas-header.js + /api/quotas/state, mounted/standalone tools
// quotas-header.js + api/quotas/state), so counts stay live
// without each page wiring its own display. The state response
// carries quotasUrl — where the link opens the management page
// ("/quotas" in the app, the app's URL from standalone tools) —
// and stock, the pre-created album count behind the rail's
// low-stock badge beside Manage Albums. There is NO polling
// (Dec 14, 2026, Justin): the header loads once on page load
// from the local tallies, and pages call
// window.photosyncRefreshQuotas() immediately after any
// request that could change quotas (naming load/re-search,
// map-load report, sort/label/diff/manage-albums API actions,
// label-run progress, quota seeding). Tradeoff accepted: a
// tally changed by another tab/process, or the low-stock
// badge on a cold start (stock unknown until the album cache
// loads), shows on the next action or navigation, not on a
// timer. Refreshes coalesce while one is in flight, and a
// state that did not change does not re-render (no flicker,
// no aria-live re-announcement).
(function () {
  "use strict";
  var script = document.currentScript;
  var stateURL = "/api/quotas/state";
  var reauthURL = "/api/auth/reauth";
  if (script && script.src) {
    stateURL = script.src.replace(/\/quotas-header\.js(\?.*)?$/, "/api/quotas/state");
    reauthURL = script.src.replace(/\/quotas-header\.js(\?.*)?$/, "/api/auth/reauth");
  }
  var quotas = null;
  var quotasURL = "/quotas";
  var stock = null;
  var authExpired = false;
  var reauthBusy = false;
  var reauthError = "";
  var loadInFlight = false;
  var loadPending = false;
  var renderedSig = null;

  function fmt(n) { return Number(n).toLocaleString(); }
  function esc(s) {
    return String(s == null ? "" : s).replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }
  // Short labels for the compact header; full names live on the
  // management page.
  function shortLabel(q) {
    if (q.id === "library") return "Library API today";
    if (q.id === "geocoding") return "Geocoding this month";
    if (q.id === "mapsjs") return "Maps JS this month";
    return "Places this month";
  }
  // The header shows only the tallies marked header (Library,
  // Places, Geocoding, and Maps JS — the last two pinned
  // Dec 14, 2026).
  function headerQuotas() {
    return (quotas || []).filter(function (q) { return q.header; });
  }

  function render() {
    document.querySelectorAll("[data-quota-header]").forEach(function (el) {
      el.className = "quota-header";
      el.setAttribute("aria-live", "polite");
      if (!quotas) {
        el.innerHTML = '<span class="quota-header-item">API quotas…</span>';
        return;
      }
      var parts = headerQuotas().map(function (q) {
        var pct = q.limit > 0 ? Math.min(100, (q.count / q.limit) * 100) : 0;
        return '<span class="quota-header-item' + (q.warning ? " warn" : "") + '">' +
          esc(shortLabel(q)) + ": <strong>" + fmt(q.count) + " / " + fmt(q.limit) + "</strong>" +
          '<span class="quota-header-bar" aria-hidden="true"><span class="quota-header-fill' +
            (q.warning ? " warn" : "") + '" style="width:' + pct + '%"></span></span>' +
          "</span>";
      });
      el.innerHTML = parts.join('<span class="quota-header-sep" aria-hidden="true">·</span>') +
        '<a class="quota-header-link" href="' + esc(quotasURL) +
        '">API quotas</a>';
    });
    renderAuthBanner();
  }

  // The sign-in-expired banner: when the saved Google refresh
  // token is dead (invalid_grant), every page shows it above the
  // quota header with a Re-authenticate button that runs the
  // browser OAuth flow on the server; the running app recovers
  // without a restart and the next poll clears the banner.
  function renderAuthBanner() {
    var banner = document.querySelector(".auth-expired-banner");
    if (!authExpired) {
      if (banner) banner.remove();
      return;
    }
    var header = document.querySelector("[data-quota-header]");
    if (!header || !header.parentNode) return;
    if (!banner) {
      banner = document.createElement("div");
      banner.className = "auth-expired-banner";
      banner.setAttribute("role", "alert");
      header.parentNode.insertBefore(banner, header);
    }
    banner.innerHTML =
      '<span class="auth-expired-text"><strong>Google sign-in expired.</strong> ' +
      "The saved sign-in is no longer valid, so Photos calls will fail until you sign in again.</span>" +
      (reauthError ? '<span class="auth-expired-error">' + esc(reauthError) + "</span>" : "") +
      '<button type="button" class="auth-expired-button"' + (reauthBusy ? " disabled" : "") + ">" +
      (reauthBusy ? "Waiting for sign-in…" : "Re-authenticate") + "</button>";
    var button = banner.querySelector(".auth-expired-button");
    button.addEventListener("click", function () {
      if (reauthBusy) return;
      reauthBusy = true;
      reauthError = "";
      renderAuthBanner();
      fetch(reauthURL, { method: "POST" })
        .then(function (r) { return r.json(); })
        .then(function (body) {
          reauthBusy = false;
          if (body.ok) {
            authExpired = false;
          } else {
            reauthError = body.error || "Re-authentication failed.";
          }
          renderAuthBanner();
          load();
        })
        .catch(function () {
          reauthBusy = false;
          reauthError = "Re-authentication request failed — is the app still running?";
          renderAuthBanner();
        });
    });
  }

  // The rail's low-stock badge beside Manage Albums, inserted /
  // updated / removed from the poll state. Unknown or healthy
  // stock removes it; low stock shows ⚠ ready/total linking to
  // Manage Albums (same markup the server renders).
  function renderStock() {
    var row = document.querySelector(".rail-tools .rail-tool-row");
    if (!row) return;
    var badge = row.querySelector(".rail-stock-warning");
    if (!stock || !stock.known || !stock.low) {
      if (badge) badge.remove();
      return;
    }
    if (!badge) {
      badge = document.createElement("a");
      badge.className = "rail-stock-warning";
      row.appendChild(badge);
    }
    badge.href = stock.manageAlbumsUrl || "/managealbums/";
    badge.textContent = "⚠ " + stock.ready + "/" + stock.total;
    badge.title = "Only " + stock.ready + " of " + stock.total +
      " pre-created albums left — create more";
  }

  // renderAll re-renders header + badge + banner only when the
  // state actually changed, so live refreshes never flicker
  // the header or re-announce it to aria-live.
  function renderAll() {
    var sig = JSON.stringify([quotas, quotasURL, stock, authExpired, reauthBusy, reauthError]);
    if (sig === renderedSig) return;
    renderedSig = sig;
    render();
    renderStock();
  }

  function load() {
    if (loadInFlight) { loadPending = true; return; }
    loadInFlight = true;
    fetch(stateURL)
      .then(function (r) { return r.json(); })
      .then(function (body) {
        if (!body.ok) return;
        quotas = body.quotas || [];
        if (body.quotasUrl) quotasURL = body.quotasUrl;
        if (body.stock) stock = body.stock;
        authExpired = !!body.authExpired;
        renderAll();
      })
      .catch(function () { /* keep the last render; next action retries */ })
      .then(function () {
        loadInFlight = false;
        if (loadPending) { loadPending = false; load(); }
      });
  }

  // Live refresh hook: pages call this immediately after any
  // request that may have changed quotas, so the header
  // reflects the new tally at once. This plus the page-load
  // fetch are the only updates — there is no poll.
  window.photosyncRefreshQuotas = function () { load(); };

  // Pages whose own state already carries quota data may push it
  // here instead of waiting for the poll.
  window.photosyncUpdateQuotas = function (next, url, nextStock) {
    if (next) quotas = next;
    if (url) quotasURL = url;
    if (nextStock) stock = nextStock;
    renderAll();
  };

  // Rail Quit button: stop the server from the page, however it
  // was launched (terminal or either Mac launcher). The custom
  // header is what the shutdown endpoint requires, so a random
  // web page cannot kill the local app cross-origin.
  function wireQuit() {
    var button = document.querySelector("[data-photosync-quit]");
    if (!button) return;
    button.addEventListener("click", function () {
      if (!window.confirm("Quit Photosync? The server will stop; any work in progress (a labelling run, an unfinished pick) will be interrupted.")) return;
      button.disabled = true;
      button.textContent = "Stopping…";
      fetch("/api/shutdown", { method: "POST", headers: { "X-Photosync-Quit": "1" } })
        .then(function (r) { return r.json(); })
        .then(function (body) {
          if (!body.ok) throw new Error(body.error || "quit refused");
          var overlay = document.createElement("div");
          overlay.className = "photosync-stopped";
          overlay.innerHTML = "<strong>Photosync stopped.</strong>" +
            "<span>You can close this tab. Relaunch Photosync when you need it again.</span>";
          document.body.appendChild(overlay);
        })
        .catch(function () {
          button.disabled = false;
          button.textContent = "Quit Photosync";
          window.alert("Could not stop Photosync — is the server still running?");
        });
    });
  }

  document.addEventListener("DOMContentLoaded", function () {
    render();
    load();
    wireQuit();
  });
})();
