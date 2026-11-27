# `primitives/pagerank` (`v0.1.0`)

Package `pagerank` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/pagerank`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/pagerank` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/pagerank"
)

func main() {
	spec := pagerank.PresetPageRankSpec("", "standalone-showcase")
	report, err := pagerank.AuditPageRankCentrality(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DirectedCallEdge`** — DirectedCallEdge represents weighted RPC traffic from FromService -> ToService.
- **`type NodeCentralityItem`** — NodeCentralityItem reports stationary PageRank mass and structural degree metadata for one service.
- **`type PageRankReport`** — PageRankReport captures Perron-Frobenius stationary & spectral damping audit certificates.
  - `func AuditPageRankCentrality(spec PageRankSpec) (*PageRankReport, error)` — AuditPageRankCentrality computes stationary PageRank centrality and Perron-Frobenius spectral damping certificates.
- **`type PageRankSpec`** — PageRankSpec configures Brin-Page power iteration & Perron-Frobenius spectral damping centrality analysis.
  - `func PresetPageRankSpec(preset, meshName string) PageRankSpec` — PresetPageRankSpec returns deterministic service-mesh PageRank centrality presets.

## Isolated Verification

```sh
cd primitives/pagerank && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
