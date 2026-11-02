export class TrustedHtml { constructor(value: unknown, metadata?: Record<string, unknown>); readonly value: string; toString(): string; }
export class TrustedModule { constructor(value: unknown, metadata?: Record<string, unknown>); readonly value: string; toString(): string; }
export class TrustedStyle { constructor(value: unknown, metadata?: Record<string, unknown>); readonly value: string; toString(): string; }
export class TrustedUrl { constructor(value: unknown, metadata?: Record<string, unknown>); readonly value: string; toString(): string; }
export class UrlPolicy { constructor(options?: Record<string, unknown>); sanitize(value: unknown, options?: Record<string, unknown>): string | null; trust(value: unknown, metadata?: Record<string, unknown>): TrustedUrl; }
export class StateSanitizer { constructor(options?: Record<string, unknown>); sanitize<T>(input: T): unknown; }
export class DomSanitizer { constructor(options?: Record<string, unknown>); sanitize(input: unknown, options?: Record<string, unknown>): string; trusted(input: unknown, metadata?: Record<string, unknown>): TrustedHtml; }
export class ImportPolicy { constructor(options?: Record<string, unknown>); register(id: string, descriptor: unknown): this; resolve(input: unknown, options?: Record<string, unknown>): Record<string, unknown> & { url: string }; trust(input: unknown, metadata?: Record<string, unknown>): TrustedModule; import(input: unknown, options?: Record<string, unknown>): Promise<Record<string, unknown>>; }
export class CspPolicy { constructor(options?: Record<string, unknown>); nonce: string | null; strict: boolean; allowEval: boolean; apply(element: Element): Element; assertEvalAllowed(): void; snapshot(): Record<string, unknown>; }
export class ReactiveSecurityPolicy { constructor(options?: Record<string, unknown>); readonly profile: string; readonly urls: UrlPolicy; readonly imports: ImportPolicy; readonly state: StateSanitizer; readonly csp: CspPolicy; readonly dom: DomSanitizer; html(value: unknown, metadata?: Record<string, unknown>): TrustedHtml; module(value: unknown, metadata?: Record<string, unknown>): TrustedModule; style(value: unknown, metadata?: Record<string, unknown>): TrustedStyle; url(value: unknown, metadata?: Record<string, unknown>): TrustedUrl; raw(value: unknown): string; trustedHtml(value: unknown, metadata?: Record<string,unknown>): TrustedHtml; trustedModule(value: unknown, metadata?: Record<string,unknown>): TrustedModule; trustedStyle(value: unknown, metadata?: Record<string,unknown>): TrustedStyle; trustedUrl(value: unknown, metadata?: Record<string,unknown>): TrustedUrl; snapshot(): Record<string, unknown>; }

export function isTrustedHtml(value: unknown): boolean;
export function isTrustedModule(value: unknown): boolean;
export function isTrustedStyle(value: unknown): boolean;
export function isTrustedUrl(value: unknown): boolean;
