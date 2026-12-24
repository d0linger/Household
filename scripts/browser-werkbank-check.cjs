'use strict';
// Rendered checks for the Werkbank refinement of Warm Midnight (DESIGN.md).
// Runs only against the disposable review fixture on loopback port 8101 and
// creates its own synthetic records; it never resets or reads other data.
const fs = require('node:fs');
const fsp = require('node:fs/promises');
const path = require('node:path');
const {chromium} = require('playwright');
const AxeBuilder = require('@axe-core/playwright').default;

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
    const response = await fetch('/api/v1/m/shopping/stores', {method: 'POST', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID()}, body: JSON.stringify({generation: boot.states.shopping.generation, data: {name: 'Werkbank Markt ' + Date.now()}})});
    if (!response.ok) throw Error('Unable to create synthetic store: ' + response.status);
    return {store: (await response.json()).id};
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
  const pages = [['today', '/'], ['shopping', '/m/shopping/lists'], ['search', '/search?q=Werkbank'], ['fuel', '/m/fuel/workspace/overview'], ['meters', '/m/meters/workspace/overview'], ['store', '/m/shopping/stores/' + fixture.store], ['settings-modules', '/settings/modules']];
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
        const small = [...document.querySelectorAll('main a.text-action, main a.back-link, main .workspace-object-context a, main .workspace-actions a, main .workspace-context a, #today-refresh, .today-shortcuts a')]
          .filter(visible).map(node => ({text: node.textContent.trim().slice(0, 40), height: node.getBoundingClientRect().height, width: node.getBoundingClientRect().width}))
          .filter(row => row.height < 43.5 || row.width < 24);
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

(async () => {
  await fsp.mkdir(output, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.CHROME_PATH || (process.platform === 'win32' ? 'C:/Program Files/Google/Chrome/Application/chrome.exe' : undefined)});
  try {
    const shared = handoff && fs.existsSync(handoff);
    const context = await browser.newContext({viewport: viewports.desktop, colorScheme: 'light', serviceWorkers: 'block', ...(shared ? {storageState: handoff} : {})});
    await context.route('**/*', route => {
      const url = new URL(route.request().url());
      if (url.origin !== target.origin) { report.externalRequests.push(url.href); return route.abort(); }
      return route.continue();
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
    must(report.errors.length === 0, 'No page errors: ' + report.errors.join('; '));
    must(report.externalRequests.length === 0, 'No external requests');
    report.passed = true;
    if (handoff) await context.storageState({path: handoff});
    console.log(`Werkbank browser check passed: ${report.checks.length} checks, ${report.accessibility.length} axe scans`);
  } catch (error) {
    report.failure = String(error);
    throw error;
  } finally {
    await fsp.writeFile(path.join(output, 'report.json'), JSON.stringify(report, null, 2));
    await browser.close();
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
