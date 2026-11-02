
'use strict';
// resources/assets/js/reactive/VanillaBlade.js

import { Lexer } from "../parser/Lexer.js";
import { Parser } from "../parser/Parser.js";
import { Compiler } from "../compiler/Compiler.js";
import { effect } from "../libs/reactivity.js";
import { applyDirectivesTree } from "../libs/directives.js";
import { createCache } from "../libs/create-cache.js";
import "../libs/dom.js";

const morph = (...args) => {
    const implementation = globalThis.rawnodelivedom || globalThis.window?.rawnodelivedom;
    if (typeof implementation !== 'function') throw new Error('LegacyVanillaBlade requires an injected global rawnodelivedom morph implementation.');
    return implementation(...args);
};

export class VanillaBlade {

    constructor(config = {}) {
        this.config = config;
        this.store = config.store || null;

        this.templateCache = createCache({
            maxSize: 500,
            persist: true,
            persistKey: "blade_tpl",
            ttl: 0,
        });
    }

    async compile(template) {
        const cachedCode = this.templateCache.get(template);
        if (cachedCode) return cachedCode;

        const tokens = new Lexer(template).tokenize();
        const ast = new Parser(tokens).parse();
        const compiler = new Compiler(ast, { libPath: this.config.libPath });
        const jsCode = compiler.compile();
        
        this.templateCache.set(template, jsCode);
        return jsCode;
    }

    async render(template, data) {
        const jsCode = await this.compile(template);
        const blob = new Blob([jsCode], { type: "text/javascript" });
        const url = URL.createObjectURL(blob);

        try {
            const module = await import(url);

            if (this.store) {
                data.$store = this.store;
            } else {
                data.$store = {};
            }

            const viewProxy = new Proxy(data, {
                get: (target, prop) => {
                    if (prop === "$store" && data.__store) return data.__store;
                    const val = target[prop];
                    if (typeof val === "function" && (!val.length || val.set)) {
                        return val();
                    }
                    return val;
                },
            });

            let renderFn = module.render(viewProxy);

            const resolveHtml = async () => {
                if (!data.__env) {
                    data.__env = {
                        renderComponent: async (name, props, slotHtml) => {
                            let compTemplate = this.config.components?.[name];

                            if (!compTemplate && this.config.componentLoader) {
                                try {
                                    compTemplate = await this.config.componentLoader(name);
                                    if (!this.config.components) this.config.components = {};
                                    this.config.components[name] = compTemplate;
                                } catch (e) {
                                    console.warn(`Blade: Component <x-${name}> could not be loaded.`);
                                }
                            }

                            if (!compTemplate) return ``;

                            const compCode = await this.compile(compTemplate);
                            const blob = new Blob([compCode], { type: "text/javascript" });
                            const compUrl = URL.createObjectURL(blob);
                            try {
                                const mod = await import(compUrl);
                                
                                // 🔥 FIX: Component Inheritance
                                const compCtx = { 
                                    ...data,      // 1. Inherit parent scope (isLoggedIn, user, etc.)
                                    ...props,     // 2. Props override parent scope
                                    slot: slotHtml, 
                                    __env: data.__env,
                                    $store: viewProxy.$store
                                };
                                
                                return await mod.render(compCtx)();
                            } finally {
                                URL.revokeObjectURL(compUrl);
                            }
                        },
                    };
                }

                let result = await renderFn();

                if (typeof result === 'object' && result.layout) {
                    const layoutName = result.layout;
                    const sections = result.sections;
                    if (!this.config.layouts || !this.config.layouts[layoutName]) {
                        throw new Error(`Layout '${layoutName}' not found.`);
                    }
                    const layoutTemplate = this.config.layouts[layoutName];
                    const layoutCode = await this.compile(layoutTemplate);
                    const blob = new Blob([layoutCode], { type: 'text/javascript' });
                    const lUrl = URL.createObjectURL(blob);
                    try {
                        const layoutModule = await import(lUrl);
                        const contextWithSections = Object.create(viewProxy); 
                        contextWithSections.__sections = sections;
                        return layoutModule.render(contextWithSections)();
                    } finally {
                        URL.revokeObjectURL(lUrl);
                    }
                }
                
                return result;
            };

            const container = document.createElement("div");
            let cleanup = null;

            effect(async () => {
                const html = await resolveHtml();
                const temp = document.createElement("template");
                temp.innerHTML = html || "";

                morph(container, temp.content, { childrenOnly: true });

                if (cleanup) cleanup();
                cleanup = applyDirectivesTree(container, data);
            });

            return container;
        } finally {
            URL.revokeObjectURL(url);
        }
    }
}
