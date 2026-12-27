'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const web = path.join(__dirname, '../internal/web');
const read = name => fs.readFileSync(path.join(web, name), 'utf8');
const source = read('static/brand-mark.js');
const marks = ['nested', 'cat', 'leaf', 'pair'];
const tabIcon = mark => mark === 'leaf' ? 'icon.svg' : `icon-${mark}.svg`;

// One browser, what it stores and its open tabs. load() opens a page and returns what it shows
// at that moment. With `starts`, a worker becomes active while a page is open.
function browser({workers = true, starts = true, blocked = false} = {}) {
  const values = new Map(), tabs = [];
  const storage = tab => ({
    getItem: name => values.get(name) ?? null,
    setItem(name, value) {
      values.set(name, String(value));
      // Every other open tab hears about a change, the tab that made it does not.
      for (const other of tabs) if (other !== tab) other.events.storage?.({key: name});
    }
  });
  const self = {
    starts, tabs,
    localStorage: storage(),
    signOut() {values.clear();},
    load({controlled = false, reload = false, random = 0} = {}) {
      const root = {dataset: {}}, icon = {href: 'icon.svg', dataset: Object.fromEntries(marks.map(mark => [mark, tabIcon(mark)]))};
      const tab = {events: {}, shows: () => ({mark: root.dataset.brandMark, icon: icon.href})};
      const window = {addEventListener(name, listener) {tab.events[name] = listener;}};
      Object.defineProperty(window, 'localStorage', {get() {
        if (blocked) throw Error('Blocked');
        return storage(tab);
      }});
      const ready = {then(started) {if (self.starts) started();}};
      tabs.push(tab);
      vm.runInNewContext(source, {
        window,
        navigator: workers ? {serviceWorker: {controller: controlled ? {} : null, ready}} : {},
        performance: {getEntriesByType(kind) {assert.equal(kind, 'navigation'); return [{type: reload ? 'reload' : 'navigate'}];}},
        document: {documentElement: root, querySelector(selector) {assert.equal(selector, 'link[rel="icon"]'); return icon;}},
        Math: Object.create(Math, {random: {value: () => random}})
      });
      return tab.shows();
    }
  };
  return self;
}

test('every mark can come up on a first visit and the tab icon follows it', () => {
  marks.forEach((mark, index) => {
    assert.deepEqual(browser().load({random: index / marks.length}), {mark, icon: tabIcon(mark)});
  });
});

test('reloads, page changes and new tabs keep the mark under a service worker', () => {
  const b = browser(), first = b.load({random: .3});
  for (const reload of [true, false, true]) assert.deepEqual(b.load({controlled: true, reload, random: .99}), first);
});

test('a hard reload picks any of the other three marks, never the same one', () => {
  for (const last of marks) {
    const next = [0, .4, .99].map(random => {
      const b = browser();
      b.localStorage.setItem('household-brand-mark', last);
      assert.equal(b.load({controlled: true}).mark, last);
      const {mark} = b.load({reload: true, random});
      assert.equal(b.load({controlled: true, random: .99}).mark, mark);
      assert.notEqual(b.load({reload: true, random}).mark, mark);
      assert.notEqual(b.load({reload: true, random}).mark, b.load({reload: true, random}).mark);
      return mark;
    });
    assert.deepEqual(next, marks.filter(mark => mark !== last));
  }
});

test('a hard reload counts as soon as the worker has started', () => {
  const b = browser();
  for (const visit of ['first visit', 'after signing out']) {
    const first = b.load({random: .3});
    assert.notEqual(b.load({reload: true}).mark, first.mark, visit);
    b.signOut();
  }
});

