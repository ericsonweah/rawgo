# `primitives/symmlq` (`v0.1.0`)

Package symmlq implements the Paige-Saunders (1975) SYMMLQ Lanczos-LQ orthogonal
projection solver for symmetric indefinite linear systems A x = b, guaranteeing
monotonic Euclidean solution-error reduction ||x* - x_k^L||_2 without pivot breakdown.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/symmlq` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/symmlq"
)

func main() {
	spec := symmlq.PresetSYMMLQSpec("", "standalone-showcase")
	report, err := symmlq.ScanSYMMLQ(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SYMMLQReport`** — SYMMLQReport contains the machine-checkable Paige-Saunders SYMMLQ convergence certificate.
  - `func ScanSYMMLQ(spec SYMMLQSpec) (*SYMMLQReport, error)` — ScanSYMMLQ executes Paige-Saunders SYMMLQ Lanczos-LQ factorization on A x = b and certifies monotonic Euclidean error contraction ||x* - x_k^L||_2.
- **`type SYMMLQSpec`** — SYMMLQSpec defines a symmetric (possibly indefinite) conservation system A x = b.
  - `func PresetSYMMLQSpec(preset, scannerName string) SYMMLQSpec` — PresetSYMMLQSpec returns deterministic symmetric indefinite conservation systems.
- **`type SYMMLQVariableItem`** — SYMMLQVariableItem captures one solved conservation coordinate, residual, and eigenvalue.

## Isolated Verification

```sh
cd primitives/symmlq && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
