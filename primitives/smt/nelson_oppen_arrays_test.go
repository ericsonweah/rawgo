package smt

import (
	"testing"
)

func TestNelsonOppenUFLRAPromptUnsatAndCertificateVerification(t *testing.T) {
	x, y, z := UVar("x"), UVar("y"), UVar("z")
	// Mixed QF_UFLRA system:
	//   f(x + 1) = g(y)
	//   x + 1 >= y
	//   y >= x + 1
	//   2*f(z) - 2*g(y) > 0
	//   z = x + 1
	constraints := []UFLRAConstraint{
		UEq(UApp("f", UAdd(x, UInt(1))), UApp("g", y)),
		UGe(UAdd(x, UInt(1)), y),
		UGe(y, UAdd(x, UInt(1))),
		UGt(USub(UScale("2", UApp("f", z)), UScale("2", UApp("g", y))), UInt(0)),
		UEq(z, UAdd(x, UInt(1))),
	}

	res, err := SolveUFLRA(constraints)
	if err != nil {
		t.Fatalf("SolveUFLRA error: %v", err)
	}
	if res.Satisfiable {
		t.Fatalf("expected UNSAT for entailed interface equality + congruence, got SAT: %+v", res.RatModel)
	}
	if !res.CertificateVerified || res.UnsatCertificate == nil {
		t.Fatalf("expected verified UFLRAUnsatCertificate, got verified=%v cert=%v", res.CertificateVerified, res.UnsatCertificate)
	}
	cert := *res.UnsatCertificate
	if len(cert.Purifications) == 0 || len(cert.LRAImpliedEqualities) == 0 || len(cert.EUFCongruenceSteps) == 0 {
		t.Fatalf("expected purifications, LRA implied equalities, and EUF congruence steps; got pur=%d lraEq=%d eufEq=%d",
			len(cert.Purifications), len(cert.LRAImpliedEqualities), len(cert.EUFCongruenceSteps))
	}
	if cert.ConflictKind != "lra" || cert.FinalLRAFarkas == nil {
		t.Fatalf("expected final LRA Farkas conflict, got kind=%q", cert.ConflictKind)
	}
	if !VerifyUFLRAUnsatCertificate(constraints, cert) {
		t.Fatalf("VerifyUFLRAUnsatCertificate rejected valid certificate")
	}

	// Soundness check 1: Tamper with an LRA implied equality Farkas multiplier
	tamperedStep := cert
	tamperedSteps := append([]UFLRAProofStep(nil), cert.Steps...)
	for i := range tamperedSteps {
		if tamperedSteps[i].Kind == "lra_implied_eq" && tamperedSteps[i].LRAEq != nil {
			badEq := *tamperedSteps[i].LRAEq
			badMults := append([]FarkasMultiplier(nil), badEq.PosDiffFarkas.Multipliers...)
			badMults[0].Multiplier = "999"
			badEq.PosDiffFarkas.Multipliers = badMults
			tamperedSteps[i].LRAEq = &badEq
			break
		}
	}
	tamperedStep.Steps = tamperedSteps
	if VerifyUFLRAUnsatCertificate(constraints, tamperedStep) {
		t.Fatalf("VerifyUFLRAUnsatCertificate accepted tampered LRA implied-equality Farkas multiplier")
	}

	// Soundness check 2: Tamper with final Farkas certificate
	tamperedFinal := cert
	badFinal := *cert.FinalLRAFarkas
	badFinalMults := append([]FarkasMultiplier(nil), badFinal.Multipliers...)
	badFinalMults[0].Multiplier = "777"
	badFinal.Multipliers = badFinalMults
	tamperedFinal.FinalLRAFarkas = &badFinal
	if VerifyUFLRAUnsatCertificate(constraints, tamperedFinal) {
		t.Fatalf("VerifyUFLRAUnsatCertificate accepted tampered FinalLRAFarkas")
	}
}

