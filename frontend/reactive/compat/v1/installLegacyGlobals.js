
'use strict';

import * as Reactivity from '../../libs/reactivity.js';
import * as Directives from '../../directives/directives.js';
import * as Router from '../../router/router.js';
import * as Components from '../../component/component.js';

export function installLegacyGlobals(target = globalThis, options = {}) {
  const facade = { ...Components, ...Directives, ...Reactivity, Router };
  if (options.force || !target.RawnodeReactive) target.RawnodeReactive = facade;
  if (options.force || !target.RawNodeReactive) target.RawNodeReactive = facade;
  if (options.router !== false && (options.force || !target.RawnodeRouter)) target.RawnodeRouter = Router;
  if (options.components !== false && (options.force || !target.RawnodeComponents)) target.RawnodeComponents = Components;
  return facade;
}
export default installLegacyGlobals;
