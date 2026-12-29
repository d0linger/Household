const _householdText_shopping_js = (source, ...args) => { const i18n = globalThis.HouseholdI18n; if (i18n) return i18n.t(source, ...args); let index = 0; return args.length ? source.replace(/%%|%[sdv]/g, token => token === '%%' ? '%' : String(args[index++] ?? '')) : source; };
(() => {
  'use strict';
  const board = document.querySelector('[data-shopping-list]');
  if (!board) return;
  const $ = selector => board.querySelector(selector);
  const listID = board.dataset.shoppingList, generation = Number(board.dataset.generation);
  const canWrite = board.dataset.canWrite === 'true';
  const container = $('#shopping-items'), message = $('#shopping-message'), conflict = $('#shopping-conflict');
  const form = $('#shopping-quick-add'), mode = $('#shopping-mode'), filter = $('#shopping-filter');
  const more = $('#shopping-more'), refresh = $('#shopping-refresh');
  const previous = document.createElement('button'); previous.type = 'button'; previous.textContent = _householdText_shopping_js("Vorherige Artikel"); previous.hidden = true; more.before(previous);
  let records = [], page = null, cursor = '', nextCursor = '', history = [], busy = false, loading = false;
  // One write per item (F-N04): item id -> {key, checked, version, name, state}. A write stays here
  // until the server confirmed it or refused it; an unresolved one is resent with the same key.
  const writes = new Map();
  const saving = () => [...writes.values()].some(write => write.state === 'saving');
  // A confirmed write re-renders its row, so the second tap of a double tap would land on "Wieder öffnen" or
  // "Rückgängig" in the same place. As with Today's undo, a toggle of that item within 400 ms is ignored.
  const settledAt = new Map();
  // A list load in flight is dropped before a write starts or lands, so it cannot repaint older state.
  const stopLoad = () => {controller?.abort();++revision;loading=false;refresh.disabled=false;more.disabled=false;previous.disabled=false;};
  if(window.matchMedia('(max-width:760px)').matches)$('#shopping-filter-panel').open=false;
  let poll, delay = 15000, queryTimer, revision = 0, controller, previousSignature = '', completedOpen = true, resetRequested = false, reconcileOwed = false;
  // A row checked off here stays in its place for 10 s with its own "Rückgängig" (F-N25), so rows never
  // jump away under the finger. The write itself is sent at once; undo is the audited reverse check action.
  const recent = new Map();
  const pin = id => {clearTimeout(recent.get(id));recent.set(id,setTimeout(()=>{recent.delete(id);if(page)render();},10000));};
  const unpin = id => {clearTimeout(recent.get(id));recent.delete(id);};
  const node = (tag, text, className) => {const el = document.createElement(tag); if(text !== undefined) el.textContent = text; if(className) el.className = className; return el;};
  const unit = code => code === 'piece' ? _householdText_shopping_js("Stück") : code || '';
  // English shows money as "€1,234.56" like every other English amount; German output is unchanged.
  const money = raw => {if(globalThis.HouseholdI18n?.language()==='en'&&/^-?\d{1,80}$/.test(String(raw||'0')))return HouseholdI18n.moneyExact(String(raw||'0'));const cents=BigInt(raw||'0');return new Intl.NumberFormat((globalThis.HouseholdI18n?.locale() || 'de-AT')).format(cents/100n)+(globalThis.HouseholdI18n?.language() === 'en' ? '.' : ',')+String(cents%100n).padStart(2,'0')+' €';};
  const variant = product => product?[product.name,product.brand,quantity(product.quantity)+' '+unit(product.unit)].filter(Boolean).join(' · '):'';
  const quantity = raw => String(raw ?? '').replace(/(\.\d*?)0+$/, '$1').replace(/\.$/, '').replace('.', globalThis.HouseholdI18n?.language() === 'en' ? '.' : ',');
  const announce = text => {message.textContent = text;};
  const actionURL = row => '/api/v1/m/shopping/items/' + row.id + '/actions/check';
  function focusPosition() {
    const active=document.activeElement;
    if(active?.dataset.shoppingCheck)return {id:active.dataset.shoppingCheck,kind:'check'};
    if(active?.dataset.shoppingLink)return {id:active.dataset.shoppingLink,kind:'link'};
    if(active?.dataset.shoppingRetry)return {id:active.dataset.shoppingRetry,kind:'retry'};
    if(active?.dataset.shoppingUndo)return {id:active.dataset.shoppingUndo,kind:'undo'};
    if(active?.hasAttribute('data-shopping-summary'))return {kind:'summary'};
    return null;
  }
  function restorePosition(position) {
    if(!position)return;
    const selector=position.kind==='link'?'[data-shopping-link]':position.kind==='retry'?'[data-shopping-retry]':position.kind==='undo'?'[data-shopping-undo]':'[data-shopping-check]';
    const element=position.kind==='summary'?container.querySelector('[data-shopping-summary]'):[...container.querySelectorAll(selector)].find(el=>(el.dataset.shoppingLink||el.dataset.shoppingRetry||el.dataset.shoppingUndo||el.dataset.shoppingCheck)===position.id)
      // A settled retry or an expired undo gives focus back to the item's own check button.
      ||(position.kind==='retry'||position.kind==='undo'?container.querySelector('[data-shopping-check="'+CSS.escape(position.id)+'"]'):null);
    if(element&&!element.closest('details:not([open])')&&!element.disabled){element.focus();return;}
    const successor=[...container.querySelectorAll('[data-shopping-check]')].find(el=>!el.disabled&&!el.closest('details:not([open])'));
    (successor||container.querySelector('[data-shopping-summary]')||refresh).focus();
  }
  // No answer within 20 s, a lost connection or a gateway error leaves a write unclear (HouseholdPending.outcome);
  // the error then carries the shared label, never the browser's own text ("signal is aborted without reason").
  const unclearError = status => {const error = new Error(_householdText_shopping_js("Nicht bestätigt. Vielleicht schon gespeichert."));error.status = status;return error;};
  async function mutate(url, data, version, key) {
    // A write without an answer within 20 s is unclear (status 0), like a lost connection.
    const abort = new AbortController(), timer = setTimeout(() => abort.abort(), 20000);
    try {
      const response = await fetch(url, {method:'POST',headers:{'Content-Type':'application/json',Accept:'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content,'Idempotency-Key':key},body:JSON.stringify({data,version,generation}),signal:abort.signal}).catch(() => {throw unclearError(0);});
      const result = await response.json().catch(() => null);
      if(globalThis.HouseholdPending?.outcome({status:response.status})==='unclear')throw unclearError(response.status);
      if(!response.ok){const error = new Error(result?.error || _householdText_shopping_js("Änderung konnte nicht gespeichert werden."));error.status=response.status;throw error;}
      if(!result||typeof result!=='object'){const error = new Error(_householdText_shopping_js("Serverantwort konnte nicht gelesen werden."));error.status=0;throw error;}
      return result;
    } finally {clearTimeout(timer);}
  }
  function render() {
    if (!page) return;
    const position = focusPosition();
    container.replaceChildren();
    board.classList.toggle('shopping-mode', mode.checked);
    document.getElementById('shopping-list-title').textContent=page.list.name;
    const ordered = records;
    // Rows checked off here (pinned) or with an own write in flight or unresolved keep their place.
    const inPlace = row => !row.checked_at || recent.has(row.id) || writes.has(row.id);
    const open = ordered.filter(inPlace), done = ordered.filter(row => !inPlace(row));
    function groups(rows, target) {
      let current = null, section;
      for (const row of rows) {
        const group = row.group_name || _householdText_shopping_js("Ohne Gruppe");
        if (group !== current) {current = group; section=node('section',undefined,'shopping-group'); section.append(node('h3',group)); target.append(section);}
        const article=node('article',undefined,'record-row');article.dataset.shoppingItem=row.id;
        const check=node('button','', 'check-button'+(row.checked_at?' checked':''));if(globalThis.HouseholdIcon)check.append(globalThis.HouseholdIcon('check'));
        check.type='button';check.dataset.shoppingCheck=row.id;check.setAttribute('aria-label',(row.checked_at?_householdText_shopping_js("Wieder öffnen: "):_householdText_shopping_js("Erledigen: "))+row.name);check.setAttribute('aria-pressed',String(Boolean(row.checked_at)));
        check.disabled=!canWrite||Boolean(page.list.archived_at)||Boolean(page.list.is_template)||row.availability==='unavailable'&&!row.checked_at;
        check.addEventListener('click',()=>void toggle(row,!row.checked_at));
        const write=writes.get(row.id);
        if(write?.state==='saving'){article.classList.add('is-pending');globalThis.HouseholdPending?.busy(check,true);}
        const text=node('div',undefined,'record-main'+(row.checked_at?' completed':''));
        const link=node('a',row.name);link.href='/m/shopping/items/'+row.id;link.dataset.shoppingLink=row.id;text.append(link);
        if(row.quantity)text.append(node('small',quantity(row.quantity)+' '+unit(row.unit_code)));
        if(row.note)text.append(node('small',row.note));
        if(row.product)text.append(node('small',variant(row.product)));
        if(row.availability==='unavailable')text.append(node('small',_householdText_shopping_js("Nicht verfügbar · Details öffnen, um Verfügbarkeit oder Ersatz zu ändern."),'shopping-availability'));
        if(row.replacement)text.append(node('small',_householdText_shopping_js("Ersatz: ")+variant(row.replacement),'shopping-availability'));
        if(row.assignee_name)text.append(node('small',_householdText_shopping_js("Zuständig: ")+row.assignee_name+(row.assignee_inactive?_householdText_shopping_js(" (nicht mehr aktiv)"):'')));
        article.append(check);
        if(row.image_id){const picture=node('img');picture.src='/attachments/'+encodeURIComponent(row.image_id)+'/preview';picture.alt=_householdText_shopping_js("Produktbild: ")+(row.replacement?.name||row.product?.name||row.name);picture.width=48;picture.height=48;picture.loading='lazy';picture.addEventListener('error',()=>picture.remove(),{once:true});article.append(picture);}
        article.append(text);
        if(write&&globalThis.HouseholdPending){
          text.append(node('p',HouseholdPending.label(write.state),'row-status'+(write.state==='saving'?'':' error')));
          if(write.state!=='saving'){const retry=node('button',HouseholdPending.retryLabel(write.state),'row-retry');retry.type='button';if(globalThis.HouseholdIcon)retry.prepend(globalThis.HouseholdIcon('refresh'));retry.dataset.shoppingRetry=row.id;retry.setAttribute('aria-label',HouseholdPending.retryLabel(write.state)+': '+row.name);retry.addEventListener('click',()=>void toggle(row,write.checked,{retry:true}));article.append(retry);}
        }else if(row.checked_at&&recent.has(row.id)){
          article.classList.add('is-recent');
          const reverse=node('button',_householdText_shopping_js("Rückgängig"),'row-undo');reverse.type='button';if(globalThis.HouseholdIcon)reverse.prepend(globalThis.HouseholdIcon('undo'));
          reverse.dataset.shoppingUndo=row.id;reverse.setAttribute('aria-label',_householdText_shopping_js("%s: Abhaken rückgängig machen",row.name));
          reverse.disabled=check.disabled;reverse.addEventListener('click',()=>void toggle(row,false));article.append(reverse);
        }
        section.append(article);
      }
    }
    groups(open,container);
    updateMergeChoices(ordered.filter(row=>!row.checked_at));
    if(done.length){const completed=node('details',undefined,'shopping-completed');completed.open=completedOpen;const summary=node('summary',done.length+_householdText_shopping_js(" erledigt auf dieser Seite"));summary.setAttribute('data-shopping-summary','');completed.append(summary);completed.addEventListener('toggle',()=>{if(completed.isConnected)completedOpen=completed.open;});groups(done,completed);container.append(completed);}
    if(!ordered.length)container.append(node('p',filter.value.trim()?_householdText_shopping_js("Keine passenden Artikel. Suche ändern oder leeren."):_householdText_shopping_js("Noch keine Artikel. Füge deinen ersten Artikel hinzu."),'muted'));
    $('#shopping-percent').textContent=page.total?Math.round(page.completed*100/page.total)+'%':'';
    $('#shopping-progress').textContent=page.completed+_householdText_shopping_js(" von ")+page.total+_householdText_shopping_js(" Artikeln erledigt");
    $('#shopping-progress-bar').max=Math.max(1,page.total);$('#shopping-progress-bar').value=page.completed;
    $('#shopping-page-note').textContent=records.length+_householdText_shopping_js(" Artikel auf dieser Seite. Die Suche durchsucht die ganze Liste; der Fortschritt zählt auch ausgeblendete Artikel.");
    more.hidden=!nextCursor;previous.hidden=!history.length;
    const context=page.context;
    $('#shopping-context-title').textContent=(context.store_name||_householdText_shopping_js("Geschäft"))+_householdText_shopping_js(" · Schätzung");
    $('#shopping-store').textContent=context.store_name?_householdText_shopping_js("Geschäft: ")+context.store_name+_householdText_shopping_js(" · Artikel nach Gangreihenfolge."):_householdText_shopping_js("Noch kein Geschäft gewählt. Artikel nach Gruppe sortiert.");
    $('#shopping-estimate').textContent=_householdText_shopping_js("Schätzung: ")+money(context.estimate_minor)+' · '+context.unknown+_householdText_shopping_js(" Positionen ohne passenden Preis oder Menge · ")+context.unavailable+_householdText_shopping_js(" nicht verfügbar.")+(context.oldest_price?_householdText_shopping_js(" Preisbeobachtungen: ")+context.oldest_price+_householdText_shopping_js(" bis ")+context.newest_price+'.':'')+_householdText_shopping_js(" Gilt für offene und erledigte verfügbare Positionen; tatsächlicher Kassenpreis kann abweichen.");
    $('#shopping-shopper').textContent=context.shopper_name?context.shopper_name+_householdText_shopping_js(" kauft ein bis ")+new Date(context.shopper_until).toLocaleTimeString((globalThis.HouseholdI18n?.locale() || 'de-AT'),{hour:'2-digit',minute:'2-digit',timeZoneName:'short'})+'.':_householdText_shopping_js("Aktuell ist niemand als einkaufend gemeldet.");
    $('#shopping-shopper').hidden=!context.shopper_name;
    if($('#shopping-claim')){$('#shopping-claim').disabled=Boolean(context.shopper_name)&&!context.shopper_self;$('#shopping-claim').replaceChildren(...(globalThis.HouseholdIcon?[globalThis.HouseholdIcon('shopping-cart')]:[]),context.shopper_self?_householdText_shopping_js("Verlängern"):_householdText_shopping_js("Ich kaufe jetzt ein"));$('#shopping-claim').setAttribute('aria-label',context.shopper_self?_householdText_shopping_js("Einkaufsstatus um 30 Minuten verlängern"):_householdText_shopping_js("Ich kaufe jetzt ein · 30 Minuten"));$('#shopping-release').hidden=!context.shopper_name||!context.shopper_self&&board.dataset.isAdmin!=='true';}
    restorePosition(position);
  }
  function updateMergeChoices(rows) {
    if(!$('#shopping-merge'))return;
    for(const selector of ['#shopping-merge-keep','#shopping-merge-remove']){
      const select=$(selector),chosen=select.value;select.replaceChildren(new Option(_householdText_shopping_js("Artikel auswählen"),''));
      for(const row of rows)select.add(new Option(row.name+' · '+quantity(row.quantity)+' '+unit(row.unit_code)+(row.product?' · '+variant(row.product):_householdText_shopping_js(" · Freier Artikel")),row.id));
      select.value=chosen;
      if(chosen&&!select.value)$('#shopping-merge-comparison').hidden=true;
    }
  }
  if($('#shopping-merge')){
    const keep=$('#shopping-merge-keep'),remove=$('#shopping-merge-remove'),comparison=$('#shopping-merge-comparison'),status=$('#shopping-merge-status'),review=$('#shopping-merge-review');
    let selectionRevision=0;
    for(const select of [keep,remove])select.addEventListener('change',()=>{++selectionRevision;comparison.hidden=true;status.textContent='';});
    review.addEventListener('click',async()=>{
      if(busy)return;
      if(!keep.value||!remove.value||keep.value===remove.value){status.textContent=_householdText_shopping_js("Zwei unterschiedliche offene Artikel auswählen.");keep.focus();return;}
      const snapshot=++selectionRevision,selectedKeep=keep.value,selectedRemove=remove.value;
      review.disabled=true;status.textContent=_householdText_shopping_js("Aktuelle Positionen werden verglichen …");comparison.hidden=true;
      try{
        const response=await fetch('/api/v1/shopping/items/'+selectedKeep+'/merge-preview?other='+selectedRemove,{headers:{Accept:'application/json'}}),result=await response.json().catch(()=>null);
        if(!response.ok||!result)throw Error(result?.error||_householdText_shopping_js("Vergleich konnte nicht geladen werden."));
        if(snapshot!==selectionRevision||keep.value!==selectedKeep||remove.value!==selectedRemove)return;
        const a=result.keep,b=result.other;comparison.replaceChildren(node('h3',_householdText_shopping_js("Vor dem Zusammenführen prüfen")),node('p',_householdText_shopping_js("Je Feld: Position behalten → Position dazugeben.")));
        const fields=[['name',_householdText_shopping_js("Artikel"),v=>v],['quantity',_householdText_shopping_js("Menge"),v=>quantity(v)],['unit_code',_householdText_shopping_js("Einheit"),v=>unit(v)],['product',_householdText_shopping_js("Produktvariante"),variant],['replacement',_householdText_shopping_js("Ersatz"),variant],['availability',_householdText_shopping_js("Verfügbarkeit"),v=>({available:_householdText_shopping_js("Verfügbar"),unavailable:_householdText_shopping_js("Nicht verfügbar"),substituted:_householdText_shopping_js("Ersatz gewählt")})[v]],['assignee_name',_householdText_shopping_js("Zuständig"),v=>v],['group_name',_householdText_shopping_js("Gruppe"),v=>v],['note',_householdText_shopping_js("Notiz"),v=>v]];
        for(const [field,label,format]of fields)comparison.append(node('p',label+': '+(format(a[field])||_householdText_shopping_js("Keine Angabe"))+' → '+(format(b[field])||_householdText_shopping_js("Keine Angabe"))));
        comparison.append(node('p',result.compatible?_householdText_shopping_js("Ergebnis: ")+quantity(result.quantity)+' '+unit(a.unit_code)+_householdText_shopping_js(" in „")+a.name+_householdText_shopping_js("“. Die zweite Position wird entfernt; Änderungen bleiben im Protokoll nachvollziehbar."):result.reason));
        const cancel=node('button',_householdText_shopping_js("Auswahl ändern"));cancel.type='button';cancel.addEventListener('click',()=>{++selectionRevision;comparison.hidden=true;keep.focus();});comparison.append(cancel);
        if(result.compatible){const confirm=node('button',_householdText_shopping_js("Geprüft zusammenführen"),'primary');confirm.type='button';comparison.append(confirm);const key=crypto.randomUUID();
          confirm.addEventListener('click',async()=>{
            if(busy)return;if(saving()){status.textContent=_householdText_shopping_js("Zuerst laufende Änderungen abwarten.");return;}busy=true;confirm.disabled=true;review.disabled=true;keep.disabled=true;remove.disabled=true;cancel.disabled=true;
            controller?.abort();++revision;loading=false;
            try{await mutate('/api/v1/m/shopping/items/'+a.id+'/actions/merge',{other_id:b.id,other_version:b.version},a.version,key);comparison.hidden=true;busy=false;await load(true);status.textContent=_householdText_shopping_js("Artikel zusammengeführt.");}
            catch(error){status.textContent=error.message+_householdText_shopping_js(" Ergebnis prüfen: Liste aktualisieren und Positionen erneut vergleichen.");comparison.hidden=true;}
            finally{busy=false;confirm.disabled=false;review.disabled=false;keep.disabled=false;remove.disabled=false;cancel.disabled=false;if(document.activeElement===confirm||document.activeElement===document.body)review.focus();schedule();}
          });
        }else{comparison.append(node('p',_householdText_shopping_js("Unterschiede in den Artikeldetails prüfen, anschließend erneut vergleichen.")));for(const row of [a,b]){const link=node('a',_householdText_shopping_js("Details: ")+row.name);link.href='/m/shopping/items/'+row.id;comparison.append(link,node('br'));}}
        comparison.hidden=false;status.textContent='';comparison.focus();
      }catch(error){status.textContent=error.message;}finally{review.disabled=false;}
    });
  }
  function schedule() {clearTimeout(poll);poll=setTimeout(async()=>{if(!document.hidden&&navigator.onLine&&!busy&&!loading&&!saving())await load(false,true);schedule();},delay);}
  // settle: the quiet reload after an own write; it repaints without announcing over its result.
  async function load(reset=false,quiet=false,settle=false) {
    if(reset){cursor='';history=[];resetRequested=true;}
    if(busy)return;
    resetRequested=false;
    controller?.abort();controller=new AbortController();const current=++revision;loading=true;
    refresh.disabled=true;more.disabled=true;previous.disabled=true;
    if(!quiet)announce(_householdText_shopping_js("Liste wird aktualisiert …"));
    try{
      const params=new URLSearchParams({cursor,q:filter.value.trim()});
      const response=await fetch('/api/v1/shopping/lists/'+listID+'/items?'+params,{headers:{Accept:'application/json'},signal:controller.signal});
      // A newer load aborts this one, also while its body streams: that read rejects with an AbortError, which stays
      // silent below instead of turning into a false load error.
      const result=await response.json().catch(error=>{if(error?.name==='AbortError')throw error;return null;});if(!response.ok||!result)throw new Error(result?.error||_householdText_shopping_js("Liste konnte nicht geladen werden."));
      if(result.generation!==generation)throw new Error(_householdText_shopping_js("Der Modulstand hat sich geändert. Seite neu öffnen."));
      if(current!==revision)return;
      page=result;records=result.records;nextCursor=result.next_cursor;
      // An unresolved write whose intended state is now current (newer version) needs no resend. Its row is repainted
      // even when the list itself is unchanged, and a status still calling it unconfirmed is replaced by the outcome.
      // Focus inside a conflict panel that a confirming reload closes returns to that item's check button.
      const dropped=[];let panelFocus=null;
      for(const [id,write] of writes){const current=records.find(item=>item.id===id);if(write.state!=='saving'&&current&&current.version>write.version&&Boolean(current.checked_at)===write.checked){writes.delete(id);dropped.push(write);if(write.checked)pin(id);if(conflictOwner===id){if(conflict.contains(document.activeElement))panelFocus=id;closeConflict();}}}
      // Cursor signatures contain an expiry; compare business data only.
      const stable=JSON.stringify([records,result.total,result.completed,result.list,result.context]);
      if(stable!==previousSignature){previousSignature=stable;render();if(quiet&&!settle)announce(_householdText_shopping_js("Änderungen im Haushalt wurden übernommen."));}
      else if(dropped.length)render();
      if(panelFocus&&(document.activeElement===document.body||conflict.contains(document.activeElement)))restorePosition({id:panelFocus,kind:'check'});
      else {more.hidden=!nextCursor;previous.hidden=!history.length;}
      const stale=dropped.find(write=>message.textContent===write.name+': '+globalThis.HouseholdPending?.label(write.state));
      if(stale)announce(stale.checked?_householdText_shopping_js("Artikel erledigt."):_householdText_shopping_js("Artikel wieder geöffnet."));
      if(!quiet)announce(_householdText_shopping_js("Liste ist aktuell."));
      delay=15000;
    }catch(error){if(error.name!=='AbortError'){announce(error.message+_householdText_shopping_js(" Deine Eingaben bleiben erhalten."));delay=Math.min(delay*2,120000);}}
    finally{if(current===revision){loading=false;refresh.disabled=false;more.disabled=false;previous.disabled=false;}}
  }
  // The conflict panel belongs to one item at a time: writes for other items neither close it nor add to it,
  // and a newer conflict supersedes the comparison an older one is still loading.
  let conflictOwner=null,conflictRequest=0;
  function closeConflict(){conflict.hidden=true;conflictOwner=null;conflictRequest++;}
  // A refused write (409) compares "Dein Stand" with "Aktueller Stand" from the item's current version.
  // unclear: the conflict answers the retry of a write whose first send went unanswered. The server checks the module
  // generation before it looks up the key, so the refusal does not prove that the first send changed nothing.
  async function showConflict(row, checked, unclear=false) {
    const request=++conflictRequest;conflictOwner=row.id;
    conflict.replaceChildren();conflict.hidden=false;
    const title=node('h3',_householdText_shopping_js("%s wurde inzwischen geändert",row.name));conflict.append(title);
    const keep=node('button',_householdText_shopping_js("Aktuellen Stand behalten"));keep.type='button';keep.addEventListener('click',async()=>{if(['saving','unclear'].includes(writes.get(row.id)?.state))return;const retain=document.activeElement===keep;closeConflict();
      // Keeping the current state discards this item's definitely failed change, so the row no longer offers its retry.
      if(writes.get(row.id)?.state==='failed'){writes.delete(row.id);render();}
      await load();if(retain&&(document.activeElement===keep||document.activeElement===document.body))restorePosition({id:row.id,kind:'check'});});
    try{
      const response=await fetch('/api/v1/shopping/items/'+row.id,{headers:{Accept:'application/json'}});
      if(request!==conflictRequest)return;
      if(!response.ok)throw new Error(_householdText_shopping_js("Artikel ist nicht mehr verfügbar. Liste aktualisieren."));
      const current=await response.json().catch(()=>null);if(request!==conflictRequest)return;if(!current)throw new Error(_householdText_shopping_js("Serverantwort konnte nicht gelesen werden."));
      title.textContent=_householdText_shopping_js("%s wurde inzwischen geändert",current.name||row.name);
      conflict.append(node('p',unclear?_householdText_shopping_js("Jemand hat den Artikel geändert. Ob deine erste Übermittlung gespeichert wurde, ist unklar: Prüfe den aktuellen Stand."):checked?_householdText_shopping_js("Jemand hat den Artikel geändert, während du ihn abhaken wolltest. Nichts wurde abgehakt."):_householdText_shopping_js("Jemand hat den Artikel geändert, während du ihn wieder öffnen wolltest. Nichts wurde geändert.")));
      const state=value=>value?_householdText_shopping_js("erledigt"):_householdText_shopping_js("offen");
      const amount=item=>item.quantity?quantity(item.quantity)+' '+unit(item.unit_code):'';
      const availability=value=>({available:_householdText_shopping_js("Verfügbar"),unavailable:_householdText_shopping_js("Nicht verfügbar"),substituted:_householdText_shopping_js("Ersatz gewählt")})[value]||_householdText_shopping_js("Verfügbar");
      // Your side is the item as you saw it plus the state you chose; only changed fields are listed besides the state.
      const fields=[[_householdText_shopping_js("Status"),state(checked),state(current.checked_at),true],[_householdText_shopping_js("Artikel"),row.name,current.name],[_householdText_shopping_js("Menge"),amount(row),amount(current)],[_householdText_shopping_js("Notiz"),row.note,current.note],[_householdText_shopping_js("Gruppe"),row.group_name,current.group_name],[_householdText_shopping_js("Produkt"),variant(row.product),variant(current.product)],[_householdText_shopping_js("Ersatz"),variant(row.replacement),variant(current.replacement)],[_householdText_shopping_js("Zuständig"),row.assignee_name||_householdText_shopping_js("Nicht zugewiesen"),current.assignee_name||_householdText_shopping_js("Nicht zugewiesen")],[_householdText_shopping_js("Verfügbarkeit"),availability(row.availability),availability(current.availability)]];
      const table=node('table',undefined,'shopping-compare'),caption=node('caption',_householdText_shopping_js("Vergleich deines Stands mit dem aktuellen Stand"),'sr-only'),head=node('thead'),headRow=node('tr'),body=node('tbody');
      for(const [text,scope] of [[_householdText_shopping_js("Feld"),true],[_householdText_shopping_js("Dein Stand")],[_householdText_shopping_js("Aktueller Stand")]]){const cell=node('th');cell.scope='col';if(scope)cell.append(node('span',text,'sr-only'));else cell.textContent=text;headRow.append(cell);}
      head.append(headRow);
      for(const [label,mine,theirs,always] of fields){
        const before=String(mine||'')||_householdText_shopping_js("Keine Angabe"),after=String(theirs||'')||_householdText_shopping_js("Keine Angabe");
        if(!always&&before===after)continue;
        const tr=node('tr'),th=node('th',label);th.scope='row';tr.append(th,node('td',before),node('td',after,before===after?undefined:'changed'));body.append(tr);
      }
      table.append(caption,head,body);conflict.append(table);
      if(['name','quantity','unit_code','note','group_name','availability','product_id','replacement_product_id','assignee_id'].some(field=>String(current[field]??'')!==String(row[field]??''))){conflict.append(node('p',_householdText_shopping_js("Auch Artikeldetails wurden geändert. Prüfe den aktuellen Eintrag vor der Bestätigung.")));const link=node('a',_householdText_shopping_js("Aktuelle Details öffnen"));link.href='/m/shopping/items/'+row.id;conflict.append(link);}
      const actions=node('div',undefined,'actions');
      const apply=node('button',checked?_householdText_shopping_js("Geprüft als erledigt markieren"):_householdText_shopping_js("Geprüft wieder öffnen"),'primary');apply.type='button';const unavailable=checked&&current.availability==='unavailable';apply.disabled=unavailable;
      // While the reviewed write saves, neither choice is offered: keeping the current state would contradict a write
      // that may still land. A definite failure offers both again; an unclear one offers only the retry (same key).
      apply.addEventListener('click',async()=>{keep.disabled=apply.disabled=true;await toggle(current,checked,{panel:true});if(!apply.isConnected)return;apply.disabled=unavailable;keep.disabled=writes.get(row.id)?.state==='unclear';});actions.append(keep,apply);conflict.append(actions);
    }catch(error){if(request!==conflictRequest)return;conflict.append(node('p',error.message),keep);}
    conflict.focus();
  }
  // Each item saves on its own (F-N04): other items stay usable while one write is pending.
  // The quiet reconciliation after writes (progress, estimate, order) runs only when no write is saving and quick-add
  // does not hold the list; otherwise it stays owed, and whoever settles last runs it.
  function reconcile(){if(busy||saving()){reconcileOwed=true;return;}reconcileOwed=false;void load(false,true,true);}
  // panel: started from the comparison, whose own button is disabled before focus is read (a browser may move focus then).
  async function toggle(row,checked,{retry=false,panel=false}={}) {
    const held=writes.get(row.id);
    if(held?.state==='saving')return;
    if(performance.now()-(settledAt.get(row.id)??-Infinity)<400)return;
    // A quick add, merge or status change is in flight: say so instead of dropping the tap.
    if(busy){announce(_householdText_shopping_js("Zuerst laufende Änderungen abwarten."));return;}
    if(!navigator.onLine){announce(_householdText_shopping_js("Offline nicht möglich. Abhaken braucht eine Verbindung."));return;}
    // An unresolved write goes out again unchanged, with the same key, never as a second change. It keeps the row as
    // sent, so a later conflict compares the state the user saw, not a row a reload brought since.
    // The reviewed apply (panel) acts on the version the comparison shows: a rolled-back write of an older version has
    // nothing to protect and would only meet the same conflict, so it is replaced; an unclear one is still sent again.
    const reuse=held&&(retry||held.checked===checked)&&!(panel&&held.state==='failed');
    const write=reuse?held:{key:crypto.randomUUID(),checked,version:row.version,name:row.name,row:{...row}};
    write.state='saving';writes.set(row.id,write);
    const startedFocus=document.activeElement,fromPanel=panel||conflict.contains(startedFocus)||message.contains(startedFocus);
    stopLoad();
    render();
    try{
      const result=await mutate(actionURL(row),{checked:write.checked},write.version,write.key);
      writes.delete(row.id);stopLoad();
      // The answer changes only a loaded row that is not newer than it: a reload may already show a later version,
      // and for a row outside the loaded records the reconciliation below brings the count.
      const index=records.findIndex(item=>item.id===row.id),current=index>=0?records[index]:null,newer=Boolean(current)&&Number(current.version)>Number(result.version);
      if(current&&!newer){
        const updated={...current,checked_at:result.checked_at??null,checked_by:result.checked_by??null,version:result.version};records[index]=updated;
        if(page&&Boolean(current.checked_at)!==Boolean(updated.checked_at))page.completed+=updated.checked_at?1:-1;
      }
      // The undo window follows the row that stays on screen: a newer version that is still checked keeps it.
      const shown=newer?current:result;
      if(write.checked&&Boolean(shown.checked_at))pin(row.id);else unpin(row.id);
      if(conflictOwner===row.id)closeConflict();render();settledAt.set(row.id,performance.now());
      // A change started from the conflict panel or an undo returns focus to its item, unless focus moved on.
      if(fromPanel&&(document.activeElement===startedFocus||document.activeElement===document.body))restorePosition({id:row.id,kind:'check'});
      // A newer household state stays on screen, so the answer for the older version does not claim its own result.
      announce(newer?_householdText_shopping_js("Änderungen im Haushalt wurden übernommen."):write.checked?_householdText_shopping_js("Artikel erledigt."):_householdText_shopping_js("Artikel wieder geöffnet."));
      // One quiet reconciliation once the last write has settled (progress, estimate, order). With another write still
      // saving, it is owed and runs when that one settles, also if it fails.
      reconcile();
    }catch(error){
      // A write that was once unclear stays unclear through a failed resend: it may already be saved.
      const outcome=globalThis.HouseholdPending?.outcome(error);if(outcome==='unclear')write.unclear=true;
      if(outcome){const shown=write.unclear?'unclear':outcome;write.state=shown;render();announce(write.name+': '+HouseholdPending.label(shown));}
      else{writes.delete(row.id);render();if(error.status===409)await showConflict(write.row||row,write.checked,Boolean(write.unclear));else announce(error.message+_householdText_shopping_js(" Änderung wurde nicht bestätigt."));}
    }
    finally{if(resetRequested&&!saving()&&!busy){reconcileOwed=false;void load();}else if(reconcileOwed)reconcile();schedule();}
  }
  if(form){
    const input=form.elements.name,preview=$('#shopping-parse'),addButton=$('#shopping-add'),applyButton=$('#shopping-apply-parse'),textButton=$('#shopping-plain-text');let suggestion=null,pending=null;
    // A recognised amount is only a preview: "Erkannt hinzufügen" or "Als Text" decides, Enter never does.
    const recognise=()=>{suggestion=globalThis.HouseholdShoppingInput.parseShoppingInput(input.value);preview.hidden=!suggestion;addButton.hidden=Boolean(suggestion);if(suggestion)preview.querySelector('p').textContent=_householdText_shopping_js("Erkannt: ")+suggestion.name+' · '+quantity(suggestion.quantity)+' '+unit(suggestion.unit_code);};
    const askChoice=()=>{announce(_householdText_shopping_js("Erkennung prüfen: Erkannt hinzufügen oder als Text."));applyButton.focus();};
    const formState=()=>{const data=Object.fromEntries(new FormData(form));delete data.csrf;return data;};
    $('#shopping-use-favorite').addEventListener('click',async()=>{
      if(busy)return;
      const selected=$('#shopping-favorite'),productSelect=form.elements.product_id,button=$('#shopping-use-favorite');
      if(!selected.value||selected.dataset.referenceState!=='ready'||productSelect.dataset.referenceState!=='ready'){announce(_householdText_shopping_js("Favorit auswählen und die Produktauswahl vollständig laden."));selected.focus();return;}
      const before=JSON.stringify(Object.fromEntries(new FormData(form))),id=selected.value;button.disabled=true;
      try{
        const response=await fetch('/api/v1/m/shopping/products/'+id,{headers:{Accept:'application/json'}});
        if(!response.ok)throw Error(_householdText_shopping_js("Favorit ist nicht mehr verfügbar. Auswahl aktualisieren."));
        const product=await response.json().catch(()=>null);if(!product)throw Error(_householdText_shopping_js("Serverantwort konnte nicht gelesen werden."));
        if(JSON.stringify(Object.fromEntries(new FormData(form)))!==before||selected.value!==id){announce(_householdText_shopping_js("Dein Entwurf wurde inzwischen geändert. Favorit bei Bedarf erneut übernehmen."));return;}
        if(![...productSelect.options].some(option=>option.value===id)){const option=node('option',selected.selectedOptions[0].textContent);option.value=id;productSelect.append(option);}
        productSelect.value=id;input.value=product.name;form.elements.quantity.value='1';form.elements.unit_code.value='piece';recognise();$('#shopping-details').open=true;
        announce(_householdText_shopping_js("Favorit als Entwurf mit einer Packung übernommen. Menge und Details vor dem Hinzufügen prüfen."));input.focus();
      }catch(error){announce(error.message);}finally{button.disabled=false;}
    });
    input.addEventListener('input',recognise);
    input.addEventListener('keydown',event=>{if(event.key==='Enter'&&!event.isComposing&&suggestion){event.preventDefault();askChoice();}});
    applyButton.addEventListener('click',()=>void add('recognised'));
    textButton.addEventListener('click',()=>void add('text'));
    form.addEventListener('submit',event=>{event.preventDefault();if(suggestion){askChoice();return;}void add('text');});
    async function add(choice){
      if(busy||!form.reportValidity())return;
      // The form's own message, never a reference select's error box (those sit in the closed panels above it).
      const errorBox=form.querySelector('.form-error:not(.reference-error)');errorBox.hidden=true;
      if([...form.querySelectorAll('[data-reference]')].some(select=>select.value&&select.dataset.referenceState!=='ready')){errorBox.textContent=_householdText_shopping_js("Gewählte Produktvariante oder Zuständigkeit wird noch geprüft. Auswahl zuerst laden oder erneut versuchen.");errorBox.hidden=false;errorBox.focus();return;}
      const before=JSON.stringify(formState()),data=formState();
      // "Erkannt hinzufügen" sends the recognised name and amount; the form keeps what was typed until the server confirms.
      if(choice==='recognised'&&suggestion)Object.assign(data,{name:suggestion.name,quantity:suggestion.quantity,unit_code:suggestion.unit_code});
      const signature=JSON.stringify(data);
      // After an unclear add the item may already exist: the same input goes out again with its key (the server
      // saves it once); a changed input would be one more item and is asked for first.
      if(pending?.unclear&&pending.signature!==signature){
        const further=await window.HouseholdConfirm({title:_householdText_shopping_js("Weiteren Artikel hinzufügen?"),body:_householdText_shopping_js("„%s“ wurde vielleicht schon hinzugefügt. Die geänderte Eingabe kommt dann als weiterer Artikel dazu.",pending.name),confirm:_householdText_shopping_js("Weiteren Artikel hinzufügen"),danger:false});
        if(!further||busy)return;
      }
      if(!pending||pending.signature!==signature)pending={signature,key:crypto.randomUUID(),name:data.name};
      const buttons=[addButton,applyButton,textButton];let unclear=false;
      busy=true;controller?.abort();++revision;loading=false;for(const button of buttons)button.disabled=true;
      try{
        await mutate(form.action,data,0,pending.key);pending=null;
        const unchanged=JSON.stringify(formState())===before;
        if(unchanged){form.reset();recognise();$('#shopping-details').open=false;}
        busy=false;if(!saving())reconcileOwed=false;await load(true);announce(unchanged?_householdText_shopping_js("Artikel hinzugefügt."):_householdText_shopping_js("Artikel hinzugefügt. Deine inzwischen geänderte Eingabe bleibt erhalten."));
        if(unchanged&&$('#shopping-entry').open)input.focus();
      }
      catch(error){
        // An add that was once unclear stays unclear through a failed resend of the same request.
        const outcome=globalThis.HouseholdPending?.outcome(error);unclear=outcome==='unclear'||Boolean(pending?.unclear)&&outcome==='failed';if(unclear)pending.unclear=true;
        errorBox.textContent=unclear?_householdText_shopping_js("Nicht bestätigt: Der Artikel wurde vielleicht schon hinzugefügt. Deine Eingaben bleiben erhalten; unverändert erneut hinzufügen legt ihn nicht doppelt an."):error.message+_householdText_shopping_js(" Deine Eingaben bleiben erhalten.");
        errorBox.hidden=false;errorBox.focus();
      }
      // An unclear add reloads quietly, so an item that did arrive shows up in the list.
      finally{busy=false;for(const button of buttons)button.disabled=false;refresh.disabled=false;more.disabled=false;previous.disabled=false;render();if(resetRequested){reconcileOwed=false;void load();}else if(unclear){reconcileOwed=false;void load(false,true,true);}else if(reconcileOwed)reconcile();schedule();}
    }
  }
  mode.addEventListener('change',()=>{completedOpen=!mode.checked;if(mode.checked){if($('#shopping-entry'))$('#shopping-entry').open=false;$('#shopping-filter-panel').open=false;}render();});
  async function activity(active){if(busy||!page)return;if(saving()){announce(_householdText_shopping_js("Zuerst laufende Änderungen abwarten."));return;}busy=true;controller?.abort();++revision;loading=false;try{await mutate('/api/v1/m/shopping/lists/'+listID+'/actions/activity',{active},page.list.version,crypto.randomUUID());busy=false;await load();$('#shopping-claim').focus();}catch(error){announce(error.message+_householdText_shopping_js(" Liste aktualisieren und den Status erneut prüfen."));}finally{busy=false;refresh.disabled=false;more.disabled=false;previous.disabled=false;if(resetRequested)void load();schedule();}}
  $('#shopping-claim')?.addEventListener('click',()=>void activity(true));$('#shopping-release')?.addEventListener('click',()=>void activity(false));
  // List actions menu: Escape and a press outside close it; "Offline speichern" opens the consent block, it never saves on its own.
  const menu=$('#shopping-menu');
  if(menu){
    const close=(refocus)=>{if(!menu.open)return;menu.open=false;if(refocus)menu.querySelector('summary').focus();};
    menu.addEventListener('keydown',event=>{if(event.key==='Escape'){event.preventDefault();close(true);}});
    document.addEventListener('pointerdown',event=>{if(!menu.contains(event.target))close(false);});
    menu.addEventListener('focusout',event=>{if(event.relatedTarget&&!menu.contains(event.relatedTarget))close(false);});
    $('#shopping-offline-open').addEventListener('click',()=>{
      const block=board.querySelector('[data-shopping-save-list]');close(false);if(!block)return;
      block.open=true;block.scrollIntoView({block:'center'});
      (block.querySelector('[data-offline-consent]')||block.querySelector('summary')).focus({preventScroll:true});
    });
  }
  // Phone: the entry is a dock above the module bar (DESIGN.md "Shopping list"). Its measured height keeps the
  // last rows and focused items clear of it.
  const entry=$('#shopping-entry'),phone=matchMedia('(max-width:760px)');
  if(entry&&typeof ResizeObserver==='function'){
    const root=document.documentElement,bar=document.querySelector('.mobile-nav');
    const measure=()=>{if(!phone.matches){root.style.removeProperty('--shopping-dock-height');root.style.removeProperty('--shopping-dock-bottom');return;}root.style.setProperty('--shopping-dock-height',Math.ceil(entry.getBoundingClientRect().height)+'px');root.style.setProperty('--shopping-dock-bottom',Math.ceil(bar?bar.getBoundingClientRect().height:0)+'px');};
    const observer=new ResizeObserver(measure);observer.observe(entry);if(bar)observer.observe(bar);phone.addEventListener('change',measure);measure();
  }
  filter.addEventListener('input',()=>{clearTimeout(queryTimer);queryTimer=setTimeout(()=>void load(true),300);});
  refresh.addEventListener('click',()=>void load(true));
  more.addEventListener('click',()=>{if(!nextCursor||loading||busy||saving())return;history.push(cursor);cursor=nextCursor;void load();});
  previous.addEventListener('click',()=>{if(loading||busy||saving())return;cursor=history.pop()||'';void load();});
  document.addEventListener('visibilitychange',()=>{if(!document.hidden){void load(false,true);schedule();}});
  addEventListener('online',()=>{void load(false,true);schedule();});
  addEventListener('pagehide',()=>{clearTimeout(poll);controller?.abort();});
  void load();schedule();
})();
