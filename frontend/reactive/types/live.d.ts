export interface LiveEnvelope<T = unknown> { version: number; id: string; type: string; componentId: string | null; generation: number | null; sequence: number | null; ackId: string | null; timestamp: number; traceId: string | null; payload: T; }
export function createLiveEnvelope<T>(type: string, payload?: T, options?: Record<string, unknown>): LiveEnvelope<T>;
export function validateLiveEnvelope(value: unknown, options?: Record<string, unknown>): value is LiveEnvelope;
export function encodeLiveEnvelope(value: LiveEnvelope): string;
export function decodeLiveEnvelope(value: unknown, options?: Record<string, unknown>): LiveEnvelope;
export class LiveActionQueue<T = unknown> { constructor(options?: Record<string, unknown>); push(value: T): boolean; shift(): T | undefined; clear(): void; readonly length: number; snapshot(): Record<string, unknown>; }
export class LiveConnection { constructor(urlOrOptions?: string | URL | Record<string, unknown>, options?: Record<string, unknown>); readonly state: string; readonly ackResult: 'envelope' | 'payload'; connect(): Promise<this>; send<T = unknown>(type: string | LiveEnvelope<T>, payload?: T, options?: Record<string, unknown>): LiveEnvelope<T> | Promise<unknown>; action(componentId: string, action: string, params?: unknown[], options?: Record<string, unknown>): Promise<unknown>; join(room: string, metadata?: Record<string, unknown>): Promise<unknown>; leave(room: string): Promise<unknown>; on(event: string, listener: Function): () => void; snapshot(): Record<string, unknown>; close(code?: number, reason?: string): Promise<void>; }
export class LivePatchCoordinator { constructor(options?: Record<string, unknown>); apply(packet: LiveEnvelope, options?: Record<string, unknown>): Promise<Record<string, unknown>>; }
export class LiveStateRecovery { constructor(options?: Record<string, unknown>); restore(): Promise<Record<string, unknown>>; save(patch?: Record<string, unknown>): Promise<Record<string, unknown>>; clear(): Promise<void>; }
export interface LiveRuntimeOptions extends Record<string, unknown> { /** Bound for each owned shutdown operation; defaults to 2000ms. */ closeTimeoutMs?: number; }
export class LiveRuntime { constructor(options?: LiveRuntimeOptions); readonly connection: LiveConnection; readonly closeTimeoutMs: number; start(): Promise<this>; register(id: string, component: unknown, options?: Record<string, unknown>): () => void; action(id: string, action: string, params?: unknown[], options?: Record<string, unknown>): Promise<unknown>; join(room: string, metadata?: Record<string, unknown>): Promise<void>; leave(room: string): Promise<void>; snapshot(): Record<string, unknown>; close(): Promise<void>; }
export function createLiveRuntime(options?: LiveRuntimeOptions): LiveRuntime;

export const LIVE_PROTOCOL_VERSION: 2;
export class LiveClientBridge { constructor(options?: Record<string, unknown>); close(): void; }
export class LiveClientComponent { constructor(root: Element, options?: Record<string, unknown>); dispose(): void; }
export function getLiveClientBridgeHub(options?: Record<string, unknown>): LiveClientBridge;
