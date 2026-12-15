// Manage Albums: creates a named album, shows the six stock
// slots (NewScriptAlbum1–6) present or missing and creates
// exactly the missing ones, and lists every cached album. State comes from the
// shared album cache (served immediately, refreshed from the API
// in the background — the page polls while a refresh is in
// flight, like the labelling page). Relative paths throughout, so
// the page works standalone and mounted under /managealbums/.
"use strict";

const $ = (id) => document.getElementById(id);

let state = null;
// The two create operations share the server's create mutex, so
// controls disable while either runs — but each section shows
// only its own spinner: named creation in the named-create form,
// create-missing in the stock section.
let creatingNamed = false;
let creatingMissing = false;
let pollTimer = null;
// Album filter (shared component): frontend-only, applies to
// the all-albums list; the stock section stays visible. The bar
// lives outside the re-rendered lists, so typing survives polls.
const albumFilter = window.PhotosyncAlbumFilter.create(
  document.querySelector("[data-album-filter]"),
  { onChange: () => render() });

function anyCreating() {
  return creatingNamed || creatingMissing;
}

function esc(s) {
  return String(s ?? "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

async function fetchJSON(url, options) {
  const res = await fetch(url, options);
  const data = await res.json();
  // Create/refresh actions consume Library quota; update the
  // header bars immediately (no quota poll anymore).
  if (options && options.method === "POST" && window.photosyncRefreshQuotas) {
    window.photosyncRefreshQuotas();
  }
  return data;
}

function showError(message) {
  const el = $("error");
  el.textContent = message || "";
  el.hidden = !message;
}

// The album's Google Photos page: the API's productUrl from the
// album cache when a refresh has filled it in, else the /lr/album/
// form, which redirects to the canonical page. Same as labelling.
function albumPhotosURL(a) {
  return a.productUrl || `https://photos.google.com/lr/album/${encodeURIComponent(a.id)}`;
}

function openAlbumLink(a) {
  return `<a class="album-open-link" href="${esc(albumPhotosURL(a))}" target="_blank" rel="noopener">Open in Google Photos ↗</a>`;
}

// Hide/Unhide toggle, consistent with labelling's Hide control:
// writes the same ID+title hidden state in the shared album
// cache, so labelling reflects it immediately.
function hideToggleButton(a, title) {
  return a.hidden
    ? `<button type="button" data-action="toggle-hidden" data-id="${esc(a.id)}" data-hidden="false" title="Show ${esc(title)} on the Label step again">Unhide</button>`
    : `<button type="button" data-action="toggle-hidden" data-id="${esc(a.id)}" data-hidden="true" title="Keep ${esc(title)} out of the Label step list until you unhide it">Hide</button>`;
}

// One slot row: the stock title, then present (with each holding
// album's photo count, duplicates included, and a right-aligned
// link to open it in Google Photos) or missing (no link — there
// is no album to open). A present album with photos is called
// out — stock is supposed to be empty, so photos mean it was
// used without being renamed. The hidden badge says whether
// labelling is keeping it out of the list.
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
    return `<span class="slot-album ${count > 0 ? "not-empty" : ""}">${esc(countText)} ${hidden} ${openAlbumLink(a)} ${hideToggleButton(a, slot.title)}</span>`;
  }).join("");
  const duplicate = (slot.albums || []).length > 1
    ? `<span class="slot-state duplicate-state">Duplicate — ${slot.albums.length} albums with this title</span>`
    : "";
  return `<li class="slot present">
    <span class="slot-title">${esc(slot.title)}</span>
    ${duplicate}
    <span class="slot-albums">${albums}</span>
  </li>`;
}

// One row of the all-albums list: title, photo count, hidden
// badge when hidden, and the right-aligned Google Photos link.
// Cache (API) order is preserved, like labelling.
function albumRow(a) {
  const count = Number(a.mediaItemsCount || 0);
  const countText = count === 0 ? "empty" : `${count} photo${count === 1 ? "" : "s"}`;
  const hidden = a.hidden ? `<span class="badge">hidden</span>` : "";
  return `<li class="slot">
    <span class="album-title">${esc(a.title)}</span>
    <span class="album-meta"><span class="slot-album">${esc(countText)} ${hidden}</span> ${openAlbumLink(a)} ${hideToggleButton(a, a.title)}</span>
  </li>`;
}

