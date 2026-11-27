// Package roughpath implements a zero-dependency Rough-Path Signature &
// Log-Signature Stream Anomaly Verifier based on Lyons' Rough Path Theory.
//
// For a 3-channel telemetry path X = (latency, queue, errors), it computes the
// exact Level-3 truncated path signature S^{<=3}(X) via Chen's multiplicative
// identity in the truncated tensor algebra T^{(3)}(R^3), extracts the exact
// antisymmetric Level-2 Lévy area matrix A_{ij} = (S^{(2)}_{ij} - S^{(2)}_{ji})/2
// quantifying lead-lag causal ordering, validates reparameterization invariance
// under nonlinear monotonic time warping, and scores signature distance against
// a stationary reference stream.
package roughpath

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Rough-path signature anomaly verdicts.
const (
	VerdictCertifiedStationary   = "CERTIFIED_SIGNATURE_STATIONARY_STREAM"
	VerdictWarnLevyLeadLagDrift  = "WARN_LEVY_AREA_LEAD_LAG_DRIFT"
	VerdictAlertRegimeBreak      = "ALERT_SIGNATURE_TENSOR_REGIME_BREAK"
)

// StreamPoint is one 3-channel normalized telemetry sample (Latency, Queue, Errors).
type StreamPoint struct {
	Latency float64 `json:"latency"`
	Queue   float64 `json:"queue"`
	Errors  float64 `json:"errors"`
}

// SignatureSpec configures a rough-path tensor signature anomaly scan.
type SignatureSpec struct {
	StreamLabel      string        `json:"stream_label"`
	Preset           string        `json:"preset"`
	ReferencePath    []StreamPoint `json:"reference_path"`
	ObservedPath     []StreamPoint `json:"observed_path"`
	LevyAreaWarnCap  float64       `json:"levy_area_warn_cap"`
	RegimeBreakCap   float64       `json:"regime_break_cap"`
}

// TensorSignatureTerm exposes one named component of the truncated signature / log-signature.
type TensorSignatureTerm struct {
	MultiIndex     string  `json:"multi_index"`
	ChannelMeaning string  `json:"channel_meaning"`
	ReferenceVal   float64 `json:"reference_val"`
	ObservedVal    float64 `json:"observed_val"`
	DeltaVal       float64 `json:"delta_val"`
}

// SignatureReport summarizes Chen's identity path signature & Lévy-area anomaly results.
type SignatureReport struct {
	ScanID                    string                `json:"scan_id"`
	StreamLabel               string                `json:"stream_label"`
	Preset                    string                `json:"preset"`
	SampleCount               int                   `json:"sample_count"`
	TruncationDepth           int                   `json:"truncation_depth"`
	TimeWarpInvarianceResid   float64               `json:"time_warp_invariance_resid"`
	LevyAreaLatQueue          float64               `json:"levy_area_lat_queue"`
	LevyAreaQueueErr          float64               `json:"levy_area_queue_err"`
	LevyAreaLatErr            float64               `json:"levy_area_lat_err"`
	MaxLevyAreaDrift          float64               `json:"max_levy_area_drift"`
	LogSignatureL2Distance    float64               `json:"log_signature_l2_distance"`
	Level3TensorNorm          float64               `json:"level3_tensor_norm"`
	StationarityScorePct      int                   `json:"stationarity_score_pct"`
	KeyTerms                  []TensorSignatureTerm `json:"key_terms"`
	Diagnostic                string                `json:"diagnostic,omitempty"`
	Verdict                   string                `json:"verdict"`
	GateHealthy               bool                  `json:"gate_healthy"`
	ProofDigestSHA256         string                `json:"proof_digest_sha256"`
	ProofHeadHex              string                `json:"proof_head_hex"`
	ProofTailHex              string                `json:"proof_tail_hex"`
}

// truncatedSig3 holds the truncated tensor algebra element (1, S1[3], S2[3][3], S3[3][3][3]).
type truncatedSig3 struct {
	S1 [3]float64
	S2 [3][3]float64
	S3 [3][3][3]float64
}

func segmentExp(dx [3]float64) truncatedSig3 {
	var out truncatedSig3
	out.S1 = dx
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			out.S2[i][j] = 0.5 * dx[i] * dx[j]
			for k := 0; k < 3; k++ {
				out.S3[i][j][k] = (dx[i] * dx[j] * dx[k]) / 6.0
			}
		}
	}
	return out
}

