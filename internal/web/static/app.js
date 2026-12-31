const _householdText_app_js = (source, ...args) => { const i18n = globalThis.HouseholdI18n; if (i18n) return i18n.t(source, ...args); let index = 0; return args.length ? source.replace(/%%|%[sdv]/g, token => token === '%%' ? '%' : String(args[index++] ?? '')) : source; };
/* Household uses only bundled assets. Private pages are never service-worker cached. */
// Script-built rows use the same bundled outline icons as the templates. The
// sprite address is content-hashed, so the page names it once in a meta tag.
window.HouseholdIcon = name => {
  const ns = 'http://www.w3.org/2000/svg', svg = document.createElementNS(ns, 'svg'), use = document.createElementNS(ns, 'use');
  const sprite = document.querySelector('meta[name="household-icons"]')?.content;
  svg.setAttribute('aria-hidden', 'true');
  if (sprite && /^[a-z0-9-]+$/.test(name)) use.setAttribute('href', sprite + '#' + name);
  svg.append(use);
  return svg;
};
// One confirmation dialog for every binding or destructive decision (DESIGN.md).
// It reuses the page's #confirm-dialog (or builds it on pages without one), names
// the decision in its title, explains the consequence in its body and labels the
// confirming button with the verb. Escape and the cancel button answer no; the
// backdrop never decides. Calls queue, so two decisions never share the dialog.
window.HouseholdConfirm = (() => {
  let queue = Promise.resolve();
  function dialogElement() {
    let dialog = document.getElementById('confirm-dialog');
    if (dialog) return dialog;
    dialog = document.createElement('dialog');
    dialog.id = 'confirm-dialog';
    dialog.setAttribute('aria-labelledby', 'confirm-dialog-title');
    const title = document.createElement('h2'), body = document.createElement('p'), actions = document.createElement('div'), cancel = document.createElement('button'), accept = document.createElement('button');
    title.id = 'confirm-dialog-title';
    body.id = 'confirm-dialog-description';
    actions.className = 'actions';
    cancel.type = 'button';
    cancel.dataset.confirmCancel = '';
    accept.type = 'button';
    accept.id = 'confirm-delete';
    actions.append(cancel, accept);
    dialog.append(title, body, actions);
    document.body.append(dialog);
    return dialog;
  }
  function ask({title, body = '', confirm, cancel, danger = true}) {
    return new Promise(resolve => {
      const dialog = dialogElement(), heading = dialog.querySelector('#confirm-dialog-title'), description = dialog.querySelector('#confirm-dialog-description');
      const accept = dialog.querySelector('#confirm-delete'), dismiss = dialog.querySelector('[data-close],[data-confirm-cancel]'), opener = document.activeElement;
      heading.textContent = title || _householdText_app_js('Bestätigen?');
      description.textContent = body;
      description.hidden = !body;
      if (body) dialog.setAttribute('aria-describedby', description.id); else dialog.removeAttribute('aria-describedby');
      accept.textContent = confirm || _householdText_app_js('Bestätigen');
      accept.className = danger ? 'danger' : 'primary';
      accept.disabled = false;
      dismiss.textContent = cancel || _householdText_app_js('Abbrechen');
      let answer = false, settled = false;
      const restore = () => { if (opener instanceof HTMLElement && opener.isConnected && !opener.matches(':disabled')) opener.focus({preventScroll: true}); };
      // The browser removes `open` at once but fires `close` in a later task, so the question settles as soon as the
      // dialog is closed: a press right after it, or the next queued question, does not wait for the event.
      const settle = () => {
        if (settled || dialog.open) return;
        settled = true;
        accept.removeEventListener('click', yes);
        dismiss.removeEventListener('click', no);
        dialog.removeEventListener('cancel', cancelled);
        dialog.removeEventListener('close', closed);
        restore();
        resolve(answer);
        // A guard may keep its opener disabled until the answer settles; return
        // focus once it is enabled again, unless the page has moved focus since.
        if (document.activeElement !== opener) setTimeout(() => {
          const active = document.activeElement;
          if (!active || active === document.body || active === dialog || dialog.contains(active)) restore();
        });
      };
      const yes = () => { answer = true; dialog.close(); settle(); };
      const no = () => { dialog.close(); settle(); };
      const cancelled = event => { event.preventDefault(); dialog.close(); settle(); };
      // Any other close (Escape without a cancel event, a page-wide close button) settles here. A late `close` from
      // an earlier question finds the dialog open again for this one and is ignored by settle().
      const closed = () => settle();
      accept.addEventListener('click', yes);
      dismiss.addEventListener('click', no);
      dialog.addEventListener('cancel', cancelled);
      dialog.addEventListener('close', closed);
      dialog.showModal();
      // The safe answer has the initial focus, so Enter never confirms by accident.
      dismiss.focus();
    });
  }
  return options => {
    const turn = queue.then(() => ask(options || {}));
    queue = turn.catch(() => false);
    return turn;
  };
})();
// Time zones in copy (DESIGN.md, F-N12): a zone is named only when it differs
// from the device's own zone; otherwise it is implied. `suffix` returns the
// zone between `before` and `after`, or nothing.
window.HouseholdZone = {
  note(zone) { const name = String(zone || ''); let device = ''; try { device = Intl.DateTimeFormat().resolvedOptions().timeZone || ''; } catch { device = ''; } return name && name !== device ? name : ''; },
  suffix(zone, before = ' · ', after = '') { const name = window.HouseholdZone.note(zone); return name ? before + name + after : ''; },
};

