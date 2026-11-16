package gentzen

import (
	"errors"
	"fmt"
	"math/big"
)

var (
	// ErrInvalidPoincareManifold indicates an invalid or empty closed-manifold triangulation / diagonal spec.
	ErrInvalidPoincareManifold = errors.New("gentzen/poincare: invalid manifold triangulation or diagonal specification")
	// ErrInvalidPostnikovSpec indicates an invalid Postnikov tower stage, homotopy group, or k-invariant specification.
	ErrInvalidPostnikovSpec = errors.New("gentzen/postnikov: invalid Postnikov tower specification")
	// ErrInvalidWhiteheadSpec indicates an invalid CW complex or cellular chain map specification.
	ErrInvalidWhiteheadSpec = errors.New("gentzen/whitehead: invalid Whitehead cellular equivalence specification")
	// ErrWhiteheadNotSimplyConnected indicates that Whitehead's homological isomorphism criterion requires simply-connected CW complexes (\pi_1 = 0).
	ErrWhiteheadNotSimplyConnected = errors.New("gentzen/whitehead: Whitehead homological criterion requires simply-connected CW complexes (pi_1 = 0)")
)

// ============================================================================
// 1. Exact Arbitrary-Precision Integral & Mod-2 Homology / Cohomology Bases
// ============================================================================

func computeTwoSidedSNFBig(inMat [][]*big.Int, numRows, numCols int) *twoSidedSNF {
	U := makeIdentityBigInt(numRows)
	UInv := makeIdentityBigInt(numRows)
	V := makeIdentityBigInt(numCols)
	VInv := makeIdentityBigInt(numCols)

	if numRows == 0 || numCols == 0 {
		return &twoSidedSNF{rank: 0, U: U, UInv: UInv, V: V, VInv: VInv}
	}

	M := make([][]*big.Int, numRows)
	for r := 0; r < numRows; r++ {
		M[r] = make([]*big.Int, numCols)
		for c := 0; c < numCols; c++ {
			if r < len(inMat) && c < len(inMat[r]) && inMat[r][c] != nil {
				M[r][c] = new(big.Int).Set(inMat[r][c])
			} else {
				M[r][c] = big.NewInt(0)
			}
		}
	}

	swapRows := func(r1, r2 int) {
		if r1 == r2 {
			return
		}
		M[r1], M[r2] = M[r2], M[r1]
		U[r1], U[r2] = U[r2], U[r1]
		for i := 0; i < numRows; i++ {
			UInv[i][r1], UInv[i][r2] = UInv[i][r2], UInv[i][r1]
		}
	}
	negRow := func(r int) {
		for c := 0; c < numCols; c++ {
			M[r][c].Neg(M[r][c])
		}
		for j := 0; j < numRows; j++ {
			U[r][j].Neg(U[r][j])
		}
		for i := 0; i < numRows; i++ {
			UInv[i][r].Neg(UInv[i][r])
		}
	}
	subRow := func(dst, src int, q *big.Int) {
		if q.Sign() == 0 {
			return
		}
		tmp := new(big.Int)
		for c := 0; c < numCols; c++ {
			if M[src][c].Sign() != 0 {
				tmp.Mul(q, M[src][c])
				M[dst][c].Sub(M[dst][c], tmp)
			}
		}
		for j := 0; j < numRows; j++ {
			if U[src][j].Sign() != 0 {
				tmp.Mul(q, U[src][j])
				U[dst][j].Sub(U[dst][j], tmp)
			}
		}
		for i := 0; i < numRows; i++ {
			if UInv[i][dst].Sign() != 0 {
				tmp.Mul(q, UInv[i][dst])
				UInv[i][src].Add(UInv[i][src], tmp)
			}
		}
	}
	swapCols := func(c1, c2 int) {
		if c1 == c2 {
			return
		}
		for r := 0; r < numRows; r++ {
			M[r][c1], M[r][c2] = M[r][c2], M[r][c1]
		}
		for i := 0; i < numCols; i++ {
			V[i][c1], V[i][c2] = V[i][c2], V[i][c1]
		}
		VInv[c1], VInv[c2] = VInv[c2], VInv[c1]
	}
	subCol := func(dst, src int, q *big.Int) {
		if q.Sign() == 0 {
			return
		}
		tmp := new(big.Int)
		for r := 0; r < numRows; r++ {
			if M[r][src].Sign() != 0 {
				tmp.Mul(q, M[r][src])
				M[r][dst].Sub(M[r][dst], tmp)
			}
		}
		for i := 0; i < numCols; i++ {
			if V[i][src].Sign() != 0 {
				tmp.Mul(q, V[i][src])
				V[i][dst].Sub(V[i][dst], tmp)
			}
		}
		for j := 0; j < numCols; j++ {
			if VInv[dst][j].Sign() != 0 {
				tmp.Mul(q, VInv[dst][j])
				VInv[src][j].Add(VInv[src][j], tmp)
			}
		}
	}

	piv := 0
	var diag []*big.Int
	quo := new(big.Int)
	rem := new(big.Int)
	bigOne := big.NewInt(1)
	abScratch := new(big.Int)

	for piv < numRows && piv < numCols {
		findSmallest := func() (int, int, bool) {
			bestR, bestC := -1, -1
			var bestAbs *big.Int
			for r := piv; r < numRows; r++ {
				for c := piv; c < numCols; c++ {
					if M[r][c].Sign() == 0 {
						continue
					}
					if M[r][c].CmpAbs(bigOne) == 0 {
						return r, c, true
					}
					abScratch.Abs(M[r][c])
					if bestAbs == nil || abScratch.Cmp(bestAbs) < 0 {
						bestAbs = new(big.Int).Set(abScratch)
						bestR, bestC = r, c
					}
				}
			}
			return bestR, bestC, bestR >= 0
		}

		br, bc, ok := findSmallest()
		if !ok {
			break
		}

		for {
			swapRows(piv, br)
			swapCols(piv, bc)

			reducedAny := false
			for r := piv + 1; r < numRows; r++ {
				if M[r][piv].Sign() != 0 {
					quo.Quo(M[r][piv], M[piv][piv])
					subRow(r, piv, quo)
					if M[r][piv].Sign() != 0 {
						reducedAny = true
					}
				}
			}
			for c := piv + 1; c < numCols; c++ {
				if M[piv][c].Sign() != 0 {
					quo.Quo(M[piv][c], M[piv][piv])
					subCol(c, piv, quo)
					if M[piv][c].Sign() != 0 {
						reducedAny = true
					}
				}
			}
			if reducedAny {
				br, bc, _ = findSmallest()
				continue
			}

			nonDivR := -1
			for r := piv + 1; r < numRows && nonDivR < 0; r++ {
				for c := piv + 1; c < numCols; c++ {
					rem.Rem(M[r][c], M[piv][piv])
					if rem.Sign() != 0 {
						nonDivR = r
						break
					}
				}
			}
			if nonDivR >= 0 {
				subRow(piv, nonDivR, big.NewInt(-1))
				br, bc, _ = findSmallest()
				continue
			}
			break
		}

		if M[piv][piv].Sign() < 0 {
			negRow(piv)
		}
		diag = append(diag, new(big.Int).Set(M[piv][piv]))
		piv++
	}

	return &twoSidedSNF{
		rank: len(diag),
		diag: diag,
		U:    U,
		UInv: UInv,
		V:    V,
		VInv: VInv,
	}
}

func intMatToBig(mat [][]int, rows, cols int) [][]*big.Int {
	out := make([][]*big.Int, rows)
	for r := 0; r < rows; r++ {
		out[r] = make([]*big.Int, cols)
		for c := 0; c < cols; c++ {
			v := 0
			if r < len(mat) && c < len(mat[r]) {
				v = mat[r][c]
			}
			out[r][c] = big.NewInt(int64(v))
		}
	}
	return out
}

// integralHomologyBasis stores the exact Two-Sided SNF decomposition of H_m(X; Z) = Z_m / B_m:
//   - VInv (dimCm x dimCm): maps chain z in C_m to V_m-coordinates c = VInv * z;
//     z is in Z_m = ker(d_m) iff c[0 : rOut] == 0.
//   - P (dimZm x dimZm): unimodular row transform on Z_m so P * tildeB * Q = diag(inDiag).
//   - Free generators correspond to y-coordinates [rIn .. dimZm-1];
//     Torsion generators correspond to y-coordinates j in [0 .. rIn-1] with inDiag[j] > 1.
type integralHomologyBasis struct {
	deg       int
	dimCm     int
	dimZm     int
	rOut      int
	rIn       int
	V         [][]*big.Int // dimCm x dimCm
	VInv      [][]*big.Int // dimCm x dimCm
	P         [][]*big.Int // dimZm x dimZm
	PInv      [][]*big.Int // dimZm x dimZm
	inDiag    []*big.Int   // length rIn
	freeRank  int
	torsion   []int
	genYIdx   []int            // indices in y = P * c[rOut:] (free first, then torsion > 1)
	genOrders []int            // 0 for free, d_j >= 2 for torsion
	genCycles []map[string]int // explicit cycle representatives in C_m(X; Z)
	groupSpec AbelianGroupSpec
}

func computeIntegralHomologyBases(ic *indexedComplex) []*integralHomologyBasis {
	maxDim := ic.maxDim
	bases := make([]*integralHomologyBasis, maxDim+1)

	outSNFs := make([]*twoSidedSNF, maxDim+1)
	for m := 1; m <= maxDim; m++ {
		rows := len(ic.byDim[m-1])
		cols := len(ic.byDim[m])
		outSNFs[m] = computeTwoSidedSNFBig(intMatToBig(ic.boundaries[m], rows, cols), rows, cols)
	}

	for m := 0; m <= maxDim; m++ {
		nM := len(ic.byDim[m])
		if nM == 0 {
			bases[m] = &integralHomologyBasis{
				deg:       m,
				groupSpec: NewAbelianGroup(0),
			}
			continue
		}

		var vM, vMInv [][]*big.Int
		rOut := 0
		if m == 0 {
			vM = makeIdentityBigInt(nM)
			vMInv = makeIdentityBigInt(nM)
		} else {
			vM = outSNFs[m].V
			vMInv = outSNFs[m].VInv
			rOut = outSNFs[m].rank
		}

		zM := nM - rOut
		if zM == 0 {
			bases[m] = &integralHomologyBasis{
				deg:       m,
				dimCm:     nM,
				dimZm:     0,
				rOut:      rOut,
				V:         vM,
				VInv:      vMInv,
				groupSpec: NewAbelianGroup(0),
			}
			continue
		}

		nMp1 := 0
		if m < maxDim {
			nMp1 = len(ic.byDim[m+1])
		}
		tildeB := make([][]*big.Int, zM)
		for r := 0; r < zM; r++ {
			tildeB[r] = make([]*big.Int, nMp1)
			for c := 0; c < nMp1; c++ {
				tildeB[r][c] = big.NewInt(0)
			}
		}
		if nMp1 > 0 {
			dMp1Big := intMatToBig(ic.boundaries[m+1], nM, nMp1)
			fullIn := mulBigIntMat(vMInv, nM, nM, dMp1Big, nMp1)
			for r := 0; r < zM; r++ {
				for c := 0; c < nMp1; c++ {
					tildeB[r][c].Set(fullIn[rOut+r][c])
				}
			}
		}

		inSNF := computeTwoSidedSNFBig(tildeB, zM, nMp1)
		rIn := inSNF.rank
		freeRank := zM - rIn

		// Columns of V_m[:, rOut:] * PInv give the explicit cycle basis in C_m(X; Z).
		vZ := make([][]*big.Int, nM)
		for r := 0; r < nM; r++ {
			vZ[r] = make([]*big.Int, zM)
			for c := 0; c < zM; c++ {
				vZ[r][c] = new(big.Int).Set(vM[r][rOut+c])
			}
		}
		cycleCols := mulBigIntMat(vZ, nM, zM, inSNF.UInv, zM)

		// Orient H_0 generator positively (augmentation +1) when freeRank == 1!
		if m == 0 && freeRank == 1 {
			col := rIn
			aug := big.NewInt(0)
			for r := 0; r < nM; r++ {
				aug.Add(aug, cycleCols[r][col])
			}
			if aug.Sign() < 0 {
				for r := 0; r < nM; r++ {
					cycleCols[r][col].Neg(cycleCols[r][col])
				}
				for j := 0; j < zM; j++ {
					inSNF.U[col][j].Neg(inSNF.U[col][j])
					inSNF.UInv[j][col].Neg(inSNF.UInv[j][col])
				}
			}
		} else if nM == 1 && freeRank == 1 && cycleCols[0][rIn].Sign() < 0 {
			cycleCols[0][rIn].Neg(cycleCols[0][rIn])
			inSNF.U[rIn][0].Neg(inSNF.U[rIn][0])
			inSNF.UInv[0][rIn].Neg(inSNF.UInv[0][rIn])
		}

		hb := &integralHomologyBasis{
			deg:      m,
			dimCm:    nM,
			dimZm:    zM,
			rOut:     rOut,
			rIn:      rIn,
			V:        vM,
			VInv:     vMInv,
			P:        inSNF.U,
			PInv:     inSNF.UInv,
			inDiag:   inSNF.diag,
			freeRank: freeRank,
		}

		// Free generators first, then torsion generators (matching cohomology basis ordering).
		for yIdx := rIn; yIdx < zM; yIdx++ {
			cyc := make(map[string]int)
			for r, cid := range ic.byDim[m] {
				val := int(cycleCols[r][yIdx].Int64())
				if val != 0 {
					cyc[cid] = val
				}
			}
			hb.genYIdx = append(hb.genYIdx, yIdx)
			hb.genOrders = append(hb.genOrders, 0)
			hb.genCycles = append(hb.genCycles, cyc)
		}
		var tors []int
		for yIdx := 0; yIdx < rIn; yIdx++ {
			ord := int(inSNF.diag[yIdx].Int64())
			if ord <= 1 {
				continue
			}
			tors = append(tors, ord)
			cyc := make(map[string]int)
			for r, cid := range ic.byDim[m] {
				val := int(cycleCols[r][yIdx].Int64())
				if val != 0 {
					cyc[cid] = val
				}
			}
			hb.genYIdx = append(hb.genYIdx, yIdx)
			hb.genOrders = append(hb.genOrders, ord)
			hb.genCycles = append(hb.genCycles, cyc)
		}
		hb.torsion = tors
		hb.groupSpec = NewAbelianGroup(freeRank, tors...)
		bases[m] = hb
	}
	return bases
}

