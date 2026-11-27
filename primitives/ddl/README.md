# `primitives/ddl` (`v0.1.0`)

Package ddl implements Platzer's Differential Dynamic Logic (dL) hybrid program
safety verification ([alpha]phi), symbolic Lie-derivative barrier certificates,
and validated RK4 + remainder enclosure over coupled discrete-continuous systems.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/ddl` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/ddl"
)

func main() {
	report, err := ddl.VerifyHybridThermalPowerSafety(ddl.HybridThermalSafetySpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HybridSafetyProofReport`** — HybridSafetyProofReport summarizes Differential Dynamic Logic invariant & barrier verification.
  - `func VerifyHybridThermalPowerSafety(spec HybridThermalSafetySpec) (*HybridSafetyProofReport, error)` — VerifyHybridThermalPowerSafety proves or refutes [(alpha_ctrl ; {T' = f(T,P), t' = 1 & t <= tau})*](T <= T_crit & P <= P_max) using dL loop-induction, Lie-derivative barrier certificates, and validated RK4 reachability tubes.
- **`type HybridThermalSafetySpec`** — HybridThermalSafetySpec configures a Differential Dynamic Logic (dL) safety proof for a discrete DVFS/power-capping controller coupled with a continuous thermal/power ODE plant.
- **`type ProofSequentObligation`** — ProofSequentObligation documents one dL sequent calculus obligation in [(ctrl ; plant)*]Safe.
- **`type TrajectorySample`** — TrajectorySample records one continuous-time RK4 + interval-enclosure plant sample.

## Isolated Verification

```sh
cd primitives/ddl && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
