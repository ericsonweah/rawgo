#!/usr/bin/env node
'use strict';

import { readdir } from 'node:fs/promises';
import path from 'node:path';
import { spawn } from 'node:child_process';

const root = process.cwd();
async function collect(directory, output = []) {
  for (const entry of await readdir(directory, { withFileTypes: true })) {
    const absolute = path.join(directory, entry.name);
    if (entry.isDirectory()) await collect(absolute, output);
    else if (entry.isFile() && entry.name.endsWith('.test.js') && entry.name !== 'compiler.test.js') output.push(absolute);
  }
  return output;
}
function run(args) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, args, { cwd: root, stdio: 'inherit' });
    child.once('error', reject);
    child.once('close', (code, signal) => {
      if (signal) reject(new Error(`Test process terminated by ${signal}`));
      else resolve(code ?? 1);
    });
  });
}

const files = (await collect(path.join(root, 'tests'))).sort();
if (!files.length) throw new Error('No Node test files discovered.');
const extraFlags = process.env.TEST_CONCURRENCY ? [`--test-concurrency=${process.env.TEST_CONCURRENCY}`] : [];
let code = await run(['--test', ...extraFlags, ...files]);
if (code === 0) code = await run([path.join(root, 'tests', 'compiler.test.js')]);
process.exitCode = code;