func TestNelsonOppenBidirectionalPingPongAndConvexModelSeparation(t *testing.T) {
	// 1. Multi-hop bidirectional EUF -> LRA -> EUF refutation:
	//    a = b  (EUF -> f(a) = f(b))
	//    u = f(a) + 3,  v = f(b) + 3  (LRA -> 2*u - 1 = 2*v - 1)
	//    h(2*u - 1) != h(2*v - 1)     (EUF conflict!)
	a, b, u, v := UVar("a"), UVar("b"), UVar("u"), UVar("v")
	pingPong := []UFLRAConstraint{
		UEq(a, b),
		UEq(u, UAdd(UApp("f", a), UInt(3))),
		UEq(v, UAdd(UApp("f", b), UInt(3))),
		UNeq(
			UApp("h", USub(UScale("2", u), UInt(1))),
			UApp("h", USub(UScale("2", v), UInt(1))),
		),
	}
	resUnsat, err := SolveUFLRA(pingPong)
	if err != nil {
		t.Fatalf("SolveUFLRA ping-pong error: %v", err)
	}
	if resUnsat.Satisfiable || !resUnsat.CertificateVerified {
		t.Fatalf("expected verified UNSAT on EUF->LRA->EUF ping-pong, got sat=%v verified=%v", resUnsat.Satisfiable, resUnsat.CertificateVerified)
	}
	if resUnsat.UnsatCertificate.ConflictKind != "euf" {
		t.Fatalf("expected EUF disequality conflict kind, got %q", resUnsat.UnsatCertificate.ConflictKind)
	}

	// 2. Satisfiable QF_UFLRA requiring strict convex separation so non-equivalent interface
	//    terms receive distinct rational assignments without colliding in FuncInterpretation!
	x, y, z := UVar("x"), UVar("y"), UVar("z")
	satFormula := []UFLRAConstraint{
		UGe(x, UInt(0)),
		UGe(y, UInt(0)),
		UGe(z, UInt(0)),
		ULe(UAdd(x, y, z), UInt(10)),
		UNeq(UApp("f", UAdd(x, UInt(1))), UApp("f", UAdd(y, UInt(1)))),
		UNeq(UApp("f", UAdd(y, UInt(1))), UApp("f", UAdd(z, UInt(1)))),
		UNeq(UApp("f", UAdd(x, UInt(1))), UApp("f", UAdd(z, UInt(1)))),
		UGt(UAdd(UApp("f", UAdd(x, UInt(1))), UConst("1/2")), UApp("f", UAdd(y, UInt(1)))),
	}
	resSat, err := SolveUFLRA(satFormula)
	if err != nil {
		t.Fatalf("SolveUFLRA SAT error: %v", err)
	}
	if !resSat.Satisfiable || !resSat.CertificateVerified {
		t.Fatalf("expected verified SAT model, got sat=%v verified=%v", resSat.Satisfiable, resSat.CertificateVerified)
	}
	if !VerifyUFLRAModel(satFormula, resSat) {
		t.Fatalf("VerifyUFLRAModel failed on returned SAT result")
	}
	if len(resSat.FuncModel["f"]) != 3 {
		t.Fatalf("expected 3 distinct argument entries in FuncModel[f], got %+v", resSat.FuncModel["f"])
	}
}

