# Sovereign Flagship #147 — `sovereign-gomory-cuts`

**Sovereign Ralph E. Gomory Strengthened Mixed-Integer (`GMI`) Cutting-Plane & Dual-Simplex Polyhedral MILP Studio** uniting **7 standalone zero-dependency RawGo primitives** with **RawGo Live Magnetosphere v1.1 (`v0.11.0`)**:

1. `github.com/ericsonweah/rawgo/primitives/gomory` — Strengthened Gomory Mixed-Integer (`GMI`) & fractional cutting planes translated back to original structural variables ($\pi^\top x \ge \pi_0$), warm-started Dual-Simplex re-optimization, and Branch-and-Cut solving Chvátal-Gomory pure ILP (`LP = 18.65 -> IP* = 16.0` with `0` branch splits) and fixed-charge facility lot-sizing MILP.
2. `github.com/ericsonweah/rawgo/primitives/solver` — Companion `SolveGomoryBranchAndCut` parity check against `gomory.Solve`.
3. `github.com/ericsonweah/rawgo/primitives/dlx` — Donald E. Knuth Toroidal 4-Way Dancing Links Algorithm X exact cover.
4. `github.com/ericsonweah/rawgo/primitives/smt` — DPLL(T) `QF_IDL` Bellman-Ford integer difference logic disjunctive job-shop scheduling.
5. `github.com/ericsonweah/rawgo/primitives/live` (`v0.11.0` Magnetosphere v1.1) — 2D Marching-Squares `RenderContourSVG`, WAI-ARIA `role="treegrid"` `TreeGridInspector`, Declarative Invoker `<dialog>` `RenderCommandDialogHTML`, Exobase v1.0 & Thermosphere v0.9.
6. `github.com/ericsonweah/rawgo/primitives/router` — Radix HTTP router (`/`, `/api/gomory-cuts`, `/healthz` on `127.0.0.1:8158`).
7. `github.com/ericsonweah/rawgo/primitives/view` — Subresource Integrity & CSP `script-src` import-map SHA-256 hashing.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run . > /dev/null
```
