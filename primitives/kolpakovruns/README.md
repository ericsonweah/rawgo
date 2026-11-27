# `primitives/kolpakovruns` (`v0.1.0`)

Package kolpakovruns implements Kolpakov & Kucherov's Maximal Runs &
Bounded [g_min, g_max]-Gapped Repeats Structural Certifier (551st standalone
RawGo primitive, zero external/sibling dependencies), grounded in
R. Kolpakov & G. Kucherov (FOCS 1999 / Theor. Comput. Sci. 2000 — "Finding
Maximal Repetitions in a Word in Linear Time" & Kolpakov-Kucherov Gapped
Repeats in Strings).

Certifies both:
 1. All maximal contiguous periodic runs (i, j, p) with minimal period p and
    length >= 2p, verifying the Runs Theorem rho(N) < N and sum(e_r) < 3N.
 2. All left/right-maximal [g_min, g_max]-gapped repeats (p1, p2, len, gap)
    where w[p1..p1+len-1] == w[p2..p2+len-1], gap = p2 - (p1 + len) in
    [g_min, g_max], len >= min_arm_len, and neither left nor right extension
    preserves equality, cross-checked 100% against an independent oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kolpakovruns` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kolpakovruns"
)

func main() {
	spec := kolpakovruns.PresetKolpakovRunsSpec("", "standalone-showcase")
	report, err := kolpakovruns.ScanKolpakovRuns(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GappedRepeat`** — GappedRepeat describes a left/right-maximal u*v*u factor with |u|=ArmLen and |v|=Gap.
  - `func ExtractMaximalGappedRepeats(s string, minGap, maxGap, minArmLen int) []GappedRepeat` — ExtractMaximalGappedRepeats computes all left/right-maximal [minGap, maxGap]-gapped repeats with arm length >= minArmLen via dynamic-programming forward/backward LCP extension.
- **`type KolpakovRunsReport`** — KolpakovRunsReport is the immutable SHA-256 certificate returned by ScanKolpakovRuns.
  - `func ScanKolpakovRuns(spec KolpakovRunsSpec) (*KolpakovRunsReport, error)` — ScanKolpakovRuns certifies maximal runs and [g_min, g_max]-gapped repeats across all streams.
- **`type KolpakovRunsSpec`** — KolpakovRunsSpec configures a Kolpakov-Kucherov runs & gapped-repeats scan.
  - `func PresetKolpakovRunsSpec(preset, scannerName string) KolpakovRunsSpec` — PresetKolpakovRunsSpec returns deterministic observability gapped-repeat & run presets.
- **`type KolpakovRunsStreamAudit`** — KolpakovRunsStreamAudit captures per-stream maximal runs & gapped-repeat invariants.
- **`type MaximalRun`** — MaximalRun describes a maximal periodic repetition [Start..End] of minimal period Period.
  - `func ExtractMaximalRuns(s string) []MaximalRun` — ExtractMaximalRuns extracts all maximal periodic runs (minimal period p, length >= 2p).
- **`type TraceStreamSpec`** — TraceStreamSpec defines a single observability trace word to certify.

## Isolated Verification

```sh
cd primitives/kolpakovruns && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
