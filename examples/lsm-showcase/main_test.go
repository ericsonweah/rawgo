package main

import "testing"

func TestLSMShowcase(t *testing.T) {
	st, count, err := runLSMShowcase(t.TempDir())
	if err != nil {
		t.Fatalf("runLSMShowcase: %v", err)
	}
	if st.CompactionsTotal == 0 || count != 10 {
		t.Fatalf("expected compactions > 0 and count=10, got st=%+v count=%d", st, count)
	}
}
