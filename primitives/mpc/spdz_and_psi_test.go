package mpc

import (
	"errors"
	"math/big"
	"reflect"
	"testing"
)

func TestMersenne127FieldArithmeticAgainstBigInt(t *testing.T) {
	p := SPDZPrime()
	edgeCases := []*big.Int{
		big.NewInt(0),
		big.NewInt(1),
		big.NewInt(2),
		new(big.Int).SetUint64(^uint64(0)),
		new(big.Int).Sub(p, big.NewInt(1)),
		new(big.Int).Sub(p, big.NewInt(2)),
		new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 95), big.NewInt(123456789)),
	}
	for i := 0; i < 64; i++ {
		r, err := randomSPDZElement()
		if err != nil {
			t.Fatalf("randomSPDZElement failed: %v", err)
		}
		edgeCases = append(edgeCases, r.BigInt())
	}

	for i := 0; i < len(edgeCases); i++ {
		aBig := edgeCases[i]
		a := SPDZElementFromBig(aBig)
		if a.BigInt().Cmp(new(big.Int).Mod(aBig, p)) != 0 {
			t.Fatalf("round-trip mismatch for %s", aBig.String())
		}
		for j := 0; j < 12 && j < len(edgeCases); j++ {
			bBig := edgeCases[j]
			b := SPDZElementFromBig(bBig)

			wantAdd := new(big.Int).Mod(new(big.Int).Add(aBig, bBig), p)
			if got := m127Add(a, b).BigInt(); got.Cmp(wantAdd) != 0 {
				t.Fatalf("m127Add mismatch: got %s, want %s", got, wantAdd)
			}

			wantSub := new(big.Int).Mod(new(big.Int).Sub(aBig, bBig), p)
			if got := m127Sub(a, b).BigInt(); got.Cmp(wantSub) != 0 {
				t.Fatalf("m127Sub mismatch: got %s, want %s", got, wantSub)
			}

			wantMul := new(big.Int).Mod(new(big.Int).Mul(aBig, bBig), p)
			if got := m127Mul(a, b).BigInt(); got.Cmp(wantMul) != 0 {
				t.Fatalf("m127Mul mismatch for %s * %s: got %s, want %s", aBig, bBig, got, wantMul)
			}
		}
	}

	for _, sv := range []int64{0, 1, -1, 42, -42, 9876543210, -9876543210} {
		el := SPDZElementFromInt64(sv)
		if got := el.SignedInt64(); got != sv {
			t.Fatalf("SignedInt64 mismatch: got %d, want %d", got, sv)
		}
	}
}

