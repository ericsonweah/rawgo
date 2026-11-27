# `primitives/colussihancart` (`v0.1.0`)

Package colussihancart implements L. Colussi's (Inf. Comput. 95(2):225-251, 1991,
"Correctness and efficiency of pattern matching algorithms") & C. Hancart's (1993)
Partitioned Nohole/Hole Forward-plus-Reverse Index-Set Zero-Allocation String Matching
Verifier as RawGo's 589th standalone zero-dependency primitive.

Key mathematical guarantees verified on every run:
 1. Index-Set Partition Invariant: Pattern positions {0..m-1} partition into nd "noholes"
    (kmin[i] > 0, scanned strictly left-to-right in h[0..nd-1]) and m - nd "holes"
    (kmin[i] == 0, scanned strictly right-to-left in h[nd..m-1]).
 2. Colussi 3/2 N Comparison Bound: Scanning any stream T[0..N-1] performs at most
    floor((3*N + 1) / 2) character comparisons (and <= 3/2 N for N >= 2) with zero
    text-pointer backup on matched prefix memory and zero heap allocations during Scan.
 3. Exact Oracle Agreement: Every Colussi match offset agrees identically with an
    independent naive sliding-window reference oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/colussihancart` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/colussihancart"
)

func main() {
	spec := colussihancart.PresetColussiHancartSpec("", "standalone-showcase")
	report, err := colussihancart.CertifyColussiHancart(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ColussiHancartReport`** — ColussiHancartReport summarizes a Colussi-Hancart Partitioned No-Backup host LSM certification.
  - `func CertifyColussiHancart(spec ColussiHancartSpec) (*ColussiHancartReport, error)` — CertifyColussiHancart executes Colussi-Hancart partitioned LSM certification across spec.Signatures.
- **`type ColussiHancartSpec`** — ColussiHancartSpec configures a Wave 92 (589th) Colussi-Hancart Partitioned LSM audit.
  - `func PresetColussiHancartSpec(preset, scannerName string) ColussiHancartSpec` — PresetColussiHancartSpec returns deterministic host LSM audit presets for Wave 92 (589th).
- **`type ColussiProgram`** — ColussiProgram holds precomputed Colussi (1991) tables inline on the stack for m < 64 so Scan performs zero heap allocations.
  - `func CompileColussi(pat []byte) (ColussiProgram, error)` — CompileColussi builds the Colussi (1991) hmax, kmin, rmin, h, shift, and next tables in O(m) time.
  - `func (p *ColussiProgram) GlobalPeriod() int` — GlobalPeriod returns the minimal period rmin[0] of P.
  - `func (p *ColussiProgram) HolesCount() int` — HolesCount returns m - nd = |{i : kmin[i] == 0}|.
  - `func (p *ColussiProgram) NoHolesCount() int` — NoHolesCount returns nd = |{i : kmin[i] > 0}|.
  - `func (p *ColussiProgram) PatternLen() int` — PatternLen returns pattern length m.
  - `func (p *ColussiProgram) Scan(text []byte, dst []int) ([]int, int)` — Scan searches text for all occurrences of prog's pattern, appending starting offsets to dst with zero heap allocations when dst has sufficient capacity, and returns (matches, comparisons).
  - `func (p *ColussiProgram) ScanHeapWorkspaceBytes() int` — ScanHeapWorkspaceBytes returns heap bytes allocated during Scan (always 0).
  - `func (p *ColussiProgram) VerifyPartitionInvariants() bool` — VerifyPartitionInvariants checks that h[0..nd-1] is strictly increasing (noholes), h[nd..m-1] is strictly decreasing (holes), and h[0..m-1] is a bijection onto {0..m-1}.
- **`type RuleAudit`** — RuleAudit captures per-signature Colussi partition and 3/2 N comparison-bound telemetry.
- **`type SignatureRule`** — SignatureRule describes one LSM / seccomp / eBPF kernel signature audited by Colussi-Hancart.

## Exported Functions

- `func NaiveSlidingOracle(pat, text []byte) []int` — NaiveSlidingOracle computes exact starting positions via independent O(n*m) sliding window.

## Isolated Verification

```sh
cd primitives/colussihancart && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
