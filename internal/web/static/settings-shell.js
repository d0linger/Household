(() => {
 'use strict';
 const t=(source,...args)=>window.HouseholdI18n.t(source,...args);
 const form=document.querySelector('#appearance-form');
 // The one appearance form lives in the account tray (signed in) or the public appearance dialog.
 if(form){
  const status=document.querySelector('#appearance-status'),error=document.querySelector('#appearance-error');let saving=false;
  const chosen=()=>(form.elements.family.value==='pink'?'pink-':'')+form.elements.mode.value;
  // A choice that differs from the applied theme is unsaved: the shared backdrop policy (app.js) then keeps the tray or dialog open.
  const mark=()=>{if(chosen()!==window.HouseholdTheme.get())form.setAttribute('data-unsaved','');else form.removeAttribute('data-unsaved');};
  // Opening during a save keeps the submitted choice: it is still needed to retry if that save fails (DESIGN.md).
  const sync=()=>{if(saving)return;const selected=window.HouseholdTheme.get();form.elements.family.value=selected.startsWith('pink-')?'pink':'ocean';form.elements.mode.value=selected.replace('pink-','');mark();};
  sync();document.querySelectorAll('[data-open="appearance-dialog"],[data-open="more-dialog"]').forEach(button=>button.addEventListener('click',sync));
  form.addEventListener('input',mark);form.addEventListener('change',mark);
  // Another tab's theme is applied by theme.js (loaded first): an untouched form shows it, an edited one keeps its choice
  // and only re-marks whether that choice is still unsaved; a running save keeps everything.
  window.addEventListener('storage',()=>{if(saving)return;if(form.hasAttribute('data-unsaved'))mark();else sync();});
  form.addEventListener('submit',async event=>{
   event.preventDefault();if(saving)return;
   const theme=chosen();
   const buttons=Array.from(form.querySelectorAll('button,input,select')),previous=buttons.map(button=>button.disabled);
   saving=true;buttons.forEach(button=>button.disabled=true);form.setAttribute('aria-busy','true');error.hidden=true;status.hidden=false;status.textContent=t('Darstellung wird gespeichert …');
   const controller=new AbortController(),timeout=setTimeout(()=>controller.abort(),15000);
   try{
    // Public pages (signed out, or a required password change, where the server refuses API calls) apply on the device only (DESIGN.md).
    if(document.body.dataset.user&&!document.querySelector('#main.public')){
     const response=await fetch('/api/v1/core/preferences',{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content},body:JSON.stringify({theme}),signal:controller.signal});
     if(!response.ok){const body=await response.json().catch(()=>({}));throw Error(body.error||t('Darstellung konnte nicht gespeichert werden.'));}
    }
    const result=window.HouseholdTheme.apply(theme,{persist:true});
    status.textContent=result.persisted?t('Darstellung gespeichert.'):t('Darstellung angewendet. Dieses Gerät konnte sie nicht dauerhaft speichern.');
   }catch(failure){status.hidden=true;error.textContent=failure.name==='AbortError'?t('Speichern hat zu lange gedauert. Bitte erneut versuchen.'):failure.message;error.hidden=false;}
   finally{clearTimeout(timeout);saving=false;form.removeAttribute('aria-busy');buttons.forEach((button,index)=>button.disabled=previous[index]);mark();}
  });
 }
 const tray=document.querySelector('#more-dialog');
 if(tray){
  const triggers=Array.from(document.querySelectorAll('[data-open="more-dialog"]'));
  const expanded=()=>triggers.forEach(button=>button.setAttribute('aria-expanded',String(tray.open)));
  expanded();tray.addEventListener('close',expanded);
  triggers.forEach(button=>button.addEventListener('click',()=>{
   expanded();const content=tray.querySelector('.tray-content'),active=content.querySelector('[aria-current="page"]');
   if(active){const target=active.getBoundingClientRect(),bounds=content.getBoundingClientRect();if(target.bottom>bounds.bottom||target.top<bounds.top)content.scrollTop+=target.top-bounds.top-12;}
  }));
 }
})();
