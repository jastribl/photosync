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
  applyTheme(storedTheme());
  document.addEventListener("DOMContentLoaded", function () {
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