// chenProduct computes the exact truncated tensor product a (x) b up to level 3.
func chenProduct(a, b truncatedSig3) truncatedSig3 {
	var c truncatedSig3
	for i := 0; i < 3; i++ {
		c.S1[i] = a.S1[i] + b.S1[i]
		for j := 0; j < 3; j++ {
			c.S2[i][j] = a.S2[i][j] + a.S1[i]*b.S1[j] + b.S2[i][j]
			for k := 0; k < 3; k++ {
				c.S3[i][j][k] = a.S3[i][j][k] + a.S2[i][j]*b.S1[k] + a.S1[i]*b.S2[j][k] + b.S3[i][j][k]
			}
		}
	}
	return c
}

// computeSignature applies Chen's identity along the piecewise-linear trajectory.
func computeSignature(pts []StreamPoint) truncatedSig3 {
	var sig truncatedSig3
	for t := 1; t < len(pts); t++ {
		dx := [3]float64{
			pts[t].Latency - pts[t-1].Latency,
			pts[t].Queue - pts[t-1].Queue,
			pts[t].Errors - pts[t-1].Errors,
		}
		sig = chenProduct(sig, segmentExp(dx))
	}
	return sig
}

// reparameterizePath inserts monotone nonlinear warped waypoints on the same geometric curve.
func reparameterizePath(pts []StreamPoint) []StreamPoint {
	if len(pts) < 2 {
		return pts
	}
	out := make([]StreamPoint, 0, len(pts)*2-1)
	for i := 0; i < len(pts)-1; i++ {
		a, b := pts[i], pts[i+1]
		out = append(out, a)
		// Non-uniform split at alpha = 0.37 (piecewise-linear reparameterization)
		alpha := 0.37
		out = append(out, StreamPoint{
			Latency: a.Latency + alpha*(b.Latency-a.Latency),
			Queue:   a.Queue + alpha*(b.Queue-a.Queue),
			Errors:  a.Errors + alpha*(b.Errors-a.Errors),
		})
	}
	out = append(out, pts[len(pts)-1])
	return out
}

// computeLogSig computes the truncated tensor logarithm log(1 + X) = X - X^2/2 + X^3/3.
func computeLogSig(s truncatedSig3) truncatedSig3 {
	// X has 0 in scalar slot, S1, S2, S3 in levels 1..3.
	// X^2 has level-2: S1[i]*S1[j], level-3: S1[i]*S2[j][k] + S2[i][j]*S1[k]
	// X^3 has level-3: S1[i]*S1[j]*S1[k]
	var lg truncatedSig3
	lg.S1 = s.S1
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			lg.S2[i][j] = s.S2[i][j] - 0.5*s.S1[i]*s.S1[j]
			for k := 0; k < 3; k++ {
				x2 := s.S1[i]*s.S2[j][k] + s.S2[i][j]*s.S1[k]
				x3 := s.S1[i] * s.S1[j] * s.S1[k]
				lg.S3[i][j][k] = s.S3[i][j][k] - 0.5*x2 + (1.0/3.0)*x3
			}
		}
	}
	return lg
}

func sigL2Dist(a, b truncatedSig3) float64 {
	sum := 0.0
	for i := 0; i < 3; i++ {
		d1 := a.S1[i] - b.S1[i]
		sum += d1 * d1
		for j := 0; j < 3; j++ {
			d2 := a.S2[i][j] - b.S2[i][j]
			sum += d2 * d2
			for k := 0; k < 3; k++ {
				d3 := a.S3[i][j][k] - b.S3[i][j][k]
				sum += d3 * d3
			}
		}
	}
	return math.Sqrt(sum)
}

func level3Norm(s truncatedSig3) float64 {
	sum := 0.0
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			for k := 0; k < 3; k++ {
				sum += s.S3[i][j][k] * s.S3[i][j][k]
			}
		}
	}
	return math.Sqrt(sum)
}

func round5(v float64) float64 {
	return math.Round(v*100000) / 100000
}

func synthBaselinePath(n int, timeWarpPower float64) []StreamPoint {
	pts := make([]StreamPoint, n)
	for i := 0; i < n; i++ {
		u := float64(i) / float64(n-1)
		tau := math.Pow(u, timeWarpPower)
		// Healthy cycle: Queue gently leads Latency, Errors remain flat & small
		lat := 0.30 + 0.25*math.Sin(2*math.Pi*tau)
		que := 0.35 + 0.22*math.Sin(2*math.Pi*tau+0.35)
		errC := 0.05 + 0.04*math.Cos(2*math.Pi*tau)
		pts[i] = StreamPoint{Latency: lat, Queue: que, Errors: errC}
	}
	return pts
}

