package sim

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
)

// SolverVersion is the canonical reproducible solver version recorded in ModelRunManifest.
const SolverVersion = "0.2.0"

var (
	// ErrDimensionMismatch indicates incompatible 7-base SI physical dimensions.
	ErrDimensionMismatch = errors.New("sim: incompatible physical dimensions")
	// ErrUnknownUnit indicates an unrecognized or syntactically malformed unit string.
	ErrUnknownUnit = errors.New("sim: unknown or malformed unit expression")
	// ErrNonAffineCompoundUnit indicates an affine offset unit (degC) was combined in a compound expression.
	ErrNonAffineCompoundUnit = errors.New("sim: affine offset unit (degC) cannot be combined in compound expressions")
	// ErrNonFiniteValue indicates a NaN or +-Inf parameter, field, or residual value.
	ErrNonFiniteValue = errors.New("sim: non-finite (NaN or Inf) numerical value")
	// ErrInvalidBoundaryCondition indicates invalid or corner-inconsistent initial/boundary conditions.
	ErrInvalidBoundaryCondition = errors.New("sim: invalid or corner-inconsistent initial/boundary condition")
	// ErrUnstableDiscretization indicates CFL or Fourier diffusion stability limits are violated.
	ErrUnstableDiscretization = errors.New("sim: unstable explicit PDE discretization")
	// ErrReproducibilityMismatch indicates two ModelRunManifests differ in provenance or numerical digest.
	ErrReproducibilityMismatch = errors.New("sim: model run manifest reproducibility mismatch")
	// ErrInvalidSweepConfig indicates invalid parameter sweep bounds, sample count, or callback.
	ErrInvalidSweepConfig = errors.New("sim: invalid parameter sweep configuration")
	// ErrInvalidCalibrationConfig indicates invalid Levenberg-Marquardt calibration inputs or bounds.
	ErrInvalidCalibrationConfig = errors.New("sim: invalid parameter calibration configuration")
)

// ProgressCallback receives (completed, total) step or scenario counts during long-running simulations.
type ProgressCallback func(completed, total int)

// ============================================================================
// 1. 7-Base SI Dimensional & Unit System
// ============================================================================

// Dimension represents exponents of the 7 SI base quantities:
// Length (L, m), Mass (M, kg), Time (T, s), Electric Current (I, A),
// Thermodynamic Temperature (Theta, K), Amount of Substance (N, mol), Luminous Intensity (J, cd).
type Dimension struct {
	L     int8 `json:"l"`
	M     int8 `json:"m"`
	T     int8 `json:"t"`
	I     int8 `json:"i"`
	Theta int8 `json:"theta"`
	N     int8 `json:"n"`
	J     int8 `json:"j"`
}

// Mul returns the product dimension (summing base exponents).
func (d Dimension) Mul(o Dimension) Dimension {
	return Dimension{
		L: d.L + o.L, M: d.M + o.M, T: d.T + o.T, I: d.I + o.I,
		Theta: d.Theta + o.Theta, N: d.N + o.N, J: d.J + o.J,
	}
}

// Div returns the quotient dimension (subtracting base exponents).
func (d Dimension) Div(o Dimension) Dimension {
	return Dimension{
		L: d.L - o.L, M: d.M - o.M, T: d.T - o.T, I: d.I - o.I,
		Theta: d.Theta - o.Theta, N: d.N - o.N, J: d.J - o.J,
	}
}

// Pow raises the dimension to integer power exp.
func (d Dimension) Pow(exp int8) Dimension {
	return Dimension{
		L: d.L * exp, M: d.M * exp, T: d.T * exp, I: d.I * exp,
		Theta: d.Theta * exp, N: d.N * exp, J: d.J * exp,
	}
}

// IsDimensionless reports whether all 7 SI exponents are zero.
func (d Dimension) IsDimensionless() bool {
	return d == (Dimension{})
}

// String formats non-zero SI base exponents (e.g. "kg*m*s^-2").
func (d Dimension) String() string {
	if d.IsDimensionless() {
		return "1"
	}
	parts := make([]string, 0, 7)
	add := func(sym string, e int8) {
		if e == 1 {
			parts = append(parts, sym)
		} else if e != 0 {
			parts = append(parts, fmt.Sprintf("%s^%d", sym, e))
		}
	}
	add("m", d.L)
	add("kg", d.M)
	add("s", d.T)
	add("A", d.I)
	add("K", d.Theta)
	add("mol", d.N)
	add("cd", d.J)
	return strings.Join(parts, "*")
}

// UnitSpec describes a parsed SI/engineering unit with conversion to coherent SI:
// si_value = value * ScaleToSI + OffsetToSI.
type UnitSpec struct {
	Symbol     string    `json:"symbol"`
	Dim        Dimension `json:"dim"`
	ScaleToSI  float64   `json:"scale_to_si"`
	OffsetToSI float64   `json:"offset_to_si"`
	IsAffine   bool      `json:"is_affine"`
}

