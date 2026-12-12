// Create album tool: shows the ten stock slots
// (NewScriptAlbum1–10), which are present and which are missing,
// and creates exactly the missing ones. State comes from the
// shared album cache (served immediately, refreshed from the API
// in the background — the page polls while a refresh is in
// flight, like the labelling page). Relative paths throughout, so
// the page works standalone and mounted under /createalbum/.
"use strict";

const $ = (id) => document.getElementById(id);

let state = null;
let creating = false;
let pollTimer = null;

function esc(s) {
  return String(s ?? "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

async function fetchJSON(url, options) {
  const res = await fetch(url, options);
  return res.json();
}

function showError(message) {
  const el = $("error");
  el.textContent = message || "";
  el.hidden = !message;
}

// One slot row: the stock title, then present (with each holding
// album's photo count, duplicates included) or missing. A present
// album with photos is called out — stock is supposed to be
// empty, so photos mean it was used without being renamed. The
// hidden badge says whether labelling is keeping it out of the
// list.
function slotRow(slot) {
  if (!slot.present) {
    return `<li class="slot missing">
      <span class="slot-title">${esc(slot.title)}</span>
      <span class="slot-state missing-state">Missing</span>
    </li>`;
  }
  const albums = (slot.albums || []).map((a) => {
    const count = Number(a.mediaItemsCount || 0);
    const countText = count === 0
      ? "empty"
      : `${count} photo${count === 1 ? "" : "s"} — not empty`;
    const hidden = a.hidden
      ? `<span class="badge">hidden</span>`
      : `<span class="badge badge-shown">shown in labelling</span>`;
    return `<span class="slot-album ${count > 0 ? "not-empty" : ""}">${esc(countText)} ${hidden}</span>`;
  }).join("");
  const duplicate = (slot.albums || []).length > 1
    ? `<span class="slot-state duplicate-state">Duplicate — ${slot.albums.length} albums with this title</span>`
    : "";
  return `<li class="slot present">
    <span class="slot-title">${esc(slot.title)}</span>
    <span class="slot-albums">${albums}</span>
    ${duplicate}
  </li>`;
}

function render() {
  if (!state) return;
  $("summary").textContent = `${state.ready} of ${state.total} ready`;
  $("refreshing").hidden = !state.refreshing;
  $("refresh").disabled = !!state.refreshing || creating;
  const warning = $("warning");
  warning.textContent = state.warning || "";
  warning.hidden = !state.warning;
  $("slots").innerHTML = (state.slots || []).map(slotRow).join("");
  const missing = state.missing || [];
  const button = $("create-missing");
  button.hidden = missing.length === 0;
  button.disabled = creating;
  button.textContent = `Create missing albums (${missing.length})`;
  $("all-ready").hidden = missing.length !== 0;
  $("creating").hidden = !creating;
}

// Poll while a background refresh is in flight so the refreshed
// list appears on its own; stop once it lands.
function schedulePoll() {
  if (pollTimer) {
    clearTimeout(pollTimer);
    pollTimer = null;
  }
  if (state && state.refreshing) {
    pollTimer = setTimeout(loadState, 1500);
  }
}

async function loadState() {
  try {
    const data = await fetchJSON("api/state");
    if (!data.ok) {
      showError(data.error || "Could not load the album list.");
      $("summary").textContent = "Albums unavailable";
      return;
    }
    showError("");
    state = data.state;
    render();
    schedulePoll();
  } catch (err) {
    showError(`Could not reach the server: ${err.message}`);
  }
}

async function refresh() {
  try {
    const data = await fetchJSON("api/refresh", { method: "POST" });
    if (!data.ok) {
      showError(data.error || "Could not refresh the album list.");
      return;
    }
    showError("");
    state = data.state;
    render();
    schedulePoll();
  } catch (err) {
    showError(`Could not reach the server: ${err.message}`);
  }
}

// The create run's report: what was created, what failed (with
// the error), and any auto-hide warning. Kept on the page until
// the next run so a partial failure is not lost to a re-render.
function renderResult(data) {
  const parts = [];
  if (data.created && data.created.length) {
    parts.push(`<p class="result-ok">✓ Created ${data.created.map((c) => esc(c.title)).join(", ")}.</p>`);
  }
  for (const f of data.failed || []) {
    parts.push(`<p class="hint error">Could not create ${esc(f.title)}: ${esc(f.error)}</p>`);
  }
  if (data.warning) {
    parts.push(`<p class="hint error">${esc(data.warning)}</p>`);
  }
  if (!parts.length) {
    parts.push(`<p class="result-ok">Nothing was missing.</p>`);
  }
  $("result").innerHTML = parts.join("");
}

async function createMissing() {
  if (creating) return;
  creating = true;
  showError("");
  render();
  try {
    const data = await fetchJSON("api/create-missing", { method: "POST" });
    if (data.state) state = data.state;
    if (!data.ok) {
      showError(data.error || "Could not create the missing albums.");
    } else {
      renderResult(data);
    }
  } catch (err) {
    showError(`Could not reach the server: ${err.message}`);
  } finally {
    creating = false;
    render();
    schedulePoll();
  }
}

$("refresh").addEventListener("click", refresh);
$("create-missing").addEventListener("click", createMissing);
loadState();
