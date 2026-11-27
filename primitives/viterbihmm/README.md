# `primitives/viterbihmm` (`v0.1.0`)

Package viterbihmm implements Andrew J. Viterbi's (1967) Log-Domain Max-Sum MAP
Sequence Decoder paired with Rabiner's (1989) Forward-Backward (alpha, beta, gamma)
Posterior Smoother for decoding latent infrastructure degradation regimes from noisy telemetry.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/viterbihmm` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/viterbihmm"
)

func main() {
	spec := viterbihmm.PresetViterbiHMMSpec("", "standalone-showcase")
	report, err := viterbihmm.DecodeViterbiHMM(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DecodedEpochItem`** — DecodedEpochItem summarizes one telemetry epoch's observation, Viterbi MAP state, and Forward-Backward smoothed posterior.
- **`type StateOccupancyItem`** — StateOccupancyItem summarizes fraction of epochs decoded into each latent state and terminal posterior gamma_T(i).
- **`type ViterbiHMMReport`** — ViterbiHMMReport contains log-evidence, Viterbi MAP trajectory, Forward-Backward posteriors, and regime verdict.
  - `func DecodeViterbiHMM(spec ViterbiHMMSpec) (*ViterbiHMMReport, error)` — DecodeViterbiHMM executes exact log-domain Viterbi MAP decoding and Forward-Backward posterior smoothing.
- **`type ViterbiHMMSpec`** — ViterbiHMMSpec configures a discrete-time Hidden Markov Model sequence decode.
  - `func PresetViterbiHMMSpec(preset, streamName string) ViterbiHMMSpec` — PresetViterbiHMMSpec returns one of three canonical 4-state telemetry HMM regimes.

## Isolated Verification

```sh
cd primitives/viterbihmm && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
