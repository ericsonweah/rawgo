
'use strict';

export * from './HookBus.js';
export * from './PluginManager.js';

// Compatibility exports retained from the original RawNode Reactive plugin entry.
import { installRouterLink } from './router-link.js';
import { installAnimate } from './animate.js';
import { installSanitize } from './sanitize.js';
import { installForms } from './forms.js';
import { domxTransitions } from './transitions.js';
import { domxInstrument } from './instrument.js';
import { use } from '../libs/domx.js';

export {
  installRouterLink,
  installAnimate,
  installSanitize,
  installForms,
  domxTransitions,
  domxInstrument,
};

export function bootPlugins(options = {}) {
  installRouterLink();
  installAnimate();
  installSanitize();
  installForms();
  use(domxTransitions({ auto: options.autoTransitions === true }));
  const debug = options.debug === true || (
    typeof globalThis.location !== 'undefined' &&
    String(globalThis.location.search || '').includes('debug')
  );
  if (debug) use(domxInstrument());
  return true;
}
