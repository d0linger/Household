'use strict';
// Rendered checks for the Werkbank module flows (DESIGN.md, Phase B of the
// Werkbank refinement). Runs only against the disposable review fixture on
// loopback port 8101 and creates its own synthetic records. Every section can
// run alone: HOUSEHOLD_WERKBANK_FLOWS=shopping-undo,shopping-conflict runs
// those two; without it every section runs. The browser suite drops the
// selection, so it always runs every section.
const fs = require('node:fs');
const fsp = require('node:fs/promises');
const path = require('node:path');
const crypto = require('node:crypto');
const {chromium} = require('playwright');
const AxeBuilder = require('@axe-core/playwright').default;

const base = process.env.HOUSEHOLD_BROWSER_URL || 'http://localhost:8101';
const target = new URL(base);
if (!['localhost', '127.0.0.1'].includes(target.hostname) || target.port !== '8101' || target.pathname !== '/') throw Error('Requires the isolated review server on port 8101');
const output = path.resolve('outputs/werkbank-flows-review');
const handoff = process.env.HOUSEHOLD_BROWSER_HANDOFF;
const report = {checks: [], screenshots: [], accessibility: [], errors: [], externalRequests: [], sections: [], passed: false};
const must = (condition, message) => { if (!condition) throw Error(message); report.checks.push(message); };
// A barrier for a request to reach the server or a route: a regression that never sends it, or a route handler that
// fails before it signals, ends the check with a named failure instead of hanging before the report and cleanup.
const within = (promise, ms, label) => { let timer; return Promise.race([promise, new Promise((_, reject) => { timer = setTimeout(() => reject(Error(label + ': not within ' + ms + ' ms')), ms); })]).finally(() => clearTimeout(timer)); };
const desktop = {width: 1440, height: 900}, phone = {width: 390, height: 844};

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

async function setLocale(page, locale) {
  await page.goto(base + '/settings');
  const button = page.locator('form.language-control button[name=locale][value=' + locale + ']').first();
  if (await button.count()) await Promise.all([page.waitForNavigation(), button.click()]);
  must(await page.locator('html').getAttribute('data-locale') === locale, 'Interface language switched to ' + locale);
}

async function enableModules(page) {
  await page.goto(base + '/settings');
  await page.evaluate(async () => {
    const csrf = document.querySelector('meta[name="csrf-token"]').content;
    const boot = await fetch('/api/v1/core/bootstrap').then(r => r.json());
    for (const module of boot.modules) {
      const state = boot.states[module.id];
      if (state.state === 'enabled') continue;
      const response = await fetch('/settings/modules/' + module.id, {method: 'POST', body: new URLSearchParams({csrf, enabled: 'true', version: String(state.version)})});
      if (!response.ok) throw Error('Unable to enable synthetic module ' + module.id);
    }
  });
}

const noOverflow = page => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1);

// Shopping: a synthetic list with the given items ({name, quantity, unit_code, note}).
async function shoppingList(page, title, items) {
  await page.goto(base + '/m/shopping/lists');
  return page.evaluate(async ({title, items}) => {
    const csrf = document.querySelector('meta[name="csrf-token"]').content;
    const boot = await fetch('/api/v1/core/bootstrap').then(r => r.json());
    const create = async (entity, data) => {
      const response = await fetch('/api/v1/m/shopping/' + entity, {method: 'POST', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID()}, body: JSON.stringify({data, generation: boot.states.shopping.generation})});
      if (!response.ok) throw Error('Unable to create synthetic shopping ' + entity + ': ' + response.status + ' ' + await response.text());
      return response.json();
    };
    const list = await create('lists', {name: title});
    const ids = {};
    for (const item of items) ids[item.name] = (await create('items', {list_id: list.id, quantity: '1', unit_code: 'piece', ...item})).id;
    return {list: list.id, items: ids, generation: boot.states.shopping.generation};
  }, {title, items});
}

function shoppingPage(page, fixture) {
  const check = name => page.locator('[data-shopping-check="' + fixture.items[name] + '"]');
  const row = name => page.locator('[data-shopping-item="' + fixture.items[name] + '"]');
  const pressed = (name, value) => page.waitForFunction(({id, value}) => document.querySelector('[data-shopping-check="' + id + '"]')?.getAttribute('aria-pressed') === value, {id: fixture.items[name], value});
  const open = async () => { await page.goto(base + '/m/shopping/lists/' + fixture.list); await page.locator('[data-shopping-check]').first().waitFor(); };
  // Whether the item's check button holds focus, read in one page call: a list refresh may replace the row between a
  // locator's lookup and its evaluation, and the replaced (detached) button it then reads is never the focused one,
  // though the page has moved focus to the new button.
  const focused = name => page.evaluate(id => document.activeElement?.dataset.shoppingCheck === id, fixture.items[name]);
  return {check, row, pressed, open, focused};
}

// Item 8: a checked row stays in place for about 10 s with its own "Rückgängig".
async function checkShoppingUndo(page) {
  const suffix = Date.now().toString(36);
  const names = ['Brot', 'Milch', 'Butter'].map(name => name + ' ' + suffix);
  const fixture = await shoppingList(page, 'Werkbank Rückgängig ' + suffix, names.map(name => ({name, group_name: 'Frisch'})));
  const {check, row, pressed, open, focused} = shoppingPage(page, fixture);
  const writes = [];
  page.on('request', request => { if (request.method() === 'POST' && request.url().includes('/actions/check')) writes.push({id: new URL(request.url()).pathname.split('/')[6], body: JSON.parse(request.postData() || '{}')}); });
  await open();
  const [brot, milch, butter] = names;
  await check(brot).focus();
  await page.keyboard.press('Enter');
  await pressed(brot, 'true');
  const checkedAt = Date.now();
  const undo = name => row(name).getByRole('button', {name: name + ': Abhaken rückgängig machen', exact: true});
  await undo(brot).waitFor();
  must(await row(brot).evaluate(el => !el.closest('.shopping-completed') && el.classList.contains('is-recent')), 'A checked row stays in its group instead of jumping to the completed list');
  // Lookup, text and size in one page call: a list refresh may replace the row between steps, and a locator resolves
  // the element before it evaluates, so a replaced (detached) button would read its text with a height of 0.
  const undoShape = await page.evaluate(({id, label}) => {
    const el = [...document.querySelectorAll('[data-shopping-item="' + id + '"] button')].find(button => button.getAttribute('aria-label') === label);
    return el ? {text: el.textContent.trim(), height: el.getBoundingClientRect().height, connected: el.isConnected} : null;
  }, {id: fixture.items[brot], label: brot + ': Abhaken rückgängig machen'});
  must(undoShape && undoShape.text === 'Rückgängig' && undoShape.height >= 44, 'The row offers its own 44px "Rückgängig" named after the item: ' + JSON.stringify(undoShape));
  must(await focused(brot), 'Focus stays on the checked item');
  must(await page.locator('#shopping-message button').count() === 0 && (await page.locator('#shopping-message').textContent()).startsWith('Artikel erledigt.'), 'The status only announces; undo is no longer a detached message button');
  // A person's next tap on the same item comes later than the 400 ms double-tap guard after the confirmed check.
  await page.waitForTimeout(Math.max(0, 450 - (Date.now() - checkedAt)));
  await undo(brot).click();
  await pressed(brot, 'false');
  must(await undo(brot).count() === 0 && writes.filter(write => write.id === fixture.items[brot]).map(write => write.body.data.checked).join() === 'true,false', 'Undo sends the reverse check action once and the row is open again');
  await page.waitForFunction(() => document.querySelector('#shopping-message')?.textContent.startsWith('Artikel wieder geöffnet.'));
  must(true, 'Undo is announced');
  await check(milch).click();
  await pressed(milch, 'true');
  await undo(milch).focus();
  // The scan and screenshot of a held row use this item, whose window only has to expire: a slow scan cannot make the
  // undo above fail, and focus stays on its undo for the expiry check.
  await axe(page, 'shopping row held in place, desktop de');
  await shot(page, 'shopping-undo-held-desktop-de');
  await page.waitForFunction(id => document.querySelector('[data-shopping-item="' + id + '"]')?.closest('.shopping-completed'), fixture.items[milch], {timeout: 14000});
  must(await undo(milch).count() === 0, 'After about 10 s the row moves to the completed list without its undo');
  must(await page.evaluate(() => Boolean(document.activeElement?.dataset.shoppingCheck)), 'Focus on an expired undo moves to an item, never to the page');
  // Found by review: a check whose answer was lost and that a later reload confirms keeps the row's undo.
  const lost = async route => { const answer = await route.fetch(); if (!answer.ok()) throw Error('Lost check failed on the server: ' + answer.status()); await route.fulfill({status: 504, contentType: 'application/json', body: '{"error":"Gateway Timeout"}'}); };
  await page.route('**/' + fixture.items[butter] + '/actions/check', lost);
  await check(butter).click();
  await page.waitForFunction(() => (document.querySelector('#shopping-message')?.textContent || '').includes('Vielleicht schon gespeichert'));
  const lostAt = Date.now();
  await page.unroute('**/' + fixture.items[butter] + '/actions/check', lost);
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await undo(butter).waitFor({timeout: 8000});
  must(await row(butter).evaluate(el => !el.closest('.shopping-completed')), 'A lost check that a reload confirms stays in place with its undo');
  // Found by review: like the undo above, the tap comes after the 400 ms double-tap guard of the settled check.
  await page.waitForTimeout(Math.max(0, 450 - (Date.now() - lostAt)));
  await undo(butter).click();
  await pressed(butter, 'false');
  await page.setViewportSize(phone);
  await setLocale(page, 'en');
  await open();
  await check(butter).click();
  await pressed(butter, 'true');
  const undoEn = row(butter).getByRole('button', {name: butter + ': undo check-off', exact: true});
  await undoEn.waitFor();
  must((await undoEn.innerText()).trim() === 'Undo' && await noOverflow(page), 'English phone row offers "Undo" without sideways overflow');
  await axe(page, 'shopping row held in place, phone en');
  await shot(page, 'shopping-undo-held-phone-en');
  await setLocale(page, 'de');
  await page.setViewportSize(desktop);
}

// Item 8: recognition is a preview with two explicit choices; Enter never decides.
async function checkShoppingRecognition(page) {
  const suffix = Date.now().toString(36);
  const fixture = await shoppingList(page, 'Werkbank Erkennung ' + suffix, [{name: 'Start ' + suffix}]);
  const posts = [];
  page.on('request', request => { if (request.method() === 'POST' && new URL(request.url()).pathname === '/api/v1/m/shopping/items') posts.push(JSON.parse(request.postData() || '{}').data); });
  const {open} = shoppingPage(page, fixture);
  await open();
  const input = page.locator('#shopping-quick-add [name=name]');
  const preview = page.locator('#shopping-parse');
  await input.fill('2×500g Nudeln ' + suffix);
  await preview.waitFor();
  must((await preview.locator('p').innerText()).includes('Erkannt: Nudeln ' + suffix) && (await preview.locator('p').innerText()).includes('1000 g'), 'The preview names the recognised item and amount');
  must(await page.getByRole('button', {name: 'Erkannt hinzufügen', exact: true}).isVisible() && await page.getByRole('button', {name: 'Als Text', exact: true}).isVisible() && await page.locator('#shopping-add').isHidden(), 'The preview offers "Erkannt hinzufügen" and "Als Text" instead of a plain add');
  await axe(page, 'shopping recognition preview, desktop de');
  await input.press('Enter');
  await page.waitForTimeout(400);
  must(posts.length === 0, 'Enter with a recognition sends nothing');
  must(await page.locator('#shopping-apply-parse').evaluate(el => el === document.activeElement) && (await page.locator('#shopping-message').textContent()).includes('Erkennung prüfen'), 'Enter asks for the choice and moves focus to "Erkannt hinzufügen"');
  await page.locator('#shopping-apply-parse').click();
  await page.getByRole('button', {name: 'Erledigen: Nudeln ' + suffix, exact: true}).waitFor();
  must(posts.length === 1 && posts[0].name === 'Nudeln ' + suffix && posts[0].quantity === '1000' && posts[0].unit_code === 'g', '"Erkannt hinzufügen" sends the recognised name, amount and unit');
  must(await input.inputValue() === '' && await preview.isHidden() && await page.locator('#shopping-add').isVisible(), 'A confirmed add clears the input and the preview');
  await input.fill('3 Eier vom Hof ' + suffix);
  await preview.waitFor();
  await page.getByRole('button', {name: 'Als Text', exact: true}).click();
  await page.getByRole('button', {name: 'Erledigen: 3 Eier vom Hof ' + suffix, exact: true}).waitFor();
  must(posts.length === 2 && posts[1].name === '3 Eier vom Hof ' + suffix && !posts[1].quantity, '"Als Text" sends the text exactly as typed');
  await input.fill('Salz ' + suffix);
  must(await preview.isHidden(), 'Text without an amount shows no preview');
  await input.press('Enter');
  await page.getByRole('button', {name: 'Erledigen: Salz ' + suffix, exact: true}).waitFor();
  must(posts.length === 3, 'Without a recognition Enter adds the item as before');
  await page.setViewportSize(phone);
  await setLocale(page, 'en');
  await open();
  await input.fill('2 kg Mehl ' + suffix);
  await preview.waitFor();
  must(await page.getByRole('button', {name: 'Add as recognised', exact: true}).isVisible() && await page.getByRole('button', {name: 'Add as text', exact: true}).isVisible() && await noOverflow(page), 'English phone preview names both choices without overflow');
  await axe(page, 'shopping recognition preview, phone en');
  await shot(page, 'shopping-recognition-phone-en');
  await input.fill('');
  await setLocale(page, 'de');
  await page.setViewportSize(desktop);
}

// Item 8 / decision 2: one prominent "Ich kaufe jetzt ein"; the other list actions sit in a menu.
async function checkShoppingHeader(page) {
  const suffix = Date.now().toString(36);
  const fixture = await shoppingList(page, 'Werkbank Kopf ' + suffix, [{name: 'Tee ' + suffix}]);
  const {open} = shoppingPage(page, fixture);
  await open();
  const head = page.locator('.shopping-board .shopping-head');
  const claim = head.locator('#shopping-claim');
  must(await claim.count() === 1 && await claim.isVisible() && await claim.evaluate(el => el.classList.contains('primary')), 'The list header shows one primary "Ich kaufe jetzt ein"');
  must(await claim.evaluate(el => el.getBoundingClientRect().bottom <= document.querySelector('[data-shopping-item]').getBoundingClientRect().top), 'The claim sits above the items');
  const summary = head.locator('.shopping-menu > summary');
  must(await summary.evaluate(el => el.textContent.trim() === 'Listenaktionen') && (await summary.boundingBox()).width >= 44 && (await summary.boundingBox()).height >= 44, 'The list actions menu has a name and a 44px target');
  must((await page.locator('#shopping-mode-hint').innerText()).startsWith('Gilt nur auf diesem Gerät') && await page.locator('#shopping-mode').getAttribute('aria-describedby') === 'shopping-mode-hint', 'Shopping mode explains how it differs from the claim');
  must(await page.locator('.shopping-board a.button[href$="/checkout"]').count() === 0, 'No separate checkout button below the list');
  await summary.click();
  const panel = head.locator('.shopping-menu-panel');
  must(await panel.getByRole('link', {name: 'Alle Listen', exact: true}).getAttribute('href') === '/m/shopping/lists', 'The menu links to all lists');
  must(await panel.getByRole('link', {name: 'Einkauf abschließen', exact: true}).getAttribute('href') === '/m/shopping/lists/' + fixture.list + '/checkout', 'The menu opens the checkout review');
  must(await panel.getByRole('button', {name: 'Offline speichern', exact: true}).isVisible(), 'The menu offers the offline copy');
  await axe(page, 'shopping list actions menu open, desktop de');
  await shot(page, 'shopping-header-menu-desktop-de');
  await page.keyboard.press('Escape');
  must(!await page.locator('#shopping-menu').evaluate(el => el.open) && await summary.evaluate(el => el === document.activeElement), 'Escape closes the menu and returns focus to it');
  await summary.click();
  await page.mouse.click(5, 450);
  must(!await page.locator('#shopping-menu').evaluate(el => el.open), 'A press outside closes the menu');
  await summary.click();
  await panel.getByRole('button', {name: 'Offline speichern', exact: true}).click();
  const consent = page.locator('[data-shopping-save-list] [data-offline-consent]');
  must(await page.locator('[data-shopping-save-list]').evaluate(el => el.open) && await consent.evaluate(el => el === document.activeElement && !el.checked), '"Offline speichern" opens the consent step and saves nothing by itself');
  await page.setViewportSize(phone);
  await setLocale(page, 'en');
  await open();
  must((await claim.innerText()).trim() === 'I am shopping now' && await summary.evaluate(el => el.textContent.trim() === 'List actions'), 'English header names the claim and the menu');
  await summary.click();
  must(await noOverflow(page) && await page.locator('.shopping-menu-panel').evaluate(el => { const box = el.getBoundingClientRect(); return box.left >= 0 && box.right <= innerWidth; }), 'The open menu fits a 390px phone');
  await axe(page, 'shopping list actions menu open, phone en');
  await shot(page, 'shopping-header-menu-phone-en');
  await page.keyboard.press('Escape');
  await setLocale(page, 'de');
  await page.setViewportSize(desktop);
}

// Item 8: the entry is a right-hand panel from 1050px and a dock above the module bar on phones.
async function checkShoppingLayout(page) {
  const suffix = Date.now().toString(36);
  const names = Array.from({length: 14}, (_, index) => 'Posten ' + String(index + 1).padStart(2, '0') + ' ' + suffix);
  const fixture = await shoppingList(page, 'Werkbank Dock ' + suffix, names.map(name => ({name})));
  const {check, open} = shoppingPage(page, fixture);
  const box = selector => page.locator(selector).first().evaluate(el => { const r = el.getBoundingClientRect(); return {top: r.top, bottom: r.bottom, left: r.left, right: r.right, height: r.height, position: getComputedStyle(el).position}; });
  await page.setViewportSize(desktop);
  await open();
  let entry = await box('#shopping-entry'), items = await box('#shopping-items');
  must(entry.left >= items.right && entry.position === 'sticky', 'From 1050px the entry is a sticky panel to the right of the list');
  await page.evaluate(() => scrollTo(0, 700));
  entry = await box('#shopping-entry');
  must(entry.top >= 0 && entry.top <= 40, 'The entry panel stays in view while the list scrolls');
  await axe(page, 'shopping entry panel, desktop de');
  await shot(page, 'shopping-panel-desktop-de');
  await page.setViewportSize({width: 900, height: 900});
  await open();
  entry = await box('#shopping-entry'); items = await box('#shopping-items');
  must(entry.position === 'static' && entry.bottom <= items.top, 'Between phone and 1050px the entry stays above the list');
  await page.setViewportSize(phone);
  await open();
  entry = await box('#shopping-entry');
  const bar = await box('.mobile-nav');
  must(entry.position === 'fixed' && Math.abs(entry.bottom - bar.top) <= 1.5, 'On phones the entry is a dock directly above the module bar');
  must(entry.height <= 0.3 * phone.height, 'The dock stays compact (' + Math.round(entry.height) + 'px)');
  await check(names[13]).focus();
  const last = await check(names[13]).evaluate(el => el.getBoundingClientRect().bottom);
  entry = await box('#shopping-entry');
  must(last <= entry.top, 'A focused last item is never covered by the dock');
  await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight));
  const end = await page.evaluate(() => { const items = [...document.querySelectorAll('.shopping-main > *')].filter(el => el.getBoundingClientRect().height > 0); return items.at(-1).getBoundingClientRect().bottom; });
  entry = await box('#shopping-entry');
  must(end <= entry.top + 1, 'The end of the list scrolls clear of the dock');
  must(await noOverflow(page), 'No sideways overflow with the dock');
  await axe(page, 'shopping dock, phone de');
  await shot(page, 'shopping-dock-phone-de');
  await page.locator('#shopping-mode').check();
  entry = await box('#shopping-entry');
  must(await page.locator('#shopping-entry').getAttribute('open') === null && entry.height <= 64, 'Shopping mode folds the dock to its summary');
  const target = await check(names[13]).evaluate(el => { const rect = el.getBoundingClientRect(); return {width: rect.width, height: rect.height}; });
  must(target.width >= 52 && target.height >= 52, 'Shopping mode enlarges the check targets to 52px: ' + JSON.stringify(target));
  await page.locator('#shopping-mode').uncheck();
  await setLocale(page, 'en');
  await open();
  must(await noOverflow(page), 'English dock without sideways overflow');
  await axe(page, 'shopping dock, phone en');
  await setLocale(page, 'de');
  await page.setViewportSize(desktop);
}

