# `primitives/linearlogic` (`v0.1.0`)

Package linearlogic implements Jean-Yves Girard's Multiplicative-Exponential
Linear Logic (MELL) Proof Nets and the Danos-Regnier (DR) switching-graph
acyclicity & connectivity correctness criterion for affine/linear secret tokens.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/linearlogic` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/linearlogic"
)

func main() {
	report, err := linearlogic.VerifyLinearResourceProofNet(linearlogic.LinearLogicSpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AxiomLink`** — AxiomLink connects two dual atomic leaves (A and A^perp).
- **`type ConnectiveKind`** — ConnectiveKind enumerates linear logic proof-structure node kinds.
- **`type DRSwitchingSummary`** — DRSwitchingSummary captures the result of evaluating one Danos-Regnier par-switching assignment.
- **`type LinearLogicReport`** — LinearLogicReport summarizes Danos-Regnier switching correctness and linear resource accounting.
  - `func VerifyLinearResourceProofNet(spec LinearLogicSpec) (*LinearLogicReport, error)` — VerifyLinearResourceProofNet builds the Girard proof structure for a credential/token rotation workflow and certifies Danos-Regnier proof-net correctness + linear 1x accounting.
- **`type LinearLogicSpec`** — LinearLogicSpec configures a Girard Proof-Net & Danos-Regnier resource verification.
- **`type ProofNode`** — ProofNode is a vertex in a Girard proof structure.
- **`type ResourceLedgerItem`** — ResourceLedgerItem tracks linear vs exponential consumption counts for one capability.

## Isolated Verification

```sh
cd primitives/linearlogic && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
