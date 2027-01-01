'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const {execFileSync} = require('node:child_process');
const {audit,goAudit,technicalTranslations,technicalTranslationsIn,untranslatedSiblings,untranslatedSiblingsIn} = require('./check-localization.cjs');
const root=path.resolve(__dirname,'..');
function runtime(lang){const context=vm.createContext({document:{documentElement:{lang}},Intl,Date,console});for(const file of ['i18n-catalog.js','i18n.js'])vm.runInContext(fs.readFileSync(path.join(root,'internal/web/static',file),'utf8'),context);return context;}
test('catalog covers every explicit authored message and raw source candidates',()=>{const result=audit();assert.equal(result.missing.size,0,'Untranslated application copy: '+[...result.missing.keys()].slice(0,20).join('; '));assert.deepEqual(result.raw,[],'Unwrapped authored source copy remains');});
test('Go descriptors and explicit validation/HTTP message boundaries have reviewed coverage',()=>{assert.deepEqual(goAudit(),[],'Uncataloged authored Go message; translate it or document a precise technical exclusion');});
test('the Go inventory reads page fields and fail messages that handlers assign',()=>{
  const dir=fs.mkdtempSync(path.join(require('node:os').tmpdir(),'household-go-inventory-'));
  try{
    fs.mkdirSync(path.join(dir,'internal','web'),{recursive:true});
    fs.mkdirSync(path.join(dir,'internal','store'),{recursive:true});
    fs.writeFileSync(path.join(dir,'internal','web','sample.go'),['package web','','func sample(p *page) (int, string) {','\tp.Title, p.View = "Seitentitel", "list"','\tp.Success = "Gespeichert und geprüft"','\tstatus, message := 500, "Vorgang fehlgeschlagen"','\tview, title := "scans", "Ansichtstitel"','\t_, _ = view, title','\treturn status, message','}',''].join('\n'));
    // Outside the web package an assigned Message is data, not page copy.
    fs.writeFileSync(path.join(dir,'internal','store','sample.go'),['package store','','func sample(out *result) { out.Message = "Daten aus dem Speicher" }',''].join('\n'));
    const rows=JSON.parse(execFileSync('go',['run',path.join(__dirname,'localization-go-inventory.go')],{cwd:dir,encoding:'utf8',timeout:120000,env:{...process.env,GOFLAGS:'',GOWORK:'off'}}))||[];
    assert.deepEqual(rows.map(row=>[row.kind,row.source]).sort(),[['authored message','Vorgang fehlgeschlagen'],['authored title','Ansichtstitel'],['page success','Gespeichert und geprüft'],['page title','Seitentitel']].sort());
  }finally{fs.rmSync(dir,{recursive:true,force:true});}
});
test('translation does not wrap selector, key-event or browser protocol values',()=>{assert.deepEqual(technicalTranslations(),[]);});
test('displayed literals beside explicit messages are translated too',()=>{assert.deepEqual(untranslatedSiblings(),[]);});
test('technical-translation rule follows values into lookups, headers and iterated global names',()=>{
  const hits=source=>technicalTranslationsIn(source,'fixture.js').map(hit=>hit.source+' @ '+hit.position);
  const t='_householdText_fixture_js';
  assert.deepEqual(hits(`for(const name of [${t}("Leftovers"),${t}("Autoplan")]){const c=window["HouseholdPlanning"+name]?.create();}`),['Leftovers @ computed property via name','Autoplan @ computed property via name']);
  assert.deepEqual(hits(`const names=[${t}("Budget")];names.forEach(name=>window["HouseholdPlanning"+name]);`),['Budget @ computed property via name']);
  assert.deepEqual(hits(`const wait=response.headers.get(${t}("Retry-After"));`),['Retry-After @ header name']);
  assert.deepEqual(hits(`if(event.key===${t}("Enter"))go();switch(kind){case ${t}("aktiv"):break;}`),['Enter @ comparison','aktiv @ case label']);
  assert.deepEqual(hits(`const key=${t}("household-draft");localStorage.setItem(key,'1');node.closest(${t}(".row"));`),['household-draft @ setItem key via key','.row @ selector']);
  assert.deepEqual(hits(`toast(${t}("Gespeichert"));node.textContent=${t}("Name")+': '+value;const label=${t}("Budget");node.append(label);node.setAttribute('aria-label',${t}("Schließen"));response.headers.get('Retry-After');`),[],'Displayed copy and raw protocol values are not reported');
});
test('sibling rule reports raw display literals next to explicit messages without flagging technical values',()=>{
  const hits=source=>untranslatedSiblingsIn(source,'fixture.js').map(hit=>hit.source+' @ '+hit.position);
  const t='_householdText_fixture_js';
  assert.deepEqual(hits(`const unit=value=>({piece:${t}("Stk."),portion:${t}("Portionen"),tsp:'TL',tbsp:'EL'}[value]);`),['TL @ label map','EL @ label map']);
  assert.deepEqual(hits(`const state=reversed?${t}("zurückgenommen"):'wirksam';const kind=a?${t}("unvollständig"):b?${t}("geschätzt"):'gemessen';`),['wirksam @ message alternative','gemessen @ message alternative']);
  assert.deepEqual(hits(`changes.push(label+': '+(before||'leer')+' → '+(after||'leer'));line=${t}("Wert")+(value??'offen');`),['leer @ composed fallback','leer @ composed fallback','offen @ composed fallback']);
  assert.deepEqual(hits(`const units={kWh:'kWh',m3:'m³'};const css=open?'is-open':'';const via=adapter==='mqtt'?'MQTT':${t}("Home Assistant");const map={a:${t}("Eins"),b:${t}("Zwei")};const id=(row.id||'')+'-'+index;const sep=${t}("Summe")+' · '+(total||0);`),[],'Unit symbols, CSS tokens, excluded names and non-copy fallbacks are not reported');
});
test('generated browser catalog matches the reviewed source catalogs',()=>{execFileSync(process.execPath,['scripts/build-localization.cjs','--check'],{cwd:root});});
test('translation chooses language without transforming parameters or user strings',()=>{const de=runtime('de-AT').HouseholdI18n,en=runtime('en-GB').HouseholdI18n;assert.equal(de.t('Speichern'),'Speichern');assert.equal(en.t('Speichern'),'Save');assert.equal(en.t('%s','<img src=x onerror=alert(1)> Speichern'),'<img src=x onerror=alert(1)> Speichern');assert.equal(en.locale(),'en-GB');assert.equal(de.locale(),'de-AT');});
test('English exact currency and decimal formatting retains arbitrary integer precision',()=>{const en=runtime('en-GB').HouseholdI18n,de=runtime('de-AT').HouseholdI18n;assert.equal(en.moneyExact('900719925474099301'),'€9,007,199,254,740,993.01');assert.equal(de.moneyExact('900719925474099301'),'9.007.199.254.740.993,01\u00a0€');assert.equal(en.moneyExact('-101'),'-€1.01');assert.equal(en.moneyExact('0'),'€0.00');assert.equal(en.exactDecimal('123456789012345678.000001'),'123456789012345678.000001');assert.equal(de.exactDecimal('123456789012345678.000001'),'123456789012345678,000001');assert.throws(()=>en.moneyExact(9007199254740992),/Inexact/);});
test('localized civil dates retain their selected timezone and source day',()=>{const en=runtime('en-GB').HouseholdI18n;assert.equal(en.date('2026-10-25T12:00:00Z',{dateStyle:'medium',timeZone:'UTC'}),'25 Oct 2026');assert.equal(en.date('invalid'), 'Unknown');});
test('English fuel and finance value display does not change canonical command values',()=>{const context=runtime('en-GB');context.module={exports:{}};vm.runInContext(fs.readFileSync(path.join(root,'internal/web/static/fuel-module-values.js'),'utf8'),context);const fuel=context.module.exports;assert.equal(fuel.minorToMajor('900719925474099301'),'9007199254740993.01');assert.equal(fuel.exact('123456789012.000001'),'123456789012.000001');assert.equal(fuel.majorToMinor('12,34'),'1234');assert.equal(fuel.civil('2026-10-25'),'2026-10-25');vm.runInContext(fs.readFileSync(path.join(root,'internal/web/static/finance-values.js'),'utf8'),context);const finance=context.module.exports;assert.equal(finance.money('900719925474099301','EUR',2),'9,007,199,254,740,993.01 EUR');assert.equal(finance.majorToMinor('12,34',2),'1234');});
function actualFunction(context, file, start, end, name) {
  const source=fs.readFileSync(path.join(root,'internal/web/static',file),'utf8');
  const from=source.indexOf(start),through=source.indexOf(end,from);
  assert.ok(from>=0&&through>from,'Actual production helper boundaries');
  const helper=source.split('\n').find(line=>line.startsWith('const _householdText_'));
  return vm.runInContext(helper+'\n'+source.slice(from,through)+';'+name,context);
}
test('typed schedule explanation localizes weekdays/months without changing clock, zone or schedule',()=>{
  const view={explanation:'Unveränderte deutsche Servererklärung',normalized:{schedule:{kind:'weekly',anchor:'calendar',interval:2,weekdays:[1,7],months:[3,10],local_time:'08:30',timezone:'Europe/Vienna'}}};
  const original=JSON.stringify(view);
  const en=actualFunction(runtime('en-GB'),'chores-workspace.js',' function previewExplanation(','\n function ruleText(','previewExplanation');
  const de=actualFunction(runtime('de-AT'),'chores-workspace.js',' function previewExplanation(','\n function ruleText(','previewExplanation');
  assert.equal(en(view),'Every 2 weeks: Mon, Sun · Season: Mar, Oct · 08:30 · Europe/Vienna');
  assert.equal(de(view),view.explanation);assert.equal(JSON.stringify(view),original);
});
test('typed document rule explanation preserves the user pattern exactly',()=>{
  const reason=actualFunction(runtime('en-GB'),'documents-workspace.js',' function ruleReason(','\n function previewResult(','ruleReason');
  const user='Speichern: <script> & "Text enthält: "; %s';
  assert.equal(reason('Text enthält: '+user),'Text contains: '+user);
  assert.equal(reason(user),user);
});
test('typed Recipe import diagnostics preserve numbered positions and leave imported content outside translation',()=>{
  const message=actualFunction(runtime('en-GB'),'recipe-import-review.js',' function importMessage(','\n function losses(','importMessage');
  assert.equal(message('zutat 3: Menge ist ungültig'),'Ingredient 3: invalid quantity');
  assert.equal(message('schritt 2 ist ungültig'),'Step 2 is invalid');
  assert.equal(message('beschreibung: unzulässiger oder zu langer Text'),'Description: Disallowed or excessively long text');
  const raw='User recipe: <script> Speichern';assert.equal(message(raw),raw);
  const de=actualFunction(runtime('de-AT'),'recipe-import-review.js',' function importMessage(','\n function losses(','importMessage');
  assert.equal(de('beschreibung: unzulässiger oder zu langer Text'),'beschreibung: unzulässiger oder zu langer Text');
});
test('spoon units use the reviewed English abbreviations in every unit display',()=>{
  for(const [file,start,end] of [['recipe-import-review.js',' const unit=value=>','\n function expiry('],['recipe-insights.js',' const unit=value=>','\n const PRICE_REASO'],['recipe-offline.js',' const unit=value=>','\n const NUTRIENT_NA']]){
    for(const [lang,expected] of [['en-GB',['tsp','tbsp']],['de-AT',['TL','EL']]]){
      const context=runtime(lang);context.text=value=>String(value??'');
      const unit=actualFunction(context,file,start,end,'unit');
      assert.deepEqual([unit('tsp'),unit('tbsp')],expected,file+' '+lang);
    }
  }
  for(const [lang,expected] of [['en-GB',['tsp','tbsp']],['de-AT',['TL','EL']]]){
    const choice=actualFunction(runtime(lang),'app.js','  const choiceText=','\n  function localDate(','choiceText');
    assert.deepEqual([choice('tsp'),choice('tbsp')],expected,'app.js '+lang);
  }
});
test('generic date-time fields show and read household wall-clock time with the household fold and gap rule',()=>{
  const {civilValue,civilInstant}=actualFunction(runtime('de-AT'),'app.js','  const civilParts = ','\n  const localTime = ','({civilValue,civilInstant})');
  const vienna='Europe/Vienna';
  for(const [instant,wall] of [['2026-01-15T07:08:09Z','2026-01-15T08:08'],['2026-01-15T07:08:09+00:00','2026-01-15T08:08'],['2026-01-15T12:38:09.123456+05:30','2026-01-15T08:08'],['2026-01-14T23:00:00+00:00','2026-01-15T00:00'],['2026-07-01T10:00:00Z','2026-07-01T12:00']])assert.equal(civilValue(instant,vienna),wall,instant);
  assert.equal(civilValue('2026-01-15T07:08:09Z','America/New_York'),'2026-01-15T02:08');
  for(const invalid of ['','not a time','2026-01-15T07:08:09','2026-01-15 07:08:09+00:00'])assert.equal(civilValue(invalid,vienna),'',invalid);
  assert.throws(()=>civilValue('2026-01-15T07:08:09Z',''),error=>error?.name==='RangeError','A missing household zone never falls back to the device zone');
  for(const [wall,instant] of [['2026-01-15T08:08','2026-01-15T07:08:00.000Z'],['2026-01-15T00:00','2026-01-14T23:00:00.000Z'],['2026-07-01T12:00','2026-07-01T10:00:00.000Z'],['2026-10-25T02:30','2026-10-25T00:30:00.000Z'],['2026-03-29T02:30','2026-03-29T01:30:00.000Z']])assert.equal(civilInstant(wall,vienna),instant,wall);
  assert.equal(civilInstant('2026-01-15T02:08','America/New_York'),'2026-01-15T07:08:00.000Z');
  assert.equal(civilInstant('0050-06-01T12:00','UTC'),'0050-06-01T12:00:00.000Z','Two-digit years are not shifted into the 1900s');
  assert.equal(civilInstant('2026-01-15 08:08',vienna),'');
  for(const wall of ['2026-01-15T08:08','2026-10-25T01:59','2026-10-25T03:00'])assert.equal(civilValue(civilInstant(wall,vienna),vienna),wall,'round trip '+wall);
});
test('stored decimals and second counts read naturally in both languages without rounding',()=>{
 const en=runtime('en-GB').HouseholdI18n,de=runtime('de-AT').HouseholdI18n;
 assert.equal(typeof de.quantity,'function','Pages share one display helper for stored decimals');assert.equal(typeof de.duration,'function','Pages share one duration helper');
 for(const [stored,german,english] of [['1.000000','1','1'],['2.500000','2,5','2.5'],['455.250000','455,25','455.25'],['0.000001','0,000001','0.000001'],['12','12','12']]){assert.equal(de.quantity(stored),german);assert.equal(en.quantity(stored),english);}
 assert.equal(de.quantity('ohne Zahl'),'ohne Zahl');assert.equal(de.exactDecimal('1.000000'),'1,000000','Without trim the exact digits stay');
 for(const [seconds,german,english] of [[1987200,'23 Tage','23 days'],[2100,'35 Minuten','35 minutes'],[5400,'1 Stunde 30 Minuten','1 hour 30 minutes'],[90061,'1 Tag 1 Stunde','1 day 1 hour'],[45,'45 Sekunden','45 seconds']]){assert.equal(de.duration(seconds),german);assert.equal(en.duration(seconds),english);}
 assert.throws(()=>de.duration(-1),{name:'RangeError'});assert.throws(()=>de.duration(1.5),{name:'RangeError'});
});
test('checkout, cooking, pantry comparison and meter costs show stored values in the page language',()=>{
 const site=(lang,file,...markers)=>{const context=runtime(lang),lines=fs.readFileSync(path.join(root,'internal/web/static',file),'utf8').split('\n');
  const helper=lines.find(line=>line.startsWith('const _householdText_'));const picked=markers.map(marker=>{const index=lines.findIndex(line=>line.includes(marker));assert.ok(index>=0,file+' has '+marker);return index;});
  // A marker pair selects a block (start and end line); a single marker selects its line.
  const block=picked.length>1?lines.slice(picked[0],picked.at(-2)+1).concat(lines[picked.at(-1)]):[lines[picked[0]]];
  vm.runInContext([helper,...block].join('\n')+'\nthis.result='+markers.at(-1).match(/(\w+)\s*=?\s*(?:value|v|seconds)?=>|function (\w+)/).slice(1).find(Boolean)+';',context);return context.result;};
 const checkout=lang=>site(lang,'shopping-checkout.js','const amount=value=>'),cooking=lang=>site(lang,'cooking.js','function portions(value)');
 const pantry=lang=>site(lang,'ingredient-pantry.js','const HouseholdIngredientDisplay','})();','portions=v=>');
 const meters=lang=>site(lang,'meters-finance.js','const duration=seconds=>');
 assert.equal(checkout('de-AT')('1.000000'),'1');assert.equal(checkout('en-GB')('2.500000'),'2.5');assert.equal(checkout('de-AT')('2.500000'),'2,5');
 assert.equal(cooking('de-AT')('4.000000'),'4 Portionen');assert.equal(cooking('de-AT')('1.000000'),'1 Portion');assert.equal(cooking('en-GB')('1.000000'),'1 serving');assert.equal(cooking('en-GB')('2.500000'),'2.5 servings');
 assert.equal(pantry('de-AT')('2.000000'),'2 Portionen');assert.equal(pantry('de-AT')('1.000000'),'1 Portion');assert.equal(pantry('en-GB')('2.500000'),'2.5 servings');
 assert.equal(meters('de-AT')(1987200),'23 Tage');assert.equal(meters('en-GB')('5400'),'1 hour 30 minutes');
 const en=runtime('en-GB').HouseholdI18n;assert.equal(en.t('Für %s fehlt ein gültiger Tarif. Diese Zeit wird nicht als kostenlos gerechnet.','23 days'),'No valid tariff covers 23 days. This time is not treated as free of charge.');
});
test('English money, decimals and civil dates follow the page language while German output stays unchanged',()=>{
 const pick=(lang,file,marker,name,extra='')=>{const context=runtime(lang),lines=fs.readFileSync(path.join(root,'internal/web/static',file),'utf8').split('\n');
  const line=lines.find(line=>line.includes(marker));assert.ok(line,file+' has '+marker);vm.runInContext([lines.find(line=>line.startsWith('const _householdText_'))||'',extra,line].join('\n')+'\nthis.result='+name+';',context);return context.result;};
 const group=new Intl.NumberFormat('de-AT').format(1234);
 for(const [lang,thousand,five,negative,day,half,quarter] of [['de-AT',group+',56 €','0,05 €','−0,05 €','24.12.2026','1,5','1,25'],['en-GB','€1,234.56','€0.05','-€0.05','24 Dec 2026','1.5','1.25']]){
  const shop=pick(lang,'shopping.js','const money = raw =>','money');assert.equal(shop('123456'),thousand);assert.equal(shop('5'),five);
  const meters=pick(lang,'meters-workspace.js','const money=minor=>','money');assert.equal(meters('123456'),thousand);assert.equal(meters('-5'),negative);
  const expense=pick(lang,'expense-editor.js','const money = minor =>','money',"const values={minorText:value=>value==='1234'?'12,34':null};");assert.equal(expense('1234'),lang==='en-GB'?'€12.34':'12,34 €');
  assert.equal(pick(lang,'pantry.js','const date=value=>','date')('2026-12-24'),day);assert.equal(pick(lang,'pantry-priority.js','date=v=>','date')('2026-12-24T10:00:00Z'),day);
  const previous=globalThis.HouseholdI18n;globalThis.HouseholdI18n=runtime(lang).HouseholdI18n;
  try{
   const checkout=require('../internal/web/static/shopping-checkout.js'),planning=require('../internal/web/static/planning-extensions.js'),barcode=require('../internal/web/static/shopping-barcode.js'),repurchase=require('../internal/web/static/shopping-repurchase.js');
   assert.equal(checkout.money('123456'),thousand);assert.equal(checkout.money('-5'),negative);assert.equal(checkout.money(null),lang==='en-GB'?'unknown':'unbekannt');
   assert.equal(planning.money('123456'),lang==='en-GB'?'€1,234.56':'1234,56 €');
   assert.equal(barcode.formatQuantity('1.500000'),half);assert.equal(barcode.formatQuantity('2.000000'),'2');assert.equal(repurchase.formatQuantity('1.250000'),quarter);
  }finally{if(previous===undefined)delete globalThis.HouseholdI18n;else globalThis.HouseholdI18n=previous;}
 }
 // Generic record and finance input values use the page-language separator instead of a fixed comma.
 for(const file of ['app.js','finance-workspace.js'])assert.doesNotMatch(fs.readFileSync(path.join(root,'internal/web/static',file),'utf8'),/replace\('\.',','\)|toString\(\)\+','\+/,file+' fixes the decimal comma');
});
// German copy keeps a space between a word and a number. Technical tokens are exceptions: each is removed before the
// scan, so a token excuses only itself and never the rest of its message.
const technical=/UTF-8|SHA-?256|ISO|E\.164|IPv[46]|CSV|PDF|JPEG|PNG|HTTP|%[sdv]|\b[A-Z]{2,}[0-9]+/g;
// A clock time stays a number, so a missing space before or after it still shows.
const gluesNumber=source=>/[A-Za-zÄÖÜäöüß]{3,}[0-9]|[0-9][A-ZÄÖÜa-zäöüß]{3,}/.test(source.replace(/[0-9]{2}:[0-9]{2}/g,'0').replace(technical,' '));
test('a technical token excuses only itself from the spacing check',()=>{
 assert.equal(gluesNumber('CSV-Datei größer als 1 MiB'),false);assert.equal(gluesNumber('CSV-Datei größer als1 MiB'),true);
 assert.equal(gluesNumber('Datei größer als1 MiB'),true);assert.equal(gluesNumber('Zeitzone UTC um 09:00 Uhr'),false);
 assert.equal(gluesNumber('Beginn09:00 Uhr'),true);assert.equal(gluesNumber('Beginn 09:00Uhr'),true);assert.equal(gluesNumber('Beginn 09:00 Uhr'),false);
});
test('German page and script copy keeps a space between words and numbers',()=>{
 const {used}=audit(),glued=[];
 for(const [file,values] of Object.entries(used))for(const source of values)if(gluesNumber(source))glued.push(file+': '+source);
 assert.deepEqual(glued,[]);
});
test('German catalog sources, those of Go messages included, keep a space between words and numbers',()=>{
 const folder=path.join(root,'internal/i18n'),glued=[];
 for(const name of fs.readdirSync(folder).filter(name=>name.endsWith('.json')))for(const source of Object.keys(JSON.parse(fs.readFileSync(path.join(folder,name),'utf8'))))if(gluesNumber(source))glued.push(name+': '+source);
 assert.deepEqual(glued,[]);
});
test('German copy names the shopping module in German and reference labels do not repeat the search verb',()=>{
 const {used}=audit(),mixed=[];
 // The German module is "Einkaufen"; "Shopping" and "Tabellenpage" are English words in German copy.
 for(const [file,values] of Object.entries(used))for(const source of values)if(/Shopping|Tabellenpage/.test(source))mixed.push(file+': '+source);
 assert.deepEqual(mixed,[]);
 // The reference picker labels its search field "<label> durchsuchen", so a label ending in "suchen" reads twice.
 const dir=path.join(root,'internal/web/templates'),doubled=[];
 for(const file of fs.readdirSync(dir).filter(name=>name.endsWith('.html')))for(const match of fs.readFileSync(path.join(dir,file),'utf8').matchAll(/\{\{t "([^"]*suchen)"\}\}<select[^>]*data-reference/g))doubled.push(file+': '+match[1]);
 assert.deepEqual(doubled,[]);
});
test('step timers, cooking history and booking views show durations, servings and civil dates naturally',()=>{
 const shipped=file=>fs.readFileSync(path.join(root,'internal/web/static',file),'utf8');
 const pick=(lang,file,prefix,name,withI18n=true)=>{const lines=shipped(file).split('\n'),line=lines.find(text=>text.trimStart().startsWith(prefix));assert.ok(line,file+' defines '+name);
  const context=withI18n?runtime(lang):vm.createContext({document:{documentElement:{lang}},Intl,Date,console});vm.runInContext([lines.find(text=>text.startsWith('const _householdText_'))||'',line].join('\n')+'\nthis.result='+name+';',context);return context.result;};
 for(const file of ['cooking.js','recipe-workspace.js','recipe-import-review.js','recipe-offline.js']){
  const de=pick('de-AT',file,'const timerText=','timerText'),en=pick('en-GB',file,'const timerText=','timerText'),bare=pick('de-AT',file,'const timerText=','timerText',false);
  assert.equal(de(2100),'35 Minuten');assert.equal(de('90'),'1 Minute 30 Sekunden');assert.equal(en(2100),'35 minutes');assert.equal(en('90'),'1 minute 30 seconds');
  assert.equal(de(3601),'1 Stunde 1 Sekunde',file+' shows a stored timer exactly');
  assert.equal(de('12.5'),'12.5 Sekunden','A value that is not whole seconds stays visible as stored');assert.equal(bare(90),'90 Sekunden','Without the shared formatter the seconds stay readable');
  assert.doesNotMatch(shipped(file),/timer_seconds(?:\|\|0)?\)?\+_householdText_[a-z_]+_js\(" (?:Sekunden|s)"\)/,file+' no longer appends raw seconds');
 }
 for(const [file,prefix,name] of [['cooking.js','const civilDay=','civilDay'],['expense-editor.js','const day = ','day']]){
  assert.equal(pick('de-AT',file,prefix,name)('2026-12-22'),'22.12.2026');assert.equal(pick('en-GB',file,prefix,name)('2026-12-22'),'22 Dec 2026');assert.equal(pick('en-GB',file,prefix,name)('später'),'später');
 }
 const cooking=shipped('cooking.js'),expense=shipped('expense-editor.js');
 assert.match(cooking,/\$\('#cooking-record-meta'\)\.textContent=civilDay\(record\.cooked_on\)\+' · '\+portions\(record\.actual_servings\)/);
 assert.match(cooking,/paragraph\(civilDay\(record\.cooked_on\)\+' · '\+portions\(record\.actual_servings\)/);
 assert.match(cooking,/Zutatenmengen für das Originalrezept mit "\)\+portions\(bundle\.recipe\.base_servings\)/);
 assert.match(cooking,/confirm\(_householdText_cooking_js\("Zubereitung verbindlich abschließen\?"\),[^\n]*\[_householdText_cooking_js\("Tatsächliche Portionen"\),portions\(values\.actual_servings\)\],\[_householdText_cooking_js\("Zubereitet am"\),civilDay\(values\.cooked_on\)\]/,'The finish review slip shows servings and the civil date naturally');
 assert.match(expense,/"Datum"\),day\(h\.occurred_on\)\]/);assert.match(expense,/\$\{day\(state\.review\.header\.occurred_on\)\}/);
});
test('record dates keep their civil day and show instants in the household zone (G116.17)',()=>{
 const line=fs.readFileSync(path.join(root,'internal/web/static/app.js'),'utf8').split('\n').find(text=>text.trimStart().startsWith('function localDate('));
 assert.ok(line,'app.js defines localDate');
 const format=zone=>{const context=vm.createContext({document:{documentElement:{dataset:zone?{timezone:zone}:{}}},Intl,Date,String,isNaN});vm.runInContext(line+'\nthis.result=localDate;',context);return context.result;};
 assert.equal(format('America/New_York')('2026-12-24'),'24.12.2026','A civil date is never shifted by the zone');
 assert.equal(format('America/New_York')('2026-12-24T03:30:00Z',true),'23.12.2026, 22:30');
 assert.equal(format('Asia/Tokyo')('2026-12-24T20:30:00Z',true),'25.12.2026, 05:30');
 assert.equal(format('')('2026-12-24T03:30:00Z',true),'24.12.2026, 04:30','Without a household zone the former default applies');
 assert.equal(format('Not/AZone')('2026-12-24T03:30:00Z',true),'24.12.2026, 04:30','An unknown zone falls back instead of throwing');
});
test('consumption marks expired batches by their priority date',()=>{
 const lines=fs.readFileSync(path.join(root,'internal/web/static/cooking-stock.js'),'utf8').split('\n'),line=lines.find(text=>text.trimStart().startsWith('const lotWarning='));
 assert.ok(line,'cooking-stock.js defines lotWarning');
 for(const [lang,useBy,other] of [['de-AT','Verbrauchsdatum überschritten','Abgelaufen'],['en-GB','Use-by date exceeded','Expired']]){
  const context=runtime(lang);vm.runInContext([lines.find(text=>text.startsWith('const _householdText_'))||'',line].join('\n')+'\nthis.result=lotWarning;',context);const warning=context.result;
  assert.equal(warning({priority_date:'2026-12-01',priority_kind:'use_by'},'2026-12-24'),useBy);
  assert.equal(warning({priority_date:'2026-12-23',priority_kind:'best_before'},'2026-12-24'),other);
  assert.equal(warning({priority_date:'2026-12-24',priority_kind:'use_by'},'2026-12-24'),'','A batch due today is not expired yet');
  assert.equal(warning({priority_date:'2027-01-02',priority_kind:'best_before'},'2026-12-24'),'');
  assert.equal(warning({priority_date:'',priority_kind:'unknown'},'2026-12-24'),'');
  assert.equal(warning({priority_date:'2026-12-01',priority_kind:'use_by'},''),'','Without the household day nothing is claimed');
 }
});
test('checkout change review names planned quantities without six-decimal tails',()=>{
 const lines=fs.readFileSync(path.join(root,'internal/web/static/shopping-checkout.js'),'utf8').split('\n'),line=lines.find(text=>text.trimStart().startsWith('const fields=[[_householdText_shopping_checkout_js("Artikel")'));
 assert.ok(line,'The change review defines its compared fields');
 for(const [lang,shown] of [['de-AT','2,5 Stück'],['en-GB','2.5 pieces']]){
  const context=runtime(lang);vm.runInContext([lines.find(text=>text.startsWith('const _householdText_')),lines.find(text=>text.trimStart().startsWith('const amount=')),"const unit=code=>code==='piece'?_householdText_shopping_checkout_js('Stück'):code,product=()=>'',availability=()=>'',money=minor=>'<'+minor+'>',price=()=>'';",line,'this.fields=fields;'].join('\n'),context);
  const planned=context.fields.find(([label])=>label===context.HouseholdI18n.t('Geplante Menge'))[1];
  assert.equal(planned({quantity:'2.500000',unit_code:'piece'}),shown);for(const unit_code of [null,'','piece'])assert.equal(planned({quantity:null,unit_code}),context.HouseholdI18n.t('ohne Menge'),'An item without an amount names no unit');
  // The price source line names its civil date and quantity in the page language.
  const priceLine=lines.find(text=>text.trimStart().startsWith('const price=item=>'));assert.ok(priceLine,'The change review defines its price source text');
  vm.runInContext([lines.find(text=>text.trimStart().startsWith('const civilDay=')),priceLine.replace('const price=','this.priceText=')].join('\n'),context);
  assert.equal(context.priceText({price_observation:{observed_on:'2026-01-01',price_minor:'300',quantity:'1.000000',unit_code:'piece'}}),(lang==='de-AT'?'01.01.2026':'1 Jan 2026')+' · <300> / 1 '+context.HouseholdI18n.t('Stück'));
 }
});
test('checkout lines, pack sizes, purchase dates and base amounts read in the page language',()=>{
 const lines=fs.readFileSync(path.join(root,'internal/web/static/shopping-checkout.js'),'utf8').split('\n');
 const find=prefix=>{const line=lines.find(text=>text.trimStart().startsWith(prefix));assert.ok(line,'shopping-checkout.js has '+prefix);return line;};
 const from=lines.findIndex(text=>text.startsWith('  function renderLine(')),to=lines.findIndex(text=>text.startsWith('  function summaryData('));assert.ok(from>0&&to>from,'The checkout summary renders its lines');
 for(const lang of ['de-AT','en-GB']){
  const context=runtime(lang),t=context.HouseholdI18n.t,de=lang==='de-AT';
  vm.runInContext([lines.find(text=>text.startsWith('const _householdText_')),find('const amount='),find('const civilDay='),
   "const unit=code=>code==='piece'?_householdText_shopping_checkout_js('Stück'):code,money=minor=>'<'+minor+'>';",
   "const node=(tag,text)=>({tag,textContent:text??'',children:[],append(...nodes){this.children.push(...nodes);}});",
   ...lines.slice(from,to),'this.renderLine=renderLine;',find('const product=item=>').replace('const product=','this.productText=')].join('\n'),context);
  const target={children:[],append(node){this.children.push(node);}};
  context.renderLine(target,{name:'Hafermilch',decision:'store',quantity:'2.000000',unit:'l',actual_minor:'398',stock:{quantity:'2.000000',unit:'l',product_name:'Hafermilch',location_name:'Kühlschrank',best_before:'2026-12-24',use_by:'2027-01-05'}},{name:'Hafermilch',quantity:'2.500000',unit_code:'piece',estimate_minor:'450'},false);
  const texts=target.children[0].children.map(child=>child.textContent);
  assert.ok(texts.includes(t('Plan: ')+(de?'2,5 ':'2.5 ')+t('Stück')+' · <450>'),texts.join(' | '));
  assert.ok(texts.includes(t('Mindesthaltbar bis: ')+(de?'24.12.2026':'24 Dec 2026')),texts.join(' | '));
  assert.ok(texts.includes(t('Zu verbrauchen bis: ')+(de?'05.01.2027':'5 Jan 2027')),texts.join(' | '));
  assert.equal(context.productText({product:{name:'Hafermilch',brand:'Oatly',pack_quantity:'0.500000',pack_unit:'l'}}),'Hafermilch · Oatly · '+(de?'0,5':'0.5')+' · l');
  assert.equal(context.productText({product:{name:'Brot',brand:'',pack_quantity:null,pack_unit:''}}),'Brot');
  // The completed purchase names its civil date, and the reviewed base amount shows without its stored zeros.
  vm.runInContext("{const result={snapshot:{received_on:'2026-12-24'}},document={createDocumentFragment:()=>({append:(...nodes)=>{globalThis.completedNote=nodes[0].textContent;}})};"+find('const data=result.snapshot,')+'}',context);
  assert.ok(context.completedNote.startsWith(t('Eingekauft am ')+(de?'24.12.2026':'24 Dec 2026')),context.completedNote);
  vm.runInContext("{const saved={base:'1234.567000',product:{unit_code:'g'}},box={},$=()=>box;"+find("$('#checkout-base').textContent=")+'globalThis.baseNote=box.textContent;}',context);
  assert.equal(context.baseNote,t('Geprüfte Basismenge: ')+(de?'1234,567':'1234.567')+' g.');
 }
});
test('recipe sources, summaries and reading views show stored amounts and servings in the page language',async()=>{
 const lines=file=>fs.readFileSync(path.join(root,'internal/web/static',file),'utf8').split('\n');
 const element=tag=>({tag,textContent:'',className:'',hidden:true,children:[],append(...nodes){this.children.push(...nodes);},replaceChildren(...nodes){this.children=nodes;}});
 const texts=node=>node.children.map(child=>child.textContent);
 const recipe=servings=>({recipe:{base_servings:servings,summary:'Klassiker'},ingredients:[{section_name:'Teig',quantity:'2.500000',unit_code:'piece',name:'Eier'},{quantity:null,unit_code:'g',name:'Salz'}],steps:[{instruction:'Rühren',timer_seconds:null}],tags:[]});
 const shown={};
 for(const lang of ['de-AT','en-GB']){
  const readouts=shown[lang]={};
  {
   const context=runtime(lang),source=lines('cooking.js'),pick=prefix=>{const line=source.find(text=>text.trimStart().startsWith(prefix));assert.ok(line,'cooking.js has '+prefix);return line;};
   const nodes={},sessions=[{id:'s1',title:'Suppe',servings:'1.000000',current_step:0,steps:3},{id:'s2',title:'Eintopf',servings:'2.500000',current_step:1,steps:4}];
   Object.assign(context,{$:selector=>nodes[selector]??=element(selector),api:async()=>sessions,loadHistory:async()=>{},status(){}});
   Object.assign(context.document,{createElement:element,createDocumentFragment:()=>element('fragment')});
   vm.runInContext([source.find(text=>text.startsWith('const _householdText_')),pick('function portions('),pick('function paragraph('),pick('function link('),pick('function sourceContent('),pick('async function overview('),'this.sourceContent=sourceContent;this.overview=overview;'].join('\n'),context);
   readouts.cookingSource=texts(context.sourceContent(recipe('1.000000')).children.find(node=>node.tag==='ul'));
   await context.overview();
   readouts.cookingSessions=nodes['#cooking-sessions'].children.map(row=>row.children[0].children[0].textContent);
  }
  {
   const context=runtime(lang),source=lines('recipe-workspace.js');
   const from=source.findIndex(text=>text.trimStart().startsWith('const timerText=')),to=source.findIndex(text=>text.trimStart().startsWith('const fields=(record,names)=>'));
   const start=source.findIndex(text=>text.startsWith(' function renderReading(')),end=source.findIndex(text=>text.startsWith(' function summary('));
   assert.ok(from>0&&to>from&&start>to&&end>start,'recipe-workspace.js defines its display helpers, reading view and summary');
   const nodes={};context.$=selector=>nodes[selector]??=element(selector);context.document.createElement=element;
   vm.runInContext([source.find(text=>text.startsWith('const _householdText_')),...source.slice(from,to+1),...source.slice(start,end+1),'this.summary=summary;this.renderReading=renderReading;'].join('\n'),context);
   const summary=context.summary(recipe('1.000000'));
   readouts.versionSummary=[summary.children[0].textContent,...texts(summary.children[2])];
   readouts.readingServings=[];
   for(const servings of ['1.000000','4.500000']){context.renderReading(recipe(servings));readouts.readingServings.push(...texts(context.$('.recipe-facts')));}
   readouts.readingIngredients=texts(context.$('#recipe-read-ingredients'));
  }
 }
 // One serving reads in the singular; the reading view keeps the label style of the server-rendered facts ("4.5 Servings").
 assert.deepEqual(shown,{
  'de-AT':{cookingSource:['Teig · 2,5 · Stück · Eier','Menge offen · g · Salz'],cookingSessions:['1 Portion · Schritt 1 von 3','2,5 Portionen · Schritt 2 von 4'],
   versionSummary:['1 Portion · Klassiker','Teig · 2,5 · Stück · Eier','g · Salz'],readingServings:['1 Portion','4,5 Portionen'],readingIngredients:['2,5 Stück Eier · Teig','g Salz']},
  'en-GB':{cookingSource:['Teig · 2.5 · pieces · Eier','Quantity pending · g · Salz'],cookingSessions:['1 serving · step 1 of 3','2.5 servings · step 2 of 4'],
   versionSummary:['1 serving · Klassiker','Teig · 2.5 · pieces · Eier','g · Salz'],readingServings:['1 Serving','4.5 Servings'],readingIngredients:['2.5 pieces Eier · Teig','g Salz']},
 });
});
test('exact durations name every unit, so meters readouts and the step timer button hide no remainder',()=>{
 for(const [lang,expected] of [['de-AT',['2 Tage 59 Minuten 59 Sekunden','30 Tage 59 Minuten','1 Tag 1 Stunde 1 Minute 1 Sekunde','0 Sekunden']],['en-GB',['2 days 59 minutes 59 seconds','30 days 59 minutes','1 day 1 hour 1 minute 1 second','0 seconds']]]){
  const i18n=runtime(lang).HouseholdI18n;
  assert.deepEqual([176399,2595540,90061,0].map(value=>i18n.duration(value,{exact:true})),expected);
  assert.equal(i18n.duration(176399),lang==='de-AT'?'2 Tage':'2 days','Without the exact option the two largest units remain');
 }
 const meters=fs.readFileSync(path.join(root,'internal/web/static/meters-finance.js'),'utf8').split('\n');
 const from=meters.findIndex(text=>text.trimStart().startsWith('function coverage(data)')),to=meters.findIndex((text,index)=>index>from&&text.trim()==='}');
 assert.ok(from>0&&to>from,'meters-finance.js renders its period snapshot');
 for(const lang of ['de-AT','en-GB']){
  const de=lang==='de-AT',context=runtime(lang),t=context.HouseholdI18n.t;
  const node=(tag,text)=>({tag,text,children:[],append(...nodes){this.children.push(...nodes);}}),content=node('main');
  Object.assign(context,{node,content,M:{facts:pairs=>({facts:pairs}),date:value=>'<'+value+'>',decimal:String,money:value=>'<'+value+'>'}});
  vm.runInContext([meters.find(text=>text.startsWith('const _householdText_')),meters.find(text=>text.trimStart().startsWith('const duration=seconds=>')),...meters.slice(from,to+1),'this.snapshot=snapshot;'].join('\n'),context);
  context.snapshot('Abrechnung',{from:'2026-12-01',through:'2027-01-01',period_seconds:2678400,coverage_seconds:2678399,estimated_seconds:176399,total_quantity:'10',unit_code:'kWh',daily_average:null,cost_complete:false,known_cost_minor:'100',payments_minor:'0',missing_tariff_seconds:2595540,missing_quantity_seconds:61,anomalies:[]});
  const box=content.children[0],facts=new Map(box.children.find(child=>child.facts).facts);
  assert.deepEqual([t('Zeitraum'),t('Abgedeckter Zeitraum'),t('Davon geschätzt oder verteilt')].map(label=>facts.get(label)),de
   ?['<2026-12-01> bis <2027-01-01> · Ende ausschließlich · 31 Tage','99,9% · 30 Tage 23 Stunden 59 Minuten 59 Sekunden','2 Tage 59 Minuten 59 Sekunden']
   :['<2026-12-01>'+t(' bis ')+'<2027-01-01>'+t(' · Ende ausschließlich')+' · 31 days','99.9% · 30 days 23 hours 59 minutes 59 seconds','2 days 59 minutes 59 seconds']);
  assert.deepEqual(box.children.filter(child=>child.tag==='p').map(child=>child.text),[
   t('Für %s fehlt ein gültiger Tarif. Diese Zeit wird nicht als kostenlos gerechnet.',de?'30 Tage 59 Minuten':'30 days 59 minutes'),
   t('Für %s ist keine ausreichende Verbrauchsabdeckung vorhanden.',de?'1 Minute 1 Sekunde':'1 minute 1 second')]);
 }
 // The step timer button starts exactly the stored duration, so its label names every unit too.
 const cooking=fs.readFileSync(path.join(root,'internal/web/static/cooking.js'),'utf8').split('\n');
 for(const [lang,shown] of [['de-AT','1 Stunde 30 Minuten 30 Sekunden'],['en-GB','1 hour 30 minutes 30 seconds']]){
  const context=runtime(lang);vm.runInContext([cooking.find(text=>text.startsWith('const _householdText_')),cooking.find(text=>text.trimStart().startsWith('const timerText=')),'this.timerText=timerText;'].join('\n'),context);
  assert.equal(context.timerText(5430),shown);
 }
 assert.match(cooking.join('\n'),/\$\('#cooking-step-timer'\)\.textContent=[^;]*_householdText_cooking_js\("Schritttimer starten · "\)\+timerText\(step\.timer_seconds\|\|0\);/,'The step timer button names its duration through timerText');
});
