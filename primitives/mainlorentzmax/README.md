# `primitives/mainlorentzmax` (`v0.1.0`)

Package mainlorentzmax implements Michael G. Main and Richard J. Lorentz's
("An O(n log n) Algorithm for Finding All Repetitions in a String",
Journal of Algorithms 5(3):422-434, 1984) divide-and-conquer Z-extension
O(n log n) complete maximal repetition (run) enumerator (611th standalone RawGo primitive).

On each recursive split S[a:b] = u + v (mid = (a+b)/2), linear-time Z-arrays compute
longest common prefix/suffix extensions (k1, k2) for every candidate period p across
the midpoint (both left-centered in u and right-centered in v). Whenever k1 + k2 >= p,
the globally maximal periodic interval [L, R] containing the midpoint-crossing square is
canonically anchored, verified for minimal primitive period via KMP border tables, and
deduplicated so every maximal run (L, R, p) in S is emitted exactly once.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/mainlorentzmax` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mainlorentzmax"
)

func main() {
	spec := mainlorentzmax.PresetMainLorentzMaxSpec("", "standalone-showcase")
	report, err := mainlorentzmax.ScanMainLorentzMax(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MainLorentzMaxReport`** — MainLorentzMaxReport summarizes O(n log n) maximal-repetition findings across traces.
  - `func ScanMainLorentzMax(spec MainLorentzMaxSpec) (*MainLorentzMaxReport, error)` — ScanMainLorentzMax executes Main-Lorentz (1984) O(n log n) maximal-run enumeration and invariant checks.
- **`type MainLorentzMaxSpec`** — MainLorentzMaxSpec configures a Main-Lorentz (1984) maximal-run telemetry scan.
  - `func PresetMainLorentzMaxSpec(preset, scannerName string) MainLorentzMaxSpec` — PresetMainLorentzMaxSpec returns canonical run-free, tandem-warn, and Fibonacci-storm presets.
- **`type MaximalRun`** — MaximalRun represents one maximal periodic substring S[Start : End+1] with minimal primitive Period and length End - Start + 1 >= 2 * Period (End is inclusive 0-based index, Length = End - Start + 1).
  - `func BruteForceMaximalRunsOracle(s []byte) []MaximalRun` — BruteForceMaximalRunsOracle enumerates all maximal runs in s directly in O(n^3) for test verification.
  - `func EnumerateMaximalRuns(s []byte) ([]MaximalRun, int)` — EnumerateMaximalRuns finds all maximal runs in s in O(n log n) Z-extension work using Main-Lorentz (1984) divide-and-conquer midpoint crossing intervals, returning sorted unique runs and Z comparison count.
- **`type TraceInput`** — TraceInput represents one symbolic telemetry trace scanned for maximal periodic retry runs.

## Isolated Verification

```sh
cd primitives/mainlorentzmax && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
