package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/cas"
	"github.com/ericsonweah/rawgo/primitives/fmindex"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/ot"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/roaring"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// BioPharmaAuditReport summarizes the multi-primitive verification of the Sovereign Computational Drug Discovery Platform.
type BioPharmaAuditReport struct {
	PlatformID                  string    `json:"platform_id"`
	SymplecticMDEnergyDrift     float64   `json:"symplectic_md_energy_drift"`
	StiffEnzymeTerminalConc     float64   `json:"stiff_enzyme_terminal_conc"`
	GroebnerBasisGenerators     int       `json:"groebner_basis_generators"`
	PharmacophoreIdealMember    bool      `json:"pharmacophore_ideal_member"`
	SinkhornConformerCost       float64   `json:"sinkhorn_conformer_cost"`
	WassersteinBarycenterPeak   float64   `json:"wasserstein_barycenter_peak"`
	FMIndexCRISPRMotifHits      int       `json:"fmindex_crispr_motif_hits"`
	MyersFuzzyMutantMatches     int       `json:"myers_fuzzy_mutant_matches"`
	RoaringResponderCardinality int       `json:"roaring_responder_cardinality"`
	DPAnonymizedCohortRows      int       `json:"dp_anonymized_cohort_rows"`
	DPFedAvgBiomarkerWeights    []float64 `json:"dp_fedavg_biomarker_weights"`
	ImportMapCSPHash            string    `json:"import_map_csp_hash"`
}

// BioPharmaEngine orchestrates computational drug discovery, pharmacophore CAS, and federated clinical trials.
type BioPharmaEngine struct {
	mu         sync.Mutex
	PlatformID string
}

// NewBioPharmaEngine constructs the Sovereign Computational Drug Discovery & Federated Clinical Trial Engine.
func NewBioPharmaEngine() *BioPharmaEngine {
	return &BioPharmaEngine{
		PlatformID: "RAWGO-SOVEREIGN-BIO-PHARMA-v2026.11",
	}
}

