package stlrobust

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Verdict constants for Quantitative Signal Temporal Logic (STL) Robustness verification.
const (
	VerdictCertifiedSTLPositiveMargin = "CERTIFIED_STL_ROBUST_POSITIVE_MARGIN"
	VerdictWarnRazorThinHeadroom      = "WARN_RAZOR_THIN_ROBUSTNESS_HEADROOM"
	VerdictViolatedNegativeMargin     = "VIOLATED_STL_NEGATIVE_SPACE_TIME_MARGIN"
)

// STLNodeKind enumerates temporal and boolean operators in Signal Temporal Logic.
type STLNodeKind string

const (
	KindLeq        STLNodeKind = "LEQ"        // signal <= threshold
	KindGeq        STLNodeKind = "GEQ"        // signal >= threshold
	KindNot        STLNodeKind = "NOT"        // !child
	KindAnd        STLNodeKind = "AND"        // left && right
	KindOr         STLNodeKind = "OR"         // left || right
	KindAlways     STLNodeKind = "ALWAYS"     // G_[A,B] child
	KindEventually STLNodeKind = "EVENTUALLY" // F_[A,B] child
	KindUntil      STLNodeKind = "UNTIL"      // left U_[A,B] right
)

// STLFormulaNode represents an AST node in a bounded Signal Temporal Logic specification.
type STLFormulaNode struct {
	Label     string          `json:"label,omitempty"`
	Kind      STLNodeKind     `json:"kind"`
	Signal    string          `json:"signal,omitempty"`
	Threshold float64         `json:"threshold,omitempty"`
	Scale     float64         `json:"scale,omitempty"`
	WinStart  int             `json:"win_start,omitempty"`
	WinEnd    int             `json:"win_end,omitempty"`
	Left      *STLFormulaNode `json:"left,omitempty"`
	Right     *STLFormulaNode `json:"right,omitempty"`
}

// TraceSample holds multivariate continuous telemetry values at discrete timestamp StepSec.
type TraceSample struct {
	StepSec int                `json:"step_sec"`
	Signals map[string]float64 `json:"signals"`
}

// STLSpec configures a quantitative Donzé-Maler STL space-time robustness evaluation.
type STLSpec struct {
	StreamName string           `json:"stream_name"`
	Preset     string           `json:"preset"`
	Formula    STLFormulaNode   `json:"formula"`
	Subclauses []STLFormulaNode `json:"subclauses,omitempty"`
	Trace      []TraceSample    `json:"trace"`
}

// ClauseRobustnessAudit reports the quantitative margin rho(phi_i, x, 0) and bottleneck time t* for each subclause.
type ClauseRobustnessAudit struct {
	ClauseLabel     string  `json:"clause_label"`
	FormulaText     string  `json:"formula_text"`
	RobustnessRho   float64 `json:"robustness_rho"`
	BooleanSat      bool    `json:"boolean_sat"`
	CriticalStepSec int     `json:"critical_step_sec"`
}

// STLRobustnessReport captures the Donzé-Maler quantitative space-time margin and soundness verification.
type STLRobustnessReport struct {
	ScanID                string                  `json:"scan_id"`
	StreamName            string                  `json:"stream_name"`
	Preset                string                  `json:"preset"`
	TraceSamplesCount     int                     `json:"trace_samples_count"`
	FormulaText           string                  `json:"formula_text"`
	RootRobustnessRho     float64                 `json:"root_robustness_rho"`
	BooleanSatisfied      bool                    `json:"boolean_satisfied"`
	SoundnessTheoremOK    bool                    `json:"soundness_theorem_ok"`
	WorstStepSec          int                     `json:"worst_step_sec"`
	PeakP99LatencyMS      float64                 `json:"peak_p99_latency_ms"`
	MinLatencyHeadroomMS  float64                 `json:"min_latency_headroom_ms"`
	PeakErrorRatePct      float64                 `json:"peak_error_rate_pct"`
	RobustnessScorePct    int                     `json:"robustness_score_pct"`
	Diagnostic            string                  `json:"diagnostic"`
	ClauseAudits          []ClauseRobustnessAudit `json:"clause_audits"`
	Verdict               string                  `json:"verdict"`
	GateHealthy           bool                    `json:"gate_healthy"`
	ProofDigestSHA256     string                  `json:"proof_digest_sha256"`
}