test('a dropped worker changes the mark at most once', () => {
  // Without a controller, only a reload can look like a hard reload.
  for (const [reloads, changes] of [[[false, false, true, true], 0], [[true, true, true, false, true], 1]]) {
    const b = browser(), seen = [b.load({random: .3}).mark, b.load({controlled: true}).mark];
    // The browser drops the worker and blocks a new one.
    b.starts = false;
    for (const reload of reloads) seen.push(b.load({reload, random: .99}).mark);
    assert.equal(seen.filter((mark, index) => index && mark !== seen[index - 1]).length, changes, seen.join());
    // Once a worker is back, a hard reload counts again.
    b.starts = true;
    const {mark} = b.load();
    assert.equal(mark, seen.at(-1));
    assert.notEqual(b.load({reload: true}).mark, mark);
  }
});

test('without a service worker every tab, page change and reload keeps the mark', () => {
  for (const b of [browser({starts: false}), browser({workers: false})]) {
    const first = b.load({random: .6});
    for (const reload of [false, true, true, false]) assert.deepEqual(b.load({reload, random: .1}), first);
  }
});

test('open tabs follow a new mark and its tab icon', () => {
  for (const next of marks) {
    const b = browser(), last = marks.find(mark => mark !== next);
    b.localStorage.setItem('household-brand-mark', last);
    for (let tab = 0; tab < 2; tab++) assert.equal(b.load({controlled: true}).mark, last);
    const random = marks.filter(mark => mark !== last).indexOf(next) / 3;
    assert.deepEqual(b.load({reload: true, random}), {mark: next, icon: tabIcon(next)});
    for (const tab of b.tabs) assert.deepEqual(tab.shows(), {mark: next, icon: tabIcon(next)});
  }
});

test('a page from the back/forward cache catches up when it returns', () => {
  const b = browser(), first = b.load({random: .3}), [cached] = b.tabs, {pageshow} = cached.events;
  // A cached page hears nothing until it is shown again.
  cached.events = {};
  const next = b.load({reload: true});
  assert.notEqual(next.mark, first.mark);
  pageshow({persisted: false});
  assert.deepEqual(cached.shows(), first);
  pageshow({persisted: true});
  assert.deepEqual(cached.shows(), next);
});

test('open tabs ignore other settings, unknown marks and a cleared storage', () => {
  const b = browser(), first = b.load({random: .3}), [tab] = b.tabs;
  b.localStorage.setItem('household-brand-mark', 'staffel');
  assert.deepEqual(tab.shows(), first);
  b.signOut();
  tab.events.storage({key: 'household-brand-mark'});
  tab.events.storage({key: null});
  assert.deepEqual(tab.shows(), first);
  // Signing in or out elsewhere picks again, and this tab follows.
  assert.deepEqual(b.load({random: .9}), tab.shows());
  assert.notEqual(tab.shows().mark, first.mark);
});

test('an unknown stored mark is replaced', () => {
  for (const stored of ['', 'staffel', 'constructor', '<script>']) {
    const b = browser();
    b.localStorage.setItem('household-brand-mark', stored);
    const {mark} = b.load({controlled: true, random: .4});
    assert.ok(marks.includes(mark));
    assert.equal(b.localStorage.getItem('household-brand-mark'), mark);
  }
});

test('blocked storage keeps the default instead of changing on every page', () => {
  assert.deepEqual(browser({blocked: true}).load({random: .9}), {mark: undefined, icon: tabIcon('leaf')});
});

// Everything that draws the logo. Modules load stylesheets of their own, so all of them count.
function logoFiles() {
  const styles = fs.readdirSync(path.join(web, 'static')).filter(name => name.endsWith('.css'));
  return {
    page: read('templates/page.html'), sprite: read('static/icons.svg'), css: styles.map(name => read(`static/${name}`)).join('\n'),
    ...Object.fromEntries(marks.map(mark => [mark, read(`static/${tabIcon(mark)}`)]))
  };
}

