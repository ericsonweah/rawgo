# `primitives/crochemorelecroq` (`v0.1.0`)

Package crochemorelecroq implements M. Crochemore, D. Perrin & T. Lecroq's
Critical-Factorization Two-Way & Reverse-Factor String Matching Verifier
(Crochemore & Perrin, J. ACM 38(3):651-674, 1991; Crochemore & Lecroq,
Inf. Process. Lett. 63(4):195-203, 1997 & Theoret. Comput. Sci. 395:165-179, 2008)
as RawGo's 585th standalone zero-dependency primitive.

Key mathematical guarantees verified on every run:
 1. Critical Factorization Theorem: Every non-empty pattern P[0..m-1] admits a split
    P = u v with |u| < period(P) where the local period r(|u|) equals the global
    period period(P), computed in O(m) time and O(1) auxiliary words (0 heap bytes).
 2. Two-Way Worst-Case Linear Bound: Scanning any byte stream T[0..N-1] performs at
    most 2N - m + 1 character comparisons with zero heap allocations during Scan.
 3. Exact Oracle Agreement: Every Two-Way match list agrees byte-for-byte with an
    independent naive sliding-window reference oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/crochemorelecroq` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/crochemorelecroq"
)

func main() {
	spec := crochemorelecroq.PresetCrochemoreLecroqSpec("", "standalone-showcase")
	report, err := crochemorelecroq.CertifyCrochemoreLecroq(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrochemoreLecroqReport`** — CrochemoreLecroqReport summarizes a Two-Way Critical-Factorization host LSM certification.
  - `func CertifyCrochemoreLecroq(spec CrochemoreLecroqSpec) (*CrochemoreLecroqReport, error)` — CertifyCrochemoreLecroq compiles and runs Two-Way Critical-Factorization verification across spec.
- **`type CrochemoreLecroqSpec`** — CrochemoreLecroqSpec configures a Wave 91 (585th) Two-Way Critical-Factorization LSM audit.
  - `func PresetCrochemoreLecroqSpec(preset, scannerName string) CrochemoreLecroqSpec` — PresetCrochemoreLecroqSpec returns one of the canonical Wave 91 (585th) host LSM certification presets.
- **`type RuleAudit`** — RuleAudit captures per-signature critical-factorization and comparison-bound telemetry.
- **`type SignatureRule`** — SignatureRule describes one LSM / seccomp / eBPF kernel signature audited by Two-Way Critical Factorization.
- **`type TwoWayAutomaton`** — TwoWayAutomaton stores a stack/value-allocated Two-Way Critical-Factorization matcher with 0 heap workspace.
  - `func CompileTwoWay(pat []byte) (TwoWayAutomaton, error)` — CompileTwoWay compiles pat into an O(1)-auxiliary-space TwoWayAutomaton.
  - `func (a TwoWayAutomaton) HeapWorkspaceBytes() int` — HeapWorkspaceBytes returns 0 because Two-Way uses strictly O(1) scalar registers.
  - `func (a TwoWayAutomaton) ScanCallback(text []byte, onMatch func(pos int)) (int, int)` — ScanCallback executes Crochemore-Perrin-Lecroq Two-Way matching on text with zero heap allocations, invoking onMatch(pos) for every occurrence and returning (matchCount, byteComparisons).

## Exported Functions

- `func CriticalFactorization(pat []byte) (ell int, period int, periodic bool)` — CriticalFactorization computes the O(m)-time, O(1)-space Crochemore-Perrin critical split ell in [0..m-1] and period p of pattern pat.
- `func ExactGlobalPeriod(pat []byte) int` — ExactGlobalPeriod computes the exact minimal period of pat directly for theorem verification.
- `func ExactLocalPeriodAt(pat []byte, ell int) int` — ExactLocalPeriodAt computes the minimal local period r >= 1 at split ell in [0..m]. A positive integer r is a local period at split ell iff every overlapping pair of positions in pat[ell-r .. ell-1] and pat[ell .. ell+r-1] that fall inside [0..m-1] match.
- `func NaiveFindAll(text, pat []byte) []int` — NaiveFindAll returns all exact starting positions of pat in text for oracle verification.

## Isolated Verification

```sh
cd primitives/crochemorelecroq && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
