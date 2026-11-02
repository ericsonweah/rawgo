
'use strict';

// resources/assets/js/reactive/core/DevTools.js

import { effect } from "../libs/reactivity.js";

export class DevTools {
    constructor({ engine, router }) {
        this.engine = engine;
        this.router = router;
        this.isOpen = false;
        this.activeTab = 'state'; // 'state' | 'routes' | 'perf'
        this.root = null;
        
        // Initialize
        this.init();
    }

    init() {
        // Create Host
        const host = document.createElement('div');
        host.id = "vanilla-blade-devtools";
        document.body.appendChild(host);

        // Attach Shadow DOM (isolate styles)
        this.root = host.attachShadow({ mode: 'open' });
        
        // Inject Styles
        const style = document.createElement('style');
        style.textContent = this.getStyles();
        this.root.appendChild(style);

        // Render UI Wrapper
        this.render();

        // 🔥 Reactive Update Loop (No Polling!)
        // We subscribe to the store/router signals so the UI updates instantly.
        effect(() => {
            if (this.isOpen) {
                this.updateContent();
            }
        });
    }

    toggle() {
        this.isOpen = !this.isOpen;
        this.render(); // Re-render wrapper to show/hide panel
    }

    setTab(tab) {
        this.activeTab = tab;
        this.updateContent();
        this.renderTabs(); 
    }

    render() {
        // Clear previous
        const nodes = Array.from(this.root.childNodes).filter(n => n.nodeName !== 'STYLE');
        nodes.forEach(n => n.remove());

        // 1. Toggle Button
        const btn = document.createElement('button');
        btn.className = 'toggle-btn';
        btn.innerHTML = this.isOpen ? '✕' : '🛠️';
        btn.onclick = () => this.toggle();
        this.root.appendChild(btn);

        if (!this.isOpen) return;

        // 2. Main Panel
        const panel = document.createElement('div');
        panel.className = 'panel';
        
        // Header
        const header = document.createElement('div');
        header.className = 'header';
        header.innerHTML = '<strong>VanillaBlade DevTools</strong>';
        panel.appendChild(header);

        // Tabs
        const tabs = document.createElement('div');
        tabs.className = 'tabs';
        
        ['State', 'Routes', 'Cache'].forEach(name => {
            const key = name.toLowerCase();
            const b = document.createElement('button');
            b.textContent = name;
            b.onclick = () => this.setTab(key);
            if (this.activeTab === key) b.classList.add('active');
            tabs.appendChild(b);
        });
        
        panel.appendChild(tabs);
        this.tabsContainer = tabs;

        // Content Area
        const content = document.createElement('div');
        content.className = 'content';
        this.contentContainer = content; 
        panel.appendChild(content);

        this.root.appendChild(panel);
        
        // Initial populate
        this.updateContent();
    }

    renderTabs() {
        if (!this.tabsContainer) return;
        Array.from(this.tabsContainer.children).forEach(btn => {
            if (btn.textContent.toLowerCase() === this.activeTab) {
                btn.classList.add('active');
            } else {
                btn.classList.remove('active');
            }
        });
    }

    updateContent() {
        if (!this.contentContainer || !this.isOpen) return;
        const container = this.contentContainer;
        container.innerHTML = '';

        // --- TAB: STATE ---
        if (this.activeTab === 'state') {
            const pre = document.createElement('pre');
            try {
                // Access global store via the engine or window
                const store = window.view?.store || {};
                
                // Get data from the new Cache system
                // If it's the new createCache, we use serialize() to dump it
                let data = {};
                if (store.cache && typeof store.cache.serialize === 'function') {
                    const snap = store.cache.serialize();
                    // Simplify the dump for display (entries is [key, val, meta])
                    data = snap.entries.reduce((acc, [k, v]) => { 
                        acc[k] = v; return acc; 
                    }, {});
                } else {
                    data = store; // Fallback
                }

                pre.textContent = JSON.stringify(data, null, 2);
            } catch (e) {
                pre.textContent = `State Error: ${e.message}`;
            }
            container.appendChild(pre);
        } 
        
        // --- TAB: ROUTES ---
        else if (this.activeTab === 'routes') {
            // The new router exposes a 'route' signal
            const currentRoute = this.router.route ? this.router.route() : null;

            if (currentRoute) {
                const info = {
                    path: currentRoute.path,
                    params: currentRoute.params,
                    query: currentRoute.query,
                    // Show the component chain
                    chain: (currentRoute.chain || []).map(r => r.path || '/')
                };
                
                const pre = document.createElement('pre');
                pre.textContent = JSON.stringify(info, null, 2);
                container.appendChild(pre);
            } else {
                container.textContent = "No active route.";
            }
        }

        // --- TAB: CACHE STATS ---
        else if (this.activeTab === 'cache') {
            const stats = window.view?.store?.cache?.stats || {};
            const ul = document.createElement('ul');
            
            // If stats are signals, read them
            for (const [k, v] of Object.entries(stats)) {
                const li = document.createElement('li');
                const val = typeof v === 'function' ? v() : v;
                li.innerHTML = `<strong>${k}:</strong> ${val}`;
                ul.appendChild(li);
            }
            container.appendChild(ul);
        }
    }

    getStyles() {
        return `
            .toggle-btn {
                position: fixed; bottom: 20px; right: 20px;
                width: 40px; height: 40px; border-radius: 50%;
                background: #333; border: 2px solid #555;
                color: white; font-size: 18px; cursor: pointer;
                z-index: 99999; display: flex; align-items: center; justify-content: center;
            }
            .panel {
                position: fixed; bottom: 70px; right: 20px;
                width: 400px; height: 500px;
                background: #111; border: 1px solid #444;
                border-radius: 8px; z-index: 99999;
                display: flex; flex-direction: column;
                box-shadow: 0 10px 40px rgba(0,0,0,0.6);
                font-family: Menlo, monospace; color: #eee;
            }
            .header {
                padding: 12px; background: #222; border-bottom: 1px solid #444;
                border-radius: 8px 8px 0 0; font-size: 14px;
            }
            .tabs {
                display: flex; border-bottom: 1px solid #444; background: #1a1a1a;
            }
            .tabs button {
                flex: 1; background: transparent; border: none;
                color: #888; padding: 10px; cursor: pointer;
                border-right: 1px solid #333; font-size: 12px;
            }
            .tabs button:hover { background: #222; color: #fff; }
            .tabs button.active {
                background: #333; color: #4caf50; font-weight: bold;
            }
            .content {
                flex: 1; overflow: auto; padding: 15px;
            }
            pre { margin: 0; white-space: pre-wrap; font-size: 11px; color: #a5d6a7; line-height: 1.4; }
            ul { padding-left: 0; list-style: none; }
            li { margin-bottom: 6px; font-size: 12px; border-bottom: 1px dashed #333; padding-bottom: 4px; }
            strong { color: #64b5f6; }
        `;
    }
}
