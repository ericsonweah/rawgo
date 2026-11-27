# `primitives/crochemoreriposta` (`v0.1.0`)

Package crochemoreriposta implements the 537th standalone RawGo primitive:
A. Apostolico & M. Crochemore (Information and Computation 95(1):76-95, 1991,
"Optimal Canonization of All Substrings of a String") and M. Crochemore &
W. Rytter (Text Algorithms, Oxford Univ. Press, 1994) prefix-period optimal
string-matching certifier using O(m) preprocessing and 3 scalar scan registers
(i, j, k) to guarantee <= (3/2)*N character equality comparisons across all
patterns and texts with zero auxiliary heap allocations during mismatch scans.

Zero third-party dependencies. Zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/crochemoreriposta` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/crochemoreriposta"
)

func main() {
	spec := crochemoreriposta.PresetCrochemoreRipostaSpec("", "standalone-showcase")
	report, err := crochemoreriposta.CertifyCrochemoreRiposta(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CompiledAutomaton`** — CompiledAutomaton stores the O(m) strong KMP border table and unary-prefix split ell.
  - `func Compile(pattern []byte) (*CompiledAutomaton, error)` — Compile constructs the O(m) Apostolico-Crochemore / Crochemore-Rytter prefix-period automaton.
  - `func (ca *CompiledAutomaton) Scan(text []byte) (matches []int, comps int, alignments int, memTransfers int)` — Scan executes the exact 3-register (i, j, k) Apostolico-Crochemore (1991) / Crochemore-Rytter prefix-period scan, guaranteeing <= (3/2)*N character comparisons (<= 1.0*N for unary patterns) and 0 heap allocations when matches == nil.
  - `func (ca *CompiledAutomaton) VerifyStrongBorderTable() bool` — VerifyStrongBorderTable checks that every strong border entry kmpNext[i] (0 <= i < m) satisfies pat[0..b-1] == pat[i-b..i-1] AND pat[b] != pat[i] whenever b >= 0.
- **`type CrochemoreRipostaReport`** — CrochemoreRipostaReport is the auditable mathematical proof artifact for the 537th primitive.
  - `func CertifyCrochemoreRiposta(spec CrochemoreRipostaSpec) (*CrochemoreRipostaReport, error)` — CertifyCrochemoreRiposta runs the 537th primitive across all configured rules, verifying strong-border validity, <= (3/2)*N comparisons, and brute-force oracle match equality.
- **`type CrochemoreRipostaRuleAudit`** — CrochemoreRipostaRuleAudit records exact prefix-period split metrics and comparison bounds per signature.
- **`type CrochemoreRipostaSpec`** — CrochemoreRipostaSpec configures an Apostolico-Crochemore / Crochemore-Riposta certification run.
  - `func PresetCrochemoreRipostaSpec(preset, scannerName string) CrochemoreRipostaSpec` — PresetCrochemoreRipostaSpec returns deterministic host LSM/AppArmor audit presets ("clean_apparmor_lsm_stream", "warn_cap_sys_admin_probe", "breach_kernel_module_load").
- **`type SignatureRule`** — SignatureRule defines a host LSM/AppArmor/audit byte signature certified by Crochemore-Riposta.

## Isolated Verification

```sh
cd primitives/crochemoreriposta && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
