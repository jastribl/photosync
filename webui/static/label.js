// Label albums: pick each album's photos in the Picker (that pick is
// the album's known contents), see the plan — every folder a row
// with a checkbox — and apply the labels. Unchecking a folder in
// the plan leaves its label out of the run.
//
// The page polls the state every 3 s and re-renders only when it
// changed, so a click is never interrupted by a re-render. A pick in
// progress is polled separately (the Picker status endpoint drives
// the fetch), and a run in progress is polled every 2 s for its
// per-label results and log.

let state = null;
let lastStateKey = "";
let plans = {}; // album ID -> plan items, or null while loading
let planKey = {}; // album ID -> key the plan was fetched for
let pickPollers = {}; // album ID -> interval id
let refreshTimer = null; // quick state re-poll while albums refresh
let saveNameDrafts = {}; // album ID -> typed save name, kept across re-renders
let labelTextDrafts = {}; // "albumID|folderID" -> typed label text, kept across re-renders
// Edited label texts are temporary browser state for this page
// session only (Justin's call): held here, overlaid on the plan
// preview, sent with the run request, and forgotten on reload or
// root switch. The server never stores them.
let labelTextEdits = {}; // "albumID|folderID" -> edited label text
// Plan checkbox choices are the same kind of session state: a
// folder with photos in the album starts checked, unchecking it
// greys its plan row ("not enabled for this run") and leaves its
// label out. Only unchecked is stored here; reload or root switch
// forgets it, back to the membership defaults.
let planUnchecked = {}; // "albumID|folderID" -> true when unchecked
let labelRoot = null; // root the session plan state belongs to
let savedDialogAlbumId = null; // album the Load saved dialog loads into
let savedDialogError = "";
let pendingSavedAction = null; // overwrite prompt or delete confirmation awaiting a choice
// Saved-pick loads run in the background: choosing one closes the
// dialog at once, the album card shows a spinner, and another album
// can be loaded in parallel meanwhile. loadingAlbums tracks the
// loads this page started (the state also carries each album's
// loading flag, so a poll never drops the spinner); loadErrors
// keeps a failed load's message on its album card, since the dialog
// is already closed when it lands.
let loadingAlbums = {}; // album ID -> true while its load is in flight
let loadErrors = {}; // album ID -> last load error message
// A successful save shows a transient green "✓ Saved!" beside the
// album's Save button (Justin's ask — otherwise nothing visibly
// happens). Held here so a state re-render keeps it; a timer
// clears it after a few seconds.
let saveConfirmations = {}; // album ID -> confirmation text
let saveConfirmationTimers = {}; // album ID -> timeout id
let runPoller = null;
let runView = null;
let visualizeView = null; // last visualization fetched for the modal
let visualizeAlbumId = null;
let visualizeRangeOnly = true; // labelled-range filter, on by default

const $ = (id) => document.getElementById(id);

function showError(msg) {
  const el = $("error");
  if (!msg) {
    el.hidden = true;
    el.textContent = "";
    return;
  }
  el.hidden = false;
  el.textContent = msg;
}

async function postJSON(url, body) {
  const res = await fetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: body === undefined ? "{}" : JSON.stringify(body),
  });
  return res.json();
}

function esc(s) {
  return String(s).replace(/[&<>"']/g, (c) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
  }[c]));
}

async function loadState() {
  try {
    const res = await fetch("/api/label/state");
    const data = await res.json();
    if (!data.ok) {
      showError(data.error || "Could not load the labelling state.");
      return;
    }
    showError("");
    state = data.state;
    if (window.photosyncUpdateStepGate) window.photosyncUpdateStepGate(state.gate);
    // Gating is dynamic: loose pictures or a bare folder
    // reappearing sends labelling back to the earliest
    // incomplete step.
    if (state.gate && state.gate.endToEnd && !state.gate.labelEnabled) {
      window.location.href = state.gate.earliest || "/name";
      return;
    }
    // Session plan state belongs to one root: switching folders
    // drops it (checkbox choices, label edits, fetched plans), so
    // it never applies to another root's folders. Load errors are
    // per-root too.
    if (labelRoot !== null && state.root !== labelRoot) {
      labelTextEdits = {};
      labelTextDrafts = {};
      planUnchecked = {};
      plans = {};
      planKey = {};
      loadErrors = {};
      saveConfirmations = {};
    }
    labelRoot = state.root;
    // Re-render only when something changed (the run is polled
    // separately, so it is left out of the comparison).
    const key = JSON.stringify({ ...state, run: undefined });
    if (key !== lastStateKey) {
      lastStateKey = key;
      render();
      refreshPlans();
    }
    renderUsage();
    // The album list is served from cache and refreshed in the
    // background: poll again soon so the refreshed list appears
    // without waiting for the regular 3 s poll.
    if (state.albumsRefreshing && !refreshTimer) {
      refreshTimer = setTimeout(() => { refreshTimer = null; loadState(); }, 800);
    }
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  }
}

