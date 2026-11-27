package mvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/editor"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
	"github.com/ericsonweah/rawgo/primitives/view"
)

func TestMVCIsomorphicFrontendUniversalViewAndEditorStudio(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_SECRET", "isomorphic-mvc-secret-key-at-least-32-bytes")
	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	ts := httptest.NewServer(app.Router)
	defer ts.Close()

	// 1. Verify /_frontend/ serves all unified browser runtime modules with ETag + application/javascript
	endpoints := []string{
		"/_frontend/index.js",
		"/_frontend/view/universal/index.js",
		"/_frontend/editor/studio/index.js",
		"/_frontend/events/universal/index.js",
		"/_frontend/components/index.js",
		"/_frontend/sdspa/index.js",
	}
	for _, ep := range endpoints {
		resp, err := http.Get(ts.URL + ep)
		if err != nil {
			t.Fatalf("GET %s failed: %v", ep, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", ep, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
			t.Fatalf("GET %s Content-Type = %q", ep, ct)
		}
	}

	// 2. Verify Universal View Descriptor + Public State emitted by Go passes JS UniversalViewRuntime SHA-256 verification
	desc := view.UniversalViewDescriptor{
		ID:           "uv-studio-root",
		View:         "studio.workspace",
		RootSelector: "[data-rawgo-view-root=\"uv-studio-root\"]",
		BuildID:      "mvc-build-1",
	}
	pubState := map[string]any{
		"title":      "RawGo Isomorphic Studio",
		"documentId": "welcome",
		"version":    1,
	}
	bundle, err := view.BuildUniversalViewBundle(desc, pubState)
	if err != nil {
		t.Fatalf("BuildUniversalViewBundle failed: %v", err)
	}

	if _, err := exec.LookPath("node"); err == nil {
		script := requesttest.NodeCSRFSetup + `
import { UniversalViewRuntime } from '../frontend/view/universal/runtime/UniversalViewRuntime.js';

const descriptor = JSON.parse(process.argv[1]);
const stateText = process.argv[2];
const rt = new UniversalViewRuntime({ strictIntegrity: true });

await rt.verifyDescriptor(descriptor);
const verifiedState = await rt.readState(descriptor, {
  querySelector() {
    return {
      textContent: stateText,
      getAttribute(attr) {
        if (attr === 'data-rawgo-state-sha256' || attr === 'data-rn-state-sha256') {
          return descriptor.publicState.sha256;
        }
        return null;
      }
    };
  }
});
if (verifiedState.title !== 'RawGo Isomorphic Studio') {
  throw new Error('unexpected verifiedState: ' + JSON.stringify(verifiedState));
}
`
		cmd := exec.Command("node", "--input-type=module", "-e", script, bundle.DescriptorJSON, bundle.StateJSON)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("Node UniversalViewRuntime verification failed: %v\nOutput: %s", err, string(out))
		}
	}

	// 3. Verify Editor Studio Definitions + <raw-editor> Block Operations via MVC HTTP and ExecuteOperation
	defResp, err := http.Get(ts.URL + "/api/editor/definitions/article")
	if err != nil {
		t.Fatalf("GET /api/editor/definitions/article failed: %v", err)
	}
	defer defResp.Body.Close()
	if defResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/editor/definitions/article status = %d", defResp.StatusCode)
	}
	var manifest editor.EditorDefinitionManifest
	if err := json.NewDecoder(defResp.Body).Decode(&manifest); err != nil {
		t.Fatalf("decode manifest failed: %v", err)
	}
	if manifest.ID != "article" || manifest.Fingerprint == "" {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}

	// Apply block operation via HTTP POST /api/editor/welcome/ops (with X-Requested-With header)
	opBody, _ := json.Marshal(map[string]any{
		"operation": map[string]any{
			"type":    "update_block",
			"blockId": "blk-1",
			"patch": map[string]any{
				"type":     "heading",
				"level":    2,
				"children": []map[string]any{{"text": "Hello from <raw-editor>"}},
			},
		},
	})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/editor/welcome/ops", bytes.NewReader(opBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, req)
	opResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/editor/welcome/ops failed: %v", err)
	}
	defer opResp.Body.Close()
	if opResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/editor/welcome/ops status = %d", opResp.StatusCode)
	}

	// Apply a second block operation via MVC reusable business operation ("editor.document.apply_op")
	res, err := app.ExecuteOperation(context.Background(), "editor.document.apply_op", map[string]any{
		"id": "welcome",
		"operation": map[string]any{
			"type":  "insert_block",
			"index": 1,
			"block": map[string]any{
				"id":       "blk-2",
				"type":     "paragraph",
				"children": []map[string]any{{"text": "Second block via ExecuteOperation"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(editor.document.apply_op) failed: %v", err)
	}
	updatedDoc, ok := res.(editor.Document)
	if !ok || updatedDoc.Version != 2 || len(updatedDoc.Blocks) != 2 {
		t.Fatalf("unexpected updatedDoc: %+v", res)
	}
}

func TestMVCUniversalEventFabricAndUnifiedSQLNoSQLIsomorphicData(t *testing.T) {
	ctx := context.Background()

	miniMongo, err := rawmongo.StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo failed: %v", err)
	}
	defer miniMongo.Close()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-isomorphic-suite")
	cfg.Set("APP_SECRET", "isomorphic-mvc-secret-key-at-least-32-bytes")
	cfg.Set("MONGO_URI", miniMongo.URI())

	app, err := New(Options{
		Config:        cfg,
		DataDir:       t.TempDir(),
		MongoDatabase: "isomorphic_db",
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start failed: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	ts := httptest.NewServer(app.Router)
	defer ts.Close()

	// 1. Subscribe on Go app.Events for browser-originated UniversalEventEnvelope v3
	var browserOrdersReceived atomic.Int64
	app.Events.Subscribe("commerce.order.submitted", func(_ context.Context, ev event.Event) error {
		browserOrdersReceived.Add(1)
		return nil
	})

	// 2. Execute unified isomorphic mutations & queries across "store", "sql", and "mongo"
	backends := []string{"store", "sql", "mongo"}
	mutationResults := make(map[string]*IsomorphicMutationResult, len(backends))
	queryResults := make(map[string]*IsomorphicQueryResult, len(backends))

	for _, backend := range backends {
		collName := "projects_" + backend
		mutOut, err := app.ExecuteOperation(ctx, "data.isomorphic.mutate", map[string]any{
			"backend":    backend,
			"collection": collName,
			"action":     "insert",
			"id":         "proj-" + backend + "-1",
			"record": map[string]any{
				"id":     "proj-" + backend + "-1",
				"name":   "RawGo Unified " + strings.ToUpper(backend),
				"status": "active",
			},
		})
		if err != nil {
			t.Fatalf("data.isomorphic.mutate (%s) failed: %v", backend, err)
		}
		mutRes, ok := mutOut.(*IsomorphicMutationResult)
		if !ok || mutRes == nil {
			t.Fatalf("unexpected mutation result (%s): %#v", backend, mutOut)
		}
		if mutRes.StateSHA256 == "" || mutRes.Envelope.ID == "" || mutRes.Envelope.Security.Signature == nil || *mutRes.Envelope.Security.Signature == "" {
			t.Fatalf("mutation (%s) missing stateSha256 or signed envelope: %+v", backend, mutRes)
		}
		mutationResults[backend] = mutRes

		qOut, err := app.ExecuteOperation(ctx, "data.isomorphic.query", map[string]any{
			"backend":    backend,
			"collection": collName,
			"filters":    map[string]any{"status": "active"},
			"sortField":  "id",
			"page":       1,
			"perPage":    10,
		})
		if err != nil {
			t.Fatalf("data.isomorphic.query (%s) failed: %v", backend, err)
		}
		qRes, ok := qOut.(*IsomorphicQueryResult)
		if !ok || qRes == nil {
			t.Fatalf("unexpected query result (%s): %#v", backend, qOut)
		}
		if qRes.Total != 1 || len(qRes.Items) != 1 || qRes.StateSHA256 == "" || qRes.StateJSON == "" {
			t.Fatalf("unexpected query result payload (%s): %+v", backend, qRes)
		}
		if gotName, _ := qRes.Items[0]["name"].(string); gotName != "RawGo Unified "+strings.ToUpper(backend) {
			t.Fatalf("query (%s) item name = %q", backend, gotName)
		}
		queryResults[backend] = qRes
	}

	// 3. Verify in Node.js:
	//    - All 3 backend query StateJSON + StateSHA256 pass UniversalViewRuntime SHA-256 verification
	//    - All 3 backend mutation envelopes pass BrowserEventFabric + WebEventCrypto HMAC-SHA256 verification
	//    - BrowserEventFabric signs a browser event and POSTs it to /api/events/fabric (202 Accepted, then 409 Conflict on replay)
	if _, err := exec.LookPath("node"); err == nil {
		mutEnvelopesJSON, err := json.Marshal([]event.UniversalEventEnvelope{
			mutationResults["store"].Envelope,
			mutationResults["sql"].Envelope,
			mutationResults["mongo"].Envelope,
		})
		if err != nil {
			t.Fatalf("marshal mutation envelopes: %v", err)
		}
		queriesJSON, err := json.Marshal([]*IsomorphicQueryResult{
			queryResults["store"],
			queryResults["sql"],
			queryResults["mongo"],
		})
		if err != nil {
			t.Fatalf("marshal query results: %v", err)
		}

		script := requesttest.NodeCSRFSetup + `
import { UniversalViewRuntime } from '../frontend/view/universal/runtime/UniversalViewRuntime.js';
import { BrowserEventFabric } from '../frontend/events/browser/BrowserEventFabric.js';
import { UniversalEventEnvelope } from '../frontend/events/universal/envelope/UniversalEventEnvelope.js';
import { WebEventCrypto } from '../frontend/events/browser/crypto/WebEventCrypto.js';

const secretHex = process.argv[1];
const serverURL = process.argv[2];
await installCSRFTransport(serverURL);
const mutEnvelopes = JSON.parse(process.argv[3]);
const queryResults = JSON.parse(process.argv[4]);

const secretBytes = new Uint8Array(secretHex.match(/.{1,2}/g).map((b) => parseInt(b, 16)));
const cryptoProvider = new WebEventCrypto({
  keyId: 'events-primary',
  secret: secretBytes,
});

// A. Verify all 3 SQL + NoSQL query state digests with UniversalViewRuntime
const uvRuntime = new UniversalViewRuntime({ strictIntegrity: true });
for (const qr of queryResults) {
  const desc = {
    protocol: 'rawgo.universal-view',
    version: 1,
    id: 'uv-data-' + qr.backend,
    view: 'projects.index.' + qr.backend,
    mode: 'universal',
    ssr: true,
    hydration: 'progressive',
    status: 200,
    title: 'Projects ' + qr.backend,
    locale: 'en',
    rootSelector: '[data-rawgo-view-root="uv-data-' + qr.backend + '"]',
    scriptId: 'uv-state-' + qr.backend,
    publicState: {
      scriptId: 'uv-state-' + qr.backend,
      sha256: qr.stateSha256,
      bytes: new TextEncoder().encode(qr.stateJson).byteLength,
      keys: ['backend', 'collection', 'hasNext', 'items', 'page', 'perPage', 'total'],
      redactedPaths: [],
    },
    navigation: { spa: true, prefetch: true, scroll: 'preserve', transition: 'fade', cache: 'etag' },
    live: { enabled: true, transport: 'sse', channel: 'data.projects', islands: [] },
    security: { cspNoncePresent: true, stateVerified: true, inlineModuleAllowed: true, sanitizeHTML: true },
    integrity: { templateHash: 'sha256-test', stateHash: qr.stateSha256, buildId: 'mvc-test' },
  };
  await uvRuntime.verifyDescriptor(desc);
  const state = await uvRuntime.readState(desc, {
    querySelector() {
      return {
        textContent: qr.stateJson,
        getAttribute(attr) {
          if (attr === 'data-rawgo-state-sha256' || attr === 'data-rn-state-sha256') {
            return qr.stateSha256;
          }
          return null;
        }
      };
    }
  });
  if (state.total !== 1 || state.items[0].id !== 'proj-' + qr.backend + '-1') {
    throw new Error('unexpected verified state for ' + qr.backend + ': ' + JSON.stringify(state));
  }
}

// B. Verify all 3 SQL + NoSQL mutation UniversalEventEnvelopes in BrowserEventFabric
const fabric = new BrowserEventFabric({
  profile: 'strict',
  cryptoProvider,
  compatibilityOverrides: {
    allowUnknownEvents: true,
    requireRemoteAuthentication: false,
  },
});

const receivedMutations = [];
for (const b of ['store', 'sql', 'mongo']) {
  fabric.channel('data.projects_' + b, () => ({ allowed: true }));
  fabric.dispatcher.on('data.projects_' + b + '.insert', (payload) => {
    receivedMutations.push(payload.backend);
  });
}
await fabric.start();

for (const env of mutEnvelopes) {
  const res = await fabric.inbound(env, { remote: true });
  if (!res.accepted) {
    throw new Error('BrowserEventFabric rejected mutation envelope for ' + env.payload?.backend + ': ' + JSON.stringify(res));
  }
}
if (receivedMutations.length !== 3) {
  throw new Error('expected 3 mutation envelopes, got ' + receivedMutations.length);
}

// C. Sign an outbound browser UniversalEventEnvelope and POST to Go MVC /api/events/fabric
const outboundEnvelope = await UniversalEventEnvelope.create({
  id: 'evt_mvc_order_2026',
  name: 'commerce.order.submitted',
  version: 1,
  channel: 'orders',
  audience: 'broadcast',
  payload: {
    orderId: 'ORD-2026-999',
    totalCents: 14900,
  },
}, {
  cryptoProvider,
  sign: true,
  application: 'rawgo-isomorphic-suite',
});

await fabric.close();

const postResp1 = await fetch(serverURL + '/api/events/fabric', {
  method: 'POST',
  headers: {
    'Content-Type': 'application/json',
    'X-Requested-With': 'XMLHttpRequest',
  },
  body: JSON.stringify(outboundEnvelope),
});
if (postResp1.status !== 202) {
  throw new Error('expected 202 Accepted from /api/events/fabric, got ' + postResp1.status + ': ' + await postResp1.text());
}

// Replay the exact same envelope ID -> must be rejected with 409 Conflict
const postResp2 = await fetch(serverURL + '/api/events/fabric', {
  method: 'POST',
  headers: {
    'Content-Type': 'application/json',
    'X-Requested-With': 'XMLHttpRequest',
  },
  body: JSON.stringify(outboundEnvelope),
});
if (postResp2.status !== 409) {
  throw new Error('expected 409 Conflict on duplicate envelope replay, got ' + postResp2.status);
}
`
		cmd := exec.Command(
			"node",
			"--input-type=module",
			"-e",
			script,
			hex.EncodeToString(app.EventFabricSecret),
			ts.URL,
			string(mutEnvelopesJSON),
			string(queriesJSON),
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("Node isomorphic EventFabric + SQL/NoSQL verification failed: %v\nOutput: %s", err, string(out))
		}

		if browserOrdersReceived.Load() != 1 {
			t.Fatalf("browserOrdersReceived = %d, want 1", browserOrdersReceived.Load())
		}
	}
}

func TestMVCIsomorphicLiveControlPlaneWSClientPwaPushHighlighterAndSdspa(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-isomorphic-subsystems")
	cfg.Set("APP_SECRET", "isomorphic-mvc-secret-key-at-least-32-bytes")

	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	ts := httptest.NewServer(app.Router)
	defer ts.Close()

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not in PATH")
	}

	studioTok := requesttest.SignBearer(t, app.TokenSigner, "studio-user")

	script := requesttest.NodeCSRFSetup + `
import { LiveBrowserControlPlane } from '../frontend/live/browser/index.js';
import { RawSocketClient, ClientWsManifest, ClientWsRouter } from '../frontend/ws-client/index.js';
import { createPwaClient } from '../frontend/pwa/PwaClient.js';
import { decodeNotificationPayload, assertPushSubscriptionBinding } from '../frontend/push/index.js';
import { validateTokenResult, reconstructTokens } from '../frontend/highlighter/core/TokenContract.js';
import { bootSdspa } from '../frontend/sdspa/index.js';

const baseURL = process.argv[1];
await installCSRFTransport(baseURL, process.argv[2] || '');
const headers = {
  'Content-Type': 'application/json',
  'X-Requested-With': 'XMLHttpRequest',
};

// 1. Live Control Plane v5 + LiveFormController 422 -> 200 round-trip
const plane = new LiveBrowserControlPlane();
const forms = plane.forms;
const formsPayload = JSON.stringify({
  incident: {
    name: 'incident',
    statePath: 'incident',
    submitAction: 'saveIncident',
    rules: { title: ['string', 'required', 'min:4'] },
    initial: { title: 'Initial' },
  },
});
const mockRoot = {
  getAttribute(attr) {
    if (attr === 'data-rawgo-cid') return 'comp-inc-1';
    if (attr === 'data-rawgo-forms') return formsPayload;
    return null;
  },
  querySelectorAll() { return []; },
};
forms.hydrateFromElement(mockRoot, 'comp-inc-1');
const formApi = forms.getApi('incident', 'comp-inc-1');

const liveFailRes = await fetch(baseURL + '/api/live/control-plane/reconcile', {
  method: 'POST',
  headers,
  body: JSON.stringify({
    componentId: 'comp-inc-1',
    operationId: 'op-fail',
    formName: 'incident',
    revision: 1,
    rules: { title: 'required,min=4' },
    values: { title: 'No' },
  }),
});
if (liveFailRes.status !== 422) {
  throw new Error('expected 422 from live reconcile, got ' + liveFailRes.status);
}
const failBody = await liveFailRes.json();
forms.reconcileResponse('comp-inc-1', failBody, mockRoot);
if (formApi.valid() || !formApi.firstError('title')) {
  throw new Error('expected LiveFormController invalid state after 422 reconcile');
}

const liveOkRes = await fetch(baseURL + '/api/live/control-plane/reconcile', {
  method: 'POST',
  headers,
  body: JSON.stringify({
    componentId: 'comp-inc-1',
    operationId: 'op-ok',
    formName: 'incident',
    revision: 2,
    rules: { title: 'required,min=4' },
    values: { title: 'Resolved Production Outage' },
  }),
});
if (liveOkRes.status !== 200) {
  throw new Error('expected 200 from live reconcile, got ' + liveOkRes.status);
}
const okBody = await liveOkRes.json();
forms.reconcileResponse('comp-inc-1', okBody, mockRoot);
if (!formApi.valid() || formApi.get('title') !== 'Resolved Production Outage') {
  throw new Error('expected settled valid LiveFormController state');
}

// 2. WebSocket MVC Client Manifest + Tuple ACK dispatch
const wsManifestRes = await fetch(baseURL + '/api/ws/client-manifest');
const wsManifestJson = await wsManifestRes.json();
const wsManifest = new ClientWsManifest(wsManifestJson, { strict: true });
if (!wsManifest.loaded || !wsManifest.named('studio.mutate')) {
  throw new Error('failed to load WS client manifest from MVC');
}
const wsClient = new RawSocketClient('ws://127.0.0.1:18080/ws', { autoConnect: false, namespace: '/studio' });
const wsRouter = new ClientWsRouter({ socket: wsClient, manifest: wsManifestJson, autoAttach: false });
if (wsRouter.manifest.fingerprint() !== wsManifestJson.fingerprint) {
  throw new Error('wsRouter manifest fingerprint mismatch');
}
const tupleAckRes = await fetch(baseURL + '/api/ws/tuple-dispatch', {
  method: 'POST',
  headers,
  body: JSON.stringify(['studio:mutate', { docId: 'doc-1' }, 'ack_99']),
});
const tupleAck = await tupleAckRes.json();
if (tupleAck[0] !== '__ack__' || tupleAck[1] !== 'ack_99' || !tupleAck[2]?.ok) {
  throw new Error('unexpected tupleAck: ' + JSON.stringify(tupleAck));
}

// 3. Browser PWA (PwaClient.js) & Web Push (frontend/push/index.js)
const pwaOrigin = 'https://studio.rawgo.dev';
const pwaCfgRes = await fetch(baseURL + '/api/pwa/client-config?origin=' + encodeURIComponent(pwaOrigin) + '&ownerId=tenant-1');
const pwaCfg = await pwaCfgRes.json();
const pwaClient = createPwaClient(pwaCfg, {
  environment: {
    isSecureContext: true,
    location: { origin: pwaOrigin },
    navigator: {},
  },
});
if (pwaClient.config.applicationId !== pwaCfg.applicationId) {
  throw new Error('pwaClient config mismatch');
}
pwaClient.dispose();

const vapidRes = await fetch(baseURL + '/api/push/vapid-public-key');
const vapidInfo = await vapidRes.json();
const pubKeyBytes = Uint8Array.from(Buffer.from(vapidInfo.uncompressedHex, 'hex'));
assertPushSubscriptionBinding({
  options: {
    applicationServerKey: pubKeyBytes.buffer.slice(pubKeyBytes.byteOffset, pubKeyBytes.byteOffset + pubKeyBytes.byteLength),
  },
}, pubKeyBytes);

const pushPayloadRes = await fetch(baseURL + '/api/push/browser-payload', {
  method: 'POST',
  headers,
  body: JSON.stringify({
    id: 'push_mvc_1',
    title: 'Deployment Ready',
    body: 'Release v1.2.0 passed all gates.',
    url: '/studio/releases/1',
    origin: pwaOrigin,
    allowedPathPrefixes: ['/studio'],
  }),
});
const pushPayloadBytes = new Uint8Array(await pushPayloadRes.arrayBuffer());
const decodedPush = decodeNotificationPayload(pushPayloadBytes, {
  applicationOrigin: pwaOrigin,
  allowedPathPrefixes: ['/studio'],
});
if (decodedPush.id !== 'push_mvc_1' || decodedPush.url !== '/studio/releases/1') {
  throw new Error('unexpected decodedPush: ' + JSON.stringify(decodedPush));
}

// 4. Code Highlighter Studio (<docs-code> / TokenContract.js) & SDSPA (SdspaRuntime)
const hlRes = await fetch(baseURL + '/api/highlight/isomorphic-tokens', {
  method: 'POST',
  headers,
  body: JSON.stringify({
    source: 'package main\nfunc main() {}\n',
    language: 'go',
    theme: 'vs-modern',
    title: 'main.go',
  }),
});
const hlBody = await hlRes.json();
const validatedTokens = validateTokenResult(hlBody.envelope.source, hlBody.envelope.tokens, {
  preserveSource: true,
  strict: true,
});
if (reconstructTokens(validatedTokens) !== hlBody.envelope.source || !hlBody.docsCodeHtml.includes('<docs-code')) {
  throw new Error('highlighter isomorphic token verification failed');
}

const sdspaRes = await fetch(baseURL + '/api/sdspa/browser-config');
const sdspaCfg = await sdspaRes.json();
const sdspaRuntime = await bootSdspa({ config: sdspaCfg });
await sdspaRuntime.navigate('/studio/overview');
if (sdspaRuntime.snapshot().currentUrl !== '/studio/overview') {
  throw new Error('sdspaRuntime navigation failed');
}
`
	cmd := exec.Command("node", "--input-type=module", "-e", script, ts.URL, studioTok)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Node MVC isomorphic subsystems verification failed: %v\nOutput: %s", err, string(out))
	}
}

func TestMVCIsomorphicViewCanonicalRootArtifactAndNodeBrowserParity(t *testing.T) {
	// 1. Verify Go and Browser conformance corpus files are byte-for-byte identical
	goCorpusBytes, err := os.ReadFile(filepath.Join("..", "primitives", "view", "testdata", "view_conformance_v1.json"))
	if err != nil {
		t.Fatalf("read Go conformance corpus: %v", err)
	}
	jsCorpusBytes, err := os.ReadFile(filepath.Join("..", "frontend", "reactive", "tests", "contract", "fixtures", "view_conformance_v1.json"))
	if err != nil {
		t.Fatalf("read JS conformance corpus: %v", err)
	}
	if sha256.Sum256(goCorpusBytes) != sha256.Sum256(jsCorpusBytes) {
		t.Fatal("conformance corpus mismatch between primitives/view and frontend/reactive")
	}

	// 2. Verify default ViewsDir is "resources/views" and custom ViewsDir works
	defaultCfg := config.New()
	defaultCfg.Set("APP_SECRET", "isomorphic-mvc-secret-key-at-least-32-bytes")
	defaultApp, err := New(Options{
		Config:  defaultCfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New default failed: %v", err)
	}
	_ = defaultApp.Shutdown(context.Background())
	if defaultApp.ViewsDir != "resources/views" || !strings.HasSuffix(filepath.ToSlash(defaultApp.Views.Root()), "/resources/views") {
		t.Fatalf("expected default ViewsDir=%q and Views.Root() ending in /resources/views, got ViewsDir=%q Root=%q", "resources/views", defaultApp.ViewsDir, defaultApp.Views.Root())
	}

	// Create canonical view root in a temporary directory
	viewsRoot := filepath.Join(t.TempDir(), "resources", "views")
	for _, sub := range []string{"layouts", "partials", "components", "orders", "admin"} {
		if err := os.MkdirAll(filepath.Join(viewsRoot, sub), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", sub, err)
		}
	}

	writeView := func(rel, content string) {
		t.Helper()
		full := filepath.Join(viewsRoot, filepath.FromSlash(rel))
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	writeView("layouts/shell.blade.html", `<div class="app-shell"><header>@yield('header')</header><main>@yield('content')</main></div>`)
	writeView("components/status-pill.blade.html", `@props(['status' => 'pending'])<span @class(['pill', 'pill-paid' => $status === 'paid', 'pill-pending' => $status !== 'paid'])>{{ $status }}</span>`)
	writeView("partials/order-row.blade.html", `<li class="order-row" data-order-id="{{ $item['id'] }}"><strong>{{ $item['customer'] }}</strong>: <x-status-pill :status="$item['status']" /></li>`)
	writeView("orders/index.blade.html", `@extends('layouts.shell')@section('header')<h1>{{ $heading }}</h1>@endsection@section('content')<ul class="order-list">@foreach($orders as $item)@include('partials.order-row', ['item' => $item])@endforeach</ul>@endsection`)
	writeView("admin/secret.blade.html", `@php echo "server secret"; @endphp`)
	writeView("orders/with-secret.blade.html", `<div>@include('admin.secret')</div>`)

	cfg := config.New()
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "isomorphic-mvc-secret-key-at-least-32-bytes")
	app, err := New(Options{
		Config:   cfg,
		DataDir:  t.TempDir(),
		ViewsDir: viewsRoot,
	})
	if err != nil {
		t.Fatalf("mvc.New with ViewsDir failed: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	app.Views.SetAllowedHydrationKeys("orders/index", []string{"heading", "orders"})

	ts := httptest.NewServer(app.Router)
	defer ts.Close()

	renderState := map[string]any{
		"heading":       "Active Orders <Q4>",
		"orders":        []map[string]any{{"id": "ord-1", "customer": "Ada & Co", "status": "paid"}, {"id": "ord-2", "customer": "Grace Ltd", "status": "pending"}},
		"password_hash": "argon2id$secret-never-expose",
		"totp_secret":   "JBSWY3DPEHPK3PXP",
		"_internal":     "private-internal-token",
	}

	// 3. Render on Go server and build browser artifact
	ssrHTML1, err := app.Views.RenderBladeFragment("orders/index", renderState)
	if err != nil {
		t.Fatalf("RenderBlade(orders/index) failed: %v", err)
	}
	art1, err := app.BuildBrowserViewArtifact("orders/index", renderState)
	if err != nil {
		t.Fatalf("BuildBrowserViewArtifact failed: %v", err)
	}
	if _, leaked := art1.State["password_hash"]; leaked {
		t.Fatal("password_hash leaked into browser view artifact state")
	}
	if _, leaked := art1.State["totp_secret"]; leaked {
		t.Fatal("totp_secret leaked into browser view artifact state")
	}
	if _, leaked := art1.State["_internal"]; leaked {
		t.Fatal("_internal leaked into browser view artifact state")
	}

	// 4. Verify HTTP artifact endpoint & security boundaries
	// 4a. Valid browser-eligible view artifact
	artResp, err := http.Get(ts.URL + "/_view/artifacts?view=orders/index")
	if err != nil {
		t.Fatalf("GET /_view/artifacts?view=orders/index: %v", err)
	}
	_ = artResp.Body.Close()
	if artResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_view/artifacts status = %d, want 200", artResp.StatusCode)
	}

	// 4b. Path traversal rejected with 403
	travResp, err := http.Get(ts.URL + "/_view/artifacts?view=../../etc/passwd")
	if err != nil {
		t.Fatalf("GET traversal: %v", err)
	}
	_ = travResp.Body.Close()
	if travResp.StatusCode != http.StatusForbidden {
		t.Fatalf("GET traversal status = %d, want 403", travResp.StatusCode)
	}

	// 4c. Direct & transitive server-only directive rejected with 403
	for _, forbiddenView := range []string{"admin/secret", "orders/with-secret"} {
		resp, err := http.Get(ts.URL + "/_view/artifacts?view=" + forbiddenView)
		if err != nil {
			t.Fatalf("GET %s: %v", forbiddenView, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("GET %s status = %d, want 403", forbiddenView, resp.StatusCode)
		}
	}

	// 4d. Revision skew rejected with 409 Conflict
	skewResp, err := http.Get(ts.URL + "/_view/artifacts?view=orders/index&revision=sha256-stale")
	if err != nil {
		t.Fatalf("GET skew: %v", err)
	}
	_ = skewResp.Body.Close()
	if skewResp.StatusCode != http.StatusConflict {
		t.Fatalf("GET skew status = %d, want 409", skewResp.StatusCode)
	}

	// 5. Modify shared partial once on disk and verify both Go SSR and browser artifact reflect the edit
	writeView("partials/order-row.blade.html", `<li class="order-row v2-updated" data-order-id="{{ $item['id'] }}"><strong>{{ $item['customer'] }}</strong> [v2]: <x-status-pill :status="$item['status']" /></li>`)
	ssrHTML2, err := app.Views.RenderBladeFragment("orders/index", renderState)
	if err != nil {
		t.Fatalf("RenderBlade after edit failed: %v", err)
	}
	art2, err := app.BuildBrowserViewArtifact("orders/index", renderState)
	if err != nil {
		t.Fatalf("BuildBrowserViewArtifact after edit failed: %v", err)
	}
	if art1.Revision == art2.Revision {
		t.Fatalf("expected revision to update after editing shared partial, stayed %s", art1.Revision)
	}
	if !strings.Contains(ssrHTML2, "v2-updated") || !strings.Contains(ssrHTML2, "[v2]:") {
		t.Fatalf("expected Go SSR to reflect edited partial, got: %s", ssrHTML2)
	}

	// 6. Verify in Node.js that the browser engine renders both art1 and art2 identically to Go SSR
	if _, err := exec.LookPath("node"); err == nil {
		art1JSON, _ := json.Marshal(art1)
		art2JSON, _ := json.Marshal(art2)
		nodeScript := `
import { IsomorphicBladeEngine, normalizeViewHtml, hydrateIsomorphicView } from '../frontend/view/universal/index.js';
import { createReactiveComponentDomHarness } from '../frontend/reactive/testing/ReactiveComponentDomHarness.js';

const art1 = JSON.parse(process.argv[1]);
const ssr1 = process.argv[2];
const art2 = JSON.parse(process.argv[3]);
const ssr2 = process.argv[4];

const engine1 = new IsomorphicBladeEngine();
engine1.loadArtifact(art1);
const browser1 = engine1.render(art1.view, art1.state);
if (normalizeViewHtml(browser1) !== normalizeViewHtml(ssr1)) {
  throw new Error('art1 SSR vs Browser mismatch:\nSSR: ' + normalizeViewHtml(ssr1) + '\nBrowser: ' + normalizeViewHtml(browser1));
}

const engine2 = new IsomorphicBladeEngine();
engine2.loadArtifact(art2);
const browser2 = engine2.render(art2.view, art2.state);
if (normalizeViewHtml(browser2) !== normalizeViewHtml(ssr2)) {
  throw new Error('art2 SSR vs Browser mismatch after single-source edit:\nSSR: ' + normalizeViewHtml(ssr2) + '\nBrowser: ' + normalizeViewHtml(browser2));
}

// Verify hydration & sdspa:page:leaving navigation teardown
const dom = createReactiveComponentDomHarness();
try {
  const root = dom.document.createElement('div');
  root.innerHTML = ssr2;
  dom.document.body.appendChild(root);
  const firstHeading = root.querySelector('h1');
  const handle = hydrateIsomorphicView({
    root,
    artifact: art2,
    expectedRevision: art2.revision,
    engine: engine2,
  });
  if (root.querySelector('h1') !== firstHeading) {
    throw new Error('hydration failed to preserve h1 node identity');
  }
  handle.setState({ heading: 'Updated Live Heading' });
  if (root.querySelector('h1').textContent !== 'Updated Live Heading') {
    throw new Error('reactive update failed: ' + root.querySelector('h1').textContent);
  }
  dom.document.dispatchEvent(new dom.window.CustomEvent('sdspa:page:leaving'));
  if (root.getAttribute('data-rawgo-hydrated') !== null) {
    throw new Error('expected sdspa:page:leaving to dispose hydration cleanly');
  }
} finally {
  dom.restore();
}
`
		cmd := exec.Command("node", "--input-type=module", "-e", nodeScript, string(art1JSON), ssrHTML1, string(art2JSON), ssrHTML2)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("Node isomorphic view parity & single-source edit verification failed: %v\nOutput: %s", err, string(out))
		}
	}
}
