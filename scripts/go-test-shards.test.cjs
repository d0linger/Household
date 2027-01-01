'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const {parse} = require('yaml');
const {REQUIRED_FILES, REQUIRED_SECURITY, controlledSourceInventory, validateControlledInventory} = require('./controlled-test-inventory.cjs');
const {SHARDS, SETTINGS, sha, canonical, identity, shardFor, jsonLines, discoverEvents, makeInventory, validateInventory, exactPattern, discoveryEnvironment, discoveryArguments, validateBuildParity, executionArguments, ExecutionLedger} = require('./run-go-test-shard.cjs');
const {parseCoverage, validateAndMerge} = require('./merge-go-test-shards.cjs');

function fixture() {
  const packages = ['household/internal/a', 'household/internal/b', 'household/internal/web'];
  const controlled = REQUIRED_FILES.map((file,index)=>({path:file,sha256:'d'.repeat(64),package:'household/internal/web',tests:file.endsWith('/notification_security_delivery_integration_test.go')?[...REQUIRED_SECURITY]:['TestControlledFixture'+index]}));
  const bucketNames = new Map();
  for (let index = 0; bucketNames.size < SHARDS && index < 10000; index++) {
    const name = 'TestCase' + index;
    bucketNames.set(shardFor(name), name);
  }
  assert.equal(bucketNames.size, SHARDS);
  const names = [...bucketNames.values()].concat(['FuzzExactAmount', 'ExampleExactAmount']);
  const events = [];
  for (const pkg of packages) {
    events.push({Action: 'start', Package: pkg});
    for (const name of pkg === packages[0] ? names : pkg === packages[2] ? controlled.flatMap(file=>file.tests) : [names[0]]) events.push({Action: 'output', Package: pkg, Output: name + '\n'});
    events.push({Action: 'pass', Package: pkg});
  }
  const discovery = discoverEvents(events);
  const manifest = [{path: 'internal/a/a.go', sha256: 'a'.repeat(64)}, {path: 'internal/b/b.go', sha256: 'b'.repeat(64)}, ...controlled.map(({path,sha256})=>({path,sha256}))];
  const source = {commit: 'c'.repeat(40), dirty: false, module: 'household', manifest, digest: sha(canonical(manifest))};
  const inventory = makeInventory(discovery, source, {version: 'go1.27.3', os: 'linux', arch: 'amd64', cgo: '1'}, controlled);
  const lines = events => events.map(canonical).join('\n') + '\n';
  const artifacts = Array.from({length: SHARDS}, (_, shard) => {
    const tests = [];
    for (const pkg of packages) {
      tests.push({Action: 'start', Package: pkg});
      for (const item of inventory.tests.filter(item => item.shard === shard && item.package === pkg)) {
        tests.push({Action: 'run', Package: pkg, Test: item.name});
        tests.push({Action: 'run', Package: pkg, Test: item.name + '/boundary'});
        tests.push({Action: 'pass', Package: pkg, Test: item.name + '/boundary'});
        tests.push({Action: 'pass', Package: pkg, Test: item.name});
      }
      tests.push({Action: 'pass', Package: pkg});
    }
    const artifact = {inventory: canonical(inventory) + '\n', discovery: lines(events), tests: lines(tests),
      coverage: `mode: atomic\nhousehold/internal/a/a.go:1.1,2.2 2 ${shard === 0 ? '9007199254740993' : '0'}\nhousehold/internal/b/b.go:1.1,2.2 1 ${shard === 1 ? '9' : '0'}\n`};
    artifact.result = canonical({schema: 1, shard, shards: SHARDS, exitCode: 0, inventoryDigest: inventory.digest, sourceDigest: source.digest, commit: source.commit,
      passed: inventory.tests.filter(item => item.shard === shard).map(identity).sort(), inventorySha256: sha(artifact.inventory), discoverySha256: sha(artifact.discovery), testsSha256: sha(artifact.tests), coverageSha256: sha(artifact.coverage)}) + '\n';
    return artifact;
  });
  return {inventory, source, artifacts};
}

function rebind(artifact) {
  const result = JSON.parse(artifact.result);
  result.inventorySha256 = sha(artifact.inventory);
  result.discoverySha256 = sha(artifact.discovery);
  result.testsSha256 = sha(artifact.tests);
  result.coverageSha256 = sha(artifact.coverage);
  artifact.result = canonical(result) + '\n';
}

