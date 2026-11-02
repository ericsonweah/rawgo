'use strict';

import { redact } from '../internal/utils.js';

export class FrontendApplicationInspector {
  constructor(options = {}) { this.runtime = options.runtime || null; this.manifest = options.manifest || null; }
  inspect() {
    return Object.freeze(redact({
      applications: this.manifest?.definitions || [],
      routes: this.manifest?.routes || [],
      pages: this.manifest?.pages || [],
      layouts: this.manifest?.layouts || [],
      components: this.manifest?.components || [],
      hydration: this.manifest?.hydration || null,
      runtime: this.runtime?.snapshot?.() || null,
    }));
  }
}
export default FrontendApplicationInspector;
