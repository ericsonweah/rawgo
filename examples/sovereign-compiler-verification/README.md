# Formal Verification, E-Graph Superoptimizer, Session-Typed Choreography & WASI Sandbox Studio (`examples/sovereign-compiler-verification`)

`sovereign-compiler-verification` is Flagship Application #22 in the RawGo ecosystem, uniting **9 standalone RawGo primitives** (`primitives/solver`, `primitives/absinterp`, `primitives/egraph`, `primitives/sessiontype`, `primitives/vass`, `primitives/wasm`, `primitives/wasi`, `primitives/router`, and `primitives/view`) into a zero-third-party-dependency formal verification, superoptimizing compiler, multiparty protocol verifier, and capability-sandboxed WebAssembly execution studio.

## Capabilities Demonstrated

1. **MILP Register-Spill Minimization & AC-3 CSP Register Graph Coloring (`primitives/solver`)**:
   - Solves integer linear programs for register spill minimization and assigns non-interfering physical registers (`r1`, `r2`, `r3`) via Arc-Consistency (`AC-3`) Constraint Satisfaction Problem solving.
2. **Cousot-Cousot Abstract Interpretation & Difference-Bound Matrix Zone Closure (`primitives/absinterp`)**:
   - Proves division-by-zero freedom over interval/sign abstract domains and verifies relational timing/offset bounds using Floyd-Warshall Difference-Bound Matrix (`DBM`) closure.
3. **Congruence-Closure E-Graph Equality Saturation Superoptimizer (`primitives/egraph`)**:
   - Rewrites `(x * 2) + 0` into `x << 1` via equality saturation and extracts the minimum-latency AST node sequence.
4. **Multiparty Session-Type Projection & Syntactic Duality (`primitives/sessiontype`)**:
   - Projects a global compiler-to-verifier choreography onto local endpoint session types and proves deadlock-free syntactic duality.
5. **Karp-Miller VASS $\omega$-Coverability Tree & Farkas Place Invariants (`primitives/vass`)**:
   - Proves mutual exclusion, boundedness, and deadlock freedom for concurrent sandbox workers via Karp-Miller coverability and Fourier-Motzkin place invariants.
6. **WebAssembly Binary Codegen & Capability-Secured WASI Preview1 Sandbox (`primitives/wasm`, `primitives/wasi`)**:
   - Emits and executes a native `.wasm` kernel in `wasm.Runtime` and enforces capability-based path-traversal isolation (`ErrnoNotcapable` on `../etc/shadow`) inside `wasi.Sandbox`.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
