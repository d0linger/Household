'use strict';
// Rendered checks for the Werkbank refinement of Warm Midnight (DESIGN.md).
// Runs only against the disposable review fixture on loopback port 8101 and
// creates its own synthetic records; it never resets or reads other data.
const crypto = require('node:crypto');
const fs = require('node:fs');
const fsp = require('node:fs/promises');
const path = require('node:path');
const {chromium} = require('playwright');
const AxeBuilder = require('@axe-core/playwright').default;
const {answerConfirm} = require('./browser-confirm.cjs');

const base = process.env.HOUSEHOLD_BROWSER_URL || 'http://localhost:8101';
const target = new URL(base);
if (!['localhost', '127.0.0.1'].includes(target.hostname) || target.port !== '8101' || target.pathname !== '/') throw Error('Requires the isolated review server on port 8101');
const output = path.resolve('outputs/werkbank-review');
const handoff = process.env.HOUSEHOLD_BROWSER_HANDOFF;
const report = {checks: [], screenshots: [], accessibility: [], errors: [], externalRequests: [], passed: false};
const must = (condition, message) => { if (!condition) throw Error(message); report.checks.push(message); };
const viewports = {desktop: {width: 1440, height: 900}, laptop: {width: 1280, height: 800}, phone: {width: 390, height: 844}};
const glyphs = /^[\u2190\u2192\u2197\u21bb\uff0b\u2713\u00d7]$/;

async function axe(page, name) {
  // Colour transitions (0.15 s) must finish first: a half-faded button reads as a contrast failure. Endless animations
  // such as spinners are ignored.
  await page.waitForFunction(() => document.getAnimations().every(animation => animation.playState !== 'running' || animation.effect?.getTiming().iterations === Infinity), null, {timeout: 5000});
  const result = await new AxeBuilder({page}).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa']).analyze();
  report.accessibility.push({name, violations: result.violations.map(v => ({id: v.id, nodes: v.nodes.map(n => n.target)}))});
  must(result.violations.length === 0, 'No axe violations: ' + name + (result.violations.length ? ' ' + JSON.stringify(result.violations.map(v => [v.id, v.nodes.map(n => n.target)])) : ''));
}

async function shot(page, name) {
  const file = path.join(output, name + '.png');
  await page.screenshot({path: file, fullPage: false});
  report.screenshots.push(file);
}

async function api(page, method, url, body) {
  return page.evaluate(async ({method, url, body}) => {
    const response = await fetch(url, {method, headers: {'Content-Type': 'application/json', 'X-CSRF-Token': document.querySelector('meta[name="csrf-token"]').content, 'Idempotency-Key': crypto.randomUUID()}, body: body === undefined ? undefined : JSON.stringify(body)});
    const text = await response.text();
    let json = null;
    try { json = text ? JSON.parse(text) : null; } catch { json = null; }
    return {status: response.status, json, text: json ? '' : text.slice(0, 300)};
  }, {method, url, body});
}

async function prepare(page) {
  // Enables every module for the synthetic household and creates one record
  // for record-page checks.
  return page.evaluate(async () => {
    const csrf = document.querySelector('meta[name="csrf-token"]').content;
    let boot = await fetch('/api/v1/core/bootstrap').then(r => r.json());
    for (const module of boot.modules) {
      const state = boot.states[module.id];
      if (state.state === 'enabled') continue;
      const response = await fetch('/settings/modules/' + module.id, {method: 'POST', body: new URLSearchParams({csrf, enabled: 'true', version: String(state.version)})});
      if (!response.ok) throw Error('Unable to enable synthetic module ' + module.id);
    }
    boot = await fetch('/api/v1/core/bootstrap').then(r => r.json());
    const store = async name => {
      const response = await fetch('/api/v1/m/shopping/stores', {method: 'POST', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID()}, body: JSON.stringify({generation: boot.states.shopping.generation, data: {name}})});
      if (!response.ok) throw Error('Unable to create synthetic store: ' + response.status);
      return (await response.json()).id;
    };
    const suffix = Date.now(), disposableName = 'Werkbank Abriss ' + suffix;
    return {store: await store('Werkbank Markt ' + suffix), disposable: await store(disposableName), disposableName};
  });
}

async function setLocale(page, locale) {
  await page.goto(base + '/settings');
  const button = page.locator('form.language-control button[name=locale][value=' + locale + ']').first();
  if (await button.count()) await Promise.all([page.waitForNavigation(), button.click()]);
  must(await page.locator('html').getAttribute('data-locale') === locale, 'Interface language switched to ' + locale);
}

// Item 1: page title sizes, no kickers or glyph icons, sprig clearance,
// 44px standalone links and primary capture actions.
async function checkTokens(page, locale, fixture) {
  const pages = [['today', '/'], ['shopping', '/m/shopping/lists'], ['search', '/search?q=Werkbank'], ['fuel', '/m/fuel/workspace/overview'], ['meters', '/m/meters/workspace/overview'], ['store', '/m/shopping/stores/' + fixture.store], ['settings-modules', '/settings/modules'], ['recipe-editor', '/m/recipes/new'], ['expenses', '/m/expenses/editor'], ['pantry-stock', '/m/pantry/stock'], ['pantry-priority', '/m/pantry/priority']];
  for (const [viewportName, size] of Object.entries({desktop: viewports.desktop, phone: viewports.phone})) {
    await page.setViewportSize(size);
    for (const [name, url] of pages) {
      await page.goto(base + url);
      await page.waitForLoadState('networkidle');
      const label = `${name} ${viewportName} ${locale}`;
      const facts = await page.evaluate(() => {
        const h1 = document.querySelector('main h1');
        const style = h1 && getComputedStyle(h1);
        const texts = [];
        const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
        while (walker.nextNode()) { const value = walker.currentNode.nodeValue.trim(); if (value) texts.push(value); }
        const visible = node => { const rect = node.getBoundingClientRect(); return rect.width > 0 && rect.height > 0 && getComputedStyle(node).visibility !== 'hidden'; };
        // Known standalone patterns, plus any unclassed link that is the only content of its block.
        const alone = [...document.querySelectorAll('main a[href]:not([class])')].filter(node => node.parentElement?.children.length === 1 && node.parentElement.textContent.trim() === node.textContent.trim() && !node.closest('nav, h1, h2, h3, table'));
        const small = [...new Set([...document.querySelectorAll('main a.text-action, main a.back-link, main .workspace-object-context a, main .workspace-actions a, main .workspace-context a, main summary, #today-refresh, .today-shortcuts a'), ...alone])]
          .filter(visible).map(node => ({text: node.textContent.trim().slice(0, 40), height: node.getBoundingClientRect().height, width: node.getBoundingClientRect().width}))
          .filter(row => row.height < 43.5 || row.width < 43.5);
        const admin = document.body.dataset.admin === 'true';
        return {admin, size: style ? parseFloat(style.fontSize) : 0, lineHeight: style ? parseFloat(style.lineHeight) / parseFloat(style.fontSize) : 0, kickers: document.querySelectorAll('.eyebrow,.editorial-kicker,.shell-kicker').length, texts, small};
      });
      if (!facts.admin) {
        const expected = viewportName === 'phone' ? 32 : 40;
        must(Math.abs(facts.size - expected) < 0.6, `Page title is ${expected}px: ${label} (got ${facts.size})`);
        must(facts.lineHeight > 1.05 && facts.lineHeight < 1.15, `Page title line height is 1.1: ${label}`);
      }
      must(facts.kickers === 0, 'No eyebrow or kicker: ' + label);
      must(!facts.texts.some(text => glyphs.test(text)), 'No text glyph used as icon: ' + label + ' ' + JSON.stringify(facts.texts.filter(text => glyphs.test(text))));
      must(facts.small.length === 0, 'Standalone links have 44px targets: ' + label + ' ' + JSON.stringify(facts.small));
      if (name === 'fuel' || name === 'meters') {
        const capture = await page.evaluate(module => {
          const link = document.querySelector(module === 'fuel' ? '.workspace-actions a[data-pane="capture"]' : '.workspace-actions a[data-energy-pane="capture"]');
          if (!link) return null;
          const probe = document.createElement('span');
          probe.style.color = 'var(--accent)';
          document.body.append(probe);
          const accent = getComputedStyle(probe).color;
          probe.remove();
          return {background: getComputedStyle(link).backgroundColor, accent};
        }, name);
        must(capture && capture.background === capture.accent, `Capture task is the primary action: ${label}`);
      }
      if (locale === 'de' || viewportName === 'phone') await axe(page, label);
      if (['today', 'fuel', 'store'].includes(name)) await shot(page, `item1-${name}-${viewportName}-${locale}`);
    }
  }
  if (locale !== 'de') return;
  for (const size of [viewports.desktop, viewports.laptop, {width: 1280, height: 720}]) {
    await page.setViewportSize(size);
    await page.goto(base + '/');
    const clearance = await page.evaluate(() => {
      const sprig = document.querySelector('.sidebar-sprig'), links = [...document.querySelectorAll('.sidebar nav a')], account = document.querySelector('.sidebar-bottom');
      if (!sprig || !links.length || !account) return null;
      const box = sprig.getBoundingClientRect(), last = links.at(-1).getBoundingClientRect(), bottom = account.getBoundingClientRect();
      return {sprigTop: box.top, sprigBottom: box.bottom, height: box.height, lastBottom: last.bottom, accountTop: bottom.top};
    });
    must(clearance && (clearance.height === 0 || clearance.sprigTop >= clearance.lastBottom - 0.5), `Sidebar sprig stays below the last module link at ${size.width}x${size.height}`);
    must(clearance && (clearance.height === 0 || clearance.sprigBottom <= clearance.accountTop + 0.5), `Sidebar sprig stays above the account box at ${size.width}x${size.height}`);
  }
  await page.setViewportSize(viewports.laptop);
  await page.goto(base + '/');
  await shot(page, 'item1-sidebar-1280x800');
}

