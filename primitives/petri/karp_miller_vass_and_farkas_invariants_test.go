package petri

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

func buildUnboundedProducerBufferVASS() *Net {
	n := NewNet("unbounded-producer-buffer-vass")
	n.AddPlace("prod_idle", 1, 0, false)
	n.AddPlace("prod_emitting", 0, 0, false)
	n.AddPlace("mutex", 1, 0, false)
	n.AddPlace("raw_buffer", 0, 0, false)    // unbounded (\omega)
	n.AddPlace("settled_audit", 0, 0, false) // unbounded (\omega)

	n.AddTransition(
		"prod_acquire",
		map[string]int{"prod_idle": 1, "mutex": 1},
		map[string]int{"prod_emitting": 1},
		nil,
	)
	// Emits 2 raw items into raw_buffer per cycle and releases mutex -> raw_buffer becomes \omega!
	n.AddTransition(
		"prod_emit_batch",
		map[string]int{"prod_emitting": 1},
		map[string]int{"prod_idle": 1, "mutex": 1, "raw_buffer": 2},
		nil,
	)
	// Batch consumer requires 3 items from raw_buffer + mutex to append 1 settled_audit record!
	n.AddTransition(
		"batch_consume_3",
		map[string]int{"raw_buffer": 3, "mutex": 1},
		map[string]int{"settled_audit": 1, "mutex": 1},
		nil,
	)
	return n
}

func TestKarpMillerOmegaCoverabilityAndBoundedness(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected petri Version v0.2.0, got %q", Version)
	}

	vass := buildUnboundedProducerBufferVASS()
	bnd, err := CheckBoundedness(vass)
	if err != nil {
		t.Fatalf("CheckBoundedness failed: %v", err)
	}
	if bnd.IsBounded || bnd.KBound != OmegaInfinity {
		t.Fatalf("expected unbounded VASS report, got %+v", bnd)
	}
	wantBounded := []string{"mutex", "prod_emitting", "prod_idle"}
	wantUnbounded := []string{"raw_buffer", "settled_audit"}
	if !reflect.DeepEqual(bnd.BoundedPlaces, wantBounded) || !reflect.DeepEqual(bnd.UnboundedPlaces, wantUnbounded) {
		t.Fatalf("bounded/unbounded classification mismatch: bounded=%v unbounded=%v",
			bnd.BoundedPlaces, bnd.UnboundedPlaces)
	}
	if bnd.PlaceUpperBounds["mutex"] != 1 || bnd.PlaceUpperBounds["raw_buffer"] != OmegaInfinity ||
		bnd.PlaceUpperBounds["settled_audit"] != OmegaInfinity {
		t.Fatalf("unexpected PlaceUpperBounds: %+v", bnd.PlaceUpperBounds)
	}

	// 1. Moderate coverable target (requires multiple producer pumps before batch_consume_3 can fire!).
	covSmall, err := DecideCoverability(vass, Marking{"raw_buffer": 5, "settled_audit": 2})
	if err != nil {
		t.Fatalf("DecideCoverability(small) failed: %v", err)
	}
	if !covSmall.Coverable || !covSmall.WitnessVerified ||
		covSmall.WitnessMarking["raw_buffer"] < 5 || covSmall.WitnessMarking["settled_audit"] < 2 {
		t.Fatalf("unexpected small coverability result: %+v", covSmall)
	}

	// 2. High-count coverable target exercising recursive Karp-Miller \omega-branch pump unrolling!
	covLarge, err := DecideCoverability(vass, Marking{"raw_buffer": 45, "settled_audit": 18, "mutex": 1})
	if err != nil {
		t.Fatalf("DecideCoverability(large) failed: %v", err)
	}
	if !covLarge.Coverable || !covLarge.WitnessVerified ||
		covLarge.WitnessMarking["raw_buffer"] < 45 || covLarge.WitnessMarking["settled_audit"] < 18 ||
		covLarge.WitnessMarking["mutex"] < 1 {
		t.Fatalf("unexpected large coverability result: %+v", covLarge)
	}
	// Independently replay WitnessTrace via vass.Fire from InitialMarking!
	cur := vass.InitialMarking()
	for idx, trID := range covLarge.WitnessTrace {
		cur, err = vass.Fire(cur, trID)
		if err != nil {
			t.Fatalf("replaying WitnessTrace failed at step %d (%s): %v", idx, trID, err)
		}
	}
	if cur["raw_buffer"] < 45 || cur["settled_audit"] < 18 {
		t.Fatalf("replayed final marking did not cover target: %+v", cur)
	}

	// 3. Uncoverable target on an INFINITE-state net: mutex >= 2 is impossible despite unbounded buffers!
	uncov, err := DecideCoverability(vass, Marking{"mutex": 2})
	if err != nil {
		t.Fatalf("DecideCoverability(uncoverable) failed: %v", err)
	}
	if uncov.Coverable || len(uncov.WitnessTrace) != 0 {
		t.Fatalf("expected mutex>=2 to be proven uncoverable in finite time, got %+v", uncov)
	}

	// 4. Fail-closed checks: inhibitor net & unknown place.
	inhNet := NewNet("inhibitor-net")
	inhNet.AddPlace("p0", 1, 0, false)
	inhNet.AddTransition("t0", map[string]int{"p0": 1}, nil, map[string]int{"p0": 2})
	if _, err := BuildKarpMillerTree(inhNet); !errors.Is(err, ErrNonMonotonicInhibitorNet) {
		t.Fatalf("expected ErrNonMonotonicInhibitorNet, got %v", err)
	}
	if _, err := DecideCoverability(vass, Marking{"nonexistent": 1}); !errors.Is(err, ErrUnknownPlace) {
		t.Fatalf("expected ErrUnknownPlace, got %v", err)
	}
}

