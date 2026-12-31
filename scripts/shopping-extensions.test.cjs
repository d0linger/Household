'use strict';
// Real unit/VM checks; standalone browser and vendor delivery are separate gates.
const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),crypto=require('node:crypto');
const U=require('../internal/web/static/shopping-extension-ui.js'),D=require('../internal/web/static/shopping-device.js'),P=require('../internal/web/static/push-device.js'),N=require('../internal/web/static/shopping-notifications.js'),O=require('../internal/web/static/shopping-offline.js');
const id=n=>'00000000-0000-4000-8000-'+String(n).padStart(12,'0'),copy=value=>structuredClone(value),now=Date.parse('2026-10-29T12:00:00Z');
function context(changes={}){return {user_id:id(1),household_id:id(2),generation:3,session_scope:'a'.repeat(64),auth_scope:'b'.repeat(64),role:'reader',can_write:false,offline_allowed:true,server_time:new Date(now).toISOString(),...changes};}
function item(n,changes={}){return {id:id(10000+n),version:'9007199254740993',name:'Artikel '+n,quantity:null,unit:null,group:'',note:'',checked:false,availability:'available',assignee_label:null,product_label:null,pack_label:null,replacement_label:null,...changes};}
function list(n,count=1,changes={}){return {id:id(100+n),version:'9007199254740993',name:'Liste '+n,archived:false,is_template:false,items:Array.from({length:count},(_,i)=>item(n*1001+i)),...changes};}
async function envelope(lists=[list(1)],ctx=context()){
 const value={schema:1,context:copy(ctx),captured_at:ctx.server_time,expires_at:new Date(Date.parse(ctx.server_time)+U.LIMITS.age).toISOString(),complete:true,lists:copy(lists),totals:{lists:lists.length,items:lists.reduce((n,row)=>n+row.items.length,0)}};
 value.fingerprint=crypto.createHash('sha256').update(U.goJSON(value)).digest('hex');value.totals.utf8_bytes=0;
 for(let i=0;i<10;i++){const size=Buffer.byteLength(U.goJSON(value));if(size===value.totals.utf8_bytes)return value;value.totals.utf8_bytes=size;}throw Error('Unit envelope byte fixed point did not settle');
}
test('Go JSON framing preserves HTML escaping, Unicode separators and exact string quantities',async()=>{
 const value=await envelope([list(1,1,{name:'<>&\u2028\u2029',items:[item(1,{quantity:'9007199254740993.000001',note:'界\n<>&'})]})]);
 assert.ok(U.goJSON(value).includes('\\u003c\\u003e\\u0026\\u2028\\u2029'));assert.equal(value.totals.utf8_bytes,Buffer.byteLength(U.goJSON(value)));
 await U.envelope(value,{now});assert.equal(value.lists[0].items[0].quantity,'9007199254740993.000001');
 assert.equal(await U.hash(U.fingerprintJSON(value)),value.fingerprint);
});
test('complete snapshot rejects missing totals, partial lists, stale scopes and damaged fingerprint',async()=>{
 const original=await envelope();for(const mutate of [v=>v.complete=false,v=>v.totals.items++,v=>v.lists.push(copy(v.lists[0])),v=>v.fingerprint='0'.repeat(64),v=>v.expires_at=new Date(now).toISOString(),v=>delete v.totals.utf8_bytes]){const value=copy(original);mutate(value);await assert.rejects(U.envelope(value,{now}));}
 await assert.rejects(U.envelope(original,{now,owner:U.scope(context({generation:4}))}));await assert.rejects(U.envelope(original,{now,ids:[id(999)]}));
});
test('closed list codec denies authority, images, typed money and mutation material',()=>{
 for(const extra of [{description:'private list prose'},{image_id:id(9)},{csrf:'secret'},{total_minor:'5'},{body:{method:'POST'}}])assert.throws(()=>U.validateList({...list(1),...extra}));
 for(const extra of [{assigned_to:id(9)},{endpoint:'https://private.invalid'},{price:'1.2'},{image:'blob:private'}])assert.throws(()=>U.validateList({...list(1),items:[{...item(1),...extra}]}));
 assert.throws(()=>U.validateList({...list(1),items:[item(1),item(1)]}));
});
test('unknown quantity remains distinct from exact zero and display labels never become foreign IDs',()=>{
 assert.equal(U.validateList({...list(1),items:[item(1,{quantity:null}),item(2,{quantity:'0.000000',unit:'g',assignee_label:'Person <own>'})]}).items[0].quantity,null);
 for(const quantity of [0,1.25,'1e3','-1','0.0000001'])assert.throws(()=>U.validateList({...list(1),items:[item(1,{quantity})]}));
});
test('snapshot producer whole-batch boundaries are 10 lists and 1000 items without truncation',async()=>{
 await U.envelope(await envelope(Array.from({length:10},(_,i)=>list(i,100))),{now});
 await assert.rejects(U.envelope(await envelope(Array.from({length:11},(_,i)=>list(i,1))),{now}));
 await assert.rejects(U.envelope(await envelope([list(1,1000),list(2,1)]),{now}));
});
test('device byte budget includes UTF8 storage metadata and rejects one byte beyond bound',()=>{
 const rows=[{list:list(1)}];const overhead=U.bytes(U.goJSON(rows));rows[0].list.items[0].note='x'.repeat(U.LIMITS.bytes-overhead);assert.equal(D.budget(rows).utf8_bytes,U.LIMITS.bytes);rows[0].list.items[0].note+='界';assert.throws(()=>D.budget(rows));
});
test('device leases isolate owner household generation session epoch revision and absolute expiry',()=>{
 const owner=U.scope(context()),meta={key:'device',schema:1,epoch:id(5),revision:7,owner,authorized_until:now+1000},lease=D.token(meta);D.assertToken(meta,lease,{now});
 for(const changes of [{epoch:id(6)},{revision:8},{authorized_until:now},{owner:{...owner,user_id:id(9)}},{owner:{...owner,household_id:id(9)}},{owner:{...owner,generation:4}},{owner:{...owner,session_scope:'c'.repeat(64)}}])assert.throws(()=>D.assertToken({...meta,...changes},lease,{now}));
});
test('preference body has every explicit member and reader permission does not disable personal controls',()=>{
 const view={context:context(),list:{id:id(7),name:'Own',archived:false,is_template:false},revision:'9007199254740993',preference:null};
 assert.deepEqual(N.input(view,{enabled:true,push_enabled:false,mute:'0'}),{generation:3,revision:'9007199254740993',enabled:true,push_enabled:false,mute_for_seconds:0});
 assert.deepEqual(N.input(view,{enabled:false,push_enabled:true,mute:''}),{generation:3,revision:'9007199254740993',enabled:false,push_enabled:false,mute_for_seconds:0});
 for(const mute of ['',null,'keep','60','86401'])assert.throws(()=>N.input(view,{enabled:true,push_enabled:false,mute}));
 assert.throws(()=>N.input({...view,list:{...view.list,archived:true}},{enabled:true,push_enabled:false,mute:'0'}));
});
test('mute is a server-time deadline and cannot silently be preserved or extended by an invented wire value',()=>{
 const pref={enabled:true,push_enabled:false,muted_until:new Date(now+3600000).toISOString(),enabled_since:new Date(now-1000).toISOString(),push_enabled_since:null};N.preference(pref);assert.equal(N.muted(pref,now),true);assert.equal(N.muted(pref,now+3600000),false);
 assert.throws(()=>N.preference({...pref,revision:0}));assert.throws(()=>N.preference({...pref,muted_until:'not a date'}));
});
test('local filter searches complete saved notes and labels while paging remains readonly and bounded',()=>{
 const rows=Array.from({length:251},(_,n)=>item(n,{note:n===250?'später Treffer':'',assignee_label:n===150?'Eigene Person':null}));const before=U.canonical(rows);assert.equal(O.filtered(rows,'SPÄTER')[0].id,rows[250].id);assert.equal(O.filtered(rows,'person')[0].id,rows[150].id);
 assert.equal(O.page(rows,0).items.length,100);assert.equal(O.page(rows,1).next,true);assert.equal(O.page(rows,2).items.length,51);assert.equal(O.page(rows,2).next,false);assert.equal(U.canonical(rows),before);assert.throws(()=>O.page(rows,-1));
});
test('Push uses independent Core scope and strips Native expirationTime and unknown members from the closed request',()=>{
 const own={user_id:id(1),household_id:id(2),session_scope:'a'.repeat(64),auth_scope:'f'.repeat(64)},key='c'.repeat(64);
 P.core({context:{...own,role:'reader'},state:'ready',application_server_key:'B'+'a'.repeat(86),vapid_key_id:key,device_limit:5});
 const native={endpoint:'https://push.invalid/private',expirationTime:null,keys:{p256dh:'opaque-key',auth:'opaque-auth'},extra:'not public'},body=P.subscriptionBody(id(3),key,native,'');
 assert.deepEqual(Object.keys(body.subscription).sort(),['endpoint','keys']);assert.deepEqual(Object.keys(body).sort(),['device_id','replaces','subscription','vapid_key_id']);assert.equal(body.replaces,'');
 // A registration names the revision of the device's connection as the list showed it, '' where it showed none.
 assert.equal(P.subscriptionBody(id(3),key,native,'e'.repeat(64)).replaces,'e'.repeat(64));
 for(const replaces of [undefined,null,'E'.repeat(64),'e'.repeat(63),1])assert.throws(()=>P.subscriptionBody(id(3),key,native,replaces),/unvollständige Angaben/);
 // A listed connection carries the revision that a withdrawal and a registration name, and the digest of the browser
 // subscription it addresses.
 const row={id:id(7),device_id:id(3),state:'registered',vapid_key_id:key,registered_at:new Date(now).toISOString(),revision:'e'.repeat(64),endpoint_digest:'d'.repeat(64)},{revision:_omitted,...unrevised}=row,{endpoint_digest:_undigested,...undigested}=row;
 assert.equal(P.receipt(row),row);assert.throws(()=>P.receipt(unrevised));assert.throws(()=>P.receipt(undigested));
 for(const endpoint_digest of [undefined,null,'','D'.repeat(64),'d'.repeat(63)])assert.throws(()=>P.receipt({...row,endpoint_digest}),/nicht vollständig lesbar/);
 for(const revision of [undefined,'','E'.repeat(64),'e'.repeat(65)])assert.throws(()=>P.receipt({...row,revision}),/nicht vollständig lesbar/);assert.equal(P.same(own,{...own,auth_scope:'b'.repeat(64)}),false);
 assert.equal(P.permissionState(true,'granted'),'granted');assert.equal(P.permissionState(true,'denied'),'denied');assert.equal(P.permissionState(false,'granted'),'unsupported');
});
// A listed connection names the browser subscription it addresses as Core Push names it (endpointDigest in
// internal/webpush, whose test checks the same value): over the canonical endpoint, so the host's case and a default
// port do not change it. An endpoint Core Push refuses names none.
test('a listed connection is matched to the browser subscription by the digest Core Push names it by',async()=>{
 const want='5a77f474dfc27317612e172184dd6edbd3f0344b5244f297c6f21f15d63f041e';
 for(const endpoint of ['https://fcm.googleapis.com/fcm/send/AbC?x=1','HTTPS://FCM.GoogleAPIs.com:443/fcm/send/AbC?x=1'])assert.equal(await P.endpointDigest(endpoint),want,endpoint);
 assert.notEqual(await P.endpointDigest('https://fcm.googleapis.com/fcm/send/abc?x=1'),want,'the path keeps its case');
 for(const endpoint of [undefined,'','http://fcm.googleapis.com/fcm/send/AbC','https://fcm.googleapis.com:8443/fcm/send/AbC','https://user@fcm.googleapis.com/fcm/send/AbC','https://fcm.googleapis.com/fcm/send/AbC#x'])assert.equal(await P.endpointDigest(endpoint),null,String(endpoint));
});
test('Push metadata contains no endpoint or receiver key and registered is distinct from server delivery',()=>{
 const row={schema:1,key:'device',epoch:id(4),revision:1,device_id:id(5),owner:{user_id:id(1),household_id:id(2),session_scope:'a'.repeat(64),auth_scope:'b'.repeat(64)},subscription_id:id(6),vapid_key_id:'c'.repeat(64),registered_at:new Date(now).toISOString(),state:'registered'};P.metadata(row);
 for(const extra of [{endpoint:'https://private.invalid'},{p256dh:'key'},{auth:'receiver'},{cookie:'secret'}])assert.throws(()=>P.metadata({...row,...extra}));assert.throws(()=>P.metadata({...row,state:'delivered'}));assert.throws(()=>P.metadata({...row,owner:{...row.owner,session_scope:'raw-session-uuid'}}));
});

