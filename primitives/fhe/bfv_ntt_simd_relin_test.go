package fhe

import (
	"math/big"
	"reflect"
	"testing"
)

func referenceNegacyclicModQ(a, b []uint64, q uint64) []uint64 {
	n := len(a)
	out := make([]uint64, n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			prod := mulMod64(a[i], b[j], q)
			if i+j < n {
				out[i+j] = addMod64(out[i+j], prod, q)
			} else {
				out[i+j-n] = subMod64(out[i+j-n], prod, q)
			}
		}
	}
	return out
}

func referenceScaleProductBigInt(a, b []uint64, q, t uint64) []uint64 {
	n := len(a)
	qBig := new(big.Int).SetUint64(q)
	halfQ := new(big.Int).SetUint64(q / 2)
	tBig := new(big.Int).SetUint64(t)

	centered := func(v uint64) *big.Int {
		if v <= q/2 {
			return new(big.Int).SetUint64(v)
		}
		return new(big.Int).Neg(new(big.Int).SetUint64(q - v))
	}

	aSign := make([]*big.Int, n)
	bSign := make([]*big.Int, n)
	for i := 0; i < n; i++ {
		aSign[i] = centered(a[i])
		bSign[i] = centered(b[i])
	}

	out := make([]uint64, n)
	for k := 0; k < n; k++ {
		acc := big.NewInt(0)
		for i := 0; i < n; i++ {
			j1 := k - i
			if j1 >= 0 && j1 < n {
				acc.Add(acc, new(big.Int).Mul(aSign[i], bSign[j1]))
			}
			j2 := n + k - i
			if j2 >= 0 && j2 < n {
				acc.Sub(acc, new(big.Int).Mul(aSign[i], bSign[j2]))
			}
		}
		acc.Mul(acc, tBig)
		isNeg := acc.Sign() < 0
		mag := new(big.Int).Abs(acc)
		mag.Add(mag, halfQ)
		mag.Div(mag, qBig)
		mag.Mod(mag, qBig)
		if isNeg && mag.Sign() != 0 {
			mag.Sub(qBig, mag)
		}
		out[k] = mag.Uint64()
	}
	return out
}

func TestNegacyclicNTTAndThreePrimeTensorScalingExactness(t *testing.T) {
	params := DefaultBFVParams()
	a, err := sampleUniformPoly(params.N, params.Q)
	if err != nil {
		t.Fatalf("sampleUniformPoly failed: %v", err)
	}
	b, err := sampleUniformPoly(params.N, params.Q)
	if err != nil {
		t.Fatalf("sampleUniformPoly failed: %v", err)
	}

	aHat, err := NTTForward(params, a)
	if err != nil {
		t.Fatalf("NTTForward failed: %v", err)
	}
	aRec, err := NTTInverse(params, aHat)
	if err != nil {
		t.Fatalf("NTTInverse failed: %v", err)
	}
	if !reflect.DeepEqual(aRec, a) {
		t.Fatalf("NTTInverse(NTTForward(a)) mismatch")
	}

	bHat, err := NTTForward(params, b)
	if err != nil {
		t.Fatalf("NTTForward failed: %v", err)
	}
	prodHat := make([]uint64, params.N)
	for i := 0; i < params.N; i++ {
		prodHat[i] = mulMod64(aHat[i], bHat[i], params.Q)
	}
	gotConv, err := NTTInverse(params, prodHat)
	if err != nil {
		t.Fatalf("NTTInverse failed: %v", err)
	}
	wantConv := referenceNegacyclicModQ(a, b, params.Q)
	if !reflect.DeepEqual(gotConv, wantConv) {
		t.Fatalf("negacyclic NTT convolution mismatch against reference O(N^2) multiplier")
	}

	// Verify 3-prime Garner CRT + 192-bit floor((t*P_k + q/2)/q) mod q against *big.Int reference!
	aux := params.tensor
	r1 := aux.tbl1.mulNegacyclic(mapCenteredToAuxMod(a, params.Q, aux.p1), mapCenteredToAuxMod(b, params.Q, aux.p1))
	r2 := aux.tbl2.mulNegacyclic(mapCenteredToAuxMod(a, params.Q, aux.p2), mapCenteredToAuxMod(b, params.Q, aux.p2))
	r3 := aux.tbl3.mulNegacyclic(mapCenteredToAuxMod(a, params.Q, aux.p3), mapCenteredToAuxMod(b, params.Q, aux.p3))

	gotScaled := make([]uint64, params.N)
	for i := 0; i < params.N; i++ {
		gotScaled[i] = reconstructAndScaleByTOverQ(r1[i], r2[i], r3[i], params.Q, params.T, aux)
	}
	wantScaled := referenceScaleProductBigInt(a, b, params.Q, params.T)
	if !reflect.DeepEqual(gotScaled, wantScaled) {
		t.Fatalf("3-prime NTT Garner scaling mismatch against *big.Int reference")
	}
}

