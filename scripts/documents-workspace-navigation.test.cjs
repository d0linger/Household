'use strict';
const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const {returnPane,reviewHref,sameDocumentAnchor,viewChoice}=require('../internal/web/static/documents-workspace.js');
test('A view whose saved search was shortened says so before and after it is opened',()=>{
 const shortened=viewChoice({name:'Steuer',search_shortened:true}),plain=viewChoice({name:'Steuer',search_shortened:false});
 assert.equal(shortened.label,'Steuer · Suche gekürzt');assert.match(shortened.notice,/länger als 100 Zeichen/);assert.match(shortened.notice,/Ansicht speichern/);
 assert.deepEqual(plain,{label:'Steuer',notice:''});assert.deepEqual(viewChoice({name:'Alt'}),{label:'Alt',notice:''});
});
test('Document return destinations are a closed page-only set',()=>{
 for(const pane of ['inbox','library','deadlines','processing','duplicates'])assert.equal(returnPane(pane),pane);
 for(const pane of ['https://other.invalid','../settings','rules','integrations','review','',null,undefined])assert.equal(returnPane(pane),'library');
});
test('Document review links retain only explicit record and compiled origin',()=>{
 const id='00000000-0000-4000-8000-000000000001',url=new URL(reviewHref(id,'deadlines'),'https://household.invalid');
 assert.equal(url.pathname,'/m/documents/workspace/review');assert.deepEqual([...url.searchParams],[['from','deadlines'],['id',id]]);
 assert.equal(new URL(reviewHref('','inbox'),'https://household.invalid').searchParams.has('id'),false);
 assert.equal(new URL(reviewHref(id,'//other.invalid'),'https://household.invalid').searchParams.get('from'),'library');
});
test('Only anchors within the exact current document can bypass discard navigation',()=>{
 const current='https://household.invalid/m/documents/workspace/review?id=one&from=inbox';
 assert.equal(sameDocumentAnchor('#doc-tool-details',current),true);
 for(const href of ['https://other.invalid/m/documents/workspace/review?id=one&from=inbox#doc-tool-details','?id=two#doc-tool-details','/settings#doc-tool-details','/m/documents/manage',current,'javascript:alert(1)'])assert.equal(sameDocumentAnchor(href,current),false);
});
test('Actual document click guard preserves both drafts during keyboard tools and cancelled navigation',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/documents-workspace.js'),'utf8'),line=source.split('\n').find(line=>line.includes("root.addEventListener('click',"));
 let handler,confirmations=0,focused=0,scrolled=0,prevented=0;const assigned=[],current='https://household.invalid/m/documents/workspace/review?id=one&from=inbox';
 const S={dirty:true,notificationDirty:true},environment={S,URL,location:{href:current,assign:url=>assigned.push(url)},sameDocumentAnchor,root:{addEventListener:(type,callback)=>{handler=callback;}},document:{getElementById:id=>id==='doc-tool-details'?{focus(){focused++;},scrollIntoView(){scrolled++;}}:null},HouseholdConfirm:()=>{confirmations++;return Promise.resolve(false);},_householdText_documents_workspace_js:text=>text};
 vm.runInNewContext(line,environment);
 handler({button:0,target:{closest:()=>({href:current+'#doc-tool-details',hasAttribute:()=>false})},preventDefault(){prevented++;}});
 assert.equal(focused,1);assert.equal(scrolled,1);assert.equal(confirmations,0);assert.equal(prevented,1);assert.equal(S.dirty,true);assert.equal(S.notificationDirty,true);
 // A modified click on a section link keeps the browser's own handling, such as opening a new tab.
 handler({button:0,ctrlKey:true,target:{closest:()=>({href:current+'#doc-tool-details',hasAttribute:()=>false})},preventDefault(){prevented++;}});
 assert.equal(focused,1);assert.equal(prevented,1);
 handler({button:0,target:{closest:()=>({href:'https://household.invalid/m/documents/manage',hasAttribute:()=>false})},preventDefault(){prevented++;}});
 // The shared in-page question answers asynchronously; navigation waits for it.
 await new Promise(setImmediate);
 assert.equal(confirmations,1);assert.equal(prevented,2);assert.deepEqual(assigned,[]);assert.equal(S.dirty,true);assert.equal(S.notificationDirty,true);
});
test('Downloads, new tabs and modified clicks keep both drafts without a discard question',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/documents-workspace.js'),'utf8'),line=source.split('\n').find(line=>line.includes("root.addEventListener('click',"));
 let handler,confirmations=0,prevented=0;const assigned=[],current='https://household.invalid/m/documents/workspace/review?id=one&from=inbox';
 const S={dirty:true,notificationDirty:true},environment={S,URL,location:{href:current,assign:url=>assigned.push(url)},sameDocumentAnchor,root:{addEventListener:(type,callback)=>{handler=callback;}},document:{getElementById:()=>null},HouseholdConfirm:()=>{confirmations++;return Promise.resolve(true);},_householdText_documents_workspace_js:text=>text};
 vm.runInNewContext(line,environment);
 const anchor=(href,{download=false,target=''}={})=>({href,target,hasAttribute:name=>name==='download'&&download});
 const click=(a,modifiers={})=>handler({button:0,ctrlKey:false,metaKey:false,shiftKey:false,altKey:false,...modifiers,target:{closest:()=>a},preventDefault(){prevented++;}});
 const original='https://household.invalid/attachments/00000000-0000-4000-8000-000000000001',other='https://household.invalid/m/documents/workspace/library';
 for(const [name,a,modifiers] of [['original download',anchor(original,{download:true})],['archive download',anchor('https://household.invalid/api/v1/documents/export.zip?ids=one',{download:true})],['new tab target',anchor(other,{target:'_blank'})],['control click',anchor(other),{ctrlKey:true}],['command click',anchor(other),{metaKey:true}],['shift click',anchor(other),{shiftKey:true}],['alt click',anchor(other),{altKey:true}],['middle button',anchor(other),{button:1}]]){
  click(a,modifiers);
  assert.deepEqual({confirmations,prevented,dirty:S.dirty,notificationDirty:S.notificationDirty,assigned},{confirmations:0,prevented:0,dirty:true,notificationDirty:true,assigned:[]},name);
 }
 click(anchor(other));
 await new Promise(setImmediate);
 assert.deepEqual({confirmations,prevented,dirty:S.dirty,notificationDirty:S.notificationDirty,assigned},{confirmations:1,prevented:1,dirty:false,notificationDirty:false,assigned:[other]},'A confirmed plain navigation discards the drafts, then navigates');
});
test('Every documents JSON read tolerates a non-JSON proxy page',()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/documents-workspace.js'),'utf8'),reads=[...source.matchAll(/\.json\(\)(\.catch)?/g)];
 assert.ok(reads.length>=3,'Documents reads JSON answers');
 for(const match of reads)assert.ok(match[1],'documents-workspace.js reads JSON without a fallback');
});
test('A confirmed retry replaces any earlier conflict panel, also when the retried command has no document',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/documents-workspace.js'),'utf8'),line=source.split('\n').find(line=>line.includes("$('retry').addEventListener('click',"));
 assert.ok(line,'Document retry handler exists');
 for(const [out,want] of [[{accepted:true},0],[{document:{title:'Saved',version:4}},1]]){
  const conflict={children:['stale conflict'],replaceChildren(...nodes){this.children=nodes;}};let handler;
  const context={$:id=>id==='conflict'?conflict:{addEventListener:(type,callback)=>{handler=callback;}},run:async action=>action(),retry:async()=>out,say(){},facts:rows=>({rows}),_householdText_documents_workspace_js:text=>text};
  vm.runInNewContext(line,context);await handler();
  assert.equal(conflict.children.length,want);assert.ok(!conflict.children.includes('stale conflict'));
 }
});
test('A retry does not start while another documents request runs, so it cannot finish that request twice',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/documents-workspace.js'),'utf8'),line=source.split('\n').find(line=>line.startsWith(' async function retry(){'));
 const calls=[],context={S:{pending:{key:'synthetic-key',body:{action:'notification'},uncertain:true},requesting:true},csrf:'private-csrf-fixture',$:()=>({hidden:false}),say(){},holdEditors(){},_householdText_documents_workspace_js:text=>text,
  fetch:async()=>{calls.push('fetch');return {ok:true,status:200,json:async()=>({accepted:true})};}};
 vm.createContext(context);vm.runInContext(line+'\nthis.retry=retry;',context);
 await context.retry();
 assert.deepEqual(calls,[],'A second click on retry sends nothing while the first retry runs');
 assert.equal(context.S.pending.key,'synthetic-key','The running request keeps its pending state');
});
test('A definite refusal ends a certain documents request, while an uncertain one stays pending through a refused retry',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/documents-workspace.js'),'utf8'),line=source.split('\n').find(line=>line.startsWith(' async function retry(){'));
 assert.ok(line,'Document command retry exists');
 const answer=status=>({ok:status<300,status,json:async()=>status<300?{accepted:true}:{error:'Stand geändert'}});
 const attempt=async answers=>{
  const keys=[],context={S:{pending:{key:'synthetic-key',body:{action:'save'}},requesting:false},csrf:'private-csrf-fixture',$:()=>({hidden:false}),say(){},holdEditors(){},_householdText_documents_workspace_js:text=>text,
   fetch:async(url,options)=>{keys.push(options.headers['Idempotency-Key']);const next=answers.shift();if(next==='lost')throw TypeError('response lost');return answer(next);}};
  vm.createContext(context);vm.runInContext(line+'\nthis.retry=retry;',context);
  const pending=[];while(answers.length){await context.retry().catch(()=>{});pending.push(!!context.S.pending);}
  return {pending,keys};
 };
 assert.deepEqual((await attempt([409])).pending,[false]);
 assert.deepEqual((await attempt([422])).pending,[false]);
 const lost=await attempt(['lost',409,503,200]);
 assert.deepEqual(lost.pending,[true,true,true,false]);assert.ok(lost.keys.every(key=>key==='synthetic-key'));
 assert.deepEqual((await attempt([503,409])).pending,[true,true]);
});
// The whole shipped workspace runs on a small DOM against a documents server that keeps exact versions and
// Idempotency-Key receipts like the store does, so command sequences are checked end to end.
const workspaceSource=fs.readFileSync(path.join(__dirname,'../internal/web/static/documents-workspace.js'),'utf8');
const camel=name=>name.replace(/-([a-z])/g,(_,letter)=>letter.toUpperCase());
function documentsWorkspace({pane='review',id='',docs=[],rules=[]}={}){
 let html;
 class Text{constructor(value){this.parentNode=null;this.data=String(value);}get textContent(){return this.data;}set textContent(value){this.data=String(value);}}
 class Element{
  constructor(tag){Object.assign(this,{localName:tag,parentNode:null,childNodes:[],dataset:{},attributes:new Map(),listeners:{},hidden:false,className:'',id:'',name:'',type:tag==='button'?'submit':tag==='input'?'text':'',checked:false,disabled:false,selected:false,own:''});}
  // classList over className, as in a browser: the status line toggles its screen-reader-only class.
  get classList(){const element=this,names=()=>element.className.split(/\s+/).filter(Boolean);return {contains:name=>names().includes(name),add:(...add)=>{element.className=[...new Set([...names(),...add])].join(' ');},remove:(...drop)=>{element.className=names().filter(name=>!drop.includes(name)).join(' ');},toggle(name,force){const on=force===undefined?!names().includes(name):Boolean(force);on?this.add(name):this.remove(name);return on;}};}
  // Like a browser, a textarea reports its line breaks as LF and a text input drops them.
  get value(){if(this.localName==='textarea')return this.own.replace(/\r\n?/g,'\n');if(this.localName==='input'&&this.type==='text')return this.own.replace(/[\r\n]/g,'');if(this.localName!=='select')return this.own;const options=this.querySelectorAll('option');return (options.find(option=>option.selected)||options[0])?.value??'';}
  set value(value){if(this.localName==='select')for(const option of this.querySelectorAll('option'))option.selected=option.value===String(value);else this.own=String(value);}
  get children(){return this.childNodes.filter(node=>node instanceof Element);}
  get firstChild(){return this.childNodes[0]??null;}
  get isConnected(){let node=this;while(node.parentNode)node=node.parentNode;return node===html;}
  get textContent(){return this.childNodes.map(node=>node.textContent).join('');}
  set textContent(value){this.replaceChildren(...(String(value)?[String(value)]:[]));}
  get elements(){return this.descendants().filter(node=>['input','select','textarea','button'].includes(node.localName));}
  append(...nodes){for(const node of nodes){const child=typeof node==='string'?new Text(node):node;if(child.parentNode)child.parentNode.childNodes.splice(child.parentNode.childNodes.indexOf(child),1);child.parentNode=this;this.childNodes.push(child);}}
  prepend(...nodes){this.replaceChildren(...nodes,...this.childNodes);}
  replaceChildren(...nodes){for(const child of this.childNodes)child.parentNode=null;this.childNodes=[];this.append(...nodes);}
  remove(){if(this.parentNode){this.parentNode.childNodes.splice(this.parentNode.childNodes.indexOf(this),1);this.parentNode=null;}}
  setAttribute(name,value){if(name.startsWith('data-'))this.dataset[camel(name.slice(5))]=String(value);else if(name==='class')this.className=String(value);else if(name==='id')this.id=String(value);else this.attributes.set(name,String(value));}
  getAttribute(name){if(name.startsWith('data-'))return this.dataset[camel(name.slice(5))]??null;if(name==='class')return this.className||null;if(['id','name','type'].includes(name))return this[name]||null;return this.attributes.get(name)??null;}
  hasAttribute(name){return this.getAttribute(name)!==null;}
  removeAttribute(name){if(name.startsWith('data-'))delete this.dataset[camel(name.slice(5))];else this.attributes.delete(name);}
  addEventListener(type,callback){(this.listeners[type]??=[]).push(callback);}
  removeEventListener(type,callback){this.listeners[type]=(this.listeners[type]??[]).filter(item=>item!==callback);}
  dispatch(type){const event={type,target:this,button:0,ctrlKey:false,metaKey:false,shiftKey:false,altKey:false,defaultPrevented:false,preventDefault(){this.defaultPrevented=true;}};for(let node=this;node;node=node.parentNode)for(const callback of [...(node.listeners?.[type]??[])])callback.call(node,event);return event;}
  click(){if(this.disabled)return;const event=this.dispatch('click');if(!event.defaultPrevented&&this.localName==='button'&&this.type==='submit')this.closest('form')?.dispatch('submit');}
  focus(){document.activeElement=this;}
  scrollIntoView(){}
  descendants(){return this.children.flatMap(child=>[child,...child.descendants()]);}
  matches(selector){const nots=[];const plain=selector.replace(/:not\(([^()]*)\)/g,(_,inner)=>{nots.push(inner);return '';});if(nots.some(inner=>this.matches(inner)))return false;const tag=/^[a-z][a-z0-9]*/i.exec(plain);if(tag&&this.localName!==tag[0].toLowerCase())return false;for(const [,name]of plain.matchAll(/\.([\w-]+)/g))if(!this.className.split(/\s+/).includes(name))return false;for(const [,name,quoted,bare]of plain.matchAll(/\[([\w-]+)(?:=(?:"([^"]*)"|([^\]]*)))?\]/g)){const actual=this.getAttribute(name),wanted=quoted??bare;if(actual===null||wanted!==undefined&&actual!==wanted)return false;}return true;}
  closest(selector){for(let node=this;node instanceof Element;node=node.parentNode)if(node.matches(selector))return node;return null;}
  querySelectorAll(selector){return this.descendants().filter(node=>node.matches(selector));}
  querySelector(selector){return this.querySelectorAll(selector)[0]??null;}
 }
 html=new Element('html');const body=new Element('body'),meta=new Element('meta');meta.name='csrf-token';meta.content='csrf-fixture';html.append(meta,body);
 const document={documentElement:html,body,activeElement:null,createElement:tag=>new Element(String(tag).toLowerCase()),getElementById:wanted=>[html,...html.descendants()].find(node=>node.id===wanted)??null,querySelector:selector=>html.querySelector(selector)};
 const make=(tag,nodeId,parent,properties={})=>{const node=Object.assign(new Element(tag),{id:nodeId},properties);parent.append(node);return node;};
 const root=make('section','documents-workspace',body);Object.assign(root.dataset,{pane,document:id,returnPane:'library'});
 make('button','doc-new',root,{type:'button'});
 const selectionContext=make('section','doc-selection-context',root,{hidden:true});make('h2','doc-selection-title',selectionContext);make('p','doc-selection-state',selectionContext);make('a','doc-selection-back',selectionContext);make('nav','doc-selection-tools',selectionContext);
 make('p','doc-status',root);
 const errorBox=make('section','doc-error',root,{hidden:true});make('p','doc-error-text',errorBox);make('button','doc-retry',errorBox,{hidden:true,type:'button'});make('button','doc-current',errorBox,{hidden:true,type:'button'});make('div','doc-conflict',errorBox);
 for(const name of ['filters','batch','content','editor','paging'])make('div','doc-'+name,root);
 const server={docs:new Map(),rules:new Map(),receipts:new Map(),inserts:{documents:0,deadlines:0,rules:0,scans:0},commands:[],next:[]};let serial=0;
 const newId=prefix=>prefix+'-'+String(++serial).padStart(4,'0');
 const documentRecord=d=>({id:d.id,title:d.title,issuer:d.issuer,category:d.category,notes:d.notes,version:d.version,document_type:d.document_type,review_state:d.review_state});
 const blank={issuer:'',category:'',notes:'',document_type:'other',review_state:'unreviewed',fields:{},deadlines:[],links:[],scan_sets:[],processing:[],archived_at:null};
 for(const d of docs)server.docs.set(d.id,{...structuredClone(blank),versions:[{id:'file-'+d.id,ordinal:1,name:'scan.pdf',source:'upload',page_count:2,attachment_id:'attachment-'+d.id,size:2048,preview:false}],current_version_id:'file-'+d.id,...structuredClone(d)});
 for(const r of rules)server.rules.set(r.id,{issuer:'',category:'',enabled:true,document_type:'other',...r});
 const refused={status:409,body:{error:'Dokument wurde inzwischen geändert.'}};
 const locked=(rid,version)=>{const d=server.docs.get(rid);return d&&d.version===version?d:null;};
 function apply({action,id:rid,version,data}){
  if(action==='save'){
   if(!rid){const d={...structuredClone(blank),versions:[],current_version_id:'',id:newId('document'),version:1,title:data.title,issuer:data.issuer,category:data.category,notes:data.notes};server.docs.set(d.id,d);server.inserts.documents++;return {status:200,body:documentRecord(d)};}
   // Like documentSave in the store, a review save replaces the whole metadata: type, review state and type fields too.
   const d=locked(rid,version);if(!d)return refused;Object.assign(d,{title:data.title,issuer:data.issuer,category:data.category,notes:data.notes,document_type:data.document_type,review_state:data.reviewed?'reviewed':'unreviewed',fields:data.fields});d.version++;return {status:200,body:documentRecord(d)};
  }
  if(action==='rule_save'){
   const values={name:data.name,contains_text:data.contains_text,document_type:data.document_type,issuer:data.issuer,category:data.category,enabled:data.enabled};
   if(!rid){const r={id:newId('rule'),version:1,...values};server.rules.set(r.id,r);server.inserts.rules++;return {status:200,body:{id:r.id}};}
   const r=server.rules.get(rid);if(!r||r.version!==version)return refused;Object.assign(r,values);r.version++;return {status:200,body:{id:rid}};
  }
  if(action==='rule_preview'||action==='rule_apply'){
   const r=server.rules.get(data.rule_id);if(!r||r.version!==data.rule_version)return refused;const items=[];
   for(const item of data.items){const d=locked(item.id,item.version);if(!d)return refused;items.push({id:item.id,version:item.version,title:d.title,changes:d.title.includes(r.contains_text)&&r.issuer&&d.issuer!==r.issuer?{issuer:r.issuer}:{},reason:'Text enthält: '+r.contains_text});}
   // Like documentRuleApply: the answer repeats each reviewed version, and only a changed document is raised by one.
   if(action==='rule_apply')for(const item of items)if(Object.keys(item.changes).length){const d=server.docs.get(item.id);Object.assign(d,item.changes);d.version++;}
   return {status:200,body:{items,applied:action==='rule_apply'}};
  }
  if(action==='batch_preview'||action==='batch_apply'){
   if(!data.items.length)return {status:422,body:{error:'1 bis 50 Dokumente und begrenzte Änderungen auswählen'}};const items=[];
   for(const item of data.items){const d=locked(item.id,item.version);if(!d)return refused;items.push({id:item.id,title:d.title,version:item.version,before:{issuer:d.issuer,category:d.category},after:{issuer:data.issuer,category:data.category}});}
   if(action==='batch_apply')for(const item of items){const d=server.docs.get(item.id);if(data.issuer!==undefined)d.issuer=data.issuer;if(data.category!==undefined)d.category=data.category;d.version++;}
   return {status:200,body:{items,applied:action==='batch_apply'}};
  }
  // Every other command names one document and needs its exact version.
  const d=locked(rid,version);if(!d)return refused;
  if(action==='notification'){if(data.enabled&&!data.responsible_member_id)return {status:422,body:{error:'Zuständige Person für Fristhinweise auswählen'}};const deadline=d.deadlines.find(item=>item.id===data.deadline_id);const member=data.responsible_member_id==='member-1';deadline.notification_enabled=data.enabled;deadline.notification_responsible_member_id=data.responsible_member_id;deadline.notification_responsible_name=member?'Alex':null;deadline.notification_responsible_username=member?'alex':null;return {status:200,body:{id:deadline.id}};}
  const out={id:rid};
  if(action==='deadline'){
   if(data.deadline_id){const old=d.deadlines.find(item=>item.id===data.deadline_id);if(!old||old.version!==data.deadline_version)return refused;Object.assign(old,{due_on:data.due_on,label:data.label,source:data.source});old.version++;}
   else{d.deadlines.push({id:newId('deadline'),version:1,kind:data.kind,due_on:data.due_on,label:data.label,source:data.source,remind_days:data.remind_days,cancelled_at:null,notification_enabled:false});server.inserts.deadlines++;}
  }
  if(action==='scan_process'){server.inserts.scans++;out.processing_id=newId('processing');}
  // documentTouch raises the version for every such command except a scan preview.
  if(action!=='scan_preview')d.version++;
  return {status:200,body:{...out,document:documentRecord(d)}};
 }
 async function fetch(url,options={}){
  const target=new URL(url,'https://household.invalid'),view=target.pathname.split('/').pop(),wanted=target.searchParams.get('id');
  if(options.method!=='POST'){
   if(server.failNextRead&&server.failNextRead===view){server.failNextRead='';throw new TypeError('Failed to fetch');}
   // A 200 whose body is not JSON, as from a broken proxy.
   if(server.malformedNextRead&&server.malformedNextRead===view){server.malformedNextRead='';return {ok:true,status:200,json:async()=>{throw new SyntaxError('Unexpected token <');}};}
   const d=server.docs.get(wanted),owner=[...server.docs.values()].find(item=>item.deadlines.some(row=>row.id===wanted)),deadline=owner?.deadlines.find(row=>row.id===wanted);
   const data={context:{generation:7,can_write:true,views:[],module_states:[],available_inputs:{}},
    library:{items:[...server.docs.values()].map(item=>({...documentRecord(item),processing_failed:false,next_deadline:null,snippet:''})),next_cursor:''},
    detail:d,rules:{items:[...server.rules.values()]},
    'notification-settings':deadline&&{generation:7,settings:{id:deadline.id,document_id:owner.id,document_version:owner.version,deadline_version:deadline.version,version:1,responsible_member_id:deadline.notification_responsible_member_id||'',enabled:Boolean(deadline.notification_enabled)},members:[{id:'member-1',name:'Alex',username:'alex'}]}}[view];
   assert.ok(data,'Unexpected documents read '+target.pathname);
   const answer=structuredClone(data);return {ok:true,status:200,json:async()=>answer};
  }
  const key=options.headers['Idempotency-Key'],command=JSON.parse(options.body),plan=server.next.shift()??{};server.commands.push({key,...command});
  if(plan.lost==='before')throw new TypeError('Failed to fetch');
  if(plan.hold)await plan.hold;
  let result=server.receipts.get(key);
  if(!result){result=plan.status?{status:plan.status,body:{error:'Synthetic refusal'}}:apply(command);if(result.status<300)server.receipts.set(key,result);}
  if(plan.lost==='after')throw new TypeError('Failed to fetch');
  const answer=structuredClone(result.body);
  return {ok:result.status<300,status:result.status,json:plan.unreadable?async()=>{throw new SyntaxError('Unexpected token <');}:async()=>answer};
 }
 const asked=[],answers=[],assigned=[];let uuid=0;
 const sandbox={document,window:{addEventListener(){}},location:{href:'https://household.invalid/m/documents/workspace/'+pane,assign:url=>{assigned.push(url);}},confirm:()=>{throw new Error('Binding questions use HouseholdConfirm, never native confirm().');},HouseholdConfirm:({title})=>{asked.push(title);return Promise.resolve(answers.length?answers.shift():true);},crypto:{randomUUID:()=>'00000000-0000-4000-8000-'+String(++uuid).padStart(12,'0')},fetch,URL,URLSearchParams,setTimeout,clearTimeout,console};
 vm.createContext(sandbox);vm.runInContext(workspaceSource,sandbox,{filename:'documents-workspace.js'});
 const shown=node=>{for(let item=node;item;item=item.parentNode)if(item.hidden)return false;return Boolean(node?.isConnected);};
 const ui={asked,assigned,
  answer(...values){answers.push(...values);},
  async settle(){for(let turn=0;turn<40;turn++)await new Promise(resolve=>setImmediate(resolve));},
  buttons(text){return html.descendants().filter(node=>node.localName==='button'&&node.textContent===text&&shown(node));},
  async click(text){const [node]=ui.buttons(text);assert.ok(node,'Button shown: '+text);node.click();await ui.settle();},
  field(name){return html.descendants().find(node=>node.name===name&&shown(node));},
  type(name,value){const control=ui.field(name);assert.ok(control,'Field shown: '+name);control.value=value;control.dispatch('input');},
  check(name,checked=true){const control=ui.field(name);assert.ok(control,'Field shown: '+name);control.checked=checked;control.dispatch('change');},
  async press(nodeId){const node=document.getElementById(nodeId);assert.ok(shown(node),'Shown: '+nodeId);node.click();await ui.settle();},
  get status(){return document.getElementById('doc-status').textContent;},
  get error(){return shown(document.getElementById('doc-error'))?document.getElementById('doc-error-text').textContent:null;},
  get retryShown(){return shown(document.getElementById('doc-retry'));},
  get text(){return html.textContent;}
 };
 return {ui,server};
}
const reviewedDocument=(docId,version,more={})=>({id:docId,title:'Stromrechnung '+docId,version,...more});
const reviewId=url=>new URL(url,'https://household.invalid').searchParams.get('id');
test('An uncertain documents command freezes its editor until the same request is repeated, which then finishes like a first success',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review'});await ui.settle();
 ui.type('title','Mietvertrag Wohnung');ui.type('notes','Erste Fassung');server.next.push({lost:'after'});
 await ui.click('Dokument anlegen');
 assert.equal(server.inserts.documents,1,'The lost answer belonged to a stored document');assert.ok(ui.retryShown,'The uncertain request can be repeated');assert.deepEqual(ui.assigned,[]);
 // A change typed now could not be sent and would end with the confirmed retry, so the editor is frozen.
 assert.equal(ui.field('notes').disabled,true,'The editor cannot be changed while the outcome is unknown');assert.equal(ui.buttons('Dokument anlegen')[0].disabled,true);
 await ui.click('Dokument anlegen');
 assert.equal(server.commands.length,1,'A second save under a new key cannot start while the first outcome is unknown');assert.equal(server.inserts.documents,1);assert.ok(ui.retryShown);
 server.next.push({lost:'after'});await ui.press('doc-retry');
 assert.equal(ui.field('notes').disabled,true,'A retry that is still uncertain keeps the editor frozen');assert.deepEqual(ui.assigned,[]);
 await ui.press('doc-retry');
 assert.deepEqual(server.commands.map(command=>command.key),Array(3).fill(server.commands[0].key),'Only the same key is repeated');
 assert.equal(server.inserts.documents,1);assert.equal(ui.assigned.length,1,'The confirmed save opens its document like a first success');assert.equal(reviewId(ui.assigned[0]),[...server.docs.keys()][0]);
 assert.equal(ui.field('notes').disabled,false,'The confirmed outcome releases the editor');assert.equal(ui.field('notes').value,'Erste Fassung');
});
test('A lost preview changes nothing, so it never locks the documents page',async()=>{
 const {ui,server}=documentsWorkspace({pane:'library',docs:[reviewedDocument('document-a',3)]});await ui.settle();
 ui.check('select_document-a');await ui.click('Metadaten im Stapel ändern');ui.check('change_issuer');ui.type('issuer','Stadtwerke');
 server.next.push({lost:'after'});await ui.click('Vorschau erstellen');
 assert.equal(ui.retryShown,false,'A preview is simply created again');
 await ui.click('Vorschau erstellen');
 assert.equal(server.commands.length,2);assert.notEqual(server.commands[1].key,server.commands[0].key);assert.equal(ui.error,null);assert.ok(ui.buttons('Geprüfte Änderung übernehmen').length);
});
test('A repeated scan request sends exactly the pages sent first, even after the page list changed',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5)]});await ui.settle();
 await ui.click('Seite hinzufügen');ui.type('scan_page','2');await ui.click('Seite hinzufügen');await ui.click('Reihenfolge prüfen');
 server.next.push({lost:'after'});await ui.click('Neue PDF erzeugen');
 await ui.click('Entfernen');await ui.press('doc-retry');
 const [first,repeat]=server.commands.filter(command=>command.action==='scan_process');
 assert.equal(repeat.key,first.key);assert.deepEqual(repeat.data.pages,first.data.pages);assert.equal(first.data.pages.length,2);assert.equal(server.inserts.scans,1);
});
test('An accepted command whose answer cannot be read stays pending, and its repeat loads the stored result',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review'});await ui.settle();
 ui.type('title','Garantie Waschmaschine');server.next.push({unreadable:true});
 await ui.click('Dokument anlegen');
 assert.equal(server.inserts.documents,1);assert.deepEqual(ui.assigned,[],'No review page opens without the saved id');
 assert.ok(ui.retryShown);assert.equal(ui.error,'Vorgang angenommen, aber die Antwort war unlesbar. Unverändert wiederholen, um das Ergebnis zu laden.');
 await ui.click('Dokument anlegen');assert.equal(server.commands.length,1,'The unread result still locks new commands');
 await ui.press('doc-retry');
 assert.equal(server.commands[1].key,server.commands[0].key);assert.equal(server.inserts.documents,1);
 assert.equal(ui.assigned.length,1);assert.equal(reviewId(ui.assigned[0]),[...server.docs.keys()][0]);
});
test('A first refusal whose answer cannot be read names the refusal and offers no retry',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review'});await ui.settle();
 ui.type('title','Kaufvertrag');server.next.push({status:422,unreadable:true});
 await ui.click('Dokument anlegen');
 assert.equal(ui.error,'Vorgang abgewiesen (422). Aktuellen Stand prüfen.');assert.equal(ui.retryShown,false);assert.equal(server.inserts.documents,0);
 server.next.push({status:502,unreadable:true});await ui.click('Dokument anlegen');
 assert.equal(ui.error,'Antwort unlesbar. Unverändert wiederholen.');assert.ok(ui.retryShown,'A server error keeps the same request');
});
test('A preview whose answer cannot be read says so and is simply created again',async()=>{
 const {ui,server}=documentsWorkspace({pane:'library',docs:[reviewedDocument('document-a',3)]});await ui.settle();
 ui.check('select_document-a');await ui.click('Metadaten im Stapel ändern');ui.check('change_category');ui.type('category','Wohnen');
 server.next.push({unreadable:true});await ui.click('Vorschau erstellen');
 assert.equal(ui.error,'Antwort konnte nicht gelesen werden.');assert.equal(ui.retryShown,false);assert.equal(ui.buttons('Geprüfte Änderung übernehmen').length,0);
 await ui.click('Vorschau erstellen');assert.equal(ui.error,null);assert.ok(ui.buttons('Geprüfte Änderung übernehmen').length);
});
const electricityRule={id:'rule-a',version:2,name:'Strom',contains_text:'Strom',document_type:'invoice',issuer:'Stadtwerke'};
test('Clearing the selection asks before closing a changed batch form, unticks the rows and never does nothing silently',async()=>{
 const {ui,server}=documentsWorkspace({pane:'library',docs:[reviewedDocument('document-a',3),reviewedDocument('document-b',5)]});await ui.settle();
 ui.check('select_document-a');ui.check('select_document-b');await ui.click('Metadaten im Stapel ändern');ui.check('change_issuer');
 ui.answer(false);await ui.click('Auswahl leeren');
 assert.deepEqual(ui.asked,['Ungespeicherte Angaben verwerfen?']);assert.equal(ui.status,'Auswahl und Stapeländerung bleiben erhalten.');
 assert.ok(ui.field('select_document-a').checked&&ui.field('select_document-b').checked);assert.ok(ui.field('change_issuer').checked);assert.match(ui.text,/2 ausgewählt/);
 ui.answer(true);await ui.click('Auswahl leeren');
 assert.equal(ui.asked.length,2);assert.equal(ui.status,'Auswahl geleert.');
 assert.equal(ui.field('select_document-a').checked,false);assert.equal(ui.field('select_document-b').checked,false);
 assert.equal(ui.field('change_issuer'),undefined,'The batch form of the cleared selection is closed');assert.equal(ui.buttons('Auswahl leeren').length,0);
 ui.check('select_document-b');await ui.click('Metadaten im Stapel ändern');ui.check('change_category');ui.type('category','Wohnen');await ui.click('Vorschau erstellen');
 assert.deepEqual(server.commands.at(-1).data.items,[{id:'document-b',version:5}],'A new selection starts empty');
});
test('A rule editor replaces the open one, and a saved new rule cannot insert again even when a draft keeps the view',async()=>{
 const {ui,server}=documentsWorkspace({pane:'rules',docs:[reviewedDocument('document-a',3)],rules:[electricityRule]});await ui.settle();
 await ui.click('Regel bearbeiten');ui.type('rule_name','Strom und Gas');
 ui.answer(false);await ui.click('Neue Regel');
 assert.deepEqual(ui.asked,['Ungespeicherte Angaben verwerfen?']);assert.equal(ui.buttons('Regel speichern').length,1);assert.equal(ui.field('rule_name').value,'Strom und Gas','Cancel keeps the open draft');
 ui.answer(true);await ui.click('Neue Regel');
 assert.equal(ui.buttons('Regel speichern').length,1,'Only one rule form is open');assert.equal(ui.field('rule_name').value,'');
 ui.type('rule_name','Versicherung');ui.type('contains_text','Polizze');
 ui.check('rule_select_document-a');await ui.click('Metadaten im Stapel ändern');ui.check('change_issuer');
 ui.answer(false);await ui.click('Regel speichern');
 assert.equal(server.inserts.rules,1);assert.equal(ui.buttons('Regel speichern').length,0,'The saved form is gone, so it cannot insert again');
 assert.equal(ui.status,'Vorgang gespeichert. Ansicht nicht neu geladen. Ungespeicherte Angaben bleiben erhalten.');assert.ok(ui.field('change_issuer').checked,'The other draft stays');
});
test('A rule editor asked for while a save runs stays closed once that save has reloaded the rules',async()=>{
 const {ui,server}=documentsWorkspace({pane:'rules',docs:[reviewedDocument('document-a',3)],rules:[electricityRule]});await ui.settle();
 await ui.click('Regel bearbeiten');ui.type('rule_name','Strom und Gas');
 let save;server.next.push({hold:new Promise(resolve=>{save=resolve;})});await ui.click('Regel speichern');
 let reply;ui.answer(new Promise(resolve=>{reply=resolve;}));await ui.click('Regel bearbeiten');
 assert.deepEqual(ui.asked,['Ungespeicherte Angaben verwerfen?'],'The open draft asks first');
 save();await ui.settle();
 reply(true);await ui.settle();
 assert.equal(ui.buttons('Regel speichern').length,0,'No editor with the values from before the save opens');
});
test('A rule apply raises the versions of changed documents in the selection, also when a draft keeps the view',async()=>{
 const {ui,server}=documentsWorkspace({pane:'rules',docs:[reviewedDocument('document-a',3),reviewedDocument('document-b',8,{title:'Kaufvertrag'})],rules:[electricityRule]});await ui.settle();
 ui.check('rule_select_document-a');ui.check('rule_select_document-b');
 await ui.click('Neue Regel');ui.type('rule_name','Entwurf');
 await ui.click('Für ausgewählte Dokumente prüfen');
 ui.answer(false);await ui.click('Geprüfte Wirkung übernehmen');
 assert.equal(server.docs.get('document-a').version,4);assert.equal(server.docs.get('document-b').version,8,'A document the rule did not change keeps its version');
 assert.equal(ui.status,'Regel auf die ausdrücklich geprüfte Auswahl angewendet. Ansicht nicht neu geladen. Ungespeicherte Angaben bleiben erhalten.');
 await ui.click('Für ausgewählte Dokumente prüfen');
 assert.equal(ui.error,null);assert.deepEqual(server.commands.at(-1).data.items,[{id:'document-a',version:4},{id:'document-b',version:8}]);assert.equal(ui.field('rule_name').value,'Entwurf');
 // Selecting the changed document again in the kept list takes its raised version, not the one the list was built with.
 ui.check('rule_select_document-a',false);ui.check('rule_select_document-a');
 await ui.click('Für ausgewählte Dokumente prüfen');
 assert.equal(ui.error,null);assert.deepEqual(server.commands.at(-1).data.items,[{id:'document-b',version:8},{id:'document-a',version:4}]);
});
const discardAndLoad='Ungespeicherte Angaben verwerfen und aktuellen Stand laden?';
test('Drafts kept through the discard question save on the version of the user’s own change, and saved forms cannot repeat',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5)]});await ui.settle();
 ui.type('notes','Entwurf der Prüfung');
 await ui.click('Frist hinzufügen');ui.type('due_on','2027-03-01');ui.check('confirmed');
 await ui.click('Seite hinzufügen');await ui.click('Reihenfolge prüfen');
 ui.answer(false);await ui.click('Neue PDF erzeugen');
 assert.equal(server.docs.get('document-a').version,6);assert.equal(server.inserts.scans,1);
 await ui.click('Neue PDF erzeugen');
 assert.equal(server.inserts.scans,1,'The processed pages cannot be sent again');assert.equal(ui.error,'Reihenfolge zuerst prüfen.');
 ui.answer(false);await ui.click('Frist speichern');
 assert.equal(server.inserts.deadlines,1);assert.equal(ui.buttons('Frist speichern').length,0,'The saved deadline form closes, so it cannot insert again');
 await ui.click('Prüfung speichern');
 assert.deepEqual(server.commands.map(command=>[command.action,command.version]),[['scan_preview',5],['scan_process',5],['deadline',6],['save',7]]);
 assert.equal(server.docs.get('document-a').notes,'Entwurf der Prüfung');assert.equal(reviewId(ui.assigned[0]),'document-a');assert.deepEqual(ui.asked,[discardAndLoad,discardAndLoad]);
});
test('When processing raised the version meanwhile, the conflict panel keeps the draft on the shown version',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5)]});await ui.settle();
 await ui.click('Frist hinzufügen');ui.type('due_on','2027-04-15');ui.type('source','Kaufbeleg');ui.check('confirmed');
 server.docs.get('document-a').version=6;// the scan worker registered its derived file
 await ui.click('Frist speichern');
 assert.equal(ui.error,'Dokument wurde inzwischen geändert.');assert.equal(server.inserts.deadlines,0);
 await ui.press('doc-current');await ui.click('Eigene Eingaben behalten und auf diesem Stand weiterarbeiten');
 assert.equal(ui.error,null);assert.equal(ui.field('source').value,'Kaufbeleg','The draft stays');
 await ui.click('Frist speichern');
 assert.equal(server.inserts.deadlines,1);assert.equal(server.commands.at(-1).version,6);assert.equal(server.docs.get('document-a').deadlines[0].source,'Kaufbeleg');
});
test('A notification draft kept through the discard question saves on the version of the user’s own change',async()=>{
 const deadline={id:'deadline-a',version:2,kind:'warranty',due_on:'2027-05-01',label:'Garantie',source:'Kaufbeleg',remind_days:7,cancelled_at:null,notification_enabled:false};
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{deadlines:[deadline]})]});await ui.settle();
 await ui.click('Fristhinweise einrichten');ui.check('notification_enabled');ui.type('notification_responsible_member_id','member-1');
 ui.answer(false);await ui.click('Als aktuelle Version festlegen');
 assert.equal(server.docs.get('document-a').version,6);assert.deepEqual(ui.asked,[discardAndLoad]);
 await ui.click('Fristhinweise speichern');
 assert.equal(ui.error,null);assert.equal(server.commands.at(-1).version,6);assert.equal(server.docs.get('document-a').deadlines[0].notification_enabled,true);
});
// Keeping drafts after a conflict rebases them on the shown stored state: only the user's own edits survive, and
// actions on the rendered state keep its version until the current state is loaded.
const keepOnShownState='Eigene Eingaben behalten und auf diesem Stand weiterarbeiten';
const keptNotice='Eigene Eingaben bleiben erhalten und gelten beim Speichern für den angezeigten Stand. Unveränderte Angaben zeigen jetzt den gespeicherten Stand.';
const otherActionsNotice='Andere Aktionen sind erst nach dem Laden des aktuellen Stands wieder möglich.';
test('Drafts kept after a conflict replace only the user’s own edits, so another member’s newer type, review and total survive',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{issuer:'Stadtwerke',category:'Energie',notes:'Jahresabrechnung',fields:{reference:'K-17'}})]});await ui.settle();
 ui.type('title','Stromrechnung März');
 // Meanwhile member B classifies the document as an invoice, saves its total and marks it reviewed.
 Object.assign(server.docs.get('document-a'),{version:6,document_type:'invoice',review_state:'reviewed',fields:{reference:'K-17',invoice_number:'R-2027-17',total_minor:4999,currency:'EUR'}});
 await ui.click('Prüfung speichern');
 assert.equal(ui.error,'Dokument wurde inzwischen geändert.');
 await ui.press('doc-current');await ui.click(keepOnShownState);
 const shown=[...['title','document_type','total_minor','invoice_number'].map(name=>ui.field(name)?.value),ui.field('reviewed').checked];
 await ui.click('Prüfung speichern');
 assert.equal(ui.error,null);assert.equal(server.commands.at(-1).version,6);
 assert.deepEqual(server.commands.at(-1).data,{title:'Stromrechnung März',issuer:'Stadtwerke',category:'Energie',document_type:'invoice',notes:'Jahresabrechnung',reviewed:true,
  fields:{reference:'K-17',invoice_number:'R-2027-17',total_minor:4999,currency:'EUR'}});
 assert.deepEqual(shown,['Stromrechnung März','invoice','4999','R-2027-17',true],'Before the save the form showed the stored values beside the own title');
 const saved=server.docs.get('document-a');
 assert.deepEqual([saved.title,saved.document_type,saved.review_state,saved.fields.total_minor],['Stromrechnung März','invoice','reviewed',4999]);
});
test('A kept edit that collides with a newer stored value is named, and actions on the shown state stay locked until it is loaded',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{document_type:'invoice',issuer:'Stadtwerke',notes:'Jahresabrechnung',fields:{total_minor:1299,currency:'EUR'}})]});await ui.settle();
 ui.type('total_minor','1500');ui.type('notes','Mit Nachzahlung');
 Object.assign(server.docs.get('document-a'),{version:6,issuer:'Stadtwerke Wien',review_state:'reviewed',fields:{total_minor:4999,currency:'EUR'}});
 await ui.click('Prüfung speichern');await ui.press('doc-current');await ui.click(keepOnShownState);
 assert.equal(ui.status,keptNotice+' Eigene Eingaben ersetzen beim Speichern diese zwischenzeitlich geänderten Angaben: Gesamtbetrag in Cent. '+otherActionsNotice);
 // A command on the rendered state still names the rendered version, so the exact lock refuses it.
 await ui.click('Als aktuelle Version festlegen');
 assert.equal(ui.error,'Dokument wurde inzwischen geändert.');
 assert.deepEqual([server.commands.at(-1).action,server.commands.at(-1).version,server.docs.get('document-a').version],['current',5,6]);
 await ui.click('Prüfung speichern');
 assert.equal(ui.error,null);assert.equal(server.commands.at(-1).version,6);
 assert.deepEqual(server.commands.at(-1).data,{title:'Stromrechnung document-a',issuer:'Stadtwerke Wien',category:'',document_type:'invoice',notes:'Mit Nachzahlung',reviewed:true,fields:{total_minor:1500,currency:'EUR'}});
});
test('Keeping drafts lets neither a stale deadline edit nor an unchanged review form overwrite newer stored values',async()=>{
 const deadline={id:'deadline-a',version:2,kind:'warranty',due_on:'2027-05-01',label:'Garantie',source:'Kaufbeleg',remind_days:7,cancelled_at:null,notification_enabled:false};
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{issuer:'Stadtwerke',deadlines:[deadline]})]});await ui.settle();
 await ui.click('Bearbeiten');ui.type('source','Kassenbon');
 // Member B renames the document, marks it reviewed and changes this deadline.
 const stored=server.docs.get('document-a');Object.assign(stored,{version:6,title:'Stromrechnung 2027',review_state:'reviewed'});Object.assign(stored.deadlines[0],{version:3,source:'Garantiekarte'});
 await ui.click('Frist speichern');await ui.press('doc-current');await ui.click(keepOnShownState);
 assert.deepEqual([ui.field('title').value,ui.field('reviewed').checked],['Stromrechnung 2027',true],'The unchanged review form shows the stored state');
 await ui.click('Frist speichern');
 assert.equal(ui.error,'Dokument wurde inzwischen geändert.');assert.equal(stored.deadlines[0].source,'Garantiekarte','The deadline version still refuses the stale edit');
 await ui.click('Prüfung speichern');
 assert.equal(server.commands.at(-1).version,6);
 assert.deepEqual([server.commands.at(-1).data.title,server.commands.at(-1).data.reviewed],['Stromrechnung 2027',true]);
});
test('A kept field edit that the stored document type does not offer is named instead of dropped silently',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{document_type:'warranty',fields:{serial_number:'SN-1'}})]});await ui.settle();
 ui.type('serial_number','SN-1-B');
 Object.assign(server.docs.get('document-a'),{version:6,document_type:'invoice',fields:{total_minor:4999,currency:'EUR'}});
 await ui.click('Prüfung speichern');await ui.press('doc-current');await ui.click(keepOnShownState);
 assert.equal(ui.status,keptNotice+' Für den gespeicherten Dokumenttyp werden diese eigenen Zusatzangaben nicht gespeichert: Seriennummer. '+otherActionsNotice);
 assert.deepEqual([ui.field('document_type').value,ui.field('total_minor')?.value,ui.field('serial_number')],['invoice','4999',undefined]);
 // The edit is kept, not lost: choosing the earlier type again shows it.
 ui.field('document_type').value='warranty';ui.field('document_type').dispatch('change');
 assert.equal(ui.field('serial_number').value,'SN-1-B');
});
test('Kept drafts compare stored values as their controls show them, so an untouched line break never replaces a newer value',async()=>{
 // Another client may store CRLF notes or line breaks in a text field. The form shows them as the browser normalises them.
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{document_type:'invoice',issuer:'Stadtwerke\nWien',notes:'Zeile 1\r\nZeile 2',fields:{reference:'K\n17',invoice_number:'R-1',currency:'EUR'}})]});await ui.settle();
 ui.type('title','Stromrechnung März');
 // Member B replaces exactly the values that the form shows normalised.
 Object.assign(server.docs.get('document-a'),{version:6,issuer:'EVN',notes:'Neu von B',fields:{reference:'K-18',invoice_number:'R-1',currency:'EUR'}});
 await ui.click('Prüfung speichern');await ui.press('doc-current');await ui.click(keepOnShownState);
 assert.equal(ui.status,keptNotice+' '+otherActionsNotice,'No untouched control is named as an own edit');
 await ui.click('Prüfung speichern');
 assert.equal(ui.error,null);assert.equal(server.commands.at(-1).version,6);
 assert.deepEqual(server.commands.at(-1).data,{title:'Stromrechnung März',issuer:'EVN',category:'',document_type:'invoice',notes:'Neu von B',reviewed:false,fields:{reference:'K-18',invoice_number:'R-1',currency:'EUR'}});
});
test('Discarding a notification draft whose save was refused closes that refusal with it',async()=>{
 const deadline={id:'deadline-a',version:2,kind:'warranty',due_on:'2027-05-01',label:'Garantie',source:'Kaufbeleg',remind_days:7,cancelled_at:null,notification_enabled:false};
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{deadlines:[deadline]})]});await ui.settle();
 await ui.click('Fristhinweise einrichten');ui.check('notification_enabled');ui.type('notification_responsible_member_id','member-1');
 // Another member saved newer notification settings meanwhile, so the server refuses this save for good.
 server.next.push({status:409});await ui.click('Fristhinweise speichern');
 assert.equal(ui.error,'Synthetic refusal');
 await ui.click('Eingaben verwerfen');
 assert.equal(ui.error,null,'The refusal belonged to the discarded draft');
 assert.equal(ui.buttons('Fristhinweise speichern').length,0);assert.equal(server.docs.get('document-a').deadlines[0].notification_enabled,false);
});
test('Editors are frozen while a documents command runs, so nothing typed then is lost when its success closes the editor',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5)]});await ui.settle();
 await ui.click('Frist hinzufügen');ui.type('due_on','2027-03-01');ui.check('confirmed');
 let answer;server.next.push({hold:new Promise(resolve=>{answer=resolve;})});
 ui.answer(false);await ui.click('Frist speichern');
 assert.equal(server.commands.length,1,'The save is on its way');
 assert.equal(ui.field('due_on').disabled,true,'The deadline cannot change while its save runs');assert.equal(ui.field('notes').disabled,true,'Other editors wait as well');
 answer();await ui.settle();
 assert.equal(ui.buttons('Frist speichern').length,0,'The saved deadline closes');
 assert.equal(ui.field('notes').disabled,false,'The editors are released once the outcome is known');
});
test('An uncertain notification save freezes its draft, which can still be discarded, and a confirmed retry closes it',async()=>{
 const deadline={id:'deadline-a',version:2,kind:'warranty',due_on:'2027-05-01',label:'Garantie',source:'Kaufbeleg',remind_days:7,cancelled_at:null,notification_enabled:false};
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{deadlines:[deadline]})]});await ui.settle();
 await ui.click('Fristhinweise einrichten');ui.check('notification_enabled');ui.type('notification_responsible_member_id','member-1');
 server.next.push({lost:'after'});await ui.click('Fristhinweise speichern');
 assert.ok(ui.retryShown,'The uncertain save can be repeated');
 assert.equal(ui.field('notification_enabled').disabled,true,'The draft cannot change while its outcome is unknown');
 assert.equal(ui.buttons('Eingaben verwerfen')[0].disabled,false,'The draft whose outcome is open can still be discarded');
 let answer;server.next.push({hold:new Promise(resolve=>{answer=resolve;})});await ui.press('doc-retry');
 assert.equal(ui.buttons('Eingaben verwerfen')[0].disabled,true,'While the retry runs, the draft cannot be discarded under it');
 answer();await ui.settle();
 assert.equal(ui.buttons('Fristhinweise speichern').length,0,'The confirmed retry closes the draft like a first success');
 assert.equal(server.docs.get('document-a').deadlines[0].notification_enabled,true);
 assert.equal(ui.field('title').disabled,false,'The confirmed outcome releases the other editors');
});
test('Discarding a notification draft leaves the refusal of another command visible',async()=>{
 const deadline={id:'deadline-a',version:2,kind:'warranty',due_on:'2027-05-01',label:'Garantie',source:'Kaufbeleg',remind_days:7,cancelled_at:null,notification_enabled:false};
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{deadlines:[deadline]})]});await ui.settle();
 ui.type('title','Garantie Waschmaschine');server.next.push({status:409});await ui.click('Prüfung speichern');
 assert.equal(ui.error,'Synthetic refusal');
 await ui.click('Fristhinweise einrichten');ui.check('notification_enabled');ui.type('notification_responsible_member_id','member-1');await ui.click('Eingaben verwerfen');
 assert.equal(ui.error,'Synthetic refusal','The refused review save is not the discarded draft');
});
test('While a save is uncertain the stored state can be compared, but the draft is not rebased until the outcome is settled',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{document_type:'invoice',fields:{total_minor:100,currency:'EUR'}})]});await ui.settle();
 ui.type('invoice_number','R-1');server.next.push({lost:'after'});await ui.click('Prüfung speichern');
 assert.ok(ui.retryShown);assert.equal(ui.field('invoice_number').disabled,true);
 // Member B changes the total after the lost save.
 const stored=server.docs.get('document-a');Object.assign(stored,{version:stored.version+1,fields:{...stored.fields,total_minor:200}});
 await ui.press('doc-current');
 assert.equal(ui.buttons(keepOnShownState).length,0,'A confirmed retry would finish on the draft it was sent from, so it is not rebased meanwhile');
 assert.equal(ui.field('total_minor').disabled,true,'The draft stays frozen');
 await ui.press('doc-retry');
 assert.equal(server.docs.get('document-a').fields.invoice_number,'R-1','The retry confirms the original save');
 assert.equal(ui.field('total_minor').disabled,false,'The settled outcome releases the draft');
});
test('A keep button shown before a save started does not rebase the draft while that save runs',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5)]});await ui.settle();
 ui.type('title','Neuer Titel');
 Object.assign(server.docs.get('document-a'),{version:6,issuer:'Anderer Aussteller'});
 await ui.click('Prüfung speichern');await ui.press('doc-current');
 assert.equal(ui.buttons(keepOnShownState).length,1,'The refused save offers keeping the draft');
 let answer;server.next.push({hold:new Promise(resolve=>{answer=resolve;})});await ui.click('Prüfung speichern');
 assert.equal(server.commands.length,2,'The second save is on its way');
 await ui.click(keepOnShownState);
 assert.equal(ui.error,'Ein Vorgang läuft bereits.');
 assert.notEqual(ui.field('issuer').value,'Anderer Aussteller','The draft is not rebased while the save runs');
 answer();await ui.settle();
});
test('A kept type change names the other member’s newer field values that the save would drop',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{document_type:'invoice',fields:{total_minor:1299,currency:'EUR'}})]});await ui.settle();
 ui.field('document_type').value='warranty';ui.field('document_type').dispatch('change');ui.type('serial_number','SN-7');
 // Meanwhile member B corrects the invoice total and keeps the type.
 Object.assign(server.docs.get('document-a'),{version:6,fields:{total_minor:4999,currency:'EUR'}});
 await ui.click('Prüfung speichern');await ui.press('doc-current');await ui.click(keepOnShownState);
 assert.equal(ui.status,keptNotice+' Eigene Eingaben ersetzen beim Speichern diese zwischenzeitlich geänderten Angaben: Gesamtbetrag in Cent. '+otherActionsNotice);
 assert.deepEqual([ui.field('document_type').value,ui.field('serial_number').value,ui.field('total_minor')],['warranty','SN-7',undefined]);
});
test('A kept type change names nothing when the other member left the dropped fields unchanged',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{document_type:'invoice',fields:{total_minor:1299,currency:'EUR'}})]});await ui.settle();
 ui.field('document_type').value='warranty';ui.field('document_type').dispatch('change');ui.type('serial_number','SN-7');
 Object.assign(server.docs.get('document-a'),{version:6,notes:'Von B'});
 await ui.click('Prüfung speichern');await ui.press('doc-current');await ui.click(keepOnShownState);
 assert.equal(ui.status,keptNotice+' '+otherActionsNotice);
 assert.deepEqual([ui.field('document_type').value,ui.field('notes').value],['warranty','Von B']);
});
test('After the user’s own review save without a reload, kept drafts treat the saved values as stored',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5)]});await ui.settle();
 await ui.click('Frist hinzufügen');ui.type('due_on','2027-03-01');ui.type('source','Kaufbeleg');ui.check('confirmed');
 // The deadline draft keeps the page open after the review save (the user stays when the browser asks before leaving).
 ui.type('title','Stromrechnung März');await ui.click('Prüfung speichern');
 assert.equal(server.docs.get('document-a').title,'Stromrechnung März');
 // Member B then sets the title back.
 Object.assign(server.docs.get('document-a'),{version:7,title:'Stromrechnung document-a'});
 await ui.click('Frist speichern');assert.equal(ui.error,'Dokument wurde inzwischen geändert.');
 await ui.press('doc-current');await ui.click(keepOnShownState);
 assert.equal(ui.field('title').value,'Stromrechnung document-a','The saved title is no unsaved edit, so the newer stored title is shown');
 assert.equal(ui.status,keptNotice+' '+otherActionsNotice);
});
test('After the user’s own review save after a type change, the earlier type’s fields no longer count as edits',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{document_type:'invoice',fields:{total_minor:1299,currency:'EUR'}})]});await ui.settle();
 await ui.click('Frist hinzufügen');ui.type('due_on','2027-03-01');ui.type('source','Kaufbeleg');ui.check('confirmed');
 ui.field('document_type').value='warranty';ui.field('document_type').dispatch('change');ui.type('serial_number','SN-7');
 await ui.click('Prüfung speichern');assert.equal(server.docs.get('document-a').document_type,'warranty');
 // Member B then sets the type back to invoice with a new total.
 Object.assign(server.docs.get('document-a'),{version:7,document_type:'invoice',fields:{total_minor:4999,currency:'EUR'}});
 await ui.click('Frist speichern');assert.equal(ui.error,'Dokument wurde inzwischen geändert.');
 await ui.press('doc-current');await ui.click(keepOnShownState);
 assert.deepEqual([ui.field('document_type').value,ui.field('total_minor').value],['invoice','4999']);
 assert.equal(ui.status,keptNotice+' '+otherActionsNotice);
});
test('After the user’s own review save after a type change, a value of the earlier type never returns unnamed',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{document_type:'invoice',fields:{total_minor:1299,currency:'EUR'}})]});await ui.settle();
 await ui.click('Frist hinzufügen');ui.type('due_on','2027-03-01');ui.type('source','Kaufbeleg');ui.check('confirmed');
 ui.field('document_type').value='warranty';ui.field('document_type').dispatch('change');ui.type('serial_number','SN-7');
 await ui.click('Prüfung speichern');
 // Member B sets the type back to invoice without a total.
 Object.assign(server.docs.get('document-a'),{version:7,document_type:'invoice',fields:{currency:'EUR'}});
 await ui.click('Frist speichern');await ui.press('doc-current');await ui.click(keepOnShownState);
 assert.deepEqual([ui.field('document_type').value,ui.field('total_minor').value],['invoice',''],'The total that the own save dropped stays dropped');
 assert.equal(ui.status,keptNotice+' '+otherActionsNotice);
});
test('A metadata save whose page change is cancelled moves the drafts kept on the page to the saved version',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5)]});await ui.settle();
 await ui.click('Frist hinzufügen');ui.type('due_on','2027-03-01');ui.check('confirmed');
 ui.type('notes','Geprüft');await ui.click('Prüfung speichern');
 assert.equal(server.docs.get('document-a').version,6);assert.equal(reviewId(ui.assigned[0]),'document-a');
 // The leave question for the open deadline draft was answered "stay", so the page keeps that draft.
 await ui.click('Frist speichern');
 assert.equal(ui.error,null);assert.equal(server.commands.at(-1).version,6);assert.equal(server.inserts.deadlines,1);
});
test('Archiving asks before it discards drafts that the archive does not save',async()=>{
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5)]});await ui.settle();
 await ui.click('Frist hinzufügen');ui.type('due_on','2027-03-01');
 ui.answer(true,false);await ui.click('Archivieren');
 assert.deepEqual(ui.asked,['Dokument archivieren?','Ungespeicherte Angaben verwerfen?']);
 assert.equal(server.commands.length,0,'Keeping the drafts cancels the archive');assert.equal(ui.assigned.length,0);
 ui.answer(true,true);await ui.click('Archivieren');
 assert.equal(server.commands.at(-1).action,'archive');assert.equal(reviewId(ui.assigned[0]),'document-a');
});
test('A confirmed repeat of a notification save shows the current settings, not the earlier submission',async()=>{
 const deadline={id:'deadline-a',version:2,kind:'warranty',due_on:'2027-05-01',label:'Garantie',source:'Kaufbeleg',remind_days:7,cancelled_at:null,notification_enabled:false};
 const first=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{deadlines:[structuredClone(deadline)]})]});await first.ui.settle();
 await first.ui.click('Fristhinweise einrichten');first.ui.check('notification_enabled');first.ui.type('notification_responsible_member_id','member-1');await first.ui.click('Fristhinweise speichern');
 assert.match(first.ui.text,/Fristhinweise: Aktiv · Alex · alex/,'A first success shows what it saved');
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{deadlines:[structuredClone(deadline)]})]});await ui.settle();
 await ui.click('Fristhinweise einrichten');ui.check('notification_enabled');ui.type('notification_responsible_member_id','member-1');
 server.next.push({lost:'after'});await ui.click('Fristhinweise speichern');
 // Before the repeat, another editor turned the notice off again; the settings read reports that.
 assert.equal(server.docs.get('document-a').deadlines[0].notification_enabled,true,'The lost save was stored');
 server.docs.get('document-a').deadlines[0].notification_enabled=false;
 await ui.press('doc-retry');
 assert.equal(ui.buttons('Fristhinweise speichern').length,0,'The confirmed repeat closes the draft');
 assert.match(ui.text,/Fristhinweise: Aus · Alex · alex/,'The summary shows the current settings');
});
test('An unreadable settings answer after a confirmed repeat counts as unknown, not as switched off',async()=>{
 const deadline={id:'deadline-a',version:2,kind:'warranty',due_on:'2027-05-01',label:'Garantie',source:'Kaufbeleg',remind_days:7,cancelled_at:null,notification_enabled:false};
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{deadlines:[deadline]})]});await ui.settle();
 await ui.click('Fristhinweise einrichten');ui.check('notification_enabled');ui.type('notification_responsible_member_id','member-1');
 server.next.push({lost:'after'});await ui.click('Fristhinweise speichern');
 server.malformedNextRead='notification-settings';await ui.press('doc-retry');
 assert.equal(ui.buttons('Fristhinweise speichern').length,0,'The confirmed repeat closes the draft');
 assert.match(ui.text,/Fristhinweise gespeichert\. Aktuellen Stand neu laden\./);assert.doesNotMatch(ui.text,/Fristhinweise: Aus/);
});
test('When the current settings cannot be read after a confirmed repeat, the summary says so instead of guessing',async()=>{
 const deadline={id:'deadline-a',version:2,kind:'warranty',due_on:'2027-05-01',label:'Garantie',source:'Kaufbeleg',remind_days:7,cancelled_at:null,notification_enabled:false};
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{deadlines:[deadline]})]});await ui.settle();
 await ui.click('Fristhinweise einrichten');ui.check('notification_enabled');ui.type('notification_responsible_member_id','member-1');
 server.next.push({lost:'after'});await ui.click('Fristhinweise speichern');
 server.failNextRead='notification-settings';await ui.press('doc-retry');
 assert.equal(ui.buttons('Fristhinweise speichern').length,0,'The confirmed repeat closes the draft');
 assert.match(ui.text,/Fristhinweise gespeichert\. Aktuellen Stand neu laden\./);assert.doesNotMatch(ui.text,/Fristhinweise: Aktiv/);
});
test('Reminders without a responsible person are refused, as on the server',async()=>{
 // The fixture refuses what saveDocumentNotificationSettings refuses, so no test can rely on an unreachable success.
 const deadline={id:'deadline-a',version:2,kind:'warranty',due_on:'2027-05-01',label:'Garantie',source:'Kaufbeleg',remind_days:7,cancelled_at:null,notification_enabled:false};
 const {ui,server}=documentsWorkspace({pane:'review',id:'document-a',docs:[reviewedDocument('document-a',5,{deadlines:[deadline]})]});await ui.settle();
 await ui.click('Fristhinweise einrichten');ui.check('notification_enabled');await ui.click('Fristhinweise speichern');
 assert.match(String(ui.error),/Zuständige Person für Fristhinweise auswählen/);assert.equal(server.docs.get('document-a').deadlines[0].notification_enabled,false);
});
// Found by review: the discard question is asynchronous. A batch save that finishes while it is open removes the batch
// form, so a "no" then says nothing about keeping a batch that no longer exists.
test('Clearing a selection keeps quiet about a batch that a save removed while the question was open',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/documents-workspace.js'),'utf8'),start=source.indexOf('async function clearSelection(){'),end=source.indexOf('\n',start);
 assert.ok(start>=0,'clearSelection exists');
 for(const saved of [false,true]){
  const batch={isConnected:true},said=[];
  const context={$:()=>({querySelector:()=>batch.isConnected?batch:null}),dirtyForms:new Set([batch]),say:text=>said.push(text),clean(){},selection(){},S:{selected:new Set(['a'])},
   _householdText_documents_workspace_js:text=>text,globalThis:{HouseholdConfirm:async()=>{if(saved)batch.isConnected=false;return false;}}};
  vm.createContext(context);vm.runInContext(source.slice(start,end)+'\nthis.clearSelection=clearSelection;',context);
  await context.clearSelection();
  assert.deepEqual(said,saved?[]:['Auswahl und Stapeländerung bleiben erhalten.'],saved?'A removed batch is not announced as kept':'A kept batch is announced');
 }
});

