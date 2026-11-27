# `primitives/mainlorentzruns` (`v0.1.0`)

Package mainlorentzruns implements Main & Lorentz's O(N log N) Divide-and-
Conquer Forward/Backward Z-Array Tandem-Square & Maximal-Run Certifier
(555th standalone RawGo primitive, zero external/sibling dependencies),
grounded in M. G. Main & R. J. Lorentz (Journal of Algorithms 5(3):422-434,
1984 — "An O(n log n) Algorithm for Finding All Repetitions in a String").

Recursively splits w = u · v at midpoint m = floor(|w|/2) and identifies
every left-centered and right-centered tandem square straddling the boundary
via four linear-time Z-arrays on u^R, v + '#' + u + v, v, and
u^R + '#' + v^R + u^R, certifying 100% set equality of all tandem-square
occurrences against an independent brute-force oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/mainlorentzruns` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mainlorentzruns"
)

func main() {
	spec := mainlorentzruns.PresetMainLorentzRunsSpec("", "standalone-showcase")
	report, err := mainlorentzruns.ScanMainLorentzRuns(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MainLorentzRunsReport`** — MainLorentzRunsReport is the immutable SHA-256 certificate returned by ScanMainLorentzRuns.
  - `func ScanMainLorentzRuns(spec MainLorentzRunsSpec) (*MainLorentzRunsReport, error)` — ScanMainLorentzRuns executes Main & Lorentz's O(N log N) divide-and-conquer Z-array certifier across all streams.
- **`type MainLorentzRunsSpec`** — MainLorentzRunsSpec configures a Main-Lorentz O(N log N) divide-and-conquer scan.
  - `func PresetMainLorentzRunsSpec(preset, scannerName string) MainLorentzRunsSpec` — PresetMainLorentzRunsSpec returns deterministic observability tandem-square presets.
- **`type MainLorentzStreamAudit`** — MainLorentzStreamAudit captures per-stream divide-and-conquer Z-array repetition invariants.
- **`type TandemSquare`** — TandemSquare describes a square occurrence w[Pos .. Pos+2*HalfLen-1] == X·X with |X|=HalfLen.
  - `func FindAllTandemSquares(s string) (squares []TandemSquare, splits int)` — FindAllTandemSquares executes Main & Lorentz's (1984) O(N log N) divide-and-conquer Z-array algorithm to discover every tandem square occurrence w[pos .. pos+2*halfLen-1] == X·X.
- **`type TraceStreamSpec`** — TraceStreamSpec configures one observability span trace word to certify.

## Isolated Verification

```sh
cd primitives/mainlorentzruns && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
