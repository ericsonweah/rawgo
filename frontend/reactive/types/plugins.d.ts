export interface HookListenerContext {
  hook: string;
  [key: string]: unknown;
}

export interface HookListenerOptions {
  priority?: number;
  once?: boolean;
}

export class HookBus {
  constructor(options?: {
    errorPolicy?: 'isolate' | 'throw';
    onError?: (error: unknown, context: Record<string, unknown>) => void;
  });
  on<T = unknown>(name: string, listener: (payload: T, context: HookListenerContext) => unknown | Promise<unknown>, options?: HookListenerOptions): () => void;
  emit<T = unknown>(name: string, payload: T, context?: Record<string, unknown>): Promise<unknown[]>;
  clear(name?: string): void;
}

export interface RuntimePluginContext {
  runtime: unknown;
  hooks: HookBus;
  on(name: string, listener: (payload: unknown, context: HookListenerContext) => unknown | Promise<unknown>, options?: HookListenerOptions): () => void;
  provide(key: string, service: unknown): unknown;
}

export interface RuntimePlugin {
  name?: string;
  register?(context: RuntimePluginContext): void | Promise<void>;
  start?(context: { runtime: unknown; hooks: HookBus }): void | Promise<void>;
  stop?(context: { runtime: unknown; hooks: HookBus }): void | Promise<void>;
}

export class PluginManager {
  constructor(runtime?: unknown, options?: { hooks?: HookBus; errorPolicy?: 'isolate' | 'throw'; onError?: (error: unknown, context: Record<string, unknown>) => void });
  readonly runtime: unknown;
  readonly hooks: HookBus;
  readonly started: boolean;
  use(plugin: RuntimePlugin | ((runtime: unknown, options: Record<string, unknown>) => RuntimePlugin | Promise<RuntimePlugin>), options?: { name?: string; replace?: boolean; [key: string]: unknown }): Promise<this>;
  start(): Promise<void>;
  remove(name: string): Promise<boolean>;
  close(): Promise<void>;
  snapshot(): { started: boolean; plugins: Array<{ name: string; state: string }> };
}

export function installRouterLink(...args: unknown[]): unknown;
export function installAnimate(...args: unknown[]): unknown;
export function installSanitize(...args: unknown[]): unknown;
export function installForms(...args: unknown[]): unknown;
export function domxTransitions(options?: Record<string, unknown>): unknown;
export function domxInstrument(options?: Record<string, unknown>): unknown;
export function bootPlugins(options?: { autoTransitions?: boolean; debug?: boolean }): boolean;
