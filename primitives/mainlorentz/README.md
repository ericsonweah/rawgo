# `primitives/mainlorentz` (`v0.1.0`)

Package mainlorentz implements Michael G. Main & Richard J. Lorentz's
(Journal of Algorithms, 1984) O(N log N) Divide-and-Conquer Exact Tandem-Repeat
(Square uu) Detector using linear-time forward/reverse Z-extensions across recursion
midpoints for telemetry retry-storm and cyclic-loop anomaly detection (498th Primitive).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/mainlorentz` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mainlorentz"
)

func main() {
	spec := mainlorentz.PresetMainLorentzSpec("", "standalone-showcase")
	report, err := mainlorentz.ScanMainLorentz(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MainLorentzMotifStat`** — MainLorentzMotifStat summarizes motif hits and whether the motif participates in a tandem square.
- **`type MainLorentzReport`** — MainLorentzReport holds the complete Main-Lorentz O(N log N) tandem-repeat scan report.
  - `func ScanMainLorentz(spec MainLorentzSpec) (*MainLorentzReport, error)` — ScanMainLorentz runs Main-Lorentz O(N log N) tandem-repeat discovery and cross-checks BruteForceSquares.
- **`type MainLorentzSpec`** — MainLorentzSpec configures a Main-Lorentz O(N log N) tandem-square scan.
  - `func PresetMainLorentzSpec(preset, scannerName string) MainLorentzSpec` — PresetMainLorentzSpec returns deterministic Main-Lorentz telemetry scan specifications.
- **`type MotifRule`** — MotifRule configures a telemetry motif monitored alongside Main-Lorentz tandem squares.
- **`type TandemInterval`** — TandemInterval represents a compact Main-Lorentz family of squares of period PeriodP starting at every offset s in [StartMin .. StartMax] (each having length 2*PeriodP).
  - `func FindTandemSquares(text []byte) (intervals []TandemInterval, zWork int)` — FindTandemSquares computes all tandem square intervals in O(N log N) time using Main-Lorentz (1984), returning compact intervals and total Z-array element evaluations.

## Exported Functions

- `func BruteForceSquares(text []byte) [][2]int` — BruteForceSquares returns all (start, periodP) pairs where text[s:s+p] == text[s+p:s+2p].

## Isolated Verification

```sh
cd primitives/mainlorentz && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
