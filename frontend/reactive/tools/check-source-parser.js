#!/usr/bin/env node
'use strict';

import { readFile } from 'node:fs/promises';
import vm from 'node:vm';

let input = '';
for await (const chunk of process.stdin) input += chunk;
const files = JSON.parse(input || '[]');
const results = [];

for (const file of files) {
  try {
    let source = await readFile(file, 'utf8');
    if (source.startsWith('#!')) source = source.replace(/^#![^\n]*(?:\n|$)/, '\n');
    const module = new vm.SourceTextModule(source, { identifier: file });
    results.push({ file, staticImports: module.dependencySpecifiers || [] });
  } catch (error) {
    results.push({ file, error: error?.message || String(error), stack: error?.stack || null });
  }
}

process.stdout.write(JSON.stringify(results));