// Standalone links that only appear inside a dialog (F-N19).
async function checkDialogLinks(page) {
  await page.setViewportSize(viewports.phone);
  await page.goto(base + '/m/expenses/editor');
  await page.locator('#expense-add-line:not([disabled])').click();
  const link = page.locator('#expense-category-dialog[open] a[href="/m/expenses/categories"]');
  await link.waitFor();
  const box = await link.boundingBox();
  must(box && box.height >= 43.5, 'Category management link in the picker has a 44px target (got ' + (box && box.height) + ')');
  await page.keyboard.press('Escape');
  await page.setViewportSize(viewports.desktop);
}

// Item 2: one shared confirmation dialog and one backdrop policy.
const focusReturns = (page, id) => page.waitForFunction(expected => document.activeElement?.id === expected, id, {timeout: 3000}).then(() => true, () => false);
async function checkConfirmations(page, fixture) {
  const native = [];
  const onDialog = dialog => { if (dialog.type() !== 'beforeunload') native.push(dialog.message()); dialog.dismiss().catch(() => {}); };
  page.on('dialog', onDialog);
  for (const size of [viewports.desktop, viewports.phone]) {
    await page.setViewportSize(size);
    const label = size === viewports.phone ? 'phone' : 'desktop';
    await page.goto(base + '/m/shopping/stores/' + fixture.disposable);
    const opener = page.locator('[data-delete]'), dialog = page.locator('#confirm-dialog[open]');
    await opener.click();
    await dialog.waitFor();
    must(await page.getByRole('dialog', {name: '„' + fixture.disposableName + '“ löschen?', exact: true}).isVisible(), 'Delete confirmation names the record: ' + label);
    must((await dialog.locator('#confirm-delete').textContent()).trim() === 'Löschen', 'Confirming button carries the verb: ' + label);
    must(await page.evaluate(() => document.activeElement?.matches('#confirm-dialog [data-close]')), 'The safe answer has the initial focus: ' + label);
    await axe(page, 'shared confirmation ' + label);
    await shot(page, 'item2-confirm-' + label);
    await page.mouse.click(4, 4);
    must(await dialog.count() === 1, 'A backdrop press does not answer the confirmation: ' + label);
    await page.keyboard.press('Escape');
    await dialog.waitFor({state: 'hidden'});
    must(new URL(page.url()).pathname === '/m/shopping/stores/' + fixture.disposable, 'Escape keeps the record: ' + label);
    must(await page.evaluate(() => document.activeElement?.matches('[data-delete]')), 'Focus returns to the delete button: ' + label);
  }
  await page.setViewportSize(viewports.desktop);
  // Found by review: two presses before the question opens ask once; cancelling it leaves no second question.
  await page.evaluate(() => { const button = document.querySelector('[data-delete]'); button.click(); button.click(); });
  await page.locator('#confirm-dialog[open]').waitFor();
  await page.keyboard.press('Escape');
  await page.locator('#confirm-dialog[open]').waitFor({state: 'hidden'});
  await page.waitForTimeout(500);
  must(await page.locator('#confirm-dialog[open]').count() === 0, 'Two quick presses on delete ask once, and cancelling leaves no second question');
  // A confirmed deletion keeps focus on its button while the request runs and after it fails.
  let releaseDelete;
  const deleteHeld = new Promise(resolve => { releaseDelete = resolve; });
  const failDelete = async route => {
    if (route.request().method() !== 'DELETE') return route.continue();
    await deleteHeld;
    return route.fulfill({status: 503, contentType: 'application/json', body: JSON.stringify({error: 'Vorübergehend nicht erreichbar'})});
  };
  // Found by review: two queued questions are answered one after the other; the second opens the same dialog at once.
  const queued = page.evaluate(async () => [await globalThis.HouseholdConfirm({title: 'Erste Frage?', confirm: 'Ja'}), await globalThis.HouseholdConfirm({title: 'Zweite Frage?', confirm: 'Ja'})]);
  const firstQueued = page.evaluate(() => globalThis.HouseholdConfirm({title: 'Dritte Frage?', confirm: 'Ja'}));
  must(await answerConfirm(page, true, 'Erste Frage?') === 'Erste Frage?' && await answerConfirm(page, false, 'Dritte Frage?') === 'Dritte Frage?' && await answerConfirm(page, true, 'Zweite Frage?') === 'Zweite Frage?', 'Queued questions are answered in turn');
  must(JSON.stringify(await queued) === '[true,true]' && await firstQueued === false, 'Each queued question gets its own answer');
  await page.route('**/api/v1/m/shopping/stores/' + fixture.disposable, failDelete);
  const deleting = page.waitForRequest(request => request.method() === 'DELETE' && request.url().endsWith('/api/v1/m/shopping/stores/' + fixture.disposable));
  await page.locator('[data-delete]').click();
  await answerConfirm(page, true, '„' + fixture.disposableName + '“ löschen?');
  await deleting;
  must(await page.evaluate(() => document.activeElement?.matches('[data-delete]')), 'Focus stays on the delete button while the deletion runs');
  releaseDelete();
  await page.locator('#toast:not([hidden])').waitFor();
  must(await page.evaluate(() => document.activeElement?.matches('[data-delete]') && document.activeElement.getAttribute('aria-busy') === null), 'After a failed deletion focus is still on the delete button, ready for another try');
  await page.unroute('**/api/v1/m/shopping/stores/' + fixture.disposable, failDelete);
  must(new URL(page.url()).pathname === '/m/shopping/stores/' + fixture.disposable && (await api(page, 'GET', '/api/v1/m/shopping/stores/' + fixture.disposable)).status === 200, 'The failed deletion kept the record');
  await page.locator('[data-delete]').click();
  await Promise.all([page.waitForURL(url => url.pathname === '/m/shopping/stores'), answerConfirm(page, true, '„' + fixture.disposableName + '“ löschen?')]);
  const gone = await api(page, 'GET', '/api/v1/m/shopping/stores/' + fixture.disposable);
  must(gone.status === 404, 'Confirmed deletion removed the record');
  // A dialog with input ignores the backdrop; the navigation tray closes on it.
  await page.goto(base + '/m/shopping/lists');
  // A fresh household also shows the empty state's "Ersten Eintrag anlegen" opener.
  await page.locator('[data-open="create-dialog"]').first().click();
  await page.locator('#create-dialog[open]').waitFor();
  await page.mouse.click(4, 4);
  must(await page.locator('#create-dialog[open]').count() === 1, 'A dialog with input stays open on a backdrop press');
  await page.keyboard.press('Escape');
  await page.locator('.navigation-trigger').click();
  await page.locator('#more-dialog[open]').waitFor();
  await page.mouse.click(4, 450);
  await page.locator('#more-dialog[open]').waitFor({state: 'hidden'});
  must(true, 'The navigation tray closes on a backdrop press');
  // A discard guard asks in the shared dialog and keeps the draft on "Abbrechen".
  await page.goto(base + '/m/pantry/batches');
  await page.locator('#pb-new-intake').click();
  await page.locator('#pb-editor:not([hidden])').waitFor();
  await page.locator('#pb-home-button').click();
  must(await answerConfirm(page, false) === 'Ungespeicherte Eingaben verwerfen?', 'Leaving an unsaved batch asks the specific question');
  must(await page.locator('#pb-editor:not([hidden])').count() === 1, 'Cancelling keeps the unsaved batch open');
  // The guard disables its fieldset while it asks; focus returns once the controls are enabled again.
  must(await focusReturns(page, 'pb-home-button'), 'Focus returns to the control that asked, after the guard unlocks it');
  await page.locator('#pb-reload').click();
  await answerConfirm(page, false);
  must(await focusReturns(page, 'pb-reload'), 'Focus returns to a control the guard disabled while asking');
  await page.locator('#pb-home-button').click();
  await answerConfirm(page, true);
  await page.locator('#pb-editor[hidden]').waitFor({state: 'attached'});
  must(true, 'Confirming discards the batch and returns home');
  // Create dialogs name the action; a created account is confirmed by name, once.
  await page.goto(base + '/m/shopping/lists');
  await page.locator('[data-open="create-dialog"]').first().click();
  must(await page.getByRole('dialog', {name: 'Neuer Eintrag: Listen', exact: true}).isVisible(), 'Create dialog title names the action');
  await page.keyboard.press('Escape');
  const userName = 'werkbank_' + Date.now().toString(36);
  await page.goto(base + '/settings/users');
  const userDialog = page.locator('#new-household-user'), userOpener = page.locator('[data-open-user]');
  await userOpener.click();
  await page.mouse.click(4, 4);
  must(await userDialog.evaluate(dialog => dialog.open), 'A backdrop press keeps the credential dialog open');
  await page.keyboard.press('Escape');
  await userDialog.waitFor({state: 'hidden'});
  must(await userOpener.evaluate(button => button === document.activeElement), 'Escape closes the credential dialog and returns focus');
  await userOpener.click();
  const create = page.locator('form[action="/settings/users"]');
  await create.locator('[name=username]').fill(userName);
  await create.locator('[name=display_name]').fill('Werkbank Leser');
  await create.locator('[name=password]').fill('Werkbank reader ' + crypto.randomUUID());
  await create.locator('[name=role]').selectOption('reader');
  await create.getByRole('button', {name: 'Benutzer anlegen', exact: true}).click();
  await page.locator('.security-user').filter({hasText: userName}).waitFor();
  const notice = page.locator('#users-status');
  await notice.waitFor();
  must((await notice.textContent()).trim() === 'Benutzer „' + userName + '“ wurde angelegt.', 'Creating a user confirms the new account by name');
  must(await page.evaluate(() => document.activeElement?.id === 'users-status'), 'The creation confirmation receives focus');
  await axe(page, 'user created confirmation');
  await page.reload();
  must(await notice.isHidden(), 'The creation confirmation is shown only once');
  page.off('dialog', onDialog);
  must(native.length === 0, 'No native browser dialog appeared: ' + JSON.stringify(native));
}

