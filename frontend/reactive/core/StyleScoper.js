
'use strict';
// resources/assets/js/reactive/core/StyleScoper.js

export class StyleScoper {
    constructor() {
        this.cache = new Set();
    }

    process(template, componentName) {
        // 1. Generate unique Scope ID
        const scopeId = 'data-v-' + this._hash(componentName + template.slice(0, 50));
        
        // 2. Extract <style> blocks
        let css = '';
        const htmlWithoutStyle = template.replace(/<style>([\s\S]*?)<\/style>/gi, (_, cssContent) => {
            css += cssContent;
            return ''; 
        });

        // If no CSS, return original (Optimization)
        if (!css) return { html: template, css: null, scopeId: null };

        // 3. Scope the CSS rules
        const scopedCss = this._scopeCss(css, scopeId);

        // 4. Attribute the HTML elements
        // 🔥 FIX: We now check the tag name before injecting the scope ID.
        // We ignore <x-*>, <template>, <slot>, etc. to prevent compiler errors.
        const scopedHtml = htmlWithoutStyle.replace(
            /(<([a-z0-9-]+))(?=\s|>)/gi, 
            (match, fullTag, tagName) => {
                const lower = tagName.toLowerCase();
                
                // Blocklist: Do not scope these tags
                if (lower.startsWith('x-') || 
                    ['template', 'slot', 'script', 'style', 'head', 'body', 'html', 'meta', 'link'].includes(lower)) {
                    return match;
                }
                
                // Inject scope ID for standard elements (div, span, p, etc.)
                return `${fullTag} ${scopeId}`;
            }
        );

        return { html: scopedHtml, css: scopedCss, scopeId };
    }

    inject(css, scopeId) {
        if (this.cache.has(scopeId)) return;
        
        const style = document.createElement('style');
        style.setAttribute('type', 'text/css');
        style.setAttribute('id', scopeId);
        style.textContent = css;
        document.head.appendChild(style);
        
        this.cache.add(scopeId);
    }

    _hash(str) {
        let hash = 0;
        for (let i = 0; i < str.length; i++) {
            hash = (hash << 5) - hash + str.charCodeAt(i);
            hash |= 0;
        }
        return Math.abs(hash).toString(36);
    }

    _scopeCss(css, scopeId) {
        return css.replace(/([^\r\n,{}]+)(,(?=[^}]*{)|\s*{)/g, (match, selector, suffix) => {
            selector = selector.trim();
            if (selector.startsWith('@') || selector.includes('%')) return match;
            return `${selector}[${scopeId}]${suffix}`;
        });
    }
}
