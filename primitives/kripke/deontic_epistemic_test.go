package kripke

import "testing"

func TestChisholmContraryToDutyAndKDDeonticGuard(t *testing.T) {
	// 1. Verify Chisholm's Contrary-to-Duty Paradox holds consistently without explosion under ranked KD/Hansson semantics
	chisholmRes, err := CheckDeonticKD(BuildChisholmCTDBenchmark())
	if err != nil {
		t.Fatalf("CheckDeonticKD Chisholm CTD: %v", err)
	}
	if !chisholmRes.AxiomDSerialVerified || !chisholmRes.AllDualitiesVerified || !chisholmRes.AllPropertiesHold {
		t.Fatalf("expected Chisholm CTD benchmark to satisfy Axiom D, dualities, and all 4 norms, got %+v", chisholmRes)
	}

	// 2. Test CheckDeonticActionGuard blocking an unauthorized/sanctioned wire transfer and prescribing CTD escalation
	rules := []DeonticNormRule{
		{
			ID:             "forbid_sanctioned_counterparty",
			Kind:           "forbid",
			ConditionAtoms: []string{"action:wire_transfer"},
			TargetAtom:     "counterparty:sanctioned",
			Description:    "Wire transfers to sanctioned counterparties are strictly forbidden",
		},
		{
			ID:             "oblige_dual_signoff_over_threshold",
			Kind:           "oblige_prereq",
			ConditionAtoms: []string{"action:wire_transfer", "amount:high_value"},
			TargetAtom:     "approval:dual_officer",
			Description:    "High-value wire transfers require dual officer signoff",
		},
		{
			ID:             "ctd_compliance_escalation",
			Kind:           "contrary_to_duty",
			ConditionAtoms: []string{"action:wire_transfer", "counterparty:sanctioned"},
			TargetAtom:     "audit:file_sar_alert",
		},
	}

	blockedVerdict, err := CheckDeonticActionGuard(
		rules,
		[]string{"amount:high_value", "counterparty:sanctioned"},
		[]string{"action:wire_transfer"},
	)
	if err != nil {
		t.Fatalf("CheckDeonticActionGuard blocked: %v", err)
	}
	if blockedVerdict.Allowed || !blockedVerdict.AxiomDSerialVerified || !blockedVerdict.DualityVerified || blockedVerdict.ConflictCertificate == nil {
		t.Fatalf("expected fail-closed deontic block with verified KD certificate, got %+v", blockedVerdict)
	}
	if len(blockedVerdict.ConflictCertificate.MissingPrerequisites) != 1 ||
		len(blockedVerdict.ConflictCertificate.ForbiddenAtomsTriggered) != 1 ||
		len(blockedVerdict.ConflictCertificate.ReparationalObligations) != 1 {
		t.Fatalf("unexpected conflict certificate details: %+v", blockedVerdict.ConflictCertificate)
	}

	// Repair: non-sanctioned counterparty + dual_officer approval => Allowed!
	allowedVerdict, err := CheckDeonticActionGuard(
		rules,
		[]string{"amount:high_value", "approval:dual_officer"},
		[]string{"action:wire_transfer"},
	)
	if err != nil {
		t.Fatalf("CheckDeonticActionGuard allowed: %v", err)
	}
	if !allowedVerdict.Allowed || !allowedVerdict.AxiomDSerialVerified || !allowedVerdict.DualityVerified {
		t.Fatalf("expected deontic approval after repair, got %+v", allowedVerdict)
	}
}

func TestMuddyChildrenS5AndPublicAnnouncementLogic(t *testing.T) {
	// 4 children, 3 muddy foreheads => requires Father's announcement + 2 rounds of mutual ignorance announcements!
	req := BuildMuddyChildrenPALBenchmark(4, 3)
	res, err := CheckEpistemicS5(req)
	if err != nil {
		t.Fatalf("CheckEpistemicS5 Muddy Children (4,3): %v", err)
	}
	if !res.S5EquivalenceVerified || !res.AllPropertiesHold {
		t.Fatalf("expected S5 equivalence and all PAL Muddy Children theorems to hold, got %+v", res)
	}

	// Verify 1 fewer round of ignorance announcement (only 1 round instead of 2 for k=3) is NOT enough for knowledge!
	prematureGoal := EAnnounce(
		*req.Properties[2].Formula.Left, // atLeastOne
		EAnnounce(
			*req.Properties[2].Formula.Right.Left, // 1 round of nobodyKnows
			EKnows("a1", EAtom("m1")),
		),
	)
	prematureReq := req
	prematureReq.Properties = []NamedEpistemicProperty{
		{Name: "premature_round_2_for_3_muddy", Formula: prematureGoal},
	}
	premRes, err := CheckEpistemicS5(prematureReq)
	if err != nil {
		t.Fatalf("CheckEpistemicS5 premature round: %v", err)
	}
	if premRes.AllPropertiesHold {
		t.Fatalf("expected k=3 muddy children NOT to know at round 2 (needs 3 rounds), got %+v", premRes)
	}
}

func BenchmarkCheckEpistemicS5MuddyChildren(b *testing.B) {
	req := BuildMuddyChildrenPALBenchmark(4, 3)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res, err := CheckEpistemicS5(req)
		if err != nil || !res.AllPropertiesHold {
			b.Fatalf("unexpected result: %+v err=%v", res, err)
		}
	}
}
