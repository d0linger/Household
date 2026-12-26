'use strict';
const fs = require('node:fs');
const path = require('node:path');
const {execFileSync} = require('node:child_process');
const {babelParse, traverse} = require('../node_modules/playwright/lib/transform/babelBundle.js');
const {human, jsInventory, templateInventory} = require('./localization-inventory.cjs');
const root = path.resolve(__dirname, '..');
function catalog() {
  const messages = Object.create(null);
  for (const name of fs.readdirSync(path.join(root,'internal/i18n')).filter(n=>n.endsWith('.json')).sort()) {
    const values = JSON.parse(fs.readFileSync(path.join(root,'internal/i18n',name),'utf8'));
    for(const [source,translation] of Object.entries(values)) {
      if(typeof translation!=='string'||!translation.trim()) throw Error('Empty translation in '+name+': '+source);
      if(Object.hasOwn(messages,source)&&messages[source]!==translation) throw Error('Conflicting translation in '+name+': '+source);
      const parameters = text => [...text.matchAll(/%%|%[sdvqw]/g)].map(m=>m[0]).filter(token=>token!=='%%').join(',');
      if(parameters(source)!==parameters(translation)) throw Error('Translation changes parameters in '+name+': '+source);
      messages[source]=translation;
    }
  }
  return messages;
}
function sources() {
  const result = {};
  for(const name of fs.readdirSync(path.join(root,'internal/web/templates')).filter(n=>n.endsWith('.html')).sort()) {
    const file='internal/web/templates/'+name, source=fs.readFileSync(path.join(root,file),'utf8');
    result[file]=[...source.matchAll(/{{\s*t\s+("(?:[^"\\]|\\.)*")/g)].map(m=>JSON.parse(m[1]));
  }
  for(const name of fs.readdirSync(path.join(root,'internal/web/static')).filter(n=>n.endsWith('.js')&&!['i18n.js','i18n-catalog.js'].includes(n)).sort()) {
    const file='internal/web/static/'+name, source=fs.readFileSync(path.join(root,file),'utf8'), rows=[];
    traverse(babelParse(source,file),{StringLiteral(p){const parent=p.findParent(parent=>parent.node.type==='CallExpression'&&(parent.node.callee.name?.startsWith('_householdText_')||['t','tr'].includes(parent.node.callee.name)||parent.node.callee.property?.name==='t')&&parent.node.arguments[0]?.start<=p.node.start&&parent.node.arguments[0]?.end>=p.node.end);if(parent&&(parent.node.arguments[0]===p.node||human(p.node.value)))rows.push(p.node.value);}});
    result[file]=rows;
  }
  return result;
}
function audit() {
  const messages=catalog(), used=sources(), missing=new Map();
  for(const[file,values]of Object.entries(used))for(const source of values)if(!Object.hasOwn(messages,source)){if(!missing.has(source))missing.set(source,[]);missing.get(source).push(file);}
  const raw=[];
  for(const file of Object.keys(used)) {
    if(file.endsWith('/theme.js'))continue; // controller exceptions are programming errors, not interface copy
    const rows=file.endsWith('.html')?templateInventory(path.join(root,file)):jsInventory(path.join(root,file));
    for(const row of rows)raw.push({file,source:row.source});
  }
  return {messages,used,missing,raw};
}
function goAudit() {
  // The Go AST identifies descriptor labels and explicit message boundaries,
  // including both keyed and unkeyed Invalid values and formatted messages.
  const rows=JSON.parse(execFileSync('go',['run','./scripts/localization-go-inventory.go'],{cwd:root,encoding:'utf8',timeout:120000,maxBuffer:16*1024*1024,env:{...process.env,GOMAXPROCS:'2'}}));
  const messages=catalog(), exclusions=require('./localization-go-exclusions.json');
  for(const[key,reason]of Object.entries(exclusions))if(typeof reason!=='string'||!reason.trim())throw Error('Undocumented Go source exclusion: '+key);
  return rows.filter(row=>!Object.hasOwn(messages,row.source)&&!Object.hasOwn(exclusions,[row.kind,row.file,row.source].join('\n')));
}
// Explicit message calls: the generated per-file helper and the t/tr aliases.
const messageCall=node=>node?.type==='CallExpression'&&node.arguments[0]?.type==='StringLiteral'&&(node.callee.name?.startsWith('_householdText_')||['t','tr'].includes(node.callee.name)||node.callee.property?.name==='t');
// Follow a value through string building (concatenation and template literals).
function built(p){let current=p;while(current.parentPath?.isBinaryExpression({operator:'+'})||current.parentPath?.isTemplateLiteral())current=current.parentPath;return current;}
const selectorMethods=new Set(['querySelector','querySelectorAll','getElementById','getElementsByClassName','getElementsByName','closest','matches']);
const keyMethods=new Set(['getItem','setItem','removeItem','getAttribute','hasAttribute','removeAttribute','toggleAttribute','addEventListener','removeEventListener']);
const headerMethods=new Set(['get','has','set','append','delete']);
// Protocol, lookup and selector positions whose value must stay language independent.
function technicalPosition(p){
  const current=built(p),parent=current.parentPath,node=parent?.node;
  if(!node)return '';
  if(parent.isMemberExpression()&&node.computed&&node.property===current.node)return 'computed property';
  if(parent.isBinaryExpression()&&['in','===','!==','==','!='].includes(node.operator))return 'comparison';
  if(parent.isSwitchCase()&&node.test===current.node)return 'case label';
  if(parent.isAssignmentExpression()&&node.right===current.node&&['className','id','name','type','method','href','src'].includes(node.left.property?.name))return 'technical property';
  if(!parent.isCallExpression()||!node.arguments.includes(current.node))return '';
  const callee=node.callee,method=callee.property?.name,first=node.arguments[0]===current.node;
  if(selectorMethods.has(method))return 'selector';
  if(callee.object?.property?.name==='classList')return 'class token';
  if(method==='setAttribute'&&(first||['class','id','name','type','method','aria-labelledby','aria-describedby'].includes(node.arguments[0]?.value)))return 'attribute';
  if(first&&keyMethods.has(method))return method+' key';
  if(first&&headerMethods.has(method)&&/^headers$/i.test(callee.object?.property?.name||callee.object?.name||''))return 'header name';
  return '';
}
const iterators=new Set(['forEach','map','flatMap','some','every','find','findIndex','filter','reduce']);
// The binding that receives each element when a value is iterated (for-of or an array callback).
function elementBinding(value){
  const holder=value.parentPath;
  if(holder?.isForOfStatement()&&holder.node.right===value.node){const left=holder.node.left,id=left.type==='VariableDeclaration'?left.declarations[0]?.id:left;return id?.type==='Identifier'?holder.scope.getBinding(id.name):null;}
  if(holder?.isMemberExpression()&&holder.node.object===value.node&&iterators.has(holder.node.property?.name)&&holder.parentPath.isCallExpression()&&holder.parentPath.node.callee===holder.node){
    const callback=holder.parentPath.get('arguments.0'),param=callback.node?.params?.[holder.node.property.name==='reduce'?1:0];
    return param?.type==='Identifier'?callback.scope.getBinding(param.name):null;
  }
  return null;
}
// A translated value reaches a technical position directly, through a variable,
// or as an element of an iterated array (G017: window["HouseholdPlanning"+name]).
function technicalUse(p,depth=0){
  const position=technicalPosition(p);
  if(position||depth>3)return position;
  const current=built(p),parent=current.parentPath,bindings=[];
  if(parent?.isVariableDeclarator()&&parent.node.init===current.node&&parent.node.id.type==='Identifier')bindings.push(parent.scope.getBinding(parent.node.id.name));
  else if(parent?.isArrayExpression()){
    const direct=elementBinding(parent);
    if(direct)bindings.push(direct);
    else if(parent.parentPath.isVariableDeclarator()&&parent.parentPath.node.init===parent.node&&parent.parentPath.node.id.type==='Identifier')
      for(const reference of parent.parentPath.scope.getBinding(parent.parentPath.node.id.name)?.referencePaths||[]){const element=elementBinding(reference);if(element)bindings.push(element);}
  }
  for(const binding of bindings)for(const reference of binding?.referencePaths||[]){const found=technicalUse(reference,depth+1);if(found)return found+' via '+binding.identifier.name;}
  return '';
}
function technicalTranslationsIn(source,file){
  const found=[];
  traverse(babelParse(source,file),{CallExpression(p){
    if(!messageCall(p.node))return;
    const position=technicalUse(p);
    if(position)found.push({file,line:p.node.loc.start.line,source:p.node.arguments[0].value,position});
  }});
  return found;
}
const copyLetters=/[A-Za-zÄÖÜäöüß]/;
// Raw literals cannot be recognized as copy by their shape alone: lowercase
// German words and short abbreviations look like technical values. Their
// position can: a literal displayed where its siblings are explicit messages.
function untranslatedSiblingsIn(source,file){
  const found=[],exclusions=require('./localization-exclusions.json');
  const report=(node,position)=>{if(copyLetters.test(node.value)&&!Object.hasOwn(exclusions,node.value))found.push({file,line:node.loc.start.line,source:node.value,position});};
  const translated=node=>messageCall(node)||node?.type==='ConditionalExpression'&&(translated(node.consequent)||translated(node.alternate));
  traverse(babelParse(source,file),{
    // Flat label maps: every value is a message or a literal, most are messages.
    ObjectExpression(p){
      const values=p.node.properties.map(property=>property.type==='ObjectProperty'&&!property.computed?property.value:null);
      if(!values.length||values.some(value=>!messageCall(value)&&value?.type!=='StringLiteral'))return;
      const messages=values.filter(messageCall).length,literals=values.filter(value=>value.type==='StringLiteral');
      if(messages>=2&&messages>=literals.length)literals.forEach(node=>report(node,'label map'));
    },
    // A choice between an explicit message and a raw literal.
    ConditionalExpression(p){
      const {consequent,alternate}=p.node;
      if(translated(consequent)&&alternate.type==='StringLiteral')report(alternate,'message alternative');
      if(translated(alternate)&&consequent.type==='StringLiteral')report(consequent,'message alternative');
    },
    // A fallback literal inside composed copy (separators or messages around it).
    LogicalExpression(p){
      if(!['||','??'].includes(p.node.operator)||p.node.right.type!=='StringLiteral')return;
      let chain=p;while(chain.parentPath?.isBinaryExpression({operator:'+'}))chain=chain.parentPath;
      if(chain===p)return;
      const parts=[];(function collect(node){if(node.type==='BinaryExpression'&&node.operator==='+'){collect(node.left);collect(node.right);}else parts.push(node);})(chain.node);
      if(parts.some(node=>messageCall(node)||node.type==='StringLiteral'&&/\s/.test(node.value)&&!copyLetters.test(node.value)))report(p.node.right,'composed fallback');
    }
  });
  return found;
}
function staticSources(){return fs.readdirSync(path.join(root,'internal/web/static')).filter(n=>n.endsWith('.js')&&!n.startsWith('i18n')).sort().map(name=>{const file='internal/web/static/'+name;return {file,source:fs.readFileSync(path.join(root,file),'utf8')};});}
function technicalTranslations(){return staticSources().flatMap(({file,source})=>technicalTranslationsIn(source,file));}
function untranslatedSiblings(){return staticSources().flatMap(({file,source})=>untranslatedSiblingsIn(source,file));}
if(require.main===module){
 const result=audit(), unique=new Set(Object.values(result.used).flat());
 if(process.argv.includes('--inventory')){
  const out=path.join(root,'outputs/i18n');fs.mkdirSync(out,{recursive:true});
  const groups={};
  for(const[file,values]of Object.entries(result.used)){
   const name=path.basename(file), group=/^(?:page|settings|app|theme|security|users|reauth|audit)/.test(name)?'core':/finance|expense/.test(name)?'finance':/fuel/.test(name)?'fuel':/chores|meters|documents/.test(name)?'extensions':/recipe|cooking|ingredient/.test(name)?'recipes':/planning|reservations/.test(name)?'planning':'shopping-pantry';
   groups[group]||=new Set();values.forEach(value=>groups[group].add(value));
  }
  for(const[group,values]of Object.entries(groups))fs.writeFileSync(path.join(out,group+'-sources.json'),JSON.stringify([...values].sort(),null,2)+'\n');
  fs.writeFileSync(path.join(out,'missing.json'),JSON.stringify([...result.missing.keys()].sort(),null,2)+'\n');
  console.log(JSON.stringify({messages:unique.size,translated:Object.keys(result.messages).length,missing:result.missing.size,groups:Object.fromEntries(Object.entries(groups).map(([key,v])=>[key,v.size]))}));
 }else{
  if(result.missing.size){console.error('Missing '+result.missing.size+' application translations:');for(const[source,files]of [...result.missing].slice(0,30))console.error(JSON.stringify(source)+' ('+files[0]+')');process.exitCode=1;}
  if(result.raw.length){console.error('Unwrapped source copy: '+JSON.stringify(result.raw.slice(0,30)));process.exitCode=1;}
  const technical=technicalTranslations();if(technical.length){console.error('Translated technical values: '+JSON.stringify(technical));process.exitCode=1;}
  const siblings=untranslatedSiblings();if(siblings.length){console.error('Unwrapped copy beside explicit messages: '+JSON.stringify(siblings));process.exitCode=1;}
  if(process.argv.includes('--go')){const missing=goAudit();if(missing.length){console.error('Uncataloged Go application messages: '+JSON.stringify(missing));process.exitCode=1;}else console.log('Go descriptor, validation and HTTP message source coverage is complete.');}
  if(!result.missing.size&&!result.raw.length)console.log('All '+unique.size+' authored template/JavaScript messages have reviewed English copy; source candidate audit is clear.');
 }
}
module.exports={catalog,sources,audit,goAudit,technicalTranslations,technicalTranslationsIn,untranslatedSiblings,untranslatedSiblingsIn};
