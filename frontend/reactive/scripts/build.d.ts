export interface LegacyBuildResult { readonly sourceFile: string; readonly outputFile: string; readonly bytes: number; readonly sha256: string; }
/** Builds the preserved legacy renderer; does not bundle the modern native-ESM package. */
export function build(options?: { root?: string; outDir?: string }): Promise<LegacyBuildResult>;
