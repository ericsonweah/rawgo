import type { Signal, Computed, WatchOptions } from './reactivity.js';
import type { ReactiveRuntime, RuntimeScope } from './runtime.js';

export type ComponentOutput = Node | string | number | boolean | null | undefined;
export type ComponentSlots = Record<string, unknown>;
export type ComponentOptions = Record<string, unknown>;
export interface LegacyComponentContext<Props = Record<string, unknown>> {
  name: string; uid: string; el: Element | null; readonly props: Props; slots: ComponentSlots;
  state: Record<string, unknown>; methods: Record<string, Function>; isMounted: Signal<boolean>;
  provide(key: string, value: unknown): void; inject<T>(key: string, fallback?: T): T;
  onCleanup(callback: () => void): void; onError(callback: (error: unknown) => void): void;
  onMount(callback: () => void): void; onUnmount(callback: () => void): void;
  onBeforeUpdate(callback: () => void): void; onUpdate(callback: () => void): void;
  [key: string]: unknown;
}
export interface LegacyComponentDefinition<Props = Record<string, unknown>> {
  name?: string; template(context: LegacyComponentContext<Props>): ComponentOutput | Promise<ComponentOutput>;
  setup?(context: LegacyComponentContext<Props>): unknown; props?: unknown; style?: unknown;
  directives?: unknown; scheduler?: ComponentOptions; plugins?: unknown; [key: string]: unknown;
}
export interface LegacyComponentInstance<Props = Record<string, unknown>> {
  update(next?: Partial<Props>): void; unmount(): void;
  readonly el: Element | null; readonly ctx: LegacyComponentContext<Props>;
}
export interface LegacyComponentFactory<Props = Record<string, unknown>> {
  readonly name: string;
  mount(target: Element | DocumentFragment, props?: Props, children?: ComponentSlots, runtime?: ComponentOptions): LegacyComponentInstance<Props>;
  __call__(props?: Props, children?: ComponentSlots): ComponentOutput | Promise<ComponentOutput>;
}
export interface LegacyCallableComponent<Props = Record<string, unknown>> {
  (props?: Props, children?: ComponentSlots): ComponentOutput | Promise<ComponentOutput>;
  mount: LegacyComponentFactory<Props>['mount']; __rnr: ComponentOptions; __setup: Function;
}
export function createComponent<Props = Record<string, unknown>>(definition: LegacyComponentDefinition<Props>): LegacyComponentFactory<Props>;
export function component<Props = Record<string, unknown>>(name: string, setupOrRender: (props: Props, context: LegacyComponentContext<Props>) => ComponentOutput | Promise<ComponentOutput>, options?: ComponentOptions): LegacyCallableComponent<Props>;
export function mount<Props = Record<string, unknown>>(app: LegacyComponentFactory<Props> | LegacyCallableComponent<Props> | LegacyComponentDefinition<Props> | ((props: Props, context: unknown) => ComponentOutput), target: string | Element | DocumentFragment, props?: Props, children?: ComponentSlots, runtime?: ComponentOptions): LegacyComponentInstance<Props>;
export function slot(component: unknown, props?: Record<string, unknown>, children?: ComponentSlots): Node;
export function html(strings: TemplateStringsArray, ...values: unknown[]): Node | string;
export function html(context: Record<string, unknown>, ...values: unknown[]): (strings: TemplateStringsArray, ...values: unknown[]) => Node | string;
export function defineWebComponent(tag: string, componentOrDefinition: unknown, options?: ComponentOptions): CustomElementConstructor | null;
export function defineBladeComponent(tag: string, viewName: string, options?: ComponentOptions): CustomElementConstructor | null;
export function defineWebComponents(map: Record<string, unknown>, commonOptions?: ComponentOptions): void;
export function getWebComponent(tag: string): CustomElementConstructor | null;
export function hydrateWebComponents(root?: Document | Element | DocumentFragment | null, options?: ComponentOptions): Promise<void> | void;
export function createWebComponentClass(tag: string, componentOrDefinition: unknown, options?: ComponentOptions): CustomElementConstructor;

