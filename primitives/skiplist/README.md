# `primitives/skiplist` (`v0.1.0`)

Package skiplist implements William Pugh's (1990, CACM 33(6):668-676)
multi-level SkipList with express-lane forward pointers and certified O(log N)
pointer-hop lookup verification for inter-POP routing tables.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/skiplist` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/skiplist"
)

func main() {
	spec := skiplist.PresetSkipListSpec("", "standalone-showcase")
	report, err := skiplist.CertifySkipList(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SkipExpressNode`** — SkipExpressNode summarizes a high-tower express-lane node in the SkipList.
- **`type SkipListReport`** — SkipListReport summarizes a Pugh SkipList express-lane & tower-hierarchy proof.
  - `func CertifySkipList(spec SkipListSpec) (*SkipListReport, error)` — CertifySkipList builds Pugh's multi-level SkipList and verifies express-lane O(log N) search paths.
- **`type SkipListSpec`** — SkipListSpec configures a Pugh multi-level SkipList certification run.
  - `func PresetSkipListSpec(preset, tableName string) SkipListSpec` — PresetSkipListSpec returns one of three deterministic Pugh SkipList routing tables.
- **`type SkipRouteEntry`** — SkipRouteEntry defines one route key and optional explicit tower height.

## Isolated Verification

```sh
cd primitives/skiplist && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
