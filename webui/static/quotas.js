// API quotas page: renders both tracked tallies from
// /api/quotas/state and seeds either current-period count to an
// exact value (confirmed old → new first), for moving machines
// without the cache files or correcting against the Cloud Console.
(function () {
  "use strict";
  var quotas = [];
  var seeding = null; // quota id with a seed in flight

  function $(id) { return document.getElementById(id); }
  function esc(s) {
    return String(s == null ? "" : s).replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }
  function fmt(n) { return Number(n).toLocaleString(); }

  function quotaCard(q) {
    var pct = q.limit > 0 ? Math.min(100, (q.count / q.limit) * 100) : 0;
    var history = "";
    if (q.history && q.history.length) {
      history = '<h3>Recent ' + (q.id === "library" ? "days" : "months") + '</h3><ul class="quota-history">' +
        q.history.map(function (h) {
          return "<li><span>" + esc(h.display) + "</span><span>" + fmt(h.count) + "</span></li>";
        }).join("") + "</ul>";
    }
    var since = q.sinceDisplay ? ' · counting since ' + esc(q.sinceDisplay) : "";
    return '<section class="card quota-card" data-quota="' + esc(q.id) + '">' +
      "<h2>" + esc(q.name) + "</h2>" +
      '<p class="hint">' + esc(q.countsAgainst) + "</p>" +
      '<div class="quota-count' + (q.warning ? " warn" : "") + '">' +
        "<strong>" + fmt(q.count) + " / " + fmt(q.limit) + "</strong> " +
        esc(q.periodLabel) + " (" + esc(q.periodDisplay) + ")" + since +
      "</div>" +
      '<div class="quota-bar" aria-hidden="true"><div class="quota-fill' + (q.warning ? " warn" : "") +
        '" style="width:' + pct + '%"></div></div>' +
      '<p class="hint">Stored in <code>cache/' + esc(q.cacheFile) + '</code>. ' +
        '<a href="' + esc(q.consoleUrl) + '" target="_blank" rel="noopener">Check usage in Google Cloud Console ↗</a>' +
        " — make sure the right project is selected there.</p>" +
      history +
      '<form class="seed-form" data-seed-form="' + esc(q.id) + '">' +
        '<label>Set ' + esc(q.periodLabel) + ' count to ' +
        '<input type="number" min="0" step="1" inputmode="numeric" ' +
          'data-seed-input="' + esc(q.id) + '" value="' + q.count + '" aria-label="New count for ' + esc(q.name) + '">' +
        "</label>" +
        '<button class="primary" type="submit" data-seed-button="' + esc(q.id) + '"' +
          (seeding ? " disabled" : "") + ">Set count</button>" +
        '<span class="status" data-seed-status="' + esc(q.id) + '" hidden>' +
          '<span class="spinner" aria-hidden="true"></span>Seeding…</span>' +
      "</form>" +
      '<p class="error-inline" data-seed-error="' + esc(q.id) + '" hidden></p>' +
      '<p class="save-confirmation" data-seed-done="' + esc(q.id) + '" hidden></p>' +
      "</section>";
  }

  function render() {
    $("quotas").innerHTML = quotas.map(quotaCard).join("");
    quotas.forEach(function (q) {
      var form = document.querySelector('[data-seed-form="' + q.id + '"]');
      if (form) {
        form.addEventListener("submit", function (ev) {
          ev.preventDefault();
          seed(q);
        });
      }
    });
  }

  function showError(msg) {
    var el = $("error");
    el.textContent = msg || "";
    el.hidden = !msg;
  }

  function load() {
    return fetch("/api/quotas/state")
      .then(function (r) { return r.json(); })
      .then(function (body) {
        if (!body.ok) throw new Error(body.error || "could not load quotas");
        quotas = body.quotas || [];
        showError("");
        render();
      })
      .catch(function (err) { showError(String(err.message || err)); });
  }

  function seed(q) {
    if (seeding) return;
    var input = document.querySelector('[data-seed-input="' + q.id + '"]');
    var errorEl = document.querySelector('[data-seed-error="' + q.id + '"]');
    var raw = input.value.trim();
    var count = Number(raw);
    // Refuse anything that is not a non-negative whole number
    // before the confirmation — the server checks again.
    if (raw === "" || !Number.isInteger(count) || count < 0) {
      errorEl.textContent = "Enter a non-negative whole number.";
      errorEl.hidden = false;
      input.focus();
      return;
    }
    errorEl.hidden = true;
    if (count === q.count) {
      errorEl.textContent = "That is already the stored count.";
      errorEl.hidden = false;
      return;
    }
    if (!window.confirm(
      "Set the " + q.name + " count for " + q.periodLabel +
      " from " + fmt(q.count) + " to " + fmt(count) + "?\n\n" +
      "This overwrites the local tally in cache/" + q.cacheFile +
      ". It does not change anything at Google."
    )) {
      return;
    }
    seeding = q.id;
    var status = document.querySelector('[data-seed-status="' + q.id + '"]');
    if (status) status.hidden = false;
    document.querySelectorAll("[data-seed-button]").forEach(function (b) { b.disabled = true; });
    fetch("/api/quotas/seed", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ quota: q.id, count: count }),
    })
      .then(function (r) { return r.json(); })
      .then(function (body) {
        seeding = null;
        if (!body.ok) throw new Error(body.error || "seeding failed");
        quotas = body.quotas || quotas;
        render();
        var done = document.querySelector('[data-seed-done="' + q.id + '"]');
        if (done) {
          done.textContent = "✓ Set from " + fmt(body.old) + " to " + fmt(body.new) + ".";
          done.hidden = false;
        }
      })
      .catch(function (err) {
        seeding = null;
        render();
        var el = document.querySelector('[data-seed-error="' + q.id + '"]');
        if (el) {
          el.textContent = String(err.message || err);
          el.hidden = false;
        }
      });
  }

  $("refresh").addEventListener("click", load);
  load();
})();
