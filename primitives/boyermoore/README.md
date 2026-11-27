# `primitives/boyermoore` (`v0.1.0`)

Package boyermoore implements Boyer & Moore's (1977, CACM 20(10):762-772)
right-to-left sublinear string scanner combining Bad-Character and Strong
Good-Suffix shift tables with Galil's (1979) linear-time prefix guard.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/boyermoore` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/boyermoore"
)

func main() {
	spec := boyermoore.PresetBoyerMooreSpec("", "standalone-showcase")
	report, err := boyermoore.ScanBoyerMoore(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AnomalySignature`** — AnomalySignature defines one telemetry signature scanned via Boyer-Moore.
- **`type BoyerMooreReport`** — BoyerMooreReport summarizes a Boyer-Moore Bad-Character & Strong Good-Suffix scan.
  - `func ScanBoyerMoore(spec BoyerMooreSpec) (*BoyerMooreReport, error)` — ScanBoyerMoore executes right-to-left Boyer-Moore scanning with Galil prefix guard and naive oracle verification.
- **`type BoyerMooreRuleStat`** — BoyerMooreRuleStat summarizes per-signature Boyer-Moore sublinear skip efficiency.
- **`type BoyerMooreSpec`** — BoyerMooreSpec configures a Boyer-Moore sublinear payload anomaly scan.
  - `func PresetBoyerMooreSpec(preset, scannerName string) BoyerMooreSpec` — PresetBoyerMooreSpec returns one of three deterministic Boyer-Moore observability payloads.

## Isolated Verification

```sh
cd primitives/boyermoore && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
