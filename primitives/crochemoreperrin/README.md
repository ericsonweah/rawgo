# `primitives/crochemoreperrin` (`v0.1.0`)

Package crochemoreperrin implements the Crochemore-Perrin (JACM 1991) Two-Way
Critical-Factorization O(1)-auxiliary-space linear-time string matcher and
release-stream certifier (480th standalone RawGo primitive).

Zero external or sibling RawGo dependencies (100% Go standard library).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/crochemoreperrin` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/crochemoreperrin"
)

func main() {
	spec := crochemoreperrin.PresetCrochemorePerrinSpec("", "standalone-showcase")
	report, err := crochemoreperrin.CertifyCrochemorePerrin(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrochemorePerrinReport`** — CrochemorePerrinReport summarizes a Crochemore-Perrin Two-Way certification proof (480th Milestone).
  - `func CertifyCrochemorePerrin(spec CrochemorePerrinSpec) (*CrochemorePerrinReport, error)` — CertifyCrochemorePerrin executes Crochemore-Perrin Two-Way stream certification and theorem verification.
- **`type CrochemorePerrinRule`** — CrochemorePerrinRule defines one release-stream signature certified via Two-Way critical factorization.
- **`type CrochemorePerrinRuleStat`** — CrochemorePerrinRuleStat records per-signature critical-factorization and comparison telemetry.
- **`type CrochemorePerrinSpec`** — CrochemorePerrinSpec configures a Crochemore-Perrin critical-factorization certification run.
  - `func PresetCrochemorePerrinSpec(preset, scannerName string) CrochemorePerrinSpec` — PresetCrochemorePerrinSpec returns deterministic release-stream certification presets.

## Exported Functions

- `func CriticalFactorization(pat []byte) (cut int, stride int, periodic bool)` — CriticalFactorization computes the Crochemore-Perrin critical cut index c in [0, m-1], stride period, and whether the left factor P[0:c] is a suffix of P[c:c+p] (periodic case).
- `func SearchTwoWay(text, pat []byte) (matches []int, comps int, cut int, localR int, globalP int, periodic bool)` — SearchTwoWay finds all occurrences of pat in text in O(N) time and O(1) auxiliary space, returning match starting indices, character comparisons, critical cut, local period, global period, and periodic flag.

## Isolated Verification

```sh
cd primitives/crochemoreperrin && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