export interface ReactiveComponentContext<Props = Record<string, unknown>, State = Record<string, unknown>> {
  component: ReactiveComponent<Props, State>; id: string; key: string; host: Element | null; root: Node | null;
  refs: Map<string, Element>; state: State; props: Props | null; status: string; statusSignal: Signal<string>;
  pending: Computed<boolean>; error: Signal<Error | null>; errorMessage: Computed<string>;
  runtime: ReactiveRuntime | null; registry: ReactiveComponentRegistry | null; container: unknown;
  scope: RuntimeScope; signal: AbortSignal;
  dispatch(name: string, params?: unknown[], options?: ComponentOptions): Promise<unknown>;
  emit(name: string, detail?: unknown, options?: ComponentOptions): ReactiveComponent<Props, State>;
  onCleanup(callback: () => unknown): unknown; [key: string]: unknown;
}
export interface ReactiveComponentDefinition<Props = Record<string, unknown>, State = Record<string, unknown>> {
  key?: string; name?: string; props?: Record<string, unknown>; actions?: unknown; aliases?: string[]; metadata?: ComponentOptions;
  state?: State | ((props: Props) => State); initialState?: State; computed?: unknown; effects?: unknown;
  watch?: unknown; watchers?: unknown; bindings?: unknown; methods?: Record<string, Function>;
  render?: unknown | ((context: ReactiveComponentContext<Props, State>) => unknown);
  template?: unknown | ((context: ReactiveComponentContext<Props, State>) => unknown);
  setup?(context: ReactiveComponentContext<Props, State>): unknown | Promise<unknown>;
  [key: string]: unknown;
}
export interface ReactiveComponentConstructor<Props = Record<string, unknown>, State = Record<string, unknown>> {
  new (props?: Props, options?: ComponentOptions): ReactiveComponent<Props, State>;
  key: string | null; props: Record<string, unknown>; actions: unknown; aliases: string[]; metadata: ComponentOptions;
  componentKey(): string; isReactiveComponent(value: unknown): boolean;
  mount(target: string | Element, props?: Props, options?: ComponentOptions): Promise<ReactiveComponent<Props, State>>;
}
export class ReactiveComponent<Props = Record<string, unknown>, State = Record<string, unknown>> {
  static key: string | null; static actions: unknown; static props: Record<string, unknown>; static aliases: string[]; static metadata: ComponentOptions;
  static componentKey(): string; static isReactiveComponent(value: unknown): boolean;
  static mount(target: string | Element, props?: Record<string, unknown>, options?: ComponentOptions): Promise<ReactiveComponent>;
  constructor(props?: Props, options?: ComponentOptions);
  readonly id: string; readonly key: string; readonly status: string; readonly statusSignal: Signal<string>;
  readonly isMounted: boolean; readonly isDisposed: boolean; readonly pending: Computed<boolean>;
  readonly error: Signal<Error | null>; readonly errorMessage: Computed<string>; readonly signal: AbortSignal;
  readonly scope: RuntimeScope; runtime: ReactiveRuntime | null; registry: ReactiveComponentRegistry | null;
  parent: ReactiveComponent | null; host: Element | null; root: Node | null; refs: Map<string, Element>;
  children: Set<ReactiveComponent>; props: Props | null; container: unknown;
  /** Factory hook before mounting; the runtime replaces this member with the state object. Use context().state for a stable typed read. */
  state(props?: Props): State;
  initialState(props?: Props): State; computedState(): unknown; effects(): unknown; watchers(): unknown; bindings(): unknown;
  render(context?: ReactiveComponentContext<Props, State>): unknown;
  initialize(context?: ReactiveComponentContext<Props, State>): void | Promise<void>;
  beforeMount(context?: ReactiveComponentContext<Props, State>): void | Promise<void>;
  mount(context?: ReactiveComponentContext<Props, State>): void | Promise<void>;
  mounted(context?: ReactiveComponentContext<Props, State>): void | Promise<void>;
  beforeUpdate(context?: ReactiveComponentContext<Props, State>): void | Promise<void>;
  update(context?: ReactiveComponentContext<Props, State>): void | Promise<void>;
  updated(context?: ReactiveComponentContext<Props, State>): void | Promise<void>;
  beforeUnmount(context?: ReactiveComponentContext<Props, State>): void | Promise<void>;
  unmount(context?: ReactiveComponentContext<Props, State>): void | Promise<void>;
  unmounted(context?: ReactiveComponentContext<Props, State>): void | Promise<void>;
  disposedHook(context?: ReactiveComponentContext<Props, State>): void | Promise<void>;
  beforeAction(context?: unknown): unknown; afterAction(context?: unknown): unknown; onError(error: unknown, context?: unknown): unknown;
  requestUpdate(options?: ComponentOptions): Promise<this>; setProps(nextProps?: Partial<Props>, options?: ComponentOptions): Promise<this>;
  dispatch(action: string, params?: unknown[], options?: ComponentOptions): Promise<unknown>;
  isPending(action?: string | null): boolean; abortActions(reason?: unknown, action?: string | null): number;
  createComputed<T>(getter: (state: State, props: Props) => T, options?: ComponentOptions): Computed<T>;
  createEffect(callback: (context: ReactiveComponentContext<Props, State>) => void, options?: ComponentOptions): () => void;
  createWatch<T>(source: () => T, callback: (value: T, previous: T) => void, options?: WatchOptions): () => void;
  createWatchEffect(callback: (cleanup: (fn: () => void) => void, context: ReactiveComponentContext<Props, State>) => void, options?: ComponentOptions): () => void;
  transaction<T>(callback: (state: State, props: Props) => T): T; withoutTracking<T>(callback: (state: State, props: Props) => T): T;
  listen(target: EventTarget, type: string, listener: EventListener, options?: AddEventListenerOptions): EventListener;
  timer(callback: () => void, delay: number, options?: ComponentOptions): unknown;
  observe<T>(observer: T, target?: unknown, options?: unknown): T;
  on(event: string, listener: Function, options?: ComponentOptions): () => void;
  emit(event: string, detail?: unknown, options?: ComponentOptions): this;
  provide<T>(key: string, value: T): T; inject<T>(key: string, fallback?: T): T;
  mountChild(component: unknown, target: Element | string, props?: Record<string, unknown>, options?: ComponentOptions): Promise<ReactiveComponent>;
  ref(name: string): Element | null; context(extra?: ComponentOptions): ReactiveComponentContext<Props, State>;
  snapshot(options?: ComponentOptions): Readonly<Record<string, unknown>>; dispose(reason?: unknown, options?: ComponentOptions): Promise<this>;
}
export function isReactiveComponentClass(value: unknown): value is ReactiveComponentConstructor;
export function defineReactiveComponent<Props = Record<string, unknown>, State = Record<string, unknown>>(input: ReactiveComponentConstructor<Props, State> | ReactiveComponentDefinition<Props, State> | ((context: ReactiveComponentContext<Props, State>) => unknown)): ReactiveComponentConstructor<Props, State>;
export const defineComponent: typeof defineReactiveComponent;
export const defineClientComponent: typeof defineReactiveComponent;
export class ReactiveComponentRegistry {
  constructor(options?: ComponentOptions); runtime: ReactiveRuntime | null; renderer: ReactiveComponentRenderer;
  booted: boolean; frozen: boolean; root: Node | null;
  configure(options?: ComponentOptions): this; provide(name: string, value: unknown): this; resolveService<T>(name: string, fallback?: T): T;
  use(plugin: unknown, options?: ComponentOptions): this;
  register(name: string, definition: unknown, options?: ComponentOptions): ReactiveComponentConstructor;
  register(definition: unknown): ReactiveComponentConstructor;
  unregister(name: string, options?: ComponentOptions): Promise<boolean>; metadata(name: string): unknown;
  lazy(name: string, loader: () => unknown | Promise<unknown>, options?: ComponentOptions): this; alias(alias: string, target: string): this;
  has(name: string): boolean; resolve(name: string): Promise<ReactiveComponentConstructor>; get(name: string): ReactiveComponentConstructor | null;
  list(): unknown[]; freeze(): this; unfreeze(): this;
  mount(component: unknown, target: string | Element, props?: Record<string, unknown>, options?: ComponentOptions): Promise<ReactiveComponent>;
  mountElement(element: Element, options?: ComponentOptions): Promise<ReactiveComponent | null>; mountAll(root?: Node, options?: ComponentOptions): Promise<ReactiveComponent[]>;
  reconcile(root?: Node, options?: ComponentOptions): Promise<ReactiveComponent[]>;
  disposeElement(element: Element, options?: ComponentOptions): Promise<boolean>; disposeTree(root: Node, options?: ComponentOptions): Promise<number>;
  disposeDisconnected(options?: ComponentOptions): Promise<number>; instance(target: string | Element): ReactiveComponent | null;
  instances(options?: ComponentOptions): Readonly<Record<string, unknown>>[]; inspect(nameOrId: string, options?: ComponentOptions): unknown;
  snapshot(): Readonly<Record<string, unknown>>; doctor(): unknown;
  boot(options?: ComponentOptions): Promise<this>; stop(options?: ComponentOptions): Promise<this>; close(options?: ComponentOptions): Promise<void>;
}
export function getReactiveComponentRegistry(options?: ComponentOptions): ReactiveComponentRegistry;
export const reactiveComponents: ReactiveComponentRegistry;
export function bootReactiveComponents(options?: ComponentOptions): Promise<ReactiveComponentRegistry>;
export function stopReactiveComponents(options?: ComponentOptions): Promise<ReactiveComponentRegistry>;
export function reactiveComponentBootState(): Readonly<{ state: string; booted: boolean; snapshot: Record<string, unknown> }>;
export interface ComponentHtml { readonly html: string; readonly allowInlineStyles: boolean; readonly allowDataImages: boolean; }
export function componentHtml(value: unknown, options?: { allowInlineStyles?: boolean; allowDataImages?: boolean }): ComponentHtml;
export function isComponentHtml(value: unknown): value is ComponentHtml;
export class ReactiveComponentRenderer {
  constructor(options?: ComponentOptions); maxHtmlBytes: number; maxOperations: number;
  mount(component: ReactiveComponent, output: unknown, context: ReactiveComponentContext): Promise<Element>;
  update(component: ReactiveComponent, output: unknown, context: ReactiveComponentContext, options?: ComponentOptions): Promise<unknown>;
  prepare(output: unknown, document: Document, component?: ReactiveComponent | null): { fragment: DocumentFragment; policy: ComponentOptions; embedded?: boolean };
  dispose(component: ReactiveComponent, options?: ComponentOptions): Promise<void>;
}
export class ReactiveComponentMetrics {
  constructor(options?: { maxSamples?: number }); startedAt: number; maxSamples: number; counters: Record<string, number>; activeInstances: number;
  increment(name: string, amount?: number): number; gaugeActive(value: number): number; observe(name: string, value: number): void;
  snapshot(): Readonly<Record<string, unknown>>; reset(): void;
}
export class ReactiveComponentError extends Error {
  constructor(message?: string, options?: ComponentOptions); code: string; component: string | null; status: number;
  action: string | null; recoverable: boolean; details: unknown; toJSON(): Record<string, unknown>;
}
export class ReactiveComponentStateError extends ReactiveComponentError {}
export class ReactiveComponentActionError extends ReactiveComponentError {}
export class ReactiveComponentLifecycleError extends ReactiveComponentError {}
export class ReactiveComponentSecurityError extends Error { constructor(message?: string, options?: ComponentOptions); code: string; details: unknown; }
export const BLOCKED_COMPONENT_KEYS: ReadonlySet<string>;
export function normalizeComponentKey(value: unknown): string;
export function assertActionName(value: unknown): string;
export function normalizeActionDefinitions(rawActions: unknown): Map<string, ComponentOptions>;
export function parseComponentProps(value: unknown, options?: ComponentOptions): Record<string, unknown>;
export function sanitizeComponentValue(value: unknown, options?: ComponentOptions): unknown;
export function sanitizeComponentTemplate(root: Node, options?: ComponentOptions): unknown;
export function redactComponentState(value: unknown, options?: ComponentOptions): unknown;
export function safeStringify(value: unknown): string;
declare const legacyApi: { createComponent: typeof createComponent; component: typeof component; mount: typeof mount; slot: typeof slot; html: typeof html; defineWebComponent: typeof defineWebComponent; defineBladeComponent: typeof defineBladeComponent; defineWebComponents: typeof defineWebComponents; getWebComponent: typeof getWebComponent; hydrateWebComponents: typeof hydrateWebComponents; createWebComponentClass: typeof createWebComponentClass; };
export default legacyApi;
