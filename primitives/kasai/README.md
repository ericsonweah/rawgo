# `primitives/kasai` (`v0.1.0`)

Package kasai implements Kasai, Lee, Arimura, Arikawa & Park's (CPM 2001)
O(N) Longest-Common-Prefix (LCP) construction over a Suffix Array (h >= prev - 1),
exact distinct substring counting, and O(|P| log N) factor discovery using 100% Go stdlib.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kasai` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kasai"
)

func main() {
	spec := kasai.PresetKasaiSpec("", "standalone-showcase")
	report, err := kasai.ScanKasaiLCP(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KasaiFactorStat`** — KasaiFactorStat records Suffix-Array interval and LCP telemetry per pattern.
- **`type KasaiPatternSpec`** — KasaiPatternSpec defines one telemetry factor queried over the Suffix Array + LCP index.
- **`type KasaiReport`** — KasaiReport certifies Kasai O(N) <=2N character comparisons, distinct substring count, and SA factor queries.
  - `func ScanKasaiLCP(spec KasaiSpec) (*KasaiReport, error)` — ScanKasaiLCP builds SA + Kasai O(N) LCP, verifies distinct-substring and oracle invariants, and scores factor repeats.
- **`type KasaiSpec`** — KasaiSpec configures a Kasai O(N) Suffix-Array + LCP telemetry repeat scan.
  - `func PresetKasaiSpec(preset, scannerName string) KasaiSpec` — PresetKasaiSpec returns deterministic Kasai Suffix-Array + LCP telemetry scenarios.

## Exported Functions

- `func BuildSuffixAndKasaiLCP(text []byte) (sa []int, rank []int, lcp []int, kasaiComps int)` — BuildSuffixAndKasaiLCP builds SA[0..n-1], Rank[0..n-1], and LCP[0..n-1] (with LCP[0]=0 and LCP[k] = lcp(text[SA[k-1]:], text[SA[k]:]) for k >= 1) in O(N) Kasai comparisons.
- `func CountPatternViaSA(text []byte, sa []int, pattern []byte) (count int, lo int, hi int)` — CountPatternViaSA finds the half-open SA range [lo, hi) matching pattern in O(|P| log N).

## Isolated Verification

```sh
cd primitives/kasai && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