func TestSPDZMaliciouslySecureArithmeticMACCheckAndTamperDetection(t *testing.T) {
	// Evaluate f(x, y, z) = ((x + 17) * (y - z)) * 3 + 1000 over F_{2^127-1} across 5 parties
	// Let x = 500, y = 900, z = 250:
	// (500 + 17) * (900 - 250) * 3 + 1000 = 517 * 650 * 3 + 1000 = 336050 * 3 + 1000 = 1009150
	engine, err := NewSPDZEngine(5)
	if err != nil {
		t.Fatalf("NewSPDZEngine(5) failed: %v", err)
	}

	x, err := engine.ShareSignedInt64(500)
	if err != nil {
		t.Fatalf("ShareSignedInt64 failed: %v", err)
	}
	y, err := engine.ShareSignedInt64(900)
	if err != nil {
		t.Fatalf("ShareSignedInt64 failed: %v", err)
	}
	z, err := engine.ShareSignedInt64(250)
	if err != nil {
		t.Fatalf("ShareSignedInt64 failed: %v", err)
	}

	xPlus17, err := SPDZAddConst(engine, x, SPDZElementFromInt64(17))
	if err != nil {
		t.Fatalf("SPDZAddConst failed: %v", err)
	}
	yMinusZ, err := SPDZSub(y, z)
	if err != nil {
		t.Fatalf("SPDZSub failed: %v", err)
	}

	triples, err := SPDZGenerateTriples(engine, 2)
	if err != nil {
		t.Fatalf("SPDZGenerateTriples failed: %v", err)
	}
	prod, err := SPDZMultiply(engine, xPlus17, yMinusZ, triples[0])
	if err != nil {
		t.Fatalf("SPDZMultiply failed: %v", err)
	}
	scaled, err := SPDZScale(prod, SPDZElementFromUint64(3))
	if err != nil {
		t.Fatalf("SPDZScale failed: %v", err)
	}
	finalOut, err := SPDZAddConst(engine, scaled, SPDZElementFromUint64(1000))
	if err != nil {
		t.Fatalf("SPDZAddConst failed: %v", err)
	}

	vals, tr, err := SPDZOpenAndVerify(engine, finalOut)
	if err != nil {
		t.Fatalf("SPDZOpenAndVerify failed on honest execution: %v", err)
	}
	if got := vals[0].SignedInt64(); got != 1009150 {
		t.Fatalf("expected 1009150, got %d", got)
	}
	if !tr.TotalSigma.IsZero() || len(tr.Commitments) != 5 {
		t.Fatalf("expected valid 5-party SHA-256 commit-then-open transcript with TotalSigma == 0")
	}

	// Adversarial Case 1: Malicious party 2 tampers with its output value share by +1
	tamperedOut := finalOut.Clone()
	tamperedOut.Shares[2].Value = m127Add(tamperedOut.Shares[2].Value, SPDZElementFromUint64(1))
	if _, _, err := SPDZOpenAndVerify(engine, tamperedOut); !errors.Is(err, ErrSPDZMACVerificationFailed) {
		t.Fatalf("expected ErrSPDZMACVerificationFailed when party 2 tampers with value share, got %v", err)
	}

	// Adversarial Case 2: Malicious party 4 tampers with Beaver triple C share before multiplication
	corruptTriple := &SPDZTriple{
		A: triples[1].A.Clone(),
		B: triples[1].B.Clone(),
		C: triples[1].C.Clone(),
	}
	corruptTriple.C.Shares[4].Value = m127Add(corruptTriple.C.Shares[4].Value, SPDZElementFromUint64(99))
	badProd, err := SPDZMultiply(engine, x, y, corruptTriple)
	if err != nil {
		t.Fatalf("SPDZMultiply failed: %v", err)
	}
	if _, _, err := SPDZOpenAndVerify(engine, badProd); !errors.Is(err, ErrSPDZMACVerificationFailed) {
		t.Fatalf("expected ErrSPDZMACVerificationFailed on corrupted Beaver product, got %v", err)
	}

	// Adversarial Case 3: Rushing adversary attempts to equivocate sigma_k after committing SHA-256 digest
	equivSigmas := append([]SPDZElement(nil), tr.SigmaShares...)
	equivSigmas[4] = m127Add(equivSigmas[4], SPDZElementFromUint64(1))
	if _, err := VerifySPDZCommitOpenings(tr.Commitments, equivSigmas, tr.Nonces); !errors.Is(err, ErrSPDZCommitmentMismatch) {
		t.Fatalf("expected ErrSPDZCommitmentMismatch on SHA-256 commit equivocation, got %v", err)
	}
}