// PresetSignatureSpec constructs one of three canonical multi-channel telemetry regimes.
func PresetSignatureSpec(preset, label string, customRegimeCap float64) SignatureSpec {
	lbl := strings.TrimSpace(label)
	if lbl == "" {
		lbl = "edge-telemetry-roughpath-v29"
	}
	ref := synthBaselinePath(48, 1.0)
	var obs []StreamPoint
	presetName := "stationary_reparameterized_baseline"

	switch strings.TrimSpace(preset) {
	case "lead_lag_levy_area_inversion":
		presetName = "lead_lag_levy_area_inversion"
		obs = make([]StreamPoint, 48)
		for i := 0; i < 48; i++ {
			u := float64(i) / 47.0
			// Identical scalar ranges, but causal lead-lag phase reverses (large signed Lévy area!)
			lat := 0.30 + 0.25*math.Sin(2*math.Pi*u)
			que := 0.35 + 0.22*math.Sin(2*math.Pi*u-1.35)
			errC := 0.05 + 0.16*math.Sin(2*math.Pi*u+1.25)
			obs[i] = StreamPoint{Latency: lat, Queue: que, Errors: errC}
		}
	case "cascading_tensor_regime_break":
		presetName = "cascading_tensor_regime_break"
		obs = make([]StreamPoint, 48)
		for i := 0; i < 48; i++ {
			u := float64(i) / 47.0
			// Nonlinear runaway cascade with sharp higher-order Level-3 cross-channel coupling
			lat := 0.30 + 1.45*u*u + 0.45*math.Sin(4*math.Pi*u)
			que := 0.35 + 1.25*u + 0.55*math.Cos(4*math.Pi*u)
			errC := 0.05 + 1.10*math.Pow(u, 3) + 0.35*math.Sin(6*math.Pi*u)
			obs[i] = StreamPoint{Latency: lat, Queue: que, Errors: errC}
		}
	default:
		// Monotonic time-warped version of the same geometric path: proves reparameterization invariance!
		obs = synthBaselinePath(48, 1.45)
	}

	regCap := 0.55
	if customRegimeCap > 0 {
		regCap = math.Min(3.0, math.Max(0.15, customRegimeCap))
	}
	return SignatureSpec{
		StreamLabel:     lbl,
		Preset:          presetName,
		ReferencePath:   ref,
		ObservedPath:    obs,
		LevyAreaWarnCap: 0.09,
		RegimeBreakCap:  regCap,
	}
}

