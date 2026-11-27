# `primitives/hyperprop` (`v0.1.0`)

Package hyperprop implements Clarkson-Schneider k-Safety Hyperproperty & HyperLTL
Non-Interference verification via Self-Composition Product Automata (M x M) and
Braun-Chatzikokolakis-Palamidessi Min-Entropy Quantitative Information Flow (QIF).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/hyperprop` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/hyperprop"
)

func main() {
	report, err := hyperprop.VerifyHyperLTLNonInterference(hyperprop.HyperPropSpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HyperPropReport`** — HyperPropReport summarizes self-composition M x M verification and Min-Entropy leakage bits.
  - `func VerifyHyperLTLNonInterference(spec HyperPropSpec) (*HyperPropReport, error)` — VerifyHyperLTLNonInterference constructs the 2-safety self-composition automaton M x M over High secret states and computes exact deterministic Min-Entropy channel capacity log2(|Y_L|).
- **`type HyperPropSpec`** — HyperPropSpec configures a 2-Safety HyperLTL Non-Interference & QIF leakage audit.
- **`type TracePairComparisonItem`** — TracePairComparisonItem records one (pi_1, pi_2) Low-equivalent product state pair in M x M.

## Isolated Verification

```sh
cd primitives/hyperprop && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