var builtinAtomicUnits = map[string]UnitSpec{
	"1":    {Symbol: "1", Dim: Dimension{}, ScaleToSI: 1.0},
	"rad":  {Symbol: "rad", Dim: Dimension{}, ScaleToSI: 1.0},
	"m":    {Symbol: "m", Dim: Dimension{L: 1}, ScaleToSI: 1.0},
	"km":   {Symbol: "km", Dim: Dimension{L: 1}, ScaleToSI: 1e3},
	"cm":   {Symbol: "cm", Dim: Dimension{L: 1}, ScaleToSI: 1e-2},
	"mm":   {Symbol: "mm", Dim: Dimension{L: 1}, ScaleToSI: 1e-3},
	"s":    {Symbol: "s", Dim: Dimension{T: 1}, ScaleToSI: 1.0},
	"ms":   {Symbol: "ms", Dim: Dimension{T: 1}, ScaleToSI: 1e-3},
	"min":  {Symbol: "min", Dim: Dimension{T: 1}, ScaleToSI: 60.0},
	"h":    {Symbol: "h", Dim: Dimension{T: 1}, ScaleToSI: 3600.0},
	"kg":   {Symbol: "kg", Dim: Dimension{M: 1}, ScaleToSI: 1.0},
	"g":    {Symbol: "g", Dim: Dimension{M: 1}, ScaleToSI: 1e-3},
	"A":    {Symbol: "A", Dim: Dimension{I: 1}, ScaleToSI: 1.0},
	"K":    {Symbol: "K", Dim: Dimension{Theta: 1}, ScaleToSI: 1.0},
	"degC": {Symbol: "degC", Dim: Dimension{Theta: 1}, ScaleToSI: 1.0, OffsetToSI: 273.15, IsAffine: true},
	"mol":  {Symbol: "mol", Dim: Dimension{N: 1}, ScaleToSI: 1.0},
	"cd":   {Symbol: "cd", Dim: Dimension{J: 1}, ScaleToSI: 1.0},
	"Hz":   {Symbol: "Hz", Dim: Dimension{T: -1}, ScaleToSI: 1.0},
	"N":    {Symbol: "N", Dim: Dimension{M: 1, L: 1, T: -2}, ScaleToSI: 1.0},
	"Pa":   {Symbol: "Pa", Dim: Dimension{M: 1, L: -1, T: -2}, ScaleToSI: 1.0},
	"kPa":  {Symbol: "kPa", Dim: Dimension{M: 1, L: -1, T: -2}, ScaleToSI: 1e3},
	"MPa":  {Symbol: "MPa", Dim: Dimension{M: 1, L: -1, T: -2}, ScaleToSI: 1e6},
	"J":    {Symbol: "J", Dim: Dimension{M: 1, L: 2, T: -2}, ScaleToSI: 1.0},
	"kJ":   {Symbol: "kJ", Dim: Dimension{M: 1, L: 2, T: -2}, ScaleToSI: 1e3},
	"W":    {Symbol: "W", Dim: Dimension{M: 1, L: 2, T: -3}, ScaleToSI: 1.0},
	"kW":   {Symbol: "kW", Dim: Dimension{M: 1, L: 2, T: -3}, ScaleToSI: 1e3},
	"C":    {Symbol: "C", Dim: Dimension{I: 1, T: 1}, ScaleToSI: 1.0},
	"V":    {Symbol: "V", Dim: Dimension{M: 1, L: 2, T: -3, I: -1}, ScaleToSI: 1.0},
	"Ohm":  {Symbol: "Ohm", Dim: Dimension{M: 1, L: 2, T: -3, I: -2}, ScaleToSI: 1.0},
}

type unitParser struct {
	src string
	pos int
}

func (p *unitParser) skipSpaces() {
	for p.pos < len(p.src) && unicode.IsSpace(rune(p.src[p.pos])) {
		p.pos++
	}
}

func (p *unitParser) parseExpr() (UnitSpec, error) {
	left, err := p.parsePower()
	if err != nil {
		return UnitSpec{}, err
	}
	p.skipSpaces()
	for p.pos < len(p.src) && (p.src[p.pos] == '*' || p.src[p.pos] == '/') {
		op := p.src[p.pos]
		p.pos++
		right, err := p.parsePower()
		if err != nil {
			return UnitSpec{}, err
		}
		if left.IsAffine || right.IsAffine {
			return UnitSpec{}, ErrNonAffineCompoundUnit
		}
		if op == '*' {
			left = UnitSpec{
				Dim:       left.Dim.Mul(right.Dim),
				ScaleToSI: left.ScaleToSI * right.ScaleToSI,
			}
		} else {
			left = UnitSpec{
				Dim:       left.Dim.Div(right.Dim),
				ScaleToSI: left.ScaleToSI / right.ScaleToSI,
			}
		}
		p.skipSpaces()
	}
	return left, nil
}

func (p *unitParser) parsePower() (UnitSpec, error) {
	base, err := p.parsePrimary()
	if err != nil {
		return UnitSpec{}, err
	}
	p.skipSpaces()
	if p.pos < len(p.src) && p.src[p.pos] == '^' {
		p.pos++
		p.skipSpaces()
		start := p.pos
		if p.pos < len(p.src) && (p.src[p.pos] == '+' || p.src[p.pos] == '-') {
			p.pos++
		}
		digitsStart := p.pos
		for p.pos < len(p.src) && unicode.IsDigit(rune(p.src[p.pos])) {
			p.pos++
		}
		if p.pos == digitsStart {
			return UnitSpec{}, ErrUnknownUnit
		}
		expInt, err := strconv.Atoi(p.src[start:p.pos])
		if err != nil || expInt < -16 || expInt > 16 {
			return UnitSpec{}, ErrUnknownUnit
		}
		if base.IsAffine && expInt != 1 {
			return UnitSpec{}, ErrNonAffineCompoundUnit
		}
		if expInt == 1 {
			return base, nil
		}
		return UnitSpec{
			Dim:       base.Dim.Pow(int8(expInt)),
			ScaleToSI: math.Pow(base.ScaleToSI, float64(expInt)),
		}, nil
	}
	return base, nil
}

func (p *unitParser) parsePrimary() (UnitSpec, error) {
	p.skipSpaces()
	if p.pos >= len(p.src) {
		return UnitSpec{}, ErrUnknownUnit
	}
	if p.src[p.pos] == '(' {
		p.pos++
		inner, err := p.parseExpr()
		if err != nil {
			return UnitSpec{}, err
		}
		p.skipSpaces()
		if p.pos >= len(p.src) || p.src[p.pos] != ')' {
			return UnitSpec{}, ErrUnknownUnit
		}
		p.pos++
		return inner, nil
	}
	if p.src[p.pos] == '1' && (p.pos+1 == len(p.src) || !unicode.IsDigit(rune(p.src[p.pos+1]))) {
		p.pos++
		return builtinAtomicUnits["1"], nil
	}
	start := p.pos
	for p.pos < len(p.src) && unicode.IsLetter(rune(p.src[p.pos])) {
		p.pos++
	}
	if p.pos == start {
		return UnitSpec{}, ErrUnknownUnit
	}
	sym := p.src[start:p.pos]
	u, ok := builtinAtomicUnits[sym]
	if !ok {
		return UnitSpec{}, fmt.Errorf("%w: %q", ErrUnknownUnit, sym)
	}
	return u, nil
}

