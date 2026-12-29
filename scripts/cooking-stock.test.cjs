'use strict';
const {test}=require('node:test'),assert=require('node:assert/strict'),{amount,decimal,suggestion,aggregate}=require('../internal/web/static/cooking-stock.js');
test('actual stock amounts remain exact above JavaScript safe integers',()=>{assert.equal(decimal(amount('9007199254.740993')),'9007199254.740993');assert.equal(amount('0,000001'),1n);for(const raw of ['0','-1','0.0000001','NaN','1e3','1000000000000'])assert.throws(()=>amount(raw));assert.equal(amount('0',false),0n);});
test('recipe suggestions retain thirds and positive sub-micro amounts without silently rounding for booking',()=>{const third=suggestion({quantity:'1',unit_code:'kg'},'kg','3','1');assert.equal(third.rational,'1/3');assert.equal(third.value,'0.333333');assert.equal(third.approximate,true);const tiny=suggestion({quantity:'0.000001',unit_code:'g'},'kg','1','1');assert.equal(tiny.rational,'1/1000000000');assert.equal(tiny.below,true);assert.equal(suggestion({quantity:'1',unit_code:'l'},'kg','1','1'),null);assert.equal(suggestion({quantity:null,unit_code:'kg'},'kg','1','1'),null);});
test('shared lots aggregate once and skipped stale allocations have no effect',()=>{const lot={id:'shared'},d=q=>({action:'consume',allocations:[{lot,quantity:q}]});assert.equal(aggregate([d('0.1'),d('0.2'),{action:'skip',allocations:[{lot,quantity:'100'}]}]).get('shared'),300000n);assert.throws(()=>aggregate([d('999999999999.999999'),d('0.000001')]));});
test('review balances retain the wider database aggregate range while individual consumption stays bounded',()=>{assert.equal(decimal(amount('1000000000000000000000000.000001',false)),'1000000000000000000000000.000001');assert.throws(()=>amount('1000000000000000000000000.000001'));assert.throws(()=>amount('1'.repeat(31),false));});
// Found by review: the review shows each lot as the latest refresh loaded it, so its warning comes from that lot too,
// not from the lot of the first allocation.
test('the consumption review warns from the refreshed lot',()=>{
 const source=require('node:fs').readFileSync(require('node:path').join(__dirname,'../internal/web/static/cooking-stock.js'),'utf8');
 const match=/const lot=lotStates\.get\(a\.lot\.id\)\|\|a\.lot,[^;]*?warning=lotWarning\((\w+(?:\.\w+)?),lotToday\)/.exec(source);
 assert.ok(match,'the review reads the refreshed lot and computes its warning');
 assert.equal(match[1],'lot','the warning uses the refreshed lot');
});
// Found by review: a refresh on a later household day warns about lots that became overdue since they were listed, so
// it reads the current day together with the lot states.
test('refreshing the stock review reads the current household day',async()=>{
 const vm=require('node:vm');
 const source=require('node:fs').readFileSync(require('node:path').join(__dirname,'../internal/web/static/cooking-stock.js'),'utf8');
 const start=source.indexOf("$('#cs-refresh').addEventListener");
 const end=source.indexOf('}));',source.indexOf('Gesamtentnahme erneut prüfen',start))+4;
 assert.ok(start>=0&&end>start,'the refresh handler exists');
 let handler;const urls=[];
 const context={
  $:()=>({addEventListener:(type,fn)=>{handler=fn;}}),work:fn=>fn(),retain(){},path:'/api/v1/cooking/history/h/stock',
  lotStates:new Map([['lot-1',{id:'lot-1',priority_date:'2026-12-24'}]]),draft:new Map([['ingredient',{product:{id:'product-1'}}]]),
  lotToday:'2026-12-24',preview:null,review:null,rows:()=>[{}],show(){},showReview(){},status(){},renderReceipt(){},_householdText_cooking_stock_js:text=>text,
  api:async url=>{urls.push(url);if(url.startsWith('/api/v1/pantry/lots/'))return{lot:{id:'lot-1',priority_date:'2026-12-24'}};if(url.startsWith('/api/v1/pantry/priority'))return{records:[],today:'2026-12-25'};return{source:{ingredients:[{}]}};},
  Promise,encodeURIComponent
 };
 vm.createContext(context);
 vm.runInContext(source.slice(start,end),context);
 await handler();
 assert.equal(context.lotToday,'2026-12-25','the refresh reads the current household day');
 assert.ok(urls.some(url=>url==='/api/v1/pantry/priority?product=product-1&cursor='),'the day comes from the priority list of a chosen product');
});
// Found by review: loading more lots on a later household day updates the warnings of the lots already listed and of the
// chosen allocations, not only of the new options.
test('loading lots on a later household day rewarns listed and chosen lots',async()=>{
 const vm=require('node:vm');
 const source=require('node:fs').readFileSync(require('node:path').join(__dirname,'../internal/web/static/cooking-stock.js'),'utf8').split('\n');
 const start=source.findIndex(line=>line.trimStart().startsWith('async function loadLots(')),end=source.findIndex(line=>line.trimStart().startsWith('function lotText('));
 const warn=source.find(line=>line.trimStart().startsWith('const lotWarning='));
 assert.ok(start>=0&&end>start&&warn,'the lot loader, its option text and the warning exist');
 const options=[];let rendered=0;
 const select={options,add(option){options.push(option);},replaceChildren(...items){options.splice(0,options.length,...items);}};
 const lot={id:'lot-1',location:'Keller',label:'',stock:'1',unit:'piece',priority_date:'2026-12-29',priority_kind:'use_by'};
 let today='2026-12-29';
 const context={entry:()=>({product:{id:'product-1'}}),lotProduct:'',lotCursor:'',candidates:new Map(),lotToday:'',
  $:selector=>selector==='#cs-lots'?select:{hidden:false},unit:code=>code,allocations(){rendered++;},
  Option:function(text,value){this.text=text;this.value=value;},encodeURIComponent,
  api:async()=>({records:[lot],next_cursor:'',today}),_householdText_cooking_stock_js:text=>text};
 vm.createContext(context);vm.runInContext(warn.trim()+'\n'+source.slice(start,end+1).join('\n')+'\nthis.loadLots=loadLots;',context);
 await context.loadLots(false);
 assert.ok(!options[1].text.includes('überschritten')&&rendered===0,'on the lot day itself the lot is not overdue and nothing rerenders');
 today='2026-12-30';
 await context.loadLots(true);
 assert.ok(options[1].text.includes('Verbrauchsdatum überschritten'),'the listed lot is now overdue: '+options[1].text);
 assert.equal(rendered,1,'the chosen allocations render again for the new day');
});