// Item 3: one pending-state pattern (F-N04). A write shows "Wird gespeichert …"
// on its own row at once, other items stay usable, and an unresolved write goes
// out again with the same key: after a lost answer the server replays the
// committed change, after a server error it saves it once.
async function checkPendingStates(page) {
  const suffix = Date.now();
  await page.goto(base + '/m/shopping/lists');
  const fixture = await page.evaluate(async suffix => {
    const csrf = document.querySelector('meta[name="csrf-token"]').content;
    const boot = await fetch('/api/v1/core/bootstrap').then(r => r.json());
    const create = async (entity, data) => {
      const response = await fetch('/api/v1/m/shopping/' + entity, {method: 'POST', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID()}, body: JSON.stringify({data, generation: boot.states.shopping.generation})});
      if (!response.ok) throw Error('Unable to create synthetic shopping ' + entity + ': ' + response.status);
      return response.json();
    };
    const list = await create('lists', {name: 'Werkbank Einkauf ' + suffix});
    const items = {}, versions = {};
    for (const name of ['Haferflocken', 'Zitronen', 'Linsen', 'Kaffee']) {
      const item = await create('items', {list_id: list.id, name: name + ' ' + suffix, quantity: '1', unit_code: 'piece'});
      items[name] = item.id; versions[name] = Number(item.version);
    }
    return {list: list.id, items, versions};
  }, suffix);
  const seen = {}, plans = {};
  let release;
  const held = new Promise(resolve => { release = resolve; });
  const pattern = '**/api/v1/m/shopping/items/*/actions/check';
  await page.route(pattern, async route => {
    const request = route.request(), id = new URL(request.url()).pathname.split('/')[6];
    const attempt = {key: request.headers()['idempotency-key'], body: request.postData()};
    (seen[id] ||= []).push(attempt);
    const plan = plans[id]?.shift();
    if (plan === 'hold') { await held; return route.continue(); }
    if (plan === 'lose') { attempt.committed = (await route.fetch()).status(); return route.abort('failed'); }
    if (plan === 'fail') return route.fulfill({status: 503, contentType: 'application/json', body: JSON.stringify({error: 'Dienst vorübergehend nicht verfügbar.'})});
    return route.continue();
  });
  const name = item => item + ' ' + suffix;
  const check = item => page.locator('[data-shopping-check="' + fixture.items[item] + '"]');
  const row = item => page.locator('[data-shopping-item="' + fixture.items[item] + '"]');
  const checked = item => page.waitForFunction(id => document.querySelector('[data-shopping-check="' + id + '"]')?.getAttribute('aria-pressed') === 'true', fixture.items[item]);
  await page.goto(base + '/m/shopping/lists/' + fixture.list);
  await page.getByRole('button', {name: 'Erledigen: ' + name('Haferflocken'), exact: true}).waitFor();

  plans[fixture.items.Haferflocken] = ['hold'];
  await check('Haferflocken').focus();
  await page.keyboard.press('Enter');
  await row('Haferflocken').locator('.row-status', {hasText: 'Wird gespeichert …'}).waitFor();
  const holding = await check('Haferflocken').evaluate(el => ({busy: el.getAttribute('aria-busy'), disabled: el.disabled, focused: document.activeElement === el}));
  must(holding.busy === 'true' && !holding.disabled && holding.focused, 'A pending write says "Wird gespeichert …" on its row, marks its control busy and keeps focus there');
  await page.keyboard.press('Enter');
  await page.waitForTimeout(300);
  must(seen[fixture.items.Haferflocken].length === 1, 'Pressing a pending control again sends nothing new');
  await page.getByRole('button', {name: 'Erledigen: ' + name('Zitronen'), exact: true}).click();
  await checked('Zitronen');
  must(seen[fixture.items.Zitronen].length === 1 && await row('Haferflocken').locator('.row-status').count() === 1, 'Another item saves while the first write is still pending');
  await shot(page, 'pending-shopping-saving');
  await axe(page, 'shopping write pending');
  release();
  await checked('Haferflocken');
  must(await page.locator('.row-status').count() === 0, 'A confirmed write clears its pending state');
  await page.waitForFunction(() => !document.querySelector('#shopping-refresh')?.disabled);
  must((await page.locator('#shopping-message').textContent()).startsWith('Artikel erledigt.') && await row('Haferflocken').getByRole('button', {name: name('Haferflocken') + ': Abhaken rückgängig machen', exact: true}).isVisible(), 'The settling reload keeps the result and its undo');

  plans[fixture.items.Linsen] = ['lose'];
  await page.getByRole('button', {name: 'Erledigen: ' + name('Linsen'), exact: true}).click();
  await row('Linsen').locator('.row-status.error', {hasText: 'Nicht bestätigt. Vielleicht schon gespeichert.'}).waitFor();
  const resend = page.getByRole('button', {name: 'Erneut senden: ' + name('Linsen'), exact: true});
  must(await resend.isVisible() && (await resend.boundingBox()).height >= 43.5, 'An unanswered write offers "Erneut senden" with a 44px target');
  await shot(page, 'pending-shopping-unclear');
  await axe(page, 'shopping write unconfirmed');
  await resend.focus();
  await page.keyboard.press('Enter');
  await checked('Linsen');
  const linsen = seen[fixture.items.Linsen];
  must(linsen.length === 2 && linsen[0].committed >= 200 && linsen[0].committed < 300 && linsen[0].key === linsen[1].key && linsen[0].body === linsen[1].body, 'The resend repeats the committed but unanswered write with the identical key and body');
  // The settling reload after the resend repaints the list and restores focus; a slower machine can still be in it,
  // so the check waits for focus to arrive and names where it is if it does not.
  const focusBack = await page.waitForFunction(id => document.activeElement === document.querySelector('[data-shopping-check="' + id + '"]'), fixture.items.Linsen, {timeout: 3000}).then(() => true, () => false);
  const focusedNow = await page.evaluate(() => { const el = document.activeElement; return el ? el.tagName + ' ' + (el.getAttribute('aria-label') || el.textContent || '').trim().slice(0, 80) : 'none'; });
  must(focusBack, 'Focus returns to the item after the resend: ' + focusedNow);

  plans[fixture.items.Kaffee] = ['fail'];
  await page.getByRole('button', {name: 'Erledigen: ' + name('Kaffee'), exact: true}).click();
  await row('Kaffee').locator('.row-status.error', {hasText: 'Nicht gespeichert.'}).waitFor();
  await page.getByRole('button', {name: 'Erneut versuchen: ' + name('Kaffee'), exact: true}).click();
  await checked('Kaffee');
  const kaffee = seen[fixture.items.Kaffee];
  must(kaffee.length === 2 && kaffee[0].key === kaffee[1].key && kaffee[0].body === kaffee[1].body, 'A retry after a server error sends the identical key and body');
  await page.unroute(pattern);
  const state = await page.evaluate(async list => (await fetch('/api/v1/shopping/lists/' + list + '/items').then(r => r.json())).records.map(r => [r.id, {version: Number(r.version), checked: Boolean(r.checked_at)}]), fixture.list);
  const now = Object.fromEntries(state);
  for (const item of ['Haferflocken', 'Zitronen', 'Linsen', 'Kaffee']) {
    must(now[fixture.items[item]]?.checked && now[fixture.items[item]].version === fixture.versions[item] + 1, item + ' was checked off exactly once');
  }
  must(await page.locator('#shopping-conflict').isHidden(), 'No conflict was raised by a resend');

  // Chores keeps a write the server rolled back and resends it with the same key.
  await page.goto(base + '/m/chores/workspace/areas');
  const choresReady = () => page.waitForFunction(() => document.querySelector('#chores-workspace')?.getAttribute('aria-busy') === 'false');
  await choresReady();
  await page.getByRole('button', {name: 'Bereich anlegen', exact: true}).click();
  await page.locator('[name=name]').fill('Werkbank Bereich ' + suffix);
  const attempts = [], areaPlans = ['hold-fail'];
  let releaseArea;
  const areaHeld = new Promise(resolve => { releaseArea = resolve; });
  await page.route('**/api/v1/chores/areas', async route => {
    if (route.request().method() !== 'POST') return route.continue();
    attempts.push({key: route.request().headers()['idempotency-key'], body: route.request().postData()});
    const plan = areaPlans.shift();
    if (plan === 'hold-fail') await areaHeld;
    if (plan) return route.fulfill({status: 503, contentType: 'application/json', body: JSON.stringify({error: 'Dienst vorübergehend nicht verfügbar.'})});
    return route.continue();
  });
  const save = page.getByRole('button', {name: 'Bereich speichern', exact: true});
  await save.click();
  await page.waitForFunction(() => document.querySelector('#chores-status')?.textContent === 'Wird gespeichert …');
  must(await save.getAttribute('aria-busy') === 'true', 'A pending chores write says "Wird gespeichert …" and marks its submit button busy');
  releaseArea();
  await page.locator('#chores-retry:not([hidden])').waitFor();
  must(await page.locator('#chores-status').textContent() === 'Nicht gespeichert.' && (await page.locator('#chores-retry').textContent()).trim() === 'Erneut versuchen', 'A server error in chores says "Nicht gespeichert." and offers "Erneut versuchen"');
  must(await save.getAttribute('aria-busy') === null, 'The failed write releases its control');
  await axe(page, 'chores write not saved');
  await page.locator('#chores-retry').click();
  await choresReady();
  must(attempts.length === 2 && attempts[0].key === attempts[1].key && attempts[0].body === attempts[1].body, 'The chores retry sends the identical key and body');
  must(await page.locator('#chores-status').textContent() === 'Vorgang bestätigt.' && await page.locator('#chores-error').isHidden(), 'The confirmed chores retry says so');
  // A rolled-back write does not lock the form: a corrected submit replaces it with a new key and body.
  await page.goto(base + '/m/chores/workspace/areas');
  await choresReady();
  await page.getByRole('button', {name: 'Bereich anlegen', exact: true}).click();
  await page.locator('[name=name]').fill('Werkbank Bereich Entwurf ' + suffix);
  areaPlans.push('fail');
  await save.click();
  await page.locator('#chores-retry:not([hidden])').waitFor();
  await page.locator('[name=name]').fill('Werkbank Bereich korrigiert ' + suffix);
  await save.click();
  await choresReady();
  const corrected = attempts.at(-1), failed = attempts.at(-2);
  must(attempts.length === 4 && corrected.key !== failed.key && corrected.body.includes('Werkbank Bereich korrigiert') && failed.body.includes('Werkbank Bereich Entwurf') && await page.locator('#chores-error').isHidden() && await page.locator('#chores-status').textContent() === 'Änderung übernommen.', 'After a rolled-back write a corrected submit is saved as a new operation');
  await page.unroute('**/api/v1/chores/areas');

  // A confirmed expense write whose reload fails says it is saved, not still saving.
  await page.goto(base + '/m/expenses/editor');
  await page.waitForFunction(() => document.querySelector('#expense-fields') && !document.querySelector('#expense-fields').disabled);
  await page.locator('#expense-description').fill('Werkbank Entwurf ' + suffix);
  await page.locator('#expense-amount').fill('10.00');
  let reloads = 0;
  const bundleRead = url => url.pathname === '/api/v1/expenses/editor' && url.searchParams.has('entry');
  await page.route(bundleRead, route => (route.request().method() === 'GET' && reloads++ === 0) ? route.abort('failed') : route.continue());
  await page.locator('#expense-save').click();
  await page.locator('#expense-pending:not([hidden])').waitFor();
  must(await page.locator('#expense-status').textContent() === 'Entwurf gespeichert.', 'A confirmed expense save with a failed reload says "Entwurf gespeichert."');
  await page.locator('#expense-retry').click();
  await page.waitForFunction(() => document.querySelector('#expense-status')?.textContent.startsWith('Entwurf gespeichert. Der aktuelle vollständige Stand ist geladen.'));
  must(await page.locator('#expense-pending').isHidden(), 'Checking the confirmed save again loads the current state');
  await page.unroute(bundleRead);
}

