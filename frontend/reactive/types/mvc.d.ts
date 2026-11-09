export type MaybePromise<T> = T | Promise<T>;
export type Cleanup = (reason?: unknown) => MaybePromise<void>;
export type Dictionary<T = unknown> = Record<string, T>;

export const HTTP_META: unique symbol;
export function isPlainObject(value: unknown): value is Dictionary;
export function isPromiseLike<T = unknown>(value: unknown): value is PromiseLike<T>;
export function nowMs(): number;
export function createId(prefix?: string): string;
export function byteLength(value: unknown): number;
export function cloneStructured<T>(value: T): T;
export function deepEqual(left: unknown, right: unknown, seen?: WeakMap<object, WeakSet<object>>): boolean;
export function deepFreeze<T>(value: T, seen?: WeakSet<object>): Readonly<T>;
export function safeObject(input?: unknown): Dictionary;
export function mergeSafe(...inputs: unknown[]): Dictionary;
export function normalizeMethod(method?: unknown): string;
export function normalizePath(path?: string | URL, options?: Dictionary): string;
export function splitPath(path: string | URL, options?: Dictionary): string[];
export function safeDecode(value: unknown, options?: { decode?: boolean; invalidEncoding?: 'raw' | 'throw' }): string;
export function queryObject(searchParams?: URLSearchParams | string | Record<string, string>): Record<string, string | string[]>;
export function appendQuery(path: string, query?: Dictionary | null): string;
export function abortError(message?: string, reason?: unknown): Error;
export function throwIfAborted(signal?: AbortSignal | null): void;
export function onceAsync<Args extends unknown[], Result>(fn: (...args: Args) => MaybePromise<Result>): (...args: Args) => Promise<Result>;

export interface ControllerContext {
  id: string;
  controller: Controller;
  action: string | null;
  req: any;
  res: any;
  next: ((value?: unknown) => unknown) | null;
  params: Dictionary;
  bindings: Dictionary;
  query: Dictionary;
  locals: Dictionary;
  route: unknown;
  meta: Dictionary;
  store: GlobalStore;
  signal?: AbortSignal;
  execution?: unknown;
  render(viewName: string, data?: Dictionary, options?: Dictionary): Promise<unknown>;
  redirect(target: string | URL, status?: number): unknown;
  json(data: unknown, status?: number): unknown;
  onCleanup(cleanup: Cleanup, metadata?: Dictionary): Cleanup;
  abort(status?: number, message?: string, payload?: unknown, options?: Dictionary): never;
  fetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response>;
  resolveParam(name: string, raw: unknown, options?: Dictionary): Promise<unknown>;
  resolve<T = unknown>(key: string, fallback?: T): T;
}

export class ControllerError extends Error {
  constructor(status?: number, message?: string, payload?: unknown, options?: Dictionary);
  code: string;
  status: number;
  payload: unknown;
  details: unknown;
  headers: unknown;
  expose: boolean;
  recoverable: boolean;
}
export class ControllerTimeoutError extends ControllerError {
  constructor(action: string, timeoutMs: number, options?: Dictionary);
}
export class Controller {
  constructor(dependencies?: Dictionary);
  readonly ready: Promise<this>;
  store: GlobalStore;
  signal?: AbortSignal;
  actionTimeoutMs: number;
  middlewareTimeoutMs: number;
  maxConcurrentActions: number;
  controller(router: unknown, prefixOrOptions?: string | Dictionary, options?: Dictionary): unknown;
  resource(router: unknown, uri: string, options?: Dictionary): unknown;
  resources(router: unknown, definitions: Dictionary, options?: Dictionary): unknown;
  use(handler: Function, options?: Dictionary): this;
  middleware(handler: Function, options?: Dictionary): this;
  beforeEach(handler: Function, options?: Dictionary): this;
  afterEach(handler: Function, options?: Dictionary): this;
  share(values: Dictionary): this;
  share(key: string, value: unknown): this;
  shared(): Dictionary;
  render(response: any, viewName: string, data?: Dictionary, options?: Dictionary): Promise<unknown>;
  redirect(response: any, target: string | URL, status?: number): unknown;
  json(response: any, data: unknown, status?: number): unknown;
  onCleanup(cleanup: Cleanup, metadata?: Dictionary): Cleanup;
  abort(status?: number, message?: string, payload?: unknown, options?: Dictionary): ControllerError;
  ctx(request?: any, response?: any, next?: Function | null, extra?: Dictionary): ControllerContext;
  action(name: string): (request?: any, response?: any, next?: Function) => Promise<Cleanup>;
  authorize(context: ControllerContext): MaybePromise<unknown>;
  validate<T = unknown>(data: T, context?: ControllerContext): MaybePromise<T>;
  onError(error: unknown, context: ControllerContext): MaybePromise<boolean | Cleanup>;
  close(reason?: unknown): Promise<void>;
  snapshot(): Dictionary;
}

