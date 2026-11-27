# `primitives/breslauerduel` (`v0.1.0`)

Package breslauerduel implements Breslauer-Galil Optimal O(log log m)
Parallel Tournament Witness-Duel & Colussi Partitioned Noholes/Holes
Tight-Comparison String Matcher (561st standalone RawGo primitive, zero
external/sibling dependencies), grounded in:
  - D. Breslauer & Z. Galil (SIAM J. Comput. 19(6):1051-1058, 1990 —
    "An Optimal O(log log n) Time Parallel String Matching Algorithm")
  - L. Colussi (Information and Computation 95(2):223-250, 1991) &
    D. Breslauer, L. Colussi & L. Toniolo (J. Algorithms 15(3):453-474, 1993).

Certifies two complementary sub-2N exact comparison engines over arbitrary
byte streams with zero heap allocations on hot streaming scans:
 1. Breslauer-Galil Tournament Witness-Duel: partitions candidate alignments
    into blocks of ceil(p/2), runs a balanced binary witness-duel tournament
    in <= ceil(log2(ceil(p/2))) parallel rounds so at most one candidate per
    block survives, and verifies survivors via monotonic Z-frontier inheritance
    in <= 2N - m byte probes (for N >= m).
 2. Colussi Noholes/Holes Automaton: partitions pattern positions into
    increasing `noholes` (kmin[i] > 0) followed by decreasing `holes`
    (kmin[i] == 0), guaranteeing <= floor(3N / 2) character comparisons
    without ever re-probing verified text prefixes.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/breslauerduel` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/breslauerduel"
)

func main() {
	spec := breslauerduel.PresetBreslauerDuelSpec("", "standalone-showcase")
	report, err := breslauerduel.CertifyBreslauerDuel(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BreslauerDuelReport`** — BreslauerDuelReport is the immutable SHA-256 certificate returned by CertifyBreslauerDuel.
  - `func CertifyBreslauerDuel(spec BreslauerDuelSpec) (*BreslauerDuelReport, error)` — CertifyBreslauerDuel compiles every signature rule, runs both Breslauer-Galil tournament duels and Colussi partitioned comparisons, and signs a SHA-256 certificate.
- **`type BreslauerDuelRuleStats`** — BreslauerDuelRuleStats captures per-signature telemetry for CertifyBreslauerDuel.
- **`type BreslauerDuelSpec`** — BreslauerDuelSpec configures a Breslauer-Galil & Colussi comparison-bound scan.
  - `func PresetBreslauerDuelSpec(preset, scannerName string) BreslauerDuelSpec` — PresetBreslauerDuelSpec returns canonical host LSM audit presets for breslauerduel (561st).
- **`type CompiledBreslauerDuel`** — CompiledBreslauerDuel holds precomputed Breslauer-Galil witness tables and Colussi automata.
  - `func Compile(pattern []byte) (*CompiledBreslauerDuel, error)` — Compile constructs a Breslauer-Galil tournament witness table and a Colussi partitioned noholes/holes shift automaton for pattern.
  - `func (c *CompiledBreslauerDuel) AuditDuel(text []byte) DuelAuditResult` — AuditDuel executes both the Breslauer-Galil O(log log m)-round tournament witness-duel scanner (with monotonic Z-frontier inheritance) and the Colussi partitioned automaton, cross-checking both against a brute-force oracle.
  - `func (c *CompiledBreslauerDuel) CountZeroAlloc(text []byte) (matches int, comparisons int)` — CountZeroAlloc scans text using the zero-allocation Colussi partitioned automaton and returns (matchCount, characterComparisons).
- **`type DuelAuditResult`** — DuelAuditResult captures exact per-scan comparison and match telemetry.
- **`type SignatureRule`** — SignatureRule defines a host kernel / LSM audit signature pattern.

## Isolated Verification

```sh
cd primitives/breslauerduel && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
