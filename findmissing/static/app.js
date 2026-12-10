// Findmissing web UI: two Picker steps, then the diff. The page polls
// the server, which polls the Picker sessions; the diff itself is
// computed server-side and comes back with /api/state.

let state = null;
let pollTimer = null;
let countdownTimer = null;

const $ = (id) => document.getElementById(id);
const POLL_MS = 3000;

// setStatus writes a status line with a spinner beside it while the
// page is waiting on something. The spinner element is created once
// per status element and only the text is rewritten, so its rotation
// never restarts; pass spinning=false for a final message (an error,
// a warning) and the spinner is dropped.
function setStatus(el, text, spinning = true) {
  let label = el.querySelector('.status-text');
  if (!label) {
    // First write to this element (or it holds an older plain-text
    // message): clear it and build the spinner + label structure.
    el.textContent = '';
    label = document.createElement('span');
    label.className = 'status-text';
    el.appendChild(label);
  }
  let spinner = el.querySelector('.spinner');
  if (spinning && !spinner) {
    spinner = document.createElement('span');
    spinner.className = 'spinner';
    spinner.setAttribute('aria-hidden', 'true');
    el.prepend(spinner);
  } else if (!spinning && spinner) {
    spinner.remove();
  }
  label.textContent = text;
}

// startPolling runs pollFn now and every POLL_MS. While the pick is
// still open it shows a countdown to the next check with a spinner
// beside it, so the wait reads as loading; once the pick is ready and
// the server is downloading the picked items, it shows the fetching
// text instead. pollFn returns true when the wait is over, an error
// string to show and stop, or {phase} to keep waiting with a new
// phase. The countdown is derived from the time until the next poll,
// so it runs 3, 2, 1, 0 in step with the poll — a counter that each
// poll reset only ever showed 2 and 1.
function startPolling(pollFn, statusEl, waitingText, fetchingText) {
  stopPolling();
  let phase = 'waiting';
  let nextCheckAt = 0;
  const showStatus = () => {
    if (phase === 'fetching') {
      setStatus(statusEl, fetchingText);
    } else {
      const left = Math.max(0, Math.ceil((nextCheckAt - Date.now()) / 1000));
      setStatus(statusEl, `${waitingText} Next check in ${left}s…`);
    }
  };
  const run = async () => {
    nextCheckAt = Date.now() + POLL_MS;
    showStatus();
    const result = await pollFn();
    if (result === true) {
      stopPolling();
    } else if (typeof result === 'string') {
      stopPolling();
      setStatus(statusEl, result, false);
    } else {
      phase = result.phase || 'waiting';
      showStatus();
    }
  };
  countdownTimer = setInterval(showStatus, 1000);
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
  // Refresh lives in the album section, beside Pick the album: it is
  // only there once an album exists, and it is disabled while a
  // refresh is running. Its status line is cleared when idle so a
  // finished poll does not leave a stale "Fetching…" behind.
  $('refresh-album').hidden = !state.albumDone;
  $('refresh-album').disabled = state.albumRefreshing;
  if (!state.albumRefreshing) {
    $('refresh-picker').hidden = true;
    $('refresh-status').textContent = '';
  }

  // The pictures step has three states: nothing picked yet (start
  // button), a pick in progress (polling owns the status line), and a
  // pick finished (add more, or show the diff).
  $('pictures-start').hidden = state.picturesPickDone || state.picturesCount > 0;
  $('pictures-start').disabled = !!state.picturesPicker && !state.picturesPickDone;
  $('pictures-picker').hidden = !state.picturesPicker || state.picturesPickDone;
  if (state.picturesPicker) $('pictures-link').href = state.picturesPicker;
  $('pictures-more').hidden = !state.picturesPickDone || state.step === 'done';
  // Reselect is how the pictures get swapped without starting over:
  // it is there whenever pictures exist, and disabled while a pick
  // is open.
  $('pictures-reselect').hidden = state.picturesCount === 0;
  $('pictures-reselect').disabled = !!state.picturesPicker && !state.picturesPickDone;
  if (state.picturesPickDone && state.step === 'pictures') {
    $('pictures-status').textContent =
      `${state.picturesCount} photo${state.picturesCount === 1 ? '' : 's'} picked so far — add more, or show the diff.`;
  }
  if (state.step === 'done') {
    $('pictures-status').textContent = `Pictures picked: ${state.picturesCount} photo${state.picturesCount === 1 ? '' : 's'}.`;
  }

  if (state.step === 'done') {
    const albumName = state.albumName || 'the album';
    $('results-heading').textContent = `Missing from ${albumName}`;
    let summary = `${state.albumCount} in the album · ${state.picturesCount} compared`;
    if (state.excludedCount > 0) summary += ` (${state.excludedCount} excluded)`;
    summary += ` · ${state.present.length} already in it · ${state.missing.length} missing.`;
    $('summary').textContent = summary;
    setInputValue($('exclude-from'), state.excludeFrom || '');
    setInputValue($('exclude-to'), state.excludeTo || '');
    $('excluded-note').textContent = state.excludedCount > 0
      ? `${state.excludedCount} picture${state.excludedCount === 1 ? '' : 's'} excluded from the comparison.`
      : '';
    const mainItems = mainList();
    const emptyText = 'Nothing is missing — everything you picked is already in the album.';
    renderList($('diff-list'), mainItems, emptyText, true);
    $('present-summary').textContent = `Already in the album (${state.present.length})`;
    renderList($('present'), state.present, '', false);
    updateSelectionUI();
  }
}

