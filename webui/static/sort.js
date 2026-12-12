// Sort step: loose pictures at the top level of the folder, two
// ways to sort them into date folders (Picker pick, or each file's
// own date), the leftovers listed for manual sorting, and Refresh
// to re-scan after moving files by hand. Naming is gated: it
// unlocks only once no loose pictures remain (see gating.go), and
// the rail tab and Continue link track that live.

let state = null;
let pickPoller = null;
let busy = false; // a sort or pick-start is in flight
let saveNameDraft = null; // typed save name, kept across re-renders
let saveDraftVersion = -1; // pickVersion the draft belongs to
let saveConfirmation = "";
let saveConfirmationTimer = null;
let savedDialogError = "";
let pendingSavedAction = null;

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
    const res = await fetch("/api/sort/state");
    const data = await res.json();
    if (!data.ok) {
      showError(data.error || "Could not load the sort state.");
      return;
    }
    showError("");
    state = data.state;
    render();
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  }
}

function render() {
  if (window.photosyncUpdateStepGate) window.photosyncUpdateStepGate(state.gate);
  const folderRoot = $("folder-root");
  if (folderRoot) folderRoot.textContent = state.root || "";
  const folderBusy = busy || state.pickPhase === "waiting" || state.pickPhase === "fetching";
  for (const id of ["folder-choose-btn", "folder-path-btn", "folder-path-input"]) {
    const el = $(id);
    if (el) el.disabled = folderBusy;
  }
  const gate = state.gate || {};
  const cont = $("continue-naming");
  const note = $("continue-note");
  if (cont) {
    const enabled = gate.nameEnabled !== false;
    cont.classList.toggle("disabled", !enabled);
    if (enabled) {
      cont.setAttribute("href", "/name");
      cont.removeAttribute("aria-disabled");
      cont.removeAttribute("title");
      if (note) note.textContent = "";
    } else {
      cont.removeAttribute("href");
      cont.setAttribute("aria-disabled", "true");
      cont.title = gate.nameReason || "";
      if (note) note.textContent = gate.nameReason || "";
    }
  }
  const main = $("sort-main");
  const unsorted = state.unsorted || [];
  const waiting = state.pickPhase === "waiting" || state.pickPhase === "fetching";
  let html = "";
  if (unsorted.length === 0) {
    html += `<p class="all-sorted">Nothing loose to sort — every picture is already in a date folder.</p>`;
  } else {
    html += `<h2>${unsorted.length} unsorted picture${unsorted.length === 1 ? "" : "s"}</h2>`;
    html += `<div class="sort-actions">
      <button type="button" class="primary" data-action="sort-picker" ${busy || waiting ? "disabled" : ""}>Sort with Picker</button>
      <button type="button" data-action="open-saved-dialog" ${busy || waiting ? "disabled" : ""}>Load saved</button>
      <button type="button" data-action="sort-dates" ${busy || waiting ? "disabled" : ""}>Sort by dates</button>
      <button type="button" data-action="refresh" ${busy ? "disabled" : ""}>↻ Refresh</button>
    </div>`;
    if (waiting) {
      html += `<p class="pick-waiting">Waiting for the pick… <a href="${esc(state.pickerUri || "")}" target="_blank" rel="noopener">Open the Picker</a></p>`;
    }
    html += `<ul class="unsorted-list">` +
      unsorted.map((name) => `<li>${esc(name)}</li>`).join("") + `</ul>`;
    html += `<p class="hint">Sort these by hand if you like, then hit Refresh. Naming unlocks once nothing loose remains.</p>`;
  }
  if (unsorted.length === 0) {
    html += `<div class="sort-actions">
      <button type="button" data-action="open-saved-dialog" ${busy || waiting ? "disabled" : ""}>Load saved</button>
      <button type="button" data-action="refresh" ${busy ? "disabled" : ""}>↻ Refresh</button>
    </div>`;
  }
  html += pickRowHTML(unsorted.length, waiting);
  main.innerHTML = html;
  renderSavedDialog();

  const last = $("sort-last");
  if (state.last && state.last.length > 0) {
    const method = state.lastMethod === "picker" ? "Picker sort" : "Sort by dates";
    let rows = state.last.map((r) => {
      if (!r.moved) return `<li>${esc(r.name)} — left unsorted: ${esc(r.reason || "")}</li>`;
      let note = "";
      if (r.sidecars && r.sidecars.length) note += ` (with ${r.sidecars.map(esc).join(", ")})`;
      if (r.sidecarReason) note += ` — ${esc(r.sidecarReason)}`;
      return `<li>${esc(r.name)} → <code>${esc(r.folder)}</code>${note}</li>`;
    }).join("");
    last.innerHTML = `<h2>${method}: moved ${state.moved}, left ${state.left}</h2><ul class="result-list">${rows}</ul>`;
  } else {
    last.innerHTML = "";
  }
}

