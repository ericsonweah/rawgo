# Compatibility

- ESM is canonical. Node `>=20.0.0` is declared and verified across Node `20.0.0`, `20.20.2`, `22.12.0`, `24.21.0`, and `26.10.0` on macOS x64, Linux x64, Linux ARM64, and Windows x64 (`wine64`).
- Root/browser imports retain historical globals. Use narrow primitives when a clean host is needed.
- Native browser qualification executes against exact packed archives in Google Chrome 155 (Chromium/V8), Firefox Developer Edition 159 (Gecko/SpiderMonkey), and Safari 27.0 (WebKit/JavaScriptCore). Modeled DOM results remain separate. See [`docs/PRODUCTION-READINESS.md`](docs/PRODUCTION-READINESS.md) for coverage and limits.
- Controller/Model/Store/Route/Router and both older rendering engines are retained.
- Enterprise, legacy factory, web-component and class-based ReactiveComponent families remain available.
- Legacy bare named signals and router singleton helpers remain for single-application use. Runtime signals and explicit snapshots are isolated.
- Native browser operations need actual document/customElements/History/storage/WebSocket capabilities. Server-only bridge scanning uses node:fs/path.
- Scripts can be imported without running a build or starting a service. Explicit calls/CLI perform task-owned filesystem output.
- `/compat` installs no new service connection; explicit boot and socket configuration opt into application behavior.
- Studio/View/provider/framework integrations are optional. No framework package is required.
- Curated exact entry declarations are validated for exported values and with optional installed tsc. Historical deep JS paths are inventoried; declarations for every private method are not promised.
- No general-purpose JS sandbox, perfectly incremental SSR streaming, exactly-once offline delivery, or async-context ownership isolation is claimed.
