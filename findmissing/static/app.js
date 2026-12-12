// Findmissing web UI: two Picker steps, then the diff. The page polls
// the server, which polls the Picker sessions; the diff itself is
// computed server-side and comes back with /api/state.

let state = null;
// One poll per side: the album and the pictures can be picked at the
// same time, so each side has its own poll and countdown timers. A
// single shared timer would stop the first pick when the second one
// started.
let pollTimers = {};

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
function startPolling(side, pollFn, statusEl, waitingText, fetchingText) {
  stopPolling(side);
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
      stopPolling(side);
      // Re-render once the poll has stopped, so the final status
      // text lands — render skips a side's status line while its
      // poll is still running.
      loadState();
    } else if (typeof result === 'string') {
      stopPolling(side);
      setStatus(statusEl, result, false);
    } else {
      phase = result.phase || 'waiting';
      showStatus();
    }
  };
  pollTimers[side] = {
    poll: setInterval(run, POLL_MS),
    countdown: setInterval(showStatus, 1000),
  };
  run();
}

function stopPolling(side) {
  const t = pollTimers[side];
  if (!t) return;
  clearInterval(t.poll);
  clearInterval(t.countdown);
  delete pollTimers[side];
}

async function loadState() {
  const res = await fetch('api/state');
  state = await res.json();
  render();
}

function setInputValue(el, value) {
  // Never overwrite a field while the user is typing in it.
  if (document.activeElement !== el) el.value = value;
}

function render() {
  // Both pick steps are always visible, so the album and the pictures
  // can be picked at the same time; the results appear once both
  // sides have something — there is no "show the diff" step, the diff
  // is always there when both sides have something.
  $('results').hidden = state.step !== 'done';

  // The album status is only written for a non-empty pick: an empty
  // pick gets a warning written over it by the poll, and a later
  // re-render must not write "Album picked: 0 photos." over that.
  if (state.albumDone && state.albumCount > 0) {
    $('album-status').textContent = `Album picked: ${state.albumCount} photo${state.albumCount === 1 ? '' : 's'}.`;
  }
  // Once an album is picked the button is for picking another one.
  $('album-start').textContent = state.albumDone ? 'Re-pick the album' : 'Pick the album';
  $('album-start').disabled = !!state.albumPicker && !state.albumDone;
  $('album-picker').hidden = !state.albumPicker || state.albumDone;
  if (state.albumPicker) $('album-link').href = state.albumPicker;
  // Add more to the album is how an album bigger than the 2,000-item
  // per-session cap is built: it is there whenever an album is
  // picked, and disabled while a pick is open.
  $('album-add').hidden = !state.albumDone;
  $('album-add').disabled = !!state.albumPicker && !state.albumDone;

  // The pictures step has three states: nothing picked yet (start
  // button), a pick in progress (polling owns the status line), and
  // pictures picked (add more or reselect, beside each other, while
  // the diff below updates as pictures are added). The start button
  // is hidden only while pictures exist, so it comes back if a pick
  // came back empty.
  $('pictures-start').hidden = state.picturesCount > 0;
  $('pictures-start').disabled = !!state.picturesPicker && !state.picturesPickDone;
  $('pictures-picker').hidden = !state.picturesPicker || state.picturesPickDone;
  if (state.picturesPicker) $('pictures-link').href = state.picturesPicker;
  // Add more and Reselect are how the pictures change without
  // starting over: they are there whenever pictures exist, and
  // disabled while a pick is open.
  $('pictures-reselect').hidden = state.picturesCount === 0;
  $('pictures-reselect').disabled = !!state.picturesPicker && !state.picturesPickDone;
  $('pictures-add').hidden = state.picturesCount === 0;
  $('pictures-add').disabled = !!state.picturesPicker && !state.picturesPickDone;
  // The pictures status line is the poll's while a pictures pick is
  // open; otherwise it says how many pictures are picked — whenever
  // they were picked, the album need not be done yet — or that an
  // empty pick needs another try.
  if (!pollTimers.pictures) {
    if (state.picturesCount > 0) {
      $('pictures-status').textContent = `Pictures picked: ${state.picturesCount} photo${state.picturesCount === 1 ? '' : 's'}.`;
    } else if (state.picturesPickDone) {
      $('pictures-status').textContent = 'No pictures were picked — pick the pictures again.';
    }
  }

  // Save rows are there whenever there is something to save, with a
  // suggested name as the placeholder — a blank name saves under it.
  // Save rows are there whenever there is something to save, with a
  // suggested name as the placeholder — a blank name saves under it.
  $('album-save-row').hidden = !state.albumDone;
  $('album-save-name').placeholder = `Album · ${state.albumCount} photo${state.albumCount === 1 ? '' : 's'}`;
  $('pictures-save-row').hidden = state.picturesCount === 0;
  $('pictures-save-name').placeholder = `Pictures · ${state.picturesCount} photo${state.picturesCount === 1 ? '' : 's'}`;
  renderSaved();

  // A side loaded from a saved selection whose session is gone keeps
  // working, but its thumbnails may not load — say so under the step,
  // and say so in the saved card when the list itself could not be read.
  setStaleNote($('album-stale'), state.albumStale);
  setStaleNote($('pictures-stale'), state.picturesStale);
  $('saved-corrupt').hidden = !state.savedCorrupt;

  if (state.step === 'done') {
    $('results-heading').textContent = 'Missing from the album';
    let summary = `${state.albumCount} in the album · ${state.picturesCount} compared`;
    if (state.excludedCount > 0) summary += ` (${state.excludedCount} excluded)`;
    summary += ` · ${state.present.length} already in it · ${state.missing.length} missing.`;
    $('summary').textContent = summary;
    setInputValue($('exclude-from'), state.excludeFrom || '');
    setInputValue($('exclude-to'), state.excludeTo || '');
    setExcludeNote(state.excludedCount > 0
      ? `${state.excludedCount} picture${state.excludedCount === 1 ? '' : 's'} excluded from the comparison.`
      : '', false);
    const mainItems = mainList();
    const emptyText = 'Nothing is missing — everything you picked is already in the album.';
    renderList($('diff-list'), mainItems, emptyText, true);
    $('present-summary').textContent = `Already in the album (${state.present.length})`;
    renderList($('present'), state.present, '', false);
    updateSelectionUI();
  }
}

