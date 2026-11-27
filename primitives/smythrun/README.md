# `primitives/smythrun` (`v0.1.0`)

Package smythrun implements the 535th standalone RawGo primitive:
R. Kolpakov & G. Kucherov (Journal of Discrete Algorithms 1(1):159-186, 2000),
M. Crochemore, L. Ilie & W. F. Smyth (Theoretical Computer Science 409(3):
568-577, 2008), and H. Bannai, T. I, S. Inenaga, Y. Nakashima, M. Takeda &
K. Tsuruta (SIAM Journal on Computing 46(5):1501-1514, 2017, "The 'Runs'
Theorem") dual-order Longest-Lyndon-Factor + bidirectional LCP maximal
periodic runs (i, j, p) scanner proving the Runs Theorem bound rho(N) < N
and exponent-sum bound Sigma(e) < 3*N across observability trace streams.

Zero third-party dependencies. Zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/smythrun` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/smythrun"
)

func main() {
	spec := smythrun.PresetSmythRunSpec("", "standalone-showcase")
	report, err := smythrun.ScanSmythRun(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MaximalRun`** — MaximalRun represents a left- and right-maximal periodic factor S[Start..End] with smallest (primitive) period PeriodP and rational exponent Length / PeriodP >= 2.0.
  - `func BruteForceMaximalRuns(s []byte) []MaximalRun` — BruteForceMaximalRuns enumerates all maximal periodic runs directly in O(N^3) for oracle cross-checking.
  - `func ComputeMaximalRuns(s []byte) ([]MaximalRun, int)` — ComputeMaximalRuns executes Bannai-I-Inenaga-Nakashima-Takeda-Tsuruta (2017) dual-order Longest-Lyndon-Factor + O(1) bidirectional LCP extension to extract all maximal periodic runs (i, j, p), returning sorted runs and Lyndon roots evaluated.
- **`type SmythRunReport`** — SmythRunReport is the auditable mathematical proof artifact for the 535th primitive.
  - `func ScanSmythRun(spec SmythRunSpec) (*SmythRunReport, error)` — ScanSmythRun executes Lyndon-root maximal runs analysis across all trace streams, certifying rho(N) < N, Sigma(e) < 3*N, and brute-force oracle parity (for N <= 1024).
- **`type SmythRunSpec`** — SmythRunSpec configures a multi-stream Lyndon-root maximal runs scan.
  - `func PresetSmythRunSpec(preset, scannerName string) SmythRunSpec` — PresetSmythRunSpec returns deterministic presets ("clean_aperiodic_span_trace", "warn_retry_run_echo", "storm_runaway_lyndon_cascade") for RawGo & MVC.
- **`type SmythRunStreamAudit`** — SmythRunStreamAudit summarizes maximal-run invariants on a single trace stream.
- **`type TraceStreamSpec`** — TraceStreamSpec configures a trace stream audited for maximal periodic runs.

## Isolated Verification

```sh
cd primitives/smythrun && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
