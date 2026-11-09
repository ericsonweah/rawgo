export type ModuleLoader = (url: string) => Promise<Record<string,unknown>>;
export interface ViewRuntime { hydrate(root: Node,bindings: unknown,context: Record<string,unknown>,Reactive: unknown,options?: Record<string,unknown>): unknown; }
export interface BladeHydrationOptions { root: Node; ctx?: Record<string,unknown>; Reactive?: unknown; moduleUrl?: string; moduleBase?: string|null;viewRuntime?: ViewRuntime|null;runtimeUrl?: string|null;loadModule?: ModuleLoader|null;strict?: boolean;hydrationOptions?: Record<string,unknown>;onHydrated?: ((handle: unknown)=>unknown)|null; }
export function getPageMeta(context: unknown): Record<string,unknown>|null;
export function ensureViewRuntimeLoaded(options?: {viewRuntime?: ViewRuntime;runtimeUrl?: string|null;loadModule?: ModuleLoader}): Promise<boolean>;
export function hydrateBladeView(options: BladeHydrationOptions): Promise<boolean>;
export function disposeBladeView(root: Node): Promise<void>;
export function hydrateIslands(root: Element,options?: Record<string,unknown>): Promise<boolean | (()=>void)>;
export function runPageClientController(options?: {root?: Node;ctx?: Record<string,unknown>;Reactive?: unknown;router?: unknown}): Promise<(()=>unknown)|null>;
export const RAWGO_VIEW_CONTRACT_VERSION: '1.0.0';
export class BladeDiagnosticError extends Error {
  code: string;
  view: string;
  line: number;
  column: number;
  directive: string;
  constructor(options?: { code?: string; view?: string; line?: number; column?: number; directive?: string; message?: string });
}
export class IsomorphicBladeEngine {
  constructor(options?: Record<string, unknown>);
  registerView(name: string, source: string): this;
  registerLayout(name: string, source: string): this;
  registerPartial(name: string, source: string): this;
  registerComponent(name: string, source: string): this;
  directive(name: string, fn: Function): this;
  helper(name: string, fn: Function): this;
  markServerOnly(name: string, serverOnly?: boolean): this;
  validate(source: string, logicalView?: string, target?: string): boolean;
  renderToString(sourceOrView: string, data?: Record<string, unknown>, options?: Record<string, unknown>): string;
  renderView(viewName: string, data?: Record<string, unknown>, options?: Record<string, unknown>): string;
}
export function validateBladeTemplate(logicalView: string, source: string, target?: string): boolean;
export function normalizeViewHtml(input: unknown): string;
export function hydrateIsomorphicView(options: Record<string, unknown>): {
  engine: IsomorphicBladeEngine;
  signals: Record<string, [() => unknown, (val: unknown) => void]>;
  setState(keyOrPatch: string | Record<string, unknown>, val?: unknown): void;
  getState(): Record<string, unknown>;
  renderCurrentHtml(): string;
  dispose(): void;
};
