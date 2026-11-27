
'use strict';

// resources/assets/js/reactive/parser/Token.js
/**
 * Token Definitions for Reactive Templating Language
 * ---------------------------------------------------
 * Defines the various token types used during lexing and parsing.
 */

export const TokenType = {
    TEXT: 'TEXT',                   // Standard HTML text
    MUSTACHE: 'MUSTACHE',           // {{ value }}
    RAW_MUSTACHE: 'RAW_MUSTACHE',   // {!! value !!}
    DIRECTIVE: 'DIRECTIVE',         // @if, @foreach, etc.
    DIRECTIVE_END: 'DIRECTIVE_END', // @endif, @endforeach
    EOF: 'EOF'                      // End of file
};

export class Token {
    constructor(type, value, line, position) {
        this.type = type;
        this.value = value;
        this.line = line;
        this.position = position;
    }
}