function renderUsage() {
  if (!state) return;
  const u = state.usage;
  $("usage-text").textContent = `Library API today: ${u.today.toLocaleString()} / ${u.limit.toLocaleString()}`;
  $("usage-fill").style.width = Math.min(100, (u.today / u.limit) * 100) + "%";
  $("usage-fill").classList.toggle("warn", u.today >= u.limit * 0.8);
  $("usage-since").textContent = u.since ? `counting since ${u.since}` : "";
}

function render() {
  renderAlbums();
  renderPlans();
  renderRun();
  renderSavedDialog();
}

// The suggested save name: "<album title> - yyyy/mm/dd" with today's
// local date. The server uses the same default for a blank name.
function defaultSaveName(album) {
  const d = new Date();
  const pad = (n) => String(n).padStart(2, "0");
  return `${album.title} - ${d.getFullYear()}/${pad(d.getMonth() + 1)}/${pad(d.getDate())}`;
}

// No tick boxes (Justin's simplification): an album with a pick is
// in the labelling set — its plan shows below — and Clear on its
// card removes the pick and the plan.
function pickedAlbums() {
  return (state.albums || []).filter((a) => a.pickedCount > 0);
}

// The album's Google Photos page: the API's productUrl from the
// album cache when a refresh has filled it in, else the /lr/album/
// form, which redirects to the canonical page.
function albumPhotosURL(a) {
  return a.productUrl || `https://photos.google.com/lr/album/${encodeURIComponent(a.id)}`;
}

function openAlbumLink(a) {
  return `<a class="album-open-link" href="${esc(albumPhotosURL(a))}" target="_blank" rel="noopener">Open in Google Photos ↗</a>`;
}

function renderHiddenAlbums(hidden, open) {
  if (!hidden.length) return "";
  let html = `<details class="hidden-albums" ${open ? "open" : ""}>
    <summary>Hidden albums (${hidden.length})</summary>
    <p class="hint">Hidden albums stay out of the list and the plan. Unhiding brings one back with any pick it already had. Renaming a hidden album also unhides it.</p>
    <ul class="hidden-list">`;
  for (const a of hidden) {
    html += `<li class="hidden-row" data-album="${esc(a.id)}">
      <span class="hidden-title">${esc(a.title)}</span>
      ${openAlbumLink(a)}
      <button type="button" data-action="unhide-album">Unhide</button>
    </li>`;
  }
  html += "</ul></details>";
  return html;
}

function renderAlbums() {
  const el = $("albums");
  const albums = state.albums || [];
  const hidden = state.hiddenAlbums || [];
  // Keep the hidden section open across re-renders once he opens it.
  const hiddenOpen = !!(el.querySelector(".hidden-albums") && el.querySelector(".hidden-albums").open);
  const warning = state.albumsWarning
    ? `<p class="error-inline">${esc(state.albumsWarning)}</p>`
    : "";
  const notice = state.albumsNotice
    ? `<p class="hint albums-notice">${esc(state.albumsNotice)}</p>`
    : "";
  const refreshing = state.albumsRefreshing
    ? ` <span class="pick-waiting">Refreshing the album list…</span>`
    : "";
  const albumsHeading = `<div class="albums-heading-row"><h2>Albums</h2><div class="albums-refresh"><button type="button" data-action="refresh-albums" ${state.albumsRefreshing ? "disabled" : ""}>↻ Refresh albums</button>${refreshing}</div></div>`;
  if (albums.length === 0) {
    const hint = hidden.length
      ? "Every album is hidden. Unhide one below to label it."
      : state.albumsRefreshing
        ? "Loading albums…"
        : "No albums yet — create one with <code>createalbum</code>, then press Refresh.";
    el.innerHTML = `${albumsHeading}${warning}${notice}<p class="hint">${hint}</p>
      ${renderHiddenAlbums(hidden, hiddenOpen)}`;
    return;
  }
  let html = `${albumsHeading}${warning}${notice}<ul class="album-list">`;
  for (const a of albums) {
    const phase = a.pickPhase || "";
    let status = "";
    if (phase === "done") {
      status = `<span class="pick-done">${a.pickedCount} photo${a.pickedCount === 1 ? "" : "s"} picked</span>`;
      if (a.pickStale) status += ` <span class="stale">(${a.pickStale === "expired" ? "saved session expired — loaded from the stored pick" : "could not re-list the saved session — loaded from the stored pick"})</span>`;
      if (a.sessionExpired) status += ` <span class="stale">(session expired)</span>`;
    } else if (phase === "fetching") {
      status = `<span class="pick-waiting">Your pick is ready — fetching…</span>`;
    } else if (phase === "waiting") {
      status = `<span class="pick-waiting">Waiting for the pick…</span> <a href="${esc(a.pickerUri || "")}" target="_blank" rel="noopener">Open the Picker</a>`;
    } else {
      status = `<span class="pick-none">Not picked yet</span>`;
    }
    const picking = phase === "waiting" || phase === "fetching";
    const loading = !!(a.loading || loadingAlbums[a.id]);
    const loadError = loadErrors[a.id]
      ? `<div class="album-load-error error-inline">${esc(loadErrors[a.id])}</div>`
      : "";
    const loadingLine = loading
      ? `<div class="album-loading"><span class="spinner" aria-hidden="true"></span> Loading saved pick…</div>`
      : "";
    html += `<li class="album" data-album="${esc(a.id)}">
      <div class="album-heading"><div class="album-title">${esc(a.title)}</div>${openAlbumLink(a)}</div>
      <div class="album-status">${status}</div>
      ${loadingLine}${loadError}
      <div class="album-actions">
        <button type="button" data-action="pick-album" ${picking || loading ? "disabled" : ""}>${a.pickedCount ? "Re-pick the album" : "Pick the album"}</button>
        ${a.pickedCount ? `<button type="button" data-action="add-album" ${picking || loading ? "disabled" : ""}>Add more</button>` : ""}
        ${a.pickedCount ? `<input type="text" class="save-name" placeholder="Save as…" value="${esc(saveNameDrafts[a.id] !== undefined ? saveNameDrafts[a.id] : defaultSaveName(a))}" aria-label="Save name for ${esc(a.title)}" ${loading ? "disabled" : ""}>
        <button type="button" data-action="save-pick" ${loading ? "disabled" : ""}>Save</button>${saveConfirmations[a.id] ? `<span class="save-confirmation" data-save-confirmation="${esc(a.id)}" role="status">✓ ${esc(saveConfirmations[a.id])}</span>` : ""}` : ""}
        <button type="button" data-action="open-saved-dialog" ${loading ? "disabled" : ""}>Load saved</button>
        ${a.pickedCount ? `<button type="button" data-action="clear-pick" ${picking || loading ? "disabled" : ""} title="Remove the pick and its plan">Clear</button>` : ""}
        <button type="button" class="hide-album" data-action="hide-album" title="Keep ${esc(a.title)} out of this list until you unhide it">Hide</button>
      </div>
    </li>`;
  }
  html += `</ul>${renderHiddenAlbums(hidden, hiddenOpen)}`;
  el.innerHTML = html;
}