func TestFarkasMinimalSemipositivePAndTInvariants(t *testing.T) {
	// Multi-denomination weighted treasury conversion net:
	//   - 1 gold_vault   <-> 5 silver_vault
	//   - 2 silver_vault <-> 6 copper_vault  (ratio 1 : 3)
	// Exact minimal gcd-normalized monetary conservation P-invariant must be:
	//   15 * gold_vault + 3 * silver_vault + 1 * copper_vault == 15*2 + 3*1 + 1*0 == 33!
	treasury := NewNet("weighted-multi-asset-treasury")
	treasury.AddPlace("gold_vault", 2, 0, false)
	treasury.AddPlace("silver_vault", 1, 0, false)
	treasury.AddPlace("copper_vault", 0, 0, false)

	treasury.AddTransition("mint_silver_from_gold", map[string]int{"gold_vault": 1}, map[string]int{"silver_vault": 5}, nil)
	treasury.AddTransition("redeem_gold_from_silver", map[string]int{"silver_vault": 5}, map[string]int{"gold_vault": 1}, nil)
	treasury.AddTransition("mint_copper_from_silver", map[string]int{"silver_vault": 2}, map[string]int{"copper_vault": 6}, nil)
	treasury.AddTransition("redeem_silver_from_copper", map[string]int{"copper_vault": 6}, map[string]int{"silver_vault": 2}, nil)

	rep, err := AnalyzeStructuralInvariants(treasury)
	if err != nil {
		t.Fatalf("AnalyzeStructuralInvariants failed: %v", err)
	}
	if !rep.IsConservative || !rep.IsConsistent || !rep.ConservationVerified {
		t.Fatalf("expected conservative & consistent treasury net, got %+v", rep)
	}
	if len(rep.MinimalPInvariants) != 1 {
		t.Fatalf("expected exactly 1 minimal P-invariant, got %d: %+v", len(rep.MinimalPInvariants), rep.MinimalPInvariants)
	}
	pInv := rep.MinimalPInvariants[0]
	wantWeights := map[string]int64{
		"copper_vault": 1,
		"gold_vault":   15,
		"silver_vault": 3,
	}
	if !reflect.DeepEqual(pInv.Weights, wantWeights) || pInv.InitialTokenSum != 33 {
		t.Fatalf("expected gcd-normalized P-invariant {gold:15, silver:3, copper:1} sum=33, got %+v", pInv)
	}

	// Verify y^T M == 33 holds on EVERY reachable marking of the treasury net!
	bnd, err := CheckBoundedness(treasury)
	if err != nil || !bnd.IsBounded {
		t.Fatalf("expected conservative treasury net to be bounded: %+v, err=%v", bnd, err)
	}
	kmTree, err := BuildKarpMillerTree(treasury)
	if err != nil {
		t.Fatalf("BuildKarpMillerTree(treasury) failed: %v", err)
	}
	for _, nd := range kmTree.Nodes {
		var weightedSum int64
		for pID, w := range pInv.Weights {
			weightedSum += w * int64(nd.Marking[pID].Tokens)
		}
		if weightedSum != pInv.InitialTokenSum {
			t.Fatalf("conservation violated at node %d: got %d, want %d", nd.ID, weightedSum, pInv.InitialTokenSum)
		}
	}

	// Expect 2 minimal repeatable cycle T-invariants:
	//   1) mint_silver_from_gold + redeem_gold_from_silver
	//   2) mint_copper_from_silver + redeem_silver_from_copper
	if len(rep.MinimalTInvariants) != 2 {
		t.Fatalf("expected 2 minimal T-invariants, got %d: %+v", len(rep.MinimalTInvariants), rep.MinimalTInvariants)
	}
}

