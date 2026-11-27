# `primitives/kaczmarz` (`v0.1.0`)

Package kaczmarz implements Strohmer-Vershynin / Zouzias-Freris Extended
Greedy (Motzkin) Kaczmarz hyperplane projections for network & microservice
latency tomography Ax = b, converging exponentially to the exact Moore-Penrose
least-squares estimate without ever forming A^T A even on noisy probe paths.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kaczmarz` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kaczmarz"
)

func main() {
	spec := kaczmarz.PresetKaczmarzSpec("", "standalone-showcase")
	report, err := kaczmarz.ReconstructKaczmarzTomography(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HopTomographyItem`** — HopTomographyItem summarizes one reconstructed microservice hop's latency and SLA share.
- **`type KaczmarzReport`** — KaczmarzReport certifies normal-equation least-squares convergence ||A^T(Ax - b)||_2 -> 0 and isolates hidden per-hop bottlenecks or gray failures.
  - `func ReconstructKaczmarzTomography(spec KaczmarzSpec) (*KaczmarzReport, error)` — ReconstructKaczmarzTomography runs Zouzias-Freris Extended Greedy Kaczmarz hyperplane projections.
- **`type KaczmarzSpec`** — KaczmarzSpec configures an Extended Motzkin-Kaczmarz tomography scan.
  - `func PresetKaczmarzSpec(preset, tomographerName string) KaczmarzSpec` — PresetKaczmarzSpec returns deterministic 10-probe x 6-hop telemetry tomography presets.
- **`type ProbeMeasurement`** — ProbeMeasurement defines one end-to-end synthetic probe path row <RoutingRow, x> = ObservedMS.

## Isolated Verification

```sh
cd primitives/kaczmarz && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
