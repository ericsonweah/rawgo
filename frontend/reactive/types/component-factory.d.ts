/** Exact types for component/createComponent.js. */
export { createComponent, component } from './component.js';
import type { LegacyComponentDefinition, LegacyComponentFactory } from './component.js';
export function createApp<Props = Record<string, unknown>>(definition: LegacyComponentDefinition<Props>): LegacyComponentFactory<Props>;
