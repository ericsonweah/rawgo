# `primitives/preflowpush` (`v0.1.0`)

Package preflowpush implements Ahuja & Orlin's Deterministic Excess-Scaling
Push-Relabel Max-Flow / Min-Cut Certifier (546th standalone RawGo primitive,
zero external/sibling dependencies), grounded in R. K. Ahuja & J. B. Orlin
(Operations Research 37(5):748-756, 1989 — "A Fast and Simple Algorithm for
the Maximum Flow Problem").

Across geometric excess-scaling phases Delta = 2^k .. 1, the algorithm
selects among active vertices {v != s,t : e(v) > Delta/2} one with MINIMUM
distance label d(u). Because d(w) = d(u) - 1 implies w is not large-excess
(e(w) <= Delta/2), capping non-saturating pushes by Delta - e(w) preserves
e(v) <= Delta at every interior vertex and guarantees every non-saturating
push carries >= Delta/2 units of flow, running in O(nm + n^2 log U) time.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/preflowpush` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/preflowpush"
)

func main() {
	spec := preflowpush.PresetPreflowPushSpec("", "standalone-showcase")
	report, err := preflowpush.CertifyPreflowPush(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrossingArc`** — CrossingArc describes a saturated crossing arc in the certified min-cut.
- **`type DirectedArc`** — DirectedArc defines a directed capacitated link in Gbps.
- **`type PreflowPushReport`** — PreflowPushReport is the immutable SHA-256 certificate returned by CertifyPreflowPush.
  - `func CertifyPreflowPush(spec PreflowPushSpec) (*PreflowPushReport, error)` — CertifyPreflowPush executes Ahuja-Orlin excess-scaling push-relabel and cross-checks Edmonds-Karp.
- **`type PreflowPushSpec`** — PreflowPushSpec configures an Ahuja-Orlin (1989) excess-scaling certification run.
  - `func PresetPreflowPushSpec(preset, topologyName string) PreflowPushSpec` — PresetPreflowPushSpec returns deterministic Spine-Leaf / Core-Edge network topologies.

## Isolated Verification

```sh
cd primitives/preflowpush && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
