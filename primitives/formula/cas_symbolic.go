// Origin: github.com/ericsonweah/rawgo/primitives/cas (Symbolic Polynomial Differentiation & Sensitivity Analysis)
package formula

import "math"

// PolynomialTerm represents a univariate term Coeff * x^Power.
type PolynomialTerm struct {
	Coeff float64 `json:"coeff"`
	Power int     `json:"power"`
}

// SymbolicSensitivityReport reports exact symbolic 1st and 2nd derivatives and Newton-Raphson root.
type SymbolicSensitivityReport struct {
	ValueAtX         float64          `json:"value_at_x"`
	FirstDerivative  float64          `json:"first_derivative"`
	SecondDerivative float64          `json:"second_derivative"`
	DerivativeTerms  []PolynomialTerm `json:"derivative_terms"`
	NearestRoot      float64          `json:"nearest_root"`
}

// DifferentiatePolynomial computes the symbolic derivative of a univariate polynomial.
func DifferentiatePolynomial(terms []PolynomialTerm) []PolynomialTerm {
	var out []PolynomialTerm
	for _, t := range terms {
		if t.Power > 0 && math.Abs(t.Coeff) > 1e-12 {
			out = append(out, PolynomialTerm{
				Coeff: t.Coeff * float64(t.Power),
				Power: t.Power - 1,
			})
		}
	}
	return out
}

// EvalPolynomial evaluates a univariate polynomial at x.
func EvalPolynomial(terms []PolynomialTerm, x float64) float64 {
	var sum float64
	for _, t := range terms {
		sum += t.Coeff * math.Pow(x, float64(t.Power))
	}
	return sum
}

// AnalyzeSymbolicSensitivity evaluates p(x), symbolic p'(x), p''(x), and refines a root via Newton-Raphson.
func AnalyzeSymbolicSensitivity(terms []PolynomialTerm, x float64) SymbolicSensitivityReport {
	d1 := DifferentiatePolynomial(terms)
	d2 := DifferentiatePolynomial(d1)

	root := x
	for iter := 0; iter < 30; iter++ {
		fx := EvalPolynomial(terms, root)
		if math.Abs(fx) < 1e-12 {
			break
		}
		dfx := EvalPolynomial(d1, root)
		if math.Abs(dfx) < 1e-12 {
			break
		}
		root -= fx / dfx
	}

	return SymbolicSensitivityReport{
		ValueAtX:         EvalPolynomial(terms, x),
		FirstDerivative:  EvalPolynomial(d1, x),
		SecondDerivative: EvalPolynomial(d2, x),
		DerivativeTerms:  d1,
		NearestRoot:      root,
	}
}
