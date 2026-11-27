# `primitives/illinoisroot` (`v0.1.0`)

Package illinoisroot implements Dowell & Jarratt's (1971, BIT 11:168-174)
Illinois 1/2-ordinate-retention Regula Falsi root-finding optimizer, eliminating
one-sided endpoint pinning on convex cloud tariff curves while preserving strict
sign-opposite brackets [a_k, b_k] with superlinear efficiency index 3^(1/3) ~ 1.442.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/illinoisroot` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/illinoisroot"
)

func main() {
	spec := illinoisroot.PresetIllinoisRootSpec("", "standalone-showcase")
	report, err := illinoisroot.SolveIllinoisRootTariff(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type IllinoisPoolResult`** — IllinoisPoolResult records one pool's Illinois 1/2-retention clearing root vs plain Regula Falsi.
- **`type IllinoisPoolSpec`** — IllinoisPoolSpec defines one regional commitment pool's convex marginal tariff equation.
- **`type IllinoisRootReport`** — IllinoisRootReport summarizes a Dowell-Jarratt Illinois anti-stagnation tariff plan.
  - `func SolveIllinoisRootTariff(spec IllinoisRootSpec) (*IllinoisRootReport, error)` — SolveIllinoisRootTariff executes Dowell-Jarratt Illinois 1/2-retention clearing vs plain Regula Falsi.
- **`type IllinoisRootSpec`** — IllinoisRootSpec configures a multi-pool Dowell-Jarratt Illinois tariff optimization run.
  - `func PresetIllinoisRootSpec(preset, solverName string) IllinoisRootSpec` — PresetIllinoisRootSpec returns one of three deterministic 4-pool convex commitment portfolios.

## Isolated Verification

```sh
cd primitives/illinoisroot && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
