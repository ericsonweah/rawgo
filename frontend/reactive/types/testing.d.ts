import type { ReactiveRuntime, Scheduler } from './runtime.js';
export class FakeScheduler extends Scheduler { tick(): Promise<void>; }
export class FakeHistory { constructor(url?: string); entries: string[]; index: number; pushState(state: unknown, title: string, url: string): void; replaceState(state: unknown, title: string, url: string): void; back(): string; forward(): string; readonly current: string; }
export class FakeAssetLoader { readonly loaded: string[]; fail(id: string): this; load(descriptor: { id: string }): Promise<unknown>; }
export class FakeLiveConnection { readonly sent: unknown[]; state: string; connect(): Promise<this>; send(type: string | object, payload?: unknown, options?: Record<string, unknown>): unknown; receive(type: string, payload?: unknown, options?: Record<string, unknown>): unknown; close(): Promise<void>; }
export class RuntimeRecorder { constructor(runtime: ReactiveRuntime); snapshot(): Record<string, unknown>; close(): void; }
export function createTestRuntime(options?: Record<string, unknown>): Promise<ReactiveRuntime>;
export { MemoryPersistenceDriver as MemoryStorage } from './data.js';
