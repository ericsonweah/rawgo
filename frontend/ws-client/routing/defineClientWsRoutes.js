'use strict';

import {
  ClientWsRouteConfigurationError,
} from './errors/ClientWsRouteError.js';

export function defineClientWsRoutes(register, options = {}) {
  if (typeof register !== 'function') {
    throw new ClientWsRouteConfigurationError(
      'defineClientWsRoutes() requires a registration callback.',
    );
  }

  return Object.freeze({
    __rawnodeClientWsRoutes: true,
    name: options.name || register.name || 'client-ws-routes',
    register,
  });
}

export default defineClientWsRoutes;
