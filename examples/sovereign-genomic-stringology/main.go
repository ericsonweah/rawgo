package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/fca"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/shapley"
	"github.com/ericsonweah/rawgo/primitives/ukkonen"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// GenomicStringologyReport summarizes the Ukkonen suffix tree, multi-strain GST LCS, Eertree palindromic CRISPR hairpins, FCA clade lattice, and Shapley epistatic attribution.
type GenomicStringologyReport struct {
	ReferenceIsolateID          string             `json:"reference_isolate_id"`
	DistinctSubstringsCount     int                `json:"distinct_substrings_count"`
	LongestRepeatedTandemMotif  string             `json:"longest_repeated_tandem_motif"`
	PromoterMotifOccurrences    []int              `json:"promoter_motif_occurrences"`
	PanGenomicConservedLCS      string             `json:"pan_genomic_conserved_lcs"`
	EertreeDistinctPalindromes  int                `json:"eertree_distinct_palindromes"`
	EertreeLongestCRISPRHairpin string             `json:"eertree_longest_crispr_hairpin"`
	SearchBridgeSharedLength    int                `json:"search_bridge_shared_length"`
	FCACladeConceptCount        int                `json:"fca_clade_concept_count"`
	FCAMutationImplications     int                `json:"fca_mutation_implications"`
	ArmstrongClosedPhenotypes   []string           `json:"armstrong_closed_phenotypes"`
	EpistaticShapleyAttribution map[string]float64 `json:"epistatic_shapley_attribution"`
	EpistaticShapleyInCore      bool               `json:"epistatic_shapley_in_core"`
	ImportMapCSPHash            string             `json:"import_map_csp_hash"`
}

