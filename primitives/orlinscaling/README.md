# `primitives/orlinscaling` (`v0.1.0`)

Package orlinscaling implements J. B. Orlin's (Operations Research 41(2):338-350, 1993,
"A Faster Strongly Polynomial Minimum Cost Flow Algorithm" / Ahuja-Magnanti-Orlin Capacity
& Excess Scaling) Strongly-Polynomial Delta-Scaling Abundant-Arc Contraction & Minimum-Cut
Certifier (582nd standalone RawGo primitive).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/orlinscaling` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/orlinscaling"
)

func main() {
	spec := orlinscaling.PresetOrlinScalingSpec("", "standalone-showcase")
	report, err := orlinscaling.CertifyOrlinScaling(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrossingCutArc`** — CrossingCutArc describes a saturated forward arc crossing the certified minimum (S, T) cut.
- **`type DirectedArc`** — DirectedArc specifies a directed capacitated link in Gbps.
- **`type OrlinScalingReport`** — OrlinScalingReport summarizes an Orlin (582nd) Delta-Scaling & Abundant-Arc min-cut proof.
  - `func CertifyOrlinScaling(spec OrlinScalingSpec) (*OrlinScalingReport, error)` — CertifyOrlinScaling executes Wave 90 (582nd) Orlin Delta-Scaling & Abundant-Arc Contraction certification.
- **`type OrlinScalingSpec`** — OrlinScalingSpec configures a Wave 90 (582nd) Delta-Scaling & Abundant-Arc certification.
  - `func PresetOrlinScalingSpec(preset, topologyName string) OrlinScalingSpec` — PresetOrlinScalingSpec returns canonical deterministic presets for Wave 90 (582nd).

## Isolated Verification

```sh
cd primitives/orlinscaling && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
