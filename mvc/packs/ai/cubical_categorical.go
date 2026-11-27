package ai

import (
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
)

// CubicalCategoricalRequest configures a combined CCHM Cubical Homotopy Type Theory +
// Categorical String-Diagram (SMC / Compact-Closed / Frobenius) optimization & proof check.
type CubicalCategoricalRequest struct {
	WireLabel    string `json:"wire_label,omitempty"`
	TestInputNat int    `json:"test_input_nat,omitempty"`
}

// CubicalCategoricalReport summarizes verified CCHM De Morgan cubical path/Kan judgments
// alongside boundary-type-preserving categorical string-diagram saturation and proof steps.
type CubicalCategoricalReport struct {
	CubicalHomotopy       gentzen.CubicalHomotopyReport    `json:"cubical_homotopy"`
	NormalizedDiagramExpr string                           `json:"normalized_diagram_expr"`
	OriginalDiagramCost   float64                          `json:"original_diagram_cost"`
	OptimizedDiagramCost  float64                          `json:"optimized_diagram_cost"`
	SaturationReport      egraph.SaturationReport          `json:"saturation_report"`
	ProofCertificate      egraph.EquationalProofCertificate `json:"proof_certificate"`
	AllVerified           bool                             `json:"all_verified"`
}

// VerifyCubicalAndCategoricalPipeline executes CCHM De Morgan cubical homotopy verification
// (funext computation, strict sym^2 = id involutivity, singleton contractibility via i/\j,
// transp, and Kan open-box compPath) together with Compact-Closed Zorro Yank/Snake + Special
// Commutative Frobenius spider fusion string-diagram saturation with verified proof certificates.
func VerifyCubicalAndCategoricalPipeline(req CubicalCategoricalRequest) (CubicalCategoricalReport, error) {
	testNat := req.TestInputNat
	if testNat <= 0 {
		testNat = 7
	}
	cubRep, err := gentzen.VerifyCubicalHomotopySuite(testNat)
	if err != nil {
		return CubicalCategoricalReport{}, err
	}

	wire := req.WireLabel
	if wire == "" {
		wire = "Qubit"
	}
	aObj := egraph.ObjWire(wire)

	// Compose Zorro Yank/Snake wire-straightening ((id_A (x) cup_A) ; (cap_A (x) id_A))
	// sequentially with Special Commutative Frobenius special-law loop (delta_A ; mu_A = id_A):
	snake := egraph.DiagSeq(
		egraph.DiagTensor(egraph.DiagId(aObj), egraph.DiagCup(wire)),
		egraph.DiagTensor(egraph.DiagCap(wire), egraph.DiagId(aObj)),
	)
	frobLoop := egraph.DiagSeq(egraph.DiagFrobComul(wire), egraph.DiagFrobMul(wire))
	fullDiag := egraph.DiagSeq(snake, frobLoop)

	startExpr, _, err := egraph.DiagramToExpr(fullDiag)
	if err != nil {
		return CubicalCategoricalReport{}, err
	}
	origCost := egraph.DiagramCost(startExpr.Op, nil)
	for _, c := range startExpr.Children {
		origCost += float64(len(c.String()))
	}

	optExpr, optCost, satRep, cert, err := egraph.OptimizeAndProveStringDiagram(fullDiag, 16, 4000)
	if err != nil {
		return CubicalCategoricalReport{}, err
	}

	cubOK := cubRep.DeMorganAlgebraDualityVerified &&
		cubRep.DeMorganNonBooleanVerified &&
		cubRep.FunExtTypecheckedAndCanonicVerified &&
		cubRep.StrictInvolutiveSymmetryVerified &&
		cubRep.SingletonContractibilityVerified &&
		cubRep.KanCompPathBoundariesVerified &&
		cubRep.GirardParadoxBlocked

	allOK := cubOK &&
		cert.Verified &&
		cert.SignaturePreserved &&
		len(cert.Steps) > 0 &&
		optCost <= 2.5

	return CubicalCategoricalReport{
		CubicalHomotopy:       cubRep,
		NormalizedDiagramExpr: optExpr.String(),
		OriginalDiagramCost:   origCost,
		OptimizedDiagramCost:  optCost,
		SaturationReport:      satRep,
		ProofCertificate:      cert,
		AllVerified:           allOK,
	}, nil
}
