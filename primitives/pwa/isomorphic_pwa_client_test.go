package pwa

import (
	"encoding/json"
	"os"
	"os/exec"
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

	rawCfg, err := json.Marshal(clientCfg)
	if err != nil {
		t.Fatalf("json.Marshal clientCfg: %v", err)
	}

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not in PATH")
	}
	if _, err := os.Stat("../../frontend/pwa/PwaClient.js"); err != nil {
		t.Skip("sibling ../../frontend not present in standalone isolated checkout; pure-Go PWA client config verified")
	}

	script := `
import { PwaClient, createPwaClient } from '../../frontend/pwa/PwaClient.js';

const cfg = JSON.parse(process.argv[1]);

const workerObj = {
  state: 'activated',
  scriptURL: cfg.origin + cfg.workerURL,
  postMessage(message, transfer) {
    const port = transfer[0];
    setTimeout(() => {
      port.postMessage({
        protocol: 'rawnode-pwa-v1',
        ok: true,
        requestId: message.requestId,
        registrationId: cfg.registrationId,
        generationId: cfg.generationId,
        payload: {
          operation: message.operation,
          cachedEntries: 12,
        },
      });
    }, 5);
  },
  addEventListener() {},
  removeEventListener() {},
};

const mockRegistration = {
  scope: cfg.origin + cfg.scope,
  active: workerObj,
  waiting: null,
  installing: null,
  addEventListener() {},
  removeEventListener() {},
  async update() {},
  async unregister() { return true; },
};

const mockEnv = {
  isSecureContext: true,
  location: { origin: cfg.origin },
  navigator: {
    serviceWorker: {
      controller: workerObj,
      async getRegistrations() { return []; },
      async register() { return mockRegistration; },
      addEventListener() {},
      removeEventListener() {},
    },
  },
  addEventListener() {},
  removeEventListener() {},
};

const client = createPwaClient(cfg, { environment: mockEnv });
const snap = await client.start({ confirmOwnership: true });
if (snap.state !== 'registered' || !snap.controlled) {
  throw new Error('unexpected PwaClient snapshot: ' + JSON.stringify(snap));
}

const statusReply = await client.requestStatus({ target: 'active' });
if (statusReply.cachedEntries !== 12 || statusReply.operation !== 'status') {
  throw new Error('unexpected statusReply: ' + JSON.stringify(statusReply));
}

client.dispose();
`
	cmd := exec.Command("node", "--input-type=module", "-e", script, string(rawCfg))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Node PwaClient verification failed: %v\nOutput: %s", err, string(out))
	}
}
