const test=require('node:test'),assert=require('node:assert/strict');
const {convert,minor,money,measure,unitsFor,planned,resolve,settled}=require('../internal/web/static/shopping-checkout.js');
test('checkout base units remain exact above binary float precision',()=>{
 assert.equal(convert('9007199254.740993','g','g'),'9007199254.740993');
 assert.equal(convert('1,234567','kg','g'),'1234.567000');
 assert.equal(convert('0.001','kg','g',true),'1.000000');
 assert.equal(convert('999999999999,999999','g','g'),'999999999999.999999','The largest amount the pantry can hold');
});
test('checkout refuses rounding, overflow, density guesses and fractional integer products',()=>{
 for(const args of [['0.000001','g','kg'],['999999999999','kg','g'],['1000000000','kg','g'],['1','g','ml'],['1.5','piece','piece',true],['0','g','g'],['-1','g','g'],['1','crate','crate']])assert.throws(()=>convert(...args));
 assert.throws(()=>convert('1','crate','g'),/Tatsächliche Einheit passt nicht zum Vorratsprodukt/);
});
test('checkout unknown money is distinct from a free item and preserves signed large totals',()=>{
 assert.equal(minor(''),null);assert.equal(minor('0'),0n);assert.equal(minor('12,34'),1234n);assert.equal(minor(' 12,34 '),1234n);
 for(const value of ['-1','1.001','10000000000.01','1e2'])assert.throws(()=>minor(value));
 assert.equal(money('-1201'),'−12,01 €');assert.equal(money('0'),'0,00 €','Nothing to pay has no sign');
 for(const value of [null,undefined,''])assert.equal(money(value),'unbekannt');
 assert.ok(money('9007199254740993').endsWith(',93 €'));
});
test('an unreadable checkout or list answer never surfaces a raw parse error',async()=>{
 const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
 const read=file=>fs.readFileSync(path.join(__dirname,'../internal/web/static',file),'utf8');
 const line=read('shopping-checkout.js').split('\n').find(line=>line.trimStart().startsWith('async function request('));assert.ok(line,'Checkout request exists');
 const proxyPage=status=>({ok:status<300,status,json:async()=>JSON.parse('<html>Bad gateway</html>')});
 for(const status of [200,502]){
  const context={fetch:async()=>proxyPage(status),_householdText_shopping_checkout_js:text=>text};vm.createContext(context);vm.runInContext(line+'\nthis.request=request;',context);
  await assert.rejects(context.request('/api/v1/shopping/checkout'),error=>error.message==='Antwort konnte nicht gelesen werden.');
 }
 // Every JSON read in the list and checkout scripts tolerates a non-JSON proxy page.
 for(const file of ['shopping.js','shopping-checkout.js'])for(const match of read(file).matchAll(/\.json\(\)(\.catch)?/g))assert.ok(match[1],file+' reads JSON without a fallback');
});
test('an aborted list read stays silent, while an unreadable list answer still says so',async()=>{
 const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
 const source=fs.readFileSync(path.join(__dirname,'../internal/web/static/shopping.js'),'utf8');
 const start=source.search(/  async function load\(reset=false,quiet=false[,)]/),end=source.indexOf('  async function showConflict(');assert.ok(start>0&&end>start,'List load exists');
 const run=async body=>{
  const said=[],button=()=>({disabled:false,hidden:false});
  const context={busy:false,resetRequested:false,cursor:'',history:[],controller:null,revision:0,loading:false,refresh:button(),more:button(),previous:button(),filter:{value:''},listID:'list-1',generation:3,page:null,records:[],nextCursor:'',previousSignature:'',delay:15000,
   AbortController,URLSearchParams,announce:text=>said.push(text),render(){},_householdText_shopping_js:text=>text,
   fetch:async()=>({ok:true,status:200,json:body})};
  vm.createContext(context);vm.runInContext(source.slice(start,end)+'\nthis.load=load;',context);await context.load();
  return {said,delay:context.delay,loading:context.loading};
 };
 // A newer load aborts the older one while its body streams: the browser rejects that read with an AbortError.
 const aborted=await run(async()=>{throw new DOMException('The operation was aborted.','AbortError');});
 assert.deepEqual(aborted,{said:['Liste wird aktualisiert …'],delay:15000,loading:false},'An aborted read shows no false load error');
 const proxy=await run(async()=>JSON.parse('<html>Bad gateway</html>'));
 assert.deepEqual(proxy.said,['Liste wird aktualisiert …','Liste konnte nicht geladen werden. Deine Eingaben bleiben erhalten.']);assert.equal(proxy.delay,30000);
});
// What a position of a finished purchase needs (DESIGN.md "Finishing a purchase").
const bought={id:'i1',name:'Milch',checked_at:'2027-01-01T10:00:00Z',availability:'available',quantity:'2.000000',unit_code:'l'};
const milk={id:'p1',name:'Milch',unit_code:'ml',integer_quantities:false,version:3},fridge={id:'l1',name:'Kühlschrank',version:2};
const earlier={source:'product',decision:'store',last_on:'2026-12-20',quantity:'1.500000',unit:'l',best_before:true,use_by:false,product:milk,location:fridge};
test('an amount reads like spoken, and a unit is offered only where it converts',()=>{
 assert.equal(measure('1.000000','piece'),'1.000000 Stück','Without the page language the stored digits stay');
 assert.equal(measure('1','piece'),'1 Stück');assert.equal(measure('1','kg'),'1 kg');assert.equal(measure('1.5','kg'),'1.5 kg');
 assert.deepEqual(unitsFor(null),['piece','g','kg','ml','l']);assert.deepEqual(unitsFor(milk),['ml','l']);assert.deepEqual(unitsFor({unit_code:'piece'}),['piece']);
 assert.deepEqual(unitsFor({name:'noch nicht gelesen'}),['piece','g','kg','ml','l'],'An unread product restricts nothing');
});
test('the amount of the list counts as content, exactly or not at all',()=>{
 const pack=(quantity,pack_quantity,pack_unit,unit_code='piece')=>planned({quantity,unit_code,product:{pack_quantity,pack_unit}});
 assert.deepEqual(planned({quantity:'2.500000',unit_code:'kg'}),{quantity:'2.5',unit:'kg'});
 assert.deepEqual(planned({quantity:'3.000000',unit_code:null}),{quantity:'3',unit:'piece'},'A missing unit counts pieces');
 assert.deepEqual(pack('2.000000','750.000000','g'),{quantity:'1500',unit:'g'});
 assert.deepEqual(pack('3.000000','0.333333','l'),{quantity:'0.999999',unit:'l'});
 assert.deepEqual(pack('2.000000','6.000000','piece'),{quantity:'12',unit:'piece'});
 assert.deepEqual(pack('500.000000','750.000000','g','g'),{quantity:'500',unit:'g'},'An amount in grams is content already');
 assert.equal(pack('0.500000','0.000001','kg'),null,'A content without an exact value is no suggestion');
 assert.deepEqual(pack('2.000000',null,null),{quantity:'2',unit:'piece'},'Without a known pack the pieces stay pieces');
 assert.equal(planned({quantity:null,unit_code:'g'}),null);assert.equal(planned({quantity:'kaputt',unit_code:'g'}),null);
});
test('a position without an earlier purchase asks for a decision and keeps the amount of the list',()=>{
 const line=resolve(bought);
 assert.deepEqual([line.bought,line.decision,line.open,line.quantity,line.unit,line.source,line.error],[true,'','decision','2','l','','']);
 assert.deepEqual([resolve(bought,{},null,false).decision,resolve(bought,{},null,false).open],['no_stock',''],'Without the pantry a purchase only confirms the amount');
 assert.deepEqual([resolve(bought,{decision:'no_stock'}).open,resolve(bought,{decision:'no_stock'}).base],['','']);
 assert.equal(resolve(bought,{decision:'store'}).open,'product');
 assert.equal(resolve(bought,{decision:'store',product:milk}).open,'location');
 const filled=resolve(bought,{decision:'store',product:milk,location:fridge});assert.deepEqual([filled.open,filled.base,filled.source],['','2000.000000','']);
});
test('an earlier purchase fills in its decision and destination, never its amount, price or dates',()=>{
 const line=resolve(bought,{},earlier);
 assert.deepEqual([line.decision,line.product,line.location,line.source,line.open],['store',milk,fridge,'product','']);
 assert.deepEqual([line.quantity,line.unit,line.price,line.best_before,line.use_by],['2','l','','',''],'The amount comes from the list');
 assert.deepEqual(line.dates,['best_before'],'A date the last purchase had is asked for');assert.deepEqual(line.last,{quantity:'1.5',unit:'l'});
 const without=resolve({...bought,quantity:null,unit_code:null},{},earlier);
 assert.deepEqual([without.open,without.quantity,without.unit,without.error],['quantity','','l',''],'The last amount is offered, not entered');
 assert.equal(resolve(bought,{},{...earlier,location:null}).open,'location','A place that is gone is asked for');
 assert.deepEqual([resolve(bought,{},{source:'product',decision:'no_stock'}).decision,resolve(bought,{},{source:'product',decision:'no_stock'}).source],['no_stock','product']);
 assert.equal(resolve(bought,{},{source:'plan',decision:'',product:milk,location:null}).open,'decision','A meal plan names a product, not the decision');
 assert.deepEqual([resolve(bought,{decision:'store'},{source:'plan',decision:'',product:milk,location:null}).open,resolve(bought,{decision:'store'},{source:'plan',decision:'',product:milk,location:null}).source],['location','plan']);
});
test('a suggestion is marked only while it still is the one that was made',()=>{
 const named={...earlier,source:'name'},other={...fridge,id:'l2'},bread={...milk,id:'p2'};
 assert.equal(resolve(bought,{},named).source,'name');
 assert.equal(resolve(bought,{location:other},earlier).source,'','Another place is no longer the one of last time');
 assert.equal(resolve(bought,{location:other},named).source,'name','A recognized product stays worth a look');
 const changed=resolve(bought,{product:bread},named);assert.deepEqual([changed.source,changed.dates],['',[]]);
 assert.equal(resolve(bought,{product:null},earlier).open,'product','A cleared product does not come back by itself');
 assert.equal(resolve(bought,{decision:'no_stock'},earlier).source,'');
});
test('an amount that does not fit the pantry product is asked for, one that was typed is refused with its reason',()=>{
 const flour={id:'p3',name:'Mehl',unit_code:'g',integer_quantities:false,version:1},eggs={id:'p4',name:'Eier',unit_code:'piece',integer_quantities:true,version:1};
 const list=resolve({...bought,quantity:'2.000000',unit_code:'piece'},{decision:'store',product:flour,location:fridge});
 assert.deepEqual([list.open,list.quantity,list.unit,list.error],['quantity','','g',''],'Two pieces of flour are no amount of flour');
 const typed=resolve(bought,{decision:'store',product:flour,location:fridge,amount:{quantity:'2',unit:'l'}});
 assert.deepEqual([typed.open,typed.error,typed.quantity],['quantity','Tatsächliche Einheit passt nicht zum Vorratsprodukt.','2']);
 const half=resolve(bought,{decision:'store',product:eggs,location:fridge,amount:{quantity:'1,5',unit:'piece'}});
 assert.deepEqual([half.open,half.error],['quantity','Basismenge ist zu groß oder muss ganzzahlig sein.']);
 assert.equal(resolve(bought,{decision:'no_stock',amount:{quantity:'viel',unit:'l'}}).error,'Bitte eine Zahl wie 1,5 eintragen.');
 assert.equal(resolve(bought,{decision:'no_stock',amount:{quantity:'0',unit:'l'}}).open,'quantity');
 assert.deepEqual([resolve(bought,{decision:'no_stock',amount:{quantity:' ',unit:'kg'}}).open,resolve(bought,{decision:'no_stock',amount:{quantity:'',unit:'kg'}}).unit],['quantity','kg'],'A cleared amount stays empty');
 assert.equal(resolve(bought,{decision:'store',product:{id:'p9',name:'Reis'},location:fridge}).base,'','A product that is not read yet has no base amount');
});
test('an amount that could be read two ways is asked about in the language of the page',()=>{
 const own=quantity=>resolve(bought,{decision:'no_stock',amount:{quantity,unit:'piece'}});
 assert.equal(own('1.500').error,'„1.500“ kann 1500 Stück oder 1.5 Stück heißen. Bitte ohne Punkt eintragen.');
 for(const [text,value] of [['1,500','1.5'],['1500','1500'],['0.500','0.5'],['1.5000','1.5'],['12.50','12.5'],['1,','1'],['20.','20']])assert.deepEqual([own(text).error,own(text).quantity],['',value],text);
 assert.deepEqual([own(',').error,own('.').error],Array(2).fill('Bitte eine Zahl wie 1,5 eintragen.'),'A separator alone is no amount');
 const previous=globalThis.HouseholdI18n;
 globalThis.HouseholdI18n={language:()=>'en',quantity:value=>String(value),t:(source,...args)=>{let index=0;return source.replace(/%s/g,()=>args[index++]);}};
 try{assert.match(own('1,500').error,/^„1,500“ kann 1500 Stück oder 1\.5 Stück/);assert.deepEqual([own('1.500').error,own('1.500').quantity],['','1.5']);}
 finally{if(previous===undefined)delete globalThis.HouseholdI18n;else globalThis.HouseholdI18n=previous;}
 // What the list or the last purchase names is a stored value and never ambiguous.
 assert.deepEqual([resolve({...bought,quantity:'1.500000'},{decision:'no_stock'}).quantity,resolve({...bought,quantity:'1.500000'},{decision:'no_stock'}).error],['1.5','']);
});
test('a price, a half-typed date and a missing amount each name what has to be corrected first',()=>{
 const entered={decision:'store',product:milk,location:fridge};
 assert.deepEqual([resolve(bought,{...entered,price:'1,234'}).open,resolve(bought,{...entered,price:'1,234'}).error],['price','Menge oder Betrag hat zu viele Nachkommastellen.']);
 assert.equal(resolve(bought,{...entered,price:' 3,49 '}).price,'3,49');assert.equal(resolve(bought,{...entered,price:'3,'}).price,'3','A separator that is still waiting for its digits is no mistake');
 for(const price of [',','.'])assert.deepEqual([resolve(bought,{...entered,price}).open,resolve(bought,{...entered,price}).error],['price','Bitte eine Zahl wie 1,5 eintragen.'],'A separator alone is not taken for an unknown price');
 assert.deepEqual([resolve(bought,{...entered,unfinished:{use_by:true}}).open,resolve(bought,{...entered,unfinished:{use_by:true}}).error],['use_by','Datum vollständig eingeben oder leeren.']);
 assert.equal(resolve(bought,{decision:'no_stock',unfinished:{use_by:true}}).open,'','A date belongs to the pantry only');
 assert.equal(resolve(bought,{...entered,price:'x',amount:{quantity:'',unit:'l'}}).open,'quantity');
 assert.equal(resolve(bought,{...entered,price:'x',amount:{quantity:'1,2345678',unit:'l'}}).open,'quantity');
});
test('a wrong entry stays known as it was typed while something before it is still missing',()=>{
 const line=resolve(bought,{decision:'store',amount:{quantity:'1.500',unit:'l'},price:'x',unfinished:{best_before:true}});
 assert.deepEqual([line.open,line.error,line.quantity,line.price,Object.keys(line.wrong)],['product','','1.500','x',['quantity','price','best_before']]);
 assert.match(line.wrong.quantity,/1500 l oder 1\.5 l/);assert.deepEqual(resolve(bought,{decision:'no_stock'}).wrong,{});
});
test('an item that is not checked off or not available stays out, whatever was entered before',()=>{
 const entered={decision:'store',product:milk,location:fridge,price:'2'};
 for(const item of [{...bought,checked_at:null},{...bought,availability:'unavailable'}]){
  const line=resolve(item,entered,earlier);assert.deepEqual([line.bought,line.decision,line.open,line.quantity,line.price,line.product],[false,'skip','','','',null]);
  assert.deepEqual(settled(item,line),{item_id:'i1',decision:'skip',quantity:'',unit:'',price:'',product_id:'',location_id:'',best_before:'',use_by:'',product_version:0,location_version:0,base:'',product:null,location:null});
 }
});
test('the review slip freezes exactly what belongs to the decision',()=>{
 const entered={product:milk,location:fridge,price:'2,40',best_before:'2027-01-09',amount:{quantity:'1,5',unit:'l'}};
 assert.deepEqual(settled(bought,resolve(bought,{...entered,decision:'store'})),{item_id:'i1',decision:'store',quantity:'1.5',unit:'l',price:'2,40',product_id:'p1',location_id:'l1',best_before:'2027-01-09',use_by:'',product_version:3,location_version:2,base:'1500.000000',product:milk,location:fridge});
 assert.deepEqual(settled(bought,resolve(bought,{...entered,decision:'no_stock'})),{item_id:'i1',decision:'no_stock',quantity:'1.5',unit:'l',price:'2,40',product_id:'',location_id:'',best_before:'',use_by:'',product_version:0,location_version:0,base:'',product:null,location:null});
});
