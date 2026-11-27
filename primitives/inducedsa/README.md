# `primitives/inducedsa` (`v0.1.0`)

Package inducedsa implements Nong-Zhang-Chan (IEEE Trans. Comput., 2011) O(N) linear-time
L/S-type & Leftmost-S (LMS) induced-sorting suffix array construction, Kasai O(N) LCP,
factor interval search, and direct suffix-oracle parity verification (490th RawGo Primitive).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/inducedsa` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/inducedsa"
)

func main() {
	spec := inducedsa.PresetInducedSASpec("", "standalone-showcase")
	report, err := inducedsa.ScanInducedSA(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FactorQuery`** — FactorQuery defines a telemetry substring factor searched in the induced suffix array.
- **`type InducedSAFactorStat`** — InducedSAFactorStat summarizes SA interval and occurrence telemetry for one factor.
- **`type InducedSAReport`** — InducedSAReport summarizes a verified Nong-Zhang-Chan linear-time induced-sorting scan.
  - `func ScanInducedSA(spec InducedSASpec) (*InducedSAReport, error)` — ScanInducedSA builds the Nong-Zhang-Chan SA-IS suffix array and Kasai LCP array, verifies LMS <= (N+1)/2 density and direct oracle parity, evaluates all factor intervals, and signs a SHA-256 digest.
- **`type InducedSASpec`** — InducedSASpec configures a Nong-Zhang-Chan SA-IS telemetry scan.
  - `func PresetInducedSASpec(preset, scannerName string) InducedSASpec` — PresetInducedSASpec returns one of the three canonical 490th-milestone SA-IS telemetry presets.

## Exported Functions

- `func BuildInducedSuffixArray(text []byte) (sa []int, sCount, lCount, lmsCount, depth int)` — BuildInducedSuffixArray constructs the exact suffix array SA[0..n-1] (excluding sentinel) for raw byte slice text in O(N) linear time using Nong-Zhang-Chan L/S/LMS induced sorting.
- `func BuildKasaiLCP(text []byte, sa []int) []int` — BuildKasaiLCP computes the O(N) Kasai LCP array where LCP[i] = lcp(text[SA[i-1]:], text[SA[i]:]) for i >= 1.

## Isolated Verification

```sh
cd primitives/inducedsa && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
