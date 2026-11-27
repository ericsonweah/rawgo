import type { Signal, Computed, WatchOptions } from './reactivity.js';
import type { AssetManager } from './assets.js';
import type { ReactiveSecurityPolicy } from './security.js';
import type { ReactiveMetrics, ReactiveHealth } from './observability.js';

export type RuntimeProfile = 'compat' | 'development' | 'production' | 'strict' | 'test';
export interface RuntimeOptions {
  id?: string; buildId?: string; profile?: RuntimeProfile; environment?: string; server?: boolean;
  scheduler?: Scheduler | SchedulerOptions; assets?: AssetManager | Record<string, unknown>;
  security?: ReactiveSecurityPolicy | Record<string, unknown>; metrics?: Record<string, unknown>;
  [key: string]: unknown;
}
export class ReactiveError extends Error { code: string; subsystem: string; operation: string | null; runtimeId: string | null; navigationId: string | null; componentId: string | null; recoverable: boolean; details: unknown; toJSON(): Record<string, unknown>; }
export class RuntimeConfiguration { constructor(options?: RuntimeOptions); readonly value: Readonly<RuntimeOptions>; get(path: string, fallback?: unknown): unknown; toJSON(): Readonly<RuntimeOptions>; static profile(name: RuntimeProfile, overrides?: RuntimeOptions): RuntimeConfiguration; }
export class DisposableStack { readonly disposed: boolean; use<T>(value: T): T; adopt<T>(value: T, onDispose: (value: T) => void | Promise<void>): T; defer(disposer: () => void | Promise<void>): () => void; move(): DisposableStack; dispose(): Promise<void>; }
export class AbortScope { constructor(options?: { parentSignal?: AbortSignal; timeoutMs?: number }); readonly signal: AbortSignal; abort(reason?: unknown): void; close(reason?: unknown): void; }
export class RuntimeScope {
  constructor(options?: Record<string, unknown>); readonly id: string; readonly type: string; readonly name: string; readonly signal: AbortSignal; readonly state: string;
  child(type: string, options?: Record<string, unknown>): RuntimeScope; own<T>(resource: T, metadata?: Record<string, unknown>): T; defer(fn: () => void | Promise<void>, metadata?: Record<string, unknown>): () => void;
  event(target: EventTarget, type: string, listener: EventListenerOrEventListenerObject, options?: AddEventListenerOptions | boolean): EventListenerOrEventListenerObject;
  timer(fn: () => void, delay: number, options?: { repeat?: boolean; unref?: boolean }): unknown; effect(stop: () => void): () => void; fetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response>; snapshot(): Record<string, unknown>; close(reason?: unknown): Promise<void>;
}
export const SchedulerLane: Readonly<{ IMMEDIATE: 'immediate'; USER_BLOCKING: 'user-blocking'; RENDER: 'render'; NORMAL: 'normal'; FRAME: 'frame'; IDLE: 'idle'; BACKGROUND: 'background' }>;
export interface SchedulerOptions { budgetMs?: number; maxTasksPerSlice?: number; maxQueuedTasks?: number; maxQueuedBytes?: number; overflow?: 'reject' | 'throw' | 'drop-oldest'; }
export class SchedulerTask<T = unknown> { readonly id: string; readonly lane: string; readonly promise: Promise<T>; readonly state: string; cancel(reason?: unknown): boolean; }
export class Scheduler { constructor(options?: SchedulerOptions); schedule<T>(fn: (context: { signal?: AbortSignal; scheduler: Scheduler; task: SchedulerTask<T> }) => T | Promise<T>, options?: Record<string, unknown>): SchedulerTask<T>; cancel(task: SchedulerTask | string, reason?: unknown): boolean; cancelOwner(owner: unknown, reason?: unknown): number; flush(options?: Record<string, unknown>): Promise<void>; flushAll(): Promise<void>; snapshot(): Record<string, unknown>; close(reason?: unknown): Promise<void>; }
export class ReactiveRuntime {
  constructor(options?: RuntimeOptions | RuntimeConfiguration); readonly id: string; readonly config: Readonly<RuntimeOptions>; state: string; readonly rootScope: RuntimeScope; readonly scheduler: Scheduler; readonly assets: AssetManager; readonly security: ReactiveSecurityPolicy; readonly metrics: ReactiveMetrics; readonly health: ReactiveHealth;
  provide(name: string, value: unknown, options?: { replace?: boolean }): unknown; resolve<T = unknown>(name: string, fallback?: T): T; has(name: string): boolean;
  scope(type: string, options?: Record<string, unknown>): RuntimeScope; withScope<T>(scope: RuntimeScope, callback: (scope: RuntimeScope) => T | Promise<T>): Promise<T>;
  signal<T>(initial: T, options?: { name?: string; equals?: (a: T, b: T) => boolean; replace?: boolean }): Signal<T>; computed<T>(getter: () => T, options?: Record<string, unknown>): Computed<T>; effect(fn: () => void | (() => void), options?: Record<string, unknown>): () => void; watch<T>(source: Signal<T> | (() => T), callback: (value: T, previous: T) => void, options?: WatchOptions & { scope?: RuntimeScope }): () => void; batch<T>(fn: () => T): T; nextTick(fn?: () => void): Promise<void>;
  snapshotSignals(): Record<string, unknown>; restoreSignals(snapshot: Record<string, unknown>): void; component(name: string, definition: unknown): unknown; directive(name: string, definition: unknown): unknown; use(plugin: unknown, options?: Record<string, unknown>): Promise<this>; boot(): Promise<this>; snapshot(): Record<string, unknown>; close(reason?: unknown): Promise<void>;
}
export function createReactiveRuntime(options?: RuntimeOptions): ReactiveRuntime;
export class RuntimeBuilder { constructor(options?: RuntimeOptions); profile(value: RuntimeProfile): this; buildId(value: string): this; environment(value: string): this; server(value?: boolean): this; configure(pathOrObject: string | RuntimeOptions, value?: unknown): this; use(plugin: unknown, options?: Record<string, unknown>): this; provide(name: string, value: unknown): this; manifest(entries: unknown): this; create(options?: { boot?: boolean }): Promise<ReactiveRuntime>; }
export function runtime(options?: RuntimeOptions): RuntimeBuilder;
export function reactiveError(code: string, message: string, options?: Record<string, unknown>): ReactiveError;
export function detectRuntimeCapabilities(): Readonly<Record<string, boolean>>;
export class RuntimeRegistry<T = unknown> { constructor(name: string, options?: { duplicate?: 'replace' | 'reject' }); readonly entries: Map<string,T>; frozen: boolean; set(name: string, value: T, options?: { replace?: boolean }): T; get(name: string): T | undefined; has(name: string): boolean; delete(name: string): boolean; values(): IterableIterator<T>; entriesArray(): Array<[string,T]>; freeze(): this; clear(): void; snapshot(): Record<string, unknown>; }
export class RuntimeErrorHandler { constructor(options?: Record<string, unknown>); history: Array<Record<string, unknown>>; handle(error: unknown, context?: Record<string, unknown>): ReactiveError; snapshot(): Array<Record<string, unknown>>; clear(): void; }
