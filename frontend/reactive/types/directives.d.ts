export interface DirectiveDescriptor { name: string; arg: string | null; mods: string[]; mod: Record<string, unknown>; expr: string; }
export interface DirectiveHooks { mount?(element: HTMLElement, value: unknown, args: Record<string, unknown>): void | (() => void); update?(element: HTMLElement, value: unknown, args: Record<string, unknown>): void; unmount?(element: HTMLElement): void; }
export function registerDirective(name: string, factory: (context: Record<string, unknown>) => DirectiveHooks): () => boolean;
export function unregisterDirective(name: string): boolean;
export function getDirective(name: string): Function | null;
export function hasDirective(name: string): boolean;
export function parseAttrDescriptor(name: string, value: string): DirectiveDescriptor | null;
export function applyDirectiveAttr(element: HTMLElement, descriptor: DirectiveDescriptor, context?: Record<string, unknown>, extra?: Record<string, unknown>): () => void;
export function applyDirectivesToElement(element: HTMLElement, context?: Record<string, unknown>, extra?: Record<string, unknown>): () => void;
export function applyDirectivesTree(root: Element | DocumentFragment, context?: Record<string, unknown>, extra?: Record<string, unknown>): () => void;
export function disposeNode(target: Node): void;
export function disposeTree(target: Node): void;
export function setDirectiveSchedulerPolicy(policy: { mode?: 'microtask' | 'raf' | 'idle'; budgetMs?: number }): void;
export function getDirectiveSchedulerPolicy(): { mode: string; budgetMs: number };
export function rif(element: HTMLElement, source: unknown): unknown;
export function rshow(element: HTMLElement, source: unknown): void;
export function rmodel(element: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement, signal: Function, options?: Record<string, unknown>): void;
export function rlist(parent: Node, spec: Record<string, unknown>, anchors?: Record<string, Comment>): { start: Comment; end: Comment; dispose(): void };
export function compile(root: Element | DocumentFragment, context?: Record<string, unknown>, router?: unknown): () => void;
export function htmlUnsafe(html: unknown): { __htmlUnsafe: true; html: string };
export function rbind(element: HTMLElement, key: string, source: unknown): void;
export function ron(element: HTMLElement, type: string, handler: EventListener, options?: Record<string, unknown>): () => void;
export function rlink(element: HTMLElement, router: unknown, path: string, options?: Record<string, unknown>): () => void;
export function rprefetch(element: HTMLElement, router: unknown, path: string, policy?: string): () => void;
export const rifLegacy: typeof rif;
export const rshowLegacy: typeof rshow;
export const rmodelLegacy: typeof rmodel;
export const rlistLegacy: typeof rlist;
