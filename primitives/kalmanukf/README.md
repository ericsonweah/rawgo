# `primitives/kalmanukf` (`v0.1.0`)

Package kalmanukf implements Simon J. Julier & Jeffrey K. Uhlmann's (1997, 2004)
Unscented Kalman Filter (UKF) via Deterministic 2n+1 Cholesky Sigma-Point Propagation
for nonlinear convex cloud FinOps spend & egress-knee state estimation without EKF bias.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kalmanukf` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kalmanukf"
)

func main() {
	spec := kalmanukf.PresetKalmanUKFSpec("", "standalone-showcase")
	report, err := kalmanukf.RunKalmanUKFEstimator(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KalmanUKFReport`** — KalmanUKFReport contains terminal UKF posterior mean/P95, EKF Jensen-bias gap, NIS consistency, and Cholesky SPD proof.
  - `func RunKalmanUKFEstimator(spec KalmanUKFSpec) (*KalmanUKFReport, error)` — RunKalmanUKFEstimator propagates 2n+1 Cholesky sigma points and compares UKF against linearized EKF.
- **`type KalmanUKFSpec`** — KalmanUKFSpec configures a 3-state (utilization, surcharge_eta, burn_usd) Unscented Kalman Filter run.
  - `func PresetKalmanUKFSpec(preset, estimatorName string) KalmanUKFSpec` — PresetKalmanUKFSpec returns one of three canonical nonlinear FinOps spend/load regimes.
- **`type UKFEpochEstimate`** — UKFEpochEstimate summarizes UKF vs EKF posterior spend and Normalized Innovation Squared (NIS) at epoch k.
- **`type UKFTelemetryStep`** — UKFTelemetryStep supplies exogenous utilization/surcharge drives and noisy 2D telemetry z_k = [u_obs, spend_obs].

## Isolated Verification

```sh
cd primitives/kalmanukf && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
