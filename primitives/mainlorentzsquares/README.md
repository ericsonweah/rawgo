# `primitives/mainlorentzsquares` (`v0.1.0`)

Package mainlorentzsquares implements M. G. Main & R. J. Lorentz's
(Journal of Algorithms 5(3):422-434, 1984, "An O(n log n) algorithm for finding
all repetitions in a string") Divide-and-Conquer Forward/Backward Z-Function
Longest-Common-Extension (LCE) All-Tandem-Repeats & Thue Square-Free Telemetry
Verifier as RawGo's 591st standalone zero-dependency primitive.

Key mathematical guarantees verified on every run:
 1. Disjoint Left/Right LCE Decomposition: Every tandem repeat S[s..s+2p-1] crossing
    midpoint m = (l + r)/2 is emitted once and only once in O(r - l) time via four
    sentinel-free Z-function arrays (rev(u), v+u, rev(u)+rev(v), v) as compact blocks
    (Period p, StartMin, StartMax).
 2. Thue (1906) Square-Freeness & Exact Tandem Count: Total block count is O(n log n),
    zero blocks certifies exact square-freeness over Sigma, and expanding blocks yields
    the exact set of all tandem repeats without duplicates.
 3. Exact Brute-Force Oracle Agreement: Verified identically against an independent
    O(n^3) tandem-repeat oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/mainlorentzsquares` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mainlorentzsquares"
)

func main() {
	spec := mainlorentzsquares.PresetMainLorentzSquaresSpec("", "standalone-showcase")
	report, err := mainlorentzsquares.ScanMainLorentzSquares(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MainLorentzSquaresReport`** — MainLorentzSquaresReport summarizes a Wave 92 (591st) Main-Lorentz All-Repetitions telemetry audit.
  - `func ScanMainLorentzSquares(spec MainLorentzSquaresSpec) (*MainLorentzSquaresReport, error)` — ScanMainLorentzSquares executes Main & Lorentz's (591st) O(n log n) tandem-repeat & square-free audit.
- **`type MainLorentzSquaresSpec`** — MainLorentzSquaresSpec configures a Wave 92 (591st) Main-Lorentz All-Tandem-Repeats telemetry scan.
  - `func PresetMainLorentzSquaresSpec(preset, scannerName string) MainLorentzSquaresSpec` — PresetMainLorentzSquaresSpec returns deterministic Wave 92 (591st) telemetry presets.
- **`type RepetitionBlock`** — RepetitionBlock represents a contiguous family of tandem repeats of length 2*Period starting at every offset s in [StartMin .. StartMax] inclusive.
  - `func FindMainLorentzBlocks(s []byte) ([]RepetitionBlock, int)` — FindMainLorentzBlocks computes all tandem-repeat blocks in s[0..n-1] in O(n log n) time using Main & Lorentz's (1984) sentinel-free divide-and-conquer Z-function LCE recursion.
- **`type StreamSquareAudit`** — StreamSquareAudit captures per-stream Main-Lorentz LCE blocks, square-freeness, and oracle checks.
- **`type TandemSquare`** — TandemSquare represents an individual square S[Start .. Start+2*HalfLen-1].
  - `func BruteForceSquaresOracle(s []byte) []TandemSquare` — BruteForceSquaresOracle enumerates all tandem repeats S[i..i+2p-1] by independent O(n^3) scan.
  - `func ExpandBlocksToSquares(blocks []RepetitionBlock) ([]TandemSquare, bool)` — ExpandBlocksToSquares expands Main-Lorentz blocks into sorted TandemSquares and reports whether all emitted (Start, HalfLen) pairs were strictly disjoint (no duplicates).
- **`type TelemetryStream`** — TelemetryStream configures one distributed trace / event token stream audited by Main-Lorentz.

## Isolated Verification

```sh
cd primitives/mainlorentzsquares && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
