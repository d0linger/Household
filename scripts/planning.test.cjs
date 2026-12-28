'use strict';
const {test}=require('node:test');const assert=require('node:assert/strict');
const {amount,shifted,display,participantCount,portionImpact,comparison}=require('../internal/web/static/planning.js');
for(const[name,raw,base,servings,want]of[
 ['exact large','9007199254.740993','2','4','18014398509.481986'],
 ['third','100.000001','3','1','≈ 33.333334'],
 ['tiny positive','0.000001','1000000','0.000001','<0.000001'],
 ['unknown',null,'3','1','Menge offen'],
 ['comma','1,25','2,5','5','2.5'],
 ['invalid source','NaN','2','1','Menge prüfen'],
 ['zero base','1','0','1','Menge prüfen'],
 ['invalid precision','1','2','0.0000001','Menge prüfen'],
 ['zero portions','1','2','0','Menge prüfen'],
])test(name,()=>assert.equal(amount(raw,base,servings),want));
test('week changes preserve calendar dates across DST and year boundaries',()=>{
 assert.equal(shifted('2026-03-25',7),'2026-04-01');assert.equal(shifted('2026-10-22',7),'2026-10-29');assert.equal(shifted('2026-12-29',7),'2027-01-05');assert.equal(shifted('2028-02-27',3),'2028-03-01');
});
test('display retains all significant digits without numeric conversion',()=>{
 assert.equal(display('9007199254.740993'),'9007199254.740993');assert.equal(display('2.500000'),'2.5');assert.equal(display('100.000000'),'100');assert.equal(display('0.000001'),'0.000001');
});

test('participant preview is bounded, canonical and never a fractional guest count',()=>{
 const a='aaaaaaaa-0000-4000-8000-000000000001',b='bbbbbbbb-0000-4000-8000-000000000002';
 assert.equal(participantCount([a,b],'3'),'5');assert.equal(participantCount([],'0'),'0');assert.equal(participantCount([a],'100'),'101');
 for(const [ids,guests]of [[[a,a],'0'],[[a,a.toUpperCase()],'0'],[['invalid'],'1'],[Array(101).fill(a),'1'],[[],'101'],[[],'-1'],[[],'0.5'],[[],''],[[],null]])assert.equal(participantCount(ids,guests),null);
});

test('conflict comparison identifies participants, guests and component portion modes',()=>{
 const current={title:'Abendessen',planned_on:'2026-10-26',meal_slot:'dinner',kind:'recipe',status:'planned',servings:'2.000000',servings_mode:'participants',guest_count:1,participants:[{name:'Gespeicherte Person',active:false}]};
 const text=comparison(current,[{title:'Beilage',source_revision:1,base_servings:'1',servings:'2',servings_mode:'meal',prep_minutes:null,cook_minutes:10}]);
 assert.ok(text.includes('Portionsmodus: Teilnehmer und Gäste'));assert.ok(text.includes('Gäste: 1'));assert.ok(text.includes('Gespeicherte Person (nicht mehr aktiv)'));assert.ok(text.includes('Mit Mahlzeit verknüpft'));
});

test('portion impact compares exact values without float rounding or formatting-only changes',()=>{
 const old={id:'one',title:'Hauptgericht',servings:'9007199254.740993',servings_mode:'meal'};
 assert.deepEqual(portionImpact([old],[{...old,servings:'9007199254,740993'}]),[]);
 const result=portionImpact([old],[{...old,servings:'9007199254.740992'}]);
 assert.equal(result.length,1);assert.ok(result[0].includes('Gespeichert: 9007199254.740993 Portionen'));assert.ok(result[0].includes('Entwurf: 9007199254.740992 Portionen'));
});

