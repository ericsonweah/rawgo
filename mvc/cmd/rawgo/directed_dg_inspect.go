package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"

	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
)

func cmdDirectedDGInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("directed-dg-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Gentzen v0.7.0 Directed HoTT + AbsInterp v0.2.0 Octagon + Buchi v0.2.0 LTL + DG v0.2.0 Nodal LGL HLLC/TVB + Parareal v0.2.0 MGRIT self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "directed-dg-inspect: pass --self-test to run Directed HoTT + Octagon + Buchi + Nodal DG + MGRIT certification")
		return 2
	}

	ctx := context.Background()

	dhott, err := gentzen.VerifyDirectedHoTTSuite()
	if err != nil || !dhott.AllChecksPassed {
		fmt.Fprintf(stderr, "directed-dg-inspect FAILED VerifyDirectedHoTTSuite: %v\n", err)
		return 1
	}

	octRep, err := absinterp.VerifyConservationLoopOctagon(1000, 10, 25)
	if err != nil || !octRep.OctagonConservationCertified || !octRep.OctagonAccountBoundsCertified {
		fmt.Fprintf(stderr, "directed-dg-inspect FAILED VerifyConservationLoopOctagon: %v\n", err)
		return 1
	}

	buchiRep, err := buchi.VerifySettlementLivenessSuite()
	if err != nil || !buchiRep.AllChecksPassed || buchiRep.UnfairStarvationLasso == nil {
		fmt.Fprintf(stderr, "directed-dg-inspect FAILED VerifySettlementLivenessSuite: %v\n", err)
		return 1
	}

	sciRep, err := scicomppack.RunNodalDGAndMGRITPipeline(ctx)
	if err != nil || !sciRep.AllVerified {
		fmt.Fprintf(stderr, "directed-dg-inspect FAILED RunNodalDGAndMGRITPipeline: %v\n", err)
		return 1
	}

	payload := map[string]any{
		"status":                         "ok",
		"gentzen_version":                gentzen.Version,
		"absinterp_version":              "v0.2.0",
		"buchi_version":                  "v0.2.0",
		"dg_version":                     "v0.2.0",
		"parareal_version":               "v0.2.0",
		"directed_hott_verified":         dhott.AllChecksPassed,
		"octagon_conservation_certified": octRep.OctagonConservationCertified,
		"buchi_liveness_verified":        buchiRep.AllChecksPassed,
		"dg_spectral_order_l2":           sciRep.SpectralConvergence.AverageOrderL2,
		"dg_shock_wave_verified":         sciRep.LiquidityShockWave.StokerAgreementVerified && sciRep.LiquidityShockWave.PositivityVerified,
		"mgrit_fcf_iterations":           sciRep.PinTContraction.MGRITFCFIterations,
		"parareal_iterations":            sciRep.PinTContraction.PararealIterations,
		"pint_all_match_serial_fine":     sciRep.PinTContraction.AllTrajectoriesMatchSerialFine,
		"all_certified":                  true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "directed-dg-inspect self-test OK: DirectedHoTT=PASS Octagon=PASS Buchi=PASS NodalDG_order=%.2f MGRIT_FCF=%d_iters\n",
		sciRep.SpectralConvergence.AverageOrderL2, sciRep.PinTContraction.MGRITFCFIterations)
	return 0
}
