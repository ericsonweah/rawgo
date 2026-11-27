# `primitives/sheaf` (`v0.1.0`)

Package sheaf implements Cellular Sheaf Cohomology over network peering graphs
with exact 0-coboundary operator delta^0, symmetric Sheaf Laplacian L_F = (delta^0)^T delta^0,
cyclic Jacobi eigenvalue decomposition, and Cech H^1 cohomological obstruction detection.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/sheaf` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sheaf"
)

func main() {
	report, err := sheaf.VerifyNetworkSheafCohomology(sheaf.SheafTopologySpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SheafCohomologyReport`** — SheafCohomologyReport summarizes Sheaf Laplacian spectrum, H^0 global sections, and H^1 obstructions.
  - `func VerifyNetworkSheafCohomology(spec SheafTopologySpec) (*SheafCohomologyReport, error)` — VerifyNetworkSheafCohomology builds the cellular sheaf coboundary delta^0 and Sheaf Laplacian L_F over a 4-node regional peering topology and checks H^0 / H^1 global section consistency.
- **`type SheafEdgeStalkItem`** — SheafEdgeStalkItem reports the local restriction discrepancy (delta^0 x)_e on one peering link.
- **`type SheafTopologySpec`** — SheafTopologySpec configures Cellular Sheaf Cohomology & H^1 global consistency analysis.

## Isolated Verification

```sh
cd primitives/sheaf && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
