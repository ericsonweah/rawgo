package ica

import (
	"fmt"
	"math"
	"strings"
)

// ICARequest configures a FastICA blind source separation run on MixedSignals (C channels x T samples).
type ICARequest struct {
	MixedSignals  [][]float64 `json:"mixed_signals"`           // C x T observed mixtures
	TrueSources   [][]float64 `json:"true_sources,omitempty"`  // Optional C x T ground-truth sources for correlation/Amari audit
	MixingMatrix  [][]float64 `json:"mixing_matrix,omitempty"` // Optional C x C ground-truth mixing matrix A for Amari index
	Contrast      string      `json:"contrast"`                // "logcosh" (default) or "cube"
	MaxIterations int         `json:"max_iterations"`
	Tolerance     float64     `json:"tolerance"`
}

// ICAResult reports the separated independent components, unmixing/whitening matrices,
// excess kurtosis, and blind source separation accuracy metrics.
type ICAResult struct {
	NumChannels                int         `json:"num_channels"`
	NumSamples                 int         `json:"num_samples"`
	Contrast                   string      `json:"contrast"`
	Iterations                 int         `json:"iterations"`
	Converged                  bool        `json:"converged"`
	MeanVector                 []float64   `json:"mean_vector"`
	WhiteningMatrix            [][]float64 `json:"whitening_matrix"`
	UnmixingMatrix             [][]float64 `json:"unmixing_matrix"`
	SeparatedSources           [][]float64 `json:"separated_sources"`
	ComponentKurtosis          []float64   `json:"component_kurtosis"`
	WhitenedCovarianceIdentity bool        `json:"whitened_covariance_identity"`
	UncorrelatedComponents     bool        `json:"uncorrelated_components"`
	MatchedAbsCorrelations     []float64   `json:"matched_abs_correlations,omitempty"`
	MeanMatchedCorrelation     float64     `json:"mean_matched_correlation"`
	AmariPerformanceIndex      float64     `json:"amari_performance_index"`
}

// jacobiEigenSymmetric computes eigenvalues and eigenvectors of a symmetric C x C matrix S.
func jacobiEigenSymmetric(S [][]float64) ([]float64, [][]float64) {
	n := len(S)
	A := make([][]float64, n)
	V := make([][]float64, n)
	for i := 0; i < n; i++ {
		A[i] = make([]float64, n)
		copy(A[i], S[i])
		V[i] = make([]float64, n)
		V[i][i] = 1.0
	}

	for sweep := 0; sweep < 80; sweep++ {
		maxOff := 0.0
		p, q := 0, 1
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if v := math.Abs(A[i][j]); v > maxOff {
					maxOff = v
					p, q = i, j
				}
			}
		}
		if maxOff < 1e-14 {
			break
		}
		diff := A[q][q] - A[p][p]
		var t float64
		if math.Abs(diff) < 1e-15 {
			t = 1.0
		} else {
			tau := diff / (2.0 * A[p][q])
			if tau >= 0 {
				t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
			} else {
				t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
			}
		}
		c := 1.0 / math.Sqrt(1.0+t*t)
		s := t * c

		app := A[p][p]
		aqq := A[q][q]
		apq := A[p][q]
		A[p][p] = c*c*app - 2.0*s*c*apq + s*s*aqq
		A[q][q] = s*s*app + 2.0*s*c*apq + c*c*aqq
		A[p][q] = 0
		A[q][p] = 0

		for k := 0; k < n; k++ {
			if k != p && k != q {
				akp := A[k][p]
				akq := A[k][q]
				A[k][p] = c*akp - s*akq
				A[p][k] = A[k][p]
				A[k][q] = s*akp + c*akq
				A[q][k] = A[k][q]
			}
			vkp := V[k][p]
			vkq := V[k][q]
			V[k][p] = c*vkp - s*vkq
			V[k][q] = s*vkp + c*vkq
		}
	}

	eig := make([]float64, n)
	for i := 0; i < n; i++ {
		eig[i] = A[i][i]
	}
	return eig, V
}

