'use strict';

const MD_HTML_ESCAPE_RE = /[&<>"']/;
const MD_CTRL_SPACE_RE = /[\u0000-\u0020\u007f]/;

function escapeHtml(str) {
  const s = typeof str === 'string' ? str : String(str ?? '');
  if (!MD_HTML_ESCAPE_RE.test(s)) return s;
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function unescapeHtmlEntities(str) {
  const s = typeof str === 'string' ? str : String(str ?? '');
  if (s.indexOf('&') === -1) return s;
  return s
    .replace(/&#39;/g, "'")
    .replace(/&#x27;/gi, "'")
    .replace(/&quot;/g, '"')
    .replace(/&gt;/g, '>')
    .replace(/&lt;/g, '<')
    .replace(/&amp;/g, '&');
}

export function sanitizeMarkdownURL(rawUrl, isImage = false) {
  const trimmed = typeof rawUrl === 'string' ? rawUrl.trim() : String(rawUrl ?? '').trim();
  if (!trimmed) return { url: '', ok: false };
  const stripped = MD_CTRL_SPACE_RE.test(trimmed) ? trimmed.replace(/[\u0000-\u0020\u007f]/g, '') : trimmed;
  if (!stripped) return { url: '', ok: false };
  if (stripped.startsWith('//')) return { url: '', ok: false };
  const c0 = stripped.charCodeAt(0);
  if (
    c0 === 47 || // '/'
    c0 === 35 || // '#'
    c0 === 63 || // '?'
    stripped.startsWith('./') ||
    stripped.startsWith('../')
  ) {
    return { url: trimmed, ok: true };
  }
  const colonIdx = stripped.indexOf(':');
  if (colonIdx === -1) {
    return { url: trimmed, ok: true };
  }
  const scheme = stripped.slice(0, colonIdx).toLowerCase();
  if (scheme === 'http' || scheme === 'https') {
    return { url: trimmed, ok: true };
  }
  if (!isImage && (scheme === 'mailto' || scheme === 'tel')) {
    return { url: trimmed, ok: true };
  }
  return { url: '', ok: false };
}

function slugifyHeadingId(text, prefix, seen) {
  let out = '';
  let prevHyphen = false;
  const lower = String(text ?? '').trim().toLowerCase();
  for (const ch of lower) {
    if (/[\p{L}\p{N}]/u.test(ch)) {
      out += ch;
      prevHyphen = false;
    } else if (!prevHyphen && out.length > 0) {
      out += '-';
      prevHyphen = true;
    }
  }
  let slug = out.replace(/^-+|-+$/g, '') || 'section';
  slug = (prefix || '') + slug;
  const count = (seen.get(slug) || 0) + 1;
  seen.set(slug, count);
  return count > 1 ? `${slug}-${count}` : slug;
}

function stripInlinePlain(src) {
  return String(src ?? '')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/(\*\*|__)(.*?)\1/g, '$2')
    .replace(/~~(.*?)~~/g, '$1')
    .replace(/(\*|_)(.*?)\1/g, '$2');
}

function parseLinkOrImageAt(s, pos, isImg) {
  const openBracket = isImg ? pos + 1 : pos;
  if (s[openBracket] !== '[') return null;
  let depth = 0;
  let closeBracket = -1;
  for (let i = openBracket; i < s.length; i++) {
    if (s[i] === '\\' && i + 1 < s.length) {
      i++;
      continue;
    }
    if (s[i] === '[') depth++;
    else if (s[i] === ']') {
      depth--;
      if (depth === 0) {
        closeBracket = i;
        break;
      }
    }
  }
  if (closeBracket === -1 || s[closeBracket + 1] !== '(') return null;
  let parenDepth = 1;
  let closeParen = -1;
  for (let i = closeBracket + 2; i < s.length; i++) {
    if (s[i] === '\\' && i + 1 < s.length) {
      i++;
      continue;
    }
    if (s[i] === '(') parenDepth++;
    else if (s[i] === ')') {
      parenDepth--;
      if (parenDepth === 0) {
        closeParen = i;
        break;
      }
    }
  }
  if (closeParen === -1) return null;
  const label = s.slice(openBracket + 1, closeBracket);
  const rawDest = s.slice(closeBracket + 2, closeParen).trim();
  let url = rawDest;
  let title = '';
  const titleMatch = rawDest.match(/^(\S+)\s+["']([^"']*)["']$/);
  if (titleMatch) {
    url = titleMatch[1];
    title = titleMatch[2];
  } else if (rawDest.startsWith('<') && rawDest.endsWith('>')) {
    url = rawDest.slice(1, -1);
  }
  return { label, url, title, endPos: closeParen + 1 };
}

function renderInlineMarkdown(s, opts = {}) {
  let out = '';
  let i = 0;
  const preEscaped = opts.preEscaped || null;
  while (i < s.length) {
    if (preEscaped && s[i] === '\u0000') {
      const endTok = s.indexOf('\u0000', i + 1);
      if (endTok !== -1) {
        const key = s.slice(i, endTok + 1);
        if (Object.prototype.hasOwnProperty.call(preEscaped, key)) {
          out += preEscaped[key];
          i = endTok + 1;
          continue;
        }
      }
    }
    if (s[i] === '\\' && i + 1 < s.length && /[\\`*_{}[\]()#+\-.!~|<>]/.test(s[i + 1])) {
      out += escapeHtml(s[i + 1]);
      i += 2;
      continue;
    }
    if (s[i] === '`') {
      let ticks = 0;
      while (i + ticks < s.length && s[i + ticks] === '`') ticks++;
      const delim = '`'.repeat(ticks);
      const closeIdx = s.indexOf(delim, i + ticks);
      if (closeIdx !== -1) {
        let codeContent = s.slice(i + ticks, closeIdx);
        if (codeContent.length >= 2 && codeContent.startsWith(' ') && codeContent.endsWith(' ') && codeContent.trim() !== '') {
          codeContent = codeContent.slice(1, -1);
        }
        out += `<code>${escapeHtml(codeContent)}</code>`;
        i = closeIdx + ticks;
        continue;
      }
    }
    if (s[i] === '!' && s[i + 1] === '[') {
      const parsed = parseLinkOrImageAt(s, i, true);
      if (parsed) {
        const { url, ok } = sanitizeMarkdownURL(parsed.url, true);
        if (ok) {
          const titleAttr = parsed.title ? ` title="${escapeHtml(parsed.title)}"` : '';
          out += `<img src="${escapeHtml(url)}" alt="${escapeHtml(parsed.label)}"${titleAttr}>`;
        } else if (parsed.label) {
          out += escapeHtml(parsed.label);
        }
        i = parsed.endPos;
        continue;
      }
    }
    if (s[i] === '[') {
      const parsed = parseLinkOrImageAt(s, i, false);
      if (parsed) {
        const innerHtml = renderInlineMarkdown(parsed.label, opts);
        const { url, ok } = sanitizeMarkdownURL(parsed.url, false);
        if (ok) {
          const titleAttr = parsed.title ? ` title="${escapeHtml(parsed.title)}"` : '';
          out += `<a href="${escapeHtml(url)}"${titleAttr}>${innerHtml}</a>`;
        } else {
          out += innerHtml;
        }
        i = parsed.endPos;
        continue;
      }
    }
    if (s.startsWith('**', i) || s.startsWith('__', i)) {
      const delim = s.slice(i, i + 2);
      const closeIdx = s.indexOf(delim, i + 2);
      if (closeIdx > i + 2) {
        out += `<strong>${renderInlineMarkdown(s.slice(i + 2, closeIdx), opts)}</strong>`;
        i = closeIdx + 2;
        continue;
      }
    }
    if (s.startsWith('~~', i)) {
      const closeIdx = s.indexOf('~~', i + 2);
      if (closeIdx > i + 2) {
        out += `<del>${renderInlineMarkdown(s.slice(i + 2, closeIdx), opts)}</del>`;
        i = closeIdx + 2;
        continue;
      }
    }
    if (s[i] === '*' || (s[i] === '_' && (i === 0 || !/\w/.test(s[i - 1])))) {
      const ch = s[i];
      let closeIdx = -1;
      for (let j = i + 1; j < s.length; j++) {
        if (s[j] === ch && s[j - 1] !== '\\') {
          if (ch === '_' && j + 1 < s.length && /\w/.test(s[j + 1])) continue;
          closeIdx = j;
          break;
        }
      }
      if (closeIdx > i + 1) {
        out += `<em>${renderInlineMarkdown(s.slice(i + 1, closeIdx), opts)}</em>`;
        i = closeIdx + 1;
        continue;
      }
    }
    if (s.startsWith('  \n', i)) {
      out += '<br>';
      i += 3;
      continue;
    }
    const ch0 = s[i];
    if (ch0 === '&') {
      out += '&amp;';
      i++;
      continue;
    }
    if (ch0 === '<') {
      out += '&lt;';
      i++;
      continue;
    }
    if (ch0 === '>') {
      out += '&gt;';
      i++;
      continue;
    }
    if (ch0 === '"') {
      out += '&quot;';
      i++;
      continue;
    }
    if (ch0 === "'") {
      out += '&#39;';
      i++;
      continue;
    }
    const runStart = i;
    i++;
    while (i < s.length) {
      const c = s.charCodeAt(i);
      if (
        c === 0 ||  // \0
        c === 92 || // \
        c === 96 || // `
        c === 33 || // !
        c === 91 || // [
        c === 42 || // *
        c === 95 || // _
        c === 126 || // ~
        c === 38 || // &
        c === 60 || // <
        c === 62 || // >
        c === 34 || // "
        c === 39 || // '
        (c === 32 && s.charCodeAt(i + 1) === 32 && s.charCodeAt(i + 2) === 10)
      ) {
        break;
      }
      i++;
    }
    out += s.slice(runStart, i);
  }
  return out;
}

function splitTableCells(line) {
  let s = line.trim();
  if (s.startsWith('|')) s = s.slice(1);
  if (s.endsWith('|') && !s.endsWith('\\|')) s = s.slice(0, -1);
  const cells = [];
  let cur = '';
  for (let i = 0; i < s.length; i++) {
    if (s[i] === '\\' && s[i + 1] === '|') {
      cur += '|';
      i++;
      continue;
    }
    if (s[i] === '|') {
      cells.push(cur.trim());
      cur = '';
      continue;
    }
    cur += s[i];
  }
  cells.push(cur.trim());
  return cells;
}

function parseTableDelimiter(line, expectedCols) {
  if (!line || !line.includes('|') && !line.includes('-')) return null;
  const cells = splitTableCells(line);
  if (cells.length !== expectedCols) return null;
  const aligns = [];
  for (const c of cells) {
    if (!/^:?-{3,}:?$/.test(c)) return null;
    const left = c.startsWith(':');
    const right = c.endsWith(':');
    if (left && right) aligns.push('center');
    else if (right) aligns.push('right');
    else if (left) aligns.push('left');
    else aligns.push('');
  }
  return aligns;
}

function isThematicBreak(line) {
  const t = line.trim();
  if (t.length < 3) return false;
  return /^(\*\s*){3,}$/.test(t) || /^(-\s*){3,}$/.test(t) || /^(_\s*){3,}$/.test(t);
}

export function renderMarkdownHtml(markdownSrc, opts = {}) {
  const rawStr = typeof markdownSrc === 'string' ? markdownSrc : String(markdownSrc ?? '');
  const normalized = rawStr.indexOf('\r') === -1 ? rawStr : rawStr.replace(/\r\n/g, '\n').replace(/\r/g, '\n');
  if (!normalized.trim()) return '';
  const lines = normalized.split('\n');
  const slugCounts = opts.slugCounts || new Map();
  const blocks = [];
  let i = 0;

  while (i < lines.length) {
    const rawLine = lines[i];
    const trimmed = rawLine.trim();
    if (!trimmed) {
      i++;
      continue;
    }

    // Fenced code block ``` or ~~~
    const trimLeft = rawLine.replace(/^[ \t]+/, '');
    const fenceIndent = rawLine.length - trimLeft.length;
    const fenceMatch = trimLeft.match(/^(`{3,}|~{3,})([^\n]*)$/);
    if (fenceMatch && (!fenceMatch[1].startsWith('`') || !fenceMatch[2].includes('`'))) {
      const fenceChar = fenceMatch[1][0];
      const fenceLen = fenceMatch[1].length;
      const lang = fenceMatch[2].trim().split(/\s+/)[0] || '';
      i++;
      const codeLines = [];
      while (i < lines.length) {
        const cl = lines[i].trim();
        if (cl.length >= fenceLen && [...cl].every((c) => c === fenceChar)) {
          i++;
          break;
        }
        let clText = fenceIndent > 0 ? lines[i].replace(new RegExp(`^[ ]{1,${fenceIndent}}`), '') : lines[i];
        if (opts.preEscaped) {
          for (const [tok, val] of Object.entries(opts.preEscaped)) {
            if (clText.includes(tok)) {
              clText = clText.split(tok).join(unescapeHtmlEntities(val));
            }
          }
        }
        codeLines.push(clText);
        i++;
      }
      const codeBody = codeLines.join('\n');
      const langAttr = lang ? ` class="language-${escapeHtml(lang)}"` : '';
      blocks.push(`<pre><code${langAttr}>${escapeHtml(codeBody)}</code></pre>`);
      continue;
    }

    // ATX Heading # .. ######
    const headingMatch = trimLeft.match(/^(#{1,6})(?:[ \t]+(.*?))?[ \t]*#*$/);
    if (headingMatch && (headingMatch[2] !== undefined || trimLeft === headingMatch[1])) {
      const lvl = headingMatch[1].length;
      let hText = (headingMatch[2] || '').trim();
      let plainForSlug = hText;
      if (opts.preEscaped) {
        for (const [tok, val] of Object.entries(opts.preEscaped)) {
          if (plainForSlug.includes(tok)) {
            plainForSlug = plainForSlug.split(tok).join(unescapeHtmlEntities(val));
          }
        }
      }
      plainForSlug = stripInlinePlain(plainForSlug);
      const id = slugifyHeadingId(plainForSlug, opts.headingIdPrefix || '', slugCounts);
      blocks.push(`<h${lvl} id="${escapeHtml(id)}">${renderInlineMarkdown(hText, opts)}</h${lvl}>`);
      i++;
      continue;
    }

    // Thematic break
    if (isThematicBreak(rawLine)) {
      blocks.push('<hr>');
      i++;
      continue;
    }

    // Blockquote
    if (trimLeft.startsWith('>')) {
      const quoteLines = [];
      while (i < lines.length && lines[i].replace(/^[ \t]+/, '').startsWith('>')) {
        quoteLines.push(lines[i].replace(/^[ \t]*>[ \t]?/, ''));
        i++;
      }
      const inner = renderMarkdownHtml(quoteLines.join('\n'), { ...opts, slugCounts });
      blocks.push(`<blockquote>\n${inner}\n</blockquote>`);
      continue;
    }

    // GFM Table
    if (rawLine.includes('|') && i + 1 < lines.length) {
      const headerCells = splitTableCells(rawLine);
      const aligns = parseTableDelimiter(lines[i + 1], headerCells.length);
      if (aligns) {
        i += 2;
        const rows = [];
        while (i < lines.length && lines[i].trim() !== '' && lines[i].includes('|')) {
          const rCells = splitTableCells(lines[i]);
          while (rCells.length < headerCells.length) rCells.push('');
          rows.push(rCells.slice(0, headerCells.length));
          i++;
        }
        let tbl = '<table>\n<thead>\n<tr>\n';
        for (let c = 0; c < headerCells.length; c++) {
          const al = aligns[c] ? ` align="${aligns[c]}"` : '';
          tbl += `<th${al}>${renderInlineMarkdown(headerCells[c], opts)}</th>\n`;
        }
        tbl += '</tr>\n</thead>';
        if (rows.length > 0) {
          tbl += '\n<tbody>\n';
          for (const r of rows) {
            tbl += '<tr>\n';
            for (let c = 0; c < headerCells.length; c++) {
              const al = aligns[c] ? ` align="${aligns[c]}"` : '';
              tbl += `<td${al}>${renderInlineMarkdown(r[c], opts)}</td>\n`;
            }
            tbl += '</tr>\n';
          }
          tbl += '</tbody>';
        }
        tbl += '\n</table>';
        blocks.push(tbl);
        continue;
      }
    }

    // Unordered or Ordered List
    const ulMatch = trimLeft.match(/^([-*+])[ \t]+(.*)$/);
    const olMatch = !ulMatch ? trimLeft.match(/^(\d+)[.)][ \t]+(.*)$/) : null;
    if (ulMatch || olMatch) {
      const isOrdered = Boolean(olMatch);
      const startNum = isOrdered ? parseInt(olMatch[1], 10) : 1;
      const items = [];
      while (i < lines.length) {
        const curTrimLeft = lines[i].replace(/^[ \t]+/, '');
        const m = isOrdered
          ? curTrimLeft.match(/^(\d+)[.)][ \t]+(.*)$/)
          : curTrimLeft.match(/^([-*+])[ \t]+(.*)$/);
        if (!m) break;
        let itemText = m[2];
        let checked = null;
        if (!isOrdered) {
          const taskMatch = itemText.match(/^\[([ xX])\][ \t]*(.*)$/);
          if (taskMatch) {
            checked = taskMatch[1].toLowerCase() === 'x';
            itemText = taskMatch[2];
          }
        }
        if (checked !== null) {
          const chk = checked
            ? '<input type="checkbox" checked disabled>'
            : '<input type="checkbox" disabled>';
          const bodyHtml = renderInlineMarkdown(itemText, opts);
          items.push(`<li class="task-list-item">${chk}${bodyHtml ? ' ' + bodyHtml : ''}</li>`);
        } else {
          items.push(`<li>${renderInlineMarkdown(itemText, opts)}</li>`);
        }
        i++;
      }
      const tag = isOrdered ? 'ol' : 'ul';
      const startAttr = isOrdered && startNum !== 1 ? ` start="${startNum}"` : '';
      blocks.push(`<${tag}${startAttr}>\n${items.join('\n')}\n</${tag}>`);
      continue;
    }

    // Paragraph
    const paraLines = [];
    while (i < lines.length) {
      const l = lines[i];
      const tl = l.replace(/^[ \t]+/, '');
      if (
        !tl.trim() ||
        /^(`{3,}|~{3,})/.test(tl) ||
        /^#{1,6}([ \t]|$)/.test(tl) ||
        tl.startsWith('>') ||
        isThematicBreak(l) ||
        /^([-*+])[ \t]+/.test(tl) ||
        /^(\d+)[.)][ \t]+/.test(tl)
      ) {
        break;
      }
      if (l.includes('|') && i + 1 < lines.length) {
        const hc = splitTableCells(l);
        if (parseTableDelimiter(lines[i + 1], hc.length)) break;
      }
      paraLines.push(tl.trim());
      i++;
    }
    blocks.push(`<p>${renderInlineMarkdown(paraLines.join('\n'), opts)}</p>`);
  }

  return blocks.join('\n');
}

export function protectMarkdownCodeForBlade(src) {
  const guards = Object.create(null);
  const str = String(src ?? '');
  if (!str.includes('`') && !str.includes('~~~')) {
    return { masked: str, guards };
  }
  const lines = str.replace(/\r\n/g, '\n').split('\n');
  const outLines = [];
  let seq = 0;
  const newGuard = (orig) => {
    const tok = `\u0000MD_CODE_GUARD_${seq++}\u0000`;
    guards[tok] = orig;
    return tok;
  };
  let i = 0;
  while (i < lines.length) {
    const tl = lines[i].replace(/^[ \t]+/, '');
    const fm = tl.match(/^(`{3,}|~{3,})([^\n]*)$/);
    if (fm && (!fm[1].startsWith('`') || !fm[2].includes('`'))) {
      const fChar = fm[1][0];
      const fLen = fm[1].length;
      const start = i;
      i++;
      while (i < lines.length) {
        const cl = lines[i].trim();
        if (cl.length >= fLen && [...cl].every((c) => c === fChar)) {
          i++;
          break;
        }
        i++;
      }
      outLines.push(newGuard(lines.slice(start, i).join('\n')));
      continue;
    }
    const line = lines[i];
    if (line.includes('`')) {
      let lb = '';
      let pos = 0;
      while (pos < line.length) {
        if (line[pos] === '\\' && pos + 1 < line.length) {
          lb += line.slice(pos, pos + 2);
          pos += 2;
          continue;
        }
        if (line[pos] === '`') {
          let ticks = 0;
          while (pos + ticks < line.length && line[pos + ticks] === '`') ticks++;
          const delim = '`'.repeat(ticks);
          const closeIdx = line.indexOf(delim, pos + ticks);
          if (closeIdx !== -1) {
            lb += newGuard(line.slice(pos, closeIdx + ticks));
            pos = closeIdx + ticks;
            continue;
          }
          lb += delim;
          pos += ticks;
          continue;
        }
        lb += line[pos];
        pos++;
      }
      outLines.push(lb);
    } else {
    outLines.push(line);
    }
    i++;
  }
  return { masked: outLines.join('\n'), guards };
}

export function restoreMarkdownCodeGuards(s, guards) {
  let out = String(s ?? '');
  if (!guards) return out;
  for (const [tok, orig] of Object.entries(guards)) {
    if (out.includes(tok)) {
      out = out.split(tok).join(orig);
    }
  }
  return out;
}

export function dedentMarkdownBlock(src) {
  const lines = String(src ?? '').replace(/\r\n/g, '\n').replace(/\r/g, '\n').split('\n');
  while (lines.length > 0 && lines[0].trim() === '') lines.shift();
  while (lines.length > 0 && lines[lines.length - 1].trim() === '') lines.pop();
  if (lines.length === 0) return '';
  let minIndent = -1;
  for (const line of lines) {
    if (line.trim() === '') continue;
    let spaces = 0;
    for (let i = 0; i < line.length; i++) {
      if (line[i] === ' ') spaces++;
      else if (line[i] === '\t') spaces += 4 - (spaces % 4);
      else break;
    }
    if (minIndent === -1 || spaces < minIndent) minIndent = spaces;
  }
  if (minIndent <= 0) return lines.join('\n');
  return lines
    .map((line) => {
      if (line.trim() === '') return '';
      let removed = 0;
      let idx = 0;
      while (idx < line.length && removed < minIndent) {
        if (line[idx] === ' ') {
          removed++;
          idx++;
        } else if (line[idx] === '\t') {
          removed += 4 - (removed % 4);
          idx++;
        } else {
          break;
        }
      }
      return line.slice(idx);
    })
    .join('\n');
}

export function renderMarkdownInline(src, opts = {}) {
  const normalized = String(src ?? '').replace(/\r\n/g, '\n').replace(/\r/g, '\n').trim();
  if (!normalized) return '';
  return renderInlineMarkdown(normalized, opts).trim();
}

export function renderMarkdownText(src) {
  const html = renderMarkdownHtml(src);
  if (!html) return '';
  return unescapeHtmlEntities(html.replace(/<[^>]+>/g, '')).trim();
}

export function findMarkdownEndDirective(input, start = 0) {
  let pos = start;
  let inFence = '';
  let fenceLen = 0;
  let atLineStart = true;

  while (pos < input.length) {
    if (atLineStart) {
      const nlIdx = input.indexOf('\n', pos);
      const line = (nlIdx === -1 ? input.slice(pos) : input.slice(pos, nlIdx)).replace(/\r$/, '');
      const tl = line.replace(/^[ \t]+/, '');
      if (inFence) {
        const cl = tl.trim();
        if (cl.length >= fenceLen && [...cl].every((c) => c === inFence)) {
          inFence = '';
          fenceLen = 0;
        }
        if (nlIdx === -1) return -1;
        pos = nlIdx + 1;
        atLineStart = true;
        continue;
      }
      const fm = tl.match(/^(`{3,}|~{3,})([^\n]*)$/);
      if (fm && (!fm[1].startsWith('`') || !fm[2].includes('`'))) {
        inFence = fm[1][0];
        fenceLen = fm[1].length;
        if (nlIdx === -1) return -1;
        pos = nlIdx + 1;
        atLineStart = true;
        continue;
      }
    }

    const ch = input[pos];
    if (ch === '\n') {
      atLineStart = true;
      pos++;
      continue;
    }
    atLineStart = false;

    if (ch === '`') {
      const nlIdx = input.indexOf('\n', pos);
      const rem = nlIdx === -1 ? input.slice(pos) : input.slice(pos, nlIdx);
      let ticks = 0;
      while (ticks < rem.length && rem[ticks] === '`') ticks++;
      const delim = '`'.repeat(ticks);
      const closeRel = rem.indexOf(delim, ticks);
      if (closeRel !== -1) {
        pos += closeRel + ticks;
        continue;
      }
      pos += ticks;
      continue;
    }

    if (input.startsWith('@endmarkdown', pos)) {
      const after = pos + '@endmarkdown'.length;
      if (after >= input.length || !/[A-Za-z0-9_]/.test(input[after])) {
        return pos;
      }
    }
    pos++;
  }
  return -1;
}

export function maskMarkdownRegionsPreservingLines(src) {
  const str = String(src ?? '');
  if (!str.includes('@markdown') && !str.includes('<x-markdown') && !str.includes('<x:markdown')) {
    return str;
  }
  const chars = str.split('');
  const maskSpan = (s, e) => {
    for (let k = s; k < e && k < chars.length; k++) {
      if (chars[k] !== '\n' && chars[k] !== '\r') chars[k] = ' ';
    }
  };
  const maskCodeInRegion = (regStart, regEnd) => {
    const sub = str.slice(regStart, regEnd);
    let pos = 0;
    while (pos < sub.length) {
      let lineEnd = sub.indexOf('\n', pos);
      if (lineEnd === -1) lineEnd = sub.length;
      const line = sub.slice(pos, lineEnd);
      const tl = line.replace(/^[ \t]+/, '');
      const fm = tl.match(/^(`{3,}|~{3,})([^\n]*)$/);
      if (fm && (!fm[1].startsWith('`') || !fm[2].includes('`'))) {
        const fChar = fm[1][0];
        const fLen = fm[1].length;
        const fenceStart = pos;
        let cur = lineEnd < sub.length ? lineEnd + 1 : sub.length;
        while (cur < sub.length) {
          let nextNL = sub.indexOf('\n', cur);
          if (nextNL === -1) nextNL = sub.length;
          const cl = sub.slice(cur, nextNL).trim();
          if (cl.length >= fLen && [...cl].every((c) => c === fChar)) {
            cur = nextNL < sub.length ? nextNL + 1 : sub.length;
            break;
          }
          cur = nextNL < sub.length ? nextNL + 1 : sub.length;
        }
        maskSpan(regStart + fenceStart, regStart + cur);
        pos = cur;
        continue;
      }
      if (line.includes('`')) {
        let lp = 0;
        while (lp < line.length) {
          if (line[lp] === '\\' && lp + 1 < line.length) {
            lp += 2;
            continue;
          }
          if (line[lp] === '`') {
            let ticks = 0;
            while (lp + ticks < line.length && line[lp + ticks] === '`') ticks++;
            const delim = '`'.repeat(ticks);
            const closeIdx = line.indexOf(delim, lp + ticks);
            if (closeIdx !== -1) {
              maskSpan(regStart + pos + lp, regStart + pos + closeIdx + ticks);
              lp = closeIdx + ticks;
              continue;
            }
            lp += ticks;
            continue;
          }
          lp++;
        }
      }
      pos = lineEnd < sub.length ? lineEnd + 1 : sub.length;
    }
  };

  let cursor = 0;
  while (cursor < str.length) {
    if (str.startsWith('@markdown', cursor) && (cursor + 9 >= str.length || !/[A-Za-z0-9_]/.test(str[cursor + 9]))) {
      let after = cursor + 9;
      while (after < str.length && (str[after] === ' ' || str[after] === '\t')) after++;
      let hasArgs = false;
      if (after < str.length && str[after] === '(') {
        let depth = 0;
        let q = '';
        for (let j = after; j < str.length; j++) {
          if (q) {
            if (str[j] === '\\') j++;
            else if (str[j] === q) q = '';
            continue;
          }
          if (str[j] === '"' || str[j] === "'") q = str[j];
          else if (str[j] === '(') depth++;
          else if (str[j] === ')') {
            depth--;
            if (depth === 0) {
              after = j + 1;
              hasArgs = true;
              break;
            }
          }
        }
      }
      const endIdx = findMarkdownEndDirective(str, after);
      if (endIdx !== -1) {
        maskCodeInRegion(after, endIdx);
        cursor = endIdx + '@endmarkdown'.length;
        continue;
      }
      if (hasArgs) {
        cursor = after;
        continue;
      }
    }
    if (str.startsWith('<x-markdown', cursor) || str.startsWith('<x:markdown', cursor)) {
      const tagEnd = str.indexOf('>', cursor);
      if (tagEnd !== -1 && str[tagEnd - 1] !== '/') {
        let closeIdx = str.indexOf('</x-markdown>', tagEnd + 1);
        let closeLen = '</x-markdown>'.length;
        if (closeIdx === -1) {
          closeIdx = str.indexOf('</x:markdown>', tagEnd + 1);
          closeLen = '</x:markdown>'.length;
        }
        if (closeIdx !== -1) {
          maskCodeInRegion(tagEnd + 1, closeIdx);
          cursor = closeIdx + closeLen;
          continue;
        }
      }
    }
    cursor++;
  }
  return chars.join('');
}
