# `primitives/matrixprofile` (`v0.1.0`)

Package matrixprofile implements the STOMP (Scalable Time series Ordered-search Matrix Profile)
and Cooley-Tukey FFT MASS sliding dot-product algorithms for exact z-normalized
subsequence motif and discord anomaly discovery.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/matrixprofile` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/matrixprofile"
)

func main() {
	report, err := matrixprofile.AnalyzeLatencyWaveformMatrixProfile(matrixprofile.MatrixProfileAnomalySpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MatrixProfileAnomalyReport`** — MatrixProfileAnomalyReport summarizes STOMP discord/motif discovery and amplitude-masking evidence.
  - `func AnalyzeLatencyWaveformMatrixProfile(spec MatrixProfileAnomalySpec) (*MatrixProfileAnomalyReport, error)` — AnalyzeLatencyWaveformMatrixProfile synthesizes or inspects an edge p95 latency waveform (n=192 samples) and runs FFT-MASS + STOMP to isolate unprecedented shape discords invisible to static amplitude thresholds.
- **`type MatrixProfileAnomalySpec`** — MatrixProfileAnomalySpec configures STOMP subsequence motif & discord detection over latency waveforms.
- **`type MatrixProfileResult`** — MatrixProfileResult contains the full z-normalized Matrix Profile P and index I.
  - `func ComputeSTOMP(series []float64, m int) (*MatrixProfileResult, error)` — ComputeSTOMP computes the exact self-join Matrix Profile for series with subsequence window m using FFT MASS initialization + O(1) STOMP diagonal recurrence, and cross-checks accuracy.
- **`type SubsequenceMatch`** — SubsequenceMatch describes a discovered top discord (shape anomaly) or motif (recurring pattern).

## Isolated Verification

```sh
cd primitives/matrixprofile && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
