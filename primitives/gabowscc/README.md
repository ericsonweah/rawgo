# `primitives/gabowscc` (`v0.1.0`)

Package gabowscc implements Harold N. Gabow's (2000) path-based two-stack
O(V + E) Strongly Connected Components (SCC) algorithm using a path stack S
and a root-boundary stack B without numeric lowlink arrays or transpose graphs.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gabowscc` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gabowscc"
)

func main() {
	spec := gabowscc.PresetGabowSCCSpec("", "standalone-showcase")
	report, err := gabowscc.CertifyGabowSCC(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GabowSCCReport`** — GabowSCCReport contains the machine-checkable Gabow two-stack path-based SCC certificate.
  - `func CertifyGabowSCC(spec GabowSCCSpec) (*GabowSCCReport, error)` — CertifyGabowSCC executes Gabow's single-pass two-stack path-based SCC extraction and certifies mutual reachability and topological condensation ordering.
- **`type GabowSCCSpec`** — GabowSCCSpec defines a directed bare-metal daemon supervision graph.
  - `func PresetGabowSCCSpec(preset, graphName string) GabowSCCSpec` — PresetGabowSCCSpec returns deterministic 8-unit bare-metal supervision digraphs.
- **`type GabowSupervisionArc`** — GabowSupervisionArc represents a directed daemon precedence/lease arc U -> V.
- **`type GabowUnitItem`** — GabowUnitItem captures one unit's preorder number, SCC assignment, and condensation stage.

## Isolated Verification

```sh
cd primitives/gabowscc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