// ParseUnit parses an atomic or compound SI/engineering unit expression (e.g. "m/s^2", "kPa", "J/(kg*K)", "degC").
func ParseUnit(expr string) (UnitSpec, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return builtinAtomicUnits["1"], nil
	}
	if u, ok := builtinAtomicUnits[trimmed]; ok {
		return u, nil
	}
	parser := &unitParser{src: trimmed}
	res, err := parser.parseExpr()
	if err != nil {
		return UnitSpec{}, err
	}
	parser.skipSpaces()
	if parser.pos < len(parser.src) {
		return UnitSpec{}, fmt.Errorf("%w: trailing %q", ErrUnknownUnit, parser.src[parser.pos:])
	}
	res.Symbol = trimmed
	return res, nil
}

// ConvertQuantity converts value from fromUnit to toUnit (supporting degC <-> K affine offsets),
// returning ErrDimensionMismatch if their 7-base SI dimensions differ.
func ConvertQuantity(value float64, fromUnit, toUnit string) (float64, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, ErrNonFiniteValue
	}
	uFrom, err := ParseUnit(fromUnit)
	if err != nil {
		return 0, err
	}
	uTo, err := ParseUnit(toUnit)
	if err != nil {
		return 0, err
	}
	if uFrom.Dim != uTo.Dim {
		return 0, fmt.Errorf("%w: cannot convert %q (%s) to %q (%s)",
			ErrDimensionMismatch, fromUnit, uFrom.Dim.String(), toUnit, uTo.Dim.String())
	}
	siVal := value*uFrom.ScaleToSI + uFrom.OffsetToSI
	return (siVal - uTo.OffsetToSI) / uTo.ScaleToSI, nil
}

