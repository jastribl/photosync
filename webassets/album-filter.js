// Shared album search/filter for the photosync pages (Label
// setup, Manage Albums): one filter bar — search input, clear
// button, "N of M albums" count — so both album lists filter
// the same way. The bar is built into a [data-album-filter]
// placeholder that lives OUTSIDE the re-rendered list markup, so
// typing (and focus) survives the pages' state polls; the query
// is frontend-only state, never sent to the server. Served by
// every server from the webassets package.
window.PhotosyncAlbumFilter = (function () {
  // Case-insensitive substring match on the album title; an
  // empty (or whitespace-only) query matches everything.
  function matches(title, query) {
    const q = String(query || "").trim().toLowerCase();
    return !q || String(title || "").toLowerCase().includes(q);
  }

  function filter(albums, query) {
    return (albums || []).filter((a) => matches(a.title, query));
  }

  // Build the bar into el and wire it: opts.onChange(query) runs
  // on every keystroke and on clear. The returned handle reads
  // the current query and updates the count/clear visibility via
  // setCounts(shown, total) — the count shows only while
  // filtering. Esc in the input clears it.
  function create(el, opts) {
    opts = opts || {};
    el.innerHTML =
      '<div class="album-filter">' +
      '<input type="search" class="album-filter-input" placeholder="Filter albums…" aria-label="Filter albums by name" autocomplete="off">' +
      '<button type="button" class="album-filter-clear" aria-label="Clear album filter" title="Clear filter" hidden>×</button>' +
      '<span class="album-filter-count" role="status"></span>' +
      "</div>";
    const input = el.querySelector(".album-filter-input");
    const clear = el.querySelector(".album-filter-clear");
    const count = el.querySelector(".album-filter-count");
    function changed() {
      clear.hidden = !input.value;
      if (opts.onChange) opts.onChange(input.value);
    }
    input.addEventListener("input", changed);
    input.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && input.value) {
        input.value = "";
        changed();
      }
    });
    clear.addEventListener("click", () => {
      input.value = "";
      changed();
      input.focus();
    });
    return {
      query: () => input.value,
      filtering: () => input.value.trim() !== "",
      setCounts(shown, total) {
        count.textContent = input.value.trim()
          ? `${shown} of ${total} album${total === 1 ? "" : "s"}`
          : "";
      },
    };
  }

  return { matches, filter, create };
})();
