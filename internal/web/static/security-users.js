const _householdText_security_users_js = (source, ...args) => { if (globalThis.HouseholdI18n) return globalThis.HouseholdI18n.t(source, ...args); let index = 0; return source.replace(/%%|%[sdv]/g, token => token === '%%' ? '%' : String(args[index++] ?? '')); };
(() => {
  'use strict';
  const dialog = document.querySelector('#new-household-user');
  const opener = document.querySelector('[data-open-user]');
  if (!dialog || !opener) return;
  const form = dialog.querySelector('form');
  // A created account is confirmed after the list reloads; the name is kept
  // only for that one reload in this tab.
  const flashKey = 'household-users-created';
  // The name is the one that was sent: the field stays editable while the request runs, and a second submit during it
  // is ignored by the shared handler (security.js, on document, so after this listener), so it keeps the sent name.
  let submittedName = '';
  form.addEventListener('submit', () => { if (form.getAttribute('aria-busy') === 'true') return; submittedName = form.elements.username.value.trim(); });
  form.addEventListener('household:security-saved', () => {
    try { sessionStorage.setItem(flashKey, JSON.stringify({name: submittedName, until: Date.now() + 30000})); } catch {}
  });
  try {
    const created = JSON.parse(sessionStorage.getItem(flashKey) || 'null'), notice = document.querySelector('#users-status');
    sessionStorage.removeItem(flashKey);
    if (created && created.until > Date.now() && typeof created.name === 'string' && created.name && notice) {
      notice.textContent = _householdText_security_users_js('Benutzer „%s“ wurde angelegt.', created.name);
      notice.hidden = false;
      notice.focus({preventScroll: true});
    }
  } catch {}
  const pending = () => form.getAttribute('aria-busy') === 'true';
  opener.addEventListener('click', () => {
    if (dialog.open) return;
    dialog.showModal();
    dialog.scrollTop = 0;
    form.elements.username.focus({preventScroll: true});
  });
  opener.disabled = false;
  dialog.querySelectorAll('[data-close-user]').forEach(button => button.addEventListener('click', () => {
    if (!pending()) dialog.close();
  }));
  dialog.addEventListener('cancel', event => { if (pending()) event.preventDefault(); });
  dialog.addEventListener('close', () => {
    form.reset();
    const status = form.querySelector('[data-security-status]');
    status.textContent = '';
    status.classList.remove('security-error');
    opener.focus({preventScroll: true});
  });
  addEventListener('pagehide', () => {
    form.reset();
    if (dialog.open) dialog.close();
  });
})();