// RunFastICA performs blind source separation on MixedSignals using Hyvarinen's fixed-point FastICA
// algorithm with PCA whitening and deflation/symmetric orthogonalization.
func RunFastICA(req ICARequest) (ICAResult, error) {
	C := len(req.MixedSignals)
	if C < 2 || C > 16 {
		return ICAResult{}, fmt.Errorf("ica: num_channels must be in [2, 16]")
	}
	T := len(req.MixedSignals[0])
	if T < 16 || T > 20000 {
		return ICAResult{}, fmt.Errorf("ica: num_samples must be in [16, 20000]")
	}
	for c := 0; c < C; c++ {
		if len(req.MixedSignals[c]) != T {
			return ICAResult{}, fmt.Errorf("ica: channel %d sample length mismatch", c)
		}
	}

	contrast := strings.ToLower(strings.TrimSpace(req.Contrast))
	if contrast == "" {
		contrast = "logcosh"
	}
	if contrast != "logcosh" && contrast != "cube" {
		return ICAResult{}, fmt.Errorf("ica: unsupported contrast %q", req.Contrast)
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 200
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-7
	}

	// 1. Center mixed signals Xc = X - mean(X)
	mean := make([]float64, C)
	Xc := make([][]float64, C)
	for c := 0; c < C; c++ {
		Xc[c] = make([]float64, T)
		sum := 0.0
		for t := 0; t < T; t++ {
			sum += req.MixedSignals[c][t]
		}
		mean[c] = sum / float64(T)
		for t := 0; t < T; t++ {
			Xc[c][t] = req.MixedSignals[c][t] - mean[c]
		}
	}

	// 2. Compute sample covariance Cov(Xc) = (1/T) Xc Xc^T and PCA whitening matrix K = D^{-1/2} E^T
	cov := make([][]float64, C)
	for i := 0; i < C; i++ {
		cov[i] = make([]float64, C)
		for j := 0; j <= i; j++ {
			sum := 0.0
			for t := 0; t < T; t++ {
				sum += Xc[i][t] * Xc[j][t]
			}
			val := sum / float64(T)
			cov[i][j] = val
			cov[j][i] = val
		}
	}

	eigVals, eigVecs := jacobiEigenSymmetric(cov)
	K := make([][]float64, C)
	for i := 0; i < C; i++ {
		K[i] = make([]float64, C)
		ev := eigVals[i]
		if ev < 1e-12 {
			ev = 1e-12
		}
		invSqrt := 1.0 / math.Sqrt(ev)
		for j := 0; j < C; j++ {
			K[i][j] = invSqrt * eigVecs[j][i]
		}
	}

	// Whitened data Z = K * Xc (C x T)
	Z := make([][]float64, C)
	for i := 0; i < C; i++ {
		Z[i] = make([]float64, T)
		for t := 0; t < T; t++ {
			sum := 0.0
			for j := 0; j < C; j++ {
				sum += K[i][j] * Xc[j][t]
			}
			Z[i][t] = sum
		}
	}

	// Verify Cov(Z) == I_C
	whiteOK := true
	for i := 0; i < C; i++ {
		for j := 0; j < C; j++ {
			s := 0.0
			for t := 0; t < T; t++ {
				s += Z[i][t] * Z[j][t]
			}
			s /= float64(T)
			target := 0.0
			if i == j {
				target = 1.0
			}
			if math.Abs(s-target) > 1e-5 {
				whiteOK = false
			}
		}
	}

	// 3. FastICA fixed-point iteration with Gram-Schmidt deflation orthogonalization
	W := make([][]float64, C)
	totalIters := 0
	allConverged := true

	for p := 0; p < C; p++ {
		w := make([]float64, C)
		w[p] = 1.0
		// Gram-Schmidt against earlier rows
		for j := 0; j < p; j++ {
			dot := 0.0
			for k := 0; k < C; k++ {
				dot += w[k] * W[j][k]
			}
			for k := 0; k < C; k++ {
				w[k] -= dot * W[j][k]
			}
		}
		norm := 0.0
		for k := 0; k < C; k++ {
			norm += w[k] * w[k]
		}
		norm = math.Sqrt(math.Max(norm, 1e-30))
		for k := 0; k < C; k++ {
			w[k] /= norm
		}

		convP := false
		for it := 1; it <= maxIter; it++ {
			totalIters++
			// wNew = (1/T) sum_t Z_t g(w^T Z_t) - ((1/T) sum_t g'(w^T Z_t)) w
			wNew := make([]float64, C)
			meanGp := 0.0
			for t := 0; t < T; t++ {
				u := 0.0
				for k := 0; k < C; k++ {
					u += w[k] * Z[k][t]
				}
				var g, gp float64
				if contrast == "logcosh" {
					th := math.Tanh(u)
					g = th
					gp = 1.0 - th*th
				} else {
					g = u * u * u
					gp = 3.0 * u * u
				}
				meanGp += gp
				for k := 0; k < C; k++ {
					wNew[k] += Z[k][t] * g
				}
			}
			invT := 1.0 / float64(T)
			meanGp *= invT
			for k := 0; k < C; k++ {
				wNew[k] = wNew[k]*invT - meanGp*w[k]
			}

			// Deflation orthogonalization against W[0..p-1]
			for j := 0; j < p; j++ {
				dot := 0.0
				for k := 0; k < C; k++ {
					dot += wNew[k] * W[j][k]
				}
				for k := 0; k < C; k++ {
					wNew[k] -= dot * W[j][k]
				}
			}
			nrm := 0.0
			for k := 0; k < C; k++ {
				nrm += wNew[k] * wNew[k]
			}
			nrm = math.Sqrt(math.Max(nrm, 1e-30))
			dotAlign := 0.0
			for k := 0; k < C; k++ {
				wNew[k] /= nrm
				dotAlign += wNew[k] * w[k]
			}
			copy(w, wNew)
			if 1.0-math.Abs(dotAlign) <= tol {
				convP = true
				break
			}
		}
		if !convP {
			allConverged = false
		}
		W[p] = w
	}

	// Full unmixing matrix U = W * K (so S = U * Xc = W * Z)
	U := make([][]float64, C)
	S := make([][]float64, C)
	kurtosis := make([]float64, C)
	for i := 0; i < C; i++ {
		U[i] = make([]float64, C)
		for j := 0; j < C; j++ {
			sum := 0.0
			for k := 0; k < C; k++ {
				sum += W[i][k] * K[k][j]
			}
			U[i][j] = sum
		}
		S[i] = make([]float64, T)
		m2 := 0.0
		m4 := 0.0
		for t := 0; t < T; t++ {
			sum := 0.0
			for k := 0; k < C; k++ {
				sum += W[i][k] * Z[k][t]
			}
			S[i][t] = sum
			s2 := sum * sum
			m2 += s2
			m4 += s2 * s2
		}
		m2 /= float64(T)
		m4 /= float64(T)
		if m2 > 1e-12 {
			kurtosis[i] = (m4 / (m2 * m2)) - 3.0
		}
	}

	// Verify separated components are mutually uncorrelated
	uncorrOK := true
	for i := 0; i < C; i++ {
		for j := i + 1; j < C; j++ {
			c := 0.0
			for t := 0; t < T; t++ {
				c += S[i][t] * S[j][t]
			}
			c /= float64(T)
			if math.Abs(c) > 1e-4 {
				uncorrOK = false
			}
		}
	}

	// Optional ground-truth source matching correlation & Amari index
	var matchedCorr []float64
	meanCorr := 0.0
	if len(req.TrueSources) == C && len(req.TrueSources[0]) == T {
		matchedCorr = make([]float64, C)
		used := make([]bool, C)
		for i := 0; i < C; i++ {
			bestC := -1.0
			bestJ := 0
			for j := 0; j < C; j++ {
				if used[j] {
					continue
				}
				// Compute Pearson correlation |corr(S[i], TrueSources[j])|
				var mTrue, vTrue, covST float64
				for t := 0; t < T; t++ {
					mTrue += req.TrueSources[j][t]
				}
				mTrue /= float64(T)
				for t := 0; t < T; t++ {
					dt := req.TrueSources[j][t] - mTrue
					vTrue += dt * dt
					covST += S[i][t] * dt
				}
				corr := math.Abs(covST) / math.Sqrt(math.Max(float64(T)*vTrue, 1e-30))
				if corr > bestC {
					bestC = corr
					bestJ = j
				}
			}
			used[bestJ] = true
			matchedCorr[i] = bestC
			meanCorr += bestC
		}
		meanCorr /= float64(C)
	}

	amari := 0.0
	if len(req.MixingMatrix) == C && len(req.MixingMatrix[0]) == C {
		// P = U * A
		P := make([][]float64, C)
		for i := 0; i < C; i++ {
			P[i] = make([]float64, C)
			for j := 0; j < C; j++ {
				s := 0.0
				for k := 0; k < C; k++ {
					s += U[i][k] * req.MixingMatrix[k][j]
				}
				P[i][j] = math.Abs(s)
			}
		}
		sumRow := 0.0
		sumCol := 0.0
		for i := 0; i < C; i++ {
			maxR := 1e-30
			maxC := 1e-30
			sR := 0.0
			sC := 0.0
			for j := 0; j < C; j++ {
				if P[i][j] > maxR {
					maxR = P[i][j]
				}
				if P[j][i] > maxC {
					maxC = P[j][i]
				}
				sR += P[i][j]
				sC += P[j][i]
			}
			sumRow += (sR / maxR) - 1.0
			sumCol += (sC / maxC) - 1.0
		}
		amari = (sumRow + sumCol) / float64(2*C*(C-1))
	}

	return ICAResult{
		NumChannels:                C,
		NumSamples:                 T,
		Contrast:                   contrast,
		Iterations:                 totalIters,
		Converged:                  allConverged,
		MeanVector:                 mean,
		WhiteningMatrix:            K,
		UnmixingMatrix:             U,
		SeparatedSources:           S,
		ComponentKurtosis:          kurtosis,
		WhitenedCovarianceIdentity: whiteOK,
		UncorrelatedComponents:     uncorrOK,
		MatchedAbsCorrelations:     matchedCorr,
		MeanMatchedCorrelation:     meanCorr,
		AmariPerformanceIndex:      amari,
	}, nil
}
