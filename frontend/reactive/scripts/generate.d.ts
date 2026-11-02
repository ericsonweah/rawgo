export interface StaticGenerationOptions {
  routes: Record<string, unknown> | Map<string, unknown> | []; template?: string; templatePath?: string;
  root?: string; outDir: string; marker?: string;
  render?: (component: unknown, route: string) => unknown | Promise<unknown>;
}
export interface StaticGenerationResult { readonly outDir: string; readonly files: readonly { readonly route: string; readonly outputFile: string; readonly bytes: number; readonly sha256: string; }[]; }
export function generate(options: StaticGenerationOptions): Promise<StaticGenerationResult>;
