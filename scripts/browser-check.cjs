const fs = require('node:fs/promises');
const path = require('node:path');
const AxeBuilder=require('@axe-core/playwright').default;
const assertBrandMark=require('./browser-brand-mark.cjs');
let playwright;try{playwright=require('playwright');}catch{playwright=require('C:/Users/admin/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');}
const base=process.env.HOUSEHOLD_BROWSER_URL||'http://localhost:8101';
const target = new URL(base);
if (!['localhost','127.0.0.1','[::1]'].includes(target.hostname) || target.port !== '8101' || target.pathname !== '/') throw Error('Browser checks require the isolated loopback review server on port 8101');
const output=path.resolve(process.env.HOUSEHOLD_BROWSER_OUTPUT || 'outputs/runtime-review');
if(!output.startsWith(path.resolve('outputs')+path.sep))throw Error('Browser evidence must stay within workspace outputs');
const report={checks:[],screenshots:[],externalRequests:[],errors:[],failedResponses:[],accessibility:[],controls:[]};
const must=(value,message)=>{if(!value)throw new Error(message);report.checks.push(message);};
(async()=>{
 await fs.mkdir(output,{recursive:true});
 const executablePath=process.env.CHROME_PATH||(process.platform==='win32'?'C:/Program Files/Google/Chrome/Application/chrome.exe':undefined);
 const browser=await playwright.chromium.launch({headless:true,executablePath,args:['--disable-background-networking','--disable-component-update','--no-first-run']});
 const context=await browser.newContext({viewport:{width:1440,height:1000},colorScheme:'light'});
 await context.route('**/*',route=>{const url=route.request().url();if(/^https?:/.test(url)&&!url.startsWith(base+'/')){report.externalRequests.push(url);return route.abort();}return route.continue();});
 const page=await context.newPage();page.on('pageerror',error=>report.errors.push(String(error)));
 let recipeContextRequests=0,mandatoryRecipeContextRequests=0;
 page.on('request',request=>{const url=new URL(request.url());if(url.origin===target.origin&&url.pathname==='/api/v1/recipes/device-context'){recipeContextRequests++;if(new URL(page.url()).pathname==='/change-password')mandatoryRecipeContextRequests++;}});
 page.on('console',message=>{if(message.type()==='error'&&!message.text().includes('ERR_INTERNET_DISCONNECTED')&&!message.text().includes('Failed to fetch')){const location=message.location();let source='';try{source=new URL(location.url).pathname;}catch{}report.errors.push(message.text()+(source?' ['+source+':'+location.lineNumber+']':''));}});
 page.on('response',response=>{if(response.status()>=400){const url=new URL(response.url());if(url.origin===target.origin)report.failedResponses.push({method:response.request().method(),path:url.pathname,status:response.status()});}});
 async function shot(name){const file=path.join(output,name+'.png');await page.evaluate(()=>scrollTo(0,0));await page.evaluate(()=>document.fonts.ready);await page.screenshot({path:file,fullPage:true,animations:'disabled'});report.screenshots.push(file);}
 async function a11y(name){const result=await new AxeBuilder({page}).withTags(['wcag2a','wcag2aa','wcag21a','wcag21aa']).analyze();report.accessibility.push({name,violations:result.violations.map(v=>({id:v.id,impact:v.impact,nodes:v.nodes.map(n=>n.target)}))});must(!result.violations.length,'Accessibility scan: '+name);}
 async function controlContrast(name,selector){const result=await page.locator(selector).evaluate(element=>{const style=getComputedStyle(element);const light=color=>{const rgb=color.match(/[0-9.]+/g).slice(0,3).map(Number).map(v=>v/255).map(v=>v<=0.04045?v/12.92:((v+0.055)/1.055)**2.4);return rgb[0]*.2126+rgb[1]*.7152+rgb[2]*.0722;};const a=light(style.borderTopColor),b=light(style.backgroundColor);return {border:style.borderTopColor,surface:style.backgroundColor,ratio:(Math.max(a,b)+.05)/(Math.min(a,b)+.05)};});report.controls.push({name,...result});must(result.ratio>=3,'Field boundary contrast >=3:1: '+name);}
 async function brandMarkInThemes(place){const setTheme=theme=>page.evaluate(async theme=>{const {dataset}=document.documentElement,before=dataset.theme;if(theme)dataset.theme=theme;else delete dataset.theme;/* Buttons and links fade to the new colors; a later contrast scan must not see the colors in between. */await Promise.allSettled(document.getAnimations().filter(animation=>animation instanceof CSSTransition).map(transition=>transition.finished));return before;},theme);const before=await setTheme('light');for(const theme of ['light','dark','pink-light','pink-dark']){await setTheme(theme);await assertBrandMark(page,`${place}, ${theme}`,must);}await setTheme(before);}
 async function login(password){await page.goto(base+'/login');await page.locator('[name=username]').fill('bootstrap');await page.locator('[name=password]').fill(password);await Promise.all([page.waitForURL(url=>!url.pathname.endsWith('/login')),page.getByRole('button',{name:/^Anmelden/}).click()]);}
 await page.goto(base+'/login');await shot('01-login-desktop');await a11y('Login');await assertBrandMark(page,'sign-in page',must);await controlContrast('Light password field','[name=password]');
 await login(process.env.HOUSEHOLD_BROWSER_PASSWORD||'Bootstrap testing 1234');
 if(new URL(page.url()).pathname==='/change-password'){await page.waitForLoadState('load');must(mandatoryRecipeContextRequests===0,'Mandatory password change does not start a protected Recipe device request');await page.locator('[name=current]').fill(process.env.HOUSEHOLD_BROWSER_PASSWORD||'Bootstrap testing 1234');await page.locator('[name=next]').fill('Browser review only 1234');await Promise.all([page.waitForURL('**/login'),page.getByRole('button',{name:'Passwort speichern'}).click()]);await login('Browser review only 1234');must(true,'Bootstrap forces password change and fresh login');}
 const bootstrap=await require('./browser-fixtures.cjs')(page);must(bootstrap.modules.length===9,'Nine module descriptors available with independent browser fixtures');await page.waitForLoadState('load');for(let attempt=0;recipeContextRequests===0&&attempt<100;attempt++)await page.waitForTimeout(50);must(recipeContextRequests>0&&mandatoryRecipeContextRequests===0,'Recipe device authority is observed after fresh login, never during mandatory password change');
 await page.goto(base+'/m/shopping/lists');await shot('02-shopping-desktop');await brandMarkInThemes('desktop sidebar');await a11y('Shopping desktop');
 const itemName='Browser Milch '+Date.now();const label='Browser Woche '+Date.now();await page.getByRole('button',{name:'Hinzufügen',exact:true}).click();await page.locator('dialog[open] [name=name]').fill(label);await Promise.all([page.waitForEvent('framenavigated'),page.locator('dialog[open]').getByRole('button',{name:'Speichern',exact:true}).click()]);await page.locator('form.search [name=q]').fill(label);await Promise.all([page.waitForEvent('framenavigated'),page.locator('form.search').getByRole('button',{name:'Suchen',exact:true}).click()]);await page.getByRole('link',{name:new RegExp(label)}).first().click();
 const listURL=page.url();const quick=page.locator('#shopping-quick-add');await quick.locator('[name=name]').fill(itemName);await page.locator('#shopping-details').evaluate(el=>el.open=true);await quick.locator('[name=quantity]').fill('2');await quick.getByRole('button',{name:'Hinzufügen',exact:true}).click();await page.getByRole('button',{name:'Erledigen: '+itemName,exact:true}).waitFor();must(true,'Shopping item created through the quick form');await page.goto(base+'/m/shopping/items?q='+encodeURIComponent(itemName));
 const itemLink=page.locator('.record-main').filter({hasText:itemName}).first();const itemURL=base+await itemLink.getAttribute('href');
 const checkButton=page.getByRole('button',{name:'Erledigen: '+itemName,exact:true});await checkButton.focus();
 await Promise.all([page.waitForEvent('framenavigated'),page.keyboard.press('Space')]);await page.waitForLoadState('load');await page.getByRole('button',{name:'Wieder öffnen: '+itemName,exact:true}).waitFor();must(true,'Shopping checkbox persists and offers inverse action');
 await page.waitForFunction(name=>document.activeElement?.getAttribute('aria-label')==='Wieder öffnen: '+name,itemName,{timeout:5000});must(true,'Keyboard focus returns to changed shopping item after reload');
 await page.getByRole('button',{name:'Rückgängig',exact:true}).focus();await Promise.all([page.waitForEvent('framenavigated'),page.keyboard.press('Enter')]);
 await page.waitForFunction(name=>document.activeElement?.getAttribute('aria-label')==='Erledigen: '+name,itemName,{timeout:5000});must(true,'Keyboard undo persists and returns focus to the same item');
 await page.goto(listURL);await page.getByRole('button',{name:'Erledigen: '+itemName,exact:true}).waitFor();must(await page.getByText(itemName,{exact:true}).count()>0,'List detail displays related items');await shot('03-list-detail-desktop');
 // Appearance has one control, in the account tray (F-N26); the settings form keeps offline consent.
 const appearance=async mode=>{await page.locator('.navigation-trigger').click();await page.locator('#appearance-form [name=family]').selectOption('ocean');await page.locator('#appearance-form [name=mode][value='+mode+']').check();await page.locator('#appearance-form button.primary').click();await page.locator('#appearance-status',{hasText:'Darstellung gespeichert.'}).waitFor();};
 await page.goto(base+'/settings');must(await page.locator('#preferences [name=theme]').count()===0,'Settings has no second appearance control');await page.locator('#preferences [name=offline]').check();await page.getByRole('button',{name:'Geräteeinstellungen speichern'}).click();await page.getByText('Geräteeinstellungen gespeichert.',{exact:true}).waitFor();await appearance('dark');await page.setViewportSize({width:390,height:844});await controlContrast('Dark appearance select in the account tray','#appearance-form [name=family]');await page.locator('#more-dialog .tray-close').click();await shot('04-settings-mobile-dark');await a11y('Dark mobile settings');await page.locator('.navigation-trigger').click();await page.locator('.settings-nav a[href="/settings/modules"]').click();const moduleLinks=await page.locator('.module-card a').evaluateAll(links=>links.map(a=>({width:a.getBoundingClientRect().width,height:a.getBoundingClientRect().height})));must(moduleLinks.length===9&&moduleLinks.every(link=>link.width>=44&&link.height>=44),'All nine module open links meet 44px targets');await page.locator('.navigation-trigger').click();await page.locator('.settings-nav a[href="/settings"]').click();const mobileModuleIDs=await page.locator('.mobile-nav a[data-module-id]:visible').evaluateAll(links=>links.map(link=>link.dataset.moduleId).sort());const enabledModuleIDs=bootstrap.modules.filter(module=>bootstrap.states[module.id].state==='enabled').map(module=>module.id).sort();must(mobileModuleIDs.length===9&&JSON.stringify(mobileModuleIDs)===JSON.stringify(enabledModuleIDs),'Mobile navigation retains exactly all nine enabled module destinations');must(await page.locator('.mobile-nav a[data-home-link][href="/"]:visible').count()===1&&await page.locator('.mobile-nav a:visible').count()===10,'Mobile navigation includes one Today destination beside the nine modules');must(await page.locator('.mobile-nav .more-button').count()===0,'Module rail has no settings-menu shortcut');await page.locator('.navigation-trigger').click();must(await page.locator('#more-dialog a').count()===9,'Navigation tray exposes nine independent settings destinations');await page.locator('#more-dialog [data-close]').click();
 await appearance('light');await page.locator('#more-dialog .tray-close').click();for(const path of ['/','/settings','/m/recipes/recipes','/m/shopping/items']){await page.goto(base+path);await brandMarkInThemes(`phone header on ${path}`);}await shot('05-shopping-mobile');const targets=await page.locator('.list-toolbar>.button,.record-row .icon-button').evaluateAll(elements=>elements.map(e=>({width:e.getBoundingClientRect().width,height:e.getBoundingClientRect().height})));must(targets.length&&targets.every(target=>target.width>=44&&target.height>=44),'Mobile CSV and detail controls meet 44px targets');
 const modulePaths=bootstrap.modules.flatMap(m=>m.entities.map(e=>'/m/'+m.id+'/'+e.id));
 for(const pathname of [...modulePaths,'/settings/security','/settings/users','/notifications','/search?q=Browser','/m/fuel/reports','/m/pantry/reports','/m/expenses/reports','/m/meters/reports']){
   await page.goto(base+pathname);await page.waitForLoadState('networkidle');
   const quality=await page.evaluate(()=>({overflow:document.documentElement.scrollWidth>innerWidth+1,missingLabels:[...document.querySelectorAll('input:not([type=hidden]),select,textarea')].filter(input=>!input.labels?.length&&!input.getAttribute('aria-label')).map(input=>input.name),closed:document.documentElement.outerHTML.endsWith('</html>')}));
   must(!quality.overflow,'No mobile overflow: '+pathname);must(!quality.missingLabels.length,'Form labels present: '+pathname);
 }
 await page.goto(base+'/m/recipes/recipes');const recipe=page.locator('.record-main').first();if(await recipe.count()){await recipe.click();await shot('06-recipe-mobile');}
 await page.goto(base+'/m/fuel/reports');await page.waitForLoadState('networkidle');await shot('07-fuel-report-mobile');must(await page.getByRole('columnheader',{name:'Fahrzeug',exact:true}).count()>0,'Fuel report shows vehicle identity');must(await page.getByRole('columnheader',{name:'Kilometerzähler',exact:true}).count()>0,'Fuel report shows odometer series');let meterSummaryRequests=0;const countMeterSummary=request=>{if(new URL(request.url()).pathname==='/api/v1/m/meters/reports/summary')meterSummaryRequests++;};page.on('request',countMeterSummary);await page.goto(base+'/m/meters/reports');await page.waitForLoadState('networkidle');page.off('request',countMeterSummary);const meterRetired=page.locator('.notice').filter({hasText:'Die bisherige Zählerauswertung ist eingestellt.'});must(await meterRetired.count()===1&&await meterRetired.getByRole('link',{name:'Verbrauch, Kosten & Vergleich öffnen',exact:true}).getAttribute('href')==='/m/meters/workspace/costs','Meter report names its retirement and links to the Energy consumption view');must(await page.locator('#report').count()===0&&meterSummaryRequests===0,'Meter report asks for no retired consumption summary');await shot('11-meter-report-mobile');await Promise.all([page.waitForURL(url=>url.pathname==='/m/meters/workspace/costs'),meterRetired.getByRole('link',{name:'Verbrauch, Kosten & Vergleich öffnen',exact:true}).click()]);must(true,'Meter report link opens the Energy consumption view');
 const destinationName='Vorratsliste '+Date.now();const destination=await page.evaluate(async({name,generation})=>{const csrf=document.querySelector('meta[name="csrf-token"]').content;const response=await fetch('/api/v1/m/shopping/lists',{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf,'Idempotency-Key':crypto.randomUUID()},body:JSON.stringify({data:{name},generation})});if(!response.ok)throw Error('Offline destination fixture failed');return response.json();},{name:destinationName,generation:bootstrap.states.shopping.generation});await page.goto(itemURL);await page.locator('form[data-method=PATCH] [name=list_id]').selectOption(destination.id);await page.locator('form[data-method=PATCH] [name=name]').fill('Offline Milch');await context.setOffline(true);await page.locator('form[data-method=PATCH]').getByRole('button',{name:'Änderungen speichern'}).click();await page.getByText('Änderung vorgemerkt. Nach Verbindung in den Einstellungen prüfen.',{exact:true}).waitFor();must(true,'Offline edit queues only after explicit device opt-in');await shot('08-offline-draft-mobile');await context.setOffline(false);await page.goto(base+'/settings');await page.getByRole('button',{name:'Wartende Änderungen prüfen'}).click();await page.getByRole('button',{name:'Geprüft übertragen',exact:true}).waitFor();const reviewText=await page.locator('.queue-entry').innerText();must(reviewText.includes('Artikel')&&reviewText.includes(itemName)&&reviewText.includes('Offline Milch')&&reviewText.includes(destinationName),'Offline review names the action, record and reference');must(!reviewText.includes('/api/v1/')&&!reviewText.includes('list_id')&&!reviewText.includes(destination.id),'Offline review hides endpoint, field keys and UUIDs');await shot('10-offline-review-mobile');await page.getByRole('button',{name:'Geprüft übertragen',exact:true}).click();await page.getByText('Änderung übernommen.',{exact:true}).waitFor();await page.goto(itemURL);must(await page.locator('[name=name]').inputValue()==='Offline Milch','Reviewed offline edit replays with version and idempotency checks');
 // Generic record date-time fields show household wall-clock time on a device in another zone, and an untouched field keeps its stored instant.
 {
  const zoned=await browser.newContext({viewport:{width:1440,height:1000},colorScheme:'light',timezoneId:'America/New_York',storageState:await context.storageState()});
  await zoned.route('**/*',route=>{const url=route.request().url();if(/^https?:/.test(url)&&!url.startsWith(base+'/')){report.externalRequests.push(url);return route.abort();}return route.continue();});
  const zonedPage=await zoned.newPage();zonedPage.on('pageerror',error=>report.errors.push(String(error)));
  await zonedPage.goto(base+'/m/meters/readings');
  const reading=await zonedPage.evaluate(async stamp=>{
   const csrf=document.querySelector('meta[name="csrf-token"]').content,generation=(await fetch('/api/v1/core/bootstrap').then(r=>r.json())).states.meters.generation;
   const create=async(entity,data)=>{const response=await fetch('/api/v1/m/meters/'+entity,{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf,'Idempotency-Key':crypto.randomUUID()},body:JSON.stringify({data,generation})});if(!response.ok)throw Error('Meter fixture failed: '+entity+' '+response.status);return response.json();};
   const meter=await create('meters',{name:'Zeitzonen-Zähler '+stamp,unit_code:'kWh'}),device=await create('devices',{meter_id:meter.id,serial_number:'TZ-'+stamp,installed_on:'2026-01-01',initial_reading:'0'});
   return create('readings',{device_id:device.id,measured_at:'2026-01-15T07:08:09Z',value:'455',kind:'actual',note:'Zeitzonenprüfung'});
  },Date.now());
  const form=zonedPage.locator('form[data-method=PATCH]'),field=form.locator('[name=measured_at]');
  const stored=async()=>{const response=await zoned.request.get(base+'/api/v1/m/meters/readings/'+reading.id,{headers:{Accept:'application/json'}});if(!response.ok())throw Error('Reading not readable: '+response.status());return response.json();};
  const save=()=>Promise.all([zonedPage.waitForEvent('framenavigated'),form.getByRole('button',{name:'Änderungen speichern'}).click()]);
  await zonedPage.goto(base+'/m/meters/readings/'+reading.id);
  must(await field.inputValue()==='2026-01-15T08:08','Record edit shows the stored reading as household wall-clock time on a device in another zone');
  must(await form.getByText('Haushaltszeitzone: Europe/Vienna',{exact:true}).isVisible(),'A device in another zone is told which zone the time field uses');
  await form.locator('[name=note]').fill('Nur die Notiz geändert');await save();
  await zonedPage.getByText('Änderungen gespeichert.',{exact:true}).waitFor();must(true,'A saved record edit confirms the save after the reload');
  let current=await stored();must(Date.parse(current.measured_at)===Date.parse('2026-01-15T07:08:09Z')&&current.note==='Nur die Notiz geändert','A note-only save keeps the exact stored instant, seconds included');
  must(await field.inputValue()==='2026-01-15T08:08','The time field is still filled after the save');
  await field.fill('2026-01-15T09:30');await save();await zonedPage.getByText('Änderungen gespeichert.',{exact:true}).waitFor();
  current=await stored();must(Date.parse(current.measured_at)===Date.parse('2026-01-15T08:30:00Z'),'An edited time is read as household wall-clock time, not device time');
  await zoned.close();
 }
 // Several offline creates from one open page: every queued create keeps its own idempotency key and an identical resubmit is not queued twice.
 const queueEntries=()=>page.evaluate(()=>new Promise((resolve,reject)=>{const open=indexedDB.open('household-offline',1);open.onerror=()=>reject(open.error);open.onsuccess=()=>{const db=open.result,tx=db.transaction('queue'),rows=tx.objectStore('queue').getAll();tx.oncomplete=()=>{db.close();resolve(rows.result.map(entry=>({key:entry.key,url:entry.url,method:entry.method,name:entry.body?.data?.name})));};tx.onerror=()=>reject(tx.error);};}));
 const waitForQueue=async count=>{for(let attempt=0;attempt<100&&(await queueEntries()).length!==count;attempt++)await page.waitForTimeout(50);return queueEntries();};
 const offlineStores=['Offline Laden A '+Date.now(),'Offline Laden B '+Date.now()],emptyDrafts=[];
 await page.goto(base+'/m/shopping/stores');must((await queueEntries()).length===0,'Offline create check starts without pending changes');await context.setOffline(true);
 for(const [index,name] of offlineStores.entries()){await page.getByRole('button',{name:'Hinzufügen',exact:true}).click();await page.locator('#create-dialog [name=name]').fill(name);await page.locator('#create-dialog').getByRole('button',{name:'Speichern',exact:true}).click();await waitForQueue(index+1);await page.locator('#create-dialog').waitFor({state:'hidden'});emptyDrafts.push(await page.locator('#create-dialog [name=name]').inputValue()==='');}
 let queuedCreates=await queueEntries();
 must(queuedCreates.length===2&&new Set(queuedCreates.map(entry=>entry.key)).size===2&&JSON.stringify(queuedCreates.map(entry=>entry.name).sort())===JSON.stringify([...offlineStores].sort())&&queuedCreates.every(entry=>entry.method==='POST'&&entry.url==='/api/v1/m/shopping/stores'),'Two offline creates from one page stay two queue entries with their own idempotency keys');
 must(emptyDrafts.length===2&&emptyDrafts.every(Boolean),'Each queued offline create closes the dialog and starts the next draft empty');
 await page.getByRole('button',{name:'Hinzufügen',exact:true}).click();await page.locator('#create-dialog [name=name]').fill(offlineStores[1]);await page.locator('#create-dialog').getByRole('button',{name:'Speichern',exact:true}).click();await page.getByText('Diese Änderung ist bereits vorgemerkt. Nach Verbindung in den Einstellungen prüfen.',{exact:true}).waitFor();
 queuedCreates=await queueEntries();must(queuedCreates.length===2,'An identical offline resubmit is not queued twice');
 await context.setOffline(false);await page.goto(base+'/settings');await page.getByRole('button',{name:'Wartende Änderungen prüfen'}).click();
 for(let remaining=2;remaining>0;remaining--){await page.getByRole('button',{name:'Geprüft übertragen',exact:true}).first().click();must((await waitForQueue(remaining-1)).length===remaining-1,'Reviewed offline create replays under its own key: '+(3-remaining));}
 for(const name of offlineStores){const response=await context.request.get(base+'/api/v1/m/shopping/stores?q='+encodeURIComponent(name),{headers:{Accept:'application/json'}});const records=response.ok()?(await response.json()).records:[];must(records.filter(record=>record.name===name).length===1,'Replayed offline create exists exactly once: '+name);}
 // Two offline saves of one edit form: the later save replaces the queued earlier one, which could never apply after it, and replays without a conflict.
 const offlineEdits=['Offline Änderung A '+Date.now(),'Offline Änderung B '+Date.now()],editForm=page.locator('form[data-method=PATCH]');
 await page.goto(itemURL);must((await queueEntries()).length===0,'Offline edit check starts without pending changes');await context.setOffline(true);
 for(const name of offlineEdits){await editForm.locator('[name=name]').fill(name);await editForm.getByRole('button',{name:'Änderungen speichern'}).click();for(let attempt=0;attempt<100&&!(await queueEntries()).some(entry=>entry.name===name);attempt++)await page.waitForTimeout(50);}
 let queuedEdits=await queueEntries();for(let attempt=0;attempt<100&&!(queuedEdits.length===1&&queuedEdits[0].name===offlineEdits[1]);attempt++){await page.waitForTimeout(50);queuedEdits=await queueEntries();}must(queuedEdits.length===1&&queuedEdits[0].method==='PATCH'&&queuedEdits[0].name===offlineEdits[1],'A second offline save of one edit form replaces its queued first save');
 await context.setOffline(false);await page.goto(base+'/settings');await page.getByRole('button',{name:'Wartende Änderungen prüfen'}).click();await page.getByRole('button',{name:'Geprüft übertragen',exact:true}).click();
 must((await waitForQueue(0)).length===0,'The replacing offline edit replays without a conflict');await page.goto(itemURL);must(await editForm.locator('[name=name]').inputValue()===offlineEdits[1],'The final offline edit is saved');
 // Separate drafts of one record stay queued for review: an edit saved offline in another tab and an entry queued before drafts were named are not replaced.
 {
  const stamp=Date.now(),first='Erste Fassung '+stamp,other='Anderer Tab '+stamp,second='Zweite Fassung '+stamp,tab=await context.newPage();tab.on('pageerror',error=>report.errors.push(String(error)));
  const queuedNames=async()=>JSON.stringify((await queueEntries()).map(entry=>entry.name).sort());
  const saveOffline=async(target,name)=>{const form=target.locator('form[data-method=PATCH]');await form.locator('[name=name]').fill(name);await form.getByRole('button',{name:'Änderungen speichern'}).click();for(let attempt=0;attempt<100&&!(await queueEntries()).some(entry=>entry.name===name);attempt++)await page.waitForTimeout(50);};
  await page.goto(itemURL);await tab.goto(itemURL);must((await queueEntries()).length===0,'Separate draft check starts without pending changes');await context.setOffline(true);
  await saveOffline(page,first);await saveOffline(tab,other);
  must(await queuedNames()===JSON.stringify([first,other].sort()),'An offline edit of the same record in another tab keeps the first tab\'s queued edit');
  // The previous version queued its entries without a draft.
  await page.evaluate(name=>new Promise((resolve,reject)=>{const open=indexedDB.open('household-offline',1);open.onerror=()=>reject(open.error);open.onsuccess=()=>{const db=open.result,tx=db.transaction('queue','readwrite'),store=tx.objectStore('queue'),rows=store.getAll();rows.onsuccess=()=>{for(const entry of rows.result)if(entry.body?.data?.name===name){delete entry.draft;store.put(entry);}};tx.oncomplete=()=>{db.close();resolve();};tx.onerror=()=>reject(tx.error);};}),first);
  await saveOffline(page,second);
  must(await queuedNames()===JSON.stringify([first,other,second].sort()),'An offline save does not replace an entry queued before drafts were named');
  await context.setOffline(false);await tab.close();
  await page.evaluate(()=>new Promise((resolve,reject)=>{const open=indexedDB.open('household-offline',1);open.onerror=()=>reject(open.error);open.onsuccess=()=>{const db=open.result,tx=db.transaction('queue','readwrite');tx.objectStore('queue').clear();tx.oncomplete=()=>{db.close();resolve();};tx.onerror=()=>reject(tx.error);};}));
 }
 // An open review does not send an edit that a later offline save of the same form replaced, and the replacing edit still replays.
 {
  const stamp=Date.now(),stale='Geprüfte Fassung '+stamp,final='Spätere Fassung '+stamp,review=await context.newPage();review.on('pageerror',error=>report.errors.push(String(error)));
  await page.goto(itemURL);const saved=await editForm.locator('[name=name]').inputValue();must((await queueEntries()).length===0,'Stale review check starts without pending changes');
  await context.setOffline(true);await editForm.locator('[name=name]').fill(stale);await editForm.getByRole('button',{name:'Änderungen speichern'}).click();await waitForQueue(1);
  await context.setOffline(false);await review.goto(base+'/settings');await review.getByRole('button',{name:'Wartende Änderungen prüfen'}).click();const staleEntry=review.locator('.queue-entry').filter({hasText:stale});await staleEntry.waitFor();
  await context.setOffline(true);await editForm.locator('[name=name]').fill(final);await editForm.getByRole('button',{name:'Änderungen speichern'}).click();for(let attempt=0;attempt<100&&!(await queueEntries()).some(entry=>entry.name===final);attempt++)await page.waitForTimeout(50);
  must(JSON.stringify((await queueEntries()).map(entry=>entry.name))===JSON.stringify([final]),'A later offline save of the same form replaces the entry under review');
  await context.setOffline(false);await staleEntry.getByRole('button',{name:'Geprüft übertragen',exact:true}).click();
  const note=staleEntry.getByText('Dieser Eintrag wurde inzwischen ersetzt oder verworfen und wird nicht übertragen. Lade die wartenden Änderungen neu.',{exact:true});
  for(let attempt=0;attempt<100&&!(await note.count())&&await staleEntry.count();attempt++)await review.waitForTimeout(50);
  must(await note.count()===1,'An open review refuses to send an edit that a later offline save replaced');
  await page.goto(itemURL);must(await editForm.locator('[name=name]').inputValue()===saved,'The refused review sent nothing');
  await review.getByRole('button',{name:'Wartende Änderungen prüfen'}).click();await review.locator('.queue-entry').filter({hasText:final}).getByRole('button',{name:'Geprüft übertragen',exact:true}).click();
  must((await waitForQueue(0)).length===0,'The replacing edit replays after the refused one');await page.goto(itemURL);must(await editForm.locator('[name=name]').inputValue()===final,'The replacing edit is saved');
  await review.close();
 }
 // Two reviews of one entry: while one sends it, the other can neither discard nor send it, and a later offline save of the same form queues a separate entry. A failed send keeps the entry, and the send of a closed tab ends with it, so the entry stays discardable.
 {
  const stamp=Date.now(),reviewed='Doppelt geprüft '+stamp,later='Nach dem Fehlschlag '+stamp,first=await context.newPage(),second=await context.newPage();
  for(const tab of [first,second])tab.on('pageerror',error=>report.errors.push(String(error)));
  await page.goto(itemURL);must((await queueEntries()).length===0,'Parallel review check starts without pending changes');const before=await editForm.locator('[name=name]').inputValue();
  await context.setOffline(true);await editForm.locator('[name=name]').fill(reviewed);await editForm.getByRole('button',{name:'Änderungen speichern'}).click();const [queued]=await waitForQueue(1);await context.setOffline(false);
  const isEntry=url=>url.pathname===queued.url,gates=[];let firstSends=0;
  // The first PATCH of the second tab waits until the check opens its gate and then fails. Its later PATCH goes to a local listener that never
  // answers: closing the tab interrupts that send, and the browser cannot release it to the app server as the tab closes. The first tab counts its PATCH requests.
  const held=new Set();let heldSends=0,secondSends=0;const hole=require('node:net').createServer(socket=>{held.add(socket);socket.unref();socket.on('error',()=>{});socket.on('close',()=>held.delete(socket));let start='';const read=chunk=>{start+=chunk.toString('latin1');if(start.length<6)return;socket.off('data',read);if(start.startsWith('PATCH '))heldSends++;};socket.on('data',read);});
  await new Promise((resolve,reject)=>{hole.once('error',reject);hole.listen(0,'127.0.0.1',resolve);});hole.unref();
  await second.route(isEntry,async route=>{if(route.request().method()!=='PATCH')return route.continue().catch(()=>{});if(secondSends++){const away=new URL(route.request().url());away.host='127.0.0.1:'+hole.address().port;return route.continue({url:away.href}).catch(()=>{});}await new Promise(resolve=>gates.push(resolve));await route.abort('failed').catch(()=>{});});
  await first.route(isEntry,route=>{if(route.request().method()!=='PATCH')return route.continue();firstSends++;return route.abort('failed');});
  for(const tab of [first,second]){await tab.goto(base+'/settings');await tab.getByRole('button',{name:'Wartende Änderungen prüfen'}).click();await tab.locator('.queue-entry').filter({hasText:reviewed}).waitFor();}
  const pending=second.locator('.queue-entry').filter({hasText:reviewed}),other=first.locator('.queue-entry').filter({hasText:reviewed});
  const pendingSend=pending.getByRole('button',{name:'Geprüft übertragen',exact:true}),pendingDiscard=pending.getByRole('button',{name:'Verwerfen',exact:true}),otherSend=other.getByRole('button',{name:'Geprüft übertragen',exact:true}),otherDiscard=other.getByRole('button',{name:'Verwerfen',exact:true});
  const busy='Dieser Eintrag wird gerade an anderer Stelle übertragen oder verworfen. Lade die wartenden Änderungen neu, sobald das abgeschlossen ist.',firstToast=first.locator('#toast');
  const answered=async()=>{for(let attempt=0;attempt<100&&(await firstToast.textContent())!==busy&&await other.count();attempt++)await first.waitForTimeout(50);return (await firstToast.textContent())===busy;};
  let sent=second.waitForRequest(request=>request.method()==='PATCH'&&isEntry(new URL(request.url())));
  const lockedAtClick=await pending.evaluate(article=>{const buttons=[...article.querySelectorAll('button')],send=buttons.find(button=>button.textContent.trim()==='Geprüft übertragen'),discard=buttons.find(button=>button.textContent.trim()==='Verwerfen');send.click();return discard.disabled;});await sent;
  await sent;must(lockedAtClick,'Discard is locked as soon as its send starts, before the send has claimed the entry');
  await otherDiscard.click();
  must(await answered()&&await other.count()===1&&(await queueEntries()).some(entry=>entry.name===reviewed)&&await otherDiscard.isEnabled(),'Another review cannot discard an entry while its send runs, and says so');
  await firstToast.evaluate(box=>{box.textContent='';});await otherSend.click();
  must(await answered()&&firstSends===0&&await otherSend.isEnabled()&&await otherDiscard.isEnabled(),'Another review does not send an entry while its send runs');
  await context.setOffline(true);await editForm.locator('[name=name]').fill(later);await editForm.getByRole('button',{name:'Änderungen speichern'}).click();for(let attempt=0;attempt<100&&!(await queueEntries()).some(entry=>entry.name===later);attempt++)await page.waitForTimeout(50);
  must(JSON.stringify((await queueEntries()).map(entry=>entry.name).sort())===JSON.stringify([reviewed,later].sort()),'A pending send keeps its claim, so a later offline save queues a separate entry');
  must(await pendingDiscard.isDisabled(),'Discard waits while its own send runs');
  await context.setOffline(false);gates.shift()();
  for(let attempt=0;attempt<200&&await pendingSend.isDisabled();attempt++)await second.waitForTimeout(50);
  must(await pendingSend.isEnabled()&&await pendingDiscard.isEnabled()&&(await queueEntries()).some(entry=>entry.name===reviewed),'A failed send keeps the entry and returns Send and Discard');
  sent=second.waitForRequest(request=>request.method()==='PATCH'&&isEntry(new URL(request.url())));await pendingSend.click();await sent;
  for(let attempt=0;attempt<100&&!heldSends;attempt++)await second.waitForTimeout(50);must(heldSends===1,'The interrupted send is under way and held where it cannot reach the app');
  await second.close();
  let discarded=false;for(let attempt=0;attempt<20&&!discarded;attempt++){await firstToast.evaluate(box=>{box.textContent='';});await otherDiscard.click();for(let wait=0;wait<40&&await other.count()&&(await firstToast.textContent())!==busy;wait++)await first.waitForTimeout(50);discarded=!(await other.count());if(!discarded)await first.waitForTimeout(100);}
  for(const open of gates.splice(0))open();
  must(discarded&&JSON.stringify((await queueEntries()).map(entry=>entry.name))===JSON.stringify([later]),'Closing the tab of a pending send ends it, so another review can discard the entry');
  await page.goto(itemURL);must(await editForm.locator('[name=name]').inputValue()===before,'The failed and the interrupted send saved nothing');for(const socket of held)socket.destroy();hole.close();
  await page.evaluate(()=>new Promise((resolve,reject)=>{const open=indexedDB.open('household-offline',1);open.onerror=()=>reject(open.error);open.onsuccess=()=>{const db=open.result,tx=db.transaction('queue','readwrite');tx.objectStore('queue').clear();tx.oncomplete=()=>{db.close();resolve();};tx.onerror=()=>reject(tx.error);};}));
  must((await queueEntries()).length===0,'Parallel review check leaves no pending changes');
  await first.close();
 }
 // A send that gets no answer ends after its time limit: the entry stays queued with Send and Discard back, and its lock is released, so another review can discard it.
 {
  const stamp=Date.now(),reviewed='Ohne Antwort '+stamp,silent=await context.newPage(),other=await context.newPage(),held=[];
  for(const tab of [silent,other])tab.on('pageerror',error=>report.errors.push(String(error)));
  await page.goto(itemURL);must((await queueEntries()).length===0,'Unanswered send check starts without pending changes');const before=await editForm.locator('[name=name]').inputValue();
  await context.setOffline(true);await editForm.locator('[name=name]').fill(reviewed);await editForm.getByRole('button',{name:'Änderungen speichern'}).click();const [queued]=await waitForQueue(1);await context.setOffline(false);
  const isEntry=url=>url.pathname===queued.url;
  // The silent tab's PATCH gets no answer until the check ends. Its clock is fake, so the time limit passes at once.
  await silent.route(isEntry,async route=>{if(route.request().method()!=='PATCH')return route.continue().catch(()=>{});await new Promise(resolve=>held.push(resolve));await route.abort('failed').catch(()=>{});});
  await silent.clock.install();
  for(const tab of [silent,other]){await tab.goto(base+'/settings');await tab.getByRole('button',{name:'Wartende Änderungen prüfen'}).click();await tab.locator('.queue-entry').filter({hasText:reviewed}).waitFor();}
  const entry=silent.locator('.queue-entry').filter({hasText:reviewed}),send=entry.getByRole('button',{name:'Geprüft übertragen',exact:true}),discard=entry.getByRole('button',{name:'Verwerfen',exact:true});
  const sent=silent.waitForRequest(request=>request.method()==='PATCH'&&isEntry(new URL(request.url())));await send.click();await sent;
  await silent.clock.fastForward(40000);
  must(await send.isDisabled()&&await discard.isDisabled()&&(await queueEntries()).some(item=>item.name===reviewed),'A send without an answer keeps its entry locked while it waits');
  await silent.clock.fastForward(6000);
  for(let attempt=0;attempt<100&&await send.isDisabled();attempt++)await silent.waitForTimeout(50);
  must(await send.isEnabled()&&await discard.isEnabled()&&(await silent.locator('#toast').textContent())==='Der Server hat nicht innerhalb von 45 Sekunden geantwortet. · Eintrag bleibt zur Prüfung erhalten.'&&(await queueEntries()).some(item=>item.name===reviewed),'A send without an answer ends after 45 seconds, keeps the entry and returns Send and Discard');
  const otherEntry=other.locator('.queue-entry').filter({hasText:reviewed});await otherEntry.getByRole('button',{name:'Verwerfen',exact:true}).click();
  for(let attempt=0;attempt<100&&await otherEntry.count();attempt++)await other.waitForTimeout(50);
  must(!(await otherEntry.count())&&(await queueEntries()).length===0,'The ended send releases the entry, so another review can discard it');
  for(const open of held.splice(0))open();
  await page.goto(itemURL);must(await editForm.locator('[name=name]').inputValue()===before,'The unanswered send saved nothing');
  await silent.close();await other.close();
 }
 // A send whose answer stops after a successful status ends after its time limit too: without the whole answer the entry stays queued with Send and Discard back.
 {
  const http=require('node:http'),stalled=[];
  // Answers with a successful status and the first bytes of a body, then sends nothing more until the check ends.
  const stall=http.createServer((request,response)=>{request.resume();stalled.push(response);response.writeHead(200,{'Content-Type':'application/json','Content-Length':'64'});response.write('{"');});
  await new Promise(resolve=>stall.listen(0,'127.0.0.1',resolve));
  const stallURL=`http://127.0.0.1:${stall.address().port}/stalled-answer`;
  const stamp=Date.now(),reviewed='Halbe Antwort '+stamp,slow=await context.newPage();
  slow.on('pageerror',error=>report.errors.push(String(error)));
  await page.goto(itemURL);must((await queueEntries()).length===0,'Stalled answer check starts without pending changes');const before=await editForm.locator('[name=name]').inputValue();
  await context.setOffline(true);await editForm.locator('[name=name]').fill(reviewed);await editForm.getByRole('button',{name:'Änderungen speichern'}).click();const [queued]=await waitForQueue(1);await context.setOffline(false);
  const isEntry=url=>url.pathname===queued.url;
  // The slow tab's PATCH goes to the stalling server instead of Household. Its clock is fake, so the time limit passes at once.
  await slow.route(isEntry,route=>route.request().method()==='PATCH'?route.continue({url:stallURL}):route.continue().catch(()=>{}));
  await slow.clock.install();
  await slow.goto(base+'/settings');await slow.getByRole('button',{name:'Wartende Änderungen prüfen'}).click();
  const entry=slow.locator('.queue-entry').filter({hasText:reviewed}),send=entry.getByRole('button',{name:'Geprüft übertragen',exact:true}),discard=entry.getByRole('button',{name:'Verwerfen',exact:true});
  await entry.waitFor();
  // The status arrives before the clock moves, so the limit cuts off the body, not the request.
  const answered=slow.waitForResponse(response=>response.request().method()==='PATCH'&&(isEntry(new URL(response.url()))||response.url().startsWith(stallURL)));await send.click();const answer=await answered;
  must(answer.status()===200,'The stalled answer arrives with a successful status');
  await slow.clock.fastForward(40000);
  must(await send.isDisabled()&&await discard.isDisabled()&&(await queueEntries()).some(item=>item.name===reviewed),'A send whose answer stalls keeps its entry locked while it waits');
  await slow.clock.fastForward(6000);
  // A build that takes the cut-off answer for a success removes the row, so the row is counted before its buttons are read.
  for(let attempt=0;attempt<100&&await entry.count()&&await send.isDisabled();attempt++)await slow.waitForTimeout(50);
  must(await entry.count()>0&&await send.isEnabled()&&await discard.isEnabled()&&(await slow.locator('#toast').textContent())==='Der Server hat nicht innerhalb von 45 Sekunden geantwortet. · Eintrag bleibt zur Prüfung erhalten.'&&(await queueEntries()).some(item=>item.name===reviewed),'A send whose answer stalls after a successful status ends after 45 seconds, keeps the entry and returns Send and Discard');
  await discard.click();
  for(let attempt=0;attempt<100&&await entry.count();attempt++)await slow.waitForTimeout(50);
  must(!(await entry.count())&&(await queueEntries()).length===0,'The entry of the stalled send can be discarded afterwards');
  for(const response of stalled.splice(0))response.destroy();await new Promise(resolve=>stall.close(resolve));
  await page.goto(itemURL);must(await editForm.locator('[name=name]').inputValue()===before,'The stalled send saved nothing');
  await slow.close();
 }
 // A browser without Web Locks queues nothing, so it never holds work it cannot send safely; an entry queued earlier stays discardable there.
 {
  const stamp=Date.now(),refused='Ohne Sperren '+stamp,earlier='Vorher vorgemerkt '+stamp,plain=await context.newPage(),plainForm=plain.locator('form[data-method=PATCH]');
  plain.on('pageerror',error=>report.errors.push(String(error)));
  await plain.addInitScript(()=>{delete Navigator.prototype.locks;});
  await page.goto(itemURL);await plain.goto(itemURL);must(await plain.evaluate(()=>!('locks' in navigator))&&(await queueEntries()).length===0,'The check browser has no Web Locks and starts without pending changes');
  const toast=plain.locator('#toast'),refusal='Dieser Browser kann Änderungen nicht sicher offline vormerken. Bitte aktualisiere ihn. Deine Formulareingaben bleiben erhalten.';
  await context.setOffline(true);await plainForm.locator('[name=name]').fill(refused);await plainForm.getByRole('button',{name:'Änderungen speichern'}).click();
  for(let attempt=0;attempt<100&&(await toast.textContent())!==refusal;attempt++)await plain.waitForTimeout(50);
  must((await toast.textContent())===refusal&&(await queueEntries()).length===0&&await plainForm.locator('[name=name]').inputValue()===refused,'A browser without Web Locks refuses to queue a change and keeps the form entries');
  await editForm.locator('[name=name]').fill(earlier);await editForm.getByRole('button',{name:'Änderungen speichern'}).click();await waitForQueue(1);await context.setOffline(false);
  await plain.goto(base+'/settings');await plain.getByRole('button',{name:'Wartende Änderungen prüfen'}).click();const entry=plain.locator('.queue-entry').filter({hasText:earlier});await entry.waitFor();
  must(await entry.getByRole('button',{name:'Geprüft übertragen',exact:true}).count()===0&&await entry.getByText('Dieser Browser kann wartende Änderungen nicht sicher übertragen. Bitte aktualisiere ihn. Verwerfen ist weiterhin möglich.',{exact:true}).count()===1,'A browser without Web Locks offers no send for an entry queued earlier and says why');
  await entry.getByRole('button',{name:'Verwerfen',exact:true}).click();for(let attempt=0;attempt<100&&await entry.count();attempt++)await plain.waitForTimeout(50);
  must(!(await entry.count())&&(await queueEntries()).length===0,'A browser without Web Locks can still discard an entry queued earlier');
  await plain.close();
 }
 if(process.env.HOUSEHOLD_LOAD_CHECK==='1'){report.load=await require('./load-check.cjs')(page,bootstrap);must(true,'Bounded 1000-row concurrent workload meets recorded local latency budgets');}
 await require('./browser-public-cache.cjs')(page);must(true,'Service worker caches exactly eight anonymous locale shells, hashed public assets and one bounded language preference');
 await context.setOffline(true);await page.goto(base+'/unavailable-while-offline');await page.getByRole('heading',{name:'Du bist offline'}).waitFor();await shot('09-offline-shell-mobile');await context.setOffline(false);
 await page.goto(itemURL);await page.locator('form[data-method=PATCH] [name=name]').fill('Logout draft');await context.setOffline(true);await page.locator('form[data-method=PATCH]').getByRole('button',{name:'Änderungen speichern'}).click();await page.getByText('Änderung vorgemerkt. Nach Verbindung in den Einstellungen prüfen.',{exact:true}).waitFor();await context.setOffline(false);
 const queuedCount=()=>page.evaluate(()=>new Promise((resolve,reject)=>{const open=indexedDB.open('household-offline',1);open.onerror=()=>reject(open.error);open.onsuccess=()=>{const db=open.result,tx=db.transaction('queue'),count=tx.objectStore('queue').count();tx.oncomplete=()=>{db.close();resolve(count.result);};tx.onerror=()=>reject(tx.error);};}));
 must(await queuedCount()===1,'Logout test starts with a real pending private draft');
 await page.goto(base+'/settings/security');await page.locator('.navigation-trigger').click();await page.locator('#more-dialog form[action="/logout"] button').click();await page.waitForURL('**/login');
 must(await queuedCount()===0,'Logout removes pending private drafts from IndexedDB');
 must(await page.evaluate(()=>localStorage.getItem('household-offline-owner'))===null,'Logout clears offline opt-in ownership');
 must((await context.request.get(base+'/api/v1/core/bootstrap')).status()===401,'Logged-out session cannot access private API');
 must(report.externalRequests.length===0,'No external frontend network requests');must(report.errors.length===0,'No unexpected browser JavaScript or CSP errors');
 await fs.writeFile(path.join(output,'browser-report.json'),JSON.stringify(report,null,2));console.log(JSON.stringify({checks:report.checks.length,screenshots:report.screenshots.length,errors:report.errors,externalRequests:report.externalRequests}));await browser.close();
})().catch(async error=>{report.failure=String(error);await fs.mkdir(output,{recursive:true});await fs.writeFile(path.join(output,'browser-report.json'),JSON.stringify(report,null,2));console.error(error);process.exit(1);});