test('name hashing keeps identical package-local registrations together and exact regex never matches prefixes', () => {
  const {inventory} = fixture();
  const sameName = inventory.tests.find(item => inventory.tests.some(other => other.name === item.name && other.package !== item.package)).name;
  const repeated = inventory.tests.filter(item => item.name === sameName);
  assert.equal(repeated.length, 2);
  for (const item of repeated) assert.equal(item.shard, repeated[0].shard);
  for (let shard = 0; shard < SHARDS; shard++) {
    const regex = new RegExp(exactPattern(inventory, shard), 'u');
    for (const item of inventory.tests) {
      assert.equal(regex.test(item.name), item.shard === shard);
      assert.equal(regex.test(item.name + 'Extra'), false);
      assert.equal(regex.test('Prefix' + item.name), false);
    }
  }
});

test('discovery extracts actual listed Test/Fuzz/Example names and refuses test execution, duplicates or incomplete packages', () => {
  const {inventory, artifacts} = fixture();
  const events = jsonLines(artifacts[0].discovery);
  assert.equal(discoverEvents(events).tests.length, inventory.tests.length);
  assert.ok(inventory.tests.some(item => item.name.startsWith('Fuzz')));
  assert.ok(inventory.tests.some(item => item.name.startsWith('Example')));
  assert.throws(() => discoverEvents(events.concat([{Action: 'run', Package: inventory.packages[0], Test: 'TestRan'}])), /ran/);
  assert.throws(() => discoverEvents(events.concat([{Action: 'output', Package: inventory.tests[0].package, Output: inventory.tests[0].name + '\n'}])), /Duplicate/);
  assert.throws(() => discoverEvents(events.filter(event => event.Action !== 'pass')), /Incomplete/);
  assert.throws(() => jsonLines('{bad JSON'), /Malformed/);
});

test('discovery strips database authority without mutating the integration execution environment', () => {
  const before = {HOUSEHOLD_REQUIRE_INTEGRATION: '1', HOUSEHOLD_TEST_OWNER_URL: 'synthetic-owner', HOUSEHOLD_TEST_APP_URL: 'synthetic-app', HOUSEHOLD_DATABASE_URL: 'synthetic-runtime', PATH: 'unchanged'};
  const result = discoveryEnvironment(before);
  assert.equal(before.HOUSEHOLD_REQUIRE_INTEGRATION, '1');
  assert.equal(result.HOUSEHOLD_REQUIRE_INTEGRATION, '0');
  for (const name of ['HOUSEHOLD_TEST_OWNER_URL', 'HOUSEHOLD_TEST_APP_URL', 'HOUSEHOLD_DATABASE_URL']) assert.equal(result[name], '');
  assert.equal(result.PATH, before.PATH);
});

test('execution preserves race, sequential packages, full internal coverage, shuffle and the bounded sixty-minute package budget', () => {
  const {inventory} = fixture();
  const args = executionArguments(inventory, 0, 'outputs/qa/shard-0/coverage.out');
  assert.equal(args[0], 'test');
  for (const argument of ['-race', '-tags=integration,testtools', '-shuffle=on', '-coverpkg=./internal/...', '-covermode=atomic', '-count=1', '-timeout=60m', '-json', './...']) assert.ok(args.includes(argument), argument);
  assert.equal(args[args.indexOf('-p') + 1], '1');
  assert.equal(args[args.indexOf('-run') + 1], exactPattern(inventory, 0));
  assert.equal(SETTINGS.timeout, '60m');
});

test('registration discovery uses the execution race build selection and fails closed if race-only cases could disappear', () => {
  const {inventory} = fixture();
  const listing = discoveryArguments(), execution = executionArguments(inventory, 0, 'outputs/qa/coverage.out');
  assert.equal(listing[listing.indexOf('-list') + 1], '.');
  assert.doesNotThrow(() => validateBuildParity(listing, execution));
  // A //go:build race file participates only when -race is present. Otherwise
  // a self-consistent inventory could silently omit every such test.
  assert.throws(() => validateBuildParity(listing.filter(value => value !== '-race'), execution), /race build selection/);
  assert.throws(() => validateBuildParity(listing.map(value => value === '-tags=integration,testtools' ? '-tags=testtools' : value), execution), /build selection/);
  assert.throws(() => validateBuildParity(listing, execution.filter(value => value !== '-race')), /build selection/);
  assert.throws(() => validateBuildParity(listing.map(value => value === '-tags=integration,testtools' ? '-tags=integration' : value), execution), /build selection/);
});