// mainList is the missing list. The copy and select buttons act on it.
function mainList() {
  if (!state) return [];
  return state.missing;
}

// selected holds the diff keys (filename + taken) of the missing
// photos the user ticked, so the checked set survives a re-render
// (a refresh, an exclusion) — the key is stable across renders of
// the same diff.
const selected = new Set();

function itemKey(item) {
  return `${item.filename}|${item.taken}`;
}

// photosURL is the direct link to a picked photo's Google Photos
// page: the Picker ID is the Library media item ID, and the /lr/
// form opens it (the bare /photo/<id> form shows "Photo not found"
// for these IDs).
function photosURL(item) {
  return `https://photos.google.com/lr/photo/${encodeURIComponent(item.id)}`;
}

function updateSelectionUI() {
  const copyBtn = $('copy-selected');
  copyBtn.disabled = selected.size === 0;
  copyBtn.textContent = selected.size === 0
    ? 'Copy selected filenames'
    : `Copy selected filenames (${selected.size})`;
  const openBtn = $('open-selected');
  openBtn.disabled = selected.size === 0;
  openBtn.textContent = selected.size === 0
    ? 'Open selected in new tabs'
    : `Open selected in new tabs (${selected.size})`;
  // The master checkbox above the list mirrors the missing list only:
  // checked when every missing photo is ticked, indeterminate when
  // some are, disabled when there is nothing to tick. It never
  // touches the "Already in the album" list below.
  const box = $('select-all-check');
  const total = mainList().length;
  const checked = mainList().filter((m) => selected.has(itemKey(m))).length;
  box.disabled = total === 0;
  box.checked = total > 0 && checked === total;
  box.indeterminate = checked > 0 && checked < total;
}

function renderList(el, items, emptyText, selectable) {
  el.innerHTML = '';
  if (items.length === 0) {
    if (emptyText) el.innerHTML = `<p class="hint">${emptyText}</p>`;
    return;
  }
  items.forEach((item, i) => {
    const row = document.createElement('div');
    row.className = 'row';
    if (selectable) {
      const box = document.createElement('input');
      box.type = 'checkbox';
      box.setAttribute('aria-label', `Select ${item.filename}`);
      box.checked = selected.has(itemKey(item));
      box.addEventListener('change', () => {
        if (box.checked) selected.add(itemKey(item));
        else selected.delete(itemKey(item));
        updateSelectionUI();
      });
      row.appendChild(box);
    }
    const thumb = document.createElement('div');
    thumb.className = 'thumb';
    // Only the thumbnail opens the lightbox: the filename stays
    // plain selectable text, so a name can be copied by hand.
    thumb.addEventListener('click', () => openLightbox(items, i));
    if (item.thumb) {
      const img = document.createElement('img');
      img.src = item.thumb;
      img.alt = '';
      img.loading = 'lazy';
      img.onerror = () => img.remove();
      thumb.appendChild(img);
    }
    if (item.isVideo) {
      const badge = document.createElement('span');
      badge.className = 'video-badge';
      badge.textContent = '▶';
      thumb.appendChild(badge);
    }
    const meta = document.createElement('div');
    meta.className = 'meta';
    const top = document.createElement('div');
    top.className = 'meta-top';
    const name = document.createElement('div');
    name.className = 'filename';
    name.textContent = item.filename;
    // Direct link to the photo's page: the Picker ID is the Library
    // media item ID, and photos.google.com/lr/photo/<id> opens the
    // photo (Google redirects it to the canonical page URL — verified
    // Dec 10, 2026). From there the photo can be added to the album.
    // It sits on the filename's line, right-aligned, so the row
    // stays two lines.
    const photosLink = document.createElement('a');
    photosLink.className = 'photos-link';
    photosLink.href = photosURL(item);
    photosLink.target = '_blank';
    photosLink.rel = 'noopener';
    photosLink.textContent = 'Google Photos';
    top.appendChild(name);
    top.appendChild(photosLink);
    const taken = document.createElement('div');
    taken.className = 'taken';
    taken.textContent = item.taken ? item.taken.slice(0, 10) : '';
    meta.appendChild(top);
    meta.appendChild(taken);
    row.appendChild(thumb);
    row.appendChild(meta);
    el.appendChild(row);
  });
}

