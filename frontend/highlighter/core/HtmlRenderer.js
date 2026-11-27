'use strict';

import { HighlighterInputLimitError } from './errors.js';
import { byteLength, escapeAttribute, escapeHtml } from './safe.js';

export const DEFAULT_TOKEN_CLASS = Object.freeze({
  comment: 'rp-token-comment',
  string: 'rp-token-string',
  keyword: 'rp-token-keyword',
  directive: 'rp-token-directive rp-token-keyword',
  live: 'rp-token-live',
  echo: 'rp-token-echo',
  variable: 'rp-token-variable',
  function: 'rp-token-function rp-token-func',
  type: 'rp-token-type rp-token-classname',
  property: 'rp-token-property',
  constant: 'rp-token-constant',
  number: 'rp-token-number',
  boolean: 'rp-token-boolean',
  null: 'rp-token-null',
  operator: 'rp-token-operator',
  punctuation: 'rp-token-punctuation',
  tag: 'rp-token-tag',
  component: 'rp-token-component rp-token-tag',
  attr: 'rp-token-attr',
});

export const DEFAULT_TOKEN_SCOPE = Object.freeze({
  comment: 'comment', string: 'string string.quoted', keyword: 'keyword keyword.control',
  directive: 'keyword keyword.control keyword.control.directive', live: 'support.function support.function.live',
  echo: 'support.function support.function.echo', variable: 'variable variable.other.readwrite',
  function: 'entity.name.function support.function', type: 'entity.name.type entity.name.class support.type',
  property: 'variable.other.property support.variable.property', constant: 'constant constant.language',
  number: 'constant constant.numeric', boolean: 'constant constant.language constant.language.boolean',
  null: 'constant constant.language constant.language.null', operator: 'keyword.operator', punctuation: 'punctuation',
  tag: 'entity.name.tag meta.tag', component: 'entity.name.tag meta.tag support.class.component',
  attr: 'entity.other.attribute-name',
});

export class HtmlRenderer {
  constructor(options = {}) {
    this.tokenClass = Object.freeze({ ...DEFAULT_TOKEN_CLASS, ...(options.tokenClass || {}) });
    this.tokenScope = Object.freeze({ ...DEFAULT_TOKEN_SCOPE, ...(options.tokenScope || {}) });
  }

  render(tokens, options = {}) {
    const buffer = new OutputBuffer(options.maxOutputBytes || 64 * 1024 * 1024);
    const wrapLines = options.wrapLines === true || hasLineHighlights(options.highlightLines);
    if (wrapLines) this.renderWrapped(tokens, options, buffer);
    else for (const token of tokens || []) buffer.append(this.renderToken(token.type, token.value));
    return buffer.toString();
  }

  renderToken(type, value) {
    if (!value) return '';
    if (type === 'text') return escapeHtml(value);
    const cssClass = this.tokenClass[type] || '';
    if (!cssClass) return escapeHtml(value);
    const scope = this.tokenScope[type] || type;
    return `<span class="${cssClass}" data-token="${type}" data-scope="${scope}">${escapeHtml(value)}</span>`;
  }

  renderWrapped(tokens, options, buffer) {
    const startLine = Number.isSafeInteger(options.startLine) && options.startLine > 0 ? options.startLine : 1;
    const highlights = options.highlightLines || null;
    const maxLines = Number(options.maxLines) || 1_000_000;
    let lineNumber = startLine;
    let lineBuffer = '';
    let lineCount = 0;
    const flush = () => {
      lineCount++;
      if (lineCount > maxLines) {
        throw new HighlighterInputLimitError(`Rendered line count exceeds ${maxLines}.`, {
          code: 'HIGHLIGHTER_LINE_COUNT_LIMIT', details: { maxLines },
        });
      }
      const classes = ['rp-line'];
      if (highlights?.has?.(lineNumber)) classes.push('rp-line--hl');
      const states = options.lineStates || null;
      let focused = false;
      for (const state of ['added', 'removed', 'warning', 'error', 'focused']) {
        if (states?.[state]?.has?.(lineNumber)) { classes.push(`rp-line--${state}`); if (state === 'focused') focused = true; }
      }
      if (states?.focused?.size && !focused) classes.push('rp-line--dim');
      const annotation = annotationFor(options.lineAnnotations, lineNumber);
      if (annotation?.className && /^rp-line--[a-z0-9_-]+$/i.test(annotation.className)) classes.push(annotation.className);
      const attributes = [
        `class="${classes.join(' ')}"`,
        `data-line="${lineNumber}"`,
        annotation?.label ? `data-annotation="${escapeAttribute(annotation.label)}"` : '',
        annotation?.title ? `title="${escapeAttribute(annotation.title)}"` : '',
      ].filter(Boolean).join(' ');
      buffer.append(`<span ${attributes}>${lineBuffer}</span>`);
      lineBuffer = '';
      lineNumber++;
    };

    if (!tokens?.length) { flush(); return; }
    let firstOutputLine = true;
    for (const token of tokens) {
      const parts = String(token.value ?? '').split('\n');
      for (let index = 0; index < parts.length; index++) {
        lineBuffer += this.renderToken(token.type, parts[index]);
        if (index < parts.length - 1) {
          if (!firstOutputLine || buffer.length > 0) buffer.append('\n');
          flush();
          firstOutputLine = false;
        }
      }
    }
    if (!firstOutputLine || buffer.length > 0) buffer.append('\n');
    flush();
  }
}

class OutputBuffer {
  constructor(maxBytes) { this.maxBytes = maxBytes; this.bytes = 0; this.parts = []; this.length = 0; }
  append(value) {
    const text = String(value ?? '');
    if (!text) return;
    const bytes = byteLength(text);
    if (this.bytes + bytes > this.maxBytes) {
      throw new HighlighterInputLimitError(`Highlighted HTML exceeds ${this.maxBytes} bytes.`, {
        code: 'HIGHLIGHTER_OUTPUT_LIMIT', details: { bytes: this.bytes + bytes, maxOutputBytes: this.maxBytes },
      });
    }
    this.parts.push(text); this.bytes += bytes; this.length += text.length;
  }
  toString() { return this.parts.join(''); }
}
function hasLineHighlights(value) { return !!(value && typeof value.has === 'function' && Number(value.size || 0) > 0); }
function annotationFor(source, line) { const value = source instanceof Map ? source.get(line) : source?.[line] ?? source?.[String(line)]; if (value == null) return null; return typeof value === 'string' ? { label: value } : value; }

export default HtmlRenderer;
