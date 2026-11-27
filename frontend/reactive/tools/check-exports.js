#!/usr/bin/env node
'use strict';

import { access, readFile } from 'node:fs/promises';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const root = process.cwd();
const pkg = JSON.parse(await readFile(path.join(root, 'package.json'), 'utf8'));
const failures = [];
let imported = 0;

for (const [subpath, definition] of Object.entries(pkg.exports || {})) {
  if (subpath.includes('*')) continue;
  if (subpath === './package.json') {
    try { await access(path.resolve(root, definition)); } catch { failures.push(`${subpath}: missing ${definition}`); }
    continue;
  }
  const target = typeof definition === 'string' ? definition : definition?.import || definition?.default;
  const types = typeof definition === 'object' ? definition?.types : null;
  if (!target) { failures.push(`${subpath}: no import target`); continue; }
  const absolute = path.resolve(root, target);
  try {
    await access(absolute);
    await import(`${pathToFileURL(absolute).href}?exports-check=${Date.now()}-${imported}`);
    imported++;
  } catch (error) {
    failures.push(`${subpath} -> ${target}: ${error?.stack || error}`);
  }
  if (types) {
    try { await access(path.resolve(root, types)); }
    catch { failures.push(`${subpath}: declaration missing ${types}`); }
  }
}

const rootModule = await import(`${pathToFileURL(path.join(root, 'index.js')).href}?root-exports=${Date.now()}`);
for (const name of [
  'signal', 'computed', 'effect', 'component', 'createRouter', 'applyDirectivesTree',
  'createReactiveRuntime', 'RuntimeScope', 'Scheduler', 'AssetManager', 'AssetTransaction',
  'createEnterpriseRouter', 'defineComponent', 'ReactiveSecurityPolicy', 'HttpClient',
  'LiveConnection', 'HydrationManifest', 'SsrRuntime', 'StateSerializer', 'ReactiveDoctor',
]) {
  if (!(name in rootModule)) failures.push(`root export missing: ${name}`);
}
if (typeof rootModule.default !== 'function') failures.push('root default export must be createReactiveRuntime()');

if (failures.length) {
  failures.forEach((failure) => process.stderr.write(`${failure}\n`));
  process.exitCode = 1;
} else {
  process.stdout.write(`Validated ${imported} exact package entrypoints and the public root surface: OK\n`);
}
