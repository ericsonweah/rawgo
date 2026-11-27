# `primitives/gcr` (`v0.1.0`)

Package gcr implements Eisenstat, Elman & Schultz's (1983, SINUM 20(2):345-361)
Generalized Conjugate Residual GCR(m) Krylov solver for non-Hermitian linear
conservation operators A x = b via explicit A^T A-orthogonal direction bases.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gcr` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gcr"
)

func main() {
	spec := gcr.PresetGCRSpec("", "standalone-showcase")
	report, err := gcr.ScanGCR(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GCRReport`** — GCRReport summarizes an Eisenstat-Elman-Schultz GCR(m) minimum-residual scan.
  - `func ScanGCR(spec GCRSpec) (*GCRReport, error)` — ScanGCR executes Eisenstat-Elman-Schultz GCR(m) with two-pass MGS A^T A-orthogonalization.
- **`type GCRSpec`** — GCRSpec configures an Eisenstat-Elman-Schultz GCR(m) non-Hermitian conservation scan.
  - `func PresetGCRSpec(preset, scannerName string) GCRSpec` — PresetGCRSpec returns one of three deterministic 6x6 non-Hermitian conservation operators.
- **`type GCRVariableItem`** — GCRVariableItem summarizes one solved state x_i and row skew diagnostic.

## Isolated Verification

```sh
cd primitives/gcr && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
