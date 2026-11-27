'use strict';

import { createUniversalViewRuntime } from './index.js';

const existing = globalThis.RawNode?.view;
export const runtime = existing?.start && existing?.scan
  ? existing
  : createUniversalViewRuntime(globalThis.RawNodeUniversalViewConfig || {});

function start() {
  runtime.start(globalThis.document).catch((error) => runtime.reportError(error, { phase: 'boot' }));
}

if (typeof document !== 'undefined') {
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start, { once: true });
  else queueMicrotask(start);
}

export default runtime;
