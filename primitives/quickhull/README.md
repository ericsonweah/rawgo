# `primitives/quickhull` (`v0.1.0`)

Package `quickhull` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/quickhull`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/quickhull` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/quickhull"
)

func main() {
	spec := quickhull.PresetQuickhullSpec("", "standalone-showcase")
	report, err := quickhull.CertifyQuickhull(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type QuickhullExtremeVertex`** — QuickhullExtremeVertex records one counterclockwise extreme vertex discovered via Quickhull facet expansion.
- **`type QuickhullReport`** — QuickhullReport summarizes Barber-Dobkin-Huhdanpaa Quickhull farthest-point halfspace-partition certification.
  - `func CertifyQuickhull(spec QuickhullSpec) (*QuickhullReport, error)` — CertifyQuickhull executes Barber-Dobkin-Huhdanpaa Quickhull farthest-point halfspace-partition certification.
- **`type QuickhullSample`** — QuickhullSample represents one multi-POP peering observation (LatencyMS, JitterMS).
- **`type QuickhullSpec`** — QuickhullSpec configures Barber-Dobkin-Huhdanpaa Quickhull farthest-apex peering hull certification.
  - `func PresetQuickhullSpec(preset, name string) QuickhullSpec` — PresetQuickhullSpec returns deterministic 20-sample clouds for Barber-Dobkin-Huhdanpaa Quickhull certification.

## Isolated Verification

```sh
cd primitives/quickhull && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
