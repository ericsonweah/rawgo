# RawGo — Architecture & Module Boundaries

## 1. Architectural Overview (137 Go Modules + Zero-Dependency Frontend Suite)

RawGo is organized into strictly separated, zero-third-party-dependency layers:

1. **68 Standalone Primitives (`primitives/<name>`)**:
   - Each primitive is an independent Go module (`github.com/ericsonweah/rawgo/primitives/<name>`) with zero `require` or `replace` directives in its `go.mod`.
   - Each primitive uses only the Go 1.27 standard library (`go1.27.3`). No primitive imports another RawGo primitive, a shared RawGo runtime, or `github.com/ericsonweah/rawgo/mvc`.
   - Where a standalone primitive incorporates first-party RawGo code (such as `primitives/unified` incorporating `uhttp`, `utcp`, `uws`, and `uudp`, or `primitives/rawmongo` incorporating BSON 1.1 codecs), the receiving primitive owns and maintains that source independently with documented provenance (`PROVENANCE.md` / `ORIGIN_AND_PROVENANCE.md`).
   - Importing a primitive never starts background goroutines, opens files/sockets, or mutates global state.
2. **Unified Zero-Dependency Browser Frontend Suite (`frontend/`)**:
   - `@rawgo/frontend` (`v1.2.0`) and `@rawgo/reactive` (`v2.1.0`) provide a 16-package vanilla ES module browser runtime (`reactive`, `view`, `live`, `events`, `editor`, `highlighter`, `ws-client`, `pwa`, `push`, `helpers`, `components`, `sdspa`, `auth`, `ai`, `i18n`, `feature`) served bundler-free via native `<script type="importmap">` (`view.FrontendImportMap` + `view.FrontendImportMapCSPHash`).
   - Both `frontend/package.json` and `frontend/reactive/package.json` carry zero `dependencies`, `devDependencies`, `optionalDependencies`, `peerDependencies`, and `bundledDependencies`, with zero `node_modules`.
3. **MVC Composition & 68 Reference Applications (`mvc`, `examples/*` — 69 Go Modules)**:
   - `github.com/ericsonweah/rawgo/mvc` (`1` Go module, including `mvc/cmd/rawgo`) composes all **68** standalone primitives through their supported public APIs (`mvc.IntegratedPrimitives()`).
   - Cross-primitive coordination (such as wiring `primitives/mail.SMTPClient` and `primitives/realtime.Broker` into `primitives/notify.Dispatcher`, mounting `primitives/tcp.Server` onto `primitives/unified.Server`, bridging `primitives/auth` WebAuthn Passkeys & OAuth2 SSO into MVC sessions, fusing `primitives/search` BM25F and `primitives/vector` HNSW with `primitives/ai` in `app.HybridSearchRAG`, or orchestrating isomorphic queries across `store`, `sql`, and `rawmongo`) lives exclusively in `mvc` or the consuming application.
   - **68 Reference Applications (`examples/*`)** prove both consumption styles: full-stack MVC & multi-primitive reference applications (`examples/opsboard`, `examples/rawpress-forge`, `examples/isomorphic-studio`, `examples/standalone-showcase`) alongside standalone `net/http` / CLI / protocol showcases for individual primitives (including `examples/auth-showcase`, `examples/ai-showcase`, `examples/search-showcase`, `examples/i18n-showcase`, `examples/feature-showcase`, `examples/vector-showcase`, `examples/pdf-showcase`, `examples/image-showcase`, `examples/unified-showcase`, `examples/editor-showcase`, and `examples/resilience-showcase`).

```mermaid
flowchart TD
    subgraph ConsumerApps["68 Reference & Consumer Applications (examples/*)"]
        FlagshipApps["Flagship Apps: opsboard, rawpress-forge, isomorphic-studio"]
        StandaloneShowcases["65 Standalone Showcases: standalone-showcase, auth-showcase, ai-showcase, search-showcase, i18n-showcase, feature-showcase, vector-showcase, pdf-showcase, image-showcase, ..."]
    end

    subgraph MVCLayer["MVC Composition & Developer Tooling (1 Go Module)"]
        MVC["github.com/ericsonweah/rawgo/mvc + cmd/rawgo"]
    end

    subgraph FrontendSuite["Zero-Dependency Browser ESM Suite (frontend/)"]
        RawGoFrontend["@rawgo/frontend v1.2.0 (16 Subsystems, 24 Entrypoints, 29 #imports)"]
        RawGoReactive["@rawgo/reactive v2.1.0 (37 Entrypoints, SSR & Hydration)"]
    end

    subgraph Primitives["68 Self-Contained Standalone Primitives (0 Inter-Dependencies)"]
        Net["Networking & Protocols (8): http, tcp, udp, ws, unified, router, rpc, proxy"]
        Sec["Security & Identity (6): security, hash, jwt, auth (v0.3.0 Passkeys/SSO), access, session"]
        Data["Data, Search, Vector & Persistence (9): store, sql, rawmongo, bson, journal, cache, redis, search, vector"]
        Web["Views, UI, Media & Editing (12): view, html, css, assets, js, sdspa, live, highlight, editor, i18n, pdf, image"]
        Async["Async, AI, Feature Flags, Ops & Control (11): ai, feature, queue, scheduler, event, realtime, concurrency, resilience, reconcile, pm, cicd"]
        Comm["Messaging & Edge (6): mail, notify, push, pwa, phone, payment"]
        Core["Foundation, Observability & Test (16): dotenv, config, console, colors, support, helpers, mime, storage, faker, observe, logger, monitor, microservice, discovery, validation, test"]
    end

    FlagshipApps --> MVC
    FlagshipApps --> RawGoFrontend
    StandaloneShowcases --> Net & Sec & Data & Web & Async & Comm & Core
    MVC --> Net & Sec & Data & Web & Async & Comm & Core
    MVC --> RawGoFrontend
    RawGoFrontend --> RawGoReactive
```