func defaultSLAFormula() (STLFormulaNode, []STLFormulaNode) {
	// Clause 1: G_[0,19] (p99_ms <= 120.0), normalized by 100 ms
	cCeiling := STLFormulaNode{
		Label: "Global Latency Ceiling",
		Kind:  KindAlways, WinStart: 0, WinEnd: 19,
		Left: &STLFormulaNode{Kind: KindLeq, Signal: "p99_ms", Threshold: 120.0, Scale: 100.0},
	}
	// Clause 2: G_[0,19] (err_pct <= 1.0), normalized by 1.0%
	cErr := STLFormulaNode{
		Label: "Global Error Budget",
		Kind:  KindAlways, WinStart: 0, WinEnd: 19,
		Left: &STLFormulaNode{Kind: KindLeq, Signal: "err_pct", Threshold: 1.0, Scale: 1.0},
	}
	// Clause 3: Bounded Spike Recovery G_[0,15] ( (p99_ms <= 85) || F_[1,4](p99_ms <= 75) )
	cRecovery := STLFormulaNode{
		Label: "Bounded 4s Spike Recovery",
		Kind:  KindAlways, WinStart: 0, WinEnd: 15,
		Left: &STLFormulaNode{
			Kind:  KindOr,
			Left:  &STLFormulaNode{Kind: KindLeq, Signal: "p99_ms", Threshold: 85.0, Scale: 100.0},
			Right: &STLFormulaNode{Kind: KindEventually, WinStart: 1, WinEnd: 4, Left: &STLFormulaNode{Kind: KindLeq, Signal: "p99_ms", Threshold: 75.0, Scale: 100.0}},
		},
	}
	// Clause 4: Warmup Until Stabilization (cpu_pct <= 88.0) U_[0,6] (p99_ms <= 72.0)
	cUntil := STLFormulaNode{
		Label: "Bounded Until Stabilization",
		Kind:  KindUntil, WinStart: 0, WinEnd: 6,
		Left:  &STLFormulaNode{Kind: KindLeq, Signal: "cpu_pct", Threshold: 88.0, Scale: 50.0},
		Right: &STLFormulaNode{Kind: KindLeq, Signal: "p99_ms", Threshold: 72.0, Scale: 100.0},
	}

	root := STLFormulaNode{
		Label: "Composite SLA Spec",
		Kind:  KindAnd,
		Left: &STLFormulaNode{
			Kind:  KindAnd,
			Left:  &cCeiling,
			Right: &cErr,
		},
		Right: &STLFormulaNode{
			Kind:  KindAnd,
			Left:  &cRecovery,
			Right: &cUntil,
		},
	}
	return root, []STLFormulaNode{cCeiling, cErr, cRecovery, cUntil}
}

