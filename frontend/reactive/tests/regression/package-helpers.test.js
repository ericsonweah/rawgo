import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import { spawnSync } from 'node:child_process';
import { build } from '../../scripts/build.js';
import { generate } from '../../scripts/generate.js';

async function fixture(t) {
  const root = await mkdtemp(join(tmpdir(), 'rawnode-package-helpers-'));
  t.after(() => rm(root, { recursive: true, force: true }));
  return root;
}

test('legacy build emits deterministic independently importable ESM from retained source', async (t) => {
  const root = await fixture(t);
  const first = await build({ root, outDir: 'one' });
  const second = await build({ root, outDir: 'two' });
  assert.equal(first.sha256, second.sha256);
  assert.deepEqual(await readFile(first.outputFile), await readFile(first.sourceFile));
  const runtime = await import(pathToFileURL(first.outputFile));
  assert.equal(typeof runtime.createSignal, 'function');
  assert.equal(runtime.renderToString(() => runtime.html`<h1>${'Ready'}</h1>`), '<h1>Ready</h1>');
});

test('SSG supports async renderers, nested routes and literal replacement characters', async (t) => {
  const root = await fixture(t);
  const result = await generate({ root, outDir: 'site', template: '<main><div id="app"></div></main>', routes: { '/': 1, '/docs/start': 2, '404': 3 }, render: async (value) => ({ html: `<p>${value} $&</p>` }) });
  assert.equal(result.files.length, 2);
  assert.equal(await readFile(join(root, 'site/docs/start.html'), 'utf8'), '<main><div id="app"><p>2 $&</p></div></main>');
});

test('SSG preserves the empty legacy array manifest but rejects populated arrays', async (t) => {
  const root = await fixture(t);
  const result = await generate({ root, outDir: 'site', template: '<div id="app"></div>', routes: [] });
  assert.deepEqual(result.files, []);
  await assert.rejects(generate({ root, outDir: 'site', template: '<div id="app"></div>', routes: [() => 'bad'] }), /empty legacy array/);
});

test('SSG validates all paths and collisions before filesystem writes', async (t) => {
  const root = await fixture(t);
  for (const route of ['/../escape', '/a/../../escape', '/%2e%2e/escape', '/a%2fb', '/x?key=1', '/x\\y']) {
    await assert.rejects(generate({ root, outDir: 'site', template: '<div id="app"></div>', routes: { '/': () => 'ok', [route]: () => 'bad' } }));
  }
  await assert.rejects(generate({ root, outDir: 'site', template: '<div id="app"></div>', routes: { '/index': () => 'a', '/': () => 'b' } }), /same output/);
  assert.deepEqual(await readdir(root), []);
});

test('native SSG CLI requires an explicit routes module and awaits its renderer', async (t) => {
  const root = await fixture(t);
  const script = new URL('../../scripts/generate.js', import.meta.url);
  const missing = spawnSync(process.execPath, [script.pathname], { cwd: root, encoding: 'utf8' });
  assert.equal(missing.status, 1);
  assert.match(missing.stderr, /--routes and --out/);
  await writeFile(join(root, 'routes.mjs'), 'export const routes = {"/": () => "ignored"}; export async function render() { return "<h2>CLI</h2>"; }');
  await writeFile(join(root, 'shell.html'), '<div id="app"></div>');
  const cli = spawnSync(process.execPath, [script.pathname, '--routes', 'routes.mjs', '--template', 'shell.html', '--out', 'site'], { cwd: root, encoding: 'utf8' });
  assert.equal(cli.status, 0, cli.stderr);
  assert.equal(await readFile(join(root, 'site/index.html'), 'utf8'), '<div id="app"><h2>CLI</h2></div>');
  await assert.rejects(generate({ root, outDir: 'bad', routes: {}, template: '<body></body>' }), /marker/);
});
