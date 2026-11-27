'use strict';

/** Deterministically emits the preserved legacy renderer; modern package exports remain native ESM. Importing this helper performs no writes. */
import { readFile, mkdir, writeFile, rename, rm } from 'node:fs/promises';
import { resolve, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createHash, randomUUID } from 'node:crypto';
import { parseArgs } from 'node:util';

const sourceFile = fileURLToPath(new URL('../renderer/view.js', import.meta.url));

/** @param {{ root?: string, outDir?: string }} [options] */
export async function build({ root = process.cwd(), outDir = 'dist' } = {}) {
  const destination = resolve(root, outDir);
  const outputFile = resolve(destination, 'rawnode.js');
  if (outputFile === sourceFile) throw new Error('Build output must not replace its source.');
  const source = await readFile(sourceFile);
  const packagePath = resolve(destination, 'package.json');
  let needsPackage = false;
  try {
    const existing = JSON.parse(await readFile(packagePath, 'utf8'));
    if (existing.type !== 'module') throw new Error('The build output package.json must declare type: module.');
  } catch (error) {
    if (error.code !== 'ENOENT') throw error;
    needsPackage = true;
  }
  await mkdir(destination, { recursive: true });
  if (needsPackage) await writeFile(packagePath, '{"private":true,"type":"module"}\n', { flag: 'wx' });
  const temporary = resolve(dirname(outputFile), `.rawnode-${randomUUID()}.tmp`);
  try {
    await writeFile(temporary, source, { flag: 'wx' });
    await rename(temporary, outputFile);
  } finally { await rm(temporary, { force: true }); }
  return Object.freeze({ sourceFile, outputFile, bytes: source.length, sha256: createHash('sha256').update(source).digest('hex') });
}

const isMain = process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isMain) {
  try {
    const { values } = parseArgs({ options: { root: { type: 'string' }, out: { type: 'string' }, help: { type: 'boolean' } } });
    if (values.help) console.log('node scripts/build.js [--root PROJECT] [--out DIRECTORY]\nEmits the preserved legacy renderer as rawnode.js. Modern exports remain native ESM.');
    else console.log(JSON.stringify(await build({ root: values.root, outDir: values.out }), null, 2));
  } catch (error) {
    console.error(`[reactive:build] ${error.message}`);
    process.exitCode = 1;
  }
}
