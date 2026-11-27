# `primitives/gasieniecgalil` (`v0.1.0`)

Package gasieniecgalil implements the Gąsieniec-Plandowski-Rytter
(J. Algorithms 21(2):371-381, 1996, "Constant-Space String Matching with Smaller Number of Comparisons")
& Galil-Seiferas (J. ACM 30(1):102-113, 1983, "Time-Space-Optimal String Matching")
Constant-Space k-Approximate Period Decomposition String Matcher
(573rd standalone RawGo primitive).

Zero external or sibling RawGo dependencies. ScanInto performs zero heap allocations.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gasieniecgalil` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gasieniecgalil"
)

func main() {
	spec := gasieniecgalil.PresetGasieniecGalilSpec("", "standalone-showcase")
	report, err := gasieniecgalil.CertifyGasieniecGalil(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GasieniecGalilReport`** — GasieniecGalilReport summarizes a certified Wave 88 (573rd) Gąsieniec-Plandowski-Rytter / Galil-Seiferas scan.
  - `func CertifyGasieniecGalil(spec GasieniecGalilSpec) (*GasieniecGalilReport, error)` — CertifyGasieniecGalil executes and verifies a Gąsieniec-Plandowski-Rytter / Galil-Seiferas (573rd) scan.
- **`type GasieniecGalilRuleStat`** — GasieniecGalilRuleStat records per-signature k-decomposition & comparison bounds.
- **`type GasieniecGalilSpec`** — GasieniecGalilSpec configures a Wave 88 (573rd) constant-space k-period decomposition scan.
  - `func PresetGasieniecGalilSpec(preset, scannerName string) GasieniecGalilSpec` — PresetGasieniecGalilSpec returns canonical deterministic presets for Wave 88 (573rd).
- **`type Matcher`** — Matcher holds O(1) constant-workspace Galil-Seiferas k-approximate decomposition P = u * v and Gąsieniec-Plandowski-Rytter right-then-left suffix invariants.
  - `func Compile(pattern []byte) (*Matcher, error)` — Compile constructs a constant-workspace Gąsieniec-Plandowski-Rytter & Galil-Seiferas Matcher.
  - `func (m *Matcher) DecompSplit() int` — DecompSplit returns the Galil-Seiferas k-approximate decomposition split s = |u| in P = u * v.
  - `func (m *Matcher) HeapWorkspaceBytes() int` — HeapWorkspaceBytes returns the dynamic heap workspace allocated per scan (strictly 0 bytes).
  - `func (m *Matcher) Period() int` — Period returns the exact minimal period p of the compiled pattern.
  - `func (m *Matcher) ScanInto(text []byte, dst []int) (int, ScanStats)` — ScanInto finds all 0-based start offsets of m.pat in text, writing up to len(dst) offsets into dst and returning the total match count plus deterministic ScanStats with 0 heap allocations.
- **`type ScanStats`** — ScanStats records deterministic comparison, prefix-memory, and workspace telemetry.
- **`type SignatureRule`** — SignatureRule configures a host kernel/namespace LSM signature for Wave 88 (573rd).

## Isolated Verification

```sh
cd primitives/gasieniecgalil && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
