package ledger

import "testing"

func TestConfidentialTransferAuditorInLedger(t *testing.T) {
	auditor, err := NewConfidentialTransferAuditor(8)
	if err != nil {
		t.Fatalf("NewConfidentialTransferAuditor failed: %v", err)
	}
	rcpt, err := auditor.ProveAmountInRange(215, 77)
	if err != nil {
		t.Fatalf("ProveAmountInRange failed: %v", err)
	}
	if !auditor.VerifyAmountInRange(rcpt) {
		t.Fatalf("expected valid ConfidentialRangeReceipt to verify")
	}
	if _, err := auditor.ProveAmountInRange(512, 77); err == nil {
		t.Fatalf("expected amount 512 >= 256 to fail")
	}
}
