// Sort step: loose pictures at the top level of the folder, three
// ways to sort them into date folders (Picker pick, each file's
// own date, or both dates with conflicts asking first), the
// leftovers listed for manual sorting, and Refresh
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
let renamingSavedId = null; // saved pick being renamed in the dialog
let renamingSavedDraft = null; // typed rename, kept across re-renders
let loadingSavedName = ""; // saved pick loading right now (spinner line)
let pickNextCheckAt = 0; // when the pick poll next checks (countdown)
let pickCountdownTimer = null;
let loadBothMode = false; // Load saved dialog: combined sort on load
let planChoices = {}; // combined plan: filename -> "file"|"google"|"skip"
let planChoicesVersion = -1; // planVersion the choices belong to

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
      <button type="button" data-action="sort-both" ${busy || waiting ? "disabled" : ""}>Sort with both dates</button>
      <button type="button" data-action="open-saved-dialog" ${busy || waiting ? "disabled" : ""}>Load saved</button>
      <button type="button" data-action="sort-dates" ${busy || waiting ? "disabled" : ""}>Sort by dates</button>
      <button type="button" data-action="refresh" ${busy ? "disabled" : ""}>↻ Refresh</button>
    </div>`;
    if (waiting) {
      html += state.pickPhase === "fetching"
        ? `<p class="pick-waiting"><span class="spinner" aria-hidden="true"></span>Your pick is ready — fetching…</p>`
        : `<p class="pick-waiting"><span class="spinner" aria-hidden="true"></span>Waiting for the pick… <span data-pick-countdown></span> <a href="${esc(state.pickerUri || "")}" target="_blank" rel="noopener">Open the Picker ↗</a></p>`;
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
  if (loadingSavedName) {
    html += `<p class="pick-waiting"><span class="spinner" aria-hidden="true"></span>Loading saved pick “${esc(loadingSavedName)}”…</p>`;
  }
  html += pickRowHTML(unsorted.length, waiting);
  html += planHTML(waiting);
  main.innerHTML = html;
  if (waiting && state.pickPhase === "waiting") showPickCountdown();
  renderSavedDialog();

  const last = $("sort-last");
  if (state.last && state.last.length > 0) {
    const method = state.lastMethod === "picker" ? "Picker sort"
      : state.lastMethod === "both" ? "Sort with both dates" : "Sort by dates";
    let rows = state.last.map((r) => {
      if (!r.moved) return `<li>${esc(r.name)} — left unsorted: ${esc(r.reason || "")}</li>`;
      let note = "";
      if (r.source === "both") note += " (both dates agreed)";
      if (r.source === "file") note += " (file date)";
      if (r.source === "google") note += " (Google date)";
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
  const draft = saveNameDraft !== null ? saveNameDraft : "";
  return `<div class="pick-row">
    <p class="pick-status">${status}</p>
    <div class="save-row">
      ${unsortedCount > 0 ? `<button type="button" data-action="sort-current-pick" ${busy || waiting ? "disabled" : ""}>Sort loose with this pick</button>
      <button type="button" data-action="sort-current-both" ${busy || waiting ? "disabled" : ""}>Sort loose with both dates</button>` : ""}
      <span>Save sort pick</span>
      <input type="text" id="save-name" class="save-name" placeholder="${esc(state.pickDefaultName || "Save as…")}" value="${esc(draft)}" aria-label="Save name for this pick" ${busy ? "disabled" : ""}>
      <button type="button" data-action="save-pick" ${busy ? "disabled" : ""}>Save</button>${saveConfirmation ? `<span class="save-confirmation" role="status">✓ ${esc(saveConfirmation)}</span>` : ""}
      <button type="button" data-action="clear-pick" ${busy || waiting ? "disabled" : ""} title="Remove the pick">Clear</button>
    </div>
  </div>`;
}

// The combined (both-dates) plan: computed before anything moves.
// Agreed files sort on Apply with no choice; conflicts and
// one-source files get a per-file choice (Google pre-selected for
// conflicts, the present source otherwise), bulk apply-to-all, and
// Skip. Choices live in the page, keyed to the plan version, so
// polls/re-renders keep them; a new plan resets them.
function planHTML(waiting) {
  const plan = state.plan || [];
  if (!plan.length) return "";
  if (planChoicesVersion !== state.planVersion) {
    planChoicesVersion = state.planVersion;
    planChoices = {};
    for (const e of plan) {
      if (e.status === "conflict" || e.status === "google-only") planChoices[e.name] = "google";
      if (e.status === "file-only") planChoices[e.name] = "file";
    }
  }
  const agreed = plan.filter((e) => e.status === "agree").length;
  const asking = plan.filter((e) => e.status === "conflict" || e.status === "file-only" || e.status === "google-only");
  const unsortable = plan.filter((e) => e.status === "unsortable");
  let html = `<div class="both-plan"><h2>Both dates: ${agreed} agree, ${asking.length} need${asking.length === 1 ? "s" : ""} a choice</h2>`;
  html += `<p class="hint">Nothing has moved yet. Files whose file and Google dates agree sort as-is; choose for the rest, then Apply.</p>`;
  if (asking.length) {
    html += `<div class="sort-actions">
      <button type="button" data-action="plan-all-google" ${busy ? "disabled" : ""}>Use Google date for all</button>
      <button type="button" data-action="plan-all-file" ${busy ? "disabled" : ""}>Use file date for all</button>
    </div>`;
  }
  html += asking.map((e) => {
    const choice = planChoices[e.name] || "skip";
    const radio = (value, label, date) => date
      ? `<label class="plan-choice"><input type="radio" name="plan-${esc(e.name)}" data-plan-name="${esc(e.name)}" value="${value}" ${choice === value ? "checked" : ""} ${busy ? "disabled" : ""}> ${label}: <code>${esc(date)}</code></label>`
      : `<span class="plan-choice plan-missing">${label}: —</span>`;
    return `<div class="plan-row">
      <img class="plan-thumb" src="/api/sort/thumb/${encodeURIComponent(e.name)}" alt="" loading="lazy">
      <div class="plan-main">
        <div class="plan-name">${esc(e.name)}${e.note ? ` <span class="stale">(${esc(e.note)})</span>` : ""}</div>
        <div class="plan-choices">
          ${radio("file", "File", e.fileDate)}
          ${radio("google", "Google", e.googleDate)}
          <label class="plan-choice"><input type="radio" name="plan-${esc(e.name)}" data-plan-name="${esc(e.name)}" value="skip" ${choice === "skip" ? "checked" : ""} ${busy ? "disabled" : ""}> Skip</label>
        </div>
      </div>
    </div>`;
  }).join("");
  if (unsortable.length) {
    html += `<ul class="result-list">` + unsortable.map((e) =>
      `<li>${esc(e.name)} — cannot sort: ${esc(e.reason || "")}</li>`).join("") + `</ul>`;
  }
  html += `<div class="sort-actions">
    <button type="button" class="primary" data-action="plan-apply" ${busy || waiting ? "disabled" : ""}>Apply</button>
    <button type="button" data-action="plan-cancel" ${busy ? "disabled" : ""}>Cancel plan</button>
  </div></div>`;
  return html;
}

async function applyPlan() {
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/both/apply", { choices: planChoices });
    if (!data.ok) {
      showError(data.error || "Applying the plan failed.");
      return;
    }
    showError("");
    planChoices = {};
    state = data.state;
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  } finally {
    busy = false;
    render();
  }
}

async function cancelPlan() {
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/both/cancel");
    if (!data.ok) {
      showError(data.error || "Cancelling the plan failed.");
      return;
    }
    showError("");
    planChoices = {};
    state = data.state;
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  } finally {
    busy = false;
    render();
  }
}

// The Load saved dialog: the shared saved selections, filtered
// server-side to ad-hoc (random) picks — album picks are not
// loadable in the sort step. Rows come from the shared
// PhotosyncSaved component (same markup/info as labelling; the
// diff tool's inline list reuses the same pieces). Choosing a row
// closes the dialog and loads (and sorts) right away; the pencil
// renames in place; the trash removes behind a confirmation.
function renderSavedDialog(force) {
  const dlg = $("saved-dialog");
  if (!dlg || (!force && !dlg.open)) return;
  const err = $("saved-dialog-error");
  err.hidden = !savedDialogError;
  err.textContent = savedDialogError;
  const saved = (state && state.saved) || [];
  let html = "";
  if (state && state.savedCorrupt) {
    html = window.PhotosyncSaved.corruptHTML;
  } else if (saved.length === 0) {
    html = `<p class="hint dialog-hint">No saved ad-hoc picks yet — Sort with Picker, then Save the pick to load it again later.</p>`;
  } else {
    html = `<ul class="saved-list">` + saved.map((sel) =>
      window.PhotosyncSaved.rowHTML(sel, {
        renaming: sel.id === renamingSavedId,
        renameDraft: renamingSavedDraft === null ? undefined : renamingSavedDraft,
      })).join("") + "</ul>";
  }
  $("saved-dialog-list").innerHTML =
    `<label class="saved-both"><input type="checkbox" id="saved-both-mode" ${loadBothMode ? "checked" : ""}> Sort with both dates (ask when file and Google dates disagree)</label>` + html;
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
  renamingSavedId = null;
  renamingSavedDraft = null;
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
        message: `A saved pick named "${existing.name || name}" already exists (${existing.count || 0} photos, saved ${window.PhotosyncSaved.fmtDate(existing.savedAt)}). Overwrite it with this pick, or add a new saved pick?`,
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
  loadingSavedName = savedName || "";
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/picker/load", { savedId, mode: loadBothMode ? "both" : "picker" });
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
    loadingSavedName = "";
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

async function renameSaved(savedId, name) {
  const data = await postJSON("/api/sort/saved/rename", { savedId, name });
  if (!data.ok) {
    savedDialogError = data.error || "Could not rename the saved pick.";
    renderSavedDialog();
    return;
  }
  savedDialogError = "";
  renamingSavedId = null;
  renamingSavedDraft = null;
  await loadState();
}

async function sortWithCurrentPick(mode) {
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/picker/sort", { mode: mode || "picker" });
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
// don't eat it — the albumdiff pattern.
async function sortWithPicker(mode) {
  const tab = window.open("", "_blank");
  busy = true;
  render();
  try {
    const data = await postJSON("/api/sort/picker/start", { mode: mode || "picker" });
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

// The waiting line's countdown to the next poll check, matching
// the album diff tool's: derived from the next check time so it
// runs 3, 2, 1, 0 in step with the poll.
function showPickCountdown() {
  const el = document.querySelector("[data-pick-countdown]");
  if (!el) return;
  const left = Math.max(0, Math.ceil((pickNextCheckAt - Date.now()) / 1000));
  el.textContent = `Next check in ${left}s…`;
}

function startPickPolling() {
  if (pickPoller !== null) return;
  pickNextCheckAt = Date.now() + 3000;
  showPickCountdown();
  pickCountdownTimer = setInterval(showPickCountdown, 1000);
  pickPoller = setInterval(async () => {
    pickNextCheckAt = Date.now() + 3000;
    showPickCountdown();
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
  if (pickCountdownTimer !== null) {
    clearInterval(pickCountdownTimer);
    pickCountdownTimer = null;
  }
}

document.addEventListener("click", (e) => {
  const btn = e.target.closest("button[data-action]");
  if (!btn || btn.disabled) return;
  const action = btn.dataset.action;
  if (action === "refresh") refresh();
  if (action === "sort-dates") sortByDates();
  if (action === "sort-picker") sortWithPicker("picker");
  if (action === "sort-both") sortWithPicker("both");
  if (action === "sort-current-pick") sortWithCurrentPick("picker");
  if (action === "sort-current-both") sortWithCurrentPick("both");
  if (action === "plan-apply") applyPlan();
  if (action === "plan-cancel") cancelPlan();
  if (action === "plan-all-google" || action === "plan-all-file") {
    const value = action === "plan-all-google" ? "google" : "file";
    for (const e of state.plan || []) {
      if (value === "google" && e.googleDate) planChoices[e.name] = "google";
      if (value === "file" && e.fileDate) planChoices[e.name] = "file";
    }
    render();
  }
  if (action === "clear-pick") clearPick();
  if (action === "save-pick") {
    const input = $("save-name");
    savePick(input ? input.value : "", "");
  }
  if (action === "open-saved-dialog") openSavedDialog();
  if (action === "close-saved-dialog") closeSavedDialog();
  if (action === "saved-load") loadSavedPick(btn.dataset.saved, btn.dataset.name);
  if (action === "saved-rename") {
    renamingSavedId = btn.dataset.saved;
    renamingSavedDraft = btn.dataset.name || "";
    renderSavedDialog();
    const input = document.querySelector("#saved-dialog .rename-input");
    if (input) { input.focus(); input.setSelectionRange(input.value.length, input.value.length); }
  }
  if (action === "rename-save") {
    const input = document.querySelector("#saved-dialog .rename-input");
    renameSaved(btn.dataset.saved, input ? input.value : "");
  }
  if (action === "rename-cancel") {
    renamingSavedId = null;
    renamingSavedDraft = null;
    renderSavedDialog();
  }
  if (action === "saved-remove") {
    openSavedActionDialog({
      type: "delete",
      savedId: btn.dataset.saved,
      title: "Delete saved pick?",
      message: `Delete the saved pick "${btn.dataset.name}"? This cannot be undone.`,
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

document.addEventListener("change", (e) => {
  if (e.target.id === "saved-both-mode") loadBothMode = e.target.checked;
  if (e.target.dataset && e.target.dataset.planName) {
    planChoices[e.target.dataset.planName] = e.target.value;
  }
});

document.addEventListener("input", (e) => {
  if (e.target.id === "save-name") saveNameDraft = e.target.value;
  if (e.target.classList && e.target.classList.contains("rename-input")) renamingSavedDraft = e.target.value;
});

document.addEventListener("keydown", (e) => {
  if (e.target.id === "save-name" && e.key === "Enter") {
    e.preventDefault();
    savePick(e.target.value, "");
  }
  if (e.target.classList && e.target.classList.contains("rename-input")) {
    if (e.key === "Enter") {
      e.preventDefault();
      renameSaved(renamingSavedId, e.target.value);
    } else if (e.key === "Escape") {
      renamingSavedId = null;
      renamingSavedDraft = null;
      renderSavedDialog();
    }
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