// The current pick, retained after sorting: its size (and saved
// name / stale note when loaded), a save row consistent with the
// labelling page's, re-sort for newly-loose files, and Clear.
function pickRowHTML(unsortedCount, waiting) {
  if (!state.pickCount) return "";
  if (saveDraftVersion !== state.pickVersion) {
    saveDraftVersion = state.pickVersion;
    saveNameDraft = null;
  }
  let status = `<span class="pick-done">Pick ready:</span> ${state.pickCount} photo${state.pickCount === 1 ? "" : "s"}`;
  if (state.pickName) status += ` from saved pick "${esc(state.pickName)}"`;
  if (state.pickStale) {
    status += ` <span class="stale">(${state.pickStale === "expired" ? "saved session expired — loaded from the stored pick" : "could not re-list the saved session — loaded from the stored pick"})</span>`;
  }
  const draft = saveNameDraft !== null ? saveNameDraft : (state.pickDefaultName || "");
  return `<div class="pick-row">
    <p class="pick-status">${status}</p>
    <div class="pick-actions">
      ${unsortedCount > 0 ? `<button type="button" data-action="sort-current-pick" ${busy || waiting ? "disabled" : ""}>Sort loose with this pick</button>` : ""}
      <input type="text" id="save-name" class="save-name" placeholder="Save as…" value="${esc(draft)}" aria-label="Save name for this pick" ${busy ? "disabled" : ""}>
      <button type="button" data-action="save-pick" ${busy ? "disabled" : ""}>Save</button>${saveConfirmation ? `<span class="save-confirmation" role="status">✓ ${esc(saveConfirmation)}</span>` : ""}
      <button type="button" data-action="clear-pick" ${busy || waiting ? "disabled" : ""} title="Remove the pick">Clear</button>
    </div>
  </div>`;
}

// The Load saved dialog, mirroring the labelling page's: the
// shared saved selections, filtered server-side to ad-hoc
// (random) picks — album picks are not loadable in the sort step.
// Choosing a row closes the dialog and loads (and sorts) right
// away; the trash removes a stale save behind a confirmation.
const ICON_TRASH = '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="3 6 5 6 21 6"></polyline><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"></path><line x1="10" y1="11" x2="10" y2="17"></line><line x1="14" y1="11" x2="14" y2="17"></line></svg>';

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
  const saved = (state && state.saved) || [];
  let html = "";
  if (state && state.savedCorrupt) {
    html = `<p class="error-inline">The saved selections file is corrupt — the list is empty and saves are refused, so nothing is overwritten. Fix or delete <code>cache/saved-picker-sessions.json</code> to save again.</p>`;
  } else if (saved.length === 0) {
    html = `<p class="hint dialog-hint">No saved ad-hoc picks yet — Sort with Picker, then Save the pick to load it again later.</p>`;
  } else {
    html = `<ul class="saved-list">`;
    for (const sel of saved) {
      html += `<li class="saved-row" title="${esc(sel.name)}">
        <span class="saved-name">${esc(sel.name)}</span>
        <span class="saved-kind">Random</span>
        <span class="saved-meta">${sel.count} photo${sel.count === 1 ? "" : "s"} · ${esc(fmtSavedDate(sel.savedAt))}${sel.sessionExpired ? " · session expired" : ""}</span>
        <button type="button" data-action="saved-load" data-saved="${esc(sel.id)}" data-name="${esc(sel.name)}">Load</button>
        <button type="button" class="icon-only" data-action="saved-remove" data-saved="${esc(sel.id)}" data-name="${esc(sel.name)}" title="Remove" aria-label="Remove saved pick ${esc(sel.name)}">${ICON_TRASH}</button>
      </li>`;
    }
    html += "</ul>";
  }
  $("saved-dialog-list").innerHTML = html;
}

