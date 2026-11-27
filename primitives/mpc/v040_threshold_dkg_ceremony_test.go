package mpc

import "testing"

func TestThresholdDKGFeldmanDLEQAndZeroReconstructionKeyDerivation(t *testing.T) {
	coord := NewThresholdCeremonyCoordinator()
	custodians := []string{"hsm-iad-1", "hsm-fra-2", "hsm-nrt-3", "hsm-sfo-4"}
	st, shares, err := coord.StartCeremony("cer_vault_01", 3, custodians, "unseal-epoch-42")
	if err != nil {
		t.Fatalf("StartCeremony failed: %v", err)
	}
	if st.Threshold != 3 || st.TotalCustodians != 4 || len(shares) != 4 {
		t.Fatalf("unexpected ceremony setup: %+v", st)
	}
	for _, c := range st.Custodians {
		if !c.FeldmanValid || !VerifyFeldmanShare(c.Index, c.PublicShare, st.FeldmanCommitments) {
			t.Fatalf("Feldman VSS share invalid for custodian %s", c.CustodianID)
		}
	}

	// Submit 2 partials (< threshold 3) -> quorum not yet reached
	for _, idx := range []int{0, 2} {
		part, err := ProducePartialEvaluation(shares[idx], st.ChallengeTag)
		if err != nil {
			t.Fatalf("ProducePartialEvaluation(%d): %v", idx, err)
		}
		cur, keyHex, err := coord.SubmitPartial(part)
		if err != nil {
			t.Fatalf("SubmitPartial(%d): %v", idx, err)
		}
		if cur.QuorumReached || keyHex != "" {
			t.Fatalf("expected quorum not yet reached at 2/3 shares")
		}
	}

	// Forged DLEQ response must be rejected!
	forged, _ := ProducePartialEvaluation(shares[3], st.ChallengeTag)
	forged.ResponseHex = "01020304"
	if _, _, err := coord.SubmitPartial(forged); err == nil {
		t.Fatalf("expected forged DLEQ partial evaluation to be rejected")
	}

	// Submit 3rd valid partial -> Lagrange in the group derives root key!
	part3, err := ProducePartialEvaluation(shares[3], st.ChallengeTag)
	if err != nil {
		t.Fatalf("ProducePartialEvaluation(3): %v", err)
	}
	finalSt, keyA, err := coord.SubmitPartial(part3)
	if err != nil || !finalSt.QuorumReached || keyA == "" || finalSt.DerivedKeyFingerprint == "" {
		t.Fatalf("expected 3-of-4 threshold ceremony completion, got err=%v st=%+v", err, finalSt)
	}

	// Verify subset independence: subset {1, 2, 3} must derive the EXACT same root key as {1, 3, 4}!
	coord2 := NewThresholdCeremonyCoordinator()
	coord2.ceremonies["cer_subset_check"] = &dkgCeremonySlot{
		id:                 "cer_vault_01",
		threshold:          3,
		total:              4,
		challengeTag:       st.ChallengeTag,
		masterPub:          st.MasterPublicKey,
		feldmanCommitments: st.FeldmanCommitments,
		custodians:         st.Custodians,
		partials:           make(map[int]PartialCeremonyShare),
	}
	// Map under cer_vault_01 on coord2 to test {0, 1, 2}
	coord2.ceremonies["cer_vault_01"] = coord2.ceremonies["cer_subset_check"]
	var keyB string
	for _, idx := range []int{0, 1, 2} {
		p, _ := ProducePartialEvaluation(shares[idx], st.ChallengeTag)
		_, keyB, err = coord2.SubmitPartial(p)
		if err != nil {
			t.Fatalf("coord2 SubmitPartial(%d): %v", idx, err)
		}
	}
	if keyA != keyB {
		t.Fatalf("Lagrange subset mismatch: subset {1,3,4}=%s vs {1,2,3}=%s", keyA, keyB)
	}
}
