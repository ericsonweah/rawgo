'use strict';

export class ViewInspector {
  constructor(runtime) {
    this.runtime = runtime;
  }

  async inspect(id) {
    const catalog =
      await this.runtime.catalog();

    return (
      catalog.definitions
      || []
    ).find(
      (entry) => (
        entry.id === id
      ),
    ) || null;
  }
}

export default ViewInspector;
