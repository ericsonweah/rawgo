
'use strict';

// resources/assets/js/reactive/parser/Parser.js
/**
 * Parser for Reactive Templating Language
 * ---------------------------------------
 * Parses tokens produced by the Lexer into an Abstract Syntax Tree (AST).
 */
const BLOCK_CLOSERS = {
    if: ['endif'],
    unless: ['endunless'],
    foreach: ['endforeach'],
    forelse: ['empty', 'endforelse'],
    for: ['endfor'],
    while: ['endwhile'],
    isset: ['endisset'],
    empty: ['endempty'],
    error: ['enderror'],
    switch: ['endswitch'],

    section: ['endsection', 'show', 'append', 'overwrite'],
    push: ['endpush'],
    prepend: ['endprepend'],
    once: ['endonce'],
    macro: ['endmacro'],

    component: ['endcomponent'],
    slot: ['endslot'],

    hasslot: ['endhasslot'],
    slotexists: ['endslotexists'],
    unlessslot: ['endunlessslot'],
    hasanyslot: ['endhasanyslot'],

    hasSection: ['endhasSection'],

    island: ['endisland'],
    verbatim: ['endverbatim'],
    docscode: ['enddocscode'],
    php: ['endphp'],
};

export class Parser {
    constructor(tokens) {
        this.tokens = tokens;
        this.cursor = 0;
    }

    parse() {
        const root = { type: 'ROOT', children: [] };
        while (!this._eof()) {
            root.children.push(this._walk());
        }
        return root;
    }

    _walk() {
        const token = this.tokens[this.cursor];

        if (token.type === 'TEXT') {
            this.cursor++;
            return { type: 'TEXT', value: token.value };
        }

        if (token.type === 'INTERPOLATION') {
            this.cursor++;
            return { type: 'INTERPOLATION', value: token.value };
        }

        if (token.type === 'RAW_INTERPOLATION') {
            this.cursor++;
            return { type: 'RAW_INTERPOLATION', value: token.value };
        }

        if (token.type === 'COMPONENT_OPEN') {
            return this._parseComponent();
        }

        if (token.type === 'DIRECTIVE') {
            return this._parseDirective();
        }

        // Fallback
        this.cursor++;
        return { type: 'TEXT', value: '' };
    }

    _parseComponent() {
        const open = this.tokens[this.cursor].value;
        this.cursor++;

        const node = {
            type: 'COMPONENT',
            name: open.name,
            attrs: open.attrs,
            children: [],
        };

        if (open.selfClosing) return node;

        while (!this._eof()) {
            const t = this.tokens[this.cursor];
            if (t.type === 'COMPONENT_CLOSE' && t.value.name === open.name) {
                this.cursor++;
                break;
            }
            node.children.push(this._walk());
        }

        return node;
    }

    _parseDirective() {
        const { name, args } = this.tokens[this.cursor].value;
        this.cursor++;

        // Inline @php(...)
        if (name === 'php' && args != null && args.trim() !== '') {
            return { type: 'DIRECTIVE', name, args, children: [] };
        }

        // Block?
        const closers = BLOCK_CLOSERS[name];
        if (!closers) {
            return { type: 'DIRECTIVE', name, args, children: [] };
        }

        // Special forelse
        if (name === 'forelse') {
            return this._parseForelse(name, args);
        }

        const node = { type: 'DIRECTIVE', name, args, children: [], closer: null };

        while (!this._eof()) {
            const t = this.tokens[this.cursor];
            if (t.type === 'DIRECTIVE' && closers.includes(t.value.name)) {
                node.closer = t.value.name;
                this.cursor++; // consume closer
                break;
            }
            node.children.push(this._walk());
        }

        return node;
    }

    _parseForelse(name, args) {
        const node = { type: 'DIRECTIVE', name, args, children: [], emptyChildren: [] };
        let inEmpty = false;

        while (!this._eof()) {
            const t = this.tokens[this.cursor];

            if (t.type === 'DIRECTIVE' && t.value.name === 'empty' && (t.value.args == null || t.value.args.trim() === '')) {
                inEmpty = true;
                this.cursor++; // consume delimiter
                continue;
            }

            if (t.type === 'DIRECTIVE' && t.value.name === 'endforelse') {
                this.cursor++; // consume
                break;
            }

            (inEmpty ? node.emptyChildren : node.children).push(this._walk());
        }

        return node;
    }

    _eof() {
        return this.cursor >= this.tokens.length;
    }
}
