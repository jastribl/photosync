// Findmissing web UI: two Picker steps, then the diff. The page polls
// the server, which polls the Picker sessions; the diff itself is
// computed server-side and comes back with /api/state.

let state = null;
let pollTimer = null;
let countdownTimer = null;
let countdownLeft = 0;

const $ = (id) => document.getElementById(id);
const POLL_MS = 3000;

// startPolling runs pollFn now and every POLL_MS, showing a countdown
// to the next check so the wait is visible instead of silent. pollFn
// returns true when the wait is over, false to keep waiting, or an
// error string to show and stop.
function startPolling(pollFn, statusEl, waitingText) {
  stopPolling();
  countdownLeft = POLL_MS / 1000;
  const showCountdown = () => {
    statusEl.textContent = `${waitingText} Next check in ${countdownLeft}s…`;
  };
  showCountdown();
  const run = async () => {
    countdownLeft = POLL_MS / 1000;
    const result = await pollFn();
    if (result === true) {
      stopPolling();
    } else if (typeof result === 'string') {
      stopPolling();
      statusEl.textContent = result;
    } else {
      showCountdown();
    }
  };
  countdownTimer = setInterval(() => {
    if (countdownLeft > 1) countdownLeft -= 1;
    showCountdown();
  }, 1000);
  pollTimer = setInterval(run, POLL_MS);
  run();
}

function stopPolling() {
  if (pollTimer) { clearInterval(pollTimer); pollTimer = null; }
  if (countdownTimer) { clearInterval(countdownTimer); countdownTimer = null; }
}

async function loadState() {
  const res = await fetch('/api/state');
  state = await res.json();
  render();
}

function setInputValue(el, value) {
  // Never overwrite a field while the user is typing in it.
  if (document.activeElement !== el) el.value = value;
}

function render() {
  // Step 1 is always visible; step 2 appears once the album is picked;
  // the results appear once the pictures are finished.
  $('step-pictures').hidden = state.step === 'album';
  $('results').hidden = state.step !== 'done';

  if (state.albumDone) {
    $('album-status').textContent = `Album picked: ${state.albumCount} photo${state.albumCount === 1 ? '' : 's'}.`;
  }
  $('album-picker').hidden = !state.albumPicker || state.albumDone;
  if (state.albumPicker) $('album-link').href = state.albumPicker;
  if (state.albumDone) setInputValue($('album-name'), state.albumName || '');

  // The pictures step has three states: nothing picked yet (start
  // button), a pick in progress (polling owns the status line), and a
  // pick finished (add more, or show the diff).
  $('pictures-start').hidden = state.picturesPickDone || state.picturesCount > 0;
  $('pictures-start').disabled = !!state.picturesPicker && !state.picturesPickDone;
  $('pictures-picker').hidden = !state.picturesPicker || state.picturesPickDone;
  if (state.picturesPicker) $('pictures-link').href = state.picturesPicker;
  $('pictures-more').hidden = !state.picturesPickDone || state.step === 'done';
  if (state.picturesPickDone && state.step === 'pictures') {
    $('pictures-status').textContent =
      `${state.picturesCount} photo${state.picturesCount === 1 ? '' : 's'} picked so far — add more, or show the diff.`;
  }
  if (state.step === 'done') {
    $('pictures-status').textContent = `Pictures picked: ${state.picturesCount} photo${state.picturesCount === 1 ? '' : 's'}.`;
  }

  if (state.step === 'done') {
    $('results-album').textContent = state.albumName || 'the album';
    let summary = `${state.albumCount} in the album · ${state.picturesCount} compared`;
    if (state.excludedCount > 0) summary += ` (${state.excludedCount} excluded)`;
    summary += ` · ${state.present.length} already in it · ${state.missing.length} missing.`;
    $('summary').textContent = summary;
    if (!state.albumRefreshing) {
      $('refresh-status').textContent = `Album: ${state.albumCount} photo${state.albumCount === 1 ? '' : 's'}.`;
      $('refresh-album').disabled = false;
      $('refresh-picker').hidden = true;
    }
    setInputValue($('exclude-from'), state.excludeFrom || '');
    setInputValue($('exclude-to'), state.excludeTo || '');
    $('excluded-note').textContent = state.excludedCount > 0
      ? `${state.excludedCount} picture${state.excludedCount === 1 ? '' : 's'} excluded from the comparison.`
      : '';
    renderList($('missing'), state.missing, 'Nothing is missing — everything you picked is already in the album.');
    $('present-summary').textContent = `Already in the album (${state.present.length})`;
    renderList($('present'), state.present, '');
  }
}

