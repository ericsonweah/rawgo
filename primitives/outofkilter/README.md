# `primitives/outofkilter` (`v0.1.0`)

Package outofkilter implements G. J. Minty's (1960) and D. R. Fulkerson's (1961)
Primal-Dual Out-of-Kilter Minimum-Cost Circulation Algorithm ("An out-of-kilter
method for minimal-cost flow problems", J. Soc. Indust. Appl. Math. 9(1):18-27,
1961) as RawGo's 602nd zero-dependency standalone primitive.

Given a directed network G = (V, E) with lower/upper arc bounds l(e) <= f(e) <= u(e),
arbitrary signed integer unit costs c(e), and node supplies b(v) (with sum_v b(v) == 0),
the solver constructs a feasible initial circulation and monotonically drives every arc's
kilter number K(e, f, pi) to zero via primal breakthrough cycles and dual cut-slack
potential pivots while certifying monotone non-increasing total kilter number, exact
complementary slackness, and agreement with an independent Dijkstra SSP oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/outofkilter` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/outofkilter"
)

func main() {
	spec := outofkilter.PresetOutOfKilterSpec("", "standalone-showcase")
	report, err := outofkilter.CertifyOutOfKilter(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KilterArcAudit`** — KilterArcAudit records the optimal flow, reduced cost, and zero-kilter state of one arc.
- **`type KilterArcSpec`** — KilterArcSpec defines one directed arc with lower bound, upper bound, and signed unit cost.
- **`type OutOfKilterReport`** — OutOfKilterReport summarizes a certified Minty-Fulkerson Out-of-Kilter solve (602nd primitive).
  - `func CertifyOutOfKilter(spec OutOfKilterSpec) (*OutOfKilterReport, error)` — CertifyOutOfKilter executes Minty-Fulkerson's (1960/1961) primal-dual Out-of-Kilter circulation algorithm, tracking strict kilter-number monotonicity at every primal breakthrough and dual potential pivot.
- **`type OutOfKilterSpec`** — OutOfKilterSpec configures a Wave 95 Out-of-Kilter (602nd) circulation certification.
  - `func PresetOutOfKilterSpec(preset, topologyName string) OutOfKilterSpec` — PresetOutOfKilterSpec returns deterministic optimal, tariff-warn, and congestion-breach specs featuring nonzero committed SLA lower bounds l(e) > 0 and peering rebate negative costs.

## Exported Functions

- `func SolveBoundedSSPOracle(n int, supplies []int64, arcs []KilterArcSpec) (int64, bool)` — SolveBoundedSSPOracle solves the same lower/upper-bounded min-cost flow problem via lower-bound + negative-arc saturation followed by Dijkstra Successive Shortest Path.

## Isolated Verification

```sh
cd primitives/outofkilter && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
