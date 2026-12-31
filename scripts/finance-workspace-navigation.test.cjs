'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
const {accountNavigationHref,navigationDecision}=require('../internal/web/static/finance-workspace.js');
const account='00000000-0000-4000-8000-000000000001';

test('Finance carries an explicit account only across read panes supporting that filter',()=>{
 for(const pane of ['entries','overview','accounts','reports']){
  const url=new URL(accountNavigationHref('/m/expenses/workspace/'+pane+'?from=2026-11-01&section=ledger',account),'https://household.invalid');
  assert.equal(url.searchParams.get('account'),account);assert.equal(url.searchParams.get('from'),'2026-11-01');assert.equal(url.searchParams.get('section'),'ledger');
 }
});
test('Finance never silently introduces account scope into budgets, imports, people or Manage',()=>{
 for(const path of ['/m/expenses/workspace/planning','/m/expenses/workspace/planning?section=budgets','/m/expenses/workspace/import','/m/expenses/workspace/people','/m/expenses/manage','https://other.invalid/m/expenses/workspace/entries'])assert.equal(accountNavigationHref(path,account),path);
});
test('Finance cleared or malformed account identity cannot survive in a read link',()=>{
 for(const id of ['',null,'../other','<script>','not-a-uuid']){
  const url=new URL(accountNavigationHref('/m/expenses/workspace/entries?account='+account+'&month=2026-11',id),'https://household.invalid');
  assert.equal(url.searchParams.has('account'),false);assert.equal(url.searchParams.get('month'),'2026-11');
 }
});
test('Finance navigation blocks unknown outcomes before considering explicit dirty draft discard',()=>{
 assert.equal(navigationDecision(false,{unknown:true}),'blocked');assert.equal(navigationDecision(true,{unknown:true}),'blocked');
 assert.equal(navigationDecision(true,null),'confirm');assert.equal(navigationDecision(true,{unknown:false}),'confirm');
 assert.equal(navigationDecision(false,null),'allow');
});