func TestMcCarthyArraysReadOverWriteExtensionalityAndLedgerInvariants(t *testing.T) {
	// 1. McCarthy Read-Over-Write + LRA index disequality (UNSAT):
	//    i + 1 <= j  =>  i != j  =>  select(store(store(a, i, 10), j, 20), i) == 10, refuting > 10.
	a, i, j := UVar("a"), UVar("i"), UVar("j")
	rowUnsat := []UFLRAConstraint{
		ULe(UAdd(i, UInt(1)), j),
		UGt(Select(Store(Store(a, i, UInt(10)), j, UInt(20)), i), UInt(10)),
	}
	resROW, err := SolveArrayUFLRA(rowUnsat)
	if err != nil {
		t.Fatalf("SolveArrayUFLRA ROW error: %v", err)
	}
	if resROW.Satisfiable || !resROW.CertificateVerified {
		t.Fatalf("expected verified UNSAT for ROW + LRA, got sat=%v verified=%v", resROW.Satisfiable, resROW.CertificateVerified)
	}

	// 2. McCarthy Extensionality: redundant overwrite store(store(a, i, v1), i, v2) != store(a, i, v2) -> UNSAT!
	v1, v2 := UVar("v1"), UVar("v2")
	extOverwrite := []UFLRAConstraint{
		UNeq(
			Store(Store(a, i, v1), i, v2),
			Store(a, i, v2),
		),
	}
	resExt, err := SolveArrayUFLRA(extOverwrite)
	if err != nil {
		t.Fatalf("SolveArrayUFLRA extensionality error: %v", err)
	}
	if resExt.Satisfiable || !resExt.CertificateVerified || resExt.ExtensionalityInstantiations == 0 {
		t.Fatalf("expected verified UNSAT with extensionality instantiation, got sat=%v verified=%v ext=%d",
			resExt.Satisfiable, resExt.CertificateVerified, resExt.ExtensionalityInstantiations)
	}
	// Tamper witness freshness in extensionality certificate -> must reject!
	badCert := *resExt.UnsatCertificate
	badRoot := *badCert.Root
	if badRoot.AxiomKind == "extensionality" {
		badRoot.WitnessVar = "i" // collides with existing variable i!
		badCert.Root = &badRoot
		if VerifyArrayUFLRAUnsatCertificate(extOverwrite, badCert) {
			t.Fatalf("VerifyArrayUFLRAUnsatCertificate accepted non-fresh Skolem witness variable")
		}
	}

	// 3. Commuting independent writes: i != j => store(store(a, i, v1), j, v2) == store(store(a, j, v2), i, v1)
	extCommute := []UFLRAConstraint{
		UNeq(i, j),
		UNeq(
			Store(Store(a, i, v1), j, v2),
			Store(Store(a, j, v2), i, v1),
		),
	}
	resCommute, err := SolveArrayUFLRA(extCommute)
	if err != nil {
		t.Fatalf("SolveArrayUFLRA commuting writes error: %v", err)
	}
	if resCommute.Satisfiable || !resCommute.CertificateVerified {
		t.Fatalf("expected verified UNSAT on commuting array writes, got sat=%v verified=%v", resCommute.Satisfiable, resCommute.CertificateVerified)
	}

	// 4. Smart-Contract Ledger Map-Update Invariants (QF_AUFLRA):
	//    bal1 = store(bal0, alice, select(bal0, alice) - amt - fee(amt))
	//    bal2 = store(bal1, bob, select(bal1, bob) + amt)
	//    bal3 = store(bal2, treasury, select(bal2, treasury) + fee(amt))
	bal0, bal1, bal2, bal3 := UVar("bal0"), UVar("bal1"), UVar("bal2"), UVar("bal3")
	alice, bob, treasury, carol := UVar("alice"), UVar("bob"), UVar("treasury"), UVar("carol")
	amt := UVar("amt")
	feeAmt := UApp("fee", amt)

	baseLedger := []UFLRAConstraint{
		UNeq(alice, bob),
		UNeq(alice, treasury),
		UNeq(bob, treasury),
		UNeq(carol, alice),
		UNeq(carol, bob),
		UNeq(carol, treasury),
		UGt(amt, UInt(0)),
		UGe(feeAmt, UInt(0)),
		UGe(Select(bal0, alice), UAdd(amt, feeAmt)),
		UEq(bal1, Store(bal0, alice, USub(Select(bal0, alice), UAdd(amt, feeAmt)))),
		UEq(bal2, Store(bal1, bob, UAdd(Select(bal1, bob), amt))),
		UEq(bal3, Store(bal2, treasury, UAdd(Select(bal2, treasury), feeAmt))),
	}

	// 4a. Prove SAT and verify concrete ArrayModel on valid execution trace
	satTrace := append(append([]UFLRAConstraint(nil), baseLedger...),
		UEq(Select(bal0, alice), UInt(1000)),
		UEq(Select(bal0, bob), UInt(250)),
		UEq(Select(bal0, treasury), UInt(50)),
		UEq(amt, UInt(300)),
		UEq(feeAmt, UInt(5)),
	)
	resLedgerSat, err := SolveArrayUFLRA(satTrace)
	if err != nil {
		t.Fatalf("SolveArrayUFLRA ledger SAT error: %v", err)
	}
	if !resLedgerSat.Satisfiable || !resLedgerSat.CertificateVerified {
		t.Fatalf("expected verified SAT on valid ledger transfer, got sat=%v verified=%v", resLedgerSat.Satisfiable, resLedgerSat.CertificateVerified)
	}
	if !VerifyArrayUFLRAModel(satTrace, resLedgerSat) {
		t.Fatalf("VerifyArrayUFLRAModel failed on valid ledger transfer")
	}
	aliceIdx := resLedgerSat.RatModel["alice"]
	bobIdx := resLedgerSat.RatModel["bob"]
	treasuryIdx := resLedgerSat.RatModel["treasury"]
	if got := resLedgerSat.ArrayModel["bal3"].Lookup(aliceIdx); got != "695" {
		t.Fatalf("post-transfer alice balance = %s, want 695", got)
	}
	if got := resLedgerSat.ArrayModel["bal3"].Lookup(bobIdx); got != "550" {
		t.Fatalf("post-transfer bob balance = %s, want 550", got)
	}
	if got := resLedgerSat.ArrayModel["bal3"].Lookup(treasuryIdx); got != "55" {
		t.Fatalf("post-transfer treasury balance = %s, want 55", got)
	}

	// 4b. Prove Total Supply Conservation Invariant holds symbolically for ALL balances, amounts, and fees!
	supplyViolation := append(append([]UFLRAConstraint(nil), baseLedger...),
		UNeq(
			UAdd(Select(bal3, alice), Select(bal3, bob), Select(bal3, treasury)),
			UAdd(Select(bal0, alice), Select(bal0, bob), Select(bal0, treasury)),
		),
	)
	resSupply, err := SolveArrayUFLRA(supplyViolation)
	if err != nil {
		t.Fatalf("SolveArrayUFLRA supply conservation error: %v", err)
	}
	if resSupply.Satisfiable || !resSupply.CertificateVerified {
		t.Fatalf("expected verified UNSAT proving symbolic total-supply conservation, got sat=%v verified=%v",
			resSupply.Satisfiable, resSupply.CertificateVerified)
	}

	// 4c. Prove Frame Isolation Invariant: non-participant carol's balance NEVER changes!
	frameViolation := append(append([]UFLRAConstraint(nil), baseLedger...),
		UNeq(Select(bal3, carol), Select(bal0, carol)),
	)
	resFrame, err := SolveArrayUFLRA(frameViolation)
	if err != nil {
		t.Fatalf("SolveArrayUFLRA frame isolation error: %v", err)
	}
	if resFrame.Satisfiable || !resFrame.CertificateVerified {
		t.Fatalf("expected verified UNSAT proving non-participant frame isolation, got sat=%v verified=%v",
			resFrame.Satisfiable, resFrame.CertificateVerified)
	}
}