// Found by review: declining the discard question after a save removed the draft (while the question was open) keeps
// the refreshed status; with the draft still there, declining announces that it is kept.
test('a declined discard question announces kept drafts only while they exist', async () => {
  const vm = require('node:vm');
  const lines = require('node:fs').readFileSync(require('node:path').join(__dirname, '../internal/web/static/documents-workspace.js'), 'utf8').split('\n');
  const start = lines.findIndex(line => line.trimStart().startsWith('async function keepDrafts('));
  const end = lines.findIndex((line, index) => index > start && line.trimStart().startsWith('async function load('));
  assert.ok(start >= 0 && end > start, 'keepDrafts exists');
  for (const savedMeanwhile of [true, false]) {
    const said = [];
    const context = {S: {dirty: true, notificationDirty: false}, say: text => said.push(text), _householdText_documents_workspace_js: text => text,
      HouseholdConfirm: async () => { if (savedMeanwhile) context.S.dirty = false; return false; }};
    vm.createContext(context);
    vm.runInContext(lines.slice(start, end).join('\n') + '\nthis.keepDrafts = keepDrafts;', context);
    assert.equal(await context.keepDrafts(''), true, 'a declined question does not reload');
    assert.deepEqual(said, savedMeanwhile ? [] : ['Ansicht nicht neu geladen. Ungespeicherte Angaben bleiben erhalten.'], savedMeanwhile ? 'a saved draft is not announced as kept' : 'a kept draft is announced');
  }
});

