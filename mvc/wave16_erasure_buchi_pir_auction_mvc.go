package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/auction"
	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/erasure"
)

// Wave16RuntimeBundle composes standalone Geo-Dispersed Reed-Solomon Erasure Backup Vaults,
// Formal LTL / Büchi Deployment Safety Model Checking, Oblivious PIR Credential Breach Screening,
// and Truthful Combinatorial VCG Spot-Capacity Multi-Host Placement onto mvc.App.
type Wave16RuntimeBundle struct {
	ErasureVault     *erasure.GeoDispersedBackupVault
	PIRScreener      *crypto.ObliviousBreachScreener
	SpotPlacement    *auction.SpotCapacityPlacementEngine
	VerifyCutoverLTL func(spec buchi.ReleaseCutoverSpec) (buchi.DeploymentSafetyCheckReport, error)
}

// RegisterWave16ErasureBuchiPIRAndSpotAuctionRuntime wires the Wave 16 standalone primitives onto mvc.App.
func (a *App) RegisterWave16ErasureBuchiPIRAndSpotAuctionRuntime(
	erasureVault *erasure.GeoDispersedBackupVault,
	pirScreener *crypto.ObliviousBreachScreener,
	spotPlacement *auction.SpotCapacityPlacementEngine,
) Wave16RuntimeBundle {
	if erasureVault == nil {
		erasureVault = erasure.NewGeoDispersedBackupVault(nil)
	}
	if pirScreener == nil {
		pirScreener, _ = crypto.NewObliviousBreachScreener(16, true)
	}
	if spotPlacement == nil {
		spotPlacement = auction.NewSpotCapacityPlacementEngine()
	}
	bundle := Wave16RuntimeBundle{
		ErasureVault:     erasureVault,
		PIRScreener:      pirScreener,
		SpotPlacement:    spotPlacement,
		VerifyCutoverLTL: buchi.VerifyDeploymentCutoverSafety,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/erasure/archives", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(erasureVault.ListArchives())
	})

	a.RegisterOperation("wave16.buchi.verify_cutover", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(buchi.ReleaseCutoverSpec)
		return buchi.VerifyDeploymentCutoverSafety(spec)
	})

	a.RegisterOperation("wave16.pir.screen_secret", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		label, _ := input["label"].(string)
		kind, _ := input["subject_kind"].(string)
		secret, _ := input["secret"].(string)
		mode, _ := input["mode"].(string)
		return pirScreener.ScreenSecretOblivious(tenantID, label, kind, secret, mode)
	})

	a.RegisterOperation("wave16.auction.clear_spot", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		roundLabel, _ := input["round_label"].(string)
		slots, _ := input["slots"].([]auction.SpotHostSlot)
		bids, _ := input["bids"].([]auction.SpotWorkloadBid)
		return spotPlacement.ClearSpotPlacementRound(roundLabel, slots, bids)
	})

	return bundle
}
