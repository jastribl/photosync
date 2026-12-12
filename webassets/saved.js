// Shared saved-selection UI helpers for the photosync pages
// (Sort, Album diff, Label): kind badges, saved-date formatting,
// row meta text, icons, and the Load saved dialog row markup, so
// every page lists the same information the same way. Served by
// every server from the webassets package.
window.PhotosyncSaved = (function () {
  const ICON_TRASH = '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="3 6 5 6 21 6"></polyline><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"></path><line x1="10" y1="11" x2="10" y2="17"></line><line x1="14" y1="11" x2="14" y2="17"></line></svg>';
  const ICON_PENCIL = '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M17 3a2.85 2.83 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5Z"></path></svg>';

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

  // One Load saved dialog row. opts: {loadLabel, renaming,
  // renameDraft}. Load/rename/remove post through the page's own
  // delegated click handler (data-action saved-load / saved-rename
  // / saved-remove, rename-save / rename-cancel while renaming).
  function rowHTML(sel, opts) {
    opts = opts || {};
    if (opts.renaming) {
      return `<li class="saved-row" title="${esc(sel.name)}">
        <input type="text" class="rename-input" value="${esc(opts.renameDraft !== undefined ? opts.renameDraft : sel.name)}" aria-label="Rename ${esc(sel.name)}">
        <span class="saved-kind">${kindLabel(sel.kind)}</span>
        <span class="saved-meta">${esc(metaText(sel))}</span>
        <button type="button" data-action="rename-save" data-saved="${esc(sel.id)}">Save</button>
        <button type="button" data-action="rename-cancel">Cancel</button>
      </li>`;
    }
    return `<li class="saved-row" title="${esc(sel.name)}">
      <span class="saved-name">${esc(sel.name)}</span>
      <span class="saved-kind">${kindLabel(sel.kind)}</span>
      <span class="saved-meta">${esc(metaText(sel))}</span>
      <button type="button" data-action="saved-load" data-saved="${esc(sel.id)}" data-name="${esc(sel.name)}">${esc(opts.loadLabel || "Load")}</button>
      <button type="button" class="icon-only" data-action="saved-rename" data-saved="${esc(sel.id)}" data-name="${esc(sel.name)}" title="Rename" aria-label="Rename saved pick ${esc(sel.name)}">${ICON_PENCIL}</button>
      <button type="button" class="icon-only" data-action="saved-remove" data-saved="${esc(sel.id)}" data-name="${esc(sel.name)}" title="Remove" aria-label="Remove saved pick ${esc(sel.name)}">${ICON_TRASH}</button>
    </li>`;
  }

  return { ICON_TRASH, ICON_PENCIL, esc, kindLabel, fmtDate, metaText, corruptHTML, rowHTML };
})();
