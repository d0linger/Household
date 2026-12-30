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

test('the backdrop leaves a light dialog open while its form is unsaved or saving', () => {
  const source = read('internal/web/static/app.js'), start = source.indexOf('// Backdrop policy (DESIGN.md)'), end = source.indexOf('})();', start);
  assert.ok(start >= 0 && end > start, 'the backdrop policy is one block in app.js');
  const listeners = {};
  class HTMLDialogElement {}
  const simple = (part, attributes) => { const match = part.trim().match(/^\[([\w-]+)(?:="([^"]*)")?\]$/); assert.ok(match, 'simple attribute selector: ' + part); return match[1] in attributes && (match[2] === undefined || attributes[match[1]] === match[2]); };
  const dialog = ({busy = false, inside = []} = {}) => Object.assign(Object.create(HTMLDialogElement.prototype), {
    open: true,
    hasAttribute: name => name === 'data-light-dismiss',
    getAttribute: name => (name === 'aria-busy' && busy ? 'true' : null),
    getBoundingClientRect: () => ({left: 100, right: 500, top: 100, bottom: 400}),
    querySelector: selector => inside.find(attributes => selector.split(',').some(part => simple(part, attributes))) || null,
    close() { this.open = false; }
  });
  const context = {HTMLDialogElement, document: {addEventListener: (type, callback) => { listeners[type] = callback; }}};
  require('node:vm').createContext(context);
  require('node:vm').runInContext(source.slice(start, end + 5), context);
  const press = (target, x = 10, y = 10) => { listeners.pointerdown({target, clientX: x, clientY: y}); listeners.click({target, clientX: x, clientY: y}); return target.open; };
  assert.equal(press(dialog()), false, 'a backdrop press closes a light dialog with nothing unsaved');
  assert.equal(press(dialog(), 200, 200), true, 'a press inside the box keeps it open');
  assert.equal(press(dialog({busy: true})), true, 'a busy dialog stays open');
  assert.equal(press(dialog({inside: [{'aria-busy': 'true'}]})), true, 'a dialog whose form is saving stays open');
  assert.equal(press(dialog({inside: [{'data-unsaved': ''}]})), true, 'a dialog holding an unsaved choice stays open');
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
  // A rule body holds no brace, so the first rule inside an at-rule block is read as that rule, not as the block.
  const smallTargets = (file, css) => {
    const found = [];
    for (const rule of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
      const height = /min-height:\s*(\d+)px/.exec(rule[2]);
      if (!height || Number(height[1]) >= 44) continue;
      if (/(^|[\s,>+~(])(a|button|summary)(?=$|[\s,.:#[>+~)])|\.button\b|\.text-action\b|\.back-link\b/.test(rule[1])) found.push(file + ': ' + rule[1].trim() + ' ' + height[0]);
    }
    return found;
  };
  assert.deepEqual(smallTargets('sample.css', '@media(max-width:760px){button{min-height:30px}.x{color:red}}'), ['sample.css: button min-height:30px'], 'The guard reads the first rule of an at-rule block');
  const small = [];
  for (const file of fs.readdirSync(path.join(root, 'internal/web/static')).filter(name => name.endsWith('.css'))) small.push(...smallTargets(file, read('internal/web/static/' + file)));
  assert.deepEqual(small, []);
  assert.doesNotMatch(read('internal/web/static/today.css'), /\.today-list a\{min-height:39px\}/);
  // Short labels such as "Stock" stay 44px wide too.
  assert.match(read('internal/web/static/app.css'), /\.back-link,\.text-action \{min-height:44px;min-width:44px;/);
  assert.match(read('internal/web/static/workspace-navigation.css'), /\.workspace-context a,\.workspace-actions a \{ min-height:44px; min-width:44px;/);
});

// Item 3: one pending-state pattern (F-N04).
function pendingHelper() {
  const source = read('internal/web/static/app.js');
  const start = source.indexOf('window.HouseholdPending = {');
  assert.ok(start >= 0, 'app.js defines the shared pending helper');
  const end = source.indexOf('\n};', start);
  class HTMLElement {
    constructor() { this.attributes = new Map(); }
    setAttribute(name, value) { this.attributes.set(name, String(value)); }
    removeAttribute(name) { this.attributes.delete(name); }
  }
  const context = {window: {}, HTMLElement, _householdText_app_js: text => text};
  require('node:vm').createContext(context);
  require('node:vm').runInContext(source.slice(start, end + 3), context);
  return {pending: context.window.HouseholdPending, HTMLElement};
}

test('one pending helper names every write state and classifies failures', () => {
  const {pending, HTMLElement} = pendingHelper();
  assert.equal(pending.label('saving'), 'Wird gespeichert …');
  assert.equal(pending.label('unclear'), 'Nicht bestätigt. Vielleicht schon gespeichert.');
  assert.equal(pending.label('failed'), 'Nicht gespeichert.');
  assert.equal(pending.retryLabel('unclear'), 'Erneut senden');
  assert.equal(pending.retryLabel('failed'), 'Erneut versuchen');
  for (const [status, outcome] of [[0, 'unclear'], [undefined, 'unclear'], [502, 'unclear'], [504, 'unclear'], [500, 'failed'], [503, 'failed'], [400, null], [403, null], [409, null], [422, null], [429, null]]) {
    assert.equal(pending.outcome({status}), outcome, 'HTTP status ' + status);
  }
  const control = new HTMLElement();
  pending.busy(control, true);
  assert.deepEqual([...control.attributes], [['aria-busy', 'true'], ['aria-disabled', 'true']]);
  pending.busy(control, false);
  assert.equal(control.attributes.size, 0);
  assert.doesNotThrow(() => pending.busy(null, true));
});

test('shopping saves each item on its own and resends an unresolved write unchanged', () => {
  const source = read('internal/web/static/shopping.js');
  const toggle = source.slice(source.indexOf('async function toggle('), source.indexOf('  if(form){'));
  assert.match(source, /const writes = new Map\(\)/, 'writes are held per item');
  assert.doesNotMatch(toggle, /querySelectorAll\('\[data-shopping-check\]'\)/, 'a write never locks every item');
  assert.doesNotMatch(toggle, /\bbusy=true|setAttribute\('aria-busy'/, 'a write takes no list-wide lock');
  assert.match(toggle, /mutate\(actionURL\(row\),\{checked:write\.checked\},write\.version,write\.key\)/, 'the held key, intent and version are sent');
  assert.match(toggle, /const reuse=held&&\(retry\|\|held\.checked===checked\)&&!\(panel&&held\.state==='failed'\);\s*const write=reuse\?held:/, 'a retry reuses the held write; only the reviewed apply replaces a rolled-back one');
  assert.match(source, /signal:abort\.signal/, 'a write without an answer times out');
  assert.match(source, /HouseholdPending\?\.busy\(check,true\)/, 'the pending check stays focusable and is marked busy');
});

test('pending controls are visibly busy and every keyed workspace write says so', () => {
  const css = read('internal/web/static/app.css');
  assert.match(css, /:is\(button,\.button\)\[aria-busy=true\] \{border-style:dashed;cursor:progress\}/);
  assert.match(css, /\.row-status \{[^}]*color:var\(--accent\)\}/);
  assert.match(css, /\.row-status\.error \{color:var\(--danger\)\}/);
  for (const file of ['chores-workspace.js', 'expense-editor.js']) assert.match(read('internal/web/static/' + file), /HouseholdPending\.label\('saving'\)/, file);
  for (const file of ['fuel-module.js', 'finance-workspace.js']) {
    const source = read('internal/web/static/' + file);
    assert.match(source, /async function pendingStep\(label,trigger,fn\)/, file);
    assert.match(source, /pendingStep\(globalThis\.HouseholdPending\?HouseholdPending\.label\('saving'\)/, file + ' marks its execution');
  }
});

test('signed in, the one appearance control lives in the account tray (F-N26)', () => {
  const nav = read('internal/web/templates/settings-nav.html');
  assert.equal([...nav.matchAll(/<form id="appearance-form"/g)].length, 1, 'one shared appearance form');
  const dialog = nav.slice(nav.indexOf('{{define "appearance-dialog"}}'));
  assert.equal([...dialog.slice(0, dialog.indexOf('{{end}}')).matchAll(/data-close/g)].length, 1, 'the public dialog closes only from its heading');
  assert.match(read('internal/web/templates/navigation-tray.html'), /<section class="tray-group tray-appearance"[^>]*><h3[^>]*>\{\{t "Darstellung"\}\}<\/h3>\{\{template "appearance-form" \.\}\}<\/section>/);
  const page = read('internal/web/templates/page.html');
  const tools = page.match(/<nav class="header-tools"[^\n]*<\/nav>/)[0];
  assert.doesNotMatch(tools, /appearance-control/, 'the signed-in header has no second appearance control');
  assert.match(page, /\{\{if or \(not \.User\.UserID\) \.User\.MustChange\}\}\{\{template "appearance-dialog" \.\}\}\{\{end\}\}/, 'the dialog renders only on public pages, including a required password change');
  const settings = read('internal/web/templates/settings.html');
  const preferences = settings.slice(settings.indexOf('<form id="preferences">'), settings.indexOf('</form>', settings.indexOf('<form id="preferences">')));
  assert.doesNotMatch(preferences, /name="theme"/);
  assert.match(preferences, /<button type="button" data-open="more-dialog"[^>]*>\{\{t "Darstellung ändern"\}\}<\/button>/);
  const app = read('internal/web/static/app.js');
  assert.match(app, /body:JSON\.stringify\(\{offline\}\)/, 'the device form saves only offline consent');
  assert.doesNotMatch(app, /HouseholdTheme/);
  assert.match(app, /if \(!dialog\.querySelector\('\[autofocus\]'\)\) \$\('input:not\(\[type=hidden\]\),select,textarea', dialog\)\?\.focus\(\);/, 'the tray keeps its declared initial focus');
  const shell = read('internal/web/static/settings-shell.js');
  assert.match(shell, /querySelectorAll\('\[data-open="appearance-dialog"\],\[data-open="more-dialog"\]'\)/, 'the form re-reads the theme whenever the tray or dialog opens');
  assert.doesNotMatch(shell, /#preferences/);
});

test('public pages share the DE/EN control, name password help and ask signed-out scans to sign in (F-N23)', () => {
  const control = read('internal/web/templates/settings-nav.html').match(/\{\{define "language-control"\}\}.*?\{\{end\}\}\{\{end\}\}/s)[0];
  const offline = control.slice(0, control.indexOf('{{else}}<form'));
  assert.match(offline, /<a href="\{\{\.ReturnTo\}\}\?lang=de" lang="de" aria-label="DE · Sprache auf Deutsch ändern" title="Deutsch">\{\{t "DE"\}\}<\/a>/);
  assert.match(offline, /<a href="\{\{\.ReturnTo\}\}\?lang=en" lang="en" aria-label="EN · Switch language to English" title="English">\{\{t "EN"\}\}<\/a>/);
  assert.match(read('internal/web/static/settings-shell.css'), /\.language-control :is\(button,a\),\.appearance-trigger\{[^}]*min-width:44px;min-height:44px/);
  assert.match(read('internal/web/templates/page.html'), /<p class="fine login-help">\{\{t "Passwort vergessen\? Wende dich an die Person, die Household für euren Haushalt betreibt\."\}\}<\/p>/);
  const scans = read('internal/web/static/pantry-scans.js');
  assert.match(scans, /catch\(errorValue\)\{if\(errorValue\?\.status===401\)signedOut\(\);else error\(errorValue\.message\);\}/);
  assert.match(scans, /link\.href='\/login'/);
});

test('search rows name their module and collection (F-N24)', () => {
  assert.match(read('internal/web/templates/page.html'), /<a class="record-row" href="\{\{\.url\}\}"><span>\{\{\.title\}\}<small>\{\{\.module\}\}\{\{with \.type\}\} · \{\{\.\}\}\{\{end\}\}<\/small><\/span><svg aria-hidden="true"><use href="\{\{icon \$\.Asset "chevron-right"\}\}"\/><\/svg><\/a>/);
  assert.match(read('internal/web/handlers.go'), /if entity, found := descriptor\.Entity\(kind\); found \{\s+row\["type"\] = i18n\.Text\(locale, entity\.Title\)/);
});

test('icons inside range and with blocks keep the page context', () => {
  // Inside {{range}} or {{with}} the dot is the item, so ".Asset" is empty and the icon points nowhere.
  const found = [];
  for (const file of templates) {
    const source = read(file), stack = [];
    for (const match of source.matchAll(/\{\{-?\s*(range|with|if|define|block|else|end)\b[^}]*\}\}|\{\{-?\s*icon\s+\.Asset\b/g)) {
      const keyword = match[1];
      if (['range', 'with', 'if', 'define', 'block'].includes(keyword)) stack.push(keyword);
      else if (keyword === 'end') stack.pop();
      else if (keyword === 'else') { if (['range', 'with'].includes(stack.at(-1))) stack[stack.length - 1] = 'else'; }
      else if (stack.some(kind => kind === 'range' || kind === 'with')) found.push(file + ':' + source.slice(0, match.index).split('\n').length);
    }
  }
  assert.deepEqual(found, []);
});

test('data surfaces repaint the empty state fill (F-N02)', () => {
  assert.match(read('internal/web/static/app.css'), /:is\(#finance-summary,#finance-chart,#fm-summary\)\{[^}]*--paper-material:var\(--data-ground\)/);
});

test('the Today shopping card reserves the art height (F-N07)', () => {
  assert.match(read('internal/web/static/today.css'), /\.today-shopping:has\(\.shopping-art\)\{min-height:clamp\(240px,57vw,330px\)\}/);
});

test('links never carry placeholder IDs (F-N21)', () => {
  const cooking = read('internal/web/templates/cooking.html');
  assert.match(cooking, /<div class="actions">\{\{if and \(eq \.Record\.kind "history"\) \.Record\.id\}\}<a class="button" href="\/m\/recipes\/cooking\/history\/\{\{\.Record\.id\}\}\/stock">/);
  assert.equal([...cooking.matchAll(/history\/\{\{\.Record\.id\}\}|source_id=\{\{\.Record\.id\}\}/g)].length, 2);
  assert.match(read('internal/web/templates/expense-editor.html'), /<a id="expense-detail-link" class="button" \{\{if \.Extra\.Header\.ID\}\}href="\/m\/expenses\/entries\/\{\{\.Extra\.Header\.ID\}\}"\{\{else\}\}hidden\{\{end\}\}>/);
});

test('checked shopping rows stay in place with their own undo (F-N25)', () => {
  const shopping = read('internal/web/static/shopping.js');
  assert.match(shopping, /const recent = new Map\(\);/);
  assert.match(shopping, /const inPlace = row => !row\.checked_at \|\| recent\.has\(row\.id\) \|\| writes\.has\(row\.id\);/);
  assert.match(shopping, /reverse\.dataset\.shoppingUndo=row\.id;reverse\.setAttribute\('aria-label',_householdText_shopping_js\("%s: Abhaken rückgängig machen",row\.name\)\)/);
  assert.match(shopping, /updateMergeChoices\(ordered\.filter\(row=>!row\.checked_at\)\)/);
  assert.doesNotMatch(shopping, /message\.append\(reverse\)/, 'undo is no longer a detached status button');
  assert.match(shopping, /if\(busy\)\{announce\(_householdText_shopping_js\("Zuerst laufende Änderungen abwarten\."\)\);return;\}/, 'a tap during another write is answered, not dropped');
});

test('shopping recognition is a preview that Enter never decides', () => {
  const template = read('internal/web/templates/shopping.html'), shopping = read('internal/web/static/shopping.js');
  assert.match(template, /<button type="button" class="primary" id="shopping-apply-parse">[^]*?\{\{t "Erkannt hinzufügen"\}\}<\/button><button type="button" id="shopping-plain-text">\{\{t "Als Text"\}\}<\/button>/);
  assert.match(shopping, /input\.addEventListener\('keydown',event=>\{if\(event\.key==='Enter'&&!event\.isComposing&&suggestion\)\{event\.preventDefault\(\);askChoice\(\);\}\}\);/);
  assert.match(shopping, /form\.addEventListener\('submit',event=>\{event\.preventDefault\(\);if\(suggestion\)\{askChoice\(\);return;\}void add\('text'\);\}\);/);
  assert.match(shopping, /if\(unchanged\)\{form\.reset\(\);recognise\(\);/, 'a reset clears the recognition');
  assert.match(shopping, /form\.elements\.unit_code\.value='piece';recognise\(\);/, 'a favourite replaces the recognition');
});

test('the shopping header holds one claim and a list actions menu; the entry is a panel and a phone dock', () => {
  const template = read('internal/web/templates/shopping.html'), css = read('internal/web/static/shopping-extensions.css');
  assert.match(template, /<div class="shopping-head">[^]*?<button type="button" class="primary" id="shopping-claim"[^]*?<details class="shopping-menu" id="shopping-menu">[^]*?class="shopping-menu-item" href="\/m\/shopping\/lists"[^]*?id="shopping-offline-open"[^]*?\{\{if not \.Record\.is_template\}\}<a class="shopping-menu-item" href="\/m\/shopping\/lists\/\{\{\.Record\.id\}\}\/checkout">/);
  assert.doesNotMatch(template, /class="button" href="\/m\/shopping\/lists\/\{\{\.Record\.id\}\}\/checkout"/, 'no separate checkout button below the list');
  assert.match(template, /id="shopping-mode" aria-describedby="shopping-mode-hint"/);
  // The sticky panel fits the viewport and scrolls inside, so its lower fields stay reachable.
  assert.match(css, /@media\(min-width:1050px\)\{[^]*?\.shopping-board>#shopping-entry\{grid-column:2;grid-row:1\/3;position:sticky;top:16px;max-height:calc\(100dvh - 32px\);overflow:auto;/);
  assert.match(css, /@media\(max-width:760px\)\{[^]*?\.shopping-board>#shopping-entry\{position:fixed;[^}]*bottom:var\(--shopping-dock-bottom,68px\)/);
  assert.match(css, /html:has\(\.shopping-board>#shopping-entry\)\{scroll-padding-bottom:/);
});

test('a refused shopping write compares "Dein Stand" with "Aktueller Stand"', () => {
  const shopping = read('internal/web/static/shopping.js');
  assert.match(shopping, /\[_householdText_shopping_js\("Feld"\),true\],\[_householdText_shopping_js\("Dein Stand"\)\],\[_householdText_shopping_js\("Aktueller Stand"\)\]/);
  assert.match(shopping, /node\('table',undefined,'shopping-compare'\)/);
});

// Found by review: an empty entity keeps the export as well; its header-only CSV is the import template.
test('list export sits below the list, also for an empty entity (F-N25)', () => {
  const module = read('internal/web/templates/module.html');
  assert.doesNotMatch(module, /<div class="list-toolbar">(?:(?!<\/div>).)*export\.csv/);
  assert.match(module, /<\/div><p class="list-export"><a class="text-action" href="\/api\/v1\/m\/\{\{\.Module\.ID\}\}\/\{\{\.Entity\.ID\}\}\/export\.csv">/);
});

test('a time zone is named only when it differs from the device zone (F-N12)', () => {
  const source = read('internal/web/static/app.js'), start = source.indexOf('window.HouseholdZone = {');
  assert.ok(start >= 0, 'app.js defines the shared zone helper');
  const block = source.slice(start, source.indexOf('\n};', start) + 3);
  for (const device of ['Europe/Vienna', 'America/New_York']) {
    const context = {window: {}, String, Intl: {DateTimeFormat: () => ({resolvedOptions: () => ({timeZone: device})})}};
    require('node:vm').createContext(context);
    require('node:vm').runInContext(block, context);
    const zone = context.window.HouseholdZone, same = device === 'Europe/Vienna';
    assert.equal(zone.note('Europe/Vienna'), same ? '' : 'Europe/Vienna');
    assert.equal(zone.suffix('Europe/Vienna'), same ? '' : ' · Europe/Vienna');
    assert.equal(zone.suffix('Europe/Vienna', ' (', ')'), same ? '' : ' (Europe/Vienna)');
    assert.equal(zone.note(''), '');
  }
});

test('an empty meal-plan day shows no zero effort and a zero total is left out (F-N12)', () => {
  const source = read('internal/web/static/planning.js'), start = source.indexOf('const effort=week.effort[day]');
  assert.ok(start >= 0, 'planning.js writes the day effort');
  const statement = source.slice(start, source.indexOf("'fine'));", start) + "'fine'));".length);
  const run = (effort, meals = []) => {
    const lines = [], context = {week: {effort: {d: effort}, meals}, day: 'd', Number, column: {append: node => lines.push(node.text)}, element: (tag, text) => ({tag, text}), _householdText_planning_js: text => text};
    require('node:vm').createContext(context);
    require('node:vm').runInContext(statement, context);
    return lines;
  };
  assert.deepEqual(run({prep_minutes: 0, cook_minutes: 0}), [], 'An empty day has no effort line');
  assert.deepEqual(run({prep_minutes: 10, cook_minutes: 0}), ['Vorbereitung 10 Min.']);
  assert.deepEqual(run({prep_minutes: 0, cook_minutes: 20, unknown_cook: true}), ['Kochen 20 Min. · Zeiten teilweise offen']);
  assert.deepEqual(run({prep_minutes: 10, cook_minutes: 20}), ['Vorbereitung 10 Min. · Kochen 20 Min.']);
  assert.deepEqual(run({prep_minutes: 0, cook_minutes: 0, unknown_prep: true}), ['Zeiten teilweise offen']);
  // Found by review: a day with a meal cooked at home shows confirmed zero durations; meals that are cancelled, eaten
  // out or ordered do not count, as in the server's effort.
  const cooked = {planned_on: 'd', status: 'planned', kind: 'home', components: [{title: 'Suppe'}]};
  assert.deepEqual(run({prep_minutes: 0, cook_minutes: 0}, [cooked]), ['Vorbereitung 0 Min. · Kochen 0 Min.']);
  assert.deepEqual(run({prep_minutes: 0, cook_minutes: 0, unknown_prep: 1}, [cooked]), ['Kochen 0 Min. · Zeiten teilweise offen']);
  assert.deepEqual(run({prep_minutes: 0, cook_minutes: 0}, [{...cooked, status: 'cancelled'}, {...cooked, kind: 'out'}, {...cooked, kind: 'order'}, {...cooked, planned_on: 'e'}]), [], 'Only a day with a meal cooked at home shows zero');
  // Found by review: a meal without components (a free meal) carries no times, so it shows no confirmed zero.
  assert.deepEqual(run({prep_minutes: 0, cook_minutes: 0}, [{...cooked, kind: 'free', components: []}]), [], 'A meal without components shows no zero');
});

test('visible copy appends a time zone only through HouseholdZone (F-N12)', () => {
  // A literal joined to a zone value ("' · '+x.timezone", "_t(' in ')+zone") must sit in a HouseholdZone fallback.
  // today.js compares the zone with the device zone itself (dateLine); planning-calendar.js names the device zone
  // of the calendar expiry on purpose (mealplan-extensions.test.cjs).
  const offenders = [];
  for (const file of list('internal/web/static', '.js')) {
    if (/i18n-catalog\.js$|today\.js$|planning-calendar\.js$/.test(file)) continue;
    const source = read(file);
    for (const match of source.matchAll(/\+\s*(?:'[^'\n]*'|_householdText_\w+\("[^"\n]*"\))\s*\+\s*[\w.?]*\b(?:timezone|zone)\b(?![\w(])/g)) {
      if (!source.slice(Math.max(0, match.index - 100), match.index).includes('HouseholdZone')) offenders.push(file + ': ' + match[0]);
    }
  }
  assert.deepEqual(offenders, []);
  assert.match(read('internal/web/static/shopping-repurchase.js'), /HouseholdZone\?\.note\(page\.timezone\)/, 'The repurchase summary names its purchase-date zone only when it differs');
});

// Found by review: the created-user notice names the account that was sent. The field stays editable while the request
// runs, so a later edit must not change the stored name.
test('the created-user notice names the account of the request that succeeded', () => {
  const vm = require('node:vm'), handlers = {}, stored = {};
  const listen = target => (type, handler) => { (handlers[target + ':' + type] ||= []).push(handler); };
  const username = {value: ' anna ', focus() {}};
  let formBusy = null;
  const form = {elements: {username}, addEventListener: listen('form'), getAttribute: name => name === 'aria-busy' ? formBusy : null, reset() {}, querySelector: () => ({textContent: '', classList: {remove() {}}})};
  const dialog = {open: false, querySelector: () => form, querySelectorAll: () => [], addEventListener: listen('dialog'), showModal() {}, close() {}};
  const opener = {addEventListener: listen('opener'), focus() {}, disabled: true};
  const context = {
    document: {querySelector: selector => ({'#new-household-user': dialog, '[data-open-user]': opener, '#users-status': null})[selector]},
    sessionStorage: {getItem: key => stored[key] ?? null, setItem: (key, value) => { stored[key] = value; }, removeItem: key => { delete stored[key]; }},
    addEventListener() {}, Date, JSON, String, URLSearchParams, globalThis: {}
  };
  vm.createContext(context);
  vm.runInContext(read('internal/web/static/security-users.js'), context);
  const send = name => { for (const handler of handlers['form:household:security-sending'] || []) handler({detail: new URLSearchParams({username: name})}); };
  const saved = () => { for (const handler of handlers['form:household:security-saved']) handler(); };
  send(' anna ');
  username.value = 'bert';
  saved();
  assert.equal(JSON.parse(stored['household-users-created']).name, 'anna', 'The stored name is the one sent, not a later edit of the field');
  // Found by review: a retry after a fresh sign-in rebuilds the request from the field without a submit event; the
  // notice names the account that retry created.
  send('bert');
  saved();
  assert.equal(JSON.parse(stored['household-users-created']).name, 'bert', 'The stored name is the one of the request that succeeded');
});

// Found by review: the browser removes a dialog's `open` attribute at once but fires `close` in a later task. The shared
// confirmation settles as soon as the dialog is closed, so a press right after Escape asks again, and a late `close`
// from an earlier question does not answer the next one.
test('the shared confirmation settles when its dialog closes, not when the close event arrives', async () => {
  const vm = require('node:vm');
  const source = read('internal/web/static/app.js');
  const start = source.indexOf('window.HouseholdConfirm = (() => {');
  const end = source.indexOf('\n})();', start);
  assert.ok(start >= 0 && end > start, 'the confirmation helper is found');
  const element = () => {
    const listeners = {};
    return {listeners, textContent: '', hidden: false, className: '', disabled: false, dataset: {}, isConnected: true,
      addEventListener(type, handler) { (listeners[type] ||= new Set()).add(handler); },
      removeEventListener(type, handler) { listeners[type]?.delete(handler); },
      dispatch(type, event = {}) { for (const handler of [...(listeners[type] || [])]) handler(event); },
      focus() {}, matches: () => false, setAttribute() {}, removeAttribute() {}};
  };
  const title = element(), body = element(), accept = element(), dismiss = element(), dialog = element();
  dialog.open = false;
  dialog.showModal = () => { if (dialog.open) throw Error('InvalidStateError: the dialog is already open'); dialog.open = true; };
  // Close events wait in an explicit queue, like the browser's later task, and the test delivers them.
  const pendingClose = [];
  dialog.close = () => { if (!dialog.open) return; dialog.open = false; pendingClose.push(() => dialog.dispatch('close')); };
  const drain = async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); };
  dialog.contains = () => false;
  dialog.querySelector = selector => ({'#confirm-dialog-title': title, '#confirm-dialog-description': body, '#confirm-delete': accept, '[data-close],[data-confirm-cancel]': dismiss})[selector];
  // Escape: a cancel event, then the browser closes the dialog unless the event was prevented.
  const escape = () => { let prevented = false; dialog.dispatch('cancel', {preventDefault: () => { prevented = true; }}); if (!prevented) dialog.close(); };
  const context = {window: {}, document: {getElementById: () => dialog, activeElement: null, body: {}}, HTMLElement: function HTMLElement() {}, setTimeout, Promise, _householdText_app_js: text => text};
  vm.createContext(context);
  vm.runInContext(source.slice(start, end + 6), context);
  let first;
  context.window.HouseholdConfirm({title: 'Eins?'}).then(answer => { first = answer; });
  await drain();
  assert.equal(dialog.open, true, 'the first question opens');
  escape();
  let second;
  context.window.HouseholdConfirm({title: 'Zwei?'}).then(answer => { second = answer; });
  await drain();
  assert.equal(pendingClose.length, 1, 'the close event of the first question is still pending');
  assert.equal(first, false, 'Escape settles the first question before its close event arrives');
  assert.equal(dialog.open, true, 'the next question opens at once');
  assert.equal(title.textContent, 'Zwei?');
  pendingClose.shift()();
  await drain();
  assert.equal(second, undefined, 'a late close event of the first question does not answer the second');
  assert.equal(dialog.open, true, 'the second question stays open after that event');
  accept.dispatch('click');
  await drain();
  assert.equal(second, true, 'the second question takes its own answer');
});

// Found by review: a new save blocked by an unclear operation whose retry was refused with a conflict keeps the
// comparison (status 409 for error()); after another refusal only the release is offered, as before.
test('a blocked save after a refused conflict retry keeps the comparison', async () => {
  const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
  const lines = fs.readFileSync(path.join(__dirname, '../internal/web/static/chores-workspace.js'), 'utf8').split('\n');
  const start = lines.findIndex(line => line.trimStart().startsWith('async function mutate('));
  const end = lines.findIndex((line, index) => index > start && line === ' }');
  assert.ok(start >= 0 && end > start, 'mutate exists');
  for (const [refusedStatus, expected] of [[409, 409], [403, undefined]]) {
    const context = {S: {pending: {unclear: true, refused: true, refusedStatus}}, _householdText_chores_workspace_js: text => text, current: async () => {}};
    vm.createContext(context);
    vm.runInContext(lines.slice(start, end + 1).join('\n') + '\nthis.mutate = mutate;', context);
    const blocked = await context.mutate('/x', {}, () => {}).then(() => null, error => error);
    assert.ok(blocked, 'the new save is blocked');
    assert.equal(blocked.status, expected, 'refused with ' + refusedStatus);
  }
});

test('public pages save the appearance on the device, shopping mode enlarges its check targets, and standalone links keep 44px targets', () => {
  // A required password change renders as a public page; the server refuses its API calls, so the form must not send one.
  assert.match(read('internal/web/templates/page.html'), /<main id="main" class="\{\{if or \(not \.User\.UserID\) \.User\.MustChange\}\}public\{\{end\}\}"/);
  assert.match(read('internal/web/static/settings-shell.js'), /if\(document\.body\.dataset\.user&&!document\.querySelector\('#main\.public'\)\)\{/);
  // The shopping-mode rule must outrank the later `.shopping-group .check-button` 44px rule.
  const css = read('internal/web/static/app.css');
  assert.match(css, /\.shopping-mode \.shopping-group \.check-button\{min-width:52px;min-height:52px\}/);
  assert.doesNotMatch(css, /(^|[}\s])\.shopping-mode \.check-button\{/);
  assert.match(read('internal/web/templates/shopping-offline.html'), /<a class="back-link" href="\/">\{\{t "Zu Household"\}\}<\/a>/);
  assert.match(read('internal/web/templates/recipe-offline.html'), /<a class="back-link" href="\/m\/recipes\/recipes">\{\{t "Zum Kochbuch"\}\}<\/a>/);
  assert.match(read('internal/web/static/recipe-workspace.js'), /a\.className='text-action';a\.textContent=_householdText_recipe_workspace_js\("Vorratsprodukt und Aliase verwalten"\)/);
  const scans = read('internal/web/static/pantry-scans.js');
  assert.match(scans, /actionLink=\(text,url\)=>\{const a=link\(text,url\);a\.className='text-action';return a;\}/);
  for (const label of ['Optionale Produktinformationen in neuem Tab prüfen', 'Diesen Serverentwurf öffnen und separat buchen', 'Vorhandenen privaten Serverentwurf zur Prüfung öffnen']) {
    assert.ok(scans.includes('actionLink(_householdText_pantry_scans_js("' + label + '")'), label + ' is a 44px text action');
  }
  const audit = read('internal/web/templates/audit.html');
  assert.match(audit, /<span class="audit-toggle">.*<svg aria-hidden="true"><use href="\{\{icon \$\.Asset "chevron-right"\}\}"\/><\/svg><\/span>/);
  assert.doesNotMatch(audit, /<path /, 'the audit chevron comes from the sprite');
});