// The Load saved dialog: one picker for the shared saved
// selections, opened from an album's Load saved button, instead of
// a dropdown on every album and a saved section far down the page.
// Choosing a row closes the dialog right away and loads in the
// background (spinner on that album's card), so another album can
// be loaded in parallel; the trash removes a stale save where it
// is seen (rename stays in findmissing).
const ICON_TRASH = '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="3 6 5 6 21 6"></polyline><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"></path><line x1="10" y1="11" x2="10" y2="17"></line><line x1="14" y1="11" x2="14" y2="17"></line></svg>';

function savedKindLabel(kind) {
  if (kind === "album") return "Album";
  if (kind === "random") return "Random";
  return "Untagged";
}

function fmtSavedDate(iso) {
  const d = new Date(iso);
  if (isNaN(d)) return "";
  return d.toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" }) +
    ", " + d.toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" });
}

function renderSavedDialog(force) {
  const dlg = $("saved-dialog");
  if (!dlg || (!force && !dlg.open)) return;
  const err = $("saved-dialog-error");
  err.hidden = !savedDialogError;
  err.textContent = savedDialogError;
  const allSaved = (state && state.saved) || [];
  // Album context: album selections plus legacy untagged ones
  // (saved before types existed — never hide existing saves).
  const saved = allSaved.filter((sel) => !sel.kind || sel.kind === "album");
  let html = "";
  if (state && state.savedCorrupt) {
    html = `<p class="error-inline">The saved selections file is corrupt — the list is empty and saves are refused, so nothing is overwritten. Fix or delete <code>cache/saved-picker-sessions.json</code> to save again.</p>`;
  } else if (saved.length === 0) {
    html = `<p class="hint dialog-hint">No saved album picks yet — pick an album's photos, then Save the pick to load it again later.</p>`;
  } else {
    html = `<ul class="saved-list">`;
    for (const sel of saved) {
      html += `<li class="saved-row" title="${esc(sel.name)}">
        <span class="saved-name">${esc(sel.name)}</span>
        <span class="saved-kind">${savedKindLabel(sel.kind)}</span>
        <span class="saved-meta">${sel.count} photo${sel.count === 1 ? "" : "s"} · ${esc(fmtSavedDate(sel.savedAt))}${sel.sessionExpired ? " · session expired" : ""}</span>
        <button type="button" data-action="saved-load" data-saved="${esc(sel.id)}" data-name="${esc(sel.name)}">Load</button>
        <button type="button" class="icon-only" data-action="saved-remove" data-saved="${esc(sel.id)}" data-name="${esc(sel.name)}" title="Remove" aria-label="Remove saved pick ${esc(sel.name)}">${ICON_TRASH}</button>
      </li>`;
    }
    html += "</ul>";
  }
  $("saved-dialog-list").innerHTML = html;
}

function openSavedDialog(albumId, title) {
  savedDialogAlbumId = albumId;
  savedDialogError = "";
  const dlg = $("saved-dialog");
  dlg.dataset.album = albumId;
  $("saved-dialog-title").textContent = `Load a saved pick into ${title}`;
  renderSavedDialog(true);
  if (typeof dlg.showModal === "function") {
    if (!dlg.open) dlg.showModal();
  } else {
    dlg.setAttribute("open", "");
  }
}

