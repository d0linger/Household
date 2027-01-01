'use strict';
const {test}=require('node:test'),assert=require('node:assert/strict');
const quick=require('../internal/web/static/pantry-priority.js');
const lot=(facts={})=>({id:'11111111-1111-4111-8111-111111111111',version:3,product_version:4,location_version:5,movement_count:2,stock:'500.000000',unit:'g',integer_quantities:false,product_archived:false,location_archived:false,use_by_on:null,best_before_on:'2027-01-10',opening_hint_on:'',...facts});
const measure=(quantity,unit)=>String(Number(quantity))+' '+unit,unit=code=>code==='piece'?'Stück':code;
const saved={movement_id:'22222222-2222-4222-8222-222222222222',stock_after:'250.000000',movement_count:3},current={id:lot().id,stock:'350.000000',movement_count:3};

test('a row offers all of the stock and an exact half',()=>{
 assert.deepEqual(quick.offers(lot(),'2026-12-31'),{all:'500.000000',half:'250.000000'});
 assert.deepEqual(quick.offers(lot({stock:'0.000003'}),'2026-12-31'),{all:'0.000003',half:''},'Half of an odd micro-unit is no exact amount');
 assert.deepEqual(quick.offers(lot({stock:'3.000000',unit:'piece',integer_quantities:true}),'2026-12-31'),{all:'3.000000',half:''},'Half of an odd number of pieces is no whole piece');
 assert.deepEqual(quick.offers(lot({stock:'4.000000',unit:'piece',integer_quantities:true}),'2026-12-31'),{all:'4.000000',half:'2.000000'});
});
test('a row without bookable stock offers nothing',()=>{
 for(const facts of [{stock:'0.000000'},{stock:'-1.000000'},{stock:'0.500000',unit:'piece',integer_quantities:true},{product_archived:true},{location_archived:true}])assert.equal(quick.offers(lot(facts),'2026-12-31'),null,JSON.stringify(facts));
});
test('a lot past any of its dates keeps the reviewed way',()=>{
 for(const kind of ['use_by_on','opening_hint_on','best_before_on']){
  assert.equal(quick.offers(lot({best_before_on:null,[kind]:'2026-12-30'}),'2026-12-31'),null,kind+' before today');
  assert.ok(quick.offers(lot({best_before_on:null,[kind]:'2026-12-31'}),'2026-12-31'),kind+' today');
 }
 assert.equal(quick.offers(lot({use_by_on:'2027-02-01',best_before_on:'2026-12-30'}),'2026-12-31'),null,'One past date is enough');
 assert.ok(quick.offers(lot({best_before_on:null}),'2026-12-31'),'An unknown date is not a past date');
 assert.equal(quick.past(lot({best_before_on:null}),'2026-12-31'),false);
});
test('a list left open overnight follows the household day, and an earlier device clock does not turn it back',()=>{
 const zone='Europe/Vienna';
 assert.equal(quick.day('2026-12-31',zone,new Date('2026-12-31T22:59:59Z')),'2026-12-31');
 assert.equal(quick.day('2026-12-31',zone,new Date('2026-12-31T23:00:00Z')),'2027-01-01','Midnight in the household, not on the device');
 assert.equal(quick.day('2026-12-31',zone,new Date('2026-12-01T12:00:00Z')),'2026-12-31');
 assert.equal(quick.day('2026-12-31','No/Zone',new Date('2027-01-05T12:00:00Z')),'2026-12-31','Without a usable zone the day of the list stays');
});
test('the time follows the server, whatever the device does to its own clock',()=>{
 const hour=36e5,day=24*hour,server=Date.parse('2026-12-31T12:00:00Z'),told=(wrong=0)=>({server,clock:server+wrong,running:5000}),after=(passed,{wrong=0,set=0,slept=0}={})=>({clock:server+wrong+set+passed,running:5000+passed-slept});
 const passed=(from,now)=>quick.time(from,now).getTime()-server;
 assert.equal(passed(told(),after(day)),day);
 for(const wrong of [-3*day,3*day])assert.equal(passed(told(wrong),after(day,{wrong})),day,'A clock that is wrong all the time');
 assert.equal(passed(told(3*day),after(day,{wrong:3*day,set:-3*day})),day,'A clock that was ahead and is set right meanwhile');
 assert.equal(passed(told(),after(day,{slept:20*hour})),day,'Running time that stands still while the device sleeps');
 assert.ok(passed(told(-3*day),after(day,{wrong:-3*day,set:3*day}))>=day,'A clock set forward never turns the day back');
 assert.equal(quick.time(null,after(day)).getTime(),server+day,'Without an answer that tells the time the device has to do');
});
test('hours that pass while the device sleeps and its clock is set right are known to the server only',()=>{
 const hour=36e5,server=Date.parse('2027-01-01T22:00:00Z'),last=lot({best_before_on:'2027-01-01'}),offered=(told,now)=>quick.offers(last,quick.day('2027-01-01','Europe/Vienna',quick.time(told,now)));
 // Three days ahead when the list was read. Four hours later neither clock of the device has moved on.
 const now={clock:server+4*hour,running:5000};
 assert.ok(offered({server,clock:server+72*hour,running:5000},now),'The row still shows its choices, and the server has to refuse them');
 assert.equal(offered({server:server+4*hour,...now},now),null,'The next answer that tells the time ends them');
});
test('an own amount is checked against the shown stock before anything is sent',()=>{
 assert.equal(quick.own(' 1,25 ',lot({stock:'3.000000',unit:'l'}),measure,unit),'1.250000');
 assert.equal(quick.own('500',lot(),measure,unit),'500.000000');
 assert.throws(()=>quick.own('  ',lot(),measure,unit),{message:'Bitte eine Menge eintragen.'});
 assert.throws(()=>quick.own('501',lot(),measure,unit),{message:'Es sind nur 500 g da.'});
 assert.throws(()=>quick.own('1,5',lot({stock:'3.000000',unit:'piece',integer_quantities:true}),measure,unit),{message:'Nur ganze Stück.'});
 for(const raw of ['0','-1','abc','0.0000001','1e2'])assert.throws(()=>quick.own(raw,lot(),measure,unit),undefined,raw);
});
test('an own amount that may hold a thousands separator is asked about before it is booked',()=>{
 const flour=lot({stock:'2000.000000'}),amount=raw=>quick.own(raw,flour,measure,unit);
 assert.throws(()=>amount('1.500'),{message:'„1.500“ kann 1500 g oder 1.5 g heißen. Bitte ohne Punkt eintragen.'});
 for(const [raw,quantity] of [['1500','1500.000000'],['1,500','1.500000'],['1.5','1.500000'],['0.250','0.250000'],['1.2500','1.250000']])assert.equal(amount(raw),quantity,raw);
 globalThis.HouseholdI18n={language:()=>'en',t:(source,...args)=>source.replace(/%s/g,()=>args.shift())};
 try{assert.throws(()=>amount('1,500'),/^Error: „1,500“ kann 1500 g oder 1.5 g/);assert.equal(amount('1.500'),'1.500000');}
 finally{delete globalThis.HouseholdI18n;}
});
test('a long label is shortened at a word in names, and never inside a character',()=>{
 assert.equal(quick.brief(' Angebrochener\nBeutel '),'Angebrochener Beutel');
 assert.equal(quick.brief('Angebrochener Beutel '.repeat(10)),'Angebrochener Beutel Angebrochener Beutel Angebrochener…');
 assert.equal(quick.brief('🥫'.repeat(80)),'🥫'.repeat(57)+'…');
 assert.equal(quick.brief('🥫'.repeat(60)),'🥫'.repeat(60),'Nothing is missing, so nothing says so');
});
test('a request names the facts the row shows, and booking and undo differ only in their detail',()=>{
 const facts={generation:7,lot_version:3,product_version:4,location_version:5,movement_count:2,balance:'500.000000'};
 assert.deepEqual(JSON.parse(quick.body(lot(),7,'consume',{mode:'half',quantity:'',pack_id:'',pack_version:0})),{...facts,action:'consume',mode:'half',quantity:'',pack_id:'',pack_version:0});
 assert.deepEqual(JSON.parse(quick.body(lot(),7,'undo',{movement_id:saved.movement_id})),{...facts,action:'undo',movement_id:saved.movement_id});
});
test('only a readable receipt counts as saved',()=>{
 const first={unsure:false};
 assert.equal(quick.verdict(first,200,saved),'saved');
 for(const data of [null,{},{...saved,movement_id:undefined},{...saved,stock_after:250},{...saved,movement_count:'3'}])assert.equal(quick.verdict(first,200,data),'unclear',JSON.stringify(data));
});
test('no answer and no server error say that nothing was saved',()=>{
 for(const status of [0,500,502,503,504])for(const unsure of [false,true])for(const data of [null,{error:'x'}])assert.equal(quick.verdict({unsure},status,data),'unclear',String(status));
});
test('a first refusal says what the row may do next',()=>{
 const first={unsure:false};
 assert.equal(quick.verdict(first,409,{error:'x',current}),'changed');
 assert.equal(quick.verdict(first,409,{error:'x',current:null}),'conflict');
 assert.equal(quick.verdict(first,409,null),'conflict');
 for(const status of [400,401,403,404,422,429])assert.equal(quick.verdict(first,status,{error:'x',current}),'refused',String(status));
 assert.equal(quick.verdict(first,409,{error:'x',current:{...current,existing_reversal_id:saved.movement_id}}),'reversed');
 assert.equal(quick.verdict(first,409,{error:'x',current:{...current,today:'2027-01-11'}}),'past','The household day comes only with a refusal that is about the date');
});
test('a refused repeat settles the first send only where the server has looked for its receipt',()=>{
 const repeat={unsure:true};
 assert.equal(quick.verdict(repeat,200,saved),'saved','A stored result settles it');
 for(const [facts,verdict] of [[{},'changed'],[{today:'2027-01-11'},'past'],[{existing_reversal_id:saved.movement_id},'reversed']])assert.equal(quick.verdict(repeat,409,{error:'x',current:{...current,...facts}}),verdict,'The lot is read after the receipt was looked for');
 for(const [status,data] of [[401,null],[403,{error:'x'}],[404,{error:'x'}],[409,{error:'x'}],[409,{error:'x',current:null}],[422,{error:'x'}]])assert.equal(quick.verdict(repeat,status,data),'locked',String(status));
});
test('without a receipt only a lot that has moved on proves that a request is never booked',()=>{
 const asked=quick.body(lot(),7,'consume',{mode:'half',quantity:'',pack_id:'',pack_version:0,direct:true});
 assert.equal(quick.overtaken(asked,lot(),7),false,'The request still fits the lot and may be on its way');
 assert.equal(quick.overtaken(asked,lot({stock:'250.000000'}),7),false,'The stock alone proves nothing');
 for(const fact of ['version','product_version','location_version','movement_count']){
  assert.equal(quick.overtaken(asked,lot({[fact]:lot()[fact]+1}),7),true,fact);
  assert.equal(quick.overtaken(asked,lot({[fact]:lot()[fact]-1}),7),false,fact+' may still grow to the one that the request names');
 }
 assert.equal(quick.overtaken(asked,lot(),8),true,'A newer module generation');
 assert.equal(quick.overtaken(quick.body(lot(),7,'undo',{movement_id:saved.movement_id}),lot({movement_count:3}),7),true,'The same for an undo');
});