export interface ModelRequestOptions extends RequestInit {
  signal?: AbortSignal;
  timeoutMs?: number;
  retries?: number;
  retryDelayMs?: number;
  idempotencyKey?: string;
  maxResponseBytes?: number;
  bodyFactory?: (context: { attempt: number; signal?: AbortSignal; method: string; url: string | URL }) => MaybePromise<BodyInit | Dictionary | null>;
  [key: string]: unknown;
}
export class HttpError extends Error {
  status: number;
  payload: unknown;
  retryable: boolean;
}
export class ModelValidationError extends Error { errors: Dictionary; }
export class ModelNotFoundError extends Error {}
export class Model {
  static endpoint: string;
  static primaryKey: string;
  static routeKeyName: string | null;
  static cachePrefix: string;
  static requestTimeoutMs: number;
  static retries: number;
  static make<T extends typeof Model>(this: T, attributes?: Dictionary): InstanceType<T>;
  static from<T extends typeof Model>(this: T, raw: unknown, options?: Dictionary): InstanceType<T> | null;
  static upsert<T extends typeof Model>(this: T, raw: unknown, options?: Dictionary): InstanceType<T> | InstanceType<T>[] | null;
  static peek<T extends typeof Model>(this: T, id: unknown): InstanceType<T> | null;
  static find<T extends typeof Model>(this: T, id: unknown, options?: ModelRequestOptions & Dictionary): Promise<InstanceType<T> | null>;
  static findOrFail<T extends typeof Model>(this: T, id: unknown, options?: ModelRequestOptions & Dictionary): Promise<InstanceType<T>>;
  static findByRouteKey<T extends typeof Model>(this: T, value: unknown, options?: Dictionary): Promise<InstanceType<T> | null>;
  static list<T extends typeof Model>(this: T, params?: Dictionary, options?: Dictionary): Promise<Array<InstanceType<T>>>;
  static query<T extends typeof Model>(this: T, params?: Dictionary): ModelQuery<InstanceType<T>>;
  static request(method: string, url: string | URL, options?: ModelRequestOptions): Promise<any>;
  static on(event: string, listener: Function, options?: Dictionary): typeof Model;
  static once(event: string, listener: Function, options?: Dictionary): typeof Model;
  static listen(event: string, listener: Function, options?: Dictionary): () => typeof Model;
  static off(event: string, listener?: Function): typeof Model;
  static emit(event: string, ...args: unknown[]): Promise<unknown[]>;
  static stats(): Dictionary;
  static close(reason?: unknown): Promise<void>;
  constructor(attributes?: Dictionary, options?: Dictionary);
  exists: boolean;
  errors: Dictionary;
  meta: Dictionary;
  get<T = unknown>(key: string, fallback?: T): T;
  set(key: string, value: unknown): this;
  fill(values: Dictionary): this;
  forceFill(values: Dictionary): this;
  isDirty(key?: string): boolean;
  dirtyKeys(): string[];
  commit(): this;
  rollback(): this;
  id(): unknown;
  getRouteKey(): unknown;
  toRouteKey(): unknown;
  toJSON(options?: Dictionary): Dictionary;
  save(options?: ModelRequestOptions & Dictionary): Promise<this>;
  delete(options?: ModelRequestOptions & Dictionary): Promise<boolean>;
  refresh(options?: ModelRequestOptions & Dictionary): Promise<this>;
}
export class ModelQuery<T extends Model = Model> {
  constructor(ModelClass: typeof Model, params?: Dictionary, options?: Dictionary);
  where(key: string, value: unknown): this;
  whereIn(key: string, values: unknown[]): this;
  page(number: number): this;
  limit(number: number): this;
  cursor(value: unknown): this;
  orderBy(field: string, direction?: 'asc' | 'desc'): this;
  include(...relations: string[]): this;
  select(...fields: string[]): this;
  withOptions(options?: Dictionary): this;
  get(options?: Dictionary): Promise<T[]>;
  first(options?: Dictionary): Promise<T | null>;
  firstOrFail(options?: Dictionary): Promise<T>;
  stream(options?: Dictionary): AsyncGenerator<T, void, unknown>;
}

