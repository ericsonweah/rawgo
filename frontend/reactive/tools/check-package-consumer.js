#!/usr/bin/env node
/** Verifies packed archive integrity, ordinary npm install in a clean consumer, and TypeScript declarations. */
import { mkdtemp, mkdir, rm, writeFile, readFile, cp } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createHash } from 'node:crypto';
import { spawn } from 'node:child_process';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

async function run(command, args, cwd = root, optional = false) {
  return new Promise((resolve, reject) => {
    const c = spawn(command, args, {
      cwd,
      stdio: ['ignore', 'pipe', 'pipe'],
      env: {
        ...process.env,
        npm_config_audit: 'false',
        npm_config_fund: 'false',
      },
    });
    let stdout = '';
    let stderr = '';
    const timer = setTimeout(() => c.kill('SIGKILL'), 120000);
    c.stdout.on('data', (b) => { stdout += b; });
    c.stderr.on('data', (b) => { stderr += b; });
    c.once('error', (e) => {
      clearTimeout(timer);
      optional ? resolve({ unavailable: e.message }) : reject(e);
    });
    c.once('close', (status, signal) => {
      clearTimeout(timer);
      if (status === 0 || optional) resolve({ status, signal, stdout, stderr });
      else reject(new Error(`${command} ${args.join(' ')} failed (${status})\n${stdout}\n${stderr}`));
    });
  });
}

const temporary = await mkdtemp(path.join(tmpdir(), 'rawnode-reactive-consumer-'));
try {
  let tarball = process.argv[2] ? path.resolve(process.argv[2]) : null;
  if (!tarball) {
    const packed = await run('npm', [
      'pack',
      '--ignore-scripts',
      '--json',
      '--cache',
      path.join(temporary, 'npm-cache'),
      '--pack-destination',
      temporary,
    ]);
    tarball = path.join(temporary, JSON.parse(packed.stdout)[0].filename);
  }
  const sha256 = createHash('sha256').update(await readFile(tarball)).digest('hex');
  const listing = await run('tar', ['-tzf', tarball]);
  for (const entry of listing.stdout.trim().split('\n')) {
    if (!entry.startsWith('package/') || entry.split('/').includes('..')) {
      throw new Error('Unsafe package member: ' + entry);
    }
  }

  // Install via ordinary npm install in a clean external consumer project
  const consumer = path.join(temporary, 'consumer');
  await mkdir(consumer, { recursive: true });
  await writeFile(
    path.join(consumer, 'package.json'),
    JSON.stringify({ name: 'reactive-clean-consumer', private: true, type: 'module' }, null, 2)
  );
  await run(
    'npm',
    [
      'install',
      '--no-package-lock',
      '--no-audit',
      '--no-fund',
      '--cache',
      path.join(temporary, 'npm-cache'),
      tarball,
    ],
    consumer
  );

  const extracted = path.join(consumer, 'node_modules/@rawnode/reactive');
  const pkg = JSON.parse(await readFile(path.join(extracted, 'package.json'), 'utf8'));
  const manifest = JSON.parse(await readFile(path.join(extracted, 'MANIFEST.json'), 'utf8'));
  const recorded = new Map(manifest.files.map((entry) => [entry.path, entry]));
  let manifestVerified = 0;

  for (const entry of listing.stdout.trim().split('\n')) {
    const relative = entry.slice('package/'.length);
    if (!relative || relative.endsWith('/') || relative === 'MANIFEST.json') continue;
    const bytes = await readFile(path.join(extracted, relative));
    const expected = recorded.get(relative);
    if (!expected || expected.bytes !== bytes.length || expected.sha256 !== createHash('sha256').update(bytes).digest('hex')) {
      throw new Error('Package manifest mismatch: ' + relative);
    }
    manifestVerified++;
  }

  for (const field of ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies']) {
    if (Object.keys(pkg[field] || {}).length) throw new Error('Unexpected dependencies: ' + field);
  }
  if (pkg.private === true) throw new Error('Package must not have private: true for npm publication readiness.');
  if (pkg.license !== 'Apache-2.0') throw new Error(`Expected Apache-2.0 license, got ${pkg.license}`);
  if (pkg.publishConfig?.access !== 'public') throw new Error('Expected publishConfig.access === "public"');

  await writeFile(
    path.join(consumer, 'consumer.mjs'),
    `
import assert from 'node:assert/strict';
import * as api from '@rawnode/reactive';
import createRuntime from '@rawnode/reactive/server';
import {Controller,Model,Router,RadixRouter,Route,createStore} from '@rawnode/reactive/mvc';
import {createBladeSsrRenderer} from '@rawnode/reactive/isomorphic/server';
const entries=${JSON.stringify(Object.keys(pkg.exports).filter((x) => !x.includes('*') && x !== './package.json'))};
for(const key of entries)await import('@rawnode/reactive'+(key==='.'?'':key.slice(1)));
const source=api.signal(1),a=api.computed(()=>source()+1),b=api.computed(()=>a()*2);assert.equal(b(),4);source.set(3);assert.equal(b(),8);a.stop();b.stop();
const runtime=createRuntime({profile:'test',assets:{document:null}});const count=runtime.signal(3,{name:'count'});assert.equal(count(),3);assert.deepEqual(runtime.snapshotSignals(),{count:3});
const router=api.createEnterpriseRouter({runtime,routes:[api.route('/items/:id').name('items.show').build()]});assert.equal(router.url('items.show',{id:7}),'/items/7');await router.navigate('/items/8',{history:false,scroll:false});assert.equal(router.current().params.id,'8');await router.close();await runtime.close();
for(const fn of [Controller,Model,Router,RadixRouter,Route,createStore,createBladeSsrRenderer])assert.equal(typeof fn,'function');
const serialized=new api.StateSerializer().serialize({message:'</script>'});assert.ok(!serialized.includes('</script>'));
assert.equal(api.installLegacyGlobals({}, {force:true}).signal,api.signal);
console.log(JSON.stringify({exactEntries:entries.length,esm:true,primitiveGraph:true,runtime:true,routing:true,mvc:true,ssr:true}));
`
  );
  const result = await run(process.execPath, ['consumer.mjs'], consumer);

  await cp(path.join(extracted, 'tests/types'), path.join(consumer, 'types-tests'), { recursive: true });
  const tscVersion = await run(process.env.TSC || 'tsc', ['--version'], consumer, true);
  let types = { optional: true, available: !tscVersion.unavailable };
  if (types.available) {
    await writeFile(
      path.join(consumer, 'tsconfig.json'),
      JSON.stringify({
        compilerOptions: {
          target: 'ES2022',
          module: 'NodeNext',
          moduleResolution: 'NodeNext',
          strict: true,
          noEmit: true,
          skipLibCheck: false,
          lib: ['ES2022', 'DOM', 'DOM.Iterable'],
        },
        include: ['types-tests/standalone-consumer.ts'],
      })
    );
    const checked = await run(process.env.TSC || 'tsc', ['-p', 'tsconfig.json'], consumer);
    types = { ...types, version: tscVersion.stdout.trim(), passed: true, output: checked.stdout };
  }
  console.log(
    JSON.stringify(
      {
        tarball,
        sha256,
        name: pkg.name,
        version: pkg.version,
        license: pkg.license,
        publishAccess: pkg.publishConfig?.access,
        manifestVerified,
        installMethod: 'npm install',
        consumer: JSON.parse(result.stdout.trim().split('\n').at(-1)),
        dependencyFields: 'empty',
        types,
      },
      null,
      2
    )
  );
} finally {
  await rm(temporary, { recursive: true, force: true });
}