// Generic serialized IndexedDB adapter; ownership/expiry/quota decisions run in
// the unchanged actual browser modules, never in this storage adapter.
function storage(){
 const stores=new Map(),queue=[];let active=false,number=0,failWrite=false,failRead=0,afterCommit;const reads=[];
 const db={createObjectStore(name){stores.set(name,new Map());},close(){},transaction(names,mode){
  names=typeof names==='string'?[names]:names;const transaction=++number;let working,started=false,aborted=false,ended=false,outstanding=0;const jobs=[];
  const finish=()=>{if(ended||!started)return;if(aborted){ended=true;tx.onabort?.();active=false;next();return;}if(outstanding)return;ended=true;if(mode==='readwrite'){for(const [name,rows]of working)stores.set(name,rows);const hook=afterCommit;afterCommit=undefined;hook?.();}tx.oncomplete?.();active=false;next();};
  const tx={abort(){if(ended)return;aborted=true;queueMicrotask(finish);},objectStore(name){if(!names.includes(name))throw Error('Unknown unit store');const request=(action,key,operation)=>{const result={};outstanding++;const job=()=>{if(aborted){outstanding--;queueMicrotask(finish);return;}let value,failure=null;try{reads.push({transaction,mode,name,action,key});if(failWrite&&mode==='readwrite'&&['put','clear','delete'].includes(action)){failWrite=false;throw Error('Unit storage failure');}if(failRead&&action==='get'){failRead--;throw Error('Unit read failure');}value=copy(operation(working.get(name)));}catch(error){failure=error;}
   // A failed request fires its error event first; unless a handler prevents it, it reaches the transaction and aborts it.
   try{if(!failure){result.result=value;result.onsuccess?.();}else{const event={defaultPrevented:false,stopped:false,preventDefault(){this.defaultPrevented=true;},stopPropagation(){this.stopped=true;}};result.error=failure;result.onerror?.(event);if(!event.stopped)tx.onerror?.(event);if(!event.defaultPrevented)aborted=true;}}catch{aborted=true;tx.onerror?.();}finally{outstanding--;queueMicrotask(finish);}};if(started)queueMicrotask(job);else jobs.push(job);return result;};return {get:key=>request('get',key,rows=>rows.get(key)),getAll:()=>request('getAll',null,rows=>[...rows.values()]),put:value=>{const saved=copy(value);return request('put',saved.key||saved.id,rows=>{if(mode!=='readwrite')throw Error('Readonly mutation');rows.set(saved.key||saved.id,saved);});},clear:()=>request('clear',null,rows=>{if(mode!=='readwrite')throw Error('Readonly mutation');rows.clear();}),delete:key=>request('delete',key,rows=>{if(mode!=='readwrite')throw Error('Readonly mutation');rows.delete(key);})};}};
  queue.push(()=>{started=true;working=new Map(names.map(name=>[name,new Map([...stores.get(name)].map(([key,value])=>[key,copy(value)]))]));for(const job of jobs)queueMicrotask(job);queueMicrotask(finish);});next();return tx;
 }};
 function next(){if(active||!queue.length)return;active=true;queueMicrotask(queue.shift());}
 return {reads,raw:()=>copy(Object.fromEntries([...stores].map(([name,rows])=>[name,[...rows.values()]]))),failNextWrite(){failWrite=true;},failNextRead(count=1){failRead=count;},afterNextCommit(fn){afterCommit=fn;},indexedDB:{open(){const request={result:db};queueMicrotask(()=>{if(!stores.size)request.onupgradeneeded?.();request.onsuccess?.();});return request;}}};
}
function runtime(name='shopping-device.js',existing){
 const disk=existing?.disk||storage(),clock=existing?.clock||{now},values=existing?.values||new Map([['household-offline-owner',id(1)]]),events=new Map(),messages=[],native={unsubscribe:0};
 const sandbox={HouseholdShoppingUI:{...U,envelope:(value,options={})=>U.envelope(value,{now:clock.now,...options})},document:{querySelectorAll:()=>[]},Date:class extends Date{static now(){return clock.now;}},TextEncoder,TextDecoder,crypto:crypto.webcrypto,indexedDB:disk.indexedDB,setTimeout,clearTimeout,queueMicrotask,structuredClone,
  localStorage:{getItem:key=>values.get(key)||null,setItem:(key,value)=>values.set(key,value),removeItem:key=>values.delete(key)},addEventListener(type,fn){if(!events.has(type))events.set(type,[]);events.get(type).push(fn);},dispatchEvent(event){for(const fn of events.get(event.type)||[])fn(event);},CustomEvent:class{constructor(type,options){this.type=type;this.detail=options?.detail;}},navigator:{serviceWorker:{getRegistration:async()=>({pushManager:{getSubscription:async()=>({unsubscribe:async()=>{native.unsubscribe++;return true;}})}}),controller:{postMessage:value=>messages.push(value)}}}};
 vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../internal/web/static',name),'utf8'),sandbox,{filename:name});return {disk,clock,values,sandbox,messages,native,device:sandbox.HouseholdShoppingDevice||sandbox.HouseholdPushDevice};
}
async function savedRuntime(){const f=runtime(),ticket=await f.device.prepare(context(),[list(1).id]),receipt=await f.device.save(ticket,await envelope());return {...f,receipt};}
test('actual device saves complete reader snapshots and verifies stored hash before display',async()=>{
 const f=await savedRuntime(),state=await f.device.inspect(),lease=f.device.token(state.meta),saved=await f.device.read(lease,list(1).id);assert.equal(saved.list.items.length,1);assert.equal(state.totals.lists,1);assert.equal(f.disk.raw().snapshots.length,1);assert.equal(state.meta.owner.generation,3);
});
test('actual read never extends expiry and fresh access prunes an expired snapshot',async()=>{
 const f=await savedRuntime(),before=f.disk.raw().snapshots[0].expires_at;f.clock.now=now+U.LIMITS.age-1;await f.device.inspect();assert.equal(f.disk.raw().snapshots[0].expires_at,before);f.clock.now++;await assert.rejects(f.device.read(f.receipt.lease,list(1).id));const state=await f.device.inspect();assert.equal(state.snapshots.length,0);assert.equal(f.disk.raw().snapshots.length,0);
});
test('new session requires explicit full refetch and old generation cannot be automatically rebound',async()=>{
 const f=await savedRuntime(),fresh=context({session_scope:'d'.repeat(64),auth_scope:'e'.repeat(64)});await assert.rejects(f.device.prepare(fresh,[list(2).id]),error=>error.code==='SESSION');const ticket=await f.device.prepare(fresh,[list(2).id],{reauthorize:true});assert.deepEqual([...ticket.ids].sort(),[list(1).id,list(2).id].sort());const result=await f.device.save(ticket,await envelope([list(1),list(2)],fresh));assert.equal(result.snapshots.length,2);await assert.rejects(f.device.prepare(context({generation:4}),[list(1).id],{reauthorize:true}),error=>error.code==='GENERATION');
});
test('two prepared tabs cannot both commit against the same device revision',async()=>{
 const f=await savedRuntime(),a=await f.device.prepare(context(),[list(2).id]),b=await f.device.prepare(context(),[list(3).id]);const results=await Promise.allSettled([f.device.save(a,await envelope([list(2)])),f.device.save(b,await envelope([list(3)]))]);assert.equal(results.filter(row=>row.status==='fulfilled').length,1);assert.equal(f.disk.raw().snapshots.length,2);
});
test('reset physically clears all snapshots and owner and prevents a late pending response from resurrecting them',async()=>{
 const f=await savedRuntime(),pending=await f.device.prepare(context(),[list(2).id]);await f.device.reset();await assert.rejects(f.device.save(pending,await envelope([list(2)])));const raw=f.disk.raw();assert.equal(raw.snapshots.length,0);assert.equal(raw.meta.length,1);assert.equal(raw.meta[0].owner,null);assert.notEqual(raw.meta[0].epoch,pending.epoch);
});
test('actual account observation physically clears a foreign household owner without rebinding content',async()=>{
 const f=await savedRuntime();await f.device.observe(id(9),id(10));assert.equal(f.disk.raw().snapshots.length,0);assert.equal(f.disk.raw().meta[0].owner,null);await assert.rejects(f.device.read(f.receipt.lease,list(1).id));
});
test('failed atomic write preserves the previous complete snapshot and cannot report successful reset',async()=>{
 const f=await savedRuntime(),before=U.canonical(f.disk.raw()),pending=await f.device.prepare(context(),[list(2).id]);f.disk.failNextWrite();await assert.rejects(f.device.save(pending,await envelope([list(2)])));assert.equal(U.canonical(f.disk.raw()),before);f.disk.failNextWrite();await assert.rejects(f.device.reset());assert.equal(f.disk.raw().snapshots.length,1);
});
test('explicit snapshot read keeps exact closed POST body and scope change before send makes zero requests',async()=>{
 const calls=[],ctx=context(),device={observe:async()=>{},prepare:async()=>({target_owner:U.scope(ctx),ids:[id(8)]}),save:async(ticket,response)=>({ticket,response})},client={current:ctx,refresh:async()=>{},csrf:async()=>{},request:async(url,options)=>{calls.push({url,options});return {complete:true};}};
 await O.saveCopy({device,client,ids:[id(8)]});assert.deepEqual(calls[0].options,{method:'POST',body:{generation:3,list_ids:[id(8)]}});calls.length=0;client.csrf=async()=>{client.current=context({generation:4});};await assert.rejects(O.saveCopy({device,client,ids:[id(8)]}));assert.equal(calls.length,0);
});
test('explicit Push reset unsubscribes native capability and clears raw owner metadata plus visible SW notices',async()=>{
 const f=runtime('push-device.js');await f.device.reset();const raw=f.disk.raw();assert.equal(raw.meta.length,1);assert.equal(raw.meta[0].owner,null);assert.equal(raw.meta[0].state,'disabled');assert.equal(f.native.unsubscribe,1);assert.deepEqual(copy(f.messages),[{type:'PUSH_DEVICE_RESET'}]);
});
function readerRuntime(fetch,device){const sandbox={HouseholdShoppingDevice:device,document:{body:{dataset:{}},querySelector:()=>({content:''})},fetch,AbortController,TextEncoder,TextDecoder,crypto:crypto.webcrypto,setTimeout,clearTimeout,addEventListener(){},removeEventListener(){}};vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-extension-ui.js'),'utf8'),sandbox);return sandbox.HouseholdShoppingUI;}
test('HTTP reader stops at the byte cap and cancels the stream before materializing an unbounded body',async()=>{
 let reads=0,cancelled=0;const chunk=new Uint8Array(65536),client=readerRuntime(async()=>({ok:true,body:{getReader(){return {async read(){reads++;return {done:false,value:chunk};},async cancel(){cancelled++;},releaseLock(){}};}}}));
 await assert.rejects(client.raw('/api/v1/shopping/extensions/context'),failure=>failure.code==='BUDGET');assert.equal(cancelled,1);assert.equal(reads,34);
});
test('HTTP streaming decoder preserves split multibyte UTF8 and refuses malformed bytes',async()=>{
 const encoded=new TextEncoder().encode('{"label":"界"}');let at=0;const valid=readerRuntime(async()=>({ok:true,body:{getReader(){return {async read(){return at<encoded.length?{done:false,value:encoded.slice(at,++at)}:{done:true};},async cancel(){},releaseLock(){}};}}}));assert.equal((await valid.raw('/api/v1/shopping/extensions/context')).label,'界');
 let done=false;const broken=readerRuntime(async()=>({ok:true,body:{getReader(){return {async read(){if(done)return {done:true};done=true;return {done:false,value:Uint8Array.of(255)};},async cancel(){},releaseLock(){}};}}}));await assert.rejects(broken.raw('/api/v1/shopping/extensions/context'));
});
test('observed new session suspends raw lease durably across reload and requires refetch of every retained copy',async()=>{
 const f=await savedRuntime(),next=context({session_scope:'d'.repeat(64),auth_scope:'e'.repeat(64)});await f.device.enforceContext(next);assert.equal(f.disk.raw().snapshots.length,1);assert.equal(f.disk.raw().meta[0].authorized_until,0);
 const reopened=runtime('shopping-device.js',f),state=await reopened.device.inspect();assert.equal(state.snapshots.length,0);assert.deepEqual([...state.list_ids],[list(1).id]);await assert.rejects(reopened.device.read(f.receipt.lease,list(1).id));await assert.rejects(reopened.device.prepare(next,[list(2).id]),failure=>failure.code==='SESSION');const ticket=await reopened.device.prepare(next,[list(2).id],{reauthorize:true});assert.equal(ticket.ids.length,2);await reopened.device.save(ticket,await envelope([list(1),list(2)],next));assert.equal((await reopened.device.inspect()).snapshots.length,2);
});
test('context404 suspension and same-scope recovery cannot revive other rows by saving only one list',async()=>{
 const f=await savedRuntime(),ui=readerRuntime(async()=>new Response('{"error":"paused"}',{status:404}),f.device),panel={querySelectorAll:()=>[]};await assert.rejects(ui.client(panel).refresh());const reopened=runtime('shopping-device.js',f);await assert.rejects(reopened.device.prepare(context(),[list(2).id]),failure=>failure.code==='SESSION');const ticket=await reopened.device.prepare(context(),[list(2).id],{reauthorize:true});assert.equal(ticket.full_refetch,true);assert.equal(ticket.ids.length,2);assert.equal((await reopened.device.inspect()).snapshots.length,0);
});
test('actual shared refresh and resource request401/403 physically reset instead of leaving an offline-readable lease',async()=>{
 for(const status of [401,403])for(const method of ['refresh','request']){const f=await savedRuntime();let deny=false;const ui=readerRuntime(async()=>new Response(JSON.stringify(deny?{error:'denied'}:{context:context()}),{status:deny?status:200}),f.device),section={hidden:false},client=ui.client({querySelectorAll:()=>[section]});await client.refresh();deny=true;await assert.rejects(method==='refresh'?client.refresh():client.request('/api/v1/shopping/lists/'+list(1).id+'/notification-preferences?generation=3'));assert.equal(section.hidden,true);assert.equal(f.disk.raw().snapshots.length,0);assert.equal(f.disk.raw().meta[0].owner,null);const reopened=runtime('shopping-device.js',f);assert.equal((await reopened.device.inspect()).snapshots.length,0);await assert.rejects(reopened.device.read(f.receipt.lease,list(1).id));}
});
test('server offline consent withdrawal clears raw copies while independent personal notification context remains available',async()=>{
 const f=await savedRuntime(),ctx=context({offline_allowed:false}),ui=readerRuntime(async()=>new Response(JSON.stringify({context:ctx}),{status:200}),f.device),client=ui.client({querySelectorAll:()=>[]});const result=await client.refresh();assert.equal(result.context.offline_allowed,false);assert.equal(f.disk.raw().snapshots.length,0);assert.equal(f.disk.raw().meta[0].owner,null);await assert.rejects(O.readCopies({device:f.device,client,online:true}),failure=>failure.code==='CONSENT');
});
test('online private-copy opening checks current authority first and never falls back on a known denied or mismatched scope',async()=>{
 const f=await savedRuntime(),order=[],client={current:context({generation:4}),async refresh(){order.push('authority');},};const observed={...f.device,async inspect(){order.push('storage');return f.device.inspect();}};await assert.rejects(O.readCopies({device:observed,client,online:true}),failure=>failure.code==='GENERATION');assert.deepEqual(order,['authority','storage']);await assert.rejects(O.readCopies({device:observed,client,online:false,blocked:true}));assert.deepEqual(order,['authority','storage']);
});
test('cross-tab denial between commit and authorization cannot be erased by an older save even if reset fails',async()=>{
 const f=await savedRuntime(),other=runtime('shopping-device.js',f),pending=await f.device.prepare(context(),[list(2).id]);let denial;
 f.disk.afterNextCommit(()=>{f.disk.failNextWrite();denial=other.device.reset();denial.catch(()=>{});});await assert.rejects(f.device.save(pending,await envelope([list(2)])),failure=>failure.code==='STALE');await assert.rejects(denial);
 const denied=f.values.get('household-shopping-readlists-denied'),authorized=f.values.get('household-shopping-readlists-authorized')||'';assert.notEqual(denied,authorized);assert.equal(f.disk.raw().snapshots.length,2);const reopened=runtime('shopping-device.js',f);assert.equal((await reopened.device.inspect()).snapshots.length,0);await assert.rejects(reopened.device.read(f.receipt.lease,list(1).id));
});
test('actual Push API wrapper discards visible old authority and withdraws native capability on401/403 only',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8'),start=source.indexOf('  async function read(url,options)'),end=source.indexOf('\n  function locks()',start);assert.ok(start>=0&&end>start);
 for(const statusCode of [401,403,500]){const f=runtime('push-device.js');let clears=0;const failure=Object.assign(Error('safe refusal'),{status:statusCode}),harness=vm.runInNewContext(source.split('\n').find(line=>line.startsWith('const _householdText_'))+'\nlet revision=0,current={ready:true},rows=[{}];'+source.slice(start,end)+';({read,state:()=>({revision,current,rows})})',{U:{...U,raw:async()=>{throw failure;}},$:()=>({replaceChildren(){clears++;}}),locks(){},reset:f.device.reset,status(){}});await assert.rejects(harness.read('/api/v1/core/push/context'));const state=harness.state();if(statusCode===500){assert.equal(state.rows.length,1);assert.equal(f.native.unsubscribe,0);}else{assert.equal(state.current,null);assert.equal(state.rows.length,0);assert.equal(clears,1);assert.equal(f.native.unsubscribe,1);assert.equal(f.disk.raw().meta[0].owner,null);}}
});
function browserWait(){
 const source=fs.readFileSync(path.join(__dirname,'browser-shopping-extensions-check.cjs'),'utf8'),start=source.indexOf('async function waitForActual('),end=source.indexOf('\nasync function rawDevice(',start);assert.ok(start>=0&&end>start);
 const timers=new Set(),later=(fn,delay)=>{const handle=setTimeout(()=>{timers.delete(handle);fn();},delay);timers.add(handle);return handle;},cancel=handle=>{timers.delete(handle);clearTimeout(handle);};
 return {wait:vm.runInNewContext(source.slice(start,end)+';waitForActual',{performance:require('node:perf_hooks').performance,setTimeout:later,clearTimeout:cancel}),timers};
}
test('actual browser wait awaits false Promise results and retries until the real predicate is true',async()=>{
 const helper=browserWait();let attempts=0;await helper.wait(async()=>{attempts++;await Promise.resolve();return attempts===3;},{timeout:2000,interval:1,message:'predicate never became true'});assert.equal(attempts,3);assert.equal(helper.timers.size,0);
});
test('actual browser wait bounds both false and unresolved predicates without leaking a deadline timer',async()=>{
 for(const predicate of [async()=>false,()=>new Promise(()=>{})]){const helper=browserWait();await assert.rejects(helper.wait(predicate,{timeout:5,interval:1,message:'bounded actual-state deadline'}),/bounded actual-state deadline/);assert.equal(helper.timers.size,0);}
});

