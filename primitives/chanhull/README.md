# `primitives/chanhull` (`v0.1.0`)

Package chanhull implements Timothy M. Chan's (1996) optimal O(n log h)
output-sensitive shattered-subhull convex envelope algorithm, combining
double-exponential squaring guesses m_t = min(n, 2^(2^t)), mini-hull
partitioning, and cyclic binary-searched tangent queries across peering clouds.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/chanhull` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/chanhull"
)

func main() {
	spec := chanhull.PresetChanHullSpec("", "standalone-showcase")
	report, err := chanhull.CertifyChanHull(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ChanExtremeVertexItem`** — ChanExtremeVertexItem captures one extreme vertex discovered during the converged squaring trial.
- **`type ChanHullReport`** — ChanHullReport contains the machine-checkable Timothy Chan O(n log h) envelope certificate.
  - `func CertifyChanHull(spec ChanHullSpec) (*ChanHullReport, error)` — CertifyChanHull executes Timothy Chan's O(n log h) shattered-subhull algorithm with double-exponential squaring guesses m_t = min(n, 2^(2^t)).
- **`type ChanHullSpec`** — ChanHullSpec defines a multi-POP peering stream and SLA outer caps.
  - `func PresetChanHullSpec(preset, cloudName string) ChanHullSpec` — PresetChanHullSpec returns deterministic 20-sample peering clouds with h = 5 > m_1 = 4, guaranteeing Trial 1 (m=4, K=5) halts early and Trial 2 (m=16, K=2) closes at h = 5.
- **`type ChanSamplePoint`** — ChanSamplePoint represents one peering telemetry observation (LatencyMS, JitterMS).

## Isolated Verification

```sh
cd primitives/chanhull && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
