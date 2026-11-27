# `primitives/colussigalil` (`v0.1.0`)

Package colussigalil implements the 533rd standalone RawGo primitive:
L. Colussi (Journal of Algorithms 12(2):163-189, 1991, "Correctness and
Efficiency of Pattern Matching Algorithms") and Z. Galil & R. Giancarlo
(SIAM Journal on Computing 21(3):407-437, 1992, "On the Exact Complexity
of String Matching: Upper Bounds") partitioned nohole/hole string-matching
certifier achieving tight <= (4/3)*N character equality comparisons in the
pure 2-way comparison model with zero auxiliary heap allocations during scan.

Zero third-party dependencies. Zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/colussigalil` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/colussigalil"
)

func main() {
	spec := colussigalil.PresetColussiGalilSpec("", "standalone-showcase")
	report, err := colussigalil.CertifyColussiGalil(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ColussiGalilReport`** — ColussiGalilReport is the auditable mathematical proof artifact for the 533rd primitive.
  - `func CertifyColussiGalil(spec ColussiGalilSpec) (*ColussiGalilReport, error)` — CertifyColussiGalil runs Colussi (1991) + Galil-Giancarlo (1992) across all configured signatures, proving bijection validity, <= (4/3)*N comparisons, and brute-force oracle parity.
- **`type ColussiGalilRuleAudit`** — ColussiGalilRuleAudit records exact Colussi partition metrics and comparison bounds per signature.
- **`type ColussiGalilSpec`** — ColussiGalilSpec configures a Colussi (1991) + Galil-Giancarlo (1992) certification run.
  - `func PresetColussiGalilSpec(preset, scannerName string) ColussiGalilSpec` — PresetColussiGalilSpec returns deterministic presets ("clean_seccomp_bpf_audit", "warn_ptrace_drift_audit", "breach_compromised_syscall_audit") for RawGo & MVC.
- **`type CompiledPattern`** — CompiledPattern holds Colussi's nohole/hole partition and witness shift metadata.
  - `func Compile(pattern []byte) (*CompiledPattern, error)` — Compile builds the Colussi (1991) / Galil-Giancarlo (1992) partitioned pattern structure.
  - `func (cp *CompiledPattern) Scan(text []byte) (matches []int, comps int, alignments int, witnessSkips int)` — Scan executes the Colussi (1991) + Galil-Giancarlo (1992) exact-complexity scanner in the pure 2-way character equality comparison model (`text[pos] == pat[i]` boolean oracle only). Returns match start offsets, byte comparison count, alignments visited, and witness skips.
  - `func (cp *CompiledPattern) VerifyPartitionBijection() bool` — VerifyPartitionBijection checks that orderH is a true bijection of {0..m-1} with strictly ascending noholes followed by strictly descending holes.
- **`type SignatureRule`** — SignatureRule defines a host syscall/seccomp byte signature audited by Colussi-Galil.

## Isolated Verification

```sh
cd primitives/colussigalil && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
