/** Exact types for the original component/component.js aggregate, whose mount differs from ./component. */
export { createComponent, component, html, createWebComponentClass, defineBladeComponent, defineWebComponent, defineWebComponents, getWebComponent, hydrateWebComponents } from './component.js';
export { signal, computed, effect, batch, onCleanup } from './reactivity.js';
import type { LegacyComponentFactory, LegacyCallableComponent } from './component.js';
export interface CooperativeMountHandle {
  root: Element; context: Record<string, unknown>;
  dispose(): Promise<void>; rerender(): Promise<void>; setProps(patch: Record<string, unknown>): Promise<void>;
  plugin(plugin: Record<string, unknown>): () => void; on(name: string, listener: Function): () => void;
}
export function mount(factory: LegacyComponentFactory | LegacyCallableComponent, target: Element | string, options?: Record<string, unknown>): CooperativeMountHandle;
export function unmount(target: CooperativeMountHandle | Element | string): Promise<void>;
export function slot(component: unknown, props?: Record<string, unknown>, slots?: Record<string, unknown>): HTMLElement;
export function h(tag: string, props?: Record<string, unknown>, ...children: unknown[]): Element;
export function compileAll(root: Node, context?: Record<string, unknown>, router?: unknown): unknown;
export function bind<T>(source: T | (() => T)): () => T;
export function classMap<T>(value: T): T | Record<string, never>;
export function styleMap<T>(value: T): T | Record<string, never>;
export function styleScope(css: string, options?: Record<string, unknown>): unknown;
export function registerPlugin(plugin: Record<string, unknown>): unknown;
export function usePlugin(plugin: Record<string, unknown> | Array<Record<string, unknown>>): () => void;
export function renderToString(view: unknown, options?: Record<string, unknown>): { html: string; head?: string; css?: string; data?: Record<string, unknown> };
export function renderWebComponentToString(tag: string, innerHTML?: string, options?: Record<string, unknown>): string;
export function defineSuspenseElement(tag?: string, options?: Record<string, unknown>): CustomElementConstructor | undefined;
declare const componentApi: Readonly<Record<string, Function>>;
export default componentApi;
