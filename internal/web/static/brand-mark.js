/* Load synchronously in the shared head, after theme.js and the icon link.
 * Picks one of the four logos at random for this browser. Reloads and
 * navigation keep it. A hard reload (Ctrl+Shift+R) picks a different one. It
 * only counts if a page has noted a ready service worker since the last page
 * load that bypassed or lacked one; otherwise the logo stays.
 * CSS shows the picked mark and the tab icon follows. Without this script the
 * page keeps its default, Leaf roof. Installed icons always show Leaf roof.
 */
(() => {
  'use strict';
  const marks = ['nested', 'cat', 'leaf', 'pair'];
  const key = 'household-brand-mark';
  const workerKnown = `${key}-worker`;

  function read(name) {
    try {return window.localStorage.getItem(name);} catch {return null;}
  }

  function write(name, value) {
    try {window.localStorage.setItem(name, value);} catch {}
  }

  // A hard reload bypasses the service worker, so its page has no controller.
  // Pages also lack one while there is no worker: on a first visit, or after the
  // browser dropped or blocked it. A missing controller therefore only means a
  // hard reload when the page was reloaded and an earlier page had a worker.
  // Each page without a controller forgets the worker until it is ready again,
  // so a worker that is gone cannot make every reload look like a hard one.
  function isHardReload() {
    if (navigator.serviceWorker?.controller) return false;
    const known = read(workerKnown) === '1';
    write(workerKnown, '0');
    return known && performance.getEntriesByType('navigation')[0]?.type === 'reload';
  }

  // Shows only what is stored. Without storage the default stays, because
  // otherwise every page would show another logo.
  function showStored() {
    const mark = read(key);
    if (!marks.includes(mark)) return;
    document.documentElement.dataset.brandMark = mark;
    const icon = document.querySelector('link[rel="icon"]');
    if (icon) icon.href = icon.dataset[mark];
  }

  const last = read(key);
  if (isHardReload() || !marks.includes(last)) {
    const others = marks.filter(name => name !== last);
    write(key, others[Math.floor(Math.random() * others.length)]);
  }
  showStored();

  // On a first visit and after signing out the worker starts later than this
  // script. From the moment it is noted here a hard reload counts; an earlier
  // one keeps the logo.
  navigator.serviceWorker?.ready.then(() => write(workerKnown, '1'), () => {});
  // Other open tabs, and pages that return from the back/forward cache, follow
  // a pick made elsewhere.
  window.addEventListener('storage', event => {if (event.key === key) showStored();});
  window.addEventListener('pageshow', event => {if (event.persisted) showStored();});
})();
