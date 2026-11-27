# `primitives/eulerian` (`v0.1.0`)

Package eulerian implements Hierholzer's O(E) cycle-splicing Eulerian circuit
and trail certifier for zero-revisit supervision ring sweeps across directed
and undirected fleet multigraphs.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/eulerian` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/eulerian"
)

func main() {
	spec := eulerian.PresetEulerianSpec("", "standalone-showcase")
	report, err := eulerian.CertifyEulerian(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type EulerianReport`** — EulerianReport summarizes a Hierholzer O(E) ring-sweep certification proof.
  - `func CertifyEulerian(spec EulerianSpec) (*EulerianReport, error)` — CertifyEulerian executes Hierholzer's O(E) cycle-splicing algorithm and verifies exact edge bijection.
- **`type EulerianSpec`** — EulerianSpec configures a Hierholzer O(E) Eulerian circuit/trail ring-sweep certification.
  - `func PresetEulerianSpec(preset, ringName string) EulerianSpec` — PresetEulerianSpec returns one of three deterministic supervision ring-sweep topologies.
- **`type NodeDegreeAudit`** — NodeDegreeAudit summarizes degree balance at one supervision vertex.
- **`type RingLink`** — RingLink defines one directed or undirected supervision link in the fleet multigraph.
- **`type SweepStep`** — SweepStep records one link traversal in Hierholzer's spliced O(E) Eulerian walk.

## Isolated Verification

```sh
cd primitives/eulerian && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
