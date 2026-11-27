# `primitives/haoorlin` (`v0.1.0`)

Package haoorlin implements Jianxiu Hao & James B. Orlin's (Journal of Algorithms, 1994)
Directed Global Minimum-Cut algorithm via rooted forward/reverse Push-Relabel with gap
height relabeling, cross-checked against an all-ordered-pairs Edmonds-Karp directed max-flow
oracle for asymmetric multi-region service-mesh partition certification (497th Standalone Primitive).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/haoorlin` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/haoorlin"
)

func main() {
	spec := haoorlin.PresetHaoOrlinSpec("", "standalone-showcase")
	report, err := haoorlin.CertifyHaoOrlin(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DirectedArc`** — DirectedArc represents a directed capacity-bearing link u -> v with latency LatencyMS.
- **`type HaoOrlinPhaseAudit`** — HaoOrlinPhaseAudit summarizes one rooted Push-Relabel s->t phase.
- **`type HaoOrlinReport`** — HaoOrlinReport holds the complete Hao-Orlin directed global min-cut certificate.
  - `func CertifyHaoOrlin(spec HaoOrlinSpec) (*HaoOrlinReport, error)` — CertifyHaoOrlin computes the exact directed global minimum cut and verifies all Hao-Orlin invariants.
- **`type HaoOrlinSpec`** — HaoOrlinSpec configures a directed global minimum-cut certification run.
  - `func PresetHaoOrlinSpec(preset, topologyName string) HaoOrlinSpec` — PresetHaoOrlinSpec returns deterministic asymmetric directed topologies for Hao-Orlin certification.

## Isolated Verification

```sh
cd primitives/haoorlin && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
