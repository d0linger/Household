'use strict';
const assert=require('node:assert/strict');
const {test}=require('node:test');
const fs=require('node:fs');
const vm=require('node:vm');
const path=require('node:path');
function helper(file,name){
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static',file),'utf8');
 const context={URLSearchParams};vm.createContext(context);
 const start=source.search(/\(\(\)\s*=>\s*\{/);assert.ok(start>=0,'Workspace entry point exists');
 vm.runInContext(source.slice(0,start)+'\nthis.result='+name,context);
 return context.result;
}
test('Vehicle workspace links retain only the selected vehicle across every destination',()=>{
 const link=helper('fuel-module.js','fuelWorkspaceHref'),id='11111111-1111-4111-8111-111111111111';
 for(const pane of['overview','capture','history','reports','costs','maintenance','charging','trips','imports','documents','odometer','settings']){
  const url=new URL(link(pane,id),'https://household.invalid');
  assert.equal(url.pathname,'/m/fuel/workspace/'+pane);
  assert.deepEqual([...url.searchParams],[['vehicle',id]]);
  assert.equal(link(pane),'/m/fuel/workspace/'+pane);
 }
 assert.equal(link('manage',id),'/m/fuel/manage?vehicle='+id);
});
test('Vehicle navigation refuses invalid identity and destinations instead of broadening selection',()=>{
 const link=helper('fuel-module.js','fuelWorkspaceHref');
 for(const bad of['../settings','https://evil.invalid','unknown',''])assert.throws(()=>link(bad));
 for(const bad of['00000000-0000-0000-0000-000000000000','foo','../admin','11111111-1111-4111-8111-111111111111&record=x'])assert.throws(()=>link('history',bad));
});
test('Vehicle leaving guard protects uncertain work but accepts a confirmed receipt without discarding it',()=>{
 const guard=helper('fuel-module.js','fuelWorkspaceUnsaved');
 assert.equal(guard(null,null,false,false),false);
 assert.equal(guard(null,null,false,true),true);
 assert.equal(guard({key:'pending'},null,false,false),true);
 assert.equal(guard({key:'accepted'},{state:'accepted'},false,true),false);
 assert.equal(guard(null,{state:'accepted'},true,false),true);
});
test('Task context stays on supported area-filtered views without inventing filters on planning or management',()=>{
 const link=helper('chores-workspace.js','choresWorkspaceHref'),area='22222222-2222-4222-8222-222222222222';
 for(const pane of['today','history'])assert.equal(link(pane,area),'/m/chores/workspace/'+pane+'?area='+area);
 for(const pane of['areas','series','plan','settings'])assert.equal(link(pane,area),'/m/chores/workspace/'+pane);
 assert.equal(link('today'),'/m/chores/workspace/today');
 assert.throws(()=>link('history','invalid'));assert.throws(()=>link('today','00000000-0000-0000-0000-000000000000'));assert.throws(()=>link('../admin',area));
});
test('Meter workspace and management retain only the selected register, including reading plans',()=>{
 const link=helper('meters-workspace.js','metersWorkspaceHref'),register='33333333-3333-4333-8333-333333333333';
 for(const pane of['overview','capture','history','costs','plans','imports','settings']){
  const url=new URL(link(pane,register),'https://household.invalid');
  assert.equal(url.pathname,'/m/meters/workspace/'+pane);
  assert.deepEqual([...url.searchParams],[['register',register]]);
 }
 assert.equal(link('manage',register),'/m/meters/manage?register='+register);
 assert.equal(link('overview'),'/m/meters/workspace/overview');
 for(const bad of['00000000-0000-0000-0000-000000000000','x',register+'&record=other'])assert.throws(()=>link('history',bad));
 for(const pane of['../settings','unknown','https://evil.invalid'])assert.throws(()=>link(pane,register));
});

test('Meter browser commands retain actual upstream bytes without replay or CDP body reads',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'browser-meters-workspace-check.cjs'),'utf8');
 const start=source.indexOf('async function post(action,click){'),end=source.indexOf("  await pane('settings');",start);
 assert.ok(start>=0&&end>start);
 for(const action of ['meter.save','reading.save','import.preview'])for(const failure of ['', 'fetch', 'body', 'fulfill', 'status', 'json']){
  const url='http://localhost:8101/api/v1/meters/commands',bytes=Buffer.from(failure==='json'?'invalid JSON':JSON.stringify({id:'actual-record',value:'125.123456',state:'preview',rows:1}));
  const events=[];let handler,match,resolve,reject;
  const request={method:()=> 'POST',postDataJSON:()=>({action})};
  const upstream={body:async()=>{events.push('body');if(failure==='body')throw Error('upstream body failed');return bytes;}};
  const response={url:()=>url,request:()=>request,status:()=>failure==='status'?409:200,json:()=>{throw Error('CDP body unavailable');}};
  const route={request:()=>request,fetch:async options=>{events.push('fetch');assert.deepEqual(JSON.parse(JSON.stringify(options)),{maxRedirects:0,maxRetries:0,timeout:15000});if(failure==='fetch')throw Error('upstream fetch failed');return upstream;},fulfill:async value=>{events.push('fulfill');assert.equal(value.response,upstream);assert.equal(value.body,bytes);if(failure==='fulfill')throw Error('upstream fulfill failed');resolve(response);},abort:async reason=>{events.push('abort');assert.equal(reason,'failed');reject(Error('request aborted'));},fallback:async()=>{throw Error('expected command was not captured');}};
  const page={route:async(m,h)=>{match=m;handler=h;},waitForResponse:predicate=>{assert.equal(predicate(response),true);return new Promise((ok,bad)=>{resolve=ok;reject=bad;});},unroute:async(m,h)=>{assert.equal(m,match);assert.equal(h,handler);events.push('cleanup');}};
  const scope={page,URL,origin:new URL(url),must:assert.ok,ready:async()=>{events.push('ready');}};
  vm.runInNewContext(source.slice(start,end),scope);
  const result=scope.post(action,async()=>{
   assert.equal(match(new URL(url)),true);assert.equal(match(new URL('https://foreign.invalid/api/v1/meters/commands')),false);assert.equal(match(new URL('http://localhost:8101/api/v1/meters/history')),false);
   let fellBack=false;await handler({request:()=>({method:()=> 'POST',postDataJSON:()=>({action:'unrelated'})}),fallback:async()=>{fellBack=true;}});assert.equal(fellBack,true);
   await handler(route);
  });
  if(failure)await assert.rejects(result);else assert.equal((await result).value,'125.123456');
  assert.equal(events.filter(e=>e==='fetch').length,1,'Never replay the actual command');assert.equal(events.at(-1),'cleanup');
  if(['fetch','body','fulfill'].includes(failure)){assert.ok(events.includes('abort'));assert.ok(!events.includes('ready'));}
  if(failure==='status')assert.ok(!events.includes('ready'),'Reject failed HTTP before accepting UI state');
 }
});