function openSavedDialog() {
  savedDialogError = "";
  renderSavedDialog(true);
  const dlg = $("saved-dialog");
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
}

// Overwrite prompt and delete confirmation share one small dialog,
// stacking above the Load saved dialog when opened from there.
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

function showSaveConfirmation(text) {
  saveConfirmation = text;
  clearTimeout(saveConfirmationTimer);
  saveConfirmationTimer = setTimeout(() => {
    saveConfirmation = "";
    document.querySelectorAll(".save-confirmation").forEach((el) => el.remove());
  }, 3500);
}

async function savePick(name, decision) {
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/picker/save", { name, decision: decision || "" });
    if (data.duplicate && !decision) {
      const existing = data.existing || {};
      openSavedActionDialog({
        type: "overwrite",
        name,
        title: "Saved pick already exists",
        message: `A saved pick named "${existing.name || name}" already exists (${existing.count || 0} photos, saved ${fmtSavedDate(existing.savedAt)}). Overwrite it with this pick, or add a new saved pick?`,
      });
      return;
    }
    if (!data.ok) {
      saveConfirmation = "";
      showError(data.error || "Could not save the pick.");
      return;
    }
    saveNameDraft = null;
    showSaveConfirmation(decision === "overwrite" ? "Saved! (overwrote the existing pick)" : "Saved!");
    showError("");
    await loadState();
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  } finally {
    busy = false;
    render();
  }
}

// Choosing a saved pick closes the dialog immediately; the load
// sorts the loose files with it, like a fresh pick completing.
async function loadSavedPick(savedId, savedName) {
  closeSavedDialog();
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/picker/load", { savedId });
    if (!data.ok) {
      showError(`Could not load "${savedName}": ${data.error || "the load failed."}`);
      await loadState();
      return;
    }
    showError("");
    state = data.state;
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  } finally {
    busy = false;
    render();
  }
}

async function removeSaved(savedId) {
  const data = await postJSON("/api/sort/saved/delete", { savedId });
  if (!data.ok) {
    savedDialogError = data.error || "Could not remove the saved pick.";
    renderSavedDialog();
    return;
  }
  savedDialogError = "";
  await loadState();
}

async function sortWithCurrentPick() {
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/picker/sort");
    if (!data.ok) {
      showError(data.error || "Sorting with the pick failed.");
      return;
    }
    showError("");
    state = data.state;
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  } finally {
    busy = false;
    render();
  }
}

async function clearPick() {
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/picker/clear");
    if (!data.ok) {
      showError(data.error || "Could not clear the pick.");
      return;
    }
    showError("");
    saveConfirmation = "";
    state = data.state;
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  } finally {
    busy = false;
    render();
  }
}


// Folder change from the sort tab body: same native dialog and
// paste-a-path fallback as the choice screen and the rail's Change
// folder link, driving the same server folder state (switching
// resets naming/sort/labelling; a running label run refuses).
// Success goes through the landing rule, like the choice screen:
// loose pictures land back here, otherwise naming.
function showFolderError(msg) {
  const el = $("folder-error");
  if (!el) return;
  el.hidden = !msg;
  el.textContent = msg || "";
}

function folderOpened(data) {
  if (!data.ok) {
    showFolderError(data.error || "Could not open that folder.");
    return;
  }
  if (data.cancelled) {
    showFolderError("");
    return;
  }
  window.location.href = "/";
}

async function chooseFolderHere() {
  const btn = $("folder-choose-btn");
  busy = true;
  render();
  if (btn) btn.textContent = "Waiting for the folder dialog…";
  try {
    folderOpened(await postJSON("/api/root/choose"));
  } catch (e) {
    showFolderError("Could not reach the server: " + e.message);
  } finally {
    busy = false;
    if (btn) btn.textContent = "Choose folder…";
    render();
  }
}

async function openFolderPathHere() {
  const input = $("folder-path-input");
  busy = true;
  render();
  try {
    folderOpened(await postJSON("/api/root", { path: input ? input.value : "" }));
  } catch (e) {
    showFolderError("Could not reach the server: " + e.message);
  } finally {
    busy = false;
    render();
  }
}


