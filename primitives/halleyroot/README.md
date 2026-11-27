# `primitives/halleyroot` (`v0.1.0`)

Package halleyroot implements Edmond Halley's (1694) third-order (cubic p = 3)
rational curvature-corrected root-finding optimizer:
  x_{k+1} = x_k - (2 g(x_k) g'(x_k)) / (2 g'(x_k)^2 - g(x_k) g''(x_k))
for nonlinear convex cloud commitment marginal-clearing equations g(x) = C'(x) = 0,
cross-checked against pure second-order Newton-Raphson.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/halleyroot` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/halleyroot"
)

func main() {
	spec := halleyroot.PresetHalleyRootSpec("", "standalone-showcase")
	report, err := halleyroot.SolveHalleyRootTariff(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HalleyChannelResult`** — HalleyChannelResult captures one channel's cubic clearing root, Halley vs Newton steps, and spend.
- **`type HalleyChannelSpec`** — HalleyChannelSpec defines one regional commitment tariff C(x) = BaseFloorUSD + 0.5*QuadAlpha*(x-SweetSpot)^2 + HyperGamma*(cosh(HyperBeta*(x-SweetSpot)) - 1).
- **`type HalleyRootReport`** — HalleyRootReport contains the machine-checkable Halley cubic-order tariff certificate.
  - `func SolveHalleyRootTariff(spec HalleyRootSpec) (*HalleyRootReport, error)` — SolveHalleyRootTariff executes Halley's cubic-order rational curvature-corrected method across all channels and certifies strict convexity and step savings vs Newton.
- **`type HalleyRootSpec`** — HalleyRootSpec defines a multi-channel Halley cubic-order tariff optimization run.
  - `func PresetHalleyRootSpec(preset, solverName string) HalleyRootSpec` — PresetHalleyRootSpec returns deterministic 4-channel hyperbolic-quadratic commitment portfolios.

## Isolated Verification

```sh
cd primitives/halleyroot && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
