package search

import (
	"fmt"
	"math"
)

// SearchNystromRerankReport summarizes Nyström low-rank RBF kernel relevance reranking in primitives/search.
type SearchNystromRerankReport struct {
	NumDocuments             int       `json:"num_documents"`
	NumLandmarks             int       `json:"num_landmarks"`
	EffectiveDimension       float64   `json:"effective_dimension"`
	RelativeFrobeniusError   float64   `json:"relative_frobenius_error"`
	PredictedRelevanceScores []float64 `json:"predicted_relevance_scores"`
	TopDocumentIndex         int       `json:"top_document_index"`
	LeverageSumMatchesEffDim bool      `json:"leverage_sum_matches_eff_dim"`
}

func searchInvertPD(A [][]float64) ([][]float64, error) {
	n := len(A)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], A[i])
		aug[i][n+i] = 1.0
	}
	for col := 0; col < n; col++ {
		piv := col
		for r := col + 1; r < n; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[piv][col]) {
				piv = r
			}
		}
		if math.Abs(aug[piv][col]) < 1e-14 {
			return nil, fmt.Errorf("search: singular matrix")
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		for j := 0; j < 2*n; j++ {
			aug[col][j] /= div
		}
		for r := 0; r < n; r++ {
			if r != col {
				f := aug[r][col]
				for j := 0; j < 2*n; j++ {
					aug[r][j] -= f * aug[col][j]
				}
			}
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = make([]float64, n)
		copy(inv[i], aug[i][n:])
	}
	return inv, nil
}

// RerankDocumentsNystromKRR computes a Nyström low-rank RBF kernel approximation and Kernel Ridge Regression
// relevance reranker over document feature vectors. Self-contained inside primitives/search (zero sibling imports).
func RerankDocumentsNystromKRR(docFeatures [][]float64, relevanceLabels []float64, lengthScale, lambda float64, numLandmarks int) (SearchNystromRerankReport, error) {
	n := len(docFeatures)
	if n < 3 || len(relevanceLabels) != n {
		return SearchNystromRerankReport{}, fmt.Errorf("search: at least 3 documents with matching relevanceLabels required")
	}
	if lengthScale <= 0 {
		lengthScale = 1.0
	}
	if lambda <= 0 {
		lambda = 1e-2
	}
	if numLandmarks <= 0 || numLandmarks > n {
		numLandmarks = n
	}

	rbf := func(a, b []float64) float64 {
		var d2 float64
		for i := 0; i < len(a) && i < len(b); i++ {
			d := a[i] - b[i]
			d2 += d * d
		}
		return math.Exp(-d2 / (2.0 * lengthScale * lengthScale))
	}

	K := make([][]float64, n)
	Kreg := make([][]float64, n)
	for i := 0; i < n; i++ {
		K[i] = make([]float64, n)
		Kreg[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			K[i][j] = rbf(docFeatures[i], docFeatures[j])
			Kreg[i][j] = K[i][j]
		}
		Kreg[i][i] += lambda
	}
	KregInv, err := searchInvertPD(Kreg)
	if err != nil {
		return SearchNystromRerankReport{}, err
	}

	var effDim, levSum float64
	for i := 0; i < n; i++ {
		var hii float64
		for k := 0; k < n; k++ {
			hii += K[i][k] * KregInv[k][i]
		}
		effDim += hii
		levSum += hii
	}

	landmarks := make([]int, numLandmarks)
	for l := 0; l < numLandmarks; l++ {
		landmarks[l] = (l * n) / numLandmarks
	}
	W := make([][]float64, numLandmarks)
	for i := 0; i < numLandmarks; i++ {
		W[i] = make([]float64, numLandmarks)
		for j := 0; j < numLandmarks; j++ {
			W[i][j] = K[landmarks[i]][landmarks[j]]
		}
		W[i][i] += 1e-12
	}
	Winv, err := searchInvertPD(W)
	if err != nil {
		return SearchNystromRerankReport{}, err
	}

	var diffSq, normSq float64
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			var kt float64
			for a := 0; a < numLandmarks; a++ {
				var tmp float64
				for b := 0; b < numLandmarks; b++ {
					tmp += Winv[a][b] * K[landmarks[b]][j]
				}
				kt += K[i][landmarks[a]] * tmp
			}
			d := K[i][j] - kt
			diffSq += d * d
			normSq += K[i][j] * K[i][j]
		}
	}
	relFrob := math.Sqrt(diffSq / normSq)

	pred := make([]float64, n)
	topIdx := 0
	for i := 0; i < n; i++ {
		var yi float64
		for j := 0; j < n; j++ {
			var hij float64
			for k := 0; k < n; k++ {
				hij += K[i][k] * KregInv[k][j]
			}
			yi += hij * relevanceLabels[j]
		}
		pred[i] = yi
		if yi > pred[topIdx] {
			topIdx = i
		}
	}

	return SearchNystromRerankReport{
		NumDocuments:             n,
		NumLandmarks:             numLandmarks,
		EffectiveDimension:       effDim,
		RelativeFrobeniusError:   relFrob,
		PredictedRelevanceScores: pred,
		TopDocumentIndex:         topIdx,
		LeverageSumMatchesEffDim: math.Abs(levSum-effDim) <= 1e-12,
	}, nil
}
