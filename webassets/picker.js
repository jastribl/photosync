// Shared Picker behavior for the photosync pages (Sort, Album
// diff, Label): opening the Picker tab inside the click gesture
// (blank tab first, navigated once the session exists — opening
// after the fetch loses the gesture to popup blockers, and
// "noopener" severs the opener, which stops the Picker's
// /autoclose from closing its own tab), the waiting line with its
// fallback link, and the next-check countdown text.
window.PhotosyncPicker = (function () {
  function esc(s) {
    return String(s == null ? "" : s).replace(/[&<>"]/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c];
    });
  }

  // openTab opens the blank Picker tab synchronously in the click;
  // null when the popup blocker stopped it (the waiting line's
  // "Open the Picker" link is the fallback then).
  function openTab() {
    try {
      return window.open("", "_blank");
    } catch (e) {
      return null;
    }
  }

  // navigate sends an opened tab to the Picker URL. With fallback
  // elements (album diff), a blocked tab shows the fallback link
  // instead.
  function navigate(tab, pickerUri, linkEl, pickerEl) {
    if (tab) {
      tab.location.href = pickerUri;
    } else if (linkEl && pickerEl) {
      linkEl.href = pickerUri;
      pickerEl.hidden = false;
    }
  }

  function closeTab(tab) {
    if (tab) tab.close();
  }

  // countdownText is the waiting line's next-check countdown,
  // derived from the next poll time so it runs 3, 2, 1, 0 in step
  // with the poll.
  function countdownText(nextCheckAt) {
    const left = Math.max(0, Math.ceil((nextCheckAt - Date.now()) / 1000));
    return "Next check in " + left + "s…";
  }

  // waitingHTML is the waiting line's inner markup: spinner,
  // "Waiting for the pick…", the countdown slot (data-pick-countdown,
  // valued with countdownKey when several picks wait at once), and
  // the fallback link (no rel="noopener" — it would stop
  // /autoclose closing the tab).
  function waitingHTML(pickerUri, countdownKey) {
    const attr = countdownKey === undefined
      ? "data-pick-countdown"
      : 'data-pick-countdown="' + esc(countdownKey) + '"';
    return '<span class="spinner" aria-hidden="true"></span>Waiting for the pick… ' +
      "<span " + attr + "></span> " +
      '<a href="' + esc(pickerUri || "") + '" target="_blank">Open the Picker ↗</a>';
  }

  // fetchingHTML is the downloading line's inner markup.
  function fetchingHTML() {
    return '<span class="spinner" aria-hidden="true"></span>Your pick is ready — fetching…';
  }

  return { openTab, navigate, closeTab, countdownText, waitingHTML, fetchingHTML };
})();