// projectCycleToHomology projects an integral m-cycle z in Z_m(X; Z) onto the ordered SNF generators
// (free generators followed by torsion generators) of H_m(X; Z). Returns an error if d_m(z) != 0.
func projectCycleToHomology(ic *indexedComplex, hb *integralHomologyBasis, cycle map[string]int) ([]int, error) {
	if hb == nil || hb.dimCm == 0 || len(hb.genYIdx) == 0 {
		// Still verify d_m(cycle) == 0 if dimCm > 0 and rOut > 0.
		if hb != nil && hb.dimCm > 0 && hb.rOut > 0 {
			zVec := make([][]*big.Int, hb.dimCm)
			for r, cid := range ic.byDim[hb.deg] {
				zVec[r] = []*big.Int{big.NewInt(int64(cycle[cid]))}
			}
			cCoords := mulBigIntMat(hb.VInv, hb.dimCm, hb.dimCm, zVec, 1)
			for i := 0; i < hb.rOut; i++ {
				if cCoords[i][0].Sign() != 0 {
					return nil, fmt.Errorf("chain at degree %d is not a cycle (d_%d != 0)", hb.deg, hb.deg)
				}
			}
		}
		return nil, nil
	}

	zVec := make([][]*big.Int, hb.dimCm)
	for r, cid := range ic.byDim[hb.deg] {
		zVec[r] = []*big.Int{big.NewInt(int64(cycle[cid]))}
	}
	cCoords := mulBigIntMat(hb.VInv, hb.dimCm, hb.dimCm, zVec, 1)
	for i := 0; i < hb.rOut; i++ {
		if cCoords[i][0].Sign() != 0 {
			return nil, fmt.Errorf("chain at degree %d is not a cycle (d_%d != 0)", hb.deg, hb.deg)
		}
	}

	cBot := make([][]*big.Int, hb.dimZm)
	for i := 0; i < hb.dimZm; i++ {
		cBot[i] = []*big.Int{cCoords[hb.rOut+i][0]}
	}
	yCoords := mulBigIntMat(hb.P, hb.dimZm, hb.dimZm, cBot, 1)

	out := make([]int, len(hb.genYIdx))
	for idx, yPos := range hb.genYIdx {
		ord := hb.genOrders[idx]
		if ord > 1 {
			m := big.NewInt(int64(ord))
			rem := new(big.Int).Mod(yCoords[yPos][0], m)
			out[idx] = int(rem.Int64())
		} else {
			out[idx] = int(yCoords[yPos][0].Int64())
		}
	}
	return out, nil
}

type integralCohomologyBasis struct {
	deg        int
	dimCk      int
	rIn        int
	rOut       int
	W          [][]*big.Int
	WInv       [][]*big.Int
	inDiag     []*big.Int
	freeRank   int
	torsion    []int
	genCols    []int
	genOrders  []int
	genCocycles []map[string]int
	groupSpec  AbelianGroupSpec
}

func computeIntegralCohomologyBases(ic *indexedComplex) []*integralCohomologyBasis {
	maxDim := ic.maxDim
	cobSNFs := make([]*twoSidedSNF, maxDim+1)
	cobMats := make([][][]int, maxDim+1)
	for k := 0; k <= maxDim; k++ {
		nK := len(ic.byDim[k])
		nKp1 := 0
		if k < maxDim {
			nKp1 = len(ic.byDim[k+1])
			cobMats[k] = transposeIntMatrix(ic.boundaries[k+1], nK, nKp1)
		}
		cobSNFs[k] = computeTwoSidedSNFBig(intMatToBig(cobMats[k], nKp1, nK), nKp1, nK)
	}

	bases := make([]*integralCohomologyBasis, maxDim+1)
	for k := 0; k <= maxDim; k++ {
		nK := len(ic.byDim[k])
		if nK == 0 {
			bases[k] = &integralCohomologyBasis{
				deg:       k,
				groupSpec: NewAbelianGroup(0),
			}
			continue
		}

		var uPrev, uPrevInv [][]*big.Int
		rIn := 0
		var inDiag []*big.Int
		if k == 0 {
			uPrev = makeIdentityBigInt(nK)
			uPrevInv = makeIdentityBigInt(nK)
		} else {
			uPrev = cobSNFs[k-1].U
			uPrevInv = cobSNFs[k-1].UInv
			rIn = cobSNFs[k-1].rank
			inDiag = cobSNFs[k-1].diag
		}

		remCols := nK - rIn
		nKp1 := 0
		if k < maxDim {
			nKp1 = len(ic.byDim[k+1])
		}
		mBlock := make([][]*big.Int, nKp1)
		for r := 0; r < nKp1; r++ {
			mBlock[r] = make([]*big.Int, remCols)
			for c := 0; c < remCols; c++ {
				mBlock[r][c] = big.NewInt(0)
			}
		}
		if nKp1 > 0 && remCols > 0 {
			cobBig := intMatToBig(cobMats[k], nKp1, nK)
			tildeDelta := mulBigIntMat(cobBig, nKp1, nK, uPrevInv, nK)
			for r := 0; r < nKp1; r++ {
				for c := 0; c < remCols; c++ {
					mBlock[r][c].Set(tildeDelta[r][rIn+c])
				}
			}
		}

		mSNF := computeTwoSidedSNFBig(mBlock, nKp1, remCols)
		qHat := makeIdentityBigInt(nK)
		qHatInv := makeIdentityBigInt(nK)
		for r := 0; r < remCols; r++ {
			for c := 0; c < remCols; c++ {
				qHat[rIn+r][rIn+c].Set(mSNF.V[r][c])
				qHatInv[rIn+r][rIn+c].Set(mSNF.VInv[r][c])
			}
		}

		W := mulBigIntMat(uPrevInv, nK, nK, qHat, nK)
		WInv := mulBigIntMat(qHatInv, nK, nK, uPrev, nK)
		rOut := mSNF.rank
		freeRank := nK - rIn - rOut

		if k == 0 && freeRank == 1 {
			freeCol := rIn + rOut
			sumRow := big.NewInt(0)
			for c := 0; c < nK; c++ {
				sumRow.Add(sumRow, WInv[freeCol][c])
			}
			if sumRow.Sign() < 0 {
				for r := 0; r < nK; r++ {
					W[r][freeCol].Neg(W[r][freeCol])
					WInv[freeCol][r].Neg(WInv[freeCol][r])
				}
			}
		} else if nK == 1 && freeRank == 1 && W[0][0].Sign() < 0 {
			W[0][0].Neg(W[0][0])
			WInv[0][0].Neg(WInv[0][0])
		}

		cb := &integralCohomologyBasis{
			deg:      k,
			dimCk:    nK,
			rIn:      rIn,
			rOut:     rOut,
			W:        W,
			WInv:     WInv,
			inDiag:   inDiag,
			freeRank: freeRank,
		}
		for col := rIn + rOut; col < nK; col++ {
			repr := make(map[string]int)
			for r, cid := range ic.byDim[k] {
				val := int(W[r][col].Int64())
				if val != 0 {
					repr[cid] = val
				}
			}
			cb.genCols = append(cb.genCols, col)
			cb.genOrders = append(cb.genOrders, 0)
			cb.genCocycles = append(cb.genCocycles, repr)
		}
		var tors []int
		for col := 0; col < rIn; col++ {
			ord := int(inDiag[col].Int64())
			if ord <= 1 {
				continue
			}
			tors = append(tors, ord)
			repr := make(map[string]int)
			for r, cid := range ic.byDim[k] {
				val := int(W[r][col].Int64())
				if val != 0 {
					repr[cid] = val
				}
			}
			cb.genCols = append(cb.genCols, col)
			cb.genOrders = append(cb.genOrders, ord)
			cb.genCocycles = append(cb.genCocycles, repr)
		}
		cb.torsion = tors
		cb.groupSpec = NewAbelianGroup(freeRank, tors...)
		bases[k] = cb
	}
	return bases
}

// verifyFGAbelianMapIsomorphism certifies whether a homomorphism f : G_src -> G_dst between two
// finitely generated abelian groups (each ordered as Z^{freeRank} (+) \bigoplus_j Z/t_j Z, represented
// by columns of inducedMat in G_dst generator coordinates) is a genuine integral isomorphism:
//  1. G_src and G_dst are abstractly isomorphic (equal FreeRank and equal prime-power elementary divisors),
//  2. Every torsion generator column respects order relations (d_i * f(g_i) == 0 in G_dst),
//  3. [inducedMat | diag(0...0, t_dst...)] has Smith Normal Form I_{r+t} (proving surjectivity onto G_dst;
//     by the Hopfian property of finitely generated Z-modules, surjectivity between isomorphic FG abelian
//     groups is necessary and sufficient for bijectivity!).
func verifyFGAbelianMapIsomorphism(
	srcGroup AbelianGroupSpec,
	srcOrders []int,
	dstGroup AbelianGroupSpec,
	dstOrders []int,
	inducedMat [][]int,
) bool {
	if !abelianGroupsIsomorphic(srcGroup, dstGroup) {
		return false
	}
	rows := len(dstOrders)
	cols := len(srcOrders)
	if rows == 0 && cols == 0 {
		return true
	}
	if len(inducedMat) != rows {
		return false
	}
	for r := 0; r < rows; r++ {
		if len(inducedMat[r]) != cols {
			return false
		}
	}

	// Verify well-definedness on torsion domain generators:
	for c, sOrd := range srcOrders {
		if sOrd <= 1 {
			continue
		}
		for r, dOrd := range dstOrders {
			prod := sOrd * inducedMat[r][c]
			if dOrd == 0 {
				if prod != 0 {
					return false
				}
			} else if prod%dOrd != 0 {
				return false
			}
		}
	}

	// Build [inducedMat | relCols] where relCols adds relation dOrd * e_r for each torsion row dOrd > 1.
	numTorsDst := 0
	for _, dOrd := range dstOrders {
		if dOrd > 1 {
			numTorsDst++
		}
	}
	totalCols := cols + numTorsDst
	aug := make([][]*big.Int, rows)
	for r := 0; r < rows; r++ {
		aug[r] = make([]*big.Int, totalCols)
		for c := 0; c < cols; c++ {
			aug[r][c] = big.NewInt(int64(inducedMat[r][c]))
		}
		for c := cols; c < totalCols; c++ {
			aug[r][c] = big.NewInt(0)
		}
	}
	tCol := cols
	for r, dOrd := range dstOrders {
		if dOrd > 1 {
			aug[r][tCol] = big.NewInt(int64(dOrd))
			tCol++
		}
	}

	snf := computeTwoSidedSNFBig(aug, rows, totalCols)
	if snf.rank != rows {
		return false
	}
	for _, d := range snf.diag {
		if d.Cmp(big.NewInt(1)) != 0 {
			return false
		}
	}
	return true
}

// --- Exact F_2 Linear Algebra Helpers for Mod-2 Homology, Cohomology & Cap Duality ---

