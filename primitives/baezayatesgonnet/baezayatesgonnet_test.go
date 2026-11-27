package baezayatesgonnet_test

import (
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/baezayatesgonnet"
)

func TestBaezaYatesGonnetPresetsAndZeroAlloc(t *testing.T) {
	clean, err := baezayatesgonnet.CertifyBaezaYatesGonnet(
		baezayatesgonnet.PresetBaezaYatesGonnetSpec("clean_baezayates_shiftor_bitap", "test-clean-609"),
	)
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if !clean.GateBaezaYatesSafe || clean.Verdict != "BAEZA_YATES_GONNET_VERIFIED" || !clean.OracleAgreementOK || clean.PrimitiveOrdinal != 609 {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warn, err := baezayatesgonnet.CertifyBaezaYatesGonnet(
		baezayatesgonnet.PresetBaezaYatesGonnetSpec("drift_baezayates_kmismatch_warn", "test-warn-609"),
	)
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warn.GateBaezaYatesSafe || warn.Verdict != "BAEZA_YATES_GONNET_ADVISORY_WARN" || warn.WarnMatches < 1 || warn.ApproximateMatches < 1 {
		t.Fatalf("unexpected warn report: %+v", warn)
	}

	breach, err := baezayatesgonnet.CertifyBaezaYatesGonnet(
		baezayatesgonnet.PresetBaezaYatesGonnetSpec("breach_baezayates_preload_critical", "test-breach-609"),
	)
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.GateBaezaYatesSafe || breach.Verdict != "BAEZA_YATES_GONNET_CRITICAL_BREACH" || breach.CriticalMatches < 2 {
		t.Fatalf("unexpected breach report: %+v", breach)
	}

	// Verify 0 heap allocations during ScanZeroAlloc across exact + k-mismatch rules!
	spec := baezayatesgonnet.PresetBaezaYatesGonnetSpec("breach_baezayates_preload_critical", "alloc-check")
	auto, err := baezayatesgonnet.Compile(spec.Rules)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	payload := []byte(spec.Streams[0].Payload)
	allocs := testing.AllocsPerRun(100, func() {
		m, _ := auto.ScanZeroAlloc(payload, nil)
		if m < 2 {
			t.Fatalf("expected >= 2 matches, got %d", m)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations in ScanZeroAlloc, got %v", allocs)
	}
}

func TestBaezaYatesGonnetRandomizedOracleAgreement(t *testing.T) {
	rng := rand.New(rand.NewSource(6091992))
	alpha := []byte("abcd")

	for trial := 0; trial < 350; trial++ {
		numRules := 1 + rng.Intn(5)
		rules := make([]baezayatesgonnet.Rule, numRules)
		for r := 0; r < numRules; r++ {
			m := 2 + rng.Intn(28)
			pat := make([]byte, m)
			for i := range pat {
				pat[i] = alpha[rng.Intn(len(alpha))]
			}
			maxK := rng.Intn(min(4, m))
			rules[r] = baezayatesgonnet.Rule{
				ID:            string(rune('A' + r)),
				Pattern:       string(pat),
				MaxMismatches: maxK,
				Severity:      "warn",
			}
		}
		textLen := 1 + rng.Intn(180)
		text := make([]byte, textLen)
		for i := range text {
			text[i] = alpha[rng.Intn(len(alpha))]
		}

		auto, err := baezayatesgonnet.Compile(rules)
		if err != nil {
			t.Fatalf("trial %d Compile: %v", trial, err)
		}
		got, _ := auto.Scan(text)
		want := baezayatesgonnet.BruteForceOracle(rules, text)
		if len(got) != len(want) {
			t.Fatalf("trial %d match count mismatch: got=%d want=%d", trial, len(got), len(want))
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("trial %d idx %d mismatch: got=%+v want=%+v", trial, i, got[i], want[i])
			}
		}
	}
}
