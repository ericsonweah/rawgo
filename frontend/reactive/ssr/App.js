

 'use strict';

// resources/assets/js/reactive/ssr/App.js
/**
 * Minimal SSR Application Framework
 * ---------------------------------
 * A lightweight server-side rendering (SSR) application framework.
 * Supports middleware, routing, and response helpers.
 */
import http from 'http';
import url from 'url';

export class App {
    constructor() {
        this.middlewares = [];
        this.routes = { GET: {}, POST: {}, PUT: {}, DELETE: {} };
    }

    // 1. Middleware Support (app.use)
    use(handler) {
        this.middlewares.push(handler);
    }

    // 2. Route Support (app.get, app.post)
    get(path, handler) { this.routes.GET[path] = handler; }
    post(path, handler) { this.routes.POST[path] = handler; }

    // 3. Request Handler
    async handle(req, res) {
        // Extend Request/Response
        res.json = (data) => {
            res.writeHead(200, { 'Content-Type': 'application/json' });
            res.end(JSON.stringify(data));
        };
        res.send = (html) => {
            res.writeHead(200, { 'Content-Type': 'text/html' });
            res.end(html);
        };
        res.status = (code) => { res.statusCode = code; return res; };

        // Parse URL
        const parsedUrl = url.parse(req.url, true);
        req.query = parsedUrl.query;
        req.path = parsedUrl.pathname;

        // Run Middlewares (Chain)
        let idx = 0;
        const next = async () => {
            if (idx < this.middlewares.length) {
                const mw = this.middlewares[idx++];
                await mw(req, res, next);
            } else {
                this.router(req, res);
            }
        };
        await next();
    }

    // 4. Final Router Logic
    async router(req, res) {
        const method = req.method;
        const handler = this.routes[method][req.path];

        if (handler) {
            await handler(req, res);
        } else {
            // If no API route matches, this is where we fall through...
            // But usually, the SSR middleware is the last "use", so we shouldn't get here 
            // unless SSR failed or wasn't used.
            res.writeHead(404);
            res.end('Not Found');
        }
    }

    listen(port, cb) {
        http.createServer((req, res) => this.handle(req, res)).listen(port, cb);
    }
}
