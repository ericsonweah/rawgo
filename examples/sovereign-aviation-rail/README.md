# Sovereign Global Aviation & High-Speed Rail Operations Control Center (`examples/sovereign-aviation-rail`)

**Flagship Application #30** in the RawGo ecosystem: a zero-third-party-dependency Global Aviation & High-Speed Rail Operations Control Center (OCC) uniting Branch-and-Bound MILP Crew Pairing, Kuhn-Munkres Hungarian Tail/Trainset Assignment, Durable Irregular Operations (IROPS) Workflow Orchestration, Event-Sourced Sector Aggregates with Time-Travel Inspection, CRDT Multi-Hub Passenger Telemetry, and Skyline v3 LiveStream Dispatch Boards.

## Composed RawGo Standalone Primitives

1. **`primitives/solver`**: Branch-and-Bound Mixed-Integer Linear Programming (`SolveMILP`) solving the 0-1 integer Set-Covering Crew Pairing optimization across multi-leg aviation and high-speed rail sectors.
2. **`primitives/opt`**: $O(N^2 M)$ Kuhn-Munkres (`SolveHungarianAssignment`) minimum-cost bipartite matching assigning widebody aircraft tails (`A350`, `B787`) and high-speed trainsets (`N700S`, `TGV-M`) to scheduled rotations.
3. **`primitives/workflow`**: Durable execution engine (`workflow.NewEngine`) orchestrating multi-step Irregular Operations (IROPS) relief-aircraft allocation and intermodal rail passenger protection.
4. **`primitives/eventsource`**: Event-sourced sector aggregate (`sector:RG-101-LHR-JFK`) with optimistic concurrency, rolling snapshots (`SaveSnapshot`), schema upcasting (`RegisterUpcaster`), and deterministic time-travel replay (`ReplayAtVersion`).
5. **`primitives/crdt`**: State-based convergent Positive-Negative Counter (`crdt.NewPNCounter`) merging concurrent passenger boarding and transfer counts across London (`LHR-T5`), Tokyo (`HND-T3`), and New York (`JFK-T4`).
6. **`primitives/live` + `primitives/router` + `primitives/view`**: Skyline v3 `LiveStream[DispatchBoardItem]` O(1) collection diffing, OCC HTML dashboard (`/.`), and JSON telemetry API (`/api/v1/occ/report`, `/healthz`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
