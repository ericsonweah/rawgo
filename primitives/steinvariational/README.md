# `primitives/steinvariational` (`v0.1.0`)

Package steinvariational implements Liu & Wang's (2016) Stein Variational Gradient
Descent (SVGD) in Reproducing Kernel Hilbert Space (RKHS) with Kernelized Stein
Discrepancy (KSD) certificates for multi-modal FinOps cloud risk posteriors.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/steinvariational` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/steinvariational"
)

func main() {
	spec := steinvariational.PresetSteinVariationalSpec("", "standalone-showcase")
	report, err := steinvariational.RunSteinVariationalPosterior(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ModeCaptureItem`** — ModeCaptureItem summarizes empirical SVGD particle mass captured around each posterior mode.
- **`type PosteriorMode2D`** — PosteriorMode2D defines one Gaussian mixture component of the target FinOps risk posterior over x = (spot_price_multiplier, burst_demand_multiplier).
- **`type SteinVariationalReport`** — SteinVariationalReport contains KSD convergence, multi-modal mass capture, and P90 FinOps risk bounds.
  - `func RunSteinVariationalPosterior(spec SteinVariationalSpec) (*SteinVariationalReport, error)` — RunSteinVariationalPosterior transports deterministic RKHS particles to approximate the multi-modal posterior.
- **`type SteinVariationalSpec`** — SteinVariationalSpec configures a deterministic SVGD particle transport run.
  - `func PresetSteinVariationalSpec(preset, posteriorName string) SteinVariationalSpec` — PresetSteinVariationalSpec returns one of three canonical multi-modal FinOps risk posteriors.

## Isolated Verification

```sh
cd primitives/steinvariational && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