// Item 8: a refused write compares "Dein Stand" with "Aktueller Stand".
async function checkShoppingConflict(page) {
  const suffix = Date.now().toString(36);
  const apple = 'Äpfel ' + suffix;
  const fixture = await shoppingList(page, 'Werkbank Konflikt ' + suffix, [{name: apple, note: 'alt'}]);
  const {check, pressed, open, focused} = shoppingPage(page, fixture);
  const change = data => page.evaluate(async ({id, data}) => {
    const boot = await fetch('/api/v1/core/bootstrap').then(r => r.json()), item = await fetch('/api/v1/m/shopping/items/' + id).then(r => r.json());
    const response = await fetch('/api/v1/m/shopping/items/' + id, {method: 'PATCH', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': document.querySelector('meta[name="csrf-token"]').content, 'Idempotency-Key': crypto.randomUUID()}, body: JSON.stringify({data, version: item.version, generation: boot.states.shopping.generation})});
    if (!response.ok) throw Error(await response.text());
  }, {id: fixture.items[apple], data});
  await open();
  await change({quantity: '3', note: 'Bitte Bio'});
  await check(apple).click();
  const panel = page.locator('#shopping-conflict');
  await panel.locator('table').waitFor();
  const table = await panel.locator('table').evaluate(el => ({head: [...el.querySelectorAll('thead th')].map(th => th.textContent.trim()), rows: Object.fromEntries([...el.querySelectorAll('tbody tr')].map(tr => [tr.querySelector('th').textContent.trim(), [...tr.querySelectorAll('td')].map(td => [td.textContent.trim(), td.classList.contains('changed')])]))}));
  must(table.head.join('|') === 'Feld|Dein Stand|Aktueller Stand', 'The conflict compares "Dein Stand" with "Aktueller Stand": ' + table.head.join('|'));
  must(JSON.stringify(table.rows.Status) === JSON.stringify([['erledigt', false], ['offen', true]]), 'The comparison shows the state you chose and the current state');
  must(JSON.stringify(table.rows.Menge) === JSON.stringify([['1 Stück', false], ['3 Stück', true]]) && JSON.stringify(table.rows.Notiz) === JSON.stringify([['alt', false], ['Bitte Bio', true]]), 'Changed fields show both values and mark the current one');
  must(!('Artikel' in table.rows) && (await panel.locator('h3').innerText()) === apple + ' wurde inzwischen geändert' && (await panel.innerText()).includes('Nichts wurde abgehakt.'), 'Unchanged fields stay out and the title names the item and the outcome');
  must(await panel.evaluate(el => el === document.activeElement), 'Focus moves to the comparison');
  await axe(page, 'shopping conflict comparison, desktop de');
  await shot(page, 'shopping-conflict-desktop-de');
  await page.getByRole('button', {name: 'Aktuellen Stand behalten', exact: true}).click();
  await panel.waitFor({state: 'hidden'});
  await page.waitForFunction(() => !document.querySelector('#shopping-refresh').disabled);
  must(await check(apple).getAttribute('aria-pressed') === 'false', 'Keeping the current state checks nothing');
  await change({note: 'Neu'});
  await check(apple).click();
  await panel.locator('table').waitFor();
  // Found by review: a list tap during the comparison whose write the server rolls back (503) leaves a failed write of
  // the older version the list still shows; the reviewed apply then writes against the version the comparison shows.
  const itemCheck = '**/' + fixture.items[apple] + '/actions/check';
  let rollBackUsed = false;
  const rollBack = route => { if (rollBackUsed) return route.fallback(); rollBackUsed = true; return route.fulfill({status: 503, contentType: 'application/json', body: '{"error":"synthetic outage"}'}); };
  await page.route(itemCheck, rollBack);
  await check(apple).click();
  await page.locator('[data-shopping-retry="' + fixture.items[apple] + '"]').waitFor();
  await page.unroute(itemCheck, rollBack);
  const shownVersion = await page.evaluate(id => fetch('/api/v1/m/shopping/items/' + id).then(r => r.json()).then(item => item.version), fixture.items[apple]);
  const applied = page.waitForRequest(request => request.url().endsWith('/' + fixture.items[apple] + '/actions/check') && request.method() === 'POST');
  await page.getByRole('button', {name: 'Geprüft als erledigt markieren', exact: true}).click();
  const appliedVersion = JSON.parse((await applied).postData() || '{}').version;
  must(appliedVersion === shownVersion, 'The reviewed apply writes the shown version ' + shownVersion + ', not the rolled-back one: ' + appliedVersion);
  await pressed(apple, 'true');
  must(await panel.isHidden(), 'A reviewed confirmation writes against the current version');
  await page.setViewportSize(phone);
  await setLocale(page, 'en');
  await open();
  await check(apple).click();
  await pressed(apple, 'false');
  await page.waitForFunction(() => !document.querySelector('#shopping-refresh').disabled);
  await change({note: 'Phone'});
  // A person's next tap on the same item comes later than the 400 ms double-tap guard after a confirmed write.
  await page.waitForTimeout(450);
  await check(apple).click();
  await panel.locator('table').waitFor();
  must((await panel.locator('thead').innerText()).includes('Your version') && (await panel.locator('thead').innerText()).includes('Current version') && await noOverflow(page), 'English phone comparison without overflow');
  await axe(page, 'shopping conflict comparison, phone en');
  await setLocale(page, 'de');
  await page.setViewportSize(desktop);
  // Found by review: while the reviewed write saves, "Aktuellen Stand behalten" is not offered; after an unclear
  // result only the retry is, and it sends the same key.
  await open();
  await change({note: 'Zwischen'});
  await page.waitForTimeout(450);
  await check(apple).click();
  await panel.locator('table').waitFor();
  const keys = [];
  let releaseLost, reachedLost;
  const heldLost = new Promise(resolve => { releaseLost = resolve; }), lostReached = new Promise(resolve => { reachedLost = resolve; });
  let first = true;
  const lostOnce = async route => { keys.push(route.request().headers()['idempotency-key']); if (!first) return route.continue(); first = false; reachedLost(); await heldLost; await route.abort('failed').catch(() => {}); };
  const checkUrl = '**/api/v1/m/shopping/items/' + fixture.items[apple] + '/actions/check';
  await page.route(checkUrl, lostOnce);
  const keepButton = page.getByRole('button', {name: 'Aktuellen Stand behalten', exact: true}), applyButton = page.getByRole('button', {name: 'Geprüft als erledigt markieren', exact: true});
  await applyButton.click();
  await within(lostReached, 10000, 'The reviewed write reaches the network');
  must(await keepButton.isDisabled() && await applyButton.isDisabled(), 'Neither conflict choice is offered while the reviewed write saves');
  releaseLost();
  await page.locator('[data-shopping-retry="' + fixture.items[apple] + '"]').waitFor({timeout: 10000});
  await page.waitForFunction(() => { const button = [...document.querySelectorAll('#shopping-conflict button')].find(b => b.textContent.trim() === 'Geprüft als erledigt markieren'); return button && !button.disabled; });
  must(await keepButton.isDisabled() && await applyButton.isEnabled(), 'After an unclear result only the retry is offered');
  await applyButton.click();
  await pressed(apple, 'true');
  await page.unroute(checkUrl, lostOnce);
  must(keys.length === 2 && typeof keys[0] === 'string' && keys[0].length > 0 && keys[0] === keys[1], 'The retry from the comparison sends the same key: ' + keys.length);
  // Found by review: keeping the current state after a definite failure of the reviewed write discards that change, so
  // the row no longer offers its retry.
  const retry = page.locator('[data-shopping-retry="' + fixture.items[apple] + '"]'), reopen = page.getByRole('button', {name: 'Geprüft wieder öffnen', exact: true});
  await open();
  await change({note: 'Abgelehnt'});
  await page.waitForTimeout(450);
  await check(apple).click();
  await panel.locator('table').waitFor();
  let refusedUsed = false;
  const refusedOnce = async route => { if (refusedUsed) return route.continue(); refusedUsed = true; await route.fulfill({status: 503, contentType: 'application/json', body: '{"error":"Service Unavailable"}'}); };
  await page.route(checkUrl, refusedOnce);
  await reopen.click();
  await retry.waitFor({timeout: 10000});
  await page.unroute(checkUrl, refusedOnce);
  await page.waitForFunction(() => { const button = [...document.querySelectorAll('#shopping-conflict button')].find(b => b.textContent.trim() === 'Aktuellen Stand behalten'); return button && !button.disabled; });
  await keepButton.click();
  await panel.waitFor({state: 'hidden'});
  await page.waitForFunction(() => !document.querySelector('#shopping-refresh').disabled);
  must(await retry.count() === 0 && await check(apple).getAttribute('aria-pressed') === 'true', 'Keeping the current state after a failed reviewed write discards that change and its retry');
  // Found by review: a reload that confirms an unclear reviewed write closes its comparison.
  await change({note: 'Bestätigt'});
  await page.waitForTimeout(450);
  await check(apple).click();
  await panel.locator('table').waitFor();
  let lostUsed = false;
  const savedButLost = async route => { if (lostUsed) return route.continue(); lostUsed = true; const answer = await route.fetch(); if (!answer.ok()) throw Error('Reviewed write failed on the server: ' + answer.status()); await route.fulfill({status: 504, contentType: 'application/json', body: '{"error":"Gateway Timeout"}'}); };
  await page.route(checkUrl, savedButLost);
  await reopen.click();
  await retry.waitFor({timeout: 10000});
  await page.unroute(checkUrl, savedButLost);
  must(await panel.isVisible() && await keepButton.isDisabled(), 'An unclear reviewed write keeps its comparison until the result is known');
  // Found by review: focus inside the comparison that the confirming reload closes returns to the item's check button.
  await reopen.focus();
  must(await reopen.evaluate(el => el === document.activeElement), 'The reviewed apply button holds focus before the reload');
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await panel.waitFor({state: 'hidden', timeout: 10000});
  must(await retry.count() === 0 && await check(apple).getAttribute('aria-pressed') === 'false', 'A reload that confirms the unclear reviewed write closes its comparison');
  must(await focused(apple), 'Focus returns from the closed comparison to the item: ' + await page.evaluate(() => document.activeElement?.outerHTML.slice(0, 120)));
}

// Found by review: the conflict panel belongs to one item, so another item's confirmed write leaves it open.
async function checkShoppingConflictOwner(page) {
  const suffix = Date.now().toString(36);
  const apple = 'Äpfel ' + suffix, bread = 'Brot ' + suffix;
  const fixture = await shoppingList(page, 'Werkbank Konfliktbesitz ' + suffix, [{name: apple, note: 'alt'}, {name: bread}]);
  const {check, pressed, open} = shoppingPage(page, fixture);
  await open();
  await page.evaluate(async id => {
    const boot = await fetch('/api/v1/core/bootstrap').then(r => r.json()), item = await fetch('/api/v1/m/shopping/items/' + id).then(r => r.json());
    const response = await fetch('/api/v1/m/shopping/items/' + id, {method: 'PATCH', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': document.querySelector('meta[name="csrf-token"]').content, 'Idempotency-Key': crypto.randomUUID()}, body: JSON.stringify({data: {note: 'Bitte Bio'}, version: item.version, generation: boot.states.shopping.generation})});
    if (!response.ok) throw Error(await response.text());
  }, fixture.items[apple]);
  await check(apple).click();
  const panel = page.locator('#shopping-conflict');
  await panel.locator('table').waitFor();
  await check(bread).click();
  await pressed(bread, 'true');
  must(await panel.isVisible() && (await panel.locator('h3').innerText()) === apple + ' wurde inzwischen geändert' && await panel.locator('table').count() === 1, 'Another item\'s confirmed write keeps the open conflict and its one comparison');
  await page.getByRole('button', {name: 'Aktuellen Stand behalten', exact: true}).click();
  await panel.waitFor({state: 'hidden'});
}

// Item 8 / F-N25: export sits below the list as a text action. It exports the whole entity, so it stays when the page
// shows no records (checked below).
async function checkShoppingExport(page) {
  await shoppingList(page, 'Werkbank Export ' + Date.now().toString(36), []);
  await page.goto(base + '/m/shopping/lists');
  must(await page.locator('.list-toolbar a[href$="export.csv"]').count() === 0, 'The search toolbar carries no export');
  const link = page.locator('.list-export a[href="/api/v1/m/shopping/lists/export.csv"]');
  must(await link.count() === 1 && (await link.innerText()).trim() === 'CSV exportieren' && (await link.boundingBox()).height >= 44, 'Export is a 44px text action below the list');
  must(await link.evaluate(el => el.getBoundingClientRect().top >= document.querySelector('.record-list').getBoundingClientRect().bottom), 'Export follows the list');
  await axe(page, 'shopping lists with export, desktop de');
  // Found by review: the export ignores the search, so a search without matches keeps it.
  await page.goto(base + '/m/shopping/lists?q=' + encodeURIComponent('kein treffer ' + Date.now()));
  must(await page.locator('.list-export a[href="/api/v1/m/shopping/lists/export.csv"]').count() === 1, 'A search without matches keeps the export of all lists');
  // Found by review: an empty later page (after exactly 50 records) keeps the export as well.
  await page.goto(base + '/m/shopping/lists?page=40');
  must(await page.locator('.record-list li').count() === 0 && await page.locator('.list-export a[href="/api/v1/m/shopping/lists/export.csv"]').count() === 1, 'An empty later page keeps the export of all lists');
}

// Fuel: commands through the module's own preview/execute API (the same path the UI uses).
async function fuelCommand(page, action, data, vehicle = '') {
  return page.evaluate(async ({action, data, vehicle}) => {
    const csrf = document.querySelector('meta[name="csrf-token"]').content;
    const call = async (url, body, key) => {
      const response = await fetch(url, {method: body ? 'POST' : 'GET', headers: {Accept: 'application/json', ...(body ? {'Content-Type': 'application/json', 'X-CSRF-Token': csrf, 'Idempotency-Key': key} : {})}, body: body ? JSON.stringify(body) : undefined});
      const json = await response.json();
      if (!response.ok) throw Error(url + ' ' + response.status + ' ' + JSON.stringify(json));
      return json;
    };
    const query = new URLSearchParams({pane: 'settings'});
    if (vehicle) query.set('vehicle', vehicle);
    const current = await call('/api/v1/fuel/module?' + query);
    const key = crypto.randomUUID();
    const preview = await call('/api/v1/fuel/module/preview', {action, generation: current.context.generation, vehicle_id: vehicle, record_id: '', version: 0, source_stamp: current.context.stamp, target_generations: {}, data}, key);
    return call('/api/v1/fuel/module/execute', {review: preview.review}, key);
  }, {action, data, vehicle});
}

// The household's vehicles; one synthetic vehicle with one counter is created when there is none.
async function fuelVehicle(page) {
  await page.goto(base + '/m/fuel/workspace/capture');
  const vehicles = async () => page.evaluate(async () => (await fetch('/api/v1/fuel/module?pane=overview').then(r => r.json())).options.vehicles || []);
  let rows = await vehicles(), created = null;
  if (!rows.length) {
    const vehicle = (await fuelCommand(page, 'vehicle.save', {name: 'Werkbank Kombi ' + Date.now().toString(36), fuel_type: 'diesel', registration: '', notes: 'Synthetic Werkbank review vehicle'})).record_id;
    const series = (await fuelCommand(page, 'series.save', {started_on: '2026-01-01', initial_reading: '0', reason: 'Werkbank Zähler'}, vehicle)).record_id;
    created = {vehicle, series};
    rows = await vehicles();
  }
  return {rows, created};
}

const fuelForm = page => page.locator('form[data-action="fillup.save"]');

async function fuelCaptureReady(page, vehicle) {
  await page.waitForFunction(id => document.querySelector('#fm-vehicle')?.value === id && document.querySelector('#fm-summary')?.getAttribute('aria-busy') !== 'true' && /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), vehicle, {timeout: 30000});
}

async function checkFuelCapture(page) {
  // At least one other vehicle exists, so the household has several vehicles below.
  await fuelVehicle(page);
  const form = fuelForm(page);
  await page.setViewportSize(desktop);
  // A vehicle of its own with one counter, so the saved reading fits no other facts.
  const vehicle = (await fuelCommand(page, 'vehicle.save', {name: 'Werkbank Kombi ' + Date.now().toString(36), fuel_type: 'diesel', registration: '', notes: 'Synthetic Werkbank review vehicle'})).record_id;
  const counter = (await fuelCommand(page, 'series.save', {started_on: '2026-01-01', initial_reading: '1000', reason: 'Werkbank Zähler'}, vehicle)).record_id;
  // 1440, German: the only vehicle and its counter are chosen without the filter button. The household has several
  // vehicles, so the capture answers are narrowed to this one; the server still answers for it.
  const captureAnswer = url => url.pathname === '/api/v1/fuel/module' && url.searchParams.get('pane') === 'capture';
  const onlyVehicle = async route => {
    const response = await route.fetch();
    const json = await response.json();
    if (response.ok() && json.options) { json.options.vehicles = (json.options.vehicles || []).filter(row => row.id === vehicle); json.options.vehicles_limited = false; }
    await route.fulfill({response, json});
  };
  await page.route(captureAnswer, onlyVehicle);
  try {
    await page.goto(base + '/m/fuel/workspace/capture');
    await fuelCaptureReady(page, vehicle);
    await page.waitForFunction(id => document.querySelector('form[data-action="fillup.save"] [name=odometer_series_id]')?.value === id, counter, {timeout: 20000});
    must(true, 'The only vehicle and its counter are preselected without "Aktuellen Stand anzeigen"');
    // Found by review: choosing "all vehicles" stays the user's choice; the preselection does not take it back after
    // the refresh it starts.
    const unfiltered = page.waitForResponse(response => { const url = new URL(response.url()); return captureAnswer(url) && !url.searchParams.get('vehicle'); });
    await page.locator('#fm-vehicle').selectOption('');
    await unfiltered;
    await page.waitForFunction(() => document.querySelector('#fm-summary')?.getAttribute('aria-busy') !== 'true');
    await page.waitForTimeout(1500);
    must(await page.locator('#fm-vehicle').inputValue() === '', 'An explicit choice of all vehicles is kept after its refresh: ' + await page.locator('#fm-vehicle').inputValue());
  } finally {
    await page.unroute(captureAnswer, onlyVehicle);
  }
  const reading = '1500';
  await page.goto(base + '/m/fuel/workspace/capture');
  await page.waitForFunction(() => /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 30000});
  must(await page.locator('#fm-vehicle').inputValue() === '', 'With several vehicles nothing is preselected');
  await page.locator('#fm-vehicle').selectOption(vehicle);
  await page.waitForFunction(id => document.querySelector('form[data-action="fillup.save"] [name=odometer_series_id]')?.value === id, counter, {timeout: 20000});
  must(true, 'Choosing a vehicle loads and preselects its counter at once');
  must((await form.innerText()).includes('Kilometerzähler') && !(await form.innerText()).includes('Kilometerstandsreihe'), 'The counter is called "Kilometerzähler"');
  const currency = form.locator('[name=currency_code]');
  must(await currency.evaluate(el => el.tagName) === 'SELECT' && await currency.inputValue() === 'EUR', 'Currency is a choice that defaults to EUR');
  // Found by review: the choice keeps every ISO currency the browser knows, not only the common ones.
  must(await currency.locator('option[value="AUD"]').count() === 1 && await currency.locator('option[value="CAD"]').count() === 1, 'Currencies beyond the common ones stay available');
  // Found by review: a code the browser's list omits (a withdrawn currency on an old receipt) can still be entered; the
  // choice keeps its value until a valid code becomes its own option.
  await currency.selectOption({label: 'Andere Währung …'});
  const otherCode = form.locator('[data-fm-currency-code]');
  await otherCode.waitFor();
  must(await otherCode.evaluate(el => el === document.activeElement) && await currency.inputValue() === 'EUR', '"Andere Währung …" opens the code field and keeps EUR until a code is entered');
  await otherCode.fill('ats');
  // Found by review: Enter stays in the code field. The hidden review cannot show that: a submission with the amounts still
  // empty only opens the problem summary, and in Chromium an Enter that is let through reaches the currency choice after
  // the focus moved there, and opens its menu, which then takes the next key. So count the form's submit events, ahead of
  // its own handler, and check that the next Tab moves on with the code kept.
  await form.evaluate(el => { el._fmSubmits = 0; document.addEventListener('submit', event => { if (event.target === el) el._fmSubmits++; }, true); });
  await otherCode.press('Enter');
  must(await currency.inputValue() === 'ATS' && await otherCode.isHidden() && (await currency.locator('option[value="ATS"]').innerText()).includes('(ATS)') && await page.locator('#fm-review').isHidden(), 'Enter makes an entered code the chosen currency without starting the review: ' + await currency.inputValue());
  await page.keyboard.press('Tab');
  must(await form.evaluate(el => el._fmSubmits) === 0 && await currency.evaluate(el => el !== document.activeElement) && await currency.inputValue() === 'ATS', 'Enter in the currency code field neither submits the fuel form nor opens the currency menu');
  await currency.selectOption('EUR');
  // Found by review: a browser without its currency list keeps a free ISO code instead of only the common codes.
  const plain = await page.context().newPage();
  try {
    const plainErrors = [];
    plain.on('pageerror', error => plainErrors.push(String(error)));
    await plain.addInitScript(() => { delete Intl.supportedValuesOf; });
    await plain.goto(base + '/m/fuel/workspace/capture');
    const plainCurrency = plain.locator('form[data-action="fillup.save"] [name=currency_code]');
    await plainCurrency.waitFor({timeout: 20000});
    must(await plainCurrency.evaluate(el => el.tagName) === 'INPUT' && await plainCurrency.inputValue() === 'EUR', 'Without the browser\'s currency list the currency stays a free code that defaults to EUR');
    await plainCurrency.fill('CAD');
    must(await plainCurrency.inputValue() === 'CAD' && plainErrors.length === 0, 'Without the browser\'s currency list any ISO code can be entered: ' + plainErrors.join(' | '));
  } finally {
    await plain.close();
  }
  // Checked after review: with a currency choice, the amount and unit price labels name no fixed currency.
  must((await form.innerText()).includes('Betrag in der angegebenen Währung') && (await form.innerText()).includes('Preis je Einheit in der angegebenen Währung') && !/(Betrag|Preis je Einheit) in EUR/.test(await form.innerText()), 'Amount labels follow the chosen currency instead of naming EUR');
  await form.locator('[name=fuel_type]').selectOption('diesel');
  await form.locator('[name=quantity_unit]').selectOption('l');
  await form.locator('[name=quantity]').fill('38,46');
  await form.locator('[name=unit_price]').fill('1,659');
  const note = form.locator('[data-fm-derive]');
  must(await note.innerText() === 'Betrag berechnet: 38,46 l × 1,659 EUR/l = 63,80514 EUR, gerundet auf 63,81 EUR.', 'The derived amount shows its calculation and rounding: ' + await note.innerText());
  must(await form.locator('[name=total_minor]').inputValue() === '' && await form.locator('[name=total_minor]').getAttribute('placeholder') === 'berechnet: 63,81', 'The derived field stays empty for the server and shows the value as a placeholder');
  const odometer = form.locator('[name=odometer]');
  await odometer.fill('');
  // Found by review: an open currency code entry decides the currency. An invalid code is a problem of its own, not a
  // silent fallback to the choice's previous currency.
  await currency.selectOption({label: 'Andere Währung …'});
  await otherCode.fill('12');
  await form.locator('button[type=submit]').click();
  const summary = form.locator('[data-fm-problems]');
  await summary.waitFor();
  must(await summary.evaluate(el => document.activeElement === el), 'The error summary takes focus');
  must(await page.locator('#fm-error').isHidden(), 'Nothing is reported at the page top');
  const codeProblem = summary.getByRole('link', {name: 'Währung: Drei Buchstaben eingeben, zum Beispiel ATS.', exact: true});
  must(await codeProblem.count() === 1 && await otherCode.getAttribute('aria-invalid') === 'true' && await page.locator('#fm-review').isHidden() && await currency.inputValue() === 'EUR', 'An invalid currency code blocks the review as a problem of its own: ' + await summary.innerText());
  const link = summary.getByRole('link', {name: 'Kilometerstand fehlt.', exact: true});
  must(await link.count() === 1, 'The summary links the missing odometer reading');
  await shot(page, 'fuel-error-summary-desktop-de');
  await axe(page, 'fuel capture error summary, desktop de');
  // Found by review: the choice shows EUR again while the entry is open, so choosing EUR is no change (only a script can
  // fire that change); the entry has its own close control, and Escape and a different listed currency close it too.
  const closeCode = form.getByRole('button', {name: 'Andere Währung abbrechen', exact: true});
  must(await closeCode.isVisible() && (await closeCode.innerText()).trim() === 'Abbrechen' && (await closeCode.boundingBox()).height >= 44, 'The open code entry offers a 44px "Abbrechen"');
  await closeCode.click();
  must(await otherCode.isHidden() && await otherCode.inputValue() === '' && await otherCode.getAttribute('aria-invalid') === null && await form.locator('#' + await otherCode.getAttribute('id') + '-error').count() === 0 && await currency.inputValue() === 'EUR' && await currency.evaluate(el => el === document.activeElement), '"Abbrechen" closes the code entry and its problem and returns to the currency choice');
  // Found by review: leaving the code field for its own close control decides nothing, by pointer or by keyboard, so
  // "Abbrechen" keeps EUR also after a valid code; only leaving the entry past that control decides.
  await currency.selectOption({label: 'Andere Währung …'});
  await otherCode.fill('ats');
  await closeCode.click();
  must(await otherCode.isHidden() && await currency.inputValue() === 'EUR', '"Abbrechen" keeps EUR also after a valid code: ' + await currency.inputValue());
  await currency.selectOption({label: 'Andere Währung …'});
  await otherCode.fill('ats');
  await otherCode.press('Tab');
  must(await closeCode.evaluate(el => el === document.activeElement) && await otherCode.isVisible() && await currency.inputValue() === 'EUR', 'Tabbing to "Abbrechen" decides nothing');
  await page.keyboard.press('Enter');
  must(await otherCode.isHidden() && await currency.inputValue() === 'EUR' && await currency.evaluate(el => el === document.activeElement), '"Abbrechen" by keyboard keeps EUR');
  await currency.selectOption({label: 'Andere Währung …'});
  await otherCode.fill('ats');
  await otherCode.press('Tab');
  await page.keyboard.press('Tab');
  must(await otherCode.isHidden() && await currency.inputValue() === 'ATS', 'Leaving the entry past its close control makes a valid code the chosen currency: ' + await currency.inputValue());
  await currency.selectOption('EUR');
  await currency.selectOption({label: 'Andere Währung …'});
  await otherCode.fill('1');
  await otherCode.press('Tab');
  await page.keyboard.press('Tab');
  must(await otherCode.isVisible() && await otherCode.inputValue() === '1' && await otherCode.evaluate(el => el !== document.activeElement) && await currency.inputValue() === 'EUR', 'An invalid code left behind stays open without taking focus back');
  await otherCode.focus();
  await otherCode.press('Escape');
  must(await otherCode.isHidden() && await otherCode.inputValue() === '' && await currency.inputValue() === 'EUR' && await currency.evaluate(el => el === document.activeElement), 'Escape closes the code entry');
  await currency.selectOption({label: 'Andere Währung …'});
  await currency.selectOption('AUD');
  must(await otherCode.isHidden() && await currency.inputValue() === 'AUD', 'Choosing a different listed currency closes the code entry');
  await currency.selectOption('EUR');
  must(await form.locator('label:has([name=currency_code]) input, label:has([name=currency_code]) button').count() === 0, 'The currency label holds only its own control');
  await link.click();
  must(await odometer.evaluate(el => document.activeElement === el) && await odometer.getAttribute('aria-invalid') === 'true', 'The link focuses the marked field');
  await odometer.fill(reading);
  must(await odometer.getAttribute('aria-invalid') === null, 'Typing clears the field error');
  await form.locator('button[type=submit]').click();
  await page.locator('#fm-review:not([hidden]), form[data-action="fillup.save"] [data-fm-problems]:not([hidden]), #fm-error:not([hidden])').first().waitFor();
  must(await page.locator('#fm-review').isVisible(), 'The review opens: ' + (await summary.isVisible() ? await summary.innerText() : '') + (await page.locator('#fm-error').isVisible() ? await page.locator('#fm-error').innerText() : ''));
  const reviewText = await page.locator('#fm-review').innerText(), hint = await page.locator('#fm-review-warnings').innerText();
  // Found by review: the server rounds a total to the cent and a derived quantity or unit price to six decimals, and its
  // warning does not say which, so the hint names both.
  must(hint.includes('Auf Cent beziehungsweise sechs Nachkommastellen gerundet') && !/exakt|Differenz/.test(hint), 'The rounding hint is plain language and names both roundings: ' + hint.slice(0, 300) + ' | ' + (reviewText.match(/.{0,80}exakt.{0,80}/)?.[0] || ''));
  await page.locator('#fm-review-ack').click();
  const first = page.locator('#fm-review-warnings input[data-warning]').first();
  must(await first.evaluate(el => document.activeElement === el) && await page.locator('#fm-review-ack-error').isVisible() && await page.locator('#fm-error').isHidden(), 'A missing acknowledgement focuses the first unticked hint inside the review');
  for (const box of await page.locator('#fm-review-warnings input[data-warning]').all()) await box.check();
  await page.locator('#fm-review-ack').click();
  await page.waitForFunction(() => document.querySelector('#fm-review-ack')?.hidden === true || [...document.querySelectorAll('#fm-review-warnings input[data-warning]')].every(box => box.checked));
  // Review slip (item 10): a lost answer after the server saved offers only the same submission again.
  must(await page.locator('#fm-review').evaluate(el => el.classList.contains('review-slip')), 'The fuel review is a review slip');
  let lostKey = '', lostBody = '';
  await page.route('**/api/v1/fuel/module/execute', async route => {
    lostKey = route.request().headers()['idempotency-key']; lostBody = route.request().postData();
    const actual = await route.fetch();
    if (!actual.ok()) throw Error('The execute request itself failed: ' + actual.status());
    await route.fulfill({status: 504, contentType: 'application/json', body: '{"error":"Gateway Timeout"}'});
  }, {times: 1});
  await page.locator('#fm-review-confirm').click();
  await page.locator('#fm-uncertain:not([hidden])').waitFor();
  must(await page.locator('#fm-uncertain-title').innerText() === 'Ergebnis unklar' && await page.locator('#fm-retry').innerText() === 'Gleiche Übermittlung wiederholen', 'An unclear answer says "Ergebnis unklar" and offers "Gleiche Übermittlung wiederholen"');
  await axe(page, 'fuel unclear outcome, desktop de');
  const repeated = page.waitForRequest(request => request.url().endsWith('/api/v1/fuel/module/execute') && request.method() === 'POST');
  await page.locator('#fm-retry').click();
  const again = await repeated;
  must(lostKey && again.headers()['idempotency-key'] === lostKey && again.postData() === lostBody, 'The repeat sends the same idempotency key and byte-identical body');
  await page.locator('#fm-receipt').waitFor();
  must(await page.locator('#fm-receipt-title').innerText() === 'Tankung gespeichert', 'The receipt says "Tankung gespeichert"');
  must((await page.locator('#fm-receipt [data-fm-history]').getAttribute('href')).startsWith('/m/fuel/workspace/history?vehicle=' + vehicle), 'The receipt links the fill-up history');
  await page.waitForFunction(() => /^Tankung gespeichert\. .*(Eintrag|Einträge)/.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 20000});
  must(true, 'The status confirms the save after the selection reloaded');
  const history = await page.evaluate(async id => (await fetch('/api/v1/fuel/module?pane=history&vehicle=' + id).then(r => r.json())).records || [], vehicle);
  must(history.some(row => Number(row.odometer) === Number(reading)), 'The fill-up is in the history: ' + JSON.stringify(history.slice(0, 2).map(row => row.odometer)));
  await shot(page, 'fuel-saved-desktop-de');
  await page.locator('#fm-new-operation').click();
  // Found by review: the reset of a new operation clears the inputs, and the derived amount follows them.
  await page.waitForFunction(() => { const form = document.querySelector('form[data-action="fillup.save"]'), note = form?.querySelector('[data-fm-derive]'); return Boolean(note) && !note.textContent.includes('63,81') && !form.elements.namedItem('total_minor').placeholder.includes('63,81'); });
  must(true, 'A new operation clears the derived amount with the inputs');
  // 390, English: the same capture in English with a dot separator.
  await setLocale(page, 'en');
  await page.setViewportSize(phone);
  await page.goto(base + '/m/fuel/workspace/capture?vehicle=' + vehicle);
  await fuelCaptureReady(page, vehicle);
  await page.waitForFunction(id => document.querySelector('form[data-action="fillup.save"] [name=odometer_series_id]')?.value === id, counter, {timeout: 20000});
  await form.locator('[name=quantity_unit]').selectOption('l');
  await form.locator('[name=quantity]').fill('38.46');
  await form.locator('[name=unit_price]').fill('1.659');
  must(await note.innerText() === 'Amount calculated: 38.46 l × 1.659 EUR/l = 63.80514 EUR, rounded to 63.81 EUR.', 'English derivation note: ' + await note.innerText());
  await form.locator('button[type=submit]').click();
  await summary.waitFor();
  must(await summary.getByRole('link', {name: 'Odometer reading is missing.', exact: true}).count() === 1 && (await summary.innerText()).includes('1 entry is missing or does not fit.'), 'English error summary');
  must(await noOverflow(page), 'No horizontal overflow at 390 px');
  await shot(page, 'fuel-error-summary-phone-en');
  await axe(page, 'fuel capture error summary, phone en');
  await setLocale(page, 'de');
  await page.setViewportSize(desktop);
}

// Found by review: a confirmation recovered after a reload has no capture row, so its kind is unknown and the
// receipt stays generic instead of calling a possible photo reading a saved fill-up.
async function checkFuelRecoveredCapture(page) {
  const {rows} = await fuelVehicle(page);
  const vehicle = rows[0].id;
  await page.goto(base + '/m/fuel/workspace/capture?vehicle=' + vehicle);
  await fuelCaptureReady(page, vehicle);
  const locator = await page.evaluate(async vehicle => {
    const generation = Number((await fetch('/api/v1/fuel/module?pane=capture&vehicle=' + vehicle).then(r => r.json())).context.generation);
    const storageKey = 'household.fuel.pending.v1.' + document.body.dataset.household + '.' + document.body.dataset.user, key = crypto.randomUUID();
    sessionStorage.setItem(storageKey, JSON.stringify({key, generation, action: 'capture.confirm', vehicle_id: vehicle}));
    return {key, storageKey};
  }, vehicle);
  const status = route => route.fulfill({status: 200, contentType: 'application/json', body: JSON.stringify({state: 'complete', result: {operation_id: crypto.randomUUID(), action: 'capture.confirm', message: 'Vorgang angenommen.'}})});
  const statusURL = '**/api/v1/fuel/module/operations/' + locator.key + '*';
  await page.route(statusURL, status);
  try {
    await page.reload();
    await page.locator('#fm-uncertain:not([hidden])').waitFor();
    await page.locator('#fm-operation-status').click();
    await page.locator('#fm-receipt:not([hidden])').waitFor();
    must(await page.locator('#fm-receipt-title').innerText() === 'Angenommener Vorgang' && await page.locator('#fm-receipt [data-fm-history]').count() === 0, 'A recovered capture confirmation of unknown kind keeps the generic receipt without the fill-up history link');
  } finally {
    await page.unroute(statusURL, status);
    await page.evaluate(storageKey => sessionStorage.removeItem(storageKey), locator.storageKey);
  }
  // Found by review: abandoning an unclear fill-up that the server had accepted shows its receipt and reloads the
  // selection, as a status check does.
  const fill = await page.evaluate(async vehicle => {
    const generation = Number((await fetch('/api/v1/fuel/module?pane=capture&vehicle=' + vehicle).then(r => r.json())).context.generation);
    const storageKey = 'household.fuel.pending.v1.' + document.body.dataset.household + '.' + document.body.dataset.user, key = crypto.randomUUID();
    sessionStorage.setItem(storageKey, JSON.stringify({key, generation, action: 'fillup.save', vehicle_id: vehicle}));
    return {key, storageKey};
  }, vehicle);
  const abandonURL = '**/api/v1/fuel/module/operations/' + fill.key + '/abandon';
  const abandoned = route => route.fulfill({status: 200, contentType: 'application/json', body: JSON.stringify({state: 'complete', result: {operation_id: crypto.randomUUID(), action: 'fillup.save', message: 'Vorgang angenommen.'}})});
  await page.route(abandonURL, abandoned);
  try {
    await page.reload();
    await page.locator('#fm-uncertain:not([hidden])').waitFor();
    await page.locator('#fm-abandon').click();
    const dialog = page.locator('#confirm-dialog[open]');
    await dialog.waitFor();
    await dialog.locator('#confirm-delete').click();
    await page.locator('#fm-receipt:not([hidden])').waitFor();
    const reloaded = await page.waitForFunction(() => /^Tankung gespeichert\. .*(Eintrag|Einträge)/.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 10000}).then(() => true, () => false);
    must(reloaded && await page.locator('#fm-receipt-title').innerText() === 'Tankung gespeichert', 'An abandoned fill-up the server had accepted shows its receipt and reloads the selection: ' + await page.locator('#fm-status').innerText());
  } finally {
    await page.unroute(abandonURL, abandoned);
    await page.evaluate(storageKey => sessionStorage.removeItem(storageKey), fill.storageKey);
  }
}

