# `primitives/coleduel` (`v0.1.0`)

Package coleduel implements Richard Cole's Tight Comparison-Bound Boyer-Moore
& Witness-Duel Harmonic Shift Certifier (557th standalone RawGo primitive,
zero external/sibling dependencies), grounded in R. Cole (SIAM Journal on
Computing 23(5):1075-1095, 1994 — "Tight Bounds on the Complexity of the
Boyer-Moore String Matching Algorithm") paired with zero-allocation witness
duels and Galil prefix-frontier verification.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/coleduel` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/coleduel"
)

func main() {
	spec := coleduel.PresetColeDuelSpec("", "standalone-showcase")
	report, err := coleduel.CertifyColeDuel(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ColeDuelReport`** — ColeDuelReport is the immutable SHA-256 certificate returned by CertifyColeDuel.
  - `func CertifyColeDuel(spec ColeDuelSpec) (*ColeDuelReport, error)` — CertifyColeDuel runs Cole's (1994) Boyer-Moore <= 3N comparison verifier and zero-allocation witness-duel <= 2N scanner across all LSM rules.
- **`type ColeDuelRuleStats`** — ColeDuelRuleStats captures per-signature Cole BM & witness-duel telemetry.
- **`type ColeDuelSpec`** — ColeDuelSpec configures a Cole (1994) comparison-bound & witness-duel scan.
  - `func PresetColeDuelSpec(preset, scannerName string) ColeDuelSpec` — PresetColeDuelSpec returns deterministic Wave 84 host LSM audit suites for Cole (557th).
- **`type CompiledColeDuel`** — CompiledColeDuel holds precomputed Boyer-Moore tables, witness duels, and prefix LCPs.
  - `func CompilePattern(pattern string) (*CompiledColeDuel, error)` — CompilePattern precomputes Cole's strong-good-suffix + bad-character tables, pairwise witness table W[1..p-1], and prefix-LCP table.
  - `func (c *CompiledColeDuel) Duel(text string, i, j int) int` — Duel eliminates at least one of candidate alignments i < j (with j - i < MinPeriodP) using 1 byte probe at text[j + W[j-i]].
  - `func (c *CompiledColeDuel) ScanBoyerMooreCole(text string) (matches []int, comparisons int, shifts int)` — ScanBoyerMooreCole runs classic Boyer-Moore (strong good-suffix + bad-character) to measure exact right-to-left character comparisons for Cole's <= 3*N theorem.
  - `func (c *CompiledColeDuel) ScanZeroAlloc(text string, onMatch func(pos int)) (matches, duels, frontierSkips, totalProbes int)` — ScanZeroAlloc executes pairwise witness-duel + monotonic Galil prefix-frontier verification in 0 heap allocations and <= 2*N - m byte probes.
- **`type SignatureRule`** — SignatureRule defines a host kernel / LSM audit signature pattern.

## Isolated Verification

```sh
cd primitives/coleduel && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