async function refresh() {
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/refresh");
    if (!data.ok) {
      showError(data.error || "Refresh failed.");
      return;
    }
    showError("");
    state = data.state;
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  } finally {
    busy = false;
    render();
  }
}

async function sortByDates() {
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/dates");
    if (!data.ok) {
      showError(data.error || "Sorting by dates failed.");
      return;
    }
    showError("");
    state = data.state;
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  } finally {
    busy = false;
    render();
  }
}

// The Picker tab is opened synchronously inside the click (a blank
// tab first, navigated once the session exists) so popup blockers
// don't eat it — the findmissing pattern.
async function sortWithPicker() {
  const tab = window.open("", "_blank");
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/picker/start");
    if (!data.ok) {
      if (tab) tab.close();
      showError(data.error || "Could not start a Picker session.");
      return;
    }
    showError("");
    if (tab) {
      tab.location.href = data.pickerUri;
    }
    await loadState();
    startPickPolling();
  } catch (e) {
    if (tab) tab.close();
    showError("Could not reach the server: " + e.message);
  } finally {
    busy = false;
    render();
  }
}

function startPickPolling() {
  if (pickPoller !== null) return;
  pickPoller = setInterval(async () => {
    try {
      const res = await fetch("/api/sort/picker/status");
      const data = await res.json();
      if (!data.ok) {
        stopPickPolling();
        showError(data.error || "The pick failed.");
        await loadState();
        return;
      }
      if (data.done) {
        stopPickPolling();
        await loadState();
      }
    } catch (e) {
      // A transient poll failure just waits for the next tick.
    }
  }, 3000);
}

function stopPickPolling() {
  if (pickPoller !== null) {
    clearInterval(pickPoller);
    pickPoller = null;
  }
}

document.addEventListener("click", (e) => {
  const btn = e.target.closest("button[data-action]");
  if (!btn || btn.disabled) return;
  const action = btn.dataset.action;
  if (action === "refresh") refresh();
  if (action === "sort-dates") sortByDates();
  if (action === "sort-picker") sortWithPicker();
  if (action === "sort-current-pick") sortWithCurrentPick();
  if (action === "clear-pick") clearPick();
  if (action === "save-pick") {
    const input = $("save-name");
    savePick(input ? input.value : "", "");
  }
  if (action === "open-saved-dialog") openSavedDialog();
  if (action === "close-saved-dialog") closeSavedDialog();
  if (action === "saved-load") loadSavedPick(btn.dataset.saved, btn.dataset.name);
  if (action === "saved-remove") {
    openSavedActionDialog({
      type: "delete",
      savedId: btn.dataset.saved,
      title: "Remove saved pick",
      message: `Remove the saved pick "${btn.dataset.name}"? This only removes the saved selection, not any photos.`,
    });
  }
  if (action === "saved-action-cancel") closeSavedActionDialog();
  if (action === "saved-action-overwrite" && pendingSavedAction) {
    const name = pendingSavedAction.name;
    closeSavedActionDialog();
    savePick(name, "overwrite");
  }
  if (action === "saved-action-add-new" && pendingSavedAction) {
    const name = pendingSavedAction.name;
    closeSavedActionDialog();
    savePick(name, "add-new");
  }
  if (action === "saved-action-delete" && pendingSavedAction) {
    const savedId = pendingSavedAction.savedId;
    closeSavedActionDialog();
    removeSaved(savedId);
  }
});

document.addEventListener("input", (e) => {
  if (e.target.id === "save-name") saveNameDraft = e.target.value;
});

document.addEventListener("keydown", (e) => {
  if (e.target.id === "save-name" && e.key === "Enter") {
    e.preventDefault();
    savePick(e.target.value, "");
  }
});

const folderChooseBtn = $("folder-choose-btn");
if (folderChooseBtn) folderChooseBtn.addEventListener("click", chooseFolderHere);
const folderPathBtn = $("folder-path-btn");
if (folderPathBtn) folderPathBtn.addEventListener("click", openFolderPathHere);
const folderPathInput = $("folder-path-input");
if (folderPathInput) {
  folderPathInput.addEventListener("keydown", (e) => {
    if (e.key === "Enter") openFolderPathHere();
  });
}

loadState().then(() => {
  if (state && (state.pickPhase === "waiting" || state.pickPhase === "fetching")) {
    startPickPolling();
  }
});