// Found by review: instants in the fuel tables read in the household's zone, which the page names, not the device's.
async function checkFuelInstantZone(page) {
  const {rows, created} = await fuelVehicle(page);
  const vehicle = created ? created.vehicle : rows[0].id;
  await page.goto(base + '/');
  const household = await page.evaluate(() => fetch('/api/v1/core/today').then(response => response.json()).then(data => String(data.timezone || '')));
  const elsewhere = household === 'America/New_York' ? 'Asia/Tokyo' : 'America/New_York', instant = '2026-12-28T12:00:00Z';
  const clock = zone => new Intl.DateTimeFormat('de-AT', {hour: '2-digit', minute: '2-digit', hourCycle: 'h23', timeZone: zone}).format(new Date(instant));
  must(clock(household) !== clock(elsewhere), 'The two zones show different times: ' + household + ' / ' + elsewhere);
  const context = await page.context().browser().newContext({viewport: desktop, colorScheme: 'light', serviceWorkers: 'block', timezoneId: elsewhere, storageState: await page.context().storageState()});
  await context.route('**/*', route => {
    const url = new URL(route.request().url());
    if (url.origin !== target.origin) { report.externalRequests.push(url.href); return route.abort(); }
    return route.continue();
  });
  const view = await context.newPage();
  view.on('pageerror', error => report.errors.push(String(error)));
  const job = {id: crypto.randomUUID(), vehicle_id: vehicle, odometer_series_id: null, kind: 'fillup', state: 'review', attachment_id: null, version: '1', error_code: null, warnings: [], created_at: instant, expires_at: '2026-12-29T12:00:00Z'};
  await view.route(url => url.pathname === '/api/v1/fuel/module' && url.searchParams.get('pane') === 'capture', async route => {
    const response = await route.fetch();
    const data = await response.json();
    if (response.ok() && !new URL(route.request().url()).searchParams.get('job')) data.records = [job, ...(data.records || [])];
    return route.fulfill({response, body: JSON.stringify(data)});
  });
  try {
    await view.goto(base + '/m/fuel/workspace/capture?vehicle=' + vehicle);
    await fuelCaptureReady(view, vehicle);
    const text = await view.locator('#fm-records tbody tr').first().innerText();
    must(text.includes(clock(household)) && !text.includes(clock(elsewhere)), 'A capture job\'s time reads in the household zone on a device elsewhere (' + household + ', ' + elsewhere + '): ' + text.replace(/\s+/g, ' '));
  } finally {
    await context.close();
  }
}