function closeSavedDialog() {
  const dlg = $("saved-dialog");
  if (typeof dlg.close === "function" && dlg.open) {
    dlg.close();
  } else {
    dlg.removeAttribute("open");
  }
  savedDialogAlbumId = null;
}

// Overwrite prompt and delete confirmation share one small dialog.
// It stacks above the Load saved dialog when opened from there.
function openSavedActionDialog(action) {
  pendingSavedAction = action;
  const dlg = $("saved-action-dialog");
  $("saved-action-title").textContent = action.title;
  $("saved-action-message").textContent = action.message;
  dlg.querySelector('[data-action="saved-action-overwrite"]').hidden = action.type !== "overwrite";
  dlg.querySelector('[data-action="saved-action-add-new"]').hidden = action.type !== "overwrite";
  dlg.querySelector('[data-action="saved-action-delete"]').hidden = action.type !== "delete";
  if (typeof dlg.showModal === "function") {
    if (!dlg.open) dlg.showModal();
  } else {
    dlg.setAttribute("open", "");
  }
}

function closeSavedActionDialog() {
  const dlg = $("saved-action-dialog");
  if (typeof dlg.close === "function" && dlg.open) {
    dlg.close();
  } else {
    dlg.removeAttribute("open");
  }
  pendingSavedAction = null;
}

// showSaveConfirmation puts the green check beside the album's
// Save button for a few seconds, then removes just that node (no
// full re-render, so typing in a save-name field is undisturbed).
function showSaveConfirmation(albumId, text) {
  saveConfirmations[albumId] = text;
  clearTimeout(saveConfirmationTimers[albumId]);
  saveConfirmationTimers[albumId] = setTimeout(() => {
    delete saveConfirmations[albumId];
    document.querySelectorAll("[data-save-confirmation]").forEach((el) => {
      if (el.dataset.saveConfirmation === albumId) el.remove();
    });
  }, 3500);
}

async function savePick(albumId, name, decision) {
  const data = await postJSON(`/api/label/albums/${encodeURIComponent(albumId)}/pick/save`, { name, decision: decision || "" });
  if (data.duplicate && !decision) {
    const existing = data.existing || {};
    openSavedActionDialog({
      type: "overwrite",
      albumId,
      name,
      title: "Saved pick already exists",
      message: `An album saved pick named "${existing.name || name}" already exists (${existing.count || 0} photos, saved ${fmtSavedDate(existing.savedAt)}). Overwrite it with this pick, or add a new saved pick?`,
    });
    return;
  }
  if (!data.ok) {
    // No success indication on failure — clear any confirmation
    // still showing from an earlier save. The error goes up after
    // the state reload, which would otherwise clear it.
    delete saveConfirmations[albumId];
    await loadState();
    renderAlbums();
    showError(data.error || "Could not save the pick.");
    return;
  }
  delete saveNameDrafts[albumId];
  showSaveConfirmation(albumId, decision === "overwrite" ? "Saved! (overwrote the existing pick)" : "Saved!");
  await loadState();
  renderAlbums();
}

// Choosing a saved pick closes the dialog immediately; the load
// runs in the background with a spinner on that album's card, so
// another album can be loaded in parallel meanwhile. A failure
// lands on the card (the dialog is already gone).
async function loadSavedIntoAlbum(savedId, savedName) {
  const albumId = savedDialogAlbumId;
  if (!albumId || loadingAlbums[albumId]) return;
  closeSavedDialog();
  loadingAlbums[albumId] = true;
  delete loadErrors[albumId];
  renderAlbums();
  try {
    const data = await postJSON(`/api/label/albums/${encodeURIComponent(albumId)}/pick/load`, { savedId });
    if (!data.ok) {
      loadErrors[albumId] = `Could not load "${savedName}": ${data.error || "the load failed."}`;
    }
  } catch (e) {
    loadErrors[albumId] = `Could not load "${savedName}": ${e.message}`;
  }
  delete loadingAlbums[albumId];
  await loadState();
  renderAlbums();
}

async function removeSaved(savedId) {
  const data = await postJSON("/api/label/saved/delete", { savedId });
  if (!data.ok) {
    savedDialogError = data.error || "Could not remove the saved pick.";
    renderSavedDialog();
    return;
  }
  savedDialogError = "";
  await loadState();
}

// The plan is where folders are enabled or skipped (there is no
// separate matrix): every folder is a row with a checkbox. A
// folder with photos in the album starts checked; unchecking it
// greys the row ("not enabled for this run") and the run leaves
// its label out — anchors come from membership, so no other
// label moves. A folder with no photos in the album is greyed
// with its checkbox unchecked and locked. Checkbox choices are
// session state (planUnchecked); the server preview carries the
// membership defaults and this overlays them.
// The visualization is a modal on this page: the session plan
// state (unchecked rows, edited texts) posts in-page and the entry
// sequence comes back as JSON. The labelled-range filter is on by
// default: only photos from the first to the last labelled folder
// show (including unlabelled folders between them); unticking it
// shows the whole album. Ghost banners show for unchecked rows
// inside the shown range.
function sessionPlanState(albumId) {
  const texts = {};
  for (const [key, text] of Object.entries(labelTextEdits)) {
    const [a, folderId] = key.split("|");
    if (a === albumId) texts[folderId] = text;
  }
  const unchecked = [];
  for (const key of Object.keys(planUnchecked)) {
    const [a, folderId] = key.split("|");
    if (a === albumId) unchecked.push(folderId);
  }
  return { texts, unchecked };
}

