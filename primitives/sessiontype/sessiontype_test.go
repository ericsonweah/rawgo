package sessiontype

import "testing"

func TestSessionTypeDualityMultipartyProjectionBisimulationAndCSPRefinement(t *testing.T) {
	// 1. Binary & Multiparty Session Type Duality
	steps := []GlobalInteraction{
		{From: "Client", To: "Gateway", Label: "AuthRequest", Payload: "Credentials"},
		{From: "Gateway", To: "Client", Label: "AuthToken", Payload: "JWT"},
		{From: "Client", To: "Gateway", Label: "QueryOrder", Payload: "OrderID"},
		{From: "Gateway", To: "Client", Label: "OrderReceipt", Payload: "Receipt"},
	}
	clientType, err := ProjectGlobalProtocol(steps, "Client")
	if err != nil {
		t.Fatalf("ProjectGlobalProtocol Client failed: %v", err)
	}
	gatewayType, err := ProjectGlobalProtocol(steps, "Gateway")
	if err != nil {
		t.Fatalf("ProjectGlobalProtocol Gateway failed: %v", err)
	}
	if !AreDual(clientType, gatewayType) {
		t.Fatalf("expected projected Client (%s) and Gateway (%s) session types to be dual", clientType.Format(), gatewayType.Format())
	}

	// 2. Milner's Classic Coffee/Tea Vending Machine Bisimulation vs Non-Bisimilar Nondeterminism:
	// Process P (deterministic choice after coin):
	//   p0 --coin--> p1, p1 --coffee--> p2, p1 --tea--> p3
	// Process Q (unrolled equivalent deterministic machine):
	//   q0 --coin--> q1, q0 --coin--> q1_dup, both offering {coffee, tea} => P ~ Q (Strongly Bisimilar!)
	// Process R (early internal commitment on coin):
	//   r0 --coin--> r1 (only coffee), r0 --coin--> r2 (only tea) => Traces(P) == Traces(R),
	//   but P is NOT bisimilar to R and R fails CSP Failures refinement of P!
	ltsP := &LTS{
		Initial: "p0",
		Transitions: []Transition{
			{From: "p0", Action: "coin", To: "p1"},
			{From: "p1", Action: "coffee", To: "p2"},
			{From: "p1", Action: "tea", To: "p3"},
		},
	}
	ltsQ := &LTS{
		Initial: "q0",
		Transitions: []Transition{
			{From: "q0", Action: "coin", To: "q1a"},
			{From: "q0", Action: "coin", To: "q1b"},
			{From: "q1a", Action: "coffee", To: "q2"},
			{From: "q1a", Action: "tea", To: "q3"},
			{From: "q1b", Action: "coffee", To: "q2"},
			{From: "q1b", Action: "tea", To: "q3"},
		},
	}
	ltsR := &LTS{
		Initial: "r0",
		Transitions: []Transition{
			{From: "r0", Action: "coin", To: "r1"},
			{From: "r0", Action: "coin", To: "r2"},
			{From: "r1", Action: "coffee", To: "r3"},
			{From: "r2", Action: "tea", To: "r4"},
		},
	}

	if !AreStronglyBisimilar(ltsP, ltsQ) {
		t.Fatalf("expected ltsP and ltsQ to be strongly bisimilar (P ~ Q)")
	}
	if AreStronglyBisimilar(ltsP, ltsR) {
		t.Fatalf("expected ltsP and ltsR NOT to be bisimilar (early internal choice vs external menu)")
	}

	// 3. Hoare CSP Trace vs Stable-Failures Refinement:
	// Q refines P in both Traces and Failures:
	repPQ := CheckCSPRefinement(ltsP, ltsQ, 4)
	if !repPQ.TracesRefined || !repPQ.FailuresRefined {
		t.Fatalf("expected ltsQ to refine ltsP in both Traces and Failures, got %+v", repPQ)
	}
	// R has the exact same traces as P ({epsilon, coin, coin.coffee, coin.tea}), so TracesRefined == true,
	// but after "coin", R can refuse "tea" (in state r1) whereas P cannot refuse "tea" in p1, so FailuresRefined == false!
	repPR := CheckCSPRefinement(ltsP, ltsR, 4)
	if !repPR.TracesRefined || repPR.FailuresRefined {
		t.Fatalf("expected ltsR to satisfy Trace refinement but FAIL Stable-Failures refinement of ltsP, got %+v", repPR)
	}
}
