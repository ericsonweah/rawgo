'use strict';

export class ComponentInspector {
  constructor(runtime) {
    this.runtime = runtime;
  }

  async all() {
    const catalog =
      await this.runtime.catalog();

    return (
      catalog.definitions
      || []
    ).filter(
      (entry) => (
        entry.kind
        === 'component'
      ),
    );
  }
}

export default ComponentInspector;
