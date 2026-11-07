#!/usr/bin/env node
'use strict';

import { access, readFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const pkg = JSON.parse(await readFile(path.join(root, 'package.json'), 'utf8'));
const fields = ['dependencies', 'devDependencies', 'optionalDependencies', 'peerDependencies', 'bundledDependencies'];
const violations = fields.filter((field) => pkg[field] && Object.keys(pkg[field]).length > 0);

let hasNodeModules = false;
try {
  await access(path.join(root, 'node_modules'));
  hasNodeModules = true;
} catch {
  hasNodeModules = false;
}

if (violations.length || hasNodeModules) {
  if (violations.length) {
    process.stderr.write(`@rawgo/frontend zero-dependency contract violated by: ${violations.join(', ')}\n`);
  }
  if (hasNodeModules) {
    process.stderr.write('@rawgo/frontend zero-dependency contract violated by presence of node_modules\n');
  }
  process.exitCode = 2;
} else {
  process.stdout.write('@rawgo/frontend zero-dependency contract: OK\n');
}
