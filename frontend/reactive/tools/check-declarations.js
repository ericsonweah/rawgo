#!/usr/bin/env node
// Native name-parity check. This is intentionally not a TypeScript semantic check.
import fs from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath,pathToFileURL} from 'node:url';
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const pkg=JSON.parse(await fs.readFile(path.join(root,'package.json'),'utf8'));
const cache=new Map();
async function names(file,seen=new Set()){
 file=path.resolve(file);if(seen.has(file))return new Set();if(cache.has(file))return cache.get(file);seen.add(file);
 const source=await fs.readFile(file,'utf8');const values=new Set();
 for(const m of source.matchAll(/export\s+(?:declare\s+)?(?:abstract\s+)?(?:class|function|const|let|var|enum)\s+([\w$]+)/g))values.add(m[1]);
 if(/export\s+default\s/.test(source))values.add('default');
 for(const m of source.matchAll(/export\s+\*\s+from\s+['"]([^'"]+)['"]/g)){
  const dep=m[1].replace(/\.js$/,'.d.ts');for(const n of await names(path.resolve(path.dirname(file),dep),new Set(seen)))if(n!=='default')values.add(n);
 }
 for(const m of source.matchAll(/export\s*\{([^}]+)\}(?:\s+from\s+['"]([^'"]+)['"])?/g)){
  for(const part of m[1].split(',')){const bits=part.trim().split(/\s+as\s+/);if(bits[0]&&!bits[0].startsWith('type '))values.add(bits.at(-1));}
 }
 cache.set(file,values);return values;
}
const differences=[];let checked=0;
for(const [key,value]of Object.entries(pkg.exports)){
 if(!value?.types||key.includes('*'))continue;
 try{
  const runtime=Object.keys(await import(pathToFileURL(path.join(root,value.import)).href));const typed=await names(path.join(root,value.types));
  const missing=runtime.filter(n=>!typed.has(n));const phantom=[...typed].filter(n=>!runtime.includes(n));
  if(missing.length||phantom.length)differences.push({entry:key,missing,phantom});checked++;
 }catch(e){differences.push({entry:key,error:e.message});}
}
if(differences.length){console.error(JSON.stringify(differences,null,2));process.exitCode=1;}else console.log(`Native declaration value-export parity: ${checked} exact entries OK. Optional tsc checks semantic types.`);
