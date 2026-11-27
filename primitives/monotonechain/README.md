# `primitives/monotonechain` (`v0.1.0`)

Package monotonechain implements A. M. Andrew's (1979) polar-angle-free
O(n log n) lexicographic Lower/Upper Monotone Chain convex envelope algorithm
paired with directional Minkowski support-function certification across
multi-POP peering latency-jitter telemetry clouds.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/monotonechain` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/monotonechain"
)

func main() {
	spec := monotonechain.PresetMonotoneChainSpec("", "standalone-showcase")
	report, err := monotonechain.CertifyMonotoneChainEnvelope(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MonotoneChainReport`** — MonotoneChainReport contains the machine-checkable Andrew Monotone Chain envelope certificate.
  - `func CertifyMonotoneChainEnvelope(spec MonotoneChainSpec) (*MonotoneChainReport, error)` — CertifyMonotoneChainEnvelope executes Andrew's O(n log n) polar-angle-free lower/upper monotone chain construction and Minkowski support certification.
- **`type MonotoneChainSpec`** — MonotoneChainSpec defines a multi-POP peering cloud and SLA support bounds.
  - `func PresetMonotoneChainSpec(preset, cloudName string) MonotoneChainSpec` — PresetMonotoneChainSpec returns deterministic 14-sample peering clouds with distinct lower/upper chains.
- **`type MonotoneChainVertexItem`** — MonotoneChainVertexItem captures one extreme vertex along the Lower or Upper chain.
- **`type MonotoneSamplePoint`** — MonotoneSamplePoint represents one peering telemetry observation (LatencyMS, JitterMS).

## Isolated Verification

```sh
cd primitives/monotonechain && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
