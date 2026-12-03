package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/eventsource"
)

func TestEventSourceCLI(t *testing.T) {
	var outBuf, errBuf bytes.Buffer
	if code := Run([]string{"eventsource", "--self-test", "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("rawgo eventsource --self-test --json failed (%d): %s", code, errBuf.String())
	}
	var rep map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, outBuf.String())
	}
	if rep["ok"] != true || rep["crypto_shredding_intact"] != true {
		t.Fatalf("unexpected self-test report: %+v", rep)
	}

	dir := t.TempDir()
	vault, _ := eventsource.NewCryptoShreddingVault(filepath.Join(dir, "keys.json"))
	st, err := eventsource.OpenDurableEventStore(dir, eventsource.DurableEventStoreConfig{
		SyncEveryAppend: true,
		CryptoVault:     vault,
	})
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := vault.SealPayload("subj_cli", []string{"email"}, map[string]any{"email": "cli@example.com"})
	_, _ = st.Append("s1", 0, eventsource.DomainEvent{EventType: "Created", SubjectID: "subj_cli", Payload: sealed})
	_ = st.Close()

	outBuf.Reset()
	errBuf.Reset()
	if code := Run([]string{"eventsource", "shred", "--dir", dir, "--subject", "subj_cli"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("eventsource shred failed (%d): %s", code, errBuf.String())
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := Run([]string{"eventsource", "verify", "--dir", dir, "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("eventsource verify failed (%d): %s", code, errBuf.String())
	}
}
