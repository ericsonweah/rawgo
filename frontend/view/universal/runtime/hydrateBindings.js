'use strict';

import { UniversalViewHydrationError } from '../errors/UniversalViewBrowserError.js';
import { emit } from '../support/safe.js';
import { HydrationMarkerScanner } from './HydrationMarkerScanner.js';

function asString(value) { return value == null ? '' : String(value); }

function clearRange(start, end, ownership, root) {
  let node = start.nextSibling;
  while (node && node !== end) {
    const next = node.nextSibling;
    if (ownership?.canMutate(node, 'view', root) !== false) node.remove();
    node = next;
  }
}

function replaceRange(range, value, context) {
  const { root, ownership, trustedTypesPolicy, allowRawHtml } = context;
  if (ownership?.canMutate(range.start, 'view', root) === false) return false;
  if (ownership?.canMutate(range.end, 'view', root) === false) return false;
  if (!allowRawHtml && !trustedTypesPolicy) {
    throw new UniversalViewHydrationError('Reactive raw HTML update requires a Trusted Types policy or explicit raw HTML capability.', { code: 'UNIVERSAL_VIEW_RAW_HTML_DENIED' });
  }
  clearRange(range.start, range.end, ownership, root);
  const document = range.end.ownerDocument || globalThis.document;
  const template = document.createElement('template');
  const html = trustedTypesPolicy?.createHTML ? trustedTypesPolicy.createHTML(asString(value)) : asString(value);
  template.innerHTML = html;
  range.end.parentNode?.insertBefore(template.content, range.end);
  return true;
}

function normalizeBindings(input) {
  if (Array.isArray(input)) {
    const normalized = { textExprs: Object.create(null), htmlExprs: Object.create(null), eventFns: Object.create(null), bindFns: Object.create(null), modelFns: Object.create(null) };
    for (const binding of input) {
      if (binding?.kind === 't') normalized.textExprs[binding.id] = binding.get;
      else if (binding?.kind === 'h') normalized.htmlExprs[binding.id] = binding.get;
    }
    return normalized;
  }
  return {
    textExprs: input?.textExprs || Object.create(null),
    htmlExprs: input?.htmlExprs || Object.create(null),
    eventFns: input?.eventFns || Object.create(null),
    bindFns: input?.bindFns || Object.create(null),
    modelFns: input?.modelFns || Object.create(null),
  };
}

export function createReactiveContext(publicState = {}, Reactive = null, extras = {}) {
  const reactive = Reactive?.reactive || Reactive?.default?.reactive;
  const state = typeof reactive === 'function' ? reactive(publicState || {}) : publicState || {};
  for (const [key, value] of Object.entries(extras || {})) {
    try { Object.defineProperty(state, key, { configurable: true, enumerable: false, writable: true, value }); }
    catch { state[key] = value; }
  }
  if (!Object.prototype.hasOwnProperty.call(state, '$state')) {
    try { Object.defineProperty(state, '$state', { configurable: true, enumerable: false, writable: false, value: state }); }
    catch {}
  }
  return state;
}

function installGeneratedBindings(ctx, bindings) {
  for (const [key, fn] of Object.entries(bindings.eventFns)) ctx[key] = ($event, $el) => fn(ctx, $event, $el);
  for (const [key, fn] of Object.entries(bindings.bindFns)) ctx[key] = () => fn(ctx);
  for (const [key, fn] of Object.entries(bindings.modelFns)) {
    try { ctx[key] = fn(ctx); }
    catch { ctx[key] = () => fn(ctx); }
  }
  return ctx;
}

function bindOwnedDirectives(root, ctx, directives, ownership, scope) {
  if (!directives) return 0;
  const applyOne = directives.applyDirectivesToElement;
  if (typeof applyOne !== 'function') {
    if (typeof directives.applyDirectivesTree === 'function') {
      scope.own(directives.applyDirectivesTree(root, ctx), { label: 'reactive-directives' });
      return 1;
    }
    return 0;
  }
  const candidates = [];
  if (root.nodeType === 1 && [...(root.attributes || [])].some((attribute) => attribute.name?.startsWith('r-'))) candidates.push(root);
  for (const element of root.querySelectorAll?.('*') || []) {
    if (![...(element.attributes || [])].some((attribute) => attribute.name?.startsWith('r-'))) continue;
    if (ownership?.canMutate(element, 'view', root) === false) continue;
    candidates.push(element);
  }
  for (const element of candidates) scope.own(applyOne(element, ctx, { owner: 'view', scope }), { label: `directive:${element.tagName?.toLowerCase?.() || 'node'}` });
  return candidates.length;
}

export function hydrateBindings(root, inputBindings, ctx, options = {}) {
  const scope = options.scope;
  if (!scope) throw new UniversalViewHydrationError('Hydration scope is required.', { code: 'UNIVERSAL_VIEW_SCOPE_REQUIRED' });
  const bindings = normalizeBindings(inputBindings);
  installGeneratedBindings(ctx, bindings);
  const scanner = options.scanner || new HydrationMarkerScanner({
    strict: options.strictMarkers === true,
    maxMarkers: options.maxMarkers,
    canMutate: (start, end) => (
      options.ownership?.canMutate(start, 'view', root) !== false
      && options.ownership?.canMutate(end, 'view', root) !== false
    ),
  });
  const parts = scanner.scan(root);
  let textBound = 0;
  let htmlBound = 0;

  for (const [id, getter] of Object.entries(bindings.textExprs)) {
    const node = parts.textParts.get(Number(id)) || parts.textParts.get(id);
    if (!node || typeof getter !== 'function') continue;
    let initialized = false;
    let previous;
    scope.effect(options.Reactive, () => {
      const value = asString(getter(ctx));
      if (!initialized || value !== previous) {
        if (options.ownership?.canMutate(node, 'view', root) !== false) node.nodeValue = value;
        previous = value;
        initialized = true;
      }
    }, { label: `text:${id}` });
    textBound++;
  }

  for (const [id, getter] of Object.entries(bindings.htmlExprs)) {
    const range = parts.htmlParts.get(Number(id)) || parts.htmlParts.get(id);
    if (!range || typeof getter !== 'function') continue;
    let initialized = false;
    let previous;
    scope.effect(options.Reactive, () => {
      const value = asString(getter(ctx));
      if (!initialized || value !== previous) {
        replaceRange(range, value, {
          root,
          ownership: options.ownership,
          trustedTypesPolicy: options.trustedTypesPolicy,
          allowRawHtml: options.allowRawHtml === true,
        });
        previous = value;
        initialized = true;
      }
    }, { label: `html:${id}` });
    htmlBound++;
  }

  const directivesBound = bindOwnedDirectives(root, ctx, options.directives, options.ownership, scope);
  const report = { textBound, htmlBound, directivesBound, textParts: parts.textParts, htmlParts: parts.htmlParts, markers: parts.markers, mismatches: parts.mismatches };
  emit(root, 'rawnode:view:hydrated-bindings', report);
  return report;
}

export default hydrateBindings;
