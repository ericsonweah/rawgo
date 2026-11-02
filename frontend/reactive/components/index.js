
'use strict';
export * from './ComponentDefinition.js';
export * from './ComponentBuilder.js';
export * from './ComponentInstance.js';
export * from './ComponentRegistry.js';
export * from './ErrorBoundary.js';
export * from './SuspenseBoundary.js';
export * from './KeepAlive.js';
export * from './Portal.js';
export { createComponent, createApp } from '../component/createComponent.js';
export { mount as mountLegacy, slot } from '../component/index.js';
export { defineWebComponent, defineBladeComponent, defineWebComponents, getWebComponent, hydrateWebComponents, createWebComponentClass } from '../component/webComponent.js';

import { ComponentInstance } from './ComponentInstance.js';
export async function mountEnterprise(definition, target, props = {}, options = {}) { const instance = new ComponentInstance(definition, options); return instance.mount(target, props, options.slots || {}); }
