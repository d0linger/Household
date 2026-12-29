const _householdText_fuel_module_values_js = (source, ...args) => { const i18n = globalThis.HouseholdI18n; if (i18n) return i18n.t(source, ...args); let index = 0; return args.length ? source.replace(/%%|%[sdv]/g, token => token === '%%' ? '%' : String(args[index++] ?? '')) : source; };
const HouseholdFuelModuleValues=(()=>{
 'use strict';
 const UUID=/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
 const fail=message=>{throw Error(message);};
 function decimal(raw,{positive=false,nullable=false,scale=6}={}){if((raw===null||raw===undefined)&&nullable)return null;if(typeof raw!=='string')fail(_householdText_fuel_module_values_js("Dezimalwert muss als exakte Zeichenfolge vorliegen."));const text=raw.trim().replace(',','.');if(!text&&nullable)return null;if(!new RegExp('^\\d{1,12}(?:\\.\\d{1,'+scale+'})?$').test(text))fail(_householdText_fuel_module_values_js("Dezimalwert mit höchstens ")+scale+_householdText_fuel_module_values_js(" Nachkommastellen eingeben."));const[whole,fraction='']=text.split('.'),integer=BigInt(whole+fraction.padEnd(scale,'0'));if(positive&&integer===0n)fail(_householdText_fuel_module_values_js("Wert muss größer als null sein."));return BigInt(whole).toString()+(fraction?'.'+fraction:'');}
 function majorToMinor(raw,{nullable=false}={}){const text=decimal(raw,{nullable,scale:2});if(text===null)return null;const[whole,fraction='']=text.split('.');return(BigInt(whole)*100n+BigInt(fraction.padEnd(2,'0'))).toString();}
 function minorToMajor(raw){if(raw===null||raw===undefined||raw==='')return null;if(typeof raw!=='string')return null;const text=raw;if(!/^-?\d{1,64}$/.test(text))return null;const n=BigInt(text),abs=n<0n?-n:n;return(n<0n?'−':'')+(abs/100n).toString()+(globalThis.HouseholdI18n?.language() === 'en' ? '.' : ',')+(abs%100n).toString().padStart(2,'0');}
 function exact(raw){if(raw===null||raw===undefined||raw===''||typeof raw!=='string')return _householdText_fuel_module_values_js("Nicht bekannt");return raw.replace(/(\.\d*?)0+$/,'$1').replace(/\.$/,'').replace('.', globalThis.HouseholdI18n?.language() === 'en' ? '.' : ',');}
 function civil(raw,{nullable=false}={}){const s=String(raw??'');if(!s&&nullable)return null;if(!/^\d{4}-\d{2}-\d{2}$/.test(s)||s<'1900-01-01'||s>'2199-12-31')fail(_householdText_fuel_module_values_js("Kalenderdatum erneut prüfen."));const d=new Date(s+'T12:00:00Z');if(!Number.isFinite(d.valueOf())||d.toISOString().slice(0,10)!==s)fail(_householdText_fuel_module_values_js("Kalenderdatum ist ungültig."));return s;}
 function validateUUID(raw,{nullable=false}={}){const s=String(raw??'');if(!s&&nullable)return null;if(!UUID.test(s))fail(_householdText_fuel_module_values_js("Aktuellen berechtigten Eintrag auswählen."));return s.toLowerCase();}
 function integer(raw,min,max,{nullable=false}={}){const s=String(raw??'').trim();if(!s&&nullable)return null;if(!/^\d+$/.test(s)||BigInt(s)<BigInt(min)||BigInt(s)>BigInt(max))fail(_householdText_fuel_module_values_js("Ganze Zahl zwischen ")+min+_householdText_fuel_module_values_js(" und ")+max+_householdText_fuel_module_values_js(" eingeben."));return s;}
 function text(raw,max,{nullable=false}={}){const s=String(raw??'').trim();if(!s&&nullable)return null;if([...s].length>max||s.includes('\0'))fail(_householdText_fuel_module_values_js("Text auf ")+max+_householdText_fuel_module_values_js(" Zeichen begrenzen."));return s;}
 function unit(fuel){return({petrol:'l',diesel:'l',lpg:'l',cng:'kg',electric:'kWh',hydrogen:'kg'})[fuel]||null;}
 function canonical(value){if(Array.isArray(value))return value.map(canonical);if(value&&typeof value==='object')return Object.fromEntries(Object.keys(value).sort().map(k=>[k,canonical(value[k])]));return value;}
 function commandBytes(command){return new TextEncoder().encode(JSON.stringify(canonical(command))).length;}
 function chartPoints(rows,key){const source=rows.map(r=>r.below_precision?'':typeof r[key]==='string'?r[key]:''),values=source.map(s=>/^\d{1,48}(?:\.\d{1,6})?$/.test(s)?BigInt(s.split('.')[0])*1000000n+BigInt((s.split('.')[1]||'').padEnd(6,'0')):null),present=values.filter(v=>v!==null);if(!present.length)return[];const max=present.reduce((a,b)=>a>b?a:b,0n)||1n;return values.map((value,i)=>value===null?null:{x:rows.length<2?500:Math.round(i*1000/(rows.length-1)),y:1000-Number(value*1000n/max),value:source[i],row:rows[i]});}
 // Mirrors store/fuel_module_values.go fuelModulePrice for the capture hint only (the server stays the authority):
 // with exactly two of quantity, unit price and total, the total is rounded half away from zero to cents and a
 // quantity or unit price to six decimals. Display only: the third field stays empty, so the server derives it.
 function derive(quantity,unitPrice,total,{sep=','}={}){
  const parse=(raw,scale)=>{const text=String(raw??'').trim().replace(',','.');if(!text)return null;if(!new RegExp('^\\d{1,12}(?:\\.\\d{1,'+scale+'})?$').test(text))return undefined;const[whole,fraction='']=text.split('.');return{n:BigInt(whole+fraction),s:fraction.length};};
  const pow=digits=>10n**BigInt(digits),half=(num,den)=>{const q=num/den;return(num%den)*2n>=den?q+1n:q;};
  const show=(n,digits)=>{const raw=n.toString().padStart(digits+1,'0'),whole=raw.slice(0,raw.length-digits),fraction=(digits?raw.slice(-digits):'').replace(/0+$/,'');return fraction?whole+sep+fraction:whole;};
  const q=parse(quantity,6),p=parse(unitPrice,6),t=parse(total,2),given=[q,p,t];
  if(given.includes(undefined)||given.filter(Boolean).length!==2||given.some(v=>v&&v.n===0n))return null;
  // A total above the server's limit (fuelModuleMaxMinor, 1,000,000,000,000 minor units) would be refused, so it gets no
  // hint, whether it is derived or entered.
  const maxMinor=1000000000000n;
  if(!t){const num=q.n*p.n*100n,den=pow(q.s+p.s),minor=half(num,den);return minor===0n||minor>maxMinor?null:{field:'total_minor',value:show(minor,2),exact:show(q.n*p.n,q.s+p.s),rounded:num%den!==0n};}
  const minor=t.n*pow(2-t.s);if(minor>maxMinor)return null;
  const other=q||p,num=minor*pow(other.s)*pow(6),den=100n*other.n,value=half(num,den);
  // The server checks a derived quantity or unit price like an entered one, with at most 12 integer digits, so a larger
  // result gets no hint (value carries six decimals).
  return value===0n||value>=pow(18)?null:{field:q?'unit_price':'quantity',value:show(value,6),rounded:num%den!==0n};
 }
 return{decimal,majorToMinor,minorToMajor,exact,civil,validateUUID,integer,text,unit,canonical,commandBytes,chartPoints,derive};
})();
if(typeof module!=='undefined')module.exports=HouseholdFuelModuleValues;
