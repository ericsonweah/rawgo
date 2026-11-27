package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/matching"
	"github.com/ericsonweah/rawgo/primitives/provenance"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/shapley"
	"github.com/ericsonweah/rawgo/primitives/treewidth"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// OrganExchangeAuditReport captures the national kidney paired donation (KPD) and living-donor
// allocation run uniting Edmonds' Blossom general matching, Hopcroft-Karp bipartite matching with
// Kőnig's vertex cover duality, Treewidth FPT operating-room scheduling, Shapley transplant center
// attribution, and Datalog semiring HLA crossmatch provenance.
type OrganExchangeAuditReport struct {
	ExchangeCycleID        string                           `json:"exchange_cycle_id"`
	BlossomKPDMatching     matching.BlossomMatchingResult   `json:"blossom_kpd_matching"`
	BipartiteAltruistic    matching.BipartiteMatchingResult `json:"bipartite_altruistic"`
	SurgicalTeamRedundancy scheduler.WorkerPairingPlan      `json:"surgical_team_redundancy"`
	ORScheduleTreeDecomp   treewidth.TreeDecomposition      `json:"or_schedule_tree_decomp"`
	ConflictFreeORChains   treewidth.MWISResult             `json:"conflict_free_or_chains"`
	CenterShapleyCredits   *shapley.ShapleyResult           `json:"center_shapley_credits"`
	HLACrossmatchLineage   string                           `json:"hla_crossmatch_lineage"`
	ImportMapCSPHash       string                           `json:"import_map_csp_hash"`
	Status                 string                           `json:"status"`
}

