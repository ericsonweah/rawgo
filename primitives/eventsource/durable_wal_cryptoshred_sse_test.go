package eventsource

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDurableWALHashChainCryptoShreddingAndLiveSSE(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "keys.json")

	vault, err := NewCryptoShreddingVault(keyPath)
	if err != nil {
		t.Fatalf("NewCryptoShreddingVault: %v", err)
	}

	store, err := OpenDurableEventStore(dir, DurableEventStoreConfig{
		SnapshotInterval: 2,
		SyncEveryAppend:  true,
		CryptoVault:      vault,
	})
	if err != nil {
		t.Fatalf("OpenDurableEventStore: %v", err)
	}

	// 1. Append 2 events for user_42 (triggers auto-snapshot at v2 with decrypted plaintext in snapshot!)
	p1, err := vault.SealPayload("user_42", []string{"email", "ssn"}, map[string]any{
		"email": "bob@example.com",
		"ssn":   "999-00-1111",
		"tier":  "gold",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append("customer-42", ExpectedVersionEmpty,
		DomainEvent{EventType: "CustomerRegistered", SubjectID: "user_42", Payload: p1},
		DomainEvent{EventType: "TierUpgraded", SubjectID: "user_42", Payload: map[string]any{"tier": "platinum"}},
	); err != nil {
		t.Fatalf("Append: %v", err)
	}

	// Before shredding, LoadAggregateFromSnapshot returns decrypted PII + platinum tier
	preState, err := store.LoadAggregateFromSnapshot("customer-42")
	if err != nil {
		t.Fatal(err)
	}
	if preState.State["email"] != "bob@example.com" || preState.State["tier"] != "platinum" || preState.SnapshotVersion != 2 {
		t.Fatalf("unexpected pre-shred state: %+v", preState)
	}

	// 2. Simulate crash + torn WAL tail bytes, then reopen and verify recovery + intact SHA-256 hash chain!
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	walFile, err := os.OpenFile(filepath.Join(dir, "events.wal"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = walFile.Write([]byte("RESW\xde\xad\xbe\xeftorn_frame"))
	_ = walFile.Close()

	vault2, err := NewCryptoShreddingVault(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenDurableEventStore(dir, DurableEventStoreConfig{
		SnapshotInterval: 2,
		CryptoVault:      vault2,
	})
	if err != nil {
		t.Fatalf("reopen durable store: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	replayed, truncated := reopened.RecoveryStats()
	if replayed != 2 || truncated == 0 {
		t.Fatalf("expected 2 replayed events and >0 truncated torn bytes, got replayed=%d truncated=%d", replayed, truncated)
	}

	// 3. GDPR Erasure: Shred user_42 -> purges cached plaintext snapshot, masks PII, AND keeps SHA-256 hash chain 100% intact!
	if err := reopened.ShredSubjectData("user_42"); err != nil {
		t.Fatalf("ShredSubjectData: %v", err)
	}
	postState, err := reopened.LoadAggregateFromSnapshot("customer-42")
	if err != nil {
		t.Fatal(err)
	}
	if postState.State["email"] != CryptoShreddedMask || postState.State["ssn"] != CryptoShreddedMask || postState.State["tier"] != "platinum" {
		t.Fatalf("expected shredded PII with preserved non-PII tier, got %+v", postState.State)
	}

	chainRep, err := reopened.VerifyHashChain()
	if err != nil || !chainRep.Intact || chainRep.VerifiedEvents != 2 {
		t.Fatalf("expected hash chain intact after GDPR crypto-shredding, got rep=%+v err=%v", chainRep, err)
	}

	// 4. Live EventSource SSE streaming with Last-Event-ID catch-up + live push wakeup!
	srv := httptest.NewServer(reopened.SSEHandler(SSEOptions{HeartbeatInterval: time.Second}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"?stream_id=customer-42", nil)
	req.Header.Set("Last-Event-ID", "1") // skip seq 1, catch up seq 2, then receive live seq 3!
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SSE GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Publish seq 3 asynchronously once SSE client is connected
	go func() {
		time.Sleep(25 * time.Millisecond)
		_, _ = reopened.Append("customer-42", 2, DomainEvent{
			EventType: "AddressUpdated",
			Payload:   map[string]any{"city": "Denver"},
		})
	}()

	scanner := bufio.NewScanner(resp.Body)
	var seenIDs []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "id: ") {
			seenIDs = append(seenIDs, strings.TrimPrefix(line, "id: "))
			if len(seenIDs) == 2 {
				cancel()
				break
			}
		}
	}
	if len(seenIDs) != 2 || seenIDs[0] != "2" || seenIDs[1] != "3" {
		t.Fatalf("expected SSE catch-up id 2 followed by live id 3, got %v", seenIDs)
	}

	// 5. Verify tamper detection catches unauthorized in-memory mutation
	reopened.mu.Lock()
	reopened.globalLog[0].Payload["tier"] = "tampered"
	reopened.mu.Unlock()
	if _, err := reopened.VerifyHashChain(); !errors.Is(err, ErrHashChainCorrupted) {
		t.Fatalf("expected ErrHashChainCorrupted on mutated event log, got %v", err)
	}

	// 6. CLI self-test check
	var outBuf, errBuf bytes.Buffer
	if code := RunCLI([]string{"self-test", "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("RunCLI self-test failed (%d): %s", code, errBuf.String())
	}
}

func FuzzCryptoShredAndWALFrame(f *testing.F) {
	f.Add("subj_1", "alice@example.com", []byte("RESW\x00\x00\x00\x00"))
	f.Add("subj_2", "", []byte("arbitrary_corrupted_wal_bytes"))

	f.Fuzz(func(t *testing.T, subj, secretVal string, rawWAL []byte) {
		vault, _ := NewCryptoShreddingVault("")
		if strings.TrimSpace(subj) != "" {
			sealed, err := vault.SealPayload(subj, []string{"pii"}, map[string]any{"pii": secretVal, "pub": 1})
			if err == nil {
				unsealed := vault.UnsealPayload(sealed)
				if unsealed["pii"] != secretVal {
					t.Fatalf("round-trip unseal mismatch: got %v, want %q", unsealed["pii"], secretVal)
				}
				_ = vault.ShredSubject(subj)
				shredded := vault.UnsealPayload(sealed)
				if shredded["pii"] != CryptoShreddedMask {
					t.Fatalf("expected %q after shred, got %v", CryptoShreddedMask, shredded["pii"])
				}
			}
		}

		// Fuzz torn/corrupted WAL replay (must never panic)
		tmp := t.TempDir()
		_ = os.WriteFile(filepath.Join(tmp, "events.wal"), rawWAL, 0o600)
		st, err := OpenDurableEventStore(tmp, DurableEventStoreConfig{})
		if err == nil {
			_ = st.Close()
		}
	})
}

func BenchmarkDurableAppendAndCryptoShred(b *testing.B) {
	dir := b.TempDir()
	vault, _ := NewCryptoShreddingVault("")
	store, err := OpenDurableEventStore(dir, DurableEventStoreConfig{
		SyncEveryAppend: false, // buffered OS write path
		CryptoVault:     vault,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	b.Run("SealHashChainAndWALAppend", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			sealed, err := vault.SealPayload("u_bench", []string{"email"}, map[string]any{
				"email": "bench@example.com",
				"seq":   i,
			})
			if err != nil {
				b.Fatal(err)
			}
			if _, err := store.Append("bench-stream", ExpectedVersionAny, DomainEvent{
				EventType: "BenchEvent",
				SubjectID: "u_bench",
				Payload:   sealed,
			}); err != nil {
				b.Fatal(err)
			}
		}
	})
}
