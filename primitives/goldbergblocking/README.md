# `primitives/goldbergblocking` (`v0.1.0`)

Package goldbergblocking implements A. V. Goldberg & S. Rao's
(J. ACM 45(5):783-797, 1998, "Beyond the Flow Decomposition Barrier")
Binary-Length (l(e) in {0, 1} vs Delta Threshold, Contracted 0-Length SCC DAG
Blocking-Flow & Minimum-Cut Certifier) (574th standalone RawGo primitive).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/goldbergblocking` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/goldbergblocking"
)

func main() {
	spec := goldbergblocking.PresetGoldbergBlockingSpec("", "standalone-showcase")
	report, err := goldbergblocking.CertifyTopology(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrossingCutArc`** — CrossingCutArc describes a saturated forward arc crossing the certified minimum (S, T) cut.
- **`type DirectedArc`** — DirectedArc specifies a directed capacitated link in Gbps.
- **`type GoldbergBlockingReport`** — GoldbergBlockingReport summarizes a Goldberg-Rao (574th) binary-length blocking-flow & min-cut proof.
  - `func CertifyGoldbergBlocking(spec GoldbergBlockingSpec) (*GoldbergBlockingReport, error)` — CertifyGoldbergBlocking executes Goldberg & Rao's (574th) binary-length blocking-flow & min-cut certifier.
  - `func CertifyTopology(spec GoldbergBlockingSpec) (*GoldbergBlockingReport, error)` — CertifyTopology is a convenience alias for CertifyGoldbergBlocking.
- **`type GoldbergBlockingSpec`** — GoldbergBlockingSpec configures a Goldberg-Rao (574th) binary-length blocking-flow certification.
  - `func PresetGoldbergBlockingSpec(preset, topologyName string) GoldbergBlockingSpec` — PresetGoldbergBlockingSpec returns canonical deterministic topologies for Wave 88 (574th).

## Isolated Verification

```sh
cd primitives/goldbergblocking && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