export class StoreError extends Error { code: string; details: unknown; }
export class StoreParamError extends StoreError {}
export class EncryptedVault {
  state: string;
  unlock(secret: string | CryptoKey, options?: Dictionary): Promise<this>;
  lock(): this;
  lockAsync(): Promise<this>;
  get<T = unknown>(key: string, fallback?: T): Promise<T>;
  set(key: string, value: unknown): Promise<unknown>;
  delete(key: string): Promise<boolean>;
  snapshot(): Dictionary;
  close(): Promise<void>;
}
export class RemoteSnapshotSync {
  start(): this;
  pull(options?: Dictionary): Promise<boolean>;
  push(options?: Dictionary): Promise<boolean>;
  snapshot(): Dictionary;
  close(options?: Dictionary): Promise<void>;
}
export class GlobalStore {
  constructor(options?: Dictionary);
  readonly signal?: AbortSignal;
  readonly models: any;
  readonly vault: EncryptedVault | null;
  get<T = unknown>(key: string, fallback?: T): T;
  set<T = unknown>(key: string, value: T, options?: Dictionary): T;
  has(key: string): boolean;
  delete(key: string): boolean;
  del(key: string): boolean;
  select<T = unknown>(key: string): () => T;
  subscribe(pattern: string, listener: Function): () => void;
  transaction<T>(callback: (store: this) => MaybePromise<T>, options?: Dictionary): Promise<T>;
  namespace(name: string, options?: Dictionary): any;
  module(name: string, module?: unknown): unknown;
  param(name: string, loader: Function, options?: Dictionary): this;
  getParam(name: string): unknown;
  serializeParam(name: string, value: unknown): unknown;
  resolveParam<T = unknown>(name: string, raw: unknown, context?: Dictionary): Promise<T>;
  paramMiddleware(name: string, field?: string, options?: Dictionary): Function;
  enableRemotePersistence(options?: Dictionary): this;
  disableRemotePersistence(options?: Dictionary): Promise<void>;
  enableLiveSync(options?: Dictionary): unknown;
  disableLiveSync(handle?: unknown): void;
  getAsSignals(): Dictionary<() => unknown>;
  snapshot(options?: Dictionary): Dictionary;
  health(): Dictionary;
  close(reason?: unknown): Promise<void>;
}
export function createStore(options?: Dictionary): GlobalStore;
export const store: GlobalStore;

export interface RadixMatch {
  handler: Function;
  meta: Dictionary;
  params: Record<string, string>;
  route: Dictionary;
  method: string;
  path: string;
  score: number;
  methodNotAllowed?: boolean;
  allowedMethods?: string[];
}
export class RadixRouter {
  constructor(options?: Dictionary);
  readonly routeCount: number;
  add(method: string | string[], path: string, handler: Function, meta?: Dictionary): Dictionary | Dictionary[];
  route(method: string | string[], path: string, ...handlers: unknown[]): Dictionary | Dictionary[];
  addMany(definitions: Iterable<unknown>, options?: Dictionary): Promise<unknown[]>;
  lookupSync(method: string, path: string, options?: Dictionary): RadixMatch | null;
  lookup(method: string, path: string, options?: Dictionary): Promise<RadixMatch | null>;
  match(method: string, path: string, options?: Dictionary): RadixMatch | null;
  has(method: string, path: string): boolean;
  remove(recordOrMethod: unknown, path?: string): number;
  clear(): this;
  url(name: string, params?: Dictionary, query?: Dictionary): string;
  name(record: unknown, name: string, options?: Dictionary): unknown;
  freeze(): this;
  unfreeze(): this;
  doctor(): Dictionary;
  snapshot(): Dictionary;
}

export class RouteConfigurationError extends Error { code: string; }
export class Route {
  constructor(method: string, path: string, handler: Function, options?: Dictionary);
  readonly method: string;
  readonly path: string;
  readonly handler: Function;
  readonly name: string | null;
  readonly middleware: readonly unknown[];
  readonly where: Readonly<Dictionary>;
  readonly meta: Readonly<Dictionary>;
  static view(viewName: string, defaultData?: Dictionary, options?: Dictionary): Function;
  static render(viewName: string, defaultData?: Dictionary, options?: Dictionary): Function;
  static redirect(target: string | URL | Function, status?: number, options?: Dictionary): Function;
  static json(data: unknown | Function, status?: number, options?: Dictionary): Function;
  static text(data: unknown | Function, status?: number, options?: Dictionary): Function;
  static controller(controller: object | Function, action: string, options?: Dictionary): Function;
  static lazy(loader: Function, exportName?: string, options?: Dictionary): Function;
  static compose(...handlers: Function[]): Function;
}

