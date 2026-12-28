const _householdText_planning_extensions_js = (source, ...args) => { const i18n = globalThis.HouseholdI18n; if (i18n) return i18n.t(source, ...args); let index = 0; return args.length ? source.replace(/%%|%[sdv]/g, token => token === '%%' ? '%' : String(args[index++] ?? '')) : source; };
(() => {
 'use strict';
 const ruleLabels={stock:_householdText_planning_extensions_js("Freier Vorrat"),urgency:_householdText_planning_extensions_js("Passende Datumsgründe"),effort:_householdText_planning_extensions_js("Aufwand"),cost:_householdText_planning_extensions_js("Bekannte Kosten"),repetition:_householdText_planning_extensions_js("Abwechslung")};
 const slotLabels={breakfast:_householdText_planning_extensions_js("Frühstück"),lunch:_householdText_planning_extensions_js("Mittagessen"),dinner:_householdText_planning_extensions_js("Abendessen"),snack:_householdText_planning_extensions_js("Zwischenmahlzeit")};
 function decimal(raw){if(typeof raw!=='string')return null;const text=raw.trim().replace(',','.');if(!/^\d{1,12}(?:\.\d{1,6})?$/.test(text))return null;const[a,b='']=text.split('.');return BigInt(a)*1000000n+BigInt(b.padEnd(6,'0'));}
 function portions(raw){const n=decimal(raw);if(n===null||n<=0n)throw Error(_householdText_planning_extensions_js("Eine positive Portionsmenge mit höchstens sechs Nachkommastellen eingeben."));return(n/1000000n).toString()+'.'+(n%1000000n).toString().padStart(6,'0');}
 function majorToMinor(raw){if(typeof raw!=='string')throw Error(_householdText_planning_extensions_js("Betrag als Text eingeben."));const text=raw.trim().replace(',','.');if(text==='')return null;if(!/^\d{1,11}(?:\.\d{1,2})?$/.test(text))throw Error(_householdText_planning_extensions_js("EUR-Betrag mit höchstens zwei Nachkommastellen eingeben."));const[a,b='']=text.split('.'),n=BigInt(a)*100n+BigInt(b.padEnd(2,'0'));if(n>1000000000000n)throw Error(_householdText_planning_extensions_js("Betrag ist größer als die zulässige Grenze."));return n.toString();}
 function minorInput(raw){if(raw===null||raw===undefined)return'';if(typeof raw!=='string'||!/^\d{1,16}$/.test(raw))return'';const n=BigInt(raw);return(n/100n).toString()+(globalThis.HouseholdI18n?.language() === 'en' ? '.' : ',')+(n%100n).toString().padStart(2,'0');}
 // English shows money as "€1,234.56" like every other English amount; German output is unchanged.
 function money(raw){const text=minorInput(raw);if(text!==''&&globalThis.HouseholdI18n?.language()==='en'&&/^-?\d{1,80}$/.test(String(raw)))return HouseholdI18n.moneyExact(String(raw));return text===''?_householdText_planning_extensions_js("Unbekannt"):text+' €';}
 function quantity(raw){if(typeof raw!=='string'||decimal(raw)===null)return _householdText_planning_extensions_js("Unbekannt");return raw.replace(/(\.\d*?)0+$/,'$1').replace(/\.$/,'').replace('.', globalThis.HouseholdI18n?.language() === 'en' ? '.' : ',');}
 function version(raw){if(!Number.isSafeInteger(raw)||raw<0)throw Error(_householdText_planning_extensions_js("Der gespeicherte Stand ist ungültig. Neu laden."));return raw;}
 const uuid=raw=>typeof raw==='string'&&/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(raw);
 const same=(a,b)=>JSON.stringify(a)===JSON.stringify(b);
 function rules(fields){const result={};for(const key of Object.keys(ruleLabels)){const value=fields.querySelector('[data-rule="'+key+'"]').value;if(!/^\d{1,3}$/.test(value)||Number(value)>100)throw Error(_householdText_planning_extensions_js("Alle fünf Gewichtungen als ganze Werte von 0 bis 100 angeben."));result[key]=Number(value);}return result;}
 function el(tag,text,className){const node=document.createElement(tag);if(text!==undefined&&text!==null)node.textContent=text;if(className)node.className=className;return node;}
 function button(text,handler){const node=el('button',text);node.type='button';node.addEventListener('click',handler);return node;}
 function option(select,value,label){const node=el('option',label);node.value=value;select.append(node);return node;}
 function ruleInputs(root,values={}){root.replaceChildren();for(const[key,label]of Object.entries(ruleLabels)){const wrapper=el('label',label),input=el('input');input.type='number';input.min='0';input.max='100';input.step='1';input.required=true;input.dataset.rule=key;input.value=String(values[key]??50);wrapper.append(input);root.append(wrapper);}}
 const helpers={decimal,portions,majorToMinor,minorInput,money,quantity,version,uuid,same,rules,ruleLabels,slotLabels,el,button,option,ruleInputs};
 if(typeof module!=='undefined'&&module.exports){module.exports=helpers;return;}
 function create(root,host){
  const scope={week:null,epoch:0},controllers=[],note=root.querySelector('#planning-extension-notice'),retry=root.querySelector('#planning-extension-retry');let parentLocked=false,working=false,pending=null,sequence=0;
  function lock(){host.lock(working||!!pending);for(const c of controllers)c.lock(parentLocked||working||!!pending);retry.hidden=!pending;retry.disabled=working;}
  function notice(text){note.textContent=text;note.hidden=!text;}
  function current(){return scope.week;}
  function base(){const w=current();if(!w)throw Error(_householdText_planning_extensions_js("Die Woche zuerst vollständig laden."));return{generation:version(Number(root.dataset.generation)),plan_version:version(Number(w.plan.version)),week:w.days[0]};}
  async function request(path,options={}){
   const controller=new AbortController(),timer=setTimeout(()=>controller.abort(),20000);let response;
   try{const url='/api/v1/planning'+(path.startsWith('/source/')?'':'/'+encodeURIComponent(root.dataset.id))+path;response=await fetch(url,{cache:'no-store',...options,signal:controller.signal});const text=await response.text();if(new TextEncoder().encode(text).length>16*1024*1024)throw Error(_householdText_planning_extensions_js("Antwort überschreitet die Anzeigegrenze."));let data;try{data=JSON.parse(text);}catch{throw Error(_householdText_planning_extensions_js("Die Serverantwort ist nicht lesbar."));}if(!response.ok){const error=Error(typeof data.error==='string'?data.error:_householdText_planning_extensions_js("Anfrage abgelehnt."));error.status=response.status;throw error;}return data;}finally{clearTimeout(timer);}
  }
  async function read(path){return request(path);}
  async function send(requestState){
   working=true;lock();notice(_householdText_planning_extensions_js("Änderung wird geprüft …"));
   try{const result=await request(requestState.path,{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content,'Idempotency-Key':requestState.key},body:requestState.body});pending=null;notice(_householdText_planning_extensions_js("Änderung bestätigt."));try{requestState.onSuccess?.(result);}catch{notice(_householdText_planning_extensions_js("Änderung bestätigt, aber die Detailanzeige konnte nicht aktualisiert werden. Gespeicherten Stand prüfen; keine zweite Übernahme starten."));}try{await host.refresh();}catch{notice(_householdText_planning_extensions_js("Änderung bestätigt. Aktuelle Woche konnte nicht geladen werden; gespeicherten Plan erneut laden."));}return result;}
   // A refused retry cannot prove that the first, uncertain attempt failed, so the lock stays until the saved state is reloaded.
   catch(error){const unknown=!error.status||error.status>=500;if(unknown||requestState.uncertain){requestState.uncertain=true;pending=requestState;notice(unknown?_householdText_planning_extensions_js("Ausgang der Anfrage unklar. Alle Änderungen bleiben gesperrt. Nur diese Anfrage mit derselben Kennung erneut prüfen; keine neue Übernahme starten."):_householdText_planning_extensions_js("Die Wiederholung wurde abgelehnt, die erste Anfrage kann aber bereits gespeichert sein. Alle Änderungen bleiben gesperrt. Seite neu laden und den gespeicherten Stand prüfen."));}else{pending=null;notice(error.status===409?_householdText_planning_extensions_js("Gespeicherter Stand hat sich geändert. Entwurf bleibt erhalten. Aktuellen Stand neu laden und ausdrücklich prüfen."):error.message);}throw error;}
   finally{working=false;lock();}
  }
  async function mutate(path,input,onSuccess){if(parentLocked||working||pending)throw Error(_householdText_planning_extensions_js("Zuerst den noch offenen Vorgang abschließen."));const state={path,body:JSON.stringify(input),key:crypto.randomUUID(),onSuccess};return send(state);}
  async function review(path,input){if(parentLocked||working||pending)throw Error(_householdText_planning_extensions_js("Zuerst den offenen Vorgang abschließen."));return request(path,{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content},body:JSON.stringify(input)});}
  // A refresh that did not apply (a newer week load superseded it, or notifications hold the week) stops an extension step that needs the refreshed week.
  const api={...helpers,current,base,read,review,mutate,refresh:async()=>{if(!await host.refresh())throw Error(_householdText_planning_extensions_js("Die Woche wurde nicht neu geladen. Vorgang mit der angezeigten Woche neu starten."));},ask:host.ask,writable:root.dataset.writable==='true',get locked(){return parentLocked||working||!!pending;},stamp:()=>scope.epoch,notice};
  // Controller globals are technical names; they are never translated.
  for(const factory of [window.HouseholdPlanningLeftovers,window.HouseholdPlanningBudget,window.HouseholdPlanningCalendar,window.HouseholdPlanningAutoplan]){const controller=factory?.create(root,api);if(controller)controllers.push(controller);}
  retry.addEventListener('click',async()=>{if(!pending||working)return;try{await send(pending);}catch(error){if(!error.status||error.status>=500)notice(_householdText_planning_extensions_js("Die gleiche Anfrage bleibt ungeklärt. Später erneut mit derselben Kennung prüfen."));}});
  return{
   onWeek(week){scope.week=week;scope.epoch=++sequence;for(const c of controllers)c.update(week,scope.epoch);lock();},
   setLocked(value){parentLocked=value;lock();},
   hasWork(){return!!pending||working||controllers.some(c=>c.dirty());},
   isPending(){return!!pending||working;},
   async canChangeWeek(){if(pending||working){notice(_householdText_planning_extensions_js("Die ungeklärte Anfrage zuerst mit derselben Kennung prüfen."));return false;}if(!controllers.some(c=>c.dirty()))return true;if(!await host.ask(_householdText_planning_extensions_js("Wochenbezogene Entwürfe verwerfen?"),_householdText_planning_extensions_js("Nicht gespeicherte Reste-, Budget- und Vorschlagsangaben gehören zu dieser Woche. Abbrechen erhält sie vollständig.")))return false;for(const c of controllers)c.discard();return true;}
  };
 }
 window.HouseholdPlanningExtensions={...helpers,create};
})();
