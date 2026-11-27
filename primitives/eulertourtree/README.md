# `primitives/eulertourtree` (`v0.1.0`)

Package eulertourtree implements Henzinger-King (JACM 1999) Dynamic Euler-Tour
Subtree-Aggregate Forests over implicit Splay sequence BSTs (481st RawGo primitive).

Zero external or sibling RawGo dependencies (100% Go standard library).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/eulertourtree` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/eulertourtree"
)

func main() {
	spec := eulertourtree.PresetEulerTourSpec("", "standalone-showcase")
	report, err := eulertourtree.CertifyEulerTourTree(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type EulerTourComponentAudit`** — EulerTourComponentAudit records one dynamic O(log V) component/subtree aggregate query.
- **`type EulerTourOp`** — EulerTourOp defines one dynamic Link, Cut, UpdateLoad, or QueryComponent operation.
- **`type EulerTourReport`** — EulerTourReport summarizes a Henzinger-King Dynamic Euler-Tour Forest proof.
  - `func CertifyEulerTourTree(spec EulerTourSpec) (*EulerTourReport, error)` — CertifyEulerTourTree executes dynamic Euler-Tour forest operations and verifies Henzinger-King invariants.
- **`type EulerTourSpec`** — EulerTourSpec configures a Henzinger-King Dynamic Euler-Tour Forest certification run.
  - `func PresetEulerTourSpec(preset, forestName string) EulerTourSpec` — PresetEulerTourSpec returns deterministic Henzinger-King Dynamic Euler-Tour presets.

## Isolated Verification

```sh
cd primitives/eulertourtree && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