// Item 6: empty and error states. Fuel's data surface keeps its empty text legible (F-N02), Today's first-run
// shopping link stays off the artwork (F-N07), hidden links never carry empty or foreign IDs (F-N21) and the
// household zone is named only when it differs from the device zone (F-N12).
async function checkEmptyStates(page) {
  await page.setViewportSize(viewports.desktop);
  await page.goto(base + '/m/fuel/workspace/costs');
  await page.locator('#fm-summary').waitFor({state: 'attached'});
  const empty = await page.locator('#fm-summary').evaluate(summary => {
    const probe = document.createElement('p'); probe.className = 'empty'; probe.textContent = 'Probe'; summary.append(probe);
    const style = getComputedStyle(probe), ground = getComputedStyle(summary).backgroundColor;
    const light = color => { const rgb = color.match(/[0-9.]+/g).slice(0, 3).map(Number).map(v => v / 255).map(v => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4); return rgb[0] * .2126 + rgb[1] * .7152 + rgb[2] * .0722; };
    const a = light(style.color), b = light(style.backgroundColor);
    const result = {image: style.backgroundImage, background: style.backgroundColor, ground, ratio: (Math.max(a, b) + .05) / (Math.min(a, b) + .05)};
    probe.remove();
    return result;
  });
  must(empty.image === 'none' && empty.background === empty.ground && empty.ratio >= 4.5, 'Fuel empty states sit on the data ground with legible text (light): ' + JSON.stringify(empty));
  // First run: no list yet. The link keeps its own row above the bottom-anchored art at every width.
  const firstRun = async route => {
    const response = await route.fetch();
    const json = await response.json();
    json.shopping = {state: 'ready', items: [], more: false, title: '', url: ''};
    await route.fulfill({response, json});
  };
  await page.route('**/api/v1/core/today', firstRun);
  for (const size of [viewports.desktop, viewports.laptop, {width: 1050, height: 900}, {width: 900, height: 900}, {width: 700, height: 900}, viewports.phone, {width: 320, height: 700}]) {
    await page.setViewportSize(size);
    await page.goto(base + '/');
    await page.locator('#today-shopping[aria-busy=false]').waitFor();
    const layout = await page.evaluate(() => {
      const link = document.querySelector('#today-shop-link').getBoundingClientRect(), art = document.querySelector('.today-shopping .shopping-art').getBoundingClientRect();
      const main = document.querySelector('.today-main')?.getBoundingClientRect(), side = document.querySelector('.today-side')?.getBoundingClientRect();
      return {text: document.querySelector('#today-shopping').textContent.trim(), linkBottom: link.bottom, artTop: art.top, sized: link.width > 0 && link.height > 0 && art.width > 0 && art.height > 0, overlap: !(link.right <= art.left || link.left >= art.right || link.bottom <= art.top || link.top >= art.bottom),
        grouped: Boolean(document.querySelector('#today-shopping')?.closest('.today-main > .today-progress')), beside: Boolean(main && side && side.left >= main.right - 1 && side.top < main.bottom), below: Boolean(main && side && side.top >= main.bottom - 1), overflow: document.documentElement.scrollWidth > document.documentElement.clientWidth + 1};
    });
    must(layout.text === 'Noch keine Einkaufsliste angelegt.' && layout.sized && !layout.overlap, 'First-run Today shopping link stays off the art at ' + size.width + 'px: ' + JSON.stringify(layout));
    must(layout.grouped && !layout.overflow && (size.width >= 1050 ? layout.beside : layout.below), 'First-run Today keeps "In Arbeit" in the main column, the side column ' + (size.width >= 1050 ? 'beside it' : 'below it') + ' and no overflow at ' + size.width + 'px: ' + JSON.stringify(layout));
    if (size.width === 1440) await shot(page, 'today-first-run-shopping');
  }
  await axe(page, 'today first run 320');
  await page.unroute('**/api/v1/core/today', firstRun);
  await page.setViewportSize(viewports.desktop);
  const today = await page.evaluate(async () => ({zone: (await fetch('/api/v1/core/today').then(r => r.json())).timezone, device: Intl.DateTimeFormat().resolvedOptions().timeZone}));
  await page.goto(base + '/');
  await page.locator('#today-shopping[aria-busy=false]').waitFor();
  const dateLine = await page.locator('#today-date').textContent();
  must(Boolean(today.zone) && dateLine.includes(today.zone) === (today.zone !== today.device), 'Today names the household zone only when it differs from the device zone: ' + JSON.stringify({dateLine, ...today}));
  // Placeholder links: no empty IDs on the cooking overview, no empty entry link on a new expense.
  await page.goto(base + '/m/recipes/cooking');
  must(await page.locator('a[href*="/history//"],a[href$="source_id="],a[href$="/history/stock"]').count() === 0, 'Cooking overview renders no placeholder history links');
  await page.goto(base + '/m/expenses/editor');
  must(await page.locator('#expense-detail-link').getAttribute('href') === null, 'A new expense renders no empty entry link');
  await axe(page, 'new expense editor');
}

