package rawws

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"
)

func TestClientWSManifestAndRawSocketClientParity(t *testing.T) {
	manifest := NewClientWSManifest([]ClientWSRouteEntry{
		{
			Name:      "orders.create",
			Direction: "client-to-server",
			Namespace: "/commerce",
			Event:     "orders:create",
			Ack:       ClientWSAckSpec{Mode: "required", TimeoutMs: 3000},
		},
		{
			Name:      "orders.updated",
			Direction: "server-to-client",
			Namespace: "/commerce",
			Event:     "orders:updated",
			Ack:       ClientWSAckSpec{Mode: "none", TimeoutMs: 5000},
		},
	})
	if manifest.SchemaVersion != 1 || manifest.Fingerprint == "" || len(manifest.Routes) != 2 {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}

	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("json.Marshal manifest: %v", err)
	}

	// Verify RawSocket tuple encoding/decoding round-trip
	tupleBytes, err := EncodeRawSocketTuple("orders:create", map[string]any{"sku": "RAW-01", "qty": 2}, "ack_42")
	if err != nil {
		t.Fatalf("EncodeRawSocketTuple: %v", err)
	}
	parsedTuple, err := DecodeRawSocketTuple(tupleBytes)
	if err != nil || parsedTuple.Event != "orders:create" || parsedTuple.AckID != "ack_42" {
		t.Fatalf("DecodeRawSocketTuple failed: err=%v tuple=%+v", err, parsedTuple)
	}

	legacyAck, err := EncodeRawSocketAckLegacy("ack_42", map[string]any{"ok": true, "orderId": "ORD-900"})
	if err != nil {
		t.Fatalf("EncodeRawSocketAckLegacy: %v", err)
	}

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not in PATH")
	}
	if _, err := os.Stat("../../frontend/ws-client/index.js"); err != nil {
		t.Skip("sibling ../../frontend not present in standalone isolated checkout; pure-Go WS manifest & tuple verified")
	}

	script := `
import {
  RawSocketClient,
  ClientWsManifest,
  ClientWsRouter,
  ACK_EVENT,
} from '../../frontend/ws-client/index.js';

const manifestJson = JSON.parse(process.argv[1]);
const legacyAckFrame = JSON.parse(process.argv[2]);

if (ACK_EVENT !== '__ack__') {
  throw new Error('unexpected ACK_EVENT: ' + ACK_EVENT);
}

const manifest = new ClientWsManifest(manifestJson, { strict: true });
if (!manifest.loaded || manifest.fingerprint() !== manifestJson.fingerprint) {
  throw new Error('manifest failed to load or fingerprint mismatch: ' + JSON.stringify(manifest.snapshot()));
}

const createRoute = manifest.named('orders.create');
if (!createRoute || createRoute.event !== 'orders:create' || createRoute.ack.mode !== 'required') {
  throw new Error('unexpected orders.create route: ' + JSON.stringify(createRoute));
}

const client = new RawSocketClient('ws://127.0.0.1:18080/ws', {
  autoConnect: false,
  namespace: '/commerce',
});
const router = new ClientWsRouter({
  socket: client,
  manifest: manifestJson,
  autoAttach: false,
});
if (router.manifest.list({ direction: 'client-to-server' }).length !== 1) {
  throw new Error('unexpected client-to-server route count');
}

if (legacyAckFrame[0] !== '__ack__' || legacyAckFrame[1] !== 'ack_42' || legacyAckFrame[2]?.orderId !== 'ORD-900') {
  throw new Error('unexpected legacyAckFrame: ' + JSON.stringify(legacyAckFrame));
}
`
	cmd := exec.Command("node", "--input-type=module", "-e", script, string(rawManifest), string(legacyAck))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Node ClientWsManifest + RawSocketClient verification failed: %v\nOutput: %s", err, string(out))
	}
}
