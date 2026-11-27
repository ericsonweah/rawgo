'use strict';

import { safeUrl, setPath } from '../shared/safe.js';

const BLOCKED_ATTRIBUTES = new Set(['srcdoc']);
const BLOCKED_ATTRIBUTE_PREFIX = /^on/i;

export function registerLiveCommandBuiltins(registry, services = {}) {
  const register = (name, handler, description) => registry.register(name, handler, { description });

  register('class.add', ({ target, payload }) => mutateClasses(target, payload, 'add'), 'Add bounded CSS classes.');
  register('class.remove', ({ target, payload }) => mutateClasses(target, payload, 'remove'), 'Remove bounded CSS classes.');
  register('class.toggle', ({ target, payload }) => mutateClasses(target, payload, 'toggle'), 'Toggle a CSS class.');
  register('attribute.set', ({ target, payload }) => {
    const name = String(payload.name || '');
    assertAttribute(name);
    target?.setAttribute?.(name, String(payload.value ?? ''));
    return true;
  }, 'Set a safe attribute.');
  register('attribute.remove', ({ target, payload }) => { const name = String(payload.name || ''); assertAttribute(name); target?.removeAttribute?.(name); return true; }, 'Remove a safe attribute.');
  register('show', ({ target }) => { if (target) { target.hidden = false; target.removeAttribute?.('aria-hidden'); } return true; }, 'Show a target.');
  register('hide', ({ target }) => { if (target) { target.hidden = true; target.setAttribute?.('aria-hidden', 'true'); } return true; }, 'Hide a target.');
  register('focus', ({ target, payload }) => { target?.focus?.({ preventScroll: payload.preventScroll !== false }); return true; }, 'Focus a target.');
  register('blur', ({ target }) => { target?.blur?.(); return true; }, 'Blur a target.');
  register('select', ({ target, payload }) => {
    if (target?.select) target.select();
    else if (target?.setSelectionRange) target.setSelectionRange(Number(payload.start) || 0, Number(payload.end ?? payload.start) || 0);
    return true;
  }, 'Select target text.');
  register('scroll', ({ target, payload }) => {
    if (payload.intoView !== false && target?.scrollIntoView) target.scrollIntoView({ behavior: payload.behavior || 'auto', block: payload.block || 'nearest', inline: payload.inline || 'nearest' });
    else target?.scrollTo?.({ top: Number(payload.top) || 0, left: Number(payload.left) || 0, behavior: payload.behavior || 'auto' });
    return true;
  }, 'Scroll a target.');
  register('event.dispatch', ({ target, payload }) => {
    const name = String(payload.name || payload.event || '');
    if (!/^[a-z][a-z0-9:._-]{0,127}$/i.test(name)) throw Object.assign(new Error('Invalid event name.'), { code: 'LIVE_COMMAND_EVENT_INVALID' });
    target?.dispatchEvent?.(new CustomEvent(name, { bubbles: payload.bubbles !== false, cancelable: payload.cancelable === true, detail: payload.detail }));
    return true;
  }, 'Dispatch a CustomEvent.');
  register('history.push', ({ payload }) => { const url = safeUrl(payload.url, { sameOrigin: true }); history.pushState(payload.state || null, '', url.pathname + url.search + url.hash); return true; }, 'Push same-origin history.');
  register('history.replace', ({ payload }) => { const url = safeUrl(payload.url, { sameOrigin: true }); history.replaceState(payload.state || null, '', url.pathname + url.search + url.hash); return true; }, 'Replace same-origin history.');
  register('navigate', ({ payload }) => {
    const url = safeUrl(payload.url, { sameOrigin: payload.sameOrigin !== false });
    if (services.engine?.navigate && payload.live !== false) return services.engine.navigate(url.pathname + url.search + url.hash, payload.options || {});
    globalThis.location.assign(url.href);
    return true;
  }, 'Navigate safely.');
  register('reactive.set', async ({ payload, componentId }) => await services.reactive?.setLocalState?.(componentId, payload.path, payload.value), 'Update local Reactive state.');
  register('live.action', ({ payload, root }) => services.engine?.call?.(root || payload.component, payload.action, payload.params || [], payload.options || {}), 'Dispatch a declared Live action.');
  register('transition.run', ({ target, payload, signal }) => services.transitions?.run?.(target, payload.phase || 'enter', { ...payload, signal }), 'Run a named transition.');

  return registry;
}

function mutateClasses(target, payload, operation) {
  if (!target?.classList) return false;
  const values = Array.isArray(payload.classes) ? payload.classes : String(payload.class || payload.value || '').split(/\s+/);
  for (const value of values.filter(Boolean).slice(0, 64)) target.classList[operation](String(value), payload.force);
  return true;
}
function assertAttribute(name) {
  if (!/^[a-z_:][a-z0-9:._-]{0,127}$/i.test(name) || BLOCKED_ATTRIBUTES.has(name.toLowerCase()) || BLOCKED_ATTRIBUTE_PREFIX.test(name)) {
    throw Object.assign(new Error(`Attribute is not allowed: ${name}`), { code: 'LIVE_COMMAND_ATTRIBUTE_DENIED' });
  }
}

export default registerLiveCommandBuiltins;