// Lightbox, adapted from suggestnames: click a row to expand it,
// arrows or ‹ › to move through that list, Esc/backdrop/× to close.
// Photos show the wider proxy image; videos play through the video
// proxy, which the <video> element could not fetch itself (it cannot
// send the Authorization header the base URL needs).
let lightboxState = null; // { items, index }

function openLightbox(items, index) {
  closeLightbox();
  lightboxState = { items, index };
  const overlay = document.createElement('div');
  overlay.className = 'lightbox';
  overlay.id = 'lightbox';
  overlay.addEventListener('click', (e) => { if (e.target === overlay) closeLightbox(); });
  const content = document.createElement('div');
  content.className = 'lightbox-content';
  const close = document.createElement('button');
  close.className = 'lightbox-close';
  close.setAttribute('aria-label', 'Close');
  close.textContent = '×';
  close.addEventListener('click', closeLightbox);
  const media = document.createElement('div');
  media.className = 'lightbox-media';
  media.id = 'lightbox-media';
  const caption = document.createElement('p');
  caption.className = 'lightbox-caption';
  caption.id = 'lightbox-caption';
  const photosLink = document.createElement('a');
  photosLink.className = 'lightbox-photos-link';
  photosLink.id = 'lightbox-photos-link';
  photosLink.target = '_blank';
  photosLink.rel = 'noopener';
  photosLink.textContent = 'Google Photos';
  const prev = document.createElement('button');
  prev.className = 'lightbox-nav prev';
  prev.setAttribute('aria-label', 'Previous photo');
  prev.textContent = '‹';
  prev.addEventListener('click', (e) => { e.stopPropagation(); stepLightbox(-1); });
  const next = document.createElement('button');
  next.className = 'lightbox-nav next';
  next.setAttribute('aria-label', 'Next photo');
  next.textContent = '›';
  next.addEventListener('click', (e) => { e.stopPropagation(); stepLightbox(1); });
  content.appendChild(close);
  content.appendChild(prev);
  content.appendChild(media);
  content.appendChild(next);
  content.appendChild(caption);
  content.appendChild(photosLink);
  overlay.appendChild(content);
  document.body.appendChild(overlay);
  document.addEventListener('keydown', lightboxKeys);
  showLightboxItem();
}

function showLightboxItem() {
  if (!lightboxState) return;
  const item = lightboxState.items[lightboxState.index];
  const media = $('lightbox-media');
  media.innerHTML = '';
  if (item.isVideo && item.video) {
    // A video can take a few seconds to start — Google transcodes it
    // on demand — so the wait is shown instead of a black 0:00
    // player, and a failed load says so with a retry. The retry
    // cache-busts the URL so the browser makes a fresh request.
    const status = document.createElement('div');
    status.className = 'lightbox-status';
    status.textContent = 'Loading video…';
    media.appendChild(status);
    const video = document.createElement('video');
    video.src = item.video;
    video.controls = true;
    video.autoplay = true;
    video.playsInline = true;
    video.addEventListener('loadedmetadata', () => status.remove());
    video.addEventListener('error', () => {
      status.textContent = 'Couldn’t load this video. ';
      const retry = document.createElement('button');
      retry.type = 'button';
      retry.textContent = 'Try again';
      retry.addEventListener('click', () => {
        status.textContent = 'Loading video…';
        video.src = item.video + '&t=' + Date.now();
        video.load();
      });
      status.appendChild(retry);
    });
    media.appendChild(video);
  } else if (item.full) {
    const img = document.createElement('img');
    img.src = item.full;
    img.alt = item.filename;
    media.appendChild(img);
  }
  $('lightbox-caption').textContent =
    `${item.filename} · ${item.taken ? item.taken.slice(0, 10) : ''} (${lightboxState.index + 1} of ${lightboxState.items.length})`;
  $('lightbox-photos-link').href = photosURL(item);
}