function browserDiagnostics(){
 const source=fs.readFileSync(path.join(__dirname,'browser-shopping-extensions-check.cjs'),'utf8'),start=source.indexOf('async function failureDiagnostics('),end=source.indexOf('\nconst uuid=',start);assert.ok(start>=0&&end>start);
 const timers=new Set(),later=fn=>{const handle=setTimeout(()=>{timers.delete(handle);fn();},1);timers.add(handle);return handle;},cancel=handle=>{timers.delete(handle);clearTimeout(handle);};
 return {read:vm.runInNewContext(source.slice(start,end)+';failureDiagnostics',{safe:value=>String(value).replaceAll('test-secret','[redacted]'),setTimeout:later,clearTimeout:cancel}),timers};
}
test('shopping browser failure evidence redacts text and releases its diagnostic timer',async()=>{
 const helper=browserDiagnostics(),result=await helper.read({evaluate:async()=>({online:false,status:'test-secret',stored_list_buttons:0})});assert.equal(result.online,false);assert.equal(result.status,'[redacted]');assert.equal(result.stored_list_buttons,0);assert.equal(helper.timers.size,0);
});
test('shopping browser failure diagnostics cannot hang or replace the original failure',async()=>{
 for(const evaluate of [async()=>{throw Error('test-secret');},()=>new Promise(()=>{})]){const helper=browserDiagnostics(),result=await helper.read({evaluate});assert.equal(typeof result.unavailable,'string');assert.doesNotMatch(result.unavailable,/test-secret/);assert.equal(helper.timers.size,0);}
});
test('a filter typed while another offline action is busy still renders the filtered list afterwards',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n');
 const action=source.find(line=>line.trimStart().startsWith('async function action(fn')),handlers=source.find(line=>line.trimStart().startsWith("$('so-filter').addEventListener('input',"));
 assert.ok(action&&handlers,'Offline action and filter handlers exist');
 const elements=new Map(),renders=[];let release;
 const context={busy:false,filterPending:false,focusPending:false,revalidate(){throw Error("no focus was missed");},index:0,items:[],snapshot:{list:{items:['Milch','Brot','Milchreis']}},error:{hidden:true,textContent:''},clearError(){},fail(failure){throw failure;},
  filtered:(all,query)=>all.filter(name=>name.includes(query)),render:async()=>{renders.push([...context.items]);},
  $:id=>{if(!elements.has(id))elements.set(id,{value:'',disabled:false,events:{},addEventListener(name,fn){this.events[name]=fn;}});return elements.get(id);}};
 vm.createContext(context);vm.runInContext(action+'\n'+handlers+'\nthis.action=action;',context);
 const busyAction=context.action(()=>new Promise(resolve=>{release=resolve;}));assert.equal(context.busy,true);
 context.$('so-filter').value='Milch';context.$('so-filter').events.input();assert.deepEqual(renders,[]);
 release();await busyAction;await new Promise(resolve=>setImmediate(resolve));
 assert.deepEqual(renders,[['Milch','Milchreis']]);assert.equal(context.busy,false);
});
test('a pending filter does not bring back the list after the action returned to the library',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n');
 const action=source.find(line=>line.trimStart().startsWith('async function action(fn')),handlers=source.find(line=>line.trimStart().startsWith("$('so-filter').addEventListener('input',"));
 const elements=new Map(),renders=[];let release;
 const context={busy:false,filterPending:false,focusPending:false,revalidate(){throw Error("no focus was missed");},index:0,items:[],snapshot:{list:{items:['Milch','Brot','Milchreis']}},error:{hidden:true,textContent:''},clearError(){},fail(failure){throw failure;},
  filtered:(all,query)=>all.filter(name=>name.includes(query)),render:async()=>{renders.push([...context.items]);},
  $:id=>{if(!elements.has(id))elements.set(id,{value:'',disabled:false,hidden:false,events:{},addEventListener(name,fn){this.events[name]=fn;}});return elements.get(id);}};
 vm.createContext(context);vm.runInContext(action+'\n'+handlers+'\nthis.action=action;',context);
 // The back action shows the library and hides the list view, as library() does.
 const back=context.action(()=>new Promise(resolve=>{release=()=>{context.$('so-view').hidden=true;context.$('so-library').hidden=false;resolve();};}));
 context.$('so-filter').value='Milch';context.$('so-filter').events.input();
 release();await back;await new Promise(resolve=>setImmediate(resolve));
 assert.deepEqual(renders,[],'The pending filter does not render the list over the library');
 assert.equal(context.$('so-view').hidden,true);assert.equal(context.filterPending,false);assert.equal(context.busy,false);
});
test('a pending filter renders after a failed offline action without hiding that action error',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n');
 const action=source.find(line=>line.trimStart().startsWith('async function action(fn')),handlers=source.find(line=>line.trimStart().startsWith("$('so-filter').addEventListener('input',"));
 const elements=new Map(),renders=[],errors=[];let release;
 const context={busy:false,filterPending:false,focusPending:false,revalidate(){throw Error("no focus was missed");},index:0,items:[],snapshot:{list:{items:['Milch','Brot','Milchreis']}},error:{hidden:true,textContent:''},errorShown:false,
  clearError(){context.errorShown=false;},fail(failure){context.errorShown=true;errors.push(failure.message);},
  filtered:(all,query)=>all.filter(name=>name.includes(query)),render:async()=>{renders.push([...context.items]);},
  $:id=>{if(!elements.has(id))elements.set(id,{value:'',disabled:false,events:{},addEventListener(name,fn){this.events[name]=fn;}});return elements.get(id);}};
 vm.createContext(context);vm.runInContext(action+'\n'+handlers+'\nthis.action=action;',context);
 const failing=context.action(()=>new Promise((resolve,reject)=>{release=()=>reject(Error('Speichern abgelehnt'));}));
 context.$('so-filter').value='Milch';context.$('so-filter').events.input();
 release();await failing;await new Promise(resolve=>setImmediate(resolve));
 assert.deepEqual(errors,['Speichern abgelehnt']);assert.equal(context.errorShown,true,'The failed action keeps its error visible');
 assert.deepEqual(renders,[['Milch','Milchreis']]);assert.equal(context.busy,false);assert.equal(context.$('so-save').disabled,false);
});
// Found by review: a return to the page while a confirmation is open must not be lost. The private view revalidates
// once the confirmation closes, also when it is cancelled.
test('a focus missed while a confirmation is open revalidates the offline view after it is cancelled',async()=>{
 const element=()=>{const listeners={};return {hidden:false,disabled:false,textContent:'',value:'',checked:false,href:'',listeners,addEventListener(type,fn){(listeners[type]||=[]).push(fn);},replaceChildren(){},append(){},focus(){},querySelector:()=>element(),querySelectorAll:()=>[]};};
 const byId=new Map(),privateView=element(),panel={querySelector:selector=>{if(!byId.has(selector))byId.set(selector,element());return byId.get(selector);},querySelectorAll:selector=>selector==='[data-shopping-private]'?[privateView]:[]};
 let refreshes=0,answer;const rootListeners={};
 const client={current:{offline_allowed:false,user_id:'u',household_id:'h'},refresh:async()=>{refreshes++;},dispose(){}};
 const sandbox={navigator:{onLine:true},location:{hash:''},addEventListener(type,fn){(rootListeners[type]||=[]).push(fn);},
  document:{querySelectorAll:selector=>selector==='[data-shopping-offline]'?[panel]:[]},
  HouseholdConfirm:()=>new Promise(resolve=>{answer=resolve;}),
  HouseholdShoppingUI:{node:()=>element(),error:(code,message)=>Object.assign(Error(message),{code}),client:()=>client,UUID:/^$/,date:String,quantity:String,unit:String},
  HouseholdShoppingDevice:{observe:async()=>{},consented:()=>true,inspect:async()=>({}),fingerprint:async()=>'stored',erase:async()=>{}}};
 sandbox.globalThis=sandbox;
 vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8'),sandbox,{filename:'shopping-offline.js'});
 const settle=async()=>{for(let i=0;i<20;i++)await new Promise(resolve=>setImmediate(resolve));};
 // Connecting gives the view a current client; the missing offline permission ends that action with an error.
 for(const fn of panel.querySelector('#so-connect').listeners.click)fn();await settle();
 assert.equal(refreshes,1);
 for(const fn of panel.querySelector('#so-reset').listeners.click)fn();await settle();
 assert.equal(typeof answer,'function','the confirmation is open');
 for(const fn of rootListeners.focus)fn();await settle();
 assert.equal(refreshes,1,'nothing revalidates while the confirmation holds the view');
 answer(false);await settle();
 assert.equal(refreshes,2,'cancelling the confirmation revalidates the view for the missed focus');
 for(const fn of rootListeners.focus)fn();await settle();
 assert.equal(refreshes,3,'a later focus revalidates as before');
});
// Found while checking the same gap elsewhere: a return to the page while a device question is open reloads the device
// state once that action ends, also when the question is cancelled.
test('a focus missed while a device question is open reloads the device state after it is cancelled',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n');
 const work=source.find(line=>line.trimStart().startsWith('async function work(fn')),focus=source.find(line=>line.trimStart().startsWith("root.addEventListener('focus',"));
 assert.ok(work&&focus,'Device work helper and focus handler exist');
 let loads=0,answer;const listeners={};
 const context={busy:false,focusMissed:false,locks(){},status(){},safeFailure:String,document:{hidden:false},load:async()=>{loads++;},
  root:{addEventListener(type,fn){listeners[type]=fn;}}};
 vm.createContext(context);vm.runInContext(work+'\n'+focus.replace(/void work\(load\);\s*$/,'')+'\nthis.work=work;',context);
 const settle=async()=>{for(let i=0;i<20;i++)await new Promise(resolve=>setImmediate(resolve));};
 const asking=context.work(()=>new Promise(resolve=>{answer=resolve;}));assert.equal(context.busy,true);
 listeners.focus();await settle();assert.equal(loads,0,'nothing reloads while the question holds the panel');
 answer();await asking;await settle();
 assert.equal(loads,1,'ending the action reloads the device state for the missed focus');
 listeners.focus();await settle();assert.equal(loads,2,'a later focus reloads as before');
});
// Found by review: the replayed check must not hide the error of the action it waited for.
test('a replayed offline check keeps the error of the failed action it waited for',async()=>{
 const element=()=>{const listeners={};return {hidden:false,disabled:false,textContent:'',value:'',checked:false,href:'',listeners,addEventListener(type,fn){(listeners[type]||=[]).push(fn);},replaceChildren(){},append(){},focus(){},querySelector:()=>element(),querySelectorAll:()=>[]};};
 const byId=new Map(),panel={querySelector:selector=>{if(!byId.has(selector))byId.set(selector,element());return byId.get(selector);},querySelectorAll:()=>[]};
 let refreshes=0,answer;const rootListeners={};
 const client={current:{offline_allowed:false,user_id:'u',household_id:'h'},refresh:async()=>{refreshes++;},dispose(){}};
 const sandbox={navigator:{onLine:true},location:{hash:''},addEventListener(type,fn){(rootListeners[type]||=[]).push(fn);},
  document:{querySelectorAll:selector=>selector==='[data-shopping-offline]'?[panel]:[]},
  HouseholdConfirm:()=>new Promise(resolve=>{answer=resolve;}),
  HouseholdShoppingUI:{node:()=>element(),error:(code,message)=>Object.assign(Error(message),{code}),client:()=>client,UUID:/^$/,date:String,quantity:String,unit:String,sameScope:()=>true,scope:()=>({})},
  HouseholdShoppingDevice:{observe:async()=>{},consented:()=>true,inspect:async()=>({}),fingerprint:async()=>'stored',erase:async()=>{throw Object.assign(Error('Reset not confirmed'),{code:'DEVICE'});}}};
 sandbox.globalThis=sandbox;
 vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8'),sandbox,{filename:'shopping-offline.js'});
 const settle=async()=>{for(let i=0;i<20;i++)await new Promise(resolve=>setImmediate(resolve));};
 for(const fn of panel.querySelector('#so-connect').listeners.click)fn();await settle();
 client.current.offline_allowed=true;
 for(const fn of panel.querySelector('#so-reset').listeners.click)fn();await settle();
 for(const fn of rootListeners.focus)fn();await settle();
 answer(true);await settle();
 assert.equal(refreshes,2,'the missed focus is replayed after the failed reset');
 const error=panel.querySelector('#so-error');
 assert.equal(error.hidden,false,'the failed reset stays reported');assert.equal(error.textContent,'Reset not confirmed');
});
// The push replay keeps the failure of the action it waited for in the status.
test('a replayed device reload keeps the failure of the action it waited for',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n');
 const work=source.find(line=>line.trimStart().startsWith('async function work(fn')),focus=source.find(line=>line.trimStart().startsWith("root.addEventListener('focus',"));
 let shown='',answer,loads=0;const listeners={};
 const context={busy:false,focusMissed:false,locks(){},status(text){shown=text;},safeFailure:failure=>failure.message,document:{hidden:false},load:async()=>{loads++;shown='Aktuellen eigenen Gerätestand geladen.';},
  root:{addEventListener(type,fn){listeners[type]=fn;}}};
 vm.createContext(context);vm.runInContext(work+'\n'+focus.replace(/void work\(load\);\s*$/,'')+'\nthis.work=work;',context);
 const settle=async()=>{for(let i=0;i<20;i++)await new Promise(resolve=>setImmediate(resolve));};
 const asking=context.work(()=>new Promise((resolve,reject)=>{answer=reject;}));
 listeners.focus();answer(Error('Browserverbindung wurde nicht bestätigt entfernt.'));await asking;await settle();
 assert.equal(loads,1,'the failed action still replays the missed reload once');
 assert.equal(shown,'Browserverbindung wurde nicht bestätigt entfernt.');
});
// Found by review: a return to the page keeps the view the user is on. After going back to the library from an opened
// copy, the check shows the library again instead of reopening that copy.
test('a focus check keeps the offline library open after leaving a copy',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n');
 const revalidate=source.find(line=>line.trimStart().startsWith('function revalidate('));assert.ok(revalidate,'revalidate exists');
 // The list selection can be visible next to either; render() does not manage it, so it comes back in both cases.
 const sections={'so-selection':{hidden:false},'so-library':{hidden:false},'so-view':{hidden:true}};
 for(const viewing of [false,true]){
  sections['so-selection'].hidden=false;sections['so-library'].hidden=viewing;sections['so-view'].hidden=!viewing;let renders=0;
  const context={lease:'lease',snapshot:{id:'copy'},client:{current:{}},sequence:1,blockedAuthority:false,restoreView:null,navigator:{onLine:false},D:{valid:async()=>{}},U:{error:Error},
   panel:{querySelectorAll:()=>Object.values(sections)},$:id=>sections[id],readCopies:async()=>{},fresh(){},_householdText_shopping_offline_js:text=>text,
   render:async()=>{renders++;sections['so-library'].hidden=true;sections['so-view'].hidden=false;},
   action:async fn=>{await fn();}};
  vm.createContext(context);vm.runInContext(revalidate+'\nthis.revalidate=revalidate;',context);
  context.revalidate();await new Promise(resolve=>setImmediate(resolve));
  assert.equal(renders,viewing?1:0,viewing?'an open copy renders again':'the library does not reopen the copy');
  assert.equal(sections['so-library'].hidden,viewing);assert.equal(sections['so-view'].hidden,!viewing);
  assert.equal(sections['so-selection'].hidden,false,'the list selection stays visible'+(viewing?' next to the copy':''));
 }
});
// Found by review: a focus check that fails keeps the view it hid, so the next successful check brings the copy back
// instead of leaving every section hidden.
test('a failed focus check keeps the offline copy for the next successful one',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n');
 const revalidate=source.find(line=>line.trimStart().startsWith('function revalidate('));assert.ok(revalidate,'revalidate exists');
 const sections={'so-library':{hidden:true},'so-view':{hidden:false}};let renders=0,fail=true;
 const context={lease:'lease',snapshot:{id:'copy'},client:{current:{}},sequence:1,blockedAuthority:false,restoreView:null,navigator:{onLine:true},D:{valid:async()=>{}},U:{error:Error},
  panel:{querySelectorAll:()=>Object.values(sections)},$:id=>sections[id],fresh(){},_householdText_shopping_offline_js:text=>text,
  readCopies:async()=>{if(fail)throw Error('offline');},
  render:async()=>{renders++;sections['so-library'].hidden=true;sections['so-view'].hidden=false;},
  action:async fn=>{try{await fn();}catch{}}};
 vm.createContext(context);vm.runInContext(revalidate+'\nthis.revalidate=revalidate;',context);
 context.revalidate();await new Promise(resolve=>setImmediate(resolve));
 assert.deepEqual({renders,library:sections['so-library'].hidden,view:sections['so-view'].hidden},{renders:0,library:true,view:true},'A failed check keeps the private sections hidden');
 fail=false;context.revalidate();await new Promise(resolve=>setImmediate(resolve));
 assert.deepEqual({renders,library:sections['so-library'].hidden,view:sections['so-view'].hidden},{renders:1,library:true,view:false},'The next successful check opens the copy again');
});
// Found by review: the remembered view is dropped only after it was shown again. A render that fails keeps it for the
// next check, and the library comes back only after the device lease is checked again, so an expired lease reveals no
// stored list names.
test('a focus check keeps the view through a failed render and checks the lease before the library',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n');
 const revalidate=source.find(line=>line.trimStart().startsWith('function revalidate('));assert.ok(revalidate,'revalidate exists');
 const sections={'so-library':{hidden:true},'so-view':{hidden:false}};let renderFails=true,renders=0,leaseValid=true;
 const context={lease:'lease',snapshot:{id:'copy'},client:{current:{}},sequence:1,blockedAuthority:false,restoreView:null,navigator:{onLine:false},U:{error:Error},
  D:{valid:async()=>{if(!leaseValid)throw Error('EXPIRED');}},
  panel:{querySelectorAll:()=>Object.values(sections)},$:id=>sections[id],readCopies:async()=>{},fresh(){},_householdText_shopping_offline_js:text=>text,
  render:async()=>{renders++;if(renderFails)throw Error('lease check failed');sections['so-library'].hidden=true;sections['so-view'].hidden=false;},
  action:async fn=>{try{await fn();}catch{}}};
 vm.createContext(context);vm.runInContext(revalidate+'\nthis.revalidate=revalidate;',context);
 const settle=()=>new Promise(resolve=>setImmediate(resolve));
 context.revalidate();await settle();
 assert.deepEqual({renders,view:sections['so-view'].hidden},{renders:1,view:true},'A failed render leaves the copy hidden');
 renderFails=false;context.revalidate();await settle();
 assert.deepEqual({renders,view:sections['so-view'].hidden},{renders:2,view:false},'The next check renders the copy again');
 sections['so-view'].hidden=true;sections['so-library'].hidden=false;context.restoreView=null;leaseValid=false;
 context.revalidate();await settle();
 assert.equal(sections['so-library'].hidden,true,'An expired lease keeps the library hidden');
 leaseValid=true;context.revalidate();await settle();
 assert.deepEqual({renders,library:sections['so-library'].hidden},{renders:2,library:false},'A valid lease brings the library back without opening the copy');
});
// Found by review: lock() resets the workspace, so it also forgets the view a failed focus check kept. A later check
// then does not bring back an emptied copy view.
test('locking the offline workspace forgets the remembered view',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n');
 const lock=source.find(line=>line.trimStart().startsWith('function lock(){++sequence'));assert.ok(lock,'lock exists');
 const revalidate=source.find(line=>line.trimStart().startsWith('function revalidate('));assert.ok(revalidate,'revalidate exists');
 const sections={'so-selection':{hidden:true},'so-library':{hidden:true},'so-view':{hidden:true}};const blank={replaceChildren(){},textContent:'',value:'',checked:false};
 const context={lease:'lease',snapshot:{id:'copy'},items:[],selected:new Map(),client:{current:{}},sequence:1,blockedAuthority:false,restoreView:[sections['so-view']],navigator:{onLine:false},D:{valid:async()=>{}},U:{error:Error},
  panel:{querySelectorAll:()=>Object.values(sections)},$:id=>sections[id]||blank,readCopies:async()=>{},fresh(){},message(){},_householdText_shopping_offline_js:text=>text,
  render:async()=>{sections['so-view'].hidden=false;},action:async fn=>{try{await fn();}catch{}}};
 vm.createContext(context);vm.runInContext(lock+'\n'+revalidate+'\nthis.lock=lock;this.revalidate=revalidate;',context);
 context.lock();
 assert.equal(context.restoreView,null,'lock() forgets the remembered view');
 context.revalidate();await new Promise(resolve=>setImmediate(resolve));
 assert.equal(sections['so-view'].hidden,true,'a later focus check does not bring back the emptied copy view');
});
// Found by review: the reload for a focus missed during a failed action keeps that failure on screen, also when the
// reload fails as well; a reload failure after a successful action is shown on its own.
test('a failing reload after a missed focus keeps the action failure',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n');
 const work=source.find(line=>line.trimStart().startsWith('async function work(fn'));
 assert.ok(work,'Device work helper exists');
 const settle=async()=>{for(let i=0;i<20;i++)await new Promise(resolve=>setImmediate(resolve));};
 for(const actionFails of [true,false]){
  const shown=[];
  const context={busy:false,focusMissed:false,locks(){},status(text){shown.push(text);},safeFailure:failure=>failure.message,load:async()=>{throw Error('Reload failed');}};
  vm.createContext(context);vm.runInContext(work+'\nthis.work=work;',context);
  await context.work(async()=>{context.focusMissed=true;if(actionFails)throw Error('Local cleanup incomplete');});await settle();
  const last=shown.at(-1);
  if(actionFails)assert.ok(last.includes('Local cleanup incomplete')&&last.includes('Reload failed'),'the action failure stays with the reload failure: '+last);
  else assert.equal(last,'Reload failed','a reload failure after a successful action is shown');
 }
});
// Found by review: a focus missed during the deferred reload starts another one, which keeps the action failure too,
// also when it fails.
test('consecutive deferred reloads keep the action failure',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n');
 const work=source.find(line=>line.trimStart().startsWith('async function work(fn'));
 assert.ok(work,'Device work helper exists');
 const settle=async()=>{for(let i=0;i<30;i++)await new Promise(resolve=>setImmediate(resolve));};
 const shown=[];let loads=0;
 const context={busy:false,focusMissed:false,locks(){},status(text){shown.push(text);},safeFailure:failure=>failure.message,
  load:async()=>{loads++;if(loads===1){context.focusMissed=true;return;}throw Error('Second reload failed');}};
 vm.createContext(context);vm.runInContext(work+'\nthis.work=work;',context);
 await context.work(async()=>{context.focusMissed=true;throw Error('Local cleanup incomplete');});await settle();
 assert.equal(loads,2,'the focus missed during the first reload starts a second one');
 const last=shown.at(-1);
 assert.ok(last.includes('Local cleanup incomplete')&&last.includes('Second reload failed'),'the action failure stays through the second reload: '+last);
});
// Found by review: when the check started for a focus missed during a failed action fails too, both failures stay.
test('a failing deferred offline check keeps the action failure',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n');
 const pick=prefix=>source.find(line=>line.trimStart().startsWith(prefix));
 const lines=[pick('function fail('),pick('function clearError('),pick('async function action(')];
 assert.ok(lines.every(Boolean),'fail, clearError and action exist');
 const controls={};const $=id=>controls[id]||(controls[id]={hidden:false,disabled:false});
 const error={hidden:true,textContent:'',focus(){}};
 const context={$,error,busy:false,filterPending:false,focusPending:false,blockedAuthority:false,lock(){},render:async()=>{},
  failureMessage:failure=>failure.message,revalidate(options){context.revalidated=options;}};
 vm.createContext(context);vm.runInContext(lines.join('\n')+'\nthis.action=action;',context);
 await context.action(async()=>{throw Error('Zurücksetzen fehlgeschlagen.');});
 assert.equal(error.textContent,'Zurücksetzen fehlgeschlagen.');
 await context.action(async()=>{throw Error('Prüfung fehlgeschlagen.');},{keepError:true});
 assert.equal(error.textContent,'Zurücksetzen fehlgeschlagen. Prüfung fehlgeschlagen.','both failures stay, the action failure first');
 await context.action(async()=>{throw Error('Neuer Fehler.');});
 assert.equal(error.textContent,'Neuer Fehler.','a new action without kept error shows only its own failure');
});

