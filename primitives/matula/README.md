# `primitives/matula` (`v0.1.0`)

Package matula implements D. W. Matula's (SODA, 1993) linear-time (2 + epsilon)
edge-connectivity & sparse forest contraction certifier (518th standalone RawGo primitive).

Zero external dependencies; zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/matula` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/matula"
)

func main() {
	spec := matula.PresetMatulaSpec("", "standalone-showcase")
	report, err := matula.CertifyMatula(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MatulaEdge`** — MatulaEdge defines an undirected capacitated link in Gbps.
- **`type MatulaPhaseAudit`** — MatulaPhaseAudit captures one sparse-forest bulk contraction phase.
- **`type MatulaReport`** — MatulaReport summarizes a certified Matula (1993) (2+epsilon) edge-connectivity run.
  - `func CertifyMatula(spec MatulaSpec) (*MatulaReport, error)` — CertifyMatula executes Matula's (1993) (2+epsilon) sparse-forest contraction algorithm and verifies the resulting cut sandwich against an exact global Edmonds-Karp oracle.
- **`type MatulaSpec`** — MatulaSpec configures a Matula (1993) (2+epsilon) edge-connectivity certification run.
  - `func PresetMatulaSpec(preset, topologyName string) MatulaSpec` — PresetMatulaSpec returns canonical resilient, margin-warn, and partition-risk fleet topologies.

## Isolated Verification

```sh
cd primitives/matula && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
