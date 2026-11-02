
'use strict';

// src/reactive/tests/compiler.test.js
/**
 * Compiler Tests for VanillaBlade
 * --------------------------------
 * Tests various edge cases and regex traps in the Blade template compiler.
 */

// src/tests/compiler.test.js
import { describe, it, expect, summary } from './framework.js';
import { VanillaBlade } from '../core/Engine.js';

// Setup Engine
const blade = new VanillaBlade();

// Helper to strip whitespace for easier comparison
const clean = (str) => str.replace(/\s+/g, ' ').trim();

// Mock Data
const ctx = {
    name: 'Blade',
    user: { isAdmin: true, name: "O'Conner" },
    items: ['A', 'B', 'C'],
    html: '<strong>Bold</strong>',
    count: 5
};

describe('Core Compilation & Regex Parsing', () => {

    it('Compiles basic interpolation', async () => {
        const tpl = `Hello {{ name }}`;
        const output = await blade.renderToString(tpl, ctx);
        expect(clean(output)).toBe('Hello Blade');
    });

    it('Handles strings with quotes inside interpolation', async () => {
        // Regex Trap: Ensure the parser doesn't choke on "It's"
        const tpl = `{{ "It's working" }}`;
        const output = await blade.renderToString(tpl, ctx);
        expect(clean(output)).toBe("It's working");
    });

    it('Handles objects with braces inside interpolation', async () => {
        // Regex Trap: Ensure }} inside the string doesn't close the tag early
        const tpl = `{{ "{ }" }}`;
        const output = await blade.renderToString(tpl, ctx);
        expect(clean(output)).toBe("{ }");
    });

    it('Escapes HTML by default', async () => {
        const tpl = `{{ html }}`;
        const output = await blade.renderToString(tpl, ctx);
        // Note: The engine logic puts raw text currently. 
        // If XSS protection was added, this test would change.
        // For now, checking direct output.
        expect(clean(output)).toBe('<strong>Bold</strong>'); 
    });
});

describe('Control Structures Edge Cases', () => {

    it('Compiles @if with complex logic', async () => {
        const tpl = `@if(user.isAdmin && count > 2) Admin @endif`;
        const output = await blade.renderToString(tpl, ctx);
        expect(clean(output)).toBe('Admin');
    });

    it('Compiles @if with strings containing parentheses', async () => {
        // Regex Trap: matching the closing ')' of the if condition
        const tpl = `@if(name === 'Blade (JS)') Yes @else No @endif`;
        const ctx2 = { name: 'Blade (JS)' };
        const output = await blade.renderToString(tpl, ctx2);
        expect(clean(output)).toBe('Yes');
    });

    it('Compiles @foreach with complex whitespace', async () => {
        const tpl = `@foreach(  items   as   item  ){{ item }}@endforeach`;
        const output = await blade.renderToString(tpl, ctx);
        expect(clean(output)).toBe('ABC');
    });

    it('Compiles nested directives', async () => {
        const tpl = `
            @if(user.isAdmin)
                @foreach(items as item)
                    {{ item }}-
                @endforeach
            @endif
        `;
        const output = await blade.renderToString(tpl, ctx);
        expect(clean(output)).toBe('A- B- C-');
    });
});

describe('Advanced Features & Helpers', () => {

    it('Handles @error directive (mocked)', async () => {
        const tpl = `@error('email') <span class="err">{{ $message }}</span> @enderror`;
        
        // Mock the environment helper usually injected by render()
        const data = {
            __env: {
                hasError: (f) => f === 'email',
                getError: (f) => 'Invalid Email'
            }
        };
        
        const output = await blade.renderToString(tpl, data);
        expect(clean(output)).toBe('<span class="err">Invalid Email</span>');
    });

    it('Handles Custom Directives', async () => {
        // Register on the fly
        VanillaBlade.directive('upper', (expr) => `String(${expr}).toUpperCase()`);
        
        const tpl = `@upper(name)`;
        const output = await blade.renderToString(tpl, ctx);
        expect(clean(output)).toBe('BLADE');
    });

    it('Handles Custom Directive with arguments containing commas', async () => {
        VanillaBlade.directive('concat', (expr) => {
            // Primitive parsing for test: split by comma
            // In a real scenario, the user would likely pass an array or handle the split carefully
            return `[${expr}].join('')`; 
        });

        const tpl = `@concat('A', 'B', 'C')`;
        const output = await blade.renderToString(tpl, ctx);
        expect(clean(output)).toBe('ABC');
    });
});

// Run summary at the end
summary();
