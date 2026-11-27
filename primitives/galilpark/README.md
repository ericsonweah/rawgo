# `primitives/galilpark` (`v0.1.0`)

Package galilpark implements Galil & Park's Witness-Free Deterministic
Time-Space Optimal String Matcher (565th standalone RawGo primitive, zero
external/sibling dependencies), grounded in:
  - Z. Galil & K. Park (SIAM J. Comput. 19(6):989-999, 1990 & Theoret. Comput.
    Sci. 92(1):49-76, 1992 — witness-free deterministic sampling & constant-
    extra-space period/non-period classification)
  - M. Crochemore & D. Perrin (J. ACM 38(3):650-674, 1991 — Critical
    Factorization Theorem max(lambda_<, lambda_>) == period(P)).

Eliminates the O(m)-word WITNESS[1..p-1] table completely: precomputes only
O(1) scalar decomposition parameters (critical split ell, period p, periodic
suffix flag, and witness-free duel anchor) and scans arbitrary byte streams in
<= 2N - m character comparisons with zero heap allocations on hot scans.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/galilpark` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/galilpark"
)

func main() {
	spec := galilpark.PresetGalilParkSpec("", "standalone-showcase")
	report, err := galilpark.CertifyGalilPark(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CompiledGalilPark`** — CompiledGalilPark holds O(1)-scalar critical-factorization & witness-free parameters.
  - `func Compile(pattern []byte) (*CompiledGalilPark, error)` — Compile computes the O(1)-extra-word Galil-Park / Critical-Factorization decomposition of pattern with zero witness-table storage.
  - `func (c *CompiledGalilPark) AuditScan(text []byte) ScanAuditResult` — AuditScan executes the witness-free Galil-Park bidirectional scanner with full phase telemetry and cross-verifies against an independent brute-force oracle.
  - `func (c *CompiledGalilPark) CountZeroAlloc(text []byte) (matches int, comparisons int)` — CountZeroAlloc scans text in O(N) time and O(1) extra space (zero heap allocations, zero witness table) and returns (matchCount, byteComparisons).
- **`type GalilParkReport`** — GalilParkReport is the immutable SHA-256 certificate returned by CertifyGalilPark.
  - `func CertifyGalilPark(spec GalilParkSpec) (*GalilParkReport, error)` — CertifyGalilPark compiles all rules without witness tables, scans spec.Stream, and emits a deterministic SHA-256 Galil-Park proof report.
- **`type GalilParkRuleStats`** — GalilParkRuleStats captures per-signature telemetry for CertifyGalilPark.
- **`type GalilParkSpec`** — GalilParkSpec configures a Galil-Park witness-free time-space optimal scan.
  - `func PresetGalilParkSpec(preset, scannerName string) GalilParkSpec` — PresetGalilParkSpec returns canonical seccomp-BPF / kernel trace presets for RawGo /servers.
- **`type ScanAuditResult`** — ScanAuditResult captures exact per-scan comparison, prefix-memory, and oracle telemetry.
- **`type SignatureRule`** — SignatureRule defines a host seccomp-BPF / kernel trace signature rule.

## Isolated Verification

```sh
cd primitives/galilpark && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
