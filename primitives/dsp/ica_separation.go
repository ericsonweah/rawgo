package dsp

import (
	"fmt"
	"math"
)

// DSPBlindSeparationICAReport summarizes 2-channel FastICA blind source separation in DSP.
type DSPBlindSeparationICAReport struct {
	NumSamples                 int         `json:"num_samples"`
	Iterations                 int         `json:"iterations"`
	WhiteningMatrix            [][]float64 `json:"whitening_matrix"`
	UnmixingMatrix             [][]float64 `json:"unmixing_matrix"`
	ComponentKurtosis          []float64   `json:"component_kurtosis"`
	WhitenedCovarianceIdentity bool        `json:"whitened_covariance_identity"`
	UncorrelatedComponents     bool        `json:"uncorrelated_components"`
}

// SeparateDualChannelFastICA performs 2-channel PCA whitening and fixed-point FastICA blind
// source separation on two observed sensor mixtures `ch0` and `ch1`.
// Self-contained inside primitives/dsp (zero sibling imports).
func SeparateDualChannelFastICA(ch0, ch1 []float64) (DSPBlindSeparationICAReport, error) {
	T := len(ch0)
	if T < 16 || len(ch1) != T {
		return DSPBlindSeparationICAReport{}, fmt.Errorf("dsp: invalid dual-channel lengths")
	}

	var m0, m1 float64
	for t := 0; t < T; t++ {
		m0 += ch0[t]
		m1 += ch1[t]
	}
	m0 /= float64(T)
	m1 /= float64(T)

	x0 := make([]float64, T)
	x1 := make([]float64, T)
	var c00, c01, c11 float64
	for t := 0; t < T; t++ {
		x0[t] = ch0[t] - m0
		x1[t] = ch1[t] - m1
		c00 += x0[t] * x0[t]
		c01 += x0[t] * x1[t]
		c11 += x1[t] * x1[t]
	}
	invT := 1.0 / float64(T)
	c00 *= invT
	c01 *= invT
	c11 *= invT

	// Analytic 2x2 symmetric eigendecomposition of [[c00, c01], [c01, c11]]
	tr := c00 + c11
	det := c00*c11 - c01*c01
	disc := math.Sqrt(math.Max(tr*tr-4.0*det, 0))
	l1 := math.Max(0.5*(tr+disc), 1e-12)
	l2 := math.Max(0.5*(tr-disc), 1e-12)

	var e00, e10, e01, e11 float64
	if math.Abs(c01) > 1e-14 {
		nrm1 := math.Hypot(l1-c11, c01)
		e00 = (l1 - c11) / nrm1
		e10 = c01 / nrm1
		e01 = -e10
		e11 = e00
	} else {
		e00, e10 = 1, 0
		e01, e11 = 0, 1
	}

	k00 := e00 / math.Sqrt(l1)
	k01 := e10 / math.Sqrt(l1)
	k10 := e01 / math.Sqrt(l2)
	k11 := e11 / math.Sqrt(l2)

	z0 := make([]float64, T)
	z1 := make([]float64, T)
	var vz0, vz1, cz01 float64
	for t := 0; t < T; t++ {
		z0[t] = k00*x0[t] + k01*x1[t]
		z1[t] = k10*x0[t] + k11*x1[t]
		vz0 += z0[t] * z0[t]
		vz1 += z1[t] * z1[t]
		cz01 += z0[t] * z1[t]
	}
	whiteOK := math.Abs(vz0*invT-1.0) < 1e-5 && math.Abs(vz1*invT-1.0) < 1e-5 && math.Abs(cz01*invT) < 1e-5

	// FastICA cubic fixed-point iteration for first component w = (w0, w1), second orthogonal (-w1, w0)
	w0, w1 := 1.0, 0.0
	iters := 0
	for it := 1; it <= 150; it++ {
		iters = it
		var nw0, nw1 float64
		for t := 0; t < T; t++ {
			u := w0*z0[t] + w1*z1[t]
			u3 := u * u * u
			nw0 += z0[t] * u3
			nw1 += z1[t] * u3
		}
		nw0 = nw0*invT - 3.0*w0
		nw1 = nw1*invT - 3.0*w1
		nrm := math.Max(math.Hypot(nw0, nw1), 1e-30)
		nw0 /= nrm
		nw1 /= nrm
		align := math.Abs(nw0*w0 + nw1*w1)
		w0, w1 = nw0, nw1
		if 1.0-align < 1e-8 {
			break
		}
	}

	// Second component orthogonal in whitened space: (-w1, w0)
	v0, v1 := -w1, w0
	var kurt0, kurt1, corrS float64
	for t := 0; t < T; t++ {
		s0 := w0*z0[t] + w1*z1[t]
		s1 := v0*z0[t] + v1*z1[t]
		kurt0 += s0 * s0 * s0 * s0
		kurt1 += s1 * s1 * s1 * s1
		corrS += s0 * s1
	}
	kurt0 = kurt0*invT - 3.0
	kurt1 = kurt1*invT - 3.0

	return DSPBlindSeparationICAReport{
		NumSamples:      T,
		Iterations:      iters,
		WhiteningMatrix: [][]float64{{k00, k01}, {k10, k11}},
		UnmixingMatrix: [][]float64{
			{w0*k00 + w1*k10, w0*k01 + w1*k11},
			{v0*k00 + v1*k10, v0*k01 + v1*k11},
		},
		ComponentKurtosis:          []float64{kurt0, kurt1},
		WhitenedCovarianceIdentity: whiteOK,
		UncorrelatedComponents:     math.Abs(corrS*invT) < 1e-5,
	}, nil
}
