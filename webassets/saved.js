// Shared saved-selection UI for the photosync pages (Sort, Album
// diff, Label): kind badges, saved-date formatting, row meta text,
// icons, and the one Load saved dialog every page opens — so the
// saved picks list the same information, in the same dialog, the
// same way everywhere. Served by every server from the webassets
// package.
window.PhotosyncSaved = (function () {
  const ICON_TRASH = '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="3 6 5 6 21 6"></polyline><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"></path><line x1="10" y1="11" x2="10" y2="17"></line><line x1="14" y1="11" x2="14" y2="17"></line></svg>';

  function esc(s) {
    return String(s).replace(/[&<>"']/g, (c) => ({
      "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
    }[c]));
  }

  function kindLabel(kind) {
    return kind === "album" ? "Album" : "Random";
  }

  // "Dec 10, 2026, 6:30 PM" everywhere.
  function fmtDate(iso) {
    const d = new Date(iso);
    if (isNaN(d)) return "";
    return d.toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" }) +
      ", " + d.toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" });
  }

  // The meta line every saved row shows: count, saved date, and
  // the expired-session label when the session is gone.
  function metaText(sel) {
    let text = `${sel.count} photo${sel.count === 1 ? "" : "s"} · ${fmtDate(sel.savedAt)}`;
    if (sel.sessionExpired) text += " · session expired";
    return text;
  }

  const corruptHTML = '<p class="error-inline">The saved selections file is corrupt — the list is empty and saves are refused, so nothing is overwritten. Fix or delete <code>cache/saved-picker-sessions.json</code> to save again.</p>';

  // One Load saved dialog row: name (truncates, full name on
  // hover), kind badge, count/date/expired meta, Load, and the
  // trash remove. Load/remove are handled by the dialog's own
  // delegated click handler (data-action saved-load /
  // saved-remove).
  function rowHTML(sel) {
    return `<li class="saved-row" title="${esc(sel.name)}">
      <span class="saved-name">${esc(sel.name)}</span>
      <span class="saved-kind">${kindLabel(sel.kind)}</span>
      <span class="saved-meta">${esc(metaText(sel))}</span>
      <button type="button" data-action="saved-load" data-saved="${esc(sel.id)}" data-name="${esc(sel.name)}">Load</button>
      <button type="button" class="icon-only" data-action="saved-remove" data-saved="${esc(sel.id)}" data-name="${esc(sel.name)}" title="Remove" aria-label="Remove saved pick ${esc(sel.name)}">${ICON_TRASH}</button>
    </li>`;
  }

  // createDialog builds the shared Load saved dialog (one per
  // page) and returns its handle. The page supplies what a choice
  // means: onLoad(id, name, context) fires after the dialog has
  // closed (the load runs in the background, spinner on the
  // page), onRemove(id, name, context) fires with the dialog
  // still open (the page confirms, deletes, then re-renders via
  // update). open() takes the per-open config — title, the kind
  // to filter to (album/random; omit for all), the empty-state
  // text, an opaque context handed back to the callbacks (which
  // album/side is loading into), and optional trusted headerHTML
  // above the list (the sort step's both-dates checkbox) — plus
  // the current saved list. update() re-renders the open dialog
  // from fresh state (a poll landing, a delete completing) under
  // the same open config; it is a no-op while closed.
  function createDialog(opts) {
    opts = opts || {};
    const dlg = document.createElement("dialog");
    dlg.id = "saved-dialog";
    dlg.setAttribute("aria-labelledby", "saved-dialog-title");
    dlg.innerHTML = `<h2 id="saved-dialog-title">Load a saved pick</h2>
      <p id="saved-dialog-error" class="error-inline" hidden></p>
      <div id="saved-dialog-list"></div>
      <div class="dialog-actions">
        <button type="button" data-action="close-saved-dialog">Cancel</button>
      </div>`;
    document.body.appendChild(dlg);

    let config = null; // the current open() config; null while closed

    function render() {
      if (!config) return;
      dlg.querySelector("#saved-dialog-title").textContent = config.title || "Load a saved pick";
      const err = dlg.querySelector("#saved-dialog-error");
      err.hidden = !config.error;
      err.textContent = config.error || "";
      // Newest first, filtered to the open kind — the selection
      // just saved is at the top, and a side only ever lists the
      // picks it can load.
      const saved = (config.saved || [])
        .filter((sel) => !config.kind || sel.kind === config.kind)
        .sort((a, b) => new Date(b.savedAt) - new Date(a.savedAt));
      let html = "";
      if (config.corrupt) {
        html = corruptHTML;
      } else if (saved.length === 0) {
        html = `<p class="hint dialog-hint">${esc(config.emptyText || "No saved picks yet.")}</p>`;
      } else {
        html = `<ul class="saved-list">` + saved.map(rowHTML).join("") + "</ul>";
      }
      dlg.querySelector("#saved-dialog-list").innerHTML = (config.headerHTML || "") + html;
    }

    function open(cfg) {
      config = Object.assign({ error: "" }, cfg);
      render();
      if (typeof dlg.showModal === "function") {
        if (!dlg.open) dlg.showModal();
      } else {
        dlg.setAttribute("open", "");
      }
    }

    function update(cfg) {
      if (!config) return;
      Object.assign(config, cfg);
      render();
    }

    function close() {
      if (typeof dlg.close === "function" && dlg.open) {
        dlg.close(); // the close event clears the config
      } else {
        dlg.removeAttribute("open");
        config = null;
      }
    }

    dlg.addEventListener("click", (e) => {
      // Backdrop click: a click on the dialog element itself,
      // outside its content.
      if (e.target === dlg) {
        close();
        return;
      }
      const btn = e.target.closest ? e.target.closest("button[data-action]") : null;
      if (!btn || btn.disabled || !config) return;
      const context = config.context;
      if (btn.dataset.action === "close-saved-dialog") {
        close();
      } else if (btn.dataset.action === "saved-load") {
        // Choosing closes the dialog right away; the load runs in
        // the background so another load can start in parallel.
        close();
        if (opts.onLoad) opts.onLoad(btn.dataset.saved, btn.dataset.name || "", context);
      } else if (btn.dataset.action === "saved-remove") {
        if (opts.onRemove) opts.onRemove(btn.dataset.saved, btn.dataset.name || "", context);
      }
    });
    dlg.addEventListener("close", () => { config = null; });
    // Esc is native for showModal; this covers the fallback path.
    document.addEventListener("keydown", (e) => {
      // A confirmation dialog stacked above this one takes Esc
      // first; only close when this is the only dialog open.
      if (e.key === "Escape" && config && dlg.hasAttribute("open") &&
          typeof dlg.showModal !== "function" &&
          document.querySelectorAll("dialog[open]").length === 1) close();
    });

    return {
      open,
      update,
      close,
      isOpen: () => !!config,
      setError: (error) => update({ error }),
    };
  }

  return { ICON_TRASH, esc, kindLabel, fmtDate, metaText, corruptHTML, rowHTML, createDialog };
})();
