# `primitives/jarvismarch` (`v0.1.0`)

Package jarvismarch implements O(n*h) output-sensitive Jarvis March (Gift-Wrapping)
extreme-hull and support-hyperplane certification across dense multi-POP peering
latency-jitter telemetry clouds without sorting interior samples.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/jarvismarch` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/jarvismarch"
)

func main() {
	spec := jarvismarch.PresetJarvisMarchSpec("", "standalone-showcase")
	report, err := jarvismarch.CertifyJarvisMarchHull(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type JarvisMarchReport`** — JarvisMarchReport contains the machine-checkable Jarvis March O(n*h) gift-wrapping certificate.
  - `func CertifyJarvisMarchHull(spec JarvisMarchSpec) (*JarvisMarchReport, error)` — CertifyJarvisMarchHull executes O(n*h) output-sensitive gift-wrapping without sorting and certifies CCW support-hyperplane half-spaces and SLA bounds.
- **`type JarvisMarchSpec`** — JarvisMarchSpec defines a dense peering point cloud and outer SLA support caps.
  - `func PresetJarvisMarchSpec(preset, cloudName string) JarvisMarchSpec` — PresetJarvisMarchSpec returns deterministic 16-sample peering clouds with sparse outer hulls (h = 5 << n = 16).
- **`type JarvisSamplePoint`** — JarvisSamplePoint represents one peering telemetry observation (LatencyMS, JitterMS).
- **`type JarvisWrappedVertexItem`** — JarvisWrappedVertexItem captures one extreme vertex discovered along the CCW gift-wrap boundary.

## Isolated Verification

```sh
cd primitives/jarvismarch && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