test('controlled census requires all reviewed files and security mains in actual Go registration', () => {
  const {inventory, source} = fixture();
  const controlled = inventory.controlled;
  assert.equal(validateControlledInventory(controlled, source, inventory.tests), controlled.flatMap(file=>file.tests).length);
  assert.throws(()=>validateControlledInventory(controlled.slice(1), source, inventory.tests), /inventory missing/);
  const security = controlled.find(file=>file.path.endsWith('/notification_security_delivery_integration_test.go'));
  assert.deepEqual(security.tests, REQUIRED_SECURITY);
  assert.throws(()=>validateControlledInventory(controlled, source, inventory.tests.filter(test=>test.name!==REQUIRED_SECURITY[0])), /actual registration/);
  const omitted=controlled.map(file=>file===security?{...file,tests:['TestOtherSecurity']}:file);
  assert.throws(()=>validateControlledInventory(omitted,source,[...inventory.tests,{package:security.package,name:'TestOtherSecurity'}]),/coverage was omitted/);
  assert.throws(()=>validateControlledInventory(controlled.map((file,index)=>index?file:{...file,sha256:'f'.repeat(64)}),source,inventory.tests),/source identity/);
});

test('controlled source census discovers future tagged files and refuses source drift or weakened tags', () => {
  const path=require('node:path'),root=path.resolve('synthetic-controlled-inventory');
  const file='internal/web/future_controlled_test.go',body=Buffer.from('//go:build integration && testtools\npackage web\nfunc TestFutureControlled(t *testing.T) {}\n');
  const source={module:'household',manifest:[{path:file,sha256:sha(body)}]};
  const read=filename=>{assert.equal(filename,path.join(root,file));return body;};
  assert.deepEqual(controlledSourceInventory(root,source,read),[{path:file,sha256:sha(body),package:'household/internal/web',tests:['TestFutureControlled']}]);
  assert.throws(()=>controlledSourceInventory(root,{...source,manifest:[{path:file,sha256:'0'.repeat(64)}]},read),/changed/);
  const weak=Buffer.from(body.toString().replace('integration && testtools','testtools'));
  assert.throws(()=>controlledSourceInventory(root,{...source,manifest:[{path:file,sha256:sha(weak)}]},()=>weak),/both explicit build tags/);
  const {inventory,source:fullSource,artifacts}=fixture();
  const changed=inventory.controlled.concat([{path:file,sha256:sha(body),package:'household/internal/web',tests:['TestFutureControlled']}]);
  assert.throws(()=>validateAndMerge(artifacts,fullSource,changed),/census differs/);
});

test('the execution ledgers of all shards merge exactly once into presence-only coverage without losing large atomic counter precision', () => {
  const {source, inventory, artifacts} = fixture();
  const merged = validateAndMerge(artifacts, source);
  assert.equal(merged.summary.mainCount, inventory.tests.length);
  assert.equal(merged.summary.coverage.percent, 100);
  assert.equal(merged.profile, 'mode: set\nhousehold/internal/a/a.go:1.1,2.2 2 1\nhousehold/internal/b/b.go:1.1,2.2 1 1\n');
  assert.ok(artifacts[0].coverage.includes('9007199254740993'));
  assert.equal(merged.summary.gitDirty, false);
});

test('merger refuses missing, duplicate or failed shard artifacts', () => {
  const {artifacts, source} = fixture();
  assert.throws(() => validateAndMerge(artifacts.slice(1), source), /Exactly 24 complete shard artifacts/);
  const duplicated = artifacts.slice();
  duplicated[5] = duplicated[0];
  assert.throws(() => validateAndMerge(duplicated, source), /duplicate/);
  const failed = artifacts.map(item => ({...item}));
  const result = JSON.parse(failed[0].result);
  result.exitCode = 1;
  failed[0].result = canonical(result);
  assert.throws(() => validateAndMerge(failed, source), /failed/);
});

test('merger reads each shard profile once, so the hashed bytes are the parsed bytes', () => {
  const {artifacts, source} = fixture();
  const reads = new Array(artifacts.length).fill(0);
  const lazy = artifacts.map((artifact, index) => {
    const {coverage, ...rest} = artifact;
    return Object.defineProperty(rest, 'coverage', {enumerable: true, get() { reads[index]++; return coverage; }});
  });
  validateAndMerge(lazy, source);
  assert.deepEqual(reads, new Array(artifacts.length).fill(1));
});

