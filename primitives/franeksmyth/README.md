# `primitives/franeksmyth` (`v0.1.0`)

Package franeksmyth implements the 539th standalone RawGo primitive:
F. Franek, R. J. Simpson & W. F. Smyth (Journal of Automata, Languages and
Combinatorics 8(4):579-591, 2003, "The Maximum Number of Runs in a String"),
A. S. Fraenkel & R. J. Simpson (Journal of Combinatorial Theory, Series A
82(1):112-120, 1998, "How Many Squares Can a String Contain?"), and
M. Crochemore, L. Ilie & L. Tinta (Journal of Discrete Algorithms 9(1):51-58,
2011) cubic-runs (rho_3(N) <= N/2) and distinct-squares (sigma(N) < 2*N)
suffix-run periodic density certifier for observability trace streams.

Zero third-party dependencies. Zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/franeksmyth` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/franeksmyth"
)

func main() {
	spec := franeksmyth.PresetFranekSmythSpec("", "standalone-showcase")
	report, err := franeksmyth.ScanFranekSmyth(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FranekSmythReport`** — FranekSmythReport is the auditable mathematical proof artifact for the 539th primitive.
  - `func ScanFranekSmyth(spec FranekSmythSpec) (*FranekSmythReport, error)` — ScanFranekSmyth executes cubic-run and Fraenkel-Simpson distinct-square certification.
- **`type FranekSmythSpec`** — FranekSmythSpec configures a multi-stream cubic-runs + Fraenkel-Simpson distinct-squares scan.
  - `func PresetFranekSmythSpec(preset, scannerName string) FranekSmythSpec` — PresetFranekSmythSpec returns deterministic trace presets ("clean_subcubic_spans", "warn_cubic_backoff_burst", "storm_cubic_square_saturation").
- **`type FranekSmythStreamAudit`** — FranekSmythStreamAudit summarizes cubic-run and distinct-square density invariants on one stream.
- **`type TraceStreamSpec`** — TraceStreamSpec configures a trace stream audited for cubic runs and distinct squares.

## Exported Functions

- `func AnalyzeCubicRunsAndSquares(s []byte) (runsCount, cubicRunsCount, distinctSquares, maxFirstSquareStartsAtPos int)` — AnalyzeCubicRunsAndSquares extracts all maximal runs, counts cubic runs (exponent >= 3), enumerates all distinct squares generated within each run, and verifies Fraenkel & Simpson's (1998) key lemma: at most 2 LAST (rightmost) occurrences — and equivalently at most 2 FIRST (leftmost) occurrences — of distinct squares start/end at any single index!
- `func BruteForceCubicAndSquares(s []byte) (cubicRuns, distinctSquares int)` — BruteForceCubicAndSquares computes exact cubic maximal runs and distinct squares directly.

## Isolated Verification

```sh
cd primitives/franeksmyth && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