// Item 5 (F-N24): search rows name module and collection, so a list and a store with similar titles differ.
async function checkSearch(page) {
  await page.goto(base + '/m/shopping/lists');
  const term = 'Werkbanksuche' + Date.now();
  await page.evaluate(async term => {
    const csrf = document.querySelector('meta[name="csrf-token"]').content;
    const boot = await fetch('/api/v1/core/bootstrap').then(r => r.json());
    for (const [entity, name] of [['lists', term], ['stores', term + ' Laden']]) {
      const response = await fetch('/api/v1/m/shopping/' + entity, {method: 'POST', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID()}, body: JSON.stringify({data: {name}, generation: boot.states.shopping.generation})});
      if (!response.ok) throw Error('Unable to create synthetic search record: ' + response.status);
    }
  }, term);
  for (const [locale, list, store] of [['de', 'Einkauf · Listen', 'Einkauf · Geschäfte'], ['en', 'Shopping · Lists', 'Shopping · Stores']]) {
    await setLocale(page, locale);
    await page.goto(base + '/search?q=' + encodeURIComponent(term));
    const rows = await page.locator('main .record-row').evaluateAll(links => links.map(link => ({title: link.querySelector('span').firstChild.textContent.trim(), meta: link.querySelector('small').textContent.trim(), glyph: /[\u2197\u2192]/.test(link.textContent), icon: link.querySelector('use')?.getAttribute('href') || ''})));
    const meta = title => rows.find(row => row.title === title)?.meta;
    // Similar earlier records may match too (trigram search); the two new ones must be told apart.
    must(meta(term) === list && meta(term + ' Laden') === store && rows.every(row => !row.glyph && row.icon.endsWith('icons.svg#chevron-right')), 'Search rows name module and collection (' + locale + '): ' + JSON.stringify(rows.slice(0, 4)));
    await axe(page, 'search results ' + locale);
    if (locale === 'de') await shot(page, 'search-module-collection');
  }
  await setLocale(page, 'de');
}

// Item 4 (F-N26): the one appearance control. Signed in it sits in the account tray; the settings page links to it.
async function chooseAppearance(page, theme) {
  await page.locator('#appearance-form [name=family]').selectOption(theme.startsWith('pink-') ? 'pink' : 'ocean');
  await page.locator('#appearance-form [name=mode][value=' + theme.replace('pink-', '') + ']').check();
  await page.locator('#appearance-form button.primary').click();
  await page.waitForFunction(value => window.HouseholdTheme.get() === value && document.querySelector('#appearance-form').getAttribute('aria-busy') !== 'true' && !document.querySelector('#appearance-status').hidden, theme);
  must(await page.locator('#appearance-status').textContent() === 'Darstellung gespeichert.' && await page.locator('#appearance-error').isHidden(), 'Appearance saved: ' + theme);
}

async function checkAccountTray(page) {
  await page.setViewportSize(viewports.desktop);
  await page.goto(base + '/');
  const original = await page.evaluate(() => window.HouseholdTheme.get());
  const counts = await page.evaluate(() => ({forms: document.querySelectorAll('#appearance-form').length, tray: document.querySelectorAll('#more-dialog #appearance-form').length, dialogs: document.querySelectorAll('#appearance-dialog').length, suns: document.querySelectorAll('.appearance-trigger').length}));
  must(counts.forms === 1 && counts.tray === 1 && counts.dialogs === 0 && counts.suns === 0, 'Signed in, the one appearance control lives in the account tray: ' + JSON.stringify(counts));
  await page.locator('.navigation-trigger').click();
  await page.locator('#more-dialog[open]').waitFor();
  must(await page.locator('#more-dialog .tray-close').evaluate(node => node === document.activeElement), 'The account tray still opens on its close control');
  must(await page.locator('#appearance-form [name=mode]:checked').inputValue() === original.replace('pink-', ''), 'The tray shows the theme in use');
  const posted = [];
  const watch = request => { if (new URL(request.url()).pathname === '/api/v1/core/preferences' && request.method() === 'POST') posted.push(request.postDataJSON()); };
  page.on('request', watch);
  for (const theme of ['light', 'dark', 'pink-light', 'pink-dark']) {
    await chooseAppearance(page, theme);
    await axe(page, 'account tray ' + theme);
  }
  page.off('request', watch);
  must(JSON.stringify(posted) === JSON.stringify([{theme: 'light'}, {theme: 'dark'}, {theme: 'pink-light'}, {theme: 'pink-dark'}]), 'Each tray choice saves exactly one theme to the account');
  await shot(page, 'tray-appearance-pink-dark');
  // The backdrop keeps the tray open while the appearance choice is unsaved or being saved, and closes it once nothing is pending.
  await page.locator('#appearance-form [name=mode][value=light]').check();
  await page.mouse.click(4, 450);
  must(await page.locator('#more-dialog[open]').count() === 1 && await page.locator('#appearance-form [name=mode]:checked').inputValue() === 'light', 'A backdrop press keeps the tray and its unsaved appearance choice');
  let releaseSave;
  const saveHeld = new Promise(resolve => { releaseSave = resolve; });
  const holdSave = async route => { await saveHeld; await route.continue(); };
  await page.route('**/api/v1/core/preferences', holdSave);
  await page.locator('#appearance-form button.primary').click();
  await page.waitForFunction(() => document.querySelector('#appearance-form').getAttribute('aria-busy') === 'true');
  await page.mouse.click(4, 450);
  must(await page.locator('#more-dialog[open]').count() === 1, 'A backdrop press keeps the tray while the choice is being saved');
  releaseSave();
  await page.waitForFunction(() => window.HouseholdTheme.get() === 'pink-light' && document.querySelector('#appearance-form').getAttribute('aria-busy') !== 'true');
  await page.unroute('**/api/v1/core/preferences', holdSave);
  await page.mouse.click(4, 450);
  await page.locator('#more-dialog[open]').waitFor({state: 'hidden'});
  must(true, 'Once the choice is saved, a backdrop press closes the tray');
  await page.locator('.navigation-trigger').click();
  await page.locator('#more-dialog[open]').waitFor();
  await chooseAppearance(page, 'pink-dark');
  // On phones the tray scrolls to every action, nothing runs off sideways and targets stay 44px.
  for (const width of [390, 320]) {
    await page.setViewportSize({width, height: 640});
    for (const selector of ['#appearance-form button.primary', '#more-dialog form[action="/logout"] button']) {
      const control = page.locator(selector);
      await control.scrollIntoViewIfNeeded();
      const fit = await control.evaluate(node => {
        const rect = node.getBoundingClientRect(), dialog = node.closest('dialog');
        const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2);
        return {height: rect.height, inside: rect.left >= 0 && rect.top >= 0 && rect.bottom <= innerHeight && rect.right <= innerWidth, uncovered: Boolean(hit && node.contains(hit)), sideways: dialog.scrollWidth - dialog.clientWidth};
      });
      must(fit.height >= 44 && fit.inside && fit.uncovered && fit.sideways <= 1, 'Tray control reachable at ' + width + 'px: ' + selector + ' ' + JSON.stringify(fit));
    }
    const targets = await page.locator('#appearance-form :is(select,.appearance-modes label,button)').evaluateAll(nodes => nodes.map(node => node.getBoundingClientRect().height));
    must(targets.length === 5 && targets.every(height => height >= 44), 'Appearance targets stay 44px at ' + width + 'px');
    if (width === 320) await shot(page, 'tray-appearance-320');
  }
  await page.setViewportSize(viewports.desktop);
  await page.locator('#appearance-form [name=family]').scrollIntoViewIfNeeded();
  await chooseAppearance(page, original);
  await page.keyboard.press('Escape');
  await page.locator('#more-dialog[open]').waitFor({state: 'hidden'});
  await page.goto(base + '/settings');
  must(await page.locator('#preferences [name=theme]').count() === 0, 'The settings device form keeps only offline consent');
  const opener = page.locator('#preferences [data-open="more-dialog"]');
  must(await opener.textContent() === 'Darstellung ändern', 'Settings names where the appearance is chosen');
  await opener.click();
  await page.locator('#more-dialog[open]').waitFor();
  must(await page.locator('#more-dialog #appearance-form').isVisible(), 'The settings link opens the tray with the appearance control');
  await page.keyboard.press('Escape');
  await page.locator('#more-dialog[open]').waitFor({state: 'hidden'});
  must(await opener.evaluate(node => node === document.activeElement), 'Closing the tray returns focus to the settings link');
  await axe(page, 'settings device section');
}

