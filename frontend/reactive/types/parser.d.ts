export interface TemplateToken { type: string; value?: unknown; [key: string]: unknown; }
export interface TemplateAst { type: string; children?: TemplateAst[]; [key: string]: unknown; }
export class Token implements TemplateToken { constructor(type: string,value: unknown,line?: number,position?: number); type: string; value: unknown; line?: number; position?: number; [key: string]: unknown; }
export const TokenType: Readonly<Record<'TEXT'|'MUSTACHE'|'RAW_MUSTACHE'|'DIRECTIVE'|'DIRECTIVE_END'|'EOF',string>>;
export class Lexer { constructor(input: string); tokenize(): TemplateToken[]; }
export class Parser { constructor(tokens: TemplateToken[]); parse(): TemplateAst; }
