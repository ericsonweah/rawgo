export interface Signal<T> {
  (): T;
  set(value: T | ((current: T) => T)): void;
  trigger(): void;
  value: T;
  readonly __v_isRef: true;
  readonly __rn_isRef: true;
}
export interface Computed<T> { (): T; set?(value: T): void; value: T; stop?(): void; readonly __v_isRef: true; }
export interface EffectOptions { name?: string; priority?: 'high' | 'normal' | 'low'; sync?: boolean; immediate?: boolean; allowSelfSchedule?: boolean; equals?: (next: unknown, previous: unknown) => boolean; onError?(error: unknown): void; }
export interface WatchOptions extends EffectOptions { immediate?: boolean; deep?: boolean; once?: boolean; equals?: (next: unknown, previous: unknown) => boolean; flush?: 'pre' | 'post' | 'sync'; }
export function signal<T>(initial: T, options?: SignalOptions<T>): Signal<T>;
export const createSignal: typeof signal;
export function computed<T>(getter: (() => T) | { get(): T; set?(value: T): void }, dependencies?: Array<() => unknown> | EffectOptions, options?: EffectOptions): Computed<T>;
export function effect(fn: () => unknown | (() => void), dependencies?: Array<() => unknown> | EffectOptions, options?: EffectOptions): () => void;
export const createEffect: typeof effect;
export function batch<T>(fn: () => T): T;
export function flushSync(): void;
export function nextTick(fn?: () => void): Promise<void>;
export function watch<T>(source: Signal<T> | (() => T) | Array<Signal<unknown> | (() => unknown)>, callback: (value: T, previous: T | undefined, onCleanup: (fn: () => void) => void) => void, options?: WatchOptions): () => void;
export function watchEffect(fn: (onCleanup: (fn: () => void) => void) => unknown | (() => void), options?: WatchOptions): () => void;
export function ref<T>(value: T): Signal<T>;
export function shallowRef<T>(value: T): Signal<T>;
export function reactive<T extends object>(value: T): T;
export function readonly<T extends object>(value: T): Readonly<T>;
export function shallowReactive<T extends object>(value: T): T;
export function shallowReadonly<T extends object>(value: T): Readonly<T>;
export function isSignal(value: unknown): value is Signal<unknown>;
export function isRef(value: unknown): value is Signal<unknown>;
export function unref<T>(value: T | Signal<T>): T;
export function toRefs<T extends object>(value: T): { [K in keyof T]: Signal<T[K]> };
export function startTransition<T>(fn: () => T): T;
export function effectScope(detached?: boolean): { active: boolean; run<T>(fn: () => T): T; stop(): void };
export function getActiveSignalsSnapshot(): Record<string, unknown>;
export function restoreSignals(snapshot: Record<string, unknown>): void;

export interface SignalOptions<T> { name?: string; equals?: (next: T, previous: T) => boolean; registry?: boolean; }
export interface ReactiveContext<T> { _default: T; _stack: T[]; }
export interface ReactiveLifecycle { onMount(fn: () => void): void; onUnmount(fn: () => void): void; onError(fn: (error: unknown) => void): void; _runMount(): void; _runUnmount(): void; _runError(error: unknown): void; }
export type UnwrapRefs<T> = { [K in keyof T]: T[K] extends Signal<infer V> ? V : T[K] };
export function memo<T>(fn: () => T, dependencies?: Array<() => unknown>): Computed<T>;
export const createMemo: typeof memo;
export function install(plugin: Record<string, Function | null> | ((api: Readonly<Record<string, unknown>>) => Record<string, Function | null> | void)): () => void;
export function onCleanup(fn: () => void): void;
export function onScopeDispose(fn: () => void): void;
export function untrack<T>(fn: () => T): T;
export function peek<T>(getter: () => T): T;
export function markRaw<T extends object>(value: T): T;
export function toRaw<T>(value: T): T;
export function isReactive(value: unknown): boolean;
export function isReadonly(value: unknown): boolean;
export function isProxy(value: unknown): boolean;
export function isShallow(value: unknown): boolean;
export function isShallowRef(value: unknown): boolean;
export function proxyRefs<T extends object>(value: T): UnwrapRefs<T>;
export function reactiveRefs<T extends object>(value: T): UnwrapRefs<T>;
export function shallowReactiveRefs<T extends object>(value: T): UnwrapRefs<T>;
export function proxyMapRefs<K,V>(map: Map<K,V>, options?: { shallow?: boolean }): Map<K,V extends Signal<infer U> ? U : V>;
export function proxySetRefs<V>(set: Set<V>, options?: { shallow?: boolean }): Set<V extends Signal<infer U> ? U : V>;
export function proxyCollectionRefs<K,V>(value: Map<K,V>, options?: { shallow?: boolean }): ReturnType<typeof proxyMapRefs<K,V>>;
export function proxyCollectionRefs<V>(value: Set<V>, options?: { shallow?: boolean }): ReturnType<typeof proxySetRefs<V>>;
export function reactiveMapRefs<K,V>(values?: Iterable<readonly [K,V]>, options?: { shallow?: boolean }): ReturnType<typeof proxyMapRefs<K,V>>;
export function reactiveSetRefs<V>(values?: Iterable<V>, options?: { shallow?: boolean }): ReturnType<typeof proxySetRefs<V>>;
export function createScheduler(): { schedule(fn: () => void): void };
export function createLifecycle(): ReactiveLifecycle;
export function createContext<T>(value: T): ReactiveContext<T>;
export function provide<T>(context: ReactiveContext<T>, value: T): void;
export function useContext<T>(context: ReactiveContext<T>): T;
export const use: typeof useContext;
export function markDirty(node: unknown): void;
export function inspect(node: unknown): { type?: 'signal' | 'computed' | 'effect' };
export function graphSnapshot(): { approx: string };
export const toValue: typeof unref;
export function customRef<T>(factory: (track: () => void, trigger: () => void) => { get(): T; set(value: T): void }): Signal<T>;
export function triggerRef(value: Signal<unknown>): void;
export function toRef<T extends object,K extends keyof T>(value: T, key: K, defaultValue?: T[K]): Signal<T[K]>;
export function watchPostEffect(fn: (onCleanup: (fn: () => void) => void) => void | (() => void), options?: WatchOptions): () => void;
export const watchSyncEffect: typeof watchPostEffect;
export function useState<T>(value: T | (() => T), options?: SignalOptions<T>): [Signal<T>, Signal<T>['set']];
export function useReducer<T,A,I = T>(reducer: (state: T, action: A) => T, initial: I, init?: (value: I) => T, options?: SignalOptions<T>): [Signal<T>, (action: A) => void];
export function useRef<T>(value: T): { current: T };
export function useMemo<T>(factory: () => T, dependencies?: unknown[], options?: EffectOptions): Computed<T>;
export function useCallback<T extends Function>(callback: T, dependencies?: unknown[], options?: EffectOptions): Computed<T>;
export function useEffect(fn: () => void | (() => void), dependencies?: unknown[], options?: WatchOptions): () => void;
export const useLayoutEffect: typeof useEffect;
export function useTransition(): [Signal<boolean>, (fn: () => void) => void];
export function useTransitionState(): [Signal<string>, (fn: () => void) => void];
