import type { OwnedWebSocketClient, WebSocketClientOptions, SocketListener, SocketSnapshot, WebSocketCore } from './ws/client.js';
export { createWSClient } from './ws/client.js';
export function configureSocket(options: WebSocketClientOptions): OwnedWebSocketClient;
export function getSocketClient(): OwnedWebSocketClient | null;
export function closeSocket(reason?: string): void;
export const socket: Readonly<{
  on(event: string, listener: SocketListener): () => void;
  off(event: string, listener: SocketListener): void;
  emit: WebSocketCore['emit']; connect(): OwnedWebSocketClient; close: typeof closeSocket;
  configure: typeof configureSocket; snapshot(): SocketSnapshot;
}>;
export const io: Readonly<{
  join(channel: string): boolean; on: typeof socket.on; off: typeof socket.off;
  emit(channel: string, event: string, data?: unknown): boolean;
  configure: typeof configureSocket; close: typeof closeSocket;
}>;
