'use strict';

export class ViewStudioRuntime {
  constructor(options = {}) {
    this.base =
      String(
        options.base || '',
      ).replace(/\/+$/, '');

    this.token =
      String(options.token || '');

    this.controller =
      new AbortController();
  }

  headers() {
    return this.token
      ? {
          authorization:
            `Bearer ${this.token}`,
        }
      : {};
  }

  async request(path) {
    const response =
      await fetch(
        `${this.base}${path}`,
        {
          headers:
            this.headers(),
          signal:
            this.controller
              .signal,
          cache:
            'no-store',
          credentials:
            'same-origin',
        },
      );

    if (!response.ok) {
      throw new Error(
        `View Studio request failed with ${response.status}.`,
      );
    }

    return response.json();
  }

  doctor() {
    return this.request(
      '/api/doctor',
    );
  }

  catalog() {
    return this.request(
      '/api/catalog',
    );
  }

  manifest() {
    return this.request(
      '/api/manifest',
    );
  }

  integrations() {
    return this.request(
      '/api/integrations',
    );
  }

  close() {
    this.controller.abort();
  }
}

export default ViewStudioRuntime;
