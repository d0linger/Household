'use strict';
// Rendered checks for the Werkbank module flows (DESIGN.md, Phase B of the
// Werkbank refinement). Runs only against the disposable review fixture on
// loopback port 8101 and creates its own synthetic records. Every section can
// run alone: HOUSEHOLD_WERKBANK_FLOWS=shopping-undo,shopping-conflict runs
// those two; without it every section runs, as in the browser suite.
const fs = require('node:fs');
const fsp = require('node:fs/promises');
const path = require('node:path');
const {chromium} = require('playwright');
const AxeBuilder = require('@axe-core/playwright').default;

const base = process.env.HOUSEHOLD_BROWSER_URL || 'http://localhost:8101';
const target = new URL(base);
if (!['localhost', '127.0.0.1'].includes(target.hostname) || target.port !== '8101' || target.pathname !== '/') throw Error('Requires the isolated review server on port 8101');
const output = path.resolve('outputs/werkbank-flows-review');
const handoff = process.env.HOUSEHOLD_BROWSER_HANDOFF;
const report = {checks: [], screenshots: [], accessibility: [], errors: [], externalRequests: [], sections: [], passed: false};
const must = (condition, message) => { if (!condition) throw Error(message); report.checks.push(message); };
const desktop = {width: 1440, height: 900}, phone = {width: 390, height: 844};

async function axe(page, name) {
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
  return {check, row, pressed, open};
}

// Item 8: a checked row stays in place for about 10 s with its own "Rückgängig".
async function checkShoppingUndo(page) {
  const suffix = Date.now().toString(36);
  const names = ['Brot', 'Milch', 'Butter'].map(name => name + ' ' + suffix);
  const fixture = await shoppingList(page, 'Werkbank Rückgängig ' + suffix, names.map(name => ({name, group_name: 'Frisch'})));
  const {check, row, pressed, open} = shoppingPage(page, fixture);
  const writes = [];
  page.on('request', request => { if (request.method() === 'POST' && request.url().includes('/actions/check')) writes.push({id: new URL(request.url()).pathname.split('/')[6], body: JSON.parse(request.postData() || '{}')}); });
  await open();
  const [brot, milch, butter] = names;
  await check(brot).focus();
  await page.keyboard.press('Enter');
  await pressed(brot, 'true');
  const undo = name => row(name).getByRole('button', {name: name + ': Abhaken rückgängig machen', exact: true});
  await undo(brot).waitFor();
  must(await row(brot).evaluate(el => !el.closest('.shopping-completed') && el.classList.contains('is-recent')), 'A checked row stays in its group instead of jumping to the completed list');
  must((await undo(brot).innerText()).trim() === 'Rückgängig' && (await undo(brot).boundingBox()).height >= 44, 'The row offers its own 44px "Rückgängig" named after the item');
  must(await check(brot).evaluate(el => el === document.activeElement), 'Focus stays on the checked item');
  must(await page.locator('#shopping-message button').count() === 0 && (await page.locator('#shopping-message').textContent()).startsWith('Artikel erledigt.'), 'The status only announces; undo is no longer a detached message button');
  await axe(page, 'shopping row held in place, desktop de');
  await shot(page, 'shopping-undo-held-desktop-de');
  await undo(brot).click();
  await pressed(brot, 'false');
  must(await undo(brot).count() === 0 && writes.filter(write => write.id === fixture.items[brot]).map(write => write.body.data.checked).join() === 'true,false', 'Undo sends the reverse check action once and the row is open again');
  await page.waitForFunction(() => document.querySelector('#shopping-message')?.textContent.startsWith('Artikel wieder geöffnet.'));
  must(true, 'Undo is announced');
  await check(milch).click();
  await pressed(milch, 'true');
  await undo(milch).focus();
  await page.waitForFunction(id => document.querySelector('[data-shopping-item="' + id + '"]')?.closest('.shopping-completed'), fixture.items[milch], {timeout: 14000});
  must(await undo(milch).count() === 0, 'After about 10 s the row moves to the completed list without its undo');
  must(await page.evaluate(() => Boolean(document.activeElement?.dataset.shoppingCheck)), 'Focus on an expired undo moves to an item, never to the page');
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
  const {check, pressed, open} = shoppingPage(page, fixture);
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
  await page.getByRole('button', {name: 'Geprüft als erledigt markieren', exact: true}).click();
  await pressed(apple, 'true');
  must(await panel.isHidden(), 'A reviewed confirmation writes against the current version');
  await page.setViewportSize(phone);
  await setLocale(page, 'en');
  await open();
  await check(apple).click();
  await pressed(apple, 'false');
  await page.waitForFunction(() => !document.querySelector('#shopping-refresh').disabled);
  await change({note: 'Phone'});
  await check(apple).click();
  await panel.locator('table').waitFor();
  must((await panel.locator('thead').innerText()).includes('Your version') && (await panel.locator('thead').innerText()).includes('Current version') && await noOverflow(page), 'English phone comparison without overflow');
  await axe(page, 'shopping conflict comparison, phone en');
  await setLocale(page, 'de');
  await page.setViewportSize(desktop);
}

// Item 8 / F-N25: export sits below the list, only when there is something to export.
async function checkShoppingExport(page) {
  await shoppingList(page, 'Werkbank Export ' + Date.now().toString(36), []);
  await page.goto(base + '/m/shopping/lists');
  must(await page.locator('.list-toolbar a[href$="export.csv"]').count() === 0, 'The search toolbar carries no export');
  const link = page.locator('.list-export a[href="/api/v1/m/shopping/lists/export.csv"]');
  must(await link.count() === 1 && (await link.innerText()).trim() === 'CSV exportieren' && (await link.boundingBox()).height >= 44, 'Export is a 44px text action below the list');
  must(await link.evaluate(el => el.getBoundingClientRect().top >= document.querySelector('.record-list').getBoundingClientRect().bottom), 'Export follows the list');
  await axe(page, 'shopping lists with export, desktop de');
  await page.goto(base + '/m/shopping/lists?q=' + encodeURIComponent('kein treffer ' + Date.now()));
  must(await page.locator('.list-export').count() === 0, 'An empty result offers no export');
}

const sections = {
  'shopping-undo': checkShoppingUndo,
  'shopping-recognition': checkShoppingRecognition,
  'shopping-header': checkShoppingHeader,
  'shopping-layout': checkShoppingLayout,
  'shopping-conflict': checkShoppingConflict,
  'shopping-export': checkShoppingExport,
};

(async () => {
  const wanted = (process.env.HOUSEHOLD_WERKBANK_FLOWS || Object.keys(sections).join(',')).split(',').map(name => name.trim()).filter(Boolean);
  for (const name of wanted) if (!sections[name]) throw Error('Unknown Werkbank flow section: ' + name);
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
    report.passed = true;
    if (handoff) await context.storageState({path: handoff});
    console.log(`Werkbank flows check passed (${wanted.join(', ')}): ${report.checks.length} checks, ${report.accessibility.length} axe scans`);
  } catch (error) {
    report.failure = String(error);
    throw error;
  } finally {
    await fsp.writeFile(path.join(output, 'report.json'), JSON.stringify(report, null, 2));
    await browser.close();
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
