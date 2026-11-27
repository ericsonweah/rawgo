# `primitives/sinkhornbary` (`v0.1.0`)

Package sinkhornbary implements Cuturi & Doucet (2014) and Benamou et al. (2015)
Iterative Bregman Projections (IBP) for Entropic Wasserstein Barycenters
argmin_mu sum_r lambda_r * W_{2,eps}^2(mu, nu_r), aggregating multi-region latency
histograms via displacement interpolation to eliminate bimodal Euclidean ghost artifacts.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/sinkhornbary` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sinkhornbary"
)

func main() {
	spec := sinkhornbary.PresetSinkhornBarySpec("", "standalone-showcase")
	report, err := sinkhornbary.ComputeWassersteinBarycenter(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BarycenterBinItem`** — BarycenterBinItem compares Wasserstein displacement mass vs naive Euclidean bin-average mass.
- **`type RegionalHistogram`** — RegionalHistogram defines one region's empirical latency mass over SupportBinsMS.
- **`type RegionalTransportAudit`** — RegionalTransportAudit summarizes optimal transport distance from one region to the barycenter.
- **`type SinkhornBaryReport`** — SinkhornBaryReport contains the converged Fréchet/Wasserstein barycenter and transport proofs.
  - `func ComputeWassersteinBarycenter(spec SinkhornBarySpec) (*SinkhornBaryReport, error)` — ComputeWassersteinBarycenter executes Benamou-Cuturi Iterative Bregman Projections (IBP) and compares the displacement barycenter against naive Euclidean bin-averaging.
- **`type SinkhornBarySpec`** — SinkhornBarySpec configures a multi-region Wasserstein barycenter computation.
  - `func PresetSinkhornBarySpec(preset, metricName string) SinkhornBarySpec` — PresetSinkhornBarySpec returns one of three canonical multi-region latency histogram regimes.

## Isolated Verification

```sh
cd primitives/sinkhornbary && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