async function openVisualization(albumId) {
  visualizeAlbumId = albumId;
  visualizeView = null;
  visualizeRangeOnly = true;
  const dlg = $("visualize-dialog");
  $("visualize-title").textContent = "Visualization";
  $("visualize-note").textContent = "Loading…";
  $("visualize-grid").innerHTML = "";
  const toggle = $("visualize-range-only");
  toggle.checked = true;
  toggle.disabled = false;
  if (typeof dlg.showModal === "function") {
    if (!dlg.open) dlg.showModal();
  } else {
    dlg.setAttribute("open", "");
  }
  const data = await postJSON(`/api/label/albums/${encodeURIComponent(albumId)}/visualization`, sessionPlanState(albumId));
  if (visualizeAlbumId !== albumId) return; // closed or reopened meanwhile
  if (!data.ok) {
    $("visualize-note").textContent = data.error || "Could not load the visualization.";
    return;
  }
  visualizeView = data.view;
  renderVisualization();
}

function closeVisualization() {
  const dlg = $("visualize-dialog");
  if (typeof dlg.close === "function" && dlg.open) {
    dlg.close();
  } else {
    dlg.removeAttribute("open");
  }
  visualizeAlbumId = null;
  visualizeView = null;
}

function renderVisualization() {
  if (!visualizeView) return;
  const view = visualizeView;
  $("visualize-title").textContent = `${view.title} — visualization`;
  const toggle = $("visualize-range-only");
  toggle.checked = visualizeRangeOnly && view.rangeAvailable;
  toggle.disabled = !view.rangeAvailable;
  const rangeOnly = visualizeRangeOnly && view.rangeAvailable;
  const shown = rangeOnly ? view.rangePhotoCount : view.photoCount;
  let note = rangeOnly
    ? `Showing ${shown} of ${view.photoCount} picked photos (the labelled range), newest first, with ${view.enabled} label${view.enabled === 1 ? "" : "s"} the run would add`
    : `Showing all ${view.photoCount} picked photos, newest first, with ${view.enabled} label${view.enabled === 1 ? "" : "s"} the run would add`;
  if (view.ghosts) note += ` (${view.ghosts} more shown ghosted — not enabled for this run)`;
  if (!view.rangeAvailable) note += ". No folders are enabled, so there is no labelled range to filter to";
  note += ". Nothing is applied from here.";
  $("visualize-note").textContent = note;
  let html = "";
  for (const entry of view.entries || []) {
    if (rangeOnly && !entry.inRange) continue;
    if (entry.type === "banner") {
      html += entry.ghost
        ? `<div class="visualize-banner visualize-ghost"><span class="visualize-banner-text">${esc(entry.text)}</span> <span class="visualize-ghost-note">not enabled for this run</span></div>`
        : `<div class="visualize-banner"><span class="visualize-banner-text">${esc(entry.text)}</span></div>`;
    } else {
      html += `<figure class="visualize-photo"><img loading="lazy" src="/api/label/albums/${encodeURIComponent(visualizeAlbumId)}/thumb/${encodeURIComponent(entry.itemId)}?w=400" alt="${esc(entry.filename)}" onerror="this.parentElement.classList.add('thumb-missing')"><figcaption>${esc(entry.filename)}</figcaption></figure>`;
    }
  }
  $("visualize-grid").innerHTML = html;
}