// Item 4 (F-N23): public pages keep the appearance dialog, share the DE/EN control, name password help and ask signed-out scans to sign in.
async function checkPublicPages(browser) {
  const context = await browser.newContext({viewport: viewports.phone, colorScheme: 'light', serviceWorkers: 'block'});
  await context.route('**/*', route => {
    const url = new URL(route.request().url());
    if (url.origin !== target.origin) { report.externalRequests.push(url.href); return route.abort(); }
    return route.continue();
  });
  const page = await context.newPage();
  page.on('pageerror', error => report.errors.push(String(error)));
  try {
    await page.goto(base + '/login');
    must(await page.locator('.login-help').textContent() === 'Passwort vergessen? Wende dich an die Person, die Household für euren Haushalt betreibt.', 'Login says who helps with a forgotten password');
    const control = selector => page.locator(selector).evaluate(node => { const rect = node.getBoundingClientRect(); return {text: node.textContent.trim(), label: node.getAttribute('aria-label'), lang: node.lang, width: rect.width, height: rect.height}; });
    const login = await control('.public-tools .language-control button');
    must(login.text === 'EN' && login.label === 'EN · Switch language to English' && login.width >= 44 && login.height >= 44, 'Login language control uses the 44px EN shorthand: ' + JSON.stringify(login));
    const posts = [];
    page.on('request', request => { if (new URL(request.url()).pathname === '/api/v1/core/preferences') posts.push(request.method()); });
    await page.locator('.public-tools .appearance-trigger').click();
    await page.locator('#appearance-dialog[open]').waitFor();
    must(await page.locator('#appearance-dialog [data-close]').count() === 1, 'The public appearance dialog has one close control');
    await chooseAppearance(page, 'dark');
    must(posts.length === 0, 'Signed out, the appearance stays on this device without a server save');
    await axe(page, 'login appearance dialog dark');
    await page.locator('#appearance-form [name=mode][value=light]').check();
    await page.mouse.click(4, 450);
    must(await page.locator('#appearance-dialog[open]').count() === 1, 'A backdrop press keeps the appearance dialog while a choice is unsaved');
    await page.locator('#appearance-form [name=mode][value=dark]').check();
    await page.mouse.click(4, 450);
    await page.locator('#appearance-dialog[open]').waitFor({state: 'hidden'});
    must(await page.evaluate(() => document.activeElement?.matches('.appearance-trigger')), 'The appearance dialog closes on a backdrop press and returns focus');
    await axe(page, 'login dark');
    await shot(page, 'public-login-dark');
    await page.goto(base + '/offline/recipes?lang=de');
    const offline = await control('.language-control a');
    must(offline.text === 'EN' && offline.label === login.label && offline.lang === 'en' && offline.width >= 44 && offline.height >= 44, 'Offline shells use the same DE/EN control: ' + JSON.stringify(offline));
    await Promise.all([page.waitForURL(url => url.searchParams.get('lang') === 'en'), page.locator('.language-control a').click()]);
    const english = await control('.language-control a');
    must(english.text === 'DE' && english.label === 'DE · Sprache auf Deutsch ändern' && english.lang === 'de', 'The offline switch offers DE in English');
    await page.goto(base + '/offline/scans?lang=de');
    await page.locator('#ps-connect').click();
    await page.locator('#ps-error:not([hidden])').waitFor();
    const prompt = await page.locator('#ps-error').evaluate(node => ({text: node.textContent, link: node.querySelector('a')?.getAttribute('href'), focused: node === document.activeElement}));
    must(prompt.text.startsWith('Nicht angemeldet. Zum Übernehmen von Scans zuerst anmelden.') && prompt.link === '/login' && prompt.focused, 'Signed out, checking the scan session asks to sign in: ' + JSON.stringify(prompt));
    await axe(page, 'offline scans signed out');
    await shot(page, 'public-scans-signed-out');
  } finally {
    await context.close();
  }
}

