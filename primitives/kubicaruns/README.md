# `primitives/kubicaruns` (`v0.1.0`)

Package kubicaruns implements M. Kubica, J. Radoszewski, W. Rytter & T. Waleń
(Inf. Process. Lett. 113(12):430-433, 2013) / Crochemore-Iliopoulos-Kubica-Radoszewski-Rytter-Waleń
& Bannai-I-Inenaga-Nakashima-Takeda-Tsuruta (SIAM J. Comput. 46(2):570-589, 2017)
Linear-Time Dual Lyndon-Root Tree (L_< union L_>) & Fraenkel-Simpson Distinct
Primitively-Rooted Squares (< 2N) Span Factorizer (579th standalone RawGo primitive).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kubicaruns` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kubicaruns"
)

func main() {
	spec := kubicaruns.PresetKubicaRunsSpec("", "standalone-showcase")
	report, err := kubicaruns.ScanKubicaRuns(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KubicaRunsReport`** — KubicaRunsReport summarizes a certified Wave 89 (579th) Dual Lyndon-Root & Distinct-Squares scan.
  - `func ScanKubicaRuns(spec KubicaRunsSpec) (*KubicaRunsReport, error)` — ScanKubicaRuns executes Wave 89 (579th) Dual Lyndon-Root & Fraenkel-Simpson Distinct-Squares certification.
- **`type KubicaRunsSpec`** — KubicaRunsSpec configures a Wave 89 (579th) Dual Lyndon-Root & Distinct-Squares scan.
  - `func PresetKubicaRunsSpec(preset, scannerName string) KubicaRunsSpec` — PresetKubicaRunsSpec returns canonical deterministic presets for Wave 89 (579th).
- **`type KubicaStreamAudit`** — KubicaStreamAudit records per-stream Dual Lyndon-Root, Bannai rho(N) < N, and Fraenkel-Simpson sigma(N) < 2N invariants.
- **`type TraceStream`** — TraceStream configures a symbolic observability span sequence.

## Isolated Verification

```sh
cd primitives/kubicaruns && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
