package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/merkle"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/sim"
)

// Wave17RuntimeBundle composes standalone RFC 9162 Transparency Log & Gossip Split-View Detection,
// Confidential Multi-Party PSI + SPDZ Cohort SQL Analytics, Deterministic Discrete-Event Cutover
// Digital Twin Simulation, and Hardware/Host Supply-Chain Binary Reproducibility Verification onto mvc.App.
type Wave17RuntimeBundle struct {
	TransparencyLog   *merkle.TransparencyGossipEngine
	ReproVerifier     *sbom.ReproducibleArtifactVerifier
	ExecuteCohortSQL  func(q mpc.ConfidentialCohortQuery) (*mpc.ConfidentialCohortSQLReport, error)
	SimulateTwin      func(cfg sim.CutoverTwinScenario) (*sim.CutoverTwinReport, error)
	CompareTwin       func(base, cand sim.CutoverTwinScenario) (*sim.CutoverTwinComparison, error)
}

// RegisterWave17MerklePSISimAndReproRuntime wires the Wave 17 standalone primitives onto mvc.App.
func (a *App) RegisterWave17MerklePSISimAndReproRuntime(
	tlog *merkle.TransparencyGossipEngine,
	repro *sbom.ReproducibleArtifactVerifier,
) Wave17RuntimeBundle {
	if tlog == nil {
		tlog, _ = merkle.NewTransparencyGossipEngine("rawgo.mvc.transparency/v1")
	}
	if repro == nil {
		repro, _ = sbom.NewReproducibleArtifactVerifier(nil)
	}
	bundle := Wave17RuntimeBundle{
		TransparencyLog:  tlog,
		ReproVerifier:    repro,
		ExecuteCohortSQL: mpc.ExecuteConfidentialCohortSQL,
		SimulateTwin:     sim.SimulateCutoverDigitalTwin,
		CompareTwin:      sim.CompareCutoverTwinScenarios,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/transparency/checkpoint", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(tlog.CurrentCheckpoint())
	})

	a.RegisterOperation("wave17.merkle.audit_gossip", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		injectSplit, _ := input["inject_split_view"].(bool)
		quorum, _ := input["min_quorum"].(int)
		views, err := tlog.BuildRegionalGossipViews(injectSplit, nil)
		if err != nil {
			return nil, err
		}
		return tlog.AuditWitnessGossip(views, quorum)
	})

	a.RegisterOperation("wave17.mpc.cohort_sql", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		q, _ := input["query"].(mpc.ConfidentialCohortQuery)
		return mpc.ExecuteConfidentialCohortSQL(q)
	})

	a.RegisterOperation("wave17.sim.cutover_twin", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		sc, _ := input["scenario"].(sim.CutoverTwinScenario)
		return sim.SimulateCutoverDigitalTwin(sc)
	})

	a.RegisterOperation("wave17.sbom.verify_repro", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		opts, _ := input["options"].(sbom.CanonicalTarOptions)
		return repro.VerifyArtifactReproducibility(opts)
	})

	return bundle
}
