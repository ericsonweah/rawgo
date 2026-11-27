# `primitives/eprocess` (`v0.1.0`)

Package `eprocess` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/eprocess`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/eprocess` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/eprocess"
)

func main() {
	spec := eprocess.PresetEProcessSpec("", "standalone-showcase")
	report, err := eprocess.EvaluateMartingaleCanaryGate(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type EProcessReport`** — EProcessReport captures the anytime-valid Ville supermartingale trajectory and optional-stopping verdict.
  - `func EvaluateMartingaleCanaryGate(spec EProcessSpec) (*EProcessReport, error)` — EvaluateMartingaleCanaryGate runs the Shafer-Vovk-Ramdas predictable betting martingale E_t = prod_{k=1..t} (1 + lambda_k * (D_k - delta_0)) and applies Ville's maximal inequality.
- **`type EProcessSpec`** — EProcessSpec configures a Shafer-Vovk-Ramdas bounded-betting test martingale over canary telemetry.
  - `func PresetEProcessSpec(preset, canaryName string) EProcessSpec` — PresetEProcessSpec returns deterministic continuous-peeking canary telemetry streams.
- **`type MartingaleCheckpoint`** — MartingaleCheckpoint summarizes sequential wealth E_t and Ville p-value at peek checkpoints.

## Isolated Verification

```sh
cd primitives/eprocess && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