// Item 7, decision 1: direct completion of simple chores on Today. Its own
// context has no catch-all route, so sends during unload and logout are judged
// by server state, not by request interception.
async function checkTodayCompletion(browser, adminPage) {
  // Found by review: the suite's earlier components use up the bootstrap account's hourly sign-in budget (20 per account
  // and network), and this check signs in twice more (its own session, and again after the logout test). It therefore
  // signs in with an editor account of its own, created here. The first sign-in changes the password, as the server
  // requires for a new account, so this account uses three of its own sign-ins and none of the bootstrap account's.
  const todayUser = 'werkbank_heute_' + Date.now().toString(36), firstPassword = 'Werkbank Heute ' + crypto.randomUUID(), password = 'Werkbank Heute ' + crypto.randomUUID();
  await adminPage.goto(base + '/settings/users');
  await adminPage.locator('[data-open-user]').click();
  const createUser = adminPage.locator('form[action="/settings/users"]');
  await createUser.locator('[name=username]').fill(todayUser);
  await createUser.locator('[name=display_name]').fill('Werkbank Heute');
  await createUser.locator('[name=password]').fill(firstPassword);
  await createUser.locator('[name=role]').selectOption('editor');
  await createUser.getByRole('button', {name: 'Benutzer anlegen', exact: true}).click();
  await adminPage.locator('.security-user').filter({hasText: todayUser}).waitFor();
  const context = await browser.newContext({viewport: viewports.desktop, colorScheme: 'light', serviceWorkers: 'block'});
  const page = await context.newPage();
  page.on('pageerror', error => report.errors.push(String(error)));
  page.on('request', request => { const url = new URL(request.url()); if (/^https?:$/.test(url.protocol) && url.origin !== target.origin) report.externalRequests.push(url.href); });
  const sends = [];
  page.on('request', request => { const url = new URL(request.url()); if (request.method() === 'POST' && url.pathname.startsWith('/api/v1/chores/occurrences/')) sends.push({id: url.pathname.split('/').pop(), key: request.headers()['idempotency-key'], body: request.postData()}); });
  let changed = false;
  const signIn = async () => {
    await page.goto(base + '/login');
    await page.locator('[name=username]').fill(todayUser);
    await page.locator('[name=password]').fill(changed ? password : firstPassword);
    await Promise.all([page.waitForURL(url => url.pathname !== '/login'), page.getByRole('button', {name: /^Anmelden/}).click()]);
    if (new URL(page.url()).pathname === '/change-password') {
      must(!changed, 'The Today account changes its password only once');
      // A required password change is a public page: the appearance form applies on the device without a server call (DESIGN.md).
      const preferenceCalls = [], watch = request => { if (new URL(request.url()).pathname === '/api/v1/core/preferences') preferenceCalls.push(request.method()); };
      page.on('request', watch);
      await page.locator('[data-open="appearance-dialog"]').first().click();
      await page.locator('#appearance-form').evaluate(form => form.requestSubmit());
      await page.waitForFunction(() => !document.querySelector('#appearance-form').hasAttribute('aria-busy'));
      const saved = await page.evaluate(() => ({status: document.querySelector('#appearance-status').hidden ? '' : document.querySelector('#appearance-status').textContent.trim(), error: document.querySelector('#appearance-error').hidden ? '' : document.querySelector('#appearance-error').textContent.trim()}));
      page.off('request', watch);
      must(saved.status && !saved.error && preferenceCalls.length === 0, 'A required password change applies the appearance on the device without a server call: ' + JSON.stringify({saved, preferenceCalls}));
      await page.locator('#appearance-dialog [data-close]').click();
      await page.locator('[name=current]').fill(firstPassword);
      await page.locator('[name=next]').fill(password);
      await Promise.all([page.waitForURL(url => url.pathname === '/login'), page.getByRole('button', {name: 'Passwort speichern'}).click()]);
      changed = true;
      await signIn();
    }
  };
  const facts = async () => { const today = await api(page, 'GET', '/api/v1/core/today'); must(today.status === 200, 'Today API answers'); return today.json; };
  const completedOnServer = async id => {
    for (let i = 0; i < 20; i++) {
      const work = await api(page, 'GET', '/api/v1/chores/occurrences/' + id);
      if ((work.json?.occurrence || work.json?.item?.occurrence || work.json || {}).state === 'completed') return true;
      await page.waitForTimeout(250);
    }
    return false;
  };
  const ready = () => page.waitForFunction(() => document.querySelector('#today-tasks')?.getAttribute('aria-busy') === 'false');
  const row = title => page.locator('#today-tasks li').filter({hasText: title});
  const completeButton = title => row(title).getByRole('button', {name: `${title} als erledigt markieren`, exact: true});
  const undoButton = title => row(title).getByRole('button', {name: `${title}: Erledigung rückgängig machen`, exact: true});
  // The completed list shows at most six chores, so a saved one is judged by leaving the open rows and by server state.
  const saved = async (title, id) => {
    await page.waitForFunction(value => document.querySelector('#today-tasks')?.getAttribute('aria-busy') === 'false' && ![...document.querySelectorAll('#today-tasks li')].some(li => li.textContent.includes(value)), title, {timeout: 20000});
    must(await completedOnServer(id), 'The chore is completed on the server: ' + title);
  };
  const visibility = state => page.evaluate(value => {
    Object.defineProperty(document, 'visibilityState', {configurable: true, get: () => value});
    Object.defineProperty(document, 'hidden', {configurable: true, get: () => value === 'hidden'});
    document.dispatchEvent(new Event('visibilitychange'));
  }, state);
  // The status region is visually hidden (sr-only) unless it carries a visible notice.
  const notice = () => page.locator('#today-task-status').evaluate(status => status.classList.contains('sr-only') ? '' : status.textContent);
  // Cleanup after a scan: the row's own window may end at any moment, so undo is tried once and expiry is accepted.
  // Today ignores an undo within 400 ms of the completion; that wait only applies when the scan was fast, far from expiry.
  const cleanUp = async (button, reopened, since = 0) => {
    await page.waitForTimeout(Math.max(0, since + 450 - Date.now()));
    if (await button.click({timeout: 2000}).then(() => true, () => false)) await reopened.waitFor();
  };
  const hold = async title => { await completeButton(title).click(); await undoButton(title).waitFor(); await page.waitForTimeout(450); };
  try {
    await signIn();
    await setLocale(page, 'de');
    const run = Date.now().toString(36);
    const boot = await api(page, 'GET', '/api/v1/core/bootstrap');
    let today = await facts();
    // Today lists at most six open tasks of this member, earliest due first, ties in random id order. Any open task there,
    // a leftover of an interrupted run or (found by review) one an earlier check in the full suite left in this shared
    // household, could push a new chore past the six rows, so every task Today lists is skipped first.
    const skip = item => api(page, 'POST', '/api/v1/chores/occurrences/' + item.id, {generation: today.tasks.generation, version: item.version, action: 'skip'});
    for (let pass = 0; pass < 10 && (today.tasks?.items || []).some(item => Number.isInteger(item.version)); pass++) {
      for (const item of today.tasks.items) if (Number.isInteger(item.version)) await skip(item);
      today = await facts();
    }
    must(!(today.tasks?.items || []).length, 'Setup starts with no open task on Today: ' + (today.tasks?.items || []).map(item => item.title).join(', '));
    const create = async (title, checklist = []) => {
      // The series decoder wants every field, as the chores workspace sends them. The areas view also names the
      // generation, so the setup works on builds whose Today API does not carry it yet.
      const generation = today.tasks?.generation ?? (await api(page, 'GET', '/api/v1/chores/areas')).json?.generation;
      const command = {generation, version: 0, base_version: 0, title, description: '', materials: [], area_id: '', estimated_minutes: null, difficulty: null, priority: 2,
        schedule: {kind: 'once', interval: 1, anchor: 'scheduled', starts_on: today.day, local_time: '', timezone: today.timezone || 'Europe/Vienna', weekdays: [], months: [], month_day: 0, ends_on: '', dst_policy: 'civil-v1/forward-gap/early-fold'},
        assignment_kind: 'fixed', assignee_id: boot.json?.user?.membership_id, members: [], checklist, prerequisite_ids: [], effective_on: '', catch_up_from: '', acknowledge_past: false};
      const preview = await api(page, 'POST', '/api/v1/chores/series/preview', command);
      must(preview.status === 200 && preview.json?.normalized, 'Setup previews a once-only chore: ' + preview.status + ' ' + (preview.text || JSON.stringify(preview.json)).slice(0, 200));
      const saved = await api(page, 'POST', '/api/v1/chores/series', {generation: command.generation, version: 0, ...preview.json.normalized});
      must(saved.status >= 200 && saved.status < 300, 'Setup saves the chore: ' + saved.status + ' ' + (saved.text || JSON.stringify(saved.json)).slice(0, 200));
    };
    const [undoTitle, expiryTitle, retryTitle, logoutTitle, linkTitle, leaveTitle] = ['Rückgängig', 'Ablauf', 'Erneut', 'Abmelden', 'Link', 'Verlassen'].map(name => `Werkbank Aufgabe ${name} ${run}`);
    const stepsTitle = `Werkbank Aufgabe Pflicht ${run}`;
    // Screenshots and axe scans of held rows use chores of their own: a slow scan may use up the ten-second window, and
    // the timed assertions must not depend on how long it took.
    const viewTitle = `Werkbank Aufgabe Ansicht ${run}`;
    for (const title of [undoTitle, expiryTitle, retryTitle, logoutTitle, viewTitle]) await create(title);
    await create(stepsTitle, [{key: '', title: 'Pflichtschritt', required: true}]);
    today = await facts();
    const byTitle = Object.fromEntries((today.tasks?.items || []).map(item => [item.title, item]));
    await page.goto(base + '/');
    await ready();
    for (const title of [undoTitle, expiryTitle, retryTitle, logoutTitle, viewTitle]) must(await row(title).count() === 1, 'Today lists the new chore ' + title + ' (at most six open tasks)');
    // A held row for the screenshot and the axe scan. Its own window may expire during the scan; then it is saved,
    // and the facts and the page are read again before the timed checks.
    const pictured = async (title, name) => {
      await hold(title);
      await shot(page, name);
      await axe(page, name.replaceAll('-', ' '));
      await cleanUp(undoButton(title), completeButton(title));
    };
    await pictured(viewTitle, 'today-held-completion');
    today = await facts();
    for (const item of today.tasks?.items || []) byTitle[item.title] = item;
    await page.goto(base + '/');
    await ready();
    sends.length = 0; // setup writes (leftover skips, the pictured chore) are not Today's
    must(await row(undoTitle).evaluate(li => li.matches('.today-task-direct') && li.children[0].tagName === 'A' && li.children[1].matches('.today-task-control') && !li.children[0].querySelector('button')), 'A simple chore row keeps its link and its action side by side');
    must(await completeButton(undoTitle).count() === 1 && (await completeButton(undoTitle).textContent()).trim() === 'Erledigt', 'A simple chore offers "Erledigt" on Today');
    must(await row(stepsTitle).locator('button').count() === 0 && (await row(stepsTitle).locator('.today-task-verb').textContent()) === 'Abarbeiten', 'A chore with an open required step offers no direct completion, only "Abarbeiten"');
    const fraction = await page.locator('#today-fraction').textContent();

    // Undo: nothing is sent, the row and focus come back.
    await completeButton(undoTitle).click();
    await undoButton(undoTitle).waitFor();
    must(await row(undoTitle).evaluate(li => li.classList.contains('today-task-held')) && await undoButton(undoTitle).evaluate(button => button === document.activeElement), '"Erledigt" holds the row, offers "Rückgängig" and moves focus to it');
    must((await page.locator('#today-task-status').textContent()).includes('in 10 Sekunden') && await page.locator('#today-fraction').textContent() === fraction, 'The held completion is announced as pending and the progress does not move before a save');
    await page.waitForTimeout(450);
    await undoButton(undoTitle).click();
    await completeButton(undoTitle).waitFor();
    must(await completeButton(undoTitle).evaluate(button => button === document.activeElement) && (await page.locator('#today-task-status').textContent()).startsWith('Rückgängig gemacht.'), '"Rückgängig" restores "Erledigt", keeps focus and says the task stays open');

    // Double click, refresh during the window, expiry: exactly one send with the click-time facts.
    await completeButton(expiryTitle).dblclick();
    await undoButton(expiryTitle).waitFor();
    const heldAt = Date.now();
    must(await row(expiryTitle).evaluate(li => li.classList.contains('today-task-held')), 'A double click on "Erledigt" holds the chore instead of undoing it');
    await page.locator('#today-refresh').click();
    await ready();
    must(await undoButton(expiryTitle).count() === 1, 'A refresh during the window keeps the held row and its "Rückgängig"');
    must(sends.length === 0, 'Nothing is sent while "Rückgängig" is offered');
    // A second chore held shortly before the first saves keeps focus through the settle load.
    await page.waitForTimeout(Math.max(0, heldAt + 7000 - Date.now()));
    await hold(undoTitle);
    await saved(expiryTitle, byTitle[expiryTitle].id);
    must(sends.length === 1 && sends[0].id === byTitle[expiryTitle].id && sends[0].body === JSON.stringify({generation: today.tasks.generation, version: byTitle[expiryTitle].version, action: 'complete', actual_minutes: null}) && /^[0-9a-f-]{36}$/.test(sends[0].key || ''), 'The window end sends one completion with the click-time generation and version; the undone chore sent nothing: ' + JSON.stringify(sends));
    // The meter only shows while every open and done task fits on Today; when it shows, it moves after the save.
    must((await page.locator('#today-task-status').textContent()) === `${expiryTitle} ist erledigt.` && (fraction === '' || await page.locator('#today-fraction').textContent() !== fraction), 'After the save Today announces it and moves the progress');
    must(await undoButton(undoTitle).evaluate(button => button === document.activeElement), 'Focus stays on the other held chore\'s "Rückgängig" while the saved one leaves');
    await undoButton(undoTitle).click();
    await completeButton(undoTitle).waitFor();
    must(!sends.some(send => send.id === byTitle[undoTitle].id), 'The chore undone in its window sent nothing');

    // Hidden page: flush at once; a rolled-back send is offered again with the same key and body.
    let fail = true;
    await page.route('**/api/v1/chores/occurrences/*', route => { if (fail) { fail = false; return route.fulfill({status: 503, contentType: 'application/json', body: '{"error":"synthetic outage"}'}); } return route.fallback(); });
    await hold(retryTitle);
    const outage = page.waitForResponse(response => response.url().endsWith('/' + byTitle[retryTitle].id) && response.status() === 503);
    await visibility('hidden');
    await outage;
    await page.locator('#today-task-status:not(.sr-only)').waitFor();
    must(await page.locator('#today-tasks li').count() === 0 && !(await page.locator('#today-task-status').textContent()).includes(retryTitle), 'Hidden Today keeps no rows, and the unsent notice names no task');
    await visibility('visible');
    await ready();
    const retry = row(retryTitle).getByRole('button', {name: `Erneut versuchen: ${retryTitle}`, exact: true});
    await retry.waitFor();
    must((await row(retryTitle).locator('.today-task-note').textContent()) === 'Nicht gespeichert.' && await notice() === '' && !(await row(retryTitle).evaluate(li => li.classList.contains('today-task-held'))), 'Back on Today the row says "Nicht gespeichert." with "Erneut versuchen", is no longer struck through, and the generic notice is gone');
    await shot(page, 'today-completion-not-saved');
    await axe(page, 'today completion not saved');
    await retry.click();
    await saved(retryTitle, byTitle[retryTitle].id);
    const retried = sends.filter(send => send.id === byTitle[retryTitle].id);
    must(retried.length === 2 && retried[0].key === retried[1].key && retried[0].body === retried[1].body, 'The retry resends the identical key and body');
    await page.unroute('**/api/v1/chores/occurrences/*');

    // A newer version never replaces the click-time one: the server answers 409.
    await hold(undoTitle);
    const claimed = await api(page, 'POST', '/api/v1/chores/occurrences/' + byTitle[undoTitle].id, {generation: today.tasks.generation, version: byTitle[undoTitle].version, action: 'claim'});
    must(claimed.status === 200, 'Setup: another write changes the held chore: ' + claimed.status);
    const conflict = page.waitForResponse(response => response.url().endsWith('/' + byTitle[undoTitle].id) && response.request().method() === 'POST' && response.status() === 409);
    await visibility('hidden');
    await conflict;
    // The 409 is seen when its headers arrive, before Today reads the body and settles the write. Returning earlier
    // makes the reload quiet (a write is still held), so ready() would not wait for it: wait for the refusal first.
    await page.locator('#today-task-status:not(.sr-only)').waitFor();
    await visibility('visible');
    await ready();
    must(JSON.parse(sends.filter(send => send.id === byTitle[undoTitle].id).pop().body).version === byTitle[undoTitle].version, 'The held completion kept its click-time version');
    const refused = {notice: await notice(), open: await completeButton(undoTitle).count()};
    must(refused.notice.startsWith('Eine Aufgabe wurde inzwischen geändert') && refused.open === 1, 'A conflict is refused visibly and the chore stays open on Today: ' + JSON.stringify(refused));

    // An unclear send (no answer) is called unclear, also on a 320px phone, and is resent unchanged.
    await page.setViewportSize({width: 320, height: 700});
    let abort = true;
    await page.route('**/api/v1/chores/occurrences/*', route => { if (abort) { abort = false; return route.abort('connectionreset'); } return route.fallback(); });
    await hold(undoTitle);
    const lost = page.waitForEvent('requestfailed', request => request.url().endsWith('/' + byTitle[undoTitle].id));
    await visibility('hidden');
    await lost;
    await page.locator('#today-task-status:not(.sr-only)').waitFor();
    must((await notice()).startsWith('Eine Erledigung ist nicht bestätigt') && !(await notice()).includes(undoTitle), 'With no answer the notice says unclear, not "not saved", and names no task');
    await visibility('visible');
    await ready();
    const resend = row(undoTitle).getByRole('button', {name: `Erneut senden: ${undoTitle}`, exact: true});
    await resend.waitFor();
    must((await row(undoTitle).locator('.today-task-note').textContent()) === 'Nicht bestätigt. Vielleicht schon gespeichert.' && await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'The unclear row offers "Erneut senden" and fits 320px');
    await shot(page, 'today-completion-unclear-320');
    await axe(page, 'today completion unclear 320');
    await resend.click();
    await saved(undoTitle, byTitle[undoTitle].id);
    const resent = sends.filter(send => send.id === byTitle[undoTitle].id).slice(-2);
    must(resent.length === 2 && resent[0].key === resent[1].key && resent[0].body === resent[1].body, '"Erneut senden" repeats the key and body of the unclear send');
    await page.unroute('**/api/v1/chores/occurrences/*');
    await page.setViewportSize(viewports.desktop);

    // Logout during the window still saves before the session ends.
    await hold(logoutTitle);
    await page.locator('.navigation-trigger').click();
    await Promise.all([page.waitForURL(url => url.pathname === '/login'), page.locator('#more-dialog form[action="/logout"] button').click()]);
    await signIn();
    must(await completedOnServer(byTitle[logoutTitle].id), 'A completion held while signing out is saved before the session ends');

    // Leaving Today by a link or any other navigation sends the held completion.
    const hiddenTitle = `Werkbank Aufgabe Versteckt ${run}`, phoneTitle = `Werkbank Aufgabe Telefon ${run}`;
    for (const title of [linkTitle, leaveTitle, hiddenTitle, phoneTitle]) await create(title);
    today = await facts();
    for (const item of today.tasks?.items || []) byTitle[item.title] = item;
    must([linkTitle, leaveTitle, hiddenTitle, phoneTitle].every(title => byTitle[title]), 'Today lists the chores for the navigation, hidden and phone checks');
    await page.goto(base + '/');
    await ready();
    await hold(linkTitle);
    await Promise.all([page.waitForURL(url => url.pathname.startsWith('/m/shopping')), page.locator('#today-shop-link').click()]);
    must(await completedOnServer(byTitle[linkTitle].id), 'Following a link during the window saves the held completion');
    await page.goto(base + '/');
    await ready();
    await hold(leaveTitle);
    await page.goto(base + '/m/shopping/lists');
    must(await completedOnServer(byTitle[leaveTitle].id), 'Leaving Today otherwise (pagehide) saves the held completion');

    // A save while Today is hidden writes nothing that names the task.
    await page.goto(base + '/');
    await ready();
    await hold(hiddenTitle);
    const quietSave = page.waitForResponse(response => response.url().endsWith('/' + byTitle[hiddenTitle].id) && response.status() === 200);
    await visibility('hidden');
    await quietSave;
    await page.waitForTimeout(200);
    must(await page.locator('#today-task-status').textContent() === '' && await page.locator('#today-tasks li').count() === 0, 'A save while Today is hidden leaves the cleared page without the task title');
    await visibility('visible');
    await ready();
    await saved(hiddenTitle, byTitle[hiddenTitle].id);

    // German held rows on phones, each on a chore of its own (see pictured above).
    const phoneTitles = {390: `Werkbank Aufgabe Telefon 390 ${run}`, 320: `Werkbank Aufgabe Telefon 320 ${run}`};
    for (const title of Object.values(phoneTitles)) await create(title);
    today = await facts();
    for (const item of today.tasks?.items || []) byTitle[item.title] = item;
    await page.goto(base + '/');
    await ready();
    for (const width of [390, 320]) {
      await page.setViewportSize({width, height: 760});
      const title = phoneTitles[width];
      await hold(title);
      must(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `The held row fits ${width}px`);
      await shot(page, `today-held-completion-${width}`);
      if (width === 320) await axe(page, 'today held completion 320');
      await cleanUp(undoButton(title), completeButton(title));
    }

    // English labels and the phone layout ("Erledigt" is "Completed" throughout the English interface).
    await setLocale(page, 'en');
    await page.setViewportSize(viewports.phone);
    await page.goto(base + '/');
    await ready();
    const done = row(phoneTitle).getByRole('button', {name: `Mark ${phoneTitle} as completed`, exact: true});
    must(await done.count() === 1 && (await done.textContent()).trim() === 'Completed', 'English Today offers "Completed" with a name that contains it');
    const doneAt = Date.now();
    await done.click();
    const undo = row(phoneTitle).getByRole('button', {name: `${phoneTitle}: undo completion`, exact: true});
    await undo.waitFor();
    must((await undo.textContent()).trim() === 'Undo' && await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'English Today offers "Undo" and the held row fits the phone width');
    await shot(page, 'today-held-completion-phone-en');
    await axe(page, 'today held completion phone en');
    // The window may have ended during the scan; the English undo is cleanup, so expiry is accepted.
    await cleanUp(undo, row(phoneTitle).getByRole('button', {name: `Mark ${phoneTitle} as completed`, exact: true}), doneAt);
    today = await facts();
    for (const item of today.tasks.items) if ([phoneTitle, stepsTitle, viewTitle, ...Object.values(phoneTitles)].includes(item.title)) await skip(item);
    await setLocale(page, 'de');
  } finally {
    await context.close();
  }
}

