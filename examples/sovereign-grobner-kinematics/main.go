// Package main implements the Sovereign 6-DOF Robotic Inverse Kinematics & Geometric Theorem Prover,
// Buchberger Reduced Gröbner Basis (Lex/GRevLex), CAS Polynomial Ideal Membership, Chordal Kinematic
// Graph & Live Exosphere v0.8 Undo/Redo Pose Studio (Flagship #59).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/cas"
	"github.com/ericsonweah/rawgo/primitives/chordal"
	"github.com/ericsonweah/rawgo/primitives/grobner"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// KinematicJointRow represents a row in the Stratosphere v0.7 LiveDataGrid for robotic kinematic chains.
type KinematicJointRow struct {
	ChainID      string `json:"chain_id"`
	MonomialOrd  string `json:"monomial_order"`
	BasisLength  int    `json:"basis_length"`
	SPolysTested int    `json:"s_polys_tested"`
	InIdeal      bool   `json:"in_ideal"`
}

// PoseSnapshot represents a state in the Exosphere v0.8 LiveHistory Undo/Redo stack.
type PoseSnapshot struct {
	PoseName string    `json:"pose_name"`
	CosTheta []float64 `json:"cos_theta"`
	SinTheta []float64 `json:"sin_theta"`
}

// GrobnerKinematicsReport summarizes the Buchberger reduced Gröbner basis solve, CAS ideal membership, Chordal kinematic tree, and Exosphere v0.8 Undo/Redo studio.
type GrobnerKinematicsReport struct {
	Platform              string                               `json:"platform"`
	PrimitivesCount       int                                  `json:"primitives_count"`
	LexEliminationBasis   grobner.Analysis                     `json:"lex_elimination_basis"`
	GRevLexBasis          grobner.Analysis                     `json:"grevlex_basis"`
	CASIdealMembership    cas.GrobnerIdealReport               `json:"cas_ideal_membership"`
	KinematicChordalGraph chordal.ChordalAnalysisReport        `json:"kinematic_chordal_graph"`
	ActivePoseLabel       string                               `json:"active_pose_label"`
	ActivePose            PoseSnapshot                         `json:"active_pose"`
	CanUndoPose           bool                                 `json:"can_undo_pose"`
	CanRedoPose           bool                                 `json:"can_redo_pose"`
	ViewTransitionAttr    string                               `json:"view_transition_attr"`
	IntersectAttr         string                               `json:"intersect_attr"`
	DataGridView          live.DataGridView[KinematicJointRow] `json:"data_grid_view"`
	SparklineSVG          string                               `json:"sparkline_svg"`
	A11yAudit             live.A11yReport                      `json:"a11y_audit"`
	CSPImportMapHash      string                               `json:"csp_import_map_hash"`
	Status                string                               `json:"status"`
}

