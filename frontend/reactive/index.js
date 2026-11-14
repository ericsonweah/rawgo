'use strict';

export * from './runtime/index.js';
export * from './lifecycle/index.js';
export * from './scheduler/index.js';
export * from './assets/index.js';
export * from './security/index.js';
export * from './observability/index.js';
export * from './plugins/index.js';
export * from './pages/index.js';
export * from './components/index.js';
// Resolve the intentional modern/legacy `component` name collision explicitly.
// The root keeps the historical callable component factory while the fluent
// enterprise builder remains available as `componentBuilder()`.
export { component } from './component/createComponent.js';
export { componentBuilder, defineComponent } from './components/defineComponent.js';
export * from './router/enterprise.js';
export * from './hydration/index.js';
export * from './ssr/index.js';
export * from './diagnostics/index.js';
export * from './data/index.js';
export * from './live/index.js';
export * from './rendering/index.js';
export * from './studio/index.js';
export * from './libs/reactivity.js';

export {
  applyDirectivesTree,
  applyDirectivesToElement,
  applyDirectiveAttr,
  registerDirective,
  unregisterDirective,
  getDirective,
  hasDirective,
  disposeNode,
  disposeTree,
  compile,
  getDirectiveSchedulerPolicy,
  htmlUnsafe,
  parseAttrDescriptor,
  rbind,
  rif,
  rifLegacy,
  rlink,
  rlist,
  rlistLegacy,
  rmodel,
  rmodelLegacy,
  ron,
  rprefetch,
  rshow,
  rshowLegacy,
  setDirectiveSchedulerPolicy,
} from './directives/directives.js';

export {
  Link,
  _installNav,
  _installRouteSig,
  createRouter,
  navigate,
  preload,
  ssr,
  useParams,
  useQuery,
  useRoute,
  withTransitions,
} from './router/router.js';
export {
  hydrateBladeView,
  disposeBladeView,
  IsomorphicBladeEngine,
  hydrateIsomorphicView,
  validateBladeTemplate,
  normalizeViewHtml,
  BladeDiagnosticError,
  RAWGO_VIEW_CONTRACT_VERSION,
  PortableMoney,
  revivePortableState,
  encodePortableValue,
  renderMarkdownHtml,
  StatePrecedenceCoordinator,
  STATE_TIERS,
} from './isomorphic/hydrateBladeView.js';
export { SchemaValidator, createSchemaValidator } from './core/SchemaValidator.js';
export { installLegacyGlobals } from './compat/v1/installLegacyGlobals.js';
export { createReactiveRuntime as default } from './runtime/ReactiveRuntime.js';
