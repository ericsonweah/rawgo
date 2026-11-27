# `primitives/sncbounds` (`v0.1.0`)

Package `sncbounds` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/sncbounds`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/sncbounds` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sncbounds"
)

func main() {
	spec := sncbounds.PresetSNCSpec("", "standalone-showcase")
	report, err := sncbounds.CertifySNCMGFBounds(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SNCReport`** — SNCReport captures the optimal Chernoff-Bochner parameter theta*, stability cone, and non-asymptotic delay/backlog bounds.
  - `func CertifySNCMGFBounds(spec SNCSpec) (*SNCReport, error)` — CertifySNCMGFBounds optimizes the free Chernoff parameter theta in (0, theta_max) over the MGF stability cone to certify non-asymptotic tail delay and backlog violation probabilities.
- **`type SNCSpec`** — SNCSpec configures a Moment-Generating-Function (MGF) arrival/service tail bound evaluation.
  - `func PresetSNCSpec(preset, linkName string) SNCSpec` — PresetSNCSpec returns deterministic multiplexed ingress MGF regimes for Wave 29.
- **`type SubGaussianFlow`** — SubGaussianFlow defines one multiplexed ingress flow with MGF envelope (sigma_f, rho_f(theta) = lambda_f + 0.5*tau_f^2*theta).
- **`type ThetaSweepSample`** — ThetaSweepSample records the MGF effective rate and Chernoff violation bound at candidate theta.

## Isolated Verification

```sh
cd primitives/sncbounds && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