async function checkFuelSuggestions(page) {
  // No local OCR on this host: the capture job and its proposal are stubbed with the server's shape
  // (store/fuel_module_read.go capture_jobs projection + suggestions); nothing is saved in this section.
  const {rows, created} = await fuelVehicle(page);
  const vehicle = created ? created.vehicle : rows[0].id;
  const attachment = crypto.randomUUID(), id = crypto.randomUUID();
  const job = {id, vehicle_id: vehicle, odometer_series_id: created ? created.series : null, kind: 'fillup', state: 'review', attachment_id: attachment, version: '1', error_code: null, warnings: [], expires_at: new Date(Date.now() + 3600000).toISOString(), expired: false, record_id: null, created_at: new Date().toISOString()};
  const proposal = {source: 'local_ocr', text_sha256: 'a'.repeat(64), values: {}, candidates: {
    quantity: [{value: '38.46', line: 4, evidence: 'Diesel 38,46 l', attachment_id: attachment}],
    unit_price: [{value: '1.659', line: 5, evidence: '1,659 EUR/l', attachment_id: attachment}, {value: '1.699', line: 9, evidence: 'Super 1,699', attachment_id: attachment}],
    total_minor: [{value: '6381', line: 6, evidence: 'Summe 63,81 EUR', attachment_id: attachment}],
    station: [{value: 'Werkbank Tankstelle', line: 1, evidence: 'Werkbank Tankstelle', attachment_id: attachment}],
  }};
  let list = null;
  const previews = [];
  const captureList = url => url.pathname === '/api/v1/fuel/module' && url.searchParams.get('pane') === 'capture';
  await page.route(captureList, async route => {
    if (new URL(route.request().url()).searchParams.get('job') === id && list) return route.fulfill({status: 200, contentType: 'application/json', body: JSON.stringify({...list, records: [{...job, proposal}], next_cursor: ''})});
    const response = await route.fetch();
    const data = await response.json();
    if (response.ok()) { data.records = [job, ...(data.records || [])]; list = data; }
    return route.fulfill({response, body: JSON.stringify(data)});
  });
  page.on('request', request => { if (request.method() === 'POST' && request.url().includes('/api/v1/fuel/module/')) previews.push(request.url()); });
  try {
    for (const [locale, viewport, label] of [['de', desktop, 'desktop de'], ['en', phone, 'phone en']]) {
      await setLocale(page, locale);
      await page.setViewportSize(viewport);
      await page.goto(base + '/m/fuel/workspace/capture?vehicle=' + vehicle);
      await fuelCaptureReady(page, vehicle);
      await page.locator('#fm-records [data-row-action="capture.confirm"]').first().click();
      const form = page.locator('form[data-action="capture.confirm"]');
      await form.locator('[data-fm-suggest="quantity"]').waitFor();
      const de = locale === 'de';
      const jobs = await form.locator('select[name=_record] option').allTextContents();
      must(jobs.some(text => text.includes(de ? 'Zur Prüfung bereit' : 'Ready for review')) && !jobs.some(text => /\d{4}-\d{2}-\d{2}T|\d{2}:\d{2}:\d{2}(\.\d+)?Z/.test(text)), 'Capture jobs are named by their local time and state, not by ISO text (' + label + '): ' + JSON.stringify(jobs));
      must(await form.locator('[data-capture-source]').count() === 1 && await form.locator('a[href="/attachments/' + attachment + '"]').count() === 1, 'The original stays one link in the source column (' + label + ')');
      must((await form.locator('[data-fm-suggest="quantity"]').innerText()).includes(de ? 'Vom Beleg: 38,46' : 'From the receipt: 38.46'), 'A suggestion sits beside its field (' + label + ')');
      // Found by review: opening a job builds its fields again, and their labels still follow the currency choice.
      const jobLabels = await form.innerText();
      must(jobLabels.includes(de ? 'Betrag in der angegebenen Währung' : 'Amount in the specified currency') && !jobLabels.includes(' in EUR'), 'An opened job names no fixed currency in its amount labels (' + label + ')');
      must(await form.locator('[name=quantity]').inputValue() === '' && await form.locator('[name=total_minor]').inputValue() === '', 'Nothing is filled before a choice (' + label + ')');
      await form.getByRole('button', {name: de ? 'Alle Vorschläge übernehmen' : 'Use all suggestions', exact: true}).click();
      must(await form.locator('[name=quantity]').inputValue() === (de ? '38,46' : '38.46') && await form.locator('[name=total_minor]').inputValue() === (de ? '63,81' : '63.81') && await form.locator('[name=station]').inputValue() === 'Werkbank Tankstelle', 'All unambiguous suggestions are filled (' + label + ')');
      must(await form.locator('[name=unit_price]').inputValue() === '', 'An ambiguous field keeps its explicit choice (' + label + ')');
      must(await page.evaluate(() => document.activeElement?.closest('[data-fm-suggest]')?.dataset.fmSuggest) === 'unit_price', 'Focus moves to the open choice (' + label + ')');
      must(await form.locator('[data-fm-suggest="quantity"] .fm-suggest-done').isVisible() && await form.locator('[data-fm-suggest="quantity"] .fm-suggest-apply').isHidden(), 'A used suggestion says so (' + label + ')');
      must((await form.locator('[data-fm-derive]').innerText()).includes(de ? '1,659126' : '1.659126'), 'The derived unit price shows its rounding (' + label + ')');
      must(previews.length === 0, 'Using suggestions never submits (' + label + ')');
      if (de) await shot(page, 'fuel-suggestions-desktop-de'); else { must(await noOverflow(page), 'No horizontal overflow at 390 px'); await shot(page, 'fuel-suggestions-phone-en'); }
      await axe(page, 'fuel suggestions, ' + label);
      await form.locator('[data-fm-suggest="unit_price"] .fm-suggest-apply').nth(1).click();
      must(await form.locator('[name=unit_price]').inputValue() === (de ? '1,699' : '1.699') && await form.locator('[data-fm-suggest="unit_price"] .fm-suggest-apply').nth(1).getAttribute('aria-pressed') === 'true', 'An explicit choice fills the field and is marked (' + label + ')');
    }
    // Found by review: every reset closes the job, so its original and its suggestions leave with it; reopening the job
    // shows them once, in one source column, with nothing marked as used.
    const capture = page.locator('form[data-action="capture.confirm"]');
    await capture.locator('select[name=_record]').selectOption('');
    must(await capture.locator('[data-fm-suggest]').count() === 0 && await capture.locator('[data-capture-source]').count() === 0 && await capture.locator('.fm-capture-layout').count() === 0 && await capture.locator('[name=quantity]').inputValue() === '', 'A reset removes the closed job\'s original and suggestions');
    await page.locator('#fm-records [data-row-action="capture.confirm"]').first().click();
    await capture.locator('[data-fm-suggest="quantity"]').waitFor();
    must(await capture.locator('.fm-capture-layout').count() === 1 && await capture.locator('[data-capture-source]').count() === 1 && await capture.locator('[data-fm-suggest="quantity"]').count() === 1, 'Reopening the job shows its original and suggestions once');
    must(await capture.locator('[data-fm-suggest="quantity"] .fm-suggest-apply').isVisible() && await capture.locator('[data-fm-suggest="quantity"] .fm-suggest-done').isHidden(), 'A reopened job offers its suggestions again');
    // Found by review: validation problems belong to the attempt on the open job. Opening a job again, or a reset,
    // starts without them.
    const problems = async () => { await capture.locator('button[type=submit]').click(); await capture.locator('[data-fm-problems]:not([hidden])').waitFor(); must(await capture.locator('[aria-invalid="true"]').count() > 0, 'An incomplete job names its problems'); };
    const clean = async () => await capture.locator('[data-fm-problems]:not([hidden])').count() === 0 && await capture.locator('[aria-invalid="true"]').count() === 0;
    await problems();
    const earlier = await capture.locator('[data-fm-suggest="quantity"]').elementHandle();
    await page.locator('#fm-records [data-row-action="capture.confirm"]').first().click();
    await page.waitForFunction(el => !el.isConnected, earlier);
    await capture.locator('[data-fm-suggest="quantity"]').waitFor();
    must(await clean(), 'Opening a job again starts without the earlier attempt\'s problems');
    await problems();
    await capture.locator('select[name=_record]').selectOption('');
    must(await clean(), 'A reset clears the closed job\'s problems');
    // Found by review: an ended session while the job's originals load says so instead of leaving a silent lock.
    const originals = '**/api/v1/m/fuel/vehicles/' + vehicle + '/attachments';
    let hits = 0;
    const ended = route => { hits++; return route.fulfill({status: 401, contentType: 'application/json', body: JSON.stringify({error: 'Anmeldung erforderlich.'})}); };
    await page.route(originals, ended);
    try {
      await page.goto(base + '/m/fuel/workspace/capture?vehicle=' + vehicle);
      await fuelCaptureReady(page, vehicle);
      await page.locator('#fm-records [data-row-action="capture.confirm"]').first().click();
      const said = await page.locator('#fm-error:not([hidden])').waitFor({timeout: 10000}).then(() => true, () => false);
      must(said && (await page.locator('#fm-error').innerText()).includes('Anmeldung erforderlich.'), 'An ended session while the originals load shows its error: ' + hits + ' | ' + await page.locator('#fm-error').evaluate(el => el.hidden + ':' + el.textContent) + ' | ' + await page.locator('#fm-status').innerText());
    } finally {
      await page.unroute(originals, ended);
    }
  } finally {
    await page.unroute(captureList);
    await setLocale(page, 'de');
    await page.setViewportSize(desktop);
  }
}

// Chores series editor (F-N09) and a single-category expense (F-N13).
async function checkChoresSeries(page) {
  const leave = dialog => dialog.type() === 'beforeunload' ? dialog.accept() : dialog.dismiss();
  page.on('dialog', leave);
  try {
    for (const [locale, viewport, label] of [['de', desktop, 'desktop de'], ['en', phone, 'phone en']]) {
      const de = locale === 'de';
      await setLocale(page, locale);
      await page.setViewportSize(viewport);
      await page.goto(base + '/m/chores/workspace/series/new');
      await page.locator('form [name=title]').waitFor();
      must(await page.locator('[name=timezone]').isHidden() && await page.locator('[name=catch_up_from]').isHidden() && await page.locator('[name=acknowledge_past]').isHidden(), 'A simple chore shows no time zone, catch-up or acknowledgement (' + label + ')');
      must(await page.locator('details.chores-advanced > summary').innerText() === (de ? 'Zeitzone und ältere Termine' : 'Time zone and earlier occurrences'), 'They wait behind one disclosure (' + label + ')');
      await page.locator('form [name=title]').fill('Werkbank Serie ' + Date.now().toString(36));
      const preview = page.getByRole('button', {name: de ? 'Vollständige Vorschau prüfen' : 'Review complete preview', exact: true});
      await preview.click();
      const apply = page.getByRole('button', {name: de ? 'Geprüfte zukünftige Serie speichern' : 'Save reviewed future series', exact: true});
      await apply.waitFor();
      const group = await apply.evaluate(button => ({actions: button.parentElement.classList.contains('actions'), gap: parseFloat(getComputedStyle(button.parentElement).columnGap) || 0, both: [...button.parentElement.children].filter(el => el.tagName === 'BUTTON').length}));
      must(group.actions && group.gap >= 12 && group.both === 2, 'Preview and save share one action group with a 12px gap (' + label + '): ' + JSON.stringify(group));
      must(await apply.evaluate(button => button.classList.contains('primary')) && !await preview.evaluate(button => button.classList.contains('primary')), 'After an accepted preview only the save is the primary action (' + label + ')');
      const slots = await page.locator('.chores-preview ol li').allInnerTexts();
      must(slots.length > 0 && slots.every(text => !/\d{4}-\d{2}-\d{2}/.test(text)), 'Preview dates use one format (' + label + '): ' + slots[0]);
      if (de) await shot(page, 'chores-series-preview-desktop-de');
      await page.locator('form [name=title]').fill('Werkbank Serie geändert');
      const changed = page.locator('.chores-alert', {hasText: de ? 'Eingaben geändert. Vorschau erneut prüfen.' : 'Entries changed. Review the preview again.'});
      must(await apply.isHidden() && await changed.isVisible(), 'Changing an input after a preview says so visibly (' + label + ')');
      must(await preview.evaluate(button => button.classList.contains('primary')), 'The preview is the primary action again (' + label + ')');
      if (!de) { must(await noOverflow(page), 'No horizontal overflow at 390 px'); await shot(page, 'chores-series-changed-phone-en'); }
      await axe(page, 'chores series editor, ' + label);
    }
  } finally {
    await setLocale(page, 'de');
    page.off('dialog', leave);
    await page.setViewportSize(desktop);
  }
}

