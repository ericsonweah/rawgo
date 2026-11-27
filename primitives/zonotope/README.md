# `primitives/zonotope` (`v0.1.0`)

Package `zonotope` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/zonotope`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/zonotope` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/zonotope"
)

func main() {
	spec := zonotope.PresetZonotopeSpec("", "standalone-showcase")
	report, err := zonotope.VerifyZonotopeReachability(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HalfspaceGuard`** — HalfspaceGuard defines an unsafe threshold boundary a^T x <= b on R^3 (CPU, DRAM, Thermal).
- **`type StepTubeAudit`** — StepTubeAudit records the reachable zonotope center, generator count, and tightest guard margin at step k.
- **`type ZonotopeReport`** — ZonotopeReport summarizes exact support-function hyperplane margins and Girard outer-inclusion soundness.
  - `func VerifyZonotopeReachability(spec ZonotopeSpec) (*ZonotopeReport, error)` — VerifyZonotopeReachability propagates the affine zonotope tube across HorizonSteps with Girard L1-Linf order reduction and evaluates exact support-function margins against all HalfspaceGuards.
- **`type ZonotopeSpec`** — ZonotopeSpec configures multi-step affine Minkowski propagation X_{k+1} = A X_k (+) u (+) W with Girard reduction.
  - `func PresetZonotopeSpec(preset, profileName string) ZonotopeSpec` — PresetZonotopeSpec returns deterministic 3D (CPU, DRAM, Thermal) host reachability regimes for Wave 30.

## Isolated Verification

```sh
cd primitives/zonotope && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
