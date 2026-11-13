# Sovereign Smart-City Digital Twin, Actor Microgrid, Geo-Fencing & Process-Mined Emergency Dispatch (`examples/sovereign-smart-city`)

Flagship #26 uniting **8 standalone RawGo primitives** for autonomous urban intersection control, STM district microgrid balancing, geospatial R-Tree/Geofence emergency green-wave preemption, and process-mined 911 dispatch:

1. **`github.com/ericsonweah/rawgo/primitives/actor`**: Erlang/Akka-style hierarchical supervision (`NewSystem`, `Restarting`) and location-transparent Virtual Actor grains (`RegisterGrainKind`, `GrainPID`, `Ask`) managing urban intersection signal controllers.
2. **`github.com/ericsonweah/rawgo/primitives/stm`**: Composable Software Transactional Memory (`TVar`, `Atomically`, `OrElse`) coordinating atomic multi-substation district power transfers and automatic municipal battery fallback.
3. **`github.com/ericsonweah/rawgo/primitives/geo`**: WGS84 Vincenty geodesic distance (`VincentyMeters`), S2 Hilbert cell indexing (`PointToCellID`), 2D R-Tree ambulance proximity lookup (`RTree.SearchRadius`), and emergency green-wave geofencing (`GeofenceEngine.EvaluatePoint`).
4. **`github.com/ericsonweah/rawgo/primitives/processmine`**: Van der Aalst $\alpha$-algorithm emergency dispatch discovery (`DiscoverAlphaNet`), Token-Replay conformance checking (`CheckTokenReplayConformance`), and transition sojourn bottleneck analysis (`AnalyzeBottlenecks`).
5. **`github.com/ericsonweah/rawgo/primitives/sketch`**: HyperLogLog++ unique commuter vehicle cardinality (`NewHyperLogLog`), TDigest $p_{99}$ arterial transit latency (`NewTDigest`), and Count-Min Sketch heavy-hitter corridor detection (`NewCountMinSketch`).
6. **`github.com/ericsonweah/rawgo/primitives/tsdb`**: Gorilla XOR-compressed inductive-loop telemetry ingestion (`Ingest`) and PromQL `rate()` evaluation (`QueryInstant`).
7. **`github.com/ericsonweah/rawgo/primitives/router`** & **`github.com/ericsonweah/rawgo/primitives/view`**: Server-rendered Smart-City Operations Center (`GET /`), JSON audit (`GET /api/smartcity/audit`), and live emergency green-wave dispatch (`POST /api/smartcity/dispatch`).

## Verification

```sh
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
