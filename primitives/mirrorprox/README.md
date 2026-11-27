# `primitives/mirrorprox` (`v0.1.0`)

Package `mirrorprox` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/mirrorprox`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/mirrorprox` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mirrorprox"
)

func main() {
	spec := mirrorprox.PresetMirrorProxSpec("", "standalone-showcase")
	report, err := mirrorprox.SolveMirrorProxSaddle(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MirrorProxReport`** — MirrorProxReport summarizes Nemirovski extra-gradient KL-simplex convergence, saddle duality gap, and SLA certification.
  - `func SolveMirrorProxSaddle(spec MirrorProxSpec) (*MirrorProxReport, error)` — SolveMirrorProxSaddle executes Nemirovski's Bregman KL extra-gradient Mirror-Prox on Delta_n x Delta_m.
- **`type MirrorProxSpec`** — MirrorProxSpec configures a zero-sum min-max routing congestion game min_{x in Delta_n} max_{y in Delta_m} x^T A y.
  - `func PresetMirrorProxSpec(preset, meshName string) MirrorProxSpec` — PresetMirrorProxSpec returns deterministic 5x5 multi-path adversarial traffic-engineering regimes for Wave 31.
- **`type RouteAllocationAudit`** — RouteAllocationAudit records optimal ergodic probability x_i*, expected adversarial latency, and KL divergence contribution.

## Isolated Verification

```sh
cd primitives/mirrorprox && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