function render() {
  if (!state) return;
  // Low stock flags the heading itself (⚠ + warn color), the
  // same threshold as the rail badge — state.low is the
  // server's StockLow verdict.
  const summary = $("summary");
  summary.textContent = `${state.low ? "⚠ " : ""}${state.ready} of ${state.total} ready`;
  summary.classList.toggle("stock-low", !!state.low);
  $("refreshing").hidden = !state.refreshing;
  $("refresh").disabled = !!state.refreshing || anyCreating();
  $("create-named").disabled = anyCreating();
  $("named-title").disabled = anyCreating();
  $("creating-named").hidden = !creatingNamed;
  const warning = $("warning");
  warning.textContent = state.warning || "";
  warning.hidden = !state.warning;
  $("slots").innerHTML = (state.slots || []).map(slotRow).join("");
  const albums = state.albums || [];
  const shown = window.PhotosyncAlbumFilter.filter(albums, albumFilter.query());
  albumFilter.setCounts(shown.length, albums.length);
  $("all-albums-heading").textContent = `All albums (${albums.length})`;
  $("all-albums").innerHTML = shown.map(albumRow).join("");
  const empty = $("all-albums-empty");
  empty.hidden = shown.length !== 0;
  empty.textContent = albums.length === 0
    ? (state.refreshing
      ? "Loading albums…"
      : "No albums in the cache yet — press Refresh.")
    : `No albums match “${albumFilter.query().trim()}”.`;
  const missing = state.missing || [];
  const button = $("create-missing");
  button.hidden = missing.length === 0;
  button.disabled = anyCreating();
  button.textContent = `Create missing albums (${missing.length})`;
  $("all-ready").hidden = missing.length !== 0;
  $("creating").hidden = !creatingMissing;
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
    const wasRefreshing = !!(state && state.refreshing);
    state = data.state;
    if (wasRefreshing && !state.refreshing && window.photosyncRefreshQuotas) {
      // Background album refresh landed (Library quota + stock).
      window.photosyncRefreshQuotas();
    }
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
    parts.push(`<p class="error-inline">Could not create ${esc(f.title)}: ${esc(f.error)}</p>`);
  }
  if (data.warning) {
    parts.push(`<p class="error-inline">${esc(data.warning)}</p>`);
  }
  if (!parts.length) {
    parts.push(`<p class="result-ok">Nothing was missing.</p>`);
  }
  $("result").innerHTML = parts.join("");
}

async function createMissing() {
  if (anyCreating()) return;
  creatingMissing = true;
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
    creatingMissing = false;
    render();
    schedulePoll();
  }
}

// Create one album with a specific name. Empty is refused
// inline with no API call. A duplicate title comes back flagged
// from the server (nothing created yet) and is confirmed here
// before resending — cancel makes no second call. Success
// clears the input and links to the new album; failure keeps
// the input so the name is not lost.
async function createNamed(event) {
  event.preventDefault();
  if (anyCreating()) return;
  const input = $("named-title");
  const title = input.value.trim();
  const result = $("named-result");
  if (!title) {
    result.innerHTML = `<p class="error-inline">Enter an album name first.</p>`;
    input.focus();
    return;
  }
  creatingNamed = true;
  showError("");
  render();
  try {
    let data = await fetchJSON("api/create", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ title }),
    });
    if (data.state) state = data.state;
    if (!data.ok && data.duplicate) {
      const again = window.confirm(
        `An album named "${title}" already exists. Create another with the same name?`);
      if (!again) {
        result.innerHTML = `<p class="hint">Not created — an album named ${esc(title)} already exists.</p>`;
        return;
      }
      data = await fetchJSON("api/create", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ title, confirmDuplicate: true }),
      });
      if (data.state) state = data.state;
    }
    if (!data.ok) {
      result.innerHTML = `<p class="error-inline">${esc(data.error || "Could not create the album.")}</p>`;
    } else {
      input.value = "";
      const link = openAlbumLink(data.created);
      const warning = data.warning ? `<p class="error-inline">${esc(data.warning)}</p>` : "";
      result.innerHTML = `<p class="result-ok">✓ Created ${esc(data.created.title)}. ${link}</p>${warning}`;
    }
  } catch (err) {
    result.innerHTML = `<p class="error-inline">Could not reach the server: ${esc(err.message)}</p>`;
  } finally {
    creatingNamed = false;
    render();
    schedulePoll();
  }
}

// Hide/Unhide toggle (stock rows and all-albums rows alike):
// the server writes the shared cache and returns fresh state,
// so badges here and labelling's list agree.
async function toggleHidden(button) {
  button.disabled = true;
  try {
    const data = await fetchJSON(`api/albums/${encodeURIComponent(button.dataset.id)}/hidden`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ hidden: button.dataset.hidden === "true" }),
    });
    if (data.state) state = data.state;
    if (!data.ok) {
      showError(data.error || "Could not change the hidden albums.");
    } else {
      showError("");
    }
    render();
  } catch (err) {
    showError(`Could not reach the server: ${err.message}`);
    button.disabled = false;
  }
}

document.addEventListener("click", (event) => {
  const button = event.target.closest('[data-action="toggle-hidden"]');
  if (button) toggleHidden(button);
});
$("refresh").addEventListener("click", refresh);
$("create-missing").addEventListener("click", createMissing);
$("create-named-form").addEventListener("submit", createNamed);
// Load instantly from the cache, then refresh from the API in
// the background on every page load; the poll picks the
// refreshed list (stock slots and all albums) up when it lands.
loadState().then(() => { if (state) refresh(); });