// ParameterQuantity pairs a scalar parameter value with its physical unit expression.
type ParameterQuantity struct {
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

// ValidateParameterUnits validates that all expected parameters exist, have finite values,
// and match their required 7-base SI Dimension.
func ValidateParameterUnits(params map[string]ParameterQuantity, expected map[string]Dimension) error {
	for name, expDim := range expected {
		pq, ok := params[name]
		if !ok {
			return fmt.Errorf("%w: missing required parameter %q", ErrDimensionMismatch, name)
		}
		if math.IsNaN(pq.Value) || math.IsInf(pq.Value, 0) {
			return fmt.Errorf("%w: parameter %q", ErrNonFiniteValue, name)
		}
		u, err := ParseUnit(pq.Unit)
		if err != nil {
			return fmt.Errorf("parameter %q: %w", name, err)
		}
		if u.Dim != expDim {
			return fmt.Errorf("%w: parameter %q has unit %q (%s), expected (%s)",
				ErrDimensionMismatch, name, pq.Unit, u.Dim.String(), expDim.String())
		}
	}
	return nil
}

// ============================================================================
// 2. 1D Advection-Diffusion IC/BC Corner & CFL/Fourier Stability Diagnostics
// ============================================================================

// BoundaryType identifies a PDE spatial boundary condition.
type BoundaryType string

const (
	BoundaryDirichlet BoundaryType = "Dirichlet" // u(x_b, t) = Value
	BoundaryNeumann   BoundaryType = "Neumann"   // du/dx(x_b, t) = Value
	BoundaryRobin     BoundaryType = "Robin"     // Alpha*u(x_b, t) + Beta*du/dx(x_b, t) = Value
	BoundaryPeriodic  BoundaryType = "Periodic"  // u(0, t) == u(L, t)
)

// BoundarySpec specifies a Dirichlet, Neumann, Robin, or Periodic boundary condition.
type BoundarySpec struct {
	Type  BoundaryType `json:"type"`
	Value float64      `json:"value"`
	Alpha float64      `json:"alpha,omitempty"`
	Beta  float64      `json:"beta,omitempty"`
}

// AdvectionDiffusion1DConfig configures u_t + c*u_x = nu*u_{xx} on [0, DomainLength].
type AdvectionDiffusion1DConfig struct {
	DomainLength     float64      `json:"domain_length"`
	NumPoints        int          `json:"num_points"`
	Velocity         float64      `json:"velocity"`
	Diffusivity      float64      `json:"diffusivity"`
	DT               float64      `json:"dt"`
	Steps            int          `json:"steps"`
	InitialCondition []float64    `json:"initial_condition"`
	LeftBoundary     BoundarySpec `json:"left_boundary"`
	RightBoundary    BoundarySpec `json:"right_boundary"`
	CornerTolerance  float64      `json:"corner_tolerance,omitempty"`
}

// AdvectionDiffusionDiagnostics reports spatial resolution, CFL/Fourier numbers, and IC/BC corner consistency.
type AdvectionDiffusionDiagnostics struct {
	DX                float64 `json:"dx"`
	CFLNumber         float64 `json:"cfl_number"`
	FourierNumber     float64 `json:"fourier_number"`
	CombinedStability float64 `json:"combined_stability"`
	CornerConsistent  bool    `json:"corner_consistent"`
	ExplicitStable    bool    `json:"explicit_stable"`
}

// AdvectionDiffusionResult reports the evolved 1D field, conservation diagnostics, and reproducibility manifest.
type AdvectionDiffusionResult struct {
	Diagnostics         AdvectionDiffusionDiagnostics `json:"diagnostics"`
	StepsCompleted      int                           `json:"steps_completed"`
	FinalTime           float64                       `json:"final_time"`
	FinalField          []float64                     `json:"final_field"`
	InitialMass         float64                       `json:"initial_mass"`
	FinalMass           float64                       `json:"final_mass"`
	MassDrift           float64                       `json:"mass_drift"`
	AbsMassDefect       float64                       `json:"abs_mass_defect"`
	InitialEnergyL2     float64                       `json:"initial_energy_l2"`
	FinalEnergyL2       float64                       `json:"final_energy_l2"`
	EnergyNonIncreasing bool                          `json:"energy_non_increasing"`
	Manifest            ModelRunManifest              `json:"manifest"`
}

func checkFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// ValidateAdvectionDiffusion1D checks IC/BC corner compatibility, CFL number |c|*dt/dx,
// and Fourier diffusion number nu*dt/dx^2 before running explicit time integration.
func ValidateAdvectionDiffusion1D(cfg AdvectionDiffusion1DConfig) (AdvectionDiffusionDiagnostics, error) {
	if !checkFiniteFloat(cfg.DomainLength) || cfg.DomainLength <= 0 ||
		cfg.NumPoints < 3 || !checkFiniteFloat(cfg.Velocity) ||
		!checkFiniteFloat(cfg.Diffusivity) || cfg.Diffusivity < 0 ||
		!checkFiniteFloat(cfg.DT) || cfg.DT <= 0 || cfg.Steps < 1 ||
		len(cfg.InitialCondition) != cfg.NumPoints {
		return AdvectionDiffusionDiagnostics{}, ErrInvalidBoundaryCondition
	}
	for _, v := range cfg.InitialCondition {
		if !checkFiniteFloat(v) {
			return AdvectionDiffusionDiagnostics{}, ErrNonFiniteValue
		}
	}

	isPeriodicL := cfg.LeftBoundary.Type == BoundaryPeriodic
	isPeriodicR := cfg.RightBoundary.Type == BoundaryPeriodic
	if isPeriodicL != isPeriodicR {
		return AdvectionDiffusionDiagnostics{}, fmt.Errorf("%w: Periodic boundary must be set on both LeftBoundary and RightBoundary", ErrInvalidBoundaryCondition)
	}

	n := cfg.NumPoints
	var dx float64
	if isPeriodicL {
		// Periodic grid on [0, L) with N intervals where node N-1 wraps or node 0 == node N-1 on [0, L]:
		// Here InitialCondition[0..N-1] spans [0, L] including periodic endpoints u[0] == u[N-1] with N-1 intervals!
		dx = cfg.DomainLength / float64(n-1)
	} else {
		dx = cfg.DomainLength / float64(n-1)
	}

	tol := cfg.CornerTolerance
	if tol <= 0 {
		tol = 1e-5
	}
	slopeTol := math.Max(tol, 2.0*dx*(1.0+math.Max(math.Abs(cfg.LeftBoundary.Value), math.Abs(cfg.RightBoundary.Value))))

	u0 := cfg.InitialCondition
	if isPeriodicL {
		if math.Abs(u0[0]-u0[n-1]) > tol {
			return AdvectionDiffusionDiagnostics{DX: dx}, fmt.Errorf("%w: periodic corner mismatch u0[0]=%.6g != u0[N-1]=%.6g",
				ErrInvalidBoundaryCondition, u0[0], u0[n-1])
		}
	} else {
		duLeft := (-3.0*u0[0] + 4.0*u0[1] - u0[2]) / (2.0 * dx)
		if err := validateSingleBoundaryCorner(cfg.LeftBoundary, u0[0], duLeft, tol, slopeTol, "left"); err != nil {
			return AdvectionDiffusionDiagnostics{DX: dx}, err
		}
		duRight := (3.0*u0[n-1] - 4.0*u0[n-2] + u0[n-3]) / (2.0 * dx)
		if err := validateSingleBoundaryCorner(cfg.RightBoundary, u0[n-1], duRight, tol, slopeTol, "right"); err != nil {
			return AdvectionDiffusionDiagnostics{DX: dx}, err
		}
	}

	cfl := math.Abs(cfg.Velocity) * cfg.DT / dx
	fo := cfg.Diffusivity * cfg.DT / (dx * dx)
	comb := cfl + 2.0*fo
	stable := comb <= 1.0+1e-12

	diag := AdvectionDiffusionDiagnostics{
		DX:                dx,
		CFLNumber:         cfl,
		FourierNumber:     fo,
		CombinedStability: comb,
		CornerConsistent:  true,
		ExplicitStable:    stable,
	}
	if !stable {
		return diag, fmt.Errorf("%w: CFL(%.4f) + 2*Fourier(%.4f) = %.4f > 1.0",
			ErrUnstableDiscretization, cfl, fo, comb)
	}
	return diag, nil
}

func validateSingleBoundaryCorner(b BoundarySpec, uEdge, duEdge, valTol, slopeTol float64, side string) error {
	if !checkFiniteFloat(b.Value) || !checkFiniteFloat(b.Alpha) || !checkFiniteFloat(b.Beta) {
		return ErrNonFiniteValue
	}
	switch b.Type {
	case BoundaryDirichlet:
		if math.Abs(uEdge-b.Value) > valTol {
			return fmt.Errorf("%w: %s Dirichlet corner mismatch u0=%.6g != bc=%.6g", ErrInvalidBoundaryCondition, side, uEdge, b.Value)
		}
	case BoundaryNeumann:
		if math.Abs(duEdge-b.Value) > slopeTol {
			return fmt.Errorf("%w: %s Neumann slope mismatch du/dx=%.6g != bc=%.6g", ErrInvalidBoundaryCondition, side, duEdge, b.Value)
		}
	case BoundaryRobin:
		if b.Alpha == 0 && b.Beta == 0 {
			return fmt.Errorf("%w: %s Robin boundary has Alpha=0 and Beta=0", ErrInvalidBoundaryCondition, side)
		}
		lhs := b.Alpha*uEdge + b.Beta*duEdge
		robinTol := math.Abs(b.Alpha)*valTol + math.Abs(b.Beta)*slopeTol + valTol
		if math.Abs(lhs-b.Value) > robinTol {
			return fmt.Errorf("%w: %s Robin corner mismatch %.6g != %.6g", ErrInvalidBoundaryCondition, side, lhs, b.Value)
		}
	default:
		return fmt.Errorf("%w: unsupported %s boundary type %q", ErrInvalidBoundaryCondition, side, b.Type)
	}
	return nil
}

func compositeTrapezoidMassAndEnergy(u []float64, dx float64) (mass, energy float64) {
	n := len(u)
	for i, v := range u {
		w := dx
		if i == 0 || i == n-1 {
			w = 0.5 * dx
		}
		mass += w * v
		energy += w * 0.5 * v * v
	}
	return mass, energy
}

// SimulateAdvectionDiffusion1D evolves u_t + c*u_x = nu*u_{xx} using explicit conservative upwind advection
// and second-order central diffusion with cooperative context cancellation and mass/energy diagnostics.
func SimulateAdvectionDiffusion1D(ctx context.Context, cfg AdvectionDiffusion1DConfig, progressFn ProgressCallback) (*AdvectionDiffusionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	diag, err := ValidateAdvectionDiffusion1D(cfg)
	if err != nil {
		return nil, err
	}

	n := cfg.NumPoints
	dx := diag.DX
	dt := cfg.DT
	c := cfg.Velocity
	nu := cfg.Diffusivity
	fo := diag.FourierNumber
	periodic := cfg.LeftBoundary.Type == BoundaryPeriodic

	u := append([]float64(nil), cfg.InitialCondition...)
	uNext := make([]float64, n)
	initMass, initEnergy := compositeTrapezoidMassAndEnergy(u, dx)

	stepsDone := 0
	for step := 1; step <= cfg.Steps; step++ {
		select {
		case <-ctx.Done():
			finMass, finEnergy := compositeTrapezoidMassAndEnergy(u, dx)
			manifest, _ := BuildModelRunManifest(cfg, nil, 0, "AdvectionDiffusion1D-UpwindFTCS", "cancelled", dx+dt, u)
			return &AdvectionDiffusionResult{
				Diagnostics:         diag,
				StepsCompleted:      stepsDone,
				FinalTime:           float64(stepsDone) * dt,
				FinalField:          u,
				InitialMass:         initMass,
				FinalMass:           finMass,
				MassDrift:           finMass - initMass,
				AbsMassDefect:       math.Abs(finMass - initMass),
				InitialEnergyL2:     initEnergy,
				FinalEnergyL2:       finEnergy,
				EnergyNonIncreasing: finEnergy <= initEnergy+1e-12,
				Manifest:            manifest,
			}, ctx.Err()
		default:
		}

		if periodic {
			// Nodes 0..n-2 are unique periodic degrees of freedom; node n-1 mirrors node 0.
			m := n - 1
			for i := 0; i < m; i++ {
				im1 := (i - 1 + m) % m
				ip1 := (i + 1) % m
				var adv float64
				if c >= 0 {
					adv = (c * dt / dx) * (u[i] - u[im1])
				} else {
					adv = (c * dt / dx) * (u[ip1] - u[i])
				}
				diff := fo * (u[ip1] - 2.0*u[i] + u[im1])
				uNext[i] = u[i] - adv + diff
			}
			uNext[n-1] = uNext[0]
		} else {
			for i := 1; i < n-1; i++ {
				var adv float64
				if c >= 0 {
					adv = (c * dt / dx) * (u[i] - u[i-1])
				} else {
					adv = (c * dt / dx) * (u[i+1] - u[i])
				}
				diff := fo * (u[i+1] - 2.0*u[i] + u[i-1])
				uNext[i] = u[i] - adv + diff
			}
			// Enforce left boundary at i = 0 using updated interior uNext[1]
			switch cfg.LeftBoundary.Type {
			case BoundaryDirichlet:
				uNext[0] = cfg.LeftBoundary.Value
			case BoundaryNeumann:
				// Zero-flux / prescribed-flux ghost-node update when Velocity == 0 preserves discrete trapezoid mass!
				if c == 0 && nu > 0 {
					// Ghost u_{-1} = u[1] - 2*dx*g => u_0^{n+1} = u_0^n + 2*fo*(u_1^n - u_0^n - dx*g)
					uNext[0] = u[0] + 2.0*fo*(u[1]-u[0]-dx*cfg.LeftBoundary.Value)
				} else {
					uNext[0] = uNext[1] - dx*cfg.LeftBoundary.Value
				}
			case BoundaryRobin:
				// Alpha*u0 + Beta*(u1 - u0)/dx = Value => (Alpha - Beta/dx)*u0 = Value - (Beta/dx)*u1
				denom := cfg.LeftBoundary.Alpha - cfg.LeftBoundary.Beta/dx
				if math.Abs(denom) > 1e-15 {
					uNext[0] = (cfg.LeftBoundary.Value - (cfg.LeftBoundary.Beta/dx)*uNext[1]) / denom
				} else {
					uNext[0] = uNext[1]
				}
			}
			// Enforce right boundary at i = n - 1
			switch cfg.RightBoundary.Type {
			case BoundaryDirichlet:
				uNext[n-1] = cfg.RightBoundary.Value
			case BoundaryNeumann:
				if c == 0 && nu > 0 {
					// Ghost u_{n} = u_{n-2} + 2*dx*g => u_{n-1}^{n+1} = u_{n-1}^n + 2*fo*(u_{n-2}^n - u_{n-1}^n + dx*g)
					uNext[n-1] = u[n-1] + 2.0*fo*(u[n-2]-u[n-1]+dx*cfg.RightBoundary.Value)
				} else {
					uNext[n-1] = uNext[n-2] + dx*cfg.RightBoundary.Value
				}
			case BoundaryRobin:
				// Alpha*u_{n-1} + Beta*(u_{n-1} - u_{n-2})/dx = Value => (Alpha + Beta/dx)*u_{n-1} = Value + (Beta/dx)*u_{n-2}
				denom := cfg.RightBoundary.Alpha + cfg.RightBoundary.Beta/dx
				if math.Abs(denom) > 1e-15 {
					uNext[n-1] = (cfg.RightBoundary.Value + (cfg.RightBoundary.Beta/dx)*uNext[n-2]) / denom
				} else {
					uNext[n-1] = uNext[n-2]
				}
			}
		}

		copy(u, uNext)
		stepsDone = step
		if progressFn != nil {
			progressFn(step, cfg.Steps)
		}
	}

	finMass, finEnergy := compositeTrapezoidMassAndEnergy(u, dx)
	approxErr := math.Abs(c)*dx + nu*dx*dx + dt
	manifest, err := BuildModelRunManifest(cfg, nil, 0, "AdvectionDiffusion1D-UpwindFTCS", "completed_steps", approxErr, u)
	if err != nil {
		return nil, err
	}

	return &AdvectionDiffusionResult{
		Diagnostics:         diag,
		StepsCompleted:      stepsDone,
		FinalTime:           float64(stepsDone) * dt,
		FinalField:          u,
		InitialMass:         initMass,
		FinalMass:           finMass,
		MassDrift:           finMass - initMass,
		AbsMassDefect:       math.Abs(finMass - initMass),
		InitialEnergyL2:     initEnergy,
		FinalEnergyL2:       finEnergy,
		EnergyNonIncreasing: finEnergy <= initEnergy+1e-12,
		Manifest:            manifest,
	}, nil
}

// ============================================================================
// 3. Reproducible ModelRunManifest & Bounded-Concurrency Parameter Sweeps
// ============================================================================

// ModelRunManifest records cryptographic provenance, deterministic seed, solver metadata,
// stopping reason, and numerical error estimates for reproducible computational experiments.
type ModelRunManifest struct {
	ConfigCanonicalSHA256  string  `json:"config_canonical_sha256"`
	DatasetProvenanceHash  string  `json:"dataset_provenance_hash"`
	CombinedProvenanceHash string  `json:"combined_provenance_hash"`
	Seed                   uint64  `json:"seed"`
	SolverName             string  `json:"solver_name"`
	SolverVersion          string  `json:"solver_version"`
	StoppingReason         string  `json:"stopping_reason"`
	NumericalErrorEstimate float64 `json:"numerical_error_estimate"`
	OutputDigestSHA256     string  `json:"output_digest_sha256,omitempty"`
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hashFloat64Slice(vals []float64) string {
	h := sha256.New()
	var buf [8]byte
	for _, v := range vals {
		if v == 0.0 {
			v = 0.0 // normalize -0.0 to +0.0
		}
		binary.BigEndian.PutUint64(buf[:], math.Float64bits(v))
		h.Write(buf[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// BuildModelRunManifest builds a canonical SHA-256 provenance manifest with SolverVersion "0.2.0".
func BuildModelRunManifest(config any, dataset []byte, seed uint64, solverName, stoppingReason string, approxErr float64, outputs []float64) (ModelRunManifest, error) {
	cfgBytes, err := json.Marshal(config)
	if err != nil {
		return ModelRunManifest{}, err
	}
	cfgHash := sha256Hex(cfgBytes)
	dataHash := sha256Hex(dataset)
	outHash := hashFloat64Slice(outputs)

	combInput := fmt.Sprintf("%s|%s|%d|%s|%s", cfgHash, dataHash, seed, solverName, SolverVersion)
	combHash := sha256Hex([]byte(combInput))

	return ModelRunManifest{
		ConfigCanonicalSHA256:  cfgHash,
		DatasetProvenanceHash:  dataHash,
		CombinedProvenanceHash: combHash,
		Seed:                   seed,
		SolverName:             solverName,
		SolverVersion:          SolverVersion,
		StoppingReason:         stoppingReason,
		NumericalErrorEstimate: approxErr,
		OutputDigestSHA256:     outHash,
	}, nil
}

// VerifyReproducibility verifies that two ModelRunManifests match identically in provenance, seed,
// SolverVersion, stopping reason, and numerical output digest.
func VerifyReproducibility(expected, actual ModelRunManifest) error {
	if expected.SolverVersion != actual.SolverVersion {
		return fmt.Errorf("%w: solver_version %q != %q", ErrReproducibilityMismatch, expected.SolverVersion, actual.SolverVersion)
	}
	if expected.CombinedProvenanceHash != actual.CombinedProvenanceHash {
		return fmt.Errorf("%w: provenance hash %s != %s", ErrReproducibilityMismatch, expected.CombinedProvenanceHash, actual.CombinedProvenanceHash)
	}
	if expected.StoppingReason != actual.StoppingReason {
		return fmt.Errorf("%w: stopping_reason %q != %q", ErrReproducibilityMismatch, expected.StoppingReason, actual.StoppingReason)
	}
	if expected.OutputDigestSHA256 != actual.OutputDigestSHA256 {
		return fmt.Errorf("%w: output_digest %s != %s", ErrReproducibilityMismatch, expected.OutputDigestSHA256, actual.OutputDigestSHA256)
	}
	return nil
}

// SweepMode selects Cartesian full-factorial grid vs Latin Hypercube Sampling (LHS).
type SweepMode string

const (
	SweepCartesian SweepMode = "cartesian"
	SweepLHS       SweepMode = "lhs"
)

// SweepAxis defines a named parameter axis over [Min, Max].
type SweepAxis struct {
	Name   string  `json:"name"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
	Levels int     `json:"levels,omitempty"` // used by SweepCartesian (defaults to 2)
}

// SweepConfig configures a bounded-concurrency deterministic parameter sweep.
type SweepConfig struct {
	Mode       SweepMode        `json:"mode"`
	Axes       []SweepAxis      `json:"axes"`
	LHSSamples int              `json:"lhs_samples,omitempty"`
	Seed       uint64           `json:"seed"`
	MaxWorkers int              `json:"max_workers,omitempty"`
	Progress   ProgressCallback `json:"-"`
}

// SweepModelFunc evaluates one parameter vector (in Axes order) and returns objective metrics.
type SweepModelFunc func(ctx context.Context, params []float64) ([]float64, error)

// SweepScenarioResult records parameters and evaluated objective metrics for one scenario index.
type SweepScenarioResult struct {
	ScenarioIndex int       `json:"scenario_index"`
	Params        []float64 `json:"params"`
	Metrics       []float64 `json:"metrics"`
}

// SweepReport summarizes all evaluated scenarios and their reproducible manifest.
type SweepReport struct {
	Mode       SweepMode             `json:"mode"`
	Results    []SweepScenarioResult `json:"results"`
	MaxWorkers int                   `json:"max_workers"`
	Manifest   ModelRunManifest      `json:"manifest"`
}

type splitMix64 struct {
	state uint64
}

func newSplitMix64(seed uint64) *splitMix64 {
	if seed == 0 {
		seed = 0x243F6A8885A308D3
	}
	return &splitMix64{state: seed}
}

func (r *splitMix64) nextUint64() uint64 {
	r.state += 0x9E3779B97F4A7C15
	z := r.state
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

func (r *splitMix64) nextFloat01() float64 {
	return float64(r.nextUint64()>>11) / float64(uint64(1)<<53)
}

func generateSweepGrid(cfg SweepConfig) ([][]float64, error) {
	if len(cfg.Axes) == 0 {
		return nil, ErrInvalidSweepConfig
	}
	for _, ax := range cfg.Axes {
		if !checkFiniteFloat(ax.Min) || !checkFiniteFloat(ax.Max) || ax.Max < ax.Min || strings.TrimSpace(ax.Name) == "" {
			return nil, ErrInvalidSweepConfig
		}
	}

	switch cfg.Mode {
	case "", SweepCartesian:
		dim := len(cfg.Axes)
		axisVals := make([][]float64, dim)
		total := 1
		for d, ax := range cfg.Axes {
			lv := ax.Levels
			if lv <= 0 {
				lv = 2
			}
			if total > 100000/lv {
				return nil, fmt.Errorf("%w: cartesian product exceeds 100,000 scenarios", ErrInvalidSweepConfig)
			}
			total *= lv
			vals := make([]float64, lv)
			if lv == 1 {
				vals[0] = 0.5 * (ax.Min + ax.Max)
			} else {
				for k := 0; k < lv; k++ {
					vals[k] = ax.Min + (ax.Max-ax.Min)*float64(k)/float64(lv-1)
				}
			}
			axisVals[d] = vals
		}
		grid := make([][]float64, total)
		idxVec := make([]int, dim)
		for s := 0; s < total; s++ {
			pt := make([]float64, dim)
			for d := 0; d < dim; d++ {
				pt[d] = axisVals[d][idxVec[d]]
			}
			grid[s] = pt
			for d := dim - 1; d >= 0; d-- {
				idxVec[d]++
				if idxVec[d] < len(axisVals[d]) {
					break
				}
				idxVec[d] = 0
			}
		}
		return grid, nil

	case SweepLHS:
		nSamp := cfg.LHSSamples
		if nSamp < 1 || nSamp > 100000 {
			return nil, ErrInvalidSweepConfig
		}
		dim := len(cfg.Axes)
		rng := newSplitMix64(cfg.Seed)
		grid := make([][]float64, nSamp)
		for s := 0; s < nSamp; s++ {
			grid[s] = make([]float64, dim)
		}
		perm := make([]int, nSamp)
		for d, ax := range cfg.Axes {
			for i := 0; i < nSamp; i++ {
				perm[i] = i
			}
			// Fisher-Yates shuffle of strata 0..nSamp-1
			for i := nSamp - 1; i > 0; i-- {
				j := int(rng.nextUint64() % uint64(i+1))
				perm[i], perm[j] = perm[j], perm[i]
			}
			span := ax.Max - ax.Min
			invN := 1.0 / float64(nSamp)
			for s := 0; s < nSamp; s++ {
				u := (float64(perm[s]) + rng.nextFloat01()) * invN
				grid[s][d] = ax.Min + u*span
			}
		}
		return grid, nil

	default:
		return nil, fmt.Errorf("%w: unknown mode %q", ErrInvalidSweepConfig, cfg.Mode)
	}
}

// RunParameterSweep executes modelFn across Cartesian or LHS parameter scenarios under a strict
// MaxWorkers concurrency semaphore with cooperative ctx.Done() cancellation and progress reporting.
func RunParameterSweep(ctx context.Context, cfg SweepConfig, modelFn SweepModelFunc) (*SweepReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if modelFn == nil {
		return nil, ErrInvalidSweepConfig
	}
	grid, err := generateSweepGrid(cfg)
	if err != nil {
		return nil, err
	}

	maxWorkers := cfg.MaxWorkers
	if maxWorkers <= 0 {
		maxWorkers = runtime.NumCPU()
		if maxWorkers < 1 {
			maxWorkers = 1
		}
	}
	mode := cfg.Mode
	if mode == "" {
		mode = SweepCartesian
	}

	total := len(grid)
	results := make([]SweepScenarioResult, total)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	sem := make(chan struct{}, maxWorkers)
	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once
	var completed atomic.Int64
	var progMu sync.Mutex

	setErr := func(e error) {
		errOnce.Do(func() {
			firstErr = e
			cancel()
		})
	}

	for idx := 0; idx < total; idx++ {
		select {
		case <-runCtx.Done():
			setErr(runCtx.Err())
		case sem <- struct{}{}:
			wg.Add(1)
			scIdx := idx
			scParams := append([]float64(nil), grid[idx]...)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()

				select {
				case <-runCtx.Done():
					setErr(runCtx.Err())
					return
				default:
				}

				metrics, mErr := modelFn(runCtx, scParams)
				if mErr != nil {
					setErr(mErr)
					return
				}
				for _, mv := range metrics {
					if !checkFiniteFloat(mv) {
						setErr(ErrNonFiniteValue)
						return
					}
				}
				results[scIdx] = SweepScenarioResult{
					ScenarioIndex: scIdx,
					Params:        scParams,
					Metrics:       append([]float64(nil), metrics...),
				}
				doneNow := int(completed.Add(1))
				if cfg.Progress != nil {
					progMu.Lock()
					cfg.Progress(doneNow, total)
					progMu.Unlock()
				}
			}()
		}
		if firstErr != nil {
			break
		}
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	var flatOut []float64
	for _, r := range results {
		flatOut = append(flatOut, r.Metrics...)
	}
	manifestCfg := struct {
		Mode       SweepMode   `json:"mode"`
		Axes       []SweepAxis `json:"axes"`
		LHSSamples int         `json:"lhs_samples"`
		Seed       uint64      `json:"seed"`
	}{
		Mode:       mode,
		Axes:       cfg.Axes,
		LHSSamples: cfg.LHSSamples,
		Seed:       cfg.Seed,
	}
	manifest, err := BuildModelRunManifest(manifestCfg, nil, cfg.Seed, "ParameterSweep-"+string(mode), "completed_all_scenarios", 0, flatOut)
	if err != nil {
		return nil, err
	}

	return &SweepReport{
		Mode:       mode,
		Results:    results,
		MaxWorkers: maxWorkers,
		Manifest:   manifest,
	}, nil
}

// ObjectiveDistribution summarizes one objective metric across all sweep scenarios.
type ObjectiveDistribution struct {
	Mean float64 `json:"mean"`
	P50  float64 `json:"p50"`
	P95  float64 `json:"p95"`
	Min  float64 `json:"min"`
	Max  float64 `json:"max"`
}

// ScenarioComparisonSummary reports objective distributions, baseline deltas, and the Pareto frontier.
type ScenarioComparisonSummary struct {
	BaselineIndex         int                     `json:"baseline_index"`
	Distributions         []ObjectiveDistribution `json:"distributions"`
	BaselineDeltas        [][]float64             `json:"baseline_deltas"`
	ParetoFrontierIndices []int                   `json:"pareto_frontier_indices"`
}

func simQuantileSorted(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 || p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[n-1]
	}
	pos := p * float64(n-1)
	lo := int(math.Floor(pos))
	hi := lo + 1
	if hi >= n {
		return sorted[n-1]
	}
	f := pos - float64(lo)
	return sorted[lo]*(1.0-f) + sorted[hi]*f
}

// CompareScenarios computes per-objective (Mean, P50, P95, Min, Max), deltas relative to baselineIdx,
// and the exact non-dominated Pareto-optimal frontier indices.
func CompareScenarios(results []SweepScenarioResult, baselineIdx int, minimizeObjectives []bool) (*ScenarioComparisonSummary, error) {
	nScen := len(results)
	if nScen == 0 || baselineIdx < 0 || baselineIdx >= nScen {
		return nil, ErrInvalidSweepConfig
	}
	nObj := len(results[0].Metrics)
	if nObj == 0 || len(minimizeObjectives) != nObj {
		return nil, ErrInvalidSweepConfig
	}
	for _, r := range results {
		if len(r.Metrics) != nObj {
			return nil, ErrInvalidSweepConfig
		}
	}

	dists := make([]ObjectiveDistribution, nObj)
	for m := 0; m < nObj; m++ {
		vals := make([]float64, nScen)
		var sum float64
		for i, r := range results {
			vals[i] = r.Metrics[m]
			sum += r.Metrics[m]
		}
		sort.Float64s(vals)
		dists[m] = ObjectiveDistribution{
			Mean: sum / float64(nScen),
			P50:  simQuantileSorted(vals, 0.50),
			P95:  simQuantileSorted(vals, 0.95),
			Min:  vals[0],
			Max:  vals[nScen-1],
		}
	}

	baseMetrics := results[baselineIdx].Metrics
	deltas := make([][]float64, nScen)
	for i, r := range results {
		d := make([]float64, nObj)
		for m := 0; m < nObj; m++ {
			d[m] = r.Metrics[m] - baseMetrics[m]
		}
		deltas[i] = d
	}

	dominates := func(a, b []float64) bool {
		strictBetter := false
		for m := 0; m < nObj; m++ {
			if minimizeObjectives[m] {
				if a[m] > b[m] {
					return false
				}
				if a[m] < b[m] {
					strictBetter = true
				}
			} else {
				if a[m] < b[m] {
					return false
				}
				if a[m] > b[m] {
					strictBetter = true
				}
			}
		}
		return strictBetter
	}

	var pareto []int
	for i := 0; i < nScen; i++ {
		dominated := false
		for j := 0; j < nScen; j++ {
			if i == j {
				continue
			}
			if dominates(results[j].Metrics, results[i].Metrics) {
				dominated = true
				break
			}
		}
		if !dominated {
			pareto = append(pareto, results[i].ScenarioIndex)
		}
	}

	return &ScenarioComparisonSummary{
		BaselineIndex:         baselineIdx,
		Distributions:         dists,
		BaselineDeltas:        deltas,
		ParetoFrontierIndices: pareto,
	}, nil
}
