# `primitives/waldsequential` (`v0.1.0`)

Package waldsequential implements Abraham Wald's (1945) Exact Sequential Probability
Ratio Test (SPRT) paired with Robbins's (1970) Beta-Binomial Mixture e-Process for
anytime-valid, minimal-sample canary error-rate promotion and rollback gating.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/waldsequential` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/waldsequential"
)

func main() {
	spec := waldsequential.PresetWaldSPRTSpec("", "standalone-showcase")
	report, err := waldsequential.EvaluateWaldSPRT(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SPRTWindowCheckpoint`** — SPRTWindowCheckpoint records cumulative LLR Lambda_t, mixture e-value M_t, and boundary state at window t.
- **`type WaldSPRTReport`** — WaldSPRTReport contains Wald stopping thresholds (B, A), hitting time, sample savings vs fixed-N, and Ville e-value proof.
  - `func EvaluateWaldSPRT(spec WaldSPRTSpec) (*WaldSPRTReport, error)` — EvaluateWaldSPRT executes exact Wald log-likelihood ratio sequential testing and Beta-Binomial e-process auditing.
- **`type WaldSPRTSpec`** — WaldSPRTSpec configures a sequential canary hypothesis test H0: p = p0 vs H1: p = p1.
  - `func PresetWaldSPRTSpec(preset, canaryName string) WaldSPRTSpec` — PresetWaldSPRTSpec returns one of three canonical sequential canary error-rate streams.

## Isolated Verification

```sh
cd primitives/waldsequential && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
