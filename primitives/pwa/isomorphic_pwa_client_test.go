package pwa

import (
	"encoding/json"
	"testing"
)

func TestPwaClientConfigAndMessageChannelParity(t *testing.T) {
	eng, err := NewEngine(Config{
		Namespace:  "rawgo-studio-pwa",
		AppVersion: "v1.0.0",
		Manifest: Manifest{
			Name:      "RawGo Isomorphic Studio",
			ShortName: "Studio",
		},
		ServiceWorker: ServiceWorkerConfig{
			Enabled:          true,
			ActivationPolicy: ActivationPrompt,
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	clientCfg, err := eng.ExportPwaClientConfig("https://studio.rawgo.dev", "tenant-1")
	if err != nil {
		t.Fatalf("ExportPwaClientConfig: %v", err)
	}
	if len(clientCfg.RegistrationID) != 64 || len(clientCfg.GenerationID) != 64 {
		t.Fatalf("expected 64-hex registrationId and generationId, got: %+v", clientCfg)
	}
	if clientCfg.Origin != "https://studio.rawgo.dev" || clientCfg.WorkerURL == "" || clientCfg.Scope == "" {
		t.Fatalf("unexpected clientCfg fields: %+v", clientCfg)
	}

	otherTenantCfg, err := eng.ExportPwaClientConfig("https://studio.rawgo.dev", "tenant-2")
	if err != nil {
		t.Fatalf("ExportPwaClientConfig(tenant-2): %v", err)
	}
	if otherTenantCfg.OwnerID != "tenant-2" || clientCfg.OwnerID != "tenant-1" {
		t.Fatalf("expected distinct ownerId across tenants: %q vs %q", clientCfg.OwnerID, otherTenantCfg.OwnerID)
	}

	reply, err := BuildPwaWorkerReply(clientCfg, PwaWorkerMessage{
		Protocol:       PwaClientProtocolMagic,
		RequestID:      "req_status_1",
		RegistrationID: clientCfg.RegistrationID,
		GenerationID:   clientCfg.GenerationID,
		Operation:      "status",
	}, map[string]any{"cachedEntries": 12})
	if err != nil || !reply.OK || reply.RequestID != "req_status_1" {
		t.Fatalf("BuildPwaWorkerReply failed: reply=%+v err=%v", reply, err)
	}

	rawCfg, err := json.Marshal(clientCfg)
	if err != nil {
		t.Fatalf("json.Marshal clientCfg: %v", err)
	}
	var decoded PwaClientConfig
	if err := json.Unmarshal(rawCfg, &decoded); err != nil {
		t.Fatalf("json.Unmarshal clientCfg: %v", err)
	}
	if decoded.RegistrationID != clientCfg.RegistrationID || decoded.GenerationID != clientCfg.GenerationID {
		t.Fatalf("round-trip PwaClientConfig mismatch: %+v", decoded)
	}
}
