import type { ReactiveRuntime } from './runtime.js';
export class StateSerializer { constructor(options?: Record<string, unknown>); serialize(value: unknown, metadata?: Record<string, unknown>): string; deserialize(input: string | Record<string, unknown>): Record<string, unknown>; script(value: unknown, options?: Record<string, unknown>): string; }
export class AssetCollector { constructor(assetManager: unknown); add(assets: unknown): this; descriptors(): unknown[]; renderHead(): string; renderScripts(): string; }
export class SsrRuntime { constructor(options?: { runtime?: ReactiveRuntime; [key: string]: unknown }); render(app: unknown, options?: Record<string, unknown>): Promise<{ html: string; head: string; scripts: string; state: string; context: Record<string, unknown> }>; close(): Promise<void>; }
export function renderToString(app: unknown, options?: Record<string, unknown>): Promise<string | Record<string, unknown>>;
export function renderToStream(app: unknown, options?: Record<string, unknown>): AsyncGenerator<string>;
export function serializeState(context?: Record<string, unknown>, options?: Record<string, unknown>): string;
export function hydrateState(): Record<string, unknown> | null;
