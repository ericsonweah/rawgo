# `primitives/hawkesproc` (`v0.1.0`)

Package `hawkesproc` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/hawkesproc`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/hawkesproc` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/hawkesproc"
)

func main() {
	spec := hawkesproc.PresetHawkesSpec("", "standalone-showcase")
	report, err := hawkesproc.AnalyzeHawkesCascade(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HawkesCascadeReport`** — HawkesCascadeReport captures the branching matrix spectral radius rho(Gamma), stationarity, and log-likelihood.
  - `func AnalyzeHawkesCascade(spec HawkesSpec) (*HawkesCascadeReport, error)` — AnalyzeHawkesCascade computes the branching matrix Gamma_ij = alpha_ij / beta_ij, its Perron-Frobenius spectral radius rho(Gamma) with Collatz-Wielandt bounds, exact stationary intensity (I - Gamma)^-1 mu, and exact Ogata recursive log-likelihood.
- **`type HawkesEvent`** — HawkesEvent represents an arrival at TimestampSec on dimension StreamIdx.
- **`type HawkesSpec`** — HawkesSpec configures a d-dimensional mutually exciting Hawkes point process.
  - `func PresetHawkesSpec(preset, meshName string) HawkesSpec` — PresetHawkesSpec returns deterministic 4-stream network/RPC/webhook/DB Hawkes cascades.
- **`type StreamCascadeSummary`** — StreamCascadeSummary reports baseline vs stationary/peak self-excited intensity per stream.

## Isolated Verification

```sh
cd primitives/hawkesproc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
