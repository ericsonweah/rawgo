package sessiontype

import "testing"

func TestGirardLinearLogicValidSagaAndNoWeakeningNoContraction(t *testing.T) {
	escrow := LinearAtom("EscrowHold")
	inventory := LinearAtom("InventoryLock")
	settled := LinearAtom("SettledOrder")
	compensated := LinearAtom("CompensatedEscrow")

	// 1. Valid linear settlement saga:
	//   EscrowHold, InventoryLock, (EscrowHold * InventoryLock) -o SettledOrder |- SettledOrder
	resValid := ProveLinearSequent(LinearSequentRequest{
		Linear: []LinearProp{
			escrow,
			inventory,
			LinearLolli(LinearTensor(escrow, inventory), settled),
		},
		Goal: settled,
	})
	if !resValid.Provable || resValid.Proof == nil {
		t.Fatalf("expected valid linear settlement sequent to be provable, got %+v", resValid)
	}

	// 2. Valid additive choice (&) compensation capability:
	//   EscrowHold, EscrowHold -o (SettledOrder & CompensatedEscrow) |- CompensatedEscrow
	resComp := ProveLinearSequent(LinearSequentRequest{
		Linear: []LinearProp{
			escrow,
			LinearLolli(escrow, LinearWith(settled, compensated)),
		},
		Goal: compensated,
	})
	if !resComp.Provable {
		t.Fatalf("expected additive choice compensation sequent to be provable, got %+v", resComp)
	}

	// 3. Structural WEAKENING violation (Resource Leak):
	//   EscrowHold, InventoryLock |- EscrowHold   (InventoryLock leaked!)
	resLeak := ProveLinearSequent(LinearSequentRequest{
		Linear: []LinearProp{escrow, inventory},
		Goal:   escrow,
	})
	if resLeak.Provable || resLeak.ViolationKind != "weakening_resource_leak" {
		t.Fatalf("expected weakening_resource_leak rejection, got %+v", resLeak)
	}

	// 4. Structural CONTRACTION violation (Double-Spend):
	//   EscrowHold |- EscrowHold * EscrowHold   (single EscrowHold spent twice!)
	resDoubleSpend := ProveLinearSequent(LinearSequentRequest{
		Linear: []LinearProp{escrow},
		Goal:   LinearTensor(escrow, escrow),
	})
	if resDoubleSpend.Provable || resDoubleSpend.ViolationKind != "contraction_double_spend" {
		t.Fatalf("expected contraction_double_spend rejection, got %+v", resDoubleSpend)
	}

	// 5. Exponential Modality (!A): explicitly promoted persistent fact !AuditPolicy
	// MAY be used 0 times (weakening) or 2 times (contraction), while linear EscrowHold is used once!
	auditPolicy := LinearAtom("AuditPolicy")
	resBang := ProveLinearSequent(LinearSequentRequest{
		Linear: []LinearProp{
			LinearBang(auditPolicy),
			escrow,
		},
		Goal: LinearTensor(escrow, LinearTensor(auditPolicy, auditPolicy)),
	})
	if !resBang.Provable {
		t.Fatalf("expected !AuditPolicy exponential duplication with linear EscrowHold to succeed, got %+v", resBang)
	}

	// 6. Invalid Promotion (!R) with non-empty linear context: EscrowHold |- !EscrowHold MUST FAIL!
	resBadPromo := ProveLinearSequent(LinearSequentRequest{
		Linear: []LinearProp{escrow},
		Goal:   LinearBang(escrow),
	})
	if resBadPromo.Provable {
		t.Fatalf("expected EscrowHold |- !EscrowHold to fail promotion (!R requires empty linear context)")
	}
}

func TestMultipartyChoreographyMergeabilityAndDeadlockDetection(t *testing.T) {
	// 1. Valid 3-party Buyer-Seller-EscrowBank choreography with HYC third-role branch mergeability
	g := BuildThreePartyEscrowSagaChoreography()
	rep, err := VerifyMultipartyChoreography(g)
	if err != nil {
		t.Fatalf("VerifyMultipartyChoreography failed: %v", err)
	}
	if !rep.Projectable || !rep.DeadlockFree || rep.TerminalStates != 1 || rep.ReachableStates < 5 {
		t.Fatalf("expected projectable deadlock-free 3-party choreography reaching unique (end,end,end) sink across >=5 states, got %+v", rep)
	}

	// 2. Choice-blindness choreography: EscrowBank fails to notify Seller in InsufficientCollateral branch!
	brokenChoice := &GlobalType{
		Kind: GlobalChoice,
		From: "EscrowBank",
		To:   "Buyer",
		Branches: map[string]*GlobalType{
			"FundsLocked": {
				Kind:    GlobalMessage,
				From:    "Seller",
				To:      "Buyer",
				Label:   "DeliverAsset",
				Payload: "AssetTitle",
				Next:    &GlobalType{Kind: GlobalEnd},
			},
			"InsufficientCollateral": {
				Kind: GlobalEnd, // Seller never informed!
			},
		},
	}
	if _, err := VerifyMultipartyChoreography(brokenChoice); err == nil {
		t.Fatalf("expected choice-blindness unmergeable choreography to be rejected statically")
	}

	// 3. Cross-wait deadlock detection in hand-written local endpoints:
	// Alice waits to receive from Bob while Bob waits to receive from Alice!
	deadlockRep := VerifyMultipartyLocalSystem(map[string]*SessionType{
		"Alice": Recv("Bob", "Ping", "Unit", End()),
		"Bob":   Recv("Alice", "Pong", "Unit", End()),
	})
	if deadlockRep.DeadlockFree || deadlockRep.DeadlockedStateDesc == "" {
		t.Fatalf("expected cyclic recv-recv deadlock to be detected, got %+v", deadlockRep)
	}
}

func BenchmarkProveLinearSequentAndMultiparty(b *testing.B) {
	escrow := LinearAtom("EscrowToken")
	settled := LinearAtom("SettledReceipt")
	choreo := BuildThreePartyEscrowSagaChoreography()
	req := LinearSequentRequest{
		Linear: []LinearProp{escrow, LinearLolli(escrow, settled)},
		Goal:   settled,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := ProveLinearSequent(req)
		if !res.Provable {
			b.Fatal("expected provable")
		}
		rep, err := VerifyMultipartyChoreography(choreo)
		if err != nil || !rep.DeadlockFree {
			b.Fatal("expected deadlock-free choreography")
		}
	}
}
