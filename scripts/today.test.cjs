'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const {safeURL,sectionModel,dayLabel}=require('../internal/web/static/today.js');
test('Today rejects external, protocol-relative and control-character destinations',()=>{
 for(const value of ['https://evil.invalid','//evil.invalid','/\\evil.invalid','javascript:alert(1)','/x\nLocation:evil',null,{}])assert.equal(safeURL(value),'/notifications');
 assert.equal(safeURL('/m/recipes/cooking/123?x=1'),'/m/recipes/cooking/123?x=1');
});
test('Today keeps partial errors and disabled modules empty, never retaining supplied stale data',()=>{
 const old=[{title:'private old title',url:'/notifications'}];
 for(const state of ['error','disabled','loading',null])assert.deepEqual(sectionModel({state,items:old},6),{state:state==='disabled'?'disabled':'error',items:[],more:false});
 assert.equal(sectionModel({state:'ready',items:null},6).state,'error');
});
test('Today bounds response items, preserves literal text and validates links',()=>{
 const input={state:'ready',items:Array.from({length:20},()=>({title:'<img onerror=alert(1)>',url:'//evil.invalid',meta:'<b>literal</b>',read:false}))};
 const model=sectionModel(input,3);assert.equal(model.items.length,3);assert.equal(model.more,true);assert.equal(model.items[0].title,'<img onerror=alert(1)>');assert.equal(model.items[0].url,'/notifications');assert.equal(model.items[0].read,false);
 assert.equal(sectionModel({state:'ready',items:[null,{title:3,url:'/'}]},6).items.length,0);
});
test('Today displays the server household civil day without device-timezone drift',()=>{
 assert.match(dayLabel('2026-03-29','en'),/Sunday.*29|Sunday.*March/);
 assert.match(dayLabel('2026-10-25','de'),/Sonntag.*25/);
 for(const value of ['',null,'2026-02-30','2026-11-11T23:00:00Z','2026-1-01'])assert.equal(dayLabel(value,'de'),'');
});

test('Progress only describes a complete, authorized set of due tasks',()=>{
 const {taskProgress}=require('../internal/web/static/today.js'),rows=n=>({state:'ready',items:Array(n),more:false});
 assert.deepEqual(taskProgress(rows(3),rows(1)),{done:1,total:4,percent:25});
 for(const pair of [[rows(0),rows(0)],[rows(1),{...rows(1),more:true}],[{state:'disabled'},rows(1)],[rows(1),{state:'error'}]])assert.equal(taskProgress(...pair),null);
});

test('"Heute erledigt" counts the completed tasks and marks a cut list',()=>{
 const {completedLabel}=require('../internal/web/static/today.js');
 assert.equal(completedLabel({state:'ready',items:Array(2),more:false}),'Heute erledigt (2)');
 assert.equal(completedLabel({state:'ready',items:Array(6),more:true}),'Heute erledigt (6+)');
});

test('Only overdue tasks carry the overdue mark into the model',()=>{
 const model=sectionModel({state:'ready',items:[{title:'Late',url:'/m/chores/workspace/work/x',overdue:true},{title:'Today',url:'/m/chores/workspace/work/y'},{title:'Odd',url:'/m/chores/workspace/work/z',overdue:'yes'}]},6);
 assert.deepEqual(model.items.map(item=>item.overdue),[true,false,false]);
});

