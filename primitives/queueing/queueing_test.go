package queueing

import (
	"math"
	"testing"
)

func TestErlangBAndErlangCMMcQueue(t *testing.T) {
	// M/M/3 queue with lambda = 6.0, mu = 3.0 -> A = 2.0, rho = 2/3
	metrics, err := EvaluateMMcQueue(6.0, 3.0, 3)
	if err != nil {
		t.Fatalf("EvaluateMMcQueue failed: %v", err)
	}
	// Exact Erlang-B(3, 2) = (2^3 / 3!) / (1 + 2 + 2 + 4/3) = (4/3) / (19/3) = 4/19
	wantB := 4.0 / 19.0
	if math.Abs(metrics.ErlangB-wantB) > 1e-12 {
		t.Fatalf("ErlangB mismatch: got %.12f want %.12f", metrics.ErlangB, wantB)
	}
	// Exact Erlang-C(3, 2) = 3 * (4/19) / (3 - 2*(15/19)) = (12/19) / (27/19) = 12/27 = 4/9
	wantC := 4.0 / 9.0
	if math.Abs(metrics.ErlangC-wantC) > 1e-12 {
		t.Fatalf("ErlangC mismatch: got %.12f want %.12f", metrics.ErlangC, wantC)
	}
	if metrics.LittlesLawError > 1e-12 {
		t.Fatalf("Little's Law error too large: %e", metrics.LittlesLawError)
	}
}

func TestOpenJacksonNetwork(t *testing.T) {
	nodes := []JacksonNodeSpec{
		{Name: "api-gateway", ExternalArr: 10.0, ServiceRate: 25.0, Servers: 1},
		{Name: "db-shard", ExternalArr: 0.0, ServiceRate: 15.0, Servers: 1},
	}
	// 50% of requests leaving api-gateway go to db-shard; 20% of db-shard loop back to api-gateway
	routing := [][]float64{
		{0.0, 0.5},
		{0.2, 0.0},
	}

	res, err := SolveOpenJacksonNetwork(nodes, routing)
	if err != nil {
		t.Fatalf("SolveOpenJacksonNetwork failed: %v", err)
	}
	if !res.Stable {
		t.Fatalf("expected stable Open Jackson network")
	}
	// lambda_0 = 10 + 0.2*lambda_1, lambda_1 = 0.5*lambda_0 => lambda_0 = 10 / 0.9 = 11.111..., lambda_1 = 5.555...
	wantL0 := 10.0 / 0.9
	wantL1 := 5.0 / 0.9
	if math.Abs(res.Nodes[0].EffectiveLambda-wantL0) > 1e-9 || math.Abs(res.Nodes[1].EffectiveLambda-wantL1) > 1e-9 {
		t.Fatalf("unexpected effective lambdas: got [%f, %f], want [%f, %f]",
			res.Nodes[0].EffectiveLambda, res.Nodes[1].EffectiveLambda, wantL0, wantL1)
	}
	// Verify global Little's Law: TotalMeanJobs == ExternalThroughput * NetworkResponseTime
	if math.Abs(res.TotalMeanJobs-res.ExternalThroughput*res.NetworkResponseTime) > 1e-12 {
		t.Fatalf("global Little's Law violated")
	}
}

func TestClosedMVAAndBuzenConvolutionEquivalence(t *testing.T) {
	demands := []float64{0.4, 0.25, 0.15}
	mva, err := SolveClosedMVA(demands, 8, 0.0)
	if err != nil {
		t.Fatalf("SolveClosedMVA failed: %v", err)
	}
	if math.Abs(mva.Throughput-mva.BuzenThroughput) > 1e-12 {
		t.Fatalf("MVA vs Buzen throughput mismatch: MVA=%.12f Buzen=%.12f", mva.Throughput, mva.BuzenThroughput)
	}
	// Sum of queue lengths across all stations must equal population N = 8
	var sumL float64
	for _, l := range mva.QueueLengths {
		sumL += l
	}
	if math.Abs(sumL-8.0) > 1e-11 {
		t.Fatalf("expected sum of queue lengths == 8, got %.12f", sumL)
	}
	if mva.BottleneckIndex != 0 {
		t.Fatalf("expected station 0 to be bottleneck, got %d", mva.BottleneckIndex)
	}
}
