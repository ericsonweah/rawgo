# RawGo — Architecture & Module Boundaries

## 1. Architectural Overview

RawGo is organized into two strictly separated layers:

1. **15 Standalone Primitives (`primitives/<name>`)**:
   - Each primitive is an independent Go module (`rawgo.local/primitives/<name>`) with zero `require` or `replace` directives in its `go.mod`.
   - Each primitive uses only the Go 1.27 standard library. No primitive imports another RawGo primitive, a shared RawGo runtime, or `rawgo.local/mvc`.
   - Importing a primitive never starts background goroutines, opens files/sockets, or mutates global state.
2. **MVC Integration & Reference Applications (`mvc`, `examples/*`)**:
   - `rawgo.local/mvc` composes all 15 standalone primitives through their public APIs.
   - Cross-primitive coordination (such as wiring `primitives/mail.SMTPClient` and `primitives/realtime.Broker` as delivery channels into `primitives/notify.Dispatcher`, or binding `primitives/session.Session` UserIDs to `primitives/security.Principal` request contexts) lives exclusively in `mvc` or the consuming application.

```mermaid
flowchart TD
    subgraph ConsumerApps["Reference & Consumer Applications"]
        OpsBoard["examples/opsboard (MVC Reference App)"]
        StandaloneApp["examples/standalone-showcase (Direct Net/HTTP App)"]
    end

    subgraph MVCLayer["MVC Composition Layer"]
        MVC["rawgo.local/mvc + cmd/rawgo"]
    end

    subgraph Primitives["15 Self-Contained Standalone Primitives (0 Inter-Dependencies)"]
        P1["config"]
        P2["observe"]
        P3["validation"]
        P4["security"]
        P5["session"]
        P6["router"]
        P7["store"]
        P8["cache"]
        P9["view"]
        P10["queue"]
        P11["event"]
        P12["realtime"]
        P13["mail"]
        P14["notify"]
        P15["storage"]
    end

    OpsBoard --> MVC
    MVC --> P1 & P2 & P3 & P4 & P5 & P6 & P7 & P8 & P9 & P10 & P11 & P12 & P13 & P14 & P15
    StandaloneApp --> P1 & P3 & P4 & P6 & P7 & P8
```

---

## 2. Native Go Interoperability Contracts

- **HTTP Middleware & Handlers**: `primitives/router`, `primitives/security`, `primitives/session`, `primitives/observe`, `primitives/view`, and `primitives/realtime` all accept and return standard `http.Handler` and `func(http.Handler) http.Handler`.
- **Context & Cancellation**: Every blocking or I/O operation across `store`, `cache`, `queue`, `event`, `mail`, `notify`, and `storage` accepts `context.Context` as its first parameter and honors context cancellation and deadlines.
- **Consumer-Defined Focused Interfaces**: Where a primitive supports pluggable transports (such as `primitives/notify.Channel` or `primitives/session.Store`), the interface is defined inside the consuming primitive using standard Go types (`context.Context`, strings, structs) so no shared contracts module is required.

---

## 3. Local First-Party Module Resolution & Versioning Policy

- **Provisional Local Namespace**: Until a public domain/repository owner is authorized by the user, all modules use `rawgo.local/...` at version `v0.1.0`.
- **No Hidden Workspace Trick**: RawGo does not rely on a root `go.work` file. Every primitive's `go.mod` is completely standalone, and `mvc/go.mod` + `examples/*/go.mod` use explicit, documented `replace` directives pointing to `../primitives/<name>`.
- **Isolation Proof**: `scripts/verify_isolation.sh` copies each primitive into an isolated temporary folder outside the repository tree with a fresh empty `GOMODCACHE`, `GOWORK=off`, `GOPROXY=off`, and `CGO_ENABLED=0` to prove zero hidden dependencies.