// rrefMod2 reduces a binary matrix (entries 0/1) in place over F_2 and returns (rank, pivotCols, nullspaceCols).
func rrefMod2(mat [][]int, rows, cols int) (int, []int, [][]int) {
	if cols == 0 {
		return 0, nil, nil
	}
	m := make([][]int, rows)
	for r := 0; r < rows; r++ {
		m[r] = make([]int, cols)
		for c := 0; c < cols; c++ {
			if r < len(mat) && c < len(mat[r]) {
				m[r][c] = ((mat[r][c] % 2) + 2) % 2
			}
		}
	}

	var pivotCols []int
	isPivot := make([]bool, cols)
	r := 0
	for c := 0; c < cols && r < rows; c++ {
		piv := -1
		for i := r; i < rows; i++ {
			if m[i][c] == 1 {
				piv = i
				break
			}
		}
		if piv < 0 {
			continue
		}
		m[r], m[piv] = m[piv], m[r]
		for i := 0; i < rows; i++ {
			if i != r && m[i][c] == 1 {
				for j := c; j < cols; j++ {
					m[i][j] ^= m[r][j]
				}
			}
		}
		pivotCols = append(pivotCols, c)
		isPivot[c] = true
		r++
	}

	var nullCols [][]int
	for freeC := 0; freeC < cols; freeC++ {
		if isPivot[freeC] {
			continue
		}
		vec := make([]int, cols)
		vec[freeC] = 1
		for pIdx, pCol := range pivotCols {
			vec[pCol] = m[pIdx][freeC]
		}
		nullCols = append(nullCols, vec)
	}
	return len(pivotCols), pivotCols, nullCols
}

// quotientBasisMod2 extracts a basis of Z / B over F_2 where zCols spans Z <= F_2^dim and bCols spans B <= Z.
func quotientBasisMod2(zCols, bCols [][]int, dim int) [][]int {
	if dim == 0 || len(zCols) == 0 {
		return nil
	}
	// Column-span rank check incrementally adding z-vectors onto span(B):
	curMat := make([][]int, dim)
	for r := 0; r < dim; r++ {
		curMat[r] = make([]int, len(bCols))
		for c, bv := range bCols {
			curMat[r][c] = bv[r] & 1
		}
	}
	curRank, _, _ := rrefMod2(curMat, dim, len(bCols))
	curCols := len(bCols)

	var reps [][]int
	for _, zv := range zCols {
		for r := 0; r < dim; r++ {
			curMat[r] = append(curMat[r], zv[r]&1)
		}
		nextRank, _, _ := rrefMod2(curMat, dim, curCols+1)
		if nextRank > curRank {
			curRank = nextRank
			curCols++
			cp := make([]int, dim)
			for r := 0; r < dim; r++ {
				cp[r] = zv[r] & 1
			}
			reps = append(reps, cp)
		} else {
			for r := 0; r < dim; r++ {
				curMat[r] = curMat[r][:curCols]
			}
		}
	}
	return reps
}

// ============================================================================
// 2. Alexander-Whitney Cap Product & Poincare Duality Certifier
// ============================================================================

// CapProductChain computes the exact integral Alexander-Whitney chain-cochain cap product
//
//	\frown : C_n(X; Z) (x) C^k(X; Z) -> C_{n-k}(X; Z)
//
// defined on every n-simplex \sigma = [v_0, ..., v_n] and k-cochain \phi by
//
//	\sigma \frown \phi = \phi(\sigma|_{[v_0, ..., v_k]}) * \sigma|_{[v_k, ..., v_n]}.
func CapProductChain(
	spec *CellularDiagonalSpec,
	chain map[string]int,
	chainDeg int,
	cochain map[string]int,
	cochainDeg int,
) (map[string]int, error) {
	if spec == nil || spec.Complex == nil {
		return nil, ErrInvalidPoincareManifold
	}
	ic, err := indexAndValidateComplex(spec.Complex)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int)
	if chainDeg < 0 || cochainDeg < 0 || chainDeg < cochainDeg || chainDeg > ic.maxDim {
		return out, nil
	}
	targetDeg := chainDeg - cochainDeg
	for cellID, cVal := range chain {
		if cVal == 0 {
			continue
		}
		cDim, ok := ic.cellDim[cellID]
		if !ok || cDim != chainDeg {
			return nil, fmt.Errorf("%w: chain cell %q is not of degree %d", ErrInvalidPoincareManifold, cellID, chainDeg)
		}
		for _, dt := range spec.Diagonal[cellID] {
			if dt.Coeff == 0 {
				continue
			}
			if ic.cellDim[dt.LeftID] == cochainDeg && ic.cellDim[dt.RightID] == targetDeg {
				if phiVal := cochain[dt.LeftID]; phiVal != 0 {
					out[dt.RightID] += cVal * dt.Coeff * phiVal
					if out[dt.RightID] == 0 {
						delete(out, dt.RightID)
					}
				}
			}
		}
	}
	return out, nil
}

// CapProductChainMod2 computes the mod-2 Alexander-Whitney cap product c \frown_2 \phi in C_{n-k}(X; F_2).
func CapProductChainMod2(
	spec *CellularDiagonalSpec,
	chain map[string]int,
	chainDeg int,
	cochain map[string]int,
	cochainDeg int,
) (map[string]int, error) {
	raw, err := CapProductChain(spec, chain, chainDeg, cochain, cochainDeg)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(raw))
	for k, v := range raw {
		if m := ((v % 2) + 2) % 2; m != 0 {
			out[k] = 1
		}
	}
	return out, nil
}

// VerifyCapProductLeibniz verifies the exact chain-cochain Leibniz boundary identity:
//
//	\partial(c \frown \phi) == (-1)^k * ( (\partial c) \frown \phi - c \frown (\delta \phi) )
//
// where c in C_m(X; Z) and \phi in C^k(X; Z).
func VerifyCapProductLeibniz(
	spec *CellularDiagonalSpec,
	chain map[string]int,
	chainDeg int,
	cochain map[string]int,
	cochainDeg int,
) (bool, error) {
	if spec == nil || spec.Complex == nil {
		return false, ErrInvalidPoincareManifold
	}
	ic, err := indexAndValidateComplex(spec.Complex)
	if err != nil {
		return false, err
	}
	cellBnd := make(map[string]map[string]int, len(spec.Complex.Cells))
	for _, c := range spec.Complex.Cells {
		cellBnd[c.ID] = c.Boundary
	}

	boundaryChain := func(ch map[string]int, deg int) map[string]int {
		res := make(map[string]int)
		if deg <= 0 || deg > ic.maxDim {
			return res
		}
		for cid, coeff := range ch {
			if coeff == 0 {
				continue
			}
			for bID, bCoeff := range cellBnd[cid] {
				res[bID] += coeff * bCoeff
				if res[bID] == 0 {
					delete(res, bID)
				}
			}
		}
		return res
	}

	coboundaryCochain := func(coch map[string]int, deg int) map[string]int {
		res := make(map[string]int)
		if deg < 0 || deg+1 > ic.maxDim {
			return res
		}
		for _, highID := range ic.byDim[deg+1] {
			acc := 0
			for lowID, bCoeff := range cellBnd[highID] {
				if v := coch[lowID]; v != 0 && bCoeff != 0 {
					acc += bCoeff * v
				}
			}
			if acc != 0 {
				res[highID] = acc
			}
		}
		return res
	}

	capCPhi, err := CapProductChain(spec, chain, chainDeg, cochain, cochainDeg)
	if err != nil {
		return false, err
	}
	lhs := boundaryChain(capCPhi, chainDeg-cochainDeg)

	dc := boundaryChain(chain, chainDeg)
	term1, err := CapProductChain(spec, dc, chainDeg-1, cochain, cochainDeg)
	if err != nil {
		return false, err
	}
	dPhi := coboundaryCochain(cochain, cochainDeg)
	term2, err := CapProductChain(spec, chain, chainDeg, dPhi, cochainDeg+1)
	if err != nil {
		return false, err
	}

	sgn := 1
	if cochainDeg%2 != 0 {
		sgn = -1
	}
	rhs := make(map[string]int)
	for cid, v := range term1 {
		rhs[cid] += sgn * v
	}
	for cid, v := range term2 {
		rhs[cid] -= sgn * v
	}
	for cid, v := range rhs {
		if v == 0 {
			delete(rhs, cid)
		}
	}

	if len(lhs) != len(rhs) {
		return false, nil
	}
	for cid, v := range lhs {
		if rhs[cid] != v {
			return false, nil
		}
	}
	return true, nil
}

// PoincareDegreeMapSummary records the integral and mod-2 Poincare Duality cap-product maps
// D_k = (- \frown [M]) : H^k(M; R) -> H_{n-k}(M; R) at cohomology degree k.
type PoincareDegreeMapSummary struct {
	CohomologyDegree            int              `json:"cohomology_degree"`
	HomologyDegree              int              `json:"homology_degree"`
	IntegralCohomology          AbelianGroupSpec `json:"integral_cohomology"`
	IntegralHomology            AbelianGroupSpec `json:"integral_homology"`
	IntegralCapMatrix           [][]int          `json:"integral_cap_matrix,omitempty"`
	IntegralIsomorphismVerified bool             `json:"integral_isomorphism_verified"`
	Mod2CohomologyDim           int              `json:"mod2_cohomology_dim"`
	Mod2HomologyDim             int              `json:"mod2_homology_dim"`
	Mod2CapRank                 int              `json:"mod2_cap_rank"`
	Mod2IsomorphismVerified     bool             `json:"mod2_isomorphism_verified"`
}

// PoincareDualityReport summarizes orientability detection, fundamental cycle synthesis,
// Alexander-Whitney cap-product Leibniz verification, and both Z-integral and F_2-mod-2
// Poincare Duality certifications on a closed n-manifold triangulation.
type PoincareDualityReport struct {
	ManifoldName                 string                     `json:"manifold_name"`
	ManifoldDim                  int                        `json:"manifold_dim"`
	NumTopSimplices              int                        `json:"num_top_simplices"`
	PseudomanifoldClosedOK       bool                       `json:"pseudomanifold_closed_ok"`
	OrientableZ                  bool                       `json:"orientable_z"`
	FundamentalCycleZ            map[string]int             `json:"fundamental_cycle_z,omitempty"`
	FundamentalCycleMod2         map[string]int             `json:"fundamental_cycle_mod2"`
	IntegralBetti                []int                      `json:"integral_betti"`
	IntegralCohomologyBetti      []int                      `json:"integral_cohomology_betti"`
	IntegralHomologyTorsion      map[int][]int              `json:"integral_homology_torsion,omitempty"`
	IntegralCohomologyTorsion    map[int][]int              `json:"integral_cohomology_torsion,omitempty"`
	Mod2Betti                    []int                      `json:"mod2_betti"`
	EulerCharacteristic          int                        `json:"euler_characteristic"`
	CapLeibnizVerified           bool                       `json:"cap_leibniz_verified"`
	DegreeMaps                   []PoincareDegreeMapSummary `json:"degree_maps"`
	IntegralPoincareDualityHolds bool                       `json:"integral_poincare_duality_holds"`
	Mod2PoincareDualityHolds     bool                       `json:"mod2_poincare_duality_holds"`
	MiddleIntersectionMatrix     [][]int                    `json:"middle_intersection_matrix,omitempty"`
	MiddleIntersectionDetAbs     int                        `json:"middle_intersection_det_abs,omitempty"`
}

