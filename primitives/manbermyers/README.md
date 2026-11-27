# `primitives/manbermyers` (`v0.1.0`)

Package manbermyers implements the Manber-Myers (SIAM J. Comput. 1993)
Bucket-Promotion Suffix-Array & LCP-Accelerated Interval Scanner (482nd RawGo primitive).

Zero external or sibling RawGo dependencies (100% Go standard library).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/manbermyers` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/manbermyers"
)

func main() {
	spec := manbermyers.PresetManberMyersSpec("", "standalone-showcase")
	report, err := manbermyers.ScanManberMyers(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ManberMyersFactor`** — ManberMyersFactor defines one telemetry factor queried via LCP-accelerated binary search.
- **`type ManberMyersFactorStat`** — ManberMyersFactorStat records per-factor SA interval, first offset, and LCP-saved char comparisons.
- **`type ManberMyersReport`** — ManberMyersReport summarizes a Manber-Myers bucket-promotion & LCP-interval scan.
  - `func ScanManberMyers(spec ManberMyersSpec) (*ManberMyersReport, error)` — ScanManberMyers executes Manber-Myers suffix-array construction and LCP-accelerated factor queries.
- **`type ManberMyersSpec`** — ManberMyersSpec configures a Manber-Myers suffix-array & LCP-interval scan.
  - `func PresetManberMyersSpec(preset, scannerName string) ManberMyersSpec` — PresetManberMyersSpec returns deterministic Manber-Myers observability scan presets.

## Exported Functions

- `func BuildManberMyers(text []byte) (pos []int, prm []int, lcp []int, stages int, promotions int, allSingleton bool)` — BuildManberMyers constructs POS (suffix array), PRM (inverse rank), and adjacent LCP array using Manber & Myers (SIAM J. Comput. 1993) BH/B2H bucket promotion without inner comparison sorts.
- `func SearchLCPInterval(text []byte, pos []int, mid lcpMidTree, pat []byte) (lo, hi, comps int)` — SearchLCPInterval finds [lo, hi) in POS where pat is a prefix of text[POS[idx]:] using Manber-Myers Llcp/Rlcp midpoint skipping in O(m + log N) comparisons.

## Isolated Verification

```sh
cd primitives/manbermyers && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
