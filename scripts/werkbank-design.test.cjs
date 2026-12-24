'use strict';
// Static guards for the Werkbank refinement of Warm Midnight (DESIGN.md). They
// read the shipped templates, styles and scripts; the browser check measures
// the rendered result.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const root = path.resolve(__dirname, '..');
const read = file => fs.readFileSync(path.join(root, file), 'utf8');
const list = (folder, extension) => fs.readdirSync(path.join(root, folder)).filter(name => name.endsWith(extension)).sort().map(name => folder + '/' + name);
const templates = list('internal/web/templates', '.html');
const scripts = list('internal/web/static', '.js').filter(file => !file.endsWith('/i18n-catalog.js'));

test('page headers carry no eyebrows or kickers', () => {
  const found = [];
  for (const file of templates) {
    for (const match of read(file).matchAll(/class="[^"]*\b(eyebrow|editorial-kicker|shell-kicker)\b[^"]*"/g)) found.push(file + ': ' + match[1]);
  }
  assert.deepEqual(found, []);
});

test('templates use outline icons instead of text glyphs', () => {
  const found = [];
  for (const file of templates) {
    const source = read(file);
    for (const match of source.matchAll(/[\u2190\u2197\u21bb\uff0b\u2713]|\u2192|\u00d7/g)) {
      const around = source.slice(Math.max(0, match.index - 2), match.index + 3);
      // Copy that describes a path or a change ("Vorrat → Abfall") or a
      // multiplication ("2 × 500 g") is text, not an icon substitute.
      if (/\S \u2192 \S/.test(around) || /\d \u00d7 \d/.test(around)) continue;
      found.push(file + ': ' + JSON.stringify(source.slice(Math.max(0, match.index - 40), match.index + 10)));
    }
  }
  assert.deepEqual(found, []);
});

