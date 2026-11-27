
'use strict';

// resources/assets/js/reactive/parser/Lexer.js
/**
 * Lexer for Reactive Templating Language
 * --------------------------------------
 * Tokenizes template strings into meaningful tokens for parsing.
 */
export class Lexer {
    constructor(input) {
        this.input = input ?? '';
        this.cursor = 0;
        this.tokens = [];
    }

    tokenize() {
        while (this.cursor < this.input.length) {
            // Comments: {{-- ... --}}
            if (this._startsWith('{{--')) {
                const end = this.input.indexOf('--}}', this.cursor + 4);
                if (end === -1) {
                    this.cursor = this.input.length;
                    break;
                }
                this.cursor = end + 4;
                continue;
            }

            // Escapes (Blade-like)
            if (this._startsWith('@@')) {
                this.tokens.push({ type: 'TEXT', value: '@' });
                this.cursor += 2;
                continue;
            }
            if (this._startsWith('@{{')) {
                this.tokens.push({ type: 'TEXT', value: '{{' });
                this.cursor += 3;
                continue;
            }

            // Raw interpolation: {!! ... !!}
            if (this._startsWith('{!!')) {
                this._readRawInterpolation();
                continue;
            }

            // Escaped interpolation: {{ ... }}
            if (this._startsWith('{{')) {
                this._readInterpolation();
                continue;
            }

            // Component tags: <x-foo>, <x:foo>, </x-foo>, </x:foo>
            if (this._startsWith('<x-') || this._startsWith('<x:')) {
                this._readComponentOpen();
                continue;
            }
            if (this._startsWith('</x-') || this._startsWith('</x:')) {
                this._readComponentClose();
                continue;
            }

            // Directives: @if(...), @component(...), @verbatim, etc.
            if (this.input[this.cursor] === '@') {
                if (this._isEmailOrWordAt()) {
                    this.tokens.push({ type: 'TEXT', value: '@' });
                    this.cursor++;
                    continue;
                }
                this._readDirectiveOrText();
                continue;
            }

            // Plain text
            this._readText();
        }

        return this.tokens;
    }

    _startsWith(str) {
        return this.input.startsWith(str, this.cursor);
    }

    _isEmailOrWordAt() {
        if (this.cursor === 0) return false;
        const prev = this.input[this.cursor - 1];
        if (!/[A-Za-z0-9_.-]/.test(prev)) return false;
        let i = this.cursor + 1;
        while (i < this.input.length && /[A-Za-z0-9_]/.test(this.input[i])) i++;
        if (i > this.cursor + 1 && i + 1 < this.input.length && this.input[i] === '.' && /[A-Za-z0-9_]/.test(this.input[i + 1])) {
            return true;
        }
        return false;
    }

    _findClosingDelimiterOutsideQuotes(start, delim) {
        let quote = '';
        let esc = false;
        const max = this.input.length - delim.length;
        for (let i = start; i <= max; i++) {
            const ch = this.input[i];
            if (quote) {
                if (esc) { esc = false; continue; }
                if (ch === '\\') { esc = true; continue; }
                if (ch === quote) quote = '';
                continue;
            }
            if (ch === '"' || ch === "'" || ch === '`') {
                quote = ch;
                continue;
            }
            if (this.input.startsWith(delim, i)) return i;
        }
        return -1;
    }

    _readText() {
        const start = this.cursor;
        while (this.cursor < this.input.length) {
            if (
                this._startsWith('{{--') ||
                this._startsWith('@@') ||
                this._startsWith('@{{') ||
                this._startsWith('{!!') ||
                this._startsWith('{{') ||
                this._startsWith('<x-') ||
                this._startsWith('<x:') ||
                this._startsWith('</x-') ||
                this._startsWith('</x:') ||
                this.input[this.cursor] === '@'
            ) break;
            this.cursor++;
        }
        const text = this.input.slice(start, this.cursor);
        if (text) this.tokens.push({ type: 'TEXT', value: text });
    }

    _readInterpolation() {
        const start = this.cursor + 2;
        const end = this._findClosingDelimiterOutsideQuotes(start, '}}');
        if (end === -1) {
            this.tokens.push({ type: 'TEXT', value: this.input.slice(this.cursor) });
            this.cursor = this.input.length;
            return;
        }
        const expr = this.input.slice(start, end).trim();
        this.tokens.push({ type: 'INTERPOLATION', value: expr });
        this.cursor = end + 2;
    }

    _readRawInterpolation() {
        const start = this.cursor + 3;
        const end = this._findClosingDelimiterOutsideQuotes(start, '!!}');
        if (end === -1) {
            this.tokens.push({ type: 'TEXT', value: this.input.slice(this.cursor) });
            this.cursor = this.input.length;
            return;
        }
        const expr = this.input.slice(start, end).trim();
        this.tokens.push({ type: 'RAW_INTERPOLATION', value: expr });
        this.cursor = end + 3;
    }

    _readDirectiveOrText() {
        const dir = this._readDirective();
        if (!dir) {
            this.tokens.push({ type: 'TEXT', value: '@' });
            this.cursor++;
            return;
        }

        this.tokens.push({ type: 'DIRECTIVE', value: { name: dir.name, args: dir.args } });

        // Special raw blocks that should NOT be lexed inside
        if (dir.name === 'verbatim') {
            this._readRawUntilEndDirective('endverbatim');
            return;
        }
        if (dir.name === 'docscode') {
            this._readRawUntilEndDirective('enddocscode');
            return;
        }
        if (dir.name === 'php' && (dir.args == null || dir.args.trim() === '')) {
            this._readRawUntilEndDirective('endphp');
            return;
        }

        // Support backend sugar: @island(...).fallback(...)
        if (dir.name === 'island') {
            this._maybeReadIslandFallbackChain();
        }
    }

