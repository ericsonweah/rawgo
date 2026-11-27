# `primitives/ahujaorlinradix` (`v0.1.0`)

Package ahujaorlinradix implements R. K. Ahuja, K. Mehlhorn, J. B. Orlin & R. E. Tarjan's
Excess-Scaling Preflow-Push & Radix-Bucket Minimum-Cut / Maximum-Flow Certifier
(Ahuja & Orlin, Math. Program. 43:357-373, 1989; Ahuja, Mehlhorn, Orlin & Tarjan,
J. ACM 37(2):213-223, 1990) as RawGo's 586th standalone zero-dependency primitive.

Key mathematical guarantees verified on every run:
 1. Excess-Scaling Invariant: At scale phase Delta = 2^k, selecting a minimum-distance
    active vertex v with excess e(v) >= Delta from monotone radix-distance buckets
    maintains e(w) < 2*Delta for all non-terminals w not in {s, t}.
 2. Strong Max-Flow = Min-Cut Duality: Saturated s-reachable partition (S, V \ S) in the
    final residual network satisfies sum_{(u,v) in (S, V\S)} c(u,v) == f* with zero
    residual augmenting path.
 3. Exact Edmonds-Karp Oracle Agreement: Computed max-flow / min-cut capacity matches an
    independent BFS shortest-augmenting-path oracle exactly.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/ahujaorlinradix` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/ahujaorlinradix"
)

func main() {
	spec := ahujaorlinradix.PresetAhujaOrlinRadixSpec("", "standalone-showcase")
	report, err := ahujaorlinradix.CertifyAhujaOrlinRadix(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AhujaOrlinRadixReport`** — AhujaOrlinRadixReport summarizes an Excess-Scaling & Radix-Bucket minimum-cut certification.
  - `func CertifyAhujaOrlinRadix(spec AhujaOrlinRadixSpec) (*AhujaOrlinRadixReport, error)` — CertifyAhujaOrlinRadix executes Ahuja-Mehlhorn-Orlin-Tarjan excess-scaling & radix-bucket certification.
- **`type AhujaOrlinRadixSpec`** — AhujaOrlinRadixSpec configures a Wave 91 (586th) Excess-Scaling Radix-Bucket Min-Cut audit.
  - `func PresetAhujaOrlinRadixSpec(preset, topologyName string) AhujaOrlinRadixSpec` — PresetAhujaOrlinRadixSpec returns one of the canonical Wave 91 (586th) peering min-cut presets.
- **`type DirectedArc`** — DirectedArc defines a capacitated peering / spine-leaf link in Gbps or packet units.
- **`type PhaseTelemetry`** — PhaseTelemetry records per-Delta excess-scaling phase statistics.
  - `func SolveExcessScalingRadix(n, s, t int, arcs []DirectedArc) (int64, int64, []int, []PhaseTelemetry, bool, error)` — SolveExcessScalingRadix executes Ahuja-Orlin excess-scaling preflow-push with monotone radix-distance buckets and returns (maxFlow, minCutCap, cutSideS, phases, excessInvOK, err).

## Exported Functions

- `func EdmondsKarpMaxFlow(n, s, t int, arcs []DirectedArc) int64` — EdmondsKarpMaxFlow computes exact reference max-flow via shortest augmenting paths.

## Isolated Verification

```sh
cd primitives/ahujaorlinradix && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
