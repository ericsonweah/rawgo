# `primitives/crochemoregalil` (`v0.1.0`)

Package crochemoregalil implements the Crochemore-Galil-Gąsieniec-Park-Rytter
(SIAM J. Comput. 23(6):1156-1172, 1994 / Inf. Comput. 138(2):113-129, 1997)
Constant-Space Small-Alphabet Six-Russian / Periodic-Prefix String Matcher
(569th standalone RawGo primitive).

Zero external or sibling RawGo dependencies. ScanInto performs zero heap allocations.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/crochemoregalil` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/crochemoregalil"
)

func main() {
	spec := crochemoregalil.PresetCrochemoreGalilSpec("", "standalone-showcase")
	report, err := crochemoregalil.CertifyCrochemoreGalil(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrochemoreGalilReport`** — CrochemoreGalilReport summarizes a certified Wave 87 (569th) constant-space Six-Russian scan.
  - `func CertifyCrochemoreGalil(spec CrochemoreGalilSpec) (*CrochemoreGalilReport, error)` — CertifyCrochemoreGalil executes and verifies a Crochemore-Galil (569th) Six-Russian scan.
  - `func CertifyHostLSMStream(preset string) (*CrochemoreGalilReport, error)` — CertifyHostLSMStream runs PresetCrochemoreGalilSpec and certifies the resulting stream.
- **`type CrochemoreGalilRuleStat`** — CrochemoreGalilRuleStat records per-signature Six-Russian & periodic-prefix invariants.
- **`type CrochemoreGalilSpec`** — CrochemoreGalilSpec configures a multi-signature Six-Russian constant-space host scan.
  - `func PresetCrochemoreGalilSpec(preset, scannerName string) CrochemoreGalilSpec` — PresetCrochemoreGalilSpec returns canonical deterministic presets for Wave 87 (569th).
- **`type Matcher`** — Matcher holds constant-space O(1) precomputed periodic-prefix, critical-factorization, and 2-bit Six-Russian block-signature invariants for a fixed byte pattern.
  - `func Compile(pattern []byte) (*Matcher, error)` — Compile constructs a constant-workspace Six-Russian + periodic-prefix Matcher.
  - `func (m *Matcher) CriticalSplit() int` — CriticalSplit returns the Crochemore-Perrin critical factorization index ell in [0..m-1].
  - `func (m *Matcher) Period() int` — Period returns the exact minimal period p of the compiled pattern.
  - `func (m *Matcher) ScanInto(text []byte, dst []int) (int, ScanStats)` — ScanInto finds all 0-based start offsets of m.pat in text, storing up to len(dst) offsets into dst while returning the total match count and deterministic ScanStats with 0 heap allocations.
- **`type ScanStats`** — ScanStats records deterministic comparison, block-skip, and workspace telemetry.
- **`type SignatureRule`** — SignatureRule configures a host LSM / io_uring / kprobe audit signature for Wave 87.

## Isolated Verification

```sh
cd primitives/crochemoregalil && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
