// Folder choice: the browser cannot hand the server an absolute
// path (Chrome obfuscates it), so "Choose folder…" asks the server
// to open the native macOS dialog itself. Pasting a path is the
// fallback (and the only way off macOS). The last-used folder is
// offered for one-click reopening.

const $ = (id) => document.getElementById(id);
let lastFolder = "";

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

async function loadState() {
  try {
    const res = await fetch("/api/root");
    const data = await res.json();
    if (!data.ok) return;
    if (data.root) {
      const current = $("current");
      current.hidden = false;
      current.textContent = "Current folder: " + data.root;
    }
    lastFolder = data.lastFolder || "";
    if (lastFolder && lastFolder !== data.root) {
      const btn = $("last-btn");
      btn.hidden = false;
      btn.textContent = "Open last folder: " + lastFolder;
    }
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  }
}

function opened(data) {
  if (!data.ok) {
    showError(data.error || "Could not open that folder.");
    return;
  }
  if (data.cancelled) {
    showError("");
    return;
  }
  // The landing page routes into the flow: sort step if anything
  // is unsorted, otherwise straight to naming.
  window.location.href = "/";
}

async function choose() {
  const btn = $("choose-btn");
  btn.disabled = true;
  btn.textContent = "Waiting for the folder dialog…";
  try {
    opened(await postJSON("/api/root/choose"));
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  } finally {
    btn.disabled = false;
    btn.textContent = "Choose folder…";
  }
}

async function openPath(path) {
  try {
    opened(await postJSON("/api/root", { path }));
  } catch (e) {
    showError("Could not reach the server: " + e.message);
  }
}

$("choose-btn").addEventListener("click", choose);
$("last-btn").addEventListener("click", () => openPath(lastFolder));
$("path-btn").addEventListener("click", () => openPath($("path-input").value));
$("path-input").addEventListener("keydown", (e) => {
  if (e.key === "Enter") openPath($("path-input").value);
});

loadState();