async function checkExpenseSingle(page) {
  await page.goto(base + '/m/expenses/editor');
  const category = await page.evaluate(async name => {
    const boot = await fetch('/api/v1/core/bootstrap').then(r => r.json());
    const response = await fetch('/api/v1/m/expenses/categories', {method: 'POST', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': document.querySelector('meta[name="csrf-token"]').content, 'Idempotency-Key': crypto.randomUUID()}, body: JSON.stringify({generation: boot.states.expenses.generation, data: {name}})});
    if (!response.ok) throw Error('Unable to create a synthetic category: ' + response.status + ' ' + await response.text());
    return response.json();
  }, 'Werkbank Kategorie ' + Date.now().toString(36));
  const leave = dialog => dialog.type() === 'beforeunload' ? dialog.accept() : dialog.dismiss();
  page.on('dialog', leave);
  try {
    for (const [locale, viewport, label] of [['de', desktop, 'desktop de'], ['en', phone, 'phone en']]) {
      const de = locale === 'de', amount = text => de ? text : text.replace(',', '.');
      await setLocale(page, locale);
      await page.setViewportSize(viewport);
      await page.goto(base + '/m/expenses/editor');
      await page.locator('#expense-amount').fill(amount('42,50'));
      await page.locator('#expense-add-line').click();
      const dialog = page.locator('#expense-category-dialog');
      await dialog.getByRole('searchbox').fill(category.name);
      await dialog.getByRole('button', {name: de ? 'Suchen' : 'Search', exact: true}).click();
      await dialog.locator('#expense-category-choice').selectOption(category.id);
      await dialog.getByRole('button', {name: de ? 'Kategorie übernehmen' : 'Apply category', exact: true}).click();
      const row = page.locator('#expense-lines>.expense-line').last(), line = row.getByLabel(de ? 'Teilbetrag in EUR' : 'Split amount in EUR', {exact: true});
      must(await line.inputValue() === amount('42,50'), 'The only category line takes the whole amount (' + label + ')');
      must(await row.locator('[id$="-follow"]').isVisible(), 'The line says that it follows the total (' + label + ')');
      must(/0[.,]00/.test(await page.locator('#expense-rest-value').innerText()), 'Nothing is left to allocate (' + label + ')');
      await page.locator('#expense-amount').fill(amount('50,00'));
      must(await line.inputValue() === amount('50,00'), 'The line follows a changed total (' + label + ')');
      if (de) await shot(page, 'expense-single-line-desktop-de');
      await axe(page, 'expense editor single line, ' + label);
      // Found by review: undoing the removal of the following line brings it back with the current total.
      await row.getByRole('button', {name: (de ? 'Entfernen' : 'Remove') + (de ? ' · Zeile 1' : ' · Row 1'), exact: true}).click();
      await page.locator('#expense-amount').fill(amount('55,00'));
      await page.locator('#expense-removed-lines').getByRole('button', {name: de ? 'Entfernung zurücknehmen' : 'Undo removal', exact: true}).click();
      must(await line.inputValue() === amount('55,00') && await row.locator('[id$="-follow"]').isVisible(), 'An undone removal of the following line takes the current total (' + label + ')');
      await line.fill(amount('20,00'));
      await page.locator('#expense-amount').fill(amount('60,00'));
      must(await line.inputValue() === amount('20,00') && await row.locator('[id$="-follow"]').count() === 0, 'An edited line keeps its own amount (' + label + ')');
      if (!de) must(await noOverflow(page), 'No horizontal overflow at 390 px');
      // Found by review: a category chosen before the total is entered still follows it.
      await page.goto(base + '/m/expenses/editor');
      await page.locator('#expense-add-line').click();
      await dialog.getByRole('searchbox').fill(category.name);
      await dialog.getByRole('button', {name: de ? 'Suchen' : 'Search', exact: true}).click();
      await dialog.locator('#expense-category-choice').selectOption(category.id);
      await dialog.getByRole('button', {name: de ? 'Kategorie übernehmen' : 'Apply category', exact: true}).click();
      await page.locator('#expense-amount').fill(amount('12,30'));
      must(await line.inputValue() === amount('12,30') && await row.locator('[id$="-follow"]').isVisible(), 'A line added before the total follows it once entered (' + label + ')');
    }
  } finally {
    await setLocale(page, 'de');
    page.off('dialog', leave);
    await page.setViewportSize(desktop);
  }
}

// Item 7: Today per direction B. "In Arbeit" groups cooking and shopping above the tasks in the main column;
// notifications, meals and finances form the side column from 1050px and follow below it before. Completed tasks sit
// in a closed "Heute erledigt (n)" disclosure that keeps its state when Today reloads; overdue meta is highlighted.
async function checkTodayLayout(page) {
  const late = crypto.randomUUID(), done = [crypto.randomUUID(), crypto.randomUUID(), crypto.randomUUID()];
  let completed = 2, de = true;
  const shape = async route => {
    const response = await route.fetch();
    const json = await response.json();
    json.tasks = {state: 'ready', more: false, generation: json.tasks?.generation || 1, items: [{id: late, title: de ? 'Kühlschrank auswischen' : 'Wipe the fridge', url: '/m/chores/workspace/work/' + late, meta: de ? 'Überfällig · 21.12.2026' : 'Overdue · 21 Dec 2026', overdue: true}]};
    json.completed = {state: 'ready', more: false, items: done.slice(0, completed).map((id, index) => ({id, title: (de ? 'Erledigt ' : 'Done ') + (index + 1), url: '/m/chores/workspace/work/' + id, meta: de ? 'Erledigt' : 'Done', read: true}))};
    await route.fulfill({response, json});
  };
  await page.route('**/api/v1/core/today', shape);
  try {
    for (const locale of ['de', 'en']) {
      de = locale === 'de';
      await setLocale(page, locale);
      for (const [viewport, label] of [[desktop, 'desktop'], [phone, 'phone']]) {
        completed = 2;
        await page.setViewportSize(viewport);
        await page.goto(base + '/');
        await page.locator('#today-tasks[aria-busy=false]').waitFor();
        const layout = await page.evaluate(() => {
          const box = selector => { const rect = document.querySelector(selector)?.getBoundingClientRect(); return rect ? {left: Math.round(rect.left), right: Math.round(rect.right), top: Math.round(rect.top), bottom: Math.round(rect.bottom)} : null; };
          return {
            title: document.querySelector('.today-main > .today-progress > h2#today-progress-title')?.textContent.trim() || '',
            grouped: ['today-cooking', 'today-shopping'].every(id => document.getElementById(id)?.closest('.today-main > .today-progress')),
            subheadings: ['today-cooking-title', 'today-shopping-title'].every(id => document.getElementById(id)?.tagName === 'H3'),
            tasks: Boolean(document.getElementById('today-tasks')?.closest('.today-main')),
            side: ['today-notifications', 'today-meals', 'today-finances'].every(id => document.getElementById(id)?.closest('.today-side')),
            main: box('.today-main'), aside: box('.today-side'),
            overflow: document.documentElement.scrollWidth > document.documentElement.clientWidth + 1,
          };
        });
        const name = label + ' ' + locale;
        must(layout.title === (de ? 'In Arbeit' : 'In progress') && layout.grouped && layout.subheadings && layout.tasks && layout.side, '"In Arbeit" groups cooking and shopping above the tasks, and notifications, meals and finances form the side column (' + name + '): ' + JSON.stringify(layout));
        const wide = viewport.width >= 1050;
        const placed = wide ? layout.aside.left >= layout.main.right - 1 && layout.aside.top < layout.main.bottom : layout.aside.top >= layout.main.bottom - 1;
        must(placed && !layout.overflow, (wide ? 'From 1050px the side column sits beside the main column' : 'Below 1050px the side column follows the main column') + ' without overflow (' + name + '): ' + JSON.stringify(layout));
        must(await page.locator('#today-tasks .today-item-meta.is-overdue').count() === 1, 'An overdue task carries the overdue mark (' + name + ')');
        const overdue = await page.locator('#today-tasks .today-item-meta.is-overdue').evaluate(meta => {
          const style = getComputedStyle(meta), probe = document.createElement('span');
          probe.style.color = 'var(--warning)'; meta.append(probe);
          const warning = getComputedStyle(probe).color; probe.remove();
          return {text: meta.textContent, color: style.color, warning, weight: Number(style.fontWeight)};
        });
        must(overdue.color === overdue.warning && overdue.weight >= 600 && overdue.text.startsWith(de ? 'Überfällig' : 'Overdue'), 'Overdue meta is highlighted in the warning colour (' + name + '): ' + JSON.stringify(overdue));
        const disclosure = page.locator('#today-completed');
        const closed = await disclosure.evaluate(element => ({tag: element.tagName, open: element.open, hidden: element.hidden, summary: element.querySelector('summary')?.textContent.trim() || ''}));
        must(closed.tag === 'DETAILS' && !closed.open && !closed.hidden && closed.summary === (de ? 'Heute erledigt (2)' : 'Done today (2)'), 'Completed tasks sit in a closed "Heute erledigt (n)" disclosure (' + name + '): ' + JSON.stringify(closed));
        await disclosure.locator('summary').click();
        completed = 3;
        await Promise.all([page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/core/today'), page.locator('#today-refresh').click()]);
        await page.waitForFunction(() => !document.querySelector('#today-refresh').disabled && document.querySelectorAll('#today-completed li').length === 3);
        const reopened = await disclosure.evaluate(element => ({open: element.open, summary: element.querySelector('summary').textContent.trim(), visible: element.querySelector('li').getBoundingClientRect().height > 0}));
        must(reopened.open && reopened.visible && reopened.summary === (de ? 'Heute erledigt (3)' : 'Done today (3)'), 'The opened disclosure stays open and recounts when Today reloads (' + name + '): ' + JSON.stringify(reopened));
        await page.locator('#today-completed').scrollIntoViewIfNeeded();
        await shot(page, 'today-layout-' + label + '-' + locale);
        await axe(page, 'today layout ' + name);
      }
    }
  } finally {
    await page.unroute('**/api/v1/core/today', shape);
    await setLocale(page, 'de');
    await page.setViewportSize(desktop);
  }
}

// Item 6 rest: a pure load confirmation stays in the page's live region for screen readers but is not shown;
// any other message (loading, failures, save results) is shown again by the same writers.
async function checkQuietLoads(page) {
  await enableModules(page);
  const pages = [
    ['/m/chores/workspace/today', '#chores-status', 'Aktueller Stand geladen.', 'Current state loaded.'],
    ['/m/documents/workspace/deadlines', '#doc-status', 'Aktueller Stand geladen.', 'Current state loaded.'],
    ['/m/meters/workspace/overview', '#energy-status', 'Aktueller Stand geladen.', 'Current state loaded.'],
    ['/m/recipes/find', '#rf-status', 'Seite 1 geladen.', 'Page 1 loaded.'],
    ['/m/expenses/editor', '#expense-status', 'Buchung geladen. Entwurf und Aufteilung werden gemeinsam gespeichert.', 'Posting loaded. The draft and split are saved together.'],
  ];
  try {
    for (const [locale, viewport, label] of [['de', desktop, 'desktop de'], ['en', phone, 'phone en']]) {
      await setLocale(page, locale);
      await page.setViewportSize(viewport);
      for (const [url, selector, german, english] of pages) {
        await page.goto(base + url);
        const status = page.locator(selector);
        await page.waitForFunction(([selector, text]) => (document.querySelector(selector)?.textContent || '').trim() === text, [selector, locale === 'de' ? german : english], {timeout: 15000}).catch(() => {});
        const state = await status.evaluate(element => {
          const style = getComputedStyle(element), live = element.getAttribute('role') === 'status' || ['polite', 'assertive'].includes(element.getAttribute('aria-live'));
          return {text: element.textContent.trim(), quiet: element.classList.contains('sr-only'), clipped: style.position === 'absolute' && /^rect\(0(px)?,? 0(px)?,? 0(px)?,? 0(px)?\)$/.test(style.clip), live};
        });
        const expected = locale === 'de' ? german : english;
        must(state.text === expected && state.quiet && state.clipped && state.live, 'The load confirmation is announced but not shown (' + url + ', ' + label + '): ' + JSON.stringify(state));
      }
    }
    await axe(page, 'quiet load confirmations, expense editor phone en');
  } finally {
    await setLocale(page, 'de');
    await page.setViewportSize(desktop);
  }
}

// F-N12 rest: a household zone that equals the device zone is implied; a device elsewhere sees it named.
async function checkZoneCopy(page) {
  await enableModules(page);
  await page.goto(base + '/');
  const household = await page.evaluate(() => fetch('/api/v1/core/today').then(response => response.json()).then(data => String(data.timezone || '')));
  must(/^[A-Za-z]+\/[A-Za-z_]+/.test(household), 'Today names the household zone: ' + household);
  const elsewhere = household === 'America/New_York' ? 'Asia/Tokyo' : 'America/New_York', state = await page.context().storageState();
  const pages = [['/m/chores/workspace/today', '#chores-context', '^(Fällige Aufgaben|Due chores)'], ['/m/pantry/priority', '#priority-status', '(Chargen? auf dieser Seite|on this page)'], ['/m/fuel/overview', '#fuel-overview-status', '(Fahrzeuge|vehicles) · (Stand|As of)']];
  for (const [device, named, locale, viewport] of [[household, false, 'de', desktop], [elsewhere, true, 'en', phone]]) {
    const context = await page.context().browser().newContext({viewport, colorScheme: 'light', serviceWorkers: 'block', timezoneId: device, storageState: state});
    await context.route('**/*', route => {
      const url = new URL(route.request().url());
      if (url.origin !== target.origin) { report.externalRequests.push(url.href); return route.abort(); }
      return route.continue();
    });
    const view = await context.newPage();
    view.on('pageerror', error => report.errors.push(String(error)));
    try {
      await setLocale(view, locale);
      for (const [url, selector, loaded] of pages) {
        await view.goto(base + url);
        await view.waitForFunction(([selector, loaded]) => new RegExp(loaded).test((document.querySelector(selector)?.textContent || '').trim()), [selector, loaded], {timeout: 20000});
        const text = (await view.locator(selector).textContent()).trim(), body = await view.evaluate(() => document.body.innerText);
        must(text.includes(household) === named, (named ? 'A device elsewhere sees the household zone' : 'The household zone is implied') + ' (' + url + ', ' + device + '): ' + text);
        if (!named) must(!body.includes(household), 'No raw zone in the visible copy of ' + url + ': ' + body.slice(Math.max(0, body.indexOf(household) - 80), body.indexOf(household) + 40));
        if (url === '/m/fuel/overview') must(!/\d{4}-\d{2}-\d{2}/.test(text), 'The fuel overview date is formatted: ' + text);
      }
      await axe(view, 'zone copy, ' + (named ? 'device elsewhere, en phone' : 'device in the household zone, de desktop'));
    } finally {
      await setLocale(view, 'de').catch(() => {});
      await context.close();
    }
  }
}

// Review of 12954f4, finding 5: an add without an answer within 20 s says in the page's language that it is
// unconfirmed, keeps its key for an unchanged resend and asks before a changed input becomes another item.
async function checkShoppingTimeout(page) {
  const suffix = Date.now().toString(36), milk = 'Hafermilch ' + suffix, coffee = 'Kaffee ' + suffix;
  const fixture = await shoppingList(page, 'Werkbank Zeitüberschreitung ' + suffix, [{name: 'Start ' + suffix}]);
  const context = await page.context().browser().newContext({viewport: desktop, colorScheme: 'light', serviceWorkers: 'block', storageState: await page.context().storageState()});
  await context.route('**/*', route => {
    const url = new URL(route.request().url());
    if (url.origin !== target.origin) { report.externalRequests.push(url.href); return route.abort(); }
    return route.continue();
  });
  await context.clock.install();
  const view = await context.newPage();
  view.on('pageerror', error => report.errors.push(String(error)));
  const keys = [], adds = '/api/v1/m/shopping/items';
  view.on('request', request => { if (request.method() === 'POST' && new URL(request.url()).pathname === adds) keys.push(request.headers()['idempotency-key']); });
  // The add reaches the server and is saved; the browser hears nothing until its 20 s limit has passed.
  let release = () => {}, saved = () => {};
  const lostAnswer = async route => {
    const held = new Promise(resolve => { release = resolve; });
    const answer = await route.fetch();
    saved();
    await held;
    await route.fulfill({response: answer}).catch(() => {});
  };
  const input = view.locator('#shopping-quick-add [name=name]'), error = view.locator('#shopping-quick-add > .form-error');
  const timeOut = async name => {
    const onServer = new Promise(resolve => { saved = resolve; });
    await view.route('**' + adds, lostAnswer);
    await input.fill(name);
    await view.locator('#shopping-add').click();
    await within(onServer, 15000, 'The add reaches the server');
    await context.clock.fastForward(20500);
    const shown = await view.locator('#shopping-quick-add > .form-error:not([hidden])').waitFor({timeout: 10000}).then(() => true, () => false);
    await view.unroute('**' + adds, lostAnswer);
    release();
    return shown;
  };
  const named = name => view.getByRole('button', {name: 'Erledigen: ' + name, exact: true});
  try {
    await view.goto(base + '/m/shopping/lists/' + fixture.list);
    await named('Start ' + suffix).waitFor();
    const shown = await timeOut(milk);
    const text = shown ? (await error.innerText()).trim() : 'no visible message; the form\'s error boxes hold ' + JSON.stringify(await view.locator('#shopping-quick-add .form-error').allTextContents());
    must(shown && text.startsWith('Nicht bestätigt: Der Artikel wurde vielleicht schon hinzugefügt.') && !/signal|abort/i.test(text), 'An add without an answer says in German, in the form\'s own message, that it is unconfirmed, without browser text: ' + text);
    must(await input.inputValue() === milk && await error.evaluate(el => el === document.activeElement), 'The input stays and focus moves to the message');
    await named(milk).waitFor();
    must(true, 'A quiet reload shows that the unconfirmed item did arrive');
    await view.locator('#shopping-add').click();
    await view.waitForFunction(() => document.querySelector('#shopping-message')?.textContent.startsWith('Artikel hinzugefügt.'), undefined, {polling: 100});
    const rows = (await api(view, 'GET', '/api/v1/shopping/lists/' + fixture.list + '/items')).json.records.filter(row => row.name === milk);
    must(keys.length === 2 && keys[1] === keys[0] && rows.length === 1, 'Adding the same input again resends the same key and creates no second item');
    must(await timeOut(coffee), 'A second add without an answer is unconfirmed as well');
    // Found by review: a resend of the unclear add that fails with 503 settles nothing, so the add stays unconfirmed.
    const failOnce = route => route.fulfill({status: 503, contentType: 'application/json', body: JSON.stringify({error: 'Dienst vorübergehend nicht verfügbar.'})});
    await view.route('**' + adds, failOnce, {times: 1});
    const sentBefore = keys.length, failed = view.waitForResponse(response => new URL(response.url()).pathname === adds && response.status() === 503);
    await view.locator('#shopping-add').click();
    await failed;
    await view.waitForFunction(() => !document.querySelector('#shopping-add')?.disabled);
    const still = (await error.innerText()).trim();
    must(keys.length === sentBefore + 1 && keys.at(-1) === keys.at(-2) && still.startsWith('Nicht bestätigt: Der Artikel wurde vielleicht schon hinzugefügt.'), 'A resend of an unclear add that fails with 503 stays unconfirmed: ' + still);
    await input.fill(coffee + ' entkoffeiniert');
    const before = keys.length, dialog = view.locator('#confirm-dialog[open]');
    await view.locator('#shopping-add').click();
    const asked = await dialog.waitFor({timeout: 5000}).then(() => true, () => false);
    must(asked && (await dialog.locator('#confirm-dialog-title').innerText()).trim() === 'Weiteren Artikel hinzufügen?' && (await dialog.locator('#confirm-dialog-description').innerText()).includes('„' + coffee + '“'), 'A changed input after an unclear add asks before it becomes another item' + (asked ? '' : ': no question, ' + (keys.length - before) + ' add sent at once'));
    await axe(view, 'shopping add question after an unclear add, desktop de');
    await dialog.locator('[data-close],[data-confirm-cancel]').click();
    await dialog.waitFor({state: 'hidden'});
    must(keys.length === before, 'Cancelling the question sends nothing');
    await view.locator('#shopping-add').click();
    await dialog.waitFor();
    await dialog.locator('#confirm-delete').click();
    await named(coffee + ' entkoffeiniert').waitFor();
    must(keys.length === before + 1 && !keys.slice(0, before).includes(keys[before]), 'A confirmed changed input goes out once, with a new key');
  } finally {
    release();
    await context.close();
  }
}

// Review of 12954f4, finding 6: the second tap of a double tap lands on the re-rendered control of a confirmed
// write ("Wieder öffnen", or "Rückgängig" where "Erneut versuchen" was) and is ignored.
async function checkShoppingDoubleTap(page) {
  const suffix = Date.now().toString(36), bread = 'Brot ' + suffix, butter = 'Butter ' + suffix;
  const fixture = await shoppingList(page, 'Werkbank Doppeltipp ' + suffix, [{name: bread}, {name: butter}]);
  const {check, open} = shoppingPage(page, fixture);
  const writes = {[fixture.items[bread]]: [], [fixture.items[butter]]: []};
  page.on('request', request => { if (request.method() === 'POST' && request.url().includes('/actions/check')) writes[new URL(request.url()).pathname.split('/')[6]]?.push(JSON.parse(request.postData() || '{}').data.checked); });
  // Taps the control the moment it appears after the confirmed write, as a second tap of a double tap would.
  const secondTap = selector => page.evaluate(selector => {
    window.__secondTap = false;
    const container = document.querySelector('#shopping-items');
    const observer = new MutationObserver(() => {
      const control = container.querySelector(selector);
      if (control) { observer.disconnect(); window.__secondTap = true; control.click(); }
    });
    observer.observe(container, {childList: true, subtree: true, attributes: true, attributeFilter: ['aria-pressed']});
  }, selector);
  const settled = async () => {
    await page.waitForFunction(() => window.__secondTap === true);
    await page.waitForTimeout(500);
    await page.waitForFunction(() => !document.querySelector('#shopping-items .is-pending'));
  };
  await open();
  await secondTap('[data-shopping-check="' + fixture.items[bread] + '"][aria-pressed="true"]');
  await check(bread).click();
  await settled();
  must(writes[fixture.items[bread]].join() === 'true' && await check(bread).getAttribute('aria-pressed') === 'true', 'A second tap on "Wieder öffnen" right after the check sends nothing: ' + writes[fixture.items[bread]].join());
  const failOnce = route => route.fulfill({status: 503, contentType: 'application/json', body: JSON.stringify({error: 'Dienst vorübergehend nicht verfügbar.'})});
  await page.route('**/api/v1/m/shopping/items/' + fixture.items[butter] + '/actions/check', failOnce, {times: 1});
  await check(butter).click();
  const retry = page.getByRole('button', {name: 'Erneut versuchen: ' + butter, exact: true});
  await retry.waitFor();
  await secondTap('[data-shopping-undo="' + fixture.items[butter] + '"]');
  await retry.click();
  await settled();
  must(writes[fixture.items[butter]].join() === 'true,true' && await check(butter).getAttribute('aria-pressed') === 'true', 'A second tap on "Rückgängig" right after a confirmed retry sends nothing: ' + writes[fixture.items[butter]].join());
}

// Review of 12954f4, finding 7: a list load that drops an unresolved write repaints its row even when the list
// itself did not change, so no stale "Nicht bestätigt" row with "Erneut senden" remains.
async function checkShoppingStaleRow(page) {
  const suffix = Date.now().toString(36), eggs = 'Eier ' + suffix;
  const fixture = await shoppingList(page, 'Werkbank Ungeklärt ' + suffix, [{name: eggs}]);
  const {check, row, pressed, open} = shoppingPage(page, fixture);
  await open();
  // The check reaches the server and is saved; the browser's request then fails without an answer.
  let release, saved;
  const held = new Promise(resolve => { release = resolve; }), onServer = new Promise(resolve => { saved = resolve; });
  const lost = async route => { await route.fetch(); saved(); await held; await route.abort('failed').catch(() => {}); };
  const url = '**/api/v1/m/shopping/items/' + fixture.items[eggs] + '/actions/check';
  const reloaded = () => page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/shopping/lists/' + fixture.list + '/items');
  await page.route(url, lost);
  await check(eggs).click();
  await within(onServer, 15000, 'The write reaches the server');
  // A reload that lands while the write is in flight already shows the saved check.
  let landed = reloaded();
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await landed;
  await pressed(eggs, 'true');
  release();
  const retry = page.locator('[data-shopping-retry="' + fixture.items[eggs] + '"]');
  await retry.waitFor();
  must((await row(eggs).innerText()).includes('Nicht bestätigt. Vielleicht schon gespeichert.'), 'The request without an answer leaves the row unconfirmed');
  await page.unroute(url, lost);
  landed = reloaded();
  await page.evaluate(() => dispatchEvent(new Event('online')));
  await (await landed).finished();
  const repainted = await page.waitForFunction(id => !document.querySelector('[data-shopping-retry="' + id + '"]'), fixture.items[eggs], {timeout: 5000}).then(() => true, () => false);
  must(repainted && !(await row(eggs).innerText()).includes('Nicht bestätigt') && await check(eggs).getAttribute('aria-pressed') === 'true', 'A reload that settles the write repaints its row without "Erneut senden"');
  must((await page.locator('#shopping-message').textContent()).trim() === 'Artikel erledigt.', 'The status no longer calls the settled check unconfirmed');
  await axe(page, 'shopping row settled by a reload, desktop de');
}

// Found by review: an answer that arrives after a reload showed a newer version leaves that version in place, and a
// write that was once unclear stays unclear when its resend fails with a server error.
// Found by review: a write that succeeds while another is still saving owes the quiet reconciliation (progress,
// estimate, order). It runs as soon as the other write settles, also when that one fails, instead of waiting for the
// next poll; the failed write keeps its retry.
async function checkShoppingReconcile(page) {
  const suffix = Date.now().toString(36), slow = 'Reis ' + suffix, quick = 'Nudeln ' + suffix, beans = 'Bohnen ' + suffix;
  const fixture = await shoppingList(page, 'Werkbank Abgleich ' + suffix, [{name: slow}, {name: quick}, {name: beans}]);
  const {check, open} = shoppingPage(page, fixture);
  await open();
  const url = id => '**/api/v1/m/shopping/items/' + id + '/actions/check';
  let releaseSlow;
  const heldSlow = new Promise(resolve => { releaseSlow = resolve; });
  const failLate = async route => { await heldSlow; await route.fulfill({status: 503, contentType: 'application/json', body: JSON.stringify({error: 'Dienst vorübergehend nicht verfügbar.'})}).catch(() => {}); };
  await page.route(url(fixture.items[slow]), failLate, {times: 1});
  await check(slow).click();
  await check(quick).click();
  await page.waitForFunction(id => document.querySelector('[data-shopping-check="' + id + '"]')?.getAttribute('aria-pressed') === 'true' && !document.querySelector('[data-shopping-item="' + id + '"].is-pending'), fixture.items[quick]);
  // Found by review: the check waits for the reconciliation's own response (bounded), not a fixed time.
  const listReload = () => page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/shopping/lists/' + fixture.list + '/items' && response.request().method() === 'GET', {timeout: 10000}).then(() => true, () => false);
  const reconciled = listReload();
  releaseSlow();
  await page.locator('[data-shopping-retry="' + fixture.items[slow] + '"]').waitFor({timeout: 10000});
  must(await reconciled, 'A failed last write still runs the reconciliation the earlier success owed');
  must(await page.locator('[data-shopping-retry="' + fixture.items[slow] + '"]').count() === 1, 'The failed write keeps its retry through the reconciliation');
  // Found by review: a write that succeeds while quick-add holds the list keeps the reconciliation owed; it runs when
  // quick-add settles, also when the add is refused.
  let releaseBeans, releaseAdd;
  const heldBeans = new Promise(resolve => { releaseBeans = resolve; }), heldAdd = new Promise(resolve => { releaseAdd = resolve; });
  const lateBeans = async route => { await heldBeans; await route.continue().catch(() => {}); };
  let addHeld = false;
  const refusedAdd = async route => { if (route.request().method() !== 'POST' || addHeld) return route.continue(); addHeld = true; await heldAdd; await route.fulfill({status: 400, contentType: 'application/json', body: JSON.stringify({error: 'Name ist ungültig.'})}).catch(() => {}); };
  await page.route(url(fixture.items[beans]), lateBeans, {times: 1});
  await page.route('**/api/v1/m/shopping/items', refusedAdd);
  await check(beans).click();
  await page.locator('#shopping-quick-add [name=name]').fill('Brot ' + suffix);
  await page.waitForTimeout(300);
  if (await page.locator('#shopping-add').isVisible()) await page.locator('#shopping-add').click(); else await page.getByRole('button', {name: 'Als Text', exact: true}).click();
  await page.waitForFunction(() => document.querySelector('#shopping-add')?.disabled === true);
  const beansSaved = page.waitForResponse(response => response.url().endsWith('/' + fixture.items[beans] + '/actions/check') && response.request().method() === 'POST');
  releaseBeans();
  await beansSaved;
  await page.waitForFunction(id => !document.querySelector('[data-shopping-item="' + id + '"].is-pending'), fixture.items[beans]);
  const owedReload = listReload();
  releaseAdd();
  await page.locator('#shopping-quick-add .form-error:not(.reference-error):not([hidden])').waitFor({timeout: 10000});
  const owed = await owedReload;
  await page.unroute('**/api/v1/m/shopping/items', refusedAdd);
  must(addHeld, 'The add request was held and refused');
  must(owed, 'A refused add runs the reconciliation a write owed while quick-add held the list');
}

async function checkShoppingWriteOrder(page) {
  const suffix = Date.now().toString(36), eggs = 'Eier ' + suffix, flour = 'Mehl ' + suffix;
  const milk = 'Milch ' + suffix, oat = 'Hafermilch ' + suffix, butter = 'Butter ' + suffix;
  const fixture = await shoppingList(page, 'Werkbank Reihenfolge ' + suffix, [{name: eggs}, {name: flour}, {name: milk}, {name: butter}]);
  const {check, row, open} = shoppingPage(page, fixture);
  const reloaded = () => page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/shopping/lists/' + fixture.list + '/items');
  const other = (id, checked) => page.evaluate(async ({id, checked, generation}) => {
    const item = await fetch('/api/v1/m/shopping/items/' + id).then(r => r.json());
    const response = await fetch('/api/v1/m/shopping/items/' + id + '/actions/check', {method: 'POST', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': document.querySelector('meta[name="csrf-token"]').content, 'Idempotency-Key': crypto.randomUUID()}, body: JSON.stringify({data: {checked}, version: Number(item.version), generation})});
    if (!response.ok) throw Error(await response.text());
  }, {id, checked, generation: fixture.generation});
  await open();
  // The check is saved, its answer waits; meanwhile another person reopens the item and a reload shows that.
  let release, saved;
  const held = new Promise(resolve => { release = resolve; }), onServer = new Promise(resolve => { saved = resolve; });
  let first = true;
  const late = async route => { if (!first) return route.continue(); first = false; const answer = await route.fetch(); saved(); await held; await route.fulfill({response: answer}).catch(() => {}); };
  const url = id => '**/api/v1/m/shopping/items/' + id + '/actions/check';
  await page.route(url(fixture.items[eggs]), late);
  await check(eggs).click();
  await within(onServer, 15000, 'The write reaches the server');
  await other(fixture.items[eggs], false);
  // The reload counts once the page applied it: it announces the household's changes.
  await page.evaluate(() => { document.querySelector('#shopping-message').textContent = ''; });
  const landed = reloaded();
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await (await landed).finished();
  await page.waitForFunction(() => (document.querySelector('#shopping-message')?.textContent || '').includes('Änderungen im Haushalt wurden übernommen.'));
  const answered = page.waitForResponse(response => response.url().endsWith('/' + fixture.items[eggs] + '/actions/check') && response.request().method() === 'POST');
  release();
  await answered;
  await page.waitForFunction(() => !document.querySelector('#shopping-items .is-pending'));
  await page.waitForTimeout(500);
  must(await check(eggs).getAttribute('aria-pressed') === 'false', 'A late answer for an older version leaves the newer reopened row open');
  // Found by review: that answer does not announce the older result as the item's state.
  const said = (await page.locator('#shopping-message').innerText()).trim();
  must(said === 'Änderungen im Haushalt wurden übernommen.', 'A late answer for an older version announces the newer household state, not its own result: ' + said);
  await page.unroute(url(fixture.items[eggs]), late);
  // An answer lost after the save leaves the row unconfirmed; a resend that fails with 503 keeps it so.
  const lost = route => route.abort('failed');
  await page.route(url(fixture.items[flour]), lost, {times: 1});
  await check(flour).click();
  const resend = page.locator('[data-shopping-retry="' + fixture.items[flour] + '"]');
  await resend.waitFor();
  const failOnce = route => route.fulfill({status: 503, contentType: 'application/json', body: JSON.stringify({error: 'Dienst vorübergehend nicht verfügbar.'})});
  await page.route(url(fixture.items[flour]), failOnce, {times: 1});
  await resend.click();
  await page.waitForFunction(id => document.querySelector('[data-shopping-retry="' + id + '"]') && !document.querySelector('#shopping-items .is-pending'), fixture.items[flour]);
  must((await row(flour).innerText()).includes('Nicht bestätigt. Vielleicht schon gespeichert.') && !(await row(flour).innerText()).includes('Nicht gespeichert.'), 'A failed resend of an unconfirmed write stays unconfirmed: ' + (await row(flour).innerText()).replace(/\s+/g, ' '));
  // Found by review: a conflict after a reload compares the item as the write sent it with the current one.
  const refuseOnce = route => route.fulfill({status: 503, contentType: 'application/json', body: JSON.stringify({error: 'Dienst vorübergehend nicht verfügbar.'})});
  await page.route(url(fixture.items[milk]), refuseOnce, {times: 1});
  await check(milk).click();
  const again = page.locator('[data-shopping-retry="' + fixture.items[milk] + '"]');
  await again.waitFor();
  await page.evaluate(async ({id, name}) => {
    const boot = await fetch('/api/v1/core/bootstrap').then(r => r.json()), item = await fetch('/api/v1/m/shopping/items/' + id).then(r => r.json());
    const response = await fetch('/api/v1/m/shopping/items/' + id, {method: 'PATCH', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': document.querySelector('meta[name="csrf-token"]').content, 'Idempotency-Key': crypto.randomUUID()}, body: JSON.stringify({data: {name}, version: item.version, generation: boot.states.shopping.generation})});
    if (!response.ok) throw Error(await response.text());
  }, {id: fixture.items[milk], name: oat});
  const renamed = reloaded();
  await page.locator('#shopping-refresh').click();
  await (await renamed).finished();
  await page.waitForFunction(name => (document.querySelector('#shopping-items')?.textContent || '').includes(name), oat);
  await page.locator('[data-shopping-retry="' + fixture.items[milk] + '"]').click();
  const panel = page.locator('#shopping-conflict:not([hidden]) .shopping-compare');
  const compared = await panel.waitFor({timeout: 10000}).then(() => true, () => false);
  const cells = compared ? await panel.locator('tbody tr', {hasText: 'Artikel'}).locator('td').allInnerTexts() : [];
  must(cells[0] === milk && cells[1] === oat, 'A conflict after a reload compares the item as sent with the current one: ' + JSON.stringify(cells));
  // Found by review: a late answer whose item a newer, still checked version shows keeps the undo window.
  let releaseButter, savedButter, firstButter = true;
  const heldButter = new Promise(resolve => { releaseButter = resolve; }), butterOnServer = new Promise(resolve => { savedButter = resolve; });
  const lateButter = async route => { if (!firstButter) return route.continue(); firstButter = false; const answer = await route.fetch(); savedButter(); await heldButter; await route.fulfill({response: answer}).catch(() => {}); };
  await page.route(url(fixture.items[butter]), lateButter);
  await check(butter).click();
  await within(butterOnServer, 15000, 'The butter write reaches the server');
  await page.evaluate(async ({id}) => {
    const boot = await fetch('/api/v1/core/bootstrap').then(r => r.json()), item = await fetch('/api/v1/m/shopping/items/' + id).then(r => r.json());
    const response = await fetch('/api/v1/m/shopping/items/' + id, {method: 'PATCH', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': document.querySelector('meta[name="csrf-token"]').content, 'Idempotency-Key': crypto.randomUUID()}, body: JSON.stringify({data: {note: 'Werkbank neuere Notiz'}, version: item.version, generation: boot.states.shopping.generation})});
    if (!response.ok) throw Error(await response.text());
  }, {id: fixture.items[butter]});
  const noted = reloaded();
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await (await noted).finished();
  await page.waitForFunction(() => (document.querySelector('#shopping-items')?.textContent || '').includes('Werkbank neuere Notiz'));
  const butterAnswered = page.waitForResponse(response => response.url().endsWith('/' + fixture.items[butter] + '/actions/check') && response.request().method() === 'POST');
  releaseButter();
  await butterAnswered;
  await page.waitForFunction(() => !document.querySelector('#shopping-items .is-pending'));
  const undoKept = await page.locator('[data-shopping-undo="' + fixture.items[butter] + '"]').waitFor({timeout: 5000}).then(() => true, () => false);
  must(undoKept, 'A late answer whose newer version is still checked keeps "Rückgängig"');
  await page.unroute(url(fixture.items[butter]), lateButter);
}

// Review of 12954f4, finding 8: choosing a vehicle gives a new entry that vehicle's counter even when other fields
// were already filled in, and keeps what was typed.
async function checkFuelCounterFollows(page) {
  await page.goto(base + '/m/fuel/workspace/capture');
  const stamp = Date.now().toString(36);
  const make = async name => {
    const vehicle = (await fuelCommand(page, 'vehicle.save', {name: name + ' ' + stamp, fuel_type: 'diesel', registration: '', notes: 'Synthetic Werkbank review vehicle'})).record_id;
    const counter = (await fuelCommand(page, 'series.save', {started_on: '2026-01-01', initial_reading: '1000', reason: 'Werkbank Zähler'}, vehicle)).record_id;
    return {vehicle, counter};
  };
  const first = await make('Werkbank Kombi'), second = await make('Werkbank Transporter');
  const form = fuelForm(page), counter = form.locator('[name=odometer_series_id]');
  const quantity = form.locator('[name=quantity]'), odometer = form.locator('[name=odometer]');
  const holds = id => page.waitForFunction(id => document.querySelector('form[data-action="fillup.save"] [name=odometer_series_id]')?.value === id, id, {timeout: 5000}).then(() => true, () => false);
  // Chooses a vehicle and waits until its selection has loaded and the forms have taken its options.
  const choose = async vehicle => {
    const loaded = page.waitForResponse(response => response.url().includes('/api/v1/fuel/module?') && new URL(response.url()).searchParams.get('vehicle') === vehicle && response.request().method() === 'GET');
    await page.locator('#fm-vehicle').selectOption(vehicle);
    await (await loaded).finished();
    await page.waitForFunction(() => document.querySelector('#fm-summary')?.getAttribute('aria-busy') !== 'true' && !document.querySelector('form[data-action="fillup.save"] fieldset')?.disabled);
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  };
  await page.goto(base + '/m/fuel/workspace/capture');
  await page.waitForFunction(() => /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 30000});
  must(await page.locator('#fm-vehicle').inputValue() === '' && await counter.inputValue() === '', 'With several vehicles neither a vehicle nor a counter is chosen');
  await quantity.fill('38,46');
  await choose(first.vehicle);
  must(await holds(first.counter), 'An entry typed before choosing the vehicle takes that vehicle\'s counter: ' + await counter.inputValue());
  await odometer.fill('1500');
  await choose(second.vehicle);
  must(await holds(second.counter), 'After a vehicle change the typed entry takes the new vehicle\'s counter: ' + await counter.inputValue());
  must(await quantity.inputValue() === '38,46' && await odometer.inputValue() === '1500', 'The vehicle change keeps what was typed');
  await axe(page, 'fuel capture after a vehicle change, desktop de');
  // Found by review: an automatic counter must cover the fill-up date, so a past date takes the counter open then.
  const third = (await fuelCommand(page, 'vehicle.save', {name: 'Werkbank Wechsel ' + stamp, fuel_type: 'diesel', registration: '', notes: 'Synthetic Werkbank review vehicle'})).record_id;
  const old = (await fuelCommand(page, 'series.save', {started_on: '2026-01-01', ended_on: '2026-11-30', initial_reading: '1000', final_reading: '5000', reason: 'Werkbank alter Zähler'}, third)).record_id;
  const current = (await fuelCommand(page, 'series.save', {started_on: '2026-12-01', initial_reading: '10', reason: 'Werkbank neuer Zähler'}, third)).record_id;
  await page.reload();
  await page.waitForFunction(() => /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 30000});
  await form.locator('[name=occurred_on]').fill('2026-11-15');
  await choose(third);
  must(await holds(old), 'A past fill-up date takes the counter that covered it, not the current one: ' + await counter.inputValue());
  must(current !== old, 'The vehicle has a current counter beside the closed one');
  // Found by review: a date change moves an automatic counter, but never one the user chose.
  await form.locator('[name=occurred_on]').fill('2026-12-20');
  must(await holds(current), 'A later date moves the automatic counter to the one open then: ' + await counter.inputValue());
  await counter.selectOption(old);
  await form.locator('[name=occurred_on]').fill('2026-12-21');
  must(await holds(old), 'A counter the user chose stays through a date change: ' + await counter.inputValue());
  // Found by review: a counter missing from narrowed choices (as after a reference search) gets its option back when the
  // automatic rule picks it. The narrowing is simulated by removing the option.
  await page.reload();
  await page.waitForFunction(() => /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 30000});
  await form.locator('[name=occurred_on]').fill('2026-12-20');
  await choose(third);
  must(await holds(current), 'The automatic counter is the current one: ' + await counter.inputValue());
  await counter.evaluate((el, id) => [...el.options].find(option => option.value === id)?.remove(), old);
  await form.locator('[name=occurred_on]').fill('2026-11-15');
  must(await holds(old) && await counter.evaluate((el, id) => [...el.options].some(option => option.value === id && option.selected), old), 'A counter missing from narrowed choices comes back when the date needs it: ' + await counter.inputValue());
  // Found by review: a truncated counter list cannot show that a match is the only one, so the sole-match rule stays
  // off; an explicitly current counter is still chosen.
  const truncate = async route => {
    const response = await route.fetch(), json = await response.json();
    if (json?.options) json.options.series_limited = true;
    await route.fulfill({response, json});
  };
  await page.route('**/api/v1/fuel/module?*', truncate);
  try {
    await page.reload();
    await page.waitForFunction(() => /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 30000});
    await form.locator('[name=occurred_on]').fill('2026-11-15');
    await choose(third);
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    must(await counter.inputValue() === '', 'A truncated list takes no sole match as the counter: ' + await counter.inputValue());
  } finally {
    await page.unroute('**/api/v1/fuel/module?*', truncate);
  }
  // Found by review: defaults that switch the vehicle re-derive the automatic counter, as a user's vehicle change does.
  const settings = data => page.evaluate(async data => {
    const csrf = document.querySelector('meta[name="csrf-token"]').content;
    const call = async (url, body, key) => {
      const response = await fetch(url, {method: body ? 'POST' : 'GET', headers: {Accept: 'application/json', ...(body ? {'Content-Type': 'application/json', 'X-CSRF-Token': csrf, 'Idempotency-Key': key} : {})}, body: body ? JSON.stringify(body) : undefined});
      const json = await response.json();
      if (!response.ok) throw Error(url + ' ' + response.status + ' ' + JSON.stringify(json));
      return json;
    };
    const current = await call('/api/v1/fuel/module?pane=settings'), key = crypto.randomUUID();
    const preview = await call('/api/v1/fuel/module/preview', {action: 'settings.save', generation: current.context.generation, vehicle_id: '', record_id: '', version: Number(current.options?.settings?.version || 0), source_stamp: current.context.stamp, target_generations: {}, data}, key);
    return call('/api/v1/fuel/module/execute', {review: preview.review}, key);
  }, data);
  await settings({default_vehicle_id: second.vehicle});
  try {
    await page.reload();
    await page.waitForFunction(() => /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 30000});
    await choose(first.vehicle);
    must(await holds(first.counter), 'An untouched entry takes the chosen vehicle\'s counter: ' + await counter.inputValue());
    await page.locator('#fm-apply-defaults').click();
    const applied = await page.waitForFunction(id => document.querySelector('#fm-vehicle')?.value === id && document.querySelector('#fm-summary')?.getAttribute('aria-busy') !== 'true', second.vehicle, {timeout: 15000}).then(() => true, () => false);
    must(applied, 'Defaults switch the vehicle: ' + await page.locator('#fm-status').innerText() + ' / ' + await page.locator('#fm-error').innerText().catch(() => ''));
    must(await holds(second.counter), 'Defaults that switch the vehicle take the new vehicle\'s counter: ' + await counter.inputValue());
  } finally {
    await settings({default_vehicle_id: null});
  }
  // Found by review: on the first load the counter follows once the entry date is set. With one counter ending and
  // one starting today, and neither chosen as current, both fit, so none is chosen.
  const capture = url => url.pathname === '/api/v1/fuel/module' && url.searchParams.get('pane') === 'capture' && url.searchParams.get('vehicle') === first.vehicle;
  let fresh = '';
  const boundary = async route => {
    const response = await route.fetch();
    const json = await response.json();
    const today = json.context.today, own = (json.options?.series || []).find(row => row.id === first.counter);
    if (own) {
      fresh = fresh || crypto.randomUUID();
      json.options.series = [...json.options.series.filter(row => row.id !== first.counter), {...own, ended_on: today, current_selection: false}, {...own, id: fresh, started_on: today, ended_on: null, current_selection: false}];
    }
    return route.fulfill({response, json});
  };
  await page.route(capture, boundary);
  try {
    await page.goto(base + '/m/fuel/workspace/capture?vehicle=' + first.vehicle);
    await page.waitForFunction(() => /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 30000});
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    must(Boolean(fresh) && await form.locator('[name=occurred_on]').inputValue() !== '' && await counter.inputValue() === '', 'On the first load two counters that both cover today leave the counter open: ' + await counter.inputValue());
  } finally {
    await page.unroute(capture, boundary);
  }
  // Found by review: when the automatic counter leaves the refreshed options, the counter that replaces it is ready.
  let replacement = '', swap = false, delivered = 0;
  const swapping = async route => {
    const response = await route.fetch();
    const json = await response.json();
    const own = (json.options?.series || []).find(row => row.id === first.counter);
    if (swap && own) {
      replacement = replacement || crypto.randomUUID();
      json.options.series = [...json.options.series.filter(row => row.id !== first.counter), {...own, id: replacement, current_selection: false}];
    }
    await route.fulfill({response, json});
    delivered++;
  };
  await page.route(capture, swapping);
  try {
    await page.goto(base + '/m/fuel/workspace/capture?vehicle=' + first.vehicle);
    await page.waitForFunction(() => /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 30000});
    must(await holds(first.counter), 'The vehicle\'s counter is chosen automatically: ' + await counter.inputValue());
    swap = true;
    const before = delivered;
    await page.evaluate(() => window.dispatchEvent(new Event('focus')));
    for (let tries = 0; tries < 150 && delivered <= before; tries++) await page.waitForTimeout(100);
    await page.waitForFunction(() => document.querySelector('#fm-summary')?.getAttribute('aria-busy') !== 'true' && /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 15000}).catch(() => {});
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    const state = await counter.evaluate(el => el.value + ' ' + el.dataset.referenceState);
    must(delivered > before && state === replacement + ' ready', 'A counter replacing one that left the options is chosen and ready: ' + state);
  } finally {
    await page.unroute(capture, swapping);
  }
  // Found by review: a default counter that the defaults applied stays through a later refresh of the options.
  let other = '', own = null, served = 0;
  const twoCounters = async route => {
    const response = await route.fetch();
    const json = await response.json();
    own = own || (json.options?.series || []).find(row => row.id === first.counter) || null;
    if (own) {
      other = other || crypto.randomUUID();
      json.options.series = [...json.options.series.filter(row => row.id !== first.counter), {...own, current_selection: true}, {...own, id: other, current_selection: false, reason: 'Werkbank Vorgabezähler'}];
      json.options.defaults = {...(json.options.defaults || {}), default_vehicle_id: first.vehicle, default_series_id: other};
      if (json.options.settings) json.options.settings = {...json.options.settings, default_vehicle_id: first.vehicle, default_series_id: other};
    }
    await route.fulfill({response, json});
    served++;
  };
  const seriesURL = url => other && url.pathname === '/api/v1/m/fuel/odometer_series/' + other;
  const seriesRead = route => route.fulfill({status: 200, contentType: 'application/json', body: JSON.stringify({...own, id: other, vehicle_id: first.vehicle, ended_on: null, current_selection: false, reason: 'Werkbank Vorgabezähler'})});
  await page.route(capture, twoCounters);
  await page.route(seriesURL, seriesRead);
  try {
    await page.goto(base + '/m/fuel/workspace/capture?vehicle=' + first.vehicle);
    await page.waitForFunction(() => /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 30000});
    must(await holds(first.counter), 'The current counter is chosen automatically: ' + await counter.inputValue());
    await page.locator('#fm-apply-defaults').click();
    must(await holds(other), 'Defaults put in their own counter: ' + await counter.inputValue() + ' / ' + await page.locator('#fm-error').innerText().catch(() => ''));
    // Returning to the window reloads the selection and refreshes the form options.
    const before = served;
    await page.evaluate(() => window.dispatchEvent(new Event('focus')));
    for (let tries = 0; tries < 150 && served <= before; tries++) await page.waitForTimeout(100);
    const refreshed = served > before && await page.waitForFunction(() => document.querySelector('#fm-summary')?.getAttribute('aria-busy') !== 'true' && /(Eintr|entr)/i.test(document.querySelector('#fm-status')?.textContent || ''), null, {timeout: 15000}).then(() => true, () => false);
    must(refreshed, 'Returning to the window reloads the options: ' + served + ' / ' + before);
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    must(await counter.inputValue() === other, 'A default counter stays through a refresh of the options: ' + await counter.inputValue());
  } finally {
    await page.unroute(capture, twoCounters);
    await page.unroute(seriesURL, seriesRead);
  }
}

// Review of 12954f4, finding 9: a held completion whose chore falls beyond Today's six rows keeps its row below them,
// so an unsent one can still be resent; an unsent one leaves only when its chore is among today's completed chores or
// a resend settles it.
async function checkTodayUnsentBeyond(page) {
  const ids = Array.from({length: 9}, () => crypto.randomUUID()), title = id => 'Werkbank Reihe ' + (ids.indexOf(id) + 1);
  let open = ids.slice(0, 8), done = [], stall = null, breakLoad = null;
  const required = {};
  const shape = async route => {
    if (breakLoad === 'http') { breakLoad = null; return route.fulfill({status: 500, contentType: 'application/json', body: '{"error":"synthetic outage"}'}); }
    if (breakLoad === 'denied') { breakLoad = null; return route.fulfill({status: 401, contentType: 'application/json', body: '{"error":"Anmeldung erforderlich."}'}); }
    const response = await route.fetch();
    const json = await response.json();
    if (stall) await stall;
    if (breakLoad === 'account') { breakLoad = null; json.user = crypto.randomUUID(); }
    json.tasks = {state: 'ready', more: open.length > 6, generation: 7, items: open.slice(0, 6).map(id => ({id, title: title(id), url: '/m/chores/workspace/work/' + id, meta: '', version: 3, required_open: required[id] ?? 0, prerequisites_met: true}))};
    if (breakLoad === 'tasks') { breakLoad = null; json.tasks = {state: 'error'}; }
    json.completed = {state: 'ready', more: false, items: done.map(id => ({id, title: title(id), url: '/m/chores/workspace/work/' + id, meta: 'Erledigt', read: true}))};
    await route.fulfill({response, json});
  };
  // Synthetic chores: every completion is answered here and never reaches the server.
  const sends = [], answers = [];
  // gate, when set, holds every answer until it resolves.
  let gate = null;
  const occurrence = async route => {
    sends.push({id: new URL(route.request().url()).pathname.split('/').pop(), key: route.request().headers()['idempotency-key'], body: route.request().postData()});
    const status = answers.shift() ?? 200;
    if (gate) await gate;
    return status === 0 ? route.abort('connectionreset') : route.fulfill({status, contentType: 'application/json', body: status === 200 ? '{}' : '{"error":"synthetic outage"}'});
  };
  const visibility = state => page.evaluate(value => {
    Object.defineProperty(document, 'visibilityState', {configurable: true, get: () => value});
    Object.defineProperty(document, 'hidden', {configurable: true, get: () => value === 'hidden'});
    document.dispatchEvent(new Event('visibilitychange'));
  }, state);
  const ready = () => page.waitForFunction(() => document.querySelector('#today-tasks')?.getAttribute('aria-busy') === 'false' && !document.querySelector('#today-refresh').disabled);
  const row = id => page.locator('#today-tasks li[data-task="' + id + '"]');
  const notice = () => page.locator('#today-task-status').evaluate(status => status.classList.contains('sr-only') ? '' : status.textContent);
  const undo = id => row(id).getByRole('button', {name: title(id) + ': Erledigung rückgängig machen', exact: true});
  // Today ignores a completion within 400 ms of its undo (the second click of a double click); a person's next tap on
  // the same task comes later, so hold waits past that guard after this section's own undo.
  const undoneAt = new Map();
  const undoClick = async id => { await undo(id).click(); undoneAt.set(id, Date.now()); };
  const hold = async id => { await page.waitForTimeout(Math.max(0, 450 - (Date.now() - (undoneAt.get(id) ?? -Infinity)))); await row(id).getByRole('button', {name: title(id) + ' als erledigt markieren', exact: true}).click(); await undo(id).waitFor(); };
  // Sends a held chore at once by hiding Today; the answer arrives while no row is shown.
  const unsent = async (id, status) => {
    answers.push(status);
    await hold(id);
    const settled = status === 0 ? page.waitForEvent('requestfailed', request => request.url().endsWith('/' + id)) : page.waitForResponse(response => response.url().endsWith('/' + id) && response.status() === status);
    await visibility('hidden');
    await settled;
    await page.locator('#today-task-status:not(.sr-only)').waitFor();
  };
  const back = async () => { await visibility('visible'); await ready(); };
  await page.route('**/api/v1/core/today', shape);
  await page.route('**/api/v1/chores/occurrences/*', occurrence);
  try {
    await page.goto(base + '/');
    await ready();
    const [first, second, third, fourth] = ids;
    await unsent(first, 503);
    must((await notice()).startsWith('Eine Erledigung wurde nicht gespeichert.'), 'A send that fails while Today is hidden leaves the unsent notice');
    open = [...ids.slice(1, 8), first];
    await back();
    const retry = row(first).getByRole('button', {name: 'Erneut versuchen: ' + title(first), exact: true});
    must(await retry.count() === 1 && (await row(first).locator('.today-task-note').textContent()) === 'Nicht gespeichert.', 'A failed completion whose chore falls beyond the six rows keeps its row with "Erneut versuchen"');
    must(await notice() === '' && await page.locator('#today-tasks li').count() === 7 && await page.locator('#today-tasks li').last().getAttribute('data-task') === first, 'Its row follows the six shown chores and replaces the unsent notice');
    await axe(page, 'today unsent completion beyond the shown chores, desktop de');
    await retry.click();
    await page.waitForFunction(id => !document.querySelector('#today-tasks li[data-task="' + id + '"]'), first);
    const resent = sends.filter(send => send.id === first);
    must(resent.length === 2 && resent[0].key === resent[1].key && resent[0].body === resent[1].body, 'The retry resends the identical key and body, and the saved row leaves');
    // An unclear send whose chore is among today's completed chores is settled, even with a cut list.
    await unsent(second, 0);
    open = [...ids.slice(2, 9), first];
    done = [second];
    await back();
    must(await row(second).count() === 0 && await notice() === '', 'An unclear completion whose chore is among today\'s completed chores leaves without a row');
    // Found by review (CodeRabbit on #69): a chore missing from a complete list may still be open, for example once the
    // claim that put it on Today ran out, so its failed completion keeps its row.
    await unsent(third, 503);
    open = ids.slice(3, 8);
    done = [];
    await back();
    const keptRetry = row(third).getByRole('button', {name: 'Erneut versuchen: ' + title(third), exact: true});
    must(await keptRetry.count() === 1 && await notice() === '' && await page.locator('#today-tasks li').last().getAttribute('data-task') === third, 'A failed completion whose chore is missing from a complete list keeps its row with "Erneut versuchen" below the shown chores');
    // Found by review (local CodeRabbit, round 51): the kept row stays while its resend is on its way, also through a
    // refresh, so a resend that fails again offers its retry at once.
    let openGate;
    gate = new Promise(resolve => { openGate = resolve; });
    answers.push(503);
    await keptRetry.click();
    for (let wait = 0; wait < 100 && sends.filter(send => send.id === third).length < 2; wait++) await page.waitForTimeout(50);
    await page.locator('#today-refresh').click();
    await ready();
    must(await row(third).count() === 1 && (await row(third).locator('.today-task-note').textContent()).startsWith('Wird gespeichert'), 'A refresh while the kept row resends keeps the row: ' + await row(third).innerText().catch(() => 'row gone'));
    const failedAgain = page.waitForResponse(response => response.url().endsWith('/' + third) && response.status() === 503);
    openGate();
    gate = null;
    await failedAgain;
    await keptRetry.waitFor();
    must((await row(third).locator('.today-task-note').textContent()) === 'Nicht gespeichert.', 'A resend that fails again offers "Erneut versuchen" in the kept row at once');
    // A resend refused because the chore changed meanwhile settles the kept row, and says so.
    answers.push(409);
    await keptRetry.click();
    await page.waitForFunction(id => !document.querySelector('#today-tasks li[data-task="' + id + '"]'), third);
    const thirdSends = sends.filter(send => send.id === third);
    must(thirdSends.length === 3 && thirdSends.every(send => send.key === thirdSends[0].key && send.body === thirdSends[0].body) && (await notice()).startsWith('Eine Aufgabe wurde inzwischen geändert'), 'Its resend, refused because the chore changed, settles the kept row and says so: ' + await notice());
    // Found while fixing: a refresh during the window keeps the held row with "Rückgängig" beyond the six rows too.
    open = ids.slice(3, 9);
    await page.locator('#today-refresh').click();
    await ready();
    await hold(fourth);
    open = [...ids.slice(4, 9), ids[1], ids[2], fourth];
    await page.locator('#today-refresh').click();
    await ready();
    must(await undo(fourth).count() === 1, 'A refresh that moves a held chore beyond the six rows keeps its row and "Rückgängig"');
    await page.waitForTimeout(450);
    await undoClick(fourth);
    await row(fourth).getByRole('button', {name: title(fourth) + ' als erledigt markieren', exact: true}).waitFor();
    must(!sends.some(send => send.id === fourth), 'The chore undone in its window sent nothing');
    // Found by review: a completion refused because the session ended reloads nothing, so it repaints its row itself.
    const fifth = ids[4];
    answers.push(401);
    const refused = page.waitForResponse(response => response.url().endsWith('/' + fifth) && response.status() === 401);
    await hold(fifth);
    await refused;
    await row(fifth).getByRole('button', {name: title(fifth) + ' als erledigt markieren', exact: true}).waitFor();
    must(!(await row(fifth).evaluate(li => li.classList.contains('today-task-held'))) && await page.locator('#today-error').isVisible() && await page.locator('#today-login').isVisible(), 'A completion refused for an ended session reads as open again and shows the sign-in link');
    // Found by review: an unconfirmed completion stays unconfirmed when its resend fails with a server error.
    const sixth = ids[5];
    answers.push(0, 503);
    const lostAnswer = page.waitForEvent('requestfailed', request => request.url().endsWith('/' + sixth));
    await hold(sixth);
    await lostAnswer;
    const resend = row(sixth).getByRole('button', {name: 'Erneut senden: ' + title(sixth), exact: true});
    await resend.waitFor();
    const failedResend = page.waitForResponse(response => response.url().endsWith('/' + sixth) && response.status() === 503);
    await resend.click();
    await failedResend;
    const kept = await resend.waitFor({timeout: 5000}).then(() => true, () => false);
    must(kept && (await row(sixth).locator('.today-task-note').textContent()) === 'Nicht bestätigt. Vielleicht schon gespeichert.', 'A failed resend of an unconfirmed completion stays unconfirmed with "Erneut senden": ' + await row(sixth).innerText().catch(() => 'row gone'));
    // Found by review: a refresh during the hold window keeps "Rückgängig" while the overview loads, and an undo after
    // the task gained an open required step offers "Abarbeiten" instead of a direct completion.
    const seventh = ids[6];
    await hold(seventh);
    const heldAt = Date.now();
    let releaseLoad;
    stall = new Promise(resolve => { releaseLoad = resolve; });
    required[seventh] = 1;
    await page.locator('#today-refresh').click();
    await page.waitForTimeout(300);
    must(await undo(seventh).count() === 1, 'A refresh during the hold window keeps "Rückgängig" while the overview loads');
    stall = null;
    releaseLoad();
    await ready();
    // Today ignores an undo within 400 ms of the hold (the second click of a double click), so wait past that guard.
    await page.waitForTimeout(Math.max(0, 600 - (Date.now() - heldAt)));
    await undoClick(seventh);
    const after = page.locator('#today-tasks li', {hasText: title(seventh)});
    await after.locator('.today-task-verb').waitFor({timeout: 5000}).catch(() => {});
    must(await after.locator('.today-task-verb').count() === 1 && (await after.locator('.today-task-verb').innerText()) === 'Abarbeiten' && await after.getByRole('button', {name: title(seventh) + ' als erledigt markieren', exact: true}).count() === 0 && !sends.some(send => send.id === seventh), 'An undo after the task gained an open step offers "Abarbeiten" and sent nothing: ' + JSON.stringify({row: await after.innerText().catch(() => 'gone'), html: await after.evaluate(el => el.className + ' ' + (el.dataset.task || '')).catch(() => ''), sent: sends.filter(send => send.id === seventh).length, held: await undo(seventh).count()}));
    // Found by review: a failed refresh, or one whose tasks part fails, keeps a waiting completion's row and "Rückgängig".
    required[seventh] = 0;
    await page.locator('#today-refresh').click();
    await ready();
    await hold(seventh);
    breakLoad = 'http';
    await page.locator('#today-refresh').click();
    await page.locator('#today-error:not([hidden])').waitFor();
    await ready();
    must(await undo(seventh).count() === 1, 'A failed refresh keeps a waiting completion and its "Rückgängig"');
    breakLoad = 'tasks';
    await page.locator('#today-refresh').click();
    await page.locator('#today-tasks .today-partial').waitFor();
    await ready();
    must(await undo(seventh).count() === 1, 'A refresh whose tasks part fails keeps a waiting completion and its "Rückgängig"');
    await page.waitForTimeout(450);
    await undoClick(seventh);
    must(!sends.some(send => send.id === seventh), 'The completion undone after the failed refreshes was never sent');
    // Found by review: a refresh that shows a waiting completion's task as done elsewhere cancels that completion,
    // which can no longer be undone once its row is gone.
    await page.waitForTimeout(450);
    await hold(seventh);
    open = open.filter(id => id !== seventh);
    done = [...done, seventh];
    await page.locator('#today-refresh').click();
    await ready();
    await page.waitForTimeout(10500);
    must(!sends.some(send => send.id === seventh) && await row(seventh).count() === 0 && (await notice()).startsWith('Eine Aufgabe wurde inzwischen geändert'), 'A refresh showing a waiting completion\'s task done elsewhere cancels it and says so: ' + await notice());
    // Found by review: an unsent completion keeps its row and its retry through a refresh that fails, whole or in part.
    const ninth = crypto.randomUUID();
    ids.push(ninth);
    open = [ninth, ...open];
    await page.locator('#today-refresh').click();
    await ready();
    answers.length = 0;
    answers.push(503);
    await hold(ninth);
    const resendNinth = row(ninth).getByRole('button', {name: 'Erneut versuchen: ' + title(ninth), exact: true});
    await resendNinth.waitFor({timeout: 15000});
    breakLoad = 'http';
    await page.locator('#today-refresh').click();
    await page.locator('#today-error:not([hidden])').waitFor();
    await ready();
    must(await resendNinth.count() === 1, 'A failed refresh keeps an unsent completion and its "Erneut versuchen"');
    breakLoad = 'tasks';
    await page.locator('#today-refresh').click();
    await page.locator('#today-tasks .today-partial').waitFor();
    await ready();
    must(await resendNinth.count() === 1, 'A refresh whose tasks part fails keeps an unsent completion and its "Erneut versuchen"');
    // The retry kept through both failures sends the same request again: one more send with the first key and body.
    const ninthSends = () => sends.filter(send => send.id === ninth);
    const firstNinth = ninthSends()[0], sentNinth = ninthSends().length;
    await resendNinth.click();
    const detached = await resendNinth.waitFor({state: 'detached', timeout: 15000}).then(() => true, () => false);
    const retried = ninthSends().slice(sentNinth);
    must(detached && Boolean(firstNinth) && retried.length === 1 && retried[0].key === firstNinth.key && retried[0].body === firstNinth.body, 'The kept retry sends the completion once more with the same key and body: ' + JSON.stringify({sent: sentNinth, retried: retried.length, sameKey: retried[0]?.key === firstNinth?.key, sameBody: retried[0]?.body === firstNinth?.body}) + ' ' + await row(ninth).innerText().catch(() => 'row gone'));
    // Found by review: a saved completion reads as done at once, even when the refresh after it fails while another
    // completion is still held.
    const savedRow = crypto.randomUUID(), heldRow = crypto.randomUUID();
    ids.push(savedRow, heldRow);
    open = [savedRow, heldRow, ...open];
    await page.locator('#today-refresh').click();
    await ready();
    answers.length = 0;
    answers.push(200, 503);
    await hold(savedRow);
    await hold(heldRow);
    breakLoad = 'http';
    await page.waitForFunction(() => document.querySelector('#today-error') && !document.querySelector('#today-error').hidden, null, {timeout: 20000});
    await ready();
    const doneText = await row(savedRow).innerText().catch(() => 'row gone');
    must(doneText.includes('Erledigt') && !doneText.includes('Wird gespeichert'), 'A saved completion reads as done although the refresh after it failed: ' + doneText);
    await page.waitForFunction(id => (document.querySelector('#today-tasks li[data-task="' + id + '"]')?.textContent || '').includes('Nicht gespeichert'), heldRow, {timeout: 15000});
    // Found by review: a refused resend of a once unclear completion does not call it unsaved.
    const unclearRow = crypto.randomUUID();
    ids.push(unclearRow);
    open = [unclearRow, ...open.filter(id => id !== savedRow)];
    await page.locator('#today-refresh').click();
    await ready();
    answers.length = 0;
    answers.push(0, 401);
    await hold(unclearRow);
    const resendUnclear = row(unclearRow).getByRole('button', {name: 'Erneut senden: ' + title(unclearRow), exact: true});
    await resendUnclear.waitFor({timeout: 15000});
    await resendUnclear.click();
    await page.waitForFunction(() => document.querySelector('#today-task-status')?.dataset.kind === 'refused', null, {timeout: 10000});
    const refusedText = await notice();
    must(refusedText.startsWith('Eine Erledigung ist nicht bestätigt und vielleicht schon gespeichert. Melde dich erneut an'), 'A refused resend of an unclear completion says it may be saved: ' + refusedText);
    // Found by review: a final refusal releases the row at once (here 401 after an unclear send): not struck through,
    // no direct completion, a note until fresh facts arrive.
    const releasedUnclear = await row(unclearRow).evaluate(li => ({held: li.classList.contains('today-task-held'), text: li.textContent, direct: Boolean(li.querySelector('.today-task-control button'))})).catch(() => null);
    must(releasedUnclear && !releasedUnclear.held && !releasedUnclear.direct && releasedUnclear.text.includes('Nicht bestätigt. Vielleicht schon gespeichert.'), 'A refused unclear completion releases its row with a note: ' + JSON.stringify(releasedUnclear));
    await page.locator('#today-refresh').click();
    await ready();
    // Found by review: a refused completion (409) while another is held releases its row, also when the refresh fails.
    const refusedRow = crypto.randomUUID(), stillHeld = crypto.randomUUID();
    ids.push(refusedRow, stillHeld);
    open = [refusedRow, stillHeld, ...open];
    await page.locator('#today-refresh').click();
    await ready();
    answers.length = 0;
    answers.push(409, 503);
    await hold(refusedRow);
    await hold(stillHeld);
    breakLoad = 'http';
    await page.waitForFunction(() => document.querySelector('#today-error') && !document.querySelector('#today-error').hidden, null, {timeout: 20000});
    await ready();
    const released = await row(refusedRow).evaluate(li => ({held: li.classList.contains('today-task-held'), text: li.textContent, direct: Boolean(li.querySelector('.today-task-control button'))})).catch(() => null);
    must(released && !released.held && !released.direct && released.text.includes('Nicht gespeichert.') && !released.text.includes('Wird gespeichert'), 'A refused completion releases its row although the refresh after it failed: ' + JSON.stringify(released));
    await page.waitForFunction(id => (document.querySelector('#today-tasks li[data-task="' + id + '"]')?.textContent || '').includes('Nicht gespeichert'), stillHeld, {timeout: 15000});
    await page.locator('#today-refresh').click();
    await ready();
    // Found by review: a refresh refused for access during the hold window clears the tasks section, so the waiting
    // completion is cancelled instead of being sent later with no row to undo it.
    const deniedRow = crypto.randomUUID();
    ids.push(deniedRow);
    open = [deniedRow, ...open];
    await page.locator('#today-refresh').click();
    await ready();
    const sentBefore = sends.length;
    await hold(deniedRow);
    breakLoad = 'denied';
    await page.locator('#today-refresh').click();
    await page.locator('#today-login:not([hidden])').waitFor();
    await page.waitForTimeout(10500);
    must(sends.length === sentBefore, 'A refresh refused for access cancels a waiting completion instead of sending it: ' + JSON.stringify(sends.slice(sentBefore)));
    const deniedText = await notice();
    must(deniedText.startsWith('Nicht gespeichert. Melde dich erneut an'), 'A cancelled completion says it was not saved: ' + deniedText);
    await page.locator('#today-refresh').click();
    await ready();
    must(await row(deniedRow).getByRole('button', {name: title(deniedRow) + ' als erledigt markieren', exact: true}).count() === 1, 'After signing in again the cancelled task is open with its direct completion');
    // Found by review: a held completion moved beyond a cut list keeps the newest facts a refresh showed, so its undo
    // offers "Abarbeiten" once the task gained an open required step, not the direct completion of the first click.
    const movedRow = crypto.randomUUID();
    ids.push(movedRow);
    open = [movedRow, ...open];
    await page.locator('#today-refresh').click();
    await ready();
    await hold(movedRow);
    const movedAt = Date.now();
    required[movedRow] = 1;
    await page.locator('#today-refresh').click();
    await ready();
    must(await undo(movedRow).count() === 1, 'A held completion keeps "Rückgängig" while its task gains a required step');
    open = [...open.filter(id => id !== movedRow), movedRow];
    await page.locator('#today-refresh').click();
    await ready();
    must(await undo(movedRow).count() === 1, 'The held completion keeps its row and "Rückgängig" beyond the cut list');
    await page.waitForTimeout(Math.max(0, 600 - (Date.now() - movedAt)));
    await undoClick(movedRow);
    const moved = page.locator('#today-tasks li', {hasText: title(movedRow)});
    await moved.locator('.today-task-verb').waitFor({timeout: 5000}).catch(() => {});
    must(await moved.locator('.today-task-verb').count() === 1 && (await moved.locator('.today-task-verb').innerText()) === 'Abarbeiten' && await moved.getByRole('button', {name: title(movedRow) + ' als erledigt markieren', exact: true}).count() === 0, 'An undo beyond the cut list uses the newest facts and offers "Abarbeiten": ' + await moved.innerText().catch(() => ''));
    required[movedRow] = 0;
    open = open.filter(id => id !== movedRow);
    await page.locator('#today-refresh').click();
    await ready();
    // Found by review: a quiet refresh that takes a focused task's direct completion away keeps focus on that task.
    // The focused task is not the first row, so the fallback to the first task link cannot pass for it.
    const otherRow = open[0], focusRow = open[1];
    await hold(otherRow);
    const otherAt = Date.now();
    await row(focusRow).getByRole('button', {name: title(focusRow) + ' als erledigt markieren', exact: true}).focus();
    required[focusRow] = 1;
    await visibility('visible');
    // The refresh must actually take the direct completion away; an idle page that skipped it would keep focus anyway.
    const removed = await row(focusRow).getByRole('button', {name: title(focusRow) + ' als erledigt markieren', exact: true}).waitFor({state: 'detached', timeout: 10000}).then(() => true, () => false);
    must(removed, 'The quiet refresh takes the focused task\'s direct completion away');
    await ready();
    const focusedTask = await page.evaluate(() => document.activeElement?.closest('#today-tasks li')?.textContent || document.activeElement?.tagName || '');
    must(focusedTask.includes(title(focusRow)), 'A quiet refresh that removes the focused direct completion keeps focus on that task: ' + focusedTask);
    required[focusRow] = 0;
    await page.waitForTimeout(Math.max(0, 600 - (Date.now() - otherAt)));
    await undoClick(otherRow);
    await page.locator('#today-refresh').click();
    await ready();
    // Found by review: focus on a task row without a direct completion ("Abarbeiten") follows that task too. When the task
    // was completed elsewhere, a quiet refresh moves focus to an open task link, not to its link in the closed done list.
    const doneHeld = open[0], linkRow = open[1];
    required[linkRow] = 1;
    await page.locator('#today-refresh').click();
    await ready();
    const linkOnly = page.locator('#today-tasks li[data-task-id="' + linkRow + '"]');
    must(await linkOnly.locator('.today-task-verb').count() === 1 && await linkOnly.getByRole('button').count() === 0, 'The task row offers no direct completion');
    await hold(doneHeld);
    const doneHeldAt = Date.now();
    await linkOnly.locator('a').focus();
    open = open.filter(id => id !== linkRow);
    done = [...done, linkRow];
    await visibility('visible');
    await linkOnly.waitFor({state: 'detached', timeout: 10000});
    await ready();
    const linkFocus = await page.evaluate(() => { const el = document.activeElement; return {open: Boolean(el?.closest('#today-tasks')), tag: el?.tagName || '', done: Boolean(el?.closest('#today-completed'))}; });
    must(linkFocus.open && linkFocus.tag === 'A', 'A quiet refresh after the focused link-only task was completed elsewhere moves focus to an open task link: ' + JSON.stringify(linkFocus));
    required[linkRow] = 0;
    await page.waitForTimeout(Math.max(0, 600 - (Date.now() - doneHeldAt)));
    await undoClick(doneHeld);
    await page.locator('#today-refresh').click();
    await ready();
    // Found by review: another account signed in on this device since the page loaded. The refresh shows none of the
    // previous account's held completions and sends none (the reload hides Today, which would send waiting ones); the
    // page reloads for the current account.
    const accountHeld = open[0], sentBeforeAccount = sends.length;
    await hold(accountHeld);
    breakLoad = 'account';
    const reloaded = page.waitForEvent('load', {timeout: 15000});
    await page.locator('#today-refresh').click();
    await reloaded;
    await ready();
    must(sends.length === sentBeforeAccount, 'A held completion of the previous account is not sent after another account signed in: ' + JSON.stringify(sends.slice(sentBeforeAccount)));
    must(await undo(accountHeld).count() === 0, 'After the reload no completion of the previous account is held');
  } finally {
    await page.unroute('**/api/v1/core/today', shape);
    await page.unroute('**/api/v1/chores/occurrences/*', occurrence);
  }
}

const sections = {
  'shopping-undo': checkShoppingUndo,
  'shopping-recognition': checkShoppingRecognition,
  'shopping-header': checkShoppingHeader,
  'shopping-layout': checkShoppingLayout,
  'shopping-conflict': checkShoppingConflict,
  'shopping-conflict-owner': checkShoppingConflictOwner,
  'shopping-export': checkShoppingExport,
  'shopping-timeout': checkShoppingTimeout,
  'shopping-double-tap': checkShoppingDoubleTap,
  'shopping-stale-row': checkShoppingStaleRow,
  'shopping-write-order': checkShoppingWriteOrder,
  'shopping-reconcile': checkShoppingReconcile,
  'fuel-counter-follows': checkFuelCounterFollows,
  'today-unsent-beyond': checkTodayUnsentBeyond,
  'fuel-capture': checkFuelCapture,
  'fuel-suggestions': checkFuelSuggestions,
  'fuel-instant-zone': checkFuelInstantZone,
  'fuel-recovered-capture': checkFuelRecoveredCapture,
  'chores-series': checkChoresSeries,
  'expense-single': checkExpenseSingle,
  'today-layout': checkTodayLayout,
  'quiet-loads': checkQuietLoads,
  'zone-copy': checkZoneCopy,
};

(async () => {
  const wanted = (process.env.HOUSEHOLD_WERKBANK_FLOWS || Object.keys(sections).join(',')).split(',').map(name => name.trim()).filter(Boolean);
  if (!wanted.length) throw Error('HOUSEHOLD_WERKBANK_FLOWS names no section');
  for (const name of wanted) if (!Object.hasOwn(sections, name)) throw Error('Unknown Werkbank flow section: ' + name);
  await fsp.mkdir(output, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.CHROME_PATH || (process.platform === 'win32' ? 'C:/Program Files/Google/Chrome/Application/chrome.exe' : undefined)});
  try {
    const shared = handoff && fs.existsSync(handoff);
    const context = await browser.newContext({viewport: desktop, colorScheme: 'light', serviceWorkers: 'block', ...(shared ? {storageState: handoff} : {})});
    await context.route('**/*', route => {
      const url = new URL(route.request().url());
      if (url.origin !== target.origin) { report.externalRequests.push(url.href); return route.abort(); }
      return route.continue();
    });
    const page = await context.newPage();
    page.on('pageerror', error => report.errors.push(String(error)));
    if (shared) {
      await page.goto(base + '/');
      must(new URL(page.url()).pathname !== '/login', 'Shared suite session authorized');
    } else {
      await page.goto(base + '/login');
      await page.locator('[name=username]').fill('bootstrap');
      await page.locator('[name=password]').fill(process.env.HOUSEHOLD_BROWSER_PASSWORD || 'Browser review only 1234');
      await Promise.all([page.waitForURL(url => url.pathname !== '/login'), page.getByRole('button', {name: /^Anmelden/}).click()]);
      must(new URL(page.url()).pathname !== '/change-password', 'Fixture password was already changed by the suite');
    }
    await enableModules(page);
    await setLocale(page, 'de');
    for (const name of wanted) {
      report.sections.push(name);
      await sections[name](page);
      page.removeAllListeners('request');
    }
    must(report.errors.length === 0, 'No page errors: ' + report.errors.join('; '));
    must(report.externalRequests.length === 0, 'No external requests');
    // Passed only once the handoff for the next check is saved too.
    if (handoff) await context.storageState({path: handoff});
    report.passed = true;
    console.log(`Werkbank flows check passed (${wanted.join(', ')}): ${report.checks.length} checks, ${report.accessibility.length} axe scans`);
  } catch (error) {
    report.failure = String(error);
    throw error;
  } finally {
    // The browser closes even when the report cannot be written, so a failed write cannot leave the run waiting.
    try { await fsp.writeFile(path.join(output, 'report.json'), JSON.stringify(report, null, 2)); } finally { await browser.close(); }
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