for (const field of ['inventory', 'discovery', 'tests', 'coverage']) test('merger rejects changed ' + field + ' bytes even when semantically harmless', () => {
  const {artifacts, source} = fixture();
  artifacts[0][field] += '\n';
  assert.throws(() => validateAndMerge(artifacts, source), /hash/);
});

test('merger rejects different commit, source, target, inventory or claimed passes', () => {
  const {artifacts, source} = fixture();
  assert.throws(() => validateAndMerge(artifacts, {...source, commit: 'd'.repeat(40)}), /checkout/);
  const changed = JSON.parse(artifacts[1].inventory);
  changed.go.os = 'windows';
  const {digest, ...body} = changed;
  changed.digest = sha(canonical(body));
  artifacts[1].inventory = canonical(changed);
  rebind(artifacts[1]);
  assert.throws(() => validateAndMerge(artifacts, source), /differ/);
  const second = fixture();
  const result = JSON.parse(second.artifacts[0].result);
  result.passed = [];
  second.artifacts[0].result = canonical(result);
  assert.throws(() => validateAndMerge(second.artifacts, second.source), /passing identities/);
});

for (const action of ['skip', 'fail']) test('execution rejects ' + action + ' for a nested case, even with an otherwise passing main', () => {
  const {inventory, artifacts} = fixture();
  const event = jsonLines(artifacts[0].tests).find(item => item.Test?.includes('/'));
  const ledger = new ExecutionLedger(inventory, 0);
  ledger.accept({Action: 'run', Package: event.Package, Test: event.Test.split('/')[0]});
  assert.throws(() => ledger.accept({...event, Action: action}), /failed or skipped/);
});

test('a failed test names its package, test and action, so a shard log shows which one failed', () => {
  const {inventory, artifacts} = fixture();
  const event = jsonLines(artifacts[0].tests).find(item => item.Test?.includes('/'));
  const ledger = new ExecutionLedger(inventory, 0);
  ledger.accept({Action: 'run', Package: event.Package, Test: event.Test.split('/')[0]});
  assert.throws(() => ledger.accept({...event, Action: 'fail'}), error => error.message === `Test/subtest failed or skipped: ${event.Package}/${event.Test} (fail)`);
  assert.throws(() => new ExecutionLedger(inventory, 0).accept({Action: 'fail', Package: event.Package}), error => error.message === `Go package failed: ${event.Package}`);
});

test('execution refuses missing, duplicate, unexpected and unassigned registrations', () => {
  const {inventory, artifacts, source} = fixture();
  const events = jsonLines(artifacts[0].tests);
  const run = events.find(event => event.Action === 'run' && !event.Test.includes('/'));
  const ledger = new ExecutionLedger(inventory, 0);
  ledger.accept(run);
  assert.throws(() => ledger.accept(run), /Duplicate/);
  assert.throws(() => ledger.accept({...run, Test: 'TestUnregistered'}), /Unexpected/);
  const other = inventory.tests.find(item => item.shard !== 0);
  assert.throws(() => ledger.accept({Action: 'run', Package: other.package, Test: other.name}), /unassigned/);
  artifacts[0].tests = events.filter(event => !(event.Action === 'pass' && event.Test === run.Test)).map(canonical).join('\n') + '\n';
  rebind(artifacts[0]);
  assert.throws(() => validateAndMerge(artifacts, source), /terminal pass/);
});

test('no-test parent packages can skip while their distinct child packages contain assigned mains', () => {
  const {inventory, artifacts} = fixture();
  const expanded = makeInventory({packages: ['household/internal', ...inventory.packages], tests: inventory.tests}, inventory.source, inventory.go, inventory.controlled);
  const ledger = new ExecutionLedger(expanded, 0);
  ledger.accept({Action: 'skip', Package: 'household/internal'});
  for (const event of jsonLines(artifacts[0].tests)) ledger.accept(event);
  assert.equal(ledger.finish().length, inventory.tests.filter(item => item.shard === 0).length);
});

test('claimed inventory cannot omit a main present in the actual discovered registration list', () => {
  const {artifacts, source} = fixture();
  const removed = JSON.parse(artifacts[0].inventory);
  removed.tests = removed.tests.filter(test=>test.name!=='FuzzExactAmount');
  const {digest, ...body} = removed;
  removed.digest = sha(canonical(body));
  for (const artifact of artifacts) {
    artifact.inventory = canonical(removed);
    const result = JSON.parse(artifact.result);
    result.inventoryDigest = removed.digest;
    artifact.result = canonical(result);
    rebind(artifact);
  }
  assert.throws(() => validateAndMerge(artifacts, source), /discovery differs/);
});

