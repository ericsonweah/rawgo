# `primitives/subgradient` (`v0.1.0`)

Package `subgradient` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/subgradient`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/subgradient` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/subgradient"
)

func main() {
	spec := subgradient.PresetSubgradientSpec("", "standalone-showcase")
	report, err := subgradient.OptimizeSubgradientPolyak(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DecisionChannelSpec`** — DecisionChannelSpec defines one bounded cloud commitment channel l_j <= x_j <= u_j with linear base cost c_j.
- **`type PiecewiseSurchargePiece`** — PiecewiseSurchargePiece defines one affine piece a_k^T x + OffsetUSD inside max_k (a_k^T x + OffsetUSD).
- **`type SubgradientChannelItem`** — SubgradientChannelItem reports best-incumbent primal allocation and convex-hull subgradient stationarity for one channel.
- **`type SubgradientReport`** — SubgradientReport captures Polyak subgradient primal-dual kink certificates.
  - `func OptimizeSubgradientPolyak(spec SubgradientSpec) (*SubgradientReport, error)` — OptimizeSubgradientPolyak solves min_{l <= x <= u} c^T x + max_k (a_k^T x + d_k) via primal-dual Polyak subgradient steps.
- **`type SubgradientSpec`** — SubgradientSpec configures Polyak Step-Size Subgradient & Simplex-Dual Nonsmooth Piecewise Spend Optimization.
  - `func PresetSubgradientSpec(preset, optimizerName string) SubgradientSpec` — PresetSubgradientSpec returns deterministic nonsmooth max-of-affine cloud spend presets.

## Isolated Verification

```sh
cd primitives/subgradient && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
