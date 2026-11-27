export interface NativeSocket {
  readyState: number;
  onopen?: ((event: any) => void) | null; onclose?: ((event: any) => void) | null;
  onerror?: ((event: any) => void) | null; onmessage?: ((event: any) => void) | null;
  send(data: string): void; close(code?: number, reason?: string): void;
}
export interface SocketQosPlugin {
  onSend?(packet: Record<string, unknown>, context: Record<string, unknown>): boolean | void;
  onAck?(packet: unknown, context: Record<string, unknown>): void;
  onTimeout?(packet: unknown, context: Record<string, unknown>): void;
  setReady?(ready: boolean, flush?: (packet: Record<string, unknown>) => boolean): void;
}
export interface WebSocketClientOptions {
  url: string | URL; protocols?: string | string[];
  WebSocket?: new (url: string, protocols?: string | string[]) => NativeSocket;
  createWebSocket?: (url: string, protocols?: string | string[]) => NativeSocket;
  autoConnect?: boolean; reconnect?: boolean; reconnectDelayMs?: number;
  protocol?: 'verbose' | 'compact'; offline?: boolean; maxQueuedPackets?: number;
  maxQueuedBytes?: number; maxMessageBytes?: number; maxPendingAcks?: number;
  ackTimeoutMs?: number; autoAck?: boolean; signal?: AbortSignal;
  timers?: { setTimeout(callback: () => void, delay: number): unknown; clearTimeout(id: any): void };
  qos?: SocketQosPlugin[]; live?: boolean; liveBus?: { emit(event: string, payload: unknown): void };
  applyPatch?: (patch: unknown) => void; onError?: (error: unknown) => void;
}
export type SocketListener = (data: unknown, reply?: (value?: unknown) => boolean, packet?: unknown) => void;
export interface WebSocketCore {
  on(event: string, listener: SocketListener): () => void; off(event: string, listener: SocketListener): void;
  emit(event: string, data?: unknown, wantsAck?: false): boolean;
  emit(event: string, data: unknown, wantsAck: true): Promise<unknown>;
  emit(event: string, data: unknown, wantsAck: boolean): boolean | Promise<unknown>;
  send(packet: Record<string, unknown>): boolean; receive(packet: unknown): void;
  readonly listeners: Map<string, Set<SocketListener>>; readonly acks: Map<number, unknown>;
}
export interface SocketSnapshot { readonly state: string; readonly queuedPackets: number; readonly queuedBytes: number; readonly pendingAcks: number; readonly closed: boolean; }
export interface OwnedWebSocketClient {
  core: WebSocketCore; connect(): this; close(code?: number | string, reason?: string): void;
  flush(): void; usePlugin(plugin: SocketQosPlugin): this;
  readonly socket: NativeSocket | null; readonly state: string; snapshot(): SocketSnapshot;
}
export function createWSClient(options: WebSocketClientOptions): OwnedWebSocketClient;
/** Preserved historical name for the compact packet and QoS-capable factory. */
export function createWSClientasdfdsaf(options: WebSocketClientOptions): OwnedWebSocketClient;
