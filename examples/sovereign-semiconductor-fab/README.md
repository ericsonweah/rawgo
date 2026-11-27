# Sovereign Autonomous 2nm EUV Semiconductor Fab, Queueing MVA & Provenance Platform (`examples/sovereign-semiconductor-fab`)

**Flagship Application #32** in the RawGo ecosystem: a zero-third-party-dependency Autonomous 2nm EUV Semiconductor Fab platform uniting Erlang-C, Open Jackson re-entrant wafer queueing networks, Closed MVA / Buzen convolution FOUP loops, Stratified Datalog $\mathbb{N}[X]$ Provenance Semiring wafer lot lineage, Bowyer-Watson Delaunay & Voronoi die thermal sensor tessellation, Ziegler-Nichols PID reticle stage control, and Gorilla TSDB telemetry.

## Composed RawGo Standalone Primitives

1. **`primitives/queueing`**: Overflow-free `ErlangB`/`ErlangC` (`EvaluateMMcQueue`), `SolveOpenJacksonNetwork` solving $(I - P^\top)\boldsymbol{\lambda} = \boldsymbol{\gamma}$ for re-entrant photolithography/etch/CMP wafer routing, and `SolveClosedMVA` + `BuzenNormalizingConstants` for bounded Front-Opening Unified Pod (FOUP) carriers.
2. **`primitives/provenance`**: Stratified Datalog Semi-Naive fixpoint engine (`EvaluateStratifiedWithProvenance`) computing $\mathbb{N}[X]$ `How`-provenance polynomials (`t_cal_etch02*t_cal_euv01*t_etch02*t_euv01`) and `EvaluateCounterfactualDeletion` for tool excursion root-cause invalidation.
3. **`primitives/delaunay`**: 2D Bowyer-Watson incremental Delaunay triangulation (`TriangulateBowyerWatson` with `EmptyCircleVerified = true`), dual `ExtractVoronoiDiagram` thermal dissipation regions, and Andrew's Monotone Chain `ConvexHull2D`.
4. **`primitives/control` + `primitives/tsdb`**: Ziegler-Nichols anti-windup PID controller (`ZieglerNicholsPID`) for nanometer EUV reticle stage positioning and Gorilla TSDB `rate(...)` wafer exposure monitoring.
5. **`primitives/router` + `primitives/view`**: Fab operator dashboard (`/`) and JSON telemetry API (`/api/v1/fab/report`, `/healthz`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
