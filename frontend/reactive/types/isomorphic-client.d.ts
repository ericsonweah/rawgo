export type ModuleLoader = (url: string) => Promise<Record<string,unknown>>;
export interface ViewRuntime { hydrate(root: Node,bindings: unknown,context: Record<string,unknown>,Reactive: unknown,options?: Record<string,unknown>): unknown; }
export interface BladeHydrationOptions { root: Node; ctx?: Record<string,unknown>; Reactive?: unknown; moduleUrl?: string; moduleBase?: string|null;viewRuntime?: ViewRuntime|null;runtimeUrl?: string|null;loadModule?: ModuleLoader|null;strict?: boolean;hydrationOptions?: Record<string,unknown>;onHydrated?: ((handle: unknown)=>unknown)|null; }
export function getPageMeta(context: unknown): Record<string,unknown>|null;
export function ensureViewRuntimeLoaded(options?: {viewRuntime?: ViewRuntime;runtimeUrl?: string|null;loadModule?: ModuleLoader}): Promise<boolean>;
export function hydrateBladeView(options: BladeHydrationOptions): Promise<boolean>;
export function disposeBladeView(root: Node): Promise<void>;
export function hydrateIslands(root: Element,options?: Record<string,unknown>): Promise<boolean | (()=>void)>;
export function runPageClientController(options?: {root?: Node;ctx?: Record<string,unknown>;Reactive?: unknown;router?: unknown}): Promise<(()=>unknown)|null>;