// Found by review: a device change (lock) while "Kopie ersetzen?" is open cancels the yes; without one the copy is replaced.
test('a device change during the replace question cancels the replacement',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n').find(line=>line.trimStart().startsWith("$('so-refresh-current').addEventListener("));
 assert.ok(source,'the replace handler exists');
 for(const lockedMeanwhile of [true,false]){
  const listeners={},calls=[];let failure=null;
  const context={snapshot:{id:'list-1'},sequence:4,lease:null,
   $:id=>({addEventListener:(type,fn)=>{listeners[id]=fn;}}),
   action:async fn=>{try{await fn();}catch(error){failure=error;}},
   U:{error:(code,message)=>Object.assign(new Error(message),{code})},
   _householdText_shopping_offline_js:text=>text,
   HouseholdConfirm:async()=>{if(lockedMeanwhile)context.sequence++;return true;},
   fresh:()=>calls.push('fresh'),client:{refresh:async()=>calls.push('refresh')},
   saveCopy:async()=>{calls.push('save');return {lease:'l'};},open:async()=>calls.push('open'),message:()=>{},D:{}};
  vm.createContext(context);vm.runInContext(source,context);
  listeners['so-refresh-current']();
  for(let i=0;i<20;i++)await new Promise(resolve=>setImmediate(resolve));
  if(lockedMeanwhile){assert.deepEqual(calls,[],'nothing is fetched or saved after a device change');assert.equal(failure?.code,'STALE');}
  else assert.deepEqual(calls,['fresh','refresh','save','open'],'an unchanged device replaces the copy');
 }
});

// Found by review: the yes on "Gerät neu verbinden?" discards only the connection it was asked about. Its fingerprint
// is read before the record and the connection the question shows, and discard (tested below over the store) refuses
// a connection that another tab settled or replaced at any point since.
test('the reconnect question discards only the state it was asked about',async()=>{
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n');
 const start=lines.findIndex(line=>line.trimStart().startsWith('async function connect('));
 const stop=lines.findIndex((line,index)=>index>start&&line.trimStart().startsWith('const admitted=serial,'));
 assert.ok(start>=0&&stop>start,'connect and its reconnect branch exist');
 for(const refused of [false,true]){
  const calls=[];
  const context={current:{state:'ready',context:{u:1},vapid_key_id:'k1'},status:()=>{},
   load:async()=>{calls.push('load');},csrf:async()=>{},scope:c=>c,same:(a,b)=>a===b,
   fingerprint:async()=>{calls.push('fingerprint');return 'asked';},
   inspect:async()=>{calls.push('inspect');return {owner:false,vapid_key_id:'old'};},
   nativeSubscription:async()=>{calls.push('native');return {endpoint:'https://push.invalid/a'};},
   U:{error:(code,message)=>Object.assign(new Error(message),{code})},_householdText_push_device_js:text=>text,
   HouseholdConfirm:async()=>{calls.push('confirm');return true;},
   discard:async asked=>{calls.push('discard '+asked);if(refused)throw Object.assign(new Error('changed'),{code:'STALE'});return true;},
   reset:async()=>{calls.push('reset');}};
  vm.createContext(context);
  vm.runInContext(lines.slice(start,stop).join('\n')+'\n return "reached";}\nthis.connect=connect;',context);
  let outcome;try{outcome=await context.connect('granted');}catch(error){outcome=error.code;}
  const asked=['load','fingerprint','inspect','native','confirm','discard asked'];
  if(refused){assert.equal(outcome,'STALE');assert.deepEqual(calls,asked,'a refused discard ends the reconnect');}
  else{assert.equal(outcome,'reached');assert.deepEqual(calls,[...asked,'load'],'the yes discards the state read before the question');}
 }
});

