'use strict';

const EXTENSIONS = Object.freeze({
  js: 'js', mjs: 'js', cjs: 'js', jsx: 'jsx-v4', ts: 'typescript-v4', tsx: 'tsx-v4',
  rnv: 'rawpress', rawview: 'rawpress', php: 'php', phtml: 'php', html: 'html', htm: 'html', xml: 'html', svg: 'html',
  css: 'css', scss: 'css', sass: 'css', less: 'css', json: 'json', jsonc: 'json', json5: 'json',
  sh: 'bash', bash: 'bash', zsh: 'bash', env: 'env', ini: 'env', yml: 'yaml', yaml: 'yaml',
  sql: 'sql', http: 'http', diff: 'diff', patch: 'diff', md: 'markdown-v4', markdown: 'markdown-v4', txt: 'text',
});

const MIME = Object.freeze({
  'application/javascript': 'js', 'text/javascript': 'js', 'application/typescript': 'typescript-v4', 'text/typescript': 'typescript-v4',
  'text/html': 'html', 'application/xhtml+xml': 'html', 'application/xml': 'html', 'text/xml': 'html',
  'text/css': 'css', 'application/json': 'json', 'application/sql': 'sql', 'text/markdown': 'markdown-v4',
  'application/x-httpd-php': 'php', 'application/x-sh': 'bash', 'text/x-shellscript': 'bash',
});

export class LanguageDetector {
  constructor(options = {}) { this.registry = options.registry || null; this.minimumConfidence = Number(options.minimumConfidence) || 0.45; }

  detect(source, options = {}) {
    const reasons = [];
    const candidates = new Map();
    const add = (language, score, reason) => {
      if (!language) return;
      const canonical = this.registry?.resolveName?.(language) || language;
      candidates.set(canonical, (candidates.get(canonical) || 0) + score);
      reasons.push({ language: canonical, score, reason });
    };
    const filename = String(options.filename || '');
    const extension = filename.includes('.') ? filename.split('.').pop().toLowerCase() : String(options.extension || '').replace(/^\./, '').toLowerCase();
    add(this.registry?.byExtension?.(extension) || EXTENSIONS[extension], 0.75, extension ? `extension:.${extension}` : null);
    const mime = String(options.mime || options.contentType || '').split(';')[0].trim().toLowerCase();
    add(this.registry?.byMime?.(mime) || MIME[mime], 0.8, mime ? `mime:${mime}` : null);

    const text = String(source ?? '').slice(0, Number(options.maxProbeBytes) || 32 * 1024);
    const firstLine = text.split(/\r?\n/, 1)[0];
    if (/^#!.*\b(?:bash|sh|zsh)\b/.test(firstLine)) add('bash', 0.95, 'shebang:shell');
    if (/^#!.*\bnode\b/.test(firstLine)) add('js', 0.95, 'shebang:node');
    if (/^<\?php\b/.test(text.trimStart())) add('php', 0.95, 'marker:php');
    if (/^(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|HTTP\/\d)/m.test(text)) add('http', 0.75, 'marker:http');
    if (/^diff --git |^@@ -\d+/m.test(text)) add('diff', 0.8, 'marker:diff');
    if (/^\s*(?:SELECT|INSERT|UPDATE|DELETE|CREATE|ALTER|WITH)\b/im.test(text)) add('sql', 0.65, 'marker:sql');
    if (/^\s*[{[]/.test(text) && /"[^"\n]+"\s*:/.test(text)) add('json', 0.6, 'shape:json');
    if (/<[a-z][\s\S]*>/i.test(text)) add(/@(?:if|foreach|live)|{{|{!!/.test(text) ? 'rawpress' : 'html', 0.55, 'shape:markup');
    if (/^#{1,6}\s+|```|\[[^\]]+\]\([^)]+\)/m.test(text)) add('markdown-v4', 0.55, 'shape:markdown');
    if (/\b(?:interface|type|enum|namespace)\s+[A-Za-z_$]/.test(text)) add('typescript-v4', 0.65, 'shape:typescript');
    if (/\b(?:const|let|var|function|class|import|export)\b/.test(text)) add('js', 0.45, 'shape:javascript');
    if (/^[A-Z_][A-Z0-9_]*\s*=\s*.+$/m.test(text)) add('env', 0.45, 'shape:env');

    const ranked = [...candidates].map(([language, score]) => ({ language, confidence: Math.min(1, score) })).sort((a, b) => b.confidence - a.confidence || a.language.localeCompare(b.language));
    const best = ranked[0] || { language: 'text', confidence: 0 };
    const language = best.confidence >= (options.minimumConfidence ?? this.minimumConfidence) ? best.language : 'text';
    return Object.freeze({ language, confidence: language === 'text' && best.language !== 'text' ? 0 : best.confidence, reasons: Object.freeze(reasons), candidates: Object.freeze(ranked) });
  }
}

export function detectLanguage(source, options = {}) { return new LanguageDetector(options).detect(source, options); }
export default LanguageDetector;
