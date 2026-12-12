// Label albums: pick each album's photos in the Picker (that pick is
// the album's known contents), choose which folders to label into
// each album, see the plan, and apply the labels.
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
let runPoller = null;
let runView = null;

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
  renderSaved();
  renderMatrix();
  renderPlans();
  renderRun();
}

function selectedAlbums() {
  return (state.albums || []).filter((a) => a.selected);
}

function renderHiddenAlbums(hidden, open) {
  if (!hidden.length) return "";
  let html = `<details class="hidden-albums" ${open ? "open" : ""}>
    <summary>Hidden albums (${hidden.length})</summary>
    <p class="hint">Hidden albums stay out of the list, the matrix, and the plan. Unhiding brings one back with its remembered folder choices.</p>
    <ul class="hidden-list">`;
  for (const a of hidden) {
    html += `<li class="hidden-row" data-album="${esc(a.id)}">
      <span class="hidden-title">${esc(a.title)}</span>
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
  if (albums.length === 0) {
    const hint = hidden.length
      ? "Every album is hidden. Unhide one below to label it."
      : state.albumsRefreshing
        ? "Loading albums…"
        : "No albums yet — create one with <code>createalbum</code>, then press Refresh.";
    el.innerHTML = `<h2>Albums</h2>${warning}${notice}<p class="hint">${hint}</p>
      <button type="button" data-action="refresh-albums" ${state.albumsRefreshing ? "disabled" : ""}>↻ Refresh albums</button>${refreshing}
      ${renderHiddenAlbums(hidden, hiddenOpen)}`;
    return;
  }
  let html = `<h2>Albums</h2>${warning}${notice}<p class="hint">Tick an album to label it. Pick its photos in the Picker — the pick is what the plan is built from. Hide keeps an album out of this list until you unhide it.</p>
    <button type="button" data-action="refresh-albums" ${state.albumsRefreshing ? "disabled" : ""}>↻ Refresh albums</button>${refreshing}<ul class="album-list">`;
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
    html += `<li class="album" data-album="${esc(a.id)}">
      <label class="album-select"><input type="checkbox" data-action="select-album" ${a.selected ? "checked" : ""}> <span class="album-title">${esc(a.title)}</span></label>
      <div class="album-status">${status}</div>
      <div class="album-actions">
        <button type="button" data-action="pick-album" ${picking ? "disabled" : ""}>${a.pickedCount ? "Re-pick the album" : "Pick the album"}</button>
        ${a.pickedCount ? `<button type="button" data-action="add-album" ${picking ? "disabled" : ""}>Add more</button>` : ""}
        ${a.pickedCount ? `<input type="text" class="save-name" placeholder="Save as…" value="${esc(a.title)}" aria-label="Save name for ${esc(a.title)}">
        <button type="button" data-action="save-pick">Save</button>` : ""}
        ${state.saved && state.saved.length ? `<select class="load-saved" aria-label="Saved selection to load for ${esc(a.title)}">
          <option value="">Load a saved pick…</option>
          ${state.saved.map((s) => `<option value="${esc(s.id)}">${esc(s.name)} (${s.count})</option>`).join("")}
        </select>
        <button type="button" data-action="load-pick">Load</button>` : ""}
        <button type="button" class="hide-album" data-action="hide-album" title="Keep ${esc(a.title)} out of this list until you unhide it">Hide</button>
      </div>
    </li>`;
  }
  html += `</ul>${renderHiddenAlbums(hidden, hiddenOpen)}`;
  el.innerHTML = html;
}

function renderSaved() {
  const el = $("saved");
  const saved = state.saved || [];
  if (saved.length === 0) {
    el.innerHTML = "";
    return;
  }
  let html = `<h2>Saved picks</h2>`;
  if (state.savedCorrupt) {
    html += `<p class="error-inline">The saved selections file is corrupt — the list is empty and saves are refused, so nothing is overwritten. Fix or delete <code>cache/saved-picker-sessions.json</code> to save again.</p>`;
  }
  html += `<ul class="saved-list">`;
  for (const s of saved) {
    html += `<li class="saved-row" title="${esc(s.name)}">
      <span class="saved-name">${esc(s.name)}</span>
      <span class="saved-meta">${s.count} photo${s.count === 1 ? "" : "s"} · ${esc(s.createdAt || "")}${s.expired ? " · session expired" : ""}</span>
    </li>`;
  }
  html += "</ul>";
  el.innerHTML = html;
}

function renderMatrix() {
  const el = $("matrix");
  const albums = selectedAlbums();
  const folders = state.folders || [];
  if (albums.length === 0) {
    const hint = (state.hiddenAlbums || []).length && !(state.albums || []).length
      ? "Every album is hidden — unhide one above to choose which folders to label into it."
      : "Tick an album above to choose which folders to label into it.";
    el.innerHTML = `<h2>Folders by album</h2><p class="hint">${hint}</p>`;
    return;
  }
  if (folders.length === 0) {
    el.innerHTML = `<h2>Folders by album</h2><p class="hint">No date folders in this root dir yet.</p>`;
    return;
  }
  let html = `<h2>Folders by album</h2><p class="hint">Checked means the folder gets a label in that album. Your choices are remembered for this root dir and album, so they come back as you left them.</p>
    <div class="matrix-wrap"><table class="matrix"><thead><tr><th>Folder</th>`;
  for (const a of albums) {
    const allChecked = folders.every((f) => state.checked[a.id] && state.checked[a.id][f.id]);
    html += `<th><label class="matrix-col"><input type="checkbox" data-action="toggle-column" data-album="${esc(a.id)}" ${allChecked ? "checked" : ""}> ${esc(a.title)}</label></th>`;
  }
  html += "</tr></thead><tbody>";
  for (const f of folders) {
    html += `<tr><td class="folder-name">${esc(f.name)}</td>`;
    for (const a of albums) {
      const checked = state.checked[a.id] && state.checked[a.id][f.id];
      html += `<td><input type="checkbox" data-action="toggle-cell" data-album="${esc(a.id)}" data-folder="${esc(f.id)}" ${checked ? "checked" : ""} aria-label="Label ${esc(f.name)} into ${esc(a.title)}"></td>`;
    }
    html += "</tr>";
  }
  html += "</tbody></table></div>";
  el.innerHTML = html;
}

function renderPlans() {
  const el = $("plans");
  const albums = selectedAlbums();
  if (albums.length === 0) {
    el.innerHTML = "";
    return;
  }
  let html = `<h2>Label plans</h2>`;
  for (const a of albums) {
    const items = plans[a.id];
    html += `<div class="plan" data-album="${esc(a.id)}"><h3>${esc(a.title)}</h3>`;
    if (!a.pickedCount) {
      html += `<p class="hint">Pick this album's photos first — the plan is built from the pick.</p>`;
    } else if (items === null || items === undefined) {
      html += `<p class="hint">Loading the plan…</p>`;
    } else if (items.length === 0) {
      html += `<p class="hint">Nothing to label: no checked folder has photos in this album.</p>`;
    } else {
      const addable = items.filter((i) => !i.skipped);
      html += `<ul class="plan-list">`;
      for (const item of items) {
        if (item.skipped) {
          html += `<li class="plan-skipped"><span class="plan-text">${esc(item.text)}</span> <span class="plan-note">skipped — ${esc(item.skipReason)}</span></li>`;
        } else if (item.front) {
          html += `<li><span class="plan-text">${esc(item.text)}</span> <span class="plan-note">at the front of the album</span></li>`;
        } else {
          html += `<li><span class="plan-text">${esc(item.text)}</span> <span class="plan-note">after ${esc(item.anchor)}${item.fallbacks ? ` (${item.fallbacks} fallback${item.fallbacks === 1 ? "" : "s"} if that photo is missing)` : ""}</span></li>`;
        }
      }
      html += `</ul>`;
      if (addable.length) {
        html += `<button type="button" data-action="run-album" ${runView && runView.running ? "disabled" : ""}>Label ${addable.length} folder${addable.length === 1 ? "" : "s"} into ${esc(a.title)}</button>`;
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
  for (const a of selectedAlbums()) {
    if (!a.pickedCount) continue;
    // The plan depends on the pick and the matrix: refetch when
    // either changed since the last fetch.
    const key = `${a.pickedCount}|${JSON.stringify(state.checked[a.id] || {})}`;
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
  // Drop plans for albums no longer selected.
  for (const id of Object.keys(plans)) {
    if (!selectedAlbums().some((a) => a.id === id)) {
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
  if (!albumId) return;

  if (action === "select-album") {
    // The checkbox already toggled; read its new state.
    await postJSON(`/api/label/albums/${encodeURIComponent(albumId)}/select`, { selected: target.checked });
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
    const data = await postJSON(`/api/label/albums/${encodeURIComponent(albumId)}/pick/save`, { name: nameInput ? nameInput.value.trim() : "" });
    if (!data.ok) showError(data.error || "Could not save the pick.");
    await loadState();
    return;
  }
  if (action === "load-pick") {
    const select = albumEl.querySelector(".load-saved");
    if (!select || !select.value) {
      showError("Pick a saved selection to load.");
      return;
    }
    const data = await postJSON(`/api/label/albums/${encodeURIComponent(albumId)}/pick/load`, { savedId: select.value });
    if (!data.ok) showError(data.error || "Could not load the saved pick.");
    await loadState();
    return;
  }
  if (action === "run-album") {
    const data = await postJSON(`/api/label/run/${encodeURIComponent(albumId)}`);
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

document.addEventListener("change", async (e) => {
  const target = e.target.closest("[data-action]");
  if (!target) return;
  const action = target.dataset.action;
  const albumId = target.dataset.album;
  if (!albumId) return;

  if (action === "toggle-cell") {
    await postJSON("/api/label/matrix", {
      albumId,
      folderIds: [target.dataset.folder],
      checked: target.checked,
    });
    await loadState();
    return;
  }
  if (action === "toggle-column") {
    const folderIds = (state.folders || []).map((f) => f.id);
    await postJSON("/api/label/matrix", { albumId, folderIds, checked: target.checked });
    await loadState();
    return;
  }
});

loadState();
setInterval(loadState, 3000);
