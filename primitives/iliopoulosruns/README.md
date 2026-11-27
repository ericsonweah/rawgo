# `primitives/iliopoulosruns` (`v0.1.0`)

Package iliopoulosruns implements the Crochemore-Iliopoulos-Kubica-Radoszewski-Rytter-Waleń
(J. Discrete Algorithms 25:14-21, 2014 / Theoret. Comput. Sci. 412(27):2931-2941, 2011)
Three-Squares Lemma (|u1| + |u2| <= |u3|) & Prefix-Normal Maximal Runs Factorizer
(571st standalone RawGo primitive).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/iliopoulosruns` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/iliopoulosruns"
)

func main() {
	spec := iliopoulosruns.PresetIliopoulosRunsSpec("", "standalone-showcase")
	report, err := iliopoulosruns.ScanIliopoulosRuns(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type IliopoulosRunsReport`** — IliopoulosRunsReport summarizes a certified Wave 87 (571st) Three-Squares & Prefix-Normal Runs scan.
  - `func CertifySpanThreeSquares(preset string) (*IliopoulosRunsReport, error)` — CertifySpanThreeSquares scans a preset trace suite using IliopoulosRuns (571st).
  - `func ScanIliopoulosRuns(spec IliopoulosRunsSpec) (*IliopoulosRunsReport, error)` — ScanIliopoulosRuns executes the Three-Squares & Prefix-Normal Runs certifier (571st).
- **`type IliopoulosRunsSpec`** — IliopoulosRunsSpec configures a Wave 87 (571st) Three-Squares & Prefix-Normal Runs scan.
  - `func PresetIliopoulosRunsSpec(preset, scannerName string) IliopoulosRunsSpec` — PresetIliopoulosRunsSpec returns canonical deterministic presets for Wave 87 (571st).
- **`type IliopoulosStreamAudit`** — IliopoulosStreamAudit records per-stream Three-Squares, Prefix-Normal, and Maximal-Runs invariants.
- **`type TraceStream`** — TraceStream configures a symbolic observability span sequence.

## Isolated Verification

```sh
cd primitives/iliopoulosruns && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
