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
