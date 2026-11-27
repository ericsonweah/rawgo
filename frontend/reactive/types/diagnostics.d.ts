export class ReactiveDoctor { constructor(runtime?: unknown, options?: Record<string, unknown>); run(): Promise<{ ok: boolean; checks: Array<Record<string, unknown>>; capabilities: Record<string, boolean> }>; }
export function runDoctor(runtime?: unknown, options?: Record<string, unknown>): Promise<Record<string, unknown>>;
export class SourceGraphDoctor { constructor(options?: Record<string, unknown>); run(): Record<string, unknown>; }
export class AssetDoctor { constructor(manager: unknown); run(): Record<string, unknown>; }