---

## 2. Native Go & Browser Interoperability Contracts

- **HTTP, Transport & Multiprotocol Boundaries**: `primitives/router`, `primitives/http`, `primitives/security`, `primitives/session`, `primitives/auth`, `primitives/ai`, `primitives/search`, `primitives/i18n`, `primitives/feature`, `primitives/vector`, `primitives/pdf`, `primitives/image`, `primitives/assets`, `primitives/css`, `primitives/editor`, `primitives/proxy`, `primitives/observe`, `primitives/view`, and `primitives/realtime` accept and return standard `http.Handler` and `func(http.Handler) http.Handler`, while `primitives/tcp`, `primitives/udp`, `primitives/ws`, `primitives/rpc`, and `primitives/unified` operate over standard `net.Listener`, `net.PacketConn`, and `net.Conn`.
- **Context & Cancellation**: Blocking, networked, and concurrent operations across `ai`, `search`, `vector`, `auth`, `store`, `sql`, `rawmongo`, `cache`, `redis`, `queue`, `scheduler`, `event`, `concurrency`, `resilience`, `reconcile`, `mail`, `notify`, `push`, `pm`, `unified`, and `storage` accept `context.Context` as their first parameter and honor deadlines and cancellation.
- **Consumer-Defined Focused Interfaces**: Pluggable contracts (such as `primitives/ai.Provider`, `primitives/auth.PasskeyStore`, `primitives/notify.Channel`, `primitives/session.Store`, `primitives/reconcile.EffectLedger`, or `primitives/editor.DocumentStore`) are defined inside the consuming primitive using standard Go types (`context.Context`, `io.Reader`, `io.Writer`, `io/fs.FS`, `log/slog`) so no shared contracts module is ever required.
- **Coherent Server-First Isomorphic Web Contract**: Server-rendered HTML and standard `<form>` submissions provide the functional baseline, progressively enhanced by native browser ES modules (`@rawgo/frontend` `v1.2.0` + `@rawgo/reactive` `v2.1.0`), WebAuthn Passkeys (`@rawgo/frontend/auth`), SSE AI streaming (`@rawgo/frontend/ai`), isomorphic ICU/CLDR & `Temporal` localization (`@rawgo/frontend/i18n`), Web Crypto SHA-256 feature flag bucketing (`@rawgo/frontend/feature`), SHA-256 verified Universal View state bundles, portable validation schemas, and HMAC-SHA256 signed `UniversalEventEnvelope` v3 streams.

---

## 3. Local First-Party Module Resolution, Release Rehearsal & Versioning Policy

- **Provisional Local Namespace & Rehearsal Tooling**: Until a public domain/repository owner is authorized by the user, all **137 Go modules** use `rawgo.local/...` at their recorded candidate versions (`v0.1.0` through `v1.0.0`, inventoried in `mvc.IntegratedPrimitives()`). `rawgo release-prepare --target-namespace <prefix> --out <dir> --verify` rehearses clean distributable staging, namespace rewriting, offline isolated compilation, and `RELEASE_MANIFEST.json` SHA-256 generation without mutating the live repository.
- **No Hidden Workspace Trick**: RawGo does not use a root `go.work` file. Every primitive's `go.mod` contains zero `require` and zero `replace` lines, while `mvc/go.mod` and `examples/*/go.mod` use explicit, documented `replace` directives pointing to local first-party directories (`../primitives/<name>`, `../../primitives/<name>`, `../../mvc`).
- **Automated Isolation & Dependency Proofs**:
  - `scripts/verify_isolation.sh` copies all **68** standalone Go primitives and `frontend/` into isolated temporary directories outside the repository tree with a fresh empty `GOMODCACHE`, `GOWORK=off`, `GOPROXY=off`, `GOSUMDB=off`, `CGO_ENABLED=0`, and zero `node_modules`.
  - `scripts/verify_all.sh` runs `go vet`, `go test -race`, `@rawgo/frontend` + `@rawgo/reactive` zero-dependency, export, Passkey, AI stream, i18n, and feature checks, `rawgo verify-deps`, `rawgo audit`, and `rawgo release-prepare --self-test` across all **137 Go modules** and both frontend packages.