func TestBFVSIMDBatchingDepth2MulRelinGaloisRotationsAndPortfolioDotProduct(t *testing.T) {
	params := DefaultBFVParams()
	enc, err := NewBFVEncoder(params)
	if err != nil {
		t.Fatalf("NewBFVEncoder failed: %v", err)
	}
	keys, err := BFVKeyGen(params)
	if err != nil {
		t.Fatalf("BFVKeyGen failed: %v", err)
	}

	n := params.N
	tMod := int64(params.T)

	// 1. Prepare 4 vectors of 256 parallel slots and evaluate a Depth-2 multiplicative circuit:
	// out_j = (a_j * b_j) * (c_j * d_j) + (a_j - d_j) (mod t)
	vecA := make([]int64, n)
	vecB := make([]int64, n)
	vecC := make([]int64, n)
	vecD := make([]int64, n)
	wantDepth2 := make([]int64, n)

	for j := 0; j < n; j++ {
		vecA[j] = int64((3*j + 7) % 100)
		vecB[j] = int64((5*j + 11) % 90)
		vecC[j] = int64((2*j + 13) % 80)
		vecD[j] = int64((7*j + 3) % 70)

		ab := (vecA[j] * vecB[j]) % tMod
		cd := (vecC[j] * vecD[j]) % tMod
		abcd := (ab * cd) % tMod
		diff := (vecA[j] - vecD[j] + tMod) % tMod
		wantDepth2[j] = (abcd + diff) % tMod
	}

	ctA, err := BFVEncryptSIMD(params, enc, keys.PublicKey, vecA)
	if err != nil {
		t.Fatalf("BFVEncryptSIMD(A) failed: %v", err)
	}
	ctB, err := BFVEncryptSIMD(params, enc, keys.PublicKey, vecB)
	if err != nil {
		t.Fatalf("BFVEncryptSIMD(B) failed: %v", err)
	}
	ctC, err := BFVEncryptSIMD(params, enc, keys.PublicKey, vecC)
	if err != nil {
		t.Fatalf("BFVEncryptSIMD(C) failed: %v", err)
	}
	ctD, err := BFVEncryptSIMD(params, enc, keys.PublicKey, vecD)
	if err != nil {
		t.Fatalf("BFVEncryptSIMD(D) failed: %v", err)
	}

	ctAB, err := BFVMulRelin(params, ctA, ctB, keys.RelinKey)
	if err != nil {
		t.Fatalf("BFVMulRelin(A, B) failed: %v", err)
	}
	gotAB, err := BFVDecryptSIMD(params, enc, keys.SecretKey, ctAB)
	if err != nil {
		t.Fatalf("BFVDecryptSIMD(AB) failed: %v", err)
	}
	for j := 0; j < n; j++ {
		if gotAB[j] != (vecA[j]*vecB[j])%tMod {
			t.Fatalf("Depth-1 AB mismatch at slot %d: got %d want %d", j, gotAB[j], (vecA[j]*vecB[j])%tMod)
		}
	}
	ctCD, err := BFVMulRelin(params, ctC, ctD, keys.RelinKey)
	if err != nil {
		t.Fatalf("BFVMulRelin(C, D) failed: %v", err)
	}
	// Multiplicative Depth 2: (A * B) * (C * D)
	ctABCD, err := BFVMulRelin(params, ctAB, ctCD, keys.RelinKey)
	if err != nil {
		t.Fatalf("BFVMulRelin(AB, CD) depth-2 failed: %v", err)
	}
	ctDiff, err := BFVSub(params, ctA, ctD)
	if err != nil {
		t.Fatalf("BFVSub failed: %v", err)
	}
	ctFinal, err := BFVAdd(params, ctABCD, ctDiff)
	if err != nil {
		t.Fatalf("BFVAdd failed: %v", err)
	}

	gotDepth2, err := BFVDecryptSIMD(params, enc, keys.SecretKey, ctFinal)
	if err != nil {
		t.Fatalf("BFVDecryptSIMD failed: %v", err)
	}
	if !reflect.DeepEqual(gotDepth2, wantDepth2) {
		t.Fatalf("Depth-2 SIMD homomorphic evaluation mismatch: slot[0] got %d want %d", gotDepth2[0], wantDepth2[0])
	}

	// Also verify asymmetric sequential Depth-2 chain ((A * B) * C)
	ctABCChain, err := BFVMulRelin(params, ctAB, ctC, keys.RelinKey)
	if err != nil {
		t.Fatalf("BFVMulRelin(AB, C) failed: %v", err)
	}
	gotChain, err := BFVDecryptSIMD(params, enc, keys.SecretKey, ctABCChain)
	if err != nil {
		t.Fatalf("BFVDecryptSIMD(ABC) failed: %v", err)
	}
	for j := 0; j < n; j++ {
		want := (((vecA[j] * vecB[j]) % tMod) * vecC[j]) % tMod
		if gotChain[j] != want {
			t.Fatalf("sequential depth-2 mismatch at slot %d: got %d, want %d", j, gotChain[j], want)
		}
	}

	// 2. Galois Slot Rotations (composite shift +13, negative shift -5, and row swap)
	seq := make([]int64, n)
	for j := 0; j < n; j++ {
		seq[j] = int64(j + 1)
	}
	ctSeq, err := BFVEncryptSIMD(params, enc, keys.PublicKey, seq)
	if err != nil {
		t.Fatalf("BFVEncryptSIMD(seq) failed: %v", err)
	}

	half := n / 2
	for _, step := range []int{1, 13, -5} {
		rotCT, err := BFVRotateSlots(params, ctSeq, step, keys.RotationKeys)
		if err != nil {
			t.Fatalf("BFVRotateSlots(step=%d) failed: %v", step, err)
		}
		gotRot, err := BFVDecryptSIMD(params, enc, keys.SecretKey, rotCT)
		if err != nil {
			t.Fatalf("BFVDecryptSIMD(rot) failed: %v", err)
		}
		norm := ((step % half) + half) % half
		for j := 0; j < half; j++ {
			wantRow0 := seq[(j+norm)%half]
			wantRow1 := seq[half+((j+norm)%half)]
			if gotRot[j] != wantRow0 || gotRot[half+j] != wantRow1 {
				t.Fatalf("rotation step=%d mismatch at col %d: got (%d,%d) want (%d,%d)",
					step, j, gotRot[j], gotRot[half+j], wantRow0, wantRow1)
			}
		}
	}

	swapCT, err := BFVSwapRows(params, ctSeq, keys.RotationKeys)
	if err != nil {
		t.Fatalf("BFVSwapRows failed: %v", err)
	}
	gotSwap, err := BFVDecryptSIMD(params, enc, keys.SecretKey, swapCT)
	if err != nil {
		t.Fatalf("BFVDecryptSIMD(swap) failed: %v", err)
	}
	for j := 0; j < half; j++ {
		if gotSwap[j] != seq[half+j] || gotSwap[half+j] != seq[j] {
			t.Fatalf("row swap mismatch at col %d", j)
		}
	}

	// 3. Encrypted Portfolio Risk Inner Product <w, x> mod t across 256 assets (including negative exposures!)
	weights := make([]int64, n)
	shocks := make([]int64, n)
	var expectedDot int64
	for j := 0; j < n; j++ {
		weights[j] = int64((j%15) + 1)
		// Alternating positive and negative risk shocks
		if j%3 == 0 {
			shocks[j] = -int64((j % 11) + 2)
		} else {
			shocks[j] = int64((j % 9) + 1)
		}
		expectedDot += weights[j] * shocks[j]
	}
	wantMod := ((expectedDot % tMod) + tMod) % tMod

	ctW, err := BFVEncryptSIMD(params, enc, keys.PublicKey, weights)
	if err != nil {
		t.Fatalf("BFVEncryptSIMD(weights) failed: %v", err)
	}
	ctX, err := BFVEncryptSIMD(params, enc, keys.PublicKey, shocks)
	if err != nil {
		t.Fatalf("BFVEncryptSIMD(shocks) failed: %v", err)
	}
	ctDot, err := BFVEncryptedInnerProduct(params, ctW, ctX, keys.RelinKey, keys.RotationKeys)
	if err != nil {
		t.Fatalf("BFVEncryptedInnerProduct failed: %v", err)
	}
	decPoly, err := BFVDecrypt(params, keys.SecretKey, ctDot)
	if err != nil {
		t.Fatalf("BFVDecrypt(dot) failed: %v", err)
	}
	gotSlots, err := enc.DecodeSIMD(decPoly)
	if err != nil {
		t.Fatalf("DecodeSIMD failed: %v", err)
	}
	for j := 0; j < n; j++ {
		if gotSlots[j] != wantMod {
			t.Fatalf("encrypted inner product mismatch at slot %d: got %d, want %d", j, gotSlots[j], wantMod)
		}
	}
	gotSignedSlots, err := enc.DecodeSIMDSigned(decPoly)
	if err != nil {
		t.Fatalf("DecodeSIMDSigned failed: %v", err)
	}
	if gotSignedSlots[0] != expectedDot {
		t.Fatalf("signed portfolio risk inner product mismatch: got %d, want %d", gotSignedSlots[0], expectedDot)
	}

	// 4. Verify N=512 custom parameter support (t = 12289 == 1 mod 1024)
	params512, err := NewBFVParams(512, params.Q, 12289)
	if err != nil {
		t.Fatalf("NewBFVParams(512) failed: %v", err)
	}
	enc512, err := NewBFVEncoder(params512)
	if err != nil {
		t.Fatalf("NewBFVEncoder(512) failed: %v", err)
	}
	slots512 := make([]int64, 512)
	for i := range slots512 {
		slots512[i] = int64((i * 19) % 12289)
	}
	p512, err := enc512.EncodeSIMD(slots512)
	if err != nil {
		t.Fatalf("EncodeSIMD(512) failed: %v", err)
	}
	dec512, err := enc512.DecodeSIMD(p512)
	if err != nil || !reflect.DeepEqual(dec512, slots512) {
		t.Fatalf("N=512 CRT SIMD round-trip failed (err=%v)", err)
	}
}