test('scripts never render a lone glyph as an icon', () => {
  const found = [];
  for (const file of scripts) {
    const source = read(file);
    for (const match of source.matchAll(/(['"`])[\u2190\u2192\u2197\u21bb\uff0b\u2713\u00d7]\1/g)) found.push(file + ': ' + match[0]);
    // A trailing "→"/"↗" or leading "←" decorates a link label; " → " between
    // two values stays copy.
    for (const match of source.matchAll(/(['"`])(?:(?!\1)[^\\\n]|\\.)*[\u2192\u2197]\1|(['"`])\u2190(?:(?!\2)[^\\\n]|\\.)*\2/g)) found.push(file + ': ' + match[0].slice(-40));
  }
  assert.deepEqual(found, []);
});

test('the sprite provides every icon the refinement uses', () => {
  const sprite = read('internal/web/static/icons.svg');
  for (const name of ['chevron-right', 'arrow-left', 'refresh', 'plus', 'x', 'check', 'undo', 'external-link']) {
    assert.match(sprite, new RegExp('<symbol id="' + name + '" viewBox="0 0 24 24">'), name);
  }
  assert.match(read('internal/web/templates/page.html'), /<meta name="household-icons" content="\{\{index \.Asset "icons\.svg"\}\}">/);
});

test('consumer page titles use the fixed Werkbank sizes', () => {
  const css = read('internal/web/static/app.css');
  assert.match(css, /--text-page:2\.5rem; --text-page-phone:2rem;/);
  assert.match(css, /body:not\(\[data-admin=true\]\) main:not\(\.public\) h1\{font-family:var\(--font-display\);font-size:var\(--text-page\);[^}]*line-height:1\.1;/);
  assert.match(css, /@media\(max-width:760px\)\{body:not\(\[data-admin=true\]\) main:not\(\.public\) h1\{font-size:var\(--text-page-phone\)\}\}/);
  assert.doesNotMatch(css, /clamp\(36px,4\.8vw,75px\)|clamp\(42px,4\.5vw,78px\)/);
  assert.match(read('internal/web/static/today.css'), /\.today-welcome h1\{font-size:var\(--text-page-phone\);line-height:1\.1\}/);
});

test('the sidebar sprig only fills the space between navigation and account box', () => {
  const css = read('internal/web/static/app.css');
  const rule = css.match(/\.sidebar-sprig\{[^}]*\}/)?.[0] || '';
  assert.doesNotMatch(rule, /position:absolute/);
  assert.match(rule, /flex:1 1 0/);
  assert.match(rule, /min-height:0/);
  assert.match(css, /\.sidebar>nav\{order:1\}/);
  assert.match(css, /\.sidebar-bottom\{order:3\}/);
});

test('fuel and meters render their capture task as the primary action', () => {
  const css = read('internal/web/static/workspace-navigation.css');
  assert.match(css, /\.workspace-actions a:is\(\[data-pane="capture"\],\[data-energy-pane="capture"\]\) \{ background:var\(--accent\); border-color:var\(--accent\); color:var\(--on-accent\); \}/);
  assert.match(read('internal/web/static/fuel-module.css'), /a\[aria-current=page\]:not\(\[data-pane=capture\]\)/);
});

test('binding questions use the shared confirmation dialog, never native confirm()', () => {
  const found = [];
  for (const file of scripts) {
    const source = read(file);
    if (/(?:window|globalThis|self)\.confirm\(/.test(source)) found.push(file + ': global confirm()');
    // cooking.js names its own styled dialog helper confirm(); everything else must not call the browser's.
    if (!/function confirm\(/.test(source) && /(?<![\w.$])confirm\(/.test(source)) found.push(file + ': confirm()');
  }
  assert.deepEqual(found, []);
  const app = read('internal/web/static/app.js');
  assert.match(app, /window\.HouseholdConfirm = \(\(\) => \{/);
  assert.match(app, /dismiss\.focus\(\);/, 'the safe answer has the initial focus');
  assert.match(app, /window\.HouseholdConfirm\(\{title:name\?_householdText_app_js\('„%s“ löschen\?',name\)/, 'record deletion names the record');
  assert.match(read('internal/web/templates/module.html'), /data-delete="[^"]*" data-name="\{\{text \(index \.Record \.Entity\.Primary\)\}\}"/);
});

test('only the shared policy closes dialogs on a backdrop press', () => {
  for (const file of scripts.filter(name => !name.endsWith('/app.js'))) assert.doesNotMatch(read(file), /clientX/, file);
  assert.match(read('internal/web/static/app.js'), /hasAttribute\('data-light-dismiss'\)/);
  const light = templates.flatMap(file => [...read(file).matchAll(/<dialog id="([^"]+)"[^>]*\bdata-light-dismiss\b/g)].map(match => match[1])).sort();
  assert.deepEqual(light, ['appearance-dialog', 'more-dialog']);
});

test('create dialogs name the action and user creation is confirmed', () => {
  assert.match(read('internal/web/templates/module.html'), /<h2 id="create-dialog-title">\{\{t "Neuer Eintrag: %s" \.Entity\.Title\}\}<\/h2>/);
  assert.match(read('internal/web/templates/users.html'), /<p id="users-status" class="notice" role="status" tabindex="-1" hidden><\/p>/);
  const users = read('internal/web/static/security-users.js');
  assert.match(users, /household:security-saved/);
  assert.match(users, /'Benutzer „%s“ wurde angelegt\.'/);
  assert.match(users, /sessionStorage\.removeItem\(flashKey\)/, 'the name is kept for one reload only');
});

test('standalone text links carry the 44px text-action target', () => {
  // Links that stand alone (in an action row, or opening a management page in a new tab) are
  // touch targets, not inline prose links (F-N19).
  const bare = [];
  for (const file of templates) {
    const source = read(file);
    for (const row of source.matchAll(/<(div|p|footer)[^>]*class="[^"]*\bactions\b[^"]*"[^>]*>([\s\S]*?)<\/\1>/g)) {
      for (const link of row[2].matchAll(/<a(?![^>]*\bclass=)[^>]*>/g)) bare.push(file + ': ' + link[0]);
    }
    for (const link of source.matchAll(/<a(?![^>]*\bclass=)[^>]*target="_blank"[^>]*>/g)) bare.push(file + ': ' + link[0]);
  }
  assert.deepEqual(bare, []);
});

test('links, buttons and summaries keep 44px minimum targets in CSS', () => {
  // Small form inputs (checkboxes, radios) sit inside larger labels; everything a finger aims at
  // directly keeps the 44px minimum from DESIGN.md.
  const small = [];
  for (const file of fs.readdirSync(path.join(root, 'internal/web/static')).filter(name => name.endsWith('.css'))) {
    for (const rule of read('internal/web/static/' + file).matchAll(/([^{}]+)\{([^}]*)\}/g)) {
      const height = /min-height:\s*(\d+)px/.exec(rule[2]);
      if (!height || Number(height[1]) >= 44) continue;
      if (/(^|[\s,>+~(])(a|button|summary)(?=$|[\s,.:#[>+~)])|\.button\b|\.text-action\b|\.back-link\b/.test(rule[1])) small.push(file + ': ' + rule[1].trim() + ' ' + height[0]);
    }
  }
  assert.deepEqual(small, []);
  assert.doesNotMatch(read('internal/web/static/today.css'), /\.today-list a\{min-height:39px\}/);
});
