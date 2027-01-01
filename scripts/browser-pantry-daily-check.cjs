'use strict';
const fs=require('node:fs/promises'),path=require('node:path'),{chromium}=require('playwright'),AxeBuilder=require('@axe-core/playwright').default;
const base=process.env.HOUSEHOLD_BROWSER_URL||'http://localhost:8101',origin=new URL(base);
if(!['localhost','127.0.0.1'].includes(origin.hostname)||origin.port!=='8101'||origin.pathname!=='/')throw Error('Requires isolated Household review server8101');
const workspace=path.resolve(__dirname,'..'),output=path.resolve(workspace,process.env.HOUSEHOLD_PANTRY_DAILY_BROWSER_OUTPUT||'outputs/pantry-daily-review');
if(!output.startsWith(path.join(workspace,'outputs')+path.sep))throw Error('Pantry daily browser evidence must remain inside workspace outputs');
const report={checks:[],screenshots:[],accessibility:[],errors:[],externalRequests:[]};
const must=(value,name)=>{if(!value)throw Error(name);report.checks.push(name);};
(async()=>{
 await fs.mkdir(output,{recursive:true});const browser=await chromium.launch({headless:true,executablePath:process.env.CHROME_PATH||(process.platform==='win32'?'C:/Program Files/Google/Chrome/Application/chrome.exe':undefined)});
 try{
  const context=await browser.newContext({viewport:{width:1440,height:1000},serviceWorkers:'block'});await context.route('**/*',route=>{if(new URL(route.request().url()).origin!==origin.origin){report.externalRequests.push(route.request().url());return route.abort();}return route.continue();});const page=await context.newPage();page.setDefaultTimeout(20000);page.on('pageerror',e=>report.errors.push(String(e)));
  async function login(password){await page.goto(base+'/login');await page.locator('[name=username]').fill('bootstrap');await page.locator('[name=password]').fill(password);await Promise.all([page.waitForURL(u=>u.pathname!=='/login'),page.locator('form[action="/login"] button.primary').click()]);}
  await login(process.env.HOUSEHOLD_BROWSER_PASSWORD||'Browser review only 1234');if(new URL(page.url()).pathname==='/change-password'){await page.locator('[name=current]').fill(process.env.HOUSEHOLD_BROWSER_PASSWORD||'Browser review only 1234');await page.locator('[name=next]').fill('Browser review only 1234');await Promise.all([page.waitForURL('**/login'),page.locator('form[action="/change-password"] button').click()]);await login('Browser review only 1234');}
  if(await page.locator('html').getAttribute('data-locale')!=='de'){await page.locator('.language-control button[value=de]').click();await page.waitForFunction(()=>document.documentElement.dataset.locale==='de');}
  must(await page.locator('html').getAttribute('data-locale')==='de','German acceptance copy is explicitly selected after authentication');
  await require('./browser-locale-helper.cjs').setBrowserLocale(page);
  const fixture=await page.evaluate(async()=>{
   const boot=await fetch('/api/v1/core/bootstrap').then(r=>r.json()),csrf=document.querySelector('meta[name="csrf-token"]').content,generation=boot.states.pantry.generation,suffix=String(Date.now());
   if(boot.states.pantry.state!=='enabled')throw Error('The isolated Pantry module must be enabled before this acceptance suite');
   const create=async(entity,data)=>{const r=await fetch('/api/v1/m/pantry/'+entity,{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf,'Idempotency-Key':crypto.randomUUID()},body:JSON.stringify({generation,data})});if(!r.ok)throw Error(await r.text());return r.json();};
   const product=await create('products',{name:'Vorratsalltag '+suffix+' · Bio-Vollkornreis mit sorgfältig dokumentierter Herkunft aus dem regionalen Abholmarkt',unit_code:'kg'}),location=await create('locations',{name:'Speisekammer · oberes Fach '+suffix});
   const pack=await create('packs',{product_id:product.id,label:'Vorratsbeutel',quantity:'500',unit_code:'g'});const barcode='00073'+suffix;await create('barcodes',{product_id:product.id,pack_id:pack.id,code:barcode});await create('barcodes',{product_id:product.id,code:'00074'+suffix});
   const lot=await create('lots',{product_id:product.id,location_id:location.id,received_on:'2026-10-22',best_before_on:'2026-12-20',use_by_on:'2026-11-01',opened_on:'2026-10-25',after_open_days:3,after_open_source:'manufacturer',after_open_note:'Aufdruck: innerhalb von drei Tagen verwenden',notes:'Angebrochener Beutel'});await create('stock_movements',{lot_id:lot.id,quantity_delta:'3',reason:'receive'});
   const first=await create('lots',{product_id:product.id,location_id:location.id,received_on:'2026-10-20',best_before_on:'2026-10-27',notes:'Früher datierte Charge'});await create('stock_movements',{lot_id:first.id,quantity_delta:'1',reason:'receive'});
   const unknown=await create('lots',{product_id:product.id,location_id:location.id,received_on:'2026-10-21',notes:'Ohne Datumsangabe'});await create('stock_movements',{lot_id:unknown.id,quantity_delta:'0.000001',reason:'receive'});return{product:product.id,lot:lot.id,first:first.id,unknown:unknown.id,pack:pack.id,barcode,generation,suffix};
  });
  async function capture(name,selector){await page.evaluate(async selector=>{if(selector)document.querySelector(selector).scrollIntoView({block:'start'});else scrollTo(0,0);await new Promise(requestAnimationFrame);},selector);const file=path.join(output,name+'.png');await page.screenshot({path:file,fullPage:name.endsWith('desktop'),animations:'disabled'});report.screenshots.push(file);const result=await new AxeBuilder({page}).withTags(['wcag2a','wcag2aa','wcag21aa']).analyze();report.accessibility.push({name,violations:result.violations});must(!result.violations.length,'Accessibility '+name);}
  async function generic(entity,id,method,data){return page.evaluate(async({entity,id,method,data,generation})=>{const r=await fetch('/api/v1/m/pantry/'+entity+(id?'/'+id:''),{method,headers:{'Content-Type':'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content,'Idempotency-Key':crypto.randomUUID()},body:JSON.stringify({generation,data:Object.fromEntries(Object.entries(data).filter(([key])=>key!=='version')),version:data.version||0})});if(!r.ok)throw Error(await r.text());return r.json();},{entity,id,method,data,generation:fixture.generation});}
  async function lotState(){return page.evaluate(async lid=>(await fetch('/api/v1/pantry/lots/'+lid+'/consume')).json(),fixture.lot);}
  async function ready(){await page.waitForFunction(()=>{const n=document.querySelector('#consume-fields');return n&&!n.disabled;});}
  const priority=base+'/m/pantry/priority?product='+fixture.product,consume=base+'/m/pantry/consume/'+fixture.lot;
  await page.goto(priority);await page.locator('[data-lot="'+fixture.unknown+'"]').waitFor();await page.locator('[name=product][data-reference-state=ready]').waitFor();
  must(await page.locator('[data-lot]').count()===3,'Product filter loads only its positive-stock lots');must(await page.locator('[data-lot]').first().getAttribute('data-lot')===fixture.first,'Earlier best-before lot is offered before opening hint and unknown date');must(await page.locator('[data-lot]').last().getAttribute('data-lot')===fixture.unknown,'Unknown dates remain visibly last');must(await page.locator('[name=product]').inputValue()===fixture.product,'Linked product filter retains its named reference after asynchronous loading');must((await page.locator('[data-lot="'+fixture.lot+'"] .pantry-priority-date').innerText()).includes('Hinweis nach Öffnung: 28.10.2026'),'Opening priority remains a named sourced hint');
  await page.locator('#priority-barcode [name=code]').fill(fixture.barcode);await page.locator('#priority-barcode button').click();await page.locator('#priority-barcode-result a').waitFor();must((await page.locator('#priority-barcode-status').innerText()).includes('Vorratsbeutel')&&await page.locator('#priority-barcode [name=code]').inputValue()===fixture.barcode,'Local barcode lookup preserves leading zeros and names its configured pack');
  await page.locator('#priority-barcode [name=code]').fill('missing'+fixture.suffix);await page.locator('#priority-barcode button').click();await page.locator('#priority-barcode-status').getByText(/Keine verwendbare/).waitFor();must(await page.locator('#priority-barcode [name=code]').inputValue()==='missing'+fixture.suffix,'Unknown barcode remains available for correction');
  await page.goto(consume);await ready();must((await page.locator('#consume-opening').innerText()).includes('Herstellerangabe: 3 Tage')&&(await page.locator('#consume-opening').innerText()).includes('28.10.2026'),'Lot exposes source and exact calendar opening date separately from use-by');
  await page.locator('[name=quantity]').fill('4');await page.locator('#consume-form button').click();await page.locator('#consume-error:not([hidden])').waitFor();must(await page.locator('[name=quantity]').inputValue()==='4'&&await page.locator('#consume-review').isHidden(),'Over-consumption is rejected before write while retaining input');
  await page.locator('#consume-form [name=mode]').selectOption('pack');await page.locator('[name=pack]').selectOption(fixture.pack);await page.locator('[name=quantity]').fill('2');await page.locator('#consume-form button').click();await page.locator('#consume-review:not([hidden])').waitFor();must((await page.locator('#consume-review-description').innerText()).includes('1 kg')&&(await page.locator('#consume-review-description').innerText()).includes('3 → 2 kg'),'Pack review displays exact converted quantity and before/after stock');must(await page.locator('#consume-review-title').evaluate(n=>n===document.activeElement),'Review receives keyboard focus');
  await page.evaluate(()=>window.HouseholdTheme.apply('light',{persist:false}));await capture('consume-review-desktop');
  const endpoint=base+'/api/v1/pantry/lots/'+fixture.lot+'/consume';let firstKey,firstBody,firstID;
  await page.route(endpoint,async route=>{if(route.request().method()!=='POST')return route.continue();firstKey=route.request().headers()['idempotency-key'];firstBody=route.request().postData();const actual=await route.fetch();if(!actual.ok())throw Error(await actual.text());firstID=(await actual.json()).id;await route.fulfill({status:503,contentType:'application/json',body:JSON.stringify({error:'Antwort nach gespeichertem Verbrauch verloren'})});});
  await page.locator('#consume-book').click();await page.locator('#consume-retry:not([hidden])').waitFor();await page.waitForFunction(()=>!document.querySelector('#consume-retry').disabled);must(await page.locator('#consume-fields').evaluate(n=>n.disabled)&&await page.locator('[name=quantity]').inputValue()==='2','Lost committed response freezes writes and retains pack draft');must((await lotState()).lot.stock==='2.000000','Intercepted lost response followed a real committed stock movement');
  const pack=await page.evaluate(async id=>(await fetch('/api/v1/m/pantry/packs/'+id)).json(),fixture.pack);await generic('packs',fixture.pack,'PATCH',{version:pack.version,quantity:'750'});await page.unroute(endpoint);const replayRequest=page.waitForRequest(r=>r.url()===endpoint&&r.method()==='POST');await page.locator('#consume-retry').click();await ready();const replay=await replayRequest;must(replay.headers()['idempotency-key']===firstKey&&replay.postData()===firstBody,'Uncertain recovery retries the exact same serialized body and key');must((await page.locator('#consume-result-content').innerText()).includes(firstID)&&(await lotState()).lot.stock==='2.000000','Durable replay returns original operation after pack change without double consumption');must((await page.locator('#consume-result-content').innerText()).includes('500 g'),'Receipt retains the historical pack content');
  await page.locator('[data-operation="'+firstID+'"] [data-undo]').click();await page.locator('#consume-undo-dialog[open]').waitFor();must((await page.locator('#consume-undo-description').innerText()).includes('1 kg'),'Undo confirms the exact original consumption');await page.locator('#consume-undo-confirm').click();await ready();must((await lotState()).lot.stock==='3.000000'&&await page.locator('[data-operation="'+firstID+'"] [data-undo]').count()===0,'Undo restores exact amount once and removes its repeat action');
  await page.locator('#consume-form [name=mode]').selectOption('half');await page.locator('#consume-form button').click();await page.locator('#consume-review:not([hidden])').waitFor();must((await page.locator('#consume-review-description').innerText()).includes('1,5 kg'),'Half is calculated from the explicitly displayed stock');await generic('stock_movements','','POST',{lot_id:fixture.lot,quantity_delta:'0.5',reason:'receive'});await page.locator('#consume-book').click();await page.locator('#consume-conflict:not([hidden])').waitFor();must((await page.locator('#consume-conflict-description').innerText()).includes('1,5 kg')&&(await page.locator('#consume-conflict-description').innerText()).includes('3,5 kg'),'Conflict compares intended half with current stock instead of silently rebasing');must((await lotState()).lot.stock==='3.500000','Rejected stale review leaves current stock untouched');
  await page.setViewportSize({width:390,height:844});await capture('consume-conflict-mobile','#consume-conflict');must(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),'Long product and conflict content fit mobile viewport');
  await page.locator('#consume-adopt').click();await ready();must(await page.locator('#consume-review').isHidden()&&await page.locator('#consume-form [name=mode]').inputValue()==='half','Adopting fresh stock retains selection and requires an explicit new review');await page.locator('#consume-form button').click();await page.locator('#consume-review:not([hidden])').waitFor();must((await page.locator('#consume-review-description').innerText()).includes('1,75 kg'),'New explicit half review uses fresh stock');await page.locator('#consume-review-cancel').click();
  await page.goto(base+'/m/pantry/consume/'+fixture.unknown);await ready();await page.locator('#consume-form [name=mode]').selectOption('half');await page.locator('#consume-form button').click();await page.locator('#consume-error:not([hidden])').waitFor();must((await page.locator('#consume-error').innerText()).includes('sechs Nachkommastellen')&&await page.locator('#consume-review').isHidden(),'Inexact half of a micro-unit is rejected without rounding');
  await page.goto(priority);await page.locator('[data-lot="'+fixture.unknown+'"]').waitFor();await page.emulateMedia({colorScheme:'dark'});await page.evaluate(()=>window.HouseholdTheme.apply('dark',{persist:false}));await capture('priority-dark-mobile');await capture('priority-lots-dark-mobile','#priority-rows');must(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),'Priority rows fit mobile dark theme');
  await page.goto(base+'/m/pantry/barcodes');await page.getByRole('button',{name:'Hinzufügen',exact:false}).first().click();await page.locator('#create-dialog[open]').waitFor();await page.locator('#create-dialog [name=pack_id][data-reference-state=ready]').waitFor();const search=page.locator('#create-dialog [name=pack_id]').locator('xpath=ancestor::div[contains(@class,"reference-field")]').locator('input[type=search]');await search.fill(fixture.suffix);await search.locator('..').getByRole('button',{name:'Suchen',exact:true}).click();await page.locator('#create-dialog [name=pack_id][data-reference-state=ready]').waitFor();must((await page.locator('#create-dialog [name=pack_id]').innerText()).includes('750 g')&&(await page.locator('#create-dialog [name=pack_id]').innerText()).includes('Vorratsalltag'),'Generic pack references include product and current exact pack content');await page.locator('#create-dialog [data-close]').first().click();
  await page.goto(consume);await ready();await page.setViewportSize({width:1440,height:1000});await page.emulateMedia({colorScheme:'light'});await page.evaluate(()=>window.HouseholdTheme.apply('light',{persist:false}));await capture('consume-history-desktop');must((await page.locator('#consume-operations').innerText()).includes('zurückgenommen'),'Stored history labels the reversed consumption');
  // Direct consumption in the list (DESIGN.md): a product of its own with dates ahead, because the lots above are past theirs.
  // Every case works on its own row, so the rows also prove that they do not disturb each other.
  const direct=await page.evaluate(async({generation,suffix})=>{
   const csrf=document.querySelector('meta[name="csrf-token"]').content,ahead=days=>new Date(Date.now()+days*864e5).toISOString().slice(0,10);
   const create=async(entity,data)=>{const r=await fetch('/api/v1/m/pantry/'+entity,{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf,'Idempotency-Key':crypto.randomUUID()},body:JSON.stringify({generation,data})});if(!r.ok)throw Error(await r.text());return r.json();};
   const product=await create('products',{name:'Direktverbrauch '+suffix,unit_code:'g'}),location=await create('locations',{name:'Kühlschrank '+suffix}),lots={},days={},dates={},labels={gone:'Ohne Bezeichnung',changed:'Einkauf: Milch',failed:'Einkauf: Milch',offline:'Fall offline'+' mit langer Bezeichnung'.repeat(10)};
   for(const [name,distance] of Object.entries({past:-3,midnight:10,night:10,late:10,undone:10,kept:10,settled:10,twice:20,own:21,all:22,lost:23,refused:24,changed:25,failed:26,offline:27,gone:28,dated:29,arriving:30,returned:31})){
    const day=days[name]=ahead(distance),lot=await create('lots',{product_id:product.id,location_id:location.id,received_on:'2026-10-01',best_before_on:day,notes:labels[name]||'Fall '+name});
    await create('stock_movements',{lot_id:lot.id,quantity_delta:'500',reason:'receive'});lots[name]=lot.id;dates[name]=day.split('-').reverse().join('.');
   }
   const eggs=await create('products',{name:'Eier '+suffix,unit_code:'piece'}),pair=await create('lots',{product_id:eggs.id,location_id:location.id,received_on:'2026-10-01',best_before_on:ahead(20),notes:'Zwei Stück'});
   await create('stock_movements',{lot_id:pair.id,quantity_delta:'2',reason:'receive'});lots.pair=pair.id;
   return {product:product.id,eggs:eggs.id,name:'Direktverbrauch '+suffix,place:'Kühlschrank '+suffix,lots,days,dates};
  },fixture);
  const list=base+'/m/pantry/priority?product='+direct.product,bookings=[];
  const url=name=>base+'/api/v1/pantry/lots/'+direct.lots[name]+'/consume',sent=name=>bookings.filter(booking=>booking.url===url(name));
  page.on('request',request=>{if(request.method()==='POST'&&request.url().endsWith('/consume'))bookings.push({url:request.url(),key:request.headers()['idempotency-key'],body:request.postData()});});
  const row=name=>page.locator('[data-lot="'+direct.lots[name]+'"]'),control=(name,kind)=>row(name).locator('[data-quick='+kind+']');
  // A row that has just opened or closed ignores the next tap for a moment, like one that has just shown an outcome.
  const press=async(name,kind)=>{await control(name,kind).click();if(kind==='toggle')await afterGuard();};
  const says=(name,text)=>row(name).getByText(text,{exact:true}).waitFor(),stock=name=>row(name).locator('.pantry-stock-line').innerText();
  const focused=(name,kind)=>control(name,kind).evaluate(node=>node===document.activeElement),serverStock=name=>page.evaluate(async lid=>(await fetch('/api/v1/pantry/lots/'+lid+'/consume').then(r=>r.json())).lot.stock,direct.lots[name]);
  const openList=async()=>{await page.goto(list);await row('offline').waitFor();await page.locator('[name=product][data-reference-state=ready]').waitFor();},afterGuard=()=>page.waitForTimeout(450);
  // The row names its open request when it reads the lot again, so the address may end with that key.
  const answerOnce=(name,handler)=>page.route(url(name)+'*',handler,{times:1}),loseAnswer=name=>answerOnce(name,async route=>{await route.fetch();await route.abort();}),slowAnswer=name=>answerOnce(name,async route=>{const response=await route.fetch();await afterGuard();await route.fulfill({response});});
  // A request that is only late: the page hears nothing of it, and the returned function lets it reach the server.
  const delay=async name=>{let arrive;await answerOnce(name,async route=>{arrive=()=>page.request.fetch(route.request());await route.abort();});return ()=>arrive();};
  // What the server says about a lot that there is none of, and a real answer that is changed on its way.
  const stranger='00000000-0000-4000-8000-000000000000',missing=name=>answerOnce(name,async route=>{const response=await route.fetch({url:route.request().url().replace(direct.lots[name],stranger)});await afterGuard();await route.fulfill({response});});
  const altered=(name,change)=>answerOnce(name,async route=>{const response=await route.fetch();await route.fulfill({response,json:change(await response.json())});});
  // What another member does meanwhile, from the facts they see.
  const elsewhere=(name,detail)=>page.evaluate(async({lid,generation,detail})=>{
   const view=await fetch('/api/v1/pantry/lots/'+lid+'/consume').then(r=>r.json()),{lot}=view,body={generation,action:'consume',mode:'amount',quantity:'',pack_id:'',pack_version:0,lot_version:lot.version,product_version:lot.product_version,location_version:lot.location_version,movement_count:lot.movement_count,balance:lot.stock,...detail};
   if(detail.action==='undo')body.movement_id=view.operations.find(operation=>operation.kind==='consume').movement_id;
   const r=await fetch('/api/v1/pantry/lots/'+lid+'/consume',{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content,'Idempotency-Key':crypto.randomUUID()},body:JSON.stringify(body)});if(!r.ok)throw Error(await r.text());
  },{lid:direct.lots[name],generation:fixture.generation,detail});
  const unclear='Nicht bestätigt. Vielleicht schon gespeichert.',refuse=status=>route=>route.fulfill({status,contentType:'application/json',body:'{"error":"Keine Berechtigung"}'});
  const reloadList=async()=>{await page.locator('[data-lot]').evaluateAll(nodes=>nodes.forEach(node=>{node.dataset.seen='';}));await page.locator('#priority-refresh').click();await page.locator('[data-lot="'+direct.lots.offline+'"]:not([data-seen])').waitFor();};
  const inRow=(name,selector)=>'[data-lot="'+direct.lots[name]+'"] '+selector,undoOf=name=>inRow(name,'[data-quick=undo]');
  // A tap that was already on its way when `sign` comes up, or when it goes, so sooner than any person could aim again.
  const tapWith=(sign,name,kind,goes=false)=>page.evaluate(({sign,target,goes})=>{globalThis.earlyTap=false;new MutationObserver((_,observer)=>{const node=document.querySelector(sign),shown=Boolean(node)&&!node.closest('[hidden]');if(shown===goes)return;observer.disconnect();setTimeout(()=>{document.querySelector(target).click();globalThis.earlyTap=true;});}).observe(document.body,{subtree:true,childList:true,attributes:true});},{sign,target:inRow(name,'[data-quick='+kind+']'),goes});
  const tapped=()=>page.waitForFunction(()=>globalThis.earlyTap);

  // Every form asks for a label, but the database also holds a lot without one.
  await page.route('**/api/v1/pantry/priority?*',async route=>{const response=await route.fetch(),json=await response.json();json.records.find(lot=>lot.id===direct.lots.gone).label='';await route.fulfill({response,json});},{times:1});
  const identity=(name,label)=>[direct.name,label,direct.place,'Mindestens haltbar bis '+direct.dates[name]].join(', '),named=async(name,label)=>await control(name,'toggle').getAttribute('aria-label')==='Verbrauchen: '+identity(name,label);
  await openList();must(await named('changed','Einkauf: Milch')&&await named('failed','Einkauf: Milch')&&direct.dates.changed!==direct.dates.failed,'Two purchases with the same label in one place are told apart by their date');
  must(await named('gone','Charge vom 01.10.2026'),'A lot without a label is named by the day it came in');
  must(await named('offline','Fall offline mit langer Bezeichnung mit langer…')&&(await row('offline').innerText()).includes(' mit langer Bezeichnung'.repeat(10)+' · '),'A long label is shortened in the names, not in its row');
  await control('twice','toggle').scrollIntoViewIfNeeded();const place=await control('twice','toggle').boundingBox();await press('twice','toggle');const placeOpen=await control('twice','toggle').boundingBox();
  must(place.x===placeOpen.x&&place.y===placeOpen.y,'The row button keeps its place when the choices open');
  must(await control('twice','all').innerText()==='Alles, 500 g'&&await control('twice','half').innerText()==='Hälfte, 250 g','The choices name their exact amounts');
  await capture('direct-open-desktop');
  await press('twice','half');await says('twice','250 g verbraucht. Bestand danach: 250 g.');
  must(sent('twice').length===1&&await stock('twice')==='250 g'&&await control('twice','half').isHidden(),'Two touches book half of the stock without a review slip');
  must(await focused('twice','undo')&&await control('twice','undo').getAttribute('aria-label')==='Rückgängig: '+identity('twice','Fall twice')&&await page.locator('#priority-booking-status').textContent()==='250 g verbraucht. Bestand danach: 250 g. '+identity('twice','Fall twice'),'After the booking the focus is on its undo and the live region says the outcome and the lot');
  await afterGuard();await press('twice','undo');await says('twice','Rückgängig gemacht. Bestand danach: 500 g.');
  must(sent('twice').length===2&&await stock('twice')==='500 g'&&await focused('twice','toggle')&&await serverStock('twice')==='500.000000','One more touch takes the booking back in the same row');
  await afterGuard();await press('twice','toggle');
  // Whatever an answer shows must not be pressed by a tap that was already on its way, however long the answer took.
  await slowAnswer('twice');await tapWith(undoOf('twice'),'twice','undo');
  await control('twice','half').dblclick();await says('twice','250 g verbraucht. Bestand danach: 250 g.');await tapped();await afterGuard();
  must(sent('twice').length===3&&await serverStock('twice')==='250.000000','A double tap books once and does not undo');

  // What the row says about a refused amount moves the rows below when it comes, and once more when typing takes it away.
  const complaint=inRow('own','.pantry-quick-own .row-status'),amount=row('own').locator('input'),names=async text=>await control('own','own').innerText()===text&&await control('own','own').getAttribute('aria-label')===text+': '+identity('own','Fall own');await press('own','toggle');await press('all','toggle');
  must(await names('Menge verbrauchen'),'Without an own amount its button has a general name');
  await tapWith(complaint,'all','all');await amount.fill('501');must(await names('Menge verbrauchen'),'An amount that cannot be booked is not named on the button');await press('own','own');await tapped();await says('own','Es sind nur 500 g da.');
  must(await amount.getAttribute('aria-invalid')==='true'&&await amount.evaluate(node=>node===document.activeElement)&&!sent('own').length,'An amount above the stock is refused in its field before anything is sent');
  const told=await page.locator('#priority-booking-status').textContent();await afterGuard();await press('own','own');const again=await page.locator('#priority-booking-status').textContent();
  must(told.startsWith('Es sind nur 500 g da. ')&&again!==told&&again.trim()===told,'The same refusal once more changes the live region, so it is spoken again');
  await afterGuard();await tapWith(complaint,'all','all',true);await amount.fill('1.500');await tapped();await amount.press('Enter');must(await says('own','„1.500“ kann 1500 g oder 1,5 g heißen. Bitte ohne Punkt eintragen.').then(()=>true)&&!sent('own').length,'An amount that may hold a thousands separator is asked about');
  await afterGuard();must(!sent('all').length&&await control('all','all').isEnabled(),'What a row says about an amount keeps a tap on its way from booking in another row, both when it comes and when it goes');
  await amount.fill('125,5');must(await names('125,5 g verbrauchen'),'The button names the own amount before it is booked');
  await amount.press('Enter');await says('own','125,5 g verbraucht. Bestand danach: 374,5 g.');
  must(JSON.parse(sent('own')[0].body).quantity==='125.500000'&&await amount.inputValue()===''&&await names('Menge verbrauchen'),'The corrected amount is booked at once and exactly, and leaves an empty field');
  await elsewhere('own',{quantity:'50'});await afterGuard();await press('own','undo');await says('own','Inzwischen geändert. Bestand jetzt: 324,5 g. Es wurde nichts gebucht.');
  await afterGuard();await press('own','undo');await says('own','Rückgängig gemacht. Bestand danach: 450 g.');must(await serverStock('own')==='450.000000','Undo on a lot changed meanwhile shows the new stock first and then takes back only its own booking');
  // Enter keeps the focus in the field while the row saves. Once the outcome is open, the field takes no typing any more.
  await afterGuard();await loseAnswer('own');await press('own','toggle');await amount.fill('50');await amount.press('Enter');await says('own',unclear);
  must(await focused('own','retry'),'After Enter in the own amount an open outcome leads on to sending it again');
  await afterGuard();await page.keyboard.press('Enter');await says('own','50 g verbraucht. Bestand jetzt: 400 g.');must(await serverStock('own')==='400.000000','Enter once more settles that booking without another one');

  await afterGuard();await press('all','all');await says('all','500 g verbraucht. Bestand danach: 0 g.');
  must(await stock('all')==='0 g'&&await control('all','toggle').isHidden(),'An emptied lot stays in its place and offers no further booking');
  await afterGuard();await press('all','undo');await says('all','Rückgängig gemacht. Bestand danach: 500 g.');must(await control('all','toggle').isVisible(),'Taking back the last amount offers the lot again');

  // The line that says the row is saving comes with the press, before any answer.
  await loseAnswer('lost');await press('lost','toggle');await press('refused','toggle');await tapWith(inRow('lost','.pantry-quick-outcome'),'refused','half');await press('lost','half');await tapped();await says('lost',unclear);
  must(!sent('refused').length&&await control('refused','half').isEnabled(),'A row that starts saving keeps a tap on its way from booking in another row');
  must(await control('lost','all').isDisabled()&&await control('lost','half').isDisabled()&&await row('lost').locator('input').evaluate(node=>node.readOnly)&&await control('all','toggle').isEnabled(),'An unclear booking pauses its own row only');
  await page.locator('#priority-refresh').click();await says('lost',unclear+' Die Liste lässt sich erst neu laden, wenn diese Buchung feststeht.');must(await focused('lost','retry'),'Loading the list again leads to the open booking instead');
  // That press may scroll to the open booking, so the second tap of a double tap can meet a choice of any row.
  await press('own','toggle');const own=sent('own').length;await page.evaluate(half=>{document.querySelector('#priority-refresh').click();document.querySelector(half).click();},'[data-lot="'+direct.lots.own+'"] [data-quick=half]');
  await afterGuard();must(sent('own').length===own&&await control('own','half').isEnabled(),'A double tap on "Erneut laden" books nothing in another row');
  const leaving=page.waitForEvent('dialog'),left=row('lost').getByRole('link',{name:'Charge bearbeiten'}).click({noWaitAfter:true});const question=await leaving;must(question.type()==='beforeunload','Leaving with an open booking asks first');await question.dismiss();await left;
  // The repeat settles the booking even where the lot cannot be read afterwards, and says that the stock may be old.
  const unread=route=>route.request().method()==='GET'?route.abort():route.fallback();await page.route(url('lost'),unread);
  await press('lost','retry');await says('lost','250 g verbraucht. Bestand danach: 250 g. Der aktuelle Bestand konnte nicht geladen werden.');await page.unroute(url('lost'),unread);const [first,second]=sent('lost');
  must(sent('lost').length===2&&first.key===second.key&&first.body===second.body&&await serverStock('lost')==='250.000000','The resend carries the same key and body and is booked once');

  await afterGuard();await loseAnswer('refused');await press('refused','half');await says('refused',unclear);await afterGuard();
  await answerOnce('refused',refuse(403));await press('refused','retry');await says('refused',unclear+' Keine Berechtigung.');
  must(await control('refused','half').isDisabled()&&await focused('refused','reload'),'A refused repeat proves nothing and keeps the choices locked');
  await page.locator('#priority-refresh').click();await says('refused',unclear+' Keine Berechtigung. Die Liste lässt sich erst neu laden, wenn diese Buchung feststeht.');must(await focused('refused','reload'),'A booking that is still open after a refused repeat holds the list as well');
  // Somebody else has signed in in another tab. That session finds no receipt of this member's request, and in another
  // household not even the lot. Neither says anything about the booking, so it goes on holding the list.
  for(const [who,change] of [['member',{member:stranger}],['household',{household:stranger,lot:null,generation:999999}]]){
   await afterGuard();await altered('refused',found=>({...found,receipt:null,...change}));await press('refused','reload');await says('refused',unclear+' Keine Berechtigung. Angemeldeter Haushalt oder Benutzer wurde gewechselt. Diese Ansicht neu öffnen.');
   await page.locator('#priority-refresh').click();await says('refused',unclear+' Keine Berechtigung. Die Liste lässt sich erst neu laden, wenn diese Buchung feststeht.');
   must(await control('refused','half').isDisabled()&&await focused('refused','reload'),'An answer given to another '+who+' does not settle the booking');
  }
  // The other rows go on booking with this page's module generation.
  await afterGuard();await press('lost','undo');await says('lost','Rückgängig gemacht. Bestand danach: 500 g.');await afterGuard();await press('lost','toggle');await press('lost','half');await says('lost','250 g verbraucht. Bestand danach: 250 g.');
  must(await serverStock('lost')==='250.000000'&&await control('refused','half').isDisabled(),'Another household\'s answer leaves the module generation of this page alone');
  await afterGuard();await answerOnce('refused',refuse(500));await press('refused','reload');await says('refused',unclear+' Keine Berechtigung. Bestand konnte nicht geladen werden.');must(await control('refused','half').isDisabled(),'Reading the stock in vain keeps the warning and the lock');
  await afterGuard();await press('refused','reload');await says('refused','250 g verbraucht. Bestand jetzt: 250 g.');
  must(await stock('refused')==='250 g'&&await focused('refused','undo')&&sent('refused').length===2,'The receipt of the open booking comes with the current stock and settles it');
  // The same for an undo whose answer is lost.
  const refusedRepeat=async(name,outcome)=>{await says(name,unclear);await afterGuard();await answerOnce(name,refuse(403));await press(name,'retry');await says(name,unclear+' Keine Berechtigung.');await afterGuard();await press(name,'reload');await says(name,outcome);await afterGuard();};
  await afterGuard();await loseAnswer('refused');await press('refused','undo');await refusedRepeat('refused','Rückgängig gemacht. Bestand jetzt: 500 g.');
  must(await serverStock('refused')==='500.000000'&&await control('refused','undo').isHidden()&&await control('refused','toggle').isEnabled(),'The receipt of an undo settles it as well');
  await press('refused','toggle');await press('refused','half');await says('refused','250 g verbraucht. Bestand danach: 250 g.');await afterGuard();

  // A request may reach the server only after that was asked for its receipt. "Nothing so far" is no "nothing" then, and the row keeps the request.
  const soFar=now=>'Bisher wurde nichts gebucht, aber die Buchung kann noch ankommen. Bestand jetzt: '+now+'.';
  let arrive=await delay('arriving');await press('arriving','toggle');await press('arriving','half');await refusedRepeat('arriving',soFar('500 g'));
  must(await control('arriving','half').isDisabled()&&await focused('arriving','retry')&&await control('arriving','retry').innerText()==='Erneut senden','Without a receipt a booking that fits the lot stays open, because it may still arrive');
  await page.locator('#priority-refresh').click();await says('arriving',soFar('500 g')+' Die Liste lässt sich erst neu laden, wenn diese Buchung feststeht.');must(await focused('arriving','retry'),'A booking that may still arrive holds the list');
  must((await arrive()).ok()&&await serverStock('arriving')==='250.000000','The first request of that booking arrives late and is booked');
  await afterGuard();await press('arriving','retry');await says('arriving','250 g verbraucht. Bestand jetzt: 250 g.');const [early,,resent]=sent('arriving');
  must(sent('arriving').length===3&&early.key===resent.key&&early.body===resent.body&&await serverStock('arriving')==='250.000000'&&await focused('arriving','undo'),'The identical request then brings that booking, and nothing is booked twice');
  // An undo that is late as well. Here the repeat arrives first and the late one finds its receipt.
  await afterGuard();arrive=await delay('arriving');await press('arriving','undo');await refusedRepeat('arriving',soFar('250 g'));await press('arriving','retry');await says('arriving','Rückgängig gemacht. Bestand jetzt: 500 g.');
  must((await arrive()).ok()&&await serverStock('arriving')==='500.000000','A late undo finds the receipt of its repeat and adds nothing');
  // Once the lot has changed, the request fits it no more, however late it arrives.
  await afterGuard();await press('arriving','toggle');await press('arriving','half');await says('arriving','250 g verbraucht. Bestand danach: 250 g.');await afterGuard();arrive=await delay('arriving');await press('arriving','undo');await elsewhere('arriving',{quantity:'50'});await refusedRepeat('arriving','Es wurde nichts gebucht. Bestand jetzt: 200 g.');
  must((await arrive()).status()===409&&await serverStock('arriving')==='200.000000'&&await focused('arriving','undo')&&await control('arriving','toggle').isEnabled(),'Without a receipt and with a changed lot the row says for certain that nothing was booked, and offers the undo again');

  // Another member takes a booking back before its outcome is known here. No way to settle it offers the undo once more.
  const takenBack='Dieser Verbrauch ist schon rückgängig gemacht. Bestand jetzt: 500 g.',alreadyBack=async way=>must(await control('returned','undo').isHidden()&&await control('returned','toggle').isEnabled()&&await serverStock('returned')==='500.000000','A booking taken back elsewhere meanwhile is named as such '+way);
  await loseAnswer('returned');await press('returned','toggle');await press('returned','half');await says('returned',unclear);await elsewhere('returned',{action:'undo'});await afterGuard();await press('returned','retry');await says('returned',takenBack);await alreadyBack('by the repeat');
  await afterGuard();await loseAnswer('returned');await press('returned','toggle');await press('returned','half');await says('returned',unclear);await elsewhere('returned',{action:'undo'});await refusedRepeat('returned',takenBack);await alreadyBack('with its receipt');
  await press('returned','toggle');await press('returned','half');await says('returned','250 g verbraucht. Bestand danach: 250 g.');await afterGuard();await answerOnce('returned',route=>route.abort());await press('returned','undo');await says('returned',unclear);await elsewhere('returned',{action:'undo'});await refusedRepeat('returned',takenBack);await alreadyBack('after an undo that never arrived');
  await press('returned','toggle');await press('returned','half');await says('returned','250 g verbraucht. Bestand danach: 250 g.');await elsewhere('returned',{action:'undo'});await afterGuard();await answerOnce('returned',refuse(409));await press('returned','undo');await says('returned','Nicht gespeichert. Keine Berechtigung.');await afterGuard();await press('returned','reload');await says('returned',takenBack);await alreadyBack('after a conflict that named no lot');

  await press('refused','toggle');const settledBefore=sent('refused').length;
  let fail;const waiting=new Promise(resolve=>{fail=resolve;});await page.route('**/api/v1/pantry/priority?*',async route=>{await waiting;await route.abort();},{times:1});await page.locator('#priority-refresh').click();
  must(await control('refused','half').isDisabled()&&await row('refused').locator('input').evaluate(node=>node.readOnly)&&await control('lost','undo').isDisabled(),'The rows pause while the list loads');
  await afterGuard();await tapWith('#priority-error','refused','half');fail();await tapped();
  must((await page.locator('#priority-error').innerText()).startsWith('Daten konnten nicht geladen werden. Die bisherige Anzeige')&&await control('refused','half').isEnabled()&&await control('lost','undo').isEnabled(),'When loading fails the rows go on as before');
  await afterGuard();must(sent('refused').length===settledBefore,'A message above the list keeps a tap on its way from booking');
  await reloadList();must(await stock('refused')==='250 g'&&await row('refused').locator('.pantry-quick-outcome').isHidden(),'Once every booking is settled the list loads again');

  const noLot='Diese Charge gibt es nicht mehr. Bitte die Liste neu laden.';
  await press('gone','toggle');await press('gone','half');await says('gone','250 g verbraucht. Bestand danach: 250 g.');await loseAnswer('gone');await afterGuard();await press('gone','undo');await says('gone',unclear);await afterGuard();await answerOnce('gone',refuse(403));await press('gone','retry');await says('gone',unclear+' Keine Berechtigung.');
  // A pantry that is switched off says 404 to every lot, and while the server restarts a proxy may say it to everything.
  await afterGuard();await answerOnce('gone',refuse(404));await press('gone','reload');await says('gone',unclear+' Keine Berechtigung. Bestand konnte nicht geladen werden.');
  await page.locator('#priority-refresh').click();await says('gone',unclear+' Keine Berechtigung. Die Liste lässt sich erst neu laden, wenn diese Buchung feststeht.');must(await focused('gone','reload'),'A 404 does not let an open booking go');
  await afterGuard();await missing('gone');await tapWith(inRow('gone','[data-quick=list]'),'gone','list');await press('gone','reload');await says('gone',noLot);await tapped();
  must(await row('gone').locator('a,input,.pantry-stock-line').count()===0&&await row('gone').getByRole('button').count()===1&&(await row('gone').innerText()).startsWith(direct.name),'A lot that does not exist any more settles its booking, and its row keeps only what the lot was called');
  must(await focused('gone','list')&&await control('gone','list').innerText()==='Erneut laden'&&await page.locator('#priority-rows').getAttribute('aria-busy')===null,'The row leads on to loading the list, but not with a tap that was already on its way');
  await afterGuard();await press('gone','list');await control('gone','toggle').waitFor();must(await stock('gone')==='500 g','Such a lot does not hold the list for good');

  // The answer closes its row, and the rows below move up under a finger that is already on its way.
  await press('lost','toggle');await press('refused','toggle');const aimed=sent('refused').length;await slowAnswer('lost');await tapWith(undoOf('lost'),'refused','half');await press('lost','half');await tapped();await says('lost','125 g verbraucht. Bestand danach: 125 g.');
  await afterGuard();must(sent('refused').length===aimed&&await control('refused','half').isEnabled(),'A row that changes keeps a tap on its way from booking in another row');

  await press('changed','toggle');await row('changed').locator('input').fill('400');
  await elsewhere('changed',{quantity:'200'});
  await row('changed').locator('input').press('Enter');await says('changed','Inzwischen geändert. Bestand jetzt: 300 g. Es wurde nichts gebucht.');
  must(await row('changed').locator('input').evaluate(node=>node===document.activeElement&&!node.readOnly)&&await stock('changed')==='300 g'&&await control('changed','half').innerText()==='Hälfte, 150 g'&&await row('changed').locator('input').inputValue()==='400'&&await serverStock('changed')==='300.000000','A lot changed elsewhere shows its new stock, keeps the typed amount and waits for a new press');
  await afterGuard();await press('changed','half');await says('changed','150 g verbraucht. Bestand danach: 150 g.');
  await elsewhere('changed',{action:'undo'});await afterGuard();await press('changed','undo');await says('changed','Inzwischen geändert. Bestand jetzt: 300 g. Es wurde nichts gebucht.');
  await afterGuard();await press('changed','undo');await says('changed','Dieser Verbrauch ist schon rückgängig gemacht. Bestand jetzt: 300 g.');
  must(await control('changed','undo').isHidden()&&await stock('changed')==='300 g'&&await serverStock('changed')==='300.000000','A booking taken back elsewhere is not taken back twice');
  // Another member corrects a date while the row is open. The answer brings every date of the lot, so it leaves the direct way at once.
  await press('dated','toggle');const dated=await page.evaluate(async id=>(await fetch('/api/v1/m/pantry/lots/'+id)).json(),direct.lots.dated);await generic('lots',direct.lots.dated,'PATCH',{version:dated.version,best_before_on:direct.days.past});
  await press('dated','half');await says('dated','Inzwischen geändert. Bestand jetzt: 500 g. Es wurde nichts gebucht.');
  must(await control('dated','toggle').isHidden()&&await control('dated','half').isHidden()&&(await row('dated').locator('.pantry-priority-date').innerText()).endsWith(direct.dates.past+' · Datum liegt vor heute')&&await row('dated').getByRole('link',{name:'Verlust dieser Charge erfassen'}).isVisible()&&await serverStock('dated')==='500.000000','A date corrected elsewhere comes with the refusal and leaves a lot past it to the review');

  // The server can report an error for a booking it has stored, as when its database connection ends with the commit.
  await answerOnce('failed',async route=>{const stored=await route.fetch();if(!stored.ok())throw Error(await stored.text());await route.fulfill({status:500,contentType:'application/json',body:'{"error":"Vorgang fehlgeschlagen; bitte erneut versuchen"}'});});await press('failed','toggle');await press('failed','half');await says('failed',unclear);
  must(await control('failed','retry').innerText()==='Erneut senden'&&await control('failed','all').isDisabled()&&await stock('failed')==='500 g'&&await serverStock('failed')==='250.000000','A server error never says that nothing was saved, and the choices stay locked');
  await page.locator('#priority-refresh').click();await says('failed',unclear+' Die Liste lässt sich erst neu laden, wenn diese Buchung feststeht.');must(await focused('failed','retry'),'A server error holds the list until the booking is settled');
  // Another member books before the repeat, so its receipt no longer holds the current stock.
  await elsewhere('failed',{quantity:'100'});await afterGuard();await press('failed','retry');await says('failed','250 g verbraucht. Bestand jetzt: 150 g.');const [stored,,repeated]=sent('failed');
  must(sent('failed').length===3&&stored.key===repeated.key&&stored.body===repeated.body&&await stock('failed')==='150 g'&&await serverStock('failed')==='150.000000','The identical request brings the stored booking, books nothing twice, and the row shows the stock of now');
  await afterGuard();await press('failed','undo');await says('failed','Rückgängig gemacht. Bestand danach: 400 g.');must(await serverStock('failed')==='400.000000','The undo then fits the current stock at once');

  await context.setOffline(true);await press('offline','toggle');await press('offline','half');await says('offline','Offline nicht möglich. Buchen braucht eine Verbindung.');must(!sent('offline').length&&await control('offline','half').isEnabled(),'Offline nothing is sent and the choices stay');
  // Back online the notice of the page frame goes, and the whole list moves up.
  await afterGuard();await tapWith('#connection','offline','half',true);await context.setOffline(false);await tapped();await afterGuard();must(!sent('offline').length,'A notice of the page frame keeps a tap on its way from booking');
  await press('offline','half');await says('offline','250 g verbraucht. Bestand danach: 250 g.');
  // A press that sends nothing leaves the booking before it alone.
  const offline=' Offline nicht möglich. Buchen braucht eine Verbindung.';await context.setOffline(true);await afterGuard();await press('offline','toggle');await press('offline','half');await says('offline','250 g verbraucht. Bestand danach: 250 g.'+offline);
  await afterGuard();await press('offline','undo');await says('offline','250 g verbraucht. Bestand danach: 250 g.'+offline);must(sent('offline').length===1&&await control('offline','undo').isEnabled(),'Offline the row still names its last booking and offers to take it back');
  await context.setOffline(false);await afterGuard();await press('offline','undo');await says('offline','Rückgängig gemacht. Bestand danach: 500 g.');must(await serverStock('offline')==='500.000000','That booking is taken back once the connection returns');
  await afterGuard();await press('offline','half');await says('offline','250 g verbraucht. Bestand danach: 250 g.');
  // This request never reached the server, and another member books before it is sent again.
  await afterGuard();await answerOnce('offline',route=>route.abort());await press('offline','toggle');await press('offline','half');await says('offline',unclear);await elsewhere('offline',{quantity:'100'});
  await afterGuard();await press('offline','retry');await says('offline','Inzwischen geändert. Bestand jetzt: 150 g. Es wurde nichts gebucht.');
  must(await control('offline','half').innerText()==='Hälfte, 75 g'&&await control('offline','half').isEnabled()&&await serverStock('offline')==='150.000000','A repeat refused with the lot says for certain that nothing was booked, and the choices follow the stock of now');
  must(await control('offline','undo').isHidden(),'Once another booking was sent, the row no longer offers to take back the one before');

  // A row whose booking is on its way sends nothing more, also long after the press.
  let goOn;const pause=new Promise(resolve=>{goOn=resolve;}),known=sent('all').length;await answerOnce('all',async route=>{const response=await route.fetch();await pause;await route.fulfill({response});});
  await press('all','toggle');await press('all','half');await afterGuard();await page.keyboard.press('Enter');goOn();await says('all','250 g verbraucht. Bestand danach: 250 g.');
  must(sent('all').length===known+1&&await serverStock('all')==='250.000000','A row whose booking is on its way sends nothing more, however late the next press');
  await afterGuard();await press('all','undo');await says('all','Rückgängig gemacht. Bestand danach: 500 g.');
  await afterGuard();await press('all','toggle');await answerOnce('all',refuse(403));await press('all','half');await says('all','Nicht gespeichert. Keine Berechtigung.');
  must(sent('all').length===known+3&&await control('all','half').isEnabled()&&await serverStock('all')==='500.000000','A first refusal says for certain that nothing was saved, and the choices stay');

  // The server decides about the date. This lot is past it, and only the list on the page says otherwise, as on a device whose clock has stood still.
  const overdue='Nicht gespeichert. Das Datum liegt jetzt vor heute. Einen neuen Verbrauch bitte auf der Seite der Charge prüfen.';
  const mistaken=async()=>{await page.route('**/api/v1/pantry/priority?*',async route=>{const response=await route.fetch(),json=await response.json(),lot=json.records.find(lot=>lot.id===direct.lots.past);lot.best_before_on=lot.priority_date=direct.days.twice;await route.fulfill({response,json});},{times:1});await reloadList();await press('past','toggle');};
  await mistaken();await press('past','half');await says('past',overdue);
  must(sent('past').length===1&&await control('past','toggle').isHidden()&&await row('past').locator('.pantry-priority-date').innerText()==='Mindestens haltbar bis: '+direct.dates.past+' · Datum liegt vor heute'&&await row('past').getByRole('link',{name:'Verlust dieser Charge erfassen'}).isVisible()&&await serverStock('past')==='500.000000','The server refuses a direct booking of a lot past its date, and the row leaves the lot to the review');
  await mistaken();await answerOnce('past',route=>route.abort());await press('past','half');await says('past',unclear);await afterGuard();await press('past','retry');await says('past',overdue);
  must(sent('past').length===3&&await control('past','toggle').isHidden()&&await serverStock('past')==='500.000000','A repeat that is refused for the date says for certain that nothing was booked');
  // Right after midnight only the refusal tells the new day.
  const {lot:lasting}=await page.evaluate(async id=>(await fetch('/api/v1/pantry/lots/'+id+'/consume')).json(),direct.lots.midnight);await answerOnce('midnight',route=>route.fulfill({status:409,json:{error:'x',current:{...lasting,today:direct.days.twice}}}));
  await press('midnight','toggle');await press('midnight','half');await says('midnight',overdue);must(await control('midnight','toggle').isHidden(),'The day that the server names counts for the row from then on');

  // The device's clock is three days behind when the list is loaded, and is set back three more while the days pass. What
  // the page reads as the server's time passes with them. While the page is frozen only the device's clocks go on, because
  // an answer that is already there grows old.
  await page.evaluate(()=>{
   const Real=Date,running=performance.now.bind(performance),header=Headers.prototype.get;let shift=-3*864e5,passed=0,server=0;
   globalThis.passDays=days=>{passed=server=days*864e5;shift+=passed-3*864e5;};globalThis.freezeDays=days=>{passed+=days*864e5;shift+=days*864e5;};
   globalThis.Date=class extends Real{constructor(...parts){if(parts.length)super(...parts);else super(Real.now()+shift);}static now(){return Real.now()+shift;}};performance.now=()=>running()+passed;
   Headers.prototype.get=function(name){const value=header.call(this,name);return value&&name.toLowerCase()==='date'?new Real(Real.parse(value)+server).toUTCString():value;};
  });await reloadList();
  await press('undone','toggle');await press('undone','half');await says('undone','250 g verbraucht. Bestand danach: 250 g.');await afterGuard();await answerOnce('undone',refuse(500));await press('undone','undo');await says('undone',unclear);
  await press('kept','toggle');await press('kept','half');await says('kept','250 g verbraucht. Bestand danach: 250 g.');
  await answerOnce('late',route=>route.abort());await press('late','toggle');await press('late','half');await says('late',unclear);await afterGuard();await answerOnce('late',refuse(403));await press('late','retry');await says('late',unclear+' Keine Berechtigung.');await afterGuard();await press('late','toggle');
  await loseAnswer('settled');await press('settled','toggle');await press('settled','half');await says('settled',unclear);
  // Twelve days pass, as in a list left open. In any time zone the lots of these five rows are past their dates by then, but neither by the device's date nor by the days its clock has counted.
  await page.evaluate(()=>passDays(12));
  await press('night','toggle');await says('night','Das Datum liegt jetzt vor heute. Einen neuen Verbrauch bitte auf der Seite der Charge prüfen.');
  must(await control('night','toggle').isHidden()&&await row('night').getByRole('link',{name:'Verlust dieser Charge erfassen'}).isVisible()&&!sent('night').length,'A list left open follows the household day by the server\'s clock and leads a lot past its date to the review');
  await press('late','toggle');must(await says('late',unclear+' Keine Berechtigung.').then(()=>true)&&await control('late','toggle').isHidden()&&await focused('late','reload'),'A date that passes meanwhile does not drop the warning of a refused repeat');
  // A server of an older release, as after a rollback, sends the lot without a word about the receipt or about whose it looked for.
  let said;await altered('late',({receipt,member,household,generation,...older})=>{said=receipt;return older;});
  await press('late','reload');await says('late',unclear+' Keine Berechtigung. Bestand konnte nicht geladen werden.');must(said===null&&await control('late','reload').isVisible(),'A server that is silent about the receipt does not settle the booking');
  await elsewhere('late',{quantity:'100'});await afterGuard();await press('late','reload');await says('late','Es wurde nichts gebucht. Bestand jetzt: 400 g.');must(await control('late','toggle').isHidden(),'The booking is still settled there, and a new one is left to the review');
  await press('undone','toggle');must(await says('undone',unclear).then(()=>true)&&await control('undone','toggle').isHidden()&&await focused('undone','retry'),'A date that passes meanwhile does not drop an undo whose outcome is open');
  await press('undone','retry');await says('undone','Rückgängig gemacht. Bestand jetzt: 500 g.');const [,open,settled]=sent('undone');must(sent('undone').length===3&&open.key===settled.key&&open.body===settled.body&&await serverStock('undone')==='500.000000','That undo is still settled by the identical request');
  await press('kept','toggle');await says('kept','250 g verbraucht. Bestand danach: 250 g. Das Datum liegt jetzt vor heute. Einen neuen Verbrauch bitte auf der Seite der Charge prüfen.');
  await press('kept','undo');await says('kept','Rückgängig gemacht. Bestand danach: 500 g.');must(await control('kept','toggle').isHidden()&&await serverStock('kept')==='500.000000','A booking can be taken back in its row after the date has passed');
  await afterGuard();await press('settled','retry');await says('settled','250 g verbraucht. Bestand jetzt: 250 g.');const [vague,proven]=sent('settled');must(sent('settled').length===2&&vague.key===proven.key&&vague.body===proven.body&&await control('settled','toggle').isHidden()&&await serverStock('settled')==='250.000000','A consumption whose outcome is open is settled by the identical request, although its date has passed');
  // Twelve days on, the lot with twenty days left is still offered. Nine more pass before the page hears of the answer.
  must(await control('twice','toggle').isVisible(),'A lot that is not past its date yet stays open');
  await page.route('**/api/v1/pantry/priority?*',async route=>{const response=await route.fetch();await page.evaluate(()=>freezeDays(9));await route.fulfill({response});},{times:1});await reloadList();
  must(await control('twice','toggle').isHidden()&&await control('offline','toggle').isVisible(),'A page that was frozen between its question and the answer does not take the old answer for the time of now');

  await page.goto(priority);await page.locator('[data-lot="'+fixture.unknown+'"]').waitFor();const pastRow=page.locator('[data-lot="'+fixture.first+'"]'),undated=page.locator('[data-lot="'+fixture.unknown+'"]');
  must(await pastRow.locator('[data-quick=toggle]').isHidden()&&await pastRow.getByRole('link',{name:'Verlust dieser Charge erfassen'}).isVisible()&&await pastRow.getByRole('link',{name:'Charge auswählen und Verbrauch prüfen'}).isVisible(),'A lot past its date offers the reviewed way and the loss, no direct consumption');
  await undated.locator('[data-quick=toggle]').click();must(await undated.locator('[data-quick=all]').innerText()==='Alles, 0,000001 kg'&&await undated.locator('[data-quick=half]').isHidden(),'Half is left out where it is no exact amount');

  const editPage=(from,to,address=list)=>page.route(address,async route=>{const response=await route.fetch(),body=await response.text();if(!from.test(body))throw Error('The list page lacks '+from);await route.fulfill({response,body:body.replace(from,to)});},{times:1});
  const openOutdated=async()=>{await editPage(/data-generation="\d+"/,'data-generation="0"');await openList();},outdated=async()=>{await openOutdated();await press('all','toggle');await press('all','half');await control('all','reload').waitFor();await afterGuard();};
  await outdated();
  must((await row('all').locator('.pantry-quick-outcome .row-status').innerText()).startsWith('Nicht gespeichert. ')&&await control('all','half').isDisabled(),'A conflict that names no lot asks for the current stock first');
  await press('all','reload');await says('all','Bestand jetzt: 500 g.');await afterGuard();
  await press('all','half');await says('all','250 g verbraucht. Bestand danach: 250 g.');must(await serverStock('all')==='250.000000','Reading the stock again also brings the current module generation');
  // The server's own words ask to load again, so loading the list has to help as well. A reading that began before hangs and carries an older generation.
  let release;const held=new Promise(resolve=>{release=resolve;});
  await outdated();await answerOnce('all',async route=>{const response=await route.fetch(),json={...await response.json(),generation:0};await held;await route.fulfill({response,json});});
  await press('all','reload');await reloadList();await press('all','toggle');await press('all','half');await says('all','125 g verbraucht. Bestand danach: 125 g.');must(await serverStock('all')==='125.000000','Loading the list again after such a conflict brings the current module generation too');
  const spoken=()=>page.locator('#priority-booking-status').textContent(),silent=await spoken(),arrived=page.waitForResponse(response=>response.url().startsWith(url('all')+'?'));release();await arrived;await afterGuard();
  must(await spoken()===silent&&await says('all','125 g verbraucht. Bestand danach: 125 g.').then(()=>true),'A late answer for a row that is gone says nothing');
  await press('all','undo');await says('all','Rückgängig gemacht. Bestand danach: 250 g.');must(await serverStock('all')==='250.000000','The list goes on booking after it');
  // Two rows may ask at the same time, and the older answer may arrive last.
  await afterGuard();await answerOnce('all',refuse(409));await press('all','toggle');await press('all','half');await control('all','reload').waitFor();await afterGuard();
  await altered('all',found=>({...found,generation:0}));await press('all','reload');await says('all','Bestand jetzt: 250 g.');await afterGuard();await press('all','half');await says('all','125 g verbraucht. Bestand danach: 125 g.');
  must(await serverStock('all')==='125.000000','An answer with an older module generation does not turn it back');await afterGuard();await press('all','undo');await says('all','Rückgängig gemacht. Bestand danach: 250 g.');
  // While an answer is on its way another row may hear of a newer generation. What this row says has to come from its own answer.
  await afterGuard();arrive=await delay('returned');await press('returned','toggle');await press('returned','half');await says('returned',unclear);await afterGuard();await answerOnce('returned',refuse(403));await press('returned','retry');await says('returned',unclear+' Keine Berechtigung.');await afterGuard();
  // Playwright lets a held request go as soon as no route is left, so this one stays until then.
  await page.route('**/keeps-the-answer-held',route=>route.continue());let pass;const behind=new Promise(resolve=>{pass=resolve;});await answerOnce('returned',async route=>{const response=await route.fetch();await behind;await route.fulfill({response});});await press('returned','reload');
  await answerOnce('all',refuse(409));await press('all','toggle');await press('all','half');await control('all','reload').waitFor();await afterGuard();await altered('all',found=>({...found,generation:found.generation+1}));await press('all','reload');await says('all','Bestand jetzt: 250 g.');
  pass();await says('returned',soFar('500 g'));await page.unroute('**/keeps-the-answer-held');must((await arrive()).ok()&&await serverStock('returned')==='250.000000','What another row hears about the module meanwhile does not prove that a booking will not arrive');
  await afterGuard();await press('returned','retry');await says('returned','250 g verbraucht. Bestand jetzt: 250 g.');
  // A purge removes a lot and raises the generation at once. What was read about the module counts even without the lot.
  await openOutdated();await answerOnce('gone',route=>route.abort());await press('gone','toggle');await press('gone','half');await says('gone',unclear);await afterGuard();await press('gone','retry');await control('gone','reload').waitFor();
  await afterGuard();await missing('gone');await press('gone','reload');await says('gone',noLot);
  await reloadList();await press('all','toggle');await press('all','half');await says('all','125 g verbraucht. Bestand danach: 125 g.');must(await serverStock('all')==='125.000000','A lot that is gone does not keep an outdated module generation on the page');

  // English tells one piece and one batch from several. The page gets the language and its texts here, because the setting
  // belongs to the account, which other checks use as well.
  const eggs=base+'/m/pantry/priority?product='+direct.eggs;await page.addInitScript({path:path.join(workspace,'internal/web/static/i18n-catalog.js')});await editPage(/<html lang="de[^"]*"/,'<html lang="en-GB"',eggs);await page.goto(eggs);await row('pair').waitFor();await press('pair','toggle');
  must(await control('pair','all').innerText()==='All, 2 pieces'&&await control('pair','half').innerText()==='Half, 1 piece'&&(await page.locator('#priority-status').innerText()).startsWith('1 batch on this page · as of '),'In English the choices name one piece and several, and the list one batch');
  await row('pair').locator('input').fill('1');must(await control('pair','own').innerText()==='Use 1 piece','In English the button names the own amount as well');
  await press('pair','half');await says('pair','1 piece used. Stock afterwards: 1 piece.');must(await stock('pair')==='1 piece'&&await control('pair','half').isHidden()&&await serverStock('pair')==='1.000000','In English the outcome names the piece as well');

  await editPage(/data-writable="true"/,'data-writable="false"');await openList();must(await page.locator('[data-quick]').count()===0&&await row('twice').getByRole('link').count()===3,'A reader keeps the links and gets no booking control');

  await page.setViewportSize({width:320,height:844});await page.emulateMedia({colorScheme:'dark'});await openList();await page.evaluate(()=>window.HouseholdTheme.apply('dark',{persist:false}));
  await control('twice','toggle').evaluate(node=>scrollTo(0,node.getBoundingClientRect().bottom+scrollY-innerHeight+96));await press('twice','toggle');
  must(await row('twice').locator('.pantry-quick').evaluate(node=>node.getBoundingClientRect().bottom<=document.querySelector('.mobile-nav').getBoundingClientRect().top),'Choices opened at the lower edge of a phone scroll into view above the navigation');
  // The list moves up while the row opens there. From this height the second tap of a double tap meets "Alles".
  const met=await row('twice').evaluate(node=>{const button=node.querySelector('[data-quick=toggle]').getBoundingClientRect(),all=node.querySelector('[data-quick=all]').getBoundingClientRect();return {x:button.left+button.width/2,y:all.top+all.height/2};});
  await press('twice','toggle');await control('twice','toggle').evaluate((node,{y})=>{const box=node.getBoundingClientRect();scrollBy(0,box.top+box.height/2-y);},met);
  const before=sent('twice').length;await page.mouse.dblclick(met.x,met.y);
  must(await page.evaluate(({x,y})=>document.elementFromPoint(x,y)?.closest('button')?.dataset.quick,met)==='all'&&await control('twice','all').isVisible(),'The second tap of a double tap on "Verbrauchen" meets a choice at the lower edge');
  await afterGuard();must(sent('twice').length===before&&await serverStock('twice')==='250.000000','That second tap books nothing');await press('twice','toggle');
  await control('twice','toggle').focus();await page.keyboard.press('Enter');await afterGuard();await page.keyboard.press('Tab');must(await focused('twice','all'),'The choices follow their button in the keyboard order');
  await capture('direct-open-dark-mobile','[data-lot="'+direct.lots.twice+'"]');
  const small=await row('twice').locator('button:visible,input:visible').evaluateAll(nodes=>nodes.filter(node=>{const box=node.getBoundingClientRect();return box.width<44||box.height<44;}).length);
  must(!small&&await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),'At 320px every control of the open row is a full target and nothing overflows');
  await control('twice','all').focus();await page.keyboard.press('Tab');await page.keyboard.press('Enter');await says('twice','125 g verbraucht. Bestand danach: 125 g.');must(await focused('twice','undo'),'The keyboard books and reaches the undo');
  await capture('direct-booked-dark-mobile','[data-lot="'+direct.lots.twice+'"]');
  must(!report.errors.length,'No pantry daily JavaScript errors');must(!report.externalRequests.length,'No external pantry daily requests');report.passed=true;
 }catch(e){report.passed=false;report.failure=String(e);throw e;}finally{await fs.writeFile(path.join(output,'browser-report.json'),JSON.stringify(report,null,2));await browser.close();}
 console.log(JSON.stringify({checks:report.checks.length,accessibility:report.accessibility.length,screenshots:report.screenshots.length}));
})().catch(e=>{console.error(e);process.exitCode=1;});