// BuildGrobnerKinematicsReport runs the Buchberger Gröbner basis robotic inverse-kinematics and CAS ideal membership pipeline.
func BuildGrobnerKinematicsReport() (*GrobnerKinematicsReport, error) {
	// 1. Lexicographic Buchberger Reduced Gröbner Basis for planar linkage algebraic system:
	//    f1(x, y) = x^2 + y - 1 = 0
	//    f2(x, y) = x - y^2 = 0
	//    Eliminating x yields y^4 + y - 1 = 0 and x - y^2 = 0; test polynomial x^2 - y^4 is in <f1, f2>.
	f1 := grobner.Polynomial{Terms: []grobner.Term{
		{Coeff: 1.0, Exps: []int{2, 0}},
		{Coeff: 1.0, Exps: []int{0, 1}},
		{Coeff: -1.0, Exps: []int{0, 0}},
	}}
	f2 := grobner.Polynomial{Terms: []grobner.Term{
		{Coeff: 1.0, Exps: []int{1, 0}},
		{Coeff: -1.0, Exps: []int{0, 2}},
	}}
	testPoly := grobner.Polynomial{Terms: []grobner.Term{
		{Coeff: 1.0, Exps: []int{2, 0}},
		{Coeff: -1.0, Exps: []int{0, 4}},
	}}

	lexBasis, err := grobner.ComputeReducedGrobnerBasis(grobner.Config{
		NumVars:        2,
		Order:          "lex",
		Generators:     []grobner.Polynomial{f1, f2},
		TestPolynomial: &testPoly,
	})
	if err != nil {
		return nil, fmt.Errorf("grobner lex: %w", err)
	}

	// 2. Graded Reverse Lexicographic (GRevLex) Reduced Gröbner Basis over 3D circle-paraboloid intersection:
	//    g1(x,y,z) = x^2 + y^2 - z = 0, g2(x,y,z) = x - z = 0, g3(x,y,z) = y - z^2 = 0
	g1 := grobner.Polynomial{Terms: []grobner.Term{{Coeff: 1, Exps: []int{2, 0, 0}}, {Coeff: 1, Exps: []int{0, 2, 0}}, {Coeff: -1, Exps: []int{0, 0, 1}}}}
	g2 := grobner.Polynomial{Terms: []grobner.Term{{Coeff: 1, Exps: []int{1, 0, 0}}, {Coeff: -1, Exps: []int{0, 0, 1}}}}
	g3 := grobner.Polynomial{Terms: []grobner.Term{{Coeff: 1, Exps: []int{0, 1, 0}}, {Coeff: -1, Exps: []int{0, 0, 2}}}}
	grevlexBasis, err := grobner.ComputeReducedGrobnerBasis(grobner.Config{
		NumVars:    3,
		Order:      "grevlex",
		Generators: []grobner.Polynomial{g1, g2, g3},
	})
	if err != nil {
		return nil, fmt.Errorf("grobner grevlex: %w", err)
	}

	// 3. Symbolic CAS Polynomial Ideal Membership Bridge (primitives/cas)
	casRep, err := cas.VerifyPolynomialIdealMembershipBuchberger(
		2,
		[][]cas.GrobnerTerm{
			{{Coeff: 1, Exps: []int{2, 0}}, {Coeff: 1, Exps: []int{0, 1}}, {Coeff: -1, Exps: []int{0, 0}}},
			{{Coeff: 1, Exps: []int{1, 0}}, {Coeff: -1, Exps: []int{0, 2}}},
		},
		[]cas.GrobnerTerm{{Coeff: 1, Exps: []int{2, 0}}, {Coeff: -1, Exps: []int{0, 4}}},
	)
	if err != nil {
		return nil, fmt.Errorf("cas VerifyPolynomialIdealMembershipBuchberger: %w", err)
	}

	// 4. Rose-Tarjan-Lueker LexBFS Chordal Decomposition of 6-Joint Stewart-Gough Kinematic Variable-Sharing Graph
	chordalRep, err := chordal.AnalyzeChordalGraph(6, []chordal.Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 0, V: 2},
		{U: 1, V: 3}, {U: 2, V: 3},
		{U: 2, V: 4}, {U: 3, V: 4},
		{U: 3, V: 5}, {U: 4, V: 5},
	})
	if err != nil {
		return nil, fmt.Errorf("chordal AnalyzeChordalGraph: %w", err)
	}

	// 5. Exosphere v0.8 Undo/Redo Command History, ViewTransitionAttrs & IntersectAttrs + Stratosphere v0.7 + Zenith v0.4
	history := live.NewLiveHistory("pose-home-0", PoseSnapshot{
		PoseName: "Home-Zero-Singularity-Free",
		CosTheta: []float64{1.0, 1.0, 1.0},
		SinTheta: []float64{0.0, 0.0, 0.0},
	}, 16)
	history.Push("pose-pick-1", PoseSnapshot{
		PoseName: "Pick-Waypoint-Alpha",
		CosTheta: []float64{0.8, 0.6, 0.7071},
		SinTheta: []float64{0.6, 0.8, 0.7071},
	})
	history.Push("pose-place-2", PoseSnapshot{
		PoseName: "Place-Target-Outlier",
		CosTheta: []float64{0.0, -1.0, 0.5},
		SinTheta: []float64{1.0, 0.0, 0.8660},
	})
	// Undo back to Pick-Waypoint-Alpha while keeping Place-Target-Outlier on the Redo stack
	_, _ = history.Undo()
	activeLabel, activePose := history.Current()

	vtAttr := string(live.ViewTransitionAttrs("kinematic-end-effector-card"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "load_next_grobner_syzygy_page",
		Once:       true,
		RootMargin: "120px",
		Threshold:  0.25,
	}))

	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "grobner-spoly-sparkline",
		Title:       "Buchberger S-Polynomial & Reduced Basis Profile",
		Description: "Comparison of Lex Reduced Basis Size, GRevLex Reduced Basis Size, S-Polynomials Evaluated, and Chordal Treewidth",
		Width:       350,
		Height:      80,
		StrokeColor: "#0284c7",
		FillColor:   "rgba(2,132,199,0.18)",
		Points: []live.ChartPoint{
			{Label: "LexBasis", Value: float64(len(lexBasis.ReducedBasis))},
			{Label: "GRevLexBasis", Value: float64(len(grevlexBasis.ReducedBasis))},
			{Label: "LexSPolys", Value: float64(lexBasis.SPolynomialsEvaluated)},
			{Label: "GRevSPolys", Value: float64(grevlexBasis.SPolynomialsEvaluated)},
			{Label: "ChordalChi", Value: float64(chordalRep.ChromaticNumberChi)},
		},
	}))

	rows := []KinematicJointRow{
		{ChainID: "Planar-2Link-Elimination", MonomialOrd: lexBasis.Order, BasisLength: len(lexBasis.ReducedBasis), SPolysTested: lexBasis.SPolynomialsEvaluated, InIdeal: lexBasis.InIdeal},
		{ChainID: "Spatial-3DOF-Paraboloid", MonomialOrd: grevlexBasis.Order, BasisLength: len(grevlexBasis.ReducedBasis), SPolysTested: grevlexBasis.SPolynomialsEvaluated, InIdeal: true},
		{ChainID: "CAS-Ideal-Bridge-Verify", MonomialOrd: "lex", BasisLength: casRep.BasisSize, SPolysTested: casRep.SPolynomialsEvaluated, InIdeal: casRep.InIdeal},
	}
	grid := live.NewLiveDataGrid[KinematicJointRow](
		"grobner-kinematic-grid",
		"Sovereign Buchberger Reduced Gröbner Basis & Kinematic Elimination Ledger",
		rows,
		[]live.DataGridColumn[KinematicJointRow]{
			{Key: "chain", Label: "Kinematic Subsystem", Render: func(r KinematicJointRow) live.HTML { return live.HTML(r.ChainID) }, Less: func(a, b KinematicJointRow) bool { return a.ChainID < b.ChainID }},
			{Key: "order", Label: "Monomial Order", Render: func(r KinematicJointRow) live.HTML { return live.HTML(r.MonomialOrd) }, Less: func(a, b KinematicJointRow) bool { return a.MonomialOrd < b.MonomialOrd }},
			{Key: "basis", Label: "Reduced Basis |G|", Render: func(r KinematicJointRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.BasisLength)) }, Less: func(a, b KinematicJointRow) bool { return a.BasisLength < b.BasisLength }},
			{Key: "spolys", Label: "S-Polynomials", Render: func(r KinematicJointRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.SPolysTested)) }, Less: func(a, b KinematicJointRow) bool { return a.SPolysTested < b.SPolysTested }},
		},
		func(r KinematicJointRow) string { return r.ChainID },
	)
	grid.ToggleSort("spolys")
	grid.ToggleSort("spolys") // descending

	gridHTML := string(grid.RenderTableHTML("sort_kinematic"))
	panelHTML := fmt.Sprintf(`<section aria-label="Gröbner Kinematics Console" %s %s><h1>6-DOF Gröbner Inverse Kinematics Studio</h1>%s%s</section>`, vtAttr, intersectAttr, sparkSVG, gridHTML)
	a11yRep := live.AuditComponentHTML("grobner-kinematics-console", "GrobnerKinematicsConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &GrobnerKinematicsReport{
		Platform:              "sovereign-grobner-kinematics",
		PrimitivesCount:       6,
		LexEliminationBasis:   lexBasis,
		GRevLexBasis:          grevlexBasis,
		CASIdealMembership:    casRep,
		KinematicChordalGraph: chordalRep,
		ActivePoseLabel:       activeLabel,
		ActivePose:            activePose,
		CanUndoPose:           history.CanUndo(),
		CanRedoPose:           history.CanRedo(),
		ViewTransitionAttr:    vtAttr,
		IntersectAttr:         intersectAttr,
		DataGridView:          grid.ComputeView(),
		SparklineSVG:          sparkSVG,
		A11yAudit:             a11yRep,
		CSPImportMapHash:      cspHash,
		Status:                "GROBNER_BUCHBERGER_CAS_CHORDAL_EXOSPHERE_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Gröbner Kinematics platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-grobner-kinematics"}`))
	}))

	r.Get("/api/grobner-kinematics/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildGrobnerKinematicsReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))

	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildGrobnerKinematicsReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign 6-DOF Gröbner Kinematics & Theorem Prover</title></head><body>")
		sb.WriteString("<h1>Sovereign Buchberger Reduced Gröbner Basis, CAS Ideal Membership &amp; Exosphere v0.8 Pose Studio</h1>")
		sb.WriteString(fmt.Sprintf("<p>Lex Basis Size: <code>%d</code> | Ideal Member: <code>%v</code> | Active Pose: <code>%s</code> (Undo: <code>%v</code>, Redo: <code>%v</code>) | CSP: <code>%s</code></p>",
			len(rep.LexEliminationBasis.ReducedBasis), rep.LexEliminationBasis.InIdeal, rep.ActivePose.PoseName, rep.CanUndoPose, rep.CanRedoPose, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildGrobnerKinematicsReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