// setStaleNote says under a step that its photos came from a saved
// selection whose Picker session is gone: the diff and the Google
// Photos links still work, only the thumbnails may not load.
function setStaleNote(el, stale) {
  if (!stale) {
    el.hidden = true;
    el.textContent = '';
    return;
  }
  el.hidden = false;
  el.textContent = stale === 'expired'
    ? 'Loaded from a saved selection — the Picker session has expired, so thumbnails may not show. The diff and Google Photos links still work.'
    : 'Loaded from a saved selection — the Picker session could not be reached, so thumbnails may not show. The diff and Google Photos links still work.';
}

// formatSavedAt renders a saved time the way the list shows it:
// "Dec 10, 6:30 PM".
function formatSavedAt(iso) {
  const d = new Date(iso);
  if (isNaN(d)) return '';
  return d.toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
}

// savedLoading is the selection being loaded into each side right
// now (its id, or null). A load re-lists the Picker session, which
// can take a while, so the row shows Loading… on that side's button
// until it lands — and a second click for the same side while one is
// in flight is ignored. The two sides load independently, so the
// album and the pictures can be loaded at the same time.
let savedLoading = { album: null, pictures: null };

// savedError is the saved list's error, kept outside the DOM so it
// survives re-renders (a poll completing would otherwise wipe it
// before it is read). It is cleared by the next successful saved
// action.
let savedError = '';

// renamingId is the selection being renamed, and renamingDraft is
// what has been typed so far. The draft lives outside the DOM
// because the list is rebuilt on every render, and a poll during a
// rename would otherwise wipe what was typed.
let renamingId = null;
let renamingDraft = null;
let pendingSavedAction = null; // overwrite prompt or delete confirmation awaiting a choice

function savedKindLabel(kind) {
  if (kind === 'album') return 'Album';
  if (kind === 'random') return 'Random';
  return 'Untagged';
}

function openSavedActionDialog(action) {
  pendingSavedAction = action;
  const dlg = $('saved-action-dialog');
  $('saved-action-title').textContent = action.title;
  $('saved-action-message').textContent = action.message;
  $('saved-action-overwrite').hidden = action.type !== 'overwrite';
  $('saved-action-add-new').hidden = action.type !== 'overwrite';
  $('saved-action-delete').hidden = action.type !== 'delete';
  if (typeof dlg.showModal === 'function') {
    if (!dlg.open) dlg.showModal();
  } else {
    dlg.setAttribute('open', '');
  }
}