function stepLightbox(delta) {
  if (!lightboxState) return;
  const n = lightboxState.items.length;
  lightboxState.index = (lightboxState.index + delta + n) % n;
  showLightboxItem();
}

function lightboxKeys(e) {
  if (!lightboxState) return;
  if (e.key === 'Escape') closeLightbox();
  else if (e.key === 'ArrowLeft') stepLightbox(-1);
  else if (e.key === 'ArrowRight') stepLightbox(1);
}

function closeLightbox() {
  if (!lightboxState) return;
  lightboxState = null;
  const overlay = $('lightbox');
  if (overlay) overlay.remove();
  document.removeEventListener('keydown', lightboxKeys);
}

// openPickerTab opens the Picker tab synchronously inside the click
// handler, so the browser treats it as part of the gesture. The
// session is created by a fetch that follows, and by the time it
// returns the gesture is gone — window.open then gets blocked — so
// the tab is opened blank first and navigated once the Picker URL
// arrives. Returns the tab, or null if the popup blocker stopped it,
// in which case the page falls back to a link.
function openPickerTab() {
  try {
    return window.open('', '_blank');
  } catch {
    return null;
  }
}

// navigatePickerTab sends an opened tab to the Picker URL, or shows
// the fallback link when no tab could be opened.
function navigatePickerTab(tab, pickerUri, linkEl, pickerEl) {
  if (tab) {
    tab.location.href = pickerUri;
  } else {
    linkEl.href = pickerUri;
    pickerEl.hidden = false;
  }
}

async function startAlbum() {
  const tab = openPickerTab();
  const name = $('album-name').value.trim();
  $('album-start').disabled = true;
  const res = await fetch('/api/album/start', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name }),
  });
  $('album-start').disabled = false;
  if (!res.ok) {
    if (tab) tab.close();
    setStatus($('album-status'), 'Could not start the Picker: ' + (await res.text()), false);
    return;
  }
  const data = await res.json();
  navigatePickerTab(tab, data.pickerUri, $('album-link'), $('album-picker'));
  startPolling(pollAlbum, $('album-status'), 'Picker open…', 'Your pick is ready — fetching the album photos…');
}

async function pollAlbum() {
  const res = await fetch('/api/album/status');
  if (!res.ok) return 'Could not check the Picker session: ' + (await res.text()) + ' Try picking the album again.';
  const data = await res.json();
  if (data.done) {
    loadState();
    return true;
  }
  return { phase: data.phase || 'waiting' };
}

async function startPictures() {
  const tab = openPickerTab();
  $('pictures-start').disabled = true;
  $('pictures-add').disabled = true;
  const res = await fetch('/api/pictures/start', { method: 'POST' });
  $('pictures-start').disabled = false;
  $('pictures-add').disabled = false;
  if (!res.ok) {
    if (tab) tab.close();
    setStatus($('pictures-status'), 'Could not start the Picker: ' + (await res.text()), false);
    return;
  }
  const data = await res.json();
  navigatePickerTab(tab, data.pickerUri, $('pictures-link'), $('pictures-picker'));
  $('pictures-more').hidden = true;
  startPolling(pollPictures, $('pictures-status'), 'Picker open…', 'Your pick is ready — fetching the pictures…');
}

async function pollPictures() {
  const res = await fetch('/api/pictures/status');
  if (!res.ok) return 'Could not check the Picker session: ' + (await res.text()) + ' Try picking the pictures again.';
  const data = await res.json();
  if (data.done) {
    loadState();
    return true;
  }
  return { phase: data.phase || 'waiting' };
}

// reselectPictures drops the picked pictures and starts a fresh
// pictures pick, keeping the album: the step goes back to pictures
// until the new pick is finished. The ticked set is not cleared —
// it is keyed by filename + taken, so ticks carry over when the same
// photos are re-picked and drop when they are not.
async function reselectPictures() {
  stopPolling();
  const tab = openPickerTab();
  $('pictures-reselect').disabled = true;
  const res = await fetch('/api/pictures/reselect', { method: 'POST' });
  $('pictures-reselect').disabled = false;
  if (!res.ok) {
    if (tab) tab.close();
    setStatus($('pictures-status'), 'Could not start the Picker: ' + (await res.text()), false);
    return;
  }
  const data = await res.json();
  navigatePickerTab(tab, data.pickerUri, $('pictures-link'), $('pictures-picker'));
  $('pictures-more').hidden = true;
  startPolling(pollPictures, $('pictures-status'), 'Picker open…', 'Your pick is ready — fetching the pictures…');
}

