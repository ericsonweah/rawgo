# `primitives/wassersteindro` (`v0.1.0`)

Package `wassersteindro` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/wassersteindro`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/wassersteindro` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/wassersteindro"
)

func main() {
	spec := wassersteindro.PresetWassersteinDROSpec("", "standalone-showcase")
	report, err := wassersteindro.OptimizeWassersteinDRO(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AdversarialAtomAudit`** — AdversarialAtomAudit records how each empirical sample xi_hat_i shifts under the worst-case Kantorovich transport.
- **`type WassersteinDROReport`** — WassersteinDROReport captures optimal DRO reserve x*, Kantorovich dual lambda*, SAA comparison, and strong duality proof.
  - `func OptimizeWassersteinDRO(spec WassersteinDROSpec) (*WassersteinDROReport, error)` — OptimizeWassersteinDRO solves the exact Esfahani-Kuhn Kantorovich dual program over the 1-Wasserstein ball W_1(P, P_N) <= eps for piecewise-linear convex capacity loss functions.
- **`type WassersteinDROSpec`** — WassersteinDROSpec configures an Esfahani-Kuhn 1-Wasserstein ambiguity-ball FinOps capacity optimization.
  - `func PresetWassersteinDROSpec(preset, portfolioName string) WassersteinDROSpec` — PresetWassersteinDROSpec returns deterministic 1-Wasserstein FinOps ambiguity regimes for Wave 30.

## Isolated Verification

```sh
cd primitives/wassersteindro && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