function closeSavedActionDialog() {
  const dlg = $('saved-action-dialog');
  if (typeof dlg.close === 'function' && dlg.open) {
    dlg.close();
  } else {
    dlg.removeAttribute('open');
  }
  pendingSavedAction = null;
}

// renderSaved rebuilds the saved-selections list: name, size and when
// it was saved, with Load as album, Load as pictures, Rename and
// Remove for each. Names are user-typed, so they go in as text, never
// HTML.
// Small inline icons for the saved rows (static markup, no user
// data): a pencil for rename, a trash can for remove.
const ICON_PENCIL = '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M17 3a2.828 2.828 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5L17 3z"></path></svg>';
const ICON_TRASH = '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="3 6 5 6 21 6"></polyline><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"></path><line x1="10" y1="11" x2="10" y2="17"></line><line x1="14" y1="11" x2="14" y2="17"></line></svg>';

function renderSaved() {
  // Newest first, so the selection just saved is at the top — the
  // list is sorted here as well as on the server, so the order holds
  // whatever order the state arrived in.
  const saved = [...(state.saved || [])].sort((a, b) => new Date(b.savedAt) - new Date(a.savedAt));
  $('saved-empty').hidden = saved.length > 0;
  $('saved-error').textContent = savedError;
  const list = $('saved-list');
  // The list is rebuilt on every render: if the rename field had
  // focus, put it back afterwards so a poll mid-rename does not drop
  // the caret.
  const renameFocused = document.activeElement && document.activeElement.classList.contains('rename-input');
  list.textContent = '';
  for (const s of saved) {
    const row = document.createElement('div');
    row.className = 'saved-row';
    const meta = document.createElement('div');
    meta.className = 'saved-meta';
    const loadingAlbum = savedLoading.album === s.id;
    const loadingPictures = savedLoading.pictures === s.id;
    if (s.id === renamingId) {
      const input = document.createElement('input');
      input.type = 'text';
      input.className = 'rename-input';
      input.value = renamingDraft !== null ? renamingDraft : s.name;
      input.setAttribute('aria-label', `Rename ${s.name}`);
      meta.appendChild(input);
    } else {
      // The name and the rename pencil share one line: the name
      // truncates with … when it is too long (the full name shows on
      // hover), and the pencil stays beside it.
      const nameRow = document.createElement('div');
      nameRow.className = 'saved-name-row';
      const name = document.createElement('span');
      name.className = 'saved-name';
      name.textContent = s.name;
      name.title = s.name;
      const renameBtn = document.createElement('button');
      renameBtn.type = 'button';
      renameBtn.className = 'icon-btn';
      renameBtn.dataset.action = 'rename';
      renameBtn.dataset.id = s.id;
      renameBtn.title = 'Rename';
      renameBtn.setAttribute('aria-label', `Rename ${s.name}`);
      renameBtn.innerHTML = ICON_PENCIL;
      renameBtn.disabled = loadingAlbum || loadingPictures;
      const kind = document.createElement('span');
      kind.className = 'saved-kind';
      kind.textContent = savedKindLabel(s.kind);
      nameRow.append(name, kind, renameBtn);
      const sub = document.createElement('span');
      sub.className = 'saved-sub hint';
      let subText = `${s.count} photo${s.count === 1 ? '' : 's'} · saved ${formatSavedAt(s.savedAt)}`;
      // An expired session still loads from the stored items, so the
      // entry stays usable — but say so before it is picked.
      if (s.sessionExpired) subText += ' · session expired';
      sub.textContent = subText;
      meta.append(nameRow, sub);
    }
    const actions = document.createElement('div');
    actions.className = 'saved-actions';
    if (s.id === renamingId) {
      for (const [action, label] of [['rename-save', 'Save'], ['rename-cancel', 'Cancel']]) {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.dataset.action = action;
        btn.dataset.id = s.id;
        btn.textContent = label;
        actions.appendChild(btn);
      }
    } else {
      // Only the side being loaded is disabled on this row — the
      // other side can still load the same selection at the same
      // time.
      const loadButtons = [];
      if (!s.kind || s.kind === 'album') loadButtons.push(['load-album', 'Load as album']);
      if (!s.kind || s.kind === 'random') loadButtons.push(['load-pictures', 'Load as pictures']);
      for (const [action, label] of loadButtons) {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.dataset.action = action;
        btn.dataset.id = s.id;
        const isLoadingBtn = (action === 'load-album' && loadingAlbum) || (action === 'load-pictures' && loadingPictures);
        btn.disabled = isLoadingBtn;
        if (isLoadingBtn) {
          const spin = document.createElement('span');
          spin.className = 'spinner';
          btn.append(spin, document.createTextNode('Loading…'));
        } else {
          btn.textContent = label;
        }
        actions.appendChild(btn);
      }
      // Remove is a trash icon in a button, not the word — it saves
      // room and reads at a glance. It waits while either side loads.
      const removeBtn = document.createElement('button');
      removeBtn.type = 'button';
      removeBtn.className = 'icon-only';
      removeBtn.dataset.action = 'remove';
      removeBtn.dataset.id = s.id;
      removeBtn.dataset.name = s.name;
      removeBtn.title = 'Remove';
      removeBtn.setAttribute('aria-label', `Remove ${s.name}`);
      removeBtn.innerHTML = ICON_TRASH;
      removeBtn.disabled = loadingAlbum || loadingPictures;
      actions.appendChild(removeBtn);
    }
    row.append(meta, actions);
    list.appendChild(row);
  }
  if (renamingId !== null && renameFocused) {
    const input = list.querySelector('.rename-input');
    if (input) {
      input.focus();
      input.setSelectionRange(input.value.length, input.value.length);
    }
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

// lastClickedKey is the anchor for shift-click range selection: a
// plain click sets it, and a shift-click ticks (or unticks) every row
// between the anchor and the clicked row. Each shift-click only
// touches its own range, so several ranges with gaps between them can
// be built up one at a time. The anchor is the item's key, not its
// index, so it survives a re-render of the list.
let lastClickedKey = null;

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
      // A click (not change) carries the shift key, which is what
      // range selection needs. The click already toggled this box, so
      // box.checked is its new state; the range takes that state.
      box.addEventListener('click', (e) => {
        const key = itemKey(item);
        if (e.shiftKey && lastClickedKey !== null) {
          const anchorIdx = items.findIndex((m) => itemKey(m) === lastClickedKey);
          const clickedIdx = items.findIndex((m) => itemKey(m) === key);
          if (anchorIdx !== -1 && clickedIdx !== -1) {
            const lo = Math.min(anchorIdx, clickedIdx);
            const hi = Math.max(anchorIdx, clickedIdx);
            // The rows are in the same order as the items, so the
            // checkboxes line up with them. Setting .checked directly
            // does not fire an event, so there is no recursion.
            const boxes = el.querySelectorAll('.row input[type="checkbox"]');
            for (let j = lo; j <= hi; j++) {
              const k = itemKey(items[j]);
              if (box.checked) selected.add(k);
              else selected.delete(k);
              boxes[j].checked = box.checked;
            }
          } else {
            // The anchor is gone (the list changed since the last
            // click): fall back to a plain click.
            if (box.checked) selected.add(key);
            else selected.delete(key);
          }
        } else {
          if (box.checked) selected.add(key);
          else selected.delete(key);
        }
        lastClickedKey = key;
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
    // It sits on the filename's line, next to the name, so the row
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

async function startAlbum(endpoint, buttonEl) {
  const tab = openPickerTab();
  buttonEl.disabled = true;
  const res = await fetch(endpoint, { method: 'POST' });
  buttonEl.disabled = false;
  if (!res.ok) {
    if (tab) tab.close();
    setStatus($('album-status'), 'Could not start the Picker: ' + (await res.text()), false);
    return;
  }
  const data = await res.json();
  navigatePickerTab(tab, data.pickerUri, $('album-link'), $('album-picker'));
  startPolling('album', pollAlbum, $('album-status'), 'Picker open…', 'Your pick is ready — fetching the album photos…');
}

// startOver clears the current comparison — album, pictures, date
// exclusion and ticked rows — and puts the page back at the start.
// The saved selections stay: they are how he gets back to where he
// was. No confirmation: the saved list is the safety net.
async function startOver() {
  stopPolling('album');
  stopPolling('pictures');
  selected.clear();
  const res = await fetch('api/reset', { method: 'POST' });
  if (!res.ok) {
    setStatus($('album-status'), 'Could not start over: ' + (await res.text()), false);
    return;
  }
  loadState();
}

async function pollAlbum() {
  const res = await fetch('api/album/status');
  if (!res.ok) return 'Could not check the Picker session: ' + (await res.text()) + ' Try picking the album again.';
  const data = await res.json();
  if (data.done) {
    await loadState();
    if (data.count === 0) {
      // loadState re-rendered the (now truthful) diff; the warning
      // goes on top of it so the empty pick is not silent.
      setStatus($('album-status'), 'The picked album came back empty — pick the album again.', false);
    }
    return true;
  }
  return { phase: data.phase || 'waiting' };
}

async function startPictures() {
  const tab = openPickerTab();
  $('pictures-start').disabled = true;
  $('pictures-add').disabled = true;
  const res = await fetch('api/pictures/start', { method: 'POST' });
  $('pictures-start').disabled = false;
  $('pictures-add').disabled = false;
  if (!res.ok) {
    if (tab) tab.close();
    setStatus($('pictures-status'), 'Could not start the Picker: ' + (await res.text()), false);
    return;
  }
  const data = await res.json();
  navigatePickerTab(tab, data.pickerUri, $('pictures-link'), $('pictures-picker'));
  startPolling('pictures', pollPictures, $('pictures-status'), 'Picker open…', 'Your pick is ready — fetching the pictures…');
}

async function pollPictures() {
  const res = await fetch('api/pictures/status');
  if (!res.ok) return 'Could not check the Picker session: ' + (await res.text()) + ' Try picking the pictures again.';
  const data = await res.json();
  if (data.done) {
    await loadState();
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
  stopPolling('pictures');
  const tab = openPickerTab();
  $('pictures-reselect').disabled = true;
  const res = await fetch('api/pictures/reselect', { method: 'POST' });
  $('pictures-reselect').disabled = false;
  if (!res.ok) {
    if (tab) tab.close();
    setStatus($('pictures-status'), 'Could not start the Picker: ' + (await res.text()), false);
    return;
  }
  const data = await res.json();
  navigatePickerTab(tab, data.pickerUri, $('pictures-link'), $('pictures-picker'));
  startPolling('pictures', pollPictures, $('pictures-status'), 'Picker open…', 'Your pick is ready — fetching the pictures…');
}

// showSaveConfirmation puts a transient green "✓ Saved!" beside
// the side's Save button (Justin's ask — otherwise nothing visibly
// happens), clearing it after a few seconds.
let saveConfirmationTimers = {};
function showSaveConfirmation(side, text) {
  const el = $(side + '-save-confirmation');
  if (!el) return;
  el.textContent = '✓ ' + text;
  el.hidden = false;
  clearTimeout(saveConfirmationTimers[side]);
  saveConfirmationTimers[side] = setTimeout(() => { el.hidden = true; }, 3500);
}

// saveSelection saves the side's current pick under the typed name
// (or the suggested one when the field is blank). The name field is
// cleared on success so the next save starts fresh. A failure shows
// in the saved card, where the list is — not in the step's status
// line, which the next render would overwrite.
async function saveSelection(side, decision, nameOverride) {
  const input = side === 'album' ? $('album-save-name') : $('pictures-save-name');
  const name = nameOverride !== undefined ? nameOverride : input.value.trim();
  const res = await fetch('api/saved', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name, side, decision: decision || '' }),
  });
  if (!res.ok) {
    const text = await res.text();
    let data = null;
    try { data = JSON.parse(text); } catch (e) { /* plain-text error */ }
    if (data && data.duplicate && !decision) {
      const existing = data.existing || {};
      const kindLabel = side === 'album' ? 'album' : 'random';
      openSavedActionDialog({
        type: 'overwrite',
        side,
        name,
        title: 'Saved selection already exists',
        message: `A ${kindLabel} saved selection named "${existing.name || name}" already exists (${existing.count || 0} photos, saved ${formatSavedAt(existing.savedAt)}). Overwrite it with this selection, or add a new saved selection?`,
      });
      return;
    }
    // No success indication on failure — clear any confirmation
    // still showing from an earlier save on this side.
    const confirmation = $(side + '-save-confirmation');
    if (confirmation) confirmation.hidden = true;
    savedError = 'Could not save: ' + text;
    renderSaved();
    return;
  }
  savedError = '';
  input.value = '';
  showSaveConfirmation(side, decision === 'overwrite' ? 'Saved! (overwrote the existing selection)' : 'Saved!');
  loadState();
}

// loadSaved loads a saved selection into a side: as the album, or as
// the pictures to compare. The load re-lists the Picker session,
// which can take a while, so the row shows Loading… on that side's
// button until it lands. The sides load independently — loading the
// album does not block loading the pictures, or the other way round.
async function loadSaved(id, side) {
  if (savedLoading[side]) return;
  savedLoading[side] = id;
  renderSaved();
  let err = null;
  try {
    const res = await fetch('api/saved/load', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id, side }),
    });
    if (!res.ok) err = await res.text();
  } catch (e) {
    err = 'the server could not be reached';
  }
  savedLoading[side] = null;
  if (err) {
    savedError = 'Could not load: ' + err;
    renderSaved();
    return;
  }
  savedError = '';
  loadState();
}