function renderList(el, items, emptyText) {
  el.innerHTML = '';
  if (items.length === 0) {
    if (emptyText) el.innerHTML = `<p class="hint">${emptyText}</p>`;
    return;
  }
  for (const item of items) {
    const row = document.createElement('div');
    row.className = 'row';
    const thumb = document.createElement('div');
    thumb.className = 'thumb';
    if (item.isVideo) {
      thumb.textContent = '▶ Video';
    } else if (item.thumb) {
      const img = document.createElement('img');
      img.src = item.thumb;
      img.alt = '';
      img.loading = 'lazy';
      img.onerror = () => img.remove();
      thumb.appendChild(img);
    }
    const meta = document.createElement('div');
    meta.className = 'meta';
    const name = document.createElement('div');
    name.className = 'filename';
    name.textContent = item.filename;
    const taken = document.createElement('div');
    taken.className = 'taken';
    taken.textContent = item.taken ? item.taken.slice(0, 10) : '';
    meta.appendChild(name);
    meta.appendChild(taken);
    row.appendChild(thumb);
    row.appendChild(meta);
    el.appendChild(row);
  }
}

async function startAlbum() {
  const name = $('album-name').value.trim();
  $('album-start').disabled = true;
  const res = await fetch('/api/album/start', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name }),
  });
  $('album-start').disabled = false;
  if (!res.ok) {
    $('album-status').textContent = 'Could not start the Picker: ' + (await res.text());
    return;
  }
  const data = await res.json();
  $('album-link').href = data.pickerUri;
  $('album-picker').hidden = false;
  startPolling(pollAlbum, $('album-status'), 'Picker open — search for the album, select its photos, then tap Done.');
}

async function pollAlbum() {
  const res = await fetch('/api/album/status');
  if (!res.ok) return 'Could not check the Picker session: ' + (await res.text()) + ' Try picking the album again.';
  const data = await res.json();
  if (data.done) {
    loadState();
    return true;
  }
  return false;
}

async function startPictures() {
  $('pictures-start').disabled = true;
  $('pictures-add').disabled = true;
  const res = await fetch('/api/pictures/start', { method: 'POST' });
  $('pictures-start').disabled = false;
  $('pictures-add').disabled = false;
  if (!res.ok) {
    $('pictures-status').textContent = 'Could not start the Picker: ' + (await res.text());
    return;
  }
  const data = await res.json();
  $('pictures-link').href = data.pickerUri;
  $('pictures-picker').hidden = false;
  $('pictures-more').hidden = true;
  startPolling(pollPictures, $('pictures-status'), 'Picker open — select the pictures to compare, then tap Done.');
}

async function pollPictures() {
  const res = await fetch('/api/pictures/status');
  if (!res.ok) return 'Could not check the Picker session: ' + (await res.text()) + ' Try picking the pictures again.';
  const data = await res.json();
  if (data.done) {
    loadState();
    return true;
  }
  return false;
}

async function finishPictures() {
  await fetch('/api/pictures/finish', { method: 'POST' });
  loadState();
}

async function refreshAlbum() {
  $('refresh-album').disabled = true;
  const res = await fetch('/api/album/refresh', { method: 'POST' });
  if (!res.ok) {
    $('refresh-album').disabled = false;
    $('refresh-status').textContent = 'Could not start the Picker: ' + (await res.text());
    return;
  }
  const data = await res.json();
  $('refresh-link').href = data.pickerUri;
  $('refresh-picker').hidden = false;
  startPolling(pollRefresh, $('refresh-status'), 'Picker open — re-pick the album, then tap Done. Your pictures stay as they are.');
}

async function pollRefresh() {
  const res = await fetch('/api/album/refresh-status');
  if (!res.ok) return 'Could not check the Picker session: ' + (await res.text()) + ' Try refreshing the album again.';
  const data = await res.json();
  if (data.done) {
    await loadState();
    if (data.count === 0) {
      // loadState re-rendered the (now truthful) diff; the warning
      // goes on top of it so the empty pick is not silent.
      $('refresh-status').textContent = 'The re-picked album came back empty — pick the album again.';
    }
    return true;
  }
  return false;
}

async function applyExclude() {
  const res = await fetch('/api/pictures/exclude', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ from: $('exclude-from').value, to: $('exclude-to').value }),
  });
  if (!res.ok) {
    $('excluded-note').textContent = await res.text();
    return;
  }
  loadState();
}

async function clearExclude() {
  await fetch('/api/pictures/exclude-clear', { method: 'POST' });
  loadState();
}

async function copyMissing() {
  if (!state || state.missing.length === 0) return;
  await navigator.clipboard.writeText(state.missing.map((m) => m.filename).join('\n'));
  $('copied').hidden = false;
  setTimeout(() => { $('copied').hidden = true; }, 3000);
}

async function reset() {
  stopPolling();
  await fetch('/api/reset', { method: 'POST' });
  $('album-name').value = '';
  loadState();
}

$('album-start').addEventListener('click', startAlbum);
$('pictures-start').addEventListener('click', startPictures);
$('pictures-add').addEventListener('click', startPictures);
$('pictures-finish').addEventListener('click', finishPictures);
$('refresh-album').addEventListener('click', refreshAlbum);
$('exclude-apply').addEventListener('click', applyExclude);
$('exclude-clear').addEventListener('click', clearExclude);
$('copy').addEventListener('click', copyMissing);
$('reset').addEventListener('click', reset);

loadState();
