'use strict';
const _householdText_today_js=(source,...args)=>{
  if(globalThis.HouseholdI18n)return globalThis.HouseholdI18n.t(source,...args);
  let i=0;return source.replace(/%%|%[sdv]/g,token=>token==='%%'?'%':String(args[i++]??''));
};
(function(){
  const tr=_householdText_today_js;
  function tileLabel(link,text){link.textContent=text;if(globalThis.HouseholdIcon)link.append(globalThis.HouseholdIcon('chevron-right'));}
  function safeURL(value){
    if(typeof value!=='string'||!value.startsWith('/')||value.startsWith('//')||/[\\\u0000-\u001f\u007f]/.test(value))return '/notifications';
    try{const url=new URL(value,'https://household.invalid');return url.origin==='https://household.invalid'?url.pathname+url.search+url.hash:'/notifications';}catch{return '/notifications';}
  }
  function sectionModel(value,limit){
    if(!value||!['ready','disabled','error'].includes(value.state))return {state:'error',items:[],more:false};
    if(value.state!=='ready')return {state:value.state,items:[],more:false};
    if(!Array.isArray(value.items))return {state:'error',items:[],more:false};
    const items=value.items.slice(0,limit).filter(item=>item&&typeof item.title==='string'&&typeof item.url==='string').map(item=>({title:item.title.slice(0,1000),url:safeURL(item.url),meta:typeof item.meta==='string'?item.meta.slice(0,300):'',read:item.read===true,overdue:item.overdue===true,image:typeof item.image==='string'&&/^\/attachments\/[a-f0-9-]{36}\/preview$/.test(item.image)?item.image:'',minor:typeof item.minor==='string'&&/^-?(?:0|[1-9]\d{0,59})$/.test(item.minor)?item.minor:null,
      id:typeof item.id==='string'&&/^[a-f0-9-]{36}$/.test(item.id)?item.id:'',version:Number.isSafeInteger(item.version)&&item.version>=0?item.version:null,
      requiredOpen:Number.isSafeInteger(item.required_open)&&item.required_open>=0?item.required_open:null,prerequisitesMet:typeof item.prerequisites_met==='boolean'?item.prerequisites_met:null}));
    return {state:'ready',items,more:value.more===true||value.items.length>limit,generation:Number.isSafeInteger(value.generation)&&value.generation>0?value.generation:null};
  }
  function dayLabel(day,locale){
    if(typeof day!=='string'||!/^\d{4}-\d{2}-\d{2}$/.test(day))return '';
    const date=new Date(day+'T12:00:00Z');
    if(!Number.isFinite(date.getTime())||date.toISOString().slice(0,10)!==day)return '';
    return new Intl.DateTimeFormat(locale,{weekday:'long',day:'numeric',month:'long',timeZone:'UTC'}).format(date);
  }
  // The count of the "Heute erledigt" disclosure; a cut list says so with "+".
  function completedLabel(done){return tr('Heute erledigt (%s)',done.items.length+(done.more?'+':''));}
  function taskProgress(open,done){
    if([open,done].some(v=>!v||v.state!=='ready'||v.more||!Array.isArray(v.items)))return null;
    const total=open.items.length+done.items.length;
    return total?{done:done.items.length,total,percent:Math.round(done.items.length*100/total)}:null;
  }
  // Direct completion on Today (decision 1): only writers, only when the work view
  // would accept it at once (known version, no open required steps, prerequisites
  // met). Open required steps lead to the work view; anything else is only shown.
  function taskAction(item,generation,canWrite){
    if(!canWrite||!item||!item.id||generation===null||item.version===null||item.prerequisitesMet!==true||item.requiredOpen===null)return 'view';
    return item.requiredOpen===0?'complete':'work';
  }
  // The household zone is named only when it differs from this device's zone (F-N12).
  function dateLine(label,zone,device){return label?(zone&&zone!==device?label+' · '+zone:label):'';}
  if(typeof module!=='undefined'&&module.exports){module.exports={safeURL,sectionModel,dayLabel,taskProgress,completedLabel,dateLine,taskAction};return;}
  const root=document.querySelector('#today');if(!root)return;
  const $=id=>document.getElementById(id),status=$('today-status'),refresh=$('today-refresh'),error=$('today-error');
  const descriptions={
    tasks:{limit:6,empty:()=>tr('Für dich sind heute keine offenen Aufgaben fällig.'),disabled:()=>tr('Die Aufgabenverwaltung ist in diesem Haushalt nicht aktiviert.')},
    shopping:{limit:4,empty:()=>tr('Keine offenen Artikel auf der Einkaufsliste.'),disabled:()=>tr('Einkaufslisten sind in diesem Haushalt nicht aktiviert.')},
    finances:{limit:3,empty:()=>tr('Keine Finanzdaten für diesen Monat.'),disabled:()=>tr('Finanzen sind in diesem Haushalt nicht aktiviert.')},
    notifications:{limit:6,empty:()=>tr('Keine aktuellen Mitteilungen für dich.'),disabled:()=>tr('Mitteilungen sind derzeit nicht verfügbar.')},
    cooking:{limit:3,empty:()=>tr('Keine offene Kochsitzung. Starte in einem Rezept, wenn du kochen möchtest.'),disabled:()=>tr('Das Kochbuch ist in diesem Haushalt nicht aktiviert.')},
    meals:{limit:6,empty:()=>tr('Für heute ist noch keine Mahlzeit geplant.'),disabled:()=>tr('Die Essensplanung ist in diesem Haushalt nicht aktiviert.')}
  };
  let active=null,sequence=0;
  // Held completions (decision 1). There is no audited reopen, so nothing is sent
  // while "Rückgängig" is offered: the write is frozen at the click (key, generation,
  // version) and sent once when the window ends, the page is hidden or left. An
  // unclear or rolled-back send keeps its key and body for "Erneut senden".
  const canWrite=root.dataset.canWrite==='true',taskStatus=$('today-task-status'),held=new Map(),undoneAt=new Map(),rows=new WeakMap(),holdFor=10000,resubmitted=new WeakSet();
  function announce(text,visible,kind){taskStatus.textContent=text;taskStatus.classList.toggle('sr-only',!visible);taskStatus.dataset.kind=visible?kind||'':'';}
  function taskRow(id){return id?$('today-tasks').querySelector('li[data-task="'+id+'"]'):null;}
  function control(text,label,handler){const button=document.createElement('button');button.type='button';button.className='today-task-action';button.textContent=text;button.setAttribute('aria-label',label);button.addEventListener('click',handler);return button;}
  function note(text,failed){const span=document.createElement('span');span.className='today-task-note'+(failed?' today-task-failed':'');span.textContent=text;return span;}
  function paintTask(li,item,generation){
    const write=held.get(item.id),old=li.querySelector('.today-task-control'),box=document.createElement('span'),focused=Boolean(old&&old.contains(document.activeElement));
    // Struck through only while the completion is pending; an unsaved one reads as open again.
    box.className='today-task-control';li.classList.toggle('today-task-held',Boolean(write)&&(write.state==='waiting'||write.state==='sending'));
    // Facts that changed while a completion was held decide the row once it is undone: it may now lead to the work.
    const action=taskAction(item,generation,canWrite);
    if(!write&&action!=='complete'){
      old?.remove();li.classList.remove('today-task-direct');delete li.dataset.task;rows.delete(li);
      const a=li.querySelector('a');if(a&&!a.querySelector('.today-task-verb')){a.querySelector('.today-task-chevron')?.remove();const verb=document.createElement('span');verb.className='today-task-verb';verb.textContent=action==='work'?tr('Abarbeiten'):tr('Ansehen');a.append(verb);}
      if(focused)a?.focus();return box;
    }
    if(!write)box.append(control(tr('Erledigt'),tr('%s als erledigt markieren',item.title),()=>hold(item,generation)));
    else if(write.state==='waiting')box.append(control(tr('Rückgängig'),tr('%s: Erledigung rückgängig machen',item.title),()=>undo(write)));
    else if(write.state==='sending')box.append(note(tr('Wird gespeichert …')));
    else{const retry=write.state==='unclear'?tr('Erneut senden'):tr('Erneut versuchen');box.append(note(write.state==='unclear'?tr('Nicht bestätigt. Vielleicht schon gespeichert.'):tr('Nicht gespeichert.'),true),control(retry,retry+': '+item.title,()=>send(write)));}
    if(old)old.replaceWith(box);else li.append(box);
    if(focused)(box.querySelector('button')||li.querySelector('a')).focus();
    return box;
  }
  // A final refusal releases the row at once: not struck through, no direct completion on stale facts, a note and the
  // task link until fresh facts arrive.
  function release(write){const li=taskRow(write.id);if(!li)return;li.classList.remove('today-task-held');const box=li.querySelector('.today-task-control');if(!box)return;const focused=box.contains(document.activeElement);box.replaceChildren(note(write.unclear?tr('Nicht bestätigt. Vielleicht schon gespeichert.'):tr('Nicht gespeichert.'),true));if(focused)li.querySelector('a')?.focus();}
  function repaint(write){const li=taskRow(write.id),data=li&&rows.get(li);if(data)paintTask(li,data.item,data.generation);}
  function hold(item,generation){
    if(held.has(item.id)||!canWrite)return;
    // The second click of a double click on "Rückgängig" lands on the restored "Erledigt"; it must not complete again.
    if(performance.now()-(undoneAt.get(item.id)??-Infinity)<400)return;
    // The request (body and key) is frozen at the click; latest holds the newest facts a refresh showed for the task,
    // which a row kept beyond a cut list and an undo use.
    let resolve;const write={id:item.id,title:item.title,item,generation,latest:{item,generation},key:crypto.randomUUID(),body:JSON.stringify({generation,version:item.version,action:'complete',actual_minutes:null}),state:'waiting',started:performance.now(),settled:new Promise(done=>{resolve=done;})};
    write.resolve=resolve;write.timer=setTimeout(()=>send(write),holdFor);held.set(item.id,write);
    const li=taskRow(item.id);if(li)paintTask(li,item,generation).querySelector('button')?.focus();
    announce(tr('%s wird in 10 Sekunden als erledigt gespeichert. Bis dahin kannst du es rückgängig machen.',item.title),false);
  }
  // A waiting completion that will not be sent: its timer stops, the write goes and a waiting form submit is released.
  function cancel(write){clearTimeout(write.timer);held.delete(write.id);write.resolve();}
  // Access ended (401, 403 or a sign-in redirect): the tasks section is cleared, so a waiting completion is cancelled
  // rather than sent later with no row to undo it. One already sending keeps its write: its outcome may be unclear.
  function cancelWaiting(){let cancelled=false;for(const write of [...held.values()])if(write.state==='waiting'){cancel(write);cancelled=true;}
    if(cancelled)announce(tr('Nicht gespeichert. Melde dich erneut an und erledige die Aufgabe dann noch einmal.'),true,'refused');}
  function undo(write){
    // The second click of a double click lands on "Rückgängig"; it must not undo.
    if(write.state!=='waiting'||performance.now()-write.started<400)return;
    cancel(write);undoneAt.set(write.id,performance.now());
    const li=taskRow(write.id),data=li&&rows.get(li);if(data)paintTask(li,data.item,data.generation).querySelector('button')?.focus();
    announce(tr('Rückgängig gemacht. %s bleibt offen.',write.title),false);
  }
  function send(write){
    if(write.state==='sending'||held.get(write.id)!==write)return;
    clearTimeout(write.timer);write.state='sending';write.settled=new Promise(done=>{write.resolve=done;});repaint(write);
    // The request starts synchronously, so a pagehide flush is on its way before the page goes.
    const controller=new AbortController(),timer=setTimeout(()=>controller.abort(),15000);
    fetch('/api/v1/chores/occurrences/'+write.id,{method:'POST',credentials:'same-origin',cache:'no-store',keepalive:true,signal:controller.signal,headers:{'Content-Type':'application/json',Accept:'application/json','Idempotency-Key':write.key,'X-CSRF-Token':document.querySelector('meta[name="csrf-token"]')?.content||''},body:write.body})
      .then(async response=>{let data=null;try{data=await response.json();}catch{}settle(write,response.redirected?401:response.status,data);},()=>settle(write,0,null)).finally(()=>clearTimeout(timer));
  }
  function settle(write,status,data){
    write.resolve();if(held.get(write.id)!==write)return;
    const visible=document.visibilityState==='visible';
    // While Today is hidden its sections are empty; nothing naming a task is written then.
    if(status>=200&&status<300){held.delete(write.id);
      // The saved row reads as done at once: a refresh that fails while another completion is held keeps the rows as they are.
      const li=taskRow(write.id),box=li?.querySelector('.today-task-control');if(box){const focused=box.contains(document.activeElement);box.replaceChildren(note(tr('Erledigt')));if(focused)li.querySelector('a')?.focus();}
      if(visible){announce(tr('%s ist erledigt.',write.title),false);load({quiet:true});}return;}
    const outcome=globalThis.HouseholdPending?.outcome({status})??(status===0||status===502||status===504?'unclear':status>=500?'failed':null);
    // A completion that was once unclear stays unclear through a failed resend: it may already be saved.
    if(outcome==='unclear')write.unclear=true;
    if(outcome){write.state=write.unclear?'unclear':outcome;const unclear=write.state==='unclear';
      if(taskRow(write.id)){repaint(write);if(visible)announce(unclear?tr('%s: nicht bestätigt, vielleicht schon gespeichert.',write.title):tr('%s: nicht gespeichert.',write.title),false);}
      else announce(unclear?tr('Eine Erledigung ist nicht bestätigt und vielleicht schon gespeichert. Sobald die Übersicht wieder lädt, kannst du sie erneut senden.'):tr('Eine Erledigung wurde nicht gespeichert. Sobald die Übersicht wieder lädt, kannst du sie erneut senden.'),true,'unsent');return;}
    // Refusals are final: the write is dropped and the visible message names no task, so nothing private stays if Today clears.
    held.delete(write.id);
    // An ended session reloads nothing: the row reads open again, and the sign-in link shows in its notice.
    if(status===401&&!write.unclear)repaint(write);else release(write);
    if(status===401){error.hidden=false;$('today-login').hidden=false;}
    // A refused resend of a completion that was once unclear proves nothing about the first send: it may be saved.
    if(write.unclear)announce(status===401?tr('Eine Erledigung ist nicht bestätigt und vielleicht schon gespeichert. Melde dich erneut an und prüfe dann die Aufgabe.'):tr('Eine Erledigung ist nicht bestätigt und vielleicht schon gespeichert. Öffne die Aufgabe, um den aktuellen Stand zu sehen.'),true,'refused');
    else announce(status===409?tr('Eine Aufgabe wurde inzwischen geändert und ist nicht als erledigt gespeichert. Öffne sie, um den aktuellen Stand zu sehen.'):status===401?tr('Nicht gespeichert. Melde dich erneut an und erledige die Aufgabe dann noch einmal.'):tr('Nicht gespeichert.')+(typeof data?.error==='string'&&data.error?' '+data.error.slice(0,300):''),true,'refused');
    if(visible&&status!==401)load({quiet:true});
  }
  function flush(){for(const write of held.values())if(write.state==='waiting')send(write);}
  document.addEventListener('click',event=>{const link=event.target instanceof Element?event.target.closest('a[href]'):null;
    if(link&&!link.getAttribute('href').startsWith('#')&&!link.target&&!link.hasAttribute('download')&&!event.ctrlKey&&!event.metaKey&&!event.shiftKey&&!event.altKey)flush();},true);
  // Logout revokes the session before pagehide fires, so a submit waits briefly for held writes first.
  document.addEventListener('submit',event=>{
    const form=event.target,open=[...held.values()].filter(write=>write.state==='waiting'||write.state==='sending');
    if(!open.length||!(form instanceof HTMLFormElement)||form.method!=='post'||resubmitted.has(form))return;
    // The form's own handlers (logout clears device data, then submits) run on the re-dispatched submit only.
    event.preventDefault();event.stopImmediatePropagation();const submitter=event.submitter;flush();
    // After the flush every open write is sending; wait for those sends, at most four seconds.
    Promise.race([Promise.all(open.map(write=>write.settled)),new Promise(done=>setTimeout(done,4000))]).then(()=>{resubmitted.add(form);try{form.requestSubmit(submitter&&submitter.form===form?submitter:undefined);}finally{resubmitted.delete(form);}});
  },true);
  function paragraph(text,className){const p=document.createElement('p');p.textContent=text;p.className=className;return p;}
  function resetChrome(){
    root.querySelector('.today-meal-cover')?.remove();
    $('today-meter').hidden=true;$('today-percent').textContent='';$('today-fraction').textContent='';
    $('today-completed-list').replaceChildren();$('today-completed').hidden=true;$('today-completed-summary').textContent=tr('Heute erledigt');
    const shop=$('today-shop-link');if(shop){shop.href='/m/shopping/lists';tileLabel(shop,tr('Einkaufslisten'));}
  }
  // A held completion owns its row until it settles (saved, refused, undone, signed out, or its task gone): whatever its
  // state, a read that fails spares the tasks section, and a refresh while one is held stays quiet.
  const holding=()=>held.size>0;
  function clearSections(message,keepTasks=false){
    status.classList.remove('sr-only');resetChrome();
    // Announcements name tasks and go with the sections; a visible refusal or unsent notice names none and stays.
    if(taskStatus.classList.contains('sr-only'))taskStatus.textContent='';
    for(const name of Object.keys(descriptions)){if(keepTasks&&name==='tasks')continue;const target=$('today-'+name);target.replaceChildren(paragraph(message,'today-empty'));target.setAttribute('aria-busy','false');}}
  // An unsent completion (failed or unclear) is dropped only once its task is among today's completed tasks. A task
  // missing from the open list may still be open: beyond a cut list ("more"), or for example once the claim that put it
  // on Today ran out. So every held completion of such a task keeps a row of its own below the shown tasks (returned
  // here), also while its resend is on its way: an unsent one offers "Erneut senden" or "Erneut versuchen", which
  // settles it. Each unsent completion then has a row, and the generic unsent notice can go.
  function dropSettled(model,completed){
    const open=new Set(model.items.map(item=>item.id)),done=new Set(sectionModel(completed,6).items.map(item=>item.id));
    // A waiting completion whose task left a complete list is cancelled before it can send a completion the user can
    // no longer undo.
    const gone=id=>!open.has(id)&&(!model.more||done.has(id));
    let cancelled=false;
    for(const [id,write] of held){
      if((write.state==='failed'||write.state==='unclear')&&done.has(id))held.delete(id);
      else if(write.state==='waiting'&&gone(id)){cancel(write);cancelled=true;}}
    if(taskStatus.dataset.kind==='unsent')announce('',false);
    if(cancelled)announce(tr('Eine Aufgabe wurde inzwischen geändert und ist nicht als erledigt gespeichert. Öffne sie, um den aktuellen Stand zu sehen.'),true,'refused');
    return [...held.values()].filter(write=>!open.has(write.id)&&!done.has(write.id));
  }
  function taskItem(li,a,text,item,generation){
    // Every task row keeps the task's identity, also when it offers no direct completion, so focus can stay on it.
    li.dataset.taskId=item.id;
    const action=taskAction(item,generation,canWrite);
    if(action!=='complete'&&!held.has(item.id)){const verb=document.createElement('span');verb.className='today-task-verb';verb.textContent=action==='work'?tr('Abarbeiten'):tr('Ansehen');a.append(text,verb);li.append(a);return;}
    li.dataset.task=item.id;li.classList.add('today-task-direct');rows.set(li,{item,generation});
    const chevron=globalThis.HouseholdIcon?globalThis.HouseholdIcon('chevron-right'):document.createElement('span');chevron.classList.add('today-task-chevron');a.append(text,chevron);li.append(a);paintTask(li,item,generation);
  }
  function renderSection(name,value,completed){
    const settings=descriptions[name],model=sectionModel(value,settings.limit),target=$('today-'+name),keep=name==='tasks'&&model.state==='error'&&holding();
    if(keep)target.querySelector('.today-partial')?.remove();else target.replaceChildren();target.setAttribute('aria-busy','false');
    if(model.state==='error'){const message=paragraph(tr('Dieser Bereich konnte nicht geladen werden. Aktualisiere die Übersicht, um es erneut zu versuchen.'),'today-empty');message.classList.add('today-partial');target.append(message);return false;}
    if(name==='tasks')for(const item of model.items){const write=held.get(item.id);if(write)write.latest={item,generation:model.generation};}
    const beyond=name==='tasks'?dropSettled(model,completed):[];
    if(model.state==='disabled'){target.append(paragraph(settings.disabled(),'today-empty'));return true;}
    if(!model.items.length&&!beyond.length){target.append(paragraph(name==='shopping'&&!value.title?tr('Noch keine Einkaufsliste angelegt.'):settings.empty(),'today-empty'));return true;}
    const list=document.createElement('ul');list.className='today-list';
    const entries=[...model.items.map(item=>[item,model.generation]),...beyond.map(write=>[write.latest.item,write.latest.generation])];
    for(const [item,generation] of entries){const li=document.createElement('li'),a=document.createElement('a'),text=document.createElement('span'),title=document.createElement('span');a.href=item.url;text.className='today-item-text';title.className='today-item-title';title.textContent=item.title;text.append(title);
      if(name==='notifications'&&!item.read){const dot=document.createElement('span');dot.className='today-unread';dot.setAttribute('aria-hidden','true');a.append(dot);const unread=document.createElement('span');unread.className='sr-only';unread.textContent=tr('Ungelesen')+' · ';title.prepend(unread);}
      if(item.image&&name==='meals'&&item===model.items[0]){
        const photo=document.createElement('img');photo.className='today-meal-cover';photo.alt='';photo.src=item.image;
        photo.addEventListener('error',()=>photo.remove(),{once:true});target.parentElement.prepend(photo);
      }
      if(item.minor!==null)item.meta=HouseholdFinanceValues.money(item.minor,'EUR',2);
      if(item.meta){const meta=document.createElement('span');meta.className='today-item-meta';if(item.overdue)meta.classList.add('is-overdue');meta.textContent=item.meta;text.append(meta);}
      if(name==='tasks'){taskItem(li,a,text,item,generation);list.append(li);continue;}
      a.append(text,globalThis.HouseholdIcon?globalThis.HouseholdIcon('chevron-right'):document.createElement('span'));li.append(a);list.append(li);}
    target.append(list);if(model.more&&name!=='shopping')target.append(paragraph(tr('Weitere Einträge findest du im jeweiligen Bereich.'),'today-more'));return true;
  }
  function renderProgress(data){
    const open=sectionModel(data.tasks,6),done=sectionModel(data.completed,6),meter=taskProgress(open,done);
    if(meter){
      $('today-meter').hidden=false;$('today-percent').textContent=meter.percent+'%';
      $('today-ring').setAttribute('stroke-dasharray',meter.percent+' '+(100-meter.percent));
      $('today-fraction').textContent=tr('%d von %d Aufgaben erledigt',meter.done,meter.total);
    }
    const complete=$('today-completed');
    if(done.items.length){
      const list=document.createElement('ul');list.classList.add('today-list','completed-tasks');
      for(const item of done.items){const li=document.createElement('li'),link=document.createElement('a');link.href=item.url;link.textContent=item.title;link.setAttribute('aria-label',item.title+' · '+tr('Erledigt'));li.append(link);list.append(li);}
      $('today-completed-list').replaceChildren(list);$('today-completed-summary').textContent=completedLabel(done);complete.hidden=false;
    }
    const shop=$('today-shop-link');
    if(shop&&data.shopping?.state==='ready'&&data.shopping.title&&data.shopping.url){shop.href=safeURL(data.shopping.url);tileLabel(shop,data.shopping.title);}
    return done.state!=='error';
  }
  // A quiet load settles a saved completion: sections stay until fresh data replaces
  // them, and the general status keeps quiet unless a part is missing.
  async function load(options){
    // A held completion keeps its row and control through a refresh, so that load is quiet too.
    const quiet=options?.quiet===true||holding();let denied=false;
    if(active)active.abort();const controller=new AbortController();active=controller;const request=++sequence;
    refresh.disabled=true;error.hidden=true;$('today-login').hidden=true;
    if(!quiet){clearSections(tr('Wird geladen …'));for(const name of Object.keys(descriptions))$('today-'+name).setAttribute('aria-busy','true');status.textContent=tr('Deine Übersicht wird geladen …');
      $('today-date').textContent=tr('Der Haushaltstag wird geladen …');}
    const timer=setTimeout(()=>controller.abort(),12000);
    try{const response=await fetch('/api/v1/core/today',{credentials:'same-origin',cache:'no-store',headers:{Accept:'application/json'},signal:controller.signal});
      if(request!==sequence)return;
      if(!response.ok||response.redirected){denied=response.status===401||response.status===403||response.redirected;$('today-login').hidden=!denied;throw new Error('request');}
      const data=await response.json();if(request!==sequence)return;
      // Another account signed in on this device since the page loaded: none of the previous account's completions is shown
      // or sent (a reload hides Today, which would send waiting ones), and the page reloads for the current account.
      if(data.user!==document.body.dataset.user||data.household!==document.body.dataset.household){for(const write of [...held.values()]){clearTimeout(write.timer);write.resolve?.();}held.clear();clearSections(tr('Ein anderes Konto ist angemeldet. Die Seite wird neu geladen.'));location.reload();return;}
      const label=dayLabel(data.day,document.documentElement.lang||'de');const device=(()=>{try{return Intl.DateTimeFormat().resolvedOptions().timeZone||'';}catch{return '';}})();
      $('today-date').textContent=dateLine(label,String(data.timezone||''),device)||tr('Der Haushaltstag ist gerade nicht verfügbar.');
      // A quiet load replaces rows under the user's focus: keep it on the same row and control, or the same link.
      const focused=document.activeElement,focusTask=quiet&&focused instanceof Element?focused.closest('#today-tasks li[data-task-id]')?.dataset.taskId||'':'',
        focusControl=Boolean(focusTask&&focused.closest('.today-task-control')),focusHref=quiet&&!focusTask&&focused instanceof HTMLAnchorElement&&root.contains(focused)?focused.getAttribute('href'):null;
      if(quiet)resetChrome();
      let complete=Boolean(label);for(const name of Object.keys(descriptions))if(!renderSection(name,data[name],data.completed))complete=false;
      if(!renderProgress(data))complete=false;
      status.classList.toggle('sr-only',complete);
      const loaded=complete?tr('Aktueller Stand geladen.'):tr('Ein Teil der Übersicht ist nicht verfügbar. Die übrigen Bereiche sind aktuell.');
      if(!quiet||status.textContent!==loaded)status.textContent=loaded;
      if(focusTask){const li=taskRow(focusTask)||$('today-tasks').querySelector('li[data-task-id="'+focusTask+'"]');
        // The saved row has left the open list: focus moves to a link there, never to another chore's action.
        (li?(focusControl&&li.querySelector('.today-task-control button'))||li.querySelector('a'):$('today-tasks').querySelector('a')||root.querySelector('.today-tasks .tile-link'))?.focus();}
      else if(focusHref!==null&&!root.contains(document.activeElement))[...root.querySelectorAll('a[href]')].find(link=>link.getAttribute('href')===focusHref)?.focus();
    }catch{if(request!==sequence)return;if(denied)cancelWaiting();clearSections(tr('Keine aktuellen Daten geladen.'),!denied&&holding());$('today-date').textContent=tr('Der Haushaltstag ist gerade nicht verfügbar.');error.hidden=false;status.textContent=tr('Die Übersicht konnte nicht aktualisiert werden.');}
    finally{clearTimeout(timer);if(request===sequence){refresh.disabled=false;active=null;}}
  }
  function pause(){flush();sequence++;if(active)active.abort();active=null;refresh.disabled=false;clearSections(tr('Die Übersicht wird beim Zurückkehren neu geladen.'));status.textContent='';$('today-date').textContent='';error.hidden=true;}
  refresh.addEventListener('click',load);
  window.addEventListener('pagehide',pause);
  window.addEventListener('pageshow',event=>{if(event.persisted)load();});
  document.addEventListener('visibilitychange',()=>{if(document.visibilityState==='hidden')pause();else load();});
  load();
})();
