#!/usr/bin/env node
'use strict';

import { spawn } from 'node:child_process';
const child = spawn(process.env.TSC || 'tsc', ['-p', 'tsconfig.types.json'], {
  cwd: process.cwd(),
  stdio: 'inherit',
  shell: process.platform === 'win32',
});
child.once('error', (error) => {
  process.stderr.write(`${error?.stack || error}\n`);
  process.exitCode = 1;
});
child.once('close', (code) => {
  if (code === 0) process.stdout.write('Type declarations and strict consumer: OK\n');
  process.exitCode = code ?? 1;
});