func TestCommonerSiphonTrapAndAtomicPvPSettlementCertifier(t *testing.T) {
	cert, err := CertifyAtomicSettlementPetriNet()
	if err != nil {
		t.Fatalf("CertifyAtomicSettlementPetriNet failed: %v", err)
	}
	if !cert.AllCertificatesVerified || cert.Version != "v0.2.0" {
		t.Fatalf("expected all PvP settlement certificates verified, got %+v", cert)
	}

	// 1. Atomic PvP net: Commoner Siphon-Trap holds, 5 minimal P-invariants, 2 minimal T-invariants, 0 deadlocks.
	if !cert.AtomicSiphonTrap.CommonerPropertyHolds || !cert.AtomicSiphonTrap.StructuralDeadlockFreeProven ||
		len(cert.AtomicSiphonTrap.ViolatingSiphons) != 0 {
		t.Fatalf("expected Atomic PvP Siphon-Trap property to hold: %+v", cert.AtomicSiphonTrap)
	}
	if len(cert.AtomicStructuralInvariants.MinimalPInvariants) != 5 ||
		len(cert.AtomicStructuralInvariants.MinimalTInvariants) != 2 {
		t.Fatalf("unexpected Atomic PvP P/T invariant counts: P=%d T=%d",
			len(cert.AtomicStructuralInvariants.MinimalPInvariants),
			len(cert.AtomicStructuralInvariants.MinimalTInvariants))
	}

	// 2. Buggy split-lock net: P-invariants & T-invariants STILL hold, yet Commoner catches the drainable siphon
	//    and Explore synthesizes the 2-step deadlock firing trace!
	if !cert.BuggyStructuralInvariants.IsConservative || !cert.BuggyStructuralInvariants.IsConsistent {
		t.Fatalf("expected buggy net to still satisfy structural conservation/consistency")
	}
	if cert.BuggySiphonTrap.CommonerPropertyHolds || len(cert.BuggySiphonTrap.ViolatingSiphons) == 0 {
		t.Fatalf("expected Commoner Siphon-Trap violation on buggy split-lock net: %+v", cert.BuggySiphonTrap)
	}
	if !cert.BuggyDeadlockTraceVerified || len(cert.BuggyDeadlockTrace) != 2 {
		t.Fatalf("expected verified 2-step deadlock firing trace on buggy net, got trace=%v verified=%v",
			cert.BuggyDeadlockTrace, cert.BuggyDeadlockTraceVerified)
	}
	if cert.BuggyDeadlockMarking["alice_locked_x"] != 1 || cert.BuggyDeadlockMarking["bob_locked_y"] != 1 {
		t.Fatalf("unexpected deadlock marking: %+v", cert.BuggyDeadlockMarking)
	}

	// 3. Concurrent safety under -race.
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			vass := buildUnboundedProducerBufferVASS()
			cov, e := DecideCoverability(vass, Marking{"raw_buffer": 20, "settled_audit": 5})
			if e != nil {
				errCh <- e
				return
			}
			if !cov.Coverable || !cov.WitnessVerified {
				errCh <- errors.New("concurrent coverability mismatch")
				return
			}
			c, e := CertifyAtomicSettlementPetriNet()
			if e != nil {
				errCh <- e
				return
			}
			if !c.AllCertificatesVerified {
				errCh <- errors.New("concurrent settlement certification mismatch")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent race failure: %v", e)
	}
}

func BenchmarkBuildKarpMillerTree(b *testing.B) {
	vass := buildUnboundedProducerBufferVASS()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := BuildKarpMillerTree(vass); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkComputeMinimalPInvariants(b *testing.B) {
	atomicNet := BuildAtomicPvPSettlementNet()
	buggyNet := BuildBuggySplitLockSettlementNet()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeMinimalPInvariants(atomicNet); err != nil {
			b.Fatal(err)
		}
		if _, err := ComputeMinimalTInvariants(atomicNet); err != nil {
			b.Fatal(err)
		}
		if _, err := ComputeMinimalPInvariants(buggyNet); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCertifyAtomicSettlementPetriNet(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := CertifyAtomicSettlementPetriNet(); err != nil {
			b.Fatal(err)
		}
	}
}
