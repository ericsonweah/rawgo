/**
 * rawgo-editor v0.1.0
 * 100% Zero-Third-Party-Dependency Browser Editing Engine for RawGo.
 * Supports Code/Plain-Text, Safe Markdown Authoring, and Canonical Structured Rich-Text.
 * Strict CSP compatible: no eval(), no new Function(), no inline event handlers.
 */
(function (globalScope) {
  'use strict';

  const VERSION = 'v0.1.0';
  const RICH_SCHEMA_VERSION = 1;

  function normalizeNewlines(text) {
    const str = String(text ?? '');
    if (str.indexOf('\r') === -1) return str;
    return str.replace(/\r\n/g, '\n').replace(/\r/g, '\n');
  }

  function escapeHTML(value) {
    return String(value ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&#34;')
      .replace(/'/g, '&#39;');
  }

  function sanitizeURL(raw, allowSafeImageData) {
    const trimmed = String(raw ?? '').trim();
    if (!trimmed) return { url: '#', safe: true };
    let cleaned = '';
    for (let i = 0; i < trimmed.length; i++) {
      const code = trimmed.charCodeAt(i);
      if (code > 0x20 && code !== 0x7f) {
        cleaned += trimmed[i];
      } else if (trimmed[i] === ' ') {
        cleaned += ' ';
      }
    }
    const candidate = cleaned.trim();
    if (!candidate) return { url: '#', safe: true };
    if (
      candidate.startsWith('#') ||
      candidate.startsWith('/') ||
      candidate.startsWith('./') ||
      candidate.startsWith('../')
    ) {
      if (candidate.startsWith('//')) {
        return { url: '#unsafe-url', safe: false };
      }
      return { url: candidate, safe: true };
    }
    const lower = candidate.toLowerCase();
    if (allowSafeImageData) {
      if (
        lower.startsWith('data:image/png;base64,') ||
        lower.startsWith('data:image/jpeg;base64,') ||
        lower.startsWith('data:image/gif;base64,') ||
        lower.startsWith('data:image/webp;base64,')
      ) {
        return { url: candidate, safe: true };
      }
    }
    const colonIdx = lower.indexOf(':');
    if (colonIdx === -1) {
      return { url: candidate, safe: true };
    }
    const scheme = lower.slice(0, colonIdx);
    if (scheme === 'http' || scheme === 'https' || scheme === 'mailto' || scheme === 'tel') {
      return { url: candidate, safe: true };
    }
    return { url: '#unsafe-url', safe: false };
  }

  // Built-in language lexical tables
  const LANGUAGE_SPECS = {
    go: {
      id: 'go',
      lineComment: '//',
      blockStart: '/*',
      blockEnd: '*/',
      keywords: new Set([
        'break', 'case', 'chan', 'const', 'continue', 'default', 'defer', 'else',
        'fallthrough', 'for', 'func', 'go', 'goto', 'if', 'import', 'interface',
        'map', 'package', 'range', 'return', 'select', 'struct', 'switch', 'type', 'var'
      ]),
      types: new Set([
        'any', 'bool', 'byte', 'comparable', 'complex64', 'complex128', 'error',
        'float32', 'float64', 'int', 'int8', 'int16', 'int32', 'int64', 'rune',
        'string', 'uint', 'uint8', 'uint16', 'uint32', 'uint64', 'uintptr'
      ]),
      builtins: new Set([
        'append', 'cap', 'clear', 'close', 'complex', 'copy', 'delete', 'imag',
        'len', 'make', 'max', 'min', 'new', 'panic', 'print', 'println', 'real', 'recover',
        'true', 'false', 'nil', 'iota'
      ])
    },
    javascript: {
      id: 'javascript',
      lineComment: '//',
      blockStart: '/*',
      blockEnd: '*/',
      keywords: new Set([
        'async', 'await', 'break', 'case', 'catch', 'class', 'const', 'continue',
        'debugger', 'default', 'delete', 'do', 'else', 'export', 'extends', 'finally',
        'for', 'from', 'function', 'if', 'import', 'in', 'instanceof', 'interface',
        'let', 'new', 'of', 'return', 'static', 'super', 'switch', 'this', 'throw',
        'try', 'type', 'typeof', 'var', 'void', 'while', 'with', 'yield'
      ]),
      types: new Set([
        'Array', 'Boolean', 'Date', 'Error', 'Map', 'Number', 'Object', 'Promise',
        'RegExp', 'Set', 'String', 'Symbol', 'Uint8Array', 'WeakMap', 'WeakSet',
        'any', 'boolean', 'never', 'number', 'string', 'unknown'
      ]),
      builtins: new Set(['console', 'document', 'fetch', 'globalThis', 'JSON', 'Math', 'null', 'true', 'false', 'undefined', 'window'])
    },
    html: {
      id: 'html',
      blockStart: '<!--',
      blockEnd: '-->',
      keywords: new Set(['doctype', 'html', 'head', 'body', 'main', 'section', 'article', 'nav', 'header', 'footer', 'form', 'input', 'textarea', 'button', 'dialog', 'table']),
      types: new Set(),
      builtins: new Set()
    },
    css: {
      id: 'css',
      blockStart: '/*',
      blockEnd: '*/',
      keywords: new Set(['@media', '@supports', '@keyframes', '@layer', '@container', 'color', 'background', 'background-color', 'border', 'display', 'flex', 'grid', 'padding', 'margin', 'color-scheme', 'outline']),
      types: new Set(['light-dark', 'var', 'calc', 'min', 'max', 'clamp', 'oklch', 'rgb', 'hsl']),
      builtins: new Set()
    },
    json: {
      id: 'json',
      keywords: new Set(['true', 'false', 'null']),
      types: new Set(),
      builtins: new Set()
    },
    markdown: {
      id: 'markdown',
      keywords: new Set(['TODO', 'NOTE', 'TIP', 'IMPORTANT', 'WARNING', 'CAUTION']),
      types: new Set(),
      builtins: new Set()
    },
    sql: {
      id: 'sql',
      lineComment: '--',
      blockStart: '/*',
      blockEnd: '*/',
      caseInsensitive: true,
      keywords: new Set([
        'SELECT', 'FROM', 'WHERE', 'INSERT', 'INTO', 'VALUES', 'UPDATE', 'SET',
        'DELETE', 'CREATE', 'TABLE', 'INDEX', 'ALTER', 'DROP', 'JOIN', 'INNER',
        'LEFT', 'RIGHT', 'FULL', 'ON', 'GROUP', 'BY', 'ORDER', 'ASC', 'DESC',
        'LIMIT', 'OFFSET', 'HAVING', 'AS', 'AND', 'OR', 'NOT', 'NULL', 'PRIMARY',
        'KEY', 'FOREIGN', 'REFERENCES', 'UNIQUE', 'DEFAULT', 'BEGIN', 'COMMIT', 'ROLLBACK'
      ]),
      types: new Set(['INT', 'INTEGER', 'BIGINT', 'TEXT', 'VARCHAR', 'BOOLEAN', 'TIMESTAMP', 'JSONB', 'UUID', 'NUMERIC']),
      builtins: new Set()
    },
    shell: {
      id: 'shell',
      lineComment: '#',
      keywords: new Set(['if', 'then', 'else', 'elif', 'fi', 'for', 'in', 'do', 'done', 'case', 'esac', 'while', 'until', 'function', 'return', 'exit', 'export', 'local', 'readonly', 'set']),
      types: new Set(),
      builtins: new Set(['echo', 'printf', 'cd', 'pwd', 'test', 'true', 'false', 'go', 'git'])
    }
  };

  const LANGUAGE_ALIASES = {
    golang: 'go',
    js: 'javascript',
    ts: 'javascript',
    typescript: 'javascript',
    jsx: 'javascript',
    tsx: 'javascript',
    htm: 'html',
    xml: 'html',
    md: 'markdown',
    gfm: 'markdown',
    postgres: 'sql',
    postgresql: 'sql',
    sqlite: 'sql',
    sh: 'shell',
    bash: 'shell',
    zsh: 'shell'
  };

  function resolveLanguageSpec(lang) {
    const key = String(lang || '').toLowerCase().trim();
    const canon = LANGUAGE_ALIASES[key] || key;
    return LANGUAGE_SPECS[canon] || null;
  }

  // Lexical syntax highlighter with fast path for very large buffers or ultra-long lines
  function highlightCodeHTML(language, code, maxHighlightChars = 120000) {
    const norm = normalizeNewlines(code);
    if (!norm) return '';
    if (norm.length > maxHighlightChars) {
      return escapeHTML(norm);
    }
    const spec = resolveLanguageSpec(language);
    if (!spec) {
      return escapeHTML(norm);
    }
    const out = [];
    let i = 0;
    const n = norm.length;
    const lineComment = spec.lineComment || '';
    const blockStart = spec.blockStart || '';
    const blockEnd = spec.blockEnd || '';

    while (i < n) {
      if (spec.id === 'markdown' && (i === 0 || norm[i - 1] === '\n') && norm[i] === '#') {
        const start = i;
        while (i < n && norm[i] !== '\n') i++;
        out.push('<span class="rge-tok-heading">' + escapeHTML(norm.slice(start, i)) + '</span>');
        continue;
      }
      if (lineComment && norm.startsWith(lineComment, i)) {
        const start = i;
        while (i < n && norm[i] !== '\n') i++;
        out.push('<span class="rge-tok-comment">' + escapeHTML(norm.slice(start, i)) + '</span>');
        continue;
      }
      if (blockStart && norm.startsWith(blockStart, i)) {
        const start = i;
        i += blockStart.length;
        const endIdx = norm.indexOf(blockEnd, i);
        if (endIdx === -1) {
          i = n;
        } else {
          i = endIdx + blockEnd.length;
        }
        out.push('<span class="rge-tok-comment">' + escapeHTML(norm.slice(start, i)) + '</span>');
        continue;
      }
      if (spec.id === 'html' && norm[i] === '<') {
        const start = i;
        i++;
        while (i < n && norm[i] !== '>') i++;
        if (i < n && norm[i] === '>') i++;
        out.push('<span class="rge-tok-tag">' + escapeHTML(norm.slice(start, i)) + '</span>');
        continue;
      }
      const ch = norm[i];
      if (ch === '"' || ch === "'" || ch === '`') {
        const start = i;
        const quote = ch;
        i++;
        while (i < n) {
          const c = norm[i];
          if (c === '\\' && quote !== '`') {
            i += 2;
            continue;
          }
          i++;
          if (c === quote || (c === '\n' && quote !== '`')) break;
        }
        out.push('<span class="rge-tok-string">' + escapeHTML(norm.slice(start, i)) + '</span>');
        continue;
      }
      if (ch >= '0' && ch <= '9') {
        const start = i;
        i++;
        while (i < n && /[0-9a-fA-FxX._]/.test(norm[i])) i++;
        out.push('<span class="rge-tok-number">' + escapeHTML(norm.slice(start, i)) + '</span>');
        continue;
      }
      if (/[a-zA-Z_@$]/.test(ch)) {
        const start = i;
        i++;
        while (i < n && /[a-zA-Z0-9_-]/.test(norm[i])) i++;
        const word = norm.slice(start, i);
        const lookup = spec.caseInsensitive ? word.toUpperCase() : word;
        let cls = '';
        if (spec.keywords.has(lookup)) {
          cls = 'rge-tok-keyword';
        } else if (spec.types.has(lookup)) {
          cls = 'rge-tok-type';
        } else if (spec.builtins.has(word) || (i < n && norm[i] === '(')) {
          cls = 'rge-tok-function';
        }
        if (cls) {
          out.push('<span class="' + cls + '">' + escapeHTML(word) + '</span>');
        } else {
          out.push(escapeHTML(word));
        }
        continue;
      }
      if ('+-*/%=!<>&|^~?'.indexOf(ch) !== -1) {
        const start = i;
        while (i < n && '+-*/%=!<>&|^~?'.indexOf(norm[i]) !== -1) i++;
        out.push('<span class="rge-tok-operator">' + escapeHTML(norm.slice(start, i)) + '</span>');
        continue;
      }
      out.push(escapeHTML(ch));
      i++;
    }
    return out.join('');
  }

  // Safe Client-Side CommonMark + GFM Markdown Renderer
  function renderInlineMarkdownSafe(text) {
    let out = '';
    let i = 0;
    const n = text.length;
    while (i < n) {
      if (text[i] === '\\' && i + 1 < n && '\\`*_{}[]()#+-.!|~<>'.indexOf(text[i + 1]) !== -1) {
        out += escapeHTML(text[i + 1]);
        i += 2;
        continue;
      }
      if (text[i] === '`') {
        const end = text.indexOf('`', i + 1);
        if (end !== -1) {
          out += '<code class="rge-md-inline-code">' + escapeHTML(text.slice(i + 1, end)) + '</code>';
          i = end + 1;
          continue;
        }
      }
      if (text.startsWith('![', i)) {
        const closeBracket = text.indexOf(']', i + 2);
        if (closeBracket !== -1 && text[closeBracket + 1] === '(') {
          const closeParen = text.indexOf(')', closeBracket + 2);
          if (closeParen !== -1) {
            const alt = text.slice(i + 2, closeBracket);
            const rawTarget = text.slice(closeBracket + 2, closeParen).trim().split(/\s+/)[0] || '';
            const check = sanitizeURL(rawTarget, true);
            if (check.safe) {
              out += '<img class="rge-md-img" src="' + escapeHTML(check.url) + '" alt="' + escapeHTML(alt) + '">';
            } else {
              out += '<span class="rge-md-unsafe-img">[Blocked Image: ' + escapeHTML(alt) + ']</span>';
            }
            i = closeParen + 1;
            continue;
          }
        }
      }
      if (text[i] === '[') {
        const closeBracket = text.indexOf(']', i + 1);
        if (closeBracket !== -1 && text[closeBracket + 1] === '(') {
          const closeParen = text.indexOf(')', closeBracket + 2);
          if (closeParen !== -1) {
            const label = text.slice(i + 1, closeBracket);
            const rawTarget = text.slice(closeBracket + 2, closeParen).trim().split(/\s+/)[0] || '';
            const check = sanitizeURL(rawTarget, false);
            out += '<a class="rge-md-link" href="' + escapeHTML(check.url) + '" rel="noopener noreferrer">' + renderInlineMarkdownSafe(label) + '</a>';
            i = closeParen + 1;
            continue;
          }
        }
      }
      if (text.startsWith('**', i) || text.startsWith('__', i)) {
        const delim = text.slice(i, i + 2);
        const end = text.indexOf(delim, i + 2);
        if (end > i + 2) {
          out += '<strong>' + renderInlineMarkdownSafe(text.slice(i + 2, end)) + '</strong>';
          i = end + 2;
          continue;
        }
      }
      if (text.startsWith('~~', i)) {
        const end = text.indexOf('~~', i + 2);
        if (end > i + 2) {
          out += '<del>' + renderInlineMarkdownSafe(text.slice(i + 2, end)) + '</del>';
          i = end + 2;
          continue;
        }
      }
      if (text[i] === '*' || text[i] === '_') {
        const delim = text[i];
        const end = text.indexOf(delim, i + 1);
        if (end > i + 1 && text[i + 1] !== ' ') {
          out += '<em>' + renderInlineMarkdownSafe(text.slice(i + 1, end)) + '</em>';
          i = end + 1;
          continue;
        }
      }
      if (text[i] === '\n') {
        out += '<br>\n';
        i++;
        continue;
      }
      out += escapeHTML(text[i]);
      i++;
    }
    return out;
  }

  function renderMarkdownSafe(markdown) {
    const norm = normalizeNewlines(markdown);
    const lines = norm.split('\n');
    const out = [];
    let i = 0;
    const n = lines.length;

    while (i < n) {
      const line = lines[i];
      const trimmed = line.trim();
      if (!trimmed) {
        i++;
        continue;
      }
      if (trimmed.startsWith('```') || trimmed.startsWith('~~~')) {
        const fence = trimmed.slice(0, 3);
        const lang = trimmed.slice(3).trim().split(/\s+/)[0] || '';
        i++;
        const codeLines = [];
        while (i < n && !lines[i].trim().startsWith(fence)) {
          codeLines.push(lines[i]);
          i++;
        }
        if (i < n) i++;
        const rawCode = codeLines.join('\n');
        out.push(
          '<pre class="rge-md-pre"' +
            (lang ? ' data-language="' + escapeHTML(lang) + '"' : '') +
            '><code class="rge-md-code">' +
            (lang ? highlightCodeHTML(lang, rawCode) : escapeHTML(rawCode)) +
            '</code></pre>'
        );
        continue;
      }
      if (/^(---|\*\*\*|___)\s*$/.test(trimmed)) {
        out.push('<hr class="rge-md-hr">');
        i++;
        continue;
      }
      const headingMatch = /^(#{1,6})\s+(.*)$/.exec(trimmed);
      if (headingMatch) {
        const lvl = headingMatch[1].length;
        const body = headingMatch[2].replace(/\s+#+\s*$/, '');
        out.push('<h' + lvl + ' class="rge-md-h' + lvl + '">' + renderInlineMarkdownSafe(body) + '</h' + lvl + '>');
        i++;
        continue;
      }
      if (trimmed.startsWith('>')) {
        const quoteLines = [];
        while (i < n && lines[i].trim().startsWith('>')) {
          quoteLines.push(lines[i].trim().replace(/^>\s?/, ''));
          i++;
        }
        out.push('<blockquote class="rge-md-blockquote">' + renderMarkdownSafe(quoteLines.join('\n')) + '</blockquote>');
        continue;
      }
      if (
        i + 1 < n &&
        line.includes('|') &&
        /^\s*\|?(\s*:?-+:?\s*\|)+\s*:?-+:?\s*\|?\s*$/.test(lines[i + 1])
      ) {
        const splitCells = (rowStr) =>
          rowStr
            .trim()
            .replace(/^\|/, '')
            .replace(/\|$/, '')
            .split('|')
            .map((c) => c.trim());
        const headers = splitCells(line);
        i += 2;
        let tbl = '<table class="rge-md-table"><thead><tr>';
        for (const h of headers) {
          tbl += '<th scope="col">' + renderInlineMarkdownSafe(h) + '</th>';
        }
        tbl += '</tr></thead><tbody>';
        while (i < n && lines[i].trim().includes('|')) {
          const cells = splitCells(lines[i]);
          tbl += '<tr>';
          for (let c = 0; c < headers.length; c++) {
            tbl += '<td>' + renderInlineMarkdownSafe(cells[c] || '') + '</td>';
          }
          tbl += '</tr>';
          i++;
        }
        tbl += '</tbody></table>';
        out.push(tbl);
        continue;
      }
      if (/^[-*+]\s+/.test(trimmed)) {
        let ul = '<ul class="rge-md-ul">';
        while (i < n && /^[-*+]\s+/.test(lines[i].trim())) {
          const body = lines[i].trim().replace(/^[-*+]\s+/, '');
          if (body.startsWith('[ ] ') || body === '[ ]') {
            ul += '<li class="rge-md-task-item"><input type="checkbox" disabled> ' + renderInlineMarkdownSafe(body.slice(3).trim()) + '</li>';
          } else if (/^\[[xX]\](\s+|$)/.test(body)) {
            ul += '<li class="rge-md-task-item"><input type="checkbox" disabled checked> ' + renderInlineMarkdownSafe(body.slice(3).trim()) + '</li>';
          } else {
            ul += '<li>' + renderInlineMarkdownSafe(body) + '</li>';
          }
          i++;
        }
        ul += '</ul>';
        out.push(ul);
        continue;
      }
      if (/^\d+\.\s+/.test(trimmed)) {
        let ol = '<ol class="rge-md-ol">';
        while (i < n && /^\d+\.\s+/.test(lines[i].trim())) {
          const body = lines[i].trim().replace(/^\d+\.\s+/, '');
          ol += '<li>' + renderInlineMarkdownSafe(body) + '</li>';
          i++;
        }
        ol += '</ol>';
        out.push(ol);
        continue;
      }
      const paraLines = [];
      while (i < n) {
        const t = lines[i].trim();
        if (
          !t ||
          t.startsWith('```') ||
          t.startsWith('~~~') ||
          t.startsWith('>') ||
          /^(#{1,6})\s+/.test(t) ||
          /^[-*+]\s+/.test(t) ||
          /^\d+\.\s+/.test(t) ||
          /^(---|\*\*\*|___)\s*$/.test(t)
        ) {
          break;
        }
        paraLines.push(t);
        i++;
      }
      out.push('<p class="rge-md-p">' + renderInlineMarkdownSafe(paraLines.join('\n')) + '</p>');
    }
    return out.join('\n');
  }

  // Canonical Structured Rich-Text Client Schema & Sanitizer
  function normalizeRichDocument(doc) {
    const blocks = Array.isArray(doc?.blocks) ? doc.blocks : [];
    let seq = 1;
    const nextId = (existing) => {
      const clean = String(existing || '').replace(/[^a-zA-Z0-9_-]/g, '');
      return clean || 'blk_' + seq++;
    };
    const normSpans = (spans) => {
      const merged = [];
      for (const sp of Array.isArray(spans) ? spans : []) {
        const text = normalizeNewlines(sp?.text ?? '');
        if (!text) continue;
        const markMap = new Map();
        for (const m of Array.isArray(sp?.marks) ? sp.marks : []) {
          if (m?.type === 'bold' || m?.type === 'italic' || m?.type === 'code' || m?.type === 'strikethrough') {
            markMap.set(m.type, { type: m.type });
          } else if (m?.type === 'link') {
            const check = sanitizeURL(m.href, false);
            markMap.set('link', { type: 'link', href: check.url, title: String(m.title || '').trim() || undefined });
          }
        }
        const order = ['bold', 'italic', 'strikethrough', 'code', 'link'];
        const marks = [];
        for (const t of order) {
          if (markMap.has(t)) marks.push(markMap.get(t));
        }
        const prev = merged[merged.length - 1];
        if (prev && JSON.stringify(prev.marks || []) === JSON.stringify(marks)) {
          prev.text += text;
        } else {
          merged.push(marks.length ? { text, marks } : { text });
        }
      }
      return merged.length ? merged : [{ text: '' }];
    };

    const normBlocks = [];
    for (const b of blocks) {
      const type = b?.type || 'paragraph';
      const id = nextId(b?.id);
      if (type === 'heading') {
        const level = Math.max(1, Math.min(6, Number(b?.level) || 2));
        normBlocks.push({ id, type: 'heading', level, spans: normSpans(b.spans) });
      } else if (type === 'code_block') {
        normBlocks.push({
          id,
          type: 'code_block',
          language: String(b?.language || '').replace(/[^a-zA-Z0-9_+-]/g, ''),
          code: normalizeNewlines(b?.code ?? '')
        });
      } else if (type === 'blockquote') {
        normBlocks.push({ id, type: 'blockquote', spans: normSpans(b.spans) });
      } else if (type === 'bullet_list' || type === 'ordered_list') {
        const items = (Array.isArray(b?.items) ? b.items : []).map((it) => ({
          id: nextId(it?.id),
          type: 'list_item',
          checked: typeof it?.checked === 'boolean' ? it.checked : undefined,
          spans: normSpans(it?.spans)
        }));
        if (!items.length) items.push({ id: nextId(''), type: 'list_item', spans: [{ text: '' }] });
        normBlocks.push({
          id,
          type,
          start: type === 'ordered_list' ? Math.max(1, Number(b?.start) || 1) : undefined,
          items
        });
      } else if (type === 'horizontal_rule') {
        normBlocks.push({ id, type: 'horizontal_rule' });
      } else if (type === 'table') {
        const headers = (Array.isArray(b?.headers) ? b.headers : []).map((cell) => normSpans(cell));
        const rows = (Array.isArray(b?.rows) ? b.rows : []).map((row) =>
          (Array.isArray(row) ? row : []).map((cell) => normSpans(cell))
        );
        normBlocks.push({ id, type: 'table', headers, rows });
      } else {
        normBlocks.push({ id, type: 'paragraph', spans: normSpans(b?.spans) });
      }
    }
    if (!normBlocks.length) {
      normBlocks.push({ id: nextId(''), type: 'paragraph', spans: [{ text: '' }] });
    }
    return { schemaVersion: RICH_SCHEMA_VERSION, blocks: normBlocks };
  }

  function renderRichSpansToHTML(spans) {
    let htmlOut = '';
    for (const sp of Array.isArray(spans) ? spans : []) {
      let text = escapeHTML(sp.text || '').replace(/\n/g, '<br>');
      const marks = Array.isArray(sp.marks) ? sp.marks : [];
      for (let i = marks.length - 1; i >= 0; i--) {
        const m = marks[i];
        if (m.type === 'bold') text = '<strong>' + text + '</strong>';
        else if (m.type === 'italic') text = '<em>' + text + '</em>';
        else if (m.type === 'strikethrough') text = '<del>' + text + '</del>';
        else if (m.type === 'code') text = '<code>' + text + '</code>';
        else if (m.type === 'link') {
          const check = sanitizeURL(m.href, false);
          const titleAttr = m.title ? ' title="' + escapeHTML(m.title) + '"' : '';
          text = '<a href="' + escapeHTML(check.url) + '" rel="noopener noreferrer"' + titleAttr + '>' + text + '</a>';
        }
      }
      htmlOut += text;
    }
    return htmlOut;
  }

  function renderRichDocumentToHTML(doc) {
    const norm = normalizeRichDocument(doc);
    const out = [];
    for (const b of norm.blocks) {
      const idAttr = ' data-block-id="' + escapeHTML(b.id) + '"';
      if (b.type === 'heading') {
        out.push('<h' + b.level + idAttr + '>' + renderRichSpansToHTML(b.spans) + '</h' + b.level + '>');
      } else if (b.type === 'blockquote') {
        out.push('<blockquote' + idAttr + '>' + renderRichSpansToHTML(b.spans) + '</blockquote>');
      } else if (b.type === 'code_block') {
        const langAttr = b.language ? ' data-language="' + escapeHTML(b.language) + '"' : '';
        out.push('<pre' + idAttr + langAttr + '><code>' + escapeHTML(b.code) + '</code></pre>');
      } else if (b.type === 'bullet_list' || b.type === 'ordered_list') {
        const tag = b.type === 'ordered_list' ? 'ol' : 'ul';
        const startAttr = b.type === 'ordered_list' && b.start > 1 ? ' start="' + b.start + '"' : '';
        let listHTML = '<' + tag + idAttr + startAttr + '>\n';
        for (const item of b.items) {
          const chkAttr = typeof item.checked === 'boolean' ? ' data-checked="' + item.checked + '"' : '';
          listHTML += '<li data-block-id="' + escapeHTML(item.id) + '"' + chkAttr + '>' + renderRichSpansToHTML(item.spans) + '</li>\n';
        }
        listHTML += '</' + tag + '>';
        out.push(listHTML);
      } else if (b.type === 'horizontal_rule') {
        out.push('<hr' + idAttr + '>');
      } else if (b.type === 'table') {
        let tbl = '<table' + idAttr + '>\n';
        if (b.headers?.length) {
          tbl += '<thead><tr>';
          for (const cell of b.headers) tbl += '<th scope="col">' + renderRichSpansToHTML(cell) + '</th>';
          tbl += '</tr></thead>\n';
        }
        tbl += '<tbody>\n';
        for (const row of b.rows || []) {
          tbl += '<tr>';
          for (const cell of row) tbl += '<td>' + renderRichSpansToHTML(cell) + '</td>';
          tbl += '</tr>\n';
        }
        tbl += '</tbody></table>';
        out.push(tbl);
      } else {
        out.push('<p' + idAttr + '>' + renderRichSpansToHTML(b.spans) + '</p>');
      }
    }
    return out.join('\n');
  }

  function importRichHTMLInBrowser(rawHTML) {
    const parser = new DOMParser();
    const dom = parser.parseFromString(String(rawHTML ?? ''), 'text/html');
    const DROPPED = new Set([
      'SCRIPT', 'STYLE', 'IFRAME', 'OBJECT', 'EMBED', 'APPLET', 'SVG', 'MATH',
      'HEAD', 'TITLE', 'META', 'LINK', 'BASE', 'FORM', 'INPUT', 'BUTTON', 'TEXTAREA', 'SELECT', 'NOSCRIPT', 'TEMPLATE'
    ]);
    const blocks = [];
    let seq = 1;
    const nextId = (existing) => {
      const clean = String(existing || '').replace(/[^a-zA-Z0-9_-]/g, '');
      return clean || 'blk_' + seq++;
    };

    const extractInlineSpans = (node, activeMarks = []) => {
      const spans = [];
      for (const child of node.childNodes) {
        if (child.nodeType === Node.TEXT_NODE) {
          const txt = child.nodeValue.replace(/[ \t\r]+/g, ' ');
          if (txt) spans.push({ text: txt, marks: activeMarks.map((m) => ({ ...m })) });
        } else if (child.nodeType === Node.ELEMENT_NODE) {
          const tag = child.tagName.toUpperCase();
          if (DROPPED.has(tag)) continue;
          if (tag === 'BR') {
            spans.push({ text: '\n', marks: activeMarks.map((m) => ({ ...m })) });
            continue;
          }
          const nextMarks = activeMarks.map((m) => ({ ...m }));
          if (tag === 'STRONG' || tag === 'B') nextMarks.push({ type: 'bold' });
          else if (tag === 'EM' || tag === 'I') nextMarks.push({ type: 'italic' });
          else if (tag === 'DEL' || tag === 'S' || tag === 'STRIKE') nextMarks.push({ type: 'strikethrough' });
          else if (tag === 'CODE') nextMarks.push({ type: 'code' });
          else if (tag === 'A') {
            const check = sanitizeURL(child.getAttribute('href') || '', false);
            nextMarks.push({ type: 'link', href: check.url, title: child.getAttribute('title') || undefined });
          }
          spans.push(...extractInlineSpans(child, nextMarks));
        }
      }
      return spans;
    };

    const walkBlocks = (container) => {
      for (const child of container.childNodes) {
        if (child.nodeType === Node.TEXT_NODE) {
          const txt = child.nodeValue.trim();
          if (txt) {
            blocks.push({ id: nextId(''), type: 'paragraph', spans: [{ text: txt }] });
          }
          continue;
        }
        if (child.nodeType !== Node.ELEMENT_NODE) continue;
        const tag = child.tagName.toUpperCase();
        if (DROPPED.has(tag)) continue;
        const bid = nextId(child.getAttribute('data-block-id'));
        if (/^H[1-6]$/.test(tag)) {
          blocks.push({ id: bid, type: 'heading', level: Number(tag[1]), spans: extractInlineSpans(child) });
        } else if (tag === 'PRE') {
          const lang = child.getAttribute('data-language') || '';
          blocks.push({ id: bid, type: 'code_block', language: lang, code: normalizeNewlines(child.textContent || '') });
        } else if (tag === 'BLOCKQUOTE') {
          blocks.push({ id: bid, type: 'blockquote', spans: extractInlineSpans(child) });
        } else if (tag === 'UL' || tag === 'OL') {
          const items = [];
          for (const li of child.querySelectorAll(':scope > li')) {
            const chkAttr = li.getAttribute('data-checked');
            items.push({
              id: nextId(li.getAttribute('data-block-id')),
              type: 'list_item',
              checked: chkAttr === 'true' ? true : chkAttr === 'false' ? false : undefined,
              spans: extractInlineSpans(li)
            });
          }
          blocks.push({
            id: bid,
            type: tag === 'OL' ? 'ordered_list' : 'bullet_list',
            start: tag === 'OL' ? Number(child.getAttribute('start') || 1) : undefined,
            items
          });
        } else if (tag === 'HR') {
          blocks.push({ id: bid, type: 'horizontal_rule' });
        } else if (tag === 'TABLE') {
          const headers = [];
          const rows = [];
          const ths = child.querySelectorAll('thead tr th, thead tr td');
          if (ths.length) {
            for (const th of ths) headers.push(extractInlineSpans(th));
          }
          const trs = child.querySelectorAll('tbody tr, :scope > tr');
          for (const tr of trs) {
            const row = [];
            for (const td of tr.querySelectorAll('td, th')) {
              row.push(extractInlineSpans(td));
            }
            if (row.length) rows.push(row);
          }
          blocks.push({ id: bid, type: 'table', headers, rows });
        } else if (tag === 'P') {
          blocks.push({ id: bid, type: 'paragraph', spans: extractInlineSpans(child) });
        } else if (tag === 'DIV' || tag === 'SECTION' || tag === 'ARTICLE' || tag === 'MAIN') {
          const hasBlockChild = Array.from(child.children).some((el) =>
            /^(P|H[1-6]|PRE|BLOCKQUOTE|UL|OL|TABLE|HR|DIV|SECTION|ARTICLE)$/.test(el.tagName)
          );
          if (hasBlockChild) {
            walkBlocks(child);
          } else {
            blocks.push({ id: bid, type: 'paragraph', spans: extractInlineSpans(child) });
          }
        } else {
          blocks.push({ id: bid, type: 'paragraph', spans: extractInlineSpans(child) });
        }
      }
    };

    walkBlocks(dom.body);
    return normalizeRichDocument({ schemaVersion: RICH_SCHEMA_VERSION, blocks });
  }

  function richDocumentToMarkdown(doc) {
    const norm = normalizeRichDocument(doc);
    const spanMd = (spans) =>
      (spans || [])
        .map((sp) => {
          let t = sp.text || '';
          const marks = sp.marks || [];
          for (let i = marks.length - 1; i >= 0; i--) {
            const m = marks[i];
            if (m.type === 'code') t = '`' + t + '`';
            else if (m.type === 'strikethrough') t = '~~' + t + '~~';
            else if (m.type === 'italic') t = '*' + t + '*';
            else if (m.type === 'bold') t = '**' + t + '**';
            else if (m.type === 'link') t = '[' + t + '](' + sanitizeURL(m.href, false).url + ')';
          }
          return t;
        })
        .join('');

    const parts = [];
    for (const b of norm.blocks) {
      if (b.type === 'heading') parts.push('#'.repeat(b.level) + ' ' + spanMd(b.spans));
      else if (b.type === 'code_block') parts.push('```' + (b.language || '') + '\n' + (b.code || '') + '\n```');
      else if (b.type === 'blockquote') {
        parts.push(
          spanMd(b.spans)
            .split('\n')
            .map((l) => '> ' + l)
            .join('\n')
        );
      } else if (b.type === 'bullet_list') {
        parts.push(
          (b.items || [])
            .map((it) => {
              const p = it.checked === true ? '- [x] ' : it.checked === false ? '- [ ] ' : '- ';
              return p + spanMd(it.spans);
            })
            .join('\n')
        );
      } else if (b.type === 'ordered_list') {
        const start = b.start || 1;
        parts.push((b.items || []).map((it, idx) => start + idx + '. ' + spanMd(it.spans)).join('\n'));
      } else if (b.type === 'horizontal_rule') parts.push('---');
      else parts.push(spanMd(b.spans));
    }
    return parts.join('\n\n') + '\n';
  }

  // Main RawGoEditor instance class
  class RawGoEditorInstance {
    constructor(target, options = {}) {
      if (!target) {
        throw new TypeError('RawGoEditor requires a valid DOM target element or selector.');
      }
      const resolved = typeof target === 'string' ? document.querySelector(target) : target;
      if (!resolved) {
        throw new Error('RawGoEditor target element not found.');
      }

      this.destroyed = false;
      this.abortController = new AbortController();
      this.listeners = new Map();
      this.extensions = [];
      this.timers = new Set();
      this.inflightAborts = new Set();

      // Progressive enhancement detection if target is a <textarea>
      if (resolved.tagName === 'TEXTAREA') {
        this.sourceTextarea = resolved;
        this.host = document.createElement('div');
        this.sourceTextarea.insertAdjacentElement('afterend', this.host);
        this.sourceTextarea.classList.add('rge-visually-hidden');
        this.sourceTextarea.setAttribute('tabindex', '-1');
        this.sourceTextarea.setAttribute('aria-hidden', 'true');
      } else {
        this.sourceTextarea = null;
        this.host = resolved;
      }

      const ds = this.sourceTextarea?.dataset || this.host.dataset || {};
      this.documentId = options.documentId || ds.documentId || 'untitled';
      this.title = options.title || ds.title || this.documentId;
      this.mode = options.mode || ds.mode || 'code';
      this.language = options.language || ds.language || (this.mode === 'markdown' ? 'markdown' : 'go');
      this.endpoint = options.endpoint || ds.endpoint || '';
      this.readOnly = Boolean(options.readOnly ?? (this.sourceTextarea?.readOnly || ds.readonly !== undefined));
      this.wordWrap = Boolean(options.wordWrap ?? true);
      this.tabSize = Number(options.tabSize) || 4;
      this.maxHistory = Number(options.maxHistory) || 200;
      this.groupWindowMs = Number(options.groupWindowMs) || 600;
      this.autosaveMs = Number(options.autosaveMs ?? ds.autosaveMs ?? 0);
      this.storagePrefix = options.storagePrefix || 'rawgo_editor_draft';
      this.storageScope = options.storageScope || ds.storageScope || 'default';
      this.recoverDraft = options.recoverDraft !== false && ds.recoverDraft !== 'false';
      this.maxDraftBytes = Number(options.maxDraftBytes) || 262144;
      this.draftTTLMs = Number(options.draftTTLMs) || 86400000;
      this.csrfToken = options.csrfToken || ds.csrfToken || '';
      this.actorId = options.actorId || ds.actorId || 'browser-client';

      const initialText = normalizeNewlines(
        options.value !== undefined
          ? options.value
          : this.sourceTextarea
          ? this.sourceTextarea.value
          : this.host.textContent || ''
      );

      this.content = initialText;
      this.richDocument =
        this.mode === 'richtext'
          ? options.richDocument
            ? normalizeRichDocument(options.richDocument)
            : initialText.trim().startsWith('{')
            ? (() => {
                try {
                  return normalizeRichDocument(JSON.parse(initialText));
                } catch {
                  return importRichHTMLInBrowser('<p>' + escapeHTML(initialText) + '</p>');
                }
              })()
            : importRichHTMLInBrowser('<p>' + escapeHTML(initialText) + '</p>')
          : null;

      if (this.mode === 'richtext' && this.richDocument) {
        this.content = richDocumentToMarkdown(this.richDocument);
      }

      this.selection = { anchor: 0, focus: 0 };
      this.undoStack = [];
      this.redoStack = [];
      this.composing = false;
      this.reentrantLock = false;

      // Revision & Autosave state machine
      this.baseRevision = Number(options.revision || ds.revision || 0);
      this.localVersion = 1;
      this.savedLocalVersion = 1;
      this.clientSaveSeq = 0;
      this.highestAppliedSaveSeq = 0;
      this.pendingSaves = 0;
      this.lastConflict = null;
      this.statusState = 'saved';
      this.previewVisible = Boolean(options.previewVisible ?? (this.mode === 'markdown'));

      this.keymap = new Map([
        ['Mod-z', () => this.undo()],
        ['Mod-Shift-z', () => this.redo()],
        ['Mod-y', () => this.redo()],
        ['Mod-f', () => this.toggleFindBar(true)],
        ['Mod-b', () => this.executeCommand('markdown.bold')],
        ['Mod-i', () => this.executeCommand('markdown.italic')],
        ['Mod-e', () => this.executeCommand('markdown.code')],
        ['Mod-k', () => this.executeCommand('markdown.link')],
        ['Mod-s', () => this.save()],
        ['Alt-z', () => this.toggleWordWrap()],
        ['Mod-/', () => this.toggleLineComment()]
      ]);
      if (options.keymap && typeof options.keymap === 'object') {
        for (const [k, fn] of Object.entries(options.keymap)) {
          this.keymap.set(k, fn);
        }
      }

      this._buildDOM();
      this._bindEvents();
      this._checkDraftRecoveryOnBoot();
      this._syncUI();
    }

    _buildDOM() {
      this.rootEl = document.createElement('div');
      this.rootEl.className = 'rge-root';
      this.rootEl.dataset.mode = this.mode;
      this.rootEl.dataset.wrap = String(this.wordWrap);
      this.rootEl.dataset.documentId = this.documentId;

      // 1. Accessible Toolbar with roving tabindex
      this.toolbarEl = document.createElement('div');
      this.toolbarEl.className = 'rge-toolbar';
      this.toolbarEl.setAttribute('role', 'toolbar');
      this.toolbarEl.setAttribute('aria-label', 'Editor formatting and tools');

      const buttons = [
        { id: 'undo', label: 'Undo', cmd: 'editor.undo', title: 'Undo (Ctrl/Cmd+Z)' },
        { id: 'redo', label: 'Redo', cmd: 'editor.redo', title: 'Redo (Ctrl/Cmd+Shift+Z)' },
        { id: 'bold', label: 'Bold', cmd: 'markdown.bold', title: 'Bold (Ctrl/Cmd+B)', modes: ['markdown', 'richtext'] },
        { id: 'italic', label: 'Italic', cmd: 'markdown.italic', title: 'Italic (Ctrl/Cmd+I)', modes: ['markdown', 'richtext'] },
        { id: 'code', label: 'Code', cmd: 'markdown.code', title: 'Inline Code (Ctrl/Cmd+E)', modes: ['markdown', 'richtext'] },
        { id: 'link', label: 'Link', cmd: 'markdown.link', title: 'Insert Link (Ctrl/Cmd+K)', modes: ['markdown', 'richtext'] },
        { id: 'heading', label: 'H2', cmd: 'richtext.heading', title: 'Toggle Heading', modes: ['markdown', 'richtext'] },
        { id: 'indent', label: 'Indent', cmd: 'editor.indent', title: 'Indent Selection (Tab)', modes: ['code', 'plaintext', 'markdown'] },
        { id: 'outdent', label: 'Outdent', cmd: 'editor.outdent', title: 'Outdent Selection (Shift+Tab)', modes: ['code', 'plaintext', 'markdown'] },
        { id: 'find', label: 'Find', cmd: 'editor.find', title: 'Find and Replace (Ctrl/Cmd+F)', toggle: true },
        { id: 'wrap', label: 'Wrap', cmd: 'editor.toggleWrap', title: 'Toggle Word Wrap (Alt+Z)', toggle: true, pressed: this.wordWrap },
        { id: 'preview', label: 'Preview', cmd: 'markdown.preview', title: 'Toggle Safe Preview', modes: ['markdown', 'richtext'], toggle: true, pressed: this.previewVisible },
        { id: 'save', label: 'Save', cmd: 'editor.save', title: 'Save Document (Ctrl/Cmd+S)' }
      ];

      this.toolbarButtons = [];
      buttons.forEach((b, idx) => {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'rge-btn';
        btn.dataset.rgeCommand = b.cmd;
        btn.dataset.rgeBtnId = b.id;
        if (b.modes) btn.dataset.rgeModes = b.modes.join(',');
        btn.textContent = b.label;
        btn.setAttribute('aria-label', b.title);
        btn.title = b.title;
        if (b.toggle) {
          btn.setAttribute('aria-pressed', String(Boolean(b.pressed)));
        }
        btn.setAttribute('tabindex', idx === 0 ? '0' : '-1');
        this.toolbarEl.appendChild(btn);
        this.toolbarButtons.push(btn);
      });

      // 2. Find & Replace Bar
      this.findBarEl = document.createElement('div');
      this.findBarEl.className = 'rge-findbar';
      this.findBarEl.hidden = true;
      this.findBarEl.setAttribute('role', 'region');
      this.findBarEl.setAttribute('aria-label', 'Find and Replace');

      this.findInputEl = document.createElement('input');
      this.findInputEl.type = 'text';
      this.findInputEl.className = 'rge-input';
      this.findInputEl.placeholder = 'Find literal...';
      this.findInputEl.setAttribute('aria-label', 'Find text');

      this.replaceInputEl = document.createElement('input');
      this.replaceInputEl.type = 'text';
      this.replaceInputEl.className = 'rge-input';
      this.replaceInputEl.placeholder = 'Replace with...';
      this.replaceInputEl.setAttribute('aria-label', 'Replace text');

      const makeFindBtn = (label, action) => {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'rge-btn';
        btn.dataset.rgeFindAction = action;
        btn.textContent = label;
        return btn;
      };

      this.findCountEl = document.createElement('span');
      this.findCountEl.className = 'rge-find-count';
      this.findCountEl.textContent = '0 matches';

      this.findBarEl.append(
        this.findInputEl,
        this.replaceInputEl,
        makeFindBtn('Find Next', 'next'),
        makeFindBtn('Replace', 'replace'),
        makeFindBtn('Replace All', 'replaceAll'),
        this.findCountEl,
        makeFindBtn('Close', 'close')
      );

      // 3. Main Workspace (Code/Text Pane + RichText Pane + Safe Preview Pane)
      this.workspaceEl = document.createElement('div');
      this.workspaceEl.className = 'rge-workspace';

      this.codePaneEl = document.createElement('div');
      this.codePaneEl.className = 'rge-code-pane';

      this.gutterEl = document.createElement('div');
      this.gutterEl.className = 'rge-gutter';
      this.gutterEl.setAttribute('aria-hidden', 'true');

      this.stageEl = document.createElement('div');
      this.stageEl.className = 'rge-stage';

      this.backdropEl = document.createElement('pre');
      this.backdropEl.className = 'rge-backdrop';
      this.backdropEl.setAttribute('aria-hidden', 'true');

      this.textareaEl = document.createElement('textarea');
      this.textareaEl.className = 'rge-textarea';
      this.textareaEl.spellcheck = this.mode === 'markdown' || this.mode === 'plaintext';
      this.textareaEl.autocapitalize = 'off';
      this.textareaEl.autocomplete = 'off';
      this.textareaEl.setAttribute('role', 'textbox');
      this.textareaEl.setAttribute('aria-multiline', 'true');
      this.textareaEl.setAttribute('aria-label', this.title + ' editor content');
      this.textareaEl.readOnly = this.readOnly;
      this.textareaEl.value = this.content;

      this.stageEl.append(this.backdropEl, this.textareaEl);
      this.codePaneEl.append(this.gutterEl, this.stageEl);

      // Structured Rich-Text authoring surface
      this.richPaneEl = document.createElement('div');
      this.richPaneEl.className = 'rge-richtext-pane';
      this.richPaneEl.setAttribute('role', 'textbox');
      this.richPaneEl.setAttribute('aria-multiline', 'true');
      this.richPaneEl.setAttribute('aria-label', this.title + ' rich text editor');
      this.richPaneEl.contentEditable = this.readOnly ? 'false' : 'true';
      this.richPaneEl.hidden = this.mode !== 'richtext';

      // Safe Preview Pane
      this.previewPaneEl = document.createElement('div');
      this.previewPaneEl.className = 'rge-preview-pane';
      this.previewPaneEl.setAttribute('role', 'region');
      this.previewPaneEl.setAttribute('aria-label', 'Safe Document Preview');
      this.previewPaneEl.hidden = !this.previewVisible;

      this.workspaceEl.append(this.codePaneEl, this.richPaneEl, this.previewPaneEl);

      // 4. Conflict Resolution Banner
      this.conflictBannerEl = document.createElement('div');
      this.conflictBannerEl.className = 'rge-conflict-banner';
      this.conflictBannerEl.setAttribute('role', 'alert');
      this.conflictBannerEl.hidden = true;

      this.conflictMsgEl = document.createElement('span');
      const conflictActions = document.createElement('div');
      conflictActions.className = 'rge-toolbar-group';

      const keepLocalBtn = document.createElement('button');
      keepLocalBtn.type = 'button';
      keepLocalBtn.className = 'rge-btn';
      keepLocalBtn.dataset.rgeConflictAction = 'forceOverwrite';
      keepLocalBtn.textContent = 'Keep Local (Overwrite Server)';

      const acceptServerBtn = document.createElement('button');
      acceptServerBtn.type = 'button';
      acceptServerBtn.className = 'rge-btn';
      acceptServerBtn.dataset.rgeConflictAction = 'acceptServer';
      acceptServerBtn.textContent = 'Accept Server Revision';

      conflictActions.append(keepLocalBtn, acceptServerBtn);
      this.conflictBannerEl.append(this.conflictMsgEl, conflictActions);

      // 5. Accessible Status Bar
      this.statusBarEl = document.createElement('div');
      this.statusBarEl.className = 'rge-statusbar';

      this.statusBadgeEl = document.createElement('span');
      this.statusBadgeEl.className = 'rge-status-badge';
      this.statusBadgeEl.setAttribute('role', 'status');
      this.statusBadgeEl.setAttribute('aria-live', 'polite');
      this.statusBadgeEl.dataset.state = 'saved';
      this.statusBadgeEl.textContent = 'Saved';

      this.cursorInfoEl = document.createElement('span');
      this.cursorInfoEl.className = 'rge-cursor-info';
      this.cursorInfoEl.textContent = 'Ln 1, Col 1 · 0 chars';

      this.modeInfoEl = document.createElement('span');
      this.modeInfoEl.className = 'rge-mode-info';

      this.statusBarEl.append(this.statusBadgeEl, this.cursorInfoEl, this.modeInfoEl);

      this.rootEl.append(
        this.toolbarEl,
        this.findBarEl,
        this.workspaceEl,
        this.conflictBannerEl,
        this.statusBarEl
      );
      this.host.replaceChildren(this.rootEl);
    }

    _bindEvents() {
      const sig = this.abortController.signal;

      // Toolbar clicks & roving tabindex keyboard navigation
      this.toolbarEl.addEventListener(
        'click',
        (e) => {
          const btn = e.target.closest('[data-rge-command]');
          if (!btn || btn.disabled || btn.getAttribute('aria-disabled') === 'true') return;
          this.executeCommand(btn.dataset.rgeCommand);
        },
        { signal: sig }
      );

      this.toolbarEl.addEventListener(
        'keydown',
        (e) => {
          if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft' && e.key !== 'Home' && e.key !== 'End') return;
          const visibleBtns = this.toolbarButtons.filter((b) => !b.hidden);
          if (!visibleBtns.length) return;
          const idx = visibleBtns.indexOf(document.activeElement);
          if (idx === -1) return;
          e.preventDefault();
          let nextIdx = idx;
          if (e.key === 'ArrowRight') nextIdx = (idx + 1) % visibleBtns.length;
          else if (e.key === 'ArrowLeft') nextIdx = (idx - 1 + visibleBtns.length) % visibleBtns.length;
          else if (e.key === 'Home') nextIdx = 0;
          else if (e.key === 'End') nextIdx = visibleBtns.length - 1;
          visibleBtns.forEach((b, i) => b.setAttribute('tabindex', i === nextIdx ? '0' : '-1'));
          visibleBtns[nextIdx].focus();
        },
        { signal: sig }
      );

      // Find bar events
      this.findInputEl.addEventListener('input', () => this._updateFindMatches(), { signal: sig });
      this.findBarEl.addEventListener(
        'click',
        (e) => {
          const btn = e.target.closest('[data-rge-find-action]');
          if (!btn) return;
          const act = btn.dataset.rgeFindAction;
          if (act === 'next') this.findNext(this.findInputEl.value);
          else if (act === 'replace') this.replaceNext(this.findInputEl.value, this.replaceInputEl.value);
          else if (act === 'replaceAll') this.replaceAll(this.findInputEl.value, this.replaceInputEl.value);
          else if (act === 'close') this.toggleFindBar(false);
        },
        { signal: sig }
      );

      // Conflict banner actions
      this.conflictBannerEl.addEventListener(
        'click',
        (e) => {
          const btn = e.target.closest('[data-rge-conflict-action]');
          if (!btn) return;
          const action = btn.dataset.rgeConflictAction;
          if (action === 'forceOverwrite') {
            this.resolveConflictForceOverwrite();
          } else if (action === 'acceptServer') {
            this.resolveConflictAcceptServer();
          }
        },
        { signal: sig }
      );

      // IME Composition handling
      this.textareaEl.addEventListener(
        'compositionstart',
        () => {
          this.composing = true;
        },
        { signal: sig }
      );
      this.textareaEl.addEventListener(
        'compositionend',
        (e) => {
          this.composing = false;
          this._handleTextareaInput('composition', true);
          this._emit('compositionend', { data: e.data });
        },
        { signal: sig }
      );

      // Textarea input, scroll, selection, and keybindings
      this.textareaEl.addEventListener(
        'input',
        () => {
          if (this.composing) return;
          this._handleTextareaInput('input', false);
        },
        { signal: sig }
      );

      this.textareaEl.addEventListener(
        'scroll',
        () => {
          this.backdropEl.scrollTop = this.textareaEl.scrollTop;
          this.backdropEl.scrollLeft = this.textareaEl.scrollLeft;
          this.gutterEl.scrollTop = this.textareaEl.scrollTop;
        },
        { signal: sig }
      );

      const updateSel = () => {
        this.selection = {
          anchor: this.textareaEl.selectionStart || 0,
          focus: this.textareaEl.selectionEnd || 0
        };
        this._updateCursorStatus();
      };
      this.textareaEl.addEventListener('keyup', updateSel, { signal: sig });
      this.textareaEl.addEventListener('mouseup', updateSel, { signal: sig });
      this.textareaEl.addEventListener('select', updateSel, { signal: sig });

      this.textareaEl.addEventListener(
        'keydown',
        (e) => {
          if (this.composing || e.isComposing) return;
          if (e.key === 'Tab' && !e.ctrlKey && !e.metaKey && !e.altKey) {
            if (this.readOnly) return;
            e.preventDefault();
            if (e.shiftKey) {
              this.outdentSelection();
            } else {
              this.indentSelection();
            }
            return;
          }
          const keyId = [
            e.metaKey || e.ctrlKey ? 'Mod' : null,
            e.altKey ? 'Alt' : null,
            e.shiftKey ? 'Shift' : null,
            e.key.length === 1 ? e.key.toLowerCase() : e.key
          ]
            .filter(Boolean)
            .join('-');
          const handler = this.keymap.get(keyId);
          if (handler) {
            e.preventDefault();
            handler(this);
          }
        },
        { signal: sig }
      );

      // Rich-Text surface input & sanitized paste
      this.richPaneEl.addEventListener(
        'paste',
        (e) => {
          if (this.readOnly) {
            e.preventDefault();
            return;
          }
          e.preventDefault();
          const htmlData = e.clipboardData?.getData('text/html') || '';
          const textData = e.clipboardData?.getData('text/plain') || '';
          const imported = htmlData
            ? importRichHTMLInBrowser(htmlData)
            : importRichHTMLInBrowser('<p>' + escapeHTML(textData) + '</p>');
          const currentBlocks = this.richDocument?.blocks || [];
          const nextDoc = normalizeRichDocument({
            schemaVersion: RICH_SCHEMA_VERSION,
            blocks: [...currentBlocks, ...imported.blocks]
          });
          this.setRichDocument(nextDoc, { addToHistory: true, origin: 'paste' });
        },
        { signal: sig }
      );

      this.richPaneEl.addEventListener(
        'input',
        () => {
          if (this.readOnly || this.composing) return;
          const parsed = importRichHTMLInBrowser(this.richPaneEl.innerHTML);
          this._commitState(richDocumentToMarkdown(parsed), parsed, {
            addToHistory: true,
            origin: 'richtext-input',
            syncRichDOM: false
          });
        },
        { signal: sig }
      );

      // Progressive-enhanced <form> integration
      if (this.sourceTextarea && this.sourceTextarea.form) {
        const form = this.sourceTextarea.form;
        form.addEventListener(
          'submit',
          () => {
            this._syncSourceTextarea();
          },
          { signal: sig }
        );
        form.addEventListener(
          'formdata',
          (e) => {
            this._syncSourceTextarea();
            if (this.sourceTextarea.name && !e.formData.has(this.sourceTextarea.name)) {
              e.formData.set(this.sourceTextarea.name, this.sourceTextarea.value);
            }
          },
          { signal: sig }
        );
        form.addEventListener(
          'reset',
          () => {
            const timer = setTimeout(() => {
              this.timers.delete(timer);
              if (!this.destroyed && this.sourceTextarea) {
                this.setValue(this.sourceTextarea.defaultValue || '', { addToHistory: false });
              }
            }, 0);
            this.timers.add(timer);
          },
          { signal: sig }
        );
      }
    }

    _handleTextareaInput(origin, forceNewGroup) {
      if (this.readOnly) {
        this.textareaEl.value = this.content;
        return;
      }
      const nextContent = normalizeNewlines(this.textareaEl.value);
      const nextSel = {
        anchor: this.textareaEl.selectionStart || 0,
        focus: this.textareaEl.selectionEnd || 0
      };
      this._commitState(nextContent, null, {
        addToHistory: true,
        origin,
        forceNewGroup,
        selectionAfter: nextSel
      });
    }

    _commitState(nextContent, nextRichDoc, opts = {}) {
      if (this.reentrantLock) {
        throw new Error('RawGoEditor: reentrant state mutation inside change listener is forbidden.');
      }
      if (this.readOnly && opts.origin !== 'load' && opts.origin !== 'reset') {
        return false;
      }
      const beforeContent = this.content;
      const beforeRich = this.richDocument ? JSON.parse(JSON.stringify(this.richDocument)) : null;
      const beforeSel = { ...this.selection };

      this.content = normalizeNewlines(nextContent);
      if (this.mode === 'richtext') {
        this.richDocument = nextRichDoc
          ? normalizeRichDocument(nextRichDoc)
          : importRichHTMLInBrowser('<p>' + escapeHTML(this.content) + '</p>');
      }
      if (opts.selectionAfter) {
        this.selection = {
          anchor: Math.max(0, Math.min(this.content.length, opts.selectionAfter.anchor)),
          focus: Math.max(0, Math.min(this.content.length, opts.selectionAfter.focus))
        };
      }

      if (opts.resetHistory) {
        this.undoStack = [];
        this.redoStack = [];
        this.localVersion++;
        this.savedLocalVersion = this.localVersion;
      } else {
        if (beforeContent !== this.content || JSON.stringify(beforeRich) !== JSON.stringify(this.richDocument)) {
          this.localVersion++;
          if (opts.addToHistory !== false) {
            const now = Date.now();
            const last = this.undoStack[this.undoStack.length - 1];
            if (
              !opts.forceNewGroup &&
              last &&
              last.origin === 'input' &&
              opts.origin === 'input' &&
              now - last.timestamp <= this.groupWindowMs
            ) {
              last.contentAfter = this.content;
              last.richAfter = this.richDocument ? JSON.parse(JSON.stringify(this.richDocument)) : null;
              last.selectionAfter = { ...this.selection };
              last.timestamp = now;
            } else {
              this.undoStack.push({
                contentBefore: beforeContent,
                contentAfter: this.content,
                richBefore: beforeRich,
                richAfter: this.richDocument ? JSON.parse(JSON.stringify(this.richDocument)) : null,
                selectionBefore: beforeSel,
                selectionAfter: { ...this.selection },
                origin: opts.origin || 'api',
                timestamp: now
              });
              if (this.undoStack.length > this.maxHistory) {
                this.undoStack.shift();
              }
            }
            this.redoStack = [];
          }
        }
      }

      this._syncUI({ syncRichDOM: opts.syncRichDOM !== false });
      this._syncSourceTextarea();

      if (this.isDirty()) {
        this._setStatus('dirty', 'Unsaved changes');
        this.saveLocalDraft();
        this._scheduleAutosave();
      } else {
        this._setStatus('saved', 'Saved');
      }

      const ev = {
        contentBefore: beforeContent,
        contentAfter: this.content,
        selectionBefore: beforeSel,
        selectionAfter: { ...this.selection },
        origin: opts.origin || 'api',
        version: this.localVersion,
        dirty: this.isDirty()
      };
      this.reentrantLock = true;
      try {
        this._emit('change', ev);
      } finally {
        this.reentrantLock = false;
      }
      return true;
    }

    _syncSourceTextarea() {
      if (!this.sourceTextarea) return;
      if (this.mode === 'richtext' && this.richDocument) {
        this.sourceTextarea.value = JSON.stringify(this.richDocument);
      } else {
        this.sourceTextarea.value = this.content;
      }
    }

    _syncUI({ syncRichDOM = true } = {}) {
      if (this.destroyed) return;
      this.rootEl.dataset.mode = this.mode;
      this.rootEl.dataset.wrap = String(this.wordWrap);

      // Update toolbar button visibility & pressed states
      for (const btn of this.toolbarButtons) {
        const modesAttr = btn.dataset.rgeModes;
        if (modesAttr) {
          btn.hidden = !modesAttr.split(',').includes(this.mode);
        }
        if (btn.dataset.rgeBtnId === 'wrap') {
          btn.setAttribute('aria-pressed', String(this.wordWrap));
        } else if (btn.dataset.rgeBtnId === 'preview') {
          btn.setAttribute('aria-pressed', String(this.previewVisible));
        } else if (btn.dataset.rgeBtnId === 'undo') {
          btn.setAttribute('aria-disabled', String(!this.canUndo()));
        } else if (btn.dataset.rgeBtnId === 'redo') {
          btn.setAttribute('aria-disabled', String(!this.canRedo()));
        }
      }

      if (this.mode === 'richtext') {
        this.codePaneEl.hidden = true;
        this.richPaneEl.hidden = false;
        this.richPaneEl.contentEditable = this.readOnly ? 'false' : 'true';
        if (syncRichDOM && this.richDocument) {
          this.richPaneEl.innerHTML = renderRichDocumentToHTML(this.richDocument);
        }
      } else {
        this.codePaneEl.hidden = false;
        this.richPaneEl.hidden = true;
        if (this.textareaEl.value !== this.content) {
          this.textareaEl.value = this.content;
        }
        this.textareaEl.readOnly = this.readOnly;
        // Render backdrop highlight (add trailing newline so trailing empty lines match height)
        this.backdropEl.innerHTML = highlightCodeHTML(this.language, this.content) + '\n';
        this._renderGutter();
      }

      // Preview Pane
      const showPreview = this.previewVisible && (this.mode === 'markdown' || this.mode === 'richtext');
      this.previewPaneEl.hidden = !showPreview;
      this.workspaceEl.dataset.splitPreview = String(showPreview);
      if (showPreview) {
        if (this.mode === 'richtext' && this.richDocument) {
          this.previewPaneEl.innerHTML = renderRichDocumentToHTML(this.richDocument);
        } else {
          this.previewPaneEl.innerHTML = renderMarkdownSafe(this.content);
        }
      }

      this._updateCursorStatus();
      this.modeInfoEl.textContent =
        this.mode.toUpperCase() +
        (this.language ? ' (' + this.language + ')' : '') +
        (this.baseRevision ? ' · rev ' + this.baseRevision : '');
    }

    _renderGutter() {
      const lineCount = this.getLineCount();
      // Cap rendered line number nodes at 2,000 for virtualized performance on huge files
      const displayLines = Math.min(lineCount, 2000);
      if (this._lastRenderedLineCount === displayLines) return;
      this._lastRenderedLineCount = displayLines;
      const frag = document.createDocumentFragment();
      for (let i = 1; i <= displayLines; i++) {
        const div = document.createElement('div');
        div.className = 'rge-gutter-line';
        div.textContent = String(i);
        frag.appendChild(div);
      }
      this.gutterEl.replaceChildren(frag);
    }

    _updateCursorStatus() {
      const pos = this.getPositionAtOffset(this.selection.focus);
      const cpCount = Array.from(this.content).length;
      this.cursorInfoEl.textContent = 'Ln ' + pos.line + ', Col ' + pos.column + ' · ' + cpCount + ' chars';
    }

    _setStatus(state, message) {
      this.statusState = state;
      this.statusBadgeEl.dataset.state = state;
      this.statusBadgeEl.textContent = message;
    }

    // Public Document & Selection API
    getValue() {
      return this.content;
    }

    setValue(nextContent, { addToHistory = false, preserveHistory = false } = {}) {
      return this._commitState(nextContent, null, {
        addToHistory: Boolean(addToHistory),
        resetHistory: !addToHistory && !preserveHistory,
        origin: 'setValue',
        selectionAfter: { anchor: 0, focus: 0 }
      });
    }

    getRichDocument() {
      if (!this.richDocument) {
        return importRichHTMLInBrowser('<p>' + escapeHTML(this.content) + '</p>');
      }
      return JSON.parse(JSON.stringify(this.richDocument));
    }

    setRichDocument(doc, { addToHistory = false, origin = 'setRichDocument' } = {}) {
      const norm = normalizeRichDocument(doc);
      const md = richDocumentToMarkdown(norm);
      return this._commitState(md, norm, {
        addToHistory: Boolean(addToHistory),
        resetHistory: !addToHistory,
        origin
      });
    }

    getLineCount() {
      let count = 1;
      for (let i = 0; i < this.content.length; i++) {
        if (this.content.charCodeAt(i) === 10) count++;
      }
      return count;
    }

    getPositionAtOffset(utf16Offset) {
      const clamped = Math.max(0, Math.min(this.content.length, Number(utf16Offset) || 0));
      let line = 1;
      let lastLineStart = 0;
      for (let i = 0; i < clamped; i++) {
        if (this.content.charCodeAt(i) === 10) {
          line++;
          lastLineStart = i + 1;
        }
      }
      const slice = this.content.slice(lastLineStart, clamped);
      const column = Array.from(slice).length + 1;
      return { line, column, utf16Offset: clamped };
    }

    getSelection() {
      const start = Math.min(this.selection.anchor, this.selection.focus);
      const end = Math.max(this.selection.anchor, this.selection.focus);
      return {
        anchor: this.selection.anchor,
        focus: this.selection.focus,
        start,
        end,
        collapsed: start === end,
        text: this.content.slice(start, end)
      };
    }

    setSelection(anchor, focus = anchor) {
      const a = Math.max(0, Math.min(this.content.length, Number(anchor) || 0));
      const f = Math.max(0, Math.min(this.content.length, Number(focus) || 0));
      this.selection = { anchor: a, focus: f };
      if (this.mode !== 'richtext') {
        this.textareaEl.setSelectionRange(Math.min(a, f), Math.max(a, f));
      }
      this._updateCursorStatus();
      return this.getSelection();
    }

    moveCaret(deltaCodePoints, extendSelection = false) {
      const codePoints = Array.from(this.content);
      const curSlice = this.content.slice(0, this.selection.focus);
      const curCpIndex = Array.from(curSlice).length;
      const targetCpIndex = Math.max(0, Math.min(codePoints.length, curCpIndex + Number(deltaCodePoints || 0)));
      const targetUtf16 = codePoints.slice(0, targetCpIndex).join('').length;
      return this.setSelection(extendSelection ? this.selection.anchor : targetUtf16, targetUtf16);
    }

    applyEdit({ from, to = from, insert = '', origin = 'api', addToHistory = true, forceNewGroup = false } = {}) {
      if (this.readOnly) return false;
      const start = Math.max(0, Math.min(this.content.length, Number(from) || 0));
      const end = Math.max(start, Math.min(this.content.length, Number(to) || start));
      const normInsert = normalizeNewlines(insert);
      const nextContent = this.content.slice(0, start) + normInsert + this.content.slice(end);
      const caret = start + normInsert.length;
      this._commitState(nextContent, null, {
        addToHistory,
        origin,
        forceNewGroup,
        selectionAfter: { anchor: caret, focus: caret }
      });
      if (this.mode !== 'richtext') {
        this.textareaEl.setSelectionRange(caret, caret);
      }
      return true;
    }

    // Undo / Redo
    canUndo() {
      return !this.readOnly && this.undoStack.length > 0;
    }

    canRedo() {
      return !this.readOnly && this.redoStack.length > 0;
    }

    getHistoryDepth() {
      return { undo: this.undoStack.length, redo: this.redoStack.length };
    }

    undo() {
      if (!this.canUndo()) return false;
      const entry = this.undoStack.pop();
      this.redoStack.push(entry);
      this.content = entry.contentBefore;
      this.richDocument = entry.richBefore ? JSON.parse(JSON.stringify(entry.richBefore)) : this.richDocument;
      this.selection = { ...entry.selectionBefore };
      this.localVersion++;
      this._syncUI();
      this._syncSourceTextarea();
      if (this.mode !== 'richtext') {
        this.textareaEl.setSelectionRange(
          Math.min(this.selection.anchor, this.selection.focus),
          Math.max(this.selection.anchor, this.selection.focus)
        );
      }
      this._emit('change', {
        contentBefore: entry.contentAfter,
        contentAfter: this.content,
        selectionBefore: entry.selectionAfter,
        selectionAfter: { ...this.selection },
        origin: 'undo',
        version: this.localVersion,
        dirty: this.isDirty()
      });
      return true;
    }

    redo() {
      if (!this.canRedo()) return false;
      const entry = this.redoStack.pop();
      this.undoStack.push(entry);
      this.content = entry.contentAfter;
      this.richDocument = entry.richAfter ? JSON.parse(JSON.stringify(entry.richAfter)) : this.richDocument;
      this.selection = { ...entry.selectionAfter };
      this.localVersion++;
      this._syncUI();
      this._syncSourceTextarea();
      if (this.mode !== 'richtext') {
        this.textareaEl.setSelectionRange(
          Math.min(this.selection.anchor, this.selection.focus),
          Math.max(this.selection.anchor, this.selection.focus)
        );
      }
      this._emit('change', {
        contentBefore: entry.contentBefore,
        contentAfter: this.content,
        selectionBefore: entry.selectionBefore,
        selectionAfter: { ...this.selection },
        origin: 'redo',
        version: this.localVersion,
        dirty: this.isDirty()
      });
      return true;
    }

    // Editing Commands: Indent, Outdent, Comment, Wrap, Find & Replace, Go-to-Line
    indentSelection() {
      if (this.readOnly) return false;
      const sel = this.getSelection();
      const pad = ' '.repeat(this.tabSize);
      if (sel.collapsed && !this.content.slice(sel.start, sel.end).includes('\n')) {
        return this.applyEdit({ from: sel.start, to: sel.end, insert: pad, origin: 'indent', forceNewGroup: true });
      }
      const lineStart = this.content.lastIndexOf('\n', sel.start - 1) + 1;
      const block = this.content.slice(lineStart, sel.end);
      const indented = block
        .split('\n')
        .map((l) => pad + l)
        .join('\n');
      this._commitState(this.content.slice(0, lineStart) + indented + this.content.slice(sel.end), null, {
        addToHistory: true,
        origin: 'indent',
        forceNewGroup: true,
        selectionAfter: { anchor: lineStart, focus: lineStart + indented.length }
      });
      return true;
    }

    outdentSelection() {
      if (this.readOnly) return false;
      const sel = this.getSelection();
      const lineStart = this.content.lastIndexOf('\n', sel.start - 1) + 1;
      let lineEnd = this.content.indexOf('\n', sel.end);
      if (lineEnd === -1) lineEnd = this.content.length;
      const block = this.content.slice(lineStart, lineEnd);
      const pad = ' '.repeat(this.tabSize);
      const outdented = block
        .split('\n')
        .map((l) => {
          if (l.startsWith(pad)) return l.slice(pad.length);
          if (l.startsWith('\t')) return l.slice(1);
          return l.replace(/^ {1,4}/, '');
        })
        .join('\n');
      this._commitState(this.content.slice(0, lineStart) + outdented + this.content.slice(lineEnd), null, {
        addToHistory: true,
        origin: 'outdent',
        forceNewGroup: true,
        selectionAfter: { anchor: lineStart, focus: lineStart + outdented.length }
      });
      return true;
    }

    toggleLineComment() {
      if (this.readOnly) return false;
      const spec = resolveLanguageSpec(this.language);
      const prefix = spec?.lineComment || '//';
      const sel = this.getSelection();
      const lineStart = this.content.lastIndexOf('\n', sel.start - 1) + 1;
      let lineEnd = this.content.indexOf('\n', sel.end);
      if (lineEnd === -1) lineEnd = this.content.length;
      const lines = this.content.slice(lineStart, lineEnd).split('\n');
      const allCommented = lines.every((l) => l.trim().startsWith(prefix));
      const updated = lines
        .map((l) => {
          if (allCommented) {
            return l.replace(new RegExp('^(\\s*)' + prefix.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '\\s?'), '$1');
          }
          return prefix + ' ' + l;
        })
        .join('\n');
      this._commitState(this.content.slice(0, lineStart) + updated + this.content.slice(lineEnd), null, {
        addToHistory: true,
        origin: 'comment',
        forceNewGroup: true,
        selectionAfter: { anchor: lineStart, focus: lineStart + updated.length }
      });
      return true;
    }

    toggleWordWrap(force) {
      this.wordWrap = typeof force === 'boolean' ? force : !this.wordWrap;
      this._syncUI();
      return this.wordWrap;
    }

    togglePreview(force) {
      this.previewVisible = typeof force === 'boolean' ? force : !this.previewVisible;
      this._syncUI();
      return this.previewVisible;
    }

    toggleFindBar(force) {
      const next = typeof force === 'boolean' ? force : this.findBarEl.hidden;
      this.findBarEl.hidden = !next;
      if (next) {
        this._updateFindMatches();
        this.findInputEl.focus();
      } else {
        this.focus();
      }
      return next;
    }

    findLiteral(needle, { caseSensitive = false } = {}) {
      const q = normalizeNewlines(needle);
      if (!q) return [];
      const hay = caseSensitive ? this.content : this.content.toLowerCase();
      const target = caseSensitive ? q : q.toLowerCase();
      const matches = [];
      let idx = 0;
      while (idx <= hay.length - target.length) {
        const found = hay.indexOf(target, idx);
        if (found === -1) break;
        const pos = this.getPositionAtOffset(found);
        matches.push({ from: found, to: found + target.length, line: pos.line, column: pos.column });
        idx = found + Math.max(1, target.length);
      }
      return matches;
    }

    _updateFindMatches() {
      const matches = this.findLiteral(this.findInputEl.value);
      this.findCountEl.textContent = matches.length + (matches.length === 1 ? ' match' : ' matches');
      return matches;
    }

    findNext(needle, opts = {}) {
      const matches = this.findLiteral(needle, opts);
      this.findCountEl.textContent = matches.length + (matches.length === 1 ? ' match' : ' matches');
      if (!matches.length) return null;
      const curEnd = Math.max(this.selection.anchor, this.selection.focus);
      const nextMatch = matches.find((m) => m.from >= curEnd) || matches[0];
      this.setSelection(nextMatch.from, nextMatch.to);
      return nextMatch;
    }

    replaceNext(needle, replacement, opts = {}) {
      if (this.readOnly) return 0;
      const matches = this.findLiteral(needle, opts);
      if (!matches.length) return 0;
      const curStart = Math.min(this.selection.anchor, this.selection.focus);
      const target = matches.find((m) => m.from >= curStart) || matches[0];
      this.applyEdit({
        from: target.from,
        to: target.to,
        insert: String(replacement ?? ''),
        origin: 'replace',
        addToHistory: true,
        forceNewGroup: true
      });
      this._updateFindMatches();
      return 1;
    }

    replaceAll(needle, replacement, opts = {}) {
      if (this.readOnly) return 0;
      const matches = this.findLiteral(needle, opts);
      if (!matches.length) return 0;
      const rep = normalizeNewlines(replacement ?? '');
      let next = this.content;
      for (let i = matches.length - 1; i >= 0; i--) {
        const m = matches[i];
        next = next.slice(0, m.from) + rep + next.slice(m.to);
      }
      this._commitState(next, null, {
        addToHistory: true,
        origin: 'replaceAll',
        forceNewGroup: true
      });
      this._updateFindMatches();
      return matches.length;
    }

    goToLine(lineNumber, columnNumber = 1) {
      const targetLine = Math.max(1, Number(lineNumber) || 1);
      const lines = this.content.split('\n');
      const clampedLine = Math.min(lines.length, targetLine);
      let offset = 0;
      for (let i = 0; i < clampedLine - 1; i++) {
        offset += lines[i].length + 1;
      }
      const lineChars = Array.from(lines[clampedLine - 1] || '');
      const col = Math.max(1, Math.min(lineChars.length + 1, Number(columnNumber) || 1));
      offset += lineChars.slice(0, col - 1).join('').length;
      return this.setSelection(offset, offset);
    }

    // Formatting & Rich-Text / Markdown Commands
    executeCommand(commandId, payload = {}) {
      switch (commandId) {
        case 'editor.undo':
          return this.undo();
        case 'editor.redo':
          return this.redo();
        case 'editor.indent':
          return this.indentSelection();
        case 'editor.outdent':
          return this.outdentSelection();
        case 'editor.find':
          return this.toggleFindBar();
        case 'editor.toggleWrap':
          return this.toggleWordWrap();
        case 'editor.toggleComment':
          return this.toggleLineComment();
        case 'editor.save':
          return this.save();
        case 'markdown.preview':
          return this.togglePreview();
        case 'markdown.bold':
          return this._wrapOrMark('**', '**', 'bold');
        case 'markdown.italic':
          return this._wrapOrMark('*', '*', 'italic');
        case 'markdown.code':
          return this._wrapOrMark('`', '`', 'code');
        case 'markdown.link': {
          const href = payload.href || 'https://example.com';
          return this._wrapOrMark('[', '](' + sanitizeURL(href, false).url + ')', 'link', { href });
        }
        case 'richtext.heading':
          return this._toggleHeadingBlock(payload.level || 2);
        default: {
          const custom = this.keymap.get(commandId);
          if (typeof custom === 'function') return custom(this, payload);
          return false;
        }
      }
    }

    _wrapOrMark(prefix, suffix, markType, markAttrs = {}) {
      if (this.readOnly) return false;
      if (this.mode === 'richtext' && this.richDocument) {
        const doc = this.getRichDocument();
        const firstBlock = doc.blocks[0];
        if (firstBlock && Array.isArray(firstBlock.spans)) {
          const markObj = { type: markType, ...markAttrs };
          for (const sp of firstBlock.spans) {
            sp.marks = Array.isArray(sp.marks) ? [...sp.marks, markObj] : [markObj];
          }
          return this.setRichDocument(doc, { addToHistory: true, origin: 'format-' + markType });
        }
      }
      const sel = this.getSelection();
      const selected = sel.text || 'text';
      const replacement = prefix + selected + suffix;
      this.applyEdit({
        from: sel.start,
        to: sel.end,
        insert: replacement,
        origin: 'format-' + markType,
        addToHistory: true,
        forceNewGroup: true
      });
      this.setSelection(sel.start + prefix.length, sel.start + prefix.length + selected.length);
      return true;
    }

    _toggleHeadingBlock(level = 2) {
      if (this.readOnly) return false;
      if (this.mode === 'richtext' && this.richDocument) {
        const doc = this.getRichDocument();
        if (doc.blocks.length > 0) {
          const b = doc.blocks[0];
          if (b.type === 'heading' && b.level === level) {
            b.type = 'paragraph';
            delete b.level;
          } else {
            b.type = 'heading';
            b.level = level;
          }
          return this.setRichDocument(doc, { addToHistory: true, origin: 'heading' });
        }
      }
      const sel = this.getSelection();
      const lineStart = this.content.lastIndexOf('\n', sel.start - 1) + 1;
      const hashes = '#'.repeat(level) + ' ';
      return this.applyEdit({ from: lineStart, to: lineStart, insert: hashes, origin: 'heading', forceNewGroup: true });
    }

    // Configuration & State Accessors
    setReadOnly(value) {
      this.readOnly = Boolean(value);
      this._syncUI();
    }

    isReadOnly() {
      return this.readOnly;
    }

    setMode(mode) {
      if (mode !== 'code' && mode !== 'plaintext' && mode !== 'markdown' && mode !== 'richtext') {
        throw new Error('Unsupported editor mode: ' + mode);
      }
      this.mode = mode;
      if (mode === 'richtext' && !this.richDocument) {
        this.richDocument = importRichHTMLInBrowser('<p>' + escapeHTML(this.content) + '</p>');
      }
      this._syncUI();
    }

    getMode() {
      return this.mode;
    }

    setLanguage(lang) {
      this.language = String(lang || '');
      this._syncUI();
    }

    getLanguage() {
      return this.language;
    }

    isDirty() {
      return this.localVersion !== this.savedLocalVersion;
    }

    markClean(revision) {
      this.savedLocalVersion = this.localVersion;
      if (revision !== undefined) {
        this.baseRevision = Number(revision);
      }
      this._setStatus('saved', 'Saved');
      this.clearLocalDraft();
    }

    focus() {
      if (this.mode === 'richtext') {
        this.richPaneEl.focus();
      } else {
        this.textareaEl.focus();
      }
    }

    // Local Draft Recovery (with namespace/scope/document isolation, quota check, and graceful fallback)
    _draftStorageKey() {
      return `${this.storagePrefix}:${this.storageScope}:${this.documentId}`;
    }

    saveLocalDraft() {
      if (!this.recoverDraft) return false;
      try {
        const payload = JSON.stringify({
          documentId: this.documentId,
          scope: this.storageScope,
          mode: this.mode,
          content: this.content,
          richDocument: this.richDocument,
          baseRevision: this.baseRevision,
          savedAt: Date.now()
        });
        if (payload.length > this.maxDraftBytes) {
          return false;
        }
        globalScope.localStorage?.setItem(this._draftStorageKey(), payload);
        return true;
      } catch {
        // Storage unavailable, disabled, or quota exceeded — degrade gracefully
        return false;
      }
    }

    loadLocalDraft() {
      if (!this.recoverDraft) return null;
      try {
        const raw = globalScope.localStorage?.getItem(this._draftStorageKey());
        if (!raw) return null;
        const parsed = JSON.parse(raw);
        if (!parsed || parsed.documentId !== this.documentId || parsed.scope !== this.storageScope) {
          return null;
        }
        if (Date.now() - Number(parsed.savedAt || 0) > this.draftTTLMs) {
          globalScope.localStorage?.removeItem(this._draftStorageKey());
          return null;
        }
        return parsed;
      } catch {
        return null;
      }
    }

    clearLocalDraft() {
      try {
        globalScope.localStorage?.removeItem(this._draftStorageKey());
        return true;
      } catch {
        return false;
      }
    }

    _checkDraftRecoveryOnBoot() {
      const draft = this.loadLocalDraft();
      if (draft && typeof draft.content === 'string' && draft.content !== this.content) {
        this._emit('draftAvailable', { draft });
      }
    }

    restoreLocalDraft() {
      const draft = this.loadLocalDraft();
      if (!draft) return false;
      if (this.mode === 'richtext' && draft.richDocument) {
        this.setRichDocument(draft.richDocument, { addToHistory: true, origin: 'draft-restore' });
      } else {
        this.setValue(draft.content, { addToHistory: true, preserveHistory: true });
      }
      this._emit('draftRestored', { draft });
      return true;
    }

    // Network Persistence, Monotonic Autosave & Optimistic Concurrency Conflict Resolution
    _scheduleAutosave() {
      if (this.autosaveMs <= 0 || !this.endpoint) return;
      if (this._autosaveTimer) {
        clearTimeout(this._autosaveTimer);
        this.timers.delete(this._autosaveTimer);
      }
      const timer = setTimeout(() => {
        this.timers.delete(timer);
        if (!this.destroyed && this.isDirty()) {
          this.save().catch(() => {});
        }
      }, this.autosaveMs);
      this._autosaveTimer = timer;
      this.timers.add(timer);
    }

    async load() {
      if (!this.endpoint) return null;
      const reqAbort = new AbortController();
      this.inflightAborts.add(reqAbort);
      try {
        const res = await fetch(this.endpoint, {
          method: 'GET',
          headers: { Accept: 'application/json' },
          signal: reqAbort.signal
        });
        const data = await res.json();
        if (!res.ok || data?.ok === false) {
          throw new Error(data?.error?.message || 'Failed to load document');
        }
        const doc = data.document;
        if (doc) {
          this.baseRevision = Number(doc.revision || 1);
          this.title = doc.title || this.title;
          if (doc.mode) this.mode = doc.mode;
          if (doc.language) this.language = doc.language;
          this._commitState(doc.content || '', doc.richContent || null, {
            addToHistory: false,
            resetHistory: true,
            origin: 'load'
          });
          this.conflictBannerEl.hidden = true;
          this.lastConflict = null;
          this._emit('loaded', { document: doc });
        }
        return doc;
      } finally {
        this.inflightAborts.delete(reqAbort);
      }
    }

    async save({ forceOverwrite = false } = {}) {
      if (this.destroyed || this.readOnly) return null;
      if (!this.endpoint) {
        this.markClean(this.baseRevision + 1);
        return { revision: this.baseRevision };
      }

      const seq = ++this.clientSaveSeq;
      const versionAtSaveStart = this.localVersion;
      const snapshotContent = this.content;
      const snapshotRich = this.mode === 'richtext' ? this.getRichDocument() : undefined;

      this.pendingSaves++;
      this._setStatus('saving', 'Saving…');

      const reqAbort = new AbortController();
      this.inflightAborts.add(reqAbort);

      try {
        const headers = {
          'Content-Type': 'application/json',
          Accept: 'application/json'
        };
        if (this.csrfToken) {
          headers['X-CSRF-Token'] = this.csrfToken;
        }
        const res = await fetch(this.endpoint, {
          method: 'PUT',
          headers,
          body: JSON.stringify({
            id: this.documentId,
            title: this.title,
            mode: this.mode,
            language: this.language,
            content: snapshotContent,
            richContent: snapshotRich,
            baseRevision: this.baseRevision,
            forceOverwrite: Boolean(forceOverwrite),
            clientSaveSeq: seq,
            actorId: this.actorId
          }),
          signal: reqAbort.signal
        });

        const payload = await res.json();

        if (res.status === 409 && payload?.conflict) {
          this.lastConflict = payload.conflict;
          this._setStatus('conflict', 'Revision conflict (server rev ' + payload.conflict.currentRevision + ')');
          this.conflictMsgEl.textContent =
            'Conflict detected: server is at revision ' +
            payload.conflict.currentRevision +
            ' while your edit started from revision ' +
            payload.conflict.baseRevision +
            '.';
          this.conflictBannerEl.hidden = false;
          this._emit('conflict', payload.conflict);
          return payload;
        }

        if (!res.ok || payload?.ok === false) {
          throw new Error(payload?.error?.message || 'Save failed');
        }

        const respSeq = Number(payload.clientSaveSeq || seq);
        if (respSeq >= this.highestAppliedSaveSeq) {
          this.highestAppliedSaveSeq = respSeq;
          if (payload.document?.revision) {
            this.baseRevision = Number(payload.document.revision);
          }
          this.conflictBannerEl.hidden = true;
          this.lastConflict = null;

          // Out-of-order / concurrent typing protection:
          // Only mark clean if no newer local edits happened after this save began!
          if (this.localVersion === versionAtSaveStart) {
            this.savedLocalVersion = versionAtSaveStart;
            this._setStatus('saved', 'All changes saved (rev ' + this.baseRevision + ')');
            this.clearLocalDraft();
          } else {
            this.savedLocalVersion = Math.max(this.savedLocalVersion, versionAtSaveStart);
            this._setStatus('dirty', 'Unsaved changes');
            this._scheduleAutosave();
          }
          this._syncUI({ syncRichDOM: false });
          this._emit('saved', { document: payload.document, clientSaveSeq: respSeq });
        }
        return payload;
      } catch (err) {
        if (err?.name !== 'AbortError') {
          this._setStatus('error', 'Save failed');
          this._emit('error', { error: err });
        }
        throw err;
      } finally {
        this.pendingSaves = Math.max(0, this.pendingSaves - 1);
        this.inflightAborts.delete(reqAbort);
      }
    }

    async resolveConflictForceOverwrite() {
      return this.save({ forceOverwrite: true });
    }

    resolveConflictAcceptServer() {
      if (!this.lastConflict || !this.lastConflict.currentDocument) return false;
      const serverDoc = this.lastConflict.currentDocument;
      this.baseRevision = Number(serverDoc.revision || this.baseRevision);
      this._commitState(serverDoc.content || '', serverDoc.richContent || null, {
        addToHistory: true,
        forceNewGroup: true,
        origin: 'conflict-accept-server'
      });
      this.markClean(this.baseRevision);
      this.conflictBannerEl.hidden = true;
      this.lastConflict = null;
      return true;
    }

    // Event emitter & Extension registration
    on(eventName, handler) {
      if (typeof handler !== 'function') return () => {};
      if (!this.listeners.has(eventName)) {
        this.listeners.set(eventName, new Set());
      }
      const set = this.listeners.get(eventName);
      set.add(handler);
      return () => set.delete(handler);
    }

    _emit(eventName, detail) {
      const set = this.listeners.get(eventName);
      if (set) {
        for (const fn of [...set]) {
          try {
            fn(detail, this);
          } catch (err) {
            console.error('[RawGoEditor] listener error on ' + eventName, err);
          }
        }
      }
    }

    use(extensionFn, options = {}) {
      if (typeof extensionFn !== 'function') return () => {};
      const cleanup = extensionFn(this, options);
      if (typeof cleanup === 'function') {
        this.extensions.push(cleanup);
        return cleanup;
      }
      return () => {};
    }

    // Complete Lifecycle Disposal
    destroy() {
      if (this.destroyed) return;
      this.destroyed = true;
      this.abortController.abort();
      for (const t of this.timers) {
        clearTimeout(t);
      }
      this.timers.clear();
      for (const reqAbort of this.inflightAborts) {
        reqAbort.abort();
      }
      this.inflightAborts.clear();
      for (const cleanup of this.extensions.splice(0)) {
        try {
          cleanup();
        } catch {
          // ignore
        }
      }
      this.listeners.clear();
      if (this.sourceTextarea) {
        this.sourceTextarea.classList.remove('rge-visually-hidden');
        this.sourceTextarea.removeAttribute('tabindex');
        this.sourceTextarea.removeAttribute('aria-hidden');
        this.host.remove();
      } else {
        this.host.replaceChildren();
      }
    }

    unmount() {
      this.destroy();
    }
  }

  // Public Static Factory & Utilities
  const RawGoEditor = {
    version: VERSION,
    create(target, options = {}) {
      return new RawGoEditorInstance(target, options);
    },
    enhanceAll(root = document) {
      const nodes = root.querySelectorAll('textarea[data-rawgo-editor="true"]');
      const instances = [];
      for (const node of nodes) {
        if (node._rawgoEditorInstance) continue;
        const inst = new RawGoEditorInstance(node);
        node._rawgoEditorInstance = inst;
        instances.push(inst);
      }
      return instances;
    },
    clearLocalDrafts(prefix = 'rawgo_editor_draft', scope = '') {
      try {
        const matchPrefix = scope ? `${prefix}:${scope}:` : `${prefix}:`;
        const keys = [];
        for (let i = 0; i < (globalScope.localStorage?.length || 0); i++) {
          const k = globalScope.localStorage.key(i);
          if (k && k.startsWith(matchPrefix)) keys.push(k);
        }
        for (const k of keys) globalScope.localStorage.removeItem(k);
        return keys.length;
      } catch {
        return 0;
      }
    },
    renderMarkdownSafe,
    highlightCodeHTML,
    sanitizeURL,
    normalizeRichDocument,
    renderRichDocumentToHTML,
    importRichHTMLInBrowser,
    richDocumentToMarkdown
  };

  // Register <raw-editor> custom element for compatibility with declarative usage
  if (typeof globalScope.customElements !== 'undefined' && !globalScope.customElements.get('raw-editor')) {
    class RawEditorElement extends HTMLElement {
      connectedCallback() {
        if (this._instance) return;
        const mountTarget = document.createElement('div');
        this.appendChild(mountTarget);
        this._instance = new RawGoEditorInstance(mountTarget, {
          documentId: this.getAttribute('document-id') || this.getAttribute('doc') || 'demo',
          endpoint: this.getAttribute('endpoint') || '',
          mode: this.getAttribute('mode') || 'richtext',
          language: this.getAttribute('language') || 'go',
          readOnly: this.hasAttribute('readonly')
        });
        if (this._instance.endpoint) {
          this._instance.load().catch(() => {});
        }
      }
      disconnectedCallback() {
        this._instance?.destroy();
        this._instance = null;
      }
      get editor() {
        return this._instance;
      }
    }
    globalScope.customElements.define('raw-editor', RawEditorElement);
  }

  globalScope.RawGoEditor = RawGoEditor;
})(typeof globalThis !== 'undefined' ? globalThis : window);