function renderPlans() {
  const el = $("plans");
  const albums = pickedAlbums();
  if (albums.length === 0) {
    el.innerHTML = "";
    return;
  }
  let html = `<h2>Label plans</h2>`;
  for (const a of albums) {
    const items = plans[a.id];
    html += `<div class="plan" data-album="${esc(a.id)}"><h3>${esc(a.title)}</h3>`;
    if (items === null || items === undefined) {
      html += `<p class="hint">Loading the plan…</p>`;
    } else if (items.length === 0) {
      html += `<p class="hint">No date folders in this root dir yet.</p>`;
    } else {
      const enabled = items.filter((i) => i.labelable && !planUnchecked[`${a.id}|${i.folderId}`]);
      html += `<p class="hint plan-hint">Untick a folder to leave its label out of this album. Label text is editable per album — editing one album's label does not change another album's, or the local folder name. Empty text reverts to the folder name. Checkbox choices and edits last for this page session only; reloading forgets them.</p><ul class="plan-list">`;
      for (const item of items) {
        const key = `${a.id}|${item.folderId}`;
        const edit = labelTextEdits[key];
        const displayText = edit !== undefined ? edit : item.text;
        if (!item.labelable) {
          html += `<li class="plan-row plan-disabled"><input type="checkbox" disabled aria-label="Label ${esc(item.text)} into ${esc(a.title)} (no photos from this folder are in the album)"><span class="plan-text">${esc(item.text)}</span> <span class="plan-note">${esc(item.skipReason)}</span></li>`;
          continue;
        }
        if (planUnchecked[key]) {
          html += `<li class="plan-row plan-disabled"><input type="checkbox" data-action="toggle-plan-folder" data-folder="${esc(item.folderId)}" aria-label="Label ${esc(item.text)} into ${esc(a.title)}"><span class="plan-text">${esc(displayText)}</span>${edit !== undefined ? ` <span class="plan-edited" title="Edited for this album — the folder name is unchanged">edited</span>` : ""} <span class="plan-note">not enabled for this run</span></li>`;
          continue;
        }
        // The server preview always carries the folder name; the
        // session edit (if any) overlays it here.
        const value = labelTextDrafts[key] !== undefined ? labelTextDrafts[key] : displayText;
        const anchor = item.anchorId
          ? `<span class="anchor-hover" tabindex="0" data-album="${esc(a.id)}" data-item="${esc(item.anchorId)}" data-name="${esc(item.anchor)}">${esc(item.anchor)}<span class="anchor-popup"><img alt=""><span class="anchor-popup-name">${esc(item.anchor)}</span></span></span>`
          : esc(item.anchor);
        const note = item.front
          ? "at the front of the album"
          : `after ${anchor}${item.fallbacks ? ` (${item.fallbacks} fallback${item.fallbacks === 1 ? "" : "s"} if that photo is missing)` : ""}`;
        html += `<li class="plan-row"><input type="checkbox" data-action="toggle-plan-folder" data-folder="${esc(item.folderId)}" checked aria-label="Label ${esc(item.text)} into ${esc(a.title)}"><input type="text" class="plan-text-input" data-album="${esc(a.id)}" data-folder="${esc(item.folderId)}" value="${esc(value)}" aria-label="Label text for ${esc(item.folderId)} in ${esc(a.title)}">${edit !== undefined ? ` <span class="plan-edited" title="Edited for this album — the folder name is unchanged">edited</span> <button type="button" class="plan-reset" data-action="reset-label-text" data-folder="${esc(item.folderId)}" title="Reset to the folder name">Reset</button>` : ""} <span class="plan-note">${note}</span></li>`;
      }
      html += `</ul>`;
      if (items.some((i) => i.labelable)) {
        html += `<div class="plan-actions"><button type="button" data-action="run-album" ${enabled.length === 0 || (runView && runView.running) ? "disabled" : ""}>Label ${enabled.length} folder${enabled.length === 1 ? "" : "s"} into ${esc(a.title)}</button>
        <button type="button" data-action="visualize">View visualization</button></div>`;
      } else {
        html += `<p class="hint">Nothing to label: no folder has photos in this album.</p>`;
      }
    }
    html += "</div>";
  }
  el.innerHTML = html;
}

function renderRun() {
  const el = $("run");
  const run = runView || (state && state.run);
  if (!run) {
    el.innerHTML = "";
    return;
  }
  let html = `<h2>Label run — ${esc(run.albumTitle)}</h2>`;
  if (run.running) {
    html += `<p class="run-status">Labelling… ${run.added} added, ${run.skipped} skipped, ${run.failed} failed.</p>
      <button type="button" data-action="stop-run">Stop</button>
      <p class="hint">Stop finishes the current label, then stops — the labels already added stay.</p>`;
  } else if (run.done) {
    html += `<p class="run-status">Done — ${run.added} added, ${run.skipped} skipped, ${run.failed} failed.</p>`;
    if (run.err) html += `<p class="error-inline">${esc(run.err)}</p>`;
  }
  if (run.results && run.results.length) {
    html += `<ul class="run-list">`;
    for (const r of run.results) {
      html += `<li class="run-${r.status}"><span class="run-text">${esc(r.text)}</span> <span class="run-note">${esc(r.status)}${r.note ? " — " + esc(r.note) : ""}</span></li>`;
    }
    html += "</ul>";
  }
  if (run.log && run.log.length) {
    html += `<pre class="run-log">${esc(run.log.join("\n"))}</pre>`;
  }
  el.innerHTML = html;
  const log = el.querySelector(".run-log");
  if (log) log.scrollTop = log.scrollHeight;
}

async function refreshPlans() {
  for (const a of pickedAlbums()) {
    // The plan depends only on the pick (checkbox choices and
    // label edits are session overlays): refetch when the picked
    // set changed since the last fetch.
    const key = `${a.pickVersion}`;
    if (planKey[a.id] === key && plans[a.id] !== undefined) continue;
    planKey[a.id] = key;
    plans[a.id] = null;
    renderPlans();
    try {
      const res = await fetch(`/api/label/plan/${encodeURIComponent(a.id)}`);
      const data = await res.json();
      if (data.ok && data.picked) {
        plans[a.id] = data.items;
      } else {
        plans[a.id] = [];
      }
    } catch (e) {
      plans[a.id] = [];
      showError("Could not load the plan: " + e.message);
    }
    renderPlans();
  }
  // Drop plans for albums whose pick was cleared (or hidden).
  for (const id of Object.keys(plans)) {
    if (!pickedAlbums().some((a) => a.id === id)) {
      delete plans[id];
      delete planKey[id];
    }
  }
}