test('coverage definitions and source bindings must match across all shards', () => {
  const {artifacts, source, inventory} = fixture();
  artifacts[5].coverage = artifacts[5].coverage.replace('1.1,2.2 2', '1.1,3.2 2');
  rebind(artifacts[5]);
  assert.throws(() => validateAndMerge(artifacts, source), /definitions differ/);
  assert.throws(() => parseCoverage('mode: atomic\nother/internal/a/a.go:1.1,2.2 1 1\n', inventory), /source file/);
  assert.throws(() => parseCoverage('mode: atomic\nhousehold/internal/missing.go:1.1,2.2 1 1\n', inventory), /source file/);
  assert.throws(() => parseCoverage('mode: set\nhousehold/internal/a/a.go:1.1,2.2 1 1\n', inventory), /atomic/);
  assert.throws(() => parseCoverage('mode: atomic\n', inventory), /Empty/);
});

test('coverage rejects malformed counters, changed statement counts and invalid coordinates', () => {
  const {inventory} = fixture();
  for (const count of ['-1', '1.5', '1e3', '01', '18446744073709551616']) assert.throws(() => parseCoverage(`mode: atomic\nhousehold/internal/a/a.go:1.1,2.2 2 ${count}\n`, inventory), /counter/);
  assert.throws(() => parseCoverage('mode: atomic\nhousehold/internal/a/a.go:1.1,2.2 2 1\nhousehold/internal/a/a.go:1.1,2.2 3 0\n', inventory), /definition/);
  assert.throws(() => parseCoverage('mode: atomic\nhousehold/internal/a/a.go:0.1,2.2 2 1\n', inventory), /coordinates/);
});

test('inventory digest binds source files, compiler target and command settings', () => {
  const {inventory} = fixture();
  for (const mutate of [value => { value.source.manifest[0].sha256 = '0'.repeat(64); }, value => { value.go.version = 'go1.28.0'; }, value => { value.settings.timeout = 'unbounded'; }, value => { value.tests[0].shard = 99; }]) {
    const value = JSON.parse(canonical(inventory));
    mutate(value);
    assert.throws(() => validateInventory(value), /digest|settings/);
  }
});

test('quality workflow runs each of the 24 isolated shards once, twelve at a time, and validates complete artifacts before fifty-five-percent coverage and HTML', () => {
  const workflow = parse(fs.readFileSync('.github/workflows/quality.yml', 'utf8'));
  const tests = workflow.jobs.Tests, coverage = workflow.jobs.Coverage;
  assert.equal(SHARDS, 24);
  // The order only decides which shards start first; every one of them has to be there, and only once.
  assert.deepEqual([...tests.strategy.matrix.shard].sort((a, b) => a - b), Array.from({length: SHARDS}, (_, index) => index));
  assert.equal(tests.strategy['max-parallel'], 12);
  assert.match(tests.steps.find(step=>step.name==='Discover and run one deterministic shard with race detection').run, /matrix\.shard }}" 24 /);
  assert.equal(tests.strategy['fail-fast'], false);
  assert.equal(tests['timeout-minutes'], 75);
  assert.ok(!tests.steps.some(step=>(step.run||'').includes('run-shopping-push-testtools.cjs')));
  assert.ok(!tests.steps.some(step=>step.with?.name==='shopping-controlled-push'));
  assert.ok(!tests.steps.some(step=>(step.run||'').includes('go vet')), 'tagged vet runs once in GOLint, not per shard');
  assert.ok(workflow.jobs.GOLint.steps.some(step=>(step.run||'')==='go vet -tags=integration,testtools ./...'));
  assert.match(workflow.jobs.UnitTests.steps.map(step=>step.run||'').join('\n'), /check-coverage\.cjs outputs\/qa\/unit\/coverage\.out 14 /);
  assert.equal(tests.services.postgres.env.POSTGRES_DB, 'household_test');
  assert.equal(tests.env.HOUSEHOLD_REQUIRE_INTEGRATION, '1');
  assert.ok(tests.env.HOUSEHOLD_TEST_OWNER_URL.includes('household_owner:'));
  assert.ok(tests.env.HOUSEHOLD_TEST_APP_URL.includes('household_app:'));
  assert.deepEqual(coverage.needs, ['Tests', 'UnitTests']);
  const commands = coverage.steps.map(step => step.run || '').join('\n');
  assert.ok(commands.indexOf('merge-go-test-shards.cjs') < commands.indexOf('check-coverage.cjs'));
  assert.match(commands, /check-coverage\.cjs outputs\/qa\/coverage\.out 55 /);
  assert.match(commands, /go tool cover -html=outputs\/qa\/coverage\.out/);
  const download = coverage.steps.find(step => step.uses?.startsWith('actions/download-artifact@'));
  assert.match(download.uses, /@[a-f0-9]{40}$/);
  assert.equal(download.with['merge-multiple'], false);
  assert.equal(download.with['digest-mismatch'], 'error');
});
const path = require('node:path');
const os = require('node:os');
const {spawnSync} = require('node:child_process');

