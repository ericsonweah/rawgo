# `primitives/beliefprop` (`v0.1.0`)

Package `beliefprop` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/beliefprop`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/beliefprop` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/beliefprop"
)

func main() {
	spec := beliefprop.PresetFactorGraphSpec("", "standalone-showcase")
	report, err := beliefprop.RunLoopyBeliefPropagation(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BeliefPropReport`** — BeliefPropReport captures posterior fault marginals, Bethe Free Energy F_Bethe, and exact -ln Z comparison.
  - `func RunLoopyBeliefPropagation(spec FactorGraphSpec) (*BeliefPropReport, error)` — RunLoopyBeliefPropagation executes damped Sum-Product message passing, computes Bethe variational free energy F_Bethe, and cross-checks exact brute-force -ln Z when |V| <= 12.
- **`type FactorGraphSpec`** — FactorGraphSpec configures damped Sum-Product Loopy BP and Bethe Free-Energy diagnostics.
  - `func PresetFactorGraphSpec(preset, topologyName string) FactorGraphSpec` — PresetFactorGraphSpec returns deterministic 5-service cyclic microservice fault factor graphs.
- **`type NodeMarginalItem`** — NodeMarginalItem reports Loopy BP posterior P(X_i=1) vs exact brute-force posterior for validation.
- **`type PairwiseFactorPotential`** — PairwiseFactorPotential defines a binary factor psi_a(x_u, x_v) over [00, 01, 10, 11].
- **`type ServiceNodeEvidence`** — ServiceNodeEvidence defines a binary fault variable X_i in {0, 1} with unary symptom potential [psi(0), psi(1)].

## Isolated Verification

```sh
cd primitives/beliefprop && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
