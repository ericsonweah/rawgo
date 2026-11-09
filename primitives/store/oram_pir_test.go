package store

import "testing"

func TestObliviousStoreVaultPIRAndSSEInStore(t *testing.T) {
	v := NewObliviousStoreVault([]byte("master-key-32-bytes-0123456789ab"), []string{
		"patient-record-alpha",
		"patient-record-bravo",
		"patient-record-charlie",
	})
	v.IndexDocumentKeyword("diagnosis:hypertension", "doc-bravo")
	res := v.RetrievePrivateRecordAndSSE(1, "diagnosis:hypertension")
	if res.RecoveredBlock != "patient-record-bravo" || len(res.SSEMatchedDocs) != 1 || res.SSEMatchedDocs[0] != "doc-bravo" {
		t.Fatalf("unexpected ObliviousPIRResult: %+v", res)
	}
}