// The files offer the same four marks, without another drawing, tab icon or rule for them.
function checkLogoFiles({page, sprite, css, ...icons}) {
  const listed = ['leaf', 'nested', 'cat', 'pair'], asset = name => `{{index .Asset "${name}"}}`;
  const once = (text, part) => assert.equal(text.split(part).length, 2, part);
  const uses = listed.map(mark => {
    const id = mark === 'leaf' ? 'house-mark' : `house-mark-${mark}`;
    const [house, accent] = [...icons[mark].matchAll(/ d="([^"]+)"/g)].map(match => match[1]);
    assert.equal(icons[mark].trim(), `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100" role="img"><title>Household</title><rect width="100" height="100" fill="#2b192d"/><g transform="translate(6.25 6.25) scale(0.875)"><path fill="#fff0fa" d="${house}"/><path fill="#ffa1d5" d="${accent}"/></g></svg>`, mark);
    once(sprite, `id="${id}"`);
    once(sprite, `<symbol id="${id}" viewBox="0 0 100 100"><path fill="currentColor" d="${house}"/><path fill="var(--brand-accent, var(--accent, #ffa1d5))" d="${accent}"/></symbol>`);
    return `<use data-mark="${mark}" href="{{icon .Asset "${id}"}}"/>`;
  });
  once(page, `{{define "logo"}}<svg class="logo" viewBox="0 0 100 100" aria-hidden="true">${uses.join('')}</svg>{{end}}`);
  // One tab icon link names the default and the icon of each mark.
  const link = `<link rel="icon" href="${asset('icon.svg')}" ${listed.map(mark => `data-${mark}="${asset(tabIcon(mark))}"`).join(' ')}>`;
  assert.deepEqual(page.match(/<link\b[^>]*\brel=["']?(?:[^"'>]*\s)?icon\b[^>]*>/g), [link]);
  // All drawings are hidden, then the picked mark shows or, without a pick, Leaf roof. No other rule names a drawing
  // or a mark or reaches into the logo. browser-brand-mark.cjs compares pictures to notice any other rule that matters.
  const rules = [...css.replace(/\/\*[\s\S]*?\*\//g, '').matchAll(/([^{}]*)\{([^{}]*)\}/g)]
    .map(([, selectors, body]) => [selectors.split(',').map(selector => selector.trim()).sort(), body])
    .filter(([selectors]) => selectors.some(selector => /\buse\b|data-(brand-)?mark|\.logo[\s>+~]/.test(selector)));
  assert.deepEqual(rules, [
    [['.logo use'], 'display:none'],
    [[':root:not([data-brand-mark]) .logo [data-mark="leaf"]', ...marks.map(mark => `[data-brand-mark="${mark}"] .logo [data-mark="${mark}"]`)].sort(), 'display:inline']
  ]);
  // A script without defer or async in the head runs before the first paint.
  const script = `<script nonce="{{.Nonce}}" src="${asset('brand-mark.js')}"></script>`;
  once(page, 'brand-mark.js');
  assert.ok(page.indexOf(script) > page.indexOf(link) && page.indexOf(script) < page.indexOf('</head>'));
}

test('template, sprite, stylesheets and tab icons offer the same marks', () => checkLogoFiles(logoFiles()));

test('a second drawing, icon or rule for the logo is noticed', () => {
  const files = logoFiles(), shape = '<path d="M0 0H9V9Z"/>', logo = '<svg class="logo" viewBox="0 0 100 100" aria-hidden="true">';
  const additions = [
    ['page', logo, shape], ['page', logo, '<use href="{{icon .Asset "house-mark"}}"/>'], ['page', '<head>', '<link rel="shortcut icon" href="/icon.svg">'],
    ['sprite', '<symbol id="house-mark-cat" viewBox="0 0 100 100">', shape], ['cat', '</title>', shape], ['pair', '<path fill="#fff0fa"', ' fill-opacity="0"'],
    ['css', '', '.logo > use{display:inline!important}'], ['css', '', '.logo>*{display:inline}'], ['css', '', '.brand svg use{display:inline}'],
    ['css', '', '[data-mark]{display:inline}'], ['css', '', '@media print{.logo use{display:inline}}']
  ];
  for (const [file, after, extra] of additions) {
    assert.throws(() => checkLogoFiles({...files, [file]: files[file].replace(after, after + extra)}), assert.AssertionError, extra);
  }
});