export class RouterError extends Error { code: string; status: number; recoverable: boolean; details: unknown; }
export class NavigationAbortedError extends RouterError {}
export class NavigationCancelledError extends RouterError {}
export interface RouterResult {
  ok: boolean;
  status?: number;
  route?: unknown;
  match?: RadixMatch | null;
  request?: Request;
  response?: any;
  transaction?: Dictionary;
  result?: unknown;
  error?: unknown;
  aborted?: boolean;
  cancelled?: boolean;
  preserved?: boolean;
}
export class Router {
  constructor(engine?: unknown, outlet?: Element | DocumentFragment | Dictionary | null, options?: Dictionary);
  readonly mode: string;
  readonly trie: RadixRouter;
  currentPage: unknown;
  currentRoute: unknown;
  currentRequest: Request | null;
  currentResponse: any;
  get(path: string, handler: Function, meta?: Dictionary): unknown;
  post(path: string, handler: Function, meta?: Dictionary): unknown;
  put(path: string, handler: Function, meta?: Dictionary): unknown;
  patch(path: string, handler: Function, meta?: Dictionary): unknown;
  delete(path: string, handler: Function, meta?: Dictionary): unknown;
  options(path: string, handler: Function, meta?: Dictionary): unknown;
  head(path: string, handler: Function, meta?: Dictionary): unknown;
  any(path: string, handler: Function, meta?: Dictionary): unknown;
  add(path: string, handler: Function, meta?: Dictionary): unknown;
  route(definition: Route | Dictionary | string, handler?: Function, meta?: Dictionary): unknown;
  routes(definitions: Iterable<unknown>, options?: Dictionary): Promise<unknown[]>;
  group(options: Dictionary, callback: (router: this) => unknown): unknown;
  use(...middleware: unknown[]): this;
  alias(name: string, middleware: unknown): this;
  beforeEach(guard: unknown): () => void;
  afterEach(listener: Function): () => void;
  on(event: string, listener: Function, options?: Dictionary): () => void;
  start(options?: Dictionary): this;
  stop(): this;
  navigate(target: string | URL, options?: Dictionary): Promise<RouterResult>;
  resolve(target: string | URL, methodOrOptions?: string | Dictionary, options?: Dictionary): Promise<RouterResult>;
  resolveRequest(request: Request, options?: Dictionary): Promise<RouterResult>;
  url(name: string, params?: Dictionary, query?: Dictionary): string;
  abort(reason?: unknown): boolean;
  snapshot(): Dictionary;
  doctor(): Dictionary;
  close(reason?: unknown): Promise<void>;
}

export const BLOCKED_KEYS: ReadonlySet<string>;
export class AsyncCleanupStack {
  constructor(options?: Dictionary);
  readonly size: number;
  defer(cleanup: Cleanup, metadata?: Dictionary): Cleanup;
  dispose(reason?: unknown, options?: Dictionary): Promise<unknown[]>;
}
export class LruMap<K = unknown, V = unknown> implements Iterable<[K, V]> {
  constructor(maxItems?: number);
  readonly size: number;
  has(key: K): boolean;
  get(key: K): V | undefined;
  peek(key: K): V | undefined;
  set(key: K, value: V): this;
  delete(key: K): boolean;
  clear(): void;
  [Symbol.iterator](): IterableIterator<[K, V]>;
}
export function composeAbortSignals(signals?: Array<AbortSignal | null | undefined>): { signal?: AbortSignal; dispose(): void };
export function withDeadline<T>(operation: T | ((signal?: AbortSignal) => MaybePromise<T>), options?: Dictionary): Promise<T>;
export function normalizeViewName(input: unknown, options?: Dictionary): string;
export function cooperativeYield(mode?: 'microtask' | 'raf' | 'idle'): Promise<void>;
export class SchemaValidator { constructor(schema: Dictionary, options?: Dictionary); validate(data: unknown, options?: Dictionary): Dictionary; }
export function createSchemaValidator(schema: Dictionary, options?: Dictionary): SchemaValidator;
export function validateSchemaSync(schema: Dictionary, data: unknown, options?: Dictionary): Dictionary;
export function validateFieldSync(rules: unknown, value: unknown, field?: string, data?: Dictionary): string[];
export function syncFormAccessibility(form: Element, errors?: Dictionary): void;
