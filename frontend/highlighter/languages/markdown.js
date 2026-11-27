'use strict';

/** Stateful-enough Markdown lexer for documentation rendering. It preserves source exactly. */
export function tokenizeMarkdown(source) {
  const code = String(source ?? '');
  const tokens = [];
  const push = (type, value) => {
    if (!value) return;
    const last = tokens[tokens.length - 1];
    if (last && last.type === type) last.value += value;
    else tokens.push({ type, value });
  };
  let index = 0;
  let fenced = null;

  while (index < code.length) {
    const lineEnd = code.indexOf('\n', index);
    const end = lineEnd === -1 ? code.length : lineEnd + 1;
    const line = code.slice(index, end);
    const body = line.endsWith('\n') ? line.slice(0, -1) : line;
    const newline = line.endsWith('\n') ? '\n' : '';

    const fence = /^(\s*)(```+|~~~+)([^\n]*)$/.exec(body);
    if (fence) {
      push('text', fence[1]);
      push('punctuation', fence[2]);
      const tail = fence[3] || '';
      if (tail) {
        const whitespace = tail.match(/^\s*/)?.[0] || '';
        push('text', whitespace);
        push('type', tail.slice(whitespace.length));
      }
      if (!fenced) fenced = fence[2][0];
      else if (fence[2][0] === fenced) fenced = null;
      push('text', newline);
      index = end;
      continue;
    }

    if (fenced) {
      push('text', line);
      index = end;
      continue;
    }

    const heading = /^(\s*)(#{1,6})(\s+)(.*)$/.exec(body);
    const quote = /^(\s*)(>+)(\s?)(.*)$/.exec(body);
    const list = /^(\s*)([-+*]|\d+[.)])(\s+)(.*)$/.exec(body);
    if (heading) { push('text', heading[1]); push('keyword', heading[2]); push('text', heading[3]); tokenizeInline(heading[4], push); }
    else if (quote) { push('text', quote[1]); push('punctuation', quote[2]); push('text', quote[3]); tokenizeInline(quote[4], push); }
    else if (list) { push('text', list[1]); push('punctuation', list[2]); push('text', list[3]); tokenizeInline(list[4], push); }
    else if (/^\s*(?:-{3,}|\*{3,}|_{3,})\s*$/.test(body)) push('punctuation', body);
    else tokenizeInline(body, push);
    push('text', newline);
    index = end;
  }
  return tokens;
}

function tokenizeInline(text, push) {
  let index = 0;
  while (index < text.length) {
    const start = index;
    if (text[index] === '`') {
      const ticks = readRun(text, index, '`');
      const close = text.indexOf(ticks.value, ticks.end);
      if (close !== -1) { push('punctuation', ticks.value); push('string', text.slice(ticks.end, close)); push('punctuation', ticks.value); index = close + ticks.value.length; continue; }
    }
    if (text.startsWith('![', index) || text[index] === '[') {
      const image = text.startsWith('![', index);
      const labelStart = index + (image ? 2 : 1);
      const labelEnd = text.indexOf(']', labelStart);
      if (labelEnd !== -1 && text[labelEnd + 1] === '(') {
        const urlEnd = findClosingParen(text, labelEnd + 1);
        if (urlEnd !== -1) {
          push('punctuation', image ? '![' : '['); tokenizeInline(text.slice(labelStart, labelEnd), push); push('punctuation', ']('); push('string', text.slice(labelEnd + 2, urlEnd)); push('punctuation', ')'); index = urlEnd + 1; continue;
        }
      }
    }
    if (text.startsWith('**', index) || text.startsWith('__', index)) {
      const marker = text.slice(index, index + 2); const close = text.indexOf(marker, index + 2);
      if (close !== -1) { push('punctuation', marker); push('keyword', text.slice(index + 2, close)); push('punctuation', marker); index = close + 2; continue; }
    }
    if (text[index] === '*' || text[index] === '_') {
      const marker = text[index]; const close = text.indexOf(marker, index + 1);
      if (close !== -1) { push('punctuation', marker); push('string', text.slice(index + 1, close)); push('punctuation', marker); index = close + 1; continue; }
    }
    if (text[index] === '&' && /^&(?:#\d+|#x[0-9a-f]+|[a-z][a-z0-9]+);/i.test(text.slice(index))) {
      const entity = /^&(?:#\d+|#x[0-9a-f]+|[a-z][a-z0-9]+);/i.exec(text.slice(index))[0]; push('constant', entity); index += entity.length; continue;
    }
    index++;
    while (index < text.length && !'`[!_*&'.includes(text[index])) index++;
    push('text', text.slice(start, index));
    if (index <= start) { push('text', text[start]); index = start + 1; }
  }
}
function readRun(text, start, char) { let end = start; while (text[end] === char) end++; return { value: text.slice(start, end), end }; }
function findClosingParen(text, open) { let depth = 0; for (let index = open; index < text.length; index++) { if (text[index] === '(') depth++; else if (text[index] === ')' && --depth === 0) return index; } return -1; }

export default tokenizeMarkdown;
