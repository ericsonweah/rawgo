# `primitives/kirkpatrickseidel` (`v0.1.0`)

Package `kirkpatrickseidel` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel"
)

func main() {
	spec := kirkpatrickseidel.PresetKirkpatrickSeidelSpec("", "standalone-showcase")
	report, err := kirkpatrickseidel.CertifyKirkpatrickSeidel(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KSExtremeVertexItem`** — KSExtremeVertexItem records one extreme counterclockwise vertex assembled from upper and lower bridges.
- **`type KSPeeringSample`** — KSPeeringSample represents one multi-POP peering observation (LatencyMS, JitterMS).
- **`type KirkpatrickSeidelReport`** — KirkpatrickSeidelReport summarizes Kirkpatrick-Seidel O(n log h) prune-and-search bridge hull certification.
  - `func CertifyKirkpatrickSeidel(spec KirkpatrickSeidelSpec) (*KirkpatrickSeidelReport, error)` — CertifyKirkpatrickSeidel executes Kirkpatrick-Seidel O(n log h) marriage-before-conquest bridge hull certification.
- **`type KirkpatrickSeidelSpec`** — KirkpatrickSeidelSpec configures Kirkpatrick-Seidel "Marriage-Before-Conquest" O(n log h) bridge hull certification.
  - `func PresetKirkpatrickSeidelSpec(preset, name string) KirkpatrickSeidelSpec` — PresetKirkpatrickSeidelSpec returns deterministic 20-sample clouds for Kirkpatrick-Seidel O(n log h) bridge hull certification.

## Isolated Verification

```sh
cd primitives/kirkpatrickseidel && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
