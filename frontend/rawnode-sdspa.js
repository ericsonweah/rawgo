'use strict';

import { SdspaRuntime, bootSdspa } from './sdspa/index.js';

if (typeof document !== 'undefined' && !globalThis.__RAWNODE_SDSPA_CONFIG__) {
  const node = document.getElementById('__RAWNODE_SDSPA_CONFIG__') || document.getElementById('rn-runtime-config');
  if (node?.textContent) {
    try {
      const parsed = JSON.parse(node.textContent);
      globalThis.__RAWNODE_SDSPA_CONFIG__ = parsed?.sdspa && typeof parsed.sdspa === 'object' ? parsed.sdspa : parsed;
    }
    catch (error) {
      document.dispatchEvent(new CustomEvent('sdspa:config:error', { detail: { error } }));
    }
  }
}

const runtime = await bootSdspa();
export { SdspaRuntime, bootSdspa, runtime };
export default runtime;