async function finishPictures() {
  await fetch('/api/pictures/finish', { method: 'POST' });
  loadState();
}

async function refreshAlbum() {
  const tab = openPickerTab();
  $('refresh-album').disabled = true;
  const res = await fetch('/api/album/refresh', { method: 'POST' });
  if (!res.ok) {
    if (tab) tab.close();
    $('refresh-album').disabled = false;
    setStatus($('refresh-status'), 'Could not start the Picker: ' + (await res.text()), false);
    return;
  }
  const data = await res.json();
  navigatePickerTab(tab, data.pickerUri, $('refresh-link'), $('refresh-picker'));
  startPolling(pollRefresh, $('refresh-status'), 'Picker open…', 'Your pick is ready — fetching the album photos…');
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
      setStatus($('refresh-status'), 'The re-picked album came back empty — pick the album again.', false);
    }
    return true;
  }
  return { phase: data.phase || 'waiting' };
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
  const items = mainList();
  if (items.length === 0) return;
  await navigator.clipboard.writeText(items.map((m) => m.filename).join('\n'));
  $('copied').hidden = false;
  setTimeout(() => { $('copied').hidden = true; }, 3000);
}

async function copySelected() {
  if (!state || selected.size === 0) return;
  const names = mainList()
    .filter((m) => selected.has(itemKey(m)))
    .map((m) => m.filename);
  await navigator.clipboard.writeText(names.join('\n'));
  $('copied').hidden = false;
  setTimeout(() => { $('copied').hidden = true; }, 3000);
}

// openSelected opens every ticked photo's Google Photos page in its
// own new tab, in list order — so each can be added to the album
// from there. The opens happen synchronously inside this click, so
// Chrome treats them as user-initiated (the same as opening a whole
// bookmark folder); an open that returns null was blocked by the
// pop-up blocker, and the hint says to allow pop-ups for this page.
// More than 20 at once asks first — that many heavy Photos tabs at
// once is usually a mistake. The last tab opened ends up in front.
function openSelected() {
  if (!state || selected.size === 0) return;
  const items = mainList().filter((m) => selected.has(itemKey(m)));
  if (items.length > 20 && !window.confirm(`Open ${items.length} photos in new tabs?`)) return;
  let blocked = 0;
  for (const item of items) {
    if (!window.open(photosURL(item), '_blank', 'noopener')) blocked++;
  }
  const hint = $('tabs-blocked');
  hint.hidden = blocked === 0;
  if (blocked > 0) {
    hint.textContent = `${blocked} tab${blocked === 1 ? ' was' : 's were'} blocked — allow pop-ups for this page and try again.`;
  }
}

// toggleSelectAll is the master checkbox above the missing list:
// checking it ticks every missing photo, unchecking it clears the
// set. The ticked set is keyed by filename + taken, so ticks survive
// a re-render and carry over when the same photos are re-picked.
function toggleSelectAll() {
  const box = $('select-all-check');
  if (box.checked) {
    for (const m of mainList()) selected.add(itemKey(m));
  } else {
    selected.clear();
  }
  loadState();
}

$('album-start').addEventListener('click', startAlbum);
$('pictures-start').addEventListener('click', startPictures);
$('pictures-reselect').addEventListener('click', reselectPictures);
$('pictures-add').addEventListener('click', startPictures);
$('pictures-finish').addEventListener('click', finishPictures);
$('refresh-album').addEventListener('click', refreshAlbum);
$('exclude-apply').addEventListener('click', applyExclude);
$('exclude-clear').addEventListener('click', clearExclude);
$('copy').addEventListener('click', copyMissing);
$('copy-selected').addEventListener('click', copySelected);
$('open-selected').addEventListener('click', openSelected);
$('select-all-check').addEventListener('change', toggleSelectAll);

// The calendar buttons open the date picker's own calendar — typing
// in the field still works too. showPicker is missing in older
// browsers, where focusing the field is the fallback.
document.querySelectorAll('.date-btn').forEach((btn) => {
  btn.addEventListener('click', () => {
    const input = $(btn.dataset.for);
    if (input.showPicker) input.showPicker();
    else input.focus();
  });
});

loadState();