// Found by review: a yes on a device removal (the clear action or a listed connection) acts only on the device state its
// question was asked about. The clear action passes the fingerprint taken before its question to discard, which removes
// nothing once the state changed; a state that cannot be read gets a question that says so, and a reset. A listed
// connection is not withdrawn once the state changed during its question. The local cleanup after an own withdrawal is
// discard's as well: a state replaced since is kept, and the status says that the server connection is disabled. An
// unreadable state is not read again after the server's removal: its question already said that nothing is removed
// locally, and a broken store must not hide that the connection is disabled. Every outcome after the server's removal
// names it, after the list reloads and also when that reload fails.
test('a device removal acts only on the state its question was asked about',async()=>{
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n');
 const clear=lines.find(line=>line.trimStart().startsWith("$('[data-push-clear]').addEventListener(")),withdraw=lines.find(line=>line.trimStart().startsWith('async function withdraw(item)'));
 assert.ok(clear&&withdraw,'the clear action and the withdrawal exist');
 const unreadable='unreadable',changed=Object.assign(new Error('changed'),{code:'STALE'});
 function panel({state='asked',meanwhile=state,refuse=false,device='d1',loadFails=false,discardFailure=null,inspectFails=false,deleteFailure=null}={}){
  const calls=[],bodies=[];let current=state,clicked,pending;
  const context={U:{error:(code,message)=>Object.assign(new Error(message),{code})},_householdText_push_device_js:text=>text,UNREADABLE:unreadable,
   fingerprint:async()=>current,HouseholdConfirm:async options=>{bodies.push(options.body);current=meanwhile;return true;},
   status:text=>{calls.push('status '+text);},safeFailure:failure=>failure.message,csrf:async()=>{calls.push('csrf');},read:async(url,options)=>{calls.push(options.method+' '+url+(options.body===undefined?'':' '+JSON.stringify(options.body)));if(deleteFailure)throw deleteFailure;},
   inspect:async()=>{if(current===unreadable||inspectFails)throw Object.assign(new Error('storage'),{code:'STORAGE'});return {device_id:device};},load:async()=>{calls.push('load');if(loadFails)throw Error('Ansicht nicht geladen.');},reset:async()=>{calls.push('reset');return true;},
   discard:async asked=>{calls.push('discard '+asked);if(discardFailure)throw discardFailure;if(refuse||asked===unreadable)throw changed;return true;},
   $:()=>({addEventListener:(_type,fn)=>{clicked=fn;}}),work:fn=>{pending=fn().then(()=>'done',error=>error.code+': '+error.message);}};
  vm.createContext(context);vm.runInContext(clear+'\n'+withdraw+'\nthis.withdraw=withdraw;',context);
  return {calls,bodies,clear:()=>{clicked();return pending;},withdraw:item=>{context.work(()=>context.withdraw(item));return pending;}};
 }
 const usual='Lokale Gerätefreigabe und Browserverbindung werden entfernt. Eine unbekannte Serverregistrierung kann danach in der Übersicht gesondert deaktiviert werden.',cleared='status Lokale Browserverbindung vollständig entfernt. Ansicht neu öffnen, bevor du erneut verbindest.';
 {const f=panel();assert.equal(await f.clear(),'done');assert.deepEqual(f.calls,['discard asked',cleared]);assert.deepEqual(f.bodies,[usual]);}
 {const f=panel({meanwhile:'changed',refuse:true});assert.equal(await f.clear(),'STALE: changed');assert.deepEqual(f.calls,['discard asked'],'the asked state goes to discard, which refuses a changed one');}
 {const f=panel({state:unreadable});assert.equal(await f.clear(),'done');assert.deepEqual(f.calls,['reset',cleared],'an unreadable state is reset after its own question');assert.match(f.bodies[0],/^Der Gerätestand ist nicht lesbar und lässt sich nicht prüfen\. .*auch eine inzwischen neu angelegte/);}
 const item={id:'s1',device_id:'d1',revision:'e'.repeat(64)},removed='POST /api/v1/core/push/subscriptions/s1/withdrawal {"revision":"'+'e'.repeat(64)+'"}',disabled='status Eigene Serververbindung deaktiviert.';
 const kept='STALE: Eigene Serververbindung deaktiviert. Der lokale Gerätestand hat sich seit der Frage geändert oder war nicht lesbar und bleibt erhalten. Ihn bei Bedarf gesondert entfernen.';
 {const f=panel();assert.equal(await f.withdraw(item),'done');assert.deepEqual(f.calls,['csrf',removed,'discard asked','load',disabled]);assert.deepEqual(f.bodies,['Listenhinweise in der App bleiben unabhängig davon.']);}
 {const f=panel({meanwhile:'changed'});assert.equal(await f.withdraw(item),'STALE: Gerätestand wurde geändert.');assert.deepEqual(f.calls,[],'the withdrawal sends nothing once the state changed');}
 {const f=panel({device:'d2'});assert.equal(await f.withdraw(item),'done');assert.deepEqual(f.calls,['csrf',removed,'load',disabled],'another device\'s connection leaves the local state alone');}
 {const f=panel({refuse:true});assert.equal(await f.withdraw(item),kept);assert.deepEqual(f.calls,['csrf',removed,'discard asked','load'],'a local state replaced after the question is kept');}
 {const f=panel({refuse:true,loadFails:true});assert.equal(await f.withdraw(item),kept+' Ansicht nicht geladen.');assert.deepEqual(f.calls,['csrf',removed,'discard asked','load'],'a failed reload keeps the outcome in view');}
 {const f=panel({state:unreadable});assert.equal(await f.withdraw(item),kept);assert.deepEqual(f.calls,['csrf',removed,'load'],'an unreadable state is not read or removed after the server\'s removal');
 const busy=Object.assign(new Error('Geräteverbindung konnte nicht lokal geprüft werden. Andere Ansichten schließen.'),{code:'DEVICE'});
 {const f=panel({discardFailure:busy});assert.equal(await f.withdraw(item),'DEVICE: Eigene Serververbindung deaktiviert. Geräteverbindung konnte nicht lokal geprüft werden. Andere Ansichten schließen.');assert.deepEqual(f.calls,['csrf',removed,'discard asked','load'],'a local failure after the server\'s removal is reported with it');}
 {const f=panel({discardFailure:busy,loadFails:true});assert.equal(await f.withdraw(item),'DEVICE: Eigene Serververbindung deaktiviert. Geräteverbindung konnte nicht lokal geprüft werden. Andere Ansichten schließen. Ansicht nicht geladen.');}
 {const f=panel({inspectFails:true});assert.equal(await f.withdraw(item),'STORAGE: Eigene Serververbindung deaktiviert. storage');assert.deepEqual(f.calls,['csrf',removed,'load'],'a failed read after the server\'s removal does not hide it');}
 // Found by the local review of round 64: a full cleanup followed by a failed reload still names the server's removal.
 {const f=panel({loadFails:true});assert.equal(await f.withdraw(item),'DEVICE: Eigene Serververbindung deaktiviert. Ansicht nicht geladen.');assert.deepEqual(f.calls,['csrf',removed,'discard asked','load']);}
 {const f=panel({device:'d2',loadFails:true});assert.equal(await f.withdraw(item),'DEVICE: Eigene Serververbindung deaktiviert. Ansicht nicht geladen.');assert.deepEqual(f.calls,['csrf',removed,'load']);}assert.match(f.bodies[0],/^Der Gerätestand dieses Geräts ist nicht lesbar und lässt sich nicht prüfen\. Deaktiviert wird die gewählte Serververbindung in dem Stand, den die Übersicht zeigt; lokal wird nichts entfernt\./);}
 // Found by the hosted review of round 64: the server refuses a withdrawal once the connection's revision changed (a
 // renewal or a re-enable since). Nothing was disabled and nothing local is touched; the list is reloaded, so the next
 // question is asked about the current revision, and a reload that fails does not hide the refusal.
 const refusal=Object.assign(new Error('inzwischen geändert; bitte neu laden und prüfen'),{code:'HTTP',status:409});
 {const f=panel({deleteFailure:refusal});assert.equal(await f.withdraw(item),'HTTP: inzwischen geändert; bitte neu laden und prüfen');assert.deepEqual(f.calls,['csrf',removed,'load'],'a refused withdrawal reloads the list and removes nothing');}
 {const f=panel({deleteFailure:refusal,loadFails:true});assert.equal(await f.withdraw(item),'HTTP: inzwischen geändert; bitte neu laden und prüfen');assert.deepEqual(f.calls,['csrf',removed,'load']);}
 {const f=panel({deleteFailure:Object.assign(new Error('Vorgang fehlgeschlagen; bitte erneut versuchen'),{code:'HTTP',status:500})});assert.equal(await f.withdraw(item),'HTTP: Vorgang fehlgeschlagen; bitte erneut versuchen');assert.deepEqual(f.calls,['csrf',removed],'another failure neither reloads nor removes anything');}
});
// Found in round 70: the withdrawal went out as a DELETE without a body, so the shipped request helper sent no CSRF
// token, the server refused it with 403, and the page took that for a lost sign-in and reset this device. The harness
// above mocks read(); this test runs the page's own read() over the shipped helper against the server's rules: a write
// without the session's token is refused with 403, and only a POST with a JSON body is routed as a withdrawal.
test('a device removal goes through the shipped request helper with the session token',async()=>{
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n'),pick=prefix=>lines.find(line=>line.trimStart().startsWith(prefix));
 const source=[pick('async function read(url,options)'),pick('async function withdraw(item)')];
 assert.ok(source.every(Boolean),'the page\'s read() and withdrawal exist');
 const token='session-token',revision='e'.repeat(64),meta={content:''},requests=[],calls=[];
 const reply=(status,data)=>{const bytes=new TextEncoder().encode(typeof data==='string'?data:JSON.stringify(data));let sent=false;return {ok:status>=200&&status<300,status,body:{getReader(){return {async read(){if(sent)return {done:true};sent=true;return {done:false,value:bytes};},async cancel(){},releaseLock(){}};}}};};
 const server=async(url,init)=>{
  const headers=init.headers||{};requests.push({url,method:init.method,token:headers['X-CSRF-Token']??null,type:headers['Content-Type']??null,body:init.body??null});
  if(init.method!=='POST'||url!=='/api/v1/core/push/subscriptions/s1/withdrawal')return reply(404,'404 page not found\n');
  if(headers['X-CSRF-Token']!==token)return reply(403,{error:'Keine Berechtigung'});
  if(headers['Content-Type']!=='application/json'||init.body!==JSON.stringify({revision}))return reply(422,{error:'Einkaufs- oder Gerätedaten sind ungültig'});
  return reply(200,{state:'disabled'});
 };
 const sandbox={document:{body:{dataset:{}},querySelector:selector=>selector==='meta[name="csrf-token"]'?meta:null},fetch:server,AbortController,TextEncoder,TextDecoder,crypto:crypto.webcrypto,setTimeout,clearTimeout,addEventListener(){},removeEventListener(){}};
 vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-extension-ui.js'),'utf8'),sandbox);
 assert.equal(typeof sandbox.HouseholdShoppingUI?.raw,'function','the shipped helper runs in browser mode');
 let pending;
 const context={U:sandbox.HouseholdShoppingUI,_householdText_push_device_js:text=>text,UNREADABLE:'unreadable',revision:0,current:{},rows:[],
  $:()=>({replaceChildren(){},addEventListener(){}}),locks:()=>{},reset:async()=>{calls.push('reset');return true;},status:text=>{calls.push('status '+text);},
  fingerprint:async()=>'asked',HouseholdConfirm:async()=>true,csrf:async()=>{calls.push('csrf');meta.content=token;},
  inspect:async()=>({device_id:'d1'}),discard:async asked=>{calls.push('discard '+asked);return true;},load:async()=>{calls.push('load');},safeFailure:failure=>failure.message,
  work:fn=>{pending=fn().then(()=>'done',error=>error.code+': '+error.message);}};
 vm.createContext(context);vm.runInContext(source.join('\n')+'\nthis.withdraw=withdraw;',context);
 context.work(()=>context.withdraw({id:'s1',device_id:'d1',revision}));
 assert.equal(await pending,'done');
 assert.deepEqual(requests,[{url:'/api/v1/core/push/subscriptions/s1/withdrawal',method:'POST',token,type:'application/json',body:JSON.stringify({revision})}],'one POST that carries the token and the listed revision');
 assert.deepEqual(calls,['csrf','discard asked','load','status Eigene Serververbindung deaktiviert.'],'the device is not reset as after a lost sign-in');
});
// The fingerprint those questions compare changes with every stored write, each part of the record on its own, and with
// the browser endpoint. A state with a part that cannot be read or serialized, a subscription without an endpoint
// included, reads as UNREADABLE every time.
test('the device fingerprint follows writes and the endpoint and reads as unreadable while a part cannot be read',async()=>{
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n'),pick=prefix=>lines.find(line=>line.trimStart().startsWith(prefix));
 const source=[pick('const UNREADABLE='),pick('function stamp('),pick('async function fingerprint()')];
 assert.ok(source.every(Boolean),'the fingerprint and its stamp exist');
 let record={epoch:'e1',revision:1,state:'registered'},endpoint='https://push.invalid/a',storage=true,native=true,subscription=null;
 const context={transaction:async(mode,fn)=>{assert.equal(mode,'readonly');if(!storage)throw Error('storage');let result;fn(record,{},value=>{result=value;});return result;},
  nativeSubscription:async()=>{if(!native)throw Error('native');return subscription||(endpoint?{endpoint}:null);}};
 vm.createContext(context);vm.runInContext(source.join('\n')+'\nthis.fingerprint=fingerprint;this.UNREADABLE=UNREADABLE;',context);
 const seen=[await context.fingerprint()];
 assert.equal(await context.fingerprint(),seen[0],'an unchanged state reads the same');
 for(const change of [()=>{record={...record,revision:2};},()=>{record={...record,epoch:'e2'};},()=>{record={epoch:'e3',revision:0,state:'disabled'};},()=>{record={...record,state:'pending'};},()=>{endpoint='https://push.invalid/b';},()=>{endpoint='';},()=>{record=undefined;}]){
  change();const next=await context.fingerprint();assert.ok(!seen.includes(next)&&next!==context.UNREADABLE,'each write or endpoint change reads differently: '+next);seen.push(next);
 }
 storage=false;assert.equal(await context.fingerprint(),context.UNREADABLE,'storage that cannot be read');
 storage=true;native=false;assert.equal(await context.fingerprint(),context.UNREADABLE,'an endpoint that cannot be read');
 native=true;subscription={};assert.equal(await context.fingerprint(),context.UNREADABLE,'a subscription without an endpoint');
 subscription=null;record={epoch:'e4',revision:1n,state:'pending'};assert.equal(await context.fingerprint(),context.UNREADABLE,'a record JSON cannot hold');
});

