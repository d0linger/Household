'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
const {createHash} = require('node:crypto');
const {execFileSync, spawnSync} = require('node:child_process');
const {summarize} = require('./check-coverage.cjs');
const {inspect} = require('./check-oci.cjs');
const {checkActions, checkWorkflow, productionRoleStatements} = require('./check-workflows.cjs');
const {parseDocument} = require('yaml');
const {resolveBrowserPrivateRoot} = require('./browser-private-root.cjs');
const {PG_IMAGE} = require('./notification-browser-fixture.cjs');

test('CI PostgreSQL services match the browser fixture identity guard', async () => {
  for (const file of ['browser.yml', 'quality.yml', 'shopping-extensions.yml']) {
    const workflow = parseDocument(await fs.readFile(path.join(__dirname, '..', '.github/workflows', file), 'utf8')).toJS();
    for (const job of Object.values(workflow.jobs)) {
      if (job.services?.postgres) assert.equal(job.services.postgres.image, PG_IMAGE, `${file} ${job.name}`);
    }
  }
});

// The digest is copied into Compose files, CI services and rehearsal scripts. Every
// copy must move together: an update that reaches only some of them tests and ships
// different database images. Documentation keeps historical digests on purpose.
test('every PostgreSQL image reference in tracked files uses the one pinned digest', async () => {
  const root = path.resolve(__dirname, '..');
  const files = execFileSync('git', ['ls-files', '-z'], {cwd: root, encoding: 'utf8', maxBuffer: 16 << 20, windowsHide: true}).split('\0')
    .filter(file => file && !file.startsWith('docs/') && !file.endsWith('.test.cjs') && !/\.(?:png|jpe?g|webp|gif|ico|zip|pdf|woff2?|ttf)$/i.test(file));
  const references = [];
  for (const file of files) {
    const text = await fs.readFile(path.join(root, file), 'utf8').catch(error => error.code === 'ENOENT' ? '' : Promise.reject(error));
    for (const match of text.matchAll(/\bpostgres:[0-9][^\s'"`)]*/g)) references.push({file, image: match[0]});
  }
  const located = references.map(reference => reference.file).sort();
  for (const file of ['compose.yaml', 'compose.portainer.yaml', 'compose.test.yaml', 'scripts/notification-browser-fixture.cjs',
    'scripts/run-fuel-module-browser.ps1', 'scripts/test-backup-operations.sh', 'scripts/test-recovery.ps1']) {
    assert.ok(located.includes(file), file + ' must keep its pinned PostgreSQL image');
  }
  assert.ok(references.length >= 11, 'expected every known copy, found:\n' + located.join('\n'));
  for (const {file, image} of references) assert.equal(image, PG_IMAGE, file);
});

// Compose merge keys (<<) must be resolved; otherwise anchored settings stay a
// literal "<<" entry and every assertion about them passes vacuously.
async function composeServices(file) {
  const document = parseDocument(await fs.readFile(path.join(__dirname, '..', file), 'utf8'), {merge: true, uniqueKeys: true});
  assert.equal(document.errors.length, 0, file + ' must be valid YAML');
  return document.toJS({maxAliasCount: 50}).services;
}

test('every Compose service drops privileges and bounds its logs', async () => {
  for (const file of ['compose.yaml', 'compose.portainer.yaml']) {
    for (const [name, service] of Object.entries(await composeServices(file))) {
      assert.deepEqual(service.cap_drop, ['ALL'], `${file} ${name}`);
      assert.deepEqual(service.security_opt, ['no-new-privileges:true'], `${file} ${name}`);
      assert.deepEqual(service.logging?.options, {'max-size': '10m', 'max-file': '3'}, `${file} ${name}`);
      assert.equal(service.restart, 'unless-stopped', `${file} ${name}`);
    }
  }
});

test('the database reports health only through its TCP listener and is never published', async () => {
  for (const file of ['compose.yaml', 'compose.portainer.yaml']) {
    const db = (await composeServices(file)).db;
    assert.equal(db.user, '70:70', file);
    assert.equal(db.ports, undefined, file + ': the database must not be published');
    // The official entrypoint's first-start init server listens on the socket only.
    assert.deepEqual(db.healthcheck.test, ['CMD', 'pg_isready', '-h', '127.0.0.1', '-U', 'postgres', '-d', 'postgres'], file);
    const {interval, timeout, start_period: startPeriod, retries} = db.healthcheck;
    assert.deepEqual({interval, timeout, startPeriod, retries}, {interval: '5s', timeout: '3s', startPeriod: '1m', retries: 12}, file);
  }
});

test('backup services wait for the database only and report health without flapping', async () => {
  for (const file of ['compose.yaml', 'compose.portainer.yaml']) {
    const services = await composeServices(file);
    // An interrupted live restore keeps the app unhealthy; only backup can finish it.
    assert.deepEqual(services.backup.depends_on, {db: {condition: 'service_healthy'}}, file);
    assert.deepEqual(services.app.depends_on, {db: {condition: 'service_healthy'}}, file);
    const {test: probe, interval, timeout, start_period: startPeriod, retries} = services.backup.healthcheck;
    assert.deepEqual(probe, ['CMD', 'household', 'backup-health'], file);
    assert.deepEqual({interval, timeout, startPeriod, retries}, {interval: '1m', timeout: '30s', startPeriod: '5m', retries: 3}, file);
  }
});

async function goStrings(file, pattern) {
  const block = (await fs.readFile(path.join(__dirname, '..', file), 'utf8')).match(pattern);
  assert.ok(block, file + ' must still declare the list');
  return [...block[1].matchAll(/"([A-Za-z0-9_]+)"/g)].map(match => match[1]);
}

// Process settings that would come from the operator's shell, not from .env.
const HOST_ONLY = ['PATH', 'HOME', 'TMPDIR'];
// Settings only the web process and its integrations read.
const APP_ONLY = /^HOUSEHOLD_(?:DOCUMENT|METERS|WEB_PUSH|METRICS|OFF|OCR|UPDATE_CHECK|PASSWORD_BREACH_CHECK|TRUSTED_PROXIES|LISTEN|ADMIN_USERNAME|NAME|DATABASE_URL)(?:_|$)/;
const COMPOSE_BACKUP_ENVIRONMENT = [
  'HOUSEHOLD_DATABASE_USER', 'HOUSEHOLD_DATABASE_PASSWORD', 'HOUSEHOLD_OWNER_PASSWORD', 'HOUSEHOLD_DATABASE_HOST', 'HOUSEHOLD_DATABASE_NAME', 'HOUSEHOLD_DB_MAX_CONNECTIONS',
  'HOUSEHOLD_ENV', 'HOUSEHOLD_ORIGIN', 'HOUSEHOLD_CSRF_SECRET', 'HOUSEHOLD_CSRF_SECRET_FILE', 'HOUSEHOLD_RATE_SECRET', 'HOUSEHOLD_RATE_SECRET_FILE',
  'HOUSEHOLD_ENCRYPTION_KEY', 'HOUSEHOLD_ENCRYPTION_KEY_FILE', 'HOUSEHOLD_ENCRYPTION_KEYRING', 'HOUSEHOLD_ENCRYPTION_KEYRING_FILE',
  'POSTGRES_PASSWORD', 'HOUSEHOLD_APP_PASSWORD', 'HOUSEHOLD_APP_PASSWORD_FILE', 'HOUSEHOLD_ADMIN_PASSWORD', 'HOUSEHOLD_ADMIN_PASSWORD_FILE',
  'HOUSEHOLD_RESTORE_DATABASE_URL', 'HOUSEHOLD_RESTORE_DATABASE_URL_FILE', 'HOUSEHOLD_RESTORE_DATABASE_HOST',
  'HOUSEHOLD_UPLOAD_DIR', 'HOUSEHOLD_SECRETS_DIR',
  'RESTIC_REPOSITORY', 'RESTIC_PASSWORD', 'RESTIC_PASSWORD_FILE', 'RESTIC_CACHE_DIR', 'HOUSEHOLD_BACKUP_FORMAT', 'HOUSEHOLD_BACKUP_WORK', 'HOUSEHOLD_BACKUP_EXCHANGE',
  'HOUSEHOLD_S3_ENDPOINT', 'HOUSEHOLD_S3_BUCKET', 'HOUSEHOLD_S3_PREFIX', 'HOUSEHOLD_S3_REGION', 'HOUSEHOLD_S3_USE_SSL',
  'HOUSEHOLD_S3_ACCESS_KEY', 'HOUSEHOLD_S3_ACCESS_KEY_FILE', 'HOUSEHOLD_S3_SECRET_KEY', 'HOUSEHOLD_S3_SECRET_KEY_FILE',
  'HOUSEHOLD_BACKUP_OFFSITE_REPOSITORY', 'HOUSEHOLD_BACKUP_OFFSITE_REPOSITORY_FILE', 'HOUSEHOLD_BACKUP_OFFSITE_PASSWORD', 'HOUSEHOLD_BACKUP_OFFSITE_PASSWORD_FILE',
  'HOUSEHOLD_BACKUP_S3_ACCESS_KEY_ID', 'HOUSEHOLD_BACKUP_S3_ACCESS_KEY_ID_FILE', 'HOUSEHOLD_BACKUP_S3_SECRET_ACCESS_KEY', 'HOUSEHOLD_BACKUP_S3_SECRET_ACCESS_KEY_FILE',
  'HOUSEHOLD_BACKUP_S3_REGION', 'HOUSEHOLD_BACKUP_REST_USERNAME', 'HOUSEHOLD_BACKUP_REST_USERNAME_FILE', 'HOUSEHOLD_BACKUP_REST_PASSWORD', 'HOUSEHOLD_BACKUP_REST_PASSWORD_FILE',
  'HOUSEHOLD_ALERT_NAME', 'HOUSEHOLD_ALERT_NTFY_URL', 'HOUSEHOLD_ALERT_NTFY_URL_FILE', 'HOUSEHOLD_ALERT_NTFY_TOKEN', 'HOUSEHOLD_ALERT_NTFY_TOKEN_FILE',
  'HOUSEHOLD_ALERT_WEBHOOK_URL', 'HOUSEHOLD_ALERT_WEBHOOK_URL_FILE', 'HOUSEHOLD_ALERT_SMTP_ADDRESS', 'HOUSEHOLD_ALERT_SMTP_USER',
  'HOUSEHOLD_ALERT_SMTP_PASSWORD', 'HOUSEHOLD_ALERT_SMTP_PASSWORD_FILE', 'HOUSEHOLD_ALERT_SMTP_FROM', 'HOUSEHOLD_ALERT_SMTP_TO',
  'TZ', 'SSL_CERT_FILE', 'SSL_CERT_DIR', 'HTTPS_PROXY', 'https_proxy', 'HTTP_PROXY', 'http_proxy', 'NO_PROXY', 'no_proxy',
];
// Go's http.ProxyFromEnvironment reads each proxy setting in both spellings.
const GO_PROXY_VARIABLES = ['HTTPS_PROXY', 'https_proxy', 'HTTP_PROXY', 'http_proxy', 'NO_PROXY', 'no_proxy'];

test('the Compose backup service receives only the settings it reads, unchanged from .env', async () => {
  const {app, backup} = await composeServices('compose.yaml');
  assert.equal(app.env_file, '.env');
  assert.equal(backup.env_file, undefined, 'backup must not inherit the whole .env with integration and web settings');
  const environment = backup.environment;
  assert.ok(environment && !Array.isArray(environment), 'backup lists its settings as a mapping');
  assert.deepEqual(Object.keys(environment).sort(), [...COMPOSE_BACKUP_ENVIRONMENT].sort());
  const ownerPassword = /^\$\{HOUSEHOLD_OWNER_PASSWORD:\?[^}]+\}$/;
  assert.equal(environment.HOUSEHOLD_DATABASE_USER, 'household_owner');
  assert.match(environment.HOUSEHOLD_DATABASE_PASSWORD, ownerPassword);
  assert.match(environment.HOUSEHOLD_OWNER_PASSWORD, ownerPassword);
  // An unresolved bare key removes an image default and an empty value blanks it,
  // so the paths the image sets fall back to its own values. app and backup read
  // the same uploads, repository and secrets paths, also when a shell variable
  // overrides .env.
  const imageDefaults = new Map([...(await fs.readFile(path.join(__dirname, '..', 'Dockerfile'), 'utf8')).matchAll(/^ENV (.+)$/gm)]
    .flatMap(match => match[1].trim().split(/\s+/).map(pair => pair.split('='))));
  const imagePaths = ['HOUSEHOLD_SECRETS_DIR', 'HOUSEHOLD_UPLOAD_DIR', 'RESTIC_REPOSITORY'];
  for (const name of imagePaths) {
    const fallback = imageDefaults.get(name);
    assert.ok(fallback, 'Dockerfile ENV parsed: ' + name);
    for (const [service, settings] of [['app', app.environment], ['backup', environment]]) {
      assert.equal(settings?.[name], '${' + name + ':-' + fallback + '}', service + ' ' + name + ' must keep the image default');
    }
  }
  for (const [name, value] of Object.entries(environment)) {
    if (['HOUSEHOLD_DATABASE_USER', 'HOUSEHOLD_DATABASE_PASSWORD', 'HOUSEHOLD_OWNER_PASSWORD', ...imagePaths].includes(name)) continue;
    // A bare key passes the .env value or nothing; "${NAME:-}" would pass an empty
    // value that hides image defaults and file secrets.
    assert.equal(value, null, name + ' must pass through from .env');
    assert.doesNotMatch(name, APP_ONLY, name + ' belongs to the app');
  }
  const read = [
    ...await goStrings('internal/config/backup.go', /var BackupServiceVariables = \[\]string\{([\s\S]*?)\n\}/),
    ...await goStrings('internal/alerts/alerts.go', /var Variables = \[\]string\{([\s\S]*?)\}/),
    ...await goStrings('internal/maintenance/restic.go', /range \[\]string\{("PATH"[^}]*)\}/),
  ];
  assert.ok(read.length > 30, 'the Go setting lists were found');
  // restic's password command and the AWS names are only stripped from the web
  // process; Household never reads them, it builds the restic environment itself.
  for (const name of read.filter(name => name !== 'RESTIC_PASSWORD_COMMAND' && !name.startsWith('AWS_') && !HOST_ONLY.includes(name))) {
    assert.ok(Object.hasOwn(environment, name), name + ' is read by the backup service');
  }
  // The alert sender resolves its proxy from the environment, so every name that
  // lookup reads reaches the backup service, which sends the backup alerts.
  const alerts = await fs.readFile(path.join(__dirname, '..', 'internal/alerts/alerts.go'), 'utf8');
  assert.match(alerts, /Proxy:\s*http\.ProxyFromEnvironment/, 'the alert sender must still read its proxy from the environment');
  for (const name of GO_PROXY_VARIABLES) assert.ok(Object.hasOwn(environment, name), name + ' is read by the alert sender');
  // Account recovery runs in the backup service.
  for (const name of ['HOUSEHOLD_ADMIN_PASSWORD', 'HOUSEHOLD_ADMIN_PASSWORD_FILE']) assert.ok(Object.hasOwn(environment, name), name);
  // No host process setting leaks in, and restic never runs its own password command.
  for (const name of [...HOST_ONLY, 'RESTIC_PASSWORD_COMMAND']) {
    assert.ok(!Object.hasOwn(environment, name), name + ' must not be listed');
  }
});

test('the Portainer backup service accepts the repository password from a file and keeps app settings out', async () => {
  const {backup} = await composeServices('compose.portainer.yaml');
  assert.equal(backup.env_file, undefined);
  assert.equal(backup.environment.RESTIC_PASSWORD, '${RESTIC_PASSWORD:-}');
  assert.equal(backup.environment.RESTIC_PASSWORD_FILE, '${RESTIC_PASSWORD_FILE:-}');
  for (const name of ['HOUSEHOLD_ADMIN_PASSWORD', 'HOUSEHOLD_OWNER_PASSWORD', 'HOUSEHOLD_APP_PASSWORD', 'POSTGRES_PASSWORD']) {
    assert.ok(Object.hasOwn(backup.environment, name), name);
  }
  for (const name of Object.keys(backup.environment)) assert.doesNotMatch(name, APP_ONLY, name + ' belongs to the app');
});

test('the Portainer variable reference lists exactly the variables the stack reads', async () => {
  const root = path.resolve(__dirname, '..');
  const stack = await fs.readFile(path.join(root, 'compose.portainer.yaml'), 'utf8');
  const reference = await fs.readFile(path.join(root, '.env.production.example'), 'utf8');
  const used = new Set([...stack.matchAll(/\$\{([A-Z][A-Z0-9_]*)/g)].map(match => match[1]));
  const listed = new Set([...reference.matchAll(/^(?:# )?([A-Z][A-Z0-9_]*)=/gm)].map(match => match[1]));
  assert.ok(used.size > 40, 'the stack variables were found');
  // docs/portainer.md promises that the reference lists every accepted value.
  assert.deepEqual([...used].filter(name => !listed.has(name)).sort(), []);
  assert.deepEqual([...listed].filter(name => !used.has(name)).sort(), [], 'every listed variable must reach the stack');
  // A Portainer .env import may keep trailing text as part of the value.
  for (const line of reference.split('\n')) {
    if (/^(?:# )?[A-Z][A-Z0-9_]*=/.test(line)) assert.doesNotMatch(line, /\s#/, 'explanations belong on their own line: ' + line);
  }
});

test('local race and integration runners use the CI build tags and escape database passwords', async () => {
  const shard = await fs.readFile(path.join(__dirname, 'run-go-test-shard.cjs'), 'utf8');
  assert.match(shard, /tags: 'integration,testtools'/, 'CI shards define the reference tags');
  for (const file of ['scripts/test-race.ps1', 'scripts/test-integration.ps1']) {
    const text = await fs.readFile(path.join(__dirname, '..', file), 'utf8');
    const commands = [...text.matchAll(/go test [^\r\n]*/g)].map(match => match[0]);
    assert.ok(commands.length > 0, file + ' runs go test');
    for (const command of commands) assert.match(command, /-tags=integration,testtools(?=['\s]|$)/, file + ': ' + command);
    // Secret files end with a newline, and generated passwords may contain URL syntax.
    const reads = text.split(/\r?\n/).filter(line => line.includes(".local/secrets/") && line.includes('ReadAllText'));
    assert.ok(reads.length >= 3, file + ' reads the database passwords');
    for (const line of reads) {
      assert.match(line.trim(), /^\$task\w+=\[uri\]::EscapeDataString\(\[IO\.File\]::ReadAllText\(\(Join-Path \$taskRoot '\.local\/secrets\/\w+_password'\)\)\.TrimEnd\("`r","`n"\)\)$/, file + ': ' + line.trim());
    }
  }
});

test('the Docker build context leaves out tests and stale exceptions', async () => {
  const root = path.resolve(__dirname, '..');
  const rules = (await fs.readFile(path.join(root, '.dockerignore'), 'utf8')).split(/\r?\n/).map(line => line.trim()).filter(line => line && !line.startsWith('#'));
  // Test edits must not invalidate the COPY and go build layers of the image.
  assert.ok(rules.includes('**/*_test.go'));
  const tracked = new Set(execFileSync('git', ['ls-files', '-z'], {cwd: root, encoding: 'utf8', maxBuffer: 16 << 20, windowsHide: true}).split('\0').filter(Boolean));
  for (const exception of rules.filter(rule => rule.startsWith('!'))) assert.ok(tracked.has(exception.slice(1)), exception + ' re-includes a file that does not exist');
  const embeds = [];
  for (const file of [...tracked].filter(name => name.endsWith('.go') && !name.endsWith('_test.go'))) {
    for (const match of (await fs.readFile(path.join(root, file), 'utf8')).matchAll(/^\/\/go:embed (.+)$/gm)) embeds.push(...match[1].trim().split(/\s+/));
  }
  assert.ok(embeds.length >= 3, 'embed patterns were found');
  for (const pattern of embeds) assert.doesNotMatch(pattern, /_test\.go$|\*\.go$/, 'an embedded file would be missing from the image: ' + pattern);
});

test('Go sources use the standard library instead of superseded x/crypto packages', async () => {
  const root = path.resolve(__dirname, '..');
  // These packages moved into the standard library; production code already uses the std versions.
  const superseded = ['golang.org/x/crypto/hkdf', 'golang.org/x/crypto/pbkdf2', 'golang.org/x/crypto/sha3'];
  const files = execFileSync('git', ['ls-files', '-z', '--', '*.go'], {cwd: root, encoding: 'utf8', maxBuffer: 16 << 20, windowsHide: true}).split('\0').filter(Boolean);
  assert.ok(files.length > 300, 'the Go sources were found');
  const offenders = [];
  for (const file of files) {
    const text = await fs.readFile(path.join(root, file), 'utf8');
    for (const name of superseded) if (text.includes('"' + name + '"')) offenders.push(file + ': ' + name);
  }
  assert.deepEqual(offenders, []);
});

test('local database runners read trimmed secrets and restore the caller session', async () => {
  for (const file of ['run-review-server.ps1', 'test-integration.ps1']) {
    const text = await fs.readFile(path.join(__dirname, file), 'utf8');
    const reads = text.split(/\r?\n/).map(line => line.trim()).filter(line => line.includes('.local/secrets/') && line.includes('ReadAllText'));
    assert.ok(reads.length >= 3, file + ' reads the local secrets');
    for (const line of reads) {
      assert.match(line, /\)\)\.TrimEnd\("`r","`n"\)\)?$/, file + ' trims: ' + line);
      if (/_password'/.test(line)) assert.match(line, /^\$task\w+=\[uri\]::EscapeDataString\(/, file + ' escapes: ' + line);
    }
    // Leaked values would override .env for later commands in the same session.
    const assigned = new Set([...text.matchAll(/^\s*\$env:([A-Z_]+)=/gm)].map(match => match[1]));
    const snapshot = text.match(/foreach\(\$taskName in @\(([^)]*)\)\)\{\$taskPrevious\[\$taskName\]=\[Environment\]::GetEnvironmentVariable\(\$taskName\)\}/);
    assert.ok(snapshot, file + ' saves the variables it sets');
    const saved = new Set([...snapshot[1].matchAll(/'([A-Z_]+)'/g)].map(match => match[1]));
    assert.ok(assigned.size >= 4, file + ' sets the runner variables');
    assert.deepEqual([...assigned].filter(name => !saved.has(name)), [], file + ' restores every variable it sets');
    // Restoring $null through SetEnvironmentVariable leaves an empty variable; it must be removed.
    assert.match(text, /\}\s*finally\s*\{\s*foreach\(\$taskName in \$taskPrevious\.Keys\)\{if\(\$null -eq \$taskPrevious\[\$taskName\]\)\{Remove-Item -LiteralPath "Env:\$taskName" -ErrorAction Ignore\}else\{\[Environment\]::SetEnvironmentVariable\(\$taskName,\$taskPrevious\[\$taskName\]\)\}\}\s*Pop-Location\s*\}\s*$/, file + ' restores in finally');
    assert.ok(text.indexOf('Push-Location $taskRoot') < text.indexOf('try {') && !/Set-Location/.test(text), file + ' returns to the caller directory');
  }
});

test('the secret initializers keep SYSTEM access and create files the caller owns', async () => {
  const ps = await fs.readFile(path.join(__dirname, 'initialize.ps1'), 'utf8');
  const sh = await fs.readFile(path.join(__dirname, 'initialize.sh'), 'utf8');
  assert.match(sh, /docker run [^\n]*--user "\$\(id -u\):\$\(id -g\)"/);
  // household init --files has no development variant; the script must refuse such a switch.
  assert.match(ps, /^\[CmdletBinding\(\)\]param\(\)\r?$/m);
  // Outside Windows the image user must not own the secret files, as in initialize.sh.
  assert.match(ps, /if \(\$env:OS -ne 'Windows_NT'\) \{\$taskUser = @\('--user', "\$\(id -u\):\$\(id -g\)"\)\}/);
  assert.match(ps, /& docker run [^\n]*@taskUser /);
  // Dropping inherited entries keeps SYSTEM, as test-recovery.ps1 does.
  assert.doesNotMatch(ps, /SetAccessRuleProtection/);
  assert.match(ps, /& icacls \$taskSecrets \/inheritance:r \/grant:r "\$\{taskIdentity\}:\(OI\)\(CI\)F" 'SYSTEM:\(OI\)\(CI\)F' \/Q \| Out-Null\r?\n\s*if \(\$LASTEXITCODE\) \{throw/);
});

test('CI tools pinned outside Dependabot are listed for the manual review', async () => {
  const root = path.resolve(__dirname, '..');
  const workflows = path.join(root, '.github', 'workflows');
  const tools = new Set();
  for (const name of await fs.readdir(workflows)) {
    const text = await fs.readFile(path.join(workflows, name), 'utf8');
    for (const match of text.matchAll(/go install ([^\s@]+)@v[0-9]/g)) tools.add(match[1].split('/').filter(part => !/^v\d+$/.test(part)).at(-1));
    if (/releases\/download\/v\$\{task_version\}\/trivy_/.test(text)) tools.add('Trivy');
  }
  assert.ok(tools.size >= 6, 'the version-pinned CI tools were found: ' + [...tools]);
  const dependabot = await fs.readFile(path.join(root, '.github', 'dependabot.yml'), 'utf8');
  const audit = await fs.readFile(path.join(root, 'docs', 'dependencies.md'), 'utf8');
  for (const tool of tools) {
    assert.match(dependabot, new RegExp('^#.*\\b' + tool + '\\b', 'm'), 'dependabot.yml names ' + tool);
    assert.ok(audit.includes(tool), 'docs/dependencies.md names ' + tool);
  }
});

test('every tracked script is used by another tracked file', async () => {
  const root = path.resolve(__dirname, '..');
  const tracked = execFileSync('git', ['ls-files', '-z'], {cwd: root, encoding: 'utf8', maxBuffer: 16 << 20, windowsHide: true}).split('\0').filter(Boolean);
  const scripts = tracked.filter(file => file.startsWith('scripts/'));
  assert.ok(scripts.length > 50, 'the scripts were found');
  // Callers name a script with or without its extension (browser-suite.cjs lists stems).
  const names = new Map();
  for (const file of scripts) {
    const base = path.posix.basename(file);
    for (const name of [base, base.replace(/\.[^.]+$/, '')]) names.set(name, [...(names.get(name) || []), file]);
  }
  const escaped = [...names.keys()].sort((a, b) => b.length - a.length).map(name => name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  const pattern = new RegExp('(?<![\\w-])(' + escaped.join('|') + ')(?![\\w-])', 'g');
  const used = new Set();
  for (const file of tracked) {
    if (/\.(?:png|jpe?g|webp|gif|ico|woff2?|zip|pdf|mp4|webm)$/i.test(file)) continue;
    const text = await fs.readFile(path.join(root, file), 'utf8');
    for (const match of text.matchAll(pattern)) for (const script of names.get(match[1])) if (script !== file) used.add(script);
  }
  // A script nobody calls, documents or tests is dead code that still has to be maintained.
  assert.deepEqual(scripts.filter(script => !used.has(script)), []);
});

// Found by review: a Werkbank flows selection left over from a focused run must not narrow the full browser suite.
test('the full browser suite gives no check a Werkbank flows selection', async () => {
  const source = await fs.readFile(path.join(__dirname, 'browser-suite.cjs'), 'utf8');
  const children = [];
  const notes = [];
  const files = {realpathSync: file => file, mkdtempSync: prefix => prefix + 'run', readFileSync: () => JSON.stringify({checks: []}), rmSync: () => {}};
  const modules = {
    'node:fs': files,
    'node:path': path,
    'node:child_process': {spawnSync: (_node, [script], {env}) => { children.push({name: path.basename(script), env}); return {status: 0}; }},
    './browser-private-root.cjs': {resolveBrowserPrivateRoot: workspace => path.join(workspace, '.local')},
  };
  const env = {HOUSEHOLD_WERKBANK_FLOWS: 'today-layout', household_werkbank_flows: 'zone-copy', HOUSEHOLD_ORIGIN: 'http://localhost:8101', KEEP: 'kept'};
  vm.runInNewContext(source, {require: name => modules[name], __dirname, process: {env, execPath: 'node'}, console: {error: text => notes.push(text)}}, {filename: 'browser-suite.cjs'});
  const flows = children.find(child => child.name === 'browser-werkbank-flows-check.cjs');
  assert.ok(flows, 'the suite runs the Werkbank flows check');
  for (const child of children) assert.deepEqual(Object.keys(child.env).filter(key => key.toUpperCase() === 'HOUSEHOLD_WERKBANK_FLOWS'), [], child.name + ' gets no section selection');
  assert.equal(flows.env.KEEP, 'kept', 'other settings still reach the checks');
  assert.equal(notes.length, 1, 'the ignored selection is named once');
});

test('every fuzzing job keeps the failing inputs of its packages', async () => {
  const dir = path.join(__dirname, '..', '.github', 'workflows');
  let fuzzJobs = 0;
  for (const name of await fs.readdir(dir)) {
    const jobs = parseDocument(await fs.readFile(path.join(dir, name), 'utf8')).toJS().jobs || {};
    for (const [jobName, job] of Object.entries(jobs)) {
      const steps = job.steps || [];
      const last = steps.findLastIndex(step => typeof step.run === 'string' && /\bgo test\b.*\s-fuzz=/.test(step.run));
      if (last < 0) continue;
      fuzzJobs++;
      const packages = new Set(steps.filter(step => typeof step.run === 'string' && /\s-fuzz=/.test(step.run)).map(step => step.run.match(/go test \.\/(\S+)/)[1]));
      // Go writes a failing input to testdata/fuzz of the package; the runner discards it unless uploaded.
      const uploads = steps.slice(last + 1).filter(step => /^actions\/upload-artifact@/.test(step.uses || '') && /\bfailure\(\)/.test(step.if || ''));
      for (const pkg of packages) {
        assert.ok(uploads.some(step => String(step.with?.path).split('\n').map(entry => entry.trim()).includes(pkg + '/testdata/fuzz')), `${name} ${jobName} must upload ${pkg}/testdata/fuzz after a failure`);
      }
    }
  }
  assert.ok(fuzzJobs >= 2, 'the fuzzing jobs were found');
});

test('the recovery test replaces the fixture environment after --env-file, not at a fixed index', async () => {
  const text = await fs.readFile(path.join(__dirname, 'test-recovery.ps1'), 'utf8');
  // Reordering the base docker arguments must not overwrite another argument silently.
  assert.doesNotMatch(text, /\$taskAutoArguments\[\d+\]\s*=/);
  assert.match(text, /\$taskEnvironmentIndex=\$taskAutoArguments\.IndexOf\('--env-file'\)\+1\r?\n\s*if\(\$taskEnvironmentIndex -lt 1 -or \$taskAutoArguments\[\$taskEnvironmentIndex\] -ne \$taskEnvironment\)\{throw/);
});

test('static analysis covers the integration and testtools sources like the CI shards', async () => {
  const root = path.resolve(__dirname, '..');
  const quality = await fs.readFile(path.join(root, '.github/workflows/quality.yml'), 'utf8');
  const verify = await fs.readFile(path.join(root, 'scripts/verify.ps1'), 'utf8');
  // Without the tags, gosec and go vet skip cmd/test-fixture and the testtools helpers.
  const commands = [
    ...[...quality.matchAll(/^\s*(?:- run: )?(gosec [^\r\n]*|go vet [^\r\n]*|golangci-lint run [^\r\n]*)$/gm)].map(match => ['quality.yml', match[1]]),
    ...[...verify.matchAll(/^\s*(go vet [^\r\n]*)$/gm)].map(match => ['verify.ps1', match[1]])
  ];
  assert.deepEqual(commands.map(([file, command]) => file + ' ' + command.split(' ')[0]).sort(), ['quality.yml gosec', 'quality.yml go', 'quality.yml golangci-lint', 'verify.ps1 go'].sort());
  for (const [file, command] of commands) assert.match(command, /\s'?-(?:-build-)?tags=integration,testtools'?(?=\s)/, file + ': ' + command);
});

test('PowerShell scripts quote native arguments that contain a comma', async () => {
  const root = path.resolve(__dirname, '..');
  const files = execFileSync('git', ['ls-files', '-z', '--', '*.ps1'], {cwd: root, encoding: 'utf8', windowsHide: true}).split('\0').filter(Boolean);
  assert.ok(files.length >= 5, 'the PowerShell scripts were found');
  const unquoted = [];
  for (const file of files) {
    (await fs.readFile(path.join(root, file), 'utf8')).split(/\r?\n/).forEach((line, index) => {
      const bare = line.replace(/'(?:[^']|'')*'/g, "''").replace(/"(?:[^"`]|`.)*"/g, '""');
      // PowerShell parses an unquoted -name=a,b as a parameter followed by an array and refuses the script.
      if (/(?:^|[\s(])-[A-Za-z][\w-]*=[^\s'"]*,/.test(bare)) unquoted.push(file + ':' + (index + 1));
    });
  }
  assert.deepEqual(unquoted, []);
});

test('CodeRabbit path filters only name files that exist', async () => {
  const root = path.resolve(__dirname, '..');
  const config = parseDocument(await fs.readFile(path.join(root, '.coderabbit.yaml'), 'utf8')).toJS();
  const filters = config.reviews.path_filters;
  assert.ok(filters.length >= 3, 'the path filters were found');
  const tracked = execFileSync('git', ['ls-files', '-z'], {cwd: root, encoding: 'utf8', maxBuffer: 16 << 20, windowsHide: true}).split('\0').filter(Boolean);
  const glob = pattern => new RegExp('^' + pattern.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*\*/g, '\u0000').replace(/\*/g, '[^/]*').replace(/\?/g, '[^/]').replaceAll('\u0000', '.*') + '$');
  // A filter for a removed file is a no-op that still has to be read and maintained.
  assert.deepEqual(filters.filter(filter => !tracked.some(file => glob(filter.replace(/^!/, '')).test(file))), []);
});

test('Dependabot covers every pinned image source and groups interdependent updates', async () => {
  const document = parseDocument(await fs.readFile(path.join(__dirname, '..', '.github/dependabot.yml'), 'utf8'), {uniqueKeys: true});
  assert.equal(document.errors.length, 0);
  const {updates} = document.toJS();
  const ecosystems = updates.map(update => update['package-ecosystem']);
  assert.deepEqual([...ecosystems].sort(), ['docker', 'docker-compose', 'github-actions', 'gomod', 'npm']);
  for (const update of updates) {
    assert.equal(update['target-branch'], 'dev');
    assert.equal(update.directory, '/');
    assert.deepEqual(update.schedule, {interval: 'weekly', day: 'monday'});
    assert.ok(Number.isInteger(update['open-pull-requests-limit']) && update['open-pull-requests-limit'] <= 5);
  }
  const byEcosystem = Object.fromEntries(updates.map(update => [update['package-ecosystem'], update]));
  // The golang.org/x modules require each other; separate PRs conflict in go.mod and go.sum.
  assert.deepEqual(byEcosystem.gomod.groups, {'golang-x': {patterns: ['golang.org/x/*']}});
  assert.deepEqual(byEcosystem.npm.groups, {'browser-tooling': {patterns: ['playwright', '@axe-core/playwright']}});
  // A new PostgreSQL major cannot open an existing data directory.
  assert.deepEqual(byEcosystem['docker-compose'].ignore, [{'dependency-name': 'postgres', 'update-types': ['version-update:semver-major']}]);
});

test('Gosec keeps every package below the loader argument boundary without omitting source', async () => {
  const root = path.resolve(__dirname, '..');
  const workflow = parseDocument(await fs.readFile(path.join(root, '.github/workflows/quality.yml'), 'utf8')).toJS();
  const command = workflow.jobs.GOSec.steps.find(step => step.name === 'Scan all application packages through a short source path').run;
  assert.match(command, /mktemp -d \/tmp\/hh\.XXXXXX/);
  assert.match(command, /ln -s "\$GITHUB_WORKSPACE" "\$scan\/s"/);
  assert.match(command, /cd "\$scan\/s"/);
  assert.match(command, /-out="\$GITHUB_WORKSPACE\/gosec\.sarif"/);
  assert.match(command, /\.\/cmd\/\.\.\. \.\/internal\/\.\.\./);
  const directories = ['cmd', 'internal'];
  for (const directory of directories) {
    let bytes = 0;
    for (const entry of await fs.readdir(path.join(root, directory), {withFileTypes: true})) {
      if (entry.isDirectory()) directories.push(directory + '/' + entry.name);
      else if (entry.name.endsWith('.go') && !entry.name.endsWith('_test.go')) bytes += Buffer.byteLength('/tmp/hh.123456/s/' + directory + '/' + entry.name) + 1;
    }
    assert.ok(bytes < 16383, directory + ' exceeds the scanner loader argument bound; update its package loader');
  }
});

async function privateBrowserFixture(t) {
  const root = await fs.mkdtemp(path.join(os.tmpdir(), 'household-browser-root-test-'));
  t.after(async () => {
    if (path.dirname(root) !== os.tmpdir() || !path.basename(root).startsWith('household-browser-root-test-')) throw Error('Unsafe private browser fixture cleanup');
    await fs.rm(root, {recursive: true, force: true});
  });
  return root;
}

test('browser private root preserves the default and uses an existing restricted directory for actual session children', async t => {
  const root = await privateBrowserFixture(t);
  const local = resolveBrowserPrivateRoot(root);
  assert.equal(local, await fs.realpath(path.join(root, '.local')));
  assert.equal(resolveBrowserPrivateRoot(root, ''), local);
  const restricted = path.join(local, 'restricted-run');
  await fs.mkdir(restricted);
  const selected = resolveBrowserPrivateRoot(root, restricted);
  assert.equal(selected, await fs.realpath(restricted));
  const child = await fs.mkdtemp(path.join(selected, 'browser-auth-'));
  await fs.writeFile(path.join(child, 'state.json'), '{"synthetic":true}');
  assert.equal(path.dirname(await fs.realpath(child)), selected);
  assert.equal(await fs.readFile(path.join(child, 'state.json'), 'utf8'), '{"synthetic":true}');
});

test('browser private root rejects missing, file and outside roots without creating an explicit directory', async t => {
  const root = await privateBrowserFixture(t), local = resolveBrowserPrivateRoot(root);
  const missing = path.join(local, 'not-created');
  assert.throws(() => resolveBrowserPrivateRoot(root, missing), /ENOENT/);
  await assert.rejects(fs.stat(missing), {code: 'ENOENT'});
  const file = path.join(local, 'regular-file');
  await fs.writeFile(file, 'synthetic');
  assert.throws(() => resolveBrowserPrivateRoot(root, file), /existing directory/);
  assert.throws(() => resolveBrowserPrivateRoot(root, root), /inside workspace/);
  assert.throws(() => resolveBrowserPrivateRoot(root, 3), /Invalid/);
});

test('browser private root refuses actual junction or symlink escapes from selected and default roots', async t => {
  const root = await privateBrowserFixture(t), local = resolveBrowserPrivateRoot(root);
  const outside = path.join(root, 'outside-local');
  await fs.mkdir(outside);
  const link = path.join(local, 'escape');
  await fs.symlink(outside, link, process.platform === 'win32' ? 'junction' : 'dir');
  assert.throws(() => resolveBrowserPrivateRoot(root, link), /inside workspace/);
  const nested = path.join(root, 'nested-workspace');
  await fs.mkdir(nested);
  await fs.symlink(outside, path.join(nested, '.local'), process.platform === 'win32' ? 'junction' : 'dir');
  assert.throws(() => resolveBrowserPrivateRoot(nested), /leaves the workspace/);
});

test('notification handoff accepts bounded owned files and rejects escaped, aliased and oversized evidence', async t => {
  const {containedFile, boundedJSON} = require('./notification-browser-fixture.cjs');
  const root = await privateBrowserFixture(t), local = resolveBrowserPrivateRoot(root);
  const owned = path.join(local, 'owned');await fs.mkdir(owned);
  const file = path.join(owned, 'fixture.json');await fs.writeFile(file, '{"synthetic":true}');
  assert.equal(containedFile(local, file), await fs.realpath(file));
  assert.deepEqual(boundedJSON(file), {synthetic:true});
  const outside = path.join(root, 'outside');await fs.mkdir(outside);
  const escaped = path.join(outside, 'fixture.json');await fs.writeFile(escaped, '{}');
  assert.throws(() => containedFile(local, escaped), /escapes/);
  const link = path.join(local, 'alias');await fs.symlink(owned, link, process.platform === 'win32' ? 'junction' : 'dir');
  assert.throws(() => containedFile(local, path.join(link, 'fixture.json')), /alias/);
  await fs.writeFile(file, Buffer.alloc((1 << 20) + 1));
  assert.throws(() => boundedJSON(file), /bounded/);
});

test('npm test is the one Node test list and covers every pure test suite exactly once', async () => {
  const root = path.resolve(__dirname, '..');
  const sources = (await fs.readdir(__dirname, {withFileTypes: true}))
    .filter(entry => entry.isFile() && /^[a-z0-9-]+\.test\.cjs$/.test(entry.name))
    .map(entry => 'scripts/' + entry.name).sort();
  assert.ok(sources.length > 0, 'the pure test inventory must not be empty');
  const packageJSON = JSON.parse(await fs.readFile(path.join(root, 'package.json'), 'utf8'));
  const lists = [...packageJSON.scripts.test.matchAll(/^\s*node --test ([^\r\n]+)$/gm)];
  assert.equal(lists.length, 1, 'npm test must have one explicit Node test invocation');
  const paths = lists[0][1].trim().split(/\s+/);
  assert.ok(paths.every(file => /^scripts\/[a-z0-9-]+\.test\.cjs$/.test(file)), 'npm test must name concrete test sources');
  assert.equal(new Set(paths).size, paths.length, 'npm test must not repeat a test source');
  assert.deepEqual(paths.sort(), sources, 'npm test must not omit or invent a pure test suite');
  // Local verification and CI run that list instead of keeping copies of it.
  const verify = await fs.readFile(path.join(root, 'scripts/verify.ps1'), 'utf8');
  const workflow = parseDocument(await fs.readFile(path.join(root, '.github/workflows/quality.yml'), 'utf8'));
  assert.equal(workflow.errors.length, 0, 'quality workflow must be valid YAML');
  const steps = workflow.toJS().jobs.WorkflowAndSecrets.steps;
  for (const [name, text] of [['verify.ps1', verify], ['quality WorkflowAndSecrets', steps.map(step => step.run || '').join('\n')]]) {
    assert.doesNotMatch(text, /\bnode --test\b/, name + ' must not keep its own test list');
    assert.match(text, /^\s*npm test\s*$/m, name + ' must run npm test');
  }
});

test('workflow guard rejects movable tags and privileged PR triggers', () => {
  assert.deepEqual(checkActions(`- uses: actions/checkout@${'a'.repeat(40)} # immutable\n- uses: ./local-action`), []);
  assert.equal(checkActions('- uses: actions/checkout@v6').length, 1);
  assert.equal(checkActions('uses: org/reusable/.github/workflows/check.yml@main').length, 1);
  assert.equal(checkActions('on:\n  pull_request_target:').length, 1);
  assert.equal(checkActions('on: [pull_request_target]').length, 1);
  assert.equal(checkActions('on: pull_request_target').length, 1);
  assert.equal(checkActions('- {uses: actions/checkout@v6}').length, 1);
});

function workflowFixture() {
  return {
    on: ['push', 'pull_request'],
    permissions: {contents: 'read'},
    concurrency: {group: 'checks-${{ github.ref }}', 'cancel-in-progress': true},
    jobs: {Checks: {
      'runs-on': 'ubuntu-latest', 'timeout-minutes': 15,
      steps: [{uses: `actions/checkout@${'a'.repeat(40)}`, with: {'persist-credentials': false}}]
    }}
  };
}

test('workflow policy preserves read-only tokens and removes persisted checkout credentials', () => {
  assert.deepEqual(checkWorkflow(JSON.stringify(workflowFixture())), []);
  for (const permissions of [undefined, 'write-all', {contents: 'write'}, {contents: 'read', 'id-token': 'write'}]) {
    const workflow = workflowFixture();
    workflow.permissions = permissions;
    assert.match(checkWorkflow(JSON.stringify(workflow)).join('\n'), /read-only permissions/);
  }
  const elevated = workflowFixture();
  elevated.jobs.Checks.permissions = {contents: 'read', 'pull-requests': 'write'};
  assert.match(checkWorkflow(JSON.stringify(elevated)).join('\n'), /must not grant write/);
  for (const persist of [undefined, true, 'false']) {
    const workflow = workflowFixture();
    workflow.jobs.Checks.steps[0].with['persist-credentials'] = persist;
    assert.match(checkWorkflow(JSON.stringify(workflow)).join('\n'), /persist-credentials: false/);
  }
});

test('workflow policy rejects unbounded runner jobs and uncancelled superseded checks', () => {
  for (const timeout of [undefined, 0, -1, 361, '15', '${{ inputs.timeout }}']) {
    const workflow = workflowFixture();
    workflow.jobs.Checks['timeout-minutes'] = timeout;
    assert.match(checkWorkflow(JSON.stringify(workflow)).join('\n'), /explicit timeout/);
  }
  for (const concurrency of [undefined, 'checks', {group: ''}, {group: 'checks', 'cancel-in-progress': false}]) {
    const workflow = workflowFixture();
    workflow.concurrency = concurrency;
    assert.match(checkWorkflow(JSON.stringify(workflow)).join('\n'), /cancel superseded/);
  }
  assert.deepEqual(checkWorkflow('name: first\nname: duplicate'), ['Invalid workflow YAML']);
});

const CI_ROLE_SQL = [
  "CREATE ROLE household_owner LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT PASSWORD 'ci-owner-only';",
  "CREATE ROLE household_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT PASSWORD 'ci-app-only';",
  'ALTER DATABASE household_test OWNER TO household_owner;',
  'REVOKE ALL ON DATABASE household_test FROM PUBLIC;',
  'GRANT CONNECT ON DATABASE household_test TO household_app,household_owner;',
  'REVOKE CREATE ON SCHEMA public FROM PUBLIC;',
];

function roleWorkflow(sql, ports = ['127.0.0.1:5432:5432']) {
  const workflow = workflowFixture(), job = workflow.jobs.Checks;
  job.services = {postgres: {image: 'postgres:18-alpine@sha256:' + 'a'.repeat(64), ports}};
  job.steps.push({name: 'Initialize isolated roles', env: {PGPASSWORD: 'ci-database-only'},
    run: "psql -h localhost -U postgres -d household_test -v ON_ERROR_STOP=1 <<'SQL'\n" + sql.join('\n') + '\nSQL\n'});
  return JSON.stringify(workflow);
}

test('workflow policy creates CI database roles exactly like production', async () => {
  const init = await fs.readFile(path.join(__dirname, '..', 'deploy/postgres/init.sh'), 'utf8');
  assert.deepEqual(productionRoleStatements(init), [
    'CREATE ROLE household_owner LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT PASSWORD <password>',
    'CREATE ROLE household_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT PASSWORD <password>',
    'ALTER DATABASE <database> OWNER TO household_owner',
    'REVOKE ALL ON DATABASE <database> FROM PUBLIC',
    'GRANT CONNECT ON DATABASE <database> TO household_app,household_owner',
    'REVOKE CREATE ON SCHEMA public FROM PUBLIC',
  ]);
  assert.deepEqual(checkWorkflow(roleWorkflow(CI_ROLE_SQL)), []);
  const weakened = [
    CI_ROLE_SQL.map(line => line.replace(' NOINHERIT', '')),
    CI_ROLE_SQL.map(line => line.replace('NOCREATEROLE', 'CREATEROLE')),
    [...CI_ROLE_SQL, 'GRANT CREATE ON DATABASE household_test TO household_app;'],
    [...CI_ROLE_SQL].reverse(),
    ...CI_ROLE_SQL.map((_, index) => CI_ROLE_SQL.filter((__, other) => other !== index)),
  ];
  for (const sql of weakened) assert.match(checkWorkflow(roleWorkflow(sql)).join('\n'), /exactly like deploy\/postgres\/init\.sh/);
  const unparsable = JSON.parse(roleWorkflow(CI_ROLE_SQL));
  unparsable.jobs.Checks.steps.at(-1).run = 'psql -c "CREATE ROLE household_app LOGIN"';
  assert.match(checkWorkflow(JSON.stringify(unparsable)).join('\n'), /exactly like deploy\/postgres\/init\.sh/);
});

test('workflow policy publishes CI service ports on loopback only', () => {
  assert.deepEqual(checkWorkflow(roleWorkflow(CI_ROLE_SQL, ['127.0.0.1:55434:5432'])), []);
  for (const ports of [['5432:5432'], ['0.0.0.0:5432:5432'], ['[::]:5432:5432'], [5432], '127.0.0.1:5432:5432', ['127.0.0.1:5432:5432', '5433:5432']]) {
    assert.match(checkWorkflow(roleWorkflow(CI_ROLE_SQL, ports)).join('\n'), /127\.0\.0\.1 only/, JSON.stringify(ports));
  }
});

test('workflow policy requires the files of unconditional artifact uploads', () => {
  const upload = (settings, condition) => {
    const workflow = workflowFixture();
    workflow.jobs.Checks.steps.push({uses: 'actions/upload-artifact@' + 'c'.repeat(40), ...(condition ? {if: condition} : {}), with: {name: 'evidence', path: 'outputs', ...settings}});
    return checkWorkflow(JSON.stringify(workflow)).join('\n');
  };
  assert.equal(upload({'if-no-files-found': 'error'}), '');
  assert.equal(upload({'if-no-files-found': 'error'}, 'always()'), '');
  for (const value of ['warn', 'ignore']) assert.equal(upload({'if-no-files-found': value}, 'failure()'), '', value);
  for (const [settings, condition] of [[{}], [{'if-no-files-found': 'warn'}], [{'if-no-files-found': 'ignore'}], [{}, 'always()'], [{'if-no-files-found': 'fail'}, 'always()']]) {
    assert.match(upload(settings, condition), /if-no-files-found/, JSON.stringify([settings, condition]));
  }
});

test('workflow policy rejects artifact downloads that accept a digest mismatch', () => {
  const download = settings => {
    const workflow = workflowFixture();
    workflow.jobs.Checks.steps.push({uses: 'actions/download-artifact@' + 'd'.repeat(40), with: {name: 'candidate', path: 'outputs', ...settings}});
    return checkWorkflow(JSON.stringify(workflow)).join('\n');
  };
  assert.equal(download({'digest-mismatch': 'error'}), '');
  for (const settings of [{}, {'digest-mismatch': 'warn'}, {'digest-mismatch': 'ignore'}]) assert.match(download(settings), /digest-mismatch: error/, JSON.stringify(settings));
});

test('coverage weights statements and merges duplicate instrumentation', () => {
  const report = summarize('mode: atomic\na/x.go:1.1,2.2 3 0\na/x.go:1.1,2.2 3 2\nb/y.go:1.1,2.2 1 0\n');
  assert.equal(report.percent, 75);
  assert.equal(report.statements, 4);
  assert.equal(report.packages.a.percent, 100);
  assert.equal(report.packages.b.percent, 0);
});

test('workflow policy refuses empty jobs and suppressed check failures', () => {
  for (const jobs of [undefined, {}, [], {Checks: null}]) {
    const workflow = workflowFixture(); workflow.jobs = jobs;
    assert.ok(checkWorkflow(JSON.stringify(workflow)).length > 0);
  }
  for (const value of [true, 'true', '${{ inputs.allow_failure }}']) {
    for (const scope of ['job', 'step']) {
      const workflow = workflowFixture();
      const target = scope === 'job' ? workflow.jobs.Checks : workflow.jobs.Checks.steps[0];
      target['continue-on-error'] = value;
      assert.match(checkWorkflow(JSON.stringify(workflow)).join('\n'), /must not be suppressed/);
    }
  }
});

test('workflow policy requires immutable services and a single Go version source', () => {
  const workflow = workflowFixture(), job = workflow.jobs.Checks;
  for (const image of ['postgres:18-alpine', '${{ inputs.image }}', 'postgres@sha256:123']) {
    job.services = {postgres: {image}};
    assert.match(checkWorkflow(JSON.stringify(workflow)).join('\n'), /SHA-256 digest/);
  }
  job.services.postgres.image = 'postgres:18-alpine@sha256:' + 'a'.repeat(64);
  job.container = 'alpine@sha256:' + 'b'.repeat(64);
  assert.deepEqual(checkWorkflow(JSON.stringify(workflow)), []);
  const setup = {uses: 'actions/setup-go@' + 'a'.repeat(40), with: {'go-version-file': 'go.mod'}};
  job.steps.push(setup);
  assert.deepEqual(checkWorkflow(JSON.stringify(workflow)), []);
  for (const settings of [{}, {'go-version': '1.27.3'}, {'go-version-file': 'go.mod', 'go-version': 'stable'}]) {
    setup.with = settings;
    assert.match(checkWorkflow(JSON.stringify(workflow)).join('\n'), /exclusively from go.mod/);
  }
});

test('required coverage cannot succeed after a failed unit or integration prerequisite', async () => {
  const document = parseDocument(await fs.readFile(path.join(__dirname, '../.github/workflows/quality.yml'), 'utf8')).toJS();
  assert.deepEqual(document.jobs.Coverage.needs, ['Tests', 'UnitTests']);
  const refusal = document.jobs.Coverage.steps[0];
  assert.equal(refusal.if, "${{ needs.Tests.result != 'success' || needs.UnitTests.result != 'success' }}");
  assert.match(refusal.run, /exit 1/);
  const unit = document.jobs.UnitTests.steps.map(step => step.run || '').join('\n');
  assert.match(unit, /go test -p 1 \.\/\.\.\. -count=1 -shuffle=on/);
  assert.match(unit, /check-coverage\.cjs \S+ 14 /);
  const review = document.jobs.GODep.steps.find(step => step.uses?.startsWith('actions/dependency-review-action@'));
  assert.equal(review.if, "github.event_name == 'pull_request'");
  assert.equal(review.with['fail-on-severity'], 'high');
  assert.equal(review.with['comment-summary-in-pr'], 'never');
  assert.ok(document.jobs.WorkflowAndSecrets.steps.some(step => step.run === 'node scripts/check-local-artifacts.cjs --index'));
});
test('coverage fails closed on missing or malformed observations', () => {
  for (const text of ['', 'mode: atomic\n', 'mode: fake\na/x.go:1.1,2.2 1 1', 'mode: atomic\ncorrupt']) assert.throws(() => summarize(text));
  for (const value of ['9'.repeat(400),'9007199254740992']) assert.throws(() => summarize(`mode: atomic\na/x.go:1.1,2.2 ${value} 1\n`), /counts/);
});

async function fixture(t, change = {}) {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'household-oci-test-'));
  t.after(async () => {
    if (path.dirname(dir) !== os.tmpdir() || !path.basename(dir).startsWith('household-oci-test-')) throw Error('Unsafe fixture cleanup');
    await fs.rm(dir, {recursive: true, force: true});
  });
  await fs.mkdir(path.join(dir, 'blobs', 'sha256'), {recursive: true});
  const write = async (value, mediaType = 'application/vnd.oci.image.manifest.v1+json') => {
    const bytes = Buffer.isBuffer(value) ? value : Buffer.from(JSON.stringify(value));
    const hash = createHash('sha256').update(bytes).digest('hex');
    await fs.writeFile(path.join(dir, 'blobs', 'sha256', hash), bytes);
    return {mediaType, digest: 'sha256:' + hash, size: bytes.length};
  };
  const config = await write({os: 'linux', architecture: 'amd64', config: {User: change.user || '10001:10001', Entrypoint: ['household']}});
  const layer = await write(Buffer.from('synthetic image layer'), 'application/vnd.oci.image.layer.v1.tar');
  const image = await write({schemaVersion: 2, config, layers: [layer]});
  const subject = change.emptySubject ? [] : [{name: 'household', digest: {sha256: change.subject || image.digest.slice(7)}}];
  const statement = (predicateType, predicate) => write({_type: 'https://in-toto.io/Statement/v1', subject, predicateType, predicate}, 'application/vnd.in-toto+json');
  const sbom = await statement('https://spdx.dev/Document', change.badSBOM || {spdxVersion: 'SPDX-2.3', packages: [{name: 'household'}]});
  const provenance = await statement('https://slsa.dev/provenance/v0.2', change.badProvenance || {builder: {id: 'test-builder'}, buildType: 'https://mobyproject.org/buildkit@v1'});
  const attestation = await write({schemaVersion: 2, artifactType: 'application/vnd.docker.attestation.manifest.v1+json', subject: change.badSubjectSize ? {...image,size:0} : image, config: await write({}), layers: change.missingSBOM ? [provenance] : [sbom, provenance]});
  await fs.writeFile(path.join(dir, 'oci-layout'), JSON.stringify({imageLayoutVersion: '1.0.0'}));
  await fs.writeFile(path.join(dir, 'index.json'), JSON.stringify({schemaVersion: 2, manifests: [attestation, image, ...(change.duplicateSize ? [{...image,size:0}] : [])]}));
  if (change.tamper) await fs.appendFile(path.join(dir, 'blobs', 'sha256', layer.digest.slice(7)), 'corrupt');
  return dir;
}
test('OCI inspection checks actual image, all digests and attached evidence', async t => {
  const result = await inspect(await fixture(t));
  assert.equal(result.verified, true);
  assert.equal(result.images[0].sbomPackages, 1);
  assert.equal(result.images[0].user, '10001:10001');
});
for (const [name, change, message] of [
  ['corrupt layer', {tamper: true}, /digest or size/],
  ['wrong subject', {subject: 'f'.repeat(64)}, /subject differs/],
  ['empty subject from an untagged export', {emptySubject: true}, /subject differs/],
  ['missing SBOM', {missingSBOM: true}, /no populated SPDX/],
  ['root runtime', {user: '0:0'}, /runtime policy/],
  ['incorrect repeated descriptor size', {duplicateSize:true}, /digest or size/],
  ['incorrect subject descriptor size', {badSubjectSize:true}, /digest or size/],
  ['invalid SBOM structure', {badSBOM:{spdxVersion:'garbage',packages:'not packages'}}, /no populated SPDX/],
  ['invalid provenance structure', {badProvenance:{builder:{}}}, /no build provenance/],
]) test('OCI rejects ' + name, async t => assert.rejects(inspect(await fixture(t, change)), message));

// A throwaway repository with its own empty Git configuration, so user settings
// such as autocrlf, hooks or signing never change what the fixture records.
async function migrationHistory(t) {
  const directory = await fs.mkdtemp(path.join(os.tmpdir(), 'household-migration-guard-'));
  t.after(async () => {
    if (path.dirname(directory) !== os.tmpdir() || !path.basename(directory).startsWith('household-migration-guard-')) throw Error('Unsafe fixture cleanup');
    await fs.rm(directory, {recursive: true, force: true});
  });
  const repo = path.join(directory, 'repo'), migrations = 'internal/database/migrations/core';
  await fs.mkdir(path.join(repo, migrations), {recursive: true});
  await fs.mkdir(path.join(repo, 'deploy'));
  await fs.writeFile(path.join(directory, 'gitconfig'), '');
  const env = {...process.env, GIT_CONFIG_NOSYSTEM: '1', GIT_CONFIG_GLOBAL: path.join(directory, 'gitconfig'),
    GIT_AUTHOR_NAME: 'Fixture', GIT_AUTHOR_EMAIL: 'fixture@example.invalid', GIT_COMMITTER_NAME: 'Fixture', GIT_COMMITTER_EMAIL: 'fixture@example.invalid'};
  delete env.MIGRATION_BASE;
  const git = (args, input) => execFileSync('git', args, {cwd: repo, env, input, encoding: 'utf8', timeout: 10000, maxBuffer: 1024 * 1024, windowsHide: true, stdio: ['pipe', 'pipe', 'pipe']}).trim();
  const write = (name, text) => fs.writeFile(path.join(repo, migrations, name), text);
  // The manifest always matches the working tree, so only the history check can object.
  const commit = async ({add = true} = {}) => {
    const manifest = {};
    for (const name of (await fs.readdir(path.join(repo, migrations))).sort()) {
      manifest['core/' + name] = createHash('sha256').update(await fs.readFile(path.join(repo, migrations, name))).digest('hex');
    }
    await fs.writeFile(path.join(repo, 'deploy/migration-checksums.json'), JSON.stringify(manifest, null, 2) + '\n');
    git(add ? ['add', '--all', '--', 'internal', 'deploy'] : ['add', '--', 'deploy']);
    git(['commit', '--quiet', '--message', 'fixture change']);
  };
  git(['init', '--quiet']);
  await write('000001_init.up.sql', 'CREATE TABLE core.example (id bigint);\n');
  await write('000001_init.down.sql', 'DROP TABLE core.example;\n');
  await commit();
  const base = git(['rev-parse', 'HEAD']);
  const check = () => spawnSync(process.execPath, [path.join(__dirname, 'check-migrations.cjs')], {
    cwd: repo, env: {...env, MIGRATION_BASE: base}, encoding: 'utf8', timeout: 15000, windowsHide: true,
  });
  return {repo, migrations, git, write, commit, check};
}

for (const [name, change] of [
  ['modification', async f => { await f.write('000001_init.up.sql', 'CREATE TABLE core.example (id bigint, note text);\n'); await f.commit(); }],
  ['deletion', async f => { await fs.rm(path.join(f.repo, f.migrations, '000001_init.down.sql')); await f.commit(); }],
  ['rename', async f => { f.git(['mv', f.migrations + '/000001_init.up.sql', f.migrations + '/000002_init.up.sql']); await f.commit(); }],
  ['rename with an edit', async f => {
    f.git(['mv', f.migrations + '/000001_init.up.sql', f.migrations + '/000002_init.up.sql']);
    await f.write('000002_init.up.sql', 'CREATE TABLE core.example (id bigint);\n-- renumbered\n');
    await f.commit();
  }],
  ['type change', async f => {
    // Record a symbolic link in place of the file without needing symlink rights.
    const oid = f.git(['hash-object', '-w', '--stdin'], '000001_init.down.sql');
    f.git(['update-index', '--cacheinfo', '120000,' + oid + ',' + f.migrations + '/000001_init.up.sql']);
    await f.commit({add: false});
  }],
]) test('migration guard rejects a ' + name + ' of a shipped migration', async t => {
  const fixture = await migrationHistory(t);
  await change(fixture);
  const result = fixture.check();
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(result.stderr, /Existing migrations must not be modified/);
  assert.match(result.stderr, /core\/000001_init\.(?:up|down)\.sql/);
});

test('migration guard accepts a change that only adds migrations', async t => {
  const fixture = await migrationHistory(t);
  await fixture.write('000002_note.up.sql', 'ALTER TABLE core.example ADD COLUMN note text;\n');
  await fixture.write('000002_note.down.sql', 'ALTER TABLE core.example DROP COLUMN note;\n');
  await fixture.commit();
  const result = fixture.check();
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /Verified 4 migration checksums and immutable history\./);
});
