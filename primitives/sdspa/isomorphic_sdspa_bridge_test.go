package sdspa

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSdspaBrowserConfigAndRuntimeParity(t *testing.T) {
	eng, err := NewEngine(Config{
		Endpoint:      "/_sdspa",
		Version:       "v2.0.0",
		DefaultLayout: "studio",
		EnableSSE:     true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer func() { _ = eng.Shutdown(context.Background()) }()

	cfg := eng.ExportBrowserConfig("main", "sidebar", "inspector")
	if cfg.Endpoint != "/_sdspa" || cfg.Version != "v2.0.0" || cfg.SSEEndpoint != "/_sdspa/events" || len(cfg.Outlets) != 3 {
		t.Fatalf("unexpected SdspaBrowserConfig: %+v", cfg)
	}

	scriptTag, err := eng.RenderBrowserBootstrapScript("nonce-2026", "main", "sidebar")
	if err != nil {
		t.Fatalf("RenderBrowserBootstrapScript: %v", err)
	}
	if !strings.Contains(scriptTag, `nonce="nonce-2026"`) || !strings.Contains(scriptTag, `/_frontend/sdspa/index.js`) {
		t.Fatalf("unexpected scriptTag: %s", scriptTag)
	}

	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal cfg: %v", err)
	}
	var decoded SdspaBrowserConfig
	if err := json.Unmarshal(rawCfg, &decoded); err != nil {
		t.Fatalf("json.Unmarshal cfg: %v", err)
	}
	if decoded.Endpoint != "/_sdspa" || decoded.Version != "v2.0.0" || len(decoded.Outlets) != 3 {
		t.Fatalf("round-trip SdspaBrowserConfig mismatch: %+v", decoded)
	}
}
