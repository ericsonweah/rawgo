# `primitives/crochemoreiliopoulos` (`v0.1.0`)

Package crochemoreiliopoulos implements Crochemore, Iliopoulos, Kubica,
Radoszewski, Rytter & Walen's Lyndon-Root Maximal Runs & Cubic-Runs (< N/2)
Certifier (559th standalone RawGo primitive, zero external/sibling
dependencies), grounded in M. Crochemore, C. S. Iliopoulos, M. Kubica,
J. Radoszewski, W. Rytter & T. Walen (Theoretical Computer Science
521:29-41, 2014 — "The Maximal Number of Cubic Runs in a Word").

Computes longest Lyndon prefixes at every position under both < and >
alphabet orders via monotone suffix stacks, extends each Lyndon root left/right
via LCP queries to enumerate all maximal runs (b, e, p) (e-b+1 >= 2p) and all
cubic runs (e-b+1 >= 3p), and certifies:
 1. Runs Theorem: rho(N) < N and sum(e_r) < 3*N.
 2. Cubic Runs Theorem (Crochemore et al., TCS 2014): rho_cubic(N) <= N/2
    (strictly < N/2 for N >= 2).
 3. 100% set equality against an independent brute-force maximal-run oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/crochemoreiliopoulos` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/crochemoreiliopoulos"
)

func main() {
	spec := crochemoreiliopoulos.PresetCrochemoreIliopoulosSpec("", "standalone-showcase")
	report, err := crochemoreiliopoulos.ScanCrochemoreIliopoulos(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrochemoreIliopoulosReport`** — CrochemoreIliopoulosReport is the immutable SHA-256 certificate returned by ScanCrochemoreIliopoulos.
  - `func ScanCrochemoreIliopoulos(spec CrochemoreIliopoulosSpec) (*CrochemoreIliopoulosReport, error)` — ScanCrochemoreIliopoulos audits observability span trace streams for maximal & cubic runs.
- **`type CrochemoreIliopoulosSpec`** — CrochemoreIliopoulosSpec configures a Lyndon-root maximal & cubic runs scan.
  - `func PresetCrochemoreIliopoulosSpec(preset, scannerName string) CrochemoreIliopoulosSpec` — PresetCrochemoreIliopoulosSpec returns deterministic Wave 84 trace suites for Crochemore et al. (559th).
- **`type CrochemoreIliopoulosStreamAudit`** — CrochemoreIliopoulosStreamAudit stores per-stream maximal & cubic run invariants.
- **`type MaximalRun`** — MaximalRun represents a maximal periodicity w[Start .. End] with minimal period Period.
  - `func BruteForceMaximalRunsOracle(s string) []MaximalRun` — BruteForceMaximalRunsOracle enumerates all maximal runs independently for 100% set-equality verification.
  - `func EnumerateLyndonMaximalRuns(s string) (runs []MaximalRun, seedsEvaluated int)` — EnumerateLyndonMaximalRuns discovers all maximal runs (and marks cubic runs with length >= 3*p) from both Lyndon-prefix tables (Bannai et al. / Crochemore et al.).
- **`type TraceStreamSpec`** — TraceStreamSpec configures one observability span trace word to audit.

## Isolated Verification

```sh
cd primitives/crochemoreiliopoulos && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