test('Finance permanent seal verifies the one real response without CDP reads or invented effects',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'browser-finance-workspace-check.cjs'),'utf8');
 const start=source.indexOf('async function sealOperation(key,click){'),end=source.indexOf('  async function get(query)',start);
 assert.ok(start>=0&&end>start);
 for(const failure of ['', 'fetch','body','fulfill','status','json','state','effects']){
  const api='/api/v1/expenses/finance',key='11111111-1111-4111-8111-111111111111',url='http://localhost:8101'+api+'/operations/'+key+'/seal';
  const bytes=Buffer.from(failure==='json'?'invalid JSON':JSON.stringify({state:failure==='state'?'accepted':'sealed',effects:failure==='effects'?'none':'unknown'}));
  const events=[];let match,handler,resolve,reject;
  const request={method:()=> 'POST'};
  const upstream={body:async()=>{events.push('body');if(failure==='body')throw Error('upstream body failed');return bytes;}};
  const response={url:()=>url,request:()=>request,status:()=>failure==='status'?409:200,json:()=>{throw Error('CDP response body unavailable');}};
  const route={request:()=>request,fetch:async options=>{events.push('fetch');assert.deepEqual(JSON.parse(JSON.stringify(options)),{maxRedirects:0,maxRetries:0,timeout:15000});if(failure==='fetch')throw Error('upstream fetch failed');return upstream;},fulfill:async value=>{events.push('fulfill');assert.equal(value.response,upstream);assert.equal(value.body,bytes);if(failure==='fulfill')throw Error('upstream fulfill failed');resolve(response);},abort:async()=>{events.push('abort');reject(Error('request aborted'));}};
  const page={route:async(m,h)=>{match=m;handler=h;},waitForResponse:predicate=>{assert.equal(predicate(response),true);return new Promise((ok,bad)=>{resolve=ok;reject=bad;});},unroute:async(m,h)=>{assert.equal(m,match);assert.equal(h,handler);events.push('cleanup');}};
  const scope={page,URL,api,origin:new URL(url),must:assert.ok};vm.runInNewContext(source.slice(start,end),scope);
  const result=scope.sealOperation(key,async()=>{
   assert.equal(match(new URL(url)),true);assert.equal(match(new URL(url.replace('localhost:8101','foreign.invalid'))),false);assert.equal(match(new URL(url.replace(key,'22222222-2222-4222-8222-222222222222'))),false);
   let fallback=false;await handler({request:()=>({method:()=> 'GET'}),fallback:async()=>{fallback=true;}});assert.equal(fallback,true);
   await handler(route);
  });
  if(failure)await assert.rejects(result);else assert.deepEqual(JSON.parse(JSON.stringify(await result)),{state:'sealed',effects:'unknown'});
  assert.equal(events.filter(e=>e==='fetch').length,1,'Never replay the permanent seal');assert.equal(events.at(-1),'cleanup');
  if(['fetch','body','fulfill'].includes(failure))assert.ok(events.includes('abort'));
 }
});
test('Vehicle upload answers settle the uploader even when the window context changed meanwhile',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/fuel-module.js'),'utf8'),line=source.split('\n').find(line=>line.startsWith(' async function upload(){'));
 assert.ok(line,'Vehicle upload exists');
 const changed='Sitzung oder Fensterkontext wurde zwischenzeitlich geändert. Aktuellen Stand neu laden.';
 async function attempt(answer,focusChange,shown=''){
  const status={textContent:shown,replaceChildren(...nodes){this.textContent=nodes.map(node=>node.text).join('');},append(...nodes){this.textContent+=nodes.map(node=>node.text).join('');}};
  const input={files:[{size:1024}],value:'C:\\fakepath\\receipt.pdf'},errors=[];let attachments=[];
  const context={busy:false,uploadUncertain:false,uploads:[],authority:0,requestTicket:0,view:{context:{generation:4}},FormData,AbortController,setTimeout,clearTimeout,
   V:{validateUUID:value=>value},unlocked:()=>true,csrf:()=>'csrf',refreshFormOptions(){},node:(tag,text)=>({tag,text:text||''}),_householdText_fuel_module_js:text=>text,
   $:selector=>({'#fm-vehicle':{value:'11111111-1111-4111-8111-111111111111'},'#fm-upload [name=file]':input,'#fm-upload-status':status})[selector],
   fail(message){throw Error(message);},alive(){if(context.requestTicket!==context.authority)context.fail(changed);},async json(){context.alive();return attachments;},
   async run(fn){context.busy=true;context.requestTicket=++context.authority;try{await fn();context.alive();}catch(error){errors.push(error.message);}finally{context.busy=false;}},
   // A focus or visibility change during the request moves the window authority, as the page handlers do.
   async fetch(){if(focusChange)context.authority++;if(answer==='network')throw TypeError('Failed to fetch');if(answer<300)attachments=[{id:'stored',name:'receipt.pdf'}];return{ok:answer<300,status:answer};}};
  vm.createContext(context);vm.runInContext(line+'\nthis.upload=upload;',context);await context.upload();
  return{uncertain:context.uploadUncertain,file:input.value,status:status.textContent,errors};
 }
 const saved='Datei am Fahrzeug gespeichert. Wähle das Original ausdrücklich für die Erkennung. ';
 assert.deepEqual(await attempt(201,true),{uncertain:false,file:'',status:saved,errors:[changed]});
 assert.deepEqual(await attempt(201,false),{uncertain:false,file:'',status:saved+'receipt.pdf',errors:[]});
 assert.deepEqual(await attempt(422,false),{uncertain:false,file:'C:\\fakepath\\receipt.pdf',status:'',errors:['Datei wurde nicht bestätigt. Vor erneutem Hochladen die Fahrzeuganhänge prüfen.']});
 // A rejection after an earlier stored file replaces that file's status and links.
 assert.deepEqual(await attempt(422,false,saved+'earlier.pdf'),{uncertain:false,file:'C:\\fakepath\\receipt.pdf',status:'',errors:['Datei wurde nicht bestätigt. Vor erneutem Hochladen die Fahrzeuganhänge prüfen.']});
 for(const answer of [503,'network'])for(const focusChange of [false,true]){
  const result=await attempt(answer,focusChange);assert.equal(result.uncertain,true);assert.equal(result.file,'C:\\fakepath\\receipt.pdf');assert.match(result.status,/^Upload nicht bestätigt\./);
 }
});
test('Meter forms edit stored decimals without trailing zeros and show the UTC offset only when there is a choice',()=>{
 const previous=process.env.TZ;process.env.TZ='Europe/Vienna';
 try{
  const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/meters-forms.js'),'utf8'),start=source.indexOf(' const pad=n=>'),end=source.indexOf(' M.build=build;');
  assert.ok(start>=0&&end>start,'Meter clock fields exist');
  const node=(tag,text)=>({tag,textContent:text,value:''});
  const select=()=>{const label={hidden:false},input={parentElement:label,options:[],required:false,value:'',replaceChildren(){this.options=[];},append(option){this.options.push(option);}};return input;};
  const context={M:{field:(parent,label,name,value)=>({value,events:{},addEventListener(type,fn){this.events[type]=fn;}}),select},node,Intl,Date,Number,_householdText_meters_forms_js:text=>text};
  vm.createContext(context);vm.runInContext(source.slice(start,end)+'\nthis.clockFields=clockFields;',context);
  // The reading editor lives in the second meters-forms block, so its helper must be defined in that same block.
  const blocks=source.split('\n})();'),editor=blocks.find(block=>block.includes('editable(row.value)'))||'',helper=editor.split('\n').find(line=>line.startsWith(' const editable='));
  if(helper)vm.runInContext(helper+'\nthis.editable=editable;',context);
  const summer=context.clockFields({}, 'Abgelesen am','measured_at','2026-07-01T08:00:00Z');
  assert.equal(summer.offset.value,'+02:00');assert.equal(summer.offset.parentElement.hidden,true,'One possible offset is not shown');assert.equal(summer.value(),'2026-07-01T08:00:00Z');
  const overlap=context.clockFields({}, 'Abgelesen am','measured_at','2026-10-25T00:30:00Z');
  assert.deepEqual(overlap.offset.options.map(option=>option.value).sort(),['','+01:00','+02:00'],'The overlap asks for an explicit offset');assert.equal(overlap.offset.parentElement.hidden,false,'A repeated wall time asks for its offset');
  summer.input.value='2026-03-29T02:30:00';summer.input.events.change();
  assert.equal(summer.offset.value,'');assert.equal(summer.offset.parentElement.hidden,false,'A wall time in a gap is shown with its explanation');
  assert.ok(editor&&context.editable,'The reading editor defines its stored-value helper in its own block');
  for(const [stored,shown] of [['455.000000','455'],['455.250000','455.25'],['100','100'],['0.000000','0'],['-1.50','-1.5']])assert.equal(context.editable(stored),shown);
 }finally{if(previous===undefined)delete process.env.TZ;else process.env.TZ=previous;}
});
test('Fuel list status counts one entry in the singular in both languages',()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/fuel-module.js'),'utf8'),statement=[...source.matchAll(/\$\('#fm-status'\)\.textContent=[^;]*;/g)].map(match=>match[0]).find(text=>text.includes('auf dieser Seite'));
 assert.ok(statement,'The fuel workspace writes its list status');
 for(const [lang,one,three] of [['de-AT','1 Eintrag auf dieser Seite · ','3 Einträge auf dieser Seite · '],['en-GB','1 entry on this page · ','3 entries on this page · ']]){
  const context={document:{documentElement:{lang}},Intl,Date,console};vm.createContext(context);
  for(const file of ['i18n-catalog.js','i18n.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/web/static',file),'utf8'),context);
  const status={textContent:''};context.$=()=>status;context._householdText_fuel_module_js=(text,...args)=>context.HouseholdI18n.t(text,...args);
  for(const [count,prefix] of [[1,one],[3,three]]){context.data={records:Array(count).fill({}),context:{today:'2026-12-24',timezone:'Europe/Vienna'},more:false};vm.runInContext(statement,context);assert.ok(status.textContent.startsWith(prefix),lang+' '+count+': '+status.textContent);}
 }
});
