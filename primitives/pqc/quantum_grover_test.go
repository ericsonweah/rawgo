package pqc

import "testing"

func TestAuditGroverResistanceInPQC(t *testing.T) {
	audit := AuditGroverResistance(5, 19, 256)
	if audit.SuccessProbability < 0.99 || !audit.MeetsNISTCategory3 || audit.EffectiveGroverBits != 128.0 {
		t.Fatalf("unexpected Grover resistance audit: %+v", audit)
	}
}