// Pending-state pattern (DESIGN.md): a write shows its state where it started.
// "Wird gespeichert …" appears at once; a failed write says whether it is
// certainly not saved (5xx: the server rolled back) or unconfirmed (no answer)
// and is sent again unchanged, with its idempotency key, never as a new change.
window.HouseholdPending = {
  label: state => state === 'saving' ? _householdText_app_js('Wird gespeichert …') : state === 'unclear' ? _householdText_app_js('Nicht bestätigt. Vielleicht schon gespeichert.') : _householdText_app_js('Nicht gespeichert.'),
  retryLabel: state => state === 'unclear' ? _householdText_app_js('Erneut senden') : _householdText_app_js('Erneut versuchen'),
  // A request without an HTTP status (network failure, timeout) or a gateway
  // error is unclear; another server error rolled back and is retryable;
  // refusals and conflicts keep their own handling.
  outcome: error => { const status = Number(error?.status) || 0; return status === 0 || status === 502 || status === 504 ? 'unclear' : status >= 500 ? 'failed' : null; },
  // Review slip (DESIGN.md): an unclear answer to a binding change is resolved
  // only by sending the same submission again (same URL, key and body), never a
  // submission rebuilt from the form. `repeat` receives the button and resolves
  // to true when the outcome is settled; the notice then disappears.
  unclearTitle: () => _householdText_app_js('Ergebnis unklar'),
  unclearText: () => _householdText_app_js('Die Verbindung brach ab, bevor eine Antwort kam. Vielleicht wurde schon gespeichert. Wiederholen sendet dieselbe Übermittlung noch einmal und legt nichts doppelt an. Ändern geht erst wieder, wenn das Ergebnis feststeht.'),
  repeatLabel: () => _householdText_app_js('Gleiche Übermittlung wiederholen'),
  slipUnclear(host, repeat) {
    host.querySelector(':scope > .slip-unclear')?.remove();
    const box = document.createElement('div'), title = document.createElement('h3'), text = document.createElement('p'), button = document.createElement('button');
    box.classList.add('notice', 'slip-unclear'); box.setAttribute('role', 'alert'); box.tabIndex = -1;
    title.textContent = window.HouseholdPending.unclearTitle();
    text.textContent = window.HouseholdPending.unclearText();
    button.type = 'button'; button.className = 'primary'; button.textContent = window.HouseholdPending.repeatLabel();
    button.addEventListener('click', async () => {
      if (button.getAttribute('aria-busy') === 'true') return;
      window.HouseholdPending.busy(button, true);
      try { if (await repeat(button)) box.remove(); } finally { window.HouseholdPending.busy(button, false); }
    });
    box.append(title, text, button); host.append(box); box.focus();
    return box;
  },
  // Marks the control that started a write without disabling it, so keyboard
  // focus stays on it; callers ignore repeated presses in code.
  busy(control, on) {
    if (!(control instanceof HTMLElement)) return;
    if (on) { control.setAttribute('aria-busy', 'true'); control.setAttribute('aria-disabled', 'true'); }
    else { control.removeAttribute('aria-busy'); control.removeAttribute('aria-disabled'); }
  },
};
// A focused destination in the scrolling phone bar stays fully in view when the
// viewport changes (rotation), so its whole 44px target remains reachable (F-N19).
addEventListener('resize', () => {
  const link = document.activeElement;
  if (link instanceof HTMLElement && link.parentElement?.classList.contains('mobile-nav')) link.scrollIntoView({block: 'nearest', inline: 'nearest'});
});
// Backdrop policy (DESIGN.md): only dialogs marked data-light-dismiss (the
// navigation tray and the appearance picker) close when a press starts and ends
// on the backdrop. Their one input is the appearance choice, so they stay open
// while anything in them is unsaved ([data-unsaved]) or saving (aria-busy).
(() => {
  let started = null;
  const outside = (dialog, event) => {
    const box = dialog.getBoundingClientRect();
    return event.clientX < box.left || event.clientX > box.right || event.clientY < box.top || event.clientY > box.bottom;
  };
  const light = target => target instanceof HTMLDialogElement && target.open && target.hasAttribute('data-light-dismiss');
  const held = dialog => dialog.getAttribute('aria-busy') === 'true' || dialog.querySelector('[aria-busy="true"],[data-unsaved]') !== null;
  document.addEventListener('pointerdown', event => { started = light(event.target) && outside(event.target, event) ? event.target : null; });
  document.addEventListener('pointercancel', () => { started = null; });
  document.addEventListener('click', event => {
    const dialog = event.target;
    if (started && dialog === started && light(dialog) && outside(dialog, event) && !held(dialog)) dialog.close();
    started = null;
  });
})();
// Report script errors of signed-in pages without personal data: the error
// class (never its message, which can quote user input), script file and
// position only, at most five per page load.
(() => {
  'use strict';
  const csrf = document.querySelector('meta[name="csrf-token"]')?.content;
  if (!csrf || !document.body?.dataset.user) return;
  // Error class names (not user-visible copy); the server keeps the same list.
  const classes = {Error: 1, TypeError: 1, ReferenceError: 1, RangeError: 1, SyntaxError: 1, URIError: 1, EvalError: 1, AggregateError: 1,
    DOMException: 1, AbortError: 1, NetworkError: 1, QuotaExceededError: 1, SecurityError: 1, NotAllowedError: 1, InvalidStateError: 1};
  const errorClass = value => typeof value?.name === 'string' && Object.hasOwn(classes, value.name) ? value.name : 'other';
  let sent = 0;
  const report = (kind, name, source, line, column) => {
    if (sent >= 5) return;
    sent += 1;
    fetch('/api/v1/core/client-errors', {method: 'POST', credentials: 'same-origin', keepalive: true,
      headers: {'Content-Type': 'application/json', 'X-CSRF-Token': csrf},
      body: JSON.stringify({kind, name, source: String(source || '').slice(0, 300), line: Number(line) || 0, column: Number(column) || 0})}).catch(() => {});
  };
  addEventListener('error', event => { if (event.message) report('error', errorClass(event.error), event.filename, event.lineno, event.colno); });
  addEventListener('unhandledrejection', event => report('rejection', errorClass(event.reason), '', 0, 0));
})();
(() => {
  'use strict';
  const $ = (s, root = document) => root.querySelector(s);
  const all = (s, root = document) => [...root.querySelectorAll(s)];
  const user = document.body.dataset.user;
  const household = document.body.dataset.household;
  const csrf = () => $('meta[name="csrf-token"]')?.content || '';
  function rememberShoppingFocus(url) {
    try {sessionStorage.setItem('household-focus',JSON.stringify({user,household,url,path:location.pathname+location.search,until:Date.now()+15000}));} catch {}
  }
  try {
    const focus=JSON.parse(sessionStorage.getItem('household-focus')||'null');sessionStorage.removeItem('household-focus');
    if(focus&&focus.user===user&&focus.household===household&&focus.path===location.pathname+location.search&&focus.until>Date.now())all('[data-check]').find(button=>button.dataset.actionUrl===focus.url)?.focus();
  } catch {}
  let deferredInstall, worker;
  let toastTimer;
  function toast(message) {const box = $('#toast'); box.textContent = message; box.hidden = false; clearTimeout(toastTimer); toastTimer = setTimeout(() => box.hidden = true, 6000);}
  async function clearPrivateDeviceData(includePush=false){
    const reset=device=>{try{return device&&typeof device.reset==='function'?Promise.resolve(device.reset()):Promise.reject(Error((_householdText_app_js('Gerätebereinigung ist nicht verfügbar.'))));}catch(error){return Promise.reject(error);}};
    const pending=[clearQueue(),reset(window.HouseholdPantryDevice),reset(window.HouseholdShoppingDevice),Promise.resolve().then(()=>window.HouseholdRecipeDevice?.clear?.()),
      // Files shared from other apps stay private to the signed-in account.
      Promise.resolve().then(()=>globalThis.caches?.delete('household-share-v1'))];
    if(includePush)pending.push(reset(window.HouseholdPushDevice));
    const bounded=promise=>{let timer;return Promise.race([Promise.resolve(promise),new Promise((_,reject)=>{timer=setTimeout(()=>reject(Error((_householdText_app_js('Gerätebereinigung wurde nicht rechtzeitig bestätigt.')))),6500);})]).finally(()=>clearTimeout(timer));};
    const settled=await Promise.allSettled(pending.map(bounded));
    if(settled.some(result=>result.status==='rejected'))throw Error((_householdText_app_js('Lokale Gerätedaten konnten nicht vollständig gelöscht werden. Gerätespeicher prüfen.')));
  }
  try{if(sessionStorage.getItem('household-device-cleanup-warning')){sessionStorage.removeItem('household-device-cleanup-warning');toast((_householdText_app_js('Lokale Gerätedaten konnten nicht vollständig gelöscht werden. Gerätespeicher prüfen.')));}}catch{}
  function connection() {const box = $('#connection'); box.hidden = navigator.onLine; box.textContent = (_householdText_app_js('Offline · Änderungen erst nach erneuter Verbindung und Prüfung übertragen.'));}
  addEventListener('online', connection); addEventListener('offline', connection); connection();
  const nav = $('.mobile-nav');
  if (nav && !all('a', nav).length) nav.hidden = true;
  const contextMenu = $('.workspace-context-fold');
  if (contextMenu) {
    const compact = matchMedia('(max-width:600px)');
    const adaptMenu = () => { contextMenu.open = !compact.matches; };
    adaptMenu();
    compact.addEventListener('change', adaptMenu);
  }
  const entityTabs = all('.entity-tabs,.mobile-nav');
  if (entityTabs.length) {
    const pending = new Set(); let frame = null;
    function revealTab(tabs) {
      pending.add(tabs);
      if (frame !== null) return;
      frame = requestAnimationFrame(() => {
        frame = null;
        const moves = [];
        for (const tabs of pending) {
          const current = $('a[aria-current]:not([aria-current="false"])', tabs) || $('a.current', tabs);
          if (!current || !tabs.clientWidth) continue;
          const bounds = tabs.getBoundingClientRect(), target = current.getBoundingClientRect();
          const left = bounds.left + tabs.clientLeft, right = left + tabs.clientWidth;
          const offset = target.left < left || target.width > tabs.clientWidth ? target.left - left : target.right > right ? target.right - right : 0;
          if (offset) moves.push({tabs, left: tabs.scrollLeft + offset});
        }
        pending.clear();
        // Only the tab strip moves; scrollIntoView would also move the page.
        moves.forEach(move => move.tabs.scrollLeft = move.left);
      });
    }
    const observer = new MutationObserver(records => {
      for (const record of records) {
        const tabs = record.target.closest('.entity-tabs,.mobile-nav');
        if (tabs) revealTab(tabs);
      }
    });
    const revealTabs = () => entityTabs.forEach(revealTab);
    function watchTabs() {
      entityTabs.forEach(tabs => observer.observe(tabs, {subtree:true, childList:true, attributes:true, attributeFilter:['class','aria-current']}));
      addEventListener('resize', revealTabs); revealTabs();
    }
    watchTabs();
    addEventListener('pagehide', () => {
      observer.disconnect(); removeEventListener('resize', revealTabs);
      if (frame !== null) cancelAnimationFrame(frame);
      frame = null; pending.clear();
    });
    addEventListener('pageshow', event => {if (event.persisted) watchTabs();});
  }
  // A dialog that names its initial focus (the account tray's close control) keeps it; others start at their first field.
  all('[data-open]').forEach(button => button.addEventListener('click', () => {const dialog = document.getElementById(button.dataset.open); dialog.showModal(); if (!dialog.querySelector('[autofocus]')) $('input:not([type=hidden]),select,textarea', dialog)?.focus();}));
  all('[data-close]').forEach(button => button.addEventListener('click', () => button.closest('dialog').close()));
  all('[data-back]').forEach(button => button.addEventListener('click', () => history.length > 1 ? history.back() : location.assign('/')));
  // Date-time fields carry the server instant (data-time) and the household zone (data-timezone). The control
  // shows and reads household wall-clock time to the minute, whatever zone the device uses.
  const civilParts = zone => {if (!zone) throw new RangeError(); return new Intl.DateTimeFormat('en-US', {timeZone: zone, hourCycle: 'h23', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit'});};
  const civilUTC = (year, month, day, hour, minute, second) => {const date = new Date(Date.UTC(2000, 0, 1, hour, minute, second)); date.setUTCFullYear(year, month - 1, day); return date.getTime();};
  const civilWall = (instant, format) => {const part = {}; for (const {type, value} of format.formatToParts(new Date(instant))) part[type] = Number(value); return civilUTC(part.year, part.month, part.day, part.hour, part.minute, part.second);};
  function civilValue(value, zone) {
    const instant = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:\d{2})$/i.test(value) ? Date.parse(value) : NaN;
    return Number.isFinite(instant) ? new Date(civilWall(instant, civilParts(zone))).toISOString().slice(0, 16) : '';
  }
  function civilInstant(wall, zone) {
    const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.\d+)?)?$/.exec(wall);
    if (!match) return '';
    const [year, month, day, hour, minute, second] = match.slice(1).map(part => Number(part || 0)), target = civilUTC(year, month, day, hour, minute, second), format = civilParts(zone), offsets = new Set();
    for (let hours = -24; hours <= 24; hours += 6) {const probe = target + hours * 3600000; offsets.add(civilWall(probe, format) - probe);}
    const candidates = [...offsets].map(offset => target - offset).sort((a, b) => a - b);
    // Household rule as in civiltime.Resolve: a repeated hour takes the earlier instant, a skipped hour moves forward by the gap.
    return new Date(candidates.find(candidate => civilWall(candidate, format) === target) ?? candidates.at(-1)).toISOString();
  }
  const localTime = input => {let shown = ''; try {shown = civilValue(input.dataset.time || '', input.dataset.timezone);} catch {} input.value = shown; input.dataset.shown = shown;};
  // An untouched field resubmits the server instant verbatim, so a note-only save keeps seconds and the fold.
  const timeValue = input => {if (input.dataset.time && input.value === input.dataset.shown) return input.dataset.time; try {return civilInstant(input.value, input.dataset.timezone);} catch {return '';}};
  const deviceZone = (() => {try {return Intl.DateTimeFormat().resolvedOptions().timeZone;} catch {return '';}})();
  all('[data-time]').forEach(input => {
    localTime(input); input.addEventListener('input', () => input.setCustomValidity(''));
    if (input.dataset.timezone && input.dataset.timezone !== deviceZone) {const note = document.createElement('small'); note.textContent = (_householdText_app_js('Haushaltszeitzone: %s', input.dataset.timezone)); input.after(note);}
  });
  const referenceButtons = new WeakMap();
  function referenceSubmissionBlocked(form) {
    // Disabled fields are omitted by FormData, including already chosen optional references.
    return all('[data-reference]', form).some(select => select.dataset.referenceState !== 'ready' && (select.required || select.multiple || Boolean(select.value)));
  }
  function syncReferenceButtons(form) {
    const blocked = referenceSubmissionBlocked(form) || form.dataset.submitting === 'true';
    all('button[type=submit],button:not([type]),input[type=submit]', form).forEach(button => {
      if (!referenceButtons.has(button)) referenceButtons.set(button, button.disabled);
      button.disabled = blocked || referenceButtons.get(button);
    });
  }
  all('[data-reference]').forEach((select, index) => {
    const form = select.closest('form');
    if (!form) return;
    // A parent fieldset owns its temporary or read-only state independently.
    const initiallyDisabled = select.disabled;
    const label = select.labels?.[0]?.childNodes[0]?.textContent.trim() || (_householdText_app_js('Auswahl'));
    const wrapper = document.createElement('div'); wrapper.className = 'reference-field';
    const original = select.closest('label') || select;
    original.replaceWith(wrapper); wrapper.append(original);
    const controls = document.createElement('div'); controls.className = 'reference-tools';
    const search = document.createElement('input'); search.type = 'search'; search.maxLength = 100;
    search.setAttribute('aria-label', label + (_householdText_app_js(' durchsuchen'))); search.placeholder = (_householdText_app_js('Auswahl durchsuchen …'));
    const find = document.createElement('button'); find.type = 'button'; find.textContent = (_householdText_app_js('Suchen'));
    const next = document.createElement('button'); next.type = 'button'; next.textContent = (_householdText_app_js('Weitere Treffer')); next.hidden = true;
    const status = document.createElement('small'); status.setAttribute('role', 'status');
    controls.append(search, find, next); wrapper.append(controls, status);
    if (!select.multiple && !all('option', select).some(option => option.value === '')) {
      const empty = document.createElement('option'); empty.value = ''; empty.textContent = (_householdText_app_js('Bitte auswählen'));
      select.prepend(empty); select.value = '';
    }
    const notice = document.createElement('p');
    notice.className = ("form-error reference-error"); notice.id = 'reference-error-' + index;
    notice.setAttribute('role', 'alert'); notice.tabIndex = -1; notice.hidden = true;
    const message = document.createElement('span');
    const retry = document.createElement('button'); retry.type = 'button'; retry.textContent = (_householdText_app_js('Erneut laden'));
    notice.append(message, document.createTextNode(' '), retry);
    wrapper.append(notice);
    select.setAttribute('aria-describedby', [select.getAttribute('aria-describedby'), notice.id].filter(Boolean).join(' '));
    let loading = false, nextCursor = '', currentQuery = '', retryCursor = '';
    async function loadReferences(cursor = '') {
      if (loading) return;
      retryCursor = cursor;
      if (!cursor) currentQuery = search.value.trim();
      loading = true; select.dataset.referenceState = 'loading'; select.disabled = true;
      select.setAttribute('aria-busy', 'true'); retry.disabled = true; syncReferenceButtons(form);
      search.disabled = true; find.disabled = true; next.disabled = true; status.textContent = (_householdText_app_js('Auswahl wird geladen …'));
      try {
        const params = new URLSearchParams({q:currentQuery,cursor});
        if(select.dataset.favorites==='1')params.set('favorites','1');
        const response = await fetch('/api/v1/core/reference-options/' + select.dataset.reference + '?' + params, {headers:{Accept:'application/json'}});
        if (!response.ok) throw new Error(("reference request failed"));
        const page = await response.json(), rows = page.records;
        if (!Array.isArray(rows) || typeof page.next_cursor !== 'string') throw new Error(("invalid references"));
        const selected = new Set([...select.selectedOptions].map(option => option.value));
        // Keep chosen values even when they are outside this result page.
        all('option', select).filter(option => option.value && !selected.has(option.value)).forEach(option => option.remove());
        const existing = new Map(all('option', select).map(option => [option.value, option]));
        const fragment = document.createDocumentFragment();
        for (const row of rows) {
          if (existing.has(row.id)) { existing.get(row.id).textContent = row.label || row.id; continue; }
          const option = document.createElement('option'); option.value = row.id; option.textContent = row.label || row.id;
          option.dataset.loadedReference = 'true'; if (selected.has(option.value)) option.selected = true;
          fragment.append(option);
        }
        const restoreFocus = document.activeElement === retry;
        select.append(fragment); select.disabled = initiallyDisabled; select.dataset.referenceState = 'ready'; notice.hidden = true;
        nextCursor = page.next_cursor; next.hidden = !nextCursor;
        // Without a search term the list simply opens; result counts only answer a search.
        if (!currentQuery && !cursor) status.textContent = rows.length ? '' : (_householdText_app_js('Noch keine Einträge zur Auswahl.'));
        else status.textContent = rows.length ? rows.length + (_householdText_app_js(' Treffer auf dieser Seite. Gewählte Einträge bleiben erhalten.')) : (_householdText_app_js('Keine passenden Treffer. Gewählte Einträge bleiben erhalten.'));
        if (restoreFocus) select.focus();
      } catch {
        select.dataset.referenceState = 'error';
        status.textContent = '';
        message.textContent = label + (_householdText_app_js(' konnte nicht geladen werden. Prüfe die Verbindung und versuche es erneut. Deine Eingaben bleiben erhalten.'));
        notice.hidden = false;
      } finally {
        loading = false; retry.disabled = false; select.removeAttribute('aria-busy'); syncReferenceButtons(form);
        search.disabled = initiallyDisabled; find.disabled = initiallyDisabled; next.disabled = initiallyDisabled;
      }
    }
    retry.addEventListener('click', () => void loadReferences(retryCursor));
    find.addEventListener('click', () => void loadReferences());
    next.addEventListener('click', () => void loadReferences(nextCursor));
    search.addEventListener('keydown', event => {if(event.key === 'Enter'){event.preventDefault();void loadReferences();}});
    void loadReferences();
  });
  const dbPromise = new Promise((resolve, reject) => {
    if (!('indexedDB' in window)) {reject(new Error((_householdText_app_js('Lokaler Speicher nicht verfügbar'))));return;}
    const request = indexedDB.open('household-offline',1);
    request.onupgradeneeded = () => request.result.createObjectStore('queue',{keyPath:'key'});
    request.onsuccess = () => resolve(request.result); request.onerror = () => reject(request.error);
  });
  dbPromise.catch(() => {});
  // A failed request reports its own error; the transaction error is only set once it aborts.
  const queueFailure = (event, tx) => event?.target?.error || tx.error || new Error((_householdText_app_js('Lokaler Speicher nicht verfügbar')));
  async function queueOp(mode, operation) {const db = await dbPromise; return new Promise((resolve,reject) => {const tx = db.transaction('queue',mode); const result = operation(tx.objectStore('queue')); tx.oncomplete = () => resolve(result?.result); tx.onerror = event => reject(queueFailure(event, tx)); tx.onabort = event => reject(queueFailure(event, tx));});}
  async function clearQueue() {await queueOp('readwrite', store => store.clear());}
  function financialMutation(url) {
    try {const target=new URL(url,location.origin);return target.origin===location.origin&&(/^\/api\/v1\/(?:m\/expenses(?:\/|$)|expenses\/(?:editor|finance)(?:\/|$))/.test(target.pathname)||actionTargets(target.pathname).includes('expenses'));}catch{return false;}
  }
  function financialRecovery(url) {
    const target=new URL(url,location.origin),match=target.pathname.match(/^\/api\/v1\/m\/(expenses|fuel)\/(entries|entry_lines|categories|fillups)(?:\/([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}))?(?:\/actions\/[a-z_]+)?$/i);
    if(target.origin!==location.origin||!match)return {url:'/m/expenses/entries',label:(_householdText_app_js('Vorhandene Buchungen in neuem Tab prüfen'))};
    const [,module,entity,record]=match;
    if(module==='expenses'&&entity==='entries')return record?{url:'/m/expenses/editor?entry='+encodeURIComponent(record),label:(_householdText_app_js('Betroffene Buchung in neuem Tab prüfen'))}:{url:'/m/expenses/entries',label:(_householdText_app_js('Vorhandene Buchungen in neuem Tab prüfen'))};
    return {url:'/m/'+module+'/'+entity+(record?'/'+encodeURIComponent(record):''),label:module==='fuel'?(_householdText_app_js('Tankvorgang in neuem Tab prüfen')):(_householdText_app_js('Betroffenen Stammdatensatz in neuem Tab prüfen'))};
  }
  // Every queued entry is one mutation under its own idempotency key. A page
  // renders one key for all of its record forms, so a key that already holds a
  // queued mutation is never sent again for different content: such a submit
  // gets a fresh key before its request. An identical resubmit keeps its key,
  // because the earlier request may have reached the server. A later save of
  // the same open edit form replaces its queued earlier save: both carry the
  // same record version, so only one of them could ever apply, and the later
  // one holds the final input. The form element names its draft. A form in
  // another tab or a reset form is another draft, and so is an entry queued
  // before drafts were named; those stay queued for review, as does an entry
  // that a review is sending.
  const queuedMutations = new Map();
  // Each pending send of an entry holds its own mark; an older entry may hold
  // a single one.
  const sendingMarks = entry => Array.isArray(entry.sending) ? entry.sending : entry.sending ? [String(entry.sending)] : [];
  const mutationFingerprint = (url, method, body) => JSON.stringify([url, method, body]);
  const formShape = body => JSON.stringify([body?.version, body?.generation, Object.keys(body?.data || {}).sort()]);
  const draftOf = form => form.dataset.offlineDraft ||= crypto.randomUUID();
  const supersedes = (entry, url, method, body, draft) => Boolean(draft) && entry.draft === draft && !sendingMarks(entry).length && method === 'PATCH' && entry.method === 'PATCH' && entry.format === 1 && entry.user === user && entry.household === household && entry.url === url && formShape(entry.body) === formShape(body);
  function mutationKey(form, url, method, body) {
    const input = form.elements.idempotency_key, fingerprint = mutationFingerprint(url, method, body);
    let key = input?.value || '';
    if (!key || queuedMutations.has(key) && queuedMutations.get(key) !== fingerprint) {
      key = [...queuedMutations].find(([, queued]) => queued === fingerprint)?.[0] || crypto.randomUUID();
      if (input) input.value = key;
    }
    return key;
  }
  // Sending and discarding one entry are serialized across tabs and reviews by
  // a Web Lock that a send holds from its claim until it ends. A discard or a
  // second send while one runs is refused rather than queued, and the lock of a
  // closed or crashed tab is released, so an interrupted entry stays sendable
  // and discardable. A browser without Web Locks (every current browser has
  // them) queues nothing and its reviews offer no send, so it never holds work
  // it cannot send safely; an entry queued earlier stays discardable there.
  const entryLocks = Boolean(navigator.locks?.request), entryBusy = Symbol('busy');
  const withEntry = (key, work) => entryLocks ? navigator.locks.request('household-offline-entry:' + key, {ifAvailable: true}, lock => lock ? work() : entryBusy) : work();
  async function queueMutation(url, method, body, key, draft) {
    if (financialMutation(url)) throw new Error((_householdText_app_js('Ausgaben werden nicht auf diesem Gerät vorgemerkt. Verbindung wiederherstellen und den unveränderten Vorgang erneut prüfen. Deine Formulareingaben bleiben erhalten.')));
    if (!user || localStorage.getItem('household-offline-owner') !== user) throw new Error((_householdText_app_js('Offline-Speicherung ist auf diesem Gerät nicht aktiviert.')));
    if (!entryLocks) throw new Error((_householdText_app_js('Dieser Browser kann Änderungen nicht sicher offline vormerken. Bitte aktualisiere ihn. Deine Formulareingaben bleiben erhalten.')));
    const fingerprint = mutationFingerprint(url, method, body), db = await dbPromise, replaced = [];
    // One read-write transaction checks and adds atomically; add never replaces an entry.
    const outcome = await new Promise((resolve, reject) => {
      const tx = db.transaction('queue', 'readwrite'), store = tx.objectStore('queue');
      let result = 'queued';
      const existing = store.get(key);
      existing.onsuccess = () => {
        const entry = existing.result;
        if (entry) {result = entry.user === user && entry.household === household && mutationFingerprint(entry.url, entry.method, entry.body) === fingerprint ? 'duplicate' : 'conflict'; return;}
        const entries = store.getAll();
        entries.onsuccess = () => {
          const earlier = entries.result.filter(queued => supersedes(queued, url, method, body, draft));
          if (entries.result.length - earlier.length >= 100) {result = 'full'; return;}
          for (const queued of earlier) {store.delete(queued.key); replaced.push(queued.key);}
          store.add({key,user,household,url,method,body,format:1,created:new Date().toISOString(),...(draft ? {draft} : {})});
        };
      };
      tx.oncomplete = () => resolve(result); tx.onerror = event => reject(queueFailure(event, tx)); tx.onabort = event => reject(queueFailure(event, tx));
    });
    if (outcome === 'full') throw new Error((_householdText_app_js('Maximal 100 wartende Änderungen. Zuerst synchronisieren.')));
    if (outcome === 'conflict') throw new Error((_householdText_app_js('Diese Änderung konnte nicht vorgemerkt werden. Verbindung wiederherstellen und erneut speichern. Deine Formulareingaben bleiben erhalten.')));
    for (const old of replaced) queuedMutations.delete(old);
    queuedMutations.set(key, fingerprint);
    toast(outcome === 'duplicate' ? (_householdText_app_js('Diese Änderung ist bereits vorgemerkt. Nach Verbindung in den Einstellungen prüfen.')) : (_householdText_app_js('Änderung vorgemerkt. Nach Verbindung in den Einstellungen prüfen.')));
    return outcome;
  }
  // A review sends an entry only while it is still queued unchanged. Each send
  // adds its own mark and returns it, so no later offline save replaces the
  // entry while any send of it is pending, also one from another tab. A send
  // that ends removes only its own mark; an interrupted one leaves it, and the
  // entry stays reviewable, sendable and discardable.
  async function claimQueued(entry) {
    const fingerprint = mutationFingerprint(entry.url, entry.method, entry.body), db = await dbPromise, mark = crypto.randomUUID();
    return new Promise((resolve, reject) => {
      const tx = db.transaction('queue', 'readwrite'), store = tx.objectStore('queue'), current = store.get(entry.key);
      let claimed = '';
      current.onsuccess = () => {
        const queued = current.result;
        if (!queued || queued.user !== user || queued.household !== household || mutationFingerprint(queued.url, queued.method, queued.body) !== fingerprint) return;
        store.put({...queued, sending: [...sendingMarks(queued), mark]}); claimed = mark;
      };
      tx.oncomplete = () => resolve(claimed); tx.onerror = event => reject(queueFailure(event, tx)); tx.onabort = event => reject(queueFailure(event, tx));
    });
  }
  // Removes the mark of one ended send and reports whether the entry is still queued.
  async function releaseQueued(key, mark) {
    const db = await dbPromise;
    return new Promise((resolve, reject) => {
      const tx = db.transaction('queue', 'readwrite'), store = tx.objectStore('queue'), current = store.get(key);
      let queued = false;
      current.onsuccess = () => {
        if (!current.result) return;
        const entry = {...current.result}, marks = sendingMarks(entry).filter(other => other !== mark);
        if (marks.length) entry.sending = marks; else delete entry.sending;
        store.put(entry); queued = true;
      };
      tx.oncomplete = () => resolve(queued); tx.onerror = event => reject(queueFailure(event, tx)); tx.onabort = event => reject(queueFailure(event, tx));
    });
  }
  const savedKey = 'household-saved';
  const rememberSaved = () => {try {sessionStorage.setItem(savedKey, JSON.stringify({user, path: location.pathname, until: Date.now() + 10000}));} catch {}};
  // A queued create starts the next draft from the rendered defaults, as a reload does online.
  function resetQueuedCreate(form, url, method) {
    if (method !== 'POST' || !/^\/api\/v1\/m\/[^/]+\/[^/]+$/.test(url)) return;
    form.reset(); all('[data-time]', form).forEach(localTime);
  }
  // A reviewed send ends after sendLimit without a complete answer, so it
  // releases the entry's Web Lock and leaves the entry queued under its key:
  // sending it again repeats nothing, because the server answers a known key
  // with its first result. The server stops writing after 30 seconds, so the
  // limit never cuts off an answer that is still coming.
  const sendLimit = 45000;
  async function request(url, method, body, key, limit = 0) {
    const controller = limit ? new AbortController() : null, timer = controller ? setTimeout(() => controller.abort(), limit) : 0;
    // The limit covers the answer's body too: a body cut off after a successful
    // status is no answer, so the caller keeps its entry instead of deleting it.
    const unanswered = () => new Error((_householdText_app_js('Der Server hat nicht innerhalb von %s Sekunden geantwortet.', limit / 1000)));
    try {
      let response;
      try {response = await fetch(url,{method,headers:{'Content-Type':'application/json','Accept':'application/json','X-CSRF-Token':csrf(),'Idempotency-Key':key},body:JSON.stringify(body),...(controller ? {signal: controller.signal} : {})});}
      catch (error) {if (controller?.signal.aborted) throw unanswered(); throw error;}
      const result = await response.json().catch(() => {if (controller?.signal.aborted) throw unanswered(); return {error:(_householdText_app_js('Unerwartete Serverantwort'))};});
      if (!response.ok) {const error = new Error(result.error || (_householdText_app_js('Vorgang fehlgeschlagen'))); error.status = response.status; throw error;}
      return result;
    } finally {clearTimeout(timer);}
  }
  function formBody(form) {const fields = new FormData(form); const data = {};
    const targets=actionTargets(form.getAttribute('action')),targetGenerations={};
    const overrides={};for (const [name,val] of fields) {if (['csrf','version','generation','idempotency_key'].includes(name)) continue;if(name.startsWith('target_generation_')){const mid=name.slice(18);if(targets.includes(mid))targetGenerations[mid]=Number(val);continue;}if(/^unit_[0-9a-f-]{36}$/.test(name)){overrides[name.slice(5)]=val;continue;}const input = form.elements.namedItem(name);data[name] = input instanceof HTMLInputElement && input.hasAttribute('data-time') && val ? timeValue(input) : val;}
    for(const name of ['ingredient_ids','tag_ids'])if(form.querySelector(`[name="${name}"]`))data[name]=fields.getAll(name);if(Object.keys(overrides).length)data.unit_overrides=overrides;
    return {data,version:Number(fields.get('version') || 0),generation:Number(fields.get('generation') || 0),...(targets.length?{target_generations:targetGenerations}:{})};
  }
  function actionTargets(url){const match=url.match(/\/m\/([^/]+)\/([^/]+)\/[^/]+\/actions\/([^/]+)$/);if(!match)return [];return ({'recipes/recipes/shopping':['shopping'],'pantry/products/shopping':['shopping'],'fuel/fillups/expense':['expenses'],'mealplan/plans/shopping':['shopping']})[match.slice(1).join('/')]||[];}
  // A reset form starts a new draft.
  all('[data-record-form]').forEach(form => form.addEventListener('reset', () => {delete form.dataset.offlineDraft;}));
  all('[data-record-form]').forEach(form => form.addEventListener('submit', async event => {
    event.preventDefault();
    if (referenceSubmissionBlocked(form)) { const notice = $('.reference-error:not([hidden])', form); if (notice) notice.focus(); return; }
    all('[data-time]', form).forEach(input => input.setCustomValidity(input.value && !timeValue(input) ? (_householdText_app_js('Zeitpunkt lässt sich in der Haushaltszeitzone nicht bestimmen.')) : ''));
    if (!form.reportValidity()) return;
    const button = $('button:not([type=button])',form); const errorBox = $('.form-error:not(.reference-error)',form); if (errorBox) errorBox.hidden = true;
    const body = formBody(form);const method = form.dataset.method || 'POST';const url = form.getAttribute('action');const key = mutationKey(form,url,method,body);
    form.dataset.submitting = 'true';
    if (button) button.disabled = true;
    try {const result=await request(url,method,body,key);if(result.url)location.assign(result.url);else {if(method==='PATCH')rememberSaved();location.reload();}}
    catch(error) {
      if (!error.status && !navigator.onLine) {try {await queueMutation(url,method,body,key,draftOf(form));form.closest('dialog')?.close();resetQueuedCreate(form,url,method);}catch(queueError){toast(queueError.message);}}
      else {if(errorBox){errorBox.textContent=error.message;errorBox.hidden=false;errorBox.focus();}else toast(error.message);if(error.status===409&&method==='PATCH')await reviewFormConflict(form,body);}
    } finally {delete form.dataset.submitting; if(button) button.disabled=false; if ($('[data-reference]', form)) syncReferenceButtons(form);}
  }));
  all('[data-check]').forEach(button => button.addEventListener('click',async () => {
    button.disabled = true;const body = {data:{checked:button.dataset.check === 'true'},version:Number(button.dataset.version),generation:Number(button.dataset.generation)};const key = crypto.randomUUID();
    try {const result=await request(button.dataset.actionUrl,'POST',body,key);try{sessionStorage.setItem('household-undo',JSON.stringify({user,url:button.dataset.actionUrl,until:Date.now()+10000,body:{data:{checked:!body.data.checked},version:result.version,generation:body.generation}}));}catch{}rememberShoppingFocus(button.dataset.actionUrl);location.reload();}
    catch(error){if(!error.status && !navigator.onLine){try{await queueMutation(button.dataset.actionUrl,'POST',body,key);}catch(e){toast(e.message);}}else toast(error.message);button.disabled=false;}
  }));
  // Record deletion names the record and keeps the decision in the shared dialog.
  // Dates read as dates and long primary texts (notes, steps) are shortened.
  const recordName=value=>{
    const raw=String(value||'').replace(/\s+/g,' ').trim();
    if(/^\d{4}-\d{2}-\d{2}$/.test(raw)){const date=new Date(raw+'T00:00:00Z');if(!Number.isNaN(date.getTime()))return new Intl.DateTimeFormat(document.documentElement.lang||undefined,{dateStyle:'medium',timeZone:'UTC'}).format(date);}
    if(raw.length<=60)return raw;
    const cut=raw.lastIndexOf(' ',57);
    return raw.slice(0,cut>20?cut:57)+'…';
  };
  // A running deletion marks its button busy without disabling it (HouseholdPending.busy), so focus
  // stays on the button during the request and after a failure; repeated presses are ignored here.
  all('[data-delete]').forEach(button => button.addEventListener('click',async () => {
    // The question is asynchronous: a second press while it is open asks nothing more.
    const running=()=>button.disabled||button.getAttribute('aria-busy')==='true'||button.dataset.asking==='true';
    if(running())return;
    const name=recordName(button.dataset.name);
    button.dataset.asking='true';
    const confirmed=await window.HouseholdConfirm({title:name?_householdText_app_js('„%s“ löschen?',name):_householdText_app_js('Eintrag löschen?'),body:_householdText_app_js('Verknüpfte Daten können betroffen sein. Dieser Vorgang kann nicht rückgängig gemacht werden.'),confirm:_householdText_app_js('Löschen')}).finally(()=>{delete button.dataset.asking;});
    if(!confirmed||running())return;
    window.HouseholdPending.busy(button,true);
    try{await request(button.dataset.delete,'DELETE',{data:{},version:Number(button.dataset.version),generation:Number(button.dataset.generation)},crypto.randomUUID());location.assign(button.dataset.return);}
    catch(error){toast(error.message);window.HouseholdPending.busy(button,false);}
  }));
  // One-shot confirmation for an edit that reloads the record page; it stores no record content.
  try{const saved=JSON.parse(sessionStorage.getItem(savedKey)||'null');sessionStorage.removeItem(savedKey);if(saved&&saved.user===user&&saved.path===location.pathname&&saved.until>Date.now())toast((_householdText_app_js('Änderungen gespeichert.')));}catch{}
  try{const saved=JSON.parse(sessionStorage.getItem('household-undo')||'null');sessionStorage.removeItem('household-undo');if(saved&&saved.user===user&&saved.until>Date.now()&&/^\/api\/v1\/m\/shopping\/items\/[0-9a-f-]{36}\/actions\/check$/.test(saved.url)){toast((_householdText_app_js('Artikel aktualisiert.')));const undo=document.createElement('button');undo.textContent=(_householdText_app_js('Rückgängig'));undo.addEventListener('click',async()=>{undo.disabled=true;try{await request(saved.url,'POST',saved.body,crypto.randomUUID());rememberShoppingFocus(saved.url);location.reload();}catch(error){toast(error.message);}});$('#toast').append(undo);setTimeout(()=>undo.remove(),saved.until-Date.now());}}catch{}
  // Device settings: offline consent. Appearance has its one control in the account tray (F-N26).
  const preferences = $('#preferences');
  if (preferences) {
    try {preferences.elements.offline.checked = localStorage.getItem('household-offline-owner') === user;} catch {}
    const status = document.createElement('p'); status.id = 'preferences-status'; status.setAttribute('role', 'status'); status.hidden = true;
    const errorBox = document.createElement('p'); errorBox.id = 'preferences-error'; errorBox.className = 'form-error'; errorBox.setAttribute('role', 'alert'); errorBox.hidden = true;
    preferences.append(status, errorBox);
    let saving = false;
    preferences.addEventListener('submit', async event => {
      event.preventDefault();
      if (saving) return;
      saving = true;
      const offline = preferences.elements.offline.checked;
      const buttons = all('button[type=submit],button:not([type]),input[type=submit]', preferences).map(button => ({button, disabled:button.disabled}));
      buttons.forEach(({button}) => button.disabled = true); preferences.setAttribute('aria-busy', 'true');
      errorBox.hidden = true; errorBox.textContent = ''; status.hidden = false; status.textContent = (_householdText_app_js('Geräteeinstellungen werden gespeichert …'));
      const controller = new AbortController();
      const timeout = setTimeout(() => controller.abort(), 15000);
      try {
        const response = await fetch('/api/v1/core/preferences', {method:'POST', headers:{'Content-Type':'application/json','X-CSRF-Token':csrf()}, body:JSON.stringify({offline}), signal:controller.signal})
          .catch(() => {throw new Error((_householdText_app_js('Einstellungen konnten nicht gespeichert werden. Prüfe deine Verbindung und versuche es erneut.')));});
        if (!response.ok) throw new Error((_householdText_app_js('Einstellungen konnten nicht gespeichert werden. Bitte erneut versuchen.')));
        if (offline) localStorage.setItem('household-offline-owner', user);
        else {localStorage.removeItem('household-offline-owner'); await clearPrivateDeviceData();}
        let message = (_householdText_app_js('Geräteeinstellungen gespeichert.'));
        if (preferences.elements.offline.checked !== offline) message += (_householdText_app_js(' Deine weiteren Änderungen sind noch nicht gespeichert.'));
        status.textContent = message;
      } catch (error) {
        status.hidden = true; status.textContent = ''; errorBox.textContent = error.message; errorBox.hidden = false;
      } finally {
        clearTimeout(timeout); saving = false; preferences.removeAttribute('aria-busy');
        buttons.forEach(({button, disabled}) => button.disabled = disabled);
      }
    });
  }
  const choiceText=value=>({piece:(_householdText_app_js('Stück')),portion:(_householdText_app_js('Portionen')),tsp:(_householdText_app_js('TL')),tbsp:(_householdText_app_js('EL')),available:(_householdText_app_js('Verfügbar')),unavailable:(_householdText_app_js('Nicht verfügbar')),substituted:(_householdText_app_js('Ersatz gewählt')),diesel:(_householdText_app_js('Diesel')),petrol:(_householdText_app_js('Benzin')),lpg:'LPG',cng:'CNG',receive:(_householdText_app_js('Zugang')),consume:(_householdText_app_js('Verbrauch')),waste:(_householdText_app_js('Entsorgung')),adjust:(_householdText_app_js('Korrektur')),expense:(_householdText_app_js('Ausgabe')),refund:(_householdText_app_js('Erstattung')),dinner:(_householdText_app_js('Abendessen')),lunch:(_householdText_app_js('Mittagessen')),breakfast:(_householdText_app_js('Frühstück')),snack:(_householdText_app_js('Zwischenmahlzeit')),actual:(_householdText_app_js('Abgelesen')),estimated:(_householdText_app_js('Geschätzt'))})[value]||String(value);
  /* A civil date stays its own day; an instant is shown in the household zone the page names (G116.17). */
  function localDate(value,time=false){const civil=/^\d{4}-\d{2}-\d{2}$/.test(String(value??'')),date=new Date(civil?value+'T00:00:00Z':value);if(isNaN(date))return String(value);const locale=globalThis.HouseholdI18n?.locale?.() || 'de-AT',options={dateStyle:'medium',...(time&&!civil?{timeStyle:'short'}:{})};let zone=civil?'UTC':document.documentElement.dataset.timezone||'Europe/Vienna';try{new Intl.DateTimeFormat(locale,{timeZone:zone});}catch{zone='Europe/Vienna';}return new Intl.DateTimeFormat(locale,{...options,timeZone:zone}).format(date);}
  async function reviewFormConflict(form, body) {
    $('.conflict-review',form)?.remove();
    const article=document.createElement('section');article.className=("conflict-review queue-entry");article.tabIndex=-1;
    const caption=document.createElement('p');caption.textContent=(_householdText_app_js('Aktueller Serverwert → deine Eingabe. Prüfe die Unterschiede vor einer erneuten Speicherung.'));article.append(caption);form.append(article);
    try{
      const response=await fetch('/api/v1/core/bootstrap',{headers:{Accept:'application/json'}});if(!response.ok)throw new Error((_householdText_app_js('Anmeldung erneut prüfen.')));
      const fresh=await response.json(),url=form.getAttribute('action'),mid=url.match(/\/m\/([^/]+)\//)?.[1];
      if(fresh.user.id!==user||fresh.user.household_id!==household||fresh.states[mid]?.state!=='enabled'||fresh.states[mid]?.generation!==body.generation)throw new Error((_householdText_app_js('Konto oder Modulstand hat sich geändert. Seite neu öffnen und Eingaben prüfen.')));
      const cache=new Map();await describeDraft({url,method:'PATCH',body},fresh,cache,article);
      const current=await cache.get(url);if(!current?.version)throw new Error((_householdText_app_js('Aktueller Datensatz konnte nicht geprüft werden.')));
      const apply=document.createElement('button');apply.type='button';apply.textContent=(_householdText_app_js('Geprüfte Eingaben erneut speichern'));
      apply.addEventListener('click',async()=>{
        if(referenceSubmissionBlocked(form)){caption.textContent=(_householdText_app_js('Die gewählte Zuordnung wird noch geladen oder konnte nicht geladen werden. Auswahl erneut laden, bevor du die Änderung bestätigst.'));article.focus();return;}
        if(JSON.stringify(formBody(form))!==JSON.stringify(body)){await reviewFormConflict(form,formBody(form));return;}
        apply.disabled=true;
        try{await request(url,'PATCH',{...body,version:current.version},crypto.randomUUID());location.reload();}
        catch(error){if(error.status===409)await reviewFormConflict(form,body);else{caption.textContent=error.message+(_householdText_app_js(' Eingaben bleiben erhalten.'));apply.disabled=false;}}
      });article.append(apply);article.focus();
    }catch(error){caption.textContent=error.message;article.focus();}
  }
  async function describeDraft(entry,fresh,cache,article){
    const match=entry.url.match(/^\/api\/v1\/m\/([^/]+)\/([^/]+)(?:\/([0-9a-f-]{36}))?(?:\/actions\/([^/]+))?$/);
    if(!match)throw new Error((_householdText_app_js('Diesen Vorgang bitte neu öffnen und erfassen.')));
    const [,mid,entityID,rid,action]=match;
    const mod=fresh.modules.find(m=>m.id===mid),entity=mod?.entities.find(e=>e.id===entityID);
    if(!entity)throw new Error((_householdText_app_js('Dieser Bereich ist nicht mehr verfügbar.')));
    const read=async url=>{if(!cache.has(url))cache.set(url,fetch(url,{headers:{Accept:'application/json'}}).then(async response=>{if(!response.ok)throw new Error((_householdText_app_js('Eine Zuordnung ist nicht mehr verfügbar. Bitte neu öffnen und erfassen.')));return response.json();}));return cache.get(url);};
    const current=rid?await read('/api/v1/m/'+mid+'/'+entityID+'/'+rid):{};
    const operations={clone:(_householdText_app_js('Neue Einkaufsliste aus Vorlage erstellen')),check:entry.body.data.checked?(_householdText_app_js('Artikel erledigen')):(_householdText_app_js('Artikel wieder öffnen')),archive:entry.body.data.archived===true||entry.body.data.archived==='true'?(_householdText_app_js('Liste archivieren')):(_householdText_app_js('Liste wieder öffnen')),post:(_householdText_app_js('Ausgabe verbindlich buchen')),reverse:(_householdText_app_js('Ausgleich erstellen')),complete:(_householdText_app_js('Aufgabe erledigen')),expense:(_householdText_app_js('Tankung als Ausgabe übernehmen')),recipe:(_householdText_app_js('Rezept verknüpfen')),tags:(_householdText_app_js('Tags zuordnen')),transfer:(_householdText_app_js('Bestand umlagern')),shopping:mid==='pantry'?(_householdText_app_js('Vorrat zum Einkauf ergänzen')):(_householdText_app_js('Zutaten zur Einkaufsliste übernehmen'))};
    const title=document.createElement('h3');title.textContent=mod.title+' · '+(operations[action]||(entry.method==='PATCH'?(_householdText_app_js('Eintrag ändern')):(_householdText_app_js('Eintrag anlegen'))));
    const name=document.createElement('p');name.textContent=current[entity.primary]||entry.body.data[entity.primary]||entity.title;
    article.append(title,name);
    const extra={list_id:{label:(_householdText_app_js('Einkaufsliste')),reference:'shopping/lists'},category_id:{label:(_householdText_app_js('Kategorie')),reference:'expenses/categories'},recipe_id:{label:(_householdText_app_js('Rezept')),reference:'recipes/recipes'},location_id:{label:(_householdText_app_js('Ziel-Lagerort')),reference:'pantry/locations'},ingredient_ids:{label:(_householdText_app_js('Ausgewählte Zutaten')),reference:'recipes/ingredients'},tag_ids:{label:(_householdText_app_js('Tags')),reference:'recipes/tags'},servings:{label:(_householdText_app_js('Portionen')),kind:'quantity'},checked:{label:(_householdText_app_js('Erledigt')),kind:'boolean'},archived:{label:(_householdText_app_js('Archiviert')),kind:'boolean'},unit_overrides:{label:(_householdText_app_js('Einheiten'))}};
    const namedReference=async(reference,value)=>{
      const [referenceModule,referenceEntity]=reference.split('/');
      const target=fresh.modules.find(m=>m.id===referenceModule)?.entities.find(e=>e.id===referenceEntity);
      const rows=(await read('/api/v1/core/reference-options/'+reference+'/'+encodeURIComponent(value))).records;
      let row=rows.find(row=>row.id===value);
      if(!row&&referenceModule!=='core')row=await read('/api/v1/m/'+reference+'/'+value);
      const label=row?.label||row?.[target?.primary];
      if(!label)throw new Error((_householdText_app_js('Eine Zuordnung konnte nicht benannt werden. Bitte neu erfassen.')));
      return label;
    };
    const show=async(field,value)=>{
      if(value===null||value===undefined||value==='')return (_householdText_app_js('Nicht gesetzt'));
      if(field.reference){const values=Array.isArray(value)?value:[value];return values.length?(await Promise.all(values.map(value=>namedReference(field.reference,value)))).join(', '):(_householdText_app_js('Keine Auswahl'));}
      if(field.kind==='boolean')return value===true||value==='true'?(_householdText_app_js('Ja')):(_householdText_app_js('Nein'));
      if(field.kind==='date'||field.kind==='time')return localDate(value,field.kind==='time');
      if(field.kind==='money'){const amount=typeof value==='number'?value/100:Number(String(value).replace(',','.'));return new Intl.NumberFormat((globalThis.HouseholdI18n?.locale?.() || 'de-AT'),{style:'currency',currency:'EUR'}).format(amount);}
      if(field.kind==='quantity')return String(value).replace(/(\.\d*?)0+$/,'$1').replace(/\.$/,'').replace('.',(globalThis.HouseholdI18n?.language()==='en'?'.':','));
      if(typeof value==='object')throw new Error((_householdText_app_js('Diese Änderung bitte im ursprünglichen Eintrag prüfen und neu erfassen.')));
      return choiceText(value);
    };
    const values=document.createElement('dl');
    for(const [key,value]of Object.entries(entry.body.data)){
      const field=entity.fields.find(f=>f.name===key)||extra[key];
      if(!field)throw new Error((_householdText_app_js('Ein Feld wird nicht mehr unterstützt. Bitte neu erfassen.')));
      let after;
      if(key==='unit_overrides')after=(await Promise.all(Object.entries(value).map(async([id,unit])=>await namedReference('recipes/ingredients',id)+': '+choiceText(unit)))).join(', ');
      else after=await show(field,value);
      const before=key in current?await show(field,current[key]):null;
      if(before===after)continue;
      const label=document.createElement('dt');label.textContent=field.label;
      const description=document.createElement('dd');description.textContent=before?before+' → '+after:after;
      values.append(label,description);
    }
    article.append(values);
    if(!values.children.length){const note=document.createElement('p');note.textContent=(_householdText_app_js('Der angezeigte Vorgang wird nach deiner Bestätigung ausgeführt.'));article.append(note);}
  }
  $('#review-queue')?.addEventListener('click',async()=>{
    const box=$('#queue-review');box.replaceChildren();box.textContent=(_householdText_app_js('Änderungen werden zur Prüfung geladen …'));
    try{
      const bootstrap=await fetch('/api/v1/core/bootstrap',{headers:{Accept:'application/json'}});if(!bootstrap.ok)throw new Error((_householdText_app_js('Bitte erneut anmelden.')));
      const fresh=await bootstrap.json();
      if(fresh.user?.id!==user||fresh.user?.household_id!==household)throw new Error((_householdText_app_js('Das angemeldete Konto hat gewechselt. Einstellungen nach der Anmeldung neu öffnen.')));
      // Oldest first, the order in which they were saved.
      const entries=(await queueOp('readonly',store=>store.getAll())).sort((a,b)=>String(a.created).localeCompare(String(b.created))),cache=new Map();box.replaceChildren();
      if(!entries.length){box.textContent=(_householdText_app_js('Keine wartenden Änderungen.'));return;}
      for(const entry of entries){
        const article=document.createElement('article');article.className=("session-row queue-entry");
        const actions=document.createElement('div');actions.className='actions';
        let send=null;const discard=document.createElement('button');discard.textContent=(_householdText_app_js('Verwerfen'));discard.addEventListener('click',async()=>{discard.disabled=true;if(send)send.disabled=true;let outcome;try{outcome=await withEntry(entry.key,async()=>{await queueOp('readwrite',store=>store.delete(entry.key));return 'discarded';});}catch(error){outcome=error;}if(outcome==='discarded'){article.remove();return;}discard.disabled=false;if(send)send.disabled=false;toast(outcome===entryBusy?(_householdText_app_js('Dieser Eintrag wird gerade an anderer Stelle übertragen oder verworfen. Lade die wartenden Änderungen neu, sobald das abgeschlossen ist.')):outcome.message);});actions.append(discard);
        const mid=entry.url.match(/\/m\/([^/]+)\//)?.[1],targetsValid=actionTargets(entry.url).every(target=>fresh.states[target]?.state==='enabled'&&fresh.states[target]?.generation===entry.body.target_generations?.[target]);
        let valid=entry.user===user&&entry.household===household&&entry.format===1&&mid&&fresh.states[mid]?.state==='enabled'&&fresh.states[mid]?.generation===entry.body.generation&&targetsValid;
        let problem=(_householdText_app_js('Konto, Modul oder Datenstand geändert. Bitte verwerfen und neu erfassen.'));
        if(valid){try{await describeDraft(entry,fresh,cache,article);}catch(error){valid=false;problem=error.message;}}
        if(valid&&financialMutation(entry.url)){
          valid=false;problem=(_householdText_app_js('Älterer lokaler Finanzentwurf: automatische Übertragung wird nicht mehr unterstützt. Werte prüfen und im gemeinsamen Editor ausdrücklich erfassen oder diesen Entwurf verwerfen.'));
          const recovery=financialRecovery(entry.url),open=document.createElement('a');open.className='button';open.href=recovery.url;open.target='_blank';open.rel='noopener';open.textContent=recovery.label;actions.append(open);
        }
        if(valid&&!entryLocks){const p=document.createElement('p');p.textContent=(_householdText_app_js('Dieser Browser kann wartende Änderungen nicht sicher übertragen. Bitte aktualisiere ihn. Verwerfen ist weiterhin möglich.'));article.append(p);}
        else if(valid){send=document.createElement('button');send.className='primary';send.textContent=(_householdText_app_js('Geprüft übertragen'));send.addEventListener('click',async()=>{send.disabled=true;discard.disabled=true;let outcome;try{outcome=await withEntry(entry.key,async()=>{let mark='';try{mark=await claimQueued(entry);if(!mark)return 'gone';await request(entry.url,entry.method,entry.body,entry.key,sendLimit);await queueOp('readwrite',store=>store.delete(entry.key));return 'sent';}catch(error){return {error,kept:mark?await releaseQueued(entry.key,mark).catch(()=>true):true};}});}catch(error){outcome={error,kept:true};}
          if(outcome==='sent'){article.remove();toast((_householdText_app_js('Änderung übernommen.')));return;}
          if(outcome==='gone'){const message=(_householdText_app_js('Dieser Eintrag wurde inzwischen ersetzt oder verworfen und wird nicht übertragen. Lade die wartenden Änderungen neu.'));send.remove();discard.disabled=false;const note=document.createElement('p');note.textContent=message;article.append(note);toast(message);return;}
          if(outcome===entryBusy){send.disabled=false;discard.disabled=false;toast((_householdText_app_js('Dieser Eintrag wird gerade an anderer Stelle übertragen oder verworfen. Lade die wartenden Änderungen neu, sobald das abgeschlossen ist.')));return;}
          if(outcome.kept){discard.disabled=false;send.disabled=false;toast(outcome.error.message+(_householdText_app_js(' · Eintrag bleibt zur Prüfung erhalten.')));}else{article.remove();toast(outcome.error.message+(_householdText_app_js(' · Der Eintrag wartet nicht mehr: Er wurde inzwischen übertragen oder verworfen.')));}});actions.append(send);}
        else{const p=document.createElement('p');p.textContent=problem;article.append(p);}
        article.append(actions);box.append(article);
      }
    }catch(error){box.textContent=error.message;}
  });
  // Explicit recipe drafts share logout/account isolation with the offline queue.
  function clearRecipeDrafts(all=false){try{for(const key of Object.keys(localStorage)){if(!key.startsWith('household-recipe-draft:'))continue;let draft;try{draft=JSON.parse(localStorage.getItem(key));}catch{}if(all||!draft||(user&&(draft.owner!==user||draft.household!==document.body.dataset.household))||!Number.isFinite(draft.expires)||draft.expires<=Date.now())localStorage.removeItem(key);}for(const key of Object.keys(sessionStorage)){if(key==='household-recipe-substitution-v1'){if(all)sessionStorage.removeItem(key);continue;}if(!key.startsWith('household-pantry-pending:'))continue;let locator;try{locator=JSON.parse(sessionStorage.getItem(key));}catch{}if(all||!locator||user&&(locator.user!==user||locator.household!==household))sessionStorage.removeItem(key);}}catch{}}
  clearRecipeDrafts();
  all('form[action="/logout"]').forEach(form=>form.addEventListener('submit',async event=>{event.preventDefault();clearRecipeDrafts(true);try{localStorage.removeItem('household-offline-owner');}catch{}try{await clearPrivateDeviceData(true);}catch{try{sessionStorage.setItem('household-device-cleanup-warning','1');}catch{}}event.target.submit();}));
  if(user){try{const owner=localStorage.getItem('household-offline-owner');if(owner&&owner!==user){clearPrivateDeviceData(true).catch(error=>toast(error.message));localStorage.removeItem('household-offline-owner');}if(location.pathname==='/change-password'){window.HouseholdRecipeDevice?.clear().catch(error=>toast(error.message));/* A mandatory password change is a restricted session: shopping denies its retained copies at once and needs a complete current fetch afterwards. */window.HouseholdShoppingDevice?.suspend().catch(error=>toast(error.message));}for(const device of [window.HouseholdPantryDevice,window.HouseholdShoppingDevice,window.HouseholdPushDevice,location.pathname==='/change-password'?null:window.HouseholdRecipeDevice])device?.observe(user,household).catch(error=>toast(error.message));}catch{}}
  if($('#queue-count'))queueOp('readonly',store=>store.count()).then(count=>$('#queue-count').textContent=count?(_householdText_app_js("%s Änderungen warten auf Prüfung nach der Anmeldung.", count)):'').catch(()=>{});
  const attachmentList=$('[data-attachments]');
  if(attachmentList)fetch(attachmentList.dataset.attachments,{headers:{Accept:'application/json'}}).then(r=>r.ok?r.json():[]).then(rows=>{for(const row of rows){const li=document.createElement('li');const a=document.createElement('a');a.href='/attachments/'+row.id;a.textContent=row.name;a.target='_blank';a.rel='noopener';if(row.preview){const img=document.createElement('img');img.src='/attachments/'+row.id+'/preview';img.alt='';img.width=96;img.height=96;img.loading='lazy';a.prepend(img);}li.append(a);attachmentList.append(li);}}).catch(()=>{});
  all('.ingredient-selection').forEach(group=>{const form=group.closest('form');const input=form.elements.servings;const update=()=>{const factor=Number(String(input.value).replace(',','.'))/Number(group.dataset.baseServings);all('.ingredient-choice',group).forEach(row=>{const label=$('[data-quantity]',row);if(!label?.dataset.quantity)return;const select=$('select',row);const from=label.dataset.unit,to=select?.value||from;const units={g:1,kg:1000,ml:1,l:1000,tsp:5,tbsp:15,piece:1};const quantity=Number(label.dataset.quantity)*factor*(units[from]||1)/(units[to]||1);label.textContent=Number.isFinite(quantity)?new Intl.NumberFormat((globalThis.HouseholdI18n?.locale?.() || 'de-AT'),{maximumFractionDigits:6}).format(quantity)+' '+to:(_householdText_app_js('Menge prüfen'));});};input.addEventListener('input',update);group.addEventListener('change',update);update();});
  all('[data-timer]').forEach(button=>button.addEventListener('click',()=>{if(button.dataset.running)return;button.dataset.running='true';const until=Date.now()+Number(button.dataset.timer)*1000;const refresh=()=>{const seconds=Math.max(0,Math.ceil((until-Date.now())/1000));button.textContent=seconds?(_householdText_app_js("%s:%s verbleibend", Math.floor(seconds/60), String(seconds%60).padStart(2,'0'))):(_householdText_app_js('Timer fertig · neu starten'));if(!seconds){clearInterval(tick);delete button.dataset.running;toast((_householdText_app_js('Koch-Timer ist abgelaufen.')));}};const tick=setInterval(refresh,1000);refresh();}));
  const report=$('#report');
  if(report){
    const status=document.createElement('p'),content=document.createElement('div');
    status.setAttribute('role','status');status.className='fine';report.replaceChildren(status,content);
    let regions=[],frame=null,loading=false;
    function measureReports(){
      if(frame!==null)return;
      frame=requestAnimationFrame(()=>{
        frame=null;
        const sizes=regions.map(({wrap,hint})=>({hint,overflow:wrap.scrollWidth>wrap.clientWidth+1}));
        for(const {hint,overflow}of sizes)hint.hidden=!overflow;
      });
    }
    const observer=typeof ResizeObserver==='function'?new ResizeObserver(measureReports):null;
    function watchReports(){
      for(const {wrap}of regions){observer?.observe(wrap);observer?.observe(wrap.firstElementChild);}
      addEventListener('resize',measureReports);measureReports();
    }
    addEventListener('pagehide',()=>{observer?.disconnect();removeEventListener('resize',measureReports);if(frame!==null)cancelAnimationFrame(frame);frame=null;});
    addEventListener('pageshow',event=>{if(event.persisted)watchReports();});
    async function loadReport(){
      if(loading)return;
      const restoreFocus=content.contains(document.activeElement);
      loading=true;report.setAttribute('aria-busy','true');status.textContent=(_householdText_app_js('Auswertung wird geladen …'));status.classList.remove('sr-only');
      observer?.disconnect();regions=[];content.replaceChildren();
      const controller=new AbortController(),timer=setTimeout(()=>controller.abort(),15000);
      try{
        const response=await fetch(report.dataset.report,{headers:{Accept:'application/json'},signal:controller.signal});
        const data=await response.json();
        if(!response.ok)throw new Error(data.error||(_householdText_app_js('Auswertung konnte nicht geladen werden.')));
        const sections={months:{title:(_householdText_app_js('Monatsausgaben')),columns:['month','amount_minor']},products:{title:(_householdText_app_js('Bestände')),columns:['name','stock','unit','minimum']},fillups:{title:(_householdText_app_js('Tankverlauf')),columns:['vehicle_name','series_label','date','odometer','quantity','fuel_type','full','missing','total_minor']},consumption:{title:(_householdText_app_js('Verbrauch')),columns:['vehicle_name','series_label','from_date','to_date','distance','quantity','per_100km','unit']}};
        const labels={month:(_householdText_app_js('Monat')),amount_minor:(_householdText_app_js('Betrag')),name:(_householdText_app_js('Name')),vehicle_name:(_householdText_app_js('Fahrzeug')),series_label:(_householdText_app_js('Kilometerzähler')),from_date:(_householdText_app_js('Von')),to_date:(_householdText_app_js('Bis')),unit:(_householdText_app_js('Einheit')),stock:(_householdText_app_js('Bestand')),minimum:(_householdText_app_js('Mindestbestand')),date:(_householdText_app_js('Datum')),per_100km:(_householdText_app_js('Verbrauch / 100 km')),distance:(_householdText_app_js('Strecke (km)')),quantity:(_householdText_app_js('Menge')),odometer:(_householdText_app_js('Kilometerstand')),total_minor:(_householdText_app_js('Gesamtpreis')),full:(_householdText_app_js('Vollgetankt')),missing:(_householdText_app_js('Fehlende Tankung')),fuel_type:(_householdText_app_js('Kraftstoff'))};
        for(const [name,section]of Object.entries(sections)){
          const rows=data[name];if(!Array.isArray(rows)||!rows.length)continue;
          const title=document.createElement('h2');title.textContent=section.title;
          const hint=document.createElement('p');hint.className='table-scroll-hint';hint.id='report-scroll-'+name;hint.hidden=true;hint.textContent=(_householdText_app_js('Weitere Spalten: Tabelle seitlich verschieben. Mit der Tastatur die Tabelle fokussieren und die Pfeiltasten verwenden.'));
          const wrap=document.createElement('div');wrap.className='table-scroll';wrap.setAttribute('aria-describedby',hint.id);wrap.tabIndex=0;wrap.setAttribute('role','region');wrap.setAttribute('aria-label',section.title+(_householdText_app_js(' · Tabelle horizontal verschiebbar')));
          const table=document.createElement('table'),thead=document.createElement('thead'),head=document.createElement('tr');
          for(const key of section.columns){const th=document.createElement('th');th.scope='col';th.textContent=labels[key];head.append(th);}thead.append(head);table.append(thead);
          const body=document.createElement('tbody');
          for(const row of rows){const tr=document.createElement('tr');for(const key of section.columns){const td=document.createElement('td');let value=row[key];if(value!==null&&value!==undefined){if(key.endsWith('_minor'))value=window.HouseholdReportValues.euroMinor(value);else if(['from_date','to_date','date'].includes(key))value=localDate(value);else if(typeof value==='boolean')value=value?(_householdText_app_js('Ja')):(_householdText_app_js('Nein'));else if(['stock','minimum','distance','quantity','per_100km','odometer'].includes(key))value=String(value).replace(/(\.\d*?)0+$/,'$1').replace(/\.$/,'').replace('.',(globalThis.HouseholdI18n?.language()==='en'?'.':','));else value=choiceText(value);}td.textContent=value??'–';tr.append(td);}body.append(tr);}table.append(body);wrap.append(table);content.append(title,hint,wrap);regions.push({wrap,hint});
        }

        status.textContent=regions.length?(_householdText_app_js('Auswertung geladen.')):(_householdText_app_js('Noch keine auswertbaren Daten.'));status.classList.toggle('sr-only',regions.length>0);
        watchReports();
        if(restoreFocus){report.tabIndex=-1;report.focus({preventScroll:true});}
      }catch(error){
        status.textContent=(_householdText_app_js('Auswertung nicht verfügbar.'));status.classList.remove('sr-only');
        content.replaceChildren();regions=[];
        const message=document.createElement('p'),retry=document.createElement('button');
        message.className='error-text';message.setAttribute('role','alert');
        message.textContent=error.name==='AbortError'?(_householdText_app_js('Das Laden dauert zu lange. Verbindung prüfen und erneut laden.')):error.message;
        retry.type='button';retry.textContent=(_householdText_app_js('Erneut laden'));retry.addEventListener('click',loadReport);
        content.append(message,retry);if(restoreFocus)retry.focus({preventScroll:true});
      }finally{clearTimeout(timer);loading=false;report.setAttribute('aria-busy','false');}
    }
    void loadReport();
  }
  addEventListener('beforeinstallprompt',event=>{event.preventDefault();deferredInstall=event;$('#install')?.removeAttribute('hidden');});
  $('#install')?.addEventListener('click',async()=>{await deferredInstall?.prompt();deferredInstall=null;$('#install').hidden=true;});
  if('serviceWorker'in navigator&&window.isSecureContext){navigator.serviceWorker.register('/sw.js',{scope:'/'}).then(registration=>{worker=registration.waiting;if(worker)$('#update').hidden=false;registration.addEventListener('updatefound',()=>{const installing=registration.installing;installing.addEventListener('statechange',()=>{if(installing.state==='installed'&&navigator.serviceWorker.controller){worker=registration.waiting;$('#update').hidden=false;}});});}).catch(()=>{});}
  $('#apply-update')?.addEventListener('click',()=>{worker?.postMessage({type:'ACTIVATE'});navigator.serviceWorker.addEventListener('controllerchange',()=>location.reload(),{once:true});});
})();
