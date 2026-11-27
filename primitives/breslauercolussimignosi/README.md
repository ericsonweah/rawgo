# `primitives/breslauercolussimignosi` (`v0.1.0`)

Package breslauercolussimignosi implements Breslauer, Colussi & Mignosi's (1998,
Journal of Algorithms 29(1):18-67, "Constant-Time Delay String-Matching")
constant-extra-space factorized real-time host binary signature scanner as RawGo's
529th standalone zero-dependency primitive.

Using critical factorization P = u * v (|u| < p(v)) and O(1) working scalar registers
(zero O(m) auxiliary heap tables), the scanner achieves <= 2N total character comparisons
while tracking maximum per-position comparison delay against the Fibonacci delay bound.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/breslauercolussimignosi` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/breslauercolussimignosi"
)

func main() {
	spec := breslauercolussimignosi.PresetBreslauerColussiMignosiSpec("", "standalone-showcase")
	report, err := breslauercolussimignosi.CertifyBreslauerColussiMignosi(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BreslauerColussiMignosiReport`** — BreslauerColussiMignosiReport summarizes a complete BCM (1998) host binary scan.
  - `func CertifyBreslauerColussiMignosi(spec BreslauerColussiMignosiSpec) (*BreslauerColussiMignosiReport, error)` — CertifyBreslauerColussiMignosi executes BCM (1998) constant-space exact matching across all rules.
- **`type BreslauerColussiMignosiSpec`** — BreslauerColussiMignosiSpec configures a Breslauer-Colussi-Mignosi (1998) certification run.
  - `func PresetBreslauerColussiMignosiSpec(preset, scannerName string) BreslauerColussiMignosiSpec` — PresetBreslauerColussiMignosiSpec returns deterministic BCM (1998) host binary presets.
- **`type CompiledBCMPattern`** — CompiledBCMPattern holds only O(1) critical-factorization scalars (zero O(m) tables!).
  - `func CompilePattern(pattern string) (*CompiledBCMPattern, error)` — CompilePattern factorizes pattern P = u * v in O(m) time using only O(1) working scalars.
  - `func (c *CompiledBCMPattern) Search(text []byte) (matches []int, alignments, memSkips, comparisons, maxStepDelay int)` — Search scans text in O(N) time and <= 2N comparisons using 5 scalar registers (zero heap allocations).
  - `func (c *CompiledBCMPattern) VerifyCriticalFactorization() bool` — VerifyCriticalFactorization checks Crochemore-Perrin / BCM factorization invariants: 0 <= ell < m, 1 <= period <= m - ell, right factor v = P[ell:] has period `period`, and when P is globally periodic (`periodic == true`), ell < period and P[i] == P[i+period].
- **`type RuleScanStat`** — RuleScanStat records per-signature BCM critical-factorization & delay metrics.
- **`type SignatureRule`** — SignatureRule defines a host binary / ELF section signature rule.

## Isolated Verification

```sh
cd primitives/breslauercolussimignosi && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
