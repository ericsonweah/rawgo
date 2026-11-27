/** Browser MVC aggregate. Import is server-safe; DOM/network capabilities require their native environment. */
export * from './mvc.js';
export {
  RAWGO_VIEW_CONTRACT_VERSION,
  BladeDiagnosticError,
  IsomorphicBladeEngine,
  validateBladeTemplate,
  normalizeViewHtml,
  hydrateIsomorphicView,
} from './isomorphic-client.js';
import type { Dictionary } from './mvc.js';

export interface BladeEngineOptions {
  store?: unknown; libPath?: string; components?: Record<string, unknown>; layouts?: Record<string, unknown>;
  componentLoader?: (name: string) => unknown | Promise<unknown>; profile?: string;
  escapeInterpolation?: boolean; dev?: boolean; debug?: boolean; [key: string]: unknown;
}
export type ViewFunction = (context: Dictionary) => unknown | Promise<unknown> | (() => unknown | Promise<unknown>);
export class VanillaBlade {
  constructor(config?: BladeEngineOptions); config: BladeEngineOptions; store: unknown; scoper: StyleScoper;
  static directive(name: string, callback: Function): void;
  compile(template: string): Promise<string>; importCode(source: string): Promise<{ render: ViewFunction }>;
  render(template: string | ViewFunction, data?: Dictionary): Promise<HTMLElement>;
  hydrate(container: Element, template: string | ViewFunction, data?: Dictionary): Promise<void>;
  hydrateDom(container: Element, data?: Dictionary): Promise<Dictionary>;
  hydrateOLD(container: Element, template: string | ViewFunction, data?: Dictionary): Promise<void>;
  renderToString(template: string | ViewFunction, data?: Dictionary): Promise<unknown>;
}
export class LegacyVanillaBlade {
  constructor(config?: BladeEngineOptions); config: BladeEngineOptions; store: unknown;
  compile(template: string): Promise<string>; render(template: string, data: Dictionary): Promise<HTMLElement>;
}
export function loadView(name: string): Promise<ViewFunction>;
export function normalizeClientViewName(input: unknown): string;
export class StyleScoper {
  constructor(); cache: Set<string>;
  process(template: string, componentName: string): { html: string; css: string | null; scopeId: string | null };
  inject(css: string, scopeId: string): void;
}
export class DevTools {
  constructor(options: { engine: unknown; router: unknown });
  isOpen: boolean; activeTab: string; root: ShadowRoot | null;
  init(): void; toggle(): void; setTab(tab: string): void; render(): void; renderTabs(): string;
  updateContent(): void; getStyles(): string;
}
export function mountDevDashboard(env?: Dictionary): void;

export type LegacySignal<T> = [() => T, (value: T | ((previous: T) => T)) => void];
export function createSignal<T>(initialValue: T): LegacySignal<T>;
export function createEffect(fn: () => void): void;
export function createMemo<T>(fn: () => T): () => T;
export function createLegacyStore<T extends object>(initialValue: T): T;
export function createPersistedSignal<T>(key: string, initialValue: T): LegacySignal<T>;
export function createResource<T>(fetcher: () => T | Promise<T>): [() => T | undefined, { loading: () => boolean; error: () => unknown }];
export function createRouter(routes: Record<string, () => unknown>): () => unknown;
export function onCleanup(fn: () => void): void;
export function onMount(fn: () => void): void;
export function html(strings: TemplateStringsArray, ...values: unknown[]): string | Node;
export function view(template: string, context?: Dictionary): string | Node;
export function reconcile(fromNode: Node, toNodeOrHtml: Node | string, options?: Dictionary): Node;
export function renderToString<T>(component: T | (() => T)): T | '';
export interface LegacyHttpResponse {
  readonly ok: boolean; readonly status: number; readonly headers: Headers;
  clone(): LegacyHttpResponse; json(): Promise<unknown>; text(): Promise<string>; abort(): void;
}
export class HTTPError extends Error { constructor(response: Response, data: unknown); response: Response; data: unknown; }
export class CircuitOpenError extends Error { constructor(path: string); }
export class HTTPClient {
  constructor(baseURL?: string, defaultOptions?: Dictionary); baseURL: string;
  useRequest(fn: Function): this; useResponse(fn: Function): this;
  request(method: string, path: string, data?: unknown, options?: Dictionary): Promise<unknown>;
  get(path: string, options?: Dictionary): Promise<unknown>; post(path: string, data?: unknown, options?: Dictionary): Promise<unknown>;
  put(path: string, data?: unknown, options?: Dictionary): Promise<unknown>; delete(path: string, options?: Dictionary): Promise<unknown>;
  ws(path: string, protocols?: string | string[]): WebSocketClient;
}
export function createClient(baseURL?: string, options?: Dictionary): HTTPClient;
export class WebSocketClient {
  constructor(url: string, protocols?: string | string[], options?: { metricsEnabled?: boolean });
  url: string; ws: WebSocket | null; shouldReconnect: boolean; reconnectInterval: number;
  on(event: string, fn: (data: unknown) => void): void; trigger(event: string, data?: unknown): void;
  connect(): void; send(message: unknown): void; queue(message: unknown): void; flushQueue(): void;
}
export class RawSocket {
  constructor(url: string, options?: { autoConnect?: boolean; reconnectInterval?: number });
  status: string; connect(): void; disconnect(): void; emit(event: string, data?: unknown): void;
  on(event: string, fn: (data: unknown) => void): () => void; off(event: string, fn: (data: unknown) => void): void;
}
export function createSocket(url: string, options?: { autoConnect?: boolean; reconnectInterval?: number }): RawSocket;
