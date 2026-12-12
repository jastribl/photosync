// Shared theme choice for the photosync app and the album diff
// tool. Dark is the default; the sidebar toggle switches to light
// and remembers the choice in localStorage (a UI preference, not
// photo data). The same key is used on every page, so the choice
// carries across the app and the mounted diff tool (same origin);
// the standalone diff tool uses the same mechanism on its own
// origin. This script loads in <head> so a stored light choice is
// applied before the stylesheet paints.
(function () {
  var KEY = "photosync-theme";
  function storedTheme() {
    try {
      return window.localStorage.getItem(KEY);
    } catch (e) {
      return null;
    }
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
    var hrefs = { sort: "/sort", name: "/name", label: "/label" };
    document.querySelectorAll(".step-nav .step[data-step]").forEach(function (el) {
      var id = el.getAttribute("data-step");
      if (el.classList.contains("current")) return;
      var enabled = id === "sort" ? true : id === "name" ? gate.nameEnabled : gate.labelEnabled;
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
  applyTheme(storedTheme());
  document.addEventListener("DOMContentLoaded", function () {
    // Step gating (see webui/gating.go): pages feed each state
  // response's gate here so the rail tabs enable/disable live as
  // loose pictures are sorted and folders get named, without a
  // reload. The server renders the same state into the rail and
  // redirects direct navigation, so this is only the live update.
  window.photosyncUpdateStepGate = function (gate) {
    if (!gate || !gate.endToEnd) return;
    var hrefs = { sort: "/sort", name: "/name", label: "/label" };
    document.querySelectorAll(".step-nav .step[data-step]").forEach(function (el) {
      var id = el.getAttribute("data-step");
      if (el.classList.contains("current")) return;
      var enabled = id === "sort" ? true : id === "name" ? gate.nameEnabled : gate.labelEnabled;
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
  applyTheme(storedTheme());
    document.querySelectorAll("[data-theme-toggle]").forEach(function (button) {
      button.addEventListener("click", function () {
        var next = document.documentElement.dataset.theme === "light" ? "dark" : "light";
        try {
          window.localStorage.setItem(KEY, next);
        } catch (e) {
          // Private-mode storage failures still allow this page to switch.
        }
        applyTheme(next);
      });
    });
  });
})();