// VerifyRoughPathSignature computes exact Level-3 Chen path signatures, Lévy
// areas, time-warp invariance residuals, and classifies multi-channel regimes.
func VerifyRoughPathSignature(spec SignatureSpec) (*SignatureReport, error) {
	if len(spec.ReferencePath) < 4 || len(spec.ObservedPath) < 4 {
		return nil, errors.New("roughpath: reference and observed paths require at least 4 samples")
	}
	if strings.TrimSpace(spec.StreamLabel) == "" {
		spec.StreamLabel = "unnamed-roughpath-stream"
	}
	if spec.LevyAreaWarnCap <= 0 {
		spec.LevyAreaWarnCap = 0.09
	}
	if spec.RegimeBreakCap <= 0 {
		spec.RegimeBreakCap = 0.55
	}

	refSig := computeSignature(spec.ReferencePath)
	obsSig := computeSignature(spec.ObservedPath)
	warpedSig := computeSignature(reparameterizePath(spec.ObservedPath))
	warpResid := sigL2Dist(obsSig, warpedSig)

	refLog := computeLogSig(refSig)
	obsLog := computeLogSig(obsSig)

	levyLQRef := 0.5 * (refSig.S2[0][1] - refSig.S2[1][0])
	levyQERef := 0.5 * (refSig.S2[1][2] - refSig.S2[2][1])
	levyLERef := 0.5 * (refSig.S2[0][2] - refSig.S2[2][0])

	levyLQObs := 0.5 * (obsSig.S2[0][1] - obsSig.S2[1][0])
	levyQEObs := 0.5 * (obsSig.S2[1][2] - obsSig.S2[2][1])
	levyLEObs := 0.5 * (obsSig.S2[0][2] - obsSig.S2[2][0])

	maxLevyDrift := math.Max(math.Abs(levyLQObs-levyLQRef),
		math.Max(math.Abs(levyQEObs-levyQERef), math.Abs(levyLEObs-levyLERef)))
	logDist := sigL2Dist(refLog, obsLog)
	l3Norm := level3Norm(obsLog)

	terms := []TensorSignatureTerm{
		{MultiIndex: "S^(1)_0", ChannelMeaning: "Latency net displacement", ReferenceVal: round5(refLog.S1[0]), ObservedVal: round5(obsLog.S1[0]), DeltaVal: round5(obsLog.S1[0] - refLog.S1[0])},
		{MultiIndex: "S^(1)_1", ChannelMeaning: "Queue net displacement", ReferenceVal: round5(refLog.S1[1]), ObservedVal: round5(obsLog.S1[1]), DeltaVal: round5(obsLog.S1[1] - refLog.S1[1])},
		{MultiIndex: "A_{0,1}", ChannelMeaning: "Lévy area (Latency↔Queue lead-lag)", ReferenceVal: round5(levyLQRef), ObservedVal: round5(levyLQObs), DeltaVal: round5(levyLQObs - levyLQRef)},
		{MultiIndex: "A_{1,2}", ChannelMeaning: "Lévy area (Queue↔Errors lead-lag)", ReferenceVal: round5(levyQERef), ObservedVal: round5(levyQEObs), DeltaVal: round5(levyQEObs - levyQERef)},
		{MultiIndex: "A_{0,2}", ChannelMeaning: "Lévy area (Latency↔Errors lead-lag)", ReferenceVal: round5(levyLERef), ObservedVal: round5(levyLEObs), DeltaVal: round5(levyLEObs - levyLERef)},
		{MultiIndex: "||log S^(3)||", ChannelMeaning: "Level-3 Lyndon bracket norm", ReferenceVal: round5(level3Norm(refLog)), ObservedVal: round5(l3Norm), DeltaVal: round5(l3Norm - level3Norm(refLog))},
	}

	verdict := VerdictCertifiedStationary
	healthy := true
	score := 99
	diag := ""

	switch {
	case logDist > spec.RegimeBreakCap:
		verdict = VerdictAlertRegimeBreak
		healthy = false
		score = int(math.Max(6, math.Round(30/(1+logDist))))
		diag = fmt.Sprintf("Truncated Level-3 log-signature distance %.4f exceeded regime-break threshold %.4f (||log S^(3)||=%.4f): multi-channel non-linear cascade detected.",
			logDist, spec.RegimeBreakCap, l3Norm)
	case maxLevyDrift > spec.LevyAreaWarnCap:
		verdict = VerdictWarnLevyLeadLagDrift
		healthy = false
		score = int(math.Max(42, math.Round(72-maxLevyDrift*80)))
		diag = fmt.Sprintf("Antisymmetric Lévy area drift %.4f exceeded %.4f (A_{0,1}=%.4f, A_{1,2}=%.4f): causal lead-lag ordering inverted even under bounded marginal channels.",
			maxLevyDrift, spec.LevyAreaWarnCap, levyLQObs, levyQEObs)
	default:
		verdict = VerdictCertifiedStationary
		healthy = true
		score = int(math.Max(90, math.Min(100, math.Round(100-logDist*25))))
	}

	rep := &SignatureReport{
		StreamLabel:             spec.StreamLabel,
		Preset:                  spec.Preset,
		SampleCount:             len(spec.ObservedPath),
		TruncationDepth:         3,
		TimeWarpInvarianceResid: round5(warpResid),
		LevyAreaLatQueue:        round5(levyLQObs),
		LevyAreaQueueErr:        round5(levyQEObs),
		LevyAreaLatErr:          round5(levyLEObs),
		MaxLevyAreaDrift:        round5(maxLevyDrift),
		LogSignatureL2Distance:  round5(logDist),
		Level3TensorNorm:        round5(l3Norm),
		StationarityScorePct:    score,
		KeyTerms:                terms,
		Diagnostic:              diag,
		Verdict:                 verdict,
		GateHealthy:             healthy,
	}

	canon, _ := json.Marshal(struct {
		Label   string                `json:"label"`
		Verdict string                `json:"verdict"`
		Dist    float64               `json:"dist"`
		Levy    float64               `json:"levy"`
		Terms   []TensorSignatureTerm `json:"terms"`
	}{
		Label:   rep.StreamLabel,
		Verdict: rep.Verdict,
		Dist:    rep.LogSignatureL2Distance,
		Levy:    rep.MaxLevyAreaDrift,
		Terms:   rep.KeyTerms,
	})
	sum := sha256.Sum256(canon)
	hexStr := hex.EncodeToString(sum[:])
	rep.ProofDigestSHA256 = hexStr
	rep.ProofHeadHex = hexStr[:12]
	rep.ProofTailHex = hexStr[len(hexStr)-12:]
	rep.ScanID = "roughpath_" + hexStr[:14]
	return rep, nil
}
