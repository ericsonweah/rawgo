package rawsql

import (
	"errors"
	"strings"
	"testing"
)

func TestGeoResidencyQueryGuardCompilationAndEnforcement(t *testing.T) {
	guard := NewGeoResidencyQueryGuard()
	guard.PinTableZone("eu_patients", "EU-ONLY")

	// 1. Valid EU-ONLY compilation succeeds and embeds zone + min_lsn comment
	compiled, err := guard.CompileSovereignSQL("eu_patients", "EU-ONLY", 88, "SELECT id, diagnosis FROM eu_patients WHERE id = ?")
	if err != nil {
		t.Fatalf("CompileSovereignSQL(EU-ONLY) failed: %v", err)
	}
	if !strings.Contains(compiled, "zone=EU-ONLY min_lsn=88") {
		t.Fatalf("expected residency and LSN fence in compiled SQL, got %s", compiled)
	}

	// 2. Cross-zone US-ONLY compilation against EU-ONLY table must fail closed
	if _, err := guard.CompileSovereignSQL("eu_patients", "US-ONLY", 88, "SELECT id FROM eu_patients"); !errors.Is(err, ErrSQLResidencyViolation) {
		t.Fatalf("expected ErrSQLResidencyViolation, got %v", err)
	}
}