// Found by review: a reload after a saved change (a rule save, refreshReview) kept that change's message only hidden;
// it now stays visible, and an ordinary reload is still announced quietly.
test('a reload after a saved change keeps its message visible', async () => {
  const vm = require('node:vm');
  const lines = require('node:fs').readFileSync(require('node:path').join(__dirname, '../internal/web/static/documents-workspace.js'), 'utf8').split('\n');
  const start = lines.findIndex(line => line.trimStart().startsWith('async function load('));
  const end = lines.findIndex((line, index) => index > start && line === ' }');
  assert.ok(start >= 0 && end > start, 'load exists');
  for (const done of ['Vorgang gespeichert.', '']) {
    const said = [];
    const context = {S: {pane: 'rules'}, keepDrafts: async () => false, reset() {}, get: async () => ({}), selection() {}, rules: async () => {},
      root: {querySelectorAll: () => [], setAttribute() {}}, say: (text, quiet = false) => said.push([text, quiet]), _householdText_documents_workspace_js: text => text};
    vm.createContext(context);
    vm.runInContext(lines.slice(start, end + 1).join('\n') + '\nthis.load = load;', context);
    assert.equal(await context.load(done), true);
    assert.deepEqual(said, done ? [[done, false]] : [['Aktueller Stand geladen.', true]], done ? 'the saved change stays visible' : 'an ordinary reload is quiet');
  }
});