// The removal those questions approve, over the store: discard clears the record and unsubscribes the browser
// connection only while both are still the pair the question was asked about. The browser stand-in unsubscribes by
// registration, as Chromium does: whichever handle is asked, the registration's current subscription is removed. Tabs
// of one browser share it, as they share the store, localStorage and the Web Lock.
function pushRuntime(existing){
 const f=runtime('push-device.js',existing),locks=[],native=existing?.native||{current:null,fail:false,removed:[],gate:null,onUnsubscribe:null};
 const connection=endpoint=>({endpoint,async unsubscribe(){native.onUnsubscribe?.();if(native.gate)await native.gate;if(native.refuse)return false;const was=native.current;native.current=null;if(was)native.removed.push(was.endpoint);return Boolean(was);}});
 f.sandbox.navigator.serviceWorker.getRegistration=async()=>{native.onRead?.();if(native.fail)throw Error('native');return {pushManager:{getSubscription:async()=>native.current}};};
 if(existing?.webLocks)f.sandbox.navigator.locks=existing.webLocks;
 f.sandbox.addEventListener('household-push-lock',()=>locks.push('lock'));
 return {...f,locks,native,connection,webLocks:existing?.webLocks};
}
// A stored record and a connection (A unless given), and the fingerprint a question takes of them.
async function pushQuestion(f,current=f.connection('https://push.invalid/a')){await f.device.reset();f.native.current=current;f.native.removed.length=0;f.locks.length=0;f.messages.length=0;return {A:current,before:f.disk.raw().meta[0],asked:await f.device.fingerprint()};}
// Another tab's write of the device record, committed before the promise resolves.
function writeRecord(f){return new Promise(resolve=>{const db=f.disk.indexedDB.open().result,row=f.disk.raw().meta[0],tx=db.transaction('meta','readwrite');tx.objectStore('meta').put({...row,revision:row.revision+1});tx.oncomplete=resolve;});}
async function until(check){for(let i=0;i<500&&!check();i++)await new Promise(resolve=>setImmediate(resolve));assert.ok(check(),'the awaited state was reached');}
test('a device removal clears and unsubscribes only the state its question was asked about',async()=>{
 const stale=error=>error.code==='STALE';
 {const f=pushRuntime(),{before,asked}=await pushQuestion(f);
  assert.equal(await f.device.discard(asked),true);
  const after=f.disk.raw().meta;assert.equal(after.length,1);assert.notEqual(after[0].epoch,before.epoch,'the record is cleared');assert.equal(after[0].owner,null);
  assert.deepEqual(f.native.removed,['https://push.invalid/a']);assert.equal(f.native.current,null);assert.deepEqual(f.locks,['lock']);assert.deepEqual(copy(f.messages),[{type:'PUSH_DEVICE_RESET'}]);}
 // Each change since the question, and each read failing now, refuses the removal without locking or removing anything.
 const changes={
  'a record another tab wrote':f=>writeRecord(f),
  'a replaced connection':async f=>{f.native.current=f.connection('https://push.invalid/b');},
  'a removed connection':async f=>{f.native.current=null;},
  'a connection that cannot be read':async f=>{f.native.fail=true;},
  'a record that cannot be read':async f=>{f.disk.failNextRead();},
 };
 for(const [name,change] of Object.entries(changes)){
  const f=pushRuntime(),{asked}=await pushQuestion(f);await change(f);const stored=f.disk.raw().meta,current=f.native.current;
  await assert.rejects(f.device.discard(asked),stale,name);
  assert.deepEqual(f.disk.raw().meta,stored,name+': the record stays');assert.deepEqual(f.native.removed,[],name+': no connection is removed');assert.equal(f.native.current,current,name+': the current connection stays');
  assert.deepEqual(f.locks,[],name+': nothing is locked');assert.deepEqual(f.messages,[],name+': no reset is announced');
 }
 {// A question asked about no connection is refused while the connection cannot be read now.
  const f=pushRuntime(),{asked}=await pushQuestion(f,null);f.native.fail=true;const stored=f.disk.raw().meta;
  await assert.rejects(f.device.discard(asked),stale);assert.deepEqual(f.disk.raw().meta,stored);assert.deepEqual(f.locks,[]);}
 {// UNREADABLE cannot be compared and is refused, also while the state still reads as unreadable.
  const f=pushRuntime(),odd={async unsubscribe(){f.native.removed.push('odd');f.native.current=null;return true;}},{asked}=await pushQuestion(f,odd);
  assert.equal(asked,f.device.UNREADABLE);const stored=f.disk.raw().meta;
  await assert.rejects(f.device.discard(asked),stale);assert.deepEqual(f.disk.raw().meta,stored);assert.deepEqual(f.native.removed,[]);assert.deepEqual(f.locks,[]);}
});
test('a device removal compares inside its clearing transaction, locks before the clear and releases only the connection it compared',async()=>{
 {// A write landing between the connection read and the clearing transaction refuses the removal.
  const f=pushRuntime(),{asked}=await pushQuestion(f),db=f.disk.indexedDB.open().result,original=db.transaction;let armed=true;
  db.transaction=function(names,mode){if(armed&&mode==='readwrite'){armed=false;const row=f.disk.raw().meta[0];original.call(this,'meta','readwrite').objectStore('meta').put({...row,revision:row.revision+1});}return original.call(this,names,mode);};
  await assert.rejects(f.device.discard(asked),error=>error.code==='STALE');
  assert.equal(f.disk.raw().meta[0].revision,1,'the other write stays');assert.deepEqual(f.native.removed,[]);assert.deepEqual(f.locks,[]);}
 {// On a match the lock comes before the clear commits.
  const f=pushRuntime(),{asked}=await pushQuestion(f);let atCommit;f.disk.afterNextCommit(()=>{atCommit=[...f.locks];});
  assert.equal(await f.device.discard(asked),true);assert.deepEqual(atCommit,['lock']);}
 {// A connection that replaced the compared one after the clear is kept. The browser removes whichever subscription is
  // current, so the removal reads it again and leaves one that is no longer the compared one; the cleanup is reported
  // incomplete.
  const f=pushRuntime(),{asked}=await pushQuestion(f),B=f.connection('https://push.invalid/b');
  f.disk.afterNextCommit(()=>{f.native.current=B;});
  await assert.rejects(f.device.discard(asked),error=>error.code==='DEVICE');
  assert.deepEqual(f.native.removed,[]);assert.equal(f.native.current,B,'the new connection stays');}
 {// A clear failing after the match still removes the matched connection and reports the cleanup incomplete.
  const f=pushRuntime(),{asked}=await pushQuestion(f);f.disk.failNextWrite();
  await assert.rejects(f.device.discard(asked),error=>error.code==='DEVICE');
  assert.deepEqual(f.native.removed,['https://push.invalid/a']);assert.deepEqual(f.locks,['lock']);}
 {// A browser that does not confirm the unsubscribe leaves the cleanup incomplete.
  const f=pushRuntime(),{asked}=await pushQuestion(f);f.native.refuse=true;
  await assert.rejects(f.device.discard(asked),error=>error.code==='DEVICE');
  assert.equal(f.native.current.endpoint,'https://push.invalid/a');assert.deepEqual(f.locks,['lock']);}
 // Found by review: a question asked about no connection is not answered with a full removal when a subscription
 // appears after the removal read the connection, before its clear (as the review describes) or after it. The
 // subscription stays, as the question did not show it, and the cleanup is reported incomplete.
 for(const when of ['before the clear','after the clear']){
  const f=pushRuntime(),{before,asked}=await pushQuestion(f,null),S=f.connection('https://push.invalid/s');
  if(when==='after the clear')f.disk.afterNextCommit(()=>{f.native.current=S;});
  else{const db=f.disk.indexedDB.open().result,original=db.transaction;let armed=true;db.transaction=function(names,mode){if(armed&&mode==='readwrite'){armed=false;f.native.current=S;}return original.call(this,names,mode);};}
  await assert.rejects(f.device.discard(asked),error=>error.code==='DEVICE',when);
  assert.notEqual(f.disk.raw().meta[0].epoch,before.epoch,when+': the asked record is cleared');assert.deepEqual(f.native.removed,[],when);assert.equal(f.native.current,S,when+': the subscription that appeared stays');
 }
 {// Nothing compared and still nothing: the removal is complete.
  const f=pushRuntime(),{asked}=await pushQuestion(f,null);
  assert.equal(await f.device.discard(asked),true);assert.equal(f.native.current,null);assert.deepEqual(f.locks,['lock']);}
});
// Removals and subscribes share one Web Lock across the browser's tabs. A removal holds it from reading the connection
// again until the browser's unsubscribe settles, and one that finds it taken refuses instead of waiting.
function webLocks(){let held=false;return {get held(){return held;},take(){held=true;},free(){held=false;},request(name,options,fn){assert.equal(name,'household-push-connection');assert.equal(options?.ifAvailable,true,'a taken lock refuses');if(held)return Promise.resolve().then(()=>fn(null));held=true;return Promise.resolve().then(()=>fn({name})).finally(()=>{held=false;});}};}
test('a removal holds the connection lock from its read until the browser answers, and a taken lock refuses it before anything changes',async()=>{
 const webLock=webLocks(),f=pushRuntime({webLocks:webLock}),{asked}=await pushQuestion(f),seen=[];let open;
 f.native.onRead=()=>seen.push('read '+webLock.held);f.disk.afterNextCommit(()=>seen.push('clear '+webLock.held));
 f.native.gate=new Promise(resolve=>{open=resolve;});f.native.onUnsubscribe=()=>seen.push('unsubscribe '+webLock.held);
 const first=f.device.discard(asked);
 await until(()=>seen.includes('unsubscribe true'));
 assert.deepEqual(seen,['read true','clear true','read true','unsubscribe true'],'the read, the clear, the check and the unsubscribe run under the lock');
 // Another tab removes the state it sees now: it finds the lock taken and refuses before it clears or locks anything.
 const g=pushRuntime({disk:f.disk,values:f.values,clock:f.clock,native:f.native,webLocks:webLock}),again=await g.device.fingerprint(),stored=f.disk.raw().meta;
 seen.length=0;
 await assert.rejects(g.device.discard(again),error=>error.code==='DEVICE'&&error.message==='Geräteverbindung konnte nicht lokal geprüft werden. Andere Ansichten schließen.');
 assert.deepEqual(f.disk.raw().meta,stored,'the other tab clears nothing');assert.deepEqual(g.locks,[],'the other tab locks nothing');assert.deepEqual(seen,[],'the other tab reads and unsubscribes nothing');
 assert.equal(webLock.held,true,'the first removal still holds the lock');
 open();assert.equal(await first,true);assert.deepEqual(f.native.removed,['https://push.invalid/a']);assert.equal(webLock.held,false,'the lock is released once the browser answered');
});
// The caller gets an answer after at most 20 s, while the lock stays held until the browser answers.
test('a removal answers its caller after its bound and keeps the lock until the browser answers',async()=>{
 const webLock=webLocks(),f=pushRuntime({webLocks:webLock}),{asked}=await pushQuestion(f),timers=[],realSet=f.sandbox.setTimeout;let open,unsubscribing=false;
 f.sandbox.setTimeout=(fn,ms)=>{if(ms===20000){timers.push(fn);return 0;}return realSet(fn,ms);};
 f.native.gate=new Promise(resolve=>{open=resolve;});f.native.onUnsubscribe=()=>{unsubscribing=true;};
 const first=f.device.discard(asked);
 await until(()=>unsubscribing);
 assert.equal(timers.length,1,'the removal is bounded at 20 s for its caller');timers[0]();
 await assert.rejects(first,error=>error.code==='DEVICE'&&error.message==='Gerätehinweise sind gesperrt; die vollständige lokale Bereinigung konnte nicht bestätigt werden. Erneut entfernen.');
 assert.equal(webLock.held,true,'the lock stays held while the browser has not answered');
 open();await until(()=>!webLock.held);assert.deepEqual(f.native.removed,['https://push.invalid/a']);
});
// connect releases a subscription it found stale after its subscribe under the same lock, only while it is current.
test('a stale subscription is released under the connection lock and only while it is still the current one',async()=>{
 const webLock=webLocks(),f=pushRuntime({webLocks:webLock}),{A}=await pushQuestion(f),seen=[],B=f.connection('https://push.invalid/b');
 f.native.onUnsubscribe=()=>seen.push(webLock.held);
 f.native.current=B;assert.equal(await f.device.release(A),false,'a replaced subscription is not removed');assert.equal(f.native.current,B);
 f.native.current=A;webLock.take();
 await assert.rejects(f.device.release(A),error=>error.code==='DEVICE');assert.equal(f.native.current,A,'a taken lock removes nothing');assert.deepEqual(seen,[]);
 webLock.free();assert.equal(await f.device.release(A),true);assert.deepEqual(seen,[true]);assert.equal(f.native.current,null);
});
// A subscribe confirms its staged record under the lock: stage() wrote it, and nothing has replaced it since.
test('a subscribe goes ahead only while its staged record is still the stored one',async()=>{
 const own={user_id:id(1),household_id:id(2),session_scope:'a'.repeat(64),auth_scope:'b'.repeat(64)},key='c'.repeat(64),f=pushRuntime();await f.device.reset();
 const ticket=await f.device.stage(own,key);assert.equal(await f.device.staged(ticket),true);
 await writeRecord(f);assert.equal(await f.device.staged(ticket),false,'another tab\'s write replaces it');
 const second=await f.device.stage(own,key);assert.equal(await f.device.staged(second),true);
 f.disk.failNextRead();assert.equal(await f.device.staged(second),false,'a failed read counts as replaced');assert.equal(await f.device.staged(second),true);
 assert.equal(await f.device.staged({...second,owner:{...own,auth_scope:'f'.repeat(64)}}),false,'another owner does not match');
 assert.equal(await f.device.staged({...second,epoch:id(9)}),false,'another epoch does not match');
 await f.device.reset();assert.equal(await f.device.staged(second),false,'a reset replaces it');
 const third=await f.device.stage(own,key);assert.equal(await f.device.staged({...third,serial:third.serial-1}),false,'a ticket from before a lock-out does not match');
});
// Found by the hosted review of round 65: a registration's local confirmation checks the staged record again inside its
// transaction. A reset, another tab's write, a lock-out, another epoch or another owner since stage() refuses it and
// leaves the stored record as it is; only an unchanged ticket marks the record registered.
test('a registration is confirmed locally only while its staged record is still the stored one',async()=>{
 const own={user_id:id(1),household_id:id(2),session_scope:'a'.repeat(64),auth_scope:'b'.repeat(64)},key='c'.repeat(64),f=pushRuntime();await f.device.reset();
 const result=ticket=>({id:id(7),device_id:ticket.device_id,state:'registered',vapid_key_id:key,registered_at:new Date(now).toISOString(),revision:'b'.repeat(64),endpoint_digest:'d'.repeat(64)});
 const refused=async(ticket,why)=>{const before=f.disk.raw();await assert.rejects(f.device.registered(ticket,result(ticket)),error=>error.code==='STALE',why);assert.deepEqual(f.disk.raw(),before,why+': the stored record is unchanged');};
 const ticket=await f.device.stage(own,key);assert.equal(f.disk.raw().meta[0].state,'pending');
 await f.device.registered(ticket,result(ticket));
 const [confirmed]=f.disk.raw().meta;assert.equal(confirmed.state,'registered');assert.equal(confirmed.subscription_id,id(7));
 const second=await f.device.stage(own,key);await f.device.reset();await refused(second,'a reset before the confirmation');
 const third=await f.device.stage(own,key);await writeRecord(f);await refused(third,'another tab\'s write');
 const fourth=await f.device.stage(own,key);
 await refused({...fourth,serial:fourth.serial-1},'a ticket from before a lock-out');
 await refused({...fourth,epoch:id(9)},'another epoch');
 await refused({...fourth,owner:{...own,auth_scope:'f'.repeat(64)}},'another owner');
 await f.device.registered(fourth,result(fourth));assert.equal(f.disk.raw().meta[0].state,'registered','the unchanged ticket is confirmed');
});
// reset() is the revocation path (sign-out, account switch, a refused session): it removes the connection without
// waiting for the connection lock, which another tab may hold.
test('a reset revokes without waiting for the connection lock',async()=>{
 const webLock=webLocks(),f=pushRuntime({webLocks:webLock});await pushQuestion(f);webLock.take();
 assert.equal(await f.device.reset(),true);assert.deepEqual(f.native.removed,['https://push.invalid/a']);assert.equal(webLock.held,true,'the other holder keeps its lock');
});
// Device notifications are offered only where Web Locks coordinate the browser connection, so a removal in a browser
// without them never meets a subscribe from another Household tab.
test('device notifications are offered only with Web Locks',()=>{
 const line=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n').find(line=>line.trimStart().startsWith('const available='));
 assert.ok(line,'the availability check exists');
 for(const [locks,expected] of [[{request(){}},true],[undefined,false]]){
  const context={root:{isSecureContext:true,Notification:{},PushManager:{}},navigator:{serviceWorker:{},locks}};
  vm.createContext(context);vm.runInContext(line+'\nthis.available=available;',context);
  assert.equal(context.available(),expected,locks?'with Web Locks':'without Web Locks');
 }
});
// Found by review: the browser removes whichever subscription is current. A subscribe therefore holds the connection
// lock until the browser answers. It subscribes only while its staged record is still the stored one, removes the new
// subscription under the lock when that record was replaced meanwhile, and a subscription found stale afterwards is
// released only while it is still the current one.
// Found by the local review of round 64: the connection is settled in one hold of the lock. The browser's subscription
// is read again there; one read before is adopted only while it is still that one, and a subscribe runs only where none
// was read and none has appeared.
// Found by the hosted review of round 64: a revocation (invalidate(): the serial moves, and until round 65 the page's
// lock listener also cleared the shared ticket) after the hold, of a subscription made or adopted, or during the locked
// re-read of an adopted one, releases it while it is still current and ends with STALE, not with a TypeError.
// Found by the hosted review of round 65: the record is staged in the same hold, so a connect refused the lock stages
// nothing. The hold stages only under the serial read where the record was staged before (until round 65, before the
// hold): a revocation before the hold stops the connect before anything is written, and a reconnect's own discard,
// which revokes as well, comes before that read.
test('a connect settles its subscription under the connection lock and a stale one is released only while current',async()=>{
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n');
 const start=lines.findIndex(line=>line.trimStart().startsWith('async function connect('));
 const stop=lines.findIndex((line,index)=>index>start&&line.trimStart().startsWith('try{'));
 assert.ok(start>=0&&stop>start,'connect and its subscribe exist');
 const key=Buffer.from([4,...Array(64).fill(7)]).toString('base64url'),S={endpoint:'https://push.invalid/s'};
 for(const when of ['fresh','removed before','during','during, not removed','during, not confirmed','after','appeared','reused','reused, gone','reused, replaced','reused, removed before','reused, after','reused, revoked during the read','revoked during the read','refused','revoked before the hold','reconnected']){
  const calls=[],answers=when.endsWith('removed before')?[false]:when.startsWith('during')?[true,false]:[true,true];let held=false;
  const reads=when==='reconnected'?[S,null]:when==='appeared'?[null,S]:when==='reused'||when==='reused, after'||when==='reused, revoked during the read'?[S,S]:when==='reused, gone'?[S,null]:when==='reused, replaced'?[S,{endpoint:'https://push.invalid/other'}]:when==='reused, removed before'?[S,S]:[null,null];
  const made={endpoint:'https://push.invalid/new',unsubscribe:async()=>{calls.push('unsubscribe '+(held?'locked':'unlocked'));if(when==='during, not removed')throw Error('push service');return when!=='during, not confirmed';}};
  const revoke=()=>{context.serial++;context.ticket=null;};
  const context={current:{state:'ready',context:{u:1},vapid_key_id:'k1',application_server_key:key},ticket:null,serial:1,rows:[],listedAt:Date.now(),status:()=>{},load:async()=>{},csrf:async()=>{},scope:c=>c,same:(a,b)=>a===b,
   fingerprint:async()=>'asked',inspect:async()=>when.startsWith('reused')?{owner:{u:1},vapid_key_id:'k1'}:when==='reconnected'?{owner:false,vapid_key_id:'old'}:null,bounded:promise=>promise,atob,
   stage:async()=>{calls.push('stage '+(held?'locked':'unlocked'));return {serial:context.serial};},
   HouseholdConfirm:async()=>{calls.push('confirm');return true;},discard:async()=>{calls.push('discard');context.serial++;return true;},
   nativeSubscription:async()=>{calls.push('read '+(held?'locked':'unlocked'));if(held&&when.endsWith('revoked during the read'))revoke();return reads.shift()??null;},
   staged:async()=>{calls.push('staged '+(held?'locked':'unlocked'));return answers.shift();},
   U:{error:(code,message)=>Object.assign(new Error(message),{code})},_householdText_push_device_js:text=>text,
   navigator:{serviceWorker:{ready:Promise.resolve({pushManager:{subscribe:async()=>{calls.push('subscribe '+(held?'locked':'unlocked'));return made;}}})}},
   exclusive:async fn=>{if(when==='refused')throw Object.assign(new Error('Geräteverbindung konnte nicht lokal geprüft werden. Andere Ansichten schließen.'),{code:'DEVICE'});if(when==='revoked before the hold')revoke();
    held=true;try{return await fn();}finally{held=false;if(when==='after'||when==='reused, after')revoke();}},
   release:async subscription=>{calls.push('release '+subscription.endpoint);return true;}};
  vm.createContext(context);
  vm.runInContext(lines.slice(start,stop).join('\n')+'\n return subscription;}\nthis.connect=connect;',context);
  let outcome;try{outcome=(await context.connect('granted')).endpoint;}catch(error){outcome=error.code+': '+error.message;}
  const looked=['read unlocked','read locked'],adopted=[...looked,'stage locked','staged locked'],checked=[...adopted,'subscribe locked','staged locked'];
  if(when==='fresh'){assert.equal(outcome,'https://push.invalid/new');assert.deepEqual(calls,checked,'the subscription is read again under the lock before the record is staged and confirmed, then the subscribe, and the record after it');}
  if(when==='removed before'){assert.equal(outcome,'STALE: Gerätefreigabe wurde inzwischen aufgehoben.');assert.deepEqual(calls,adopted,'a record replaced before the subscribe subscribes nothing');}
  if(when==='appeared'){assert.equal(outcome,'STALE: Gerätestand wurde geändert.');assert.deepEqual(calls,looked,'a subscription that appeared since the first read is neither subscribed over nor staged over');}
  if(when==='reused'){assert.equal(outcome,S.endpoint);assert.deepEqual(calls,adopted,'the subscription read before is adopted under the lock while it is still that one');}
  if(when==='reused, gone'||when==='reused, replaced'){assert.equal(outcome,'STALE: Gerätestand wurde geändert.',when);assert.deepEqual(calls,looked,'a subscription gone or replaced since the first read is not adopted, and nothing is staged');}
  if(when==='reused, removed before'){assert.equal(outcome,'STALE: Gerätefreigabe wurde inzwischen aufgehoben.');assert.deepEqual(calls,adopted,'a record replaced after it was staged adopts nothing');}
  if(when==='during'){assert.equal(outcome,'STALE: Verspätete Browserverbindung wurde verworfen.');assert.deepEqual(calls,[...checked,'unsubscribe locked'],'a record replaced during the subscribe removes the new subscription under the lock');}
  if(when.startsWith('during, not')){assert.equal(outcome,'DEVICE: Verspätete Browserverbindung konnte nicht entfernt werden.',when);assert.deepEqual(calls,[...checked,'unsubscribe locked'],'a late subscription that was not removed is not reported as discarded');}
  if(when==='after'){assert.equal(outcome,'STALE: Gerätefreigabe wurde inzwischen aufgehoben.');assert.deepEqual(calls,[...checked,'release https://push.invalid/new'],'a stale subscription is released, not unsubscribed blindly');}
  if(when==='refused'){assert.equal(outcome,'DEVICE: Geräteverbindung konnte nicht lokal geprüft werden. Andere Ansichten schließen.');assert.deepEqual(calls,['read unlocked'],'a connect refused the lock stages nothing');}
  if(when==='revoked before the hold'){assert.equal(outcome,'STALE: Gerätefreigabe wurde inzwischen aufgehoben.');assert.deepEqual(calls,['read unlocked'],'a revocation before the hold stops the connect before its record is staged');}
  if(when==='reconnected'){assert.equal(outcome,'https://push.invalid/new');assert.deepEqual(calls,['read unlocked','confirm','discard',...checked.slice(1)],'the reconnect\'s own discard does not stop the connect it belongs to');}
  if(when==='reused, after'){assert.equal(outcome,'STALE: Gerätefreigabe wurde inzwischen aufgehoben.');assert.deepEqual(calls,[...adopted,'release '+S.endpoint],'an adopted subscription is released after a revocation while it is still current');}
  if(when.endsWith('revoked during the read')){assert.equal(outcome,'STALE: Gerätefreigabe wurde inzwischen aufgehoben.',when);assert.deepEqual(calls,looked,'a revocation while the hold reads the subscription stops the connect before its record is staged, and it releases nothing it neither made nor adopted');}
 }
});

