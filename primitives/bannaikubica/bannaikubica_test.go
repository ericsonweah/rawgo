package bannaikubica_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bannaikubica"
)

func TestAllBinaryWordsAndFibonacciLyndonTreeRunsTheorem(t *testing.T) {
	tested := 0
	for n := 2; n <= 11; n++ {
		total := 1 << uint(n)
		buf := make([]byte, n)
		for mask := 0; mask < total; mask++ {
			for k := 0; k < n; k++ {
				if (mask>>uint(k))&1 == 1 {
					buf[k] = 'b'
				} else {
					buf[k] = 'a'
				}
			}
			tested++
			cert := bannaikubica.CertifyString(string(buf))
			if !cert.RunsLessThanNHolds || !cert.SumExponentsBelow3NHolds || !cert.StandardFactorizationAllOK || !cert.EveryRunHasLRootWitnessOK || !cert.OracleExactMatchOK {
				t.Fatalf("word %q failed Bannai et al. Lyndon-tree invariants: %+v", string(buf), cert)
			}
		}
	}
	if tested != 4092 {
		t.Fatalf("expected 4092 binary words, tested %d", tested)
	}

	// Fibonacci words (dense maximal runs benchmark)
	fPrev, fCur := "b", "a"
	for step := 0; step < 8; step++ {
		fPrev, fCur = fCur, fCur+fPrev
		cert := bannaikubica.CertifyString(fCur)
		if !cert.RunsLessThanNHolds || !cert.StandardFactorizationAllOK || !cert.EveryRunHasLRootWitnessOK || !cert.OracleExactMatchOK {
			t.Fatalf("Fibonacci step %d (len=%d) failed: %+v", step, len(fCur), cert)
		}
	}
}

func TestPresetsAndVerdicts(t *testing.T) {
	clean, err := bannaikubica.ScanBannaiKubica(bannaikubica.PresetBannaiKubicaSpec("clean_lyndon_tree_runs_traces", "clean-563"))
	if err != nil || clean.Verdict != "PASS" || !clean.GateBannaiKubicaSafe || clean.PrimitiveOrdinal != 563 || clean.TotalMaximalRunsCount != 0 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	warn, err := bannaikubica.ScanBannaiKubica(bannaikubica.PresetBannaiKubicaSpec("warn_lyndon_tree_retry_oscillation", "warn-563"))
	if err != nil || warn.Verdict != "WARN_BANNAIKUBICA_LYNDON_DRIFT" || !warn.GateBannaiKubicaSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	storm, err := bannaikubica.ScanBannaiKubica(bannaikubica.PresetBannaiKubicaSpec("storm_lyndon_tree_run_cascade", "storm-563"))
	if err != nil || storm.Verdict != "BLOCK_BANNAIKUBICA_LYNDON_STORM" || storm.GateBannaiKubicaSafe {
		t.Fatalf("unexpected storm report: %+v err=%v", storm, err)
	}
}