test('Today displays only authorized local preview routes and retains exact minor-unit strings',()=>{
 const base={title:'Lunch',url:'/m/recipes/recipes',minor:'9007199254740993'};
 const model=image=>sectionModel({state:'ready',items:[{...base,image}]},1).items[0];
 assert.equal(model('/attachments/0b422a51-7ed0-4026-9ac3-258942d990a9/preview').minor,base.minor);
 assert.match(model('/attachments/0b422a51-7ed0-4026-9ac3-258942d990a9/preview').image,/^\/attachments\//);
 for(const url of ['//other.invalid/pic','data:image/png,sample','/attachments/private/original'])assert.equal(model(url).image,'');
});

test('Today names the household zone only when it differs from the device zone (F-N12)',()=>{
 const {dateLine}=require('../internal/web/static/today.js');
 assert.equal(dateLine('Donnerstag, 24. Dezember','Europe/Vienna','Europe/Vienna'),'Donnerstag, 24. Dezember');
 assert.equal(dateLine('Donnerstag, 24. Dezember','Europe/Vienna','America/New_York'),'Donnerstag, 24. Dezember · Europe/Vienna');
 assert.equal(dateLine('Donnerstag, 24. Dezember','',''),'Donnerstag, 24. Dezember');
 assert.equal(dateLine('','Europe/Vienna','UTC'),'');
});

test('Today offers a direct completion only for writers on simple, unblocked tasks (decision 1)',()=>{
 const {taskAction}=require('../internal/web/static/today.js');
 const id='0b6f1d1e-1111-4222-8333-444455556666',url='/m/chores/workspace/work/'+id;
 const model=sectionModel({state:'ready',generation:5,items:[
  {id,title:'Simple',url,version:2,required_open:0,prerequisites_met:true},
  {id,title:'Steps',url,version:2,required_open:1,prerequisites_met:true},
  {id,title:'Blocked',url,version:2,required_open:0,prerequisites_met:false},
  {id,title:'Withheld',url},
  {id:'../x',title:'Bad id',url,version:2,required_open:0,prerequisites_met:true},
  {id,title:'Strings',url,version:'2',required_open:'0',prerequisites_met:'true'}]},6);
 assert.equal(model.generation,5);
 const [simple,steps,blocked,withheld,bad,strings]=model.items;
 assert.equal(simple.requiredOpen,0);assert.equal(simple.prerequisitesMet,true);
 assert.equal(taskAction(simple,5,true),'complete');
 assert.equal(taskAction(simple,5,false),'view','readers only view');
 assert.equal(taskAction(simple,null,true),'view','no generation, no direct write');
 assert.equal(taskAction(steps,5,true),'work');
 assert.equal(taskAction(blocked,5,true),'view');
 assert.equal(taskAction(withheld,5,true),'view','missing facts are not completable');
 assert.equal(bad.id,'');assert.equal(taskAction(bad,5,true),'view');
 assert.equal(strings.version,null);assert.equal(strings.requiredOpen,null);assert.equal(strings.prerequisitesMet,null);assert.equal(taskAction(strings,5,true),'view');
 for(const generation of [-1,0,1.5,'5',undefined])assert.equal(sectionModel({state:'ready',generation,items:[]},6).generation,null);
});

// Found by review: the second click of a double click on "Rückgängig" lands on the restored "Erledigt"; it must not
// schedule the completion again, while a deliberate later completion still works.
test('a double click on "Rückgängig" does not complete the task again', () => {
  const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
  const lines = fs.readFileSync(path.join(__dirname, '../internal/web/static/today.js'), 'utf8').split('\n');
  const block = prefix => { const start = lines.findIndex(line => line.trimStart().startsWith(prefix)); const end = lines.findIndex((line, index) => index >= start && (line === '  }' || index === start && line.trimEnd().endsWith('}'))); return start >= 0 && end >= start ? lines.slice(start, end + 1).join('\n') : ''; };
  const source = [block('function hold('), block('function cancel('), block('function undo(')];
  assert.ok(source.every(Boolean), 'hold, cancel and undo exist');
  let now = 1000;
  const context = {held: new Map(), undoneAt: new Map(), canWrite: true, holdFor: 10000, performance: {now: () => now}, taskRow: () => null,
    paintTask() {}, announce() {}, tr: text => text, setTimeout: () => 1, clearTimeout() {}, crypto: {randomUUID: () => 'k'}, send() {}, JSON, Promise};
  vm.createContext(context);
  vm.runInContext(source.join('\n') + '\nthis.hold = hold; this.undo = undo;', context);
  const item = {id: 't1', title: 'Synthetic', version: '1'};
  context.hold(item, 1);
  now += 500;
  context.undo(context.held.get('t1'));
  assert.equal(context.held.size, 0, 'the undo cancels the waiting completion');
  now += 100;
  context.hold(item, 1);
  assert.equal(context.held.size, 0, 'the second click of the double click schedules nothing');
  now += 400;
  context.hold(item, 1);
  assert.equal(context.held.size, 1, 'a deliberate completion afterwards is scheduled');
});
