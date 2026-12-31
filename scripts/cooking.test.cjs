'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const {remaining,duration,freshTimer,foregroundReference,timerSound,foregroundHandler}=require('../internal/web/static/cooking.js');
test('deadline is an absolute instant through a daylight saving transition',()=>{
 const timer={state:'running',deadline:'2026-10-25T01:30:00Z'};
 assert.equal(remaining(timer,Date.parse('2026-10-25T02:29:59+01:00')),1000);
 assert.equal(remaining(timer,Date.parse('2026-10-25T03:30:00+01:00')),0);
});
test('paused timer preserves milliseconds regardless of device time',()=>{
 const timer={state:'paused',remaining_millis:1234};
 for(const now of [0,Date.parse('2099-01-01')])assert.equal(remaining(timer,now),1234);
 assert.equal(remaining({...timer,state:'done'},0),0);
});
test('countdown rounds remaining fractions upwards and never becomes negative',()=>{
 for(const [input,want] of [[-100,'00:00:00'],[0,'00:00:00'],[1,'00:00:01'],[59999,'00:01:00'],[3600000,'01:00:00'],[86400000,'24:00:00']])assert.equal(duration(input),want);
});

const uuid=n=>'00000000-0000-4000-8000-'+String(n).padStart(12,'0'),scope='a'.repeat(64),due=Date.parse('2026-11-03T12:00:00Z');
const timer=()=>({id:uuid(1),version:2,state:'running',deadline:new Date(due).toISOString()});
const session=()=>({id:uuid(2),state:'active',timers:[timer()]});
const request=()=>({type:'COOKING_PUSH_FOREGROUND',id:uuid(3),auth_scope:scope,expires_at:due/1000+60});
const reference=()=>({id:uuid(3),auth_scope:scope,timer_id:uuid(1),session_id:uuid(2),revision:2,deadline:new Date(due).toISOString(),server_now:new Date(due+1000).toISOString()});
test('timer alert freshness excludes early, paused, done and one-minute-old deadlines',()=>{
 for(const now of [due,due+1,due+59999])assert.equal(freshTimer(timer(),now),true);
 for(const now of [due-1,due+60000,NaN])assert.equal(freshTimer(timer(),now),false);
 for(const changed of [{state:'paused'},{state:'done'},{deadline:null},{deadline:'invalid'}])assert.equal(freshTimer({...timer(),...changed},due),false);
});
test('authenticated foreground reference binds exact account scope, session, timer revision and deadline',()=>{
 assert.equal(foregroundReference(reference(),request(),session()).id,uuid(1));
 for(const change of [{id:uuid(4)},{auth_scope:'b'.repeat(64)},{session_id:uuid(4)},{timer_id:uuid(4)},{revision:3},{revision:1.5},{deadline:new Date(due-1000).toISOString()},{server_now:new Date(due-1).toISOString()},{server_now:new Date(due+60000).toISOString()},{url:'/outside'}])assert.equal(foregroundReference({...reference(),...change},request(),session()),null,JSON.stringify(change));
 for(const state of ['paused','done'])assert.equal(foregroundReference(reference(),request(),{...session(),timers:[{...timer(),state}]}),null);
 assert.equal(foregroundReference(reference(),request(),{...session(),state:'completed'}),null);
 assert.equal(foregroundReference(reference(),{...request(),expires_at:due/1000},session()),null);
 assert.equal(foregroundReference(reference(),{...request(),expires_at:due/1000+61},session()),null);
});
test('foreground reference uses server time despite an arbitrary browser wall-clock jump',()=>{
 const original=Date.now;try{Date.now=()=>Date.parse('2099-01-01');assert.ok(foregroundReference(reference(),request(),session()));Date.now=()=>0;assert.ok(foregroundReference(reference(),request(),session()));}finally{Date.now=original;}
});
function soundFixture(options={}){
 const states=[],contexts=[];let visible=true,played=0,closed=0,stopped=0;
 class Audio {
  constructor(){this.state='suspended';this.currentTime=0;contexts.push(this);}
  async resume(){if(options.resume)await options.resume();if(options.denied)throw Error('permission denied');this.state='running';}
  async close(){closed++;this.state='closed';}
  createGain(){return {gain:{setValueAtTime(){},linearRampToValueAtTime(){}},connect(){},disconnect(){}};}
  createOscillator(){return {frequency:{setValueAtTime(){}},connect(){},disconnect(){},start(){played++;},stop(){stopped++;}};}
 }
 const sound=timerSound(options.missing?null:Audio,()=>visible,state=>states.push(state));
 return {sound,states,contexts,setVisible(value){visible=value;},get played(){return played;},get closed(){return closed;},get stopped(){return stopped;}};
}
test('foreground audio requires an explicit activation and closes rather than silently resuming',async()=>{
 const f=soundFixture();assert.equal(f.sound.play(),false);assert.equal(f.played,0);
 assert.equal(await f.sound.enable(),true);assert.equal(f.sound.enabled,true);assert.equal(f.played,1);
 f.setVisible(false);assert.equal(f.sound.play(),false);f.sound.disable();assert.equal(f.closed,1);assert.equal(f.sound.enabled,false);
 f.setVisible(true);assert.equal(f.sound.play(),false);assert.equal(f.played,1);
 assert.equal(await f.sound.enable(),true);assert.equal(f.played,2);f.sound.disable();
});
test('unavailable or denied audio never reports a played alert',async()=>{
 for(const options of [{missing:true},{denied:true}]){const f=soundFixture(options);assert.equal(await f.sound.enable(),false);assert.equal(f.sound.enabled,false);assert.equal(f.played,0);assert.equal(f.states.at(-1),'unavailable');}
});
test('late audio activation after page hiding cannot revive its disposed context',async()=>{
 let release;const f=soundFixture({resume:()=>new Promise(resolve=>{release=resolve;})}),pending=f.sound.enable();
 f.setVisible(false);f.sound.disable();release();assert.equal(await pending,false);assert.equal(f.played,0);assert.equal(f.sound.enabled,false);assert.equal(f.closed,1);
});
function foregroundFixture(options={}){
 const source={},responses=[],closes=[],reads=[];let current=session(),visible=true,handled=0;
 const handler=foregroundHandler({controller:()=>source,visible:()=>visible,session:()=>current,read:async(id,signal)=>{reads.push({id,signal});return options.read?options.read(id,signal):reference();},handle(){handled++;return options.audible===true;}});
 const event=()=>({source,data:request(),ports:[{postMessage(value){responses.push(value);},close(){closes.push(true);}}]});
 return {handler,event,responses,closes,reads,get handled(){return handled;},setVisible(value){visible=value;},setSession(value){current=value;}};
}
test('foreground handler requests silence only after actual audible handling',async()=>{
 for(const audible of [false,true]){const f=foregroundFixture({audible});await f.handler.receive(f.event());assert.equal(f.handled,1);assert.equal(f.responses[0].handled,audible);assert.equal(f.responses[0].id,uuid(3));assert.equal(f.reads.length,1);assert.equal(f.reads[0].signal.aborted,true);assert.equal(f.closes.length,1);}
});
test('forged worker source and hidden page do not fetch delivery context',async()=>{
 const forged=foregroundFixture();await forged.handler.receive({...forged.event(),source:{}});assert.equal(forged.reads.length,0);
 const hidden=foregroundFixture();hidden.setVisible(false);await hidden.handler.receive(hidden.event());assert.equal(hidden.reads.length,0);
 const invalid=foregroundFixture();await invalid.handler.receive({...invalid.event(),data:{...request(),id:'../../session'}});assert.equal(invalid.reads.length,0);
});
test('foreground request abort, late reply, session replacement and visibility loss cannot emit a tone',async()=>{
 for(const action of ['abort','hidden','session','worker-cancel']){
  let release;const f=foregroundFixture({audible:true,read:()=>new Promise(resolve=>{release=resolve;})}),event=f.event(),pending=f.handler.receive(event);
  if(action==='abort')f.handler.stop();else if(action==='hidden')f.setVisible(false);else if(action==='session')f.setSession(session());else event.ports[0].onmessage({data:{cancel:true}});
  release(reference());await pending;assert.equal(f.handled,0,action);assert.deepEqual(f.responses,[]);assert.equal(f.reads[0].signal.aborted,true);
 }
});
test('foreground lookup has a bounded deadline and one in-flight request',async()=>{
 let release;const f=foregroundFixture({read:()=>new Promise(resolve=>{release=resolve;})}),pending=f.handler.receive(f.event());
 await f.handler.receive(f.event());assert.equal(f.reads.length,1);await pending;assert.equal(f.handled,0);assert.equal(f.reads[0].signal.aborted,true);
 release(reference());await Promise.resolve();assert.deepEqual(f.responses,[]);
});
test('history reload starts at the newest page and only "more" continues from the cursor',async()=>{
 const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/cooking.js'),'utf8'),line=source.split('\n').find(line=>line.trimStart().startsWith('async function loadHistory('));
 assert.ok(line,'History loader exists');
 const requests=[],texts=[],list={children:[],replaceChildren(){this.children=[];},append(node){this.children.push(node);}},more={hidden:true};
 const page=(next,title)=>({items:[{id:title,title,cooked_on:'2026-12-01',actual_servings:'2',author:'Synthetic'}],next});
 const answers=[page('cursor-1','First'),page('cursor-2','Second'),page('','Fresh')];
 const context={historyCursor:'',api:async url=>{requests.push(url);return answers.shift();},$:selector=>({'#cooking-history':list,'#cooking-more':more})[selector],
  document:{createElement:()=>({append(){}})},link:()=>({append(){}}),paragraph:text=>{texts.push(text);return {text};},_householdText_cooking_js:text=>text};
 // The history rows use the shipped date and servings helpers, so the test loads them instead of stubbing them.
 const helpers=source.split('\n').filter(text=>/^\s*(?:const civilDay=|function portions\()/.test(text));assert.equal(helpers.length,2,'History display helpers exist');
 vm.createContext(context);vm.runInContext(helpers.join('\n')+'\n'+line+'\nthis.loadHistory=loadHistory;',context);
 await context.loadHistory();await context.loadHistory(true);await context.loadHistory();
 assert.deepEqual(requests,['/api/v1/cooking/history','/api/v1/cooking/history?before=cursor-1','/api/v1/cooking/history']);
 assert.equal(list.children.length,1);assert.equal(more.hidden,true);
 assert.ok(texts.some(text=>text.startsWith('2026-12-01 · 2 Portionen · Synthetic')),'A history row names its date, servings and author');
});

// Found by review: a saved session that is no longer active settles an unclear finish, so its "repeat it" error goes;
// any other error stays.
test('a finished saved session clears only the unclear-finish error', async () => {
  const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
  const lines = fs.readFileSync(path.join(__dirname, '../internal/web/static/cooking.js'), 'utf8').split('\n');
  const pick = prefix => lines.find(line => line.trimStart().startsWith(prefix));
  const source = [pick('function error('), pick('async function loadSession(')];
  assert.ok(source.every(Boolean), 'error and loadSession exist');
  for (const finishError of [true, false]) {
    const elements = {};
    const $ = selector => elements[selector] || (elements[selector] = {hidden: true, textContent: '', dataset: {}, focus() {}, replaceChildren() {}});
    const context = {$, kind: 'session', rid: 'r1', loadEpoch: 0, locked: false, pageActive: true, session: null, needsRefresh: true, unclearFinish: {key: 'k'},
      clockBase: null, progressDirty: true, performance, renderSession() {}, api: async () => ({state: 'completed', server_time: '2026-12-29T05:00:00Z'})};
    vm.createContext(context);
    vm.runInContext(source.join('\n') + '\nthis.error = error; this.loadSession = loadSession;', context);
    context.error(finishError ? 'Fehler. Die erste Übermittlung bleibt unklar. Wiederhole sie gleich noch einmal.' : 'Timer konnte nicht gespeichert werden.');
    if (finishError) $('#cooking-error').dataset.finish = '';
    await context.loadSession();
    assert.equal(context.unclearFinish, null);
    assert.equal($('#cooking-error').hidden, finishError, finishError ? 'the settled finish error is gone' : 'another error stays');
  }
});

// Found by review: after a confirmed finish could not reload, a later successful load (such as the page's lifecycle
// refresh) clears that error, while the refresh button is hidden again; an unrelated error stays.
test('a successful load clears the finish reload error', async () => {
  const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
  const lines = fs.readFileSync(path.join(__dirname, '../internal/web/static/cooking.js'), 'utf8').split('\n');
  const pick = prefix => lines.find(line => line.trimStart().startsWith(prefix));
  const source = [pick('function error('), pick('function finishReloadFailed('), pick('async function loadSession(')];
  assert.ok(source.every(Boolean), 'error, finishReloadFailed and loadSession exist');
  for (const reloadError of [true, false]) {
    const elements = {};
    const $ = selector => elements[selector] || (elements[selector] = {hidden: true, textContent: '', dataset: {}, focus() {}, replaceChildren() {}});
    const context = {$, kind: 'session', rid: 'r1', loadEpoch: 0, locked: false, pageActive: true, session: null, needsRefresh: false, unclearFinish: null,
      clockBase: null, progressDirty: false, performance, renderSession() {}, _householdText_cooking_js: text => text, api: async () => ({state: 'completed', server_time: '2026-12-29T05:00:00Z'})};
    vm.createContext(context);
    vm.runInContext(source.join('\n') + '\nthis.error = error; this.finishReloadFailed = finishReloadFailed; this.loadSession = loadSession;', context);
    if (reloadError) context.finishReloadFailed(); else context.error('Timer konnte nicht gespeichert werden.');
    await context.loadSession();
    assert.equal($('#cooking-error').hidden, reloadError, reloadError ? 'the finish reload error is gone after a successful load' : 'another error stays');
  }
});

// Found by review: a reload that settles the first finish while its repeat is in flight makes the repeat's later
// failure irrelevant, so it shows no "still unclear" error; without such a reload the error is shown.
test('a repeat failing after a reload settled the finish shows no unclear error', async () => {
  const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
  const lines = fs.readFileSync(path.join(__dirname, '../internal/web/static/cooking.js'), 'utf8').split('\n');
  const start = lines.findIndex(line => line.trimStart().startsWith('async function repeatFinish('));
  const end = lines.findIndex((line, index) => index > start && line === '  }');
  assert.ok(start >= 0 && end > start, 'repeatFinish exists');
  for (const settledMeanwhile of [true, false]) {
    const errors = [];
    const element = {hidden: true, dataset: {}, textContent: '', focus() {}, replaceChildren() {}, remove() {}};
    const context = {unclearFinish: {url: '/x', key: 'k', body: '{}'}, busy: false, locked: false, setBusy() {}, csrf: () => 't',
      $: () => element, document: {querySelector: () => null},
      error: message => errors.push(message), _householdText_cooking_js: text => text,
      HouseholdPending: {outcome: () => 'failed'},
      api: async () => { if (settledMeanwhile) context.unclearFinish = null; throw Object.assign(Error('Serverfehler.'), {status: 503}); }};
    vm.createContext(context);
    vm.runInContext(lines.slice(start, end + 1).join('\n') + '\nthis.repeatFinish = repeatFinish;', context);
    await context.repeatFinish();
    assert.equal(errors.length, settledMeanwhile ? 0 : 1, settledMeanwhile ? 'a settled finish shows no repeat error' : 'an unsettled finish reports the failed repeat');
  }
});