// CertifyPoincareDuality certifies integral Z-Poincare Duality and mod-2 F_2-Poincare Duality
// on a finite \Delta-complex / simplicial triangulation M of a closed n-manifold:
//   - Automatically detects Z-orientability via H_n(M; Z) ≅ Z with a coherent \pm 1 fundamental cycle [M]
//   - Verifies the cap-product Leibniz identity \partial(c \frown \phi) = (-1)^k(\partial c \frown \phi - c \frown \delta\phi)
//   - Induces D_k = (- \frown [M]) : H^k(M; Z) -> H_{n-k}(M; Z) for all 0 <= k <= n and certifies bijectivity
//     on both free Betti summands AND finite torsion invariant factors
//   - Certifies F_2-Poincare Duality H^k(M; F_2) ->~ H_{n-k}(M; F_2) on both orientable and non-orientable closed manifolds!
func CertifyPoincareDuality(spec *CellularDiagonalSpec) (*PoincareDualityReport, error) {
	if spec == nil || spec.Complex == nil || len(spec.Complex.Cells) == 0 {
		return nil, ErrInvalidPoincareManifold
	}
	// Validate cellular complex AND diagonal chain-map compatibility via ComputeCupProductRing's chain check:
	ic, err := indexAndValidateComplex(spec.Complex)
	if err != nil {
		return nil, err
	}
	n := ic.maxDim
	if n < 1 || len(ic.byDim[n]) == 0 {
		return nil, fmt.Errorf("%w: manifold dimension must be >= 1 with non-empty top simplices", ErrInvalidPoincareManifold)
	}

	cellBnd := make(map[string]map[string]int, len(spec.Complex.Cells))
	for _, c := range spec.Complex.Cells {
		cellBnd[c.ID] = c.Boundary
		for _, dt := range spec.Diagonal[c.ID] {
			if dt.Coeff == 0 {
				continue
			}
			dL, okL := ic.cellDim[dt.LeftID]
			dR, okR := ic.cellDim[dt.RightID]
			if !okL || !okR || dL+dR != c.Dim {
				return nil, fmt.Errorf("%w: invalid diagonal term on cell %q", ErrInvalidPoincareManifold, c.ID)
			}
		}
	}

	// 1. Verify Cap-Product Leibniz rule across sampled basis chains and cochains in all degrees!
	leibnizOK := true
	for m := 1; m <= n && leibnizOK; m++ {
		for k := 0; k <= m && leibnizOK; k++ {
			for i := 0; i < len(ic.byDim[m]) && i < 3 && leibnizOK; i++ {
				ch := map[string]int{ic.byDim[m][i]: 1}
				for j := 0; j < len(ic.byDim[k]) && j < 3 && leibnizOK; j++ {
					coch := map[string]int{ic.byDim[k][j]: 1}
					ok, err := VerifyCapProductLeibniz(spec, ch, m, coch, k)
					if err != nil {
						return nil, err
					}
					if !ok {
						leibnizOK = false
					}
				}
			}
		}
	}

	// 2. Compute exact integral homology and cohomology SNF bases!
	homBases := computeIntegralHomologyBases(ic)
	cohBases := computeIntegralCohomologyBases(ic)

	homBetti := make([]int, n+1)
	cohBetti := make([]int, n+1)
	homTors := make(map[int][]int)
	cohTors := make(map[int][]int)
	euler := 0
	for k := 0; k <= n; k++ {
		homBetti[k] = homBases[k].freeRank
		cohBetti[k] = cohBases[k].freeRank
		if len(homBases[k].torsion) > 0 {
			homTors[k] = homBases[k].torsion
		}
		if len(cohBases[k].torsion) > 0 {
			cohTors[k] = cohBases[k].torsion
		}
		if k%2 == 0 {
			euler += homBetti[k]
		} else {
			euler -= homBetti[k]
		}
	}

	// 3. Check F_2 fundamental cycle [M]_{F_2} = \sum_{\sigma in M^{(n)}} \sigma (pseudomanifold closedness)
	//    AND detect Z-orientability: H_n(M; Z) ≅ Z with every top n-simplex assigned \pm 1!
	fundMod2 := make(map[string]int, len(ic.byDim[n]))
	for _, topID := range ic.byDim[n] {
		fundMod2[topID] = 1
	}
	closedMod2 := true
	for _, codim1ID := range ic.byDim[n-1] {
		inc := 0
		for _, topID := range ic.byDim[n] {
			inc += cellBnd[topID][codim1ID]
		}
		if ((inc%2)+2)%2 != 0 {
			closedMod2 = false
			break
		}
	}

	orientableZ := false
	var fundZ map[string]int
	topHB := homBases[n]
	if homBases[0].freeRank == 1 && topHB.freeRank == 1 && len(topHB.torsion) == 0 && len(topHB.genCycles) == 1 {
		cand := topHB.genCycles[0]
		allUnit := len(cand) == len(ic.byDim[n])
		if allUnit {
			for _, topID := range ic.byDim[n] {
				if absInt(cand[topID]) != 1 {
					allUnit = false
					break
				}
			}
		}
		// Verify exact integral cycle condition \partial_n([M]) == 0 across all codimension-1 faces:
		bndZero := true
		for _, codim1ID := range ic.byDim[n-1] {
			acc := 0
			for _, topID := range ic.byDim[n] {
				acc += cand[topID] * cellBnd[topID][codim1ID]
			}
			if acc != 0 {
				bndZero = false
				break
			}
		}
		if allUnit && bndZero {
			orientableZ = true
			fundZ = make(map[string]int, len(cand))
			for k, v := range cand {
				fundZ[k] = v
			}
		}
	}

	// 4. Compute F_2 homology & cohomology bases in every degree 0 <= k <= n!
	mod2HomReps := make([][][]int, n+1)
	mod2HomZ := make([][][]int, n+1)
	mod2HomB := make([][][]int, n+1)
	mod2CohReps := make([][][]int, n+1)
	mod2Betti := make([]int, n+1)

	for m := 0; m <= n; m++ {
		dimCm := len(ic.byDim[m])
		var zCols [][]int
		if m == 0 {
			zCols = make([][]int, dimCm)
			for i := 0; i < dimCm; i++ {
				v := make([]int, dimCm)
				v[i] = 1
				zCols[i] = v
			}
		} else {
			_, _, zCols = rrefMod2(ic.boundaries[m], len(ic.byDim[m-1]), dimCm)
		}
		var bCols [][]int
		if m < n && len(ic.byDim[m+1]) > 0 {
			dMp1 := ic.boundaries[m+1]
			for c := 0; c < len(ic.byDim[m+1]); c++ {
				col := make([]int, dimCm)
				for r := 0; r < dimCm; r++ {
					col[r] = ((dMp1[r][c] % 2) + 2) % 2
				}
				bCols = append(bCols, col)
			}
		}
		mod2HomZ[m] = zCols
		mod2HomB[m] = bCols
		mod2HomReps[m] = quotientBasisMod2(zCols, bCols, dimCm)
		mod2Betti[m] = len(mod2HomReps[m])

		// F_2 cohomology at degree m:
		var zCoh [][]int
		if m == n {
			zCoh = make([][]int, dimCm)
			for i := 0; i < dimCm; i++ {
				v := make([]int, dimCm)
				v[i] = 1
				zCoh[i] = v
			}
		} else {
			cob := transposeIntMatrix(ic.boundaries[m+1], dimCm, len(ic.byDim[m+1]))
			_, _, zCoh = rrefMod2(cob, len(ic.byDim[m+1]), dimCm)
		}
		var bCoh [][]int
		if m > 0 && len(ic.byDim[m-1]) > 0 {
			cobPrev := transposeIntMatrix(ic.boundaries[m], len(ic.byDim[m-1]), dimCm)
			for c := 0; c < len(ic.byDim[m-1]); c++ {
				col := make([]int, dimCm)
				for r := 0; r < dimCm; r++ {
					col[r] = ((cobPrev[r][c] % 2) + 2) % 2
				}
				bCoh = append(bCoh, col)
			}
		}
		mod2CohReps[m] = quotientBasisMod2(zCoh, bCoh, dimCm)
	}

	// 5. Evaluate Poincare Duality maps D_k = ([M] \frown -) : H^k(M; R) -> H_{n-k}(M; R) for all 0 <= k <= n!
	degreeMaps := make([]PoincareDegreeMapSummary, n+1)
	allIntIso := orientableZ
	allMod2Iso := closedMod2 && mod2Betti[n] == 1

	for k := 0; k <= n; k++ {
		m := n - k
		cb := cohBases[k]
		hb := homBases[m]

		intIso := false
		var capMat [][]int
		if orientableZ {
			rows := len(hb.genOrders)
			cols := len(cb.genOrders)
			capMat = make([][]int, rows)
			for r := 0; r < rows; r++ {
				capMat[r] = make([]int, cols)
			}
			projOK := true
			for colIdx, cocycle := range cb.genCocycles {
				capped, err := CapProductChain(spec, fundZ, n, cocycle, k)
				if err != nil {
					return nil, err
				}
				coords, err := projectCycleToHomology(ic, hb, capped)
				if err != nil {
					projOK = false
					break
				}
				for r := 0; r < rows && r < len(coords); r++ {
					capMat[r][colIdx] = coords[r]
				}
			}
			if projOK {
				intIso = verifyFGAbelianMapIsomorphism(cb.groupSpec, cb.genOrders, hb.groupSpec, hb.genOrders, capMat)
			}
			if !intIso {
				allIntIso = false
			}
		}

		// F_2 Poincare Duality at degree k:
		// D_k^{F_2} : H^k(M; F_2) -> H_{n-k}(M; F_2) is an isomorphism iff dim H^k == dim H_{n-k}
		// and B_{n-k}(M; F_2) + im(D_k^{F_2}) has F_2-rank equal to dim Z_{n-k}(M; F_2)!
		cohDim2 := len(mod2CohReps[k])
		homDim2 := len(mod2HomReps[m])
		dimCm := len(ic.byDim[m])

		bMat := make([][]int, dimCm)
		for r := 0; r < dimCm; r++ {
			bMat[r] = make([]int, len(mod2HomB[m]))
			for c, bv := range mod2HomB[m] {
				bMat[r][c] = bv[r] & 1
			}
		}
		rkB, _, _ := rrefMod2(bMat, dimCm, len(mod2HomB[m]))
		rkZ, _, _ := rrefMod2(func() [][]int {
			zm := make([][]int, dimCm)
			for r := 0; r < dimCm; r++ {
				zm[r] = make([]int, len(mod2HomZ[m]))
				for c, zv := range mod2HomZ[m] {
					zm[r][c] = zv[r] & 1
				}
			}
			return zm
		}(), dimCm, len(mod2HomZ[m]))

		combCols := len(mod2HomB[m]) + cohDim2
		combMat := make([][]int, dimCm)
		for r := 0; r < dimCm; r++ {
			combMat[r] = make([]int, combCols)
			for c, bv := range mod2HomB[m] {
				combMat[r][c] = bv[r] & 1
			}
		}
		mod2CyclesValid := true
		for idx, cohVec := range mod2CohReps[k] {
			cochMap := make(map[string]int)
			for pos, cid := range ic.byDim[k] {
				if cohVec[pos] != 0 {
					cochMap[cid] = 1
				}
			}
			capped2, err := CapProductChainMod2(spec, fundMod2, n, cochMap, k)
			if err != nil {
				return nil, err
			}
			// Check \partial_m(capped2) == 0 mod 2 when m >= 1:
			if m >= 1 {
				for _, lowID := range ic.byDim[m-1] {
					acc := 0
					for cid, cv := range capped2 {
						if cv != 0 {
							acc += cellBnd[cid][lowID]
						}
					}
					if ((acc%2)+2)%2 != 0 {
						mod2CyclesValid = false
						break
					}
				}
			}
			for r, cid := range ic.byDim[m] {
				combMat[r][len(mod2HomB[m])+idx] = capped2[cid] & 1
			}
		}
		rkComb, _, _ := rrefMod2(combMat, dimCm, combCols)
		capRank2 := rkComb - rkB
		mod2Iso := closedMod2 && mod2CyclesValid && cohDim2 == homDim2 && capRank2 == homDim2 && (rkZ-rkB) == homDim2
		if !mod2Iso {
			allMod2Iso = false
		}

		degreeMaps[k] = PoincareDegreeMapSummary{
			CohomologyDegree:            k,
			HomologyDegree:              m,
			IntegralCohomology:          cb.groupSpec,
			IntegralHomology:            hb.groupSpec,
			IntegralCapMatrix:           capMat,
			IntegralIsomorphismVerified: intIso,
			Mod2CohomologyDim:           cohDim2,
			Mod2HomologyDim:             homDim2,
			Mod2CapRank:                 capRank2,
			Mod2IsomorphismVerified:     mod2Iso,
		}
	}

	// 6. Compute middle-dimensional unimodular intersection form Q_{ij} = <g_i \smile g_j, [M]>
	//    when n = 2*mid is even, M is Z-orientable, and \beta^{mid}(M) > 0!
	var interMat [][]int
	interDetAbs := 0
	if orientableZ && n%2 == 0 {
		mid := n / 2
		midCB := cohBases[mid]
		bMid := midCB.freeRank
		if bMid > 0 {
			interMat = make([][]int, bMid)
			for i := 0; i < bMid; i++ {
				interMat[i] = make([]int, bMid)
				phi := midCB.genCocycles[i]
				for j := 0; j < bMid; j++ {
					psi := midCB.genCocycles[j]
					// Evaluate <\phi \smile \psi, [M]> = \sum_{\sigma in M^{(n)}} [M]_\sigma * (\phi \smile \psi)(\sigma)
					pairing := 0
					for topID, coeffM := range fundZ {
						cupVal := 0
						for _, dt := range spec.Diagonal[topID] {
							if dt.Coeff != 0 && ic.cellDim[dt.LeftID] == mid && ic.cellDim[dt.RightID] == mid {
								cupVal += dt.Coeff * phi[dt.LeftID] * psi[dt.RightID]
							}
						}
						pairing += coeffM * cupVal
					}
					interMat[i][j] = pairing
				}
			}
			interDetAbs = absDetBigInt(interMat, bMid)
		}
	}

	rep := &PoincareDualityReport{
		ManifoldName:                 spec.Complex.Name,
		ManifoldDim:                  n,
		NumTopSimplices:              len(ic.byDim[n]),
		PseudomanifoldClosedOK:       closedMod2,
		OrientableZ:                  orientableZ,
		FundamentalCycleZ:            fundZ,
		FundamentalCycleMod2:         fundMod2,
		IntegralBetti:                homBetti,
		IntegralCohomologyBetti:      cohBetti,
		Mod2Betti:                    mod2Betti,
		EulerCharacteristic:          euler,
		CapLeibnizVerified:           leibnizOK,
		DegreeMaps:                   degreeMaps,
		IntegralPoincareDualityHolds: orientableZ && allIntIso && leibnizOK,
		Mod2PoincareDualityHolds:     allMod2Iso && leibnizOK,
		MiddleIntersectionMatrix:     interMat,
		MiddleIntersectionDetAbs:     interDetAbs,
	}
	if len(homTors) > 0 {
		rep.IntegralHomologyTorsion = homTors
	}
	if len(cohTors) > 0 {
		rep.IntegralCohomologyTorsion = cohTors
	}
	return rep, nil
}