func BenchmarkNelsonOppenUFLRAAndArrays(b *testing.B) {
	x, y, z := UVar("x"), UVar("y"), UVar("z")
	uflraBench := []UFLRAConstraint{
		UEq(UApp("f", UAdd(x, UInt(1))), UApp("g", y)),
		UGe(UAdd(x, UInt(1)), y),
		UGe(y, UAdd(x, UInt(1))),
		UGt(USub(UScale("2", UApp("f", z)), UScale("2", UApp("g", y))), UInt(0)),
		UEq(z, UAdd(x, UInt(1))),
	}

	bal0, bal1, bal2 := UVar("bal0"), UVar("bal1"), UVar("bal2")
	alice, bob, amt := UVar("alice"), UVar("bob"), UVar("amt")
	arrayBench := []UFLRAConstraint{
		UNeq(alice, bob),
		UGt(amt, UInt(0)),
		UEq(bal1, Store(bal0, alice, USub(Select(bal0, alice), amt))),
		UEq(bal2, Store(bal1, bob, UAdd(Select(bal1, bob), amt))),
		UNeq(
			UAdd(Select(bal2, alice), Select(bal2, bob)),
			UAdd(Select(bal0, alice), Select(bal0, bob)),
		),
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r1, err := SolveUFLRA(uflraBench)
		if err != nil || r1.Satisfiable || !r1.CertificateVerified {
			b.Fatalf("unexpected SolveUFLRA result: %v %+v", err, r1)
		}
		r2, err := SolveArrayUFLRA(arrayBench)
		if err != nil || r2.Satisfiable || !r2.CertificateVerified {
			b.Fatalf("unexpected SolveArrayUFLRA result: %v %+v", err, r2)
		}
	}
}
