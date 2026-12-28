'use strict';
const _householdText_expense_editor_js = (source, ...args) => { const i18n = globalThis.HouseholdI18n; if (i18n) return i18n.t(source, ...args); let index = 0; return args.length ? source.replace(/%%|%[sdv]/g, token => token === '%%' ? '%' : String(args[index++] ?? '')) : source; };

(() => {
  const root = document.getElementById('expense-editor');
  if (!root) return;
  const $ = id => document.getElementById(id), values = HouseholdExpenseValues;
  const form = $('expense-form'), fields = $('expense-fields'), picker = $('expense-category-dialog');
  const controls = {description:$('expense-description'), occurred_on:$('expense-date'), kind:$('expense-kind'), amount_eur:$('expense-amount'), payee:$('expense-payee'), paid_by_membership_id:$('expense-payer')};
  const state = {bundle:null, lines:[], removed:[], editable:false, busy:false, dirty:false, pending:null, review:null, fresh:null, categoryKey:null, returnFocus:null};
  const uuid = value => typeof value === 'string' && /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(value);
  const node = (tag, text, className) => {const result=document.createElement(tag); if(text!==undefined)result.textContent=text; if(className)result.className=className; return result;};
  // English shows money as "€1,234.56" like every other English amount; German output is unchanged.
  // A civil booking date such as "2026-12-22" reads "22.12.2026" or "22 Dec 2026".
  const day = value=>/^\d{4}-\d{2}-\d{2}$/.test(String(value))&&globalThis.HouseholdI18n?HouseholdI18n.date(value+'T00:00:00Z',{dateStyle:'medium',timeZone:'UTC'}):String(value??'');
  const money = minor => minor === null || minor === undefined ? _householdText_expense_editor_js("Noch offen") : globalThis.HouseholdI18n?.language()==='en'&&/^-?\d{1,80}$/.test(String(minor)) ? HouseholdI18n.moneyExact(String(minor)) : (values.minorText(String(minor)) ?? _householdText_expense_editor_js("Nicht darstellbar")) + ' €';
  const canEdit = () => state.editable && !state.busy && !state.pending && !state.review;
  function button(label, action) {const result=node('button',label);result.type='button';result.addEventListener('click',action);return result;}
  function status(text,quiet=false) {$('expense-status').textContent=text;$('expense-status').hidden=false;$('expense-status').classList.toggle('sr-only',quiet);}
  function clearError() {$('expense-error').hidden=true;$('expense-error-fields').replaceChildren();root.querySelectorAll('[aria-invalid="true"]').forEach(input=>input.removeAttribute('aria-invalid'));}
  function errorTarget(path) {
    const header={'header.description':'description','header.occurred_on':'occurred_on','header.kind':'kind','header.amount':'amount_eur','header.payee':'payee','header.paid_by':'paid_by_membership_id'};
    if(header[path])return controls[header[path]];
    const match=path.match(/^lines\.(\d+)\.(amount|note|category)$/);
    return match ? $(`expense-line-${state.lines[Number(match[1])]?.key}-${match[2]}`) : null;
  }
  function showError(message, problems={}) {
    clearError();$('expense-error-text').textContent=message;
    for(const [path,text] of Object.entries(problems)) {
      const item=node('li'), target=errorTarget(path);
      if(target){target.setAttribute('aria-invalid','true');const link=node('a',text);link.href='#'+target.id;link.addEventListener('click',event=>{event.preventDefault();target.focus();});item.append(link);}else item.textContent=text;
      $('expense-error-fields').append(item);
    }
    $('expense-error').hidden=false;$('expense-error').focus();
  }
  async function request(url, options={}) {
    let response;
    try {response=await fetch(url,{cache:'no-store',credentials:'same-origin',...options,headers:{Accept:'application/json',...options.headers}});}
    catch {const error=new Error(_householdText_expense_editor_js("Keine sichere Verbindung zum Haushalt. Bitte Verbindung prüfen."));error.status=0;throw error;}
    let result;
    try {result=await response.json();} catch {const error=new Error(_householdText_expense_editor_js("Serverantwort konnte nicht sicher gelesen werden."));error.status=response.ok?0:response.status;throw error;}
    if(!response.ok){const error=new Error(result.error||_householdText_expense_editor_js("Vorgang fehlgeschlagen."));error.status=response.status;error.fields=result.fields||{};throw error;}
    return result;
  }
  async function actor(writing=false) {
    const current=await request('/api/v1/core/bootstrap');
    if(current.user?.id!==document.body.dataset.user || current.user?.household_id!==document.body.dataset.household) {
      const error=new Error(_householdText_expense_editor_js("Das angemeldete Konto hat gewechselt. Seite nach Prüfung deiner offenen Eingaben neu öffnen."));error.status=403;throw error;
    }
    if(writing&&!['admin','editor'].includes(current.user.role)){const error=new Error(_householdText_expense_editor_js("Du hast derzeit nur Lesezugriff. Deine Eingaben bleiben erhalten."));error.status=403;throw error;}
    if(typeof current.csrf!=='string')throw new Error(_householdText_expense_editor_js("Anmeldung konnte nicht vollständig geprüft werden."));
    return current.csrf;
  }
  async function readBundle(entry) {
    await actor();
    const bundle=await request('/api/v1/expenses/editor'+(entry?'?entry='+encodeURIComponent(entry):''));
    if(!bundle?.header || !Array.isArray(bundle.lines) || !Array.isArray(bundle.baseline) || bundle.lines.length>100 || entry&&bundle.header.id!==entry)throw new Error(_householdText_expense_editor_js("Vollständige Buchung konnte nicht gelesen werden."));
    if(!values.safeVersions(bundle)){bundle.editable=false;bundle.lock_reason=_householdText_expense_editor_js("Gespeicherte Versionswerte liegen außerhalb der sicheren Browsergrenzen. Einzelverwaltung oder Export verwenden.");}
    return bundle;
  }
  function inactiveSelections() {
    return state.lines.some(line=>line.archived||line.missing) || Boolean(controls.paid_by_membership_id.value && controls.paid_by_membership_id.value===state.bundle?.header.paid_by_membership_id && !state.bundle.header.payer_active);
  }
  function totals() {return values.totals(controls.amount_eur.value,state.lines.map(line=>line.amount_eur),controls.kind.value);}
  function availability() {
    fields.disabled=!canEdit();
    $('expense-add-line').disabled=state.lines.length>=100;
    $('expense-review').disabled=!totals().canPost||inactiveSelections();
    $('expense-post-confirm').disabled=state.busy||Boolean(state.pending);
    $('expense-post-cancel').disabled=state.busy||Boolean(state.pending);
    $('expense-retry').disabled=state.busy;
    root.setAttribute('aria-busy',String(state.busy));
  }
  function updateTotals() {
    const current=totals();
    $('expense-total-value').textContent=money(current.total);$('expense-sum-value').textContent=money(current.sum);$('expense-rest-value').textContent=money(current.rest);
    $('expense-rest-status').textContent=!current.validHeader?_householdText_expense_editor_js("Positiven Ausgabenbetrag oder negativen Erstattungsbetrag eintragen."):!current.validLines?_householdText_expense_editor_js("Alle Teilbeträge als exakte, von null verschiedene Beträge prüfen."):inactiveSelections()?_householdText_expense_editor_js("Inaktive Zahlende oder archivierte Kategorien vor dem Buchen ausdrücklich ersetzen."):current.canPost?_householdText_expense_editor_js("Vollständig aufgeteilt. Du kannst die Buchung jetzt prüfen."):_householdText_expense_editor_js("Der Entwurf darf diese Restdifferenz behalten. Verbindliches Buchen benötigt mindestens eine Zeile und exakt 0,00 € Rest.");
    availability();
  }
  function title() {
    const text=!state.editable?_householdText_expense_editor_js("Buchung und Aufteilung"):controls.kind.value==='refund'?_householdText_expense_editor_js("Erstattung aufteilen"):state.bundle?.header.id?_householdText_expense_editor_js("Ausgabe aufteilen"):_householdText_expense_editor_js("Neue Ausgabe aufteilen");
    root.querySelector('h1').textContent=text;document.title=text+_householdText_expense_editor_js(" · Household");
  }
  function dirty() {state.dirty=true;$('expense-saved-state').textContent=_householdText_expense_editor_js("Ungespeicherte Eingaben");title();updateTotals();}
  function lineInput(line, name, label) {
    const wrapper=node('label',label), input=node('input');input.type='text';input.id=`expense-line-${line.key}-${name==='amount_eur'?'amount':name}`;
    input.value=line[name]||'';input.maxLength=name==='note'?300:32;input.autocomplete='off';
    if(name==='amount_eur'){input.inputMode='decimal';input.required=true;}
    input.addEventListener('input',()=>{line[name]=input.value;if(name==='amount_eur'&&line.derived){line.derived=false;$(`expense-line-${line.key}-follow`)?.remove();input.removeAttribute('aria-describedby');}dirty();});wrapper.append(input);return wrapper;
  }
  function chooseCategory(key, trigger) {
    if(!canEdit())return;state.categoryKey=key;state.returnFocus=trigger;picker.showModal();$('expense-category-choice').focus();
  }
  function renderLines(focusID) {
    const list=$('expense-lines');list.replaceChildren();if(state.lines.length!==1)for(const line of state.lines)line.derived=false;
    state.lines.forEach((line,index)=>{
      const row=node('fieldset',undefined,'expense-line');row.dataset.lineKey=line.key;
      const legend=node('legend',_householdText_expense_editor_js("Kategoriezeile %s", index+1),'sr-only');row.append(legend);
      const heading=node('div',undefined,'expense-line-heading'), title=node('h3',`${index+1}. ${line.label}${line.archived?_householdText_expense_editor_js(" · archiviert"):''}${line.missing?_householdText_expense_editor_js(" · nicht verfügbar"):''}`);
      title.id=`expense-line-${line.key}-title`;heading.append(title);
      const category=button(_householdText_expense_editor_js("Kategorie ändern"),()=>chooseCategory(line.key,category));category.id=`expense-line-${line.key}-category`;category.setAttribute('aria-label',_householdText_expense_editor_js("%s · Zeile %s", category.textContent, index+1));heading.append(category);row.append(heading);
      const grid=node('div',undefined,'form-grid');grid.append(lineInput(line,'amount_eur',_householdText_expense_editor_js("Teilbetrag in EUR")),lineInput(line,'note',_householdText_expense_editor_js("Bezeichnung / Notiz")));row.append(grid);
      if(line.derived){const follow=node('p',_householdText_expense_editor_js("Folgt dem Gesamtbetrag, bis du den Teilbetrag änderst oder eine weitere Zeile ergänzt."),'fine');follow.id=`expense-line-${line.key}-follow`;row.append(follow);grid.querySelector('input').setAttribute('aria-describedby',follow.id);}
      const actions=node('div',undefined,'actions');
      const rest=button(_householdText_expense_editor_js("Rest hier zuordnen"),()=>{
        if(!canEdit())return;
        const other=values.totals(controls.amount_eur.value,state.lines.filter(item=>item!==line).map(item=>item.amount_eur),controls.kind.value);
        if(!other.validHeader||!other.validLines||other.rest===0n||values.euroMinor(values.minorText(String(other.rest)))===null){showError(_householdText_expense_editor_js("Den Gesamtbetrag und die übrigen Teilbeträge prüfen. Der verbleibende Teil muss von null verschieden sein und in eine Zeile passen."));return;}
        line.amount_eur=values.minorText(String(other.rest));$(`expense-line-${line.key}-amount`).value=line.amount_eur;dirty();$(`expense-line-${line.key}-amount`).focus();
      });
      const move=direction=>{if(!canEdit())return;const next=index+direction;if(next<0||next>=state.lines.length)return;[state.lines[index],state.lines[next]]=[state.lines[next],state.lines[index]];dirty();renderLines(`expense-line-${line.key}-amount`);};
      const up=button(_householdText_expense_editor_js("Nach oben"),()=>move(-1)), down=button(_householdText_expense_editor_js("Nach unten"),()=>move(1));up.disabled=index===0;down.disabled=index===state.lines.length-1;
      const remove=button(_householdText_expense_editor_js("Entfernen"),()=>{if(!canEdit())return;state.lines.splice(index,1);state.removed.push({...line,index});dirty();renderLines(state.lines[index]?`expense-line-${state.lines[index].key}-amount`:'expense-add-line');});
      for(const action of [rest,up,down,remove])action.setAttribute('aria-label',_householdText_expense_editor_js("%s · Zeile %s", action.textContent, index+1));
      actions.append(rest,up,down,remove);row.append(actions);list.append(row);
    });
    $('expense-lines-empty').hidden=state.lines.length!==0;$('expense-removed').hidden=state.removed.length===0;$('expense-removed-lines').replaceChildren();
    state.removed.forEach((line,index)=>{
      const item=node('li',`${line.label} · ${line.amount_eur||_householdText_expense_editor_js("Teilbetrag offen")}`), undo=button(_householdText_expense_editor_js("Entfernung zurücknehmen"),()=>{
        if(!canEdit()||state.lines.length>=100)return;state.removed.splice(index,1);
        // A line that followed the total comes back following its current value; with other lines it keeps its own amount.
        if(line.derived&&state.lines.length===0){const minor=values.euroMinor(controls.amount_eur.value);line.amount_eur=minor!==null&&minor!==0n?values.minorText(String(minor)):'';}else line.derived=false;
        state.lines.splice(Math.min(line.index,state.lines.length),0,line);dirty();renderLines(`expense-line-${line.key}-amount`);
      });undo.disabled=state.lines.length>=100;item.append(undo);$('expense-removed-lines').append(item);
    });
    updateTotals();if(focusID)$(focusID)?.focus();
  }
  function facts(bundle, container) {
    container.replaceChildren();const h=bundle.header, details=node('dl',undefined,'expense-facts');
    const rows=[[_householdText_expense_editor_js("Beschreibung"),h.description||_householdText_expense_editor_js("Noch offen")],[_householdText_expense_editor_js("Datum"),day(h.occurred_on)],[_householdText_expense_editor_js("Art"),h.kind==='refund'?_householdText_expense_editor_js("Erstattung"):h.kind==='reversal'?_householdText_expense_editor_js("Storno"):_householdText_expense_editor_js("Ausgabe")],[_householdText_expense_editor_js("Gesamtbetrag"),h.amount_minor?money(h.amount_minor):_householdText_expense_editor_js("Noch offen")],[_householdText_expense_editor_js("Empfänger / Geschäft"),h.payee||_householdText_expense_editor_js("Nicht angegeben")],[_householdText_expense_editor_js("Bezahlt von"),h.payer_label?(h.payer_label+(h.payer_active?'':_householdText_expense_editor_js(" · inaktiv"))):_householdText_expense_editor_js("Nicht bekannt / offen")]];
    for(const [label,text] of rows)details.append(node('dt',label),node('dd',text));container.append(details);
    const lines=node('ul',undefined,'expense-review-lines');
    for(const line of bundle.lines)lines.append(node('li',`${line.category_label}${line.category_archived?_householdText_expense_editor_js(" · archiviert"):''} · ${money(line.amount_minor)}${line.note?'\n'+line.note:''}`));
    container.append(node('h3',_householdText_expense_editor_js("Aufteilung")),lines);if(!bundle.lines.length)container.append(node('p',_householdText_expense_editor_js("Noch keine Kategoriezeilen.")));
  }
  function applyBundle(bundle) {
    state.bundle=bundle;state.editable=Boolean(bundle.editable);state.removed=[];state.fresh=null;state.review=null;state.dirty=false;
    const h=bundle.header;
    state.lines=bundle.lines.map(line=>({key:line.id,id:line.id,version:line.version,category_id:line.category_id,label:line.category_label,archived:line.category_archived,missing:line.category_missing,amount_eur:values.minorText(line.amount_minor)||'',note:line.note}));
    for(const name of ['description','occurred_on','kind','payee'])controls[name].value=h[name]||'';
    controls.amount_eur.value=h.amount_minor?values.minorText(h.amount_minor)||'':'';
    const payer=controls.paid_by_membership_id;
    if(h.paid_by_membership_id&&!Array.from(payer.options).some(option=>option.value===h.paid_by_membership_id)){
      const option=node('option',h.payer_label||_householdText_expense_editor_js("Gespeicherte Mitgliedschaft"));option.value=h.paid_by_membership_id;payer.append(option);
    }
    payer.value=h.paid_by_membership_id||'';
    const selected=payer.selectedOptions[0];if(h.paid_by_membership_id&&selected)selected.textContent=(h.payer_label||_householdText_expense_editor_js("Gespeicherte Mitgliedschaft"))+(h.payer_active?'':_householdText_expense_editor_js(" · inaktiv"));
    $('expense-form').hidden=!state.editable;$('expense-readonly').hidden=state.editable;
    if(!state.editable){$('expense-readonly-reason').textContent=bundle.lock_reason||_householdText_expense_editor_js("Diese Buchung ist schreibgeschützt.");facts(bundle,$('expense-readonly-content'));}
    $('expense-saved-state').textContent=!h.id?_householdText_expense_editor_js("Neuer, noch ungespeicherter Entwurf"):h.state==='posted'?_householdText_expense_editor_js("Gebucht · unveränderlich"):_householdText_expense_editor_js("Gespeicherter Entwurf");
    $('expense-detail-link').hidden=!h.id;if(h.id)$('expense-detail-link').href='/m/expenses/entries/'+h.id;
    root.dataset.entry=h.id||'';$('expense-conflict').hidden=true;$('expense-post-review').hidden=true;
    if(h.id){const url=new URL(location.href);url.searchParams.set('entry',h.id);history.replaceState(null,'',url);}
    title();renderLines();
  }
  function input(action) {
    if(!state.bundle)throw new Error(_householdText_expense_editor_js("Aktuellen Buchungsstand zuerst laden."));
    if(controls.paid_by_membership_id.value&&controls.paid_by_membership_id.dataset.referenceState!=='ready')throw new Error(_householdText_expense_editor_js("Die Auswahl der Zahlenden zuerst vollständig laden oder erneut versuchen."));
    const h=state.bundle.header;
    return {entry_id:h.id,generation:state.bundle.generation,version:h.version,action,
      header:Object.fromEntries(Object.entries(controls).map(([name,control])=>[name,control.value])),
      lines:state.lines.map(line=>({key:line.key,id:line.id||'',version:line.version||0,category_id:line.category_id,amount_eur:line.amount_eur,note:line.note})),
      baseline:state.bundle.baseline.map(line=>({...line})),removed:state.removed.filter(line=>line.id).map(line=>({id:line.id,version:line.version}))};
  }
  async function showConflict() {
    if(!state.bundle.header.id)return;
    try {
      state.fresh=await readBundle(state.bundle.header.id);
      const box=$('expense-conflict-content');facts(state.fresh,box);
      $('expense-conflict').hidden=false;$('expense-conflict').focus();
    }catch(error){showError(_householdText_expense_editor_js("Deine Eingaben bleiben erhalten. Der aktuelle Stand konnte nicht zum Vergleich geladen werden: ")+error.message);}
  }
  function pendingNotice(text) {$('expense-pending-text').textContent=text;$('expense-pending').hidden=false;$('expense-pending').focus();availability();}
  async function resolveAccepted() {
    const accepted=state.pending.receipt;
    try {
      const bundle=await readBundle(accepted.entry_id);
      state.pending=null;applyBundle(bundle);$('expense-pending').hidden=true;clearError();
      status((accepted.action==='post'?_householdText_expense_editor_js("Buchung bestätigt."):_householdText_expense_editor_js("Entwurf gespeichert."))+_householdText_expense_editor_js(" Der aktuelle vollständige Stand ist geladen."));
      $('expense-status').tabIndex=-1;$('expense-status').focus();
    }catch(error){
      // The server confirmed the write; only the reload is outstanding.
      status(accepted.action==='post'?_householdText_expense_editor_js("Buchung bestätigt."):_householdText_expense_editor_js("Entwurf gespeichert."));
      pendingNotice(_householdText_expense_editor_js("Speichern ist bestätigt. Die aktuelle Buchung konnte noch nicht geladen werden. Deine Eingaben bleiben gesperrt, bis der aktuelle Stand geprüft ist. ")+error.message);
    }
  }
  async function sendPending(trigger=null) {
    if(!state.pending||state.busy)return;
    state.busy=true;availability();
    // A write says so at once (F-N04) and marks its control busy; an accepted write only reloads.
    if(globalThis.HouseholdPending){HouseholdPending.busy(trigger,true);if(!state.pending.receipt)status(HouseholdPending.label('saving'));}
    try {
      if(state.pending.receipt){await resolveAccepted();return;}
      const csrf=await actor(true);
      const receipt=await request('/api/v1/expenses/editor',{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf,'Idempotency-Key':state.pending.key},body:state.pending.body});
      if(!uuid(receipt?.entry_id)||!uuid(receipt?.id)||!['save','post'].includes(receipt.action))throw new Error(_householdText_expense_editor_js("Vorgangsbestätigung konnte nicht sicher gelesen werden."));
      state.pending.receipt=receipt;await resolveAccepted();
    }catch(error){
      if(!error.status||error.status>=500||state.pending?.uncertain){
        if(state.pending)state.pending.uncertain=true;
        // The editor keeps any server error as possibly saved; the status says the same.
        if(globalThis.HouseholdPending)status(HouseholdPending.label('unclear'));
        pendingNotice(_householdText_expense_editor_js("Der Vorgang könnte bereits gespeichert sein. Eingaben bleiben unverändert gesperrt. Prüfe denselben Vorgang erneut, sobald Verbindung und Anmeldung funktionieren; schließe diesen Tab bis dahin nicht. ")+error.message);
      }else{
        state.pending=null;state.review=null;$('expense-post-review').hidden=true;$('expense-pending').hidden=true;
        if(globalThis.HouseholdPending)status(HouseholdPending.label('failed'));
        showError(error.message,error.fields);if(error.status===409)await showConflict();
      }
    }finally{state.busy=false;globalThis.HouseholdPending?.busy(trigger,false);availability();}
  }
  function begin(body,trigger) {state.pending={key:crypto.randomUUID(),body:JSON.stringify(body),receipt:null,uncertain:false};clearError();void sendPending(trigger);}
  form.addEventListener('submit',event=>{
    event.preventDefault();if(!canEdit()||!form.reportValidity())return;
    try {begin(input('save'),event.submitter||$('expense-save'));}catch(error){showError(error.message);}
  });
  controls.amount_eur.addEventListener('input',()=>{const only=state.lines.length===1&&state.lines[0].derived?state.lines[0]:null;if(!only)return;const minor=values.euroMinor(controls.amount_eur.value);only.amount_eur=minor!==null&&minor!==0n?values.minorText(String(minor)):'';const input=$(`expense-line-${only.key}-amount`);if(input)input.value=only.amount_eur;});
  for(const control of Object.values(controls))control.addEventListener('input',dirty);
  $('expense-add-line').addEventListener('click',()=>chooseCategory(null,$('expense-add-line')));
  $('expense-category-cancel').addEventListener('click',()=>picker.close());
  picker.addEventListener('close',()=>{const focus=state.returnFocus;state.returnFocus=null;if(focus?.isConnected)focus.focus();});
  $('expense-category-form').addEventListener('submit',event=>{
    event.preventDefault();const choice=$('expense-category-choice');
    if(!canEdit()||choice.dataset.referenceState!=='ready'||!uuid(choice.value)||!event.currentTarget.reportValidity())return;
    let line=state.lines.find(line=>line.key===state.categoryKey);
    // F-N13: the first line of a new allocation takes the whole amount and follows it until edited or joined.
    if(!line){if(state.lines.length>=100)return;line={key:crypto.randomUUID(),id:'',version:0,amount_eur:'',note:''};if(!state.lines.length){
      // It follows the total even before one is entered; only the copy of the amount waits for a total.
      const minor=values.euroMinor(controls.amount_eur.value);line.derived=true;if(minor!==null&&minor!==0n)line.amount_eur=values.minorText(String(minor));}
    for(const other of state.lines)other.derived=false;state.lines.push(line);}
    line.category_id=choice.value;line.label=choice.selectedOptions[0].textContent;line.archived=false;line.missing=false;
    state.returnFocus=null;picker.close();dirty();renderLines(`expense-line-${line.key}-amount`);
  });
  $('expense-review').addEventListener('click',()=>{
    if(!canEdit()||!totals().canPost||inactiveSelections()||!form.reportValidity())return;
    try {
      state.review=input('post');clearError();
      const review=$('expense-post-content');review.replaceChildren(node('p',`${state.review.header.description} · ${day(state.review.header.occurred_on)} · ${money(totals().total)}`));
      const list=node('ul',undefined,'expense-review-lines');for(const line of state.lines)list.append(node('li',`${line.label} · ${money(values.euroMinor(line.amount_eur))}${line.note?'\n'+line.note:''}`));review.append(list);
      $('expense-post-review').hidden=false;availability();$('expense-post-review').focus();
    }catch(error){showError(error.message);}
  });
  $('expense-post-cancel').addEventListener('click',()=>{if(state.busy||state.pending)return;state.review=null;$('expense-post-review').hidden=true;availability();$('expense-review').focus();});
  $('expense-post-confirm').addEventListener('click',()=>{if(state.review&&!state.pending&&!state.busy)begin(state.review,$('expense-post-confirm'));});
  $('expense-retry').addEventListener('click',()=>void sendPending($('expense-retry')));
  $('expense-reload-current').addEventListener('click',()=>{
    if(!state.fresh||state.pending||state.busy)return;const fresh=state.fresh;applyBundle(fresh);clearError();status(_householdText_expense_editor_js("Aktuellen Stand übernommen. Eigene ungespeicherte Eingaben wurden ausdrücklich verworfen."));
  });
  addEventListener('beforeunload',event=>{if(state.dirty||state.pending){event.preventDefault();event.returnValue='';}});
  async function load() {
    state.busy=true;availability();
    try {const bundle=await readBundle(root.dataset.entry);applyBundle(bundle);status(bundle.editable?_householdText_expense_editor_js("Buchung geladen. Entwurf und Aufteilung werden gemeinsam gespeichert."):_householdText_expense_editor_js("Gespeicherte Buchung geladen."),true);}
    catch(error){showError(error.message);status(_householdText_expense_editor_js("Buchung konnte nicht vollständig geladen werden. Eingaben bleiben gesperrt."));}
    finally{state.busy=false;availability();}
  }
  void load();
})();
