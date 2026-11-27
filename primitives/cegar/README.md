# `primitives/cegar` (`v0.1.0`)

Package `cegar` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/cegar`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/cegar` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cegar"
)

func main() {
	spec := cegar.PresetCEGARSpec("", "standalone-showcase")
	report, err := cegar.VerifyCEGARModel(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CEGARReport`** — CEGARReport summarizes predicate refinement rounds, discovered Craig interpolants, and inductive safety or attack witness.
  - `func VerifyCEGARModel(spec CEGARSpec) (*CEGARReport, error)` — VerifyCEGARModel executes existential predicate abstraction, concrete trace feasibility, and Craig interpolation refinement.
- **`type CEGARSpec`** — CEGARSpec configures a security transition system for predicate-abstraction & Craig interpolation verification.
  - `func PresetCEGARSpec(preset, modelName string) CEGARSpec` — PresetCEGARSpec returns deterministic security transition regimes for Wave 31.
- **`type ConcreteState`** — ConcreteState represents an assignment to security transition variables: Role (0=viewer, 1=operator, 2=owner), TokenEpoch (0..2), ClusterEpoch (0..2), MFAVerified (0..1), DelegationHops (0..3), AuditSealed (0..1).
- **`type Predicate`** — Predicate defines a relational linear/equality atomic predicate over ConcreteState.
- **`type RefinementRoundAudit`** — RefinementRoundAudit records one CEGAR abstract model-check + Craig interpolation step.

## Isolated Verification

```sh
cd primitives/cegar && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
