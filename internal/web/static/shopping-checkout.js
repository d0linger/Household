const _householdText_shopping_checkout_js = (source, ...args) => { const i18n = globalThis.HouseholdI18n; if (i18n) return i18n.t(source, ...args); let index = 0; return args.length ? source.replace(/%%|%[sdv]/g, token => token === '%%' ? '%' : String(args[index++] ?? '')) : source; };
/* What a position of a finished purchase needs and sends. These rules know no page; the part below only shows them, and
   Node regression tests use the same functions. */
const HouseholdCheckoutValues = (() => {
  const tr=_householdText_shopping_checkout_js;
  const units={piece:['count',1n],g:['mass',1n],kg:['mass',1000n],ml:['volume',1n],l:['volume',1000n]};
  function scaled(value, digits) {
    const text=String(value).trim().replace(',','.'),match=text.match(/^(\d{1,12})(?:\.(\d{1,6}))?$/);
    if(!match&&!/^\d+\.\d+$/.test(text))throw Error(_householdText_shopping_checkout_js("Bitte eine Zahl wie 1,5 eintragen."));
    if(!match||(match[2]||'').length>digits)throw Error(_householdText_shopping_checkout_js("Menge oder Betrag hat zu viele Nachkommastellen."));
    return BigInt(match[1])*10n**BigInt(digits)+BigInt((match[2]||'').padEnd(digits,'0'));
  }
  function decimal(value,digits=6){const factor=10n**BigInt(digits);return (value/factor).toString()+'.'+(value%factor).toString().padStart(digits,'0');}
  function convert(quantity,from,to,integer=false){
    const a=units[from],b=units[to];
    if(!a||!b||a[0]!==b[0])throw Error(_householdText_shopping_checkout_js("Tatsächliche Einheit passt nicht zum Vorratsprodukt."));
    const q=scaled(quantity,6),n=q*a[1];
    if(q<=0n||n%b[1]!==0n)throw Error(_householdText_shopping_checkout_js("Menge muss positiv und mit sechs Nachkommastellen exakt darstellbar sein."));
    const result=n/b[1];
    if(result>=10n**18n||integer&&result%1000000n!==0n)throw Error(_householdText_shopping_checkout_js("Basismenge ist zu groß oder muss ganzzahlig sein."));
    return decimal(result);
  }
  function minor(value){if(value==='')return null;const n=scaled(value,2);if(n>1000000000000n)throw Error(_householdText_shopping_checkout_js("Betrag ist zu groß."));return n;}
  function money(value){if(value===null||value===undefined||value==='')return (_householdText_shopping_checkout_js("unbekannt"));if(globalThis.HouseholdI18n?.language()==='en'&&/^-?\d{1,80}$/.test(String(value)))return HouseholdI18n.moneyExact(String(value));let n=BigInt(value),sign='';if(n<0n){sign='−';n=-n;}return sign+(n/100n).toLocaleString((globalThis.HouseholdI18n?.locale() || 'de-AT'))+(globalThis.HouseholdI18n?.language() === 'en' ? '.' : ',')+(n%100n).toString().padStart(2,'0')+' €';}
  // An amount for display: "1,5 kg", "1 Stück". English tells one piece from several only in the whole text.
  function measure(quantity,code){
    const shown=globalThis.HouseholdI18n?.quantity(quantity)??String(quantity);
    return shown==='1'&&code==='piece'?tr('1 Stück'):shown+' '+(code==='piece'?tr('Stück'):code);
  }
  const trimmed=value=>value.includes('.')?value.replace(/\.?0+$/,''):value;
  const exact=value=>trimmed(decimal(scaled(value,6)));
  // The units an amount may be given in: those that convert into the pantry product's, or all where none is known.
  function unitsFor(product){const base=units[product?.unit_code];return Object.keys(units).filter(code=>!base||units[code][0]===base[0]);}
  // What the list asks for, counted as content: two packs of 750 g are 1500 g. Null where the list names no amount or
  // its content has no exact value.
  function planned(item){
    if(!item.quantity)return null;
    const pack=item.product,unit=item.unit_code||'piece';
    try{
      if(unit!=='piece'||!pack?.pack_quantity||!pack.pack_unit)return {quantity:exact(item.quantity),unit};
      const content=scaled(item.quantity,6)*scaled(pack.pack_quantity,6);
      return content%1000000n?null:{quantity:trimmed(decimal(content/1000000n)),unit:pack.pack_unit};
    }catch{return null;}
  }
  // An own amount as typed. In German a point may also group thousands, in English a comma: "1.500" is asked about.
  function typed(text){
    const grouped=text.match(globalThis.HouseholdI18n?.language()==='en'?/^([1-9]\d{0,2}),(\d{3})$/:/^([1-9]\d{0,2})\.(\d{3})$/);
    return grouped?{large:grouped[1]+grouped[2],small:trimmed(grouped[1]+'.'+grouped[2])}:null;
  }
  // A separator at the end belongs to an amount somebody is still typing: "1," reads as 1 until the next digit.
  const entry=value=>String(value??'').trim().replace(/(\d)[.,]$/,'$1');
  // What is known about one position. What the member entered comes before a suggestion, and a suggestion before the list.
  // `open` names the first entry that is missing or wrong, `error` what is wrong with it. `wrong` holds every wrong entry,
  // also while something before it is missing: such an entry is shown as it was typed and never as an amount.
  function resolve(item,entered={},hint=null,pantry=true){
    const line={bought:Boolean(item.checked_at)&&item.availability!=='unavailable',decision:'skip',source:'',quantity:'',unit:'',price:'',product:null,location:null,best_before:'',use_by:'',base:'',last:null,dates:[],open:'',error:'',wrong:{}},{wrong}=line;
    if(!line.bought)return line;
    line.decision=entered.decision||hint?.decision||(pantry?'':'no_stock');
    const stock=line.decision==='store';
    if(stock){
      line.product=entered.product===undefined?hint?.product||null:entered.product;
      line.location=entered.location===undefined?hint?.location||null:entered.location;
      if(hint?.product&&line.product?.id===hint.product.id){
        line.dates=['best_before','use_by'].filter(name=>hint[name]);
        // A place chosen by hand is no longer the one of the last purchase. A recognized name stays worth a look.
        if(entered.product===undefined&&(entered.location===undefined||hint.source==='name'))line.source=hint.source;
      }
    }else if(!entered.decision&&hint?.decision)line.source=hint.source;
    const base=line.product?.unit_code;
    const fits=amount=>{try{convert(amount.quantity,amount.unit,base||amount.unit,Boolean(line.product?.integer_quantities));return true;}catch{return false;}};
    const list=planned(item);
    if(hint?.quantity){const last={quantity:trimmed(hint.quantity),unit:hint.unit};if(fits(last))line.last=last;}
    const given=entered.amount||(list&&fits(list)?list:{quantity:'',unit:[line.last?.unit,base,list?.unit].find(code=>unitsFor(line.product).includes(code))||'piece'});
    const text=entry(given.quantity);line.unit=given.unit;
    if(text)try{
      const unclear=entered.amount&&typed(text);
      if(unclear)throw Error(tr('„%s“ kann %s oder %s heißen. Bitte ohne Punkt eintragen.',text,measure(unclear.large,line.unit),measure(unclear.small,line.unit)));
      line.quantity=exact(text);convert(line.quantity,line.unit,line.unit);
      if(base)line.base=convert(line.quantity,line.unit,base,line.product.integer_quantities);
    }catch(error){wrong.quantity=error.message;line.quantity=text;}
    line.price=entry(entered.price);
    try{minor(line.price);}catch(error){wrong.price=error.message;}
    if(stock)for(const date of ['best_before','use_by']){
      line[date]=entered[date]||'';
      if(entered.unfinished?.[date])wrong[date]=tr('Datum vollständig eingeben oder leeren.');
    }
    if(!line.decision)line.open='decision';
    else if(stock&&!line.product)line.open='product';
    else if(stock&&!line.location)line.open='location';
    else if(!text)line.open='quantity';
    else if(Object.keys(wrong).length)[line.open,line.error]=Object.entries(wrong)[0];
    return line;
  }
  // What the review freezes and the confirmation sends. Everything that does not belong to the decision stays empty.
  function settled(item,line){
    const bought=line.decision!=='skip',stock=line.decision==='store';
    return {item_id:item.id,decision:line.decision,quantity:bought?line.quantity:'',unit:bought?line.unit:'',price:bought?line.price:'',
      product_id:stock?line.product.id:'',location_id:stock?line.location.id:'',best_before:stock?line.best_before:'',use_by:stock?line.use_by:'',
      product_version:stock?line.product.version:0,location_version:stock?line.location.version:0,base:stock?line.base:'',product:stock?line.product:null,location:stock?line.location:null};
  }
  return {convert,minor,money,measure,unitsFor,planned,resolve,settled};
})();
if(typeof module!=='undefined')module.exports=HouseholdCheckoutValues;
if(typeof document!=='undefined')(() => {
  'use strict';
  const root=document.querySelector('#checkout');if(!root)return;
  const $=s=>root.querySelector(s),form=$('#checkout-line'),confirmForm=$('#checkout-confirm-form'),fields=form.elements;
  const tr=_householdText_shopping_checkout_js,{minor,money,measure,unitsFor,resolve,settled}=HouseholdCheckoutValues,unit=v=>v==='piece'?_householdText_shopping_checkout_js("Stück"):v;
  // Stored decimals such as "1.000000" show without trailing zeros in the page language.
  const amount=value=>globalThis.HouseholdI18n?.quantity(value)??String(value??'');
  // A civil date such as "2026-12-24" reads "24.12.2026" or "24 Dec 2026".
  const civilDay=value=>/^\d{4}-\d{2}-\d{2}$/.test(String(value))&&globalThis.HouseholdI18n?HouseholdI18n.date(value+'T00:00:00Z',{dateStyle:'medium',timeZone:'UTC'}):String(value??'');
  const url='/api/v1/shopping/lists/'+root.dataset.list+'/checkout',editor=$('#checkout-editor'),next=$('#checkout-next'),allBought=$('#checkout-all-bought'),lineError=$('#checkout-line-error'),lineWrong=$('#checkout-wrong'),pantry=root.dataset.pantryEnabled==='true';
  // `source` is the comparison everything refers to, `seen` the one the list of changes is measured against.
  let source,seen,items=new Map(),hints={},reviewed=new Map(),opened=null,revision=0,calmUntil=0;
  let controller,turn=0,checking=false,changed='',acknowledged='';
  let busy=false,pending,unclear=false,reread=false;
  const rows=new Map(),groups=Object.fromEntries([...editor.querySelectorAll('[data-group]')].map(section=>[section.dataset.group,{section,list:section.querySelector('ul')}]));
  const node=(tag,text,className)=>{const n=document.createElement(tag);if(text!==undefined)n.textContent=text;if(className)n.className=className;return n;};
  const control=(text,className,handler)=>{const button=node('button',text,className);button.type='button';button.addEventListener('click',handler);return button;};
  function say(text,focus=false){$('#checkout-message').textContent=text;if(focus)$('#checkout-message').focus();}
  const announce=text=>{$('#checkout-live').textContent=text;};
  async function request(path,options={}){const response=await fetch(path,{...options,headers:{Accept:'application/json',...options.headers}});const data=await response.json().catch(()=>null);if(!data){const error=Error(_householdText_shopping_checkout_js("Antwort konnte nicht gelesen werden."));if(!response.ok)error.status=response.status;throw error;}if(!response.ok){const error=Error(data.error||_householdText_shopping_checkout_js("Vorgang konnte nicht bestätigt werden."));error.status=response.status;error.answered=true;throw error;}return data;}
  // What is said when the present state could not be read. Without an answer the browser's own words would help nobody.
  const unread=error=>(error.status?error.message:tr('Der aktuelle Stand konnte nicht geladen werden.'))+_householdText_shopping_checkout_js(" Deine Eingaben bleiben erhalten.");
  const sending=(key,body)=>({method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content,'Idempotency-Key':key},body});
  // Ticks and reads under way. The way to the review slip waits for them.
  const activity=new Set(),track=promise=>{const end=()=>activity.delete(promise);activity.add(promise);promise.then(end,end);return promise;};

  // The list (DESIGN.md "Finishing a purchase"). A row is built once and repainted in place, so neither an answer nor a
  // reload moves it or takes the focus or an entry from it.
  const shown=()=>Object.values(groups).flatMap(group=>[...group.list.children]).map(element=>rows.get(element.dataset.item));
  const needs=row=>Boolean(row.write||row.line.open),undecided=()=>shown().filter(row=>!row.write&&row.line.open==='decision');
  const wantsPlace=row=>row.line.decision==='store'&&['product','location'].includes(row.line.open);
  const named=(element,text,item)=>element.setAttribute('aria-label',text+': '+item.name);
  function makeRow(id){
    const row={id,element:node('li',undefined,'checkout-row'),entered:{},write:null,note:'',choices:false,asks:false,byAnswer:false,home:'',line:null};row.element.dataset.item=id;
    row.name=node('p',undefined,'checkout-name');row.goal=node('p',undefined,'checkout-goal');row.origin=node('p',undefined,'checkout-goal');row.need=node('p',undefined,'checkout-need');row.need.id='checkout-need-'+id;row.status=node('p',undefined,'row-status');
    const facts=node('div',undefined,'checkout-facts');facts.append(row.name,row.goal,row.origin,row.status);
    row.change=control(tr('Ändern'),'text-action',()=>{if(opened!==row)openForm(row);else if(!held(row))closeForm();});
    row.again=control(tr('Doch gekauft'),'text-action',()=>void tick(row,true));
    row.choice=node('div',undefined,'checkout-choice');row.choice.setAttribute('role','group');row.answers={};
    for(const [decision,label] of [['store',tr('In den Vorrat')],['no_stock',tr('Nur gekauft')],['skip',tr('Nicht gekauft')]])if(pantry||decision!=='store'){
      const button=control(label,'',()=>decide(row,decision));button.dataset.answer=decision;row.answers[decision]=button;row.choice.append(button);
    }
    row.inline=node('div',undefined,'checkout-inline');row.repeat=control('','row-retry',()=>void tick(row));row.slot=node('div',undefined,'checkout-slot');
    row.element.append(facts,row.change,row.again,row.choice,row.inline,row.need,row.repeat,row.slot);rows.set(id,row);
    return row;
  }
  // A half-typed date has no value, and the browser reports neither its beginning nor that its last part was cleared. So
  // its field is asked whenever the row is read. A complete date, entered in the form meanwhile, comes before it. In the
  // closed row a date field stays while it is half-typed or has the focus, also when a newer purchase had no such date.
  const DATES=['best_before','use_by'],half=(row,name)=>!row.entered[name]&&Boolean((opened===row?fields:row)[name]?.validity.badInput);
  function read(row){
    const line=row.line=resolve(items.get(row.id),{...row.entered,unfinished:{best_before:half(row,'best_before'),use_by:half(row,'use_by')}},hints[row.id],pantry);
    if(line.decision==='store')line.dates=DATES.filter(name=>line.dates.includes(name)||line.wrong[name]||row[name]===document.activeElement);
    return line;
  }
  const begun=row=>{const {wrong}=read(row);return DATES.find(name=>wrong[name]);};
  function paint(row){
    const item=items.get(row.id),line=read(row),write=row.write,open=opened===row,absent=item.availability==='unavailable',undecided=line.open==='decision';
    if(undecided)row.choices=true;
    if(line.open==='quantity'&&!line.error)row.asks=true;
    const choices=!absent&&(row.choices||open),facts=line.bought?[line.quantity&&!line.wrong.quantity?measure(line.quantity,line.unit):'',line.price&&!line.wrong.price?money(minor(line.price)):'']:[item.quantity?measure(item.quantity,item.unit_code||'piece'):''];
    row.name.replaceChildren(node('strong',item.name),facts.some(Boolean)?' '+facts.filter(Boolean).join(', '):'');
    // With the three answers in sight the pressed one names the decision, and the line below says only where it leads.
    const dates=line.decision==='store'?['best_before','use_by'].filter(name=>line[name]&&!line.dates.includes(name)):[];
    const goal=[line.product?.name,line.location?.name,...dates.map(name=>name==='use_by'?tr('verbrauchen bis %s',civilDay(line[name])):tr('haltbar bis %s',civilDay(line[name])))].filter(Boolean).join(', ');
    const decision={store:tr('In den Vorrat'),no_stock:tr('Nur gekauft'),skip:absent?tr('Nicht verfügbar'):tr('Nicht gekauft')}[line.decision]||'';
    row.goal.textContent=choices?goal:line.decision==='skip'&&!absent&&row.home==='skipped'?'':goal?decision+': '+goal:decision;
    row.origin.textContent={plan:tr('Aus dem Essensplan'),product:tr('Wie zuletzt'),name:tr('Am gleichen Namen erkannt')}[line.source]||'';row.origin.classList.toggle('checkout-recognized',line.source==='name');
    row.need.textContent=line.error?({quantity:tr('Menge prüfen'),price:tr('Preis prüfen')}[line.open]||tr('Datum prüfen')):{decision:tr('Bitte wählen'),product:tr('Vorratsprodukt fehlt'),location:tr('Lagerort fehlt'),quantity:tr('Menge fehlt')}[line.open]||'';
    row.need.classList.toggle('checkout-first',undecided);
    row.status.textContent=write?HouseholdPending.label(write.state):row.note;row.status.classList.toggle('error',write?.state!=='saving');
    for(const text of [row.goal,row.origin,row.need,row.status])text.hidden=!text.textContent;
    if(open&&!undecided)row.goal.hidden=row.need.hidden=true;
    row.change.hidden=!line.bought||undecided;row.change.setAttribute('aria-expanded',String(open));named(row.change,tr('Ändern'),item);
    row.again.hidden=line.bought||absent||choices;named(row.again,tr('Doch gekauft'),item);
    row.choice.hidden=!choices;row.choice.setAttribute('aria-label',item.name);
    for(const [answer,button] of Object.entries(row.answers))button.setAttribute('aria-pressed',String(line.decision===answer));
    // A write shows where it started. Until it is confirmed the row keeps saying what the list says.
    const started=write?.state==='saving'?choices?row.answers[write.bought?write.decision||'no_stock':'skip']:row.again:null;
    for(const button of [row.again,...Object.values(row.answers)])HouseholdPending.busy(button,button===started);
    row.element.classList.toggle('is-pending',Boolean(started));
    row.repeat.hidden=!write||Boolean(started);if(!row.repeat.hidden){row.repeat.textContent=HouseholdPending.retryLabel(write.state);named(row.repeat,row.repeat.textContent,item);}
    paintInline(row,item,open||!line.bought||undecided);
  }
  // What a position often needs besides its destination can be entered in the closed row: an amount the list did not name,
  // and the dates the last purchase had.
  function paintInline(row,item,away){
    const line=row.line;row.inline.hidden=away||!row.asks&&!line.dates.length;if(row.inline.hidden)return;
    const label={best_before:tr('Mindesthaltbar bis'),use_by:tr('Zu verbrauchen bis')};
    if(!row.quantity){
      const field=(text,tag,name)=>{const box=node('label',text),input=node(tag);input.name='row_'+name;box.append(input);row.inline.append(box);return input;};
      row.quantity=field(tr('Menge'),'input','quantity');row.quantity.inputMode='decimal';row.quantity.maxLength=30;row.quantity.autocomplete='off';row.unit=field(tr('Einheit'),'select','unit');
      row.last=control('','',()=>{const {quantity,unit}=row.line.last;row.entered.amount={quantity:amount(quantity),unit};touch(row);});row.inline.append(row.last);
      for(const input of [row.quantity,row.unit])input.addEventListener('input',()=>{row.entered.amount={quantity:row.quantity.value,unit:row.unit.value};touch(row);});
      for(const name of DATES){const input=row[name]=field(label[name],'input',name);input.type='date';input.addEventListener('input',()=>{row.entered[name]=input.value;touch(row);});}
      row.reason=node('p',undefined,'checkout-need');row.reason.id='checkout-wrong-'+row.id;row.inline.append(row.reason);
    }
    row.quantity.parentElement.hidden=row.unit.parentElement.hidden=!row.asks;row.last.hidden=!row.asks||!line.last;
    if(line.last){row.last.textContent=tr('%s wie zuletzt',measure(line.last.quantity,line.last.unit));named(row.last,row.last.textContent,item);}
    put(row.quantity,written(line),!row.entered.amount);offerUnits(row.unit,line);named(row.quantity,tr('Menge'),item);named(row.unit,tr('Einheit'),item);
    for(const name of DATES){row[name].parentElement.hidden=!line.dates.includes(name);put(row[name],line[name]);named(row[name],label[name],item);}
    const wrong=['quantity','best_before','use_by'].filter(name=>line.wrong[name]&&!row[name].parentElement.hidden);
    for(const name of ['quantity','best_before','use_by']){row[name].setAttribute('aria-invalid',String(wrong.includes(name)));row[name].setAttribute('aria-describedby',(name===line.open&&!line.error?row.need:row.reason).id);}
    row.reason.textContent=wrong.map(name=>line.wrong[name]).join(' ');row.reason.hidden=!wrong.length;if(wrong.includes(line.open))row.need.hidden=true;
  }
  // A wrong amount stays as it was typed, and a field somebody is typing in is never rewritten. One that only has the
  // focus follows the row.
  const written=line=>line.wrong.quantity?line.quantity:amount(line.quantity);
  function put(input,value,untouched=false){if(input.value!==value&&(untouched||input!==document.activeElement))input.value=value;}
  function offerUnits(select,line){
    const codes=unitsFor(line.product);if(!codes.includes(line.unit))codes.push(line.unit);
    if([...select.options].map(option=>option.value).join()!==codes.join())select.replaceChildren(...codes.map(code=>new Option(unit(code),code)));
    select.value=line.unit;
  }
  // An entry changed: the row, the open form and the way on follow. The field it was made in keeps its place on the screen.
  function touch(row){
    const held=row.element.contains(document.activeElement)?document.activeElement:row.element,before=held.getBoundingClientRect().top;
    ++revision;row.note='';update(row);
    const shift=held.getBoundingClientRect().top-before;if(shift)scrollBy({top:shift,behavior:'instant'});
  }
  function update(row){paint(row);if(opened===row)paintForm();refresh();}
  function refresh(){
    const open=shown().filter(needs);
    $('#checkout-open-count').textContent=open.length?tr('Noch %s offen',open.length):tr('Alles ergänzt');
    // "Alle nur gekauft" brings the heading it stands in, also where no row below it lacks an answer. It leaves its space
    // behind until the rows are sorted anew. Otherwise they would move up under the finger. An item ticked just now does not
    // count yet, because the read that follows may bring its answer.
    const few=undecided().filter(row=>!row.ticked).length<2;if(!few)allBought.hidden=groups.open.section.hidden=false;allBought.classList.toggle('is-spent',few);
    next.textContent=open.length?tr('Zur nächsten offenen Angabe (noch %s)',open.length):tr('Weiter zum Prüfzettel');next.classList.toggle('primary',!open.length);
  }

  // The second tap of a double tap, or a finger already on its way, must not press what has just moved there. The row that
  // changes keeps its place on the screen, and for 400 ms after a move no button of the list answers. A control that went
  // away hands the focus to its neighbor, or to the list where its row offers none.
  function settle(row,change){
    const before=row.element.getBoundingClientRect(),held=row.element.contains(document.activeElement)?document.activeElement:null;
    change();
    const after=row.element.getBoundingClientRect(),shift=after.top-before.top;
    if(shift)scrollBy({top:shift,behavior:'instant'});
    if(shift||after.height!==before.height)calmUntil=performance.now()+400;
    if(held&&!held.getClientRects().length)([...Object.values(row.answers).filter(button=>button.getAttribute('aria-pressed')==='true'),row.change,...Object.values(row.answers),row.again].find(button=>button.getClientRects().length)||editor).focus({preventScroll:true});
  }
  // The same for a change nobody pressed for: the row with the focus stays, or the first one in sight. A row whose item
  // somebody else removed holds nothing.
  function steady(change){
    const here=rows.get(document.activeElement?.closest?.('[data-item]')?.dataset.item),row=[here,opened,...shown().filter(row=>row.element.getBoundingClientRect().bottom>0)].find(row=>row&&items.has(row.id));
    if(row)settle(row,change);else change();
  }
  editor.addEventListener('click',event=>{if(event.target.closest('button')&&performance.now()<calmUntil){event.preventDefault();event.stopImmediatePropagation();}},true);
  editor.addEventListener('keydown',event=>{if(event.repeat&&event.key==='Enter'&&event.target.closest('button'))event.preventDefault();});

  function decide(row,decision){
    if(row.write?.state==='saving'){announce(tr('Zuerst laufende Änderungen abwarten.'));return;}
    // Only a write that certainly changed nothing may be replaced by another answer.
    if(row.write?.state==='unclear'){row.repeat.focus();return;}
    row.write=null;
    if(decision==='skip'){if(row.line.bought)void tick(row,false);else settle(row,()=>touch(row));}
    else if(!row.line.bought)void tick(row,true,decision);
    else settle(row,()=>{
      const same=row.line.decision===decision;row.entered.decision=decision;touch(row);if(same)return;
      if(wantsPlace(row)&&opened!==row)openForm(row,true);else if(opened===row&&row.byAnswer&&!row.line.open)closeForm();
    });
  }
  allBought.addEventListener('click',()=>{
    const all=undecided();closeForm();for(const row of all){row.entered.decision='no_stock';paint(row);}
    ++revision;refresh();calmUntil=performance.now()+400;announce(tr('%s Artikel als „Nur gekauft“ eingetragen.',all.length));$('#checkout-open-title').focus({preventScroll:true});
  });

  // One form serves all rows and moves into the one that is open. Every entry is kept at once, so closing loses nothing.
  // Only a half-typed date cannot be kept, because no field gives it out. It holds the form or its row until it is complete
  // or empty, and the press that would have moved on leads there. An answer given elsewhere counts without moving anything.
  function held(...some){const row=some.find(one=>one&&begun(one));if(row){update(row);point(row,begun(row));}return Boolean(row);}
  function openForm(row,byAnswer=false){
    if(byAnswer?[opened,row].some(one=>one&&begun(one)):held(opened,row))return false;
    settle(row,()=>{
      const previous=opened;opened=row;row.byAnswer=byAnswer;row.slot.append(form);lineError.hidden=true;
      fields.price.value=row.entered.price||'';for(const name of DATES)fields[name].value=row.entered[name]||'';
      if(previous&&previous!==row)paint(previous);
      paint(row);paintForm();
    });
    return true;
  }
  function closeForm(){
    const row=opened;if(!row)return;if(begun(row)){update(row);return;}
    settle(row,()=>{opened=null;$('#checkout-form-home').append(form);paint(row);});
  }
  function ensureChoice(select,chosen){if(chosen&&![...select.options].some(o=>o.value===chosen.id))select.add(new Option(chosen.name||chosen.id,chosen.id));select.value=chosen?.id||'';}
  function paintForm(){
    const item=items.get(opened.id),saved=opened.line,plan=$('#checkout-plan'),hint=hints[opened.id];
    plan.replaceChildren(node('p',_householdText_shopping_checkout_js("Geplant: ")+(item.quantity?amount(item.quantity)+' '+unit(item.unit_code||'piece'):_householdText_shopping_checkout_js("ohne Menge"))+_householdText_shopping_checkout_js(" · Schätzung ")+money(item.estimate_minor),'fine'));
    if(item.product)plan.append(node('p',(item.availability==='substituted'?_householdText_shopping_checkout_js("Gewählter Ersatz: "):_householdText_shopping_checkout_js("Produkt: "))+item.product.name+' · '+(item.product.brand||'')+' · '+amount(item.product.pack_quantity)+' '+unit(item.product.pack_unit)+_householdText_shopping_checkout_js(" pro Packung."),'fine'));
    if(item.price_observation)plan.append(node('p',_householdText_shopping_checkout_js("Preisquelle: ")+civilDay(item.price_observation.observed_on)+' · '+money(item.price_observation.price_minor)+_householdText_shopping_checkout_js(" für ")+amount(item.price_observation.quantity)+' '+unit(item.price_observation.unit_code)+'.','fine'));
    if(hint?.last_on)plan.append(node('p',hint.quantity?tr('Zuletzt gekauft am %s: %s.',civilDay(hint.last_on),measure(hint.quantity,hint.unit)):tr('Zuletzt gekauft am %s.',civilDay(hint.last_on)),'fine'));
    $('#checkout-stock').hidden=$('#checkout-dates').hidden=saved.decision!=='store';
    // What the list, a suggestion or another answer brings can change while the form is open.
    ensureChoice(fields.product_id,saved.product);ensureChoice(fields.location_id,saved.location);put(fields.quantity,written(saved),!opened.entered.amount);offerUnits(fields.unit,saved);
    // Something missing is only marked once the way on has led there. Its message then belongs to that field.
    const asked=lineError.hidden?'':lineError.dataset.field;
    for(const name of ['product_id','location_id','quantity','price','best_before','use_by']){
      const field=fields[name],about=new Set((field.getAttribute('aria-describedby')||'').split(' ').filter(Boolean));about.delete(lineError.id);if(name===asked)about.add(lineError.id);
      field.setAttribute('aria-describedby',[...about].join(' '));field.setAttribute('aria-invalid',String(name===asked||name in saved.wrong));
    }
    $('#checkout-base').textContent=saved.base?_householdText_shopping_checkout_js("Geprüfte Basismenge: ")+amount(saved.base)+' '+unit(saved.product.unit_code)+'.':'';
    lineWrong.textContent=lineError.hidden?Object.values(saved.wrong).join(' '):'';lineWrong.hidden=!lineWrong.textContent;
  }
  form.addEventListener('input',event=>{
    const field=event.target,row=opened;if(!row||!field.name)return;
    if(field===fields.quantity||field===fields.unit)row.entered.amount={quantity:fields.quantity.value,unit:fields.unit.value};
    else if(field===fields.product_id)pick(row,'product',field);
    else if(field===fields.location_id)pick(row,'location',field);
    else row.entered[field.name]=field.value;
    lineError.hidden=true;touch(row);
  });
  // What was said about a date goes with its last part. Nothing is said while somebody begins one.
  editor.addEventListener('keyup',event=>{
    const row=event.target.type==='date'&&rows.get(event.target.closest('[data-item]').dataset.item);
    if(row&&DATES.some(name=>row.line.wrong[name]&&!half(row,name))){if(opened===row)lineError.hidden=true;touch(row);}
  });
  $('#checkout-done').addEventListener('click',()=>done());
  // Enter in a field is "Fertig" too. With several fields the browser would need a submit button for that, and the shared
  // code locks those while a selection list cannot be read. The search of such a list keeps its own Enter.
  form.addEventListener('keydown',event=>{if(event.key==='Enter'&&!event.isComposing&&event.target.matches('input')&&!event.defaultPrevented){event.preventDefault();done();}});
  // An item that is just being taken off the purchase needs nothing more.
  function done(){if(!opened)return;update(opened);if(opened.line.open&&opened.write?.state!=='saving')point(opened);else closeForm();}
  // A product or place chosen by hand comes from the selection list, which knows only its name. Unit and version are read
  // at once, and again right before the review slip.
  function pick(row,key,select){
    const id=select.value;if(!id){row.entered[key]=null;return;}
    row.entered[key]={id,name:select.selectedOptions[0].textContent};
    // The way to the slip may have read the record meanwhile. This answer is older then.
    void destination(key,id).then(record=>{const chosen=row.entered[key];if(chosen?.id===id&&!chosen.version&&items.has(row.id)){row.entered[key]=record;steady(()=>update(row));}},()=>{});
  }
  // Only a record that is archived or gone says something about the selection, so only then its field is named. Gone is
  // what the app itself does not find. A 404 of something in front of it says nothing.
  async function destination(key,id){
    const record=await request('/api/v1/m/pantry/'+key+'s/'+id,{signal:AbortSignal.timeout(20000)}).catch(error=>{if(error.status===404&&error.answered)return null;throw error;});
    if(!record||record.archived_at)throw Object.assign(Error(key==='product'?tr('Dieses Vorratsprodukt ist archiviert oder gelöscht. Bitte ein anderes auswählen.'):tr('Dieser Lagerort ist archiviert oder gelöscht. Bitte einen anderen auswählen.')),{status:409,field:key+'_id'});
    return {id,name:record.name,unit_code:record.unit_code,integer_quantities:Boolean(record.integer_quantities),version:record.version};
  }

  // "Nicht gekauft" and "Doch gekauft" change the list itself, like a tap on the list page. A write without an answer is
  // sent again with the same key. After the last one the comparison is read again, and no review slip opens before that.
  function tick(row,bought,decision=''){
    if(busy||row.write?.state==='saving')return;
    if(!navigator.onLine){row.note=tr('Offline nicht möglich. Abhaken braucht eine Verbindung.');settle(row,()=>paint(row));announce(row.note);return;}
    const item=items.get(row.id),sent=row.write||{key:crypto.randomUUID(),bought,decision,version:item.version,lost:false};
    sent.state='saving';row.write=sent;row.note='';++revision;stopLoad();
    settle(row,()=>paint(row));refresh();announce(item.name+': '+HouseholdPending.label(sent.state));void track(send(row,sent,item.name));
  }
  // An own tick is no news: both comparisons take it over, so it is never listed as changed since the last check.
  function own(row,{checked_at=null,checked_by=null,version}){
    for(const comparison of new Set([source,seen])){const record=comparison.items.find(old=>old.id===row.id);if(record)Object.assign(record,{checked_at,checked_by,version});}
    row.ticked=true;
  }
  async function send(row,sent,name){
    let text;
    try{
      const result=await request('/api/v1/m/shopping/items/'+row.id+'/actions/check',{...sending(sent.key,JSON.stringify({data:{checked:sent.bought},version:sent.version,generation:Number(root.dataset.generation)})),signal:AbortSignal.timeout(20000)});
      if(!Number.isSafeInteger(result.version))throw Error(_householdText_shopping_checkout_js("Antwort konnte nicht gelesen werden."));
      own(row,result);row.write=null;if(sent.decision)row.entered.decision=sent.decision;text=sent.bought?tr('als gekauft markiert.'):tr('als nicht gekauft markiert.');
    }catch(error){
      // Once an answer was lost, a failed repeat settles nothing either. A refusal does: the list decides what holds.
      const outcome=HouseholdPending.outcome(error);
      if(outcome){sent.lost=sent.lost||outcome==='unclear';sent.state=sent.lost?'unclear':'failed';text=HouseholdPending.label(sent.state);}
      else{row.write=null;row.note=text=error.message;}
    }
    if(!items.has(row.id))return;
    ++revision;
    steady(()=>{paint(row);if(opened===row){if(row.line.bought)paintForm();else closeForm();}refresh();});
    announce(name+': '+text);if(row.write||[...rows.values()].some(other=>other.write?.state==='saving'))return;
    // That read may bring what an earlier purchase says. The form asks only for what is missing after it.
    if(await load(true)!==null&&!opened&&items.has(row.id)&&wantsPlace(row)&&row.entered.decision==='store')steady(()=>openForm(row,true));
  }

  // The way on: what is still open first, then the list and the destinations chosen by hand as they are now, then the
  // review slip.
  next.addEventListener('click',()=>void advance());
  async function advance(){
    if(busy||checking)return;checking=true;HouseholdPending.busy(next,true);
    try{
      while(activity.size)await Promise.allSettled([...activity]);
      if(lead())return;
      // A read that failed says so at the top. One that an answer pressed meanwhile has replaced says nothing.
      const before=revision,current=await load(true),own=turn;
      if(!current){if(current===false&&revision===before&&!editor.hidden)$('#checkout-message').focus();return;}
      if(revision===before){
        // What others changed meanwhile stands at the top of the page, which may be out of sight.
        if(changed&&changed!==acknowledged){acknowledged=changed;say(tr('Die Liste wurde inzwischen geändert. Sieh dir die Änderungen an, dann geht es weiter.'));$('#checkout-changes').focus();return;}
        if(lead())return;
        await confirmDestinations().catch(error=>{if(turn===own&&revision===before)throw error;});
      }
      // A reload asked for meanwhile has replaced the comparison and speaks for itself.
      if(turn!==own)return;
      // Who goes on entering something meanwhile keeps the focus. The next press checks again.
      if(revision!==before){steady(()=>say(_householdText_shopping_checkout_js("Deine Eingabe wurde während der Prüfung geändert. Erneut prüfen.")));return;}
      for(const row of shown())paint(row);
      refresh();if(!lead())review();
    }catch(error){if(error.row)fail(error.row,error.message,error.field);else say(error.message,true);}
    finally{checking=false;HouseholdPending.busy(next,false);}
  }
  function lead(){const row=shown().find(row=>{read(row);return needs(row);});if(row){update(row);point(row);}return Boolean(row);}
  // Leads to the one control that is needed next. The list moves there, so a second tap must not press what it meets.
  function point(row,what=row.write?'write':row.line.open){
    let target={write:row.repeat,decision:Object.values(row.answers)[0]}[what];
    if(!target&&opened!==row&&row[what] instanceof HTMLElement&&row[what].getClientRects().length)target=row[what];
    if(!target){
      if(opened!==row&&!openForm(row))return;
      const select=fields[what+'_id'];target=select||fields[what];
      // A selection that is loading or could not be loaded cannot take the focus. Its own notice offers the repeat.
      if(select?.disabled)target=select.closest('.reference-field')?.querySelector('.reference-error:not([hidden])')||lineError;
      complain(row.line.wrong[what]||{product:tr('Bitte ein Vorratsprodukt auswählen.'),location:tr('Bitte einen Lagerort auswählen.')}[what]||tr('Bitte eine Menge eintragen.'),select?what+'_id':what);
    }
    row.element.scrollIntoView({block:row.element.offsetHeight>innerHeight*.6?'start':'center'});target.focus();calmUntil=performance.now()+400;
  }
  function complain(text,field=''){lineError.textContent=text;lineError.dataset.field=field;lineError.hidden=false;paintForm();}
  function fail(row,text,name){if(opened!==row&&!openForm(row))return;complain(text,name);const field=fields[name];(field&&!field.disabled?field:lineError).focus();}
  async function confirmDestinations(){
    const chosen=new Map(),own=turn,stored=shown().filter(row=>row.line.decision==='store');
    // This page knows no place in another state of the pantry. What is not stored can still be finished.
    if(stored.length&&moved(source))throw Error(tr('Der Modulstand hat sich geändert. Seite neu öffnen.'));
    for(const row of stored)for(const key of ['product','location']){
      // A suggestion is as new as the comparison it came with, unless it was kept from an earlier one.
      const known=row.entered[key]||source.kept&&row.line[key];if(!known)continue;
      const name=key+known.id;if(!chosen.has(name))chosen.set(name,{key,id:known.id,rows:[]});chosen.get(name).rows.push(row);
    }
    const waiting=[...chosen.values()];
    await Promise.all(Array.from({length:6},async()=>{
      for(let one=waiting.shift();one;one=waiting.shift()){
        // A refusal belongs to the row. Without an answer nothing is known about the product or the place itself.
        const {key,id,rows:users}=one,record=await destination(key,id).catch(error=>{waiting.length=0;throw error.status?Object.assign(error,{row:users[0]}):Error(unread(error));});
        // After a failure the next press starts over. What is still on its way from this one is older then.
        if(own!==turn)return;
        for(const row of users){const known=row.entered[key]||hints[row.id]?.[key];if(known?.id===id)Object.assign(known,record);}
      }
    }));
  }

  function renderLine(target,line,sourceItem,stockLinks=true){
    const article=node('article',undefined,'checkout-summary-row');article.append(node('h3',line.name||sourceItem.name));
    article.append(node('p',_householdText_shopping_checkout_js("Plan: ")+(sourceItem.quantity?amount(sourceItem.quantity)+' '+unit(sourceItem.unit_code||'piece'):_householdText_shopping_checkout_js("ohne Menge"))+' · '+money(sourceItem.estimate_minor)));
    if(line.decision==='skip')article.append(node('p',_householdText_shopping_checkout_js("Nicht gekauft.")));
    else{
      article.append(node('p',_householdText_shopping_checkout_js("Ist: ")+amount(line.quantity)+' '+unit(line.unit)+' · '+money(line.actual_minor)));
      if(line.stock){const stock=line.stock;article.append(node('p',_householdText_shopping_checkout_js("Einlagerung: ")+amount(stock.quantity)+' '+unit(stock.unit)+' · '+stock.product_name+' · '+stock.location_name));
        if(stock.best_before)article.append(node('p',_householdText_shopping_checkout_js("Mindesthaltbar bis: ")+civilDay(stock.best_before)));if(stock.use_by)article.append(node('p',_householdText_shopping_checkout_js("Zu verbrauchen bis: ")+civilDay(stock.use_by)));
        if(stock.lot_id&&stockLinks){const link=node('a',_householdText_shopping_checkout_js("Charge und spätere Bestandskorrekturen öffnen"));link.href='/m/pantry/lots/'+stock.lot_id;article.append(link);}
        else if(stock.lot_id)article.append(node('p',_householdText_shopping_checkout_js("Der ursprüngliche Vorratsstand ist zurzeit nicht verfügbar. Die Einlagerungsangaben dieses Einkaufs bleiben als Historie erhalten."),'fine'));
      }else article.append(node('p',_householdText_shopping_checkout_js("Gekauft, ohne Einlagerung.")));
    }
    target.append(article);
  }
  function summaryData(){
    let planned=0n,actual=0n,plannedUnknown=0,actualUnknown=0;
    for(const item of source.items){const line=reviewed.get(item.id);if(item.availability!=='unavailable'){if(item.estimate_minor===null)plannedUnknown++;else planned+=BigInt(item.estimate_minor);}if(line.decision!=='skip'){const price=minor(line.price);if(price===null)actualUnknown++;else actual+=price;}}
    return {planned_known_minor:planned.toString(),planned_unknown:plannedUnknown,actual_known_minor:actual.toString(),actual_unknown:actualUnknown};
  }
  function totals(target,data,total){
    target.replaceChildren(node('p',_householdText_shopping_checkout_js("Bekannte Planung: ")+money(data.planned_known_minor)+' · '+data.planned_unknown+_householdText_shopping_checkout_js(" Positionen ohne Schätzung.")),node('p',_householdText_shopping_checkout_js("Bekannte tatsächliche Preise: ")+money(data.actual_known_minor)+' · '+data.actual_unknown+_householdText_shopping_checkout_js(" gekaufte Positionen ohne Preis.")));
    target.append(node('p',_householdText_shopping_checkout_js("Belegsumme: ")+money(total)));
    if(!data.planned_unknown&&!data.actual_unknown)target.append(node('p',_householdText_shopping_checkout_js("Ist minus Plan: ")+money(BigInt(data.actual_known_minor)-BigInt(data.planned_known_minor))));
    if(total!==null&&total!==undefined&&!data.actual_unknown)target.append(node('p',_householdText_shopping_checkout_js("Nicht zugeordnete Belegdifferenz: ")+money(BigInt(total)-BigInt(data.actual_known_minor))+(_householdText_shopping_checkout_js(". Wird nicht auf Artikel verteilt."))));
    else target.append(node('p',_householdText_shopping_checkout_js("Ein vollständiger Abgleich braucht alle tatsächlichen Positionspreise und die Belegsumme.")));
  }
  // The slip freezes what the list holds now. It names bought positions first, each part in the order of the list.
  function review(){
    closeForm();reviewed=new Map(source.items.map(item=>[item.id,settled(item,rows.get(item.id).line)]));
    editor.hidden=true;$('#checkout-review').hidden=false;confirmForm.elements.reviewed.checked=false;
    const target=$('#checkout-lines'),all=listed(),skipped=item=>reviewed.get(item.id).decision==='skip';target.replaceChildren();
    for(const item of [...all.filter(item=>!skipped(item)),...all.filter(skipped)]){const d=reviewed.get(item.id),price=minor(d.price);renderLine(target,{...d,actual_minor:price===null?null:price.toString(),stock:d.decision==='store'?{quantity:d.base,unit:d.product.unit_code,product_name:d.product.name,location_name:d.location.name,best_before:d.best_before,use_by:d.use_by}:null},item);}
    updateTotals();say(tr('Bitte alles prüfen und unten bestätigen.'));$('#checkout-review').focus();
  }
  function updateTotals(){try{totals($('#checkout-totals'),summaryData(),minor(confirmForm.elements.receipt_total.value));}catch(error){$('#checkout-totals').textContent=error.message;}}
  // The completed view is built before anything on screen changes: an answer it cannot read throws here while the
  // list or the reviewed form still shows, and its message is never a raw parse error.
  function completedView(result){
    try{
      const data=result.snapshot,view=document.createDocumentFragment();view.append(node('p',_householdText_shopping_checkout_js("Eingekauft am ")+civilDay(data.received_on)+(_householdText_shopping_checkout_js(". Dieser Abschluss bleibt unverändert; erneutes Bestätigen legt keinen zweiten Bestand an."))));
      const totalBox=node('div',undefined,'notice');totals(totalBox,data,data.receipt_total_minor);view.append(totalBox);
      if(data.receipt){const link=node('a',_householdText_shopping_checkout_js("Beleg öffnen: ")+data.receipt.name);link.href='/attachments/'+data.receipt.id;view.append(link);}else view.append(node('p',_householdText_shopping_checkout_js("Kein Beleg verknüpft.")));
      const stockLinks=root.dataset.pantryEnabled==='true'&&Number(root.dataset.pantryGeneration)===data.pantry_generation;
      for(const line of data.lines)renderLine(view,line,data.source.items.find(item=>item.id===line.item_id),stockLinks);
      return view;
    }catch{const error=Error(_householdText_shopping_checkout_js("Antwort konnte nicht gelesen werden."));error.unreadable=true;throw error;}
  }
  function completed(view){
    editor.hidden=true;$('#checkout-review').hidden=true;$('#checkout-changes').hidden=true;$('#checkout-completed').hidden=false;
    $('#checkout-result').replaceChildren(view);
    say(_householdText_shopping_checkout_js("Abschluss gespeichert. Für einen weiteren Einkauf die Liste kopieren."));$('#checkout-completed').focus();
  }
  function changes(before,after){
    const target=$('#checkout-change-list');target.replaceChildren();changed='';
    if(!before){$('#checkout-changes').hidden=true;return;}
    const oldItems=new Map(before.items.map(item=>[item.id,item])),newItems=new Map(after.items.map(item=>[item.id,item]));
    const product=item=>item.product?[item.product.name,item.product.brand,item.product.pack_quantity?amount(item.product.pack_quantity):'',unit(item.product.pack_unit)].filter(Boolean).join(' · '):_householdText_shopping_checkout_js("Freier Artikel");
    const availability=item=>({available:_householdText_shopping_checkout_js("Verfügbar"),unavailable:_householdText_shopping_checkout_js("Nicht verfügbar"),substituted:_householdText_shopping_checkout_js("Ersatz gewählt")})[item.availability];
    const price=item=>item.price_observation?civilDay(item.price_observation.observed_on)+' · '+money(item.price_observation.price_minor)+' / '+amount(item.price_observation.quantity)+' '+unit(item.price_observation.unit_code):_householdText_shopping_checkout_js("Keine Preisquelle");
    const fields=[[_householdText_shopping_checkout_js("Artikel"),i=>i.name],[_householdText_shopping_checkout_js("Geplante Menge"),i=>i.quantity?amount(i.quantity)+' '+unit(i.unit_code||'piece'):_householdText_shopping_checkout_js("ohne Menge")],[_householdText_shopping_checkout_js("Produkt oder Ersatz"),product],[_householdText_shopping_checkout_js("Verfügbarkeit"),availability],[_householdText_shopping_checkout_js("Einkaufsstatus"),i=>i.checked_at?_householdText_shopping_checkout_js("Gekauft"):_householdText_shopping_checkout_js("Offen")],[_householdText_shopping_checkout_js("Schätzung"),i=>money(i.estimate_minor)],[_householdText_shopping_checkout_js("Preisquelle"),price],[_householdText_shopping_checkout_js("Notiz"),i=>i.note||_householdText_shopping_checkout_js("Keine")],[_householdText_shopping_checkout_js("Gruppe"),i=>i.group_name||_householdText_shopping_checkout_js("Keine")]];
    // A suggestion follows the newest purchase. One that changed, came or went is named like any other change.
    const filled=(item,comparison)=>{const line=resolve(item,rows.get(item.id).entered,known(comparison)[item.id],pantry);return !line.bought?'':['decision','product','location'].includes(line.open)?tr('Bitte wählen'):[line.decision==='store'?tr('In den Vorrat'):tr('Nur gekauft'),line.product?.name,line.location?.name].filter(Boolean).join(', ');};
    if(before.list.name!==after.list.name)target.append(node('p',_householdText_shopping_checkout_js("Listenname: ")+before.list.name+' → '+after.list.name));
    if(before.list.store_id!==after.list.store_id)target.append(node('p',_householdText_shopping_checkout_js("Die Geschäftszuteilung der Liste wurde geändert. Aktuelle Preise prüfen.")));
    for(const old of before.items)if(!newItems.has(old.id))target.append(node('p',_householdText_shopping_checkout_js("Entfernt: ")+old.name+(_householdText_shopping_checkout_js(". Diese Position wird nicht abgeschlossen."))));
    for(const item of listed()){const old=oldItems.get(item.id);if(!old){target.append(node('p',_householdText_shopping_checkout_js("Neu hinzugefügt: ")+item.name));continue;}
      const news=[],was=filled(old,before),is=filled(item,after);for(const [label,format]of fields){const a=format(old),b=format(item);if(a!==b)news.push(label+': '+a+' → '+b);}
      if(old.assignee_id!==item.assignee_id)news.push(_householdText_shopping_checkout_js("Zuständigkeit geändert. Bei Bedarf die Person in den Listendetails prüfen."));
      if(!news.length&&old.version!==item.version)news.push(_householdText_shopping_checkout_js("Zwischenzeitlich erneut gespeichert. Aktuellen Stand prüfen."));
      if(was&&is&&was!==is)news.push(tr('Vorschlag')+': '+was+' → '+is);
      if(news.length){const article=node('article',undefined,'checkout-summary-row');article.append(node('h3',item.name));for(const text of news)article.append(node('p',text));target.append(article);}
    }
    $('#checkout-changes').hidden=!target.childElementCount;changed=target.textContent;
  }

  // The comparison. A quiet read follows an own tick and only repaints the rows. The one the member asks for sorts them
  // anew: what is missing first, then what is filled in, then what was not bought.
  function listed(){
    const place=new Map((source.order||[]).map((id,n)=>[id,n])),last=source.items.length;
    return [...source.items].sort((a,b)=>(place.get(a.id)??last)-(place.get(b.id)??last)||(a.group_name||'').localeCompare(b.group_name||'')||a.name.localeCompare(b.name));
  }
  // Whether the pantry was switched or replaced since the page was opened. A comparison without suggestions does not say.
  const moved=result=>result.pantry_generation!==undefined&&Number(result.pantry_generation)!==(pantry?Number(root.dataset.pantryGeneration):0);
  // Suggestions name pantry records of one state of that module. A page opened under another one leaves them out.
  const known=result=>moved(result)?{}:result.suggestions||{};
  function install(result,quiet){
    // The open form goes home first: the new comparison may no longer hold its item.
    if(!quiet){closeForm();allBought.hidden=true;}
    // Suggestions that could not be read again stay as they were, and with them what they filled in. Only an item that has
    // another name, product or replacement now has lost its own: that one spoke for something else.
    if(source?.suggestions&&result.suggestions_unavailable){
      const {suggestions,pantry_generation}=source,same=item=>['name','product_id','replacement_product_id'].every(key=>items.get(item.id)?.[key]===item[key]);
      Object.assign(result,{suggestions:Object.fromEntries(result.items.filter(same).map(item=>[item.id,suggestions[item.id]])),pantry_generation,kept:true});
    }
    // What the list says now settles a tick without an answer: for good where the member asked for the reload, and
    // otherwise once it shows what was wanted at a newer version. After a lost answer that is the own tick, which made the
    // next version. Whatever came later is news.
    for(const item of result.items){
      const row=rows.get(item.id),write=row?.write,shows=write&&Boolean(item.checked_at)===write.bought&&item.version>write.version;
      if(!write||quiet&&!shows)continue;
      if(shows&&write.lost)own(row,{...item,version:write.version+1});
      row.write=null;if(item.checked_at&&write.decision)row.entered.decision=write.decision;
    }
    if(!source)seen=result;else if(!quiet)seen=source;
    source=result;items=new Map(result.items.map(item=>[item.id,item]));hints=known(result);
    // An own tick is no news, and neither is the suggestion that came with it.
    for(const row of rows.values())if(row.ticked){row.ticked=false;(seen.suggestions??={})[row.id]=hints[row.id];}
    const arrange=()=>{
      for(const [id,row] of rows)if(!items.has(id)){
        const held=row.element.contains(document.activeElement);if(opened===row){opened=null;$('#checkout-form-home').append(form);}
        row.element.remove();rows.delete(id);if(held)editor.focus({preventScroll:true});
      }
      for(const item of listed()){
        const old=rows.get(item.id),row=old||makeRow(item.id);
        if(!quiet)Object.assign(row,{choices:false,asks:false,note:''});
        read(row);if(!old||!quiet){row.home=!row.line.bought?'skipped':row.line.open?'open':'filled';groups[row.home].list.append(row.element);}
        paint(row);
      }
      for(const {section,list} of Object.values(groups))section.hidden=!list.childElementCount&&(allBought.hidden||section!==groups.open.section);
      // Somebody else can also say that the item was not bought.
      if(opened&&!opened.line.bought)closeForm();
      if(opened)paintForm();
      refresh();changes(seen===source?null:seen,source);
    };
    if(quiet)steady(arrange);else arrange();
  }
  function stopLoad(){controller?.abort();++turn;$('#checkout-refresh').disabled=false;}
  const load=(quiet=false)=>track(compare(quiet));
  async function compare(quiet){
    if(busy)return false;
    if([...rows.values()].some(row=>row.write?.state==='saving')){say(tr('Zuerst laufende Änderungen abwarten.'));return false;}
    stopLoad();const own=turn,abort=controller=new AbortController(),limit=setTimeout(()=>abort.abort(),20000),first=!source;if(!quiet)$('#checkout-refresh').disabled=true;
    try{
      const result=await request(url,{signal:abort.signal});if(own!==turn)return null;
      if(result.completed){const view=completedView(result.completed);reread=false;completed(view);return false;}
      if(root.dataset.canWrite!=='true'){say(_householdText_shopping_checkout_js("Zum Abschließen ist eine Schreibberechtigung erforderlich."));return false;}
      if(!result.items.length){install(result,false);editor.hidden=true;$('#checkout-review').hidden=true;$('#checkout-completed').hidden=true;$('#checkout-changes').hidden=true;say(_householdText_shopping_checkout_js("Die Liste enthält keine Positionen mehr. Über „Zur Liste“ neue Artikel ergänzen."),true);return false;}
      if(!quiet){
        const receipts=await request('/api/v1/m/shopping/lists/'+root.dataset.list+'/attachments',{signal:abort.signal});if(own!==turn)return null;
        const receipt=confirmForm.elements.receipt_id,selected=receipt.value;receipt.replaceChildren(new Option(_householdText_shopping_checkout_js("Beleg oder „Kein Beleg“ auswählen"),''),new Option(_householdText_shopping_checkout_js("Kein Beleg vorhanden"),'none'));
        for(const row of receipts)receipt.add(new Option(row.name,row.id));receipt.value=selected;
      }
      install(result,quiet);
      if(!confirmForm.elements.received_on.value)confirmForm.elements.received_on.value=result.today;
      confirmForm.elements.received_on.max=result.today;
      if(!quiet){acknowledged=changed;$('#checkout-review').hidden=true;editor.hidden=false;say(opening(first));}
      // The current comparison is installed and shown: a review locked after a refused repeat (sendPending) is released.
      // A reload that fails before this point (the receipt list, for example) keeps it locked.
      if(reread){reread=false;lockConfirm(false);}
      return true;
    }catch(error){
      if(own!==turn)return null;
      if(quiet)steady(()=>say(unread(error)));else say(unread(error),true);return false;
    }
    finally{clearTimeout(limit);if(own===turn)$('#checkout-refresh').disabled=false;}
  }
  function opening(first){
    const {suggestions_unavailable:failed,kept}=source;
    if(moved(source))return tr('Der Modulstand hat sich geändert. Seite neu öffnen.');
    if(failed&&!kept)return tr('Vorschläge aus früheren Einkäufen sind gerade nicht verfügbar. Bitte selbst ausfüllen.');
    if(!first)return tr('Aktueller Stand geladen. Deine Angaben bleiben erhalten.')+(kept?' '+tr('Neue Vorschläge sind gerade nicht verfügbar.'):'');
    const open=!groups.open.section.hidden,filled=!groups.filled.section.hidden;
    return open?filled?tr('Bekannte Artikel sind schon ausgefüllt. Was noch fehlt, steht oben.'):tr('Ergänze, was noch fehlt. Beim nächsten Einkauf sind diese Artikel schon ausgefüllt.'):filled?tr('Alles ist ausgefüllt. Bitte kurz durchsehen.'):tr('Auf der Liste war kein Artikel als gekauft abgehakt.');
  }
  $('#checkout-edit').addEventListener('click',()=>{if(busy)return;$('#checkout-review').hidden=true;editor.hidden=false;say(tr('Ändere, was nicht stimmt. Danach geht es weiter zum Prüfzettel.'));editor.focus();});
  $('#checkout-refresh').addEventListener('click',()=>void load());
  confirmForm.elements.receipt_total.addEventListener('input',()=>{confirmForm.elements.reviewed.checked=false;updateTotals();});
  for(const name of ['receipt_id','received_on'])confirmForm.elements[name].addEventListener('change',()=>{confirmForm.elements.reviewed.checked=false;});
  confirmForm.addEventListener('submit',async event=>{
    event.preventDefault();if(busy||!confirmForm.reportValidity())return;
    let body;
    try{
      minor(confirmForm.elements.receipt_total.value);
      body={generation:Number(root.dataset.generation),pantry_generation:Number(root.dataset.pantryGeneration),fingerprint:source.fingerprint,
        receipt_id:confirmForm.elements.receipt_id.value==='none'?'':confirmForm.elements.receipt_id.value,receipt_total:confirmForm.elements.receipt_total.value,
        received_on:confirmForm.elements.received_on.value,lines:source.items.map(item=>{const d=reviewed.get(item.id),line={};for(const key of ['item_id','decision','quantity','unit','price','product_id','location_id','best_before','use_by','product_version','location_version'])line[key]=d[key];return line;})};
    }catch(error){say(error.message,true);return;}
    const signature=JSON.stringify(body);if(!pending||pending.signature!==signature)pending={url,signature,key:crypto.randomUUID()};
    await sendPending();
  });
  // Review slip (DESIGN.md): an unclear answer locks the reviewed form; only the
  // stored request (same URL, key and body) is sent again, never one rebuilt from the form.
  function lockConfirm(on){for(const element of confirmForm.elements)element.disabled=on;$('#checkout-refresh').disabled=on;}
  async function sendPending(){
    // A comparison still being read would take the slip away, and with it the repeat after an unclear answer.
    const sent=pending;if(busy||!sent)return false;busy=true;stopLoad();lockConfirm(true);
    // A success answer counts only once its view is built (completedView). One that cannot be read is unclear, since the
    // purchase may be saved: the reviewed form, the stored request and its key stay for the same repeat.
    // The server answers within 30 seconds or not at all.
    try{const result=await request(sent.url,{...sending(sent.key,sent.signature),signal:AbortSignal.timeout(40000)}),view=completedView(result);unclear=false;pending=null;completed(view);return true;}
    catch(error){
      // Once an answer was lost, a failed retry settles nothing either: the slip and the lock stay until a definite answer.
      const outcome=error.unreadable?'unclear':globalThis.HouseholdPending?.outcome(error);
      if(outcome==='unclear'||unclear&&outcome==='failed'){if(!unclear){unclear=true;HouseholdPending.slipUnclear($('#checkout-review'),()=>sendPending());}return false;}
      // A refused repeat says nothing about the first submission, which may be saved: write permission and the module
      // generation are checked before the saved answer is looked up. The review stays locked until the current checkout
      // is read (load).
      if(unclear){unclear=false;reread=true;$('#checkout-review > .slip-unclear')?.remove();say(error.message+_householdText_shopping_checkout_js(" Die erste Übermittlung kann gespeichert sein. Lade den aktuellen Vergleich, bevor du weitermachst."),true);return true;}
      unclear=false;$('#checkout-review > .slip-unclear')?.remove();say(error.message+_householdText_shopping_checkout_js(" Entwurf bleibt erhalten. Bei unklarer Antwort den aktuellen Abschluss laden; keinen neuen Einkauf anlegen."),true);return true;
    }
    finally{busy=false;if(reread)$('#checkout-refresh').disabled=false;else if(!unclear)lockConfirm(false);}
  }
  // All entries live in this page only. Leaving asks first while one of them, a tick or the purchase itself is not settled.
  addEventListener('beforeunload',event=>{
    const {receipt_id,receipt_total,received_on}=confirmForm.elements,entered=receipt_id.value||receipt_total.value||received_on.value&&received_on.value!==source?.today||[...rows.values()].some(row=>row.write||Object.keys(row.entered).length);
    if($('#checkout-completed').hidden&&(busy||unclear||reread||entered)){event.preventDefault();event.returnValue='';}
  });
  void load();
})();
