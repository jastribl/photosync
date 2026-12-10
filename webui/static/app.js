// Suggestnames web UI: plain JS, no build step. The server holds the
// state; this page just renders it and posts picks back.
(function () {
  "use strict";

  var currentId = null;
  var currentDetail = null;
  // lastDetailId tracks which folder the detail pane currently shows,
  // so renderDetail knows a first render (fresh open) from a
  // re-render after a pick. nameEdited tracks whether the user typed
  // in the name box since the folder opened — their text is kept
  // across re-renders instead of being overwritten by the next
  // proposed name.
  var lastDetailId = null;
  var nameEdited = false;

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = text;
    return n;
  }

  function api(path, options) {
    return fetch(path, options).then(function (resp) {
      return resp.json().then(function (body) {
        if (!resp.ok) throw new Error(body.error || ("request failed: " + resp.status));
        return body;
      });
    });
  }

  function doneCount(folders) {
    return folders.filter(function (f) { return f.status !== "pending"; }).length;
  }

  // All-done popup: shows once when every folder is done, and is
  // dismissed with the button, the ×, a click outside the card, or
  // Esc. The dismissed folder set is remembered, so a re-render
  // does not pop it up again; a new folder, or a folder going back
  // to pending and being finished again, is a new finish and shows
  // it again.
  var doneDismissedKey = null; // folder-set signature the popup was dismissed for
  var doneShownKey = null;     // signature currently shown, if the popup is open

  function folderSignature(folders) {
    return folders.map(function (f) { return f.id; }).sort().join(",");
  }

  function showDone(key) {
    var box = document.getElementById("done");
    if (!box.hidden && doneShownKey === key) return; // already up for this set
    doneShownKey = key;
    box.hidden = false;
    document.addEventListener("keydown", doneKeys);
    var dismiss = document.getElementById("done-dismiss");
    if (dismiss) dismiss.focus();
  }

  function hideDone() {
    var box = document.getElementById("done");
    if (box.hidden) return;
    doneShownKey = null;
    box.hidden = true;
    document.removeEventListener("keydown", doneKeys);
  }

  function dismissDone() {
    if (document.getElementById("done").hidden) return;
    doneDismissedKey = doneShownKey;
    hideDone();
  }

  function doneKeys(e) {
    if (e.key === "Escape") dismissDone();
  }

  // Usage header: calls this month against the 5,000-call free tier,
  // plus calls today. The bar turns amber at 80% of the tier. The
  // "counting since" note says when the tally started — the seed date
  // when it was seeded from the Cloud Console total. In --stub mode
  // no real calls happen, so the total stays at zero and the note
  // says so. Called from loadState and from every detail response,
  // so the number bumps live as searches happen.
  function renderUsage(u) {
    if (!u) return;
    var box = document.getElementById("usage");
    var text = document.getElementById("usage-text");
    var fill = document.getElementById("usage-fill");
    var since = document.getElementById("usage-since");
    var freeTier = u.freeTier || 5000;
    text.textContent = "Places API: " + u.month.toLocaleString() + " / " + freeTier.toLocaleString() + " · " + u.today.toLocaleString() + " today" +
      (u.counted ? "" : " (offline stub — not counted)");
    fill.style.width = Math.min(100, (u.month / freeTier) * 100) + "%";
    box.classList.toggle("warn", !!u.warning);
    since.textContent = u.sinceDisplay ? "since " + u.sinceDisplay : "";
  }

  function loadState() {
    return api("/api/state").then(function (state) {
      var folders = state.folders || [];
      renderFolders(folders);
      renderUsage(state.usage);
      var done = doneCount(folders);
      document.getElementById("progress").textContent =
        done + " of " + state.folders.length + " folders done";
      if (state.folders.length > 0 && done === state.folders.length) {
        var renamed = state.folders.filter(function (f) { return f.status === "renamed"; }).length;
        var skipped = state.folders.filter(function (f) { return f.status === "skipped"; }).length;
        var noGps = state.folders.filter(function (f) { return f.status === "no-gps"; }).length;
        var empty = state.folders.filter(function (f) { return f.status === "empty"; }).length;
        document.getElementById("summary").textContent =
          renamed + " renamed, " + skipped + " skipped, " + noGps + " with no GPS, " + empty + " empty.";
        // The popup appears once per folder set: dismissing it
        // keeps it away until the set changes or a folder goes
        // back to pending and is finished again.
        var key = folderSignature(state.folders);
        if (doneDismissedKey !== key) showDone(key);
      } else {
        // A folder went back to pending, so the next finish is a
        // new finish: the popup may show again. Hide it if it is
        // up — there is work to do again.
        doneDismissedKey = null;
        hideDone();
      }
      // The list re-scans the disk on every read, so the folder
      // currently open may have been renamed by hand or deleted
      // since it was opened: follow a rename in the detail pane,
      // clear it if the folder is gone.
      if (currentId !== null) {
        var open = folders.find(function (f) { return f.id === currentId; });
        if (!open) {
          currentId = null;
          currentDetail = null;
          lastDetailId = null;
          var gone = document.getElementById("detail");
          gone.innerHTML = "";
          gone.appendChild(el("p", "hint", "That folder is gone from disk — pick another one on the left."));
        } else if (currentDetail && open.name !== currentDetail.name) {
          currentDetail.name = open.name;
          var h2 = document.querySelector("#detail h2");
          if (h2) h2.textContent = open.name;
        }
      }
      return state;
    });
  }

  // Refresh re-reads the folders from disk and re-renders the list:
  // folders renamed by hand show up under their new names, new
  // folders appear, deleted ones drop out, and a folder whose photos
  // changed reloads from disk. (The list also re-scans automatically
  // on every loadState, so this is just the manual trigger.) The
  // folder on screen is re-opened after the refresh, so a photo
  // moved between folders shows up in its new place instead of the
  // cached one: a folder whose contents did not change re-opens from
  // its cache (no new Places calls), one whose contents changed
  // reloads and re-searches. A name being typed in the name box is
  // kept across the re-open.
  function refreshFolders() {
    return api("/api/refresh", { method: "POST" }).then(function () {
      return loadState();
    }).then(function (state) {
      if (currentId !== null && state.folders.some(function (f) { return f.id === currentId; })) {
        var nameInput = document.getElementById("proposed-name");
        var keptName = nameEdited && nameInput ? nameInput.value : null;
        return openFolder(currentId).then(function () {
          if (keptName !== null) {
            var input = document.getElementById("proposed-name");
            if (input) {
              input.value = keptName;
              nameEdited = true;
            }
          }
        });
      }
    }).catch(function (err) {
      showError(err.message);
    });
  }

  function renderFolders(folders) {
    var nav = document.getElementById("folders");
    nav.innerHTML = "";
    folders.forEach(function (f) {
      var b = el("button", f.status !== "pending" ? "done" : "");
      if (f.id === currentId) b.classList.add("current");
      b.textContent = f.name;
      b.appendChild(el("span", "status", statusLabel(f.status)));
      b.addEventListener("click", function () { openFolder(f.id); });
      nav.appendChild(b);
    });
  }

  function statusLabel(status) {
    switch (status) {
      case "renamed": return "renamed";
      case "skipped": return "skipped";
      case "no-gps": return "no GPS in photos";
      case "empty": return "no photos";
      case "unchanged": return "name already right";
      default: return "todo";
    }
  }

  function openFolder(id) {
    currentId = id;
    nameEdited = false;
    lastDetailId = null;
    return api("/api/folders/" + id).then(function (detail) {
      currentDetail = detail;
      renderDetail(detail);
      renderUsage(detail.usage);
      scrollMainToTop();
      return loadState();
    }).catch(function (err) {
      showError(err.message);
    });
  }

  function scrollMainToTop() {
    // The page scrolls as a whole and the detail pane is not a
    // separate scroller, so scroll the window — and the pane too, so
    // this still works if the layout ever gains its own scroller.
    // Called when a new folder opens, so the next folder starts at
    // the top instead of wherever the last one ended.
    window.scrollTo(0, 0);
    var detail = document.getElementById("detail");
    if (detail) detail.scrollTop = 0;
  }

  // Errors vanish after 8 seconds, so a stale one never lingers —
  // except a failed confirm or skip, which stays until the next
  // render: that failure is the thing the user has to act on, and
  // a message that disappears before it is read looks like nothing
  // happened at all. A note is not an error: it reports a rename
  // that succeeded with its name adjusted, and also stays until
  // the next render.
  function showError(msg, sticky) {
    var detail = document.getElementById("detail");
    var p = el("p", "error", msg);
    detail.prepend(p);
    if (!sticky) setTimeout(function () { p.remove(); }, 8000);
  }

  function showNote(msg) {
    var detail = document.getElementById("detail");
    detail.prepend(el("p", "hint", msg));
  }

  function renderDetail(d) {
    var detail = document.getElementById("detail");
    // Capture the user's in-progress name edit before rebuilding:
    // a re-render after a pick must not wipe text they typed.
    var prevInput = document.getElementById("proposed-name");
    var keptName = nameEdited && prevInput ? prevInput.value : null;
    var fresh = lastDetailId !== d.id;
    lastDetailId = d.id;
    detail.innerHTML = "";
    detail.appendChild(el("h2", null, d.name));
    if (d.loadErr) {
      detail.appendChild(el("p", "error", "Could not load this folder: " + d.loadErr));
      return;
    }
    if (d.status === "no-gps") {
      detail.appendChild(el("p", null, "No photo in this folder has GPS data, so there is nothing to look up. Skipped."));
      return;
    }
    if (d.status === "empty") {
      detail.appendChild(el("p", null, "This folder has no photos. Skipped."));
      return;
    }
    // Skipped folders reopen like pending ones: opening one puts
    // it back in the queue (the server flips it to pending), so
    // there is no separate skipped view — the editor below is
    // how a skipped folder gets worked on again.
    // Renamed folders stay editable: opening one reloads its stops
    // and derives the starting picks from the name it has now, so
    // editing continues from where it left off.
    if (d.status === "renamed" || d.status === "unchanged") {
      detail.appendChild(el("p", "hint", "Already renamed — change the picks or the name below to edit it again."));
    }
    d.clusters = d.clusters || [];
    d.clusters.forEach(function (cluster) {
      detail.appendChild(renderCluster(d, cluster));
    });

    var box = el("div", "proposed");
    box.appendChild(el("label", null, "Folder name:"));
    var input = el("input");
    input.type = "text";
    input.id = "proposed-name";
    if (keptName !== null) {
      input.value = keptName;
    } else if (fresh && (d.status === "renamed" || d.status === "unchanged")) {
      // A reopened folder starts from the name on disk: the derived
      // picks may not reproduce it exactly (extra segments, freeform
      // edits), so the current name is authoritative until a pick
      // changes it.
      input.value = d.name;
    } else if (d.proposedName) {
      input.value = d.proposedName;
    } else if (d.status === "renamed" || d.status === "unchanged") {
      // All picks cleared on a renamed folder: fall back to the name
      // it already has, so confirming keeps it instead of erroring.
      input.value = d.name;
    } else {
      input.value = d.date + " - ";
    }
    input.style.width = "100%";
    input.style.boxSizing = "border-box";
    input.style.padding = "7px 8px";
    input.style.fontSize = "15px";
    input.style.margin = "6px 0";
    input.addEventListener("input", function () { nameEdited = true; });
    // Blur trims the name, like the pick boxes: never while typing.
    // (The server also trims on submit, so clicking Confirm with the
    // field still focused is covered too.)
    input.addEventListener("change", function () { input.value = input.value.trim(); });
    box.appendChild(input);
    box.appendChild(el("p", "hint", "Edit the name if you like — fix a typo, add a place the search missed, drop one you don't want. It must still start with " + d.date + ", and names over 255 bytes are shortened."));
    var actions = el("div", "folder-actions");
    var confirm = el("button", "primary", "Confirm rename");
    // A fresh folder needs at least one pick before it can be
    // renamed; a reopened one already has a name, so confirming
    // keeps (or edits) it.
    confirm.disabled = d.status === "pending" && !d.proposedName;
    confirm.addEventListener("click", function () {
      confirmRename(d.id, input.value);
    });
    var skip = el("button", null, "Skip this folder");
    skip.addEventListener("click", function () { skipFolder(d.id); });
    actions.appendChild(confirm);
    actions.appendChild(skip);
    box.appendChild(actions);
    detail.appendChild(box);
  }

  function renderCluster(d, cluster) {
    var div = el("div", "cluster");
    // Defensive: the server now always sends arrays, but a null here
    // used to throw on .length mid-folder and hide every later stop.
    var photos = cluster.photos || [];
    var candidates = cluster.candidates || [];
    var start = new Date(cluster.start);
    var end = new Date(cluster.end);
    var title = "Stop " + (cluster.index + 1) + " of " + d.clusters.length + " — " +
      photos.length + " photo" + (photos.length === 1 ? "" : "s") + ", " +
      fmtTime(start) + "–" + fmtTime(end);
    var head = el("div", "cluster-head");
    head.appendChild(el("h3", null, title));
    if (cluster.centerLat && cluster.centerLong) {
      // A link to the stop's center on Google Maps, so the spot can
      // be looked at by hand. The search URL takes the coordinates
      // as the query and drops a pin at them — the same documented
      // search form the candidate links use.
      var mapLink = document.createElement("a");
      mapLink.href = "https://www.google.com/maps/search/?api=1&query=" + cluster.centerLat + "," + cluster.centerLong;
      mapLink.target = "_blank";
      mapLink.rel = "noopener";
      mapLink.className = "maps-link";
      mapLink.textContent = "Map ↗";
      mapLink.title = "Open this stop's location in Google Maps";
      head.appendChild(mapLink);
    }
    div.appendChild(head);

    var strip = el("div", "photos");
    photos.forEach(function (photo, i) {
      var fig = el("figure");
      if (photo.isVideo) fig.className = "video";
      var img = document.createElement("img");
      img.src = photo.thumb;
      img.alt = photo.name;
      img.loading = "lazy";
      img.addEventListener("click", function () { openLightbox(photos, i); });
      fig.appendChild(img);
      if (photo.isVideo) fig.appendChild(el("span", "play-badge", "▶"));
      var caption = photo.name + " · " + fmtTime(new Date(photo.taken));
      if (photo.isVideo && photo.durationSec) caption += " · " + fmtDuration(photo.durationSec);
      fig.appendChild(el("figcaption", null, caption));
      strip.appendChild(fig);
    });
    div.appendChild(strip);

    var pick = d.picks[cluster.index] || { mode: "none" };
    if (cluster.lookupErr) {
      div.appendChild(el("p", "error", "Places lookup failed: " + cluster.lookupErr));
    } else if (candidates.length === 0) {
      div.appendChild(el("p", null, "No places found nearby."));
    } else {
      var ul = el("ul", "candidates");
      candidates.forEach(function (cand, i) {
        var li = document.createElement("li");
        var isPicked = (pick.mode === "place" && pick.name === cand.name) ||
          (pick.mode === "edited" && pick.place === cand.name);
        var row = el("div", "candidate-row");
        var b = el("button", isPicked ? "picked" : "");
        b.textContent = cand.name;
        var meta = el("span", "meta");
        meta.appendChild(el("span", "type-badge", cand.type));
        meta.appendChild(document.createTextNode(cand.distanceM + " m"));
        b.appendChild(meta);
        b.addEventListener("click", function () {
          cancelScheduledPick();
          if (isPicked) {
            // Clicking the selected candidate again deselects it.
            postPick(d.id, cluster.index, { mode: "skip" });
          } else {
            postPick(d.id, cluster.index, { mode: "place", placeIndex: i });
          }
        });
        row.appendChild(b);
        if (cand.id) {
          // The address is hidden to keep the list clean; the Maps
          // link is how a place is checked instead. It is built
          // from the place ID and name the search already returned,
          // so it costs no extra API call. The name has to be there
          // as the query: Google requires query on every search URL,
          // and a place ID on its own does not load. It sits beside
          // the button, not inside it, so clicking it never picks
          // the place.
          var link = document.createElement("a");
          link.href = "https://www.google.com/maps/search/?api=1&query=" + encodeURIComponent(cand.name) + "&query_place_id=" + encodeURIComponent(cand.id);
          link.target = "_blank";
          link.rel = "noopener";
          link.className = "maps-link";
          link.textContent = "Maps ↗";
          link.title = "Open this place in Google Maps";
          link.addEventListener("click", function (e) { e.stopPropagation(); });
          row.appendChild(link);
        }
        li.appendChild(row);
        if (isPicked) {
          // Edit in place: the field starts with the candidate's
          // name, so trimming "Dumpling Kitchen - Millbrae" down to
          // "Dumpling Kitchen" is a small edit, not a retype.
          var edit = el("input", "edit-pick");
          edit.type = "text";
          edit.id = "edit-" + cluster.index;
          edit.value = pick.name;
          edit.setAttribute("aria-label", "Edit the picked name");
          edit.addEventListener("input", function () {
            // Never trim while typing: a trailing space is part of
            // the name being typed, and trimming here eats it
            // mid-word. The raw value is the pick — the server
            // trims it when it is stored, and the box itself is
            // trimmed on blur. Only a whitespace-only value counts
            // as clearing the pick.
            var raw = edit.value;
            if (!raw.trim()) {
              // Clearing the edit removes the pick.
              schedulePick(d.id, cluster.index, { mode: "skip" }, edit.id);
            } else if (raw !== pick.name) {
              schedulePick(d.id, cluster.index, { mode: "edited", place: cand.name, name: raw }, edit.id);
            }
          });
          edit.addEventListener("change", function () {
            // Blur: typing is done, so trim the box to match the
            // stored pick, then send anything still pending.
            edit.value = edit.value.trim();
            flushScheduledPick();
          });
          li.appendChild(edit);
          li.appendChild(el("span", "hint", "Edit the name — it saves as you type; clearing it removes the pick."));
        }
        ul.appendChild(li);
      });
      div.appendChild(ul);
    }

    var countBox = el("div", "count-control");
    countBox.appendChild(el("span", "hint", "Places shown: "));
    [5, 10, 20].forEach(function (n) {
      var b = el("button", (cluster.resultCount || 5) === n ? "active" : "", String(n));
      if ((cluster.resultCount || 5) === n) b.disabled = true;
      b.addEventListener("click", function () {
        postResearch(d.id, cluster.index, n);
      });
      countBox.appendChild(b);
    });
    countBox.appendChild(el("span", "hint", " — re-searches this stop with more options."));
    div.appendChild(countBox);

    var actions = el("div", "cluster-actions");
    var custom = el("input");
    custom.type = "text";
    custom.id = "custom-" + cluster.index;
    custom.placeholder = "Or type a place name…";
    custom.value = pick.mode === "custom" ? pick.name : "";
    custom.setAttribute("aria-label", "Type a custom place name");
    custom.addEventListener("input", function () {
      // Never trim while typing — same rule as the edit field: the
      // raw value is the pick, the server trims it when stored, and
      // the box is trimmed on blur. Only whitespace-only counts as
      // clearing the box.
      var raw = custom.value;
      if (!raw.trim()) {
        // Clearing the box removes the pick.
        schedulePick(d.id, cluster.index, { mode: "skip" }, custom.id);
      } else if (pick.mode !== "custom" || raw !== pick.name) {
        schedulePick(d.id, cluster.index, { mode: "custom", name: raw }, custom.id);
      }
    });
    custom.addEventListener("change", function () {
      custom.value = custom.value.trim();
      flushScheduledPick();
    });
    actions.appendChild(custom);
    actions.appendChild(el("span", "hint", "Click a place to select it — click again to undo. Or just type a name: typing sets the pick, clearing it removes it."));
    div.appendChild(actions);
    return div;
  }

  function fmtTime(d) {
    return ("0" + d.getHours()).slice(-2) + ":" + ("0" + d.getMinutes()).slice(-2);
  }

  // Lightbox: click a thumbnail to see the photo larger, with
  // prev/next inside the same stop. Closes on the × button, a click
  // outside the photo, or Esc.
  var lightboxState = null; // { photos, index }

  function openLightbox(photos, index) {
    closeLightbox();
    lightboxState = { photos: photos, index: index };
    var overlay = el("div", "lightbox");
    overlay.id = "lightbox";
    overlay.addEventListener("click", function (e) {
      if (e.target === overlay) closeLightbox();
    });
    var content = el("div", "lightbox-content");
    var close = el("button", "lightbox-close", "×");
    close.setAttribute("aria-label", "Close");
    close.addEventListener("click", closeLightbox);
    var media = el("div", "lightbox-media");
    media.id = "lightbox-media";
    var caption = el("p", "lightbox-caption");
    caption.id = "lightbox-caption";
    var prev = el("button", "lightbox-nav prev", "‹");
    prev.setAttribute("aria-label", "Previous photo");
    prev.addEventListener("click", function (e) { e.stopPropagation(); stepLightbox(-1); });
    var next = el("button", "lightbox-nav next", "›");
    next.setAttribute("aria-label", "Next photo");
    next.addEventListener("click", function (e) { e.stopPropagation(); stepLightbox(1); });
    content.appendChild(close);
    content.appendChild(prev);
    content.appendChild(media);
    content.appendChild(next);
    content.appendChild(caption);
    overlay.appendChild(content);
    document.body.appendChild(overlay);
    document.addEventListener("keydown", lightboxKeys);
    showLightboxPhoto();
  }

  function showLightboxPhoto() {
    if (!lightboxState) return;
    var photo = lightboxState.photos[lightboxState.index];
    var media = document.getElementById("lightbox-media");
    media.innerHTML = "";
    if (photo.isVideo && photo.video) {
      var video = document.createElement("video");
      video.src = photo.video;
      video.poster = photo.thumb;
      video.controls = true;
      video.autoplay = true;
      video.playsInline = true;
      media.appendChild(video);
    } else {
      var img = document.createElement("img");
      img.src = photo.thumb + "?size=large";
      img.alt = photo.name;
      media.appendChild(img);
    }
    var caption = photo.name + " · " + fmtTime(new Date(photo.taken));
    if (photo.isVideo && photo.durationSec) caption += " · " + fmtDuration(photo.durationSec);
    document.getElementById("lightbox-caption").textContent =
      caption + " (" + (lightboxState.index + 1) + " of " + lightboxState.photos.length + ")";
  }

  function fmtDuration(sec) {
    var m = Math.floor(sec / 60);
    var s = Math.floor(sec % 60);
    return m + ":" + ("0" + s).slice(-2);
  }

  function stepLightbox(delta) {
    if (!lightboxState) return;
    var n = lightboxState.photos.length;
    lightboxState.index = (lightboxState.index + delta + n) % n;
    showLightboxPhoto();
  }

  function lightboxKeys(e) {
    if (!lightboxState) return;
    if (e.key === "Escape") closeLightbox();
    else if (e.key === "ArrowLeft") stepLightbox(-1);
    else if (e.key === "ArrowRight") stepLightbox(1);
  }

  function closeLightbox() {
    if (!lightboxState) return;
    lightboxState = null;
    var overlay = document.getElementById("lightbox");
    if (overlay) overlay.remove();
    document.removeEventListener("keydown", lightboxKeys);
  }

  // Live typing posts picks on a short debounce, so typing in a box
  // is the pick without a separate button. The detail re-renders on
  // every post, which would drop focus mid-word, so postPick restores
  // it. Posts are sequenced: if a newer pick is sent while an older
  // one is still in flight, the older response is ignored, so a fast
  // type-then-click can't leave the UI showing a stale pick.
  var pickSeq = 0;
  var pickTimer = null;
  var pendingPick = null;

  function schedulePick(folderId, clusterIndex, body, focusId) {
    pendingPick = { folderId: folderId, clusterIndex: clusterIndex, body: body, focusId: focusId };
    if (pickTimer) clearTimeout(pickTimer);
    pickTimer = setTimeout(function () {
      pickTimer = null;
      var p = pendingPick;
      pendingPick = null;
      if (p) postPick(p.folderId, p.clusterIndex, p.body, p.focusId);
    }, 350);
  }

  function cancelScheduledPick() {
    if (pickTimer) { clearTimeout(pickTimer); pickTimer = null; }
    pendingPick = null;
  }

  function flushScheduledPick() {
    if (!pendingPick) return;
    var p = pendingPick;
    cancelScheduledPick();
    postPick(p.folderId, p.clusterIndex, p.body, p.focusId);
  }

  function postPick(folderId, clusterIndex, body, focusId) {
    var seq = ++pickSeq;
    body.cluster = clusterIndex;
    api("/api/folders/" + folderId + "/pick", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body)
    }).then(function (detail) {
      if (seq !== pickSeq) return; // superseded by a newer pick
      renderUsage(detail.usage);
      // The re-render rebuilds every input from the server's stored
      // (trimmed) values. If the user is still typing in a text
      // field, keep their text as-is — otherwise a trailing space
      // they just typed is eaten mid-word when the round-trip comes
      // back. Trimming happens on blur, not mid-typing. Keep the
      // caret where it was, too: rebuilding the field and dropping
      // the caret at the end mid-edit is jarring when editing the
      // middle of a name.
      var active = document.activeElement;
      var activeId = null;
      var activeValue = null;
      var activeStart = null;
      var activeEnd = null;
      if (active && active.tagName === "INPUT" && active.type === "text") {
        activeId = active.id;
        activeValue = active.value;
        try { activeStart = active.selectionStart; activeEnd = active.selectionEnd; } catch (e) {}
      }
      currentDetail = detail;
      renderDetail(detail);
      var t = null;
      if (activeId) {
        t = document.getElementById(activeId);
        if (t) t.value = activeValue;
      } else if (focusId) {
        t = document.getElementById(focusId);
      }
      if (t) {
        t.focus();
        if (t.setSelectionRange) {
          try {
            // The field being typed in keeps its caret position
            // (clamped to the value length); a field just given
            // focus starts at the end, as before.
            var pos = activeStart === null ? t.value.length : Math.min(activeStart, t.value.length);
            var end = activeEnd === null ? pos : Math.min(activeEnd, t.value.length);
            t.setSelectionRange(pos, end);
          } catch (e) {}
        }
      }
    }).catch(function (err) {
      showError(err.message);
    });
  }

  function postResearch(folderId, clusterIndex, count) {
    api("/api/folders/" + folderId + "/research", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ cluster: clusterIndex, count: count })
    }).then(function (detail) {
      currentDetail = detail;
      renderDetail(detail);
      renderUsage(detail.usage);
    }).catch(function (err) {
      showError(err.message);
    });
  }

  function confirmRename(folderId, editedName) {
    api("/api/folders/" + folderId + "/confirm", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ name: editedName })
    }).then(function (result) {
      // The rename may have adjusted the name — a slash replaced,
      // or an over-long name shortened. Say so after the next
      // folder opens: showing it before would be wiped by that
      // folder's render, which is how the old message never
      // reached anyone.
      var note = null;
      if (result.sanitized) {
        note = "Folder names can't contain /, so it was saved as: " + result.newName;
      } else if (result.truncated) {
        note = "That name was over 255 bytes, so it was shortened to: " + result.newName;
      }
      return loadState().then(function (state) {
        var next = state.folders.find(function (f) { return f.status === "pending"; });
        if (next) return openFolder(next.id);
        document.getElementById("detail").innerHTML = "";
        document.getElementById("detail").appendChild(el("p", "hint", "Renamed to “" + result.newName + "”."));
      }).then(function () {
        if (note) showNote(note);
      });
    }).catch(function (err) {
      showError(err.message, true);
    });
  }

  function skipFolder(folderId) {
    api("/api/folders/" + folderId + "/skip", { method: "POST" }).then(function () {
      return loadState().then(function (state) {
        var next = state.folders.find(function (f) { return f.status === "pending"; });
        if (next) return openFolder(next.id);
        document.getElementById("detail").innerHTML = "";
      });
    }).catch(function (err) {
      showError(err.message, true);
    });
  }

  var doneBox = document.getElementById("done");
  document.getElementById("done-dismiss").addEventListener("click", dismissDone);
  document.getElementById("done-close").addEventListener("click", dismissDone);
  doneBox.addEventListener("click", function (e) {
    if (e.target === doneBox) dismissDone();
  });

  document.getElementById("refresh").addEventListener("click", function () {
    refreshFolders();
  });

  loadState().catch(function (err) {
    document.getElementById("detail").innerHTML = "";
    document.getElementById("detail").appendChild(el("p", "error", "Could not reach the server: " + err.message));
  });
})();
