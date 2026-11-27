// resources/assets/js/live/ui/LiveLoadingState.js
'use strict';

export const LIVE_AUTO_DISABLED_ATTR = 'data-rn-live-auto-disabled';
export const LIVE_AUTO_DISABLED_COUNT_ATTR = 'data-rn-live-auto-disabled-count';

const DISABLEABLE_TAGS = new Set(['BUTTON', 'INPUT', 'SELECT', 'TEXTAREA']);

/**
 * Disable only controls owned by RawNode Live loading state.
 * Controls that were disabled by the application remain untouched.
 */
export function setLiveTargetDisabled(target, disabled) {
  if (!target || !DISABLEABLE_TAGS.has(String(target.tagName || '').toUpperCase())) return false;

  if (disabled) {
    const managed = hasAttribute(target, LIVE_AUTO_DISABLED_ATTR);
    if (!managed && hasAttribute(target, 'disabled')) return false;

    const count = managed
      ? Math.max(0, Number(getAttribute(target, LIVE_AUTO_DISABLED_COUNT_ATTR)) || 0) + 1
      : 1;
    setAttribute(target, LIVE_AUTO_DISABLED_ATTR, 'true');
    setAttribute(target, LIVE_AUTO_DISABLED_COUNT_ATTR, String(count));
    setAttribute(target, 'disabled', 'disabled');
    return true;
  }

  if (!hasAttribute(target, LIVE_AUTO_DISABLED_ATTR)) return false;
  const count = Math.max(1, Number(getAttribute(target, LIVE_AUTO_DISABLED_COUNT_ATTR)) || 1) - 1;
  if (count > 0) {
    setAttribute(target, LIVE_AUTO_DISABLED_COUNT_ATTR, String(count));
    return true;
  }

  removeAttribute(target, 'disabled');
  removeAttribute(target, LIVE_AUTO_DISABLED_ATTR);
  removeAttribute(target, LIVE_AUTO_DISABLED_COUNT_ATTR);
  return true;
}

/** Remove every loading-owned disabled marker below a component boundary. */
export function clearLiveAutoDisabledTargets(root) {
  if (!root) return 0;
  const targets = [];
  if (hasAttribute(root, LIVE_AUTO_DISABLED_ATTR)) targets.push(root);
  if (typeof root.querySelectorAll === 'function') {
    for (const target of root.querySelectorAll(`[${LIVE_AUTO_DISABLED_ATTR}]`)) targets.push(target);
  }

  let cleared = 0;
  for (const target of new Set(targets)) {
    if (!hasAttribute(target, LIVE_AUTO_DISABLED_ATTR)) continue;
    removeAttribute(target, 'disabled');
    removeAttribute(target, LIVE_AUTO_DISABLED_ATTR);
    removeAttribute(target, LIVE_AUTO_DISABLED_COUNT_ATTR);
    cleared++;
  }
  return cleared;
}

function hasAttribute(target, name) {
  try { return target.hasAttribute?.(name) === true; }
  catch { return false; }
}

function getAttribute(target, name) {
  try { return target.getAttribute?.(name); }
  catch { return null; }
}

function setAttribute(target, name, value) {
  try { target.setAttribute?.(name, value); }
  catch {}
}

function removeAttribute(target, name) {
  try { target.removeAttribute?.(name); }
  catch {}
}