test('runner CLI accepts only the canonical index of a shard and the exact shard count', () => {
 const script=path.resolve('scripts/run-go-test-shard.cjs');
 const env={...process.env};delete env.HOUSEHOLD_REQUIRE_INTEGRATION;delete env.HOUSEHOLD_TEST_OWNER_URL;delete env.HOUSEHOLD_TEST_APP_URL;
 const run=(index,count=String(SHARDS))=>spawnSync(process.execPath,[script,index,count,path.resolve('outputs/never-created-shard-cli')],{encoding:'utf8',env});
 for(const index of Array.from({length:SHARDS},(_,n)=>String(n))){const result=run(index);assert.equal(result.status,1);assert.match(result.stderr,/Required isolated integration authority is missing/);}
 for(const index of ['-1','-0',String(SHARDS),'99','00','01','1.0','1e1',' 1','1 ','+1','0x1','','NaN'])assert.match(run(index).stderr,/Usage:/);
 for(const count of ['6','12','16','024','24.0'])assert.match(run('10',count).stderr,/Usage:/);
});

test('merge CLI validates the real artifact directories of all shards including multi-digit indices', t => {
 const root=fs.mkdtempSync(path.join(os.tmpdir(),'household-shards-'));
 t.after(()=>{assert.equal(path.dirname(path.resolve(root)),path.resolve(os.tmpdir()));assert.match(path.basename(root),/^household-shards-/);fs.rmSync(root,{recursive:true,force:true});});
 const input=path.join(root,'outputs','shards'),output=path.join(root,'outputs','merged');
 const {source,artifacts}=fixture();
 for(let index=0;index<SHARDS;index++){
  const dir=path.join(input,'go-test-shard-'+index);fs.mkdirSync(dir,{recursive:true});
  for(const [key,name]of Object.entries({inventory:'inventory.json',result:'result.json',discovery:'discovery.jsonl',tests:'tests.jsonl',coverage:'coverage.out'}))fs.writeFileSync(path.join(dir,name),artifacts[index][key]);
 }
 const script=path.resolve('scripts/merge-go-test-shards.cjs');
 const run=()=>spawnSync(process.execPath,[script,input,output,source.commit],{cwd:root,encoding:'utf8'});
 // A valid synthetic artifact set advances to the real checkout check. This
 // fixture deliberately contains no source checkout and cannot qualify as CI.
 let result=run();assert.equal(result.status,1);assert.match(result.stderr,/ENOENT.*cmd/);assert.doesNotMatch(result.stderr,/shard artifact directories/);
 const tenth=path.join(input,'go-test-shard-10'),renamed=path.join(input,'go-test-shard-010');
 fs.renameSync(tenth,renamed);assert.match(run().stderr,/Missing or unexpected shard artifact directories/);fs.renameSync(renamed,tenth);
 const identityFile=path.join(tenth,'result.json'),identityResult=JSON.parse(fs.readFileSync(identityFile));
 fs.writeFileSync(identityFile,JSON.stringify({...identityResult,shard:1}));assert.match(run().stderr,/directory\/shard identity differs/);fs.writeFileSync(identityFile,JSON.stringify(identityResult));
 fs.mkdirSync(path.join(input,'go-test-shard-'+SHARDS));assert.match(run().stderr,/Missing or unexpected shard artifact directories/);
});

test('evidence of an earlier partition into six or sixteen shards cannot qualify', () => {
 const {inventory}=fixture();
 for(const patch of [{shards:6},{shards:16},{algorithm:'sha256-name-first32-mod6-v1'},{algorithm:'sha256-name-first32-mod16-v1'}]){
  const changed={...inventory,...patch};const {digest,...body}=changed;changed.digest=sha(canonical(body));
  assert.throws(()=>validateInventory(changed),/Unsupported shard inventory/);
 }
});