// Found by the hosted review of round 64: after the subscription settles, the connect registers with the ticket that
// stage() returned. A revocation during the request moves the serial (until round 65 the page's lock listener also
// cleared the shared ticket), and the local confirmation then refuses with STALE instead of failing on a cleared ticket.
// The request names the revision of this device's connection as the list showed it ('' where it showed none), so the
// server refuses it once a withdrawal or another registration changed that connection meanwhile.
// Found by the local review of round 66: the page's timers do not run while it or the device sleeps, so the request
// leaves only within two minutes of its list by the wall clock; Core Push keeps a withdrawn connection for ten.
test('a connect registers with its own ticket and names the listed revision',async()=>{
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n');
 const start=lines.findIndex(line=>line.trimStart().startsWith('async function connect('));
 const stop=lines.findIndex((line,index)=>index>start&&line.trimStart().startsWith('async function recover('));
 assert.ok(start>=0&&stop>start,'connect exists');
 const S={endpoint:'https://push.invalid/s',toJSON:()=>({endpoint:'https://push.invalid/s',keys:{p256dh:'p',auth:'a'}})};
 const device=id(5),key='c'.repeat(64),revision='e'.repeat(64),owner={u:1};
 const uncertain='status Registrierungsausgang ungewiss. Dieselbe Gerätekennung bleibt erhalten; aktuellen Status prüfen statt neue Verbindung anlegen.';
 const registeredStatus='status Eigene Geräteverbindung am Server registriert. Eine spätere Anzeige ist damit noch nicht bestätigt.';
 const posted='POST /api/v1/core/push/subscriptions',context='GET /api/v1/core/push/context';
 const outdated='STALE: Geräteübersicht ist veraltet. Es wurde nichts registriert; erneut verbinden.';
 for(const when of ['none listed','listed','listed twice','revoked during the request','refused','listed a while ago','listed long ago','listed in the future']){
  const calls=[],bodies=[],other={device_id:id(6),revision:'f'.repeat(64)};
  const rows=when==='listed'?[other,{device_id:device,revision}]:when==='listed twice'?[{device_id:device,revision},{device_id:device,revision:'d'.repeat(64)}]:[other];
  const listedAt=Date.now()+({'listed a while ago':-110000,'listed long ago':-121000,'listed in the future':60000}[when]??0);
  const page={current:{state:'ready',context:owner,vapid_key_id:key,application_server_key:'unused'},ticket:null,serial:1,rows,listedAt,
   status:text=>{calls.push('status '+text);},load:async()=>{calls.push('load');},csrf:async()=>{},scope:c=>c,same:(a,b)=>a===b,core:value=>value,
   fingerprint:async()=>'asked',inspect:async()=>({owner,vapid_key_id:key}),nativeSubscription:async()=>S,
   stage:async()=>{const ticket={serial:page.serial,device_id:device,vapid_key_id:key,owner};page.ticket=ticket;return ticket;},
   staged:async()=>true,bounded:promise=>promise,atob,exclusive:async fn=>fn(),release:async()=>{calls.push('release');return true;},subscriptionBody:P.subscriptionBody,
   U:{error:(code,message)=>Object.assign(new Error(message),{code})},_householdText_push_device_js:text=>text,navigator:{serviceWorker:{ready:Promise.resolve({})}},
   read:async(url,options={})=>{calls.push((options.method||'GET')+' '+url);if(options.method!=='POST')return {context:owner,vapid_key_id:key};bodies.push(options.body);
    if(when==='refused')throw Object.assign(new Error('inzwischen geändert; bitte neu laden und prüfen'),{code:'HTTP',status:409});
    if(when==='revoked during the request'){page.serial++;page.ticket=null;}
    return {id:id(7),device_id:device,state:'registered',vapid_key_id:key,registered_at:new Date(now).toISOString(),revision:'b'.repeat(64),endpoint_digest:'d'.repeat(64)};},
   registered:async(ticket,result)=>{calls.push('registered '+result.id);if(page.serial!==ticket.serial)throw Object.assign(new Error('Gerätefreigabe wurde während der Anfrage geändert. Aktuellen Status prüfen.'),{code:'STALE'});}};
  vm.createContext(page);vm.runInContext(lines.slice(start,stop).join('\n')+'\nthis.connect=connect;',page);
  let outcome='done';try{await page.connect('granted');}catch(error){outcome=error.code+': '+error.message;}
  if(when==='listed long ago'||when==='listed in the future'){assert.equal(outcome,outdated,when);assert.deepEqual(calls,['load'],when+': nothing is registered');}
  if(when==='none listed'||when==='listed'||when==='listed a while ago'){assert.equal(outcome,'done',when);assert.equal(bodies[0].replaces,when==='listed'?revision:'',when);assert.equal(bodies[0].device_id,device);assert.deepEqual(calls,['load',posted,context,'registered '+id(7),'load',registeredStatus]);}
  if(when==='listed twice'){assert.equal(outcome,'FORMAT: Serververbindung ist nicht vollständig lesbar.');assert.deepEqual(calls,['load'],'an ambiguous list registers nothing');}
  if(when==='revoked during the request'){assert.equal(outcome,'STALE: Gerätefreigabe wurde während der Anfrage geändert. Aktuellen Status prüfen.');assert.deepEqual(calls,['load',posted,context,'registered '+id(7),uncertain]);}
  if(when==='refused'){assert.equal(outcome,'HTTP: inzwischen geändert; bitte neu laden und prüfen');assert.equal(bodies[0].replaces,'');assert.deepEqual(calls,['load',posted,uncertain],'a refused registration confirms nothing locally');}
 }
});

// Found by the hosted review of round 65 (part B): the status check confirms a registration still pending here only by
// this device's server connection that addresses the browser's current subscription. One that addresses another
// subscription, from a registration that replaced it, is not adopted, nor is any while the browser has none. The
// confirmation names the device state the check read, so a revocation while the subscription is read refuses it, and
// it looks the connection up in the latest list, so one that a reload meanwhile shows withdrawn is not adopted.
test('a pending registration is confirmed only by the connection that addresses this browser subscription',async()=>{
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n');
 const start=lines.findIndex(line=>line.trimStart().startsWith('async function recover('));
 assert.ok(start>=0,'recover exists');
 const S={endpoint:'https://fcm.googleapis.com/fcm/send/current'},device=id(5),key='c'.repeat(64),owner={u:1};
 const mine=await P.endpointDigest(S.endpoint),theirs=await P.endpointDigest('https://fcm.googleapis.com/fcm/send/replaced');
 const pending={state:'pending',epoch:id(4),revision:3,device_id:device,owner,vapid_key_id:key};
 const row=(digest,extra={})=>({id:id(7),device_id:device,state:'registered',vapid_key_id:key,endpoint_digest:digest,...extra});
 const found='status Dieselbe eigene Geräteverbindung am Server gefunden.',missing='status Keine passende bestätigte Verbindung gefunden. Nur ausdrücklich erneut verbinden oder entfernen.';
 const cases={
  'this subscription':{rows:[row(mine)],expect:['load','registered '+id(7)+' serial 1','load',found]},
  'another subscription':{rows:[row(theirs)],expect:['load',missing]},
  'no subscription':{rows:[row(mine)],native:null,expect:['load',missing]},
  'another device':{rows:[row(mine,{device_id:id(6)})],expect:['load',missing]},
  'disabled':{rows:[row(mine,{state:'disabled'})],expect:['load',missing]},
  'twice':{rows:[row(mine),row(mine,{id:id(8)})],expect:['load',missing]},
  'revoked during the check':{rows:[row(mine)],revoke:true,expect:['load','registered '+id(7)+' serial 1'],outcome:'STALE'},
  'withdrawn during the check':{rows:[row(mine)],reloaded:[row(mine,{state:'disabled'})],expect:['load',missing]},
  'not pending':{rows:[row(mine)],local:{...pending,state:'registered'},expect:['load','status Aktuellen eigenen Gerätestand geladen. quiet']},
 };
 for(const [when,{rows,native=S,revoke=false,reloaded=null,expect,outcome='done',local=pending}] of Object.entries(cases)){
  const calls=[];
  const page={serial:1,rows:[],status:(text,quiet)=>{calls.push('status '+text+(quiet?' quiet':''));},
   load:async()=>{calls.push('load');page.rows=rows;return local;},
   nativeSubscription:async()=>{if(revoke)page.serial++;if(reloaded)page.rows=reloaded;return native;},endpointDigest:P.endpointDigest,
   registered:async(ticket,result)=>{calls.push('registered '+result.id+' serial '+ticket.serial);const {serial:_serial,...asked}=ticket;assert.deepEqual(asked,{epoch:local.epoch,revision:local.revision,device_id:device,owner,vapid_key_id:key},when);if(page.serial!==ticket.serial)throw Object.assign(new Error('stale'),{code:'STALE'});},
   _householdText_push_device_js:text=>text};
  vm.createContext(page);vm.runInContext(lines[start]+'\nthis.recover=recover;',page);
  let actual='done';try{await page.recover();}catch(error){actual=error.code;}
  assert.equal(actual,outcome,when);assert.deepEqual(calls,expect,when);
 }
});

// Found by the local review of round 64: an older tab whose record a newer one replaced must not remove the
// subscription the newer one adopted. Adopting takes the lock, so it cannot happen during the older tab's hold and sees
// what is current after it; and a tab that read no subscription never subscribes over one another tab made since,
// because the browser would return that one and the tab could then remove a subscription it did not make. Two tabs
// share the browser's subscription, the stored record and the lock.
// Found by the hosted review of round 65: staging takes the lock as well, so a newer tab refused the lock leaves the
// older tab's record as it is, and the older tab keeps the subscription it made.
test('a tab never removes a subscription another tab made or adopted',async()=>{
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/push-device.js'),'utf8').split('\n');
 const start=lines.findIndex(line=>line.trimStart().startsWith('async function connect('));
 const stop=lines.findIndex((line,index)=>index>start&&line.trimStart().startsWith('try{'));
 assert.ok(start>=0&&stop>start,'connect and its subscribe exist');
 const key=Buffer.from([4,...Array(64).fill(7)]).toString('base64url');
 function browser(){
  const shared={locked:false,current:null,revision:0,removed:[],subscribes:0};
  const S={endpoint:'https://push.invalid/s',unsubscribe:async()=>{if(shared.current!==S)return false;shared.current=null;shared.removed.push(S.endpoint);return true;}};
  const tab=({gate,reads,during}={})=>{
   const context={current:{state:'ready',context:{u:1},vapid_key_id:'k1',application_server_key:key},ticket:null,serial:1,rows:[],listedAt:Date.now(),status:()=>{},load:async()=>{},csrf:async()=>{},scope:c=>c,same:(a,b)=>a===b,
    fingerprint:async()=>'asked',inspect:async()=>({owner:{u:1},vapid_key_id:'k1'}),nativeSubscription:async()=>reads?.length?reads.shift():shared.current,
    stage:async()=>({serial:1,revision:++shared.revision}),staged:async ticket=>ticket.revision===shared.revision,bounded:promise=>promise,atob,
    U:{error:(code,message)=>Object.assign(new Error(message),{code})},_householdText_push_device_js:text=>text,
    navigator:{serviceWorker:{ready:Promise.resolve({pushManager:{subscribe:async()=>{shared.subscribes++;shared.current=shared.current||S;during?.();if(gate)await gate;return shared.current;}}})}},
    exclusive:async fn=>{if(shared.locked)throw Object.assign(new Error('busy'),{code:'DEVICE'});shared.locked=true;try{return await fn();}finally{shared.locked=false;}},
    release:async()=>false};
   vm.createContext(context);vm.runInContext(lines.slice(start,stop).join('\n')+'\n return subscription;}\nthis.connect=connect;',context);
   return context.connect('granted').then(value=>value.endpoint,error=>error.code+': '+error.message);
  };
  return {shared,S,tab};
 }
 {// A newer tab reads the subscription an older tab is still making. It is refused the lock before it stages anything,
  // so the older tab keeps its record and the subscription it made (until round 65 the newer tab staged over that
  // record first, and the older tab then removed its own subscription).
  const {shared,S,tab}=browser();let open;const older=tab({gate:new Promise(resolve=>{open=resolve;})});
  await until(()=>shared.current!==null);
  assert.equal(await tab(),'DEVICE: busy','the newer tab adopts nothing while the older one holds the lock');
  assert.equal(shared.revision,1,'the refused tab stages nothing');
  open();assert.equal(await older,S.endpoint,'the older tab keeps the subscription it made');
  assert.equal(shared.current,S);assert.deepEqual(shared.removed,[]);assert.equal(shared.subscribes,1);
 }
 {// A removal or a reset that replaces the record during the subscribe still has the hold remove the subscription it
  // made, before the lock is released.
  const {shared,S,tab}=browser();
  assert.equal(await tab({during:()=>{shared.revision++;}}),'STALE: Verspätete Browserverbindung wurde verworfen.');
  assert.equal(shared.current,null);assert.deepEqual(shared.removed,[S.endpoint]);assert.equal(shared.subscribes,1);
 }
 {// Once the older tab kept the subscription it made, the newer tab adopts it under the lock and it stays.
  const {shared,S,tab}=browser();assert.equal(await tab(),S.endpoint,'the older tab makes and keeps its subscription');
  assert.equal(await tab(),S.endpoint,'the newer tab adopts the current subscription');
  assert.equal(shared.current,S);assert.deepEqual(shared.removed,[]);assert.equal(shared.subscribes,1,'the newer tab subscribes nothing');
 }
 {// A tab that read no subscription finds one another tab made since. It stops before it stages, so the other tab's
  // stored record stays as it is (in round 66 it was replaced by a pending one first), and it subscribes nothing, so a
  // record replaced at the same time cannot make it remove that subscription.
  const {shared,S,tab}=browser();assert.equal(await tab(),S.endpoint);
  assert.equal(await tab({reads:[null],during:()=>{shared.revision++;}}),'STALE: Gerätestand wurde geändert.');
  assert.equal(shared.revision,1,'the refused tab leaves the other tab\'s stored record as it is');
  assert.equal(shared.current,S,'the other tab\'s subscription stays');assert.deepEqual(shared.removed,[]);assert.equal(shared.subscribes,1);
 }
});

