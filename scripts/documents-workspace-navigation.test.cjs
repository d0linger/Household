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
test('Actual document click guard preserves both drafts during keyboard tools and cancelled navigation',()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/documents-workspace.js'),'utf8'),line=source.split('\n').find(line=>line.includes("root.addEventListener('click',"));
 let handler,confirmations=0,focused=0,scrolled=0,prevented=0;const current='https://household.invalid/m/documents/workspace/review?id=one&from=inbox';
 const S={dirty:true,notificationDirty:true},environment={S,URL,location:{href:current},sameDocumentAnchor,root:{addEventListener:(type,callback)=>{handler=callback;}},document:{getElementById:id=>id==='doc-tool-details'?{focus(){focused++;},scrollIntoView(){scrolled++;}}:null},confirm:()=>{confirmations++;return false;},_householdText_documents_workspace_js:text=>text};
 vm.runInNewContext(line,environment);
 handler({button:0,target:{closest:()=>({href:current+'#doc-tool-details',hasAttribute:()=>false})},preventDefault(){prevented++;}});
 assert.equal(focused,1);assert.equal(scrolled,1);assert.equal(confirmations,0);assert.equal(prevented,1);assert.equal(S.dirty,true);assert.equal(S.notificationDirty,true);
 handler({button:0,target:{closest:()=>({href:'https://household.invalid/m/documents/manage',hasAttribute:()=>false})},preventDefault(){prevented++;}});
 assert.equal(confirmations,1);assert.equal(prevented,2);assert.equal(S.dirty,true);assert.equal(S.notificationDirty,true);
});
test('Downloads, new tabs and modified clicks keep both drafts without a discard question',()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/documents-workspace.js'),'utf8'),line=source.split('\n').find(line=>line.includes("root.addEventListener('click',"));
 let handler,confirmations=0,prevented=0;const current='https://household.invalid/m/documents/workspace/review?id=one&from=inbox';
 const S={dirty:true,notificationDirty:true},environment={S,URL,location:{href:current},sameDocumentAnchor,root:{addEventListener:(type,callback)=>{handler=callback;}},document:{getElementById:()=>null},confirm:()=>{confirmations++;return true;},_householdText_documents_workspace_js:text=>text};
 vm.runInNewContext(line,environment);
 const anchor=(href,{download=false,target=''}={})=>({href,target,hasAttribute:name=>name==='download'&&download});
 const click=(a,modifiers={})=>handler({button:0,ctrlKey:false,metaKey:false,shiftKey:false,altKey:false,...modifiers,target:{closest:()=>a},preventDefault(){prevented++;}});
 const original='https://household.invalid/attachments/00000000-0000-4000-8000-000000000001',other='https://household.invalid/m/documents/workspace/library';
 for(const [name,a,modifiers] of [['original download',anchor(original,{download:true})],['archive download',anchor('https://household.invalid/api/v1/documents/export.zip?ids=one',{download:true})],['new tab target',anchor(other,{target:'_blank'})],['control click',anchor(other),{ctrlKey:true}],['command click',anchor(other),{metaKey:true}],['shift click',anchor(other),{shiftKey:true}],['alt click',anchor(other),{altKey:true}],['middle button',anchor(other),{button:1}]]){
  click(a,modifiers);
  assert.deepEqual({confirmations,prevented,dirty:S.dirty,notificationDirty:S.notificationDirty},{confirmations:0,prevented:0,dirty:true,notificationDirty:true},name);
 }
 click(anchor(other));
 assert.deepEqual({confirmations,prevented,dirty:S.dirty,notificationDirty:S.notificationDirty},{confirmations:1,prevented:0,dirty:false,notificationDirty:false},'A confirmed plain navigation still discards the drafts');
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
test('A definite refusal ends a certain documents request, while an uncertain one stays pending through a refused retry',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/documents-workspace.js'),'utf8'),line=source.split('\n').find(line=>line.startsWith(' async function retry(){'));
 assert.ok(line,'Document command retry exists');
 const answer=status=>({ok:status<300,status,json:async()=>status<300?{accepted:true}:{error:'Stand geändert'}});
 const attempt=async answers=>{
  const keys=[],context={S:{pending:{key:'synthetic-key',body:{action:'save'}},requesting:false},csrf:'private-csrf-fixture',$:()=>({hidden:false}),say(){},_householdText_documents_workspace_js:text=>text,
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
