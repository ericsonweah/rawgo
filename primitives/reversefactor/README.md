# `primitives/reversefactor` (`v0.1.0`)

Package reversefactor implements Crochemore, Czumaj, Gasieniec, Jarominek,
Lecroq, Plandowski, and Rytter's (Algorithmica 12(4/5):247-267, 1994 —
"Speeding Up Two String-Matching Algorithms") Turbo-Reverse-Factor (TRF)
Suffix-Automaton (DAWG(P^R)) + Prefix-Memory exact string-matching verifier
as RawGo's 593rd standalone zero-dependency primitive.

Plain Reverse Factor (BDM over DAWG(P^R)) achieves Yao's optimal
O(N log_{|Sigma|} m / m) sublinear average time, yet can re-inspect matched
prefixes on periodic inputs in Theta(N*m). Turbo-Reverse-Factor augments
DAWG(P^R) with pattern representative positions repEnd[q] and prefix memory
disp = m - shift so every shift jumps strictly over the already-certified
prefix T[pos .. pos+disp-1], guaranteeing <= N (hence <= 2N) text byte
inspections in the worst case and zero scan-time heap allocations.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/reversefactor` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/reversefactor"
)

func main() {
	spec := reversefactor.PresetReverseFactorSpec("", "standalone-showcase")
	report, err := reversefactor.CertifyReverseFactor(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type Matcher`** — Matcher holds the precompiled DAWG(P^R) suffix automaton and O(1) prefix-jump table for zero-allocation Turbo-Reverse-Factor scanning.
  - `func CompileReverseFactor(pattern string) (*Matcher, error)` — CompileReverseFactor compiles a pattern into a reusable Turbo-Reverse-Factor Matcher.
  - `func (mt *Matcher) ScanPositions(text []byte) (positions []int, byteInspections int)` — ScanPositions returns all exact match offsets alongside total byte inspections.
  - `func (mt *Matcher) ScanZeroAlloc(text []byte) (count int, firstPos int, byteInspections int)` — ScanZeroAlloc counts all exact occurrences of the compiled pattern in text and returns (matchCount, firstMatchPos, byteInspections) with 0 heap allocations.
- **`type ReverseFactorReport`** — ReverseFactorReport holds the mathematical & cryptographic proof of a Turbo-Reverse-Factor scan.
  - `func CertifyReverseFactor(spec ReverseFactorSpec) (*ReverseFactorReport, error)` — CertifyReverseFactor compiles DAWG(P^R) for every rule, verifies exact agreement against a naive byte-by-byte oracle, checks the <= N (and <= 2N) worst-case byte-inspection bound, and emits a SHA-256 deterministic proof report.
- **`type ReverseFactorRule`** — ReverseFactorRule defines one LSM or kernel audit signature verified via Turbo-Reverse-Factor.
- **`type ReverseFactorRuleAudit`** — ReverseFactorRuleAudit summarizes the DAWG(P^R) automaton and scan telemetry for one rule.
- **`type ReverseFactorSpec`** — ReverseFactorSpec configures a multi-signature Turbo-Reverse-Factor host security certification run.
  - `func PresetReverseFactorSpec(preset, scannerName string) ReverseFactorSpec` — PresetReverseFactorSpec returns deterministic presets ("clean_reverse_factor_dawg_lsm", "drift_reverse_factor_sysctl_warn", "breach_reverse_factor_rootkit_critical").

## Isolated Verification

```sh
cd primitives/reversefactor && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