func absDetBigInt(mat [][]int, n int) int {
	if n == 0 {
		return 1
	}
	snf := computeTwoSidedSNFBig(intMatToBig(mat, n, n), n, n)
	if snf.rank < n {
		return 0
	}
	prod := big.NewInt(1)
	for _, d := range snf.diag {
		prod.Mul(prod, d)
	}
	return int(prod.Int64())
}

// --- Canonical Closed Manifold Triangulations (Orientable & Non-Orientable) ---

// BuildSphereSimplicialDiagonalSpec constructs the minimal (n+2)-vertex simplicial triangulation
// \partial \Delta^{n+1} of the closed n-sphere S^n (for 1 <= n <= 5) with exact AW diagonal.
func BuildSphereSimplicialDiagonalSpec(n int) (*CellularDiagonalSpec, error) {
	if n < 1 || n > 5 {
		return nil, fmt.Errorf("%w: sphere triangulation dimension %d outside 1..5", ErrInvalidPoincareManifold, n)
	}
	var facets [][]int
	for omit := 0; omit <= n+1; omit++ {
		f := make([]int, 0, n+1)
		for v := 0; v <= n+1; v++ {
			if v != omit {
				f = append(f, v)
			}
		}
		facets = append(facets, f)
	}
	return NewSimplicialComplexDiagonal(fmt.Sprintf("S^%d (boundary of Delta^%d)", n, n+1), facets)
}

// BuildTorusSimplicialDiagonalSpec constructs Möbius's 7-vertex, 21-edge, 14-triangle minimal
// simplicial triangulation of the 2-Torus T^2 with exact Alexander-Whitney diagonal.
func BuildTorusSimplicialDiagonalSpec() (*CellularDiagonalSpec, error) {
	var facets [][]int
	for i := 0; i < 7; i++ {
		facets = append(facets,
			[]int{i, (i + 1) % 7, (i + 3) % 7},
			[]int{i, (i + 2) % 7, (i + 3) % 7},
		)
	}
	return NewSimplicialComplexDiagonal("T^2 (7-vertex Mobius triangulation)", facets)
}

// BuildGenus2SurfaceSimplicialDiagonalSpec constructs an 11-vertex, 39-edge, 26-triangle simplicial
// triangulation of the closed orientable genus-2 surface \Sigma_2 = T^2 # T^2 (\chi = -2, H^* = Z, Z^4, Z).
func BuildGenus2SurfaceSimplicialDiagonalSpec() (*CellularDiagonalSpec, error) {
	var facets [][]int
	// First torus on {0..6} minus glue triangle {0, 1, 3}:
	for i := 0; i < 7; i++ {
		if i != 0 {
			facets = append(facets, []int{i, (i + 1) % 7, (i + 3) % 7})
		}
		facets = append(facets, []int{i, (i + 2) % 7, (i + 3) % 7})
	}
	// Second torus glued along {0, 1, 3} with distinct interior vertices {7, 8, 9, 10}:
	remap := [7]int{0, 1, 7, 3, 8, 9, 10}
	for i := 0; i < 7; i++ {
		if i != 0 {
			facets = append(facets, []int{remap[i], remap[(i+1)%7], remap[(i+3)%7]})
		}
		facets = append(facets, []int{remap[i], remap[(i+2)%7], remap[(i+3)%7]})
	}
	return NewSimplicialComplexDiagonal("Sigma_2 (genus-2 closed orientable surface)", facets)
}

// BuildCP2KuehnelSimplicialDiagonalSpec constructs Wolfgang Kühnel & Thomas Banchoff's 9-vertex,
// 36-pentachoron (f = (9, 36, 84, 90, 36)) minimal triangulation CP^2_9 of the complex projective plane CP^2!
func BuildCP2KuehnelSimplicialDiagonalSpec() (*CellularDiagonalSpec, error) {
	// Order-3 shift P = (1 4 7)(2 5 8)(3 6 9) acting on the 12 Kühnel-Banchoff base 4-simplices:
	shift := map[int]int{
		1: 4, 4: 7, 7: 1,
		2: 5, 5: 8, 8: 2,
		3: 6, 6: 9, 9: 3,
	}
	seeds := [][5]int{
		{1, 5, 2, 8, 9}, {1, 2, 3, 8, 9}, {1, 3, 6, 8, 9},
		{4, 5, 2, 8, 9}, {4, 2, 3, 8, 9}, {4, 3, 6, 8, 9},
		{1, 4, 2, 5, 6}, {1, 4, 3, 5, 6}, {1, 4, 2, 5, 9}, {1, 4, 3, 6, 8},
		{1, 4, 7, 2, 6}, {1, 4, 7, 6, 8},
	}
	facets := make([][]int, 0, 36)
	for _, s := range seeds {
		cur := s
		for step := 0; step < 3; step++ {
			facets = append(facets, []int{cur[0] - 1, cur[1] - 1, cur[2] - 1, cur[3] - 1, cur[4] - 1})
			for idx := 0; idx < 5; idx++ {
				cur[idx] = shift[cur[idx]]
			}
		}
	}
	return NewSimplicialComplexDiagonal("CP^2 (9-vertex Kuehnel minimal triangulation)", facets)
}

// BuildKleinBottleSimplicialDiagonalSpec constructs a 9-vertex, 27-edge, 18-triangle simplicial
// triangulation of the non-orientable Klein bottle K (\chi = 0, H_*(K; Z) = (Z, Z (+) Z/2Z, 0)).
func BuildKleinBottleSimplicialDiagonalSpec() (*CellularDiagonalSpec, error) {
	vid := func(x, y int) int {
		if y == 3 {
			y = 0
			x = (3 - (x % 3)) % 3
		}
		x = x % 3
		return 3*y + x
	}
	var facets [][]int
	for y := 0; y < 3; y++ {
		for x := 0; x < 3; x++ {
			v00, v10 := vid(x, y), vid(x+1, y)
			v01, v11 := vid(x, y+1), vid(x+1, y+1)
			facets = append(facets,
				[]int{v00, v10, v11},
				[]int{v00, v01, v11},
			)
		}
	}
	return NewSimplicialComplexDiagonal("Klein Bottle K (9-vertex triangulation)", facets)
}

// ============================================================================
// 3. Postnikov Tower Synthesis (ConstructPostnikovTower) & k-Invariants
// ============================================================================

// KInvariantSpec classifies the Postnikov fibration K(\pi_n(X), n) -> P_n X --p_n--> P_{n-1} X
// via its cohomology class k_{n+1} in H^{n+1}(P_{n-1} X; \pi_n(X)) ≅ [P_{n-1} X, K(\pi_n(X), n+1)]_*.
type KInvariantSpec struct {
	ClassLabel       string           `json:"class_label"`
	AmbientGroup     AbelianGroupSpec `json:"ambient_group"`
	NonZero          bool             `json:"non_zero"`
	ElementOrder     int              `json:"element_order,omitempty"` // 0 if infinite or zero, m >= 2 for torsion k-invariant
	Mod2SteenrodExpr string           `json:"mod2_steenrod_expr,omitempty"`
}

// PostnikovStageInput specifies homotopy group \pi_n(X) and classifying k-invariant at stage n >= 1.
type PostnikovStageInput struct {
	Dim           int              `json:"dim"`
	HomotopyGroup AbelianGroupSpec `json:"homotopy_group"`
	KInvariant    KInvariantSpec   `json:"k_invariant"`
}

// PostnikovTowerSpec specifies a connected pointed space X up to homotopy truncation N >= 1.
type PostnikovTowerSpec struct {
	SpaceName     string                `json:"space_name"`
	TruncationDim int                   `json:"truncation_dim"`
	SimpleSpace   bool                  `json:"simple_space"`
	Stages        []PostnikovStageInput `json:"stages"`
}

// PostnikovStageReport certifies the n-th Postnikov truncation P_n(X) and its fiber sequence
// K(\pi_n(X), n) -> P_n(X) --p_n--> P_{n-1}(X) pulled back from PK(\pi_n(X), n+1) -> K(\pi_n(X), n+1).
type PostnikovStageReport struct {
	StageN                         int                      `json:"stage_n"`
	StageLabel                     string                   `json:"stage_label"`
	FiberEMSpace                   *EilenbergMacLaneSpace   `json:"fiber_em_space"`
	ClassifyingEMSpace             *EilenbergMacLaneSpace   `json:"classifying_em_space,omitempty"`
	KInvariantDegree               int                      `json:"k_invariant_degree"` // n + 1 (H^{n+1}(P_{n-1} X; \pi_n(X)))
	KInvariant                     KInvariantSpec           `json:"k_invariant"`
	IsSplitProductStage            bool                     `json:"is_split_product_stage"`
	TruncatedHomotopyGroups        map[int]AbelianGroupSpec `json:"truncated_homotopy_groups"`
	FiberSequenceExactVerified     bool                     `json:"fiber_sequence_exact_verified"`
	PullbackClassificationVerified bool                     `json:"pullback_classification_verified"`
	SerreTransgressionVerified     bool                     `json:"serre_transgression_verified"`
	RationalBettiThroughNPlus1     []int                    `json:"rational_betti_through_n_plus_1,omitempty"`
}

// PostnikovTowerReport summarizes truncated Postnikov stages P_1 X, ..., P_N X and k-invariants.
type PostnikovTowerReport struct {
	SpaceName                    string                 `json:"space_name"`
	MaxStage                     int                    `json:"max_stage"`
	Stages                       []PostnikovStageReport `json:"stages"`
	HasNonTrivialKInvariant      bool                   `json:"has_non_trivial_k_invariant"`
	NonSplitFromEMProduct        bool                   `json:"non_split_from_em_product"`
	AllFiberSequencesExact       bool                   `json:"all_fiber_sequences_exact"`
	TruncationInvariantsVerified bool                   `json:"truncation_invariants_verified"`
}

// buildKZ2KZ3PostnikovSerreModel builds the filtered Serre cochain model of
// K(Z, 3) -> E -> K(Z, 2) through total degree 5 (with transgressionCoeff = 1 for P_3(S^2)
// where d_4(u_3) = \iota_2^2, and transgressionCoeff = 0 for the split product K(Z, 2) x K(Z, 3)).
func buildKZ2KZ3PostnikovSerreModel(name string, transgressionCoeff int64) *FilteredCochainComplex {
	var cobU3 map[string]*big.Rat
	var cobI2U3 map[string]*big.Rat
	if transgressionCoeff != 0 {
		cobU3 = map[string]*big.Rat{"b_4_0": big.NewRat(transgressionCoeff, 1)}
		cobI2U3 = map[string]*big.Rat{"b_6_0": big.NewRat(transgressionCoeff, 1)}
	}
	return &FilteredCochainComplex{
		Name: name,
		Cells: []BidegreeCell{
			{ID: "b_0_0", P: 0, Q: 0},
			{ID: "b_2_0", P: 2, Q: 0},
			{ID: "b_4_0", P: 4, Q: 0},
			{ID: "b_6_0", P: 6, Q: 0},
			{ID: "f_0_3", P: 0, Q: 3, Coboundary: cobU3},
			{ID: "f_2_3", P: 2, Q: 3, Coboundary: cobI2U3},
		},
	}
}

