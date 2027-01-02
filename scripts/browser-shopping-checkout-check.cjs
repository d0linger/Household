'use strict';
const fs=require('node:fs/promises'),path=require('node:path');
const {chromium}=require('playwright');
const AxeBuilder=require('@axe-core/playwright').default;
const base=process.env.HOUSEHOLD_BROWSER_URL||'http://localhost:8101',origin=new URL(base);
if(!['localhost','127.0.0.1'].includes(origin.hostname)||origin.port!=='8101'||origin.pathname!=='/')throw Error('Requires isolated Household review server8101');
const output=path.resolve('outputs/checkout-review'),report={checks:[],screenshots:[],accessibility:[],errors:[],externalRequests:[]};
const must=(value,name)=>{if(!value)throw Error(name);report.checks.push(name);};
const same=(actual,expected,name)=>must(JSON.stringify(actual)===JSON.stringify(expected),name+(JSON.stringify(actual)===JSON.stringify(expected)?'':': '+JSON.stringify(actual)));
(async()=>{
 await fs.mkdir(output,{recursive:true});
 const browser=await chromium.launch({headless:true,executablePath:process.env.CHROME_PATH||(process.platform==='win32'?'C:/Program Files/Google/Chrome/Application/chrome.exe':undefined)});
 try{
  const context=await browser.newContext({viewport:{width:1440,height:1000},serviceWorkers:'block'});
  await context.route('**/*',route=>{if(new URL(route.request().url()).origin!==origin.origin){report.externalRequests.push(route.request().url());return route.abort();}return route.continue();});
  const page=await context.newPage();page.setDefaultTimeout(20000);page.on('pageerror',error=>report.errors.push(String(error)));
  // Chromium hides a shift above the visible part by itself, Safari does not. The page has to keep its place without that help.
  await page.addInitScript(()=>addEventListener('DOMContentLoaded',()=>{document.documentElement.style.overflowAnchor='none';}));
  async function login(password){await page.goto(base+'/login');await page.locator('[name=username]').fill('bootstrap');await page.locator('[name=password]').fill(password);await Promise.all([page.waitForURL(url=>url.pathname!=='/login'),page.getByRole('button',{name:/^Anmelden/}).click()]);}
  await login(process.env.HOUSEHOLD_BROWSER_PASSWORD||'Browser review only 1234');
  if(new URL(page.url()).pathname==='/change-password'){await page.locator('[name=current]').fill(process.env.HOUSEHOLD_BROWSER_PASSWORD||'Browser review only 1234');await page.locator('[name=next]').fill('Browser review only 1234');await Promise.all([page.waitForURL('**/login'),page.getByRole('button',{name:'Passwort speichern'}).click()]);await login('Browser review only 1234');}
  await require('./browser-locale-helper.cjs').setBrowserLocale(page);
  // Writes of the fixture go through the same public interface as the pages. Every answer is JSON, that of a deletion too.
  const api=(path,{method='POST',body}={})=>page.evaluate(async({path,method,body})=>{
   const response=await fetch(path,method==='GET'?undefined:{method,headers:{'Content-Type':'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content,'Idempotency-Key':crypto.randomUUID()},body:JSON.stringify(body)});
   if(!response.ok)throw Error(path+' '+await response.text());return response.json();
  },{path,method,body});
  const {states}=await api('/api/v1/core/bootstrap',{method:'GET'}),generation=states.shopping.generation,pantryGeneration=states.pantry.generation;
  const create=(module,entity,data)=>api('/api/v1/m/'+module+'/'+entity,{body:{data,generation:states[module].generation}});
  const check=(item,checked=true)=>api('/api/v1/m/shopping/items/'+item.id+'/actions/check',{body:{data:{checked},version:item.version,generation}});
  const comparison=list=>api('/api/v1/shopping/lists/'+list.id+'/checkout',{method:'GET'}),listItem=item=>api('/api/v1/m/shopping/items/'+item.id,{method:'GET'});
  // Every run has its own names: a suggestion comes from earlier purchases, and the next run must not find this one's.
  const run=Date.now()%1000000,name=text=>text+' '+run;
  const store=await create('shopping','stores',{name:'Markt am Samstag'}),packed=await create('shopping','products',{name:'Haferflocken',brand:'Erntehof',pack_quantity:'750',pack_unit:'g'});
  await create('shopping','price_observations',{product_id:packed.id,store_id:store.id,observed_on:'2026-01-01',quantity:'1',unit_code:'piece',price_minor:'3.00'});
  const product=await create('pantry','products',{name:name('Haferflocken im Vorrat'),unit_code:'g'}),location=await create('pantry','locations',{name:name('Regal')});
  const milk=await create('pantry','products',{name:name('Vollmilch im Vorrat'),unit_code:'ml'}),fruit=await create('pantry','products',{name:name('Bananen im Vorrat'),unit_code:'piece',integer_quantities:true}),fridge=await create('pantry','locations',{name:name('Kühlschrank')});
  // The earlier purchase the suggestions come from.
  const before=await create('shopping','lists',{name:name('Wocheneinkauf davor')}),earlier={};
  for(const [key,data] of Object.entries({milk:{name:name('Vollmilch'),quantity:'1',unit_code:'l'},fruit:{name:name('Bananen'),quantity:'6',unit_code:'piece'},napkins:{name:name('Servietten'),quantity:'1',unit_code:'piece'}}))earlier[key]=await check(await create('shopping','items',{list_id:before.id,...data}));
  {const source=await comparison(before),line=(key,more)=>({item_id:earlier[key].id,decision:'store',unit:'piece',price:'',product_id:'',location_id:'',best_before:'',use_by:'',product_version:0,location_version:0,...more});
   const lines={[earlier.milk.id]:line('milk',{quantity:'1',unit:'l',product_id:milk.id,product_version:milk.version,location_id:fridge.id,location_version:fridge.version,best_before:source.today}),
    [earlier.fruit.id]:line('fruit',{quantity:'6',product_id:fruit.id,product_version:fruit.version,location_id:fridge.id,location_version:fridge.version}),[earlier.napkins.id]:line('napkins',{decision:'no_stock',quantity:'1'})};
   await api('/api/v1/shopping/lists/'+before.id+'/checkout',{body:{generation,pantry_generation:pantryGeneration,fingerprint:source.fingerprint,receipt_id:'',receipt_total:'',received_on:source.today,lines:source.items.map(item=>lines[item.id])}});}
  const list=await create('shopping','lists',{name:name('Einkauf mit Belegabgleich'),store_id:store.id}),item=data=>create('shopping','items',{list_id:list.id,...data});
  const bulk=await check(await item({name:name('Haferflocken für das gemeinsame Frühstück mit einer ausführlichen Produktbezeichnung'),quantity:'2',unit_code:'piece',product_id:packed.id,sort_order:1}));
  const service=await check(await item({name:name('Geschenkverpackung'),quantity:'1',unit_code:'piece',sort_order:2}));
  const missing=await item({name:name('Erdbeeren'),availability:'unavailable',sort_order:3});
  const known=await check(await item({name:name('Vollmilch'),quantity:'2',unit_code:'l',sort_order:4})),loose=await check(await item({name:name('Bananen'),sort_order:5})),napkins=await check(await item({name:name('Servietten'),quantity:'3',unit_code:'piece',sort_order:6}));
  const coffee=await item({name:name('Kaffee'),quantity:'500',unit_code:'g',sort_order:7});
  const receipt=await page.evaluate(async({list,generation})=>{
   const canvas=document.createElement('canvas');canvas.width=10;canvas.height=10;canvas.getContext('2d').fillRect(0,0,10,10);const blob=await new Promise(resolve=>canvas.toBlob(resolve,'image/png'));
   const upload=new FormData();upload.set('file',blob,'Kassenbeleg.png');upload.set('generation',String(generation));upload.set('csrf',document.querySelector('meta[name="csrf-token"]').content);upload.set('capture','false');
   const uploaded=await fetch('/api/v1/m/shopping/lists/'+list.id+'/attachments',{method:'POST',body:upload});if(!uploaded.ok)throw Error('Receipt upload failed');
   return (await fetch('/api/v1/m/shopping/lists/'+list.id+'/attachments').then(r=>r.json()))[0];
  },{list,generation});

  const checkoutURL=list=>base+'/m/shopping/lists/'+list.id+'/checkout',editor=page.locator('#checkout-editor:not([hidden])'),next=page.locator('#checkout-next'),form=page.locator('#checkout-line'),productField=form.locator('[name=product_id]'),message=page.locator('#checkout-message'),slip=page.locator('#checkout-review:not([hidden])');
  const row=item=>page.locator('[data-item="'+item.id+'"]'),answer=(item,text)=>row(item).getByRole('group',{name:item.name,exact:true}).getByRole('button',{name:text,exact:true}),change=item=>row(item).getByRole('button',{name:'Ändern: '+item.name,exact:true});
  const focused=locator=>locator.evaluate(el=>el===document.activeElement),pressed=item=>row(item).locator('.checkout-choice [aria-pressed=true]').allTextContents();
  const group=async name=>page.locator('[data-group='+name+'] .checkout-row').evaluateAll(rows=>rows.map(row=>row.dataset.item));
  // What a screen reader learns about a field besides its name, also from texts that are not shown.
  const described=field=>field.evaluate(el=>[el.getAttribute('aria-invalid'),(el.getAttribute('aria-describedby')||'').split(' ').filter(id=>!id.startsWith('reference-error')).map(id=>document.getElementById(id)?.textContent).filter(Boolean).join(' ')]);
  // For 400 ms after something moved the list ignores a tap. A person is slower than this script.
  const calm=()=>page.waitForTimeout(450);
  // How far a field moves while somebody types these values in it.
  const moved=async(input,...values)=>{const top=()=>input.evaluate(el=>el.getBoundingClientRect().top),shifts=[];await input.focus();const before=await top();for(const value of values){await input.fill(value);shifts.push(Math.round(await top()-before));}return shifts;};
  // An answer counts once the page has dealt with it, not when it arrives.
  const dealt=async answer=>{await (await answer)?.finished();await page.evaluate(()=>new Promise(resolve=>setTimeout(resolve)));};
  // Holds the first read of an address, or what else `method` names, until the check lets it go, so that no step depends
  // on the speed of the machine.
  // `end` waits until the page has dealt with the answer, or with its own end of the request.
  const comparisonURL='**/api/v1/shopping/lists/*/checkout',holding=async(url,answer=route=>route.continue(),method='GET')=>{
   let count=0,free,settled;const handler=async route=>{const held=route.request();if(held.method()!==method||count++)return route.fallback();await new Promise(resolve=>{free=resolve;});settled=held.response();await answer(route).catch(()=>{});};await page.route(url,handler);
   return {count:()=>count,asked:async()=>{for(let wait=0;!free;wait++){if(wait>500)throw Error('Nothing was asked of '+url);await page.waitForTimeout(20);}},free:()=>free(),end:async()=>{await page.unroute(url,handler);await dealt(settled);}};
  };
  // The page's own time limits are native and follow no simulated clock, so they are shortened for a while.
  const impatient=async action=>{await page.evaluate(()=>{const limit=AbortSignal.timeout;AbortSignal.timeout=()=>limit.call(AbortSignal,200);window.patient=()=>{AbortSignal.timeout=limit;};});await action();await page.evaluate(()=>patient());};
  // A tick is confirmed once the quiet read after it has arrived as well.
  const ticked=async action=>{const read=page.waitForResponse(response=>response.url().endsWith('/checkout')&&response.request().method()==='GET');await action();await dealt(read);await calm();};
  async function capture(name){await page.evaluate(async()=>{scrollTo(0,0);await new Promise(requestAnimationFrame);});const file=path.join(output,name+'.png');await page.screenshot({path:file,fullPage:true,animations:'disabled'});report.screenshots.push(file);const result=await new AxeBuilder({page}).withTags(['wcag2a','wcag2aa','wcag21a','wcag21aa']).analyze();report.accessibility.push({name,violations:result.violations});must(!result.violations.length,'Accessibility '+name+(result.violations.length?': '+JSON.stringify(result.violations.map(v=>[v.id,v.nodes.map(n=>n.target)])):''));}

  await page.goto(base+'/m/shopping/lists/'+list.id);
  await page.locator('.shopping-menu>summary').click();await page.locator('.shopping-menu-panel').getByRole('link',{name:'Einkauf abschließen',exact:true}).click();await editor.waitFor();
  must(page.url()===checkoutURL(list),'The list links to its authenticated checkout');
  same([await group('open'),await group('filled'),await group('skipped')],[[bulk.id,service.id,loose.id],[known.id,napkins.id],[missing.id,coffee.id]],'What is missing stands first, then what is filled in, then what was not bought, each in the order of the list');
  await capture('checkout-list-desktop');

  same([await page.locator('#checkout-open-count').innerText(),await next.innerText(),await next.evaluate(el=>el.classList.contains('primary'))],['Noch 3 offen','Zur nächsten offenen Angabe (noch 3)',false],'The page says how much is missing and leads there first');
  same([await row(missing).getByRole('button').count(),(await row(missing).innerText()).includes('Nicht verfügbar'),await row(coffee).getByRole('button').allTextContents(),(await row(coffee).innerText()).includes('Nicht gekauft')],[0,true,['Doch gekauft'],false],'An item that is not available says so and offers nothing. One that is not checked off can still have been bought, and only the heading says that it was not');

  // What earlier purchases fill in, and what they only offer.
  const milkText=await row(known).innerText();
  must(milkText.includes('2 l')&&milkText.includes('In den Vorrat: '+milk.name+', '+fridge.name)&&milkText.includes('Am gleichen Namen erkannt'),'A typed item with the same name takes over its destination, and the row says why: '+milkText);
  same(await page.locator('.checkout-recognized').allTextContents(),Array(3).fill('Am gleichen Namen erkannt'),'Every item that was only recognized by its name is marked');
  must(!/[.,]0{6}/.test(await editor.innerText()),'No amount shows a six-decimal tail');
  const milkDate=row(known).getByLabel('Mindesthaltbar bis: '+known.name,{exact:true});
  same([await milkDate.inputValue(),await row(known).getByLabel('Zu verbrauchen bis: '+known.name,{exact:true}).isVisible(),await row(napkins).locator('input:visible').count()],['',false,0],'The date the last purchase had is asked for and never filled in');
  must((await row(napkins).innerText()).includes('Nur gekauft'),'An earlier purchase without the pantry stays one');
  await milkDate.fill('2027-01-20');must(await focused(milkDate)&&(await row(known).innerText()).includes('2 l'),'A date entered in the closed row keeps the field and its focus');

  // An amount the list does not name is asked for in the row, and the last one is one press away.
  await next.click();must((await focused(answer(bulk,'In den Vorrat'))),'The way on leads to the first open answer');
  const lastAmount=row(loose).getByRole('button',{name:'6 Stück wie zuletzt: '+loose.name,exact:true}),looseAmount=row(loose).getByLabel('Menge: '+loose.name,{exact:true});
  // A window in which everything fits cannot scroll, so the row itself has to keep the field in place.
  await page.setViewportSize({width:1440,height:3000});same(await moved(looseAmount,'6','','1.500','6'),[0,0,0,0],'The field in the row stays where it is while somebody types in it');await page.setViewportSize({width:1440,height:1000});
  await looseAmount.fill('');same(await described(looseAmount),['false','Menge fehlt'],'The empty field in the row says what is missing');
  await looseAmount.fill('1,5');same([await described(looseAmount),(await row(loose).innerText()).includes('Menge prüfen'),(await next.innerText()).includes('noch 3')],[['true','Basismenge ist zu groß oder muss ganzzahlig sein.'],false,true],'An amount the pantry product cannot take stays open, and the row says once why');
  await looseAmount.fill('1.500');{const [invalid,text]=await described(looseAmount);must(invalid==='true'&&text.includes('1500 Stück oder 1,5 Stück'),'An amount that could be read two ways is asked about beside the field of the row as well: '+text);}
  await looseAmount.fill('6,0');same(await described(looseAmount),['false',''],'A right amount clears that');same([await looseAmount.inputValue(),(await row(loose).innerText()).includes('6 Stück')],['6,0',true],'The field keeps what is typed in it, and the row says how it was read');
  await looseAmount.fill('');must((await row(loose).innerText()).includes('Menge fehlt'),'A cleared amount is missing again');
  await calm();await lastAmount.click();
  same([await looseAmount.inputValue(),(await row(loose).innerText()).includes('6 Stück'),await next.innerText()],['6',true,'Zur nächsten offenen Angabe (noch 2)'],'One press takes over the last amount');
  await calm();

  // Bought without the pantry: one press, and the row stays where it is.
  const place=await row(service).boundingBox();await answer(service,'Nur gekauft').click();
  same([await pressed(service),await focused(answer(service,'Nur gekauft')),await group('open'),Math.abs((await row(service).boundingBox()).y-place.y)<1],[['Nur gekauft'],true,[bulk.id,service.id,loose.id],true],'An answer is marked, keeps the focus and moves no row');
  await calm();

  // Into the pantry: the form opens in the row and asks for what is missing.
  await answer(bulk,'In den Vorrat').click();await form.waitFor();
  same([await row(bulk).locator('#checkout-line').count(),await focused(answer(bulk,'In den Vorrat')),await change(bulk).getAttribute('aria-expanded'),await row(bulk).getByText('Vorratsprodukt fehlt',{exact:true}).isVisible()],[1,true,'true',false],'The form opens in the row of the item, leaves the focus on the answer and says for itself what is missing');
  same([await form.locator('[name=quantity]').inputValue(),await form.locator('[name=unit]').inputValue(),await form.locator('[name=unit] option').allTextContents()],['1500','g',['Stück','g','kg','ml','l']],'Two packs of 750 g are offered as their content');
  const plan=await page.locator('#checkout-plan').innerText();must(plan.includes('Geplant: 2 Stück')&&plan.includes('750 g')&&plan.includes('Preisquelle: 01.01.2026 · 3,00 € für 1 Stück.')&&!/[.,]0{6}/.test(plan),'The form names what was planned and where the price comes from, without six-decimal tails: '+plan);
  await calm();await page.locator('#checkout-done').click();
  same([await page.locator('#checkout-line-error').innerText(),await form.isVisible(),await described(productField),await described(form.locator('[name=quantity]'))],['Bitte ein Vorratsprodukt auswählen.',true,['true','Bitte ein Vorratsprodukt auswählen.'],['false','']],'"Fertig" names what is missing, and only its field says so');
  await calm();await change(bulk).click();await calm();await change(bulk).click();await calm();
  same([await page.locator('#checkout-line-error').isVisible(),await described(productField)],[false,['false','']],'A form that is opened again says nothing until the way on leads there');
  await page.locator('#checkout-done').click();await calm();await form.locator('[name=quantity]').fill('1.500');
  same([await page.locator('#checkout-line-error').isVisible(),await described(productField)],[false,['false','']],'The next entry takes that back');
  await change(bulk).click();await calm();await change(bulk).click();
  same([await form.locator('[name=quantity]').inputValue(),(await page.locator('#checkout-wrong').innerText()).includes('1500 g oder 1,5 g')],['1.500',true],'An opened form shows an amount it asks about as it was typed, also while the product is missing');await calm();
  await form.locator('[name=product_id][data-reference-state=ready]').selectOption(product.id);await form.locator('[name=location_id][data-reference-state=ready]').selectOption(location.id);
  await page.waitForFunction(()=>document.querySelector('#checkout-line [name=unit]').options.length===2);
  await form.locator('[name=quantity]').fill('1.500007');await form.locator('[name=unit]').selectOption('kg');await form.locator('[name=price]').fill('6.00');await form.locator('[name=best_before]').fill('2027-01-02');await form.locator('[name=use_by]').fill('2027-01-03');
  must((await page.locator('#checkout-base').innerText()).includes('1500,007 g'),'The base amount of the pantry product is shown exactly while typing');
  await capture('checkout-position-desktop');
  await form.locator('[name=quantity]').fill('1.500');must((await page.locator('#checkout-wrong').innerText()).includes('1500 kg oder 1,5 kg')&&await form.locator('[name=quantity]').getAttribute('aria-invalid')==='true','An amount that could be read two ways is asked about');
  await change(bulk).click();await calm();must((await row(bulk).innerText()).includes('Menge prüfen'),'The closed row names it');await change(bulk).click();await calm();
  await form.locator('[name=quantity]').fill('1.500007');
  // "Fertig" would close the form now. Enter in the search of a selection, or on its button, must not.
  for(const control of [form.getByRole('searchbox').first(),form.getByRole('button',{name:'Suchen',exact:true}).first()]){
   await calm();await Promise.all([page.waitForResponse(response=>response.url().includes('/reference-options/pantry/products?')),control.press('Enter')]);
   must(await form.isVisible(),'Enter in the search of a selection searches and leaves the form open');await form.locator('[name=product_id][data-reference-state=ready]').waitFor();same(await productField.inputValue(),product.id,'The search keeps what was chosen');
  }
  await page.locator('#checkout-done').click();
  same([await form.isVisible(),await focused(answer(bulk,'In den Vorrat')),(await row(bulk).innerText()).includes(product.name+', '+location.name+', haltbar bis 02.01.2027, verbrauchen bis 03.01.2027')],[false,true,true],'"Fertig" closes the form, returns the focus and leaves the row with its destination and dates');
  await calm();await change(bulk).click();same([await form.locator('[name=quantity]').inputValue(),await form.locator('[name=price]').inputValue()],['1,500007','6.00'],'An opened form shows what was entered');
  await calm();await change(known).click();same([await row(known).locator('#checkout-line').count(),await change(bulk).getAttribute('aria-expanded'),(await row(bulk).innerText()).includes(product.name+', '+location.name)],[1,'false',true],'The form moves on to another row, and the one it leaves names its destination again');await calm();await change(bulk).click();
  await calm();await change(bulk).click();must(!await form.isVisible(),'"Ändern" closes the form as well');await calm();
  await change(known).click();await calm();await answer(known,'Nur gekauft').click();await calm();await change(known).click();await calm();await change(known).click();await calm();
  must((await page.locator('#checkout-plan').innerText()).includes('Zuletzt gekauft am '+(await comparison(before)).completed.snapshot.received_on.split('-').reverse().join('.')+': 1 l.'),'The form says when the item was bought last, and how much');
  {const without=await page.locator('#checkout-stock').isVisible();await answer(known,'In den Vorrat').click();same([without,await form.locator('[name=product_id]').inputValue(),await form.locator('[name=location_id]').inputValue()],[false,milk.id,fridge.id],'"In den Vorrat" shows the known product and place again, also in a form that was opened without them');}
  await calm();await change(known).click();await calm();

  // "Nicht gekauft" and "Doch gekauft" are ticks of the list itself.
  await change(napkins).click();await calm();await ticked(()=>answer(napkins,'Nicht gekauft').click());
  same([(await listItem(napkins)).checked_at??null,await row(napkins).getByRole('button').allTextContents(),await group('filled'),await page.locator('#checkout-changes').isVisible(),await focused(row(napkins).getByRole('button'))],[null,['Doch gekauft'],[known.id,napkins.id],false,true],'"Nicht gekauft" takes the tick off the list, and the own change is no news');
  await change(known).click();await calm();await ticked(()=>answer(known,'Nicht gekauft').click());await page.locator('#checkout-refresh').click();await message.getByText(/^Aktueller Stand geladen/).waitFor();await calm();for(const item of [napkins,known])await ticked(()=>row(item).getByRole('button').click());
  same([Boolean((await listItem(napkins)).checked_at),(await row(napkins).innerText()).includes('Nur gekauft'),(await row(known).innerText()).includes('In den Vorrat: '+milk.name+', '+fridge.name),await form.isVisible(),await page.locator('#checkout-changes').isVisible()],[true,true,true,false,false],'"Doch gekauft" checks it off again with the earlier decision, asks for nothing that is known, and is no news either');
  // The answer gets lost after the list has changed. The repeat carries the same key and body.
  const lost=[];await page.route('**/api/v1/m/shopping/items/*/actions/check',async route=>{lost.push(route.request());await route.fetch();await route.fulfill({status:504,contentType:'application/json',body:'{"error":"Gateway Timeout"}'});},{times:1});
  await row(coffee).getByRole('button').click();await row(coffee).getByText('Nicht bestätigt. Vielleicht schon gespeichert.',{exact:true}).waitFor();await calm();
  must((await next.innerText()).includes('(noch 1)'),'A tick without an answer counts as open');await next.click();
  must(await focused(row(coffee).getByRole('button',{name:'Erneut senden: '+coffee.name,exact:true})),'The way on leads to its repeat');await calm();
  const again=page.waitForRequest(request=>request.url().endsWith(coffee.id+'/actions/check'));await ticked(()=>row(coffee).getByRole('button',{name:/^Erneut senden/}).click());
  {const repeat=await again;must(repeat.headers()['idempotency-key']===lost[0].headers()['idempotency-key']&&repeat.postData()===lost[0].postData(),'The repeat sends the same key and body');}
  same([await row(coffee).locator('.checkout-first').innerText(),await pressed(coffee),await row(coffee).locator('.row-status').isVisible()],['Bitte wählen',[],false],'An item that was bought after all is asked about like the others');
  await answer(coffee,'Nur gekauft').click();await calm();
  // A refusal says why, and the list decides what holds.
  await page.route('**/api/v1/m/shopping/items/*/actions/check',route=>route.fulfill({status:409,contentType:'application/json',body:'{"error":"Der Eintrag wurde zwischenzeitlich geändert."}'}),{times:1});
  await ticked(()=>answer(coffee,'Nicht gekauft').click());
  same([(await row(coffee).locator('.row-status').innerText()),await pressed(coffee)],['Der Eintrag wurde zwischenzeitlich geändert.',['Nur gekauft']],'A refused tick names the reason and keeps the answer');
  await context.setOffline(true);await answer(coffee,'Nicht gekauft').click();must((await row(coffee).locator('.row-status').innerText()).startsWith('Offline nicht möglich.'),'Offline nothing is sent');await context.setOffline(false);await calm();

  // The check before the review slip.
  same([await next.innerText(),await next.evaluate(el=>el.classList.contains('primary')),await page.locator('#checkout-open-count').innerText()],['Weiter zum Prüfzettel',true,'Alles ergänzt'],'With everything answered the way on is the review slip');
  await page.route('**/api/v1/m/pantry/products/'+product.id,route=>route.fulfill({status:503,contentType:'application/json',body:JSON.stringify({error:'Prüfverbindung unterbrochen'})}));await next.click();await page.locator('#checkout-line-error').getByText('Prüfverbindung unterbrochen',{exact:true}).waitFor();
  must(await form.locator('[name=quantity]').inputValue()==='1,500007'&&await row(bulk).locator('#checkout-line').count()===1,'Failed product validation opens its item and preserves the exact quantity');must(await focused(page.locator('#checkout-line-error')),'Validation failure receives focus');await page.unroute('**/api/v1/m/pantry/products/'+product.id);
  const toSlip=async()=>{await calm();await next.click();await slip.waitFor();};
  const reviewed=page.locator('[name=reviewed]');
  await toSlip();same([await focused(slip),await message.innerText(),await reviewed.isChecked()],[true,'Bitte alles prüfen und unten bestätigen.',false],'The review slip receives keyboard focus, and the line on top says what to do');
  const planLines=(await page.locator('#checkout-lines').innerText()).split('\n').filter(line=>line.startsWith('Plan: '));
  must(planLines.length===7&&planLines.every(line=>!/[.,]0{6}/.test(line)),'The review slip names planned quantities without six-decimal tails: '+JSON.stringify(planLines));
  must(await page.locator('#checkout-lines').innerText().then(text=>['1500,007 g','Mindesthaltbar bis: 02.01.2027','Zu verbrauchen bis: 03.01.2027','Gekauft, ohne Einlagerung','Nicht gekauft.'].every(part=>text.includes(part))),'Review distinguishes exact stock with its dates, non-stock goods and skipped goods');
  same(await page.locator('#checkout-lines h3').allTextContents(),[bulk,service,known,loose,napkins,coffee,missing].map(item=>item.name),'The slip names what was bought first, in the order of the list');
  {const today=(await comparison(list)).today,tomorrow=new Date(Date.parse(today)+864e5).toISOString().slice(0,10),day=page.locator('[name=received_on]'),ahead=()=>day.evaluate(el=>el.validity.rangeOverflow),left=[];
   for(const change of [()=>page.locator('[name=receipt_id]').selectOption(receipt.id),()=>page.locator('[name=receipt_total]').fill('8.50'),()=>day.fill(tomorrow),()=>day.fill(today)]){await reviewed.check();await change();left.push(await reviewed.isChecked(),await ahead());}
   same(left,[false,false,false,false,false,true,false,false],'Every change of the receipt, its total or the day asks for the confirmation again, and the day cannot lie ahead');}
  must(await page.locator('#checkout-totals').innerText().then(text=>text.includes('Belegsumme: 8,50 €')&&text.includes('5 gekaufte Positionen ohne Preis')&&!text.includes('Ist minus Plan')&&text.includes('Ein vollständiger Abgleich braucht alle tatsächlichen Positionspreise und die Belegsumme.')),'Unknown prices stay unknown, and nothing is calculated from them');
  await page.locator('#checkout-edit').click();await editor.waitFor();same([await focused(editor),await message.innerText()],[true,'Ändere, was nicht stimmt. Danach geht es weiter zum Prüfzettel.'],'The way back leads to the list');
  for(const [item,price] of [[service,'2.00'],[known,'0'],[loose,'0'],[napkins,'0'],[coffee,'0']]){await calm();await change(item).click();await form.locator('[name=price]').fill(price);await calm();await page.locator('#checkout-done').click();}
  await toSlip();
  must(await page.locator('#checkout-totals').innerText().then(text=>text.includes('0,50 €')&&text.includes('5 Positionen ohne Schätzung')),'Receipt difference stays explicit and unknown estimates remain unknown');
  await page.setViewportSize({width:390,height:844});await page.evaluate(()=>document.documentElement.dataset.theme='dark');await capture('checkout-review-mobile-dark');
  must(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),'Mobile checkout has no horizontal page overflow');
  // Somebody else changes the list while the slip is open.
  await page.evaluate(async({bulk,generation})=>{const response=await fetch('/api/v1/m/shopping/items/'+bulk.id,{method:'PATCH',headers:{'Content-Type':'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content,'Idempotency-Key':crypto.randomUUID()},body:JSON.stringify({data:{quantity:'3'},version:2,generation})});if(!response.ok)throw Error(await response.text());},{bulk,generation});
  const confirm=async()=>{await page.locator('[name=reviewed]').check();await page.getByRole('button',{name:'Geprüften Einkauf abschließen',exact:true}).click();};
  await confirm();await message.getByText(/Liste, Produkt oder Preis wurde geändert/).waitFor();
  must(await page.locator('[name=receipt_total]').inputValue()==='8.50'&&await slip.isVisible(),'A stale source preserves the complete review and receipt draft');
  // The way back through the list reads the comparison again by itself and shows the change before the next slip.
  await page.locator('#checkout-edit').click();await editor.waitFor();await calm();await next.click();await page.locator('#checkout-changes:not([hidden])').waitFor();
  must(await focused(page.locator('#checkout-changes'))&&await page.locator('#checkout-changes').innerText().then(text=>text.includes(bulk.name)&&text.includes('Geplante Menge: 2 Stück → 3 Stück'))&&await editor.isVisible(),'The next review first names the changed item and both reviewed quantities');
  await toSlip();await page.locator('#checkout-refresh').click();await editor.waitFor();
  must(!await page.locator('#checkout-changes').isVisible(),'A comparison without changes names none');
  same([await group('open'),await group('filled'),await group('skipped')],[[],[bulk.id,service.id,known.id,loose.id,napkins.id,coffee.id],[missing.id]],'A reload the member asks for sorts the items anew and keeps every entry');
  await change(bulk).click();must(await form.locator('[name=quantity]').inputValue()==='1,500007','Named conflict review retains the actual purchase quantity');await capture('checkout-conflict-mobile-dark');
  await toSlip();
  must(await page.locator('[name=receipt_id]').inputValue()===receipt.id,'Refreshing the comparison preserves the selected authorized receipt');must(!await reviewed.isChecked(),'A new slip has to be confirmed anew');
  must(await slip.evaluate(el=>el.classList.contains('review-slip'))&&await page.locator('#checkout-lines').evaluate(el=>el.classList.contains('slip-rows')),'The final check is a review slip');
  // Found by review (CodeRabbit's architecture review of #68, round 51): a refused repeat says nothing about the first
  // submission, whose write permission and module generation are checked before the saved answer is looked up. The
  // review stays locked until the current checkout is read, and a read that finds it still open releases the review.
  let neverKey='';const neverOnce=route=>{if(route.request().method()==='POST'&&!neverKey){neverKey=route.request().headers()['idempotency-key'];return;}return route.continue();};await page.route('**/api/v1/shopping/lists/*/checkout',neverOnce);
  // Its answer never comes, and the page does not wait for it forever. A reload of the comparison is still at its last read then.
  const neverSlip=page.locator('#checkout-review .slip-unclear');
  {const read=await holding('**/api/v1/m/shopping/lists/*/attachments');await page.locator('#checkout-refresh').click();await read.asked();await impatient(async()=>{await confirm();await neverSlip.waitFor();});read.free();await read.end();
   same([await slip.isVisible(),await neverSlip.isVisible(),await editor.isVisible(),await page.locator('#checkout-refresh').isDisabled()],[true,true,false,true],'A comparison that was still being read when the purchase was sent does not take the slip and its repeat away');}
  await page.unroute('**/api/v1/shopping/lists/*/checkout',neverOnce);
  let refusedKey='';const refuseOnce=route=>{if(route.request().method()==='POST'&&!refusedKey){refusedKey=route.request().headers()['idempotency-key'];return route.fulfill({status:403,contentType:'application/json',body:'{"error":"Keine Berechtigung."}'});}return route.continue();};await page.route('**/api/v1/shopping/lists/*/checkout',refuseOnce);
  const refused=page.waitForResponse(response=>response.url().endsWith('/checkout')&&response.request().method()==='POST'&&response.status()===403);await neverSlip.getByRole('button',{name:'Gleiche Übermittlung wiederholen',exact:true}).click();await refused;
  await page.waitForFunction(()=>!document.querySelector('#checkout-review .slip-unclear'));await page.unroute('**/api/v1/shopping/lists/*/checkout',refuseOnce);
  must(refusedKey===neverKey&&await page.locator('[name=receipt_total]').isDisabled()&&await page.locator('#checkout-edit').isDisabled()&&await page.locator('#checkout-refresh').isEnabled()&&!await page.locator('#checkout-completed').isVisible()&&(await message.innerText()).includes('Lade den aktuellen Vergleich'),'A refused repeat keeps the review locked and asks for the current checkout to be loaded');
  // Found by review (local CodeRabbit, round 52): a reload that cannot finish, here because its receipt list fails, keeps
  // the review locked and the reload available.
  let failReceipts=true;const receiptsOnce=route=>{if(route.request().method()==='GET'&&failReceipts){failReceipts=false;return route.fulfill({status:503,contentType:'application/json',body:'{"error":"Belege vorübergehend nicht verfügbar."}'});}return route.continue();};await page.route('**/api/v1/m/shopping/lists/*/attachments',receiptsOnce);
  const receiptsFailed=page.waitForResponse(response=>response.url().endsWith('/attachments')&&response.status()===503);await page.locator('#checkout-refresh').click();await receiptsFailed;await page.waitForFunction(()=>!document.querySelector('#checkout-refresh').disabled);
  await page.unroute('**/api/v1/m/shopping/lists/*/attachments',receiptsOnce);
  must(await page.locator('[name=receipt_total]').isDisabled()&&await page.locator('#checkout-edit').isDisabled()&&(await message.innerText()).includes('Belege vorübergehend nicht verfügbar')&&await focused(message),'A reload that cannot finish says why, takes the focus there and keeps the review locked and the reload available');
  await page.locator('#checkout-refresh').click();await editor.waitFor();
  must(!await page.locator('#checkout-completed').isVisible()&&await page.locator('[name=receipt_total]').isEnabled()&&await page.locator('#checkout-edit').isEnabled(),'Reading the current checkout, still open, releases the review');
  await toSlip();
  let lostKey='',lostBody='';await page.route('**/api/v1/shopping/lists/*/checkout',async route=>{if(route.request().method()!=='POST')return route.continue();lostKey=route.request().headers()['idempotency-key'];lostBody=route.request().postData();const actual=await route.fetch();if(!actual.ok())throw Error('Checkout request itself failed: '+actual.status());await route.fulfill({status:504,contentType:'application/json',body:'{"error":"Gateway Timeout"}'});},{times:1});
  await confirm();const unclear=page.locator('#checkout-review .slip-unclear');await unclear.waitFor();
  must((await unclear.innerText()).includes('Ergebnis unklar')&&await focused(unclear),'An unclear answer shows "Ergebnis unklar" in the slip and takes focus');
  must(await page.locator('[name=receipt_total]').isDisabled()&&await page.locator('#checkout-edit').isDisabled()&&await page.locator('#checkout-refresh').isDisabled(),'The reviewed form stays locked until the outcome is known');
  must(await page.evaluate(()=>innerWidth>760||[...document.querySelectorAll('#checkout-confirm-form>.actions>button')].every(button=>button.getBoundingClientRect().height<=64)),'Stacked slip actions keep their natural height on phones');
  await capture('checkout-unclear-mobile-dark');
  // Found by review: the purchase may already be saved, so a repeat that fails with 503 keeps the slip and the lock.
  let failRepeat=true;const failOnce=route=>{if(route.request().method()==='POST'&&failRepeat){failRepeat=false;return route.fulfill({status:503,contentType:'application/json',body:'{"error":"Dienst vorübergehend nicht verfügbar."}'});}return route.continue();};await page.route('**/api/v1/shopping/lists/*/checkout',failOnce);
  const failedRepeat=page.waitForResponse(response=>response.url().endsWith('/checkout')&&response.request().method()==='POST'&&response.status()===503);await unclear.getByRole('button',{name:'Gleiche Übermittlung wiederholen',exact:true}).click();await failedRepeat;
  await page.waitForFunction(()=>document.querySelector('#checkout-review .slip-unclear button')?.getAttribute('aria-busy')!=='true');
  must(await unclear.count()===1&&await page.locator('[name=receipt_total]').isDisabled()&&await page.locator('#checkout-edit').isDisabled(),'A failed repeat keeps the unclear slip and the locked form');
  await page.unroute('**/api/v1/shopping/lists/*/checkout',failOnce);
  // Found by review (CodeRabbit on #68, round 43): a success answer that cannot be shown settles nothing either. The
  // review keeps its unclear slip and the locked form, and the next repeat sends the stored request again.
  let emptyKey='',answerEmpty=true;const emptyOnce=route=>{if(route.request().method()==='POST'&&answerEmpty){answerEmpty=false;emptyKey=route.request().headers()['idempotency-key'];return route.fulfill({status:200,contentType:'application/json',body:'{}'});}return route.continue();};await page.route('**/api/v1/shopping/lists/*/checkout',emptyOnce);
  const emptied=page.waitForResponse(response=>response.url().endsWith('/checkout')&&response.request().method()==='POST'&&response.status()===200);await unclear.getByRole('button',{name:'Gleiche Übermittlung wiederholen',exact:true}).click();await emptied;
  await page.waitForFunction(()=>document.querySelector('#checkout-review .slip-unclear button')?.getAttribute('aria-busy')!=='true');
  must(emptyKey===lostKey&&await unclear.count()===1&&await slip.isVisible()&&!await page.locator('#checkout-completed').isVisible()&&await page.locator('[name=receipt_total]').isDisabled()&&await page.locator('#checkout-edit').isDisabled(),'A success answer that cannot be shown keeps the unclear slip, the visible review and the locked form');
  await page.unroute('**/api/v1/shopping/lists/*/checkout',emptyOnce);
  const repeated=page.waitForRequest(request=>request.url().endsWith('/checkout')&&request.method()==='POST');await unclear.getByRole('button',{name:'Gleiche Übermittlung wiederholen',exact:true}).click();
  {const again=await repeated;must(lostKey&&again.headers()['idempotency-key']===lostKey&&again.postData()===lostBody,'The repeat sends the same idempotency key and byte-identical body');}await page.locator('#checkout-completed:not([hidden])').waitFor();
  must(await focused(page.locator('#checkout-completed')),'Completed checkout receives keyboard focus');
  same([await page.getByRole('link',{name:'Beleg öffnen: Kassenbeleg.png',exact:true}).count(),await page.getByRole('link',{name:'Charge und spätere Bestandskorrekturen öffnen',exact:true}).count()],[1,3],'Completed checkout links the uploaded receipt and the lot of every stored item');
  const snapshot=(await comparison(list)).completed.snapshot,lots=async product=>(await api('/api/v1/pantry/products/'+product.id+'/lots',{method:'GET'})).records.map(lot=>[lot.stock,lot.best_before_on??'',lot.use_by_on??'']).sort();
  same([await lots(product),await lots(milk),await lots(fruit)],[[['1500.007000','2027-01-02','2027-01-03']],[['1000.000000',(await comparison(before)).completed.snapshot.received_on,''],['2000.000000','2027-01-20','']],[['6.000000','',''],['6.000000','','']]],'A real checkout creates one exact inventory lot with its dates for each stored item');
  must(snapshot.unallocated_minor==='50'&&snapshot.source.items.find(x=>x.id===bulk.id).quantity==='3.000000','Completion preserves the reviewed plan and unallocated receipt amount');
  same([bulk,service,missing,known,loose,napkins,coffee].map(item=>snapshot.lines.find(line=>line.item_id===item.id).decision),['store','no_stock','skip','store','store','no_stock','no_stock'],'Every item is completed with the decision the list showed');
  await capture('checkout-completed-mobile-dark');await page.reload();await page.locator('#checkout-completed:not([hidden])').waitFor();
  must(!await page.locator('#checkout-review').isVisible(),'Reload opens immutable completion without another submission form');

  // On a phone, with items nothing is known about: one press answers them all, and the list stays usable while others change it.
  await page.evaluate(()=>{document.documentElement.dataset.theme='light';});
  const quick=await create('shopping','lists',{name:name('Schneller Einkauf')}),add=data=>create('shopping','items',{list_id:quick.id,...data});
  const nails=await check(await add({name:name('Nägel'),quantity:'1',unit_code:'piece',sort_order:1})),soap=await check(await add({name:name('Seife'),quantity:'2',unit_code:'piece',sort_order:2})),twine=await check(await add({name:name('Schnur'),sort_order:3})),paint=await add({name:name('Farbe'),quantity:'1',unit_code:'piece',sort_order:4});
  await page.goto(checkoutURL(quick));await editor.waitFor();
  same([await message.innerText(),await group('open'),await group('skipped')],['Ergänze, was noch fehlt. Beim nächsten Einkauf sind diese Artikel schon ausgefüllt.',[nails.id,soap.id,twine.id],[paint.id]],'A first purchase asks for everything that was bought');
  await capture('checkout-list-mobile');
  must(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),'The list has no horizontal overflow on a phone');
  must(await editor.evaluate(editor=>[...editor.querySelectorAll('button,input,select')].filter(el=>el.getClientRects().length).every(el=>{const box=el.getBoundingClientRect();return box.height>=44&&box.width>=44;})),'Every control of the list is at least 44 px');
  // It leaves an answer that was already given alone.
  const patch=(item,data)=>api('/api/v1/m/shopping/items/'+item.id,{method:'PATCH',body:{data,version:item.version,generation}}),remove=item=>api('/api/v1/m/shopping/items/'+item.id,{method:'DELETE',body:{data:{},version:item.version,generation}}),changes=page.locator('#checkout-changes');
  let spare=await check(await add({name:name('Kleber'),quantity:'1',unit_code:'piece',sort_order:6}));const brush=await add({name:name('Pinsel'),quantity:'1',unit_code:'piece',sort_order:7});await page.locator('#checkout-refresh').click();await row(spare).waitFor();must((await changes.innerText()).includes('Neu hinzugefügt: '+spare.name),'Refresh names a new item');
  spare=await patch(spare,{quantity:'3'});await page.locator('#checkout-refresh').click();await changes.getByText('Geplante Menge: 1 Stück → 3 Stück',{exact:true}).waitFor();must((await changes.innerText()).includes(spare.name)&&!(await changes.innerText()).includes('Neu hinzugefügt'),'Refresh names the changed item and both reviewed quantities');await calm();
  await ticked(()=>row(brush).getByRole('button',{name:'Doch gekauft: '+brush.name,exact:true}).click());
  same([await page.locator('#checkout-open-count').innerText(),await next.innerText()],['Noch 5 offen','Zur nächsten offenen Angabe (noch 5)'],'The heading counts an item in another panel that was bought after all, like the way on');
  await answer(spare,'In den Vorrat').click();await calm();await page.getByRole('button',{name:'Alle nur gekauft',exact:true}).click();same([await pressed(spare),await form.isVisible()],[['In den Vorrat'],false],'"Alle nur gekauft" keeps an answer that was given before');
  await remove(spare);same([await pressed(brush),await group('skipped')],[['Nur gekauft'],[paint.id,brush.id]],'It also answers an item in another group that was bought after all');await remove(await listItem(brush));
  same([await pressed(nails),await pressed(soap),await pressed(twine),await focused(page.locator('#checkout-open-title')),await page.locator('#checkout-live').textContent(),await page.locator('#checkout-all-bought').isVisible(),await next.innerText()],[['Nur gekauft'],['Nur gekauft'],['Nur gekauft'],true,'4 Artikel als „Nur gekauft“ eingetragen.',false,'Zur nächsten offenen Angabe (noch 2)'],'"Alle nur gekauft" answers every open item and still asks for the amount the list did not name');
  await calm();await next.click();must(await focused(row(twine).getByLabel('Menge: '+twine.name,{exact:true})),'The missing amount is asked for in the row');
  same(await page.evaluate(id=>{const answer=document.querySelector('[data-item="'+id+'"] [data-answer=store]');document.querySelector('#checkout-next').click();answer.click();return answer.getAttribute('aria-pressed');},twine.id),'false','The second tap of a double tap on the way on presses nothing where the list has moved to');await row(twine).getByLabel('Menge: '+twine.name,{exact:true}).fill('5');
  // Two quick taps: the row stays where it is, and what the first tap moved or opened ignores the second.
  await calm();
  same(await answer(nails,'In den Vorrat').evaluate(button=>{
   const row=button.closest('[data-item]'),top=row.getBoundingClientRect().top,box=button.getBoundingClientRect();button.click();
   const under=document.elementFromPoint(box.left+box.width/2,box.top+box.height/2)?.closest('button');row.querySelector('[data-answer=no_stock]').click();
   return [under===button,row.querySelector('[aria-pressed=true]').textContent,document.querySelectorAll('.checkout-slot #checkout-line').length,Math.abs(row.getBoundingClientRect().top-top)<1];
  }),[true,'In den Vorrat',1,true],'A tap right after the form opened is ignored, and the pressed row keeps its place');
  await capture('checkout-position-mobile');
  await calm();await answer(nails,'Nur gekauft').click();same([await form.isVisible(),await pressed(nails)],[false,['Nur gekauft']],'A form the answer opened closes with the other answer');
  // A held Enter key opens the form once and does not flicker.
  await calm();await change(nails).focus();await page.keyboard.down('Enter');await page.waitForTimeout(450);await page.keyboard.down('Enter');await page.keyboard.up('Enter');must(await form.isVisible(),'A held Enter key presses once');
  await form.locator('[name=price]').dispatchEvent('keydown',{key:'Enter',isComposing:true,bubbles:true,cancelable:true});must(await form.isVisible(),'An Enter that only confirms a composition leaves the form open');
  await form.locator('[name=price]').focus();await page.keyboard.down('Enter');await page.waitForTimeout(450);await page.keyboard.down('Enter');await page.keyboard.up('Enter');same([await form.isVisible(),await focused(answer(nails,'Nur gekauft'))],[false,true],'Enter in a field of the form is "Fertig"');await calm();

  // Others rename, add and remove items. An own tick reads the list again without moving or losing anything.
  let shared=await patch(soap,{quantity:'4'});const once=nails.name;nails.name=(await patch(nails,{name:name('Stahlstifte')})).name;const added=await check(await add({name:name('Kerzen'),quantity:'1',unit_code:'piece',sort_order:0}));
  await remove(paint);
  await page.setViewportSize({width:390,height:600});const top=item=>row(item).evaluate(el=>el.getBoundingClientRect().top);await row(twine).evaluate(el=>scrollBy({top:el.getBoundingClientRect().top-200,behavior:'instant'}));
  const steadyAt=await top(twine);await ticked(()=>answer(twine,'Nicht gekauft').click());
  same([await group('open'),await group('skipped'),Math.abs(await top(twine)-steadyAt)<2],[[nails.id,soap.id,twine.id,added.id],[],true],'The quiet read adds and removes items and keeps the others, and the row, in place');
  {const text=await page.locator('#checkout-changes').innerText();must(text.includes('Neu hinzugefügt: '+added.name)&&text.includes('Entfernt: '+paint.name)&&text.includes('Geplante Menge: 2 Stück → 4 Stück')&&text.includes('Artikel: '+once+' → '+nails.name)&&!text.includes(twine.name),'The changes name what others did, not the own tick: '+text);}
  await page.setViewportSize({width:390,height:844});must((await row(soap).innerText()).includes('4 Stück'),'An amount nobody typed follows the list');same([(await row(nails).innerText()).includes(nails.name),await change(nails).isVisible()],[true,true],'A renamed item shows its new name, also in the names of its buttons');
  // An open form and a field that only has the focus follow what others change. What was typed stays.
  const press=async(item,decision)=>{await calm();await ticked(()=>page.evaluate(([id,decision])=>document.querySelector('[data-item="'+id+'"] [data-answer='+decision+']').click(),[item.id,decision]));},typedPrice=form.locator('[name=price]'),formAmount=form.locator('[name=quantity]');
  await calm();await change(soap).click();await typedPrice.fill('2');await formAmount.focus();shared=await patch(shared,{quantity:'6'});let ink=await check(await add({name:name('Tinte'),sort_order:5}));await press(twine,'no_stock');
  same([await formAmount.inputValue(),await focused(formAmount),await typedPrice.inputValue()],['6',true,'2'],'An open form follows the list and keeps what was typed');
  await check(shared,false);await press(twine,'skip');
  same([await form.isVisible(),await pressed(soap),await focused(answer(soap,'Nicht gekauft')),(await page.locator('#checkout-changes').innerText()).includes('Vorschlag')],[false,['Nicht gekauft'],true,false],'The form of an item that somebody else unchecked closes and leaves the focus in its row');
  await answer(ink,'Nur gekauft').click();await calm();const inkAmount=row(ink).getByLabel('Menge: '+ink.name,{exact:true});await inkAmount.focus();ink=await patch(ink,{quantity:'2',unit_code:'piece'});await press(soap,'no_stock');
  same([await inkAmount.inputValue(),await focused(inkAmount),await pressed(soap),(await row(soap).innerText()).includes('6 Stück, 2,00 €')],['2',true,['Nur gekauft'],true],'The field in the row follows as well, and an item that is bought after all has its entries back');
  const gone=await patch(added,{availability:'unavailable'});await answer(added,'In den Vorrat').focus();await press(twine,'no_stock');
  same([(await row(added).innerText()).includes('Nicht verfügbar'),await row(added).getByRole('button').count(),await focused(page.locator('#checkout-editor'))],[true,0,true],'An item that is no longer available offers nothing and hands the focus to the list');
  await patch(gone,{availability:'available'});
  // Even the item the focus is in can be removed by somebody else while an own tick is under way.
  await page.setViewportSize({width:390,height:600});await remove(ink);await row(soap).evaluate(el=>scrollBy({top:el.getBoundingClientRect().top-120,behavior:'instant'}));
  const pressThenFocus=(item,decision,held,other)=>page.evaluate(([id,decision,held,other])=>{document.querySelector('[data-item="'+id+'"] [data-answer='+decision+']').click();const row=document.querySelector('[data-item="'+held+'"]');row.querySelector('[data-answer='+other+']').focus({preventScroll:true});return row.getBoundingClientRect().top;},[item.id,decision,held.id,other]);
  {let inkAt;const read=await holding(comparisonURL),gone=ticked(async()=>{inkAt=await pressThenFocus(twine,'skip',ink,'store');});await read.asked();const kept=Math.abs(await top(ink)-inkAt)<2,soapAt=await top(soap);read.free();await gone;await read.end();
   same([kept,await row(ink).count(),await focused(page.locator('#checkout-editor')),Math.abs(await top(soap)-soapAt)<2],[true,0,true,true],'The answer of a tick leaves the row with the focus in place, and an item that disappears with the focus hands it to the list and moves nothing');}
  await page.setViewportSize({width:390,height:844});
  await next.click();must(await focused(answer(added,'In den Vorrat')),'A new item is open and comes first on the way on');await calm();await answer(added,'Nur gekauft').click();await calm();
  await next.click();await page.waitForFunction(()=>document.activeElement.id==='checkout-changes');must((await message.innerText()).includes('Die Liste wurde inzwischen geändert')&&await editor.isVisible(),'Changes by others are shown once before the slip');
  await toSlip();
  // Every way to the slip reads the list again. An answer pressed during that read replaces it and keeps the focus.
  const refuseConfirm=route=>route.request().method()==='POST'?route.fulfill({status:409,contentType:'application/json',body:'{"error":"Liste, Produkt oder Preis wurde geändert."}'}):route.continue();await page.route('**/api/v1/shopping/lists/*/checkout',refuseConfirm);
  await page.locator('[name=receipt_id]').selectOption('none');await confirm();await message.getByText(/Produkt oder Preis wurde geändert/).waitFor();await page.unroute('**/api/v1/shopping/lists/*/checkout',refuseConfirm);await page.locator('#checkout-edit').click();await calm();
  {const read=await holding(comparisonURL);await next.click();await read.asked();await change(nails).click();await calm();await ticked(()=>answer(nails,'Nicht gekauft').click());read.free();await read.end();
   same([read.count(),await slip.isVisible(),await pressed(nails),await focused(answer(nails,'Nicht gekauft'))],[2,false,['Nicht gekauft'],true],'An answer during the read before the slip replaces that read and keeps the focus');}
  // An answer on an item that was not bought checks it off and counts at once.
  {let at;await ticked(async()=>{at=await pressThenFocus(nails,'store',soap,'no_stock');});
   same([await pressed(nails),await form.isVisible(),Math.abs(await top(soap)-at)<2],[['In den Vorrat'],true,true],'"In den Vorrat" on an item that was not bought checks it off, is kept and asks for what is missing, and the row with the focus stays in place');}
  await answer(nails,'Nur gekauft').click();await calm();
  // What is typed during that read keeps the focus, and no slip opens under it, whatever the read brings. At the very end of
  // the page a shift would not show.
  const typing=async(read,price)=>{await next.click();await read.asked();await typedPrice.fill(price);await page.evaluate(()=>scrollBy(0,-60));const at=await top(soap);read.free();await idle();await read.end();const result=[await slip.isVisible(),await focused(typedPrice),Math.abs(await top(soap)-at)<2];await calm();return result;},idle=()=>page.waitForFunction(()=>!document.querySelector('#checkout-next').hasAttribute('aria-busy'));
  // So narrow that a price this long needs a line more, whatever the item is called.
  await page.setViewportSize({width:280,height:844});await change(soap).click();await calm();
  same(await moved(typedPrice,'9999999999,99','','3'),[0,0,0],'So does one in the form, although the line above it grows');
  // At this width the notices differ in height.
  await page.setViewportSize({width:500,height:844});same([await typing(await holding(comparisonURL,route=>route.abort()),'3'),(await message.innerText()).startsWith('Der aktuelle Stand konnte nicht geladen werden')],[[false,true,true],true],'An entry during a read that fails before the slip keeps the focus, the list and its place');
  await patch(await listItem(soap),{quantity:'7'});same([await typing(await holding(comparisonURL),'4'),await message.innerText()],[[false,true,true],'Deine Eingabe wurde während der Prüfung geändert. Erneut prüfen.'],'The same holds when the read answers and brings changes by others');await page.setViewportSize({width:390,height:844});
  // What others changed is shown before the slip, although nothing was ticked here since.
  await next.click();await page.waitForFunction(()=>document.activeElement.id==='checkout-changes');
  same([(await changes.innerText()).includes('Geplante Menge: 2 Stück → 7 Stück'),await slip.isVisible()],[true,false],'The way to the slip names what others changed meanwhile');await toSlip();
  // A second press starts nothing twice, and one during a tick waits for its end.
  {await page.locator('#checkout-edit').click();const read=await holding(comparisonURL);await calm();await next.click();await read.asked();await next.evaluate(el=>el.click());read.free();await slip.waitFor();await read.end();same(read.count(),1,'A second press on the way on reads nothing twice');
   await page.locator('#checkout-edit').click();const tick=await holding('**/api/v1/m/shopping/items/*/actions/check',undefined,'POST');await calm();await answer(nails,'Nicht gekauft').click();await tick.asked();await calm();await next.click();const waiting=[await focused(next),await next.getAttribute('aria-busy'),await slip.isVisible()];tick.free();await slip.waitFor();await tick.end();
   same([waiting,(await page.locator('#checkout-lines').innerText()).split('Nicht gekauft.').length],[[true,'true',false],3],'The way on waits for a tick that is being sent, and the slip shows its outcome');
   await page.locator('#checkout-edit').click();await calm();await ticked(()=>answer(nails,'Nur gekauft').click());await toSlip();}
  // A list that cannot be read before the slip is named where the focus goes. A purchase that was certainly not saved keeps
  // its key until something in it changes.
  {const broken={status:503,contentType:'application/json',body:'{"error":"Prüfverbindung unterbrochen"}'},total=page.locator('[name=receipt_total]');await page.locator('#checkout-edit').click();const read=await holding(comparisonURL,route=>route.fulfill(broken));await calm();await next.click();await read.asked();read.free();await idle();
   same([await message.innerText(),await focused(message),await slip.isVisible()],['Prüfverbindung unterbrochen Deine Eingaben bleiben erhalten.',true,false],'A read of the list that fails before the slip is named, and the notice takes the focus');await read.end();await toSlip();
   const keys=[],fail=route=>{if(route.request().method()!=='POST')return route.fallback();keys.push(route.request().headers()['idempotency-key']);return route.fulfill(broken);};await page.route(comparisonURL,fail);await page.locator('[name=receipt_id]').selectOption('none');
   for(const sum of ['','','3.00']){await total.fill(sum);const failed=page.waitForResponse(response=>response.status()===503&&response.request().method()==='POST');await confirm();await dealt(failed);}
   await page.unroute(comparisonURL,fail);await total.fill('');same([keys.length,keys[0]===keys[1],keys[1]===keys[2]],[3,true,false],'The same purchase is sent again with the same key, a changed one with another');}
  // The destinations chosen by hand are read as well. An entry made meanwhile keeps the focus, and a reload speaks for itself.
  await page.locator('#checkout-edit').click();await calm();await change(nails).click();await calm();await answer(nails,'In den Vorrat').click();await calm();await formAmount.fill('1');await form.locator('[name=unit]').selectOption('g');
  const productURL='**/api/v1/m/pantry/products/'+product.id;
  {const read=await holding(productURL);await form.locator('[name=product_id][data-reference-state=ready]').selectOption(product.id);await read.asked();
   const at=await row(soap).evaluate(el=>{el.querySelector('[data-answer=no_stock]').focus({preventScroll:true});return el.getBoundingClientRect().top;});read.free();await page.locator('#checkout-base').getByText(/^Geprüfte Basismenge/).waitFor();await read.end();
   must(Math.abs(await top(soap)-at)<2,'What is read about a chosen product leaves the row with the focus in place');}
  await form.locator('[name=location_id][data-reference-state=ready]').selectOption(location.id);await calm();
  const refusing=(url=productURL)=>holding(url,route=>route.fulfill({status:503,contentType:'application/json',body:'{"error":"Prüfverbindung unterbrochen"}'}));
  same([(await typing(await refusing(),'1')).slice(0,2),await message.innerText(),await page.locator('#checkout-line-error').isVisible()],[[false,true],'Deine Eingabe wurde während der Prüfung geändert. Erneut prüfen.',false],'An entry while the products and places are read keeps the focus, also when that read is refused');
  {const read=await refusing();await next.click();await read.asked();await page.locator('#checkout-refresh').click();await message.getByText(/^Aktueller Stand geladen/).waitFor();read.free();await idle();await read.end();
   same([(await message.innerText()).startsWith('Aktueller Stand geladen'),await form.isVisible(),await slip.isVisible()],[true,false,false],'A reload meanwhile ends the way to the slip');}
  {const read=await holding(productURL);await impatient(async()=>{await calm();await next.click();await read.asked();await idle();});
   same([await message.innerText(),await focused(message),await slip.isVisible()],['Der aktuelle Stand konnte nicht geladen werden. Deine Eingaben bleiben erhalten.',true,false],'The way to the slip does not wait forever for a product or a place');read.free();await read.end();}
  // What the slip would send for the nails. The purchase is refused, so that nothing is written.
  const wouldSend=async()=>{let sent;const keep=route=>{if(route.request().method()!=='POST')return route.fallback();sent=route.request().postDataJSON();return refuseConfirm(route);};await page.route(comparisonURL,keep);
   await page.locator('[name=receipt_id]').selectOption('none');await confirm();await message.getByText(/Produkt oder Preis wurde geändert/).waitFor();await page.unroute(comparisonURL,keep);await page.locator('#checkout-edit').click();await calm();return sent.lines.find(line=>line.item_id===nails.id);};
  // An answer may come last, although it was asked for first: the one to the choice itself, or one from a way to the slip
  // that failed elsewhere. It is older than what the next way to the slip has read since.
  const placeURL='**/api/v1/m/pantry/locations/'+location.id,lineError=page.locator('#checkout-line-error');let current=product;
  const overtaken=async(ask,text)=>{
   const old=current,late=await holding(productURL,route=>route.fulfill({status:200,contentType:'application/json',body:JSON.stringify(old)}));await ask(late);
   current=await api('/api/v1/m/pantry/products/'+product.id,{method:'PATCH',body:{data:{low_stock_threshold:String(old.version)},version:old.version,generation:pantryGeneration}});
   const place=await holding(placeURL),fresh=page.waitForResponse(response=>response.url().endsWith(product.id)&&response.request().method()==='GET');await calm();await next.click();await dealt(fresh);await place.asked();late.free();await late.end();place.free();await slip.waitFor();await place.end();
   same([current.version>old.version,(await wouldSend()).product_version],[true,current.version],text);};
  await overtaken(async late=>{await calm();await change(nails).click();await calm();await productField.selectOption('');must((await next.innerText()).includes('(noch 1)'),'A product that is taken out of the form again is missing');await productField.selectOption(product.id);await late.asked();},'A late answer to the choice of a product does not replace what was read after it');
  await overtaken(async late=>{const refused=await refusing(placeURL);await calm();await next.click();await late.asked();await refused.asked();refused.free();await lineError.getByText('Prüfverbindung unterbrochen').waitFor();await idle();await refused.end();},'Neither does one from a way to the slip that failed');
  // Leaving asks first while something is entered.
  const leaving=async()=>{let asked=0;const leave=dialog=>{asked++;return dialog.dismiss();},end=page.waitForURL('**/today').catch(()=>{});page.once('dialog',leave);// "No" cancels the navigation, which ends the wait too.
   await page.evaluate(()=>{location.href='/today';});await end;page.off('dialog',leave);return [asked,page.url()===checkoutURL(quick)];};
  same(await leaving(),[1,true],'Leaving the page with unsaved entries asks first');

  // What the server cannot say is said plainly. The answers below are made up in the browser, nothing is written.
  const loaded=()=>page.waitForFunction(()=>!document.querySelector('#checkout-refresh').disabled&&!document.querySelector('#checkout-message').textContent.includes('geladen …'));
  const pretend=async(change,html=text=>text)=>{
   const answerOnce=async route=>{const response=await route.fetch(),body=await response.json();change(body);await route.fulfill({response,body:JSON.stringify(body)});},pageOnce=async route=>{const response=await route.fetch();await route.fulfill({response,body:html(await response.text())});};
   await page.route('**/api/v1/shopping/lists/*/checkout',answerOnce);await page.route('**/m/shopping/lists/*/checkout',pageOnce);
   await page.goto(checkoutURL(quick));await loaded();
   return async()=>{await page.unroute('**/api/v1/shopping/lists/*/checkout',answerOnce);await page.unroute('**/m/shopping/lists/*/checkout',pageOnce);};
  };
  const reloaded=async()=>{await calm();await page.locator('#checkout-refresh').click();await page.waitForFunction(()=>!document.querySelector('#checkout-refresh').disabled);return (await changes.innerText()).match(/Vorschlag: .*/g);};
  const unread=body=>{body.suggestions_unavailable=true;delete body.suggestions;delete body.pantry_generation;};let stop;
  {const alone='Vorschläge aus früheren Einkäufen sind gerade nicht verfügbar. Bitte selbst ausfüllen.';let reads=0;stop=await pretend(body=>{reads++;unread(body);});const first=await message.innerText();await reloaded();
   same([first,await message.innerText(),reads,await editor.isVisible()],[alone,alone,2,true],'Without suggestions the purchase can still be finished, and reading the list again promises none');await stop();}
  // The suggested product is a real one, in an older state than the one it has now.
  const stocked=await api('/api/v1/m/pantry/products/'+fruit.id,{method:'PATCH',body:{data:{low_stock_threshold:'1'},version:fruit.version,generation:pantryGeneration}});
  const invented=body=>{body.suggestions={[nails.id]:{source:'name',decision:'store',last_on:'2026-12-20',quantity:'1.000000',unit:'piece',best_before:false,use_by:false,product:{id:fruit.id,name:fruit.name,unit_code:'piece',integer_quantities:true,version:fruit.version},location:{id:location.id,name:location.name,version:1}}};};
  {let reads=0;stop=await pretend(body=>{invented(body);body.pantry_generation+=1;if(reads++)unread(body);});const left=async()=>[await message.innerText(),await group('filled'),await pressed(nails)],first=await left(),closed=['Der Modulstand hat sich geändert. Seite neu öffnen.',[],[]];await reloaded();
   same([first,await left(),reads],[closed,closed,2],'Suggestions from another state of the pantry module are left out, also when they cannot be read again');await stop();}
  {let replaced=false;stop=await pretend(body=>{body.suggestions={};for(const item of body.items)if(item.id!==nails.id)item.checked_at=null;if(replaced)body.pantry_generation+=1;});await calm();await answer(nails,'In den Vorrat').click();
   await form.locator('[name=product_id][data-reference-state=ready]').selectOption(fruit.id);const read=page.waitForResponse(response=>response.url().endsWith('/locations/'+location.id));await form.locator('[name=location_id][data-reference-state=ready]').selectOption(location.id);await read;
   await formAmount.fill('1');await page.locator('#checkout-base').getByText(/^Geprüfte Basismenge/).waitFor();await calm();await answer(nails,'In den Vorrat').click();same([await pressed(nails),await form.isVisible()],[['In den Vorrat'],true],'The answer that holds already changes nothing when it is pressed again');replaced=true;await calm();await next.click();await idle();
   same([await message.innerText(),await focused(message),await slip.isVisible()],['Der Modulstand hat sich geändert. Seite neu öffnen.',true,false],'Nothing can go into a pantry that was switched or replaced meanwhile');
   await answer(nails,'Nur gekauft').click();await calm();await next.click();await idle();same(await slip.isVisible(),true,'What is not stored can still be finished then');await stop();}
  stop=await pretend(body=>{invented(body);Object.assign(body.suggestions[nails.id],{source:'plan',decision:''});delete body.suggestions[nails.id].location;});same([await group('filled'),await pressed(nails)],[[],[]],'The meal plan names a product but decides nothing');await calm();await answer(nails,'In den Vorrat').click();
  must((await row(nails).innerText()).includes('Aus dem Essensplan')&&await row(nails).locator('.checkout-recognized').count()===0&&await form.isVisible()&&await productField.inputValue()===fruit.id&&await form.locator('[name=location_id]').inputValue()==='','Its product is marked and filled in once the item goes into the pantry, and the missing place is asked for');await stop();
  // An amount the list did not name can be entered in another unit, and the last one brings its own along.
  stop=await pretend(body=>{invented(body);const item=body.items.find(item=>item.id===nails.id);item.quantity=item.unit_code=null;Object.assign(body.suggestions[nails.id],{quantity:'1.500000',unit:'l',product:{id:'00000000-0000-4000-8000-000000000001',name:'Aus einem langen Vorrat',unit_code:'ml',integer_quantities:false,version:1}});});
  {const amount=row(nails).getByLabel('Menge: '+nails.name,{exact:true}),unit=row(nails).getByLabel('Einheit: '+nails.name,{exact:true}),says=()=>row(nails).locator('.checkout-name').innerText(),units=await unit.locator('option').allTextContents();
   await amount.fill('500');await unit.selectOption('ml');const typed=await says();await calm();await row(nails).getByRole('button',{name:'1,5 l wie zuletzt: '+nails.name,exact:true}).click();
   same([units,typed,await says(),await unit.inputValue()],[['ml','l'],nails.name+' 500 ml',nails.name+' 1,5 l','l'],'The unit beside a missing amount counts, and the last amount brings its own along');
   await calm();await change(nails).click();await productField.and(page.locator('[data-reference-state=ready]')).waitFor();same(await productField.evaluate(el=>el.selectedOptions[0]?.textContent),'Aus einem langen Vorrat','A known product stands in the form, also when the selection list does not hold it');await stop();}
  let storedIn=location,offers='all';stop=await pretend(body=>{invented(body);body.suggestions[nails.id].location={id:storedIn.id,name:storedIn.name,version:1};body.suggestions[soap.id]=body.suggestions[nails.id];for(const item of body.items)if(item.id!==nails.id&&(item.id!==soap.id||storedIn===location))item.checked_at=null;if(offers==='none')delete body.suggestions[nails.id];if(offers==='unread')unread(body);});await calm();await change(nails).click();await calm();storedIn=fridge;await next.click();await page.waitForFunction(()=>document.activeElement.id==='checkout-changes');
  same([(await changes.innerText()).match(/(Vorschlag|Einkaufsstatus): .*/g),await form.locator('[name=location_id]').inputValue()],[['Vorschlag: In den Vorrat, '+fruit.name+', '+location.name+' → In den Vorrat, '+fruit.name+', '+fridge.name,'Einkaufsstatus: Offen → Gekauft'],fridge.id],'A suggestion that changed is named before the slip, and the open form follows it');
  const whole='In den Vorrat, '+fruit.name+', '+fridge.name;
  offers='none';same([await reloaded(),await pressed(nails)],[['Vorschlag: '+whole+' → Bitte wählen'],[]],'A suggestion that went away is named');
  offers='all';same([await reloaded(),(await row(nails).innerText()).includes(fridge.name)],[['Vorschlag: Bitte wählen → '+whole],true],'So is one that came');
  offers='unread';{const place=form.locator('[name=location_id]'),fruitURL='**/api/v1/m/pantry/products/'+fruit.id,noPlace='Dieser Lagerort ist archiviert oder gelöscht. Bitte einen anderen auswählen.',noProduct='Dieses Vorratsprodukt ist archiviert oder gelöscht. Bitte ein anderes auswählen.',clear=['false',''];
   const refusal=async(asking,text)=>{const read=await asking;await calm();await next.click();await read.asked();read.free();await lineError.getByText(text,{exact:true}).waitFor();await idle();const state=[await described(productField),await described(place),await focused(productField),await focused(place),await focused(lineError)];await read.end();return state;};
   same([await refusal(holding('**/api/v1/m/pantry/locations/'+fridge.id,async route=>{const response=await route.fetch();await route.fulfill({response,body:JSON.stringify({...await response.json(),archived_at:'2027-01-01T12:00:00Z'})});}),noPlace),
     await refusal(holding(fruitURL,route=>route.fulfill({status:404,contentType:'application/json',body:'{"error":"Nicht gefunden"}'})),noProduct),
     await refusal(holding(fruitURL,route=>route.fulfill({status:404,contentType:'text/plain',body:'404 page not found'})),'Antwort konnte nicht gelesen werden.'),await refusal(refusing(fruitURL),'Prüfverbindung unterbrochen')],
    [[clear,['true',noPlace],false,true,false],[['true',noProduct],clear,true,false,false],[clear,clear,false,false,true],[clear,clear,false,false,true]],'A product or place that is archived or deleted is named at its own field, and any other failure only in the message');}
  await toSlip();const kept=(await page.locator('#checkout-lines').innerText()).includes(fridge.name),sent=await wouldSend();same([kept,sent.product_id,sent.product_version,sent.location_id],[true,fruit.id,stocked.version,fridge.id],'Suggestions that cannot be read again stay as they were, but where they lead is checked before the slip');await toSlip();await page.locator('[name=receipt_id]').selectOption('');
  const day=page.locator('[name=received_on]'),proposed=await day.inputValue();await day.fill('2026-12-24');same(await leaving(),[1,true],'So does a date of the purchase that is the only entry');
  page.once('dialog',dialog=>dialog.accept());await page.evaluate(()=>{location.href='/today';});await page.waitForURL('**/today');await page.goBack();await loaded();
  same([await day.inputValue(),(await leaving())[0]],[proposed,0],'Coming back starts with the day the page proposes, which is no entry');await page.waitForURL('**/today');await stop();
  // A date typed only by half has no value, and the browser reports neither its beginning nor that its last part was
  // cleared. It may not vanish without a word, and a cleared field may not hold anybody up.
  {let reads=0,dated=true;const bought=[nails.id,soap.id,twine.id,added.id];stop=await pretend(body=>{reads++;invented(body);body.suggestions[nails.id].best_before=dated;for(const item of body.items)item.checked_at=bought.includes(item.id)?item.checked_at??body.today+'T12:00:00Z':null;});
   const asked='Datum vollständig eingeben oder leeren.',beside=row(nails).getByLabel('Mindesthaltbar bis: '+nails.name,{exact:true}),date=form.locator('[name=best_before]'),done=page.locator('#checkout-done'),half=input=>input.evaluate(el=>el.validity.badInput);
   // Day and month, or all three parts, as a person presses the keys.
   const begin=async input=>{await next.focus();await input.focus();await page.keyboard.type('1205');},clear=async input=>{await next.focus();await input.focus();for(const key of ['Backspace','Tab','Backspace','Tab','Backspace'])await page.keyboard.press(key);};
   const held=async input=>[await half(input),await focused(input),await described(input)],holds=[true,true,['true',asked]],open=()=>row(nails).locator('#checkout-line').count();
   await calm();await begin(beside);same([await half(beside),await described(beside)],[true,['false','']],'A date is not complained about while somebody types it');
   await change(nails).click();same([await form.isVisible(),await held(beside)],[false,holds],'A half-typed date in the row stays, and the way to the form leads to it');
   await clear(beside);same([await described(beside),await next.innerText()],[['false',''],'Zur nächsten offenen Angabe (noch 3)'],'Cleared part by part it is complained about no longer');
   await calm();await change(nails).click();await calm();await begin(date);await done.click();same([await open(),await held(date)],[1,holds],'"Fertig" leads to a half-typed date instead of closing the form over it');
   await calm();await change(nails).click();same([await open(),await held(date)],[1,holds],'So does "Ändern" in the open row');
   await calm();await answer(soap,'Nur gekauft').click();await calm();await change(soap).click();same([await open(),await held(date)],[1,holds],'"Ändern" in another row leads back to it');
   await calm();await answer(soap,'In den Vorrat').click();same([await pressed(soap),await open(),await half(date),await focused(answer(soap,'In den Vorrat'))],[['In den Vorrat'],1,true,true],'An answer in another row counts and leaves the form where it is');
   await clear(date);same([await open(),await described(date)],[1,['false','']],'What the form said about the date goes with its last part as well');await begin(date);
   await calm();await page.getByRole('button',{name:'Alle nur gekauft',exact:true}).click();same([await pressed(twine),await pressed(added),await open(),await half(date),await described(date)],[['Nur gekauft'],['Nur gekauft'],1,true,['true',asked]],'"Alle nur gekauft" keeps the form with it open');
   await calm();await next.click();same([await open(),await held(date),reads],[1,holds,1],'The way on cannot ask for the product there before the date is settled');
   await reloaded();same([await open(),await half(date),reads],[1,true,2],'A reload keeps it as well');
   await calm();await date.fill('2027-02-03');await done.click();same([await open(),await beside.inputValue(),await described(beside)],[0,'2027-02-03',['false','']],'Once it is complete the form closes and the date counts');
   // Everything else is complete: the way on notices the date before it reads anything.
   await calm();await change(soap).click();await calm();await answer(soap,'Nur gekauft').click();await calm();await done.click();{const amount=row(twine).getByLabel('Menge: '+twine.name,{exact:true});if(await amount.isVisible())await amount.fill('5');}
   await reloaded();await clear(beside);await begin(beside);same([await group('open'),await next.innerText(),await described(beside)],[[],'Weiter zum Prüfzettel',['false','']],'The button at the end does not complain while it is typed either');
   await calm();await next.click();await idle();same([await slip.isVisible(),await held(beside),reads],[false,holds,3],'The way to the slip leads to it at once');
   // A newer purchase may have had no such date. Its field goes then, but not with something in it or under the finger.
   dated=false;await reloaded();same([await group('open'),await beside.isVisible(),await half(beside),await next.innerText()],[[nails.id],true,true,'Zur nächsten offenen Angabe (noch 1)'],'It stays as well when a newer purchase had no such date');
   await clear(beside);const cleared=[await focused(beside),await described(beside),await next.innerText()];await begin(beside);await page.keyboard.type('2027');same([cleared,await focused(beside),await beside.inputValue()],[[true,['false',''],'Weiter zum Prüfzettel'],true,'2027-05-12'],'Its field stays while somebody clears or completes the date');
   await toSlip();const dates=(await page.locator('#checkout-lines').innerText()).includes('Mindesthaltbar bis: 12.05.2027');await page.locator('#checkout-edit').click();same([dates,await beside.isVisible(),(await row(nails).innerText()).includes('haltbar bis 12.05.2027'),reads],[true,false,true,5],'Then it goes, holds nobody up, and the date counts');
   dated=true;await reloaded();
   // A refusal elsewhere that arrives while somebody begins a date waits for its turn.
   await clear(beside);await calm();await change(soap).click();await calm();await answer(soap,'In den Vorrat').click();await productField.and(page.locator('[data-reference-state=ready]')).selectOption(product.id);await form.locator('[name=location_id][data-reference-state=ready]').selectOption(location.id);await formAmount.fill('1');await form.locator('[name=unit]').selectOption('g');await page.locator('#checkout-base').getByText(/^Geprüfte Basismenge/).waitFor();await calm();await change(nails).click();
   {const read=await refusing();await calm();await next.click();await read.asked();await begin(date);read.free();await idle();same([await open(),await held(date)],[1,holds],'A refused product in another row does not take the form away from a date somebody has begun');await read.end();}
   // So does one that is read, and the slip. Begun while the list is still being read, it comes before any product.
   {await clear(date);const read=await holding(productURL);await calm();await next.click();await read.asked();await begin(date);read.free();await idle();same([await open(),await held(date),await slip.isVisible()],[1,holds,false],'The slip does not open over a date somebody has begun meanwhile');await read.end();}
   {await clear(date);const read=await holding(comparisonURL,route=>route.fallback()),later=await holding(productURL);await calm();await next.click();await read.asked();await begin(date);read.free();await idle();same([await open(),await held(date),later.count()],[1,holds,0],'The way on leads to it before it reads the products');await read.end();await later.end();}
   // "Fertig" does not lead to what an item no longer needs that is just being taken off the purchase.
   await clear(date);await calm();await change(soap).click();await calm();await productField.selectOption('');
   {const tick=await holding('**/items/*/actions/check',route=>route.fulfill({status:503,contentType:'application/json',body:'{"error":"Prüfverbindung unterbrochen"}'}),'POST');await answer(soap,'Nicht gekauft').click();await tick.asked();await calm();await done.click();const closed=!await form.isVisible();
    tick.free();await tick.end();await row(soap).getByText('Nicht gespeichert.',{exact:true}).waitFor();same([closed,await form.isVisible()],[true,false],'"Fertig" closes the form while its item is being taken off the purchase');}
   await stop();}
  // A suggestion can come or change while the three answers of a row are in sight. The tick of another item brings the read.
  {let known='';stop=await pretend(body=>{invented(body);if(known)Object.assign(body.suggestions[nails.id],{decision:known,best_before:known==='store'});else body.suggestions={};for(const item of body.items)item.checked_at=[nails.id,soap.id].includes(item.id)?item.checked_at??body.today+'T12:00:00Z':null;});
   const beside=row(nails).getByLabel('Mindesthaltbar bis: '+nails.name,{exact:true}),news=async(decision,meanwhile=async()=>{})=>{const tick=await holding('**/items/*/actions/check',route=>route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({version:soap.version+1})}),'POST');known=decision;await calm();await ticked(async()=>{await answer(soap,'Nicht gekauft').click();await tick.asked();await meanwhile();tick.free();});await tick.end();};
   await news('store');await news('no_stock',()=>beside.focus());same([await beside.isVisible(),await pressed(nails),await focused(answer(nails,'Nur gekauft'))],[false,['Nur gekauft'],true],'The field for a date goes with the pantry and hands on the focus');
   await news('store');await next.focus();await beside.focus();await page.keyboard.type('1205');const begun=await beside.evaluate(el=>el.validity.badInput);await calm();await answer(nails,'Nur gekauft').click();await calm();await change(nails).click();await calm();await answer(nails,'In den Vorrat').click();await calm();await form.locator('[name=best_before]').fill('2027-02-03');await page.locator('#checkout-done').click();
   same([begun,await form.isVisible(),await beside.inputValue(),await described(beside)],[true,false,'2027-02-03',['false','']],'A complete date from the form replaces one that was only begun in the row');await stop();}
  // Somebody else can make an item something else just when the suggestions cannot be read.
  {const other={[soap.id]:{name:name('Kernseife')},[added.id]:{product_id:packed.id},[twine.id]:{replacement_product_id:packed.id}};let later=false;
   stop=await pretend(body=>{invented(body);for(const id of [nails.id,...Object.keys(other)]){const item=body.items.find(item=>item.id===id);item.checked_at??=body.today+'T12:00:00Z';body.suggestions[id]=body.suggestions[nails.id];if(later)Object.assign(item,other[id]);}if(later)unread(body);});
   const led=async()=>{const texts=[];for(const item of [nails,soap,added,twine])texts.push((await row(item).innerText()).includes(location.name));return texts;},first=await led();later=true;await reloaded();
   same([first,await led()],[[true,true,true,true],[true,false,false,false]],'A suggestion that cannot be read again leaves an item that has another name, product or replacement now');
   same(await message.innerText(),'Aktueller Stand geladen. Deine Angaben bleiben erhalten. Neue Vorschläge sind gerade nicht verfügbar.','The page says that the suggestions could not be read again');await stop();}
  stop=await pretend(body=>{body.pantry_generation=0;body.suggestions={};},text=>text.replace(/data-pantry-generation="[^"]*"/,'data-pantry-generation=""').replace('data-pantry-enabled="true"','data-pantry-enabled="false"'));
  same([await group('open'),await group('filled'),(await row(nails).innerText()).includes('Nur gekauft')],[[],[added.id,nails.id,soap.id],true],'Without the pantry module only the amount matters');await calm();await change(nails).click();same(await row(nails).getByRole('group').getByRole('button').allTextContents(),['Nur gekauft','Nicht gekauft'],'Without the pantry module nothing can be stored');await stop();
  {let later=false;stop=await pretend(body=>{if(later){Object.assign(body.list,{name:'Umbenannte Liste',store_id:store.id});body.items.find(item=>item.id===nails.id).assignee_id='00000000-0000-4000-8000-000000000002';}});later=true;await reloaded();const news=await changes.innerText();
   same(['Listenname: '+quick.name+' → Umbenannte Liste','Die Geschäftszuteilung der Liste wurde geändert.','Zuständigkeit geändert.'].map(text=>news.includes(text)),[true,true,true],'Another name or shop of the list and another person for an item are named as well');await stop();}
  stop=await pretend(()=>{},text=>text.replace('data-can-write="true"','data-can-write="false"'));same([await message.innerText(),await editor.isVisible()],['Zum Abschließen ist eine Schreibberechtigung erforderlich.',false],'A reader sees no controls');await stop();
  // The longest list the server allows.
  const size=500;stop=await pretend(body=>{const sample=body.items.find(item=>item.id===nails.id);body.items=Array.from({length:size},(_,n)=>({...sample,id:'00000000-0000-4000-8000-'+String(n).padStart(12,'0'),name:'Artikel '+(n+1)}));body.order=body.items.map(item=>item.id);body.suggestions={};});
  const large=await page.evaluate(async()=>{const start=performance.now();document.querySelector('#checkout-all-bought').click();await new Promise(resolve=>requestAnimationFrame(()=>setTimeout(resolve)));const all=performance.now()-start,answered=document.querySelectorAll('.checkout-row [data-answer=no_stock][aria-pressed=true]').length;await new Promise(resolve=>setTimeout(resolve,450));const pressAt=performance.now();document.querySelector('.checkout-row:nth-child(250) [data-answer=store]').click();await new Promise(resolve=>requestAnimationFrame(()=>setTimeout(resolve)));const press=performance.now()-pressAt,row=document.querySelector('.checkout-row:nth-child(250)');return {rows:document.querySelectorAll('.checkout-row').length,answered,stored:row.querySelector('[data-answer=store]').getAttribute('aria-pressed')==='true'&&Boolean(row.querySelector('#checkout-line')),all,press};});
  report.large=large;must(large.rows===size&&large.answered===size&&large.stored&&large.all<4000&&large.press<1000,'A list of 500 items answers quickly: '+JSON.stringify(large));await stop();

  // Where no item lacked anything there is no panel for it. Two that were bought after all bring its heading with the count
  // and "Alle nur gekauft", and it stays until the items are sorted anew.
  {const later=await create('shopping','lists',{name:name('Abschlussliste ohne Haken')}),put=text=>create('shopping','items',{list_id:later.id,name:name(text),quantity:'1',unit_code:'piece'}),[early,late]=[await put('Zuerst zurückgeholt'),await put('Danach zurückgeholt')],count=page.locator('#checkout-open-count'),all=page.getByRole('button',{name:'Alle nur gekauft',exact:true}),panels=()=>page.locator('.checkout-group:visible').evaluateAll(all=>all.map(el=>el.dataset.group)),seen=async()=>[await panels(),await all.isVisible()],back=item=>ticked(()=>row(item).getByRole('button').click());
   await page.goto(checkoutURL(later));await editor.waitFor();await page.setViewportSize({width:390,height:500});const none=[...await seen(),await message.innerText()];await back(early);const one=await seen();await row(late).evaluate(el=>scrollBy({top:el.getBoundingClientRect().top-200,behavior:'instant'}));await calm();
   const at=await top(late);await back(late);same([none,one,await seen(),await count.innerText(),Math.round(await top(late)-at)],[[['skipped'],false,'Auf der Liste war kein Artikel als gekauft abgehakt.'],[['skipped'],false],[['open','skipped'],true],'Noch 2 offen',0],'Two items bought after all bring the heading with "Alle nur gekauft", also where nothing else lacks an entry, and no row moves');
   await capture('checkout-heading-alone');await all.click();same([await pressed(early),await pressed(late),await focused(page.locator('#checkout-open-title')),await seen(),await count.innerText()],[['Nur gekauft'],['Nur gekauft'],true,[['open','skipped'],false],'Alles ergänzt'],'It answers both, and the heading takes the focus');
   await calm();await answer(early,'Nicht gekauft').scrollIntoViewIfNeeded();const then=await top(early);await ticked(()=>answer(early,'Nicht gekauft').click());same([await panels(),Math.round(await top(early)-then)],[['open','skipped'],0],'The heading stays through the reads that follow, and no other one without an item comes');
   await page.locator('#checkout-refresh').click();await message.getByText(/^Aktueller Stand geladen/).waitFor();same([await panels(),await group('filled'),await group('skipped')],[['filled','skipped'],[late.id],[early.id]],'It goes once the items are sorted anew');
   const [paper,fruits]=[await put('Servietten'),await put('Bananen')];await page.locator('#checkout-refresh').click();await row(fruits).waitFor();const tick=await holding('**/api/v1/m/shopping/items/*/actions/check',undefined,'POST');await calm();
   await ticked(async()=>{await row(paper).getByRole('button').click();await tick.asked();await calm();await row(fruits).getByRole('button').click();await answer(fruits,'Nur gekauft').waitFor();tick.free();});await tick.end();
   same([await panels(),(await row(paper).innerText()).includes('Nur gekauft'),await next.innerText()],[['filled','skipped'],true,'Weiter zum Prüfzettel'],'Two known items bought after all need nothing and bring no heading, although their suggestions come only with the read after the last tick');}

  // A list that others emptied closes the list and the slip.
  const drained=await create('shopping','lists',{name:name('Parallel geleerte Abschlussliste')}),[lone,beside]=[await check(await create('shopping','items',{list_id:drained.id,name:name('Entfernter Entwurf')})),await check(await create('shopping','items',{list_id:drained.id,name:name('Bleibt zuerst stehen')}))];
  await page.goto(checkoutURL(drained));await editor.waitFor();
  // The last but one answer takes "Alle nur gekauft" away. On a narrow phone the button has a line of its own.
  await page.setViewportSize({width:360,height:3000});{const at=await top(lone);await answer(lone,'In den Vorrat').click();await form.waitFor();same([await page.locator('#checkout-all-bought').isVisible(),Math.round(await top(lone)-at)],[false,0],'"Alle nur gekauft" goes with the last but one answer and moves no row');}
  await remove(lone);await page.locator('#checkout-refresh').click();await message.getByText(/^Aktueller Stand geladen/).waitFor();
  same([await group('open'),await form.isVisible(),(await changes.innerText()).includes('Entfernt: '+lone.name),await page.locator('#checkout-all-bought').evaluate(el=>el.hidden)],[[beside.id],false,true,true],'A reload drops an item that others removed, also with its form open');await calm();
  {const after=await create('shopping','items',{list_id:drained.id,name:name('Doch mitgenommen'),quantity:'1',unit_code:'piece'});await page.locator('#checkout-refresh').click();await row(after).waitFor();await page.setViewportSize({width:360,height:500});await row(after).evaluate(el=>scrollBy({top:el.getBoundingClientRect().top-200,behavior:'instant'}));await calm();
   const at=await top(after);await ticked(()=>row(after).getByRole('button').click());same([await page.locator('#checkout-all-bought').isVisible(),Math.round(await top(after)-at)],[true,0],'It comes back above an item that was bought after all, and that row stays in place');
   await calm();await remove(await listItem(after));await page.setViewportSize({width:360,height:3000});}
  // A tick without an answer is settled by the next read that shows it, and it stays an own one. One that failed or never
  // arrived is not taken for it.
  {const put=async text=>check(await create('shopping','items',{list_id:drained.id,name:name(text),quantity:'1',unit_code:'piece'})),mine=await put('Ohne Antwort'),aside=await put('Daneben'),state=row(mine).locator('.row-status'),unsure='Nicht bestätigt. Vielleicht schon gespeichert.';
   const tried=async(handler,button,text)=>{await calm();await page.route('**/api/v1/m/shopping/items/*/actions/check',handler,{times:1});await button.click();await row(mine).getByText(text,{exact:true}).waitFor();await calm();},saved=async route=>{await route.fetch();await route.abort();};
   // Only the second reload compares with a list that knows both items.
   await reloaded();await reloaded();
   const live=page.locator('#checkout-live'),ticks='**/api/v1/m/shopping/items/*/actions/check',wait='Zuerst laufende Änderungen abwarten.',again=button=>button.evaluate(el=>el.click()),posts=[];page.on('request',request=>{if(request.method()==='POST')posts.push(request.url());});
   {const read=await holding(comparisonURL),tick=await holding(ticks,undefined,'POST');let receipts=0;const more=request=>{if(request.url().endsWith('/attachments'))receipts++;};page.on('request',more);
    await calm();await page.locator('#checkout-refresh').click();await read.asked();await answer(mine,'Nicht gekauft').click();await tick.asked();read.free();await read.end();page.off('request',more);
    same([await state.innerText(),receipts],['Wird gespeichert …',0],'A tick ends a reload that is still under way, because what that one brings is older');
    const said=[await live.textContent()];await calm();await again(answer(mine,'Nur gekauft'));said.push(await live.textContent(),...await pressed(mine));await page.locator('#checkout-refresh').click();said.push(await message.innerText());
    await ticked(async()=>{tick.free();});await tick.end();said.push(await live.textContent(),...await pressed(mine));
    same([said,posts.length],[[mine.name+': Wird gespeichert …',wait,wait,mine.name+': als nicht gekauft markiert.','Nicht gekauft'],1],'While a tick is being sent, no other answer and no reload comes in between, and its beginning and end are announced');}
   await reloaded();{const tick=await holding(ticks,undefined,'POST'),back=row(mine).getByRole('button',{name:'Doch gekauft: '+mine.name,exact:true});await calm();await ticked(async()=>{await back.click();await tick.asked();await calm();await again(back);tick.free();});await tick.end();same([posts.length,(await live.textContent())],[2,mine.name+': als gekauft markiert.'],'A second press on "Doch gekauft" sends nothing twice');}
   await reloaded();await tried(saved,answer(mine,'Nicht gekauft'),unsure);
   {const sent=posts.length;await answer(mine,'Nur gekauft').click();same([await focused(row(mine).getByRole('button',{name:'Erneut senden: '+mine.name,exact:true})),await state.innerText(),posts.length-sent],[true,unsure,0],'Another answer cannot replace a tick nobody knows the end of. It leads to the repeat');}
   await patch(await listItem(mine),{sort_order:9});await ticked(()=>answer(aside,'Nicht gekauft').click());let news=await changes.innerText();
   same([await state.isVisible(),await pressed(mine),news.includes('Zwischenzeitlich erneut gespeichert'),news.includes('Einkaufsstatus')],[false,['Nicht gekauft'],true,false],'The next read confirms a tick whose answer got lost, and only what others did to the item since is news');
   await tried(saved,answer(mine,'Nur gekauft'),unsure);await reloaded();
   same([await state.isVisible(),await pressed(mine),await changes.isVisible()],[false,['Nur gekauft'],false],'So does a reload the member asks for, and the answer that came with the tick is kept');
   await calm();await change(mine).click();await tried(route=>route.fulfill({status:503,contentType:'application/json',body:'{"error":"Prüfverbindung unterbrochen"}'}),answer(mine,'Nicht gekauft'),'Nicht gespeichert.');await check(await listItem(mine),false);await ticked(()=>row(aside).getByRole('button').click());news=await changes.innerText();
   same([await state.isVisible(),news.includes('Einkaufsstatus: Gekauft → Offen')],[false,true],'After a tick that certainly failed the same one of somebody else is news');
   await tried(route=>route.abort(),row(mine).getByRole('button'),unsure);await ticked(()=>answer(aside,'Nicht gekauft').click());
   same([await state.isVisible(),await row(mine).getByRole('button',{name:'Erneut senden: '+mine.name,exact:true}).isVisible()],[true,true],'A read that does not show the tick keeps its repeat');
   await reloaded();same([await state.isVisible(),await row(mine).getByRole('button').allTextContents()],[false,['Doch gekauft']],'A reload the member asks for settles it for good');
   await tried(route=>route.fulfill({status:200,contentType:'application/json',body:'{}'}),row(mine).getByRole('button'),unsure);same(await row(mine).getByRole('button',{name:'Erneut senden: '+mine.name,exact:true}).isVisible(),true,'An answer without the new state of the item confirms nothing');await reloaded();
   await calm();for(const item of [mine,aside])await remove(await listItem(item));}
  await answer(beside,'In den Vorrat').click();await form.waitFor();await remove(beside);await page.locator('#checkout-refresh').click();await message.getByText(/keine Positionen mehr/).waitFor();
  must(!await page.locator('#checkout-editor').isVisible()&&!await page.locator('#checkout-review').isVisible()&&!await next.isVisible(),'Empty refresh closes the stale list and its actions');
  const second=await create('shopping','items',{list_id:drained.id,name:name('Vor Abschluss entfernt')});await page.locator('#checkout-refresh').click();await editor.waitFor();await toSlip();await remove(second);await page.locator('#checkout-refresh').click();await message.getByText(/keine Positionen mehr/).waitFor();
  must(!await page.locator('#checkout-review').isVisible()&&!await page.getByRole('button',{name:'Geprüften Einkauf abschließen',exact:true}).isVisible(),'Empty refresh closes stale final confirmation and leaves the list return link');
  must(await page.getByRole('link',{name:'Zur Liste',exact:true}).isVisible(),'Empty review keeps a usable route back to the list');

  // The same list in English, with its own number format.
  await page.goto(checkoutURL(quick));await require('./browser-locale-helper.cjs').setBrowserLocale(page,'en');await editor.waitFor();
  same([await message.innerText(),await page.locator('#checkout-open-title').innerText(),await answer(nails,'Purchased only').count(),await next.innerText()],['Add what is still missing. Next time these items will already be filled in.','Please complete',1,'To the next missing entry (3 left)'],'The page speaks English');
  // A wrong entry is named at once, also while the product is still missing, and shows nowhere as an amount.
  await answer(nails,'To the pantry').click();await form.locator('[name=quantity]').fill('1,500');await form.locator('[name=price]').fill('1.234');await calm();await page.locator('#checkout-wrong').evaluate(el=>el.scrollIntoView({block:'center'}));
  const both=await page.locator('#checkout-wrong').innerText(),facts=await row(nails).locator('.checkout-name').innerText();must(both.includes('“1,500” can mean 1500 pieces or 1.5 pieces')&&both.includes('decimal places')&&facts===nails.name,'English asks about a comma that may group thousands, and the price says what is wrong: '+both+' | '+facts);
  await row(nails).getByRole('button',{name:'Change: '+nails.name,exact:true}).click();await calm();await row(nails).getByRole('button',{name:'Change: '+nails.name,exact:true}).click();same([await form.locator('[name=quantity]').inputValue(),await form.locator('[name=price]').inputValue()],['1,500','1.234'],'An opened form shows a wrong entry as it was typed');await calm();
  await page.evaluate(()=>scrollTo(0,0));must(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),'The English list has no horizontal overflow on a phone');
  await require('./browser-locale-helper.cjs').setBrowserLocale(page);
  must(!report.errors.length,'No checkout JavaScript errors: '+report.errors.join(' '));must(!report.externalRequests.length,'No external checkout requests');report.passed=true;
 }catch(error){report.passed=false;report.failure=String(error);throw error;}
 finally{await fs.writeFile(path.join(output,'browser-report.json'),JSON.stringify(report,null,2));await browser.close();}
 console.log(JSON.stringify({checks:report.checks.length,accessibility:report.accessibility.length,screenshots:report.screenshots.length}));
})().catch(error=>{console.error(error);process.exitCode=1;});
