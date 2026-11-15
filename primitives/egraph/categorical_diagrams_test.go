package egraph

import (
	"errors"
	"testing"
)

func TestCategoricalSMCYankSnakeFrobeniusAndProofCertificate(t *testing.T) {
	// Construct a composite Compact-Closed + Frobenius + Braided SMC morphism:
	//   d1 = ((id_A (x) cup_A) ; (cap_A (x) id_A)) ; (frob_comul_A ; frob_mul_A) ; f
	//   where f : A -> B.
	// By Zorro's Yank/Snake law + Special Frobenius bubble pop + categorical left identity:
	//   d1 == id_A ; id_A ; f == f : A -> B!
	wA := ObjWire("A")
	wB := ObjWire("B")

	yankSnake := DiagSeq(
		DiagTensor(DiagId(wA), DiagCup("A")),
		DiagTensor(DiagCap("A"), DiagId(wA)),
	)
	frobBubble := DiagSeq(DiagFrobComul("A"), DiagFrobMul("A"))
	fBox := DiagBox("f", wA, wB)

	composite := DiagSeq(DiagSeq(yankSnake, frobBubble), fBox)

	optExpr, optCost, satRep, cert, err := OptimizeAndProveStringDiagram(composite, 20, 4000)
	if err != nil {
		t.Fatalf("OptimizeAndProveStringDiagram failed: %v", err)
	}
	if optExpr.String() != "box:f" {
		t.Fatalf("expected optimal simplified diagram 'box:f', got %q (cost=%.2f, sat=%+v)", optExpr.String(), optCost, satRep)
	}
	if !cert.Verified || !cert.SignaturePreserved || len(cert.Steps) < 2 {
		t.Fatalf("expected verified step-by-step equational proof certificate, got %+v", cert)
	}
	if !cert.Signature.Dom.Equal(wA) || !cert.Signature.Cod.Equal(wB) {
		t.Fatalf("expected preserved boundary A -> B, got %+v", cert.Signature)
	}
}

func TestCategoricalInterchangeAndBoundaryMismatchRejection(t *testing.T) {
	wA := ObjWire("A")
	wB := ObjWire("B")
	wC := ObjWire("C")

	// 1. Ill-typed sequential composition (A -> B) ; (C -> A) MUST fail closed!
	bad := DiagSeq(DiagBox("f", wA, wB), DiagBox("g", wC, wA))
	if _, err := TypecheckDiagram(bad); !errors.Is(err, ErrDiagramBoundaryMismatch) {
		t.Fatalf("expected ErrDiagramBoundaryMismatch, got %v", err)
	}

	// 2. Typed Bifunctorial Interchange + Symmetry Involution:
	//    ((swap_{A,B} ; swap_{B,A}) ; (f (x) g)) == f (x) g : A*B -> B*C
	f := DiagBox("f", wA, wB)
	g := DiagBox("g", wB, wC)
	doubleSwapThenFG := DiagSeq(
		DiagSeq(DiagSwap(wA, wB), DiagSwap(wB, wA)),
		DiagTensor(f, g),
	)
	optExpr, _, _, cert, err := OptimizeAndProveStringDiagram(doubleSwapThenFG, 20, 4000)
	if err != nil {
		t.Fatalf("OptimizeAndProveStringDiagram doubleSwap failed: %v", err)
	}
	if optExpr.String() != "(ten box:f box:g)" {
		t.Fatalf("expected '(ten box:f box:g)', got %q", optExpr.String())
	}
	if !cert.Verified || !cert.SignaturePreserved {
		t.Fatalf("expected verified interchange+swap certificate, got %+v", cert)
	}
}

func BenchmarkCategoricalSMCStringDiagramSaturation(b *testing.B) {
	wA := ObjWire("A")
	wB := ObjWire("B")
	diag := DiagSeq(
		DiagSeq(
			DiagTensor(DiagId(wA), DiagCup("A")),
			DiagTensor(DiagCap("A"), DiagId(wA)),
		),
		DiagSeq(
			DiagSeq(DiagFrobComul("A"), DiagFrobMul("A")),
			DiagBox("f", wA, wB),
		),
	)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		opt, _, _, cert, err := OptimizeAndProveStringDiagram(diag, 15, 2000)
		if err != nil || !cert.Verified || opt.String() != "box:f" {
			b.Fatalf("SMC benchmark failed: err=%v opt=%v", err, opt)
		}
	}
}
