# `primitives/idrs` (`v0.1.0`)

Package `idrs` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/idrs`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/idrs` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/idrs"
)

func main() {
	spec := idrs.PresetIDRSSpec("", "standalone-showcase")
	report, err := idrs.ScanIDRS(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type IDRSReport`** — IDRSReport summarizes Sonneveld-van Gijzen IDR(s) short-recurrence non-symmetric solving.
  - `func ScanIDRS(spec IDRSSpec) (*IDRSReport, error)` — ScanIDRS executes the Sonneveld-van Gijzen IDR(s) short-recurrence non-symmetric Krylov solver.
- **`type IDRSSpec`** — IDRSSpec configures the Sonneveld-van Gijzen Induced Dimension Reduction IDR(s) non-symmetric Krylov solver.
  - `func PresetIDRSSpec(preset, name string) IDRSSpec` — PresetIDRSSpec returns deterministic 6x6 non-Hermitian conservation operators for IDR(s) solving.
- **`type IDRSVariableItem`** — IDRSVariableItem records one solved conservation state and skew intensity under IDR(s).

## Isolated Verification

```sh
cd primitives/idrs && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
