import type { HeadMetadata } from './assets.js';
import type { RouteInput, NavigationContext, RouteGuard, RouterMiddleware } from './router.js';

export interface PageInput extends Omit<RouteInput, 'path'> {
  path?: string; name?: string; roles?: string[]; permissions?: string[];
  guards?: RouteGuard[]; policy?: (context: PageContext) => boolean | Promise<boolean>;
  hooks?: Record<string, (context: PageContext) => unknown>;
}
export interface PageContext extends NavigationContext {
  auth?: { hasAnyRole?(roles: readonly string[]): boolean | Promise<boolean>; hasEveryPermission?(permissions: readonly string[]): boolean | Promise<boolean> };
}
export class PageDefinition {
  constructor(input: PageInput);
  readonly path: string | null; readonly name: string | null;
  readonly layout: unknown; readonly component: unknown; readonly view: unknown;
  readonly loader: RouteInput['loader'] | null; readonly action: RouteInput['action'] | null;
  readonly assets: readonly unknown[]; readonly head: RouteInput['head'] | null;
  readonly middleware: readonly RouterMiddleware[]; readonly beforeEnter: readonly RouteGuard[]; readonly beforeLeave: readonly RouteGuard[];
  readonly roles: readonly string[]; readonly permissions: readonly string[];
  readonly policy: PageInput['policy'] | null; readonly pending: unknown;
  readonly errorBoundary: RouteInput['errorBoundary'] | null;
  readonly cache: Readonly<Record<string, unknown>>; readonly prefetch: Readonly<Record<string, unknown>>;
  readonly hydration: string; readonly scroll: unknown; readonly keepAlive: boolean; readonly transition: unknown;
  readonly meta: Readonly<Record<string, unknown>>; readonly hooks: Readonly<NonNullable<PageInput['hooks']>>;
  resolveHead(context: PageContext): Promise<HeadMetadata | null | undefined>;
  authorize(context: PageContext): Promise<boolean>;
  toRoute(): Record<string, unknown>;
}
export class PageBuilder {
  constructor(pathOrOptions?: string | PageInput, component?: unknown);
  value: PageInput;
  name(value: string): this; layout(value: unknown): this; component(value: unknown): this; view(value: unknown): this;
  load(value: RouteInput['loader']): this; action(value: RouteInput['action']): this;
  assets(...value: unknown[]): this; head(value: RouteInput['head']): this;
  middleware(...value: Array<RouterMiddleware | RouterMiddleware[]>): this;
  guard(value: RouteGuard | RouteGuard[]): this; beforeLeave(value: RouteGuard | RouteGuard[]): this;
  roles(...value: Array<string | string[]>): this; permissions(...value: Array<string | string[]>): this;
  policy(value: PageInput['policy']): this; pending(value: unknown): this; catch(value: RouteInput['errorBoundary']): this;
  cache(value?: string | Record<string, unknown>): this; prefetch(value?: RouteInput['prefetch']): this;
  hydrate(value?: string): this; scroll(value?: unknown): this; keepAlive(value?: boolean): this;
  transition(value: unknown): this; meta(value: Record<string, unknown>): this;
  hook(name: string, callback: (context: PageContext) => unknown): this; build(): PageDefinition;
}
export function page(pathOrOptions?: string | PageInput, component?: unknown): PageBuilder;
export function definePage(input: PageInput | PageDefinition): PageDefinition;
