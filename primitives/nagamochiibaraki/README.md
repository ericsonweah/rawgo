# `primitives/nagamochiibaraki` (`v0.1.0`)

Package nagamochiibaraki implements the Nagamochi-Ibaraki (1992) sparse k-connectivity
forest certificate and Maximum-Adjacency (MA) Ordering global minimum cut primitive
("Computing edge-connectivity in multigraphs and capacitated graphs", Algorithmica
7(1-6):583-596, 1992), certifying global edge-connectivity without s-t max-flow calls.

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/nagamochiibaraki` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/nagamochiibaraki"
)

func main() {
	spec := nagamochiibaraki.PresetNagamochiIbarakiSpec("", "standalone-showcase")
	report, err := nagamochiibaraki.CertifyNagamochiIbaraki(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CutCrossEdge`** — CutCrossEdge identifies an original undirected link crossing the certified global min-cut.
- **`type EdgeSpec`** — EdgeSpec defines an undirected capacitated link between two backbone nodes.
- **`type MAPhaseAudit`** — MAPhaseAudit records one Maximum-Adjacency Ordering contraction phase.
- **`type NagamochiIbarakiReport`** — NagamochiIbarakiReport holds the proof and diagnostics for Nagamochi-Ibaraki (1992).
  - `func CertifyNagamochiIbaraki(spec NagamochiIbarakiSpec) (*NagamochiIbarakiReport, error)` — CertifyNagamochiIbaraki executes Nagamochi-Ibaraki (1992) MA-ordering global min-cut and sparse k-connectivity certificate verification.
- **`type NagamochiIbarakiSpec`** — NagamochiIbarakiSpec configures a Nagamochi-Ibaraki (1992) global min-cut certification.
  - `func PresetNagamochiIbarakiSpec(preset, topologyName string) NagamochiIbarakiSpec` — PresetNagamochiIbarakiSpec returns deterministic presets for resilient, margin-warn, and partition-risk topologies.

## Isolated Verification

```sh
cd primitives/nagamochiibaraki && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