test('Finance actual private clear retains only scope-required boolean and retry cannot widen it',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/finance-workspace.js'),'utf8');
 const S={initialAccount:account,query:{account},view:{generation:1},epoch:1,pending:null};
 const elements=new Map(),element=id=>{if(!elements.has(id))elements.set(id,{dataset:{},textContent:'',hidden:false,replaceChildren(){},removeAttribute(){},setAttribute(){}});return elements.get(id);};
 let requests=0,clearedLinks=false;
 const environment={S,$:element,root:{querySelectorAll:()=>[]},reminders:null,refCache:new Map([['accounts/'+account,{name:'private name'}]]),URL,location:{href:'https://household.invalid/m/expenses/workspace/entries'},
  updateAccountLinks:value=>{clearedLinks=value==='';},revokeImages(){},locks(){},node:()=>({}),_householdText_finance_workspace_js:text=>text,
  activeFilters:()=>['account'],fail:message=>{throw Error(message);},request:()=>{requests++;throw Error('No request is allowed before explicit scope selection');}};
 const extract=(start,end)=>{const first=source.indexOf(start),last=source.indexOf(end,first);assert.ok(first>=0&&last>first);return vm.runInNewContext('('+source.slice(first,last).trim()+')',environment);};
 const clear=extract('function clearPrivate(){','async function bounded(');clear();
 assert.equal(S.accountScopeLost,true);assert.equal(S.initialAccount,'');assert.equal(S.query.account,undefined);assert.equal(environment.refCache.size,0);assert.equal(clearedLinks,true);assert.equal(S.denied,true);
 const retry=extract('async function prepareInitialAccount(epoch){','function clearAccountSelection(){');
 await assert.rejects(retry(S.epoch),/Kontofilter.*entfernt/);assert.equal(requests,0);assert.equal(S.initialAccount,'');
});
test('Finance downloads, new tabs and modified clicks keep the inputs without a discard question',async()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/finance-workspace.js'),'utf8'),line=source.split('\n').find(line=>line.includes("root.addEventListener('click',event=>{const link=event.target.closest('.workspace-navigation a"));
 assert.ok(line,'Finance navigation guard exists');
 let handler,confirmations=0,prevented=0;const assigned=[],errors=[];
 const S={dirty:true,pending:null},environment={S,navigationDecision,root:{addEventListener:(type,callback)=>{assert.equal(type,'click');handler=callback;},contains:()=>true},showError:error=>errors.push(error.message),location:{assign:url=>assigned.push(url)},HouseholdConfirm:()=>{confirmations++;return Promise.resolve(true);},_householdText_finance_workspace_js:text=>text};
 vm.runInNewContext(line,environment);
 const anchor=(href,{download=false,target=''}={})=>({href,target,hasAttribute:name=>name==='download'&&download});
 const click=(a,modifiers={})=>handler({button:0,ctrlKey:false,metaKey:false,shiftKey:false,altKey:false,...modifiers,target:{closest:()=>a},preventDefault(){prevented++;}});
 const other='https://household.invalid/m/expenses/workspace/reports';
 const untouched=name=>assert.deepEqual({confirmations,prevented,dirty:S.dirty,assigned,errors},{confirmations:0,prevented:0,dirty:true,assigned:[],errors:[]},name);
 for(const [name,a,modifiers] of [['download',anchor('https://household.invalid/api/v1/expenses/export.csv',{download:true})],['new tab target',anchor(other,{target:'_blank'})],['control click',anchor(other),{ctrlKey:true}],['command click',anchor(other),{metaKey:true}],['shift click',anchor(other),{shiftKey:true}],['alt click',anchor(other),{altKey:true}],['middle button',anchor(other),{button:1}]]){
  click(a,modifiers);untouched(name);
 }
 // An unclear operation keeps this tab where it is; another tab opened beside it does not touch it.
 S.pending={unknown:true};click(anchor(other),{ctrlKey:true});untouched('control click while an outcome is unclear');
 click(anchor(other));
 assert.deepEqual({confirmations,prevented,assigned,errors},{confirmations:0,prevented:1,assigned:[],errors:['Ungeklärten Vorgang zuerst prüfen.']},'A plain click while an outcome is unclear stays blocked');
 S.pending=null;errors.length=0;prevented=0;
 click(anchor(other));await new Promise(setImmediate);
 // Found by review: the confirmed navigation keeps the draft's unsaved state; only the leave question is skipped once.
 assert.deepEqual({confirmations,prevented,dirty:S.dirty,leave:environment.leaveConfirmed,assigned,errors},{confirmations:1,prevented:1,dirty:true,leave:true,assigned:[other],errors:[]},'A confirmed plain navigation navigates without marking the inputs saved');
});
// Found by review: a confirmed navigation skips the page's own leave question once, but the draft stays unsaved. If the
// page stays (a reviewed draft's browser prompt was cancelled, then "Weiter bearbeiten" cleared the review), the next
// press on the page restores the question.
test('Finance keeps a draft protected after a confirmed navigation that did not happen',()=>{
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/finance-workspace.js'),'utf8').split('\n');
 const lines=["addEventListener('beforeunload'","for(const type of ['pointerdown','keydown'])"].map(start=>source.find(line=>line.trimStart().startsWith(start)));
 assert.ok(lines.every(Boolean),'The leave question and its reset exist');
 const listeners={},S={dirty:true,pending:{key:'k'}};
 const environment={S,leaveConfirmed:true,addEventListener:(type,handler)=>{(listeners[type]||=[]).push(handler);}};
 vm.runInNewContext(lines.join('\n'),environment);
 const leave=()=>{const event={prevented:false,returnValue:undefined,preventDefault(){this.prevented=true;}};for(const handler of listeners.beforeunload)handler(event);return event.prevented;};
 assert.equal(leave(),false,'The confirmed navigation is not asked again');
 S.pending=null;
 for(const handler of listeners.pointerdown)handler();
 assert.equal(leave(),true,'After the page stayed, the unsaved draft asks again before leaving');
});
// Found by review: binding questions are asynchronous, so a denial, or an unclear operation, can arrive while one is open.
const asyncQuestionSource=()=>fs.readFileSync(path.join(__dirname,'../internal/web/static/finance-workspace.js'),'utf8');
const asyncQuestionPart=(source,start,end,environment)=>{const first=source.indexOf(start),last=source.indexOf(end,first);assert.ok(first>=0&&last>first,'Source part exists: '+start);return vm.runInNewContext('('+source.slice(first,last+end.length).trim()+')',environment);};
test('Finance ends an action whose discard question outlived the access it was asked under',async()=>{
 const S={view:{generation:1},denied:false,epoch:4,dirty:true,pending:null};
 const environment={S,fail:message=>{throw Error(message);},_householdText_finance_workspace_js:text=>text,
  HouseholdConfirm:()=>{S.epoch++;S.denied=true;S.view=null;return Promise.resolve(true);}};
 environment.ask=asyncQuestionPart(asyncQuestionSource(),'async function ask(question){','}',environment);
 const openAction=asyncQuestionPart(asyncQuestionSource(),'async function openAction(resource,action,row={}){','\n }\n',environment);
 assert.equal(await openAction('goals','archive',{id:'00000000-0000-4000-8000-000000000002',name:'Privates Sparziel',access_version:3}),undefined);
 assert.equal(S.dirty,true,'Nothing after the question ran');
});
test('Finance keeps an operation that became unclear while the discard question was open',async()=>{
 const source=asyncQuestionSource(),S={dirty:true,pending:{stage:'review'}};
 const environment={S,fail:message=>{throw Error(message);},_householdText_finance_workspace_js:text=>text,revokeImages(){},$:()=>({hidden:false}),refreshed:0,
  refresh:async()=>{environment.refreshed++;},HouseholdConfirm:()=>{S.pending={unknown:true};return Promise.resolve(true);}};
 const closeEditor=asyncQuestionPart(source,'async function closeEditor(){',"$('review').hidden=true;}",environment);
 await assert.rejects(closeEditor(),/Ungeklärten Vorgang nicht verwerfen/);assert.equal(S.pending?.unknown,true);
 S.pending={stage:'conflict'};
 const discard=asyncQuestionPart(source,'async()=>{if(S.pending?.unknown)fail(_householdText_finance_workspace_js("Ungeklärter Vorgang bleibt gesperrt."))','await refresh({force:true});}',environment);
 await assert.rejects(discard(),/Ungeklärter Vorgang bleibt gesperrt/);assert.equal(S.pending?.unknown,true);assert.equal(environment.refreshed,0);
});
// Found by review: every binding question goes through ask(), whose yes counts only under the access it was asked
// under. Recognised receipt suggestions are not applied to a receipt that a denial cleared while the question was open.
test('Finance drops recognised receipt suggestions when access ends during the replace question',async()=>{
 const source=asyncQuestionSource();
 const S={epoch:2,denied:false,receiptDraftChanged:true,receiptView:{source:{id:'receipt'}}},forms=[];let changes=0;
 const environment={S,source:{id:'receipt'},result:{lines:[{name:'Brot'}]},_householdText_finance_workspace_js:text=>text,
  HouseholdConfirm:()=>{S.epoch++;S.denied=true;S.receiptView=null;return Promise.resolve(true);},
  receiptReviewForm:value=>forms.push(value),changed:()=>{changes++;}};
 environment.ask=asyncQuestionPart(source,'async function ask(question){','}',environment);
 const apply=asyncQuestionPart(source,'async()=>{const receipt=S.receiptView;if(S.receiptDraftChanged&&!await ask({title:_householdText_finance_workspace_js("Eigene ungespeicherte Belegpositionen durch diese tatsächlichen Erkennungsvorschläge ersetzen?")','changed();}',environment);
 await apply();
 assert.deepEqual({forms:forms.length,changes,receipt:S.receiptView},{forms:0,changes:0,receipt:null},'Nothing is applied after access ended');
 S.epoch=3;S.denied=false;S.receiptView={source:{id:'receipt'}};environment.HouseholdConfirm=()=>Promise.resolve(true);
 await apply();
 assert.deepEqual({forms:forms.length,changes,lines:S.receiptView.source.lines?.length},{forms:1,changes:1,lines:1},'A yes under unchanged access applies the suggestions');
});
// Found by review: with unsaved inputs, an entry action asks the discard question once. openAction hands entry
// actions to openEntry before its own question, and openEntry asks.
test('Finance asks the discard question once before opening another entry',async()=>{
 const S={view:{generation:1,can_write:true},denied:false,epoch:4,dirty:true,pending:null};let questions=0;const opened=[];
 const environment={S,fail:message=>{throw Error(message);},_householdText_finance_workspace_js:text=>text,
  HouseholdConfirm:()=>{questions++;return Promise.resolve(true);},openEntry:async(row,action)=>{if(S.dirty&&!await environment.ask({title:'Ungespeicherte Eingaben verwerfen?'}))return;opened.push(action);}};
 environment.ask=asyncQuestionPart(asyncQuestionSource(),'async function ask(question){','}',environment);
 const openAction=asyncQuestionPart(asyncQuestionSource(),'async function openAction(resource,action,row={}){','\n }\n',environment);
 for(const action of ['save','post','refund','correct']){questions=0;await openAction('entries',action,{id:'00000000-0000-4000-8000-000000000003'});assert.equal(questions,1,'One discard question for '+action);}
 assert.deepEqual(opened,['save','post','refund','correct']);
});