// RunAudit executes a deterministic verification pass across all 8 composed RawGo primitives.
func (e *BioPharmaEngine) RunAudit() (BioPharmaAuditReport, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	// 1. Symplectic Velocity-Verlet Molecular Bond Dynamics & Stiff Backward-Euler Enzyme Kinetics (`primitives/ode`)
	mdRes := ode.IntegrateSymplecticVerlet(ode.HarmonicOscillatorSystem(1.0, 9.0), []float64{1.2}, []float64{0.0}, 0.005, 500)
	stiffTraj, err := ode.IntegrateBackwardEuler(
		func(t float64, y []float64) []float64 {
			// Stiff Michaelis-Menten substrate-complex relaxation dy/dt = -500 * (y - 0.25)
			return []float64{-500.0 * (y[0] - 0.25)}
		},
		0.0,
		0.1,
		0.004,
		[]float64{1.0},
	)
	if err != nil {
		return BioPharmaAuditReport{}, fmt.Errorf("stiff backward euler: %w", err)
	}
	stiffTerm := stiffTraj.Points[len(stiffTraj.Points)-1].Y[0]

	// 2. Buchberger Reduced Gröbner Basis Pharmacophore Distance-Geometry Solver (`primitives/cas`)
	// Pharmacophore pocket constraints: x^2 + y^2 - 5 = 0 and x*y - 2 = 0 (satisfied at (x,y) = (2,1) or (1,2))
	f1 := cas.NewMultiPoly(2, []cas.Term{
		{Coeff: 1, Exponents: []int{2, 0}},
		{Coeff: 1, Exponents: []int{0, 2}},
		{Coeff: -5, Exponents: []int{0, 0}},
	})
	f2 := cas.NewMultiPoly(2, []cas.Term{
		{Coeff: 1, Exponents: []int{1, 1}},
		{Coeff: -2, Exponents: []int{0, 0}},
	})
	gb, err := cas.ComputeReducedGroebnerBasis([]cas.MultiPoly{f1, f2})
	if err != nil {
		return BioPharmaAuditReport{}, fmt.Errorf("groebner basis: %w", err)
	}
	memberTest := f1.Add(f2)
	isMember := cas.IdealContains(gb, memberTest)

	// 3. Sinkhorn-Knopp Entropic Optimal Transport Ligand-Receptor Conformer Alignment (`primitives/ot`)
	ligandChargeDist := []float64{0.40, 0.35, 0.15, 0.10}
	pocketChargeDist := []float64{0.10, 0.20, 0.45, 0.25}
	costMat := ot.CostMatrix1D(4, 4, 2.0)
	sinkRes, err := ot.SinkhornOptimalTransport(ligandChargeDist, pocketChargeDist, costMat, 0.08, 300, 1e-9)
	if err != nil {
		return BioPharmaAuditReport{}, fmt.Errorf("sinkhorn ot: %w", err)
	}
	bary, err := ot.WassersteinBarycenter([][]float64{ligandChargeDist, pocketChargeDist}, []float64{0.5, 0.5}, costMat, 0.08, 150)
	if err != nil {
		return BioPharmaAuditReport{}, fmt.Errorf("wasserstein barycenter: %w", err)
	}
	baryPeak := 0.0
	for _, v := range bary {
		if v > baryPeak {
			baryPeak = v
		}
	}

	// 4. Burrows-Wheeler FM-Index CRISPR Guide Lookup & Myers 64-Bit Bit-Parallel Off-Target Search (`primitives/fmindex`)
	genomeSeq := []byte("ATGGAC-KRAS-G12C-GGTGGCGTAGGCAAGAGTGCCTTGACGATACAGCTAATTCAGAATCATTTTGTGGACGAATATGATCCAACAATAGAG-KRAS-G12C-GGTGGCGTAGGCAAGAGTGC")
	fm := fmindex.BuildFMIndex(genomeSeq)
	motifHits := fm.Count([]byte("GGTGGCGTAGGCAAGAGTGC"))
	fuzzyHits := fmindex.FuzzySearchMyers(genomeSeq, []byte("GGTGGCGTAGGCAAGAGTTC"), 1)

	// 5. Compressed 3-Container Roaring Bitmap Biomarker Responder Cohort Intersection (`primitives/roaring`)
	krasMutantCohort := roaring.New()
	krasMutantCohort.AddRange(1000, 1199)
	pdL1PositiveCohort := roaring.New()
	pdL1PositiveCohort.AddRange(1120, 1350)
	dualResponderCohort := roaring.And(krasMutantCohort, pdL1PositiveCohort)

	// 6. Differential Privacy (epsilon, delta)-DP Clinical Trial Anonymizer & Federated Averaging (`primitives/privacy`)
	anonRes := privacy.AnonymizeDataset([]map[string]any{
		{"patient_id": "PT-01", "age": 54, "zip": "02115", "outcome": "KRAS-G12C-CompleteResponse"},
		{"patient_id": "PT-02", "age": 57, "zip": "02118", "outcome": "KRAS-G12C-PartialResponse"},
		{"patient_id": "PT-03", "age": 52, "zip": "02114", "outcome": "KRAS-G12C-CompleteResponse"},
		{"patient_id": "PT-04", "age": 58, "zip": "02119", "outcome": "KRAS-G12C-StableDisease"},
	}, privacy.AnonymizeConfig{
		DirectIdentifiers: []string{"patient_id"},
		PrefixMaskFields:  map[string]int{"zip": 3},
		NumericBuckets:    map[string]int{"age": 10},
		QuasiIdentifiers:  []string{"zip", "age"},
		SensitiveField:    "outcome",
		K:                 4,
		L:                 2,
	})
	acct := privacy.NewBudgetAccountant(4.0, 1e-5, 20261109)
	fedCoord := privacy.NewFedAvgCoordinator(2.0, acct)
	fedRound, err := fedCoord.AggregateRound([]privacy.ClientUpdate{
		{ClientID: "dana-farber-site-1", NumSamples: 120, Weights: []float64{0.42, -0.18, 0.65}},
		{ClientID: "charite-berlin-site-2", NumSamples: 140, Weights: []float64{0.38, -0.22, 0.61}},
		{ClientID: "karolinska-site-3", NumSamples: 100, Weights: []float64{0.45, -0.19, 0.68}},
	}, 0.8, 1e-6)
	if err != nil {
		return BioPharmaAuditReport{}, fmt.Errorf("dp fedavg: %w", err)
	}

	return BioPharmaAuditReport{
		PlatformID:                  e.PlatformID,
		SymplecticMDEnergyDrift:     mdRes.MaxEnergyDrift,
		StiffEnzymeTerminalConc:     stiffTerm,
		GroebnerBasisGenerators:     len(gb),
		PharmacophoreIdealMember:    isMember,
		SinkhornConformerCost:       sinkRes.TransportCost,
		WassersteinBarycenterPeak:   baryPeak,
		FMIndexCRISPRMotifHits:      motifHits,
		MyersFuzzyMutantMatches:     len(fuzzyHits),
		RoaringResponderCardinality: dualResponderCohort.Cardinality(),
		DPAnonymizedCohortRows:      len(anonRes.Records),
		DPFedAvgBiomarkerWeights:    fedRound.GlobalWeights,
		ImportMapCSPHash:            view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewHTTPHandler wires the Sovereign Computational Drug Discovery & Federated Clinical Trial HTTP routes.
func (e *BioPharmaEngine) NewHTTPHandler() http.Handler {
	r := router.New()

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>RawGo Sovereign Computational Drug Discovery &amp; Bio-Pharma Studio</title>
  <style>
    body { font-family: system-ui, sans-serif; background: #071318; color: #ecfeff; margin: 2rem; }
    .card { background: #0d232b; border: 1px solid #155e75; border-radius: 10px; padding: 1.25rem; margin-bottom: 1rem; }
    .badge { display: inline-block; background: #0891b2; color: #fff; padding: 0.2rem 0.6rem; border-radius: 6px; font-size: 0.8rem; }
    code { color: #67e8f9; }
  </style>
</head>
<body>
  <h1>RawGo Sovereign Computational Drug Discovery, Gröbner Pharmacophore &amp; Clinical Trial Studio</h1>
  <p><span class="badge">%s</span> <span class="badge">Zero Third-Party Dependencies</span></p>
  <div class="card">
    <h2>1. Symplectic Velocity-Verlet Molecular Dynamics &amp; Stiff Backward-Euler Kinetics</h2>
    <p>Harmonic Bond Energy Drift: <code>%.8f</code> | Stiff Enzyme Equilibrium Concentration: <code>%.6f</code></p>
  </div>
  <div class="card">
    <h2>2. Buchberger Gröbner Basis Pharmacophore &amp; Sinkhorn Conformer Alignment</h2>
    <p>Reduced Gröbner Generators: <code>%d</code> | Ideal Membership Verified: <code>%v</code> | Sinkhorn Cost: <code>%.4f</code> | Barycenter Peak: <code>%.4f</code></p>
  </div>
  <div class="card">
    <h2>3. BWT/FM-Index CRISPR Guide Search, Roaring Responder Bitmaps &amp; DP Federated Trials</h2>
    <p>KRAS-G12C Motif Hits: <code>%d</code> | Myers Off-Target Matches: <code>%d</code> | Dual-Biomarker Responders: <code>%d</code> | k-Anon Cohort Rows: <code>%d</code></p>
  </div>
</body>
</html>`,
			rep.PlatformID,
			rep.SymplecticMDEnergyDrift,
			rep.StiffEnzymeTerminalConc,
			rep.GroebnerBasisGenerators,
			rep.PharmacophoreIdealMember,
			rep.SinkhornConformerCost,
			rep.WassersteinBarycenterPeak,
			rep.FMIndexCRISPRMotifHits,
			rep.MyersFuzzyMutantMatches,
			rep.RoaringResponderCardinality,
			rep.DPAnonymizedCohortRows,
		)
	})

	r.Get("/api/biopharma/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Post("/api/biopharma/screen", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Sequence string `json:"sequence"`
			GuideRNA string `json:"guide_rna"`
			MaxEdits int    `json:"max_edits"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if body.Sequence == "" {
			body.Sequence = "ATGGAC-KRAS-G12C-GGTGGCGTAGGCAAGAGTGCCTTGACGATACAGCTAATTCAGAATCATTTTGTGGACGAATATGATCCAACAATAGAG"
		}
		if body.GuideRNA == "" {
			body.GuideRNA = "GGTGGCGTAGGCAAGAGTGC"
		}
		if body.MaxEdits <= 0 {
			body.MaxEdits = 1
		}
		fm := fmindex.BuildFMIndex([]byte(body.Sequence))
		exactHits := fm.Locate([]byte(body.GuideRNA))
		fuzzyHits := fmindex.FuzzySearchMyers([]byte(body.Sequence), []byte(body.GuideRNA), body.MaxEdits)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"guide_rna":     body.GuideRNA,
			"exact_offsets": exactHits,
			"fuzzy_matches": len(fuzzyHits),
		})
	})

	return r
}

func main() {
	eng := NewBioPharmaEngine()
	rep, err := eng.RunAudit()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sovereign-bio-pharma audit failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
