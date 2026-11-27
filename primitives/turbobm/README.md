# `primitives/turbobm` (`v0.1.0`)

Package turbobm implements the Crochemore-Czumaj-Gasieniec-Jarominek-Lecroq-Plandowski-Rytter
(Algorithmica, 1994) Turbo-Boyer-Moore exact string-matching algorithm with a proven worst-case
bound of at most 2N character comparisons and O(1) scan-time working memory.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/turbobm` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/turbobm"
)

func main() {
	spec := turbobm.PresetTurboBMSpec("", "standalone-showcase")
	report, err := turbobm.CertifyTurboBM(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CompiledPattern`** — CompiledPattern holds the preprocessed Boyer-Moore bad-character and good-suffix shift tables.
  - `func Compile(pattern string) (*CompiledPattern, error)` — Compile preprocesses a non-empty pattern in O(m + |Sigma|) time for Turbo-Boyer-Moore scanning.
  - `func (cp *CompiledPattern) Search(text string) (positions []int, comparisons int, turboJumps int, turboShifts int)` — Search executes Crochemore et al. (1994) Turbo-Boyer-Moore using O(1) scan variables (j, u, shift), returning all exact match start offsets, exact character comparisons, turbo jumps, and turbo shifts.
- **`type RuleInput`** — RuleInput defines a signature pattern evaluated via Turbo-Boyer-Moore.
- **`type RuleScanStat`** — RuleScanStat summarizes per-signature Turbo-BM comparison efficiency and turbo-shift savings.
- **`type TurboBMReport`** — TurboBMReport records the certified Turbo-Boyer-Moore <= 2N stream scan proof.
  - `func CertifyTurboBM(spec TurboBMSpec) (*TurboBMReport, error)` — CertifyTurboBM compiles all rules, scans the stream via Turbo-BM, and certifies <= 2N bounds and oracle parity.
- **`type TurboBMSpec`** — TurboBMSpec configures a multi-signature Turbo-Boyer-Moore host telemetry stream scan.
  - `func PresetTurboBMSpec(preset, scannerName string) TurboBMSpec` — PresetTurboBMSpec returns deterministic clean, near-cap warn, or critical tamper Turbo-BM presets.

## Isolated Verification

```sh
cd primitives/turbobm && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
