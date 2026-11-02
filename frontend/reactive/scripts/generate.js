'use strict';

/** Opt-in native static generation. Route and render functions are trusted application code. */
import { readFile, mkdir, writeFile, rename, rm } from 'node:fs/promises';
import { resolve, dirname, relative, isAbsolute } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { randomUUID, createHash } from 'node:crypto';
import { parseArgs } from 'node:util';
import { renderToString } from '../renderer/view.js';

function routeFile(route) {
  if (typeof route !== 'string' || !route.startsWith('/') || /[\\?#\u0000-\u001f]/.test(route)) {
    throw new TypeError(`Static route must be an absolute URL pathname: ${String(route)}`);
  }
  let decoded;
  try { decoded = decodeURIComponent(route); } catch { throw new TypeError(`Invalid route encoding: ${route}`); }
  if (/[\\?#\u0000-\u001f]/.test(decoded) || decoded.split('/').some((part) => part === '.' || part === '..')) {
    throw new TypeError(`Unsafe static route: ${route}`);
  }
  if (/%2f/i.test(route)) throw new TypeError(`Encoded path separators are not supported: ${route}`);
  const normalized = decoded.replace(/\/{2,}/g, '/').replace(/\/$/, '') || '/';
  return normalized === '/' ? 'index.html' : `${normalized.slice(1)}.html`;
}

/**
 * @param {{routes: Record<string, unknown>|Map<string, unknown>, template?: string,
 * templatePath?: string, root?: string, outDir: string, marker?: string,
 * render?: (component: unknown, route: string) => unknown|Promise<unknown>}} options
 */
export async function generate({ routes, template, templatePath, root = process.cwd(), outDir, marker = '<div id="app"></div>', render = renderToString } = {}) {
  if (!outDir) throw new TypeError('Static generation requires an explicit outDir.');
  if (!routes || typeof routes !== 'object' || (Array.isArray(routes) && routes.length !== 0)) throw new TypeError('routes must be an object or Map of URL pathname to component; only an empty legacy array manifest is accepted.');
  if (typeof render !== 'function') throw new TypeError('render must be a function.');
  if (typeof marker !== 'string' || !marker) throw new TypeError('marker must be a nonempty string.');
  const shell = template === undefined ? await readFile(resolve(root, templatePath || 'index.html'), 'utf8') : String(template);
  if (!shell.includes(marker)) throw new Error('The template does not contain the configured application marker.');
  const destination = resolve(root, outDir);
  const entries = routes instanceof Map ? [...routes] : Object.entries(routes);
  const seen = new Set();
  const plan = entries.filter(([route]) => route !== '404').map(([route, component]) => {
    const file = routeFile(route);
    const outputFile = resolve(destination, file);
    const containment = relative(destination, outputFile);
    if (containment.startsWith('..') || isAbsolute(containment)) throw new Error(`Route escapes output directory: ${route}`);
    if (seen.has(outputFile)) throw new Error(`Routes resolve to the same output file: ${route}`);
    seen.add(outputFile);
    return { route, component, outputFile };
  });
  // Render the complete plan before writing: a bad route/render cannot leave a partial site.
  const rendered = [];
  for (const item of plan) {
    const value = await render(item.component, item.route);
    const html = value && typeof value === 'object' && typeof value.html === 'string' ? value.html : String(value ?? '');
    const page = shell.replace(marker, () => `<div id="app">${html}</div>`);
    rendered.push({ ...item, page });
  }
  const files = [];
  for (const { route, outputFile, page } of rendered) {
    await mkdir(dirname(outputFile), { recursive: true });
    const temporary = resolve(dirname(outputFile), `.rawnode-${randomUUID()}.tmp`);
    try {
      await writeFile(temporary, page, { flag: 'wx' });
      await rename(temporary, outputFile);
    } finally { await rm(temporary, { force: true }); }
    files.push(Object.freeze({ route, outputFile, bytes: Buffer.byteLength(page), sha256: createHash('sha256').update(page).digest('hex') }));
  }
  return Object.freeze({ outDir: destination, files: Object.freeze(files) });
}

const isMain = process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isMain) {
  try {
    const { values } = parseArgs({ options: { root: { type: 'string' }, routes: { type: 'string' }, template: { type: 'string' }, out: { type: 'string' }, help: { type: 'boolean' } } });
    if (values.help) console.log('node scripts/generate.js --routes ROUTES.mjs --template index.html --out DIRECTORY [--root PROJECT]\nRoute module must export a routes object/Map (or default); optional render(component, route) is supported.');
    else {
      if (!values.routes || !values.out) throw new TypeError('--routes and --out are required.');
      const root = resolve(values.root || process.cwd());
      const routeModule = await import(pathToFileURL(resolve(root, values.routes)).href);
      console.log(JSON.stringify(await generate({ root, routes: routeModule.routes ?? routeModule.default, render: routeModule.render, templatePath: values.template, outDir: values.out }), null, 2));
    }
  } catch (error) {
    console.error(`[reactive:generate] ${error.message}`);
    process.exitCode = 1;
  }
}
