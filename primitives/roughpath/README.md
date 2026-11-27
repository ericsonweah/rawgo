# `primitives/roughpath` (`v0.1.0`)

Package roughpath implements a zero-dependency Rough-Path Signature &
Log-Signature Stream Anomaly Verifier based on Lyons' Rough Path Theory.

For a 3-channel telemetry path X = (latency, queue, errors), it computes the
exact Level-3 truncated path signature S^{<=3}(X) via Chen's multiplicative
identity in the truncated tensor algebra T^{(3)}(R^3), extracts the exact
antisymmetric Level-2 Lévy area matrix A_{ij} = (S^{(2)}_{ij} - S^{(2)}_{ji})/2
quantifying lead-lag causal ordering, validates reparameterization invariance
under nonlinear monotonic time warping, and scores signature distance against
a stationary reference stream.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/roughpath` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/roughpath"
)

func main() {
	spec := roughpath.PresetSignatureSpec("", "standalone-showcase", 1.0)
	report, err := roughpath.VerifyRoughPathSignature(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SignatureReport`** — SignatureReport summarizes Chen's identity path signature & Lévy-area anomaly results.
  - `func VerifyRoughPathSignature(spec SignatureSpec) (*SignatureReport, error)` — VerifyRoughPathSignature computes exact Level-3 Chen path signatures, Lévy areas, time-warp invariance residuals, and classifies multi-channel regimes.
- **`type SignatureSpec`** — SignatureSpec configures a rough-path tensor signature anomaly scan.
  - `func PresetSignatureSpec(preset, label string, customRegimeCap float64) SignatureSpec` — PresetSignatureSpec constructs one of three canonical multi-channel telemetry regimes.
- **`type StreamPoint`** — StreamPoint is one 3-channel normalized telemetry sample (Latency, Queue, Errors).
- **`type TensorSignatureTerm`** — TensorSignatureTerm exposes one named component of the truncated signature / log-signature.

## Isolated Verification

```sh
cd primitives/roughpath && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
