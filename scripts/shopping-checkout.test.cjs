const test=require('node:test'),assert=require('node:assert/strict');
const {convert,minor,money}=require('../internal/web/static/shopping-checkout.js');
test('checkout base units remain exact above binary float precision',()=>{
 assert.equal(convert('9007199254.740993','g','g'),'9007199254.740993');
 assert.equal(convert('1,234567','kg','g'),'1234.567000');
 assert.equal(convert('0.001','kg','g',true),'1.000000');
});
test('checkout refuses rounding, overflow, density guesses and fractional integer products',()=>{
 for(const args of [['0.000001','g','kg'],['999999999999','kg','g'],['1','g','ml'],['1.5','piece','piece',true],['0','g','g'],['-1','g','g'],['1','crate','crate']])assert.throws(()=>convert(...args));
});
test('checkout unknown money is distinct from a free item and preserves signed large totals',()=>{
 assert.equal(minor(''),null);assert.equal(minor('0'),0n);assert.equal(minor('12,34'),1234n);
 for(const value of ['-1','1.001','10000000000.01','1e2'])assert.throws(()=>minor(value));
 assert.equal(money('-1201'),'−12,01 €');assert.equal(money(null),'unbekannt');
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