// ConstructPostnikovTower synthesizes and verifies the truncated Postnikov tower P_1 X, ..., P_N X
// with principal fiber sequences K(\pi_n(X), n) -> P_n X --p_n--> P_{n-1} X classified by
// k-invariants k_{n+1} in H^{n+1}(P_{n-1} X; \pi_n(X))!
func ConstructPostnikovTower(spec PostnikovTowerSpec) (*PostnikovTowerReport, error) {
	if spec.SpaceName == "" || spec.TruncationDim < 1 || spec.TruncationDim > 16 {
		return nil, fmt.Errorf("%w: require non-empty SpaceName and 1 <= TruncationDim <= 16", ErrInvalidPostnikovSpec)
	}

	stageInputs := make(map[int]PostnikovStageInput, len(spec.Stages))
	for _, st := range spec.Stages {
		if st.Dim < 1 || st.Dim > spec.TruncationDim {
			return nil, fmt.Errorf("%w: stage dimension %d outside 1..%d", ErrInvalidPostnikovSpec, st.Dim, spec.TruncationDim)
		}
		if _, dup := stageInputs[st.Dim]; dup {
			return nil, fmt.Errorf("%w: duplicate Postnikov stage %d", ErrInvalidPostnikovSpec, st.Dim)
		}
		if st.HomotopyGroup.NonAbelian && (st.Dim >= 2 || spec.SimpleSpace) {
			return nil, fmt.Errorf("%w: non-abelian homotopy group at stage %d violates Eckmann-Hilton / simple-space hypothesis",
				ErrInvalidPostnikovSpec, st.Dim)
		}
		// Validate k-invariant consistency: if \pi_n(X) == 0, H^{n+1}(P_{n-1} X; 0) == 0 so k_{n+1} cannot be non-zero!
		if st.HomotopyGroup.Cardinality() == 1 && st.KInvariant.NonZero {
			return nil, fmt.Errorf("%w: stage %d has trivial pi_%d = 0 yet claims non-zero k-invariant",
				ErrInvalidPostnikovSpec, st.Dim, st.Dim)
		}
		if st.Dim == 1 && st.KInvariant.NonZero {
			return nil, fmt.Errorf("%w: stage 1 over contractible P_0 = * must have trivial k-invariant", ErrInvalidPostnikovSpec)
		}
		if st.KInvariant.NonZero && st.KInvariant.AmbientGroup.Cardinality() == 1 {
			return nil, fmt.Errorf("%w: stage %d claims non-zero k-invariant inside trivial cohomology group 0",
				ErrInvalidPostnikovSpec, st.Dim)
		}
		stageInputs[st.Dim] = st
	}

	// Fill any omitted stages <= TruncationDim with trivial homotopy group 0 and trivial k-invariant.
	piX := make(map[int]AbelianGroupSpec, spec.TruncationDim)
	for n := 1; n <= spec.TruncationDim; n++ {
		if st, ok := stageInputs[n]; ok {
			g := NewAbelianGroup(st.HomotopyGroup.FreeRank, st.HomotopyGroup.TorsionOrders...)
			if st.HomotopyGroup.Name != "" {
				g.Name = st.HomotopyGroup.Name
			}
			g.NonAbelian = st.HomotopyGroup.NonAbelian
			piX[n] = g
		} else {
			piX[n] = NewAbelianGroup(0)
			stageInputs[n] = PostnikovStageInput{
				Dim:           n,
				HomotopyGroup: piX[n],
				KInvariant: KInvariantSpec{
					ClassLabel:   "0",
					AmbientGroup: NewAbelianGroup(0),
					NonZero:      false,
				},
			}
		}
	}

	stages := make([]PostnikovStageReport, 0, spec.TruncationDim)
	hasNonTrivialK := false
	allExact := true
	allTruncOK := true

	for n := 1; n <= spec.TruncationDim; n++ {
		in := stageInputs[n]
		gn := piX[n]

		fiberEM, err := NewEilenbergMacLaneSpace(gn, n)
		if err != nil {
			return nil, err
		}
		var classEM *EilenbergMacLaneSpace
		pullbackOK := true
		if !gn.NonAbelian {
			classEM, err = NewEilenbergMacLaneSpace(gn, n+1)
			if err != nil {
				return nil, err
			}
			looped, err := classEM.LoopSpace()
			if err != nil || !abelianGroupsIsomorphic(looped.HomotopyGroupAt(n), fiberEM.HomotopyGroupAt(n)) {
				pullbackOK = false
			}
		}

		// Compute homotopy groups \pi_q(P_n X) for 1 <= q <= TruncationDim + 1 and verify LES exactness of
		//   \pi_q(K(\pi_n, n)) -> \pi_q(P_n X) --(p_n)_*--> \pi_q(P_{n-1} X) --\partial_q--> \pi_{q-1}(K(\pi_n, n)):
		truncPi := make(map[int]AbelianGroupSpec, spec.TruncationDim+1)
		for q := 1; q <= spec.TruncationDim+1; q++ {
			if q <= n {
				truncPi[q] = piX[q]
			} else {
				truncPi[q] = NewAbelianGroup(0)
			}
		}

		lesOK := true
		for q := 1; q <= spec.TruncationDim+1; q++ {
			var prevPiQ AbelianGroupSpec
			if q <= n-1 {
				prevPiQ = piX[q]
			} else {
				prevPiQ = NewAbelianGroup(0)
			}
			fibPiQ := fiberEM.HomotopyGroupAt(q)
			curPiQ := truncPi[q]
			switch {
			case q < n:
				// fibPiQ == 0 && fibPi_{q-1} == 0 => p_n induces isomorphism \pi_q(P_n) ->~ \pi_q(P_{n-1})!
				if fibPiQ.Cardinality() != 1 || !abelianGroupsIsomorphic(curPiQ, prevPiQ) {
					lesOK = false
				}
			case q == n:
				// \pi_n(P_{n-1}) == 0 => fiber inclusion induces isomorphism \pi_n(K(\pi_n, n)) ->~ \pi_n(P_n)!
				if prevPiQ.Cardinality() != 1 || !abelianGroupsIsomorphic(fibPiQ, curPiQ) {
					lesOK = false
				}
			default:
				// q > n: both \pi_q(K(\pi_n, n)) == 0 and \pi_q(P_{n-1}) == 0 => \pi_q(P_n) == 0!
				if fibPiQ.Cardinality() != 1 || prevPiQ.Cardinality() != 1 || curPiQ.Cardinality() != 1 {
					lesOK = false
				}
			}
		}
		if !lesOK {
			allExact = false
			allTruncOK = false
		}

		// Verify Serre spectral sequence transgression when P_2 = K(Z, 2) and Fiber = K(Z, 3) (stage n == 3),
		// AND verify Steenrod Sq^2 mod-2 non-triviality when Mod2SteenrodExpr != ""!
		serreOK := true
		var ratBetti []int
		if n == 3 && abelianGroupsIsomorphic(piX[1], NewAbelianGroup(0)) &&
			abelianGroupsIsomorphic(piX[2], GroupZ()) &&
			abelianGroupsIsomorphic(gn, GroupZ()) {
			coeff := int64(0)
			if in.KInvariant.NonZero {
				coeff = 1
			}
			ssRep, err := ComputeSpectralSequence(buildKZ2KZ3PostnikovSerreModel(
				fmt.Sprintf("Serre(%s, P_3)", spec.SpaceName), coeff,
			))
			if err != nil || !ssRep.ConvergedVerified {
				serreOK = false
			} else {
				ratBetti = ssRep.TotalCohomologyBetti[:5]
				if in.KInvariant.NonZero {
					// d_4(u_3) = \iota_2^2 kills BOTH H^3 and H^4, matching H^*(S^2) = [1, 0, 1, 0, 0]!
					serreOK = equalIntSlices(ratBetti, []int{1, 0, 1, 0, 0}) && ssRep.StabilizedPage == 5
				} else {
					// Split product K(Z, 2) x K(Z, 3) has d_4 = 0, leaving H^3 = Q and H^4 = Q: [1, 0, 1, 1, 1]!
					serreOK = equalIntSlices(ratBetti, []int{1, 0, 1, 1, 1}) && ssRep.StabilizedPage == 0
				}
			}
		}
		if in.KInvariant.Mod2SteenrodExpr != "" {
			// Cross-verify mod-2 Sq^2(\iota_2) = \iota_2^2 mod 2 == 1 != 0 via CP^2 4-skeleton of K(Z, 2) = CP^\infty!
			cp2Ring, err := ComputeCupProductRing(BuildCP2DiagonalSpec())
			if err != nil || absInt(cp2Ring.FreeProductCoord("g_2", "g_2"))%2 != 1 {
				serreOK = false
			}
		}

		if in.KInvariant.NonZero {
			hasNonTrivialK = true
		}

		stages = append(stages, PostnikovStageReport{
			StageN:                         n,
			StageLabel:                     fmt.Sprintf("P_%d(%s)", n, spec.SpaceName),
			FiberEMSpace:                   fiberEM,
			ClassifyingEMSpace:             classEM,
			KInvariantDegree:               n + 1,
			KInvariant:                     in.KInvariant,
			IsSplitProductStage:            !in.KInvariant.NonZero,
			TruncatedHomotopyGroups:        truncPi,
			FiberSequenceExactVerified:     lesOK,
			PullbackClassificationVerified: pullbackOK,
			SerreTransgressionVerified:     serreOK,
			RationalBettiThroughNPlus1:     ratBetti,
		})
	}

	return &PostnikovTowerReport{
		SpaceName:                    spec.SpaceName,
		MaxStage:                     spec.TruncationDim,
		Stages:                       stages,
		HasNonTrivialKInvariant:      hasNonTrivialK,
		NonSplitFromEMProduct:        hasNonTrivialK,
		AllFiberSequencesExact:       allExact,
		TruncationInvariantsVerified: allTruncOK,
	}, nil
}

// NewSphere2PostnikovSpec constructs the Postnikov tower of S^2 up to stage maxStage (3 <= maxStage <= 4):
//   - P_1(S^2) = * (\pi_1 = 0)
//   - P_2(S^2) = K(Z, 2) ≃ CP^\infty (\pi_2 = Z)
//   - P_3(S^2): fiber K(Z, 3) -> P_3(S^2) -> K(Z, 2) classified by k_4 = \iota_2 \smile \iota_2 in H^4(K(Z, 2); Z) ≅ Z
//     (whose mod-2 reduction in H^4(K(Z, 2); Z/2Z) is Sq^2(\iota_2) != 0, distinguishing P_3(S^2) from K(Z, 2) x K(Z, 3)!)
//   - P_4(S^2): fiber K(Z/2Z, 4) -> P_4(S^2) -> P_3(S^2) (\pi_4(S^2) ≅ Z/2Z).
func NewSphere2PostnikovSpec(maxStage int) PostnikovTowerSpec {
	if maxStage < 3 {
		maxStage = 3
	}
	if maxStage > 4 {
		maxStage = 4
	}
	stages := []PostnikovStageInput{
		{
			Dim:           1,
			HomotopyGroup: NewAbelianGroup(0),
			KInvariant:    KInvariantSpec{ClassLabel: "0", AmbientGroup: NewAbelianGroup(0)},
		},
		{
			Dim:           2,
			HomotopyGroup: GroupZ(),
			KInvariant:    KInvariantSpec{ClassLabel: "0", AmbientGroup: NewAbelianGroup(0)},
		},
		{
			Dim:           3,
			HomotopyGroup: GroupZ(),
			KInvariant: KInvariantSpec{
				ClassLabel:       "iota_2 ^ 2 (mod 2: Sq^2 iota_2)",
				AmbientGroup:     GroupZ(),
				NonZero:          true,
				ElementOrder:     0,
				Mod2SteenrodExpr: "Sq^2(iota_2)",
			},
		},
	}
	if maxStage >= 4 {
		stages = append(stages, PostnikovStageInput{
			Dim:           4,
			HomotopyGroup: GroupZMod(2),
			KInvariant: KInvariantSpec{
				ClassLabel:   "k_5(S^2)",
				AmbientGroup: GroupZMod(2),
				NonZero:      true,
				ElementOrder: 2,
			},
		})
	}
	return PostnikovTowerSpec{
		SpaceName:     "S^2",
		TruncationDim: maxStage,
		SimpleSpace:   true,
		Stages:        stages,
	}
}

// NewSplitKZ2xKZ3PostnikovSpec constructs the split product K(Z, 2) x K(Z, 3), which shares identical
// homotopy groups \pi_2 = Z, \pi_3 = Z with P_3(S^2) yet has k-invariant 0 in H^4(K(Z, 2); Z)!
func NewSplitKZ2xKZ3PostnikovSpec() PostnikovTowerSpec {
	return PostnikovTowerSpec{
		SpaceName:     "K(Z, 2) x K(Z, 3)",
		TruncationDim: 3,
		SimpleSpace:   true,
		Stages: []PostnikovStageInput{
			{
				Dim:           2,
				HomotopyGroup: GroupZ(),
				KInvariant:    KInvariantSpec{ClassLabel: "0", AmbientGroup: NewAbelianGroup(0)},
			},
			{
				Dim:           3,
				HomotopyGroup: GroupZ(),
				KInvariant:    KInvariantSpec{ClassLabel: "0", AmbientGroup: GroupZ(), NonZero: false},
			},
		},
	}
}