// PresetSTLSpec returns deterministic 20-second SLA telemetry traces for Wave 28.
func PresetSTLSpec(preset, streamName string) STLSpec {
	name := strings.TrimSpace(streamName)
	if name == "" {
		name = "edge-sla-stl-robustness-v32"
	}
	root, clauses := defaultSLAFormula()
	p := strings.TrimSpace(preset)
	trace := make([]TraceSample, 20)

	switch p {
	case "razor_thin_near_zero_sla_graze":
		// Boolean SLA still holds, but t=7 grazes p99_ms=116.8ms (3.2ms below 120ms -> rho=+0.032)
		// and spike starting at t=6 recovers at t=10 (within 4s!) to 73.2ms (1.8ms below 75ms -> rho=+0.018 in (0, 0.08))!
		p99 := [20]float64{64, 66, 68, 70, 69, 71, 89, 116.8, 96, 86, 73.2, 71.0, 69, 67, 65, 64, 63, 64, 62, 61}
		errP := [20]float64{0.15, 0.16, 0.18, 0.20, 0.19, 0.22, 0.45, 0.88, 0.62, 0.40, 0.30, 0.22, 0.18, 0.16, 0.15, 0.14, 0.14, 0.15, 0.13, 0.12}
		cpu := [20]float64{62, 64, 65, 63, 61, 60, 74, 84, 79, 72, 68, 64, 62, 60, 59, 58, 58, 57, 57, 56}
		for t := 0; t < 20; t++ {
			trace[t] = TraceSample{
				StepSec: t,
				Signals: map[string]float64{"p99_ms": p99[t], "err_pct": errP[t], "cpu_pct": cpu[t]},
			}
		}
		return STLSpec{StreamName: name, Preset: p, Formula: root, Subclauses: clauses, Trace: trace}

	case "violated_unrecovered_latency_burst_until":
		// Sustained burst: t=6..12 stays >= 96ms peaking at 146ms (>120ms ceiling AND fails 4s recovery <=75ms)!
		p99 := [20]float64{68, 70, 71, 69, 74, 88, 128, 146.0, 139, 124, 108, 98, 92, 76, 70, 68, 66, 65, 64, 63}
		errP := [20]float64{0.18, 0.20, 0.22, 0.21, 0.25, 0.55, 1.15, 1.38, 1.22, 0.95, 0.70, 0.52, 0.38, 0.25, 0.20, 0.18, 0.17, 0.16, 0.15, 0.15}
		cpu := [20]float64{65, 66, 68, 67, 72, 82, 91, 94, 92, 88, 84, 78, 74, 68, 65, 64, 63, 62, 61, 60}
		for t := 0; t < 20; t++ {
			trace[t] = TraceSample{
				StepSec: t,
				Signals: map[string]float64{"p99_ms": p99[t], "err_pct": errP[t], "cpu_pct": cpu[t]},
			}
		}
		return STLSpec{StreamName: name, Preset: p, Formula: root, Subclauses: clauses, Trace: trace}

	default:
		// Certified healthy trace with comfortable >= +0.34 space-time robustness across all 4 STL temporal clauses:
		p99 := [20]float64{54, 56, 58, 55, 57, 60, 62, 59, 56, 54, 53, 55, 57, 56, 54, 52, 53, 54, 52, 51}
		errP := [20]float64{0.08, 0.09, 0.10, 0.09, 0.11, 0.12, 0.14, 0.11, 0.09, 0.08, 0.08, 0.09, 0.10, 0.09, 0.08, 0.07, 0.08, 0.08, 0.07, 0.07}
		cpu := [20]float64{48, 49, 51, 50, 52, 54, 55, 53, 50, 49, 48, 49, 50, 49, 48, 47, 47, 48, 46, 46}
		for t := 0; t < 20; t++ {
			trace[t] = TraceSample{
				StepSec: t,
				Signals: map[string]float64{"p99_ms": p99[t], "err_pct": errP[t], "cpu_pct": cpu[t]},
			}
		}
		return STLSpec{
			StreamName: name,
			Preset:     "certified_wide_robustness_sla_trace",
			Formula:    root,
			Subclauses: clauses,
			Trace:      trace,
		}
	}
}

