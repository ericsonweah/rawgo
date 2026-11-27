import type { Signal } from './reactivity.js';
export interface LegacyRouter { start(): Promise<unknown>; destroy(): void; navigate(path: string, options?: Record<string, unknown>): Promise<unknown>; prefetch(path: string, options?: Record<string, unknown>): Promise<unknown>; route: Signal<Record<string, unknown>>; use(plugin: (router: LegacyRouter) => void): this; addGuards(guards: unknown): this; useGuard(guard: unknown): this; on(type: string, listener: Function): unknown; off(type: string, listener: Function): unknown; onError(listener: Function): unknown; serverSpaEnabled: boolean; serverSpa: unknown; }
export function createRouter(routes?: unknown[], options?: Record<string, unknown>): LegacyRouter;
export function navigate(path: string, options?: Record<string, unknown>): unknown;
export function preload(path: string, options?: Record<string, unknown>): Promise<unknown>;
export function Link(props: {to: string;params?: Record<string,unknown>;query?: Record<string,unknown>;replace?: boolean;prefetch?: string;activeClass?: string;attrs?: Record<string,unknown>}, ...children: unknown[]): HTMLAnchorElement;
export function useRoute(): Signal<Record<string, unknown>> | null;
export function useParams(): Signal<Record<string, unknown>> & { stop(): void };
export function useQuery(): Signal<Record<string, unknown>> & { stop(): void };
export function withTransitions(router: LegacyRouter, options?: Record<string, unknown>): LegacyRouter;
export function _installRouteSig(signal: Signal<Record<string, unknown>> | null): () => void;
export function _installNav(functions: { navigate?: Function; preload?: Function }): () => void;
export const ssr: { serializeInitialMatch(url: string, routes: unknown[], options?: {base?: string}): Record<string, unknown>; hydrate(router: LegacyRouter, serialized: unknown): void };
