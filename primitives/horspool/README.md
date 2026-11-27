# `primitives/horspool` (`v0.1.0`)

Package horspool implements R. Nigel Horspool's (1980, Software: Practice and
Experience 10(6):501-506) sublinear string matcher using a 256-entry last-byte
bad-character shift table with certified strictly-positive window progress.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/horspool` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/horspool"
)

func main() {
	spec := horspool.PresetHorspoolSpec("", "standalone-showcase")
	report, err := horspool.CertifyHorspool(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HorspoolReport`** — HorspoolReport summarizes a Boyer-Moore-Horspool sublinear stream certification proof.
  - `func CertifyHorspool(spec HorspoolSpec) (*HorspoolReport, error)` — CertifyHorspool executes Boyer-Moore-Horspool sublinear scanning and verifies shift safety.
- **`type HorspoolRuleStat`** — HorspoolRuleStat records per-signature Horspool skip efficiency and match counts.
- **`type HorspoolSignature`** — HorspoolSignature defines one release-frame or supervision signature scanned by Horspool.
- **`type HorspoolSpec`** — HorspoolSpec configures a Boyer-Moore-Horspool stream certification run.
  - `func PresetHorspoolSpec(preset, scannerName string) HorspoolSpec` — PresetHorspoolSpec returns one of three deterministic Boyer-Moore-Horspool stream scenarios.

## Isolated Verification

```sh
cd primitives/horspool && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
