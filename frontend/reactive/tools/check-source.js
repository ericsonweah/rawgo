#!/usr/bin/env node
'use strict';

import { access, readFile, readdir } from 'node:fs/promises';
import path from 'node:path';
import { spawn } from 'node:child_process';
import { pathToFileURL } from 'node:url';

const root = process.cwd();
const ignored = new Set(['node_modules', '.git', 'coverage', '.cache']);
const extensions = new Set(['.js', '.mjs']);

async function walk(directory, output = []) {
  for (const entry of await readdir(directory, { withFileTypes: true })) {
    if (ignored.has(entry.name)) continue;
    const absolute = path.join(directory, entry.name);
    if (entry.isDirectory()) await walk(absolute, output);
    else if (entry.isFile() && extensions.has(path.extname(entry.name))) output.push(absolute);
  }
  return output;
}

function parseModules(files) {
  return new Promise((resolve, reject) => {
    const parser = path.join(root, 'tools', 'check-source-parser.js');
    const child = spawn(process.execPath, ['--experimental-vm-modules', parser], {
      cwd: root,
      stdio: ['pipe', 'pipe', 'pipe'],
    });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk) => { stdout += chunk; });
    child.stderr.on('data', (chunk) => { stderr += chunk; });
    child.once('error', reject);
    child.once('close', (code) => {
      if (code !== 0) return reject(new Error(stderr || `Source parser exited with ${code}`));
      try { resolve(JSON.parse(stdout)); }
      catch (error) { reject(new Error(`Could not parse source-check output: ${error.message}\n${stdout}\n${stderr}`)); }
    });
    child.stdin.end(JSON.stringify(files));
  });
}

function dynamicLiteralImports(source) {
  const output = [];
  let index = 0;
  const length = source.length;
  const isId = (char) => /[A-Za-z0-9_$]/.test(char || '');

  while (index < length) {
    const char = source[index];
    const next = source[index + 1];

    if (char === '/' && next === '/') {
      index += 2;
      while (index < length && source[index] !== '\n') index++;
      continue;
    }
    if (char === '/' && next === '*') {
      index += 2;
      while (index < length && !(source[index] === '*' && source[index + 1] === '/')) index++;
      index += 2;
      continue;
    }
    if (char === '"' || char === "'" || char === '`') {
      const quote = char;
      index++;
      while (index < length) {
        if (source[index] === '\\') { index += 2; continue; }
        if (source[index] === quote) { index++; break; }
        index++;
      }
      continue;
    }

    if (source.startsWith('import', index) && !isId(source[index - 1]) && !isId(source[index + 6])) {
      let cursor = index + 6;
      while (/\s/.test(source[cursor] || '')) cursor++;
      if (source[cursor] !== '(') { index += 6; continue; }
      cursor++;
      while (/\s/.test(source[cursor] || '')) cursor++;
      const quote = source[cursor];
      if (quote !== '"' && quote !== "'") { index += 6; continue; }
      cursor++;
      let value = '';
      while (cursor < length && source[cursor] !== quote) {
        if (source[cursor] === '\\') {
          cursor++;
          value += source[cursor] || '';
          cursor++;
          continue;
        }
        value += source[cursor++];
      }
      if (source[cursor] === quote) output.push(value);
      index = cursor + 1;
      continue;
    }

    index++;
  }
  return output;
}

async function exists(file) {
  try { await access(file); return true; } catch { return false; }
}

async function resolveRelative(importer, specifier) {
  if (!specifier.startsWith('.')) return true;
  const clean = specifier.split(/[?#]/, 1)[0];
  const base = path.resolve(path.dirname(importer), clean);
  const candidates = path.extname(base)
    ? [base]
    : [base, `${base}.js`, `${base}.mjs`, path.join(base, 'index.js'), path.join(base, 'index.mjs')];
  for (const candidate of candidates) if (await exists(candidate)) return true;
  return false;
}

const files = (await walk(root)).sort();
const parsed = await parseModules(files);
const failures = [];

for (const result of parsed) {
  if (result.error) {
    failures.push({ type: 'syntax', file: result.file, message: result.error });
    continue;
  }
  const source = await readFile(result.file, 'utf8');
  const imports = [...result.staticImports, ...dynamicLiteralImports(source)];
  for (const specifier of imports) {
    if (!(await resolveRelative(result.file, specifier))) {
      failures.push({ type: 'import', file: result.file, specifier, message: 'Relative import target does not exist.' });
    }
  }
}

try {
  await import(`${pathToFileURL(path.join(root, 'index.js')).href}?source-check=${Date.now()}`);
} catch (error) {
  failures.push({ type: 'entrypoint', file: path.join(root, 'index.js'), message: error?.stack || error?.message || String(error) });
}

if (failures.length) {
  for (const failure of failures) {
    process.stderr.write(`${failure.type}: ${path.relative(root, failure.file)}${failure.specifier ? ` -> ${failure.specifier}` : ''}\n${failure.message || ''}\n`);
  }
  process.exitCode = 1;
} else {
  process.stdout.write(`Checked ${files.length} JavaScript modules, relative imports, and the package entrypoint: OK\n`);
}
