# `primitives/lsmr` (`v0.1.0`)

Package lsmr implements Fong & Saunders' (2011, SIAM J. Sci. Comput.)
Golub-Kahan bidiagonalization LSMR solver, which is mathematically equivalent
to MINRES on the normal equations (A^T A + lambda^2 I) x = A^T b without
squaring kappa(A), guaranteeing monotone decrease of ||A^T r_k - lambda^2 x_k||_2.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/lsmr` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/lsmr"
)

func main() {
	spec := lsmr.PresetLSMRSpec("", "standalone-showcase")
	report, err := lsmr.ScanLSMR(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type LSMRReport`** — LSMRReport summarizes a Fong-Saunders Golub-Kahan LSMR scan and monotone ||A^T r||_2 proof.
  - `func ScanLSMR(spec LSMRSpec) (*LSMRReport, error)` — ScanLSMR executes Fong & Saunders' Golub-Kahan LSMR solver and verifies monotone ||A^T r_k - lambda^2 x_k||_2 decrease.
- **`type LSMRSpec`** — LSMRSpec configures a Fong-Saunders Golub-Kahan LSMR tomography scan.
  - `func PresetLSMRSpec(preset, scannerName string) LSMRSpec` — PresetLSMRSpec returns one of three deterministic 10x6 Fong-Saunders LSMR tomography presets.
- **`type LSMRVariableItem`** — LSMRVariableItem summarizes one reconstructed variable x_j under Fong-Saunders LSMR.

## Isolated Verification

```sh
cd primitives/lsmr && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
