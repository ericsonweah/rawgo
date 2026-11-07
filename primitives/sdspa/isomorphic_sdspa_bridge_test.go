package sdspa

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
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

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not in PATH")
	}
	if _, err := os.Stat("../../frontend/sdspa/index.js"); err != nil {
		t.Skip("sibling ../../frontend not present in standalone isolated checkout; pure-Go SDSPA config & script verified")
	}

	script := `
import { SdspaRuntime, bootSdspa } from '../../frontend/sdspa/index.js';

const cfg = JSON.parse(process.argv[1]);
globalThis.__RAWGO_SDSPA_CONFIG__ = cfg;

const events = [];
const mockDoc = {
  dispatchEvent(ev) {
    events.push({ type: ev.type, detail: ev.detail });
    return true;
  },
};

const rt = await bootSdspa({ document: mockDoc });
const snap1 = rt.snapshot();
if (!snap1.started || snap1.config.version !== 'v2.0.0' || globalThis.RawGo.sdspa !== rt) {
  throw new Error('unexpected initial SdspaRuntime snapshot: ' + JSON.stringify(snap1));
}

const navOk = await rt.navigate('/studio/articles/42', { outlet: 'main' });
if (!navOk || rt.currentUrl !== '/studio/articles/42') {
  throw new Error('unexpected navigation result');
}
if (events.map(e => e.type).join(',') !== 'sdspa:navigation:ready,sdspa:page:leaving,sdspa:dom:committed') {
  throw new Error('unexpected lifecycle events: ' + JSON.stringify(events));
}
`
	cmd := exec.Command("node", "--input-type=module", "-e", script, string(rawCfg))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Node SdspaRuntime verification failed: %v\nOutput: %s", err, string(out))
	}
}