// Found by review: "Alle Lesekopien löschen?" erases only the stored state it was asked about. Another tab's write while
// the question was open, or one landing just before the erase transaction, refuses it without locking or revoking anything,
// and so does a read failing in the erase. A state the question could not read cannot be compared: that question says
// everything stored is erased, and its yes erases a state saved since as well, as a reset does.
test('a device-wide erase removes only the stored state its question was asked about',async()=>{
 const DENIED='household-shopping-readlists-denied',EVENT='household-shopping-device-event',stale=error=>error.code==='STALE';
 const watch=f=>{const seen={locks:0,denied:f.values.get(DENIED),event:f.values.get(EVENT),raw:U.canonical(f.disk.raw())};f.sandbox.addEventListener('household-shopping-lock',()=>seen.locks++);return seen;};
 const quiet=(f,seen,why,{raw=true}={})=>{if(raw)assert.equal(U.canonical(f.disk.raw()),seen.raw,why+': nothing is erased');assert.equal(f.values.get(DENIED),seen.denied,why+': consent stays');assert.equal(f.values.get(EVENT),seen.event,why+': nothing is announced');assert.equal(seen.locks,0,why+': no view is locked');};
 const put=(f,value)=>new Promise(resolve=>{const tx=f.disk.indexedDB.open().result.transaction(['meta'],'readwrite');tx.objectStore('meta').put(value);tx.oncomplete=resolve;});
 {const f=await savedRuntime(),asked=await f.device.fingerprint(),seen=watch(f);
  assert.equal(await f.device.erase(asked),true);const raw=f.disk.raw();
  assert.equal(raw.snapshots.length,0);assert.equal(raw.meta[0].owner,null);assert.notEqual(raw.meta[0].epoch,f.receipt.lease.epoch);
  assert.ok(f.values.get(DENIED),'an erase revokes like a reset');assert.equal(JSON.parse(f.values.get(EVENT)).kind,'reset');assert.equal(seen.locks,1);
  assert.notEqual(await f.device.fingerprint(),asked,'an erased store reads differently');}
 {const f=await savedRuntime(),asked=await f.device.fingerprint(),other=runtime('shopping-device.js',f);
  await other.device.save(await other.device.prepare(context(),[list(2).id]),await envelope([list(2)]));
  const seen=watch(f);await assert.rejects(f.device.erase(asked),stale);quiet(f,seen,'another tab saved meanwhile');assert.equal(f.disk.raw().snapshots.length,2);}
 {const f=await savedRuntime(),asked=await f.device.fingerprint(),db=f.disk.indexedDB.open().result,original=db.transaction;let armed=true;
  db.transaction=function(names,mode){if(armed&&mode==='readwrite'){armed=false;const [device]=f.disk.raw().meta;original.call(this,['meta'],'readwrite').objectStore('meta').put({...device,revision:device.revision+1});}return original.call(this,names,mode);};
  const seen=watch(f);await assert.rejects(f.device.erase(asked),stale);quiet(f,seen,'a write just before the erase transaction',{raw:false});
  assert.equal(f.disk.raw().snapshots.length,1);assert.equal(f.disk.raw().meta[0].revision,f.receipt.lease.revision+1,'that write stays');}
 {const f=await savedRuntime(),seen=watch(f);await assert.rejects(f.device.erase(),stale);quiet(f,seen,'no fingerprint');}
 {const f=await savedRuntime();f.clock.now+=U.LIMITS.age+1;assert.equal(await f.device.erase(await f.device.fingerprint()),true,'expired copies are erased');assert.equal(f.disk.raw().snapshots.length,0);}
 for(const damaged of [{key:'device',schema:9},{key:'device',schema:1,revision:1n}]){
  const f=await savedRuntime();await put(f,damaged);
  assert.equal(await f.device.erase(await f.device.fingerprint()),true,'a damaged store is erased');assert.equal(f.disk.raw().snapshots.length,0);assert.equal(f.disk.raw().meta[0].schema,1);}
 {const f=await savedRuntime();f.disk.failNextRead();const asked=await f.device.fingerprint();assert.equal(asked,f.device.UNREADABLE);
  assert.equal(await f.device.erase(asked),true,'storage the question could not read is erased');assert.equal(f.disk.raw().snapshots.length,0);}
 {const f=await savedRuntime();f.disk.failNextRead();const asked=await f.device.fingerprint(),other=runtime('shopping-device.js',f);
  await other.device.save(await other.device.prepare(context(),[list(2).id]),await envelope([list(2)]));assert.equal(f.disk.raw().snapshots.length,2);
  const seen=watch(f);assert.equal(await f.device.erase(asked),true,'an unverifiable question erases whatever is stored, a state saved since included');
  assert.equal(f.disk.raw().snapshots.length,0);assert.notEqual(f.values.get(DENIED),seen.denied,'it revokes like a reset');assert.equal(JSON.parse(f.values.get(EVENT)).kind,'reset');assert.equal(seen.locks,1);}
 {const f=await savedRuntime(),asked=await f.device.fingerprint(),seen=watch(f);f.disk.failNextRead();await assert.rejects(f.device.erase(asked),stale);quiet(f,seen,'a readable state that cannot be read in the erase');}
 {const f=await savedRuntime(),asked=await f.device.fingerprint(),other=runtime('shopping-device.js',f);other.sandbox.indexedDB=undefined;
  await assert.rejects(other.device.erase(asked),error=>error.code==='STORAGE');assert.equal(f.disk.raw().snapshots.length,1);assert.ok(f.values.get(DENIED),'storage that cannot be opened is not erased, but still revoked');}
 {const f=await savedRuntime(),asked=await f.device.fingerprint();f.disk.failNextWrite();
  await assert.rejects(f.device.erase(asked),error=>error.code!=='STALE');assert.equal(f.disk.raw().snapshots.length,1);assert.ok(f.values.get(DENIED),'a failed erase still revokes, as a failed reset does');}
});
// Found by review: a delete-all revokes inside its erase, before the wipe can commit, as a reset does. A save that another
// tab prepares on the wiped state then carries the new denial, so this erase does not revoke it afterwards and the copy
// that save stored stays readable.
test('a delete-all revokes before its wipe, so a save prepared on the wiped state keeps its authorization',async()=>{
 const f=await savedRuntime(),other=runtime('shopping-device.js',f),asked=await f.device.fingerprint(),db=f.disk.indexedDB.open().result,original=db.transaction;
 let armed=true,sibling;
 // The erasing tab learns of its commit late: before its completion handler runs, the other tab prepares and stores a save.
 db.transaction=function(names,mode){const tx=original.call(this,names,mode);if(armed&&mode==='readwrite'){armed=false;let complete;Object.defineProperty(tx,'oncomplete',{configurable:true,set(fn){complete=fn;},get(){return complete&&(()=>{sibling=(async()=>other.device.save(await other.device.prepare(context(),[list(2).id]),await envelope([list(2)])))();sibling.then(()=>complete(),()=>complete());});}});}return tx;};
 assert.equal(await f.device.erase(asked),true);
 const receipt=await sibling;assert.deepEqual(Array.from(receipt.snapshots,item=>item.id),[list(2).id],'the other tab stored its copy on the wiped state');
 const state=await other.device.inspect();assert.deepEqual(Array.from(state.snapshots,item=>item.id),[list(2).id],'that copy stays readable: the erase revoked before it, not after');
});
// Each part of the stored record counts on its own, so a write that changed only one of them is still seen.
test('the offline store fingerprint follows each part of the device record',async()=>{
 const f=await savedRuntime(),[base]=f.disk.raw().meta,put=value=>new Promise(resolve=>{const tx=f.disk.indexedDB.open().result.transaction(['meta'],'readwrite');tx.objectStore('meta').put(value);tx.oncomplete=resolve;});
 const seen=[await f.device.fingerprint()];assert.equal(await f.device.fingerprint(),seen[0],'an unchanged store reads the same');
 for(const change of [{epoch:id(77)},{revision:base.revision+5},{owner:{...base.owner,generation:base.owner.generation+1}},{authorized_until:base.authorized_until+1}]){
  await put({...base,...change});const next=await f.device.fingerprint();assert.ok(!seen.includes(next),'a change of '+Object.keys(change)[0]+' alone reads differently');seen.push(next);
 }
});
// Both delete-all buttons take the stored state before their question and hand it to the erase; a lock while the question
// is open refuses the yes on the page already. A state that cannot be read is named in the question.
test('the offline delete-all questions erase only the state they asked about',async()=>{
 const lines=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n');
 const workspace=lines.find(line=>line.trimStart().startsWith("for(const id of ['so-reset','so-discard'])")),manager=lines.find(line=>line.trimStart().startsWith("panel.querySelector('[data-offline-manager-reset]')"));
 assert.ok(workspace&&manager,'both delete-all handlers exist');
 const run=async(source,meanwhile,failure,stored='asked')=>{
  const listeners={},calls=[];let thrown=null;
  const context={sequence:4,locks:4,stored,status:{textContent:''},
   $:key=>({addEventListener:(_type,fn)=>{listeners[key]=fn;}}),panel:{querySelector:key=>({addEventListener:(_type,fn)=>{listeners[key]=fn;}})},
   action:async fn=>{try{await fn();}catch(error){thrown=error;}},failureMessage:error=>error.message,
   U:{error:(code,message)=>Object.assign(new Error(message),{code})},_householdText_shopping_offline_js:text=>text,
   lock:()=>{calls.push('lock');context.sequence++;context.locks++;},clearError:()=>calls.push('clearError'),message:()=>calls.push('message'),
   D:{UNREADABLE:'unreadable',fingerprint:async()=>context.stored,erase:async expected=>{calls.push('erase '+expected);if(failure)throw failure;if(expected!==context.stored)throw Object.assign(new Error('refused'),{code:'STALE'});return true;}},
   HouseholdConfirm:async options=>{context.body=options.body;if(meanwhile==='lock'){context.sequence++;context.locks++;}if(meanwhile==='write')context.stored='changed';return true;}};
  vm.createContext(context);vm.runInContext(source,context);
  await (listeners['so-reset']||listeners['[data-offline-manager-reset]'])();
  for(let i=0;i<20;i++)await new Promise(resolve=>setImmediate(resolve));
  return {calls,code:thrown?.code,status:context.status.textContent,body:context.body};
 };
 let result=await run(workspace);assert.deepEqual(result.calls,['lock','erase asked','clearError','message'],'an unchanged store is erased');
 result=await run(workspace,'lock');assert.deepEqual(result.calls,[],'a lock while asking erases nothing');assert.equal(result.code,'STALE');
 result=await run(workspace,'write');assert.deepEqual(result.calls,['lock','erase asked'],'the erase gets the state from before the question');assert.equal(result.code,'STALE');
 result=await run(manager);assert.deepEqual(result.calls,['lock','erase asked']);assert.equal(result.status,'Einkaufs-Lesekopien und ihre Gerätezuordnung physisch gelöscht.');
 result=await run(manager,'lock');assert.deepEqual(result.calls,['lock'],'a lock while asking erases nothing');assert.equal(result.status,'Geräteansicht hat sich geändert.');
 result=await run(manager,'write');assert.deepEqual(result.calls,['lock','erase asked'],'the erase gets the state from before the question');assert.equal(result.status,'refused','a refused erase is not reported as a failed deletion');
 result=await run(manager,null,Object.assign(new Error('Speicher voll.'),{code:'STORAGE'}));assert.equal(result.status,'Löschung nicht bestätigt. Private Ansichten sind gesperrt. Speicher voll.');
 const unverifiable='Der gespeicherte Stand ist nicht lesbar und lässt sich nicht prüfen. Gelöscht wird alles, was dieses Gerät für Einkaufslisten gespeichert hat, auch inzwischen gespeicherte Kopien.';
 for(const source of [workspace,manager]){
  result=await run(source);assert.ok(result.body&&result.body!==unverifiable,'a readable state gets the usual question');
  result=await run(source,null,null,'unreadable');assert.equal(result.body,unverifiable,'an unreadable state is named in the question');assert.deepEqual(result.calls.slice(0,2),['lock','erase unreadable']);}
});

// The pages' own locks reach those questions: a lock event while either delete-all question is open (another tab's
// change, a failed check) turns the yes into no, and the next press asks afresh.
test('a lock while a delete-all question is open erases nothing',async()=>{
 const element=()=>{const listeners={};return {hidden:false,disabled:false,textContent:'',value:'',checked:false,href:'',listeners,addEventListener(type,fn){(listeners[type]||=[]).push(fn);},replaceChildren(){},append(){},focus(){},querySelector:()=>element(),querySelectorAll:()=>[]};};
 for(const page of ['manager','workspace']){
  const byId=new Map(),panel={querySelector:selector=>{if(!byId.has(selector))byId.set(selector,element());return byId.get(selector);},querySelectorAll:()=>[]};
  let answer;const rootListeners={},erased=[];
  const client={current:{offline_allowed:false,user_id:'u',household_id:'h'},refresh:async()=>{},dispose(){}};
  const sandbox={navigator:{onLine:true},location:{hash:''},addEventListener(type,fn){(rootListeners[type]||=[]).push(fn);},
   document:{querySelectorAll:selector=>selector===(page==='manager'?'[data-shopping-offline-manager]':'[data-shopping-offline]')?[panel]:[]},
   HouseholdConfirm:()=>new Promise(resolve=>{answer=resolve;}),
   HouseholdShoppingUI:{node:()=>element(),error:(code,message)=>Object.assign(Error(message),{code}),client:()=>client,UUID:/^$/,date:String,quantity:String,unit:String,sameScope:()=>true,scope:()=>({})},
   HouseholdShoppingDevice:{observe:async()=>{},consented:()=>true,inspect:async()=>({}),fingerprint:async()=>'stored',erase:async expected=>{erased.push(expected);}}};
  sandbox.globalThis=sandbox;
  vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8'),sandbox,{filename:'shopping-offline.js'});
  const settle=async()=>{for(let i=0;i<20;i++)await new Promise(resolve=>setImmediate(resolve));};
  const button=panel.querySelector(page==='manager'?'[data-offline-manager-reset]':'#so-reset');
  const shown=()=>panel.querySelector(page==='manager'?'[data-offline-manager-status]':'#so-error').textContent;
  for(const fn of button.listeners.click)fn();await settle();assert.equal(typeof answer,'function',page+': the question is open');
  for(const fn of rootListeners['household-shopping-lock'])fn({detail:{}});answer(true);await settle();
  assert.deepEqual(erased,[],page+': a lock while asking erases nothing');assert.equal(shown(),'Geräteansicht hat sich geändert.');
  answer=undefined;for(const fn of button.listeners.click)fn();await settle();assert.equal(typeof answer,'function');answer(true);await settle();
  assert.deepEqual(erased,['stored'],page+': the next press asks afresh and erases');
 }
});

// Found by review: returning to the page re-checks the offline copies without clearing an earlier action's error.
test('an ordinary focus re-check keeps the action error',()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n').find(line=>line.trimStart().startsWith("root.addEventListener('focus',()=>{if(busy)"));
 assert.ok(source,'the focus re-check exists');
 const calls=[];let listener=null;
 const context={busy:false,focusPending:false,root:{addEventListener:(type,fn)=>{if(type==='focus')listener=fn;}},revalidate:options=>calls.push(options)};
 vm.createContext(context);vm.runInContext(source,context);
 listener();
 assert.deepEqual(JSON.parse(JSON.stringify(calls)),[{keepError:true}],'the re-check keeps the error');
 context.busy=true;listener();
 assert.equal(context.focusPending,true,'a focus during an action waits for it');
});

// Found by review: a filter render deferred during a failed action that fails too keeps the action's error beside it.
test('a failing deferred filter render keeps the action error',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping-offline.js'),'utf8').split('\n');
 const pick=prefix=>source.find(line=>line.trimStart().startsWith(prefix));
 const lines=[pick('function fail('),pick('function clearError('),pick('async function action(')];
 assert.ok(lines.every(Boolean));
 const controls={};const $=id=>controls[id]||(controls[id]={hidden:false,disabled:false});
 const error={hidden:true,textContent:'',focus(){}};
 const context={$,error,busy:false,filterPending:false,focusPending:false,blockedAuthority:false,lock(){},
  render:async()=>{throw Error('Kopie abgelaufen.');},failureMessage:failure=>failure.message,revalidate(){}};
 vm.createContext(context);vm.runInContext(lines.join('\n')+'\nthis.action=action;',context);
 await context.action(async()=>{context.filterPending=true;context.filterPending=true;throw Error('Abruf fehlgeschlagen.');});
 assert.equal(error.textContent,'Abruf fehlgeschlagen. Kopie abgelaufen.','the action error stays beside the render error');
});
