package security

import "testing"

func TestScanPayloadAhoCorasickSignatures(t *testing.T) {
	sigs := []string{"UNION SELECT", "<script>", "../etc/passwd", "SELECT"}
	rep, err := ScanPayloadAhoCorasickSignatures(sigs, "id=1 UNION SELECT * FROM users")
	if err != nil {
		t.Fatalf("ScanPayloadAhoCorasickSignatures failed: %v", err)
	}
	// Overlapping "UNION SELECT" and suffix "SELECT" must both be detected at the same end position!
	if !rep.Blocked || rep.TotalHits != 2 || rep.SignatureHits["UNION SELECT"] != 1 || rep.SignatureHits["SELECT"] != 1 {
		t.Fatalf("expected 2 overlapping signature hits, got %+v", rep)
	}
}