func TestComputeConfidentialNetExposureSPDZAndECDHPSI(t *testing.T) {
	// 1. 4 clearing members holding private signed exposures across 4 counterparties:
	// Counterparty 0: +500 - 300 + 100 - 50  = +250
	// Counterparty 1: -200 - 150 + 50  - 100 = -400
	// Counterparty 2: +150 - 150 + 200 - 200 =    0
	// Counterparty 3: +300 +  50 -  50 +  50 = +350
	// NetPositions = [250, -400, 0, 350]
	// GrossNetExposure = |250| + |-400| + |0| + |350| = 1000
	// SumSquaredNetExposure = 62500 + 160000 + 0 + 122500 = 345000
	// AggregateDirectional = 250 - 400 + 0 + 350 = +200
	// HHI Bps = round(10000 * 345000 / 1000^2) = 3450 bps
	books := [][]int64{
		{500, -200, 150, 300},
		{-300, -150, -150, 50},
		{100, 50, 200, -50},
		{-50, -100, -200, 50},
	}
	report, err := ComputeConfidentialNetExposureSPDZ(books)
	if err != nil {
		t.Fatalf("ComputeConfidentialNetExposureSPDZ failed: %v", err)
	}
	wantNet := []int64{250, -400, 0, 350}
	if !reflect.DeepEqual(report.NetPositions, wantNet) {
		t.Fatalf("expected NetPositions %v, got %v", wantNet, report.NetPositions)
	}
	if report.GrossNetExposure != 1000 {
		t.Fatalf("expected GrossNetExposure 1000, got %d", report.GrossNetExposure)
	}
	if report.AggregateDirectional != 200 {
		t.Fatalf("expected AggregateDirectional 200, got %d", report.AggregateDirectional)
	}
	if report.SumSquaredNetExposure.Cmp(big.NewInt(345000)) != 0 {
		t.Fatalf("expected SumSquaredNetExposure 345000, got %s", report.SumSquaredNetExposure)
	}
	if report.HHIConcentrationBps != 3450 {
		t.Fatalf("expected HHIConcentrationBps 3450, got %d", report.HHIConcentrationBps)
	}

	// 2. ECDH Private Set Intersection for bilateral trade compression
	deskALEIs := []string{
		"LEI:5493001KJTIIGC8Y1R12",
		"LEI:213800D1EI4B9WTWWD28",
		"LEI:7H6GLXDRUGQFU57RNE97",
		"LEI:969500UP76J52A9OXU27",
		"LEI:5493001KJTIIGC8Y1R12", // duplicate in A
	}
	deskBLEIs := []string{
		"LEI:851WYGNLUQLFZBSYGB56",
		"LEI:7H6GLXDRUGQFU57RNE97",
		"LEI:5493001KJTIIGC8Y1R12",
		"LEI:391200FJBNU0YW987L26",
	}
	psi, err := RunECDHPrivateSetIntersection(deskALEIs, deskBLEIs)
	if err != nil {
		t.Fatalf("RunECDHPrivateSetIntersection failed: %v", err)
	}
	wantIntersection := []string{
		"LEI:5493001KJTIIGC8Y1R12",
		"LEI:7H6GLXDRUGQFU57RNE97",
	}
	if psi.Cardinality != 2 || !reflect.DeepEqual(psi.Intersection, wantIntersection) {
		t.Fatalf("expected PSI intersection %v, got %v (card=%d)", wantIntersection, psi.Intersection, psi.Cardinality)
	}
	if psi.BlindedSetACount != 4 || psi.BlindedSetBCount != 4 {
		t.Fatalf("expected deduplicated blind counts 4 and 4, got %d and %d", psi.BlindedSetACount, psi.BlindedSetBCount)
	}
}

func BenchmarkSPDZMultiplyAndMACCheck4Parties(b *testing.B) {
	engine, err := NewSPDZEngine(4)
	if err != nil {
		b.Fatal(err)
	}
	x, _ := engine.ShareSignedInt64(123456)
	y, _ := engine.ShareSignedInt64(654321)
	triples, err := SPDZGenerateTriples(engine, 1)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		prod, err := SPDZMultiply(engine, x, y, triples[0])
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := SPDZOpenAndVerify(engine, prod); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkConfidentialNetExposureSPDZ(b *testing.B) {
	books := [][]int64{
		{500, -200, 150, 300, -120, 80, 410, -90},
		{-300, -150, -150, 50, 200, -60, -110, 140},
		{100, 50, 200, -50, -80, 40, -200, -50},
		{-50, -100, -200, 50, 50, -20, 100, 25},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeConfidentialNetExposureSPDZ(books); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkECDHPrivateSetIntersection32x32(b *testing.B) {
	setA := make([]string, 32)
	setB := make([]string, 32)
	for i := 0; i < 32; i++ {
		setA[i] = "TRADE-ID-A-" + string(rune('A'+i))
		if i%2 == 0 {
			setB[i] = setA[i]
		} else {
			setB[i] = "TRADE-ID-B-" + string(rune('A'+i))
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := RunECDHPrivateSetIntersection(setA, setB)
		if err != nil || res.Cardinality != 16 {
			b.Fatalf("unexpected PSI result: card=%v err=%v", res, err)
		}
	}
}
