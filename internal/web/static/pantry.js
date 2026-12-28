const _householdText_pantry_js = (source, ...args) => { const i18n = globalThis.HouseholdI18n; if (i18n) return i18n.t(source, ...args); let index = 0; return args.length ? source.replace(/%%|%[sdv]/g, token => token === '%%' ? '%' : String(args[index++] ?? '')) : source; };
(() => {
  'use strict';
  const board=document.querySelector('#pantry-board');if(!board)return;
  const $=selector=>board.querySelector(selector),form=$('#pantry-filter'),container=$('#pantry-products'),status=$('#pantry-status'),summary=$('#pantry-summary');
  const previous=$('#pantry-previous'),next=$('#pantry-next'),refresh=$('#pantry-refresh');
  const node=(tag,text)=>{const el=document.createElement(tag);if(text!==undefined)el.textContent=text;return el;};
  const qty=value=>String(value??'0').replace(/(\.\d*?)0+$/,'$1').replace(/\.$/,'').replace('.', globalThis.HouseholdI18n?.language() === 'en' ? '.' : ',');
  const unit=code=>code==='piece'?_householdText_pantry_js("Stück"):code==='portion'?_householdText_pantry_js("Portionen"):code;
  // A civil date reads "24.12.2026" in German and "24 Dec 2026" in English.
  const date=value=>value?(globalThis.HouseholdI18n?.language()==='en'?HouseholdI18n.date(String(value).slice(0,10)+'T00:00:00Z',{dateStyle:'medium',timeZone:'UTC'}):String(value).slice(0,10).split('-').reverse().join('.')):'';
  const moment=(value,zone)=>new Intl.DateTimeFormat((globalThis.HouseholdI18n?.locale() || 'de-AT'),{dateStyle:'medium',timeStyle:'short',timeZone:zone}).format(new Date(value))+(globalThis.HouseholdZone?.suffix(zone,' (',')')??' ('+zone+')');
  let query='',day='',cursor='',nextCursor='',history=[],loading=false,sequence=0;
  const initial=new URLSearchParams(location.search);form.elements.q.value=initial.get('q')||'';form.elements.at.value=initial.get('at')||'';
  async function get(url){const response=await fetch(url,{headers:{Accept:'application/json'}});const data=await response.json();if(!response.ok)throw Error(data.error||_householdText_pantry_js("Bestand konnte nicht geladen werden."));return data;}
  function link(label,url){const a=node('a',label);a.href=url;a.className='text-action';return a;}
  function provenanceFor(product){
    const details=node('details'),title=node('summary',_householdText_pantry_js("Herkunft von Produktinformationen")),content=node('div'),notice=node('p'),retry=node('button',_householdText_pantry_js("Herkunft erneut laden"));
    notice.setAttribute('role','status');retry.type='button';retry.hidden=true;details.append(title,content,notice,retry);
    let loading=false,loaded=false,request=0;
    async function load(){
      if(loading)return;loading=true;retry.disabled=true;notice.textContent=_householdText_pantry_js("Gespeicherte Herkunft wird aktuell geprüft …");const ticket=++request;
      try{
        const fresh=await get('/api/v1/pantry/extensions/context'),scope=fresh.context;
        if(scope.user_id!==document.body.dataset.user||scope.household_id!==document.body.dataset.household)throw Error(_householdText_pantry_js("Konto geändert. Vorratsübersicht mit aktueller Anmeldung neu öffnen."));
        const result=await get('/api/v1/pantry/extensions/food-facts/provenance/'+product.id+'?generation='+scope.generation);
        if(ticket!==request)return;if(!Array.isArray(result.sources)||typeof result.more!=='boolean')throw Error(_householdText_pantry_js("Quellenübersicht erneut laden."));
        content.replaceChildren();
        for(const source of result.sources){
          const article=node('article');article.className='pantry-lot';
          article.append(node('h3',_householdText_pantry_js("Originalquelle: Open Food Facts")),node('p',_householdText_pantry_js("Code: ")+source.code+_householdText_pantry_js(" · Quelle: ")+source.provider),node('p',_householdText_pantry_js("Quellenseite: ")+source.url),node('p',_householdText_pantry_js("Quellenname: ")+(source.name||_householdText_pantry_js("nicht angegeben"))+_householdText_pantry_js(" · Marke: ")+(source.brand||_householdText_pantry_js("nicht angegeben"))),node('p',_householdText_pantry_js("Originale Packungsbeschreibung: ")+(source.pack_description||_householdText_pantry_js("nicht angegeben"))),node('p',_householdText_pantry_js("Abgerufen: ")+new Date(source.fetched_at).toLocaleString((globalThis.HouseholdI18n?.locale() || 'de-AT'))+_householdText_pantry_js(" · Datenbanklizenz: ")+source.database_license+_householdText_pantry_js(" · Inhaltslizenz: ")+source.contents_license));
          content.append(article);
        }
        loaded=true;retry.hidden=false;notice.textContent=result.sources.length?(result.more?_householdText_pantry_js("Neueste 20 Herkunftseinträge; weitere ältere Angaben sind vorhanden. Keine vollständige Historie."):_householdText_pantry_js("Alle aktuell gespeicherten Herkunftseinträge für dieses Produkt geladen.")):_householdText_pantry_js("Keine gespeicherte externe Herkunft. Eigene Produktangaben bleiben unabhängig davon Vorratsdaten.");
      }catch(error){content.replaceChildren();notice.textContent=error.message+_householdText_pantry_js(" Ohne aktuelle Prüfung werden keine Quellenangaben angezeigt.");retry.hidden=false;}
      finally{loading=false;retry.disabled=false;}
    }
    details.addEventListener('toggle',()=>{if(details.open&&!loaded)void load();});retry.addEventListener('click',()=>void load());
    return details;
  }
  function lotsFor(product,at,search){
    const details=node('details'),heading=node('summary',_householdText_pantry_js("Chargen anzeigen · ")+product.lot_count),list=node('div'),message=node('p'),more=node('button',_householdText_pantry_js("Weitere Chargen"));
    details.className='pantry-lots';details.append(heading,list,message,more);more.type='button';more.hidden=true;message.setAttribute('role','status');
    let loaded=false,busy=false,lotCursor='';
    async function load(){if(busy)return;busy=true;more.disabled=true;message.textContent=_householdText_pantry_js("Chargen werden geladen …");
      try{const params=new URLSearchParams({at,q:search,cursor:lotCursor}),page=await get('/api/v1/pantry/products/'+product.id+'/lots?'+params);
        for(const row of page.records){const article=node('article');article.className='pantry-lot';const label=String(row.name||'').trim()||_householdText_pantry_js("Charge vom ")+date(row.received_on)+' · '+row.location;article.append(link(label,'/m/pantry/lots/'+row.id),node('p',qty(row.stock)+' '+unit(product.unit)+' · '+row.location));
          const dates=[[_householdText_pantry_js("Erhalten"),row.received_on],[_householdText_pantry_js("Mindestens haltbar bis"),row.best_before_on],[_householdText_pantry_js("Zu verbrauchen bis"),row.use_by_on],[_householdText_pantry_js("Geöffnet"),row.opened_on]].filter(([,value])=>value).map(([label,value])=>label+': '+date(value));
          article.append(node('p',dates.join(' · ')));if(Number(row.later_corrections)>0)article.append(node('p',row.later_corrections+_householdText_pantry_js(" spätere Korrekturbuchung(en). Letzte: ")+moment(row.latest_correction_at,page.timezone)),link(_householdText_pantry_js("Korrekturen im Chargenjournal prüfen"),'/m/pantry/lots/'+row.id));
          if(!at&&row.reserved!=null)article.append(node('p',_householdText_pantry_js("Reserviert: ")+qty(row.reserved)+_householdText_pantry_js(" · frei in aktiven Chargen: ")+qty(row.free)+_householdText_pantry_js(" · Unterdeckung: ")+qty(row.undercovered)+' '+unit(product.unit)));if(!at)article.append(link(_householdText_pantry_js("Verbrauch prüfen"),'/m/pantry/consume/'+row.id));if(product.unit==='portion')article.append(document.createTextNode(' · '),link(_householdText_pantry_js("Zubereitungsangaben prüfen"),'/m/pantry/leftovers/'+row.id));list.append(article);
        }
        loaded=true;lotCursor=page.next_cursor;more.hidden=!lotCursor;more.textContent=_householdText_pantry_js("Weitere Chargen");message.textContent=list.children.length?list.children.length+_householdText_pantry_js(" Chargen geladen."):_householdText_pantry_js("Noch keine Chargen an diesem Stichtag.");
      }catch(error){message.textContent=error.message+_householdText_pantry_js(" Erneut laden ist möglich.");more.textContent=_householdText_pantry_js("Chargen erneut laden");more.hidden=false;}
      finally{busy=false;more.disabled=false;}
    }
    details.addEventListener('toggle',()=>{if(details.open&&!loaded)load();});more.addEventListener('click',load);return details;
  }
  async function load(target,trail,focus=false){if(loading)return;loading=true;previous.disabled=next.disabled=refresh.disabled=true;form.querySelector('button').disabled=true;
    const request=++sequence;status.classList.remove('sr-only');status.textContent=_householdText_pantry_js("Bestand wird geladen …");container.setAttribute('aria-busy','true');
    try{const data=await get('/api/v1/pantry/stock?'+new URLSearchParams({q:query,at:day,cursor:target}));if(request!==sequence)return;
      cursor=target;history=trail;nextCursor=data.next_cursor;container.replaceChildren();summary.replaceChildren();
      const firstProduct=data.total===0&&!query&&!day;
      $('#pantry-first').hidden=!firstProduct;
      $('#pantry-history-note').hidden=!day||data.total===0;
      if(data.total>0){
        summary.append(node('h2',data.total+_householdText_pantry_js(" Produkte")+(day?' · '+date(day):_householdText_pantry_js(" · Aktuell"))));
        const totals=node('p');totals.className='pantry-totals';totals.textContent=_householdText_pantry_js("Gesamter gefilterter Bestand: ")+data.totals.map(t=>qty(t.quantity)+' '+unit(t.unit)).join(' · ');summary.append(totals);
        if(day){const note=node('p',(globalThis.HouseholdZone?.note(data.timezone)??data.timezone)?_householdText_pantry_js("Bis zum Tagesende in ")+data.timezone+'.':_householdText_pantry_js("Bis zum Tagesende."));note.className='fine';summary.append(note);}
        else summary.append(node('p',_householdText_pantry_js("Reservierungen gelten für konkrete Chargen. Freie Mengen zählen nur aktive Produkte und Lagerorte; Unterdeckung wird nicht automatisch aus anderen Chargen ausgeglichen.")));
      }
      for(const product of data.products){const article=node('article');article.className='pantry-product';article.dataset.pantryProduct=product.id;
        const top=node('div');top.className='section-heading';const title=node('h3');title.append(link(product.name,'/m/pantry/products/'+product.id));top.append(title,node('strong',qty(product.stock)+' '+unit(product.unit)));article.append(top);
        const locations=product.locations.join(', ')+(Number(product.location_count)>product.locations.length?' · '+product.location_count+_householdText_pantry_js(" Orte insgesamt"):'');
        const dates=[[_householdText_pantry_js("Mindestens haltbar bis"),product.next_best_before],[_householdText_pantry_js("Zu verbrauchen bis"),product.next_use_by]].filter(([,v])=>v).map(([label,v])=>label+': '+date(v));
        article.append(node('p',locations||_householdText_pantry_js("Kein belegter Lagerort")));if(dates.length)article.append(node('p',dates.join(' · ')));if(product.minimum!==null)article.append(node('p',_householdText_pantry_js("Mindestbestand: ")+qty(product.minimum)+' '+unit(product.unit)));
        if(!day&&product.reserved!=null)article.append(node('p',_householdText_pantry_js("Reserviert: ")+qty(product.reserved)+_householdText_pantry_js(" · frei in aktiven Chargen: ")+qty(product.free)+_householdText_pantry_js(" · Unterdeckung: ")+qty(product.undercovered)+' '+unit(product.unit)));if(product.target!==null&&product.target!==undefined)article.append(node('p',(day?_householdText_pantry_js("Aktueller Zielbestand: "):_householdText_pantry_js("Zielbestand: "))+qty(product.target)+' '+unit(product.unit)));if(!day)article.append(link(_householdText_pantry_js("Nachkauf prüfen"),'/m/pantry/replenish/'+product.id));
        if(product.archived)article.append(node('p',_householdText_pantry_js("Produkt archiviert")));if(Number(product.later_corrections)>0)article.append(node('p',product.later_corrections+_householdText_pantry_js(" spätere Korrekturbuchung(en); zuletzt ")+moment(product.latest_correction_at,data.timezone)+(_householdText_pantry_js(". Mengen hier bleiben am Stichtag."))));
        article.append(provenanceFor(product),lotsFor(product,day,query));container.append(article);
      }
      if(!data.products.length&&!firstProduct){
        container.append(node('p',_householdText_pantry_js("Keine Produkte gefunden. Suchbegriff oder Stichtag anpassen.")));
        if(query||day){const reset=link(_householdText_pantry_js("Filter zurücksetzen"),'/m/pantry/stock');reset.className='button';container.append(reset);}
      }
      previous.hidden=!history.length;next.hidden=!nextCursor;
      status.classList.toggle('sr-only',data.total===0);
      if(data.total>0)status.textContent=data.products.length+_householdText_pantry_js(" von ")+data.total+_householdText_pantry_js(" Produkten auf dieser Seite. Mengen werden nicht zwischen unterschiedlichen Einheiten addiert.");
      else status.textContent=firstProduct?_householdText_pantry_js("Noch keine Vorratsprodukte"):_householdText_pantry_js("Keine passenden Produkte.");
      const params=new URLSearchParams();if(query)params.set('q',query);if(day)params.set('at',day);window.history.replaceState(null,'',location.pathname+(params.size?'?'+params:''));if(focus)(firstProduct?$('#pantry-first'):container).focus();
    }catch(error){previous.hidden=next.hidden=true;status.textContent=error.message+_householdText_pantry_js(" Vorherige Anzeige bleibt erhalten. Mit Aktualisieren erneut versuchen.");}
    finally{loading=false;container.removeAttribute('aria-busy');previous.disabled=next.disabled=refresh.disabled=false;form.querySelector('button').disabled=false;}
  }
  form.addEventListener('submit',event=>{event.preventDefault();query=form.elements.q.value.trim();day=form.elements.at.value;load('',[],true);});
  previous.addEventListener('click',()=>load(history.at(-1)||'',history.slice(0,-1),true));next.addEventListener('click',()=>load(nextCursor,[...history,cursor],true));refresh.addEventListener('click',()=>{query=form.elements.q.value.trim();day=form.elements.at.value;load('',[],true);});
  query=form.elements.q.value.trim();day=form.elements.at.value;load('',[]);
})();