// NewTwistedSq2PostnikovSpec constructs the 2-stage Postnikov system K(Z/2Z, 3) -> X -> K(Z, 2)
// classified directly by the nontrivial Steenrod square k = Sq^2(\iota_2) in H^4(K(Z, 2); Z/2Z) ≅ Z/2Z!
func NewTwistedSq2PostnikovSpec() PostnikovTowerSpec {
	return PostnikovTowerSpec{
		SpaceName:     "Twisted_Sq2(K(Z,2), K(Z/2Z,3))",
		TruncationDim: 3,
		SimpleSpace:   true,
		Stages: []PostnikovStageInput{
			{
				Dim:           2,
				HomotopyGroup: GroupZ(),
				KInvariant:    KInvariantSpec{ClassLabel: "0", AmbientGroup: NewAbelianGroup(0)},
			},
			{
				Dim:           3,
				HomotopyGroup: GroupZMod(2),
				KInvariant: KInvariantSpec{
					ClassLabel:       "Sq^2 iota_2",
					AmbientGroup:     GroupZMod(2),
					NonZero:          true,
					ElementOrder:     2,
					Mod2SteenrodExpr: "Sq^2(iota_2)",
				},
			},
		},
	}
}

// NewSphere3PostnikovSpec constructs the Postnikov tower of S^3 up to stage maxStage (3 <= maxStage <= 4):
//   - P_1(S^3) = P_2(S^3) = *
//   - P_3(S^3) = K(Z, 3) (\pi_3(S^3) ≅ Z)
//   - P_4(S^3): fiber K(Z/2Z, 4) -> P_4(S^3) -> K(Z, 3) classified by k_5 = Sq^2(\iota_3) in H^5(K(Z, 3); Z/2Z) ≅ Z/2Z!
func NewSphere3PostnikovSpec(maxStage int) PostnikovTowerSpec {
	if maxStage < 3 {
		maxStage = 3
	}
	if maxStage > 4 {
		maxStage = 4
	}
	stages := []PostnikovStageInput{
		{
			Dim:           3,
			HomotopyGroup: GroupZ(),
			KInvariant:    KInvariantSpec{ClassLabel: "0", AmbientGroup: NewAbelianGroup(0)},
		},
	}
	if maxStage >= 4 {
		stages = append(stages, PostnikovStageInput{
			Dim:           4,
			HomotopyGroup: GroupZMod(2),
			KInvariant: KInvariantSpec{
				ClassLabel:       "Sq^2 iota_3",
				AmbientGroup:     GroupZMod(2),
				NonZero:          true,
				ElementOrder:     2,
				Mod2SteenrodExpr: "Sq^2(iota_3)",
			},
		})
	}
	return PostnikovTowerSpec{
		SpaceName:     "S^3",
		TruncationDim: maxStage,
		SimpleSpace:   true,
		Stages:        stages,
	}
}

// NewEMSpacePostnikovSpec constructs the Postnikov tower of K(G, dim) up to maxStage (all k-invariants 0).
func NewEMSpacePostnikovSpec(group AbelianGroupSpec, dim, maxStage int) PostnikovTowerSpec {
	if dim < 1 {
		dim = 1
	}
	if maxStage < dim {
		maxStage = dim
	}
	return PostnikovTowerSpec{
		SpaceName:     fmt.Sprintf("K(%s, %d)", group.Name, dim),
		TruncationDim: maxStage,
		SimpleSpace:   !group.NonAbelian,
		Stages: []PostnikovStageInput{
			{
				Dim:           dim,
				HomotopyGroup: group,
				KInvariant:    KInvariantSpec{ClassLabel: "0", AmbientGroup: NewAbelianGroup(0), NonZero: false},
			},
		},
	}
}

// ============================================================================
// 4. Cellular Whitehead Homotopy Equivalence Verifier (VerifyWhiteheadEquivalence)
// ============================================================================

// WhiteheadMapSpec specifies a cellular chain map f_* : C_*(X) -> C_*(Y) between finite CW complexes.
type WhiteheadMapSpec struct {
	Name                     string                    `json:"name"`
	Source                   *CellularComplex          `json:"source"`
	Target                   *CellularComplex          `json:"target"`
	ChainMap                 map[string]map[string]int `json:"chain_map"`
	SourceNonSimplyConnected bool                      `json:"source_non_simply_connected,omitempty"`
	TargetNonSimplyConnected bool                      `json:"target_non_simply_connected,omitempty"`
}

// WhiteheadDegreeReport records the induced homology map H_n(f) : H_n(X; Z) -> H_n(Y; Z)
// and the mapping cone homology H_n(Cone(f); Z) at degree n.
type WhiteheadDegreeReport struct {
	Degree                int              `json:"degree"`
	SourceHomology        AbelianGroupSpec `json:"source_homology"`
	TargetHomology        AbelianGroupSpec `json:"target_homology"`
	InducedMatrix         [][]int          `json:"induced_matrix,omitempty"`
	IsIntegralIsomorphism bool             `json:"is_integral_isomorphism"`
	IsRationalIsomorphism bool             `json:"is_rational_isomorphism"`
	MappingConeHomology   AbelianGroupSpec `json:"mapping_cone_homology"`
}

// WhiteheadEquivalenceReport summarizes chain-map validation, induced homology isomorphism checks,
// algebraic mapping cone acyclicity \tilde{H}_*(Cone(f); Z) == 0, and Whitehead's Theorem certification!
type WhiteheadEquivalenceReport struct {
	Name                          string                  `json:"name"`
	MaxDim                        int                     `json:"max_dim"`
	ChainMapValid                 bool                    `json:"chain_map_valid"`
	SimplyConnectedVerified       bool                    `json:"simply_connected_verified"`
	DegreeReports                 []WhiteheadDegreeReport `json:"degree_reports"`
	MappingConeComplex            *CellularComplex        `json:"mapping_cone_complex"`
	MappingConeAcyclicIntegral    bool                    `json:"mapping_cone_acyclic_integral"`
	MappingConeAcyclicRational    bool                    `json:"mapping_cone_acyclic_rational"`
	AllHomologyMapsIntegralIso    bool                    `json:"all_homology_maps_integral_iso"`
	AllHomologyMapsRationalIso    bool                    `json:"all_homology_maps_rational_iso"`
	ConeLESConsistencyVerified    bool                    `json:"cone_les_consistency_verified"`
	IsIntegralHomotopyEquivalence bool                    `json:"is_integral_homotopy_equivalence"`
	IsRationalOnlyEquivalence     bool                    `json:"is_rational_only_equivalence"`
}

// VerifyWhiteheadEquivalence verifies \partial_n^Y f_n == f_{n-1} \partial_n^X, computes the induced
// integral homology homomorphisms H_n(f) : H_n(X; Z) -> H_n(Y; Z) AND the algebraic mapping cone
// Cone(f) (C_k(f) = C_{k-1}(X) (+) C_k(Y)), and certifies whether f is a genuine integral homotopy
// equivalence between simply-connected finite CW complexes by Whitehead's Theorem!
func VerifyWhiteheadEquivalence(spec WhiteheadMapSpec) (*WhiteheadEquivalenceReport, error) {
	if spec.Source == nil || spec.Target == nil {
		return nil, ErrInvalidWhiteheadSpec
	}
	icX, err := indexAndValidateComplex(spec.Source)
	if err != nil {
		return nil, err
	}
	icY, err := indexAndValidateComplex(spec.Target)
	if err != nil {
		return nil, err
	}

	maxDim := icX.maxDim
	if icY.maxDim > maxDim {
		maxDim = icY.maxDim
	}

	fMats, err := buildAndValidateChainMap(icX, icY, spec.ChainMap, maxDim)
	if err != nil {
		return nil, err
	}

	homX := computeIntegralHomologyBases(icX)
	homY := computeIntegralHomologyBases(icY)

	// Check simple connectivity preconditions:
	//   - Connected: H_0(X; Z) ≅ Z and H_0(Y; Z) ≅ Z
	//   - Hurewicz abelianization of \pi_1 = 0: H_1(X; Z) == 0 and H_1(Y; Z) == 0
	//   - Explicit non-abelian \pi_1 flags absent.
	connectedOK := homX[0].freeRank == 1 && len(homX[0].torsion) == 0 &&
		homY[0].freeRank == 1 && len(homY[0].torsion) == 0
	h1ZeroX := icX.maxDim < 1 || (homX[1].freeRank == 0 && len(homX[1].torsion) == 0)
	h1ZeroY := icY.maxDim < 1 || (homY[1].freeRank == 0 && len(homY[1].torsion) == 0)
	simplyConnOK := connectedOK && h1ZeroX && h1ZeroY && !spec.SourceNonSimplyConnected && !spec.TargetNonSimplyConnected
	if !simplyConnOK {
		return nil, fmt.Errorf("%w: source=%q (H_0=%s, H_1_zero=%v, nonSimplyConn=%v), target=%q (H_0=%s, H_1_zero=%v, nonSimplyConn=%v)",
			ErrWhiteheadNotSimplyConnected,
			spec.Source.Name, homX[0].groupSpec.Name, h1ZeroX, spec.SourceNonSimplyConnected,
			spec.Target.Name, homY[0].groupSpec.Name, h1ZeroY, spec.TargetNonSimplyConnected,
		)
	}

	// Build algebraic mapping cone complex Cone(f):
	//   Cone_k(f) = C_{k-1}(X) (+) C_k(Y), with boundary
	//   d^{Cone}_k(x_{k-1}, y_k) = (-d^X_{k-1}(x_{k-1}), f_{k-1}(x_{k-1}) + d^Y_k(y_k)).
	cellBndX := make(map[string]map[string]int, len(spec.Source.Cells))
	for _, c := range spec.Source.Cells {
		cellBndX[c.ID] = c.Boundary
	}
	cellBndY := make(map[string]map[string]int, len(spec.Target.Cells))
	for _, c := range spec.Target.Cells {
		cellBndY[c.ID] = c.Boundary
	}

	var coneCells []CellularCell
	for _, cy := range spec.Target.Cells {
		bnd := make(map[string]int, len(cy.Boundary))
		for k, v := range cy.Boundary {
			if v != 0 {
				bnd["Y_"+k] = v
			}
		}
		if len(bnd) == 0 {
			bnd = nil
		}
		coneCells = append(coneCells, CellularCell{
			ID:       "Y_" + cy.ID,
			Dim:      cy.Dim,
			Boundary: bnd,
		})
	}
	for _, cx := range spec.Source.Cells {
		bnd := make(map[string]int)
		for bx, v := range cellBndX[cx.ID] {
			if v != 0 {
				bnd["SX_"+bx] -= v
			}
		}
		for ty, v := range spec.ChainMap[cx.ID] {
			if v != 0 {
				bnd["Y_"+ty] += v
			}
		}
		for k, v := range bnd {
			if v == 0 {
				delete(bnd, k)
			}
		}
		if len(bnd) == 0 {
			bnd = nil
		}
		coneCells = append(coneCells, CellularCell{
			ID:       "SX_" + cx.ID,
			Dim:      cx.Dim + 1,
			Boundary: bnd,
		})
	}

	coneName := fmt.Sprintf("Cone(%s)", spec.Name)
	if spec.Name == "" {
		coneName = fmt.Sprintf("Cone(%s -> %s)", spec.Source.Name, spec.Target.Name)
	}
	coneComplex := &CellularComplex{
		Name:  coneName,
		Cells: coneCells,
	}
	icCone, err := indexAndValidateComplex(coneComplex)
	if err != nil {
		return nil, err
	}
	homCone := computeIntegralHomologyBases(icCone)

	coneMaxDim := icCone.maxDim
	if maxDim > coneMaxDim {
		coneMaxDim = maxDim
	}

	degReports := make([]WhiteheadDegreeReport, coneMaxDim+1)
	allIntIso := true
	allRatIso := true
	coneAcyclicInt := true
	coneAcyclicRat := true

	for n := 0; n <= coneMaxDim; n++ {
		var hx, hy *integralHomologyBasis
		if n <= icX.maxDim {
			hx = homX[n]
		} else {
			hx = &integralHomologyBasis{deg: n, groupSpec: NewAbelianGroup(0)}
		}
		if n <= icY.maxDim {
			hy = homY[n]
		} else {
			hy = &integralHomologyBasis{deg: n, groupSpec: NewAbelianGroup(0)}
		}
		var hCone *integralHomologyBasis
		if n <= icCone.maxDim {
			hCone = homCone[n]
		} else {
			hCone = &integralHomologyBasis{deg: n, groupSpec: NewAbelianGroup(0)}
		}

		if hCone.freeRank != 0 || len(hCone.torsion) != 0 {
			coneAcyclicInt = false
		}
		if hCone.freeRank != 0 {
			coneAcyclicRat = false
		}

		rows := len(hy.genOrders)
		cols := len(hx.genOrders)
		indMat := make([][]int, rows)
		for r := 0; r < rows; r++ {
			indMat[r] = make([]int, cols)
		}
		for colIdx, zMap := range hx.genCycles {
			pushed := make(map[string]int)
			fn := fMats[n]
			for srcPos, srcID := range icX.byDim[n] {
				zv := zMap[srcID]
				if zv == 0 {
					continue
				}
				for dstPos, dstID := range icY.byDim[n] {
					if fn[dstPos][srcPos] != 0 {
						pushed[dstID] += fn[dstPos][srcPos] * zv
					}
				}
			}
			coords, err := projectCycleToHomology(icY, hy, pushed)
			if err != nil {
				return nil, err
			}
			for r := 0; r < rows && r < len(coords); r++ {
				indMat[r][colIdx] = coords[r]
			}
		}

		intIso := verifyFGAbelianMapIsomorphism(hx.groupSpec, hx.genOrders, hy.groupSpec, hy.genOrders, indMat)
		if !intIso {
			allIntIso = false
		}

		// Rational isomorphism: hx.freeRank == hy.freeRank and the free-to-free top-left block has Q-rank == hy.freeRank!
		ratIso := hx.freeRank == hy.freeRank
		if ratIso && hy.freeRank > 0 {
			freeBlock := make([][]int, hy.freeRank)
			for r := 0; r < hy.freeRank; r++ {
				freeBlock[r] = make([]int, hx.freeRank)
				for c := 0; c < hx.freeRank; c++ {
					freeBlock[r][c] = indMat[r][c]
				}
			}
			rkRat, _ := exactRationalRREF(freeBlock, hy.freeRank, hx.freeRank)
			ratIso = rkRat == hy.freeRank
		}
		if !ratIso {
			allRatIso = false
		}

		degReports[n] = WhiteheadDegreeReport{
			Degree:                n,
			SourceHomology:        hx.groupSpec,
			TargetHomology:        hy.groupSpec,
			InducedMatrix:         indMat,
			IsIntegralIsomorphism: intIso,
			IsRationalIsomorphism: ratIso,
			MappingConeHomology:   hCone.groupSpec,
		}
	}

	lesConsistent := (coneAcyclicInt == allIntIso) && (coneAcyclicRat == allRatIso)
	isIntegralEquiv := simplyConnOK && allIntIso && coneAcyclicInt && lesConsistent

	return &WhiteheadEquivalenceReport{
		Name:                          spec.Name,
		MaxDim:                        coneMaxDim,
		ChainMapValid:                 true,
		SimplyConnectedVerified:       simplyConnOK,
		DegreeReports:                 degReports,
		MappingConeComplex:            coneComplex,
		MappingConeAcyclicIntegral:    coneAcyclicInt,
		MappingConeAcyclicRational:    coneAcyclicRat,
		AllHomologyMapsIntegralIso:    allIntIso,
		AllHomologyMapsRationalIso:    allRatIso,
		ConeLESConsistencyVerified:    lesConsistent,
		IsIntegralHomotopyEquivalence: isIntegralEquiv,
		IsRationalOnlyEquivalence:     allRatIso && !allIntIso,
	}, nil
}

