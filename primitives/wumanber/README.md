# `primitives/wumanber` (`v0.1.0`)

Package wumanber implements S. Wu and U. Manber's (1994) block-hash multi-pattern
string search algorithm ("A Fast Algorithm for Multi-Pattern Searching", Tech. Rep.
TR 94-17, Department of Computer Science, University of Arizona, May 1994) as RawGo's
601st zero-dependency standalone primitive.

Given k >= 1 patterns with minimum length m = min_i |P_i|:
  - For m >= 2, Wu-Manber hashes B = 2-byte suffix blocks into a compact SHIFT table,
    a bucketed HASH candidate table, and a 2-byte PREFIX filter table.
  - At window right-end pos, if SHIFT[h] > 0 the scanner skips SHIFT[h] bytes in O(1)
    without touching candidate lists; when SHIFT[h] == 0 it filters candidates via
    PREFIX[i] == hash2(T[pos-m+1 : pos-m+3]) before full byte verification.
  - For m == 1, it degrades cleanly to an exact B = 1 single-byte lookup table.
  - ScanMultiCount and ScanMultiCallback perform 0 heap allocations per scan.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/wumanber` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/wumanber"
)

func main() {
	spec := wumanber.PresetWuManberSpec("", "standalone-showcase")
	report, err := wumanber.CertifyWuManber(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type Match`** — Match records one occurrence of PatternIndex at [Start, End) in the scanned text.
  - `func NaiveMultiSearchOracle(patterns [][]byte, text []byte) []Match` — NaiveMultiSearchOracle computes exact multi-pattern matches by direct byte comparison at every offset.
- **`type Scanner`** — Scanner holds the immutable precomputed Wu-Manber SHIFT, HASH, and PREFIX tables.
  - `func NewScanner(patterns [][]byte) (*Scanner, error)` — NewScanner compiles a non-empty dictionary of non-empty patterns into an immutable Wu-Manber Scanner.
  - `func (sc *Scanner) BlockSize() int` — BlockSize returns B (2 when m >= 2, 1 when m == 1).
  - `func (sc *Scanner) MinPatternLen() int` — MinPatternLen returns m = min_i |P_i|.
  - `func (sc *Scanner) PatternCount() int` — PatternCount returns the number of compiled patterns k.
  - `func (sc *Scanner) ScanMulti(text []byte) ([]Match, int, int)` — ScanMulti returns all multi-pattern matches along with inspection and shift-skip telemetry.
  - `func (sc *Scanner) ScanMultiCallback(text []byte, onMatch func(patIdx, start, end int)) (matches int, inspections int, shiftSkips int)` — ScanMultiCallback scans text in sublinear average time with 0 heap allocations, invoking onMatch(patternIdx, start, end) for every match in ascending start/pattern order per window position, and returns (totalMatches, byteInspections, shiftSkips).
  - `func (sc *Scanner) ScanMultiCount(text []byte) (matches int, inspections int, shiftSkips int)` — ScanMultiCount counts all matches with 0 heap allocations.
- **`type SignatureRule`** — SignatureRule defines one audit signature inside a Wu-Manber multi-pattern dictionary.
- **`type StreamTarget`** — StreamTarget defines a host telemetry or audit log stream scanned against all compiled rules at once.
- **`type WuManberReport`** — WuManberReport summarizes a certified Wu-Manber (1994) multi-pattern scan (601st primitive).
  - `func CertifyWuManber(spec WuManberSpec) (*WuManberReport, error)` — CertifyWuManber compiles the multi-pattern Wu-Manber tables, scans every stream, and cross-checks every match set against NaiveMultiSearchOracle.
- **`type WuManberSpec`** — WuManberSpec configures a Wave 95 Wu-Manber (601st) multi-pattern host audit run.
  - `func PresetWuManberSpec(preset, scannerName string) WuManberSpec` — PresetWuManberSpec returns deterministic clean, advisory-warn, and critical-breach specs.
- **`type WuManberStreamAudit`** — WuManberStreamAudit summarizes per-stream Wu-Manber block-hash telemetry and oracle agreement.

## Isolated Verification

```sh
cd primitives/wumanber && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