// confirmRename saves the typed name for the selection being
// renamed. On success the edit closes and the list reloads; on
// failure the edit stays open with the error shown.
async function confirmRename(id) {
  const name = (renamingDraft !== null ? renamingDraft : '').trim();
  if (!name) {
    savedError = 'Could not rename: name cannot be empty';
    renderSaved();
    return;
  }
  const res = await fetch('api/saved/rename', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id, name }),
  });
  if (!res.ok) {
    savedError = 'Could not rename: ' + (await res.text());
    renderSaved();
    return;
  }
  savedError = '';
  renamingId = null;
  renamingDraft = null;
  loadState();
}

// deleteSaved removes a saved selection from the list.
async function deleteSaved(id) {
  const res = await fetch('api/saved/delete', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id }),
  });
  if (!res.ok) {
    savedError = 'Could not remove: ' + (await res.text());
    renderSaved();
    return;
  }
  savedError = '';
  loadState();
}

// setExcludeNote writes the note to the right of the date range: the
// excluded count, or an error. The error is transient — the next
// render (after an apply or a clear) replaces it with the count.
function setExcludeNote(text, isError) {
  const note = $('excluded-note');
  note.textContent = text;
  note.classList.toggle('error', !!isError);
}

// onExcludeChange is the date range applying itself: as soon as both
// dates are set the exclusion goes in, with no Apply button to press.
// Picking the from date fills the to date with it when the to date is
// empty, so a single date works without picking it twice. Clearing
// both clears the exclusion.
function onExcludeChange() {
  const from = $('exclude-from').value;
  const toEl = $('exclude-to');
  if (from && !toEl.value) {
    // A plain assignment: it does not fire another change event.
    toEl.value = from;
  }
  const to = toEl.value;
  if (from && to) {
    if (from > to) {
      setExcludeNote('The from date is after the to date.', true);
      return;
    }
    applyExclude();
  } else if (state && (state.excludeFrom || state.excludeTo)) {
    clearExclude();
  }
}