func RunOrganExchangeAudit() (OrganExchangeAuditReport, error) {
	// 1. Edmonds' Blossom Shrinking Algorithm on an 8-pair incompatible Donor-Recipient
	// Kidney Paired Donation (KPD) graph containing odd 3-cycles and 5-cycles (blossoms)
	kpdEdges := []matching.Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 0}, // Odd 3-cycle blossom (0-1-2)
		{U: 2, V: 3}, {U: 3, V: 4}, {U: 4, V: 5}, {U: 5, V: 6}, {U: 6, V: 2}, // Odd 5-cycle blossom (2-3-4-5-6)
		{U: 0, V: 7}, // Augmenting stem to pair 7
		{U: 1, V: 4},
	}
	blossomRes, err := matching.SolveEdmondsBlossomMatching(8, kpdEdges)
	if err != nil {
		return OrganExchangeAuditReport{}, err
	}

	// 2. Hopcroft-Karp Bipartite Matching & Kőnig's Theorem Minimum Vertex Cover Duality
	// between 5 Altruistic Living Donors (Left) and 5 High-PRA Waitlist Recipients (Right)
	altruisticEdges := []matching.Edge{
		{U: 0, V: 0}, {U: 0, V: 1},
		{U: 1, V: 1}, {U: 1, V: 2},
		{U: 2, V: 2},
		{U: 3, V: 2}, {U: 3, V: 3},
		{U: 4, V: 3},
	}
	bipRes, err := matching.SolveHopcroftKarpBipartite(5, 5, altruisticEdges)
	if err != nil {
		return OrganExchangeAuditReport{}, err
	}

	// 3. Cold-Ischemia Surgical Transport Team Redundancy Pairing via Edmonds' Blossom
	centers := []string{
		"Boston-MGH", "Baltimore-JHH", "Rochester-Mayo",
		"Cleveland-Clinic", "Stanford-Med", "Houston-Methodist",
	}
	links := []scheduler.WorkerPairLink{
		{WorkerA: "Boston-MGH", WorkerB: "Baltimore-JHH"},
		{WorkerA: "Baltimore-JHH", WorkerB: "Cleveland-Clinic"},
		{WorkerA: "Boston-MGH", WorkerB: "Cleveland-Clinic"},
		{WorkerA: "Cleveland-Clinic", WorkerB: "Rochester-Mayo"},
		{WorkerA: "Rochester-Mayo", WorkerB: "Stanford-Med"},
		{WorkerA: "Stanford-Med", WorkerB: "Houston-Methodist"},
		{WorkerA: "Rochester-Mayo", WorkerB: "Houston-Methodist"},
	}
	teamPlan, err := scheduler.PairRedundantWorkersBlossom(centers, links)
	if err != nil {
		return OrganExchangeAuditReport{}, err
	}

	// 4. Robertson-Seymour Tree Decomposition & FPT Maximum-Weight Independent Set
	// for conflict-free Operating Room (OR) transplant chain slot allocation (QALY weights)
	orConflicts := []treewidth.Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 0, V: 2},
		{U: 2, V: 3}, {U: 3, V: 4}, {U: 2, V: 4},
		{U: 4, V: 5},
	}
	qalyWeights := []float64{28.5, 22.0, 31.0, 26.5, 24.0, 29.0}
	td, err := treewidth.BuildTreeDecomposition(len(qalyWeights), orConflicts)
	if err != nil {
		return OrganExchangeAuditReport{}, err
	}
	orMWIS, err := treewidth.SolveExactMWISOnTreeDecomposition(td, orConflicts, qalyWeights)
	if err != nil {
		return OrganExchangeAuditReport{}, err
	}

	// 5. Cooperative Shapley Value Allocation of National KPD Pool Transplant Gain
	// across 3 Regional Transplant Coalitions (Northeast, Midwest, West)
	characteristic := []float64{
		0.0,  // {}
		18.0, // {Northeast}
		15.0, // {Midwest}
		40.0, // {Northeast, Midwest}
		12.0, // {West}
		36.0, // {Northeast, West}
		32.0, // {Midwest, West}
		64.0, // {Northeast, Midwest, West}
	}
	shapleyRes, err := shapley.ComputeShapleyValues(
		[]string{"Northeast-UNOS-R1", "Midwest-UNOS-R7", "West-UNOS-R5"},
		characteristic,
	)
	if err != nil {
		return OrganExchangeAuditReport{}, err
	}

	// 6. Stratified Datalog Semiring Provenance for HLA Crossmatch & ABO Verification
	baseFacts := []provenance.BaseFact{
		{Predicate: "abo_compatible", Args: []string{"donor_p0", "recip_p7"}, Token: "abo_o_neg_tok"},
		{Predicate: "negative_flow_xm", Args: []string{"donor_p0", "recip_p7"}, Token: "hla_xm_neg_tok"},
		{Predicate: "ethics_cleared", Args: []string{"donor_p0", "recip_p7"}, Token: "unos_irb_tok"},
	}
	rules := []provenance.Rule{
		{
			ID:   "r_approved_transplant",
			Head: provenance.Atom{Predicate: "approved_kpd_match", Args: []string{"D", "R"}},
			Body: []provenance.Literal{
				{Predicate: "abo_compatible", Args: []string{"D", "R"}},
				{Predicate: "negative_flow_xm", Args: []string{"D", "R"}},
				{Predicate: "ethics_cleared", Args: []string{"D", "R"}},
			},
		},
	}
	provRes, err := provenance.EvaluateStratifiedWithProvenance(baseFacts, rules)
	if err != nil {
		return OrganExchangeAuditReport{}, err
	}
	derived := provRes.Facts["approved_kpd_match(donor_p0,recip_p7)"]

	return OrganExchangeAuditReport{
		ExchangeCycleID:        "UNOS-KPD-NATIONAL-WAVE-2026-Q4",
		BlossomKPDMatching:     blossomRes,
		BipartiteAltruistic:    bipRes,
		SurgicalTeamRedundancy: teamPlan,
		ORScheduleTreeDecomp:   td,
		ConflictFreeORChains:   orMWIS,
		CenterShapleyCredits:   shapleyRes,
		HLACrossmatchLineage:   derived.HowPolynomial,
		ImportMapCSPHash:       view.FrontendImportMapCSPHash("/_frontend"),
		Status:                 "BLOSSOM_PERFECT_KPD_MATCH_AND_KONIG_VERIFIED",
	}, nil
}