async function pollPickStatus(albumId) {
  try {
    const res = await fetch(`/api/label/albums/${encodeURIComponent(albumId)}/pick/status`);
    const data = await res.json();
    if (!data.ok) {
      showError(data.error || "Could not check the pick.");
      return;
    }
    if (data.done) {
      stopPickPoller(albumId);
      await loadState();
    }
  } catch (e) {
    showError("Could not check the pick: " + e.message);
  }
}

function startPickPoller(albumId) {
  stopPickPoller(albumId);
  pickPollers[albumId] = setInterval(() => pollPickStatus(albumId), 3000);
  pollPickStatus(albumId);
}

function stopPickPoller(albumId) {
  if (pickPollers[albumId]) {
    clearInterval(pickPollers[albumId]);
    delete pickPollers[albumId];
  }
}

async function pollRunStatus() {
  try {
    const res = await fetch("/api/label/run/status");
    const data = await res.json();
    if (!data.ok) return;
    runView = data.run;
    renderRun();
    renderPlans();
    if (!runView || !runView.running) {
      clearInterval(runPoller);
      runPoller = null;
      await loadState();
    }
  } catch (e) {
    // A failed poll leaves the last run view on screen; the next
    // poll retries.
  }
}

function startRunPoller() {
  if (runPoller) return;
  runPoller = setInterval(pollRunStatus, 2000);
  pollRunStatus();
}

async function startPick(albumId, addMode) {
  const data = await postJSON(`/api/label/albums/${encodeURIComponent(albumId)}/pick/${addMode ? "add" : "start"}`);
  if (!data.ok) {
    showError(data.error || "Could not start the Picker session.");
    return;
  }
  window.open(data.pickerUri, "_blank", "noopener");
  startPickPoller(albumId);
  await loadState();
}

document.addEventListener("click", async (e) => {
  const target = e.target.closest("[data-action]");
  if (!target) return;
  const action = target.dataset.action;
  const albumEl = target.closest("[data-album]");
  const albumId = albumEl ? albumEl.dataset.album : null;

  if (action === "refresh-albums") {
    // The refresh runs in the background; the state poll (sped up
    // while albumsRefreshing) picks the new list up when it lands.
    const data = await postJSON("/api/label/albums/refresh");
    if (!data.ok) showError(data.error || "Could not refresh the albums.");
    await loadState();
    return;
  }
  if (action === "stop-run") {
    await postJSON("/api/label/run/stop");
    return;
  }
  if (action === "close-visualize") {
    closeVisualization();
    return;
  }
  if (action === "close-saved-dialog") {
    closeSavedDialog();
    return;
  }
  if (action === "saved-load") {
    // Not awaited: the dialog closes at once and the load runs in
    // the background, so another album can be loaded in parallel.
    loadSavedIntoAlbum(target.dataset.saved, target.dataset.name || "");
    return;
  }
  if (action === "saved-remove") {
    openSavedActionDialog({
      type: "delete",
      savedId: target.dataset.saved,
      title: "Delete saved pick?",
      message: `Delete the saved pick "${target.dataset.name || ""}"? This cannot be undone.`,
    });
    return;
  }
  if (action === "saved-action-cancel") {
    closeSavedActionDialog();
    return;
  }
  if (action === "saved-action-overwrite" || action === "saved-action-add-new") {
    const pending = pendingSavedAction;
    closeSavedActionDialog();
    if (pending && pending.type === "overwrite") {
      await savePick(pending.albumId, pending.name, action === "saved-action-overwrite" ? "overwrite" : "add-new");
    }
    return;
  }
  if (action === "saved-action-delete") {
    const pending = pendingSavedAction;
    closeSavedActionDialog();
    if (pending && pending.type === "delete") await removeSaved(pending.savedId);
    return;
  }
  if (!albumId) return;

  if (action === "clear-pick") {
    const data = await postJSON(`/api/label/albums/${encodeURIComponent(albumId)}/pick/clear`, {});
    if (!data.ok) showError(data.error || "Could not clear the pick.");
    await loadState();
    return;
  }
  if (action === "hide-album" || action === "unhide-album") {
    const data = await postJSON(`/api/label/albums/${encodeURIComponent(albumId)}/hidden`, { hidden: action === "hide-album" });
    if (!data.ok) showError(data.error || "Could not change the hidden albums.");
    await loadState();
    return;
  }
  if (action === "pick-album") {
    await startPick(albumId, false);
    return;
  }
  if (action === "add-album") {
    await startPick(albumId, true);
    return;
  }
  if (action === "save-pick") {
    const nameInput = albumEl.querySelector(".save-name");
    await savePick(albumId, nameInput ? nameInput.value.trim() : "");
    return;
  }
  if (action === "open-saved-dialog") {
    const album = (state.albums || []).find((a) => a.id === albumId);
    openSavedDialog(albumId, album ? album.title : "");
    return;
  }
  if (action === "visualize") {
    await openVisualization(albumId);
    return;
  }
  if (action === "reset-label-text") {
    delete labelTextEdits[`${albumId}|${target.dataset.folder}`];
    delete labelTextDrafts[`${albumId}|${target.dataset.folder}`];
    renderPlans();
    return;
  }
  if (action === "run-album") {
    // The session's plan state for this album — edited label texts
    // and unchecked folders — travels with the run request; the
    // server applies it to this run only and stores none of it.
    const data = await postJSON(`/api/label/run/${encodeURIComponent(albumId)}`, sessionPlanState(albumId));
    if (!data.ok) {
      showError(data.error || "Could not start the run.");
      return;
    }
    runView = null;
    startRunPoller();
    await loadState();
    return;
  }
});

