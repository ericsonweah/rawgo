import type { Signal } from './reactivity.js';
import type { ReactiveRuntime, RuntimeScope } from './runtime.js';
import type { HeadMetadata } from './assets.js';
export interface RouteInput { path: string; name?: string | null; component?: unknown; view?: unknown; layout?: unknown; loader?: (context: NavigationContext) => unknown; action?: (context: NavigationContext) => unknown; assets?: readonly unknown[]; head?: HeadMetadata | ((context: NavigationContext) => HeadMetadata | Promise<HeadMetadata>); middleware?: RouterMiddleware[]; beforeEnter?: RouteGuard[]; beforeLeave?: RouteGuard[]; constraints?: Record<string, string | RegExp>; pending?: unknown; errorBoundary?: (error: unknown, context: NavigationContext) => unknown; cache?: Record<string, unknown>; prefetch?: string | boolean | Record<string, unknown>; hydration?: string; scroll?: unknown; transition?: unknown; keepAlive?: boolean; meta?: Record<string, unknown>; }
export interface RouteMatch { route: RouteDefinition; chain: RouteDefinition[]; params: Record<string, string>; query: Record<string, string>; url: URL; data?: unknown; navigationId?: string; }
export interface NavigationContext extends RouteMatch { router: EnterpriseRouter; runtime: ReactiveRuntime | null; transaction: NavigationTransaction; signal: AbortSignal; from: RouteMatch | null; data: unknown; options: Record<string, unknown>; redirect(to: string | URL, options?: Record<string, unknown>): Promise<unknown>; }
export type RouteGuard = (context: NavigationContext) => boolean | string | URL | void | Promise<boolean | string | URL | void>;
export type RouterMiddleware = (context: NavigationContext, next: () => Promise<unknown>) => unknown;
export class RouteDefinition implements RouteInput { constructor(input: RouteInput, parent?: RouteDefinition | null); readonly path: string; readonly name: string | null; readonly assets: readonly unknown[]; readonly parent: RouteDefinition | null; children: RouteDefinition[]; chain(): RouteDefinition[]; resolveHead(context: NavigationContext): Promise<HeadMetadata | null>; }
export class RouteBuilder { constructor(pathOrOptions: string | RouteInput, component?: unknown); name(value: string): this; component(value: unknown): this; view(value: unknown): this; layout(value: unknown): this; load(value: RouteInput['loader']): this; loader(value: RouteInput['loader']): this; action(value: RouteInput['action']): this; assets(...value: unknown[]): this; head(value: RouteInput['head']): this; middleware(...value: RouterMiddleware[]): this; guard(value: RouteGuard): this; beforeEnter(value: RouteGuard): this; leave(value: RouteGuard): this; beforeLeave(value: RouteGuard): this; where(name: string, pattern: string | RegExp): this; pending(value: unknown): this; catch(value: RouteInput['errorBoundary']): this; cache(value: unknown): this; prefetch(value?: unknown): this; hydrate(value: string): this; scroll(value: unknown): this; transition(value: unknown): this; keepAlive(value?: boolean): this; meta(value: Record<string, unknown>): this; child(pathOrBuilder: string | RouteBuilder, component?: unknown): RouteBuilder; build(parent?: RouteDefinition | null): RouteDefinition; }
export function route(pathOrOptions: string | RouteInput, component?: unknown): RouteBuilder;
export class RadixRouteTable { constructor(routes?: unknown[]); add(input: unknown, parent?: RouteDefinition | null): RouteDefinition; match(input: string | URL): RouteMatch | null; url(name: string, params?: Record<string, unknown>, query?: Record<string, unknown>): string; snapshot(): Record<string, unknown>; }
export class NavigationTransaction { readonly id: string; readonly signal: AbortSignal; phase: string; state: string; match: RouteMatch | null; data: unknown; scope: RuntimeScope | null; setPhase(phase: string): this; assertCurrent(): void; defer(fn: () => unknown): unknown; abort(reason?: unknown): void; rollback(): Promise<void>; commit(): void; snapshot(): Record<string, unknown>; }
export class EnterpriseRouter { constructor(options?: Record<string, unknown>); readonly runtime: ReactiveRuntime | null; readonly table: RadixRouteTable; readonly current: Signal<RouteMatch | null>; readonly status: Signal<string>; add(input: unknown, component?: unknown): RouteDefinition; group(options: Record<string, unknown>, callback: (group: { route(path: string, component?: unknown): RouteBuilder }) => void): this; beforeEach(fn: RouteGuard): () => void; afterEach(fn: (context: NavigationContext) => unknown): () => void; use(fn: RouterMiddleware): this; match(url: string | URL): RouteMatch | null; url(name: string, params?: Record<string, unknown>, query?: Record<string, unknown>): string; start(options?: Record<string, unknown>): Promise<this>; navigate(target: string | URL, options?: Record<string, unknown>): Promise<RouteMatch | null>; prefetch(target: string | URL, options?: Record<string, unknown>): Promise<unknown>; snapshot(): Record<string, unknown>; close(): Promise<void>; }
export function createEnterpriseRouter(options?: Record<string, unknown>): EnterpriseRouter;

export class RouteContext {
  constructor(input?: Record<string, unknown>);
  readonly id: string;
  router: EnterpriseRouter | null;
  runtime: ReactiveRuntime | null;
  transaction: NavigationTransaction | null;
  request: unknown;
  response: unknown;
  route: RouteDefinition | null;
  match: RouteMatch | null;
  chain: RouteDefinition[];
  params: Record<string, unknown>;
  query: Record<string, unknown>;
  bindings: Record<string, unknown>;
  locals: Record<string, unknown>;
  meta: Record<string, unknown>;
  url: URL;
  data: unknown;
  state: unknown;
  signal: AbortSignal | null;
  source: string;
  assertActive(): this;
  setData(value: unknown): unknown;
  param<T = unknown>(name: string, fallback?: T): T;
  input<T = unknown>(name: string, fallback?: T): T;
  bind(name: string, value: unknown): this;
  resolve<T = unknown>(name: string, fallback?: T): T;
  defer(cleanup: () => unknown): unknown;
  redirect(target: string | URL, options?: Record<string, unknown>): Promise<unknown>;
  abort(reason?: unknown): never;
  snapshot(): Record<string, unknown>;
  toJSON(): Record<string, unknown>;
}
export function createRouteContext(input?: Record<string, unknown>): RouteContext;

export function normalizePath(path: string): string;
export function compilePattern(pattern: string, constraints?: Record<string,string|RegExp>): { regex: RegExp; keys: string[]; score: number };