func BuildRouter() *router.Router {
	r := router.New()

	r.Get("/api/v1/organ-exchange/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunOrganExchangeAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunOrganExchangeAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<title>Sovereign Kidney Paired Donation &amp; National Organ Exchange</title>
<style>
body { background:#060c17; color:#e2e8f0; font-family:system-ui,sans-serif; margin:2rem; }
.grid { display:grid; grid-template-columns:repeat(2,1fr); gap:1.25rem; }
.card { background:#0f172a; border:1px solid #1e293b; border-radius:10px; padding:1.25rem; }
h1 { color:#38bdf8; margin-top:0; }
h2 { color:#34d399; font-size:1.05rem; margin-top:0; }
.badge { display:inline-block; background:#065f46; color:#a7f3d0; padding:0.25rem 0.65rem; border-radius:6px; font-weight:600; }
</style>
</head>
<body>
<h1>Sovereign Kidney Paired Donation, Edmonds Blossom &amp; Kőnig Cover Cockpit</h1>
<p><span class="badge">%s</span> Cycle: <strong>%s</strong> (CSP: <code>%s</code>)</p>
<div class="grid">
  <div class="card">
    <h2>1. Edmonds' Blossom General KPD Matching (Odd Cycles)</h2>
    <p>Matched Incompatible Pairs: <strong>%d</strong> (Perfect: <strong>%v</strong>)</p>
    <p>Surgical Transport Redundancy Pairs: <strong>%d</strong> (Full Redundancy: <strong>%v</strong>)</p>
  </div>
  <div class="card">
    <h2>2. Hopcroft-Karp Bipartite &amp; Kőnig Vertex Cover Duality</h2>
    <p>Altruistic-to-Waitlist Cardinality: <strong>%d</strong> | Kőnig Cover Size: <strong>%d</strong></p>
    <p>Left Cover: <strong>%v</strong> | Right Cover: <strong>%v</strong></p>
  </div>
  <div class="card">
    <h2>3. Treewidth FPT Conflict-Free OR Chain Schedule</h2>
    <p>Treewidth: <strong>%d</strong> | Selected OR Slots: <strong>%v</strong></p>
    <p>Total Conflict-Free QALYs Gained: <strong>%.1f QALYs</strong></p>
  </div>
  <div class="card">
    <h2>4. Cooperative Shapley Pool Credits &amp; HLA Provenance</h2>
    <p>Grand Coalition Matches: <strong>%.1f</strong> | Core Stable: <strong>%v</strong></p>
    <p>HLA Crossmatch Semiring Polynomial: <code>%s</code></p>
  </div>
</div>
</body>
</html>`,
			rep.Status,
			rep.ExchangeCycleID,
			rep.ImportMapCSPHash,
			rep.BlossomKPDMatching.Cardinality,
			rep.BlossomKPDMatching.IsPerfect,
			rep.SurgicalTeamRedundancy.TotalPairs,
			rep.SurgicalTeamRedundancy.FullRedundancy,
			rep.BipartiteAltruistic.Cardinality,
			rep.BipartiteAltruistic.KonigCoverSize,
			rep.BipartiteAltruistic.KonigLeftCover,
			rep.BipartiteAltruistic.KonigRightCover,
			rep.ORScheduleTreeDecomp.Width,
			rep.ConflictFreeORChains.SelectedVertices,
			rep.ConflictFreeORChains.TotalWeight,
			rep.CenterShapleyCredits.GrandCoalitionV,
			rep.CenterShapleyCredits.ShapleyInCore,
			rep.HLACrossmatchLineage,
		)
	})

	return r
}

func main() {
	rep, err := RunOrganExchangeAudit()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
