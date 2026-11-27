#!/usr/bin/env node
'use strict';

import { createHash } from 'node:crypto';
import { readFile, readdir, stat, writeFile } from 'node:fs/promises';
import path from 'node:path';

const root = process.cwd();
const output = path.join(root, 'MANIFEST.json');
const ignored = new Set(['node_modules', '.git', 'coverage', 'MANIFEST.json', '.DS_Store']);
async function walk(directory, files = []) {
  const entries = await readdir(directory, { withFileTypes: true });
  entries.sort((a, b) => a.name.localeCompare(b.name));
  for (const entry of entries) {
    if (ignored.has(entry.name)) continue;
    const absolute = path.join(directory, entry.name);
    if (entry.isDirectory()) await walk(absolute, files);
    else if (entry.isFile()) files.push(absolute);
  }
  return files;
}
const entries = [];
let totalBytes = 0;
for (const absolute of await walk(root)) {
  const contents = await readFile(absolute);
  const information = await stat(absolute);
  totalBytes += contents.byteLength;
  entries.push({
    path: path.relative(root, absolute).split(path.sep).join('/'),
    bytes: contents.byteLength,
    mode: `0${(information.mode & 0o777).toString(8)}`,
    sha256: createHash('sha256').update(contents).digest('hex'),
  });
}
const pkg = JSON.parse(await readFile(path.join(root, 'package.json'), 'utf8'));
const generatedAt = process.env.SOURCE_DATE_EPOCH
  ? new Date(Number(process.env.SOURCE_DATE_EPOCH) * 1000).toISOString()
  : '2026-10-31T00:00:00.000Z';
const manifest = {
  schemaVersion: 1,
  generatedAt,
  package: { name: pkg.name, version: pkg.version },
  fileCount: entries.length,
  totalBytes,
  hashAlgorithm: 'sha256',
  files: entries,
};
await writeFile(output, `${JSON.stringify(manifest, null, 2)}\n`);
process.stdout.write(`Manifest written: ${entries.length} files, ${totalBytes} bytes\n`);