func BenchmarkBFVNTTForward256(b *testing.B) {
	params := DefaultBFVParams()
	poly, _ := sampleUniformPoly(params.N, params.Q)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := NTTForward(params, poly); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBFVEncryptSIMD256(b *testing.B) {
	params := DefaultBFVParams()
	enc, _ := NewBFVEncoder(params)
	keys, _ := BFVKeyGen(params)
	slots := make([]int64, params.N)
	for j := range slots {
		slots[j] = int64(j + 1)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := BFVEncryptSIMD(params, enc, keys.PublicKey, slots); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBFVMulRelin256(b *testing.B) {
	params := DefaultBFVParams()
	enc, _ := NewBFVEncoder(params)
	keys, _ := BFVKeyGen(params)
	slots := make([]int64, params.N)
	for j := range slots {
		slots[j] = int64((j % 50) + 1)
	}
	ct1, _ := BFVEncryptSIMD(params, enc, keys.PublicKey, slots)
	ct2, _ := BFVEncryptSIMD(params, enc, keys.PublicKey, slots)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := BFVMulRelin(params, ct1, ct2, keys.RelinKey); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBFVEncryptedInnerProduct256(b *testing.B) {
	params := DefaultBFVParams()
	enc, _ := NewBFVEncoder(params)
	keys, _ := BFVKeyGen(params)
	w := make([]int64, params.N)
	x := make([]int64, params.N)
	for j := 0; j < params.N; j++ {
		w[j] = int64((j % 10) + 1)
		x[j] = int64((j % 7) + 1)
	}
	ctW, _ := BFVEncryptSIMD(params, enc, keys.PublicKey, w)
	ctX, _ := BFVEncryptSIMD(params, enc, keys.PublicKey, x)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := BFVEncryptedInnerProduct(params, ctW, ctX, keys.RelinKey, keys.RotationKeys); err != nil {
			b.Fatal(err)
		}
	}
}
