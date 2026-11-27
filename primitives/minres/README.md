# `primitives/minres` (`v0.1.0`)

Package `minres` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/minres`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/minres` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/minres"
)

func main() {
	spec := minres.PresetMINRESSpec("", "standalone-showcase")
	report, err := minres.ScanMINRESSaddle(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MINRESReport`** — MINRESReport captures Paige-Saunders MINRES residual monotonicity, symmetric indefinite spectrum, and KKT solve certificates.
  - `func ScanMINRESSaddle(spec MINRESSpec) (*MINRESReport, error)` — ScanMINRESSaddle solves symmetric indefinite A x = b via Paige-Saunders Lanczos + Givens QR MINRES.
- **`type MINRESSpec`** — MINRESSpec configures Paige-Saunders MINRES symmetric indefinite Lanczos + Givens QR saddle-point scanning.
  - `func PresetMINRESSpec(preset, scannerName string) MINRESSpec` — PresetMINRESSpec returns deterministic symmetric indefinite KKT saddle-point telemetry systems [[H, B^T], [B, -C]].
- **`type MINRESVariableItem`** — MINRESVariableItem reports the solved primal/dual saddle-point coordinate, Lanczos diagonal alpha_k, and variable role.

## Isolated Verification

```sh
cd primitives/minres && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
