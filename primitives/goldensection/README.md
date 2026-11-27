# `primitives/goldensection` (`v0.1.0`)

Package goldensection implements exact phi-Golden-Section interior-reuse search
cross-checked against Kiefer's minimax N-probe Fibonacci lattice search for
derivative-free unimodal and nonsmooth quasi-convex cloud tariff minimization.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/goldensection` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/goldensection"
)

func main() {
	spec := goldensection.PresetGoldenSectionSpec("", "standalone-showcase")
	report, err := goldensection.SolveGoldenSectionTariff(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GoldenChannelResult`** — GoldenChannelResult captures one channel's golden-section & Kiefer-Fibonacci minimizers.
- **`type GoldenChannelSpec`** — GoldenChannelSpec defines one unimodal (possibly nonsmooth kinked) tariff channel on [BracketA, BracketB].
- **`type GoldenSectionReport`** — GoldenSectionReport contains the machine-checkable phi-Golden-Section & Kiefer-Fibonacci certificate.
  - `func SolveGoldenSectionTariff(spec GoldenSectionSpec) (*GoldenSectionReport, error)` — SolveGoldenSectionTariff executes phi-Golden-Section reuse minimization alongside Kiefer's Fibonacci lattice search and certifies minimax bracket contraction.
- **`type GoldenSectionSpec`** — GoldenSectionSpec defines a multi-channel golden-section & Kiefer-Fibonacci optimization run.
  - `func PresetGoldenSectionSpec(preset, solverName string) GoldenSectionSpec` — PresetGoldenSectionSpec returns deterministic unimodal and nonsmooth-kink cloud tariff portfolios.

## Isolated Verification

```sh
cd primitives/goldensection && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
