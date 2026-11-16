package netcalc

import (
	"errors"
	"math"
	"testing"
)

func TestTropicalMinPlusCalculusDualTokenBucketAndTandemPBOO(t *testing.T) {
	// 1. Dual-Token-Bucket T-SPEC Concave Arrival Curve:
	// alpha(t) = min(M + p*t, sigma + rho*t) for t > 0, alpha(0) = 0
	// M = 1500 B, p = 50,000 B/s, sigma = 15,000 B, rho = 5,000 B/s => knee t* = (15000-1500)/(50000-5000) = 0.3s, alpha(0.3) = 16,500 B.
	alpha, err := NewConcaveArrivalCurve([]AffineStage{
		{BurstB: 1500, RateR: 50_000},
		{BurstB: 15_000, RateR: 5_000},
	})
	if err != nil {
		t.Fatalf("NewConcaveArrivalCurve: %v", err)
	}
	if alpha.Eval(0) != 0 || math.Abs(alpha.RightLimitZero()-1500) > 1e-9 || math.Abs(alpha.Eval(0.3)-16_500) > 1e-6 {
		t.Fatalf("unexpected dual-token-bucket evaluation: alpha(0)=%v alpha(0+)=%v alpha(0.3)=%v",
			alpha.Eval(0), alpha.RightLimitZero(), alpha.Eval(0.3))
	}

	// Rate-latency server: R = 20,000 B/s (rho < R < p), T = 0.05s
	beta, err := NewRateLatencyCurve(20_000, 0.05)
	if err != nil {
		t.Fatalf("NewRateLatencyCurve: %v", err)
	}

	// Exact Le Boudec-Thiran §1.4.2 delay & backlog bounds at knee t* = 0.3s:
	// D_max = T + alpha(t*)/R - t* = 0.05 + 16500/20000 - 0.3 = 0.575s
	// B_max = alpha(t*) - R*(t* - T) = 16500 - 20000*(0.25) = 11,500 B
	gotDelay, err := MaxHorizontalDeviationDelay(alpha, beta)
	if err != nil || math.Abs(gotDelay-0.575) > 1e-7 {
		t.Fatalf("expected exact dual-bucket delay 0.575s, got %.8fs (err=%v)", gotDelay, err)
	}
	gotBacklog, err := MaxVerticalDeviationBacklog(alpha, beta)
	if err != nil || math.Abs(gotBacklog-11_500) > 1e-5 {
		t.Fatalf("expected exact dual-bucket backlog 11500, got %.6f (err=%v)", gotBacklog, err)
	}

	// 2. Verify MinPlusDeconvolve against fine-grid numerical supremum sup_{u >= 0} (alpha(t+u) - beta(u))
	deconv, err := MinPlusDeconvolve(alpha, beta)
	if err != nil {
		t.Fatalf("MinPlusDeconvolve: %v", err)
	}
	if math.Abs(deconv.Eval(0)-11_500) > 1e-5 {
		t.Fatalf("expected (alpha ⊘ beta)(0) == B_max == 11500, got %.6f", deconv.Eval(0))
	}
	for k := 1; k <= 50; k++ {
		tVal := float64(k) * 0.02
		numSup := -1e18
		// Check dense grid + exact critical u values (0, 0.05, 0.3-tVal)
		for step := 0; step <= 2000; step++ {
			u := float64(step) * 0.0005
			v := alpha.Eval(tVal+u) - beta.Eval(u)
			if v > numSup {
				numSup = v
			}
		}
		if tVal <= 0.3 {
			if v := alpha.Eval(0.3) - beta.Eval(0.3-tVal); v > numSup {
				numSup = v
			}
		}
		got := deconv.Eval(tVal)
		if math.Abs(got-numSup) > 1e-3 {
			t.Fatalf("MinPlusDeconvolve mismatch at t=%.3f: exact=%.4f numerical=%.4f", tVal, got, numSup)
		}
	}

	// 3. Verify MinPlusConvolve on two multi-slope convex service curves against dense numerical infimum
	c1, err := NewConvexServiceCurve([]RateLatencyStage{
		{RateR: 100, LatencyT: 0.10},
		{RateR: 300, LatencyT: 0.40},
	})
	if err != nil {
		t.Fatalf("NewConvexServiceCurve c1: %v", err)
	}
	c2, err := NewConvexServiceCurve([]RateLatencyStage{
		{RateR: 150, LatencyT: 0.05},
		{RateR: 400, LatencyT: 0.30},
	})
	if err != nil {
		t.Fatalf("NewConvexServiceCurve c2: %v", err)
	}
	conv12, err := MinPlusConvolve(c1, c2)
	if err != nil {
		t.Fatalf("MinPlusConvolve(c1, c2): %v", err)
	}
	for k := 0; k <= 60; k++ {
		tVal := float64(k) * 0.025
		numInf := 1e18
		const steps = 1000
		for j := 0; j <= steps; j++ {
			s := tVal * float64(j) / float64(steps)
			v := c1.Eval(tVal-s) + c2.Eval(s)
			if v < numInf {
				numInf = v
			}
		}
		for _, seg := range c2.Segments {
			if seg.StartT >= 0 && seg.StartT <= tVal {
				if v := c1.Eval(tVal-seg.StartT) + c2.Eval(seg.StartT); v < numInf {
					numInf = v
				}
			}
		}
		for _, seg := range c1.Segments {
			s := tVal - seg.StartT
			if s >= 0 && s <= tVal {
				if v := c1.Eval(seg.StartT) + c2.Eval(s); v < numInf {
					numInf = v
				}
			}
		}
		got := conv12.Eval(tVal)
		if math.Abs(got-numInf) > 1e-9 {
			t.Fatalf("MinPlusConvolve mismatch at t=%.3f: exact=%.9f numerical=%.9f", tVal, got, numInf)
		}
	}

	// 4. AnalyzeTandemNetworkPBOO across 5 heterogeneous switches:
	// Proves PBOO delay is strictly tighter than naive hop-by-hop summation!
	hopRates := []struct{ r, d float64 }{
		{25_000, 0.010},
		{20_000, 0.015}, // bottleneck rate R_min = 20,000 B/s
		{30_000, 0.010},
		{22_000, 0.012},
		{28_000, 0.013}, // sum(T_i) = 0.060s
	}
	var hops []PiecewiseLinearCurve
	for _, hr := range hopRates {
		hc, err := NewRateLatencyCurve(hr.r, hr.d)
		if err != nil {
			t.Fatalf("NewRateLatencyCurve: %v", err)
		}
		hops = append(hops, hc)
	}

	rep, err := AnalyzeTandemNetworkPBOO(alpha, hops)
	if err != nil {
		t.Fatalf("AnalyzeTandemNetworkPBOO: %v", err)
	}
	// Net service curve = R_min=20,000, T_sum=0.060 => D_pboo = 0.060 + 16500/20000 - 0.3 = 0.585s!
	if math.Abs(rep.PBOOEndToEndDelay-0.585) > 1e-6 {
		t.Fatalf("expected 5-hop PBOO delay 0.585s, got %.6fs", rep.PBOOEndToEndDelay)
	}
	if !rep.StrictlyTighter || rep.NaiveHopByHopDelay <= rep.PBOOEndToEndDelay*2.0 || rep.DelayReductionPct < 55.0 {
		t.Fatalf("expected PBOO strictly tighter (>55%% savings) than hop-by-hop, got PBOO=%.4fs Naive=%.4fs (%.1f%%)",
			rep.PBOOEndToEndDelay, rep.NaiveHopByHopDelay, rep.DelayReductionPct)
	}

	// 5. Unstable utilization error check (rho = 25,000 > R_min = 20,000)
	unstableAlpha, _ := NewConcaveArrivalCurve([]AffineStage{{BurstB: 1000, RateR: 25_000}})
	if _, err := AnalyzeTandemNetworkPBOO(unstableAlpha, hops); !errors.Is(err, ErrUnstableUtilization) {
		t.Fatalf("expected ErrUnstableUtilization, got %v", err)
	}
}

