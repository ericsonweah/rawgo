# `primitives/kosarajuscc` (`v0.1.0`)

Package kosarajuscc implements the Kosaraju-Sharir two-pass transpose-DFS
algorithm for Strongly Connected Components (SCC) extraction, circular-wait
deadlock detection, and topological condensation DAG certification across
supervised bare-metal service dependency digraphs.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kosarajuscc` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kosarajuscc"
)

func main() {
	spec := kosarajuscc.PresetKosarajuSCCSpec("", "standalone-showcase")
	report, err := kosarajuscc.CertifyKosarajuSCC(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KosarajuDependencyArc`** — KosarajuDependencyArc represents a directed precedence/dependency arc U -> V.
- **`type KosarajuSCCReport`** — KosarajuSCCReport contains the machine-checkable Kosaraju-Sharir SCC & condensation DAG certificate.
  - `func CertifyKosarajuSCC(spec KosarajuSCCSpec) (*KosarajuSCCReport, error)` — CertifyKosarajuSCC executes two-pass Kosaraju-Sharir transpose-DFS SCC extraction and certifies mutual reachability and condensation DAG topological ordering.
- **`type KosarajuSCCSpec`** — KosarajuSCCSpec defines a directed host supervision dependency graph.
  - `func PresetKosarajuSCCSpec(preset, graphName string) KosarajuSCCSpec` — PresetKosarajuSCCSpec returns deterministic 8-unit host boot/supervision dependency digraphs.
- **`type KosarajuUnitItem`** — KosarajuUnitItem captures one unit's finish order, transpose-pass SCC ID, and condensation stage.

## Isolated Verification

```sh
cd primitives/kosarajuscc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
