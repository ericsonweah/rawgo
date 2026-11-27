package waf

import "testing"

func TestAhoCorasickThreatScannerInWAF(t *testing.T) {
	scanner := NewAhoCorasickThreatScanner(map[string]AttackCategory{
		"xp_cmdshell": CategorySQLi,
	})
	hits := scanner.ScanPayload("GET /item?id=1 UNION SELECT * FROM users; <script>alert(1)</script> ../../etc/passwd")
	if len(hits) < 3 {
		t.Fatalf("expected at least 3 threat hits, got %+v", hits)
	}
}
