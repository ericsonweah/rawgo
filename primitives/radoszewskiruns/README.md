# `primitives/radoszewskiruns` (`v0.1.0`)

Package radoszewskiruns implements J. Radoszewski & W. Rytter's Internal-Periodicity
& Crochemore-Iliopoulos-Kubica-Radoszewski-Rytter-Waleń (Inf. Process. Lett. 110(17):754-758, 2010,
"On the Maximal Number of Cubic Runs in a String") Bounded Cubic-Run (rho_3(N) < N/2)
& Internal-Pattern Arithmetic-Progression Span Factorizer (575th standalone RawGo primitive).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/radoszewskiruns` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/radoszewskiruns"
)

func main() {
	spec := radoszewskiruns.PresetRadoszewskiRunsSpec("", "standalone-showcase")
	report, err := radoszewskiruns.ScanRadoszewskiRuns(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type RadoszewskiRunsReport`** — RadoszewskiRunsReport summarizes a certified Wave 88 (575th) Cubic-Runs & Internal-Periodicity scan.
  - `func CertifyPreset(preset string) (*RadoszewskiRunsReport, error)` — CertifyPreset runs ScanRadoszewskiRuns on the named canonical preset.
  - `func ScanRadoszewskiRuns(spec RadoszewskiRunsSpec) (*RadoszewskiRunsReport, error)` — ScanRadoszewskiRuns executes and certifies a Wave 88 (575th) Cubic-Runs & Internal-Periodicity scan.
- **`type RadoszewskiRunsSpec`** — RadoszewskiRunsSpec configures a Wave 88 (575th) Cubic-Runs & Internal-Periodicity scan.
  - `func PresetRadoszewskiRunsSpec(preset, scannerName string) RadoszewskiRunsSpec` — PresetRadoszewskiRunsSpec returns canonical deterministic presets for Wave 88 (575th).
- **`type RadoszewskiStreamAudit`** — RadoszewskiStreamAudit records per-stream Cubic-Run (rho_3(N) < N/2) and Internal-Periodicity invariants.
- **`type TraceStream`** — TraceStream configures a symbolic observability span sequence.

## Exported Functions

- `func VerifyWordCubicAndInternalInvariants(w []byte) (runsCnt, cubicCnt int, cubicHalfNOK, runsNOK, apOK, oracleOK bool)` — VerifyWordCubicAndInternalInvariants runs full mathematical verification on an arbitrary byte word.

## Isolated Verification

```sh
cd primitives/radoszewskiruns && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
