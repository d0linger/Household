const _householdText_pantry_priority_js = (source, ...args) => { const i18n = globalThis.HouseholdI18n; if (i18n) return i18n.t(source, ...args); let index = 0; return args.length ? source.replace(/%%|%[sdv]/g, token => token === '%%' ? '%' : String(args[index++] ?? '')) : source; };
/* Direct consumption in a row of the list (DESIGN.md "Direct consumption"). These rules know no page: what a row may
   offer, what it sends, and what an answer proves. The page part below only shows them. */
const HouseholdPantryQuick=(()=>{
 const tr=_householdText_pantry_priority_js;
 // Exact amounts come from pantry-daily.js, which the page loads first. Without it the rows keep their links only.
 const exact=typeof HouseholdPantryValues!=='undefined'?HouseholdPantryValues:typeof require==='function'?require('./pantry-daily.js'):null;
 // What the server's clock should show by now: its time in the last answer and what has passed since it was asked. The
 // device's clock may be wrong from the start or set meanwhile, and its running time may stand still while it sleeps, so
 // the longer of the two counts. Where both happen at once it falls behind, so it decides only what a row shows: the
 // server checks the date of a direct booking itself. A day that begins too early only leads to the reviewed form.
 function time(told,device){return new Date(told?told.server+Math.max(device.clock-told.clock,device.running-told.running):device.clock);}
 // The household's current day: the day the list was read, or a later one by the given time, because a list may stay
 // open overnight.
 function day(listed,zone,now){
  const part={};
  try{for(const {type,value} of new Intl.DateTimeFormat('en-CA',{timeZone:zone,year:'numeric',month:'2-digit',day:'2-digit'}).formatToParts(now))part[type]=value;}catch{return listed;}
  const reached=part.year+'-'+part.month+'-'+part.day;return reached>listed?reached:listed;
 }
 // Past any of its dates: such a lot keeps the reviewed way.
 function past(lot,today){return [lot.use_by_on,lot.opening_hint_on,lot.best_before_on].some(date=>Boolean(date)&&String(date).slice(0,10)<today);}
 // The amounts one press may book, or null when the row offers none. An amount that is not exact is left out.
 function offers(lot,today){
  if(!exact||lot.product_archived||lot.location_archived||past(lot,today))return null;
  const amount=(mode,raw)=>{try{return exact.amount(mode,raw,lot.stock,null,lot.unit,lot.integer_quantities).quantity;}catch{return '';}};
  // Where only whole pieces count, less than one leaves nothing to book.
  try{const stock=exact.micro(lot.stock,24);if(!stock||lot.integer_quantities&&stock<1000000n)return null;}catch{return null;}
  return {all:amount('amount',lot.stock),half:amount('half','')};
 }
 // An own amount, checked against the shown stock, so that the field says what is wrong before anything is sent. The row
 // books without showing first how it read the amount, so it asks where that is open: in German a point may also group
 // thousands, in English a comma.
 function own(raw,lot,measure,unit){
  const text=String(raw??'').trim();
  if(!text)throw Error(tr('Bitte eine Menge eintragen.'));
  const grouped=text.match(globalThis.HouseholdI18n?.language()==='en'?/^([1-9]\d{0,2}),(\d{3})$/:/^([1-9]\d{0,2})\.(\d{3})$/);
  if(grouped)throw Error(tr('„%s“ kann %s oder %s heißen. Bitte ohne Punkt eintragen.',text,measure(grouped[1]+grouped[2],lot.unit),measure(grouped[1]+'.'+grouped[2],lot.unit)));
  const wanted=exact.micro(raw);
  if(wanted>exact.micro(lot.stock,24))throw Error(tr('Es sind nur %s da.',measure(lot.stock,lot.unit)));
  if(lot.integer_quantities&&wanted%1000000n)throw Error(tr('Nur ganze %s.',unit(lot.unit)));
  return exact.amount('amount',raw,lot.stock,null,lot.unit,lot.integer_quantities).quantity;
 }
 // One press freezes its request, so a repeat sends the identical bytes. The server compares these facts with the lot.
 function body(lot,generation,action,detail){return JSON.stringify({generation,action,lot_version:lot.version,product_version:lot.product_version,location_version:lot.location_version,movement_count:lot.movement_count,balance:lot.stock,...detail});}
 // What an answer proves. No server error proves that nothing was saved: when the database connection ends with the
 // commit, the server reports one for a booking that is stored, and a second booking would count again. `write.unsure`
 // says that an earlier send of the same request got no usable answer. A refusal that brings the lot settles that send as
 // well. The server takes the sends of one request one after the other and looks for its receipt before it reads the lot,
 // and for the right member: the page's token belongs to the session, so another one's is refused earlier. Nor is that
 // send booked later: a lot that has changed never fits it again, and a date that has passed stays past, unless somebody
 // sets the household's time zone or the server's clock back meanwhile. Any other refusal proves nothing about it.
 function verdict(write,status,data){
  const answered=status>=200&&status<300;
  if(answered&&typeof data?.movement_id==='string'&&typeof data.stock_after==='string'&&Number.isSafeInteger(data.movement_count))return 'saved';
  if(answered||status===0||status>=500)return 'unclear';
  const lot=status===409&&data?.current?.id?data.current:null;
  // It names the household's day only when that is the reason.
  if(lot)return lot.existing_reversal_id?'reversed':lot.today?'past':'changed';
  return write.unsure?'locked':status===409?'conflict':'refused';
 }
 // Whether a request without a receipt is out of the question for good. It may still be on its way, and the server books it
 // as long as the lot is what the request says it is. These numbers only grow, so a greater one rules that out; the stock
 // proves nothing, because it may return to an earlier amount.
 function overtaken(request,lot,generation){
  const asked=JSON.parse(request);
  return generation>asked.generation||lot.version>asked.lot_version||lot.product_version>asked.product_version||lot.location_version>asked.location_version||lot.movement_count>asked.movement_count;
 }
 // A lot's label may hold 300 characters. Names of controls and announcements shorten it, as the questions of app.js do.
 function brief(label){
  const text=String(label).replace(/\s+/g,' ').trim(),letters=[...text];
  if(letters.length<=60)return text;
  const start=letters.slice(0,58).join(''),cut=start.lastIndexOf(' ');
  return (cut>20?start.slice(0,cut):letters.slice(0,57).join(''))+'…';
 }
 return {time,day,past,offers,own,body,verdict,overtaken,brief};
})();
if(typeof module!=='undefined')module.exports=HouseholdPantryQuick;
if(typeof document!=='undefined')(()=>{
 'use strict';const root=document.querySelector('#pantry-priority');if(!root)return;const $=s=>root.querySelector(s),form=$('#priority-filter'),rows=$('#priority-rows'),prev=$('#priority-previous'),next=$('#priority-next'),refresh=$('#priority-refresh');
 const node=(tag,text,cls)=>{const n=document.createElement(tag);if(text!==undefined)n.textContent=text;if(cls)n.className=cls;return n;},link=(text,url)=>{const a=node('a',text);a.href=url;a.className='text-action';return a;},unit=v=>v==='piece'?_householdText_pantry_priority_js("Stück"):v==='portion'?_householdText_pantry_priority_js("Portionen"):v,qty=v=>String(v).replace(/(\.\d*?)0+$/,'$1').replace(/\.$/,'').replace('.', globalThis.HouseholdI18n?.language() === 'en' ? '.' : ','),date=v=>(globalThis.HouseholdI18n?.language()==='en'?HouseholdI18n.date(String(v).slice(0,10)+'T00:00:00Z',{dateStyle:'medium',timeZone:'UTC'}):String(v).slice(0,10).split('-').reverse().join('.'));
 let active={q:'',product:''},cursor='',following='',trail=[],busy=false;const params=new URLSearchParams(location.search);form.elements.q.value=params.get('q')||'';const initialProduct=params.get('product')||'';
 const values=()=>({q:form.elements.q.value.trim(),product:form.elements.product.value});
 // The server's time in the last answer that told it, and the device's clock and running time when it was asked.
 const device=()=>({clock:Date.now(),running:performance.now()});let told=null;
 // Rows pause while an answer is on its way, so a connection that stalls has to come to an end. Every answer tells the
 // server's time. The server read it after the question, so time counts from there, however late the page hears of it.
 async function ask(url,options={}){
  const asked=device(),response=await fetch(url,{...options,headers:{Accept:'application/json',...options.headers},signal:AbortSignal.timeout(20000)}),server=Date.parse(response.headers.get('date'));
  if(server)told={server,...asked};
  return response;
 }
 async function api(url){
  const failed=_householdText_pantry_priority_js("Daten konnten nicht geladen werden.");
  const [r,data]=await ask(url).then(async r=>[r,await r.json()]).catch(()=>{throw Error(failed);});
  if(!r.ok)throw Error(data.error||failed);
  return data;
 }
 async function load(filters,target,history,focus=false){if(busy||heldBack())return;busy=true;entries.forEach(entry=>paint(entry));prev.disabled=next.disabled=refresh.disabled=form.querySelector('button.primary').disabled=true;$('#priority-error').hidden=true;rows.setAttribute('aria-busy','true');$('#priority-status').textContent=_householdText_pantry_priority_js("Reihenfolge wird geladen …");
  try{const [data,core]=await Promise.all([api('/api/v1/pantry/priority?'+new URLSearchParams({...filters,cursor:target})),outdated?api('/api/v1/core/bootstrap'):null]);if(core){renew(core.states.pantry.generation);outdated=false;}active={...filters};cursor=target;following=data.next_cursor;trail=history;entries.clear();rows.replaceChildren();let unknown=false;
   for(const l of data.records){if(!l.priority_date&&!unknown){rows.append(node('h2',_householdText_pantry_priority_js("Ohne Datumsangabe")));unknown=true;}rows.append(row(l,data));}
   if(!data.records.length)rows.append(node('h2',_householdText_pantry_priority_js("Keine passende Charge")),node('p',_householdText_pantry_priority_js("Keine aktiven Produkte und Lagerorte mit positivem Bestand für diese Auswahl. Filter ändern oder einen Zugang im Bestand buchen.")));prev.hidden=!trail.length;next.hidden=!following;$('#priority-status').textContent=(data.records.length===1?_householdText_pantry_priority_js("1 Charge auf dieser Seite · Stand "):data.records.length+_householdText_pantry_priority_js(" Chargen auf dieser Seite · Stand "))+date(data.today)+(globalThis.HouseholdZone?.suffix(data.timezone,' (',')')??' ('+data.timezone+')')+'.'+(following?_householdText_pantry_priority_js(" Weitere Chargen sind verfügbar."):_householdText_pantry_priority_js(" Ende der Auswahl."));const p=new URLSearchParams(filters);for(const[k,v]of p)if(!v)p.delete(k);window.history.replaceState(null,'',location.pathname+(p.size?'?'+p:''));if(focus)rows.focus();
  }catch(e){const n=$('#priority-error');n.textContent=e.message+_householdText_pantry_priority_js(" Die bisherige Anzeige und Filtereingaben bleiben erhalten. Erneut laden startet die Auswahl neu.");n.hidden=false;n.focus();$('#priority-status').textContent=_householdText_pantry_priority_js("Aktualisierung fehlgeschlagen; die bisherige Anzeige ist möglicherweise veraltet.");prev.hidden=next.hidden=true;}
  finally{busy=false;entries.forEach(entry=>paint(entry));rows.removeAttribute('aria-busy');prev.disabled=next.disabled=refresh.disabled=form.querySelector('button.primary').disabled=false;}
 }
 // How a lot is told apart, the same in its row and in the names of its controls.
 const batch=l=>l.label||_householdText_pantry_priority_js("Charge vom ")+date(l.received_on);
 const due=l=>({use_by:_householdText_pantry_priority_js("Zu verbrauchen bis"),opening_hint:_householdText_pantry_priority_js("Hinweis nach Öffnung"),best_before:_householdText_pantry_priority_js("Mindestens haltbar bis")})[l.priority_kind];
 // What the row says about its lot, drawn again when a booking brings newer facts.
 function facts(l,today){const row=node('div'),title=node('h2');title.append(link(l.product_name,'/m/pantry/consume/'+l.id));row.append(title,node('p',batch(l)+' · '+l.location),node('p',measure(l.stock,l.unit),'pantry-stock-line'));if(l.priority_date)row.append(node('p',due(l)+': '+date(l.priority_date)+(l.priority_date<today?_householdText_pantry_priority_js(" · Datum liegt vor heute"):l.priority_date===today?_householdText_pantry_priority_js(" · Heute"):''),'pantry-priority-date'));else row.append(node('p',_householdText_pantry_priority_js("Reihenfolge innerhalb unbekannter Daten nach Chargenkennung."),'fine'));
  const dates=[[_householdText_pantry_priority_js("Zu verbrauchen bis"),l.use_by_on],[_householdText_pantry_priority_js("Hinweis nach Öffnung"),l.opening_hint_on],[_householdText_pantry_priority_js("Mindestens haltbar bis"),l.best_before_on]].filter(([,v])=>v);if(dates.length>1)row.append(node('p',dates.map(([k,v])=>k+': '+date(v)).join(' · '),'fine'));if(l.after_open_days!==null)row.append(node('p',(l.after_open_source==='manufacturer'?_householdText_pantry_priority_js("Herstellerangabe"):_householdText_pantry_priority_js("Eigene Angabe"))+': '+l.after_open_days+_householdText_pantry_priority_js(" Tage nach Öffnung")+(!l.opened_on?_householdText_pantry_priority_js(" · Öffnungsdatum fehlt"):'')+(l.after_open_note?' · '+l.after_open_note:''),'fine'));return row;
 }
 // Direct consumption (DESIGN.md "Direct consumption"). An entry holds what the server last said about its lot and at
 // most one write. The controls of a row stay in the page, so focus and a typed amount stay too.
 const tr=_householdText_pantry_priority_js,quick=HouseholdPantryQuick;
 const writable=root.dataset.writable==='true',live=$('#priority-booking-status'),entries=new Map();
 // A conflict that names no lot may come from an older module generation; the next load of the list then reads it too.
 let generation=Number(root.dataset.generation),outdated=false;
 // It only grows, and answers may arrive in another order than they were given, so an older one changes nothing. Only
 // emptying the pantry raises it, and no lot outlives that, so a newer one never lets the facts of an older row pass.
 function renew(current){if(current>generation){generation=current;outdated=false;}}
 const today=entry=>quick.day(entry.listed,entry.zone,quick.time(told,device()));
 // A row keeps its one write, with the identical request, until it is settled. Its state is 'saving'; 'unclear' without a
 // usable answer; 'locked' when a repeat was refused without settling it; 'missing' when the server has no receipt so far,
 // but may still get the request. In 'conflict' only the first send was refused, so nothing is open, but the row needs the
 // current stock. While the outcome is open the list may not move on.
 const unsettled=({write})=>Boolean(write)&&write.state!=='conflict';
 // The row may check its dates and book again only when no earlier booking is left to settle.
 const free=entry=>!entry.write;
 function measure(quantity,code){
  const shown=qty(quantity);
  // English has a word of its own for a single piece, and only the whole text tells it from "Stück" for several.
  if(shown==='1'&&code==='piece')return tr('1 Stück');
  return shown+' '+(code==='portion'&&shown==='1'?tr('Portion'):unit(code));
 }
 function control(text,kind,handler){
  const button=node('button',text);button.type=handler?'button':'submit';button.dataset.quick=kind;
  if(handler)button.addEventListener('click',handler);
  return button;
 }
 function row(lot,data){
  const article=node('article',undefined,'pantry-priority-row'),actions=node('div',undefined,'actions'),shown=facts(lot,data.today);
  article.dataset.lot=lot.id;
  const review=link(tr('Charge auswählen und Verbrauch prüfen'),'/m/pantry/consume/'+lot.id),edit=link(tr('Charge bearbeiten'),'/m/pantry/lots/'+lot.id);
  if(!writable){actions.append(review,edit);article.append(shown,actions);return article;}
  const entry={article,lot,facts:shown,listed:data.today,zone:data.timezone,expanded:false,write:null,undo:'',reading:false,text:'',failed:false,hint:'',changed:-Infinity,moved:-Infinity};
  entry.loss=link(tr('Verlust dieser Charge erfassen'),'/m/pantry/lots/'+lot.id+'/waste');
  buildChoices(entry);buildOutcome(entry);
  actions.append(review,entry.loss,edit);article.classList.add('pantry-quick-row');article.append(shown,entry.toggle,entry.panel,entry.outcome,actions);
  // The second tap of a double tap, a key held down or a finger already on its way must not press what has just moved
  // there: nothing in a row that changed, and no booking in a row that may have moved.
  article.addEventListener('click',event=>{
   const booking=event.target.closest('[data-quick]:not([data-quick=toggle])');
   if(performance.now()-(booking?entry.moved:entry.changed)<400){event.preventDefault();event.stopImmediatePropagation();}
  },true);
  article.addEventListener('keydown',event=>{if(event.repeat&&event.key==='Enter')event.preventDefault();});
  entries.set(lot.id,entry);paint(entry);
  return article;
 }
 function buildChoices(entry){
  const id='priority-quick-'+entry.lot.id,choices=node('div',undefined,'pantry-quick-choices');
  entry.toggle=control(tr('Verbrauchen'),'toggle',()=>{
   if(!entry.expanded&&free(entry)&&!offered(entry))return;
   entry.expanded=!entry.expanded;shift(entry);paint(entry);
   // Near the lower edge of the screen the choices would open out of sight.
   if(entry.expanded)entry.panel.scrollIntoView({block:'nearest'});
  });
  entry.panel=node('div',undefined,'pantry-quick');entry.panel.id=id;entry.toggle.setAttribute('aria-controls',id);
  const question=node('p',tr('Was wurde verbraucht?'),'pantry-quick-question');question.id=id+'-question';
  entry.panel.setAttribute('role','group');entry.panel.setAttribute('aria-labelledby',question.id);
  entry.all=control('','all',()=>consume(entry,entry.all));entry.all.className='primary';
  entry.half=control('','half',()=>consume(entry,entry.half));
  choices.append(entry.all,entry.half);
  const own=node('form',undefined,'pantry-quick-own'),field=node('label');
  entry.caption=node('span');entry.input=node('input');entry.input.name='amount';entry.input.inputMode='decimal';entry.input.maxLength=20;entry.input.autocomplete='off';
  entry.problem=node('p',undefined,'row-status');entry.problem.classList.add('error');entry.problem.id=id+'-problem';entry.problem.hidden=true;
  entry.input.setAttribute('aria-describedby',entry.problem.id);
  entry.submit=control('','own');
  field.append(entry.caption,entry.input);own.noValidate=true;own.append(field,entry.submit,entry.problem);
  own.addEventListener('submit',event=>{event.preventDefault();consume(entry,entry.submit);});
  // Typing takes a message away and names the amount on the button, which may wrap. Both move only what is below, so they
  // do not hold back the row a person is typing in.
  entry.input.addEventListener('input',()=>{
   const {offsetHeight}=entry.panel;problem(entry,'');paintOwn(entry);
   if(entry.panel.offsetHeight!==offsetHeight)nudge(entry);
  });
  entry.panel.append(question,node('p',tr('Wird sofort gebucht. Danach kannst du es hier rückgängig machen.'),'fine'),choices,own);
 }
 function buildOutcome(entry){
  entry.outcome=node('div',undefined,'pantry-quick-outcome');entry.note=node('p',undefined,'row-status');
  entry.next=control('','undo',()=>follow(entry));
  entry.outcome.append(entry.note,entry.next);
 }
 // Purchases label all lots of a product alike ("Einkauf: Milch"), so the name also holds the place and the date.
 const who=({lot})=>[lot.product_name,quick.brief(batch(lot)),lot.location,lot.priority_date&&due(lot)+' '+date(lot.priority_date)].filter(Boolean).join(', ');
 function label(target,text,entry){target.setAttribute('aria-label',text+': '+who(entry));}
 function problem(entry,text){
  if(text)shift(entry);
  entry.problem.textContent=text;entry.problem.hidden=!text;
  if(text)entry.input.setAttribute('aria-invalid','true');else entry.input.removeAttribute('aria-invalid');
 }
 function paint(entry){
  const active=document.activeElement,{write}=entry,saving=write?.state==='saving',ready=!busy&&free(entry);
  const date=today(entry),offer=quick.offers(entry.lot,date),choice=(button,quantity,text)=>{button.hidden=!quantity;button.textContent=text;label(button,text,entry);};
  entry.toggle.hidden=!offer;entry.panel.hidden=!offer||!entry.expanded;
  entry.toggle.setAttribute('aria-expanded',String(!entry.panel.hidden));label(entry.toggle,tr('Verbrauchen'),entry);
  choice(entry.all,offer?.all,tr('Alles, %s',measure(offer?.all||'',entry.lot.unit)));
  choice(entry.half,offer?.half,tr('Hälfte, %s',measure(offer?.half||'',entry.lot.unit)));
  entry.caption.textContent=tr('Menge in %s',unit(entry.lot.unit));label(entry.input,entry.caption.textContent,entry);paintOwn(entry);
  // The pressed control keeps the focus and shows the wait; the other choices of the row pause.
  for(const button of [entry.all,entry.half,entry.submit]){
   const pressed=saving&&write.pressed===button;
   button.disabled=!ready&&!pressed;HouseholdPending.busy(button,pressed);
  }
  entry.input.readOnly=!ready;
  paintNext(entry);
  entry.note.textContent=[saving?HouseholdPending.label('saving'):entry.text,entry.hint].filter(Boolean).join(' ');
  entry.note.classList.toggle('error',!saving&&entry.failed);entry.outcome.hidden=!entry.note.textContent;
  entry.loss.hidden=!quick.past(entry.lot,date);
  // Focus moves only when this paint took away the control it was on. The field takes no typing while a booking is open,
  // so once Enter in it has brought such an outcome, it has nothing more to offer either.
  if(entry.article.contains(active)&&(!usable(active)||active===entry.input&&write&&!saving))lead(entry);
 }
 // The button names the own amount as soon as the field holds one, so the press that books shows how the row read it.
 function paintOwn(entry){
  let text=tr('Menge verbrauchen');
  try{text=tr('%s verbrauchen',measure(quick.own(entry.input.value,entry.lot,measure,unit),entry.lot.unit));}catch{}
  entry.submit.textContent=text;label(entry.submit,text,entry);
 }
 const usable=target=>Boolean(target)&&!target.disabled&&!target.closest('[hidden]');
 // To the control a person needs next in this row.
 function lead(entry){([entry.next,entry.write?.pressed,entry.toggle].find(usable)||entry.facts.querySelector('a')).focus();}
 // One control follows the outcome: take the booking back, send it again, or read the current stock.
 function paintNext(entry){
  const {write,next}=entry,saving=write?.state==='saving',waiting=entry.reading||saving&&write.pressed===next;
  HouseholdPending.busy(next,waiting);
  if(waiting)return;
  next.disabled=busy;
  const kind=saving?'':['locked','conflict'].includes(write?.state)?'reload':write?'retry':entry.undo?'undo':'';
  next.hidden=!kind;
  if(!kind)return;
  const text=kind==='undo'?tr('Rückgängig'):kind==='retry'?HouseholdPending.retryLabel('unclear'):tr('Aktuellen Bestand laden');
  next.dataset.quick=kind;next.replaceChildren(...(globalThis.HouseholdIcon?[globalThis.HouseholdIcon(kind==='undo'?'undo':'refresh')]:[]),text);
  label(next,text,entry);
 }
 // A live region speaks only when its text changes. The same message again ends with a no-break space, so a repeated press
 // is answered as well.
 function announce(entry,text=entry.note.textContent){const said=text+' '+who(entry);live.textContent=said===live.textContent?said+'\u00a0':said;}
 // The rows may have moved just now, so none of them books for a moment, except the one a person is typing in.
 function nudge(typing){const now=performance.now();entries.forEach(entry=>{if(entry!==typing)entry.moved=now;});}
 // The row itself opens, closes or shows something new.
 function shift(entry){nudge();entry.changed=entry.moved;}
 // Whatever comes or goes outside the rows can push the list as well: an error, a barcode result, the product picker,
 // a notice of the page frame. The live region is only read out and moves nothing.
 new MutationObserver(records=>{if(records.some(({target})=>target!==live&&!rows.contains(target)))nudge();})
  .observe(root.closest('main'),{subtree:true,childList:true,characterData:true,attributes:true,attributeFilter:['hidden','open']});
 function say(entry,text,failed=false){entry.text=text;entry.failed=failed;entry.hint='';shift(entry);paint(entry);announce(entry);}
 // Leaves what the row says about its booking and adds to it.
 function add(entry,text){entry.hint=text;shift(entry);paint(entry);announce(entry);}
 // Nothing was sent. An earlier booking of the row stays named and can still be taken back.
 function refuse(entry,text){if(entry.undo){entry.failed=true;add(entry,text);}else say(entry,text,true);}
 // While an answer is on its way the row says no more than that.
 function wait(entry){entry.hint='';live.textContent='';shift(entry);paint(entry);}
 // Newer facts replace what the row says about its lot, its dates included.
 function adopt(entry,lot){
  const focused=entry.facts.contains(document.activeElement),shown=facts(lot,today(entry));
  entry.lot=lot;entry.facts.replaceWith(shown);entry.facts=shown;
  if(focused)shown.querySelector('a').focus();
 }
 const overdue=()=>tr('Das Datum liegt jetzt vor heute. Einen neuen Verbrauch bitte auf der Seite der Charge prüfen.');
 // The day may have changed since the list was loaded; a lot that is past its date by now is reviewed on its own page.
 function offered(entry){
  const offer=quick.offers(entry.lot,today(entry));
  if(offer)return offer;
  entry.expanded=false;adopt(entry,entry.lot);refuse(entry,overdue());
  return null;
 }
 function consume(entry,pressed){
  if(busy||!free(entry))return;
  const offer=offered(entry);
  if(!offer)return;
  let quantity=pressed===entry.all?offer.all:'';
  if(pressed===entry.submit){
   try{quantity=quick.own(entry.input.value,entry.lot,measure,unit);}catch(error){problem(entry,error.message);entry.input.focus();announce(entry,error.message);return;}
  }
  start(entry,pressed,'consume',{mode:pressed===entry.half?'half':'amount',quantity,pack_id:'',pack_version:0,direct:true});
 }
 function follow(entry){
  const {write}=entry;
  if(busy||entry.reading||write?.state==='saving')return;
  if(['locked','conflict'].includes(write?.state))void reread(entry);
  else if(write){write.pressed=entry.next;void send(entry);}
  else if(entry.undo)start(entry,entry.next,'undo',{movement_id:entry.undo});
 }
 function start(entry,pressed,action,detail){
  problem(entry,'');
  entry.write={action,pressed,key:crypto.randomUUID(),body:quick.body(entry.lot,generation,action,detail),state:'saving',unsure:false};
  void send(entry);
 }
 const view=({lot})=>'/api/v1/pantry/lots/'+lot.id+'/consume';
 async function read(url){
  const response=await ask(url);
  if(!response.ok||response.redirected)throw Error(String(response.status));
  return response.json();
 }
 async function send(entry){
  const {write}=entry,csrf=document.querySelector('meta[name="csrf-token"]').content;
  // Without a connection nothing is sent and nothing is booked, as on shopping rows; only an unclear write stays open.
  if(!navigator.onLine&&!write.unsure){entry.write=null;refuse(entry,tr('Offline nicht möglich. Buchen braucht eine Verbindung.'));return;}
  write.state='saving';wait(entry);
  // From here on the row's undo would belong to this booking, not to the one before.
  if(write.action==='consume')entry.undo='';
  let status=0,data=null;
  try{
   const response=await ask(view(entry),{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf,'Idempotency-Key':write.key},body:write.body});
   status=response.redirected?401:response.status;data=await response.json();
  }catch{}
  // The receipt of a repeat holds the stock of its own time. Somebody may have booked since, so the lot is read as well.
  const repeated=write.unsure&&quick.verdict(write,status,data)==='saved';
  answer(entry,write,status,data,repeated?await read(view(entry)).catch(()=>null):undefined);
 }
 // `found` is set after a repeat only: what the server says about the lot by now, or null when it could not be read.
 function answer(entry,write,status,data,found){
  const verdict=quick.verdict(write,status,data);
  if(verdict==='unclear'){write.unsure=true;write.state=verdict;say(entry,HouseholdPending.label(verdict),true);return;}
  entry.write=null;
  if(verdict==='saved'){booked(entry,data,found);return;}
  if(data?.current?.id){entry.listed=data.current.today||entry.listed;adopt(entry,data.current);}
  const now=measure(entry.lot.stock,entry.lot.unit),reason=(data?.error||(status===401?tr('Anmeldung erforderlich'):tr('Buchung wurde abgelehnt.'))).replace(/[^.!?…]$/,'$&.');
  if(verdict==='reversed')reversed(entry);
  // For an undo this leaves open whether somebody else has already taken the booking back; the next press tells.
  else if(verdict==='changed')say(entry,tr('Inzwischen geändert. Bestand jetzt: %s. Es wurde nichts gebucht.',now),true);
  // After an earlier send without an answer the row claims no more than the server has shown: nothing so far. That send is
  // refused as well when it arrives, unless the household's day goes back meanwhile, and the lot's page shows what is booked.
  else if(verdict==='past')say(entry,(write.unsure?tr('Bisher wurde nichts gebucht.'):HouseholdPending.label('failed'))+' '+overdue(),true);
  else{
   // Without the current stock the row cannot go on: it is read on request, with the receipt of this very request.
   if(verdict!=='refused'){write.state=verdict;entry.write=write;}
   if(verdict==='conflict')outdated=true;
   say(entry,HouseholdPending.label(verdict==='locked'?'unclear':'failed')+' '+reason,true);
  }
 }
 // A receipt says what was there right after its booking, `found` what is there now and whether the booking still counts.
 function booked(entry,receipt,found){
  adopt(entry,found?.lot||{...entry.lot,stock:receipt.stock_after,movement_count:receipt.movement_count});
  const left=measure(entry.lot.stock,entry.lot.unit),stock=found?[tr('Bestand jetzt: %s.',left)]:[tr('Bestand danach: %s.',left)];
  if(found===null)stock.push(tr('Der aktuelle Bestand konnte nicht geladen werden.'));
  if(receipt.kind==='undo'){entry.undo='';say(entry,[tr('Rückgängig gemacht.'),...stock].join(' '));return;}
  entry.undo=receipt.movement_id;entry.expanded=false;entry.input.value='';
  if(undone(entry,found)){reversed(entry);return;}
  say(entry,[tr('%s verbraucht.',measure(receipt.quantity,receipt.unit)),...stock].join(' '));
 }
 // Somebody else may have taken the row's booking back before its outcome was known here. The answer lists the lot's latest
 // 20 operations; for an older one the next press tells.
 const undone=(entry,found)=>Boolean(found?.operations?.some(operation=>operation.undone&&operation.movement_id===entry.undo));
 function reversed(entry){entry.undo='';say(entry,tr('Dieser Verbrauch ist schon rückgängig gemacht. Bestand jetzt: %s.',measure(entry.lot.stock,entry.lot.unit)));}
 // The lot was read again, together with the receipt of the row's request and both from the same moment. Without a receipt
 // nothing is booked so far. Only a lot that has changed since proves that the request will not be booked later either.
 // Otherwise the row keeps it, and sending it again settles it: booked once, whichever of the two arrives first. The
 // generation is the one in this answer, because the page may have heard of a newer one since.
 function settle(entry,found){
  const {write}=entry,{lot,receipt}=found,now=measure(lot.stock,lot.unit),open=write.state!=='conflict';
  entry.write=null;
  if(receipt){booked(entry,receipt,found);return;}
  adopt(entry,lot);
  if(open&&!quick.overtaken(write.body,lot,found.generation)){
   write.state='missing';entry.write=write;
   say(entry,tr('Bisher wurde nichts gebucht, aber die Buchung kann noch ankommen. Bestand jetzt: %s.',now),true);
  }else if(undone(entry,found))reversed(entry);
  else if(open)say(entry,tr('Es wurde nichts gebucht. Bestand jetzt: %s.',now),true);
  else say(entry,tr('Bestand jetzt: %s.',now));
 }
 // Nothing can be booked on a lot that does not exist any more, whatever is still on its way. Every number, link and control
 // of its row belonged to it. The row keeps what the lot was called, says that it is gone and offers to load the list again.
 function vanished(entry){
  const {article,lot,note,outcome}=entry,focused=article.contains(document.activeElement),name=node('div'),again=control(tr('Erneut laden'),'list',()=>refresh.click());
  shift(entry);entries.delete(lot.id);
  name.append(node('h2',lot.product_name),node('p',batch(lot)+' · '+lot.location));
  note.textContent=tr('Diese Charge gibt es nicht mehr. Bitte die Liste neu laden.');note.classList.add('error');
  outcome.replaceChildren(note,again);article.replaceChildren(name,outcome);
  if(focused)again.focus();
  announce(entry);
 }
 // One answer settles the booking or leaves it open, because between two anything may change: who is signed in, the pantry,
 // the lot. It names the member and the household whose receipts were searched, the lot or that there is none any more, and
 // the module generation. A 404 settles nothing: a pantry that is switched off gives it to every lot, and a proxy to
 // everything while the server restarts. Nor does a server of an older release, as after a rollback: it names nobody.
 async function reread(entry){
  entry.reading=true;wait(entry);
  const found=await read(view(entry)+'?request_key='+entry.write.key).catch(()=>null)||{},{member,household,lot,generation:current}=found;
  entry.reading=false;
  // The list may have been loaded again meanwhile. Then this row is gone, and a late answer must not change the page.
  if(entries.get(entry.lot.id)!==entry)return;
  // Only the member who sent the request finds its receipt, and somebody else may have signed in in another tab.
  const {dataset}=document.body,mine=member===dataset.user&&household===dataset.household;
  if(!mine){add(entry,member?tr('Angemeldeter Haushalt oder Benutzer wurde gewechselt. Diese Ansicht neu öffnen.'):tr('Bestand konnte nicht geladen werden.'));return;}
  renew(current);
  if(lot)settle(entry,found);else vanished(entry);
 }
 // Loading the list again would drop a row whose outcome is open, so the press leads to that row instead.
 function heldBack(){
  const entry=[...entries.values()].find(unsettled);
  if(!entry)return false;
  add(entry,tr('Die Liste lässt sich erst neu laden, wenn diese Buchung feststeht.'));
  lead(entry);
  return true;
 }
 window.addEventListener('beforeunload',event=>{if([...entries.values()].some(unsettled)){event.preventDefault();event.returnValue='';}});
 form.addEventListener('submit',e=>{e.preventDefault();if(form.elements.product.value&&form.elements.product.dataset.referenceState!=='ready'){const n=$('#priority-error');n.textContent=_householdText_pantry_priority_js("Gewählte Produktzuordnung zuerst erneut laden.");n.hidden=false;n.focus();return;}load(values(),'',[],true);});refresh.addEventListener('click',()=>load(values(),'',[],true));next.addEventListener('click',()=>load(active,following,[...trail,cursor],true));prev.addEventListener('click',()=>load(active,trail.at(-1)||'',trail.slice(0,-1),true));
 $('#priority-barcode').addEventListener('submit',async e=>{e.preventDefault();const barcodeForm=e.currentTarget,button=barcodeForm.querySelector('button');if(button.disabled)return;button.disabled=true;$('#priority-barcode-result').replaceChildren();$('#priority-barcode-status').textContent=_householdText_pantry_priority_js("Lokale Zuordnung wird gesucht …");try{const code=barcodeForm.elements.code.value.trim();if(!/^[\x21-\x7e]{1,64}$/.test(code))throw Error(_householdText_pantry_priority_js("1 bis 64 sichtbare ASCII-Zeichen ohne Leerzeichen erforderlich."));const result=await api('/api/v1/pantry/lookup?'+new URLSearchParams({code}));$('#priority-barcode-status').textContent=_householdText_pantry_priority_js("Gefunden: ")+result.name+(result.archived?_householdText_pantry_priority_js(" · Produkt archiviert"):'')+(result.pack_label?' · '+result.pack_label+(result.pack_disabled?_householdText_pantry_priority_js(" (deaktiviert)"):''):'');$('#priority-barcode-result').append(link(_householdText_pantry_priority_js("Chargen dieses Produkts auswählen"),'/m/pantry/priority?product='+result.product_id));}catch(e){$('#priority-barcode-status').textContent=_householdText_pantry_priority_js("Keine verwendbare Zuordnung: ")+e.message+_householdText_pantry_priority_js(" Barcode bleibt zur Korrektur erhalten.");}finally{button.disabled=false;}});
 load({q:form.elements.q.value.trim(),product:initialProduct},'',[]);
})();