(async () => {
  await fsp.mkdir(output, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.CHROME_PATH || (process.platform === 'win32' ? 'C:/Program Files/Google/Chrome/Application/chrome.exe' : undefined)});
  try {
    const shared = handoff && fs.existsSync(handoff);
    const context = await browser.newContext({viewport: viewports.desktop, colorScheme: 'light', serviceWorkers: 'block', ...(shared ? {storageState: handoff} : {})});
    await context.route('**/*', route => {
      const url = new URL(route.request().url());
      // A request a page-level route of a step has already answered (or one whose page closed) cannot be continued
      // here; that is expected and must not end the run. Any other failure is reported.
      const settle = failure => { if (!/already handled|closed/i.test(String(failure?.message))) report.errors.push('Route ' + url.pathname + ': ' + String(failure?.message || failure)); };
      if (url.origin !== target.origin) { report.externalRequests.push(url.href); return route.abort().catch(settle); }
      return route.continue().catch(settle);
    });
    const page = await context.newPage();
    page.on('pageerror', error => report.errors.push(String(error)));
    const password = process.env.HOUSEHOLD_BROWSER_PASSWORD || 'Browser review only 1234';
    if (shared) {
      await page.goto(base + '/');
      must(new URL(page.url()).pathname !== '/login', 'Shared suite session authorized');
    } else {
      await page.goto(base + '/login');
      await page.locator('[name=username]').fill('bootstrap');
      await page.locator('[name=password]').fill(password);
      await Promise.all([page.waitForURL(url => url.pathname !== '/login'), page.getByRole('button', {name: /^Anmelden/}).click()]);
      must(new URL(page.url()).pathname !== '/change-password', 'Fixture password was already changed by the suite');
    }
    const fixture = await prepare(page);
    for (const locale of ['de', 'en']) {
      await setLocale(page, locale);
      await checkTokens(page, locale, fixture);
    }
    await setLocale(page, 'de');
    await checkConfirmations(page, fixture);
    await checkDialogLinks(page);
    await checkPendingStates(page);
    await checkAccountTray(page);
    await checkPublicPages(browser);
    await checkSearch(page);
    await checkEmptyStates(page);
    await checkTodayCompletion(browser, page);
    must(report.errors.length === 0, 'No page errors: ' + report.errors.join('; '));
    must(report.externalRequests.length === 0, 'No external requests');
    // Passed only once the handoff for the next check is saved too.
    if (handoff) await context.storageState({path: handoff});
    report.passed = true;
    console.log(`Werkbank browser check passed: ${report.checks.length} checks, ${report.accessibility.length} axe scans`);
  } catch (error) {
    report.failure = String(error);
    throw error;
  } finally {
    // The browser closes even when the report cannot be written, so a failed write cannot leave the run waiting.
    try { await fsp.writeFile(path.join(output, 'report.json'), JSON.stringify(report, null, 2)); } finally { await browser.close(); }
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