async function applyExclude() {
  const res = await fetch('api/pictures/exclude', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ from: $('exclude-from').value, to: $('exclude-to').value }),
  });
  if (!res.ok) {
    setExcludeNote(await res.text(), true);
    return;
  }
  loadState();
}

async function clearExclude() {
  await fetch('api/pictures/exclude-clear', { method: 'POST' });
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
// bookmark folder). A null return means the pop-up blocker stopped
// that tab, and the hint says to allow pop-ups for this page — but
// only a null return counts: window.open with 'noopener' returns null
// even when the tab opens, so the opener is severed afterwards
// instead (win.opener = null), which keeps the count truthful.
// More than 20 at once asks first — that many heavy Photos tabs at
// once is usually a mistake. The last tab opened ends up in front.
function openSelected() {
  if (!state || selected.size === 0) return;
  const items = mainList().filter((m) => selected.has(itemKey(m)));
  if (items.length > 20 && !window.confirm(`Open ${items.length} photos in new tabs?`)) return;
  let blocked = 0;
  for (const item of items) {
    const win = window.open(photosURL(item), '_blank');
    if (!win) blocked++;
    else win.opener = null;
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

$('album-start').addEventListener('click', () => startAlbum('api/album/start', $('album-start')));
$('album-add').addEventListener('click', () => startAlbum('api/album/add', $('album-add')));
$('pictures-start').addEventListener('click', startPictures);
$('pictures-reselect').addEventListener('click', reselectPictures);
$('pictures-add').addEventListener('click', startPictures);
$('album-save').addEventListener('click', () => saveSelection('album'));
$('pictures-save').addEventListener('click', () => saveSelection('pictures'));
for (const [input, side] of [[$('album-save-name'), 'album'], [$('pictures-save-name'), 'pictures']]) {
  input.addEventListener('keydown', (e) => { if (e.key === 'Enter') saveSelection(side); });
}
// The saved list is rebuilt on every render, so its buttons are
// handled by delegation on the list itself.
$('saved-list').addEventListener('click', (e) => {
  const btn = e.target.closest('button');
  if (!btn) return;
  if (btn.dataset.action === 'load-album') loadSaved(btn.dataset.id, 'album');
  else if (btn.dataset.action === 'load-pictures') loadSaved(btn.dataset.id, 'pictures');
  else if (btn.dataset.action === 'remove') {
    openSavedActionDialog({
      type: 'delete',
      id: btn.dataset.id,
      title: 'Delete saved selection?',
      message: `Delete the saved selection "${btn.dataset.name || ''}"? This cannot be undone.`,
    });
  }
  else if (btn.dataset.action === 'rename') {
    const s = (state.saved || []).find((x) => x.id === btn.dataset.id);
    renamingId = btn.dataset.id;
    renamingDraft = s ? s.name : '';
    renderSaved();
    const input = $('saved-list').querySelector('.rename-input');
    if (input) {
      input.focus();
      input.setSelectionRange(input.value.length, input.value.length);
    }
  }
  else if (btn.dataset.action === 'rename-save') confirmRename(btn.dataset.id);
  else if (btn.dataset.action === 'rename-cancel') {
    renamingId = null;
    renamingDraft = null;
    renderSaved();
  }
});
// Typing in the rename field keeps the draft outside the DOM, so a
// re-render mid-rename does not lose it; Enter saves, Esc cancels.
$('saved-list').addEventListener('input', (e) => {
  if (e.target.classList.contains('rename-input')) renamingDraft = e.target.value;
});
$('saved-list').addEventListener('keydown', (e) => {
  if (!e.target.classList.contains('rename-input')) return;
  if (e.key === 'Enter') {
    e.preventDefault();
    confirmRename(renamingId);
  } else if (e.key === 'Escape') {
    renamingId = null;
    renamingDraft = null;
    renderSaved();
  }
});
$('exclude-from').addEventListener('change', onExcludeChange);
$('exclude-to').addEventListener('change', onExcludeChange);
$('exclude-clear').addEventListener('click', clearExclude);
$('copy').addEventListener('click', copyMissing);
$('copy-selected').addEventListener('click', copySelected);
$('open-selected').addEventListener('click', openSelected);
$('start-over').addEventListener('click', startOver);
$('select-all-check').addEventListener('change', toggleSelectAll);

$('saved-action-cancel').addEventListener('click', closeSavedActionDialog);
$('saved-action-overwrite').addEventListener('click', () => {
  const pending = pendingSavedAction;
  closeSavedActionDialog();
  if (pending && pending.type === 'overwrite') saveSelection(pending.side, 'overwrite', pending.name);
});
$('saved-action-add-new').addEventListener('click', () => {
  const pending = pendingSavedAction;
  closeSavedActionDialog();
  if (pending && pending.type === 'overwrite') saveSelection(pending.side, 'add-new', pending.name);
});
$('saved-action-delete').addEventListener('click', () => {
  const pending = pendingSavedAction;
  closeSavedActionDialog();
  if (pending && pending.type === 'delete') deleteSaved(pending.id);
});
$('saved-action-dialog').addEventListener('click', (e) => {
  if (e.target === e.currentTarget) closeSavedActionDialog();
});
$('saved-action-dialog').addEventListener('close', () => { pendingSavedAction = null; });
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && $('saved-action-dialog').open) closeSavedActionDialog();
});

loadState();
