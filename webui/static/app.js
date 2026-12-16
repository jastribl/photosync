// Suggestnames web UI: plain JS, no build step. The server holds the
// clusters; naming picks live here. For a todo (bare-date) folder
// they persist in localStorage keyed by root + folder, so they
// survive a server restart mid-naming. For an already-named folder
// edits are session-only: refresh/navigation re-derives picks from
// the folder name, discarding unconfirmed edits (Dec 13, 2026).
// Picks are sent back only with the confirm request, and stored
// picks are cleared once a folder becomes named/confirmed.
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
  // currentPicks is the open folder's picks, aligned with its
  // clusters. It starts from the server's derived starting picks,
  // overlaid with any picks stored in localStorage for this root +
  // folder whose cluster keys still match.
  var currentPicks = [];

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = text;
    return n;
  }

  function api(path, options) {
    return fetch(path, options).then(function (resp) {
      return resp.json().then(function (body) {
        // Folder loads and re-searches consume Places/Geocoding
        // quota; refresh the header bars right away instead of
        // waiting for a poll (there is none).
        var method = (options && options.method) || "GET";
        if ((method !== "GET" || path.indexOf("/api/folders/") === 0) &&
            window.photosyncRefreshQuotas) {
          window.photosyncRefreshQuotas();
        }
        if (!resp.ok) throw new Error(body.error || ("request failed: " + resp.status));
        return body;
      });
    });
  }

  // The key includes the folder's content signature: the working
  // root is normally the same path ("to sort") with different
  // pictures each batch, so same root + same folder name with
  // different photos must start clean, never inherit stale picks.
  function picksStoragePrefix(d) {
    return "photosync-naming-picks:v1:" + (d.root || "") + "\n" + d.id + "\n";
  }

  function picksStorageKey(d) {
    return picksStoragePrefix(d) + (d.contentSig || "");
  }

  // pruneOrphanedPicks drops stored picks for this root + folder
  // under other content signatures — dead batches whose photos are
  // gone — so localStorage does not accumulate them.
  function pruneOrphanedPicks(d) {
    var prefix = picksStoragePrefix(d);
    var current = picksStorageKey(d);
    try {
      var dead = [];
      for (var i = 0; i < window.localStorage.length; i++) {
        var key = window.localStorage.key(i);
        if (key && key.indexOf(prefix) === 0 && key !== current) dead.push(key);
      }
      dead.forEach(function (key) { window.localStorage.removeItem(key); });
    } catch (e) {}
  }

  // isNamedFolder: the folder already carries a description after
  // its date, so its picks derive from the name and edits to them
  // are session-only (never persisted).
  function isNamedFolder(d) {
    return d.name !== d.date;
  }

  // overlayStoredPicks sets currentPicks for a freshly loaded detail:
  // stored picks win per cluster, but only for a todo folder, only
  // when the folder name is unchanged since they were stored (a hand
  // rename invalidates them, as it did server-side) and the cluster
  // key still matches (the stop's photos are the same). Anything
  // else falls back to the server's derived starting pick for that
  // cluster. A named folder's stored picks (from before it was
  // named, or an older build) are cleared, never overlaid.
  // sessionPicks (re-search) overlays the in-session picks by
  // cluster key instead, so session-only edits survive a re-search.
  function overlayStoredPicks(d, sessionPicks) {
    currentPicks = (d.picks || []).slice();
    pruneOrphanedPicks(d);
    if (sessionPicks) {
      (d.clusters || []).forEach(function (cluster, i) {
        var pick = sessionPicks[cluster.key];
        if (pick && pick.mode) currentPicks[i] = pick;
      });
      return;
    }
    if (isNamedFolder(d)) {
      clearStoredPicks(d);
      return;
    }
    if (!d.contentSig) return;
    var raw = null;
    try { raw = window.localStorage.getItem(picksStorageKey(d)); } catch (e) {}
    if (!raw) return;
    var stored = null;
    try { stored = JSON.parse(raw); } catch (e) {}
    if (!stored || stored.name !== d.name || !stored.picks) {
      try { window.localStorage.removeItem(picksStorageKey(d)); } catch (e) {}
      return;
    }
    (d.clusters || []).forEach(function (cluster, i) {
      var pick = stored.picks[cluster.key];
      if (pick && pick.mode) currentPicks[i] = pick;
    });
  }

  function storePicks(d) {
    if (isNamedFolder(d)) {
      // Session-only edits: nothing persists, and any stored picks
      // from before the folder was named are dropped.
      clearStoredPicks(d);
      return;
    }
    if (!d.contentSig) return;
    var byKey = {};
    (d.clusters || []).forEach(function (cluster, i) {
      byKey[cluster.key] = currentPicks[i] || { mode: "none" };
    });
    try {
      window.localStorage.setItem(picksStorageKey(d),
        JSON.stringify({ name: d.name, picks: byKey }));
    } catch (e) {}
  }

  function clearStoredPicks(d) {
    try { window.localStorage.removeItem(picksStorageKey(d)); } catch (e) {}
  }

  // proposedName mirrors the server's composition (dedup, slash
  // replacement) for display; the server re-composes and caps at
  // confirm, so the byte cap is not duplicated here.
  function proposedName(d) {
    var seen = {};
    var names = [];
    currentPicks.forEach(function (pick) {
      if (!pick || (pick.mode !== "place" && pick.mode !== "custom" && pick.mode !== "edited")) return;
      var name = (pick.name || "").trim().replace(/\//g, " - ");
      if (!name || seen[name]) return;
      seen[name] = true;
      names.push(name);
    });
    return names.length ? d.date + " - " + names.join(", ") : "";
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


  function loadState() {
    return api("/api/state").then(function (state) {
      var gate = state.gate || {};
      if (window.photosyncUpdateStepGate) window.photosyncUpdateStepGate(gate);
      // Gating is dynamic: loose pictures reappearing in the root
      // sends naming back to the sort step.
      if (!gate.nameEnabled) {
        window.location.href = gate.earliest || "/sort";
        return state;
      }
      var folders = state.folders || [];
      renderFolders(folders);
      var done = doneCount(folders);
      document.getElementById("progress").textContent =
        done + " of " + state.folders.length + " folders done";
      // Continue goes to the next step: album diff (step 3) —
      // never gated, so always enabled.
      var cont = document.getElementById("done-continue");
      if (cont) {
        cont.classList.remove("disabled");
        cont.removeAttribute("aria-disabled");
        cont.removeAttribute("title");
        cont.setAttribute("href", "/albumdiff/");
        cont.textContent = "Continue to album diff \u2192";
      }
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

  // Refresh re-reads the folders from disk and re-renders the list.
  // The folder on screen is re-opened after the refresh, so a photo
  // moved between folders shows up in its new place: a folder whose
  // contents did not change re-opens from its cache (no new Places
  // calls), one whose contents changed reloads and re-searches. A
  // name being typed in the name box is kept across the re-open.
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
      overlayStoredPicks(detail);
      renderDetail(detail);
      scrollMainToTop();
      return loadState();
    }).catch(function (err) {
      showError(err.message);
    });
  }

  function scrollMainToTop() {
    // The detail pane is its own scroll region inside the shell
    // (the page itself never scrolls), so scroll the pane. Called
    // when a new folder opens, so the next folder starts at the
    // top instead of wherever the last one ended.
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
    // Preserve the scroll position across a same-folder
    // re-render (pick, 5/10/20 re-search): emptying the pane
    // collapses its height, so the browser clamps scrollTop to
    // 0 and the page jumps to the top (Justin, Dec 15, 2026).
    // A fresh folder still starts at the top — openFolder
    // scrolls there explicitly.
    var keptScroll = fresh ? 0 : detail.scrollTop;
    detail.innerHTML = "";
    detail.appendChild(el("h2", null, d.name));
    if (d.loadErr) {
      detail.appendChild(el("p", "error", "Could not load this folder: " + d.loadErr));
      detail.scrollTop = keptScroll;
      return;
    }
    if (d.status === "no-gps") {
      detail.appendChild(el("p", null, "No photo in this folder has GPS data, so there is nothing to look up. Name it by hand below — every date folder needs a name before labelling."));
    }
    if (d.status === "empty") {
      detail.appendChild(el("p", null, "This folder has no photos. Name it by hand below — every date folder needs a name before labelling."));
    }
    // Skipped folders reopen like pending ones: opening one puts
    // it back in the queue (the server flips it to pending), so
    // there is no separate skipped view — the editor below is
    // how a skipped folder gets worked on again.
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
    } else if (proposedName(d)) {
      input.value = proposedName(d);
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
    confirm.disabled = (d.status === "pending" && !proposedName(d)) ||
      ((d.status === "no-gps" || d.status === "empty") && input.value.trim() === d.date + " -");
    input.addEventListener("input", function () {
      if (d.status === "no-gps" || d.status === "empty") {
        confirm.disabled = input.value.trim() === d.date + " -" || input.value.trim() === d.date;
      }
    });
    confirm.addEventListener("click", function () {
      confirmRename(d.id, input.value);
    });
    var skip = el("button", null, "Skip this folder");
    skip.addEventListener("click", function () { skipFolder(d.id); });
    actions.appendChild(confirm);
    actions.appendChild(skip);
    box.appendChild(actions);
    detail.appendChild(box);
    detail.scrollTop = keptScroll;
  }


  // Multi-pin cluster maps (Maps JavaScript API, Dec 14, 2026 —
  // replaced the single-pin Embed preview Justin found not
  // useful): one map per stop with every candidate pin plus the
  // cluster-average pin; hovering/focusing a candidate highlights
  // its pin, hovering a pin shows its name (the cluster pin shows
  // the stop's near label), clicking a candidate pin selects it
  // exactly like clicking its list row, and the picked
  // candidate's pin is distinct. The API
  // loads lazily once per page, only when a folder with stops
  // opens; maps are cached per stop and reattached on re-render
  // so picks never recount a map load. No key, or the API not
  // enabled (gm_authFailure), hides the maps — naming unchanged.
  var mapsJS = { state: "idle", waiters: [], byKey: {}, pendingLoads: 0, loadTimer: null };
  // Tight fit around the pins shown: minimal padding on all
  // sides (Justin, Dec 14, 2026: 24px read too far out), refit
  // only when the candidate set changes (5/10/20 re-search).
  // maxZoom caps single/coincident pins short of street level.
  var MAP_FIT_PADDING = 8;
  var MAP_MAX_ZOOM = 18;

  // Full-width maps resize with the window; Google needs an
  // explicit resize trigger or tiles grey out. Center/zoom are
  // preserved — resizing never moves the viewport.
  var mapsResizeTimer = null;
  window.addEventListener("resize", function () {
    if (mapsResizeTimer) clearTimeout(mapsResizeTimer);
    mapsResizeTimer = setTimeout(function () {
      mapsResizeTimer = null;
      if (mapsJS.state !== "ready") return;
      Object.keys(mapsJS.byKey).forEach(function (k) {
        var entry = mapsJS.byKey[k];
        if (!entry.map || !entry.box.isConnected) return;
        var center = entry.map.getCenter && entry.map.getCenter();
        google.maps.event.trigger(entry.map, "resize");
        if (center && entry.map.setCenter) entry.map.setCenter(center);
      });
    }, 150);
  });

  function ensureMapsJS(key, cb) {
    if (mapsJS.state === "ready") { cb(true); return; }
    if (mapsJS.state === "failed") { cb(false); return; }
    mapsJS.waiters.push(cb);
    if (mapsJS.state === "loading") return;
    mapsJS.state = "loading";
    window.__photosyncMapsReady = function () {
      mapsJS.state = "ready";
      mapsJS.waiters.splice(0).forEach(function (w) { w(true); });
    };
    window.gm_authFailure = function () {
      mapsJS.state = "failed";
      document.querySelectorAll(".cluster-map").forEach(function (box) { box.remove(); });
      mapsJS.waiters.splice(0).forEach(function (w) { w(false); });
    };
    var script = document.createElement("script");
    script.src = "https://maps.googleapis.com/maps/api/js?key=" +
      encodeURIComponent(key) + "&v=weekly&loading=async&callback=__photosyncMapsReady";
    script.async = true;
    script.onerror = function () { window.gm_authFailure(); };
    document.head.appendChild(script);
  }

  // Map loads tally server-side (quotas card + header bar); report creations
  // in one debounced post per batch.
  function reportMapLoads(n) {
    mapsJS.pendingLoads += n;
    if (mapsJS.loadTimer) clearTimeout(mapsJS.loadTimer);
    mapsJS.loadTimer = setTimeout(function () {
      var count = mapsJS.pendingLoads;
      mapsJS.pendingLoads = 0;
      mapsJS.loadTimer = null;
      fetch("/api/maps-js/load", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ count: count })
      }).then(function () {
        if (window.photosyncRefreshQuotas) window.photosyncRefreshQuotas();
      }).catch(function () { /* tally only; never block naming */ });
    }, 300);
  }

  // Trial (Dec 14, 2026, Justin): Google's classic teardrop
  // place pins instead of our custom dots — blue candidates,
  // green picked, orange hover, red cluster-average (the
  // default Google pin; the hosted set has no white/grey).
  // Kept in this one function so reverting to dots is a
  // single-commit revert.
  function pinIcon(kind) {
    var styles = {
      center: { file: "red-dot", size: 32 },
      candidate: { file: "blue-dot", size: 28 },
      picked: { file: "green-dot", size: 36 },
      pickedHover: { file: "green-dot", size: 42 },
      hover: { file: "orange-dot", size: 42 }
    };
    var s = styles[kind];
    return {
      url: "https://maps.google.com/mapfiles/ms/icons/" + s.file + ".png",
      scaledSize: new google.maps.Size(s.size, s.size),
      // Pin tip at the position; name label above the pin head.
      anchor: new google.maps.Point(s.size / 2, s.size),
      labelOrigin: new google.maps.Point(s.size / 2, 0)
    };
  }

  var darkMapStyles = [
    { elementType: "geometry", stylers: [{ color: "#1f2937" }] },
    { elementType: "labels.text.stroke", stylers: [{ color: "#111827" }] },
    { elementType: "labels.text.fill", stylers: [{ color: "#9ca3af" }] },
    { featureType: "road", elementType: "geometry", stylers: [{ color: "#374151" }] },
    { featureType: "water", elementType: "geometry", stylers: [{ color: "#0f2a44" }] },
    { featureType: "poi", elementType: "labels", stylers: [{ visibility: "off" }] }
  ];

  function validPin(lat, lng) {
    return typeof lat === "number" && typeof lng === "number" &&
      isFinite(lat) && isFinite(lng) && !(lat === 0 && lng === 0) &&
      Math.abs(lat) <= 90 && Math.abs(lng) <= 180;
  }

  // clusterMap returns {box, highlight, restore} for one stop, or
  // null when maps are unavailable (no key / no center).
  function clusterMap(d, cluster, candidates, pick, onPinPick) {
    if (!d.mapsApiKey || !validPin(cluster.centerLat, cluster.centerLong)) return null;
    var cacheKey = d.id + "|" + cluster.key;
    var entry = mapsJS.byKey[cacheKey];
    if (!entry) {
      var box = el("div", "cluster-map");
      var canvas = el("div", "cluster-map-canvas");
      canvas.setAttribute("role", "img");
      canvas.setAttribute("aria-label", "Map of stop " + (cluster.index + 1) +
        " with candidate places pinned");
      box.appendChild(canvas);
      entry = mapsJS.byKey[cacheKey] = {
        box: box, canvas: canvas, map: null, markers: [], sig: ""
      };
    }
    // Markers are cached across re-renders; keep the click
    // callback and center label current so a pin click always
    // acts on the latest render's pick state.
    entry.onPinPick = onPinPick;
    entry.centerLabel = cluster.nearLabel || "Average photo location";
    // Latest candidates/pick on the entry: cached markers'
    // listeners close over an older render's highlight/restore,
    // so those must read current state from here, not the closure.
    entry.candidates = candidates;
    entry.pick = pick;
    function isPicked(cand) {
      var p = entry.pick || { mode: "none" };
      return (p.mode === "place" && p.name === cand.name) ||
        (p.mode === "edited" && p.place === cand.name);
    }
    function baseKind(i) { return isPicked(entry.candidates[i]) ? "picked" : "candidate"; }
    function pinLabel(text) {
      return {
        text: text, color: "#111827", fontSize: "12px",
        fontWeight: "bold", className: "cluster-pin-label"
      };
    }
    // refreshPins repaints icons/labels from current pick +
    // hover state. It never touches the map viewport.
    function refreshPins() {
      if (entry.centerMarker) entry.centerMarker.setLabel(null);
      entry.markers.forEach(function (marker, i) {
        if (!marker) return;
        marker.setIcon(pinIcon(baseKind(i)));
        marker.setLabel(null);
        marker.setZIndex(baseKind(i) === "picked" ? 20 : 10);
      });
      var hovered = entry.markers[entry.hoverIndex];
      if (hovered) {
        // Hovered picked pin stays green (selection confirmed)
        // but enlarges with its label like any hover.
        hovered.setIcon(pinIcon(
          baseKind(entry.hoverIndex) === "picked" ? "pickedHover" : "hover"));
        hovered.setLabel(pinLabel(entry.candidates[entry.hoverIndex].name));
        hovered.setZIndex(999);
      }
    }
    function restore() {
      entry.hoverIndex = null;
      refreshPins();
    }
    function highlight(i) {
      if (!entry.markers[i]) return;
      entry.hoverIndex = i;
      refreshPins();
    }
    function build() {
      var dark = document.documentElement.dataset.theme !== "light";
      if (!entry.map) {
        entry.map = new google.maps.Map(entry.canvas, {
          center: { lat: cluster.centerLat, lng: cluster.centerLong },
          zoom: 16,
          maxZoom: MAP_MAX_ZOOM,
          styles: dark ? darkMapStyles : [],
          // Preview map: a pin click must never move the
          // viewport, and double-click zoom reads as the map
          // jumping around while picking.
          disableDoubleClickZoom: true,
          mapTypeControl: false,
          streetViewControl: false,
          fullscreenControl: false
        });
        reportMapLoads(1);
      } else if (entry.map.setOptions) {
        entry.map.setOptions({ styles: dark ? darkMapStyles : [] });
      }
      // Rebuild markers + refit bounds only when the candidate
      // set changed (re-search). A pick change just repaints pin
      // icons — refitting on select made the map zoom in and
      // back out on every pin click (Dec 14, 2026). The map
      // itself is reused either way, so no new load.
      var sig = cluster.centerLat + "," + cluster.centerLong + "|" +
        candidates.map(function (c) {
          return c.name + "@" + c.lat + "," + c.long;
        }).join("|");
      if (sig === entry.sig) { refreshPins(); return; }
      entry.sig = sig;
      entry.markers.forEach(function (m) { if (m) m.setMap(null); });
      if (entry.centerMarker) entry.centerMarker.setMap(null);
      entry.centerMarker = new google.maps.Marker({
        map: entry.map,
        position: { lat: cluster.centerLat, lng: cluster.centerLong },
        icon: pinIcon("center"),
        zIndex: 30
      });
      entry.centerMarker.centerPin = true;
      // Hovering the cluster pin names the stop (its near label);
      // clicking it is a no-op.
      entry.centerMarker.addListener("mouseover", function () {
        entry.centerMarker.setLabel(pinLabel(entry.centerLabel));
      });
      entry.centerMarker.addListener("mouseout", function () {
        entry.centerMarker.setLabel(null);
      });
      var bounds = new google.maps.LatLngBounds();
      bounds.extend(entry.centerMarker.getPosition());
      entry.markers = candidates.map(function (cand, i) {
        if (!validPin(cand.lat, cand.long)) return null;
        var marker = new google.maps.Marker({
          map: entry.map,
          position: { lat: cand.lat, lng: cand.long },
          icon: pinIcon(baseKind(i)),
          cursor: "pointer",
          zIndex: baseKind(i) === "picked" ? 20 : 10
        });
        marker.candidateName = cand.name;
        // Pin hover shows the name label (same highlight as list
        // hover); pin click selects exactly like the list row.
        marker.addListener("mouseover", function () { highlight(i); });
        marker.addListener("mouseout", restore);
        marker.addListener("click", function () {
          if (entry.onPinPick) entry.onPinPick(i);
        });
        bounds.extend(marker.getPosition());
        return marker;
      });
      entry.map.fitBounds(bounds, {
        top: MAP_FIT_PADDING, right: MAP_FIT_PADDING,
        bottom: MAP_FIT_PADDING, left: MAP_FIT_PADDING
      });
    }
    ensureMapsJS(d.mapsApiKey, function (ok) {
      if (!ok) { entry.box.remove(); return; }
      // Deferred: on a re-render the box is not attached yet when
      // this runs synchronously (API already ready), and building
      // into a detached canvas sizes the map at zero.
      setTimeout(function () { if (entry.box.isConnected) build(); }, 0);
    });
    return { box: entry.box, highlight: highlight, restore: restore };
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
    if (cluster.nearLabel) {
      div.appendChild(el("p", "hint cluster-near", cluster.nearLabel));
    }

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

    var pick = currentPicks[cluster.index] || { mode: "none" };

    // toggleCandidate is the one select/undo path, shared by the
    // list rows and the map pins so they can never diverge. It
    // reads the current pick fresh (a cached pin's click may land
    // after a later render changed the pick).
    function toggleCandidate(i) {
      var cand = candidates[i];
      var cur = currentPicks[cluster.index] || { mode: "none" };
      var picked = (cur.mode === "place" && cur.name === cand.name) ||
        (cur.mode === "edited" && cur.place === cand.name);
      cancelScheduledPick();
      if (picked) {
        applyPick(d, cluster.index, { mode: "skip" });
      } else {
        applyPick(d, cluster.index, { mode: "place", name: cand.name, place: cand.name });
      }
    }
    function pinPick(i) {
      toggleCandidate(i);
      // Sync the list: bring the row into view and focus it (the
      // focus also re-highlights its pin via the row handler).
      var clusterEls = document.querySelectorAll(".cluster");
      var row = clusterEls[cluster.index] &&
        clusterEls[cluster.index].querySelectorAll(".candidates button")[i];
      if (row) {
        if (row.scrollIntoView) row.scrollIntoView({ block: "nearest" });
        row.focus({ preventScroll: true });
      }
    }

    // Multi-pin map beside the candidates (clusterMap above):
    // every candidate pinned, average photo location distinct,
    // hover highlights, pin click selects. Null when no Maps
    // key — naming unchanged.
    var cmap = clusterMap(d, cluster, candidates, pick, pinPick);

    var body = el("div", "cluster-body");
    var main = el("div", "cluster-main");
    body.appendChild(main);
    if (cmap) body.appendChild(cmap.box);

    if (cluster.lookupErr) {
      main.appendChild(el("p", "error", "Places lookup failed: " + cluster.lookupErr));
    }
    if (candidates.length === 0) {
      if (!cluster.lookupErr) main.appendChild(el("p", null, "No places found nearby."));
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
        meta.appendChild(document.createTextNode(
          cand.isArea ? "reverse-geocoded locality" : cand.distanceM + " m"));
        b.appendChild(meta);
        if (cmap && validPin(cand.lat, cand.long)) {
          b.addEventListener("mouseenter", function () { cmap.highlight(i); });
          b.addEventListener("mouseleave", cmap.restore);
          b.addEventListener("focus", function () { cmap.highlight(i); });
          b.addEventListener("blur", cmap.restore);
        }
        b.addEventListener("click", function () { toggleCandidate(i); });
        row.appendChild(b);
        if (cand.id) {
          // The Maps link sits beside the button, not inside it, so
          // clicking it never picks the place.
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
              schedulePick(d, cluster.index, { mode: "skip" }, edit.id);
            } else if (raw !== pick.name) {
              schedulePick(d, cluster.index, { mode: "edited", place: cand.name, name: raw }, edit.id);
            }
          });
          edit.addEventListener("change", function () {
            edit.value = edit.value.trim();
            flushScheduledPick();
          });
          li.appendChild(edit);
          li.appendChild(el("span", "hint", "Edit the name — it saves as you type; clearing it removes the pick."));
        }
        ul.appendChild(li);
      });
      main.appendChild(ul);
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
    main.appendChild(countBox);

    var actions = el("div", "cluster-actions");
    var custom = el("input");
    custom.type = "text";
    custom.id = "custom-" + cluster.index;
    custom.placeholder = "Or type a place name…";
    custom.value = pick.mode === "custom" ? pick.name : "";
    custom.setAttribute("aria-label", "Type a custom place name");
    custom.addEventListener("input", function () {
      // Never trim while typing — same rule as the edit field.
      var raw = custom.value;
      if (!raw.trim()) {
        schedulePick(d, cluster.index, { mode: "skip" }, custom.id);
      } else if (pick.mode !== "custom" || raw !== pick.name) {
        schedulePick(d, cluster.index, { mode: "custom", name: raw }, custom.id);
      }
    });
    custom.addEventListener("change", function () {
      custom.value = custom.value.trim();
      flushScheduledPick();
    });
    actions.appendChild(custom);
    actions.appendChild(el("span", "hint", "Click a place to select it — click again to undo. Or just type a name: typing sets the pick, clearing it removes it."));
    main.appendChild(actions);
    div.appendChild(body);
    return div;
  }

  function fmtTime(d) {
    return ("0" + d.getHours()).slice(-2) + ":" + ("0" + d.getMinutes()).slice(-2);
  }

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

  // Live typing applies picks on a short debounce, so typing in a
  // box is the pick without a separate button. Applying re-renders
  // the detail, which would drop focus mid-word, so applyPick
  // restores focus and caret. Picks are stored in localStorage on
  // every change; nothing is posted until confirm.
  var pickTimer = null;
  var pendingPick = null;

  function schedulePick(d, clusterIndex, pick, focusId) {
    pendingPick = { detail: d, clusterIndex: clusterIndex, pick: pick, focusId: focusId };
    if (pickTimer) clearTimeout(pickTimer);
    pickTimer = setTimeout(function () {
      pickTimer = null;
      var p = pendingPick;
      pendingPick = null;
      if (p) applyPick(p.detail, p.clusterIndex, p.pick, p.focusId);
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
    applyPick(p.detail, p.clusterIndex, p.pick, p.focusId);
  }

  // validatePickName mirrors the server's rule: a bare y/n is meant
  // for a confirmation, never a place name. The server re-validates
  // at confirm; checking here keeps the old immediate feedback.
  function validatePickName(name) {
    var trimmed = (name || "").trim();
    if (!trimmed) return "type a name first";
    if (["y", "yes", "n", "no"].indexOf(trimmed.toLowerCase()) >= 0) {
      return "that is not a place name";
    }
    return null;
  }

  function applyPick(d, clusterIndex, pick, focusId) {
    if (pick.mode === "custom" || pick.mode === "edited") {
      var err = validatePickName(pick.name);
      if (err) {
        showError(err);
        return;
      }
      // Stored trimmed, as the server stored it; the field being
      // typed in keeps its raw text via the focus restore below.
      pick = { mode: pick.mode, name: pick.name.trim(), place: pick.place };
      if (pick.mode === "custom") delete pick.place;
    }
    currentPicks[clusterIndex] = pick;
    storePicks(d);
    // The re-render rebuilds every input from the stored (trimmed)
    // values. If the user is still typing in a text field, keep
    // their text and caret as-is — otherwise a trailing space they
    // just typed is eaten mid-word. Trimming happens on blur.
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
    renderDetail(d);
    var t = null;
    if (activeId) {
      t = document.getElementById(activeId);
      if (t) t.value = activeValue;
    } else if (focusId) {
      t = document.getElementById(focusId);
    }
    if (t) {
      // preventScroll: the field is already where the user is
      // typing; a plain focus() can yank the pane to it.
      t.focus({ preventScroll: true });
      if (t.setSelectionRange) {
        try {
          var pos = activeStart === null ? t.value.length : Math.min(activeStart, t.value.length);
          var end = activeEnd === null ? pos : Math.min(activeEnd, t.value.length);
          t.setSelectionRange(pos, end);
        } catch (e) {}
      }
    }
  }

  function postResearch(folderId, clusterIndex, count) {
    api("/api/folders/" + folderId + "/research", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ cluster: clusterIndex, count: count })
    }).then(function (detail) {
      var sessionPicks = {};
      (currentDetail.clusters || []).forEach(function (cluster, i) {
        sessionPicks[cluster.key] = currentPicks[i];
      });
      currentDetail = detail;
      overlayStoredPicks(detail, sessionPicks);
      renderDetail(detail);
    }).catch(function (err) {
      showError(err.message);
    });
  }

  function confirmRename(folderId, editedName) {
    flushScheduledPick();
    var d = currentDetail;
    // A just-flushed pick may have changed the proposed name after
    // the click captured the input value; unless the name box was
    // hand-edited, confirm the name the picks now propose.
    if (!nameEdited && proposedName(d)) editedName = proposedName(d);
    var picks = (d.clusters || []).map(function (cluster, i) {
      var pick = currentPicks[i] || { mode: "none" };
      return { clusterKey: cluster.key, mode: pick.mode, name: pick.name || "", place: pick.place || "" };
    });
    api("/api/folders/" + folderId + "/confirm", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ name: editedName, picks: picks })
    }).then(function (result) {
      clearStoredPicks(d);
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
    flushScheduledPick();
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
