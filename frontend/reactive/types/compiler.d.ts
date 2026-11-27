import type { TemplateAst } from './parser.js';
export class Compiler { constructor(ast: TemplateAst, options?: {libPath?: string; directives?: Map<string,Function>; globals?: Set<string>}); compile(): string; pushScope(names?: string[]): void; popScope(): void; isLocal(name: string): boolean; }
