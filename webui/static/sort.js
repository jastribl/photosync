// Sort step: loose pictures at the top level of the folder, two
// ways to sort them into date folders (Picker pick, or each file's
// own date), the leftovers listed for manual sorting, and Refresh
// to re-scan after moving files by hand. Naming is gated: it
// unlocks only once no loose pictures remain (see gating.go), and
// the rail tab and Continue link track that live.

let state = null;
let pickPoller = null;
let busy = false; // a sort or pick-start is in flight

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
      <button type="button" data-action="refresh" ${busy ? "disabled" : ""}>↻ Refresh</button>
    </div>`;
  }
  main.innerHTML = html;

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
  if (btn.dataset.action === "refresh") refresh();
  if (btn.dataset.action === "sort-dates") sortByDates();
  if (btn.dataset.action === "sort-picker") sortWithPicker();
});

loadState().then(() => {
  if (state && (state.pickPhase === "waiting" || state.pickPhase === "fetching")) {
    startPickPolling();
  }
});