function loadAnchorPreview(el) {
  const img = el.querySelector("img");
  if (!img || img.dataset.loaded) return;
  img.dataset.loaded = "1";
  img.onerror = () => {
    el.classList.add("anchor-unavailable");
    const name = el.querySelector(".anchor-popup-name");
    if (name) name.textContent = `${el.dataset.name} — preview unavailable`;
  };
  img.src = `/api/label/albums/${encodeURIComponent(el.dataset.album)}/thumb/${encodeURIComponent(el.dataset.item)}?w=320`;
}
document.addEventListener("mouseover", (e) => {
  const el = e.target.closest(".anchor-hover");
  if (el) loadAnchorPreview(el);
});
document.addEventListener("focusin", (e) => {
  const el = e.target.closest(".anchor-hover");
  if (el) loadAnchorPreview(el);
});

document.addEventListener("change", async (e) => {
  const textInput = e.target.closest(".plan-text-input");
  if (textInput) {
    commitLabelText(textInput.dataset.album, textInput.dataset.folder, textInput.value);
    return;
  }
  const target = e.target.closest("[data-action]");
  if (!target) return;
  const action = target.dataset.action;
  const planEl = target.closest(".plan");
  const albumId = planEl ? planEl.dataset.album : "";
  if (!albumId) return;

  if (action === "toggle-plan-folder") {
    // Session state only: nothing is posted. The row greys (or
    // re-enables) and the run count updates in place; the choice
    // travels with the run request.
    const key = `${albumId}|${target.dataset.folder}`;
    if (target.checked) {
      delete planUnchecked[key];
    } else {
      planUnchecked[key] = true;
    }
    renderPlans();
    return;
  }
});

// commitLabelText records one album's edited label text for one
// folder in the page session (empty, whitespace-only, or the folder
// name itself reverts to the folder name). Synchronous and local:
// nothing is sent to the server until the run, so a click on Run
// right after typing still carries the edit (blur commits first).
function commitLabelText(albumId, folderId, text) {
  const key = `${albumId}|${folderId}`;
  delete labelTextDrafts[key];
  const item = (plans[albumId] || []).find((i) => i.folderId === folderId);
  const folderName = item ? item.text : "";
  const trimmed = text.trim();
  if (trimmed === "" || trimmed === folderName) {
    delete labelTextEdits[key];
  } else {
    labelTextEdits[key] = trimmed;
  }
  renderPlans();
}

document.addEventListener("input", (e) => {
  const saveInput = e.target.closest(".save-name");
  if (saveInput) {
    const albumEl = saveInput.closest("[data-album]");
    if (albumEl) saveNameDrafts[albumEl.dataset.album] = saveInput.value;
    return;
  }
  const textInput = e.target.closest(".plan-text-input");
  if (textInput) {
    labelTextDrafts[`${textInput.dataset.album}|${textInput.dataset.folder}`] = textInput.value;
  }
});

// Enter commits a label-text edit (blur fires change).
document.addEventListener("keydown", (e) => {
  if (e.key === "Enter" && e.target.closest && e.target.closest(".plan-text-input")) {
    e.target.blur();
  }
});

// Backdrop click closes the dialog (a click on the dialog element
// itself, outside its content); Esc is native for showModal, and
// handled here for the fallback path.
$("saved-dialog").addEventListener("click", (e) => {
  if (e.target === e.currentTarget) closeSavedDialog();
});
$("saved-dialog").addEventListener("close", () => {
  savedDialogAlbumId = null;
});
$("saved-action-dialog").addEventListener("click", (e) => {
  if (e.target === e.currentTarget) closeSavedActionDialog();
});
$("saved-action-dialog").addEventListener("close", () => {
  pendingSavedAction = null;
});
$("visualize-dialog").addEventListener("click", (e) => {
  if (e.target === e.currentTarget) closeVisualization();
});
$("visualize-dialog").addEventListener("close", () => {
  visualizeAlbumId = null;
  visualizeView = null;
});
$("visualize-range-only").addEventListener("change", (e) => {
  visualizeRangeOnly = e.target.checked;
  renderVisualization();
});
document.addEventListener("keydown", (e) => {
  if (e.key !== "Escape") return;
  if ($("visualize-dialog").open) closeVisualization();
  else if ($("saved-action-dialog").open) closeSavedActionDialog();
  else if ($("saved-dialog").open) closeSavedDialog();
});

loadState();
setInterval(loadState, 3000);
