// Shared theme for the photosync app and the album diff tool.
// Dark is the default; the sidebar toggle switches to light. The
// choice is a single server-side value in the general website
// preferences file (cache/preferences.json), not per-website
// browser storage, so every tool and origin agrees. The server
// stamps the stored theme onto <html> before paint (no flash);
// this script only wires the toggle: apply at once, then POST the
// choice to the preferences endpoint beside this script (the app
// serves /theme.js + /api/preferences, the diff tool theme.js +
// api/preferences, mounted or standalone).
(function () {
  var script = document.currentScript;
  var prefsURL = "/api/preferences";
  if (script && script.src) {
    prefsURL = script.src.replace(/\/theme\.js(\?.*)?$/, "/api/preferences");
  }
  function applyTheme(theme) {
    var light = theme === "light";
    if (light) {
      document.documentElement.dataset.theme = "light";
    } else {
      delete document.documentElement.dataset.theme;
    }
    document.querySelectorAll("[data-theme-toggle]").forEach(function (button) {
      button.textContent = light ? "☾ Dark theme" : "☀ Light theme";
      button.setAttribute("aria-pressed", light ? "true" : "false");
      button.title = light ? "Switch to the dark theme" : "Switch to the light theme";
    });
  }
  // Step gating (see webui/gating.go): pages feed each state
  // response's gate here so the rail tabs enable/disable live as
  // loose pictures are sorted and folders get named, without a
  // reload. The server renders the same state into the rail and
  // redirects direct navigation, so this is only the live update.
  window.photosyncUpdateStepGate = function (gate) {
    if (!gate || !gate.endToEnd) return;
    var hrefs = { sort: "/sort", name: "/name", diff: "/findmissing/", label: "/label" };
    document.querySelectorAll(".step-nav .step[data-step]").forEach(function (el) {
      var id = el.getAttribute("data-step");
      if (el.classList.contains("current")) return;
      var enabled = id === "name" ? gate.nameEnabled : id === "label" ? gate.labelEnabled : true;
      var reason = id === "name" ? gate.nameReason : gate.labelReason;
      var wantTag = enabled ? "A" : "SPAN";
      if (el.tagName !== wantTag) {
        var next = document.createElement(wantTag.toLowerCase());
        next.className = "step" + (enabled ? "" : " disabled");
        next.setAttribute("data-step", id);
        next.textContent = el.textContent;
        el.replaceWith(next);
        el = next;
      }
      el.classList.toggle("disabled", !enabled);
      if (enabled) {
        el.setAttribute("href", hrefs[id]);
        el.removeAttribute("aria-disabled");
        el.removeAttribute("title");
      } else {
        el.removeAttribute("href");
        el.setAttribute("aria-disabled", "true");
        if (reason) el.title = reason;
      }
    });
  };
  document.addEventListener("DOMContentLoaded", function () {
    document.querySelectorAll("[data-theme-toggle]").forEach(function (button) {
      button.addEventListener("click", function () {
        var next = document.documentElement.dataset.theme === "light" ? "dark" : "light";
        applyTheme(next);
        // Persist server-side; a failed write still leaves this
        // page switched, it just will not stick for the next load.
        fetch(prefsURL, {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ theme: next }),
        }).catch(function () {});
      });
    });
  });
})();
