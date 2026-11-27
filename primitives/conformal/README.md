# `primitives/conformal` (`v0.1.0`)

Package conformal implements a zero-dependency Split & Gibbs-Candès Adaptive
Online Conformal Prediction (ACI) SLA-Envelope Verifier.

Given calibration nonconformity residuals s_i = |y_i - y_hat_i| and an online
evaluation stream, VerifyConformalSLAEnvelope computes finite-sample split
conformal prediction intervals with guaranteed marginal coverage >= 1 - alpha
under exchangeability, while dynamically updating alpha_t via ACI online
gradient steps to track non-stationary distribution shifts.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/conformal` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/conformal"
)

func main() {
	spec := conformal.PresetConformalSpec("", "standalone-showcase")
	report, err := conformal.VerifyConformalSLAEnvelope(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ConformalReport`** — ConformalReport summarizes finite-sample split conformal & ACI online tracking.
  - `func VerifyConformalSLAEnvelope(spec ConformalSpec) (*ConformalReport, error)` — VerifyConformalSLAEnvelope runs Split Conformal calibration + online Gibbs-Candès ACI.
- **`type ConformalSpec`** — ConformalSpec configures Split + Adaptive Conformal Inference SLA verification.
  - `func PresetConformalSpec(preset, streamName string) ConformalSpec` — PresetConformalSpec generates one of three deterministic tail-latency regimes.
- **`type ConformalWindowBand`** — ConformalWindowBand summarizes empirical coverage and interval width on a time segment.
- **`type LatencySample`** — LatencySample pairs a point forecast (ms) with realized P99 tail latency (ms).

## Isolated Verification

```sh
cd primitives/conformal && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
