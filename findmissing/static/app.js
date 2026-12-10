// Findmissing web UI: two Picker steps, then the diff. The page polls
// the server, which polls the Picker sessions; the diff itself is
// computed server-side and comes back with /api/state.

let state = null;
let albumTimer = null;
let picturesTimer = null;

const $ = (id) => document.getElementById(id);

async function loadState() {
  const res = await fetch('/api/state');
  state = await res.json();
  render();
}

function render() {
  // Step 1 is always visible; step 2 appears once the album is picked;
  // the results appear once both are picked.
  $('step-pictures').hidden = state.step === 'album';
  $('results').hidden = state.step !== 'done';

  $('album-status').textContent = state.albumDone
    ? `Album picked: ${state.albumCount} photo${state.albumCount === 1 ? '' : 's'}.`
    : '';
  $('album-picker').hidden = !state.albumPicker || state.albumDone;
  if (state.albumPicker) $('album-link').href = state.albumPicker;
  if (state.albumDone && state.albumName) $('album-name').value = state.albumName;

  $('pictures-status').textContent = state.picturesDone
    ? `Pictures picked: ${state.picturesCount} photo${state.picturesCount === 1 ? '' : 's'}.`
    : '';
  $('pictures-picker').hidden = !state.picturesPicker || state.picturesDone;
  if (state.picturesPicker) $('pictures-link').href = state.picturesPicker;

  if (state.step === 'done') {
    $('results-album').textContent = state.albumName || 'the album';
    $('summary').textContent =
      `${state.albumCount} in the album · ${state.picturesCount} compared · ` +
      `${state.present.length} already in it · ${state.missing.length} missing.`;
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
  $('album-status').textContent = 'Picker open — search for the album, select its photos, then tap Done.';
  stopTimers();
  albumTimer = setInterval(pollAlbum, 3000);
  pollAlbum();
}

async function pollAlbum() {
  const res = await fetch('/api/album/status');
  if (!res.ok) {
    stopTimers();
    $('album-status').textContent = 'Could not check the Picker session: ' + (await res.text()) + ' Try picking the album again.';
    return;
  }
  const data = await res.json();
  if (data.done) {
    stopTimers();
    loadState();
  }
}

async function startPictures() {
  $('pictures-start').disabled = true;
  const res = await fetch('/api/pictures/start', { method: 'POST' });
  $('pictures-start').disabled = false;
  if (!res.ok) {
    $('pictures-status').textContent = 'Could not start the Picker: ' + (await res.text());
    return;
  }
  const data = await res.json();
  $('pictures-link').href = data.pickerUri;
  $('pictures-picker').hidden = false;
  $('pictures-status').textContent = 'Picker open — select the pictures to compare, then tap Done.';
  stopTimers();
  picturesTimer = setInterval(pollPictures, 3000);
  pollPictures();
}

async function pollPictures() {
  const res = await fetch('/api/pictures/status');
  if (!res.ok) {
    stopTimers();
    $('pictures-status').textContent = 'Could not check the Picker session: ' + (await res.text()) + ' Try picking the pictures again.';
    return;
  }
  const data = await res.json();
  if (data.done) {
    stopTimers();
    loadState();
  }
}

function stopTimers() {
  if (albumTimer) { clearInterval(albumTimer); albumTimer = null; }
  if (picturesTimer) { clearInterval(picturesTimer); picturesTimer = null; }
}

async function copyMissing() {
  if (!state || state.missing.length === 0) return;
  await navigator.clipboard.writeText(state.missing.map((m) => m.filename).join('\n'));
  $('copied').hidden = false;
  setTimeout(() => { $('copied').hidden = true; }, 3000);
}

async function reset() {
  stopTimers();
  await fetch('/api/reset', { method: 'POST' });
  $('album-name').value = '';
  loadState();
}

$('album-start').addEventListener('click', startAlbum);
$('pictures-start').addEventListener('click', startPictures);
$('copy').addEventListener('click', copyMissing);
$('reset').addEventListener('click', reset);

loadState();
