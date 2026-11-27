# `primitives/ukkonenlcp` (`v0.1.0`)

Package ukkonenlcp implements Karkkainen-Manzini-Puglisi's (CPM 2009) O(N) Permuted
Longest-Common-Prefix (Phi-PLCP) algorithm cross-certified against an online Ukkonen
Suffix-Link DAG to verify exact distinct-substring conservation and telemetry repeats.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/ukkonenlcp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/ukkonenlcp"
)

func main() {
	spec := ukkonenlcp.PresetUkkonenLCPSpec("", "standalone-showcase")
	report, err := ukkonenlcp.ScanUkkonenLCP(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type UkkonenLCPFactorStat`** — UkkonenLCPFactorStat records suffix-link state depth and Phi-PLCP interval metrics per factor.
- **`type UkkonenLCPPatternSpec`** — UkkonenLCPPatternSpec defines one telemetry repeat factor audited via SA + Suffix-Link DAG.
- **`type UkkonenLCPReport`** — UkkonenLCPReport certifies <=2N Phi-PLCP comparisons, Ukkonen suffix-link distinct-substring parity, and repeat scoring.
  - `func ScanUkkonenLCP(spec UkkonenLCPSpec) (*UkkonenLCPReport, error)` — ScanUkkonenLCP executes Phi-PLCP + online Ukkonen suffix-link construction and cross-certifies both structures.
- **`type UkkonenLCPSpec`** — UkkonenLCPSpec configures a Phi-PLCP + Ukkonen suffix-link telemetry repeat scan.
  - `func PresetUkkonenLCPSpec(preset, scannerName string) UkkonenLCPSpec` — PresetUkkonenLCPSpec returns deterministic Phi-PLCP + Ukkonen suffix-link telemetry scenarios.

## Exported Functions

- `func BuildPhiPermutedLCP(text []byte) (sa []int, phi []int, plcp []int, lcp []int, comps int)` — BuildPhiPermutedLCP computes SA[0..n-1], Phi[0..n-1], PLCP[0..n-1] in text order (PLCP[i] >= PLCP[i-1]-1), and LCP[k] = PLCP[SA[k]] using <= 2N character comparisons without an inverse Rank array.

## Isolated Verification

```sh
cd primitives/ukkonenlcp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
