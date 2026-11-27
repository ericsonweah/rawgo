# `primitives/allauzenraffinot` (`v0.1.0`)

Package allauzenraffinot implements the Allauzen, Crochemore & Raffinot
(SOFSEM 1999, LNCS 1725:291–306; J. Autom. Lang. Comb. 6(2):149–168, 2001)
Backward Oracle Matching (BOM) Factor-Oracle string-matching certifier (597th RawGo primitive).

Given a pattern P[0..m-1], BOM builds the Factor Oracle Oracle(P^R) on the reversed
pattern P^R in O(m) time with strictly m+1 states and at most 2m-1 transitions.
Because Fact(P^R) is a subset of L(Oracle(P^R)) and every transition strictly increases
the state index (with only spine edges advancing by +1), scanning each alignment window
T[pos..pos+m-1] right-to-left safely skips any suffix rejected by Oracle(P^R) and
reaches state m after m steps if and only if T[pos..pos+m-1] == P, using 0 heap
allocations during scanning.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/allauzenraffinot` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/allauzenraffinot"
)

func main() {
	spec := allauzenraffinot.PresetAllauzenRaffinotSpec("", "standalone-showcase")
	report, err := allauzenraffinot.CertifyAllauzenRaffinot(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AllauzenRaffinotReport`** — AllauzenRaffinotReport summarizes a certified Allauzen-Crochemore-Raffinot (1999/2001) BOM scan.
  - `func CertifyAllauzenRaffinot(spec AllauzenRaffinotSpec) (*AllauzenRaffinotReport, error)` — CertifyAllauzenRaffinot executes Backward Oracle Matching across all configured host stream rules.
- **`type AllauzenRaffinotSpec`** — AllauzenRaffinotSpec configures a Backward Oracle Matching host-stream certification run.
  - `func PresetAllauzenRaffinotSpec(preset, scannerName string) AllauzenRaffinotSpec` — PresetAllauzenRaffinotSpec returns deterministic equilibrium, advisory-drift, and critical-breach specs.
- **`type BOMAutomaton`** — BOMAutomaton holds the compiled Factor Oracle Oracle(P^R) and KMP border shift for P.
  - `func BuildReverseFactorOracle(pattern []byte) (*BOMAutomaton, error)` — BuildReverseFactorOracle constructs Oracle(P^R) using Allauzen-Crochemore-Raffinot's O(m)-time, (m+1)-state online factor-oracle construction.
  - `func (b *BOMAutomaton) AcceptsReversedFactor(revSub []byte) bool` — AcceptsReversedFactor reports whether revSub (already in reversed order) is accepted by Oracle(P^R).
  - `func (b *BOMAutomaton) ExternalTransitionCount() int` — ExternalTransitionCount returns the number of non-spine supply-shortcut transitions (<= m-1).
  - `func (b *BOMAutomaton) SearchAllInto(text []byte, dst []int) ([]int, int, int)` — SearchAllInto appends all 0-based match offsets of P in text into dst with 0 heap allocations when dst has sufficient capacity, returning (updated dst, byteInspections, windowShifts).
  - `func (b *BOMAutomaton) SearchCountAndStats(text []byte) (int, int, int)` — SearchCountAndStats scans text with 0 heap allocations and returns (matches, inspections, shifts).
  - `func (b *BOMAutomaton) StateCount() int` — StateCount returns the exact number of states in Oracle(P^R) (always m+1).
  - `func (b *BOMAutomaton) TransitionCount() int` — TransitionCount returns the total number of transitions in Oracle(P^R) (<= 2m-1).
  - `func (b *BOMAutomaton) VerifyFactorInclusion() bool` — VerifyFactorInclusion checks Theorem 1 of Allauzen-Crochemore-Raffinot (1999): every factor of P^R is accepted by Oracle(P^R), state count == m+1, and transitions <= 2m-1.
- **`type BOMRuleAudit`** — BOMRuleAudit records per-signature Factor-Oracle invariants and scan telemetry.
- **`type BOMRuleSpec`** — BOMRuleSpec defines one host audit stream signature scanned via Backward Oracle Matching.

## Exported Functions

- `func NaiveFindAll(text, pattern []byte) []int` — NaiveFindAll is an independent O(n*m) reference oracle returning all match positions of pattern in text.

## Isolated Verification

```sh
cd primitives/allauzenraffinot && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