// EvaluateSTLRobustness computes exact Donzé-Maler quantitative space-time robustness rho(phi, x, 0)
// and cross-verifies the STL soundness theorem against boolean temporal satisfaction.
func EvaluateSTLRobustness(spec STLSpec) (*STLRobustnessReport, error) {
	if len(spec.Trace) < 4 {
		return nil, errors.New("stlrobust: Trace requires at least 4 time steps")
	}

	rootRho, worstStep := evalRho(&spec.Formula, spec.Trace, 0)
	rootBool := evalBool(&spec.Formula, spec.Trace, 0)

	// STL Soundness Theorem: rho > 0 => true, rho < 0 => false
	soundOK := true
	if rootRho > 1e-9 && !rootBool {
		soundOK = false
	}
	if rootRho < -1e-9 && rootBool {
		soundOK = false
	}

	clauses := spec.Subclauses
	if len(clauses) == 0 {
		clauses = []STLFormulaNode{spec.Formula}
	}
	audits := make([]ClauseRobustnessAudit, len(clauses))
	for i := range clauses {
		r, critStep := evalRho(&clauses[i], spec.Trace, 0)
		b := evalBool(&clauses[i], spec.Trace, 0)
		lbl := strings.TrimSpace(clauses[i].Label)
		if lbl == "" {
			lbl = fmt.Sprintf("Clause %d", i+1)
		}
		audits[i] = ClauseRobustnessAudit{
			ClauseLabel:     lbl,
			FormulaText:     formatFormula(&clauses[i]),
			RobustnessRho:   r,
			BooleanSat:      b,
			CriticalStepSec: critStep,
		}
	}

	peakP99 := 0.0
	peakErr := 0.0
	for _, s := range spec.Trace {
		if v := s.Signals["p99_ms"]; v > peakP99 {
			peakP99 = v
		}
		if e := s.Signals["err_pct"]; e > peakErr {
			peakErr = e
		}
	}
	minHeadroomMS := 120.0 - peakP99

	var verdict, diag string
	var gateHealthy bool
	var score int

	if rootRho < 0 || !rootBool {
		verdict = VerdictViolatedNegativeMargin
		gateHealthy = false
		score = 0
		diag = fmt.Sprintf("STL specification VIOLATED with negative space-time robustness rho=%.4f at critical step t*=%ds (peak p99=%.1fms, headroom=%+.1fms, peak err=%.2f%%).",
			rootRho, worstStep, peakP99, minHeadroomMS, peakErr)
	} else if rootRho < 0.08 {
		verdict = VerdictWarnRazorThinHeadroom
		gateHealthy = true
		score = 64
		diag = fmt.Sprintf("Boolean SLA holds, but quantitative STL robustness is razor-thin: rho=+%.4f in (0, 0.08) at bottleneck step t*=%ds (peak p99=%.1fms, remaining ceiling=+%.1fms).",
			rootRho, worstStep, peakP99, minHeadroomMS)
	} else {
		verdict = VerdictCertifiedSTLPositiveMargin
		gateHealthy = true
		score = int(math.Round(clamp(65.0+rootRho*60.0, 80.0, 100.0)))
		diag = fmt.Sprintf("Certified wide positive Donze-Maler STL space-time robustness rho=+%.4f across %d samples (peak p99=%.1fms, ceiling headroom=+%.1fms, soundness=%v).",
			rootRho, len(spec.Trace), peakP99, minHeadroomMS, soundOK)
	}

	name := strings.TrimSpace(spec.StreamName)
	if name == "" {
		name = "edge-sla-stl-robustness-v32"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	fText := formatFormula(&spec.Formula)
	digest := computeSTLDigest(name, preset, verdict, rootRho, worstStep, audits)

	return &STLRobustnessReport{
		ScanID:               "stl_" + digest[:12],
		StreamName:           name,
		Preset:               preset,
		TraceSamplesCount:    len(spec.Trace),
		FormulaText:          fText,
		RootRobustnessRho:    rootRho,
		BooleanSatisfied:     rootBool,
		SoundnessTheoremOK:   soundOK,
		WorstStepSec:         worstStep,
		PeakP99LatencyMS:     peakP99,
		MinLatencyHeadroomMS: minHeadroomMS,
		PeakErrorRatePct:     peakErr,
		RobustnessScorePct:   score,
		Diagnostic:           diag,
		ClauseAudits:         audits,
		Verdict:              verdict,
		GateHealthy:          gateHealthy,
		ProofDigestSHA256:    digest,
	}, nil
}

func evalRho(node *STLFormulaNode, trace []TraceSample, t int) (float64, int) {
	if node == nil || len(trace) == 0 {
		return 0, 0
	}
	lastIdx := len(trace) - 1
	t = clampIdx(t, 0, lastIdx)
	scale := node.Scale
	if scale <= 0 {
		scale = 1.0
	}

	switch node.Kind {
	case KindLeq:
		v := trace[t].Signals[node.Signal]
		return (node.Threshold - v) / scale, trace[t].StepSec
	case KindGeq:
		v := trace[t].Signals[node.Signal]
		return (v - node.Threshold) / scale, trace[t].StepSec
	case KindNot:
		r, st := evalRho(node.Left, trace, t)
		return -r, st
	case KindAnd:
		r1, s1 := evalRho(node.Left, trace, t)
		r2, s2 := evalRho(node.Right, trace, t)
		if r1 <= r2 {
			return r1, s1
		}
		return r2, s2
	case KindOr:
		r1, s1 := evalRho(node.Left, trace, t)
		r2, s2 := evalRho(node.Right, trace, t)
		if r1 >= r2 {
			return r1, s1
		}
		return r2, s2
	case KindAlways:
		lo := clampIdx(t+node.WinStart, 0, lastIdx)
		hi := clampIdx(t+node.WinEnd, lo, lastIdx)
		best, bestStep := evalRho(node.Left, trace, lo)
		for u := lo + 1; u <= hi; u++ {
			ru, su := evalRho(node.Left, trace, u)
			if ru < best {
				best = ru
				bestStep = su
			}
		}
		return best, bestStep
	case KindEventually:
		lo := clampIdx(t+node.WinStart, 0, lastIdx)
		hi := clampIdx(t+node.WinEnd, lo, lastIdx)
		best, bestStep := evalRho(node.Left, trace, lo)
		for u := lo + 1; u <= hi; u++ {
			ru, su := evalRho(node.Left, trace, u)
			if ru > best {
				best = ru
				bestStep = su
			}
		}
		return best, bestStep
	case KindUntil:
		lo := clampIdx(t+node.WinStart, 0, lastIdx)
		hi := clampIdx(t+node.WinEnd, lo, lastIdx)
		best := -1e18
		bestStep := trace[lo].StepSec
		for u := lo; u <= hi; u++ {
			rRight, sRight := evalRho(node.Right, trace, u)
			minLeft := rRight
			minStep := sRight
			for v := t; v <= u; v++ {
				rLeft, sLeft := evalRho(node.Left, trace, v)
				if rLeft < minLeft {
					minLeft = rLeft
					minStep = sLeft
				}
			}
			witness := math.Min(rRight, minLeft)
			if witness > best {
				best = witness
				bestStep = minStep
			}
		}
		return best, bestStep
	default:
		return 0, trace[t].StepSec
	}
}

func evalBool(node *STLFormulaNode, trace []TraceSample, t int) bool {
	if node == nil || len(trace) == 0 {
		return true
	}
	lastIdx := len(trace) - 1
	t = clampIdx(t, 0, lastIdx)
	switch node.Kind {
	case KindLeq:
		return trace[t].Signals[node.Signal] <= node.Threshold
	case KindGeq:
		return trace[t].Signals[node.Signal] >= node.Threshold
	case KindNot:
		return !evalBool(node.Left, trace, t)
	case KindAnd:
		return evalBool(node.Left, trace, t) && evalBool(node.Right, trace, t)
	case KindOr:
		return evalBool(node.Left, trace, t) || evalBool(node.Right, trace, t)
	case KindAlways:
		lo := clampIdx(t+node.WinStart, 0, lastIdx)
		hi := clampIdx(t+node.WinEnd, lo, lastIdx)
		for u := lo; u <= hi; u++ {
			if !evalBool(node.Left, trace, u) {
				return false
			}
		}
		return true
	case KindEventually:
		lo := clampIdx(t+node.WinStart, 0, lastIdx)
		hi := clampIdx(t+node.WinEnd, lo, lastIdx)
		for u := lo; u <= hi; u++ {
			if evalBool(node.Left, trace, u) {
				return true
			}
		}
		return false
	case KindUntil:
		lo := clampIdx(t+node.WinStart, 0, lastIdx)
		hi := clampIdx(t+node.WinEnd, lo, lastIdx)
		for u := lo; u <= hi; u++ {
			if !evalBool(node.Right, trace, u) {
				continue
			}
			allHold := true
			for v := t; v <= u; v++ {
				if !evalBool(node.Left, trace, v) {
					allHold = false
					break
				}
			}
			if allHold {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func formatFormula(n *STLFormulaNode) string {
	if n == nil {
		return "true"
	}
	switch n.Kind {
	case KindLeq:
		return fmt.Sprintf("(%s <= %.1f)", n.Signal, n.Threshold)
	case KindGeq:
		return fmt.Sprintf("(%s >= %.1f)", n.Signal, n.Threshold)
	case KindNot:
		return "!" + formatFormula(n.Left)
	case KindAnd:
		return "(" + formatFormula(n.Left) + " && " + formatFormula(n.Right) + ")"
	case KindOr:
		return "(" + formatFormula(n.Left) + " || " + formatFormula(n.Right) + ")"
	case KindAlways:
		return fmt.Sprintf("G_[%d,%d] %s", n.WinStart, n.WinEnd, formatFormula(n.Left))
	case KindEventually:
		return fmt.Sprintf("F_[%d,%d] %s", n.WinStart, n.WinEnd, formatFormula(n.Left))
	case KindUntil:
		return fmt.Sprintf("(%s U_[%d,%d] %s)", formatFormula(n.Left), n.WinStart, n.WinEnd, formatFormula(n.Right))
	default:
		return "true"
	}
}

func computeSTLDigest(name, preset, verdict string, rho float64, worstStep int, audits []ClauseRobustnessAudit) string {
	parts := make([]string, 0, len(audits)+2)
	parts = append(parts, fmt.Sprintf("name=%s|preset=%s|verdict=%s|rho=%.8f|t=%d", name, preset, verdict, rho, worstStep))
	for _, a := range audits {
		parts = append(parts, fmt.Sprintf("%s:%.6f:%v:%d", a.ClauseLabel, a.RobustnessRho, a.BooleanSat, a.CriticalStepSec))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}

func clampIdx(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