test('portion impact names mode changes, new and removed components and invalid quantities',()=>{
 const old={id:'one',title:'Beilage',servings:'1.000000',servings_mode:'independent'};
 const changed=portionImpact([old],[{...old,servings:'1',servings_mode:'meal'}]);assert.equal(changed.length,1);assert.ok(changed[0].includes('Gespeichert: 1 Portion (eigene Portionen)'));assert.ok(changed[0].includes('Entwurf: 1 Portion (mit Mahlzeit verknüpft)'));
 const replaced=portionImpact([old],[{title:'Neue Beilage',servings:''}]);assert.equal(replaced.length,2);assert.ok(replaced[0].includes('Neu im Entwurf. Entwurf: Menge prüfen'));assert.ok(replaced[1].includes('Im Entwurf entfernt.'));
});

test('a stalled older week request does not hold back the automatic refresh after a newer one finished',async()=>{
 const source=require('node:fs').readFileSync(require('node:path').join(__dirname,'../internal/web/static/planning.js'),'utf8').split('\n');
 const declaration=source.find(line=>line.trimStart().startsWith('let weekTicket=')),loader=source.find(line=>line.trimStart().startsWith('async function loadWeek(date){'));
 assert.ok(declaration&&loader,'Week request state and loader exist');
 const answers=[],rendered=[];
 const context={pid:'00000000-0000-4000-8000-000000000001',notificationLocked:false,notifications:null,extensions:null,draft:null,start:'2026-12-21',week:null,
  api:()=>new Promise(resolve=>answers.push(resolve)),renderWeek:()=>rendered.push(context.week.days[0]),
  location:{href:'http://localhost/m/planning'},URL,history:{replaceState(){}},encodeURIComponent,status(){},_householdText_planning_js:text=>text};
 const vm=require('node:vm');vm.createContext(context);
 vm.runInContext(declaration+'\n'+loader+'\nthis.loadWeek=loadWeek;this.loading=()=>weekLoading;',context);
 const older=context.loadWeek('2026-12-14'),newer=context.loadWeek('2026-12-28');
 assert.equal(context.loading(),true,'The newest request holds back the refresh while it runs');
 answers[1]({days:['2026-12-28']});await newer;
 assert.equal(context.loading(),false,'The refresh is free once the newest request finished, although the older one still runs');
 answers[0]({days:['2026-12-14']});await older;
 assert.equal(context.loading(),false);
 assert.deepEqual(rendered,['2026-12-28'],'Only the newest answer renders');
});
test('A superseded first week load stops the initializer, so a meal link never opens without a week',async()=>{
 const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/planning.js'),'utf8').split('\n');
 const load=lines.find(line=>line.trimStart().startsWith('async function loadWeek(')),init=lines.find(line=>line.trimStart().startsWith('(async()=>{try{')&&line.includes('loadWeek(start)'));
 assert.ok(load&&init,'planning.js has the week load and the initializer');
 const answers=[],opened=[],errors=[],statuses=[];
 const context=vm.createContext({notificationLocked:false,notifications:null,extensions:null,weekTicket:0,weekLoading:false,week:null,start:'2026-12-21',pid:'plan-1',URL,
  api:url=>new Promise(resolve=>answers.push({url,resolve})),renderWeek(){},history:{replaceState(){}},location:{href:'https://household.invalid/m/planning/plan-1'},
  root:{dataset:{meal:'meal-1'}},weekShown:false,status:text=>statuses.push(text),error:message=>errors.push(message),_householdText_planning_js:text=>text});
 context.openMeal=async()=>{opened.push(context.week);};
 const settle=async()=>{for(let turn=0;turn<20;turn++)await new Promise(resolve=>setImmediate(resolve));};
 vm.runInContext(load+'\n'+init,context);
 const user=context.loadWeek('2026-12-28');
 const week=day=>({days:[day],meals:[{id:'meal-1',version:1}],plan:{version:1}});
 answers[0].resolve(week('2026-12-21'));await settle();
 assert.equal(answers.length,2,'The superseded initializer requests no meal');assert.deepEqual(opened,[]);
 answers[1].resolve(week('2026-12-28'));await user;await settle();
 assert.equal(context.start,'2026-12-28');assert.deepEqual(opened,[]);assert.deepEqual(errors,[]);
 assert.deepEqual(statuses,['Sieben Tage, gemeinsame Mahlzeiten und unabhängig bestätigte Rezeptstände.'],'The replacement week ends the startup loading message');
});
test('A refresh that a newer one supersedes leaves the conflict review to that newer load',async()=>{
 const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/planning.js'),'utf8').split('\n');
 const load=lines.find(line=>line.trimStart().startsWith('async function loadWeek(')),complete=lines.find(line=>line.trimStart().startsWith('async function completeReview(')),handler=lines.find(line=>line.trimStart().startsWith("$('#planning-refresh').addEventListener('click',"));
 assert.ok(load&&complete&&handler,'planning.js has the week load, the review completion and the refresh handler');
 const answers=[],statuses=[],errors=[];let click=null;
 const context=vm.createContext({notificationLocked:false,notifications:null,extensions:null,weekTicket:0,weekLoading:false,weekShown:true,week:null,start:'2026-12-21',pid:'plan-1',URL,
  busy:false,uncertain:false,needsReview:true,reviewWanted:false,setBusy(){},async reviewCurrent(){},
  api:url=>new Promise((resolve,reject)=>answers.push({url,resolve,reject})),renderWeek(){},history:{replaceState(){}},location:{href:'https://household.invalid/m/planning/plan-1'},
  $:()=>({addEventListener:(type,handler)=>{click=handler;}}),status:text=>statuses.push(text),error:message=>errors.push(message),_householdText_planning_js:text=>text});
 const settle=async()=>{for(let turn=0;turn<20;turn++)await new Promise(resolve=>setImmediate(resolve));};
 vm.runInContext(load+'\n'+complete+'\n'+handler,context);
 const first=click(),second=click();
 answers[0].reject(new Error('Netzwerk weg'));await first;await settle();
 assert.equal(context.needsReview,true,'A superseded failed refresh keeps the conflict review');assert.deepEqual(statuses,[]);assert.deepEqual(errors,[]);
 answers[1].reject(new Error('Netzwerk weg'));await second;await settle();
 assert.equal(context.needsReview,true,'A failed newest refresh keeps it as well');assert.deepEqual(errors,['Netzwerk weg']);assert.deepEqual(statuses,[]);
});
test('A refresh that a week change supersedes completes its conflict review after that week loads',async()=>{
 // Found by review: the requested review carries over to the newest load that applies.
 const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/planning.js'),'utf8').split('\n'),find=start=>lines.find(line=>line.trimStart().startsWith(start));
 const parts=[find('async function loadWeek('),find('async function completeReview('),find("$('#planning-refresh').addEventListener('click',"),find("for(const[id,offset]of [['previous',-7],['next',7]])")];
 assert.ok(parts.every(Boolean),'planning.js has the load, review completion, refresh and week navigation');
 const answers=[],statuses=[],errors=[],handlers={};let reviews=0;
 const context=vm.createContext({notificationLocked:false,notifications:null,extensions:null,weekTicket:0,weekLoading:false,weekShown:true,week:null,start:'2026-12-21',pid:'plan-1',URL,
  busy:false,uncertain:false,needsReview:true,reviewWanted:false,setBusy(){},async reviewCurrent(){reviews++;},shifted:(day,offset)=>offset>0?'2026-12-28':'2026-12-14',
  api:url=>new Promise((resolve,reject)=>answers.push({url,resolve,reject})),renderWeek(){},history:{replaceState(){}},location:{href:'https://household.invalid/m/planning/plan-1'},
  $:id=>({addEventListener:(type,handler)=>{handlers[id]=handler;}}),status:text=>statuses.push(text),error:message=>errors.push(message),_householdText_planning_js:text=>text});
 const settle=async()=>{for(let turn=0;turn<20;turn++)await new Promise(resolve=>setImmediate(resolve));};
 vm.runInContext(parts.join('\n'),context);
 const refresh=handlers['#planning-refresh'](),next=handlers['#planning-next']();
 const week=day=>({days:[day],meals:[],plan:{version:1}});
 answers[0].resolve(week('2026-12-21'));await refresh;await settle();
 assert.equal(reviews,0,'The superseded refresh does not review');assert.equal(context.needsReview,true);
 answers[1].resolve(week('2026-12-28'));await next;await settle();
 assert.equal(reviews,1,'The week that applies completes the requested review');assert.equal(context.needsReview,false);assert.deepEqual(errors,[]);
 assert.deepEqual(statuses,['Gespeicherter Plan geladen. Dein Mahlzeitenentwurf bleibt erhalten.']);
 const previous=handlers['#planning-previous']();answers[2].resolve(week('2026-12-21'));await previous;await settle();
 assert.equal(reviews,1,'A later week change does not review again');
});
test('A failed refresh keeps its conflict review for the next week that loads',async()=>{
 // Found by review: the request waits for the next load that applies, also after the refresh itself failed.
 const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/planning.js'),'utf8').split('\n'),find=start=>lines.find(line=>line.trimStart().startsWith(start));
 const parts=[find('async function loadWeek('),find('async function completeReview('),find("$('#planning-refresh').addEventListener('click',"),find("for(const[id,offset]of [['previous',-7],['next',7]])")];
 assert.ok(parts.every(Boolean));
 const answers=[],errors=[],handlers={};let reviews=0;
 const context=vm.createContext({notificationLocked:false,notifications:null,extensions:null,weekTicket:0,weekLoading:false,weekShown:true,week:null,start:'2026-12-21',pid:'plan-1',URL,
  busy:false,uncertain:false,needsReview:true,reviewWanted:false,setBusy(){},async reviewCurrent(){reviews++;},shifted:()=>'2026-12-28',
  api:url=>new Promise((resolve,reject)=>answers.push({url,resolve,reject})),renderWeek(){},history:{replaceState(){}},location:{href:'https://household.invalid/m/planning/plan-1'},
  $:id=>({addEventListener:(type,handler)=>{handlers[id]=handler;}}),status(){},error:message=>errors.push(message),_householdText_planning_js:text=>text});
 vm.runInContext(parts.join('\n'),context);
 const refresh=handlers['#planning-refresh']();answers[0].reject(new Error('Netzwerk weg'));await refresh;
 assert.deepEqual(errors,['Netzwerk weg']);assert.equal(reviews,0);
 const next=handlers['#planning-next']();answers[1].resolve({days:['2026-12-28'],meals:[],plan:{version:1}});await next;
 assert.equal(reviews,1,'The next week that loads completes the review');assert.equal(context.needsReview,false);
});
test('A failed startup week load ends the loading message',async()=>{
 // Found by review: only the error region describes the failure; the loading status does not stay.
 const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/planning.js'),'utf8').split('\n');
 const load=lines.find(line=>line.trimStart().startsWith('async function loadWeek(')),init=lines.find(line=>line.trimStart().startsWith('(async()=>{try{if(!await loadWeek(start))return;'));
 assert.ok(load&&init,'planning.js has the week load and the initializer');
 const statuses=['Woche wird geladen …'],errors=[];
 const context=vm.createContext({notificationLocked:false,notifications:null,extensions:null,weekTicket:0,weekLoading:false,weekShown:false,week:null,start:'2026-12-21',pid:'plan-1',URL,
  api:async()=>{throw new Error('Netzwerk weg');},root:{dataset:{}},status:text=>statuses.push(text),error:message=>errors.push(message),_householdText_planning_js:text=>text});
 vm.runInContext(load+'\n'+init,context);
 for(let turn=0;turn<20;turn++)await new Promise(resolve=>setImmediate(resolve));
 assert.deepEqual(errors,['Netzwerk weg']);assert.equal(statuses.at(-1),'','The loading message is gone');
});
test('A review completed by a week change keeps the lock of a write that started during the load',async()=>{
 // Found by review: completing the review must not release an active write.
 const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/planning.js'),'utf8').split('\n'),find=start=>lines.find(line=>line.trimStart().startsWith(start));
 const parts=[find('async function loadWeek('),find('async function completeReview('),find("$('#planning-refresh').addEventListener('click',"),find("for(const[id,offset]of [['previous',-7],['next',7]])")];
 assert.ok(parts.every(Boolean));
 const answers=[],handlers={};let reviews=0;
 const context=vm.createContext({notificationLocked:false,notifications:null,extensions:null,weekTicket:0,weekLoading:false,weekShown:true,week:null,start:'2026-12-21',pid:'plan-1',URL,
  busy:false,uncertain:false,needsReview:false,reviewWanted:false,async reviewCurrent(){reviews++;},shifted:()=>'2026-12-28',
  api:url=>new Promise((resolve,reject)=>answers.push({url,resolve,reject})),renderWeek(){},history:{replaceState(){}},location:{href:'https://household.invalid/m/planning/plan-1'},
  $:id=>({addEventListener:(type,handler)=>{handlers[id]=handler;}}),status(){},error(){},_householdText_planning_js:text=>text});
 vm.runInContext('function setBusy(value){busy=value;}\n'+parts.join('\n'),context);
 const refresh=handlers['#planning-refresh'](),next=handlers['#planning-next']();
 context.busy=true;
 answers[0].resolve({days:['2026-12-21'],meals:[],plan:{version:1}});await refresh;
 answers[1].resolve({days:['2026-12-28'],meals:[],plan:{version:1}});await next;
 assert.equal(reviews,1);assert.equal(context.busy,true,'The write that started during the load still holds the lock');
});
test('A successful save retires a review request that its own week load superseded',async()=>{
 // Found by review: the request must not survive to compare a later, unrelated draft.
 const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/planning.js'),'utf8'),first=source.indexOf(' async function perform('),last=source.indexOf('\n }\n',first);
 assert.ok(first>=0&&last>first,'planning.js has perform');
 const context=vm.createContext({busy:false,extensionLocked:false,notificationLocked:false,writable:true,needsReview:false,reviewWanted:true,notifications:null,generation:1,pending:null,uncertain:false,start:'2026-12-21',pid:'plan-1',
  crypto:{randomUUID:()=>'00000000-0000-4000-8000-000000000001'},setBusy(){},$:()=>({hidden:true}),csrf:()=>'token',api:async()=>({meal_id:'meal-1'}),loadWeek:async()=>undefined,
  clearEditor(){},status(){},error(){},root:{querySelector:()=>null},draft:null,_householdText_planning_js:text=>text});
 vm.runInContext(source.slice(first,last+3),context);
 assert.equal(await context.perform({action:'save'}),true);
 assert.equal(context.reviewWanted,false,'The saved draft takes its review request with it');
});
test('A comparison that arrives after its draft closed or changed is dropped',async()=>{
 // Found by review: the comparison belongs to the draft it was asked for.
 const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
 const line=fs.readFileSync(path.join(__dirname,'../internal/web/static/planning.js'),'utf8').split('\n').find(line=>line.trimStart().startsWith('async function reviewCurrent('));
 assert.ok(line,'planning.js has reviewCurrent');
 const answers=[],errors=[],shown={};
 const context=vm.createContext({draft:{id:'meal-1',participants:[],components:[]},currentReview:null,pid:'plan-1',api:()=>new Promise((resolve,reject)=>answers.push({resolve,reject})),
  $:id=>shown[id]||(shown[id]={hidden:true,textContent:''}),comparison:()=>'Vergleich',mealFields:()=>({}),error:message=>errors.push(message),_householdText_planning_js:text=>text});
 vm.runInContext(line,context);
 const closed=context.reviewCurrent();context.draft=null;answers[0].resolve({id:'meal-1',components:[]});await closed;
 assert.equal(context.currentReview,null);assert.equal(shown['#planning-conflict']?.hidden??true,true,'No comparison for a closed draft');
 context.draft={id:'meal-2',participants:[],components:[]};const replaced=context.reviewCurrent();context.draft={id:'meal-3',participants:[],components:[]};answers[1].reject(new Error('Netzwerk weg'));await replaced;
 assert.deepEqual(errors,[],'A failure for a replaced draft is not shown');
});
