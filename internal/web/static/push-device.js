const _householdText_push_device_js = (source, ...args) => { const i18n = globalThis.HouseholdI18n; if (i18n) return i18n.t(source, ...args); let index = 0; return args.length ? source.replace(/%%|%[sdv]/g, token => token === '%%' ? '%' : String(args[index++] ?? '')) : source; };
((root)=>{
 'use strict';
 const U=typeof module==='object'&&module.exports?require('./shopping-extension-ui.js'):root.HouseholdShoppingUI;
 const DB='household-push-device',HEX=/^[0-9a-f]{64}$/,clone=value=>JSON.parse(JSON.stringify(value));
 const same=(a,b)=>!!a&&!!b&&['user_id','household_id','session_scope','auth_scope'].every(key=>a[key]===b[key]);
 function owner(value){U.keys(value,['user_id','household_id','session_scope','auth_scope']);if(!U.UUID.test(value.user_id)||!U.UUID.test(value.household_id)||!HEX.test(value.session_scope)||!HEX.test(value.auth_scope))throw U.error('AUTH',_householdText_push_device_js("Aktuelle Geräteberechtigung konnte nicht geprüft werden."));return value;}
 function core(value){
  U.keys(value,['context','state','application_server_key','vapid_key_id','device_limit']);U.keys(value.context,['user_id','household_id','session_scope','auth_scope','role']);owner({user_id:value.context.user_id,household_id:value.context.household_id,session_scope:value.context.session_scope,auth_scope:value.context.auth_scope});
  if(!['reader','editor','admin'].includes(value.context.role)||!['disabled','not_configured','ready'].includes(value.state)||value.device_limit!==5)throw U.error('FORMAT',_householdText_push_device_js("Gerätehinweise haben einen unbekannten Konfigurationsstand."));
  if(value.state==='ready'){if(!HEX.test(value.vapid_key_id)||typeof value.application_server_key!=='string'||!/^[A-Za-z0-9_-]{87}$/.test(value.application_server_key))throw U.error('FORMAT',_householdText_push_device_js("Öffentlicher Geräteschlüssel ist ungültig."));}
  else if(value.vapid_key_id!==null||value.application_server_key!==null)throw U.error('FORMAT',_householdText_push_device_js("Nicht verfügbare Gerätehinweise enthalten unerwartete Schlüsselangaben."));
  return value;
 }
 const scope=value=>({user_id:value.user_id,household_id:value.household_id,session_scope:value.session_scope,auth_scope:value.auth_scope});
 function metadata(value){
  U.keys(value,['schema','key','epoch','revision','device_id','owner','subscription_id','vapid_key_id','registered_at','state']);
  if(value.schema!==1||value.key!=='device'||!U.UUID.test(value.epoch)||!U.UUID.test(value.device_id)||!Number.isSafeInteger(value.revision)||value.revision<0||!['disabled','pending','registered'].includes(value.state))throw U.error('FORMAT',_householdText_push_device_js("Lokale Geräteverbindung ist unbekannt. Ausdrücklich entfernen."));
  if(value.owner!==null)owner(value.owner);
  if(value.state==='registered'&&(!value.owner||!U.UUID.test(value.subscription_id)||!HEX.test(value.vapid_key_id)||!Number.isFinite(Date.parse(value.registered_at))))throw U.error('FORMAT',_householdText_push_device_js("Lokale Geräteverbindung ist unvollständig."));
  if(value.state==='pending'&&(!value.owner||!HEX.test(value.vapid_key_id)))throw U.error('FORMAT',_householdText_push_device_js("Unbestätigte Geräteverbindung ist unvollständig."));
  if(value.state==='disabled'&&(value.owner!==null||value.subscription_id!==''||value.vapid_key_id!==''||value.registered_at!==''))throw U.error('FORMAT',_householdText_push_device_js("Deaktivierte Geräteverbindung enthält frühere Zuordnungen."));
  return value;
 }
 function receipt(value){U.keys(value,['id','device_id','state','vapid_key_id','registered_at','revision','endpoint_digest']);if(!U.UUID.test(value.id)||!U.UUID.test(value.device_id)||!['registered','disabled','renewal_required','expired'].includes(value.state)||!HEX.test(value.vapid_key_id)||!Number.isFinite(Date.parse(value.registered_at))||!HEX.test(value.revision)||!HEX.test(value.endpoint_digest))throw U.error('FORMAT',_householdText_push_device_js("Serververbindung ist nicht vollständig lesbar."));return value;}
 // The browser subscription a listed connection addresses, named as Core Push names it (endpoint_digest): SHA-256 over
 // a purpose label, a zero byte and the canonical endpoint, which is the browser's with its host in lower case and a
 // default port dropped. An endpoint Core Push would refuse names no connection (null).
 async function endpointDigest(endpoint){const match=typeof endpoint==='string'?/^https:\/\/([^/?#:@]+)(?::443)?([/?][^#]*)?$/i.exec(endpoint):null;if(!match)return null;const sum=await crypto.subtle.digest('SHA-256',new TextEncoder().encode('webpush-endpoint-match-v1\u0000https://'+match[1].toLowerCase()+(match[2]??'')));return Array.from(new Uint8Array(sum),byte=>byte.toString(16).padStart(2,'0')).join('');}
 const permissionState=(available,permission)=>!available?'unsupported':permission==='denied'?'denied':permission==='granted'?'granted':'default';
 function subscriptionBody(device,key,native,replaces){if(!U.UUID.test(device)||!HEX.test(key)||replaces!==''&&!HEX.test(replaces)||!U.object(native)||typeof native.endpoint!=='string'||!U.object(native.keys)||typeof native.keys.p256dh!=='string'||typeof native.keys.auth!=='string')throw U.error('FORMAT',_householdText_push_device_js("Browserverbindung enthält unvollständige Angaben."));return {device_id:device,vapid_key_id:key,replaces,subscription:{endpoint:native.endpoint,keys:{p256dh:native.keys.p256dh,auth:native.keys.auth}}};}
 const pure={DB,owner,core,scope,same,metadata,receipt,endpointDigest,permissionState,subscriptionBody};
 if(typeof module==='object'&&module.exports){module.exports=pure;return;}
 if(!root.document||!U)return;
 let opening,serial=0;const channel=typeof BroadcastChannel==='function'?new BroadcastChannel(DB):null;
 function invalidate(){++serial;root.dispatchEvent(new CustomEvent('household-push-lock'));}
 function announce(){channel?.postMessage({kind:'changed'});try{localStorage.setItem('household-push-device-event',crypto.randomUUID());}catch{}}
 if(channel)channel.onmessage=()=>invalidate();root.addEventListener('storage',event=>{if(event.key==='household-push-device-event')invalidate();});
 function bounded(promise,message,ms=5000){let timer;return Promise.race([promise,new Promise((_,reject)=>{timer=setTimeout(()=>reject(U.error('DEVICE',message)),ms);})]).finally(()=>clearTimeout(timer));}
 function database(){if(opening)return opening;opening=new Promise((resolve,reject)=>{
  if(!root.indexedDB){reject(U.error('STORAGE',_householdText_push_device_js("Gerätespeicher ist nicht verfügbar.")));return;}
  let ended=false;const request=indexedDB.open(DB,1),timer=setTimeout(()=>fail(),5000);
  function fail(){if(ended)return;ended=true;clearTimeout(timer);opening=undefined;reject(U.error('STORAGE',_householdText_push_device_js("Geräteverbindung konnte nicht lokal geprüft werden. Andere Ansichten schließen.")));}
  request.onupgradeneeded=()=>{if(ended){request.transaction.abort();return;}request.result.createObjectStore('meta',{keyPath:'key'});};request.onblocked=request.onerror=fail;
  request.onsuccess=()=>{const db=request.result;if(ended){db.close();return;}ended=true;clearTimeout(timer);db.onversionchange=()=>{db.close();opening=undefined;invalidate();};resolve(db);};
 });return opening;}
 async function transaction(mode,fn){const db=await database();return new Promise((resolve,reject)=>{
  let result,failure;const tx=db.transaction('meta',mode),timer=setTimeout(()=>{failure=U.error('STORAGE',_householdText_push_device_js("Lokale Geräteprüfung ist abgelaufen."));try{tx.abort();}catch{}},5000),store=tx.objectStore('meta');
  tx.oncomplete=()=>{clearTimeout(timer);resolve(result);};tx.onabort=()=>{clearTimeout(timer);reject(failure||U.error('STORAGE',_householdText_push_device_js("Lokaler Gerätestand wurde nicht gespeichert.")));};tx.onerror=()=>{failure=U.error('STORAGE',_householdText_push_device_js("Lokaler Gerätestand ist nicht verfügbar."));};
  const request=store.get('device');request.onsuccess=()=>{try{fn(request.result,store,value=>{result=value;});}catch(error){failure=error;tx.abort();}};
 });}
 function empty(){return {schema:1,key:'device',epoch:crypto.randomUUID(),revision:0,device_id:crypto.randomUUID(),owner:null,subscription_id:'',vapid_key_id:'',registered_at:'',state:'disabled'};}
 // Device notifications are offered only where Web Locks coordinate Household's changes to the browser connection.
 const available=()=>root.isSecureContext&&"Notification"in root&&'serviceWorker'in navigator&&"PushManager"in root&&typeof navigator.locks?.request==='function';
 async function nativeSubscription(){if(!('serviceWorker'in navigator))return null;const registration=await bounded(navigator.serviceWorker.getRegistration('/'),_householdText_push_device_js("Geräteverbindung ist nicht erreichbar."));return registration?.pushManager?bounded(registration.pushManager.getSubscription(),_householdText_push_device_js("Geräteverbindung konnte nicht geprüft werden.")):null;}
 async function inspect(){return transaction('readonly',(value,_store,set)=>{set(value?metadata(value):null);});}
 // What a device question is asked about: the stored record's epoch, revision and state (every write changes one) and
 // the browser endpoint. A state with a part that cannot be read or serialized, such as a subscription without an
 // endpoint, gives UNREADABLE. It cannot be compared, so only a question that says so removes it, through reset().
 const UNREADABLE='unreadable';
 function stamp(value,subscription){try{if(subscription&&typeof subscription.endpoint!=='string')return UNREADABLE;return JSON.stringify([value?[value.epoch,value.revision,value.state]:null,subscription?subscription.endpoint:null]);}catch{return UNREADABLE;}}
 async function fingerprint(){try{const [value,subscription]=await Promise.all([transaction('readonly',(found,_store,set)=>{set(found);}),nativeSubscription()]);return stamp(value,subscription);}catch{return UNREADABLE;}}
 async function stage(context,key){owner(context);if(!HEX.test(key))throw U.error('FORMAT',_householdText_push_device_js("Aktuellen öffentlichen Schlüssel erneut prüfen."));const ticketSerial=serial;return transaction('readwrite',(value,store,set)=>{
  if(ticketSerial!==serial)throw U.error('STALE',_householdText_push_device_js("Gerätefreigabe wurde vor dem Speichern aufgehoben."));const current=value?metadata(value):empty();if(current.owner&&!same(current.owner,context))throw U.error('AUTH',_householdText_push_device_js("Frühere Gerätefreigabe erst ausdrücklich entfernen."));if(current.revision>=Number.MAX_SAFE_INTEGER)throw U.error('FORMAT',_householdText_push_device_js("Gerätestand erschöpft. Verbindung entfernen."));
  const next={...current,owner:clone(context),state:'pending',vapid_key_id:key,subscription_id:'',registered_at:'',revision:current.revision+1};store.put(next);set({epoch:next.epoch,revision:next.revision,device_id:next.device_id,owner:clone(context),vapid_key_id:key,serial:ticketSerial});
 });}
 async function registered(ticket,result){receipt(result);if(result.state!=='registered'||result.device_id!==ticket.device_id||result.vapid_key_id!==ticket.vapid_key_id)throw U.error('FORMAT',_householdText_push_device_js("Serverantwort gehört nicht zur aktuellen Geräteanfrage."));return transaction('readwrite',(value,store,set)=>{
  const current=metadata(value);if(serial!==ticket.serial||current.epoch!==ticket.epoch||current.revision!==ticket.revision||!same(current.owner,ticket.owner))throw U.error('STALE',_householdText_push_device_js("Gerätefreigabe wurde während der Anfrage geändert. Aktuellen Status prüfen."));
  const next={...current,state:'registered',subscription_id:result.id,registered_at:result.registered_at,revision:current.revision+1};metadata(next);store.put(next);set(next);
 });}
 function withhold(){invalidate();announce();navigator.serviceWorker?.controller?.postMessage({type:'PUSH_DEVICE_RESET'});}
 async function unsubscribe(subscription){if(!subscription)return;const removed=await bounded(subscription.unsubscribe(),_householdText_push_device_js("Browserverbindung konnte nicht entfernt werden."));if(!removed)throw U.error('DEVICE',_householdText_push_device_js("Browserverbindung wurde nicht bestätigt entfernt."));}
 // Household's own changes to the browser connection run one at a time across its tabs, under one Web Lock. The
 // browser unsubscribes the registration's current subscription, whatever its endpoint. A removal therefore holds the
 // lock from its read of the connection through its clear to its check of what is current afterwards (discard), and a
 // subscribe holds it while it confirms that its staged record is still the stored one, subscribes and confirms that
 // again (staged). Each holds the lock until the browser's own answer settles, never across a question or a request,
 // and takes it only when it is free: a taken lock refuses. A subscription that the browser itself replaces cannot be
 // coordinated. Without Web Locks no connection is offered (available()), so a removal there cannot meet a subscribe
 // from another Household tab. reset(), the revocation path, never waits for the lock.
 function exclusive(fn){return typeof navigator.locks?.request==='function'?navigator.locks.request('household-push-connection',{ifAvailable:true},lock=>lock?fn():Promise.reject(U.error('DEVICE',_householdText_push_device_js("Geräteverbindung konnte nicht lokal geprüft werden. Andere Ansichten schließen.")))):fn();}
 // Under the lock: whether the registration's current subscription is still the expected one (null: none), which is
 // then unsubscribed. It resolves false, and unsubscribes nothing, when that one is gone or was replaced, or when a
 // subscription appeared where none was expected.
 async function settle(expected){const found=await nativeSubscription();if(!expected)return !found;if(!found||found.endpoint!==expected.endpoint)return false;if(!await found.unsubscribe())throw U.error('DEVICE',_householdText_push_device_js("Browserverbindung wurde nicht bestätigt entfernt."));return true;}
 // A subscription that connect found stale after its subscribe is released only while it is still the current one.
 function release(expected){return bounded(exclusive(()=>settle(expected)),_householdText_push_device_js("Browserverbindung konnte nicht entfernt werden."),15000);}
 // Whether the record that stage() wrote for a ticket is still the stored one. A removal, a reset or another tab's
 // write since replaces it, and a read that fails counts as replaced.
 async function staged(ticket){try{return await transaction('readonly',(value,_store,set)=>{const current=value?metadata(value):null;set(Boolean(current)&&serial===ticket.serial&&current.epoch===ticket.epoch&&current.revision===ticket.revision&&same(current.owner,ticket.owner));});}catch{return false;}}
 const unconfirmed=()=>_householdText_push_device_js("Gerätehinweise sind gesperrt; die vollständige lokale Bereinigung konnte nicht bestätigt werden. Erneut entfernen."),incomplete=()=>U.error('DEVICE',unconfirmed());
 async function reset(){
  withhold();
  const tasks=await Promise.allSettled([transaction('readwrite',(_value,store,set)=>{store.clear();store.put(empty());set(true);}),nativeSubscription().then(unsubscribe)]);
  if(tasks.some(result=>result.status==='rejected'))throw incomplete();return true;
 }
 // A removal approved in a question acts only on the device state it was asked about (asked, taken before the question).
 // It runs under the connection lock, so no Household subscribe can interleave, and a taken lock refuses it before
 // anything changes. It reads the browser connection, and its clearing transaction reads the stored record again and
 // clears only while the pair still matches. A record or connection replaced at any point since, or a read failing
 // now, refuses it without locking or removing anything. On a match it locks before the clear, in reset()'s order. It
 // then checks what is current (settle), every time: the compared connection is unsubscribed while it is still the
 // current one, and where none was compared none may have appeared. A connection that is gone, was replaced or
 // appeared since is left as it is, and the cleanup is reported incomplete. The caller gets an answer after at most
 // 20 s; the lock stays held until the browser answers. UNREADABLE cannot be compared and is refused: only a question
 // that says that whatever is stored is removed runs reset() for it.
 async function discard(asked){
  const refused=U.error('STALE',_householdText_push_device_js("Gerätestand wurde geändert."));if(asked===UNREADABLE)throw refused;
  return bounded(exclusive(async()=>{
   let subscription;try{subscription=await nativeSubscription();}catch{throw refused;}
   let matched=false,cleared=true;
   try{await transaction('readwrite',(value,store,set)=>{if(stamp(value,subscription)!==asked)throw refused;matched=true;withhold();store.clear();store.put(empty());set(true);});}
   catch{if(!matched)throw refused;cleared=false;}
   const [settled]=await Promise.allSettled([settle(subscription)]);
   if(!cleared||settled.status==='rejected'||!settled.value)throw incomplete();return true;
  }),unconfirmed(),20000);
 }
 async function observe(user,household){if(!user||!household)return;const current=await inspect();if(current?.owner&&(current.owner.user_id!==user||current.owner.household_id!==household))await reset();}
 root.HouseholdPushDevice={...pure,inspect,reset,observe,nativeSubscription,fingerprint,discard,stage,staged,registered,release,UNREADABLE};
 function initialize(panel){
  const $=selector=>panel.querySelector(selector),status=(text,quiet=false)=>{$('[data-push-status]').textContent=text;$('[data-push-status]').classList.toggle('sr-only',quiet);};let current=null,rows=[],listedAt=0,busy=false,focusMissed=false,revision=0;
  const supported=()=>permissionState(available(),root.Notification?.permission),safeFailure=failure=>typeof failure?.code==='string'?failure.message:_householdText_push_device_js("Geräteverbindung konnte nicht bestätigt werden. Aktuellen Status gesondert prüfen.");
  async function read(url,options){try{return await U.raw(url,options);}catch(failure){if(failure.status===401||failure.status===403){++revision;current=null;rows=[];$('[data-push-devices]').replaceChildren();locks();try{await reset();}catch{status(_householdText_push_device_js("Gerätehinweise sind gesperrt. Die vollständige lokale Bereinigung ist nicht bestätigt."));throw U.error('DEVICE',_householdText_push_device_js("Berechtigung fehlt; lokale Bereinigung gesondert erneut prüfen."));}}throw failure;}}
  function locks(){panel.setAttribute('aria-busy',String(busy));for(const button of panel.querySelectorAll('button'))button.disabled=busy;$('[data-push-enable]').disabled=busy||!current||current.state!=='ready'||!available()||supported()==='denied';}
  function render(local){
   const permission=supported();$('[data-push-permission]').textContent=({unsupported:_householdText_push_device_js("Dieser Browser stellt Gerätehinweise nicht bereit."),denied:_householdText_push_device_js("Gerätehinweise sind im Browser blockiert. Die Freigabe kann nur in den Browser-Einstellungen geändert werden."),default:_householdText_push_device_js("Browserfreigabe wurde noch nicht angefragt."),granted:_householdText_push_device_js("Browserfreigabe ist erteilt. Das bestätigt keine Zustellung.")})[permission];
   $('[data-push-server]').textContent=current?.state==='ready'?_householdText_push_device_js("Server ist für optionale Gerätehinweise eingerichtet."):current?.state==='disabled'?_householdText_push_device_js("Gerätehinweise sind am Server ausgeschaltet. In-App-Hinweise bleiben verfügbar."):_householdText_push_device_js("Gerätehinweise sind am Server noch nicht eingerichtet. In-App-Hinweise bleiben verfügbar.");
   const box=$('[data-push-devices]');box.replaceChildren();for(const item of rows){const article=U.node('div',undefined,'se-row'),own=local?.device_id===item.device_id;article.append(U.node('p',(own?_householdText_push_device_js("Dieses Gerät"):_householdText_push_device_js("Andere eigene Geräteverbindung"))+' · '+({registered:_householdText_push_device_js("am Server registriert"),disabled:_householdText_push_device_js("deaktiviert"),renewal_required:_householdText_push_device_js("Schlüssel geändert, neu verbinden"),expired:_householdText_push_device_js("Freigabe abgelaufen")})[item.state]+_householdText_push_device_js(" · eingerichtet ")+U.date(item.registered_at)));if(item.state!=='disabled'){const remove=U.node('button',_householdText_push_device_js("Diese Verbindung entfernen"));remove.type='button';remove.addEventListener('click',()=>void work(()=>withdraw(item)));article.append(remove);}box.append(article);}if(!rows.length)box.append(U.node('p',_householdText_push_device_js("Noch keine eigenen Geräteverbindungen.")));
   $('[data-push-local]').textContent=local?.state==='registered'?_householdText_push_device_js("Lokale Geräteverbindung gespeichert. Die Annahme durch einen Push-Dienst bestätigt keine Anzeige."):local?.state==='pending'?_householdText_push_device_js("Ausgang einer Geräteanfrage noch nicht bestätigt. Aktuellen Serverstatus prüfen."):_householdText_push_device_js("Dieses Gerät ist nicht bestätigt verbunden.");locks();
  }
  async function load(){const turn=revision,result=core(await read('/api/v1/core/push/context'));if(turn!==revision)throw U.error('AUTH',_householdText_push_device_js("Geräteansicht wurde geändert."));const expected=document.body.dataset;if((expected.user&&expected.user!==result.context.user_id)||(expected.household&&expected.household!==result.context.household_id)){await reset();throw U.error('AUTH',_householdText_push_device_js("Seitenkonto und aktuelle Geräteanmeldung stimmen nicht überein. Seite erneut öffnen."));}const own=scope(result.context),local=await inspect();if(local?.owner&&!same(local.owner,own)){await reset();throw U.error('AUTH',_householdText_push_device_js("Frühere Gerätefreigabe wurde gesperrt. Ansicht neu öffnen und neu verbinden."));}current=result;const asked=Date.now(),view=await read('/api/v1/core/push/subscriptions');U.keys(view,['subscriptions']);if(!Array.isArray(view.subscriptions)||view.subscriptions.length>128)throw U.error('FORMAT',_householdText_push_device_js("Geräteübersicht überschreitet ihre Grenze."));rows=view.subscriptions.map(receipt);listedAt=asked;if(turn!==revision)throw U.error('AUTH',_householdText_push_device_js("Verspätete Geräteantwort wurde verworfen."));render(local);return local;}
  async function csrf(){const expected=scope(current.context),boot=await read('/api/v1/core/bootstrap');if(boot.user?.id!==expected.user_id||boot.user?.household_id!==expected.household_id||boot.user?.role!==current.context.role||!boot.csrf)throw U.error('AUTH',_householdText_push_device_js("Aktuelle Anmeldung erneut prüfen."));const latest=core(await read('/api/v1/core/push/context'));if(!same(scope(latest.context),expected)||latest.vapid_key_id!==current.vapid_key_id)throw U.error('AUTH',_householdText_push_device_js("Anmeldung oder Geräteschlüssel wurde geändert."));document.querySelector('meta[name="csrf-token"]').content=boot.csrf;current=latest;}
  // A reload replayed for a missed focus keeps the action's failure in view: a fresh device state does not make it look done.
  // The reloads for focus missed during an action keep the action's failure (it may ask to finish a local cleanup), also
  // when a reload fails too and through every further reload a focus missed during an earlier one starts.
  async function work(fn,carried=''){if(busy)return;busy=true;locks();let failed='';try{await fn();}catch(failure){failed=safeFailure(failure);status(failed);}finally{busy=false;locks();}const kept=failed||carried;if(focusMissed){focusMissed=false;void work(async()=>{try{await load();}catch(reload){if(!kept)throw reload;status(kept+' '+safeFailure(reload));return;}if(kept)status(kept);},kept);}}
  async function connect(permission){
   if(await permission!=='granted'){status(_householdText_push_device_js("Keine Browserfreigabe. In-App-Hinweise bleiben verfügbar."));return;}
   await load();if(current.state!=='ready')throw U.error('DEVICE',_householdText_push_device_js("Server ist nicht bereit. Es wurde keine neue Verbindung angelegt."));await csrf();
   const own=scope(current.context),keyID=current.vapid_key_id,asked=await fingerprint(),local=await inspect();let subscription=await nativeSubscription();
   if(subscription&&(!local?.owner||local.vapid_key_id!==keyID)){if(!await globalThis.HouseholdConfirm({title:_householdText_push_device_js("Gerät neu verbinden?"),body:_householdText_push_device_js("Eine frühere Browserverbindung wird verworfen und dieses Gerät neu verbunden."),confirm:_householdText_push_device_js("Neu verbinden"),danger:false}))return;
    // The yes discards only the connection it was asked about (asked, read before the record and the connection the
    // question shows): discard clears and unsubscribes only while both are still that pair, so one replaced or settled
    // meanwhile (another tab) is kept.
    await discard(asked);await load();if(!same(scope(current.context),own)||current.vapid_key_id!==keyID)throw U.error('AUTH',_householdText_push_device_js("Anmeldung oder Geräteschlüssel wurde geändert. Erneut ausdrücklich verbinden."));subscription=null;}
   const admitted=serial,registration=await bounded(navigator.serviceWorker.ready,_householdText_push_device_js("Service Worker ist noch nicht bereit."));
   // The record is staged in the same hold of the connection lock (exclusive) that settles the connection, so a tab
   // refused the lock writes nothing, and the attempt holding the lock keeps its ticket. The hold first reads the
   // browser's subscription again: one read before is adopted only while it is still that one, and a subscribe runs
   // only where none was read and none has appeared. A connect that finds it changed, because another tab connected or
   // removed the device since, stops before it stages, so that tab's record stays as it is. The hold stages only under
   // the serial read here, checked before and after that read, where the record was staged before the hold until
   // round 65: a revocation since then stops it before anything is written (a reconnect's own discard above revokes as
   // well, and comes before). The connection is settled only while the staged record is still the stored one, so the
   // hold removes only a subscription it made: when a removal or a reset replaced the record during the subscribe,
   // before the lock is released. Another tab stages and adopts only after that hold, from what is then
   // current; one that stages while this registration is still under way replaces its ticket, so the local
   // confirmation below refuses and the status says that the outcome is uncertain. Only a revocation learnt of after the
   // hold releases the subscription held, made or adopted, while it is still the current one: a reset never waits for
   // the lock and may have missed it.
   const existing=subscription;let key=null;
   if(!existing){const encoded=current.application_server_key.replace(/-/g,'+').replace(/_/g,'/');key=Uint8Array.from(atob(encoded+'='.repeat((4-encoded.length%4)%4)),ch=>ch.charCodeAt(0));if(key.length!==65||key[0]!==4)throw U.error('FORMAT',_householdText_push_device_js("Öffentlicher Geräteschlüssel ist ungültig."));}
   const held=await bounded(exclusive(async()=>{if(serial!==admitted)throw U.error('STALE',_householdText_push_device_js("Gerätefreigabe wurde inzwischen aufgehoben."));const found=await nativeSubscription();if((existing||found)&&(!existing||!found||found.endpoint!==existing.endpoint))throw U.error('STALE',_householdText_push_device_js("Gerätestand wurde geändert."));if(serial!==admitted)throw U.error('STALE',_householdText_push_device_js("Gerätefreigabe wurde inzwischen aufgehoben."));const ticket=await stage(own,current.vapid_key_id);if(!await staged(ticket))throw U.error('STALE',_householdText_push_device_js("Gerätefreigabe wurde inzwischen aufgehoben."));if(existing)return {ticket,subscription:found};const value=await registration.pushManager.subscribe({userVisibleOnly:true,applicationServerKey:key});if(!await staged(ticket)){if(!await value.unsubscribe().catch(()=>false))throw U.error('DEVICE',_householdText_push_device_js("Verspätete Browserverbindung konnte nicht entfernt werden."));throw U.error('STALE',_householdText_push_device_js("Verspätete Browserverbindung wurde verworfen."));}return {ticket,subscription:value};}),_householdText_push_device_js("Browserverbindung nicht bestätigt."),15000);
   const pendingTicket=held.ticket;subscription=held.subscription;
   if(pendingTicket.serial!==serial){await release(subscription);throw U.error('STALE',_householdText_push_device_js("Gerätefreigabe wurde inzwischen aufgehoben."));}
   // The registration names the revision of this device's connection as the list showed it ('' where it showed none),
   // so the server refuses it once a withdrawal or another registration changed that connection meanwhile.
   const listed=rows.filter(item=>item.device_id===pendingTicket.device_id);if(listed.length>1)throw U.error('FORMAT',_householdText_push_device_js("Serververbindung ist nicht vollständig lesbar."));
   // It leaves only within two minutes of that list, taken from before its request, by the wall clock, which runs on
   // while the page or the device sleeps: Core Push keeps a withdrawn connection for ten minutes, so a registration
   // decided on a list that showed none for this device still finds one registered and withdrawn since (Housekeeping).
   const age=Date.now()-listedAt;if(!(age>=0&&age<=120000))throw U.error('STALE',_householdText_push_device_js("Geräteübersicht ist veraltet. Es wurde nichts registriert; erneut verbinden."));
   try{
    const body=subscriptionBody(pendingTicket.device_id,pendingTicket.vapid_key_id,subscription.toJSON(),listed[0]?.revision??'');
    const result=await read('/api/v1/core/push/subscriptions',{method:'POST',body,timeout:15000}),latest=core(await read('/api/v1/core/push/context'));
    if(!same(scope(latest.context),pendingTicket.owner)||latest.vapid_key_id!==pendingTicket.vapid_key_id)throw U.error('AUTH',_householdText_push_device_js("Antwort gehört nicht mehr zur aktuellen Gerätefreigabe. Status nach erneuter Anmeldung prüfen."));
    await registered(pendingTicket,result);await load();status(_householdText_push_device_js("Eigene Geräteverbindung am Server registriert. Eine spätere Anzeige ist damit noch nicht bestätigt."));
   }
   catch(failure){status(_householdText_push_device_js("Registrierungsausgang ungewiss. Dieselbe Gerätekennung bleibt erhalten; aktuellen Status prüfen statt neue Verbindung anlegen."));throw failure;}
  }
  // A registration still pending here is confirmed only by this device's server connection that addresses the browser's
  // current subscription (endpoint_digest): one that addresses another subscription, or any while the browser has none,
  // is not adopted, and the status says so as it does for none or several. The confirmation names the device state this
  // check read (load, admitted), so a revocation while the subscription is read refuses it, and it looks the connection
  // up in the latest list, so one that a reload meanwhile shows withdrawn is not adopted.
  async function recover(){const local=await load(),admitted=serial;if(local?.state==='pending'){const native=await nativeSubscription(),digest=native?await endpointDigest(native.endpoint):null;const found=rows.filter(item=>item.device_id===local.device_id&&item.vapid_key_id===local.vapid_key_id&&item.state==='registered'&&item.endpoint_digest===digest);if(found.length===1){await registered({epoch:local.epoch,revision:local.revision,device_id:local.device_id,owner:local.owner,vapid_key_id:local.vapid_key_id,serial:admitted},found[0]);await load();status(_householdText_push_device_js("Dieselbe eigene Geräteverbindung am Server gefunden."));}else status(_householdText_push_device_js("Keine passende bestätigte Verbindung gefunden. Nur ausdrücklich erneut verbinden oder entfernen."));}else status(_householdText_push_device_js("Aktuellen eigenen Gerätestand geladen."),true);}
  // A yes is checked against the device state it was asked about: one another tab or the service worker changed while
  // the question was open needs a fresh question (DESIGN.md, confirmations), and the clear action below acts the same
  // way. The server's removal names the connection's revision as the list showed it, so the server refuses it for a
  // connection renewed or re-enabled since, and a registration under way from before it, which names the revision
  // before, does not re-enable it. It sends that revision in a POST body, never as a DELETE: the request helper sends
  // the CSRF token only with a body, and a server that ignores the revision, such as the previous release after a
  // rollback, has no route for it and refuses it. A refusal reloads the list, so the next question is asked about the current state. The
  // local cleanup after the removal removes only the asked state (discard); one replaced since is kept, and the status
  // says so. A state that cannot be read cannot be compared: its question says that the connection is disabled all the
  // same, as a personal privacy control, and that nothing is removed locally, so the withdrawal compares and removes
  // nothing local.
  // The list reload after it reads the device state for the view, as every reload does, and keeps the revocations every
  // reload applies: an ended session, or a page or a stored grant of another account, still locks and removes it there.
  // After the server's removal every outcome names it, after the list reloads and also when that reload fails (report):
  // a full cleanup as the status, any other local outcome as a failure with its own message.
  async function withdraw(item){const asked=await fingerprint();if(!await globalThis.HouseholdConfirm({title:_householdText_push_device_js("Geräteverbindung deaktivieren?"),body:asked===UNREADABLE?_householdText_push_device_js("Der Gerätestand dieses Geräts ist nicht lesbar und lässt sich nicht prüfen. Deaktiviert wird die gewählte Serververbindung in dem Stand, den die Übersicht zeigt; lokal wird nichts entfernt. Listenhinweise in der App bleiben unabhängig davon."):_householdText_push_device_js("Listenhinweise in der App bleiben unabhängig davon."),confirm:_householdText_push_device_js("Deaktivieren")}))return;if(await fingerprint()!==asked)throw U.error('STALE',_householdText_push_device_js("Gerätestand wurde geändert."));await csrf();await read('/api/v1/core/push/subscriptions/'+item.id+'/withdrawal',{method:'POST',body:{revision:item.revision}}).catch(async failure=>{if(failure?.status===409)await load().catch(()=>{});throw failure;});const done=_householdText_push_device_js("Eigene Serververbindung deaktiviert."),kept=_householdText_push_device_js("Eigene Serververbindung deaktiviert. Der lokale Gerätestand hat sich seit der Frage geändert oder war nicht lesbar und bleibt erhalten. Ihn bei Bedarf gesondert entfernen.");const report=async(code,text)=>{try{await load();}catch(reload){throw U.error(code||(typeof reload?.code==='string'?reload.code:'DEVICE'),text+' '+safeFailure(reload));}if(code)throw U.error(code,text);status(text);};if(asked===UNREADABLE)return report('STALE',kept);try{const local=await inspect();if(local?.device_id===item.device_id)await discard(asked);}catch(failure){return failure?.code==='STALE'?report('STALE',kept):report(typeof failure?.code==='string'?failure.code:'DEVICE',done+' '+safeFailure(failure));}return report('',done);}
  $('[data-push-enable]').addEventListener('click',()=>{if(busy||!current||current.state!=='ready'||!available())return;const permission=root.Notification.permission==='default'?root.Notification.requestPermission():Promise.resolve(root.Notification.permission);void work(()=>connect(permission));});
  $('[data-push-refresh]').addEventListener('click',()=>void work(recover));
  // The clear action removes only the device state its question was asked about (discard). A state that cannot be read
  // cannot be compared, so its question says that whatever is stored is removed, and its yes runs reset().
  $('[data-push-clear]').addEventListener('click',()=>void work(async()=>{const asked=await fingerprint(),unreadable=asked===UNREADABLE;if(!await globalThis.HouseholdConfirm({title:_householdText_push_device_js("Gerätefreigabe entfernen?"),body:unreadable?_householdText_push_device_js("Der Gerätestand ist nicht lesbar und lässt sich nicht prüfen. Entfernt werden die lokale Gerätefreigabe und die Browserverbindung dieses Geräts, auch eine inzwischen neu angelegte. Eine unbekannte Serverregistrierung kann danach in der Übersicht gesondert deaktiviert werden."):_householdText_push_device_js("Lokale Gerätefreigabe und Browserverbindung werden entfernt. Eine unbekannte Serverregistrierung kann danach in der Übersicht gesondert deaktiviert werden."),confirm:_householdText_push_device_js("Entfernen")}))return;await (unreadable?reset():discard(asked));status(_householdText_push_device_js("Lokale Browserverbindung vollständig entfernt. Ansicht neu öffnen, bevor du erneut verbindest."));}));
  root.addEventListener('household-push-lock',()=>{++revision;current=null;$('[data-push-devices]').replaceChildren();status(_householdText_push_device_js("Gerätefreigabe wurde geändert. Ansicht erneut öffnen."));locks();});
  // A return to the page reloads the device state. One that arrives while an action runs, such as an open confirmation
  // the user left the page from, reloads once that action ends, whether it was confirmed or cancelled.
  root.addEventListener('focus',()=>{if(document.hidden)return;if(busy){focusMissed=true;return;}void work(load);});void work(load);
 }
 document.querySelectorAll('[data-shopping-push], [data-notification-push]').forEach(initialize);
})(globalThis);
