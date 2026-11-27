# `primitives/stoyegusfield` (`v0.1.0`)

Package stoyegusfield implements Jens Stoye & Dan Gusfield's
(Theoret. Comput. Sci. 270(1–2):843–856, 2002; CPM '98 LNCS 1448:150–163)
suffix-tree branching-tandem-repeat (BTR) seed & left-rotation complete
tandem-repeat enumeration and square-free trace verifier (599th RawGo primitive).

Phase 1 builds the explicit suffix tree of S$ with Euler-tour DFS leaf intervals
[tin[v], tout[v]] and inspects only the non-largest child subtrees L'(v) = L(v) \ C_big
(|L'(v)| summed over all v is <= n log_2 n), performing two O(1) interval checks
(forward j = i + depth(v) in L(v)\L(c_r) and backward k = i - depth(v) in L(C_big))
to emit every branching tandem repeat uniquely.
Phase 2 expands each BTR(p, l) leftward via q = p-1 while S[q] == S[q+l] in O(1)
time per output, enumerating ALL z tandem repeats in O(n log n + z) time with zero
duplicate occurrences and classifying primitive vs non-primitive squares via KMP borders.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/stoyegusfield` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/stoyegusfield"
)

func main() {
	spec := stoyegusfield.PresetStoyeGusfieldSpec("", "standalone-showcase")
	report, err := stoyegusfield.ScanStoyeGusfield(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type StoyeGusfieldReport`** — StoyeGusfieldReport summarizes a certified Stoye & Gusfield (2002) tandem-repeat scan.
  - `func ScanStoyeGusfield(spec StoyeGusfieldSpec) (*StoyeGusfieldReport, error)` — ScanStoyeGusfield executes Stoye & Gusfield's (2002) BTR + left-rotation scanner across all traces.
- **`type StoyeGusfieldSpec`** — StoyeGusfieldSpec configures a Stoye & Gusfield (2002) suffix-tree BTR + left-rotation scan.
  - `func PresetStoyeGusfieldSpec(preset, scannerName string) StoyeGusfieldSpec` — PresetStoyeGusfieldSpec returns deterministic square-free, drift-warn, and retry-storm presets.
- **`type StoyeGusfieldTraceAudit`** — StoyeGusfieldTraceAudit summarizes one trace's BTR seeds, left-rotations, and square-freeness.
- **`type TandemRepeatOccurrence`** — TandemRepeatOccurrence represents a tandem repeat S[Start : Start+2*HalfLen] = uu.
  - `func BruteForceAllTandemRepeatsOracle(s []byte) []TandemRepeatOccurrence` — BruteForceAllTandemRepeatsOracle is an independent O(n^3) reference oracle.
  - `func FindAllTandemRepeatsStoyeGusfield(s []byte) ([]TandemRepeatOccurrence, int, int)` — FindAllTandemRepeatsStoyeGusfield enumerates all tandem repeats (branching & left-rotated, primitive & non-primitive) in s in O(n log n + z) time with zero duplicates, returning (sortedOccurrences, smallChildInspections, branchingCount).
- **`type TraceSpec`** — TraceSpec defines one execution event-symbol trace scanned for tandem retry loops.

## Isolated Verification

```sh
cd primitives/stoyegusfield && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