// RunGenomicStringologyPipeline executes the Ukkonen suffix tree, Eertree palindromic tree, FCA taxonomic lattice, and Shapley epistatic attribution pipeline.
func RunGenomicStringologyPipeline() (*GenomicStringologyReport, error) {
	// 1. Ukkonen O(N) Online Suffix Tree & Tandem Repeat / Motif Discovery (`primitives/ukkonen`)
	isolateSeq := "ATGCTATAATGCGATATCGCATATGCTATAATGCGACGT"
	st, err := ukkonen.BuildUkkonenSuffixTree(isolateSeq)
	if err != nil {
		return nil, fmt.Errorf("ukkonen suffix tree failed: %w", err)
	}
	distinctSubs := st.CountDistinctSubstrings()
	longestRepeat := st.LongestRepeatedSubstring()
	tataPositions := st.SearchPattern("TATAAT")

	// Multi-Strain Generalized Suffix Tree Longest Common Substring (conserved viral receptor binding motif)
	strains := []string{
		"CCGGTTAA_GCTAGCGATCG_TTAACCC",
		"AATTGGCC_GCTAGCGATCG_GGCCAAT",
		"TTCCGGAA_GCTAGCGATCG_CCGGAAT",
	}
	conservedLCS, err := ukkonen.GeneralizedLongestCommonSubstring(strains)
	if err != nil {
		return nil, fmt.Errorf("generalized LCS failed: %w", err)
	}

	// 2. Rubinchik-Shur O(N) Palindromic Tree (Eertree) for CRISPR Repeat Palindromes (`primitives/ukkonen`, `primitives/search`)
	crisprLocus := "GGCTTAAGGCCATGCGTACCGGAATTCC"
	eertreeRes, err := ukkonen.BuildEertree(crisprLocus)
	if err != nil {
		return nil, fmt.Errorf("eertree failed: %w", err)
	}

	searchBridge := search.ExtractMultiDocCommonSubstringAndPalindromes(strains)

	// 3. Ganter's Next-Closure Formal Concept Analysis (FCA) for Clade Mutation Implications (`primitives/fca`)
	cladeCtx := &fca.FormalContext{
		Objects:    []string{"Isolate-Alpha", "Isolate-Beta", "Isolate-Gamma", "Isolate-Delta"},
		Attributes: []string{"Mut:S477N", "Mut:E484K", "Mut:N501Y", "Pheno:ACE2HighAffinity", "Pheno:ImmuneEscape"},
		Incidence: [][]bool{
			{true, false, true, true, false},
			{false, true, true, true, true},
			{true, true, true, true, true},
			{false, false, true, true, false},
		},
	}
	cladeLattice, err := fca.ComputeConceptLattice(cladeCtx)
	if err != nil {
		return nil, fmt.Errorf("clade FCA lattice failed: %w", err)
	}
	closedAttrs := fca.CloseUnderImplications([]string{"Mut:E484K"}, cladeLattice.Implications)

	// 4. Cooperative Game Theory: Shapley Epistatic Multi-Locus Fitness Attribution (`primitives/shapley`)
	loci := []string{"Locus-S477N", "Locus-E484K", "Locus-N501Y"}
	// Epistatic fitness gain v(S) across 2^3 = 8 mutation combinations:
	fitnessCoalitions := []float64{
		0.0,  // wild-type {}
		1.2,  // {S477N}
		1.5,  // {E484K}
		3.4,  // {S477N, E484K}
		2.0,  // {N501Y}
		4.0,  // {S477N, N501Y}
		4.6,  // {E484K, N501Y}
		8.5,  // {S477N, E484K, N501Y}
	}
	epistasisRes, err := shapley.ComputeShapleyValues(loci, fitnessCoalitions)
	if err != nil {
		return nil, fmt.Errorf("epistatic shapley failed: %w", err)
	}

	return &GenomicStringologyReport{
		ReferenceIsolateID:          "PAN-GENOME-ISOLATE-2026-X1",
		DistinctSubstringsCount:     distinctSubs,
		LongestRepeatedTandemMotif:  longestRepeat,
		PromoterMotifOccurrences:    tataPositions,
		PanGenomicConservedLCS:      conservedLCS,
		EertreeDistinctPalindromes:  eertreeRes.DistinctPalindromes,
		EertreeLongestCRISPRHairpin: eertreeRes.LongestPalindrome,
		SearchBridgeSharedLength:    searchBridge.SharedLength,
		FCACladeConceptCount:        len(cladeLattice.Concepts),
		FCAMutationImplications:     len(cladeLattice.Implications),
		ArmstrongClosedPhenotypes:   closedAttrs,
		EpistaticShapleyAttribution: epistasisRes.AttributionByID,
		EpistaticShapleyInCore:      epistasisRes.ShapleyInCore,
		ImportMapCSPHash:            view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewGenomicStringologyRouter builds the HTTP router for the Sovereign Pan-Genomic & Stringology Intelligence Lab.
func NewGenomicStringologyRouter() *router.Router {
	r := router.New()

	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"service": "sovereign-genomic-stringology",
		})
	})

	r.Get("/api/v1/genomics/stringology", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunGenomicStringologyPipeline()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/dashboard", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunGenomicStringologyPipeline()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>Sovereign Pan-Genomic Stringology, Ukkonen Suffix Tree &amp; Eertree Lab</title></head>
<body>
  <h1>Sovereign Pan-Genomic Stringology, Ukkonen Suffix Tree &amp; Eertree Lab</h1>
  <section id="ukkonen-eertree">
    <h2>Ukkonen O(N) Suffix Tree, Multi-Strain Conserved LCS &amp; Rubinchik-Shur Eertree</h2>
    <p>Isolate: <strong>%s</strong> (CSP: <code>%s</code>)</p>
    <p>Distinct Substrings: %d | Longest Tandem Repeat: <code>%s</code> | Conserved Pan-Genomic LCS: <code>%s</code></p>
    <p>Eertree Distinct Palindromes: %d | Longest CRISPR Palindrome: <code>%s</code></p>
  </section>
  <section id="fca-shapley">
    <h2>Ganter FCA Clade Concept Lattice &amp; Epistatic Shapley Fitness Attribution</h2>
    <p>Clade Concepts: %d | Mutation Implications: %d | Epistatic Shapley In Core: <strong>%v</strong></p>
  </section>
</body>
</html>`,
			rep.ReferenceIsolateID,
			rep.ImportMapCSPHash[:18],
			rep.DistinctSubstringsCount,
			rep.LongestRepeatedTandemMotif,
			rep.PanGenomicConservedLCS,
			rep.EertreeDistinctPalindromes,
			rep.EertreeLongestCRISPRHairpin,
			rep.FCACladeConceptCount,
			rep.FCAMutationImplications,
			rep.EpistaticShapleyInCore,
		)
	})

	return r
}

func main() {
	rep, err := RunGenomicStringologyPipeline()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