func BenchmarkMinPlusConvolveConvex(b *testing.B) {
	c1, _ := NewConvexServiceCurve([]RateLatencyStage{
		{RateR: 100, LatencyT: 0.10},
		{RateR: 300, LatencyT: 0.40},
	})
	c2, _ := NewConvexServiceCurve([]RateLatencyStage{
		{RateR: 150, LatencyT: 0.05},
		{RateR: 400, LatencyT: 0.30},
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := MinPlusConvolve(c1, c2)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAnalyzeTandemNetworkPBOO5Hops(b *testing.B) {
	alpha, _ := NewConcaveArrivalCurve([]AffineStage{
		{BurstB: 1500, RateR: 50_000},
		{BurstB: 15_000, RateR: 5_000},
	})
	h1, _ := NewRateLatencyCurve(25_000, 0.010)
	h2, _ := NewRateLatencyCurve(20_000, 0.015)
	h3, _ := NewRateLatencyCurve(30_000, 0.010)
	h4, _ := NewRateLatencyCurve(22_000, 0.012)
	h5, _ := NewRateLatencyCurve(28_000, 0.013)
	hops := []PiecewiseLinearCurve{h1, h2, h3, h4, h5}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := AnalyzeTandemNetworkPBOO(alpha, hops)
		if err != nil {
			b.Fatal(err)
		}
	}
}