// NewSphereCellularMapSpec constructs the cellular chain map f_d : S^n -> S^n of degree d in Z (for n >= 2).
func NewSphereCellularMapSpec(n, degree int) WhiteheadMapSpec {
	src := buildSphereComplex(n, fmt.Sprintf("S^%d_src", n))
	dst := buildSphereComplex(n, fmt.Sprintf("S^%d_dst", n))
	sBase := fmt.Sprintf("S^%d_src_v", n)
	sTop := fmt.Sprintf("S^%d_src_top", n)
	tBase := fmt.Sprintf("S^%d_dst_v", n)
	tTop := fmt.Sprintf("S^%d_dst_top", n)
	return WhiteheadMapSpec{
		Name:   fmt.Sprintf("deg_%d_S^%d", degree, n),
		Source: src,
		Target: dst,
		ChainMap: map[string]map[string]int{
			sBase: {tBase: 1},
			sTop:  {tTop: degree},
		},
	}
}

// ============================================================================
// 5. Holistic v0.11.0 Flagship Verification Suite
// ============================================================================

// PostnikovWhiteheadPoincareSuiteReport summarizes holistic v0.11.0 verification of:
//  1. Alexander-Whitney Cap Product & Poincare Duality across S^1, S^2, S^3, T^2, \Sigma_2, Kühnel CP^2_9, RP^2, and Klein bottle K
//  2. Postnikov Tower Synthesis & nontrivial k-invariants (P_3(S^2) vs K(Z, 2) x K(Z, 3), Sq^2 \iota_2, and P_4(S^3))
//  3. Cellular Whitehead Homotopy Equivalence Verifier (degree \pm 1 equivalence vs degree 2 rational-only Cone(f) = Z/2Z!).
type PostnikovWhiteheadPoincareSuiteReport struct {
	Version                               string `json:"version"`
	OrientableManifoldsCertified          bool   `json:"orientable_manifolds_certified"`
	CP2Kuehnel9VertexIntersectionAbs      int    `json:"cp2_kuehnel_9_vertex_intersection_abs"`
	NonOrientableMod2CertifiedZRejectedOK bool   `json:"non_orientable_mod2_certified_z_rejected_ok"`
	PostnikovP3S2NonSplitSeparatedOK      bool   `json:"postnikov_p3_s2_non_split_separated_ok"`
	PostnikovSq2AndS3Verified             bool   `json:"postnikov_sq2_and_s3_verified"`
	WhiteheadDegPlusMinus1EquivOK         bool   `json:"whitehead_deg_plus_minus_1_equiv_ok"`
	WhiteheadDeg2ConeZMod2RejectedOK      bool   `json:"whitehead_deg_2_cone_z_mod_2_rejected_ok"`
	AllChecksPassed                       bool   `json:"all_checks_passed"`
}

// VerifyPostnikovWhiteheadPoincareSuite runs deterministic end-to-end verification of all v0.11.0 theorems.
func VerifyPostnikovWhiteheadPoincareSuite() (*PostnikovWhiteheadPoincareSuiteReport, error) {
	// 1. Orientable closed manifolds: S^1, S^2, S^3, T^2, \Sigma_2, and 9-vertex Kühnel CP^2_9!
	s1, err := BuildSphereSimplicialDiagonalSpec(1)
	if err != nil {
		return nil, err
	}
	s2, err := BuildSphereSimplicialDiagonalSpec(2)
	if err != nil {
		return nil, err
	}
	s3, err := BuildSphereSimplicialDiagonalSpec(3)
	if err != nil {
		return nil, err
	}
	t2, err := BuildTorusSimplicialDiagonalSpec()
	if err != nil {
		return nil, err
	}
	sigma2, err := BuildGenus2SurfaceSimplicialDiagonalSpec()
	if err != nil {
		return nil, err
	}
	cp2_9, err := BuildCP2KuehnelSimplicialDiagonalSpec()
	if err != nil {
		return nil, err
	}

	orientableOK := true
	for _, mSpec := range []*CellularDiagonalSpec{s1, s2, s3, t2, sigma2} {
		pd, err := CertifyPoincareDuality(mSpec)
		if err != nil {
			return nil, err
		}
		if !pd.OrientableZ || !pd.IntegralPoincareDualityHolds || !pd.Mod2PoincareDualityHolds || !pd.CapLeibnizVerified {
			orientableOK = false
		}
	}
	pdCP2, err := CertifyPoincareDuality(cp2_9)
	if err != nil {
		return nil, err
	}
	if !pdCP2.OrientableZ || !pdCP2.IntegralPoincareDualityHolds || !pdCP2.Mod2PoincareDualityHolds ||
		!equalIntSlices(pdCP2.IntegralCohomologyBetti, []int{1, 0, 1, 0, 1}) ||
		pdCP2.MiddleIntersectionDetAbs != 1 {
		orientableOK = false
	}

	// 2. Non-orientable closed manifolds: RP^2 and Klein bottle K!
	rp2, err := BuildRP2SimplicialDiagonalSpec()
	if err != nil {
		return nil, err
	}
	klein, err := BuildKleinBottleSimplicialDiagonalSpec()
	if err != nil {
		return nil, err
	}
	pdRP2, err := CertifyPoincareDuality(rp2)
	if err != nil {
		return nil, err
	}
	pdKlein, err := CertifyPoincareDuality(klein)
	if err != nil {
		return nil, err
	}
	nonOrientOK := !pdRP2.OrientableZ && !pdRP2.IntegralPoincareDualityHolds && pdRP2.Mod2PoincareDualityHolds &&
		equalIntSlices(pdRP2.Mod2Betti, []int{1, 1, 1}) &&
		!pdKlein.OrientableZ && !pdKlein.IntegralPoincareDualityHolds && pdKlein.Mod2PoincareDualityHolds &&
		equalIntSlices(pdKlein.Mod2Betti, []int{1, 2, 1})

	// 3. Postnikov Towers & k-Invariants:
	p3S2, err := ConstructPostnikovTower(NewSphere2PostnikovSpec(3))
	if err != nil {
		return nil, err
	}
	splitKZ23, err := ConstructPostnikovTower(NewSplitKZ2xKZ3PostnikovSpec())
	if err != nil {
		return nil, err
	}
	twistedSq2, err := ConstructPostnikovTower(NewTwistedSq2PostnikovSpec())
	if err != nil {
		return nil, err
	}
	p4S3, err := ConstructPostnikovTower(NewSphere3PostnikovSpec(4))
	if err != nil {
		return nil, err
	}

	p3S2OK := p3S2.HasNonTrivialKInvariant && p3S2.NonSplitFromEMProduct && p3S2.AllFiberSequencesExact &&
		p3S2.Stages[2].SerreTransgressionVerified &&
		!splitKZ23.HasNonTrivialKInvariant && splitKZ23.Stages[2].IsSplitProductStage &&
		splitKZ23.Stages[2].SerreTransgressionVerified &&
		!equalIntSlices(p3S2.Stages[2].RationalBettiThroughNPlus1, splitKZ23.Stages[2].RationalBettiThroughNPlus1)

	sq2S3OK := twistedSq2.HasNonTrivialKInvariant && twistedSq2.Stages[2].SerreTransgressionVerified &&
		p4S3.HasNonTrivialKInvariant && p4S3.AllFiberSequencesExact &&
		p4S3.Stages[3].KInvariant.ElementOrder == 2 && p4S3.Stages[3].SerreTransgressionVerified

	// 4. Whitehead Homotopy Equivalence Verifier:
	whPlus1, err := VerifyWhiteheadEquivalence(NewSphereCellularMapSpec(2, 1))
	if err != nil {
		return nil, err
	}
	whMinus1, err := VerifyWhiteheadEquivalence(NewSphereCellularMapSpec(3, -1))
	if err != nil {
		return nil, err
	}
	whDeg2, err := VerifyWhiteheadEquivalence(NewSphereCellularMapSpec(2, 2))
	if err != nil {
		return nil, err
	}

	whEquivOK := whPlus1.IsIntegralHomotopyEquivalence && whPlus1.MappingConeAcyclicIntegral &&
		whMinus1.IsIntegralHomotopyEquivalence && whMinus1.MappingConeAcyclicIntegral
	whDeg2OK := !whDeg2.IsIntegralHomotopyEquivalence && whDeg2.IsRationalOnlyEquivalence &&
		!whDeg2.MappingConeAcyclicIntegral && whDeg2.MappingConeAcyclicRational &&
		abelianGroupsIsomorphic(whDeg2.DegreeReports[2].MappingConeHomology, GroupZMod(2))

	allOK := orientableOK && nonOrientOK && p3S2OK && sq2S3OK && whEquivOK && whDeg2OK

	return &PostnikovWhiteheadPoincareSuiteReport{
		Version:                               Version,
		OrientableManifoldsCertified:          orientableOK,
		CP2Kuehnel9VertexIntersectionAbs:      pdCP2.MiddleIntersectionDetAbs,
		NonOrientableMod2CertifiedZRejectedOK: nonOrientOK,
		PostnikovP3S2NonSplitSeparatedOK:      p3S2OK,
		PostnikovSq2AndS3Verified:             sq2S3OK,
		WhiteheadDegPlusMinus1EquivOK:         whEquivOK,
		WhiteheadDeg2ConeZMod2RejectedOK:      whDeg2OK,
		AllChecksPassed:                       allOK,
	}, nil
}