    _readDirective() {
        if (this.input[this.cursor] !== '@') return null;

        const start = this.cursor;
        this.cursor++; // '@'

        const nameStart = this.cursor;
        while (this.cursor < this.input.length && /[A-Za-z0-9_]/.test(this.input[this.cursor])) {
            this.cursor++;
        }
        const name = this.input.slice(nameStart, this.cursor);
        if (!name) {
            this.cursor = start;
            return null;
        }

        if (
            this.cursor < this.input.length &&
            (this.input[this.cursor] === '=' || (this.input[this.cursor] === '.' && !this.input.startsWith('.fallback', this.cursor)))
        ) {
            this.cursor = start;
            return null;
        }

        let wsCursor = this.cursor;
        while (wsCursor < this.input.length && (this.input[wsCursor] === ' ' || this.input[wsCursor] === '\t')) {
            wsCursor++;
        }

        let args = null;
        if (this.input[wsCursor] === '(') {
            const { inner, endPos } = this._readBalancedParens(wsCursor);
            args = inner.trim();
            this.cursor = endPos;
        }

        return { name, args };
    }

    _readBalancedParens(pos) {
        const input = this.input;
        let depth = 0;
        let quote = null;
        let esc = false;

        for (let i = pos; i < input.length; i++) {
            const ch = input[i];

            if (quote) {
                if (esc) { esc = false; continue; }
                if (ch === '\\') { esc = true; continue; }
                if (ch === quote) quote = null;
                continue;
            }

            if (ch === '"' || ch === "'" || ch === '`') { quote = ch; continue; }

            if (ch === '(') depth++;
            if (ch === ')') {
                depth--;
                if (depth === 0) {
                    return { inner: input.slice(pos + 1, i), endPos: i + 1 };
                }
            }
        }

        // Unbalanced: treat as empty
        return { inner: '', endPos: input.length };
    }

    _readRawUntilEndDirective(endName) {
        const endTag = '@' + endName;
        const start = this.cursor;
        const idx = this.input.indexOf(endTag, start);

        const inner = idx === -1 ? this.input.slice(start) : this.input.slice(start, idx);
        if (inner) this.tokens.push({ type: 'TEXT', value: inner });

        if (idx === -1) {
            this.cursor = this.input.length;
            return;
        }

        // Consume end directive
        this.cursor = idx;
        const endDir = this._readDirective();
        if (endDir) {
            this.tokens.push({ type: 'DIRECTIVE', value: { name: endDir.name, args: endDir.args } });
        }
    }

    _maybeReadIslandFallbackChain() {
        let i = this.cursor;

        // skip whitespace
        while (i < this.input.length && /\s/.test(this.input[i])) i++;

        if (this.input[i] !== '.') return;
        if (!this.input.startsWith('.fallback', i)) return;

        i += '.fallback'.length;

        while (i < this.input.length && /\s/.test(this.input[i])) i++;
        if (this.input[i] !== '(') return;

        const { inner, endPos } = this._readBalancedParens(i);
        this.cursor = endPos;

        // Inject islandfallback + endisland so parser/compiler can handle it as a block
        this.tokens.push({ type: 'DIRECTIVE', value: { name: 'islandfallback', args: inner.trim() } });
        this.tokens.push({ type: 'DIRECTIVE', value: { name: 'endisland', args: null } });
    }

    _readComponentOpen() {
        const isColon = this._startsWith('<x:');
        this.cursor += isColon ? 3 : 3; // "<x-" or "<x:"
        const nameStart = this.cursor;

        while (this.cursor < this.input.length && /[A-Za-z0-9_.:-]/.test(this.input[this.cursor])) {
            this.cursor++;
        }

        const name = this.input.slice(nameStart, this.cursor);

        // Read until '>' respecting quotes
        const attrsStart = this.cursor;
        let quote = null;
        let esc = false;

        while (this.cursor < this.input.length) {
            const ch = this.input[this.cursor];
            if (quote) {
                if (esc) { esc = false; this.cursor++; continue; }
                if (ch === '\\') { esc = true; this.cursor++; continue; }
                if (ch === quote) quote = null;
                this.cursor++;
                continue;
            }

            if (ch === '"' || ch === "'" || ch === '`') { quote = ch; this.cursor++; continue; }
            if (ch === '>') break;
            this.cursor++;
        }

        const rawInside = this.input.slice(attrsStart, this.cursor);
        const selfClosing = rawInside.trim().endsWith('/');

        const attrs = selfClosing ? rawInside.replace(/\/\s*$/, '') : rawInside;

        // consume '>'
        if (this.input[this.cursor] === '>') this.cursor++;

        this.tokens.push({
            type: 'COMPONENT_OPEN',
            value: { name, attrs, selfClosing },
        });
    }

    _readComponentClose() {
        const isColon = this._startsWith('</x:');
        this.cursor += isColon ? 4 : 4; // "</x-" or "</x:"
        const nameStart = this.cursor;

        while (this.cursor < this.input.length && /[A-Za-z0-9_.:-]/.test(this.input[this.cursor])) {
            this.cursor++;
        }
        const name = this.input.slice(nameStart, this.cursor);

        // skip until '>'
        while (this.cursor < this.input.length && this.input[this.cursor] !== '>') this.cursor++;
        if (this.input[this.cursor] === '>') this.cursor++;

        this.tokens.push({ type: 'COMPONENT_CLOSE', value: { name } });
    }
}
