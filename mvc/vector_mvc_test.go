package mvc

import (
	"context"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestMVCVectorAndHybridRAGIntegration(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := New(Options{Config: cfg, EnablePersistentVectors: true, EnablePersistentSearch: true})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer app.Shutdown(context.Background())

	ctx := context.Background()
	if err := app.IndexHybridDocument(ctx, "runbook-passkeys", "FIDO2 WebAuthn Passkeys Guide", "Configure discoverable credentials and COSE ES256 verification.", map[string]string{"category": "security"}); err != nil {
		t.Fatalf("IndexHybridDocument 1 failed: %v", err)
	}
	if err := app.IndexHybridDocument(ctx, "runbook-wal", "CRC32 WAL Recovery", "Truncate torn tail frames and compact segments atomically.", map[string]string{"category": "storage"}); err != nil {
		t.Fatalf("IndexHybridDocument 2 failed: %v", err)
	}

	ragRes, err := app.HybridSearchRAG(ctx, "passkeys discoverable ES256", 2)
	if err != nil {
		t.Fatalf("HybridSearchRAG failed: %v", err)
	}
	if len(ragRes.Hits) == 0 || ragRes.Hits[0].ID != "runbook-passkeys" {
		t.Fatalf("expected top RRF hit runbook-passkeys, got %+v", ragRes.Hits)
	}
	if ragRes.Hits[0].BM25Rank == 0 || ragRes.Hits[0].VectorRank == 0 {
		t.Fatalf("expected both BM25Rank and VectorRank populated on top RRF hit: %+v", ragRes.Hits[0])
	}
	if ragRes.Answer == "" {
		t.Fatalf("expected non-empty AI synthesized answer, got %+v", ragRes)
	}
}
