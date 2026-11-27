# `primitives/meanpayoff` (`v0.1.0`)

Package meanpayoff implements Zwick & Paterson (1996) Mean-Payoff Games
G = (V_max, V_min, E, w) for quantitative infinite-horizon reactive rollout
controllers, extracting exact rational state values v*(u) = p/q and memoryless
positional saddle strategies cross-verified via Karp min/max cycle means.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/meanpayoff` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/meanpayoff"
)

func main() {
	spec := meanpayoff.PresetMeanPayoffSpec("", "standalone-showcase")
	report, err := meanpayoff.SynthesizeMeanPayoff(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MPGEdge`** — MPGEdge defines a weighted directed transition From -> To with integer throughput reward Weight.
- **`type MPGStateValueItem`** — MPGStateValueItem records the exact rational game value and synthesized action at one state.
- **`type MPGVertex`** — MPGVertex defines one state in the two-player turn-based mean-payoff game. Owner: 0 (Max / Rollout Controller) or 1 (Min / Adversarial Jitter Environment).
- **`type MeanPayoffReport`** — MeanPayoffReport contains exact Zwick-Paterson values, positional saddle strategies, and Karp proofs.
  - `func SynthesizeMeanPayoff(spec MeanPayoffSpec) (*MeanPayoffReport, error)` — SynthesizeMeanPayoff solves the quantitative mean-payoff game via Zwick-Paterson value iteration, recovers exact rational values p/q, and machine-checks positional saddle optimality via Karp cycle means.
- **`type MeanPayoffSpec`** — MeanPayoffSpec configures a quantitative rollout mean-payoff synthesis check.
  - `func PresetMeanPayoffSpec(preset, controllerName string) MeanPayoffSpec` — PresetMeanPayoffSpec returns one of three canonical quantitative rollout mean-payoff games.

## Isolated Verification

```sh
cd primitives/meanpayoff && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
