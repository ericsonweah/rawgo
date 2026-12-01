package mvc_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/highlight"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/push"
	"github.com/ericsonweah/rawgo/primitives/pwa"
	"github.com/ericsonweah/rawgo/primitives/sdspa"
	"github.com/ericsonweah/rawgo/primitives/validation"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func ensureNodeInPathForTests() {
	if os.Getenv("RAWGO_SKIP_NODE") == "1" {
		return
	}
	if _, err := exec.LookPath("node"); err == nil {
		return
	}
	candidates := []string{"/usr/local/bin/node", "/opt/homebrew/bin/node"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if matches, globErr := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin", "node")); globErr == nil {
			for i := len(matches) - 1; i >= 0; i-- {
				candidates = append(candidates, matches[i])
			}
		}
	}
	for _, cand := range candidates {
		if st, statErr := os.Stat(cand); statErr == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			dir := filepath.Dir(cand)
			curPath := os.Getenv("PATH")
			if curPath == "" {
				_ = os.Setenv("PATH", dir)
			} else {
				_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+curPath)
			}
			return
		}
	}
}

func init() {
	ensureNodeInPathForTests()
}

func requireNodeAndFrontendRoot(t *testing.T) (string, string) {
	t.Helper()
	if os.Getenv("RAWGO_SKIP_NODE") == "1" {
		t.Skip("skipping supplemental Node.js frontend parity check because RAWGO_SKIP_NODE=1")
	}
	ensureNodeInPathForTests()
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("skipping supplemental Node.js frontend parity check because node is not in PATH")
	}
	frontendRoot, err := filepath.Abs("../frontend")
	if err != nil {
		t.Fatalf("filepath.Abs(../frontend): %v", err)
	}
	if st, err := os.Stat(frontendRoot); err != nil || !st.IsDir() {
		t.Fatalf("expected ../frontend directory at %s: %v", frontendRoot, err)
	}
	return nodeBin, frontendRoot
}

// TestFrontendIsomorphicParitySuite executes the cross-product Go <-> @rawgo/frontend Node.js ESM
// parity suites across all nine isomorphic primitives (auth, event, highlight, live, push, pwa,
// sdspa, validation, and ws) from the MVC integration layer so standalone primitives remain 100%
// independent of sibling checkouts.
func TestFrontendIsomorphicParitySuite(t *testing.T) {
	nodeBin, frontendRoot := requireNodeAndFrontendRoot(t)

	t.Run("AuthDPoPWebCrypto", func(t *testing.T) {
		scriptPath := filepath.Join(frontendRoot, "tools", "test-dpop-webcrypto.mjs")
		ctx := context.Background()
		authn, err := auth.NewAuthenticator(auth.DefaultConfig())
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
		_, err = authn.Register(ctx, auth.RegisterInput{
			Email:       "webcrypto@example.com",
			Username:    "webcryptouser",
			Password:    "WebCrypto-Interop-Pass-2026!",
			Permissions: []string{"orders:read"},
			AutoVerify:  true,
		})
		if err != nil {
			t.Fatalf("Register: %v", err)
		}
		loginRes, err := authn.AuthenticatePassword(ctx, auth.LoginInput{
			Identifier: "webcrypto@example.com",
			Password:   "WebCrypto-Interop-Pass-2026!",
			ClientIP:   "127.0.0.1",
		})
		if err != nil {
			t.Fatalf("AuthenticatePassword: %v", err)
		}

		topMux := http.NewServeMux()
		ts := httptest.NewServer(topMux)
		defer ts.Close()

		srv, err := auth.NewOAuth2Server(auth.OAuth2ServerConfig{
			Issuer:           ts.URL,
			DefaultAudience:  ts.URL + "/api",
			Store:            authn.Store(),
			Hasher:           authn.Hasher(),
			RequireDPoPNonce: true,
			Clients: []auth.OAuthClientConfig{
				{
					ClientID:          "spa-fapi2",
					Public:            true,
					RequireDPoP:       true,
					RequirePAR:        true,
					RedirectURIs:      []string{"http://127.0.0.1:5173/callback"},
					AllowedGrantTypes: []string{auth.GrantTypeAuthorizationCode, auth.GrantTypeRefreshToken},
					AllowedScopes:     []string{"openid", "profile", "orders:read", "offline_access"},
					Audiences:         []string{ts.URL + "/api"},
				},
			},
		})
		if err != nil {
			t.Fatalf("NewOAuth2Server: %v", err)
		}

		oauthHandler := srv.Handler()
		topMux.Handle("/.well-known/", oauthHandler)
		topMux.Handle("/oauth/par", srv.PARHandler())
		topMux.Handle("/oauth/token", srv.TokenHandler())
		topMux.Handle("/oauth/authorize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			srv.AuthorizeHandler().ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), loginRes.Principal)))
		}))
		topMux.Handle("/api/orders", srv.DPoPResourceMiddleware(auth.DPoPResourceOptions{
			RequiredIssuer:   ts.URL,
			RequiredAudience: ts.URL + "/api",
			RequiredScopes:   []string{"orders:read"},
			RequireNonce:     true,
		})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, _ := auth.PrincipalFromContext(r.Context())
			dp, _ := auth.DPoPProofFromContext(r.Context())
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account_id": p.AccountID,
				"method":     string(p.Method),
				"jkt":        dp.JKT,
			})
		})))

		cmd := exec.CommandContext(ctx, nodeBin, scriptPath,
			"--go-server", ts.URL,
			"--client-id", "spa-fapi2",
			"--redirect-uri", "http://127.0.0.1:5173/callback",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("WebCrypto DPoPClient <-> Go OAuth2Server interop failed: %v\nOutput:\n%s", err, string(out))
		}
	})

	t.Run("EventUniversalEnvelopeAndBrowserFabric", func(t *testing.T) {
		ctx := context.Background()
		bus := event.NewBus(false)
		seen := event.NewSeenEventWindow(128, 5*time.Minute)
		secret := []byte("isomorphic-event-fabric-hmac-secret-32b")

		goEv := event.Event{
			ID:             "evt_go_order_1001",
			Name:           "order.created",
			Source:         "orders-service",
			Broadcast:      true,
			BroadcastTopic: "orders",
			Payload:        map[string]any{"orderId": "1001", "total": 149.95, "status": "paid"},
			CreatedAt:      time.Now().UTC(),
		}
		goEnv, err := goEv.ToUniversalEnvelope(
			event.WithEnvelopeApplication("rawgo-commerce"),
			event.WithEnvelopeNodeID("go-node-1"),
			event.WithEnvelopeTenantAndActor("tenant-acme", "user-ada"),
			event.WithEnvelopeChannel("orders", "broadcast", "websocket", "live"),
			event.WithEnvelopeSigning("events-primary", secret),
			event.WithEnvelopeTTL(10*time.Minute),
		)
		if err != nil {
			t.Fatalf("ToUniversalEnvelope: %v", err)
		}
		goEnvJSON, err := json.Marshal(goEnv)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}

		fabricJS := filepath.Join(frontendRoot, "events/browser/BrowserEventFabric.js")
		envelopeJS := filepath.Join(frontendRoot, "events/universal/envelope/UniversalEventEnvelope.js")
		cryptoJS := filepath.Join(frontendRoot, "events/browser/crypto/WebEventCrypto.js")

		script := `
import { BrowserEventFabric } from ` + strconvQuote(fabricJS) + `;
import { UniversalEventEnvelope } from ` + strconvQuote(envelopeJS) + `;
import { WebEventCrypto } from ` + strconvQuote(cryptoJS) + `;

const secret = process.argv[2];
const goEnvelope = JSON.parse(process.argv[1]);
const cryptoProvider = new WebEventCrypto({ keyId: "events-primary", secret });
const fabric = new BrowserEventFabric({
	profile: "strict",
	cryptoProvider,
	compatibilityOverrides: { allowUnknownEvents: true, requireRemoteAuthentication: false }
});
fabric.channel("orders", () => ({ allowed: true }));
await fabric.start();
let receivedPayload = null;
fabric.dispatcher.on("order.created", (p) => { receivedPayload = p; });
const inboundResult = await fabric.inbound(goEnvelope, { remote: true });
const dupResult = await fabric.inbound(goEnvelope, { remote: true });
const jsEnvelope = await UniversalEventEnvelope.create({
	id: "evt_js_client_2002",
	name: "client.checkout.confirmed",
	version: 1,
	channel: "orders",
	audience: "broadcast",
	payload: { orderId: "1001", confirmedBy: "browser-tab-1" }
}, { cryptoProvider, sign: true, application: "rawgo-browser" });
await fabric.close();
console.log(JSON.stringify({
	accepted: inboundResult.accepted,
	receivedPayload,
	dupAccepted: dupResult.accepted,
	dupCode: dupResult.code,
	jsEnvelope
}));
`
		out, err := exec.Command(nodeBin, "--input-type=module", "-e", script, string(goEnvJSON), string(secret)).CombinedOutput()
		if err != nil {
			t.Fatalf("Node BrowserEventFabric failed: %v\nOutput: %s", err, string(out))
		}
		var jsRes struct {
			Accepted        bool            `json:"accepted"`
			ReceivedPayload map[string]any  `json:"receivedPayload"`
			DupAccepted     bool            `json:"dupAccepted"`
			DupCode         string          `json:"dupCode"`
			JSEnvelope      json.RawMessage `json:"jsEnvelope"`
		}
		if err := json.Unmarshal(out, &jsRes); err != nil {
			t.Fatalf("json.Unmarshal: %v\nraw: %s", err, string(out))
		}
		if !jsRes.Accepted || jsRes.ReceivedPayload["orderId"] != "1001" || jsRes.DupAccepted || jsRes.DupCode != "EVENT_DUPLICATE" {
			t.Fatalf("unexpected JS fabric result: %+v", jsRes)
		}

		var goReceived event.Event
		_ = bus.Subscribe("client.checkout.*", func(_ context.Context, ev event.Event) error {
			goReceived = ev
			return nil
		})
		rep, _, err := bus.IngestUniversalEnvelope(ctx, jsRes.JSEnvelope, event.UniversalIngestOptions{
			Secret:           secret,
			RequireSignature: true,
			SeenWindow:       seen,
			ChannelAllowlist: []string{"orders", "orders.*"},
		})
		if err != nil || rep.CompletedDeliveries != 1 || goReceived.ID != "evt_js_client_2002" {
			t.Fatalf("IngestUniversalEnvelope failed: rep=%+v ev=%+v err=%v", rep, goReceived, err)
		}
		if _, _, err := bus.IngestUniversalEnvelope(ctx, jsRes.JSEnvelope, event.UniversalIngestOptions{
			Secret:           secret,
			RequireSignature: true,
			SeenWindow:       seen,
		}); !errors.Is(err, event.ErrUniversalEnvelopeDuplicate) {
			t.Fatalf("expected ErrUniversalEnvelopeDuplicate, got %v", err)
		}
	})

	t.Run("HighlightTokenContractAndHtmlRenderer", func(t *testing.T) {
		eng := highlight.NewHighlighter(nil)
		src := "package main\n\n// Greeting returns a sovereign message.\nfunc Greeting(name string) string {\n\treturn \"Hello, \" + name\n}\n"
		res, err := eng.Tokenize(context.Background(), src, highlight.Options{Language: "go"})
		if err != nil {
			t.Fatalf("Tokenize: %v", err)
		}
		rawEnv, err := json.Marshal(res.ExportIsomorphicTokens())
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		tokenContractJS := filepath.Join(frontendRoot, "highlighter/core/TokenContract.js")
		rendererJS := filepath.Join(frontendRoot, "highlighter/core/HtmlRenderer.js")
		script := `
import { validateTokenResult, enrichTokenPositions, reconstructTokens } from ` + strconvQuote(tokenContractJS) + `;
import { HtmlRenderer } from ` + strconvQuote(rendererJS) + `;
const env = JSON.parse(process.argv[1]);
const validated = validateTokenResult(env.source, env.tokens, { preserveSource: true, strict: true });
if (reconstructTokens(validated) !== env.source) throw new Error('reconstructed source mismatch');
const html = new HtmlRenderer().render(enrichTokenPositions(validated), { wrapLines: true, startLine: 1 });
if (!html.includes('Greeting') || !html.includes('package')) throw new Error('unexpected HTML: ' + html);
`
		if out, err := exec.Command(nodeBin, "--input-type=module", "-e", script, string(rawEnv)).CombinedOutput(); err != nil {
			t.Fatalf("Node TokenContract + HtmlRenderer failed: %v\nOutput: %s", err, string(out))
		}
	})

	t.Run("LiveBrowserControlPlaneAndFormController", func(t *testing.T) {
		formsPayload := map[string]any{
			"proposal": map[string]any{
				"name": "proposal", "statePath": "proposal", "submitAction": "saveProposal",
				"rules":   map[string][]string{"title": {"string", "required", "min:4", "max:80"}, "email": {"string", "required", "email"}},
				"labels":  map[string]string{"title": "Title", "email": "Email"},
				"initial": map[string]any{"title": "Draft", "email": "author@rawgo.dev"},
			},
		}
		formsJSON, _ := json.Marshal(formsPayload)
		initialState := map[string]any{"proposal": map[string]any{"title": "Draft", "email": "author@rawgo.dev"}}
		stateJSON, _ := json.Marshal(initialState)
		failRespJSON, _ := json.Marshal(live.ControlPlaneComponentResponse{
			ComponentID: "comp-proposal-1", OperationID: "op-101", Status: "validation_failed",
			Revision: 2, ComponentRevision: 2,
			Data: map[string]any{"proposal": map[string]any{"title": "Hi", "email": "bad-email"}},
			ValidationErrors: map[string][]string{
				"proposal.title": {"Title must be at least 4 characters."},
				"proposal.email": {"Email must be a valid email address."},
			},
		})
		okRespJSON, _ := json.Marshal(live.ControlPlaneComponentResponse{
			ComponentID: "comp-proposal-1", OperationID: "op-102", Status: "acknowledged",
			Revision: 3, ComponentRevision: 3,
			Data:     map[string]any{"proposal": map[string]any{"title": "Sovereign Live Architecture", "email": "architect@rawgo.dev"}},
			Snapshot: &live.ControlPlaneSnapshot{TreeID: "tree-1", RootID: "comp-proposal-1", ComponentRevision: 3, StateRevision: 3},
		})

		liveJS := filepath.Join(frontendRoot, "live/browser/index.js")
		script := `
import { LiveBrowserControlPlane, RAWNODE_LIVE_BROWSER_VERSION } from ` + strconvQuote(liveJS) + `;
const [formsAttr, stateAttr, failRaw, okRaw] = process.argv.slice(1);
if (RAWNODE_LIVE_BROWSER_VERSION !== '5.0.0') throw new Error('unexpected version: ' + RAWNODE_LIVE_BROWSER_VERSION);
const plane = new LiveBrowserControlPlane();
const forms = plane.forms;
const mockRoot = {
  getAttribute(attr) {
    if (attr === 'data-rawgo-cid' || attr === 'data-rn-cid') return 'comp-proposal-1';
    if (attr === 'data-rawgo-forms' || attr === 'data-rn-forms') return formsAttr;
    if (attr === 'data-rawgo-state' || attr === 'data-rn-state') return stateAttr;
    return null;
  },
  querySelectorAll() { return []; },
};
if (forms.hydrateFromElement(mockRoot, 'comp-proposal-1').length !== 1) throw new Error('hydration failed');
const api = forms.getApi('proposal', 'comp-proposal-1');
forms.reconcileResponse('comp-proposal-1', JSON.parse(failRaw), mockRoot);
if (api.valid() || api.firstError('title') !== 'Title must be at least 4 characters.') throw new Error('expected 422 failure');
forms.reconcileResponse('comp-proposal-1', JSON.parse(okRaw), mockRoot);
if (!api.valid() || api.get('title') !== 'Sovereign Live Architecture' || api.dirty().length !== 0) throw new Error('expected 200 settlement');
`
		if out, err := exec.Command(nodeBin, "--input-type=module", "-e", script, string(formsJSON), string(stateJSON), string(failRespJSON), string(okRespJSON)).CombinedOutput(); err != nil {
			t.Fatalf("Node LiveBrowserControlPlane failed: %v\nOutput: %s", err, string(out))
		}
	})

	t.Run("PushPayloadAndVAPIDKeyBinding", func(t *testing.T) {
		vapidKey, err := push.GenerateVAPIDKey()
		if err != nil {
			t.Fatalf("GenerateVAPIDKey: %v", err)
		}
		pub65 := vapidKey.UncompressedPublicKeyBytes()
		validPayload := push.NewBrowserNotificationPayload(
			"notif_2026_01",
			"Incident #42 Escalated",
			"Database primary failover completed in 180ms.",
			"/incidents/42?tab=timeline",
		)
		if err := validPayload.Validate("https://studio.rawgo.dev", []string{"/incidents", "/studio"}); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		flatBytes, err := validPayload.MarshalFlatJSON()
		if err != nil {
			t.Fatalf("MarshalFlatJSON: %v", err)
		}

		pushJS := filepath.Join(frontendRoot, "push/index.js")
		script := `
import { decodeNotificationPayload, assertPushSubscriptionBinding, exportPushSubscription } from ` + strconvQuote(pushJS) + `;
const payloadBytes = Uint8Array.from(Buffer.from(process.argv[1], 'hex'));
const pubKeyBytes = Uint8Array.from(Buffer.from(process.argv[2], 'hex'));
const decoded = decodeNotificationPayload(payloadBytes, {
  applicationOrigin: 'https://studio.rawgo.dev',
  allowedPathPrefixes: ['/incidents', '/studio'],
});
if (decoded.id !== 'notif_2026_01' || decoded.url !== '/incidents/42?tab=timeline') throw new Error('mismatch');
const authSecret = new Uint8Array(16).fill(7);
const mockSub = {
  endpoint: 'https://fcm.googleapis.com/fcm/send/sub-123',
  expirationTime: null,
  options: { applicationServerKey: pubKeyBytes.buffer.slice(pubKeyBytes.byteOffset, pubKeyBytes.byteOffset + pubKeyBytes.byteLength) },
  getKey(name) {
    if (name === 'p256dh') return pubKeyBytes.buffer.slice(pubKeyBytes.byteOffset, pubKeyBytes.byteOffset + pubKeyBytes.byteLength);
    if (name === 'auth') return authSecret.buffer;
    return null;
  },
};
assertPushSubscriptionBinding(mockSub, pubKeyBytes);
const exported = exportPushSubscription(mockSub);
if (!exported.keys.p256dh || !exported.keys.auth) throw new Error('export failed');
`
		if out, err := exec.Command(nodeBin, "--input-type=module", "-e", script, hex.EncodeToString(flatBytes), hex.EncodeToString(pub65)).CombinedOutput(); err != nil {
			t.Fatalf("Node frontend/push failed: %v\nOutput: %s", err, string(out))
		}
	})

	t.Run("PwaClientConfigAndMessageChannel", func(t *testing.T) {
		eng, err := pwa.NewEngine(pwa.Config{
			Namespace:  "rawgo-studio-pwa",
			AppVersion: "v1.0.0",
			Manifest:   pwa.Manifest{Name: "RawGo Isomorphic Studio", ShortName: "Studio"},
			ServiceWorker: pwa.ServiceWorkerConfig{
				Enabled:          true,
				ActivationPolicy: pwa.ActivationPrompt,
			},
		})
		if err != nil {
			t.Fatalf("NewEngine: %v", err)
		}
		clientCfg, err := eng.ExportPwaClientConfig("https://studio.rawgo.dev", "tenant-1")
		if err != nil {
			t.Fatalf("ExportPwaClientConfig: %v", err)
		}
		rawCfg, _ := json.Marshal(clientCfg)
		pwaJS := filepath.Join(frontendRoot, "pwa/PwaClient.js")
		script := `
import { createPwaClient } from ` + strconvQuote(pwaJS) + `;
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
        payload: { operation: message.operation, cachedEntries: 12 },
      });
    }, 5);
  },
  addEventListener() {},
  removeEventListener() {},
};
const mockRegistration = {
  scope: cfg.origin + cfg.scope, active: workerObj, waiting: null, installing: null,
  addEventListener() {}, removeEventListener() {}, async update() {}, async unregister() { return true; },
};
const mockEnv = {
  isSecureContext: true, location: { origin: cfg.origin },
  navigator: {
    serviceWorker: {
      controller: workerObj,
      async getRegistrations() { return []; },
      async register() { return mockRegistration; },
      addEventListener() {}, removeEventListener() {},
    },
  },
  addEventListener() {}, removeEventListener() {},
};
const client = createPwaClient(cfg, { environment: mockEnv });
const snap = await client.start({ confirmOwnership: true });
if (snap.state !== 'registered' || !snap.controlled) throw new Error('unexpected snap');
const statusReply = await client.requestStatus({ target: 'active' });
if (statusReply.cachedEntries !== 12 || statusReply.operation !== 'status') throw new Error('unexpected status');
client.dispose();
`
		if out, err := exec.Command(nodeBin, "--input-type=module", "-e", script, string(rawCfg)).CombinedOutput(); err != nil {
			t.Fatalf("Node PwaClient failed: %v\nOutput: %s", err, string(out))
		}
	})

	t.Run("SdspaBrowserRuntime", func(t *testing.T) {
		eng, err := sdspa.NewEngine(sdspa.Config{
			Endpoint: "/_sdspa", Version: "v2.0.0", DefaultLayout: "studio", EnableSSE: true,
		})
		if err != nil {
			t.Fatalf("NewEngine: %v", err)
		}
		defer func() { _ = eng.Shutdown(context.Background()) }()
		rawCfg, _ := json.Marshal(eng.ExportBrowserConfig("main", "sidebar", "inspector"))
		sdspaJS := filepath.Join(frontendRoot, "sdspa/index.js")
		script := `
import { bootSdspa } from ` + strconvQuote(sdspaJS) + `;
globalThis.__RAWGO_SDSPA_CONFIG__ = JSON.parse(process.argv[1]);
const events = [];
const rt = await bootSdspa({ document: { dispatchEvent(ev) { events.push(ev.type); return true; } } });
if (!rt.snapshot().started || globalThis.RawGo.sdspa !== rt) throw new Error('boot failed');
const navOk = await rt.navigate('/studio/articles/42', { outlet: 'main' });
if (!navOk || rt.currentUrl !== '/studio/articles/42') throw new Error('navigate failed');
if (events.join(',') !== 'sdspa:navigation:ready,sdspa:page:leaving,sdspa:dom:committed') throw new Error('events: ' + events.join(','));
`
		if out, err := exec.Command(nodeBin, "--input-type=module", "-e", script, string(rawCfg)).CombinedOutput(); err != nil {
			t.Fatalf("Node SdspaRuntime failed: %v\nOutput: %s", err, string(out))
		}
	})

	t.Run("ValidationSchemaValidatorExactMessageParity", func(t *testing.T) {
		type CheckoutOrder struct {
			Username        string `json:"username" label:"Username" validate:"required,slug,min=3,max=24"`
			Email           string `json:"email" label:"Email" validate:"required,email"`
			Password        string `json:"password" label:"Password" validate:"required,password_strength"`
			PasswordConfirm string `json:"password_confirm" label:"Password Confirm" validate:"required,eqfield=Password"`
			Quantity        int    `json:"quantity" label:"Quantity" validate:"required,between=1..10"`
			Channel         string `json:"channel" label:"Channel" validate:"required,oneof=sms|webhook"`
			Phone           string `json:"phone" label:"Phone" validate:"required_if=Channel:sms,omitempty,e164"`
			WebhookURL      string `json:"webhook_url" label:"Webhook URL" validate:"required_if=Channel:webhook,omitempty,https_url"`
			Country         string `json:"country" label:"Country" validate:"required,iso3166_alpha2"`
			Currency        string `json:"currency" label:"Currency" validate:"required,iso4217"`
			Release         string `json:"release" label:"Release" validate:"required,semver"`
		}

		eng := validation.NewEngine()
		compiled, err := validation.CompileStructSchema[CheckoutOrder](eng)
		if err != nil {
			t.Fatalf("CompileStructSchema: %v", err)
		}
		isoSchema := compiled.ExportIsomorphicSchema()

		invalidOrder := CheckoutOrder{
			Username: "Bad Slug!", Email: "not-an-email", Password: "weak", PasswordConfirm: "mismatch",
			Quantity: 25, Channel: "sms", Phone: "12345", Country: "USA", Currency: "us", Release: "1.0",
		}
		validOrder := CheckoutOrder{
			Username: "ada-lovelace", Email: "ada@rawgo.dev", Password: "Sup3r$ecret!", PasswordConfirm: "Sup3r$ecret!",
			Quantity: 3, Channel: "sms", Phone: "+14155552671", Country: "US", Currency: "USD", Release: "1.2.3",
		}
		goInvalidRes, err := compiled.Validate(context.Background(), invalidOrder)
		if err != nil || goInvalidRes.Valid() {
			t.Fatalf("expected invalidOrder to fail in Go: err=%v", err)
		}

		ms := validation.NewMapSchema(eng)
		_ = ms.Field("email", "Email Address", "omitempty,email")
		_ = ms.Field("phone", "Phone Number", "omitempty,e164")
		_ = ms.Field("token", "Auth Token", "omitempty,min=8")
		ms.RequireAtLeastOne("email", "phone")
		ms.MutuallyExclusive("password", "token")
		mapIso := ms.ExportIsomorphicSchema()
		mapInvalidPayload := map[string]any{"email": "", "phone": "", "password": "secret", "token": "tok-12345678"}
		goMapRes, err := ms.ValidateMap(context.Background(), mapInvalidPayload)
		if err != nil || goMapRes.Valid() {
			t.Fatalf("expected mapInvalidPayload to fail in Go: err=%v", err)
		}

		schemaJSON, _ := isoSchema.JSON()
		invalidJSON, _ := json.Marshal(invalidOrder)
		validJSON, _ := json.Marshal(validOrder)
		mapSchemaJSON, _ := mapIso.JSON()
		mapInvalidJSON, _ := json.Marshal(mapInvalidPayload)

		validatorJS := filepath.Join(frontendRoot, "reactive/core/SchemaValidator.js")
		script := `
import { createSchemaValidator } from ` + strconvQuote(validatorJS) + `;
const [structSchema, invalidPayload, validPayload, mapSchema, mapInvalidPayload] = process.argv.slice(1).map(JSON.parse);
const vStruct = createSchemaValidator(structSchema);
const vMap = createSchemaValidator(mapSchema);
console.log(JSON.stringify({
	invalid: vStruct.validate(invalidPayload),
	valid: vStruct.validate(validPayload),
	mapInvalid: vMap.validate(mapInvalidPayload)
}));
`
		out, err := exec.Command(nodeBin, "--input-type=module", "-e", script,
			string(schemaJSON), string(invalidJSON), string(validJSON), string(mapSchemaJSON), string(mapInvalidJSON),
		).CombinedOutput()
		if err != nil {
			t.Fatalf("Node SchemaValidator failed: %v\nOutput: %s", err, string(out))
		}
		var jsOut struct {
			Invalid struct {
				Valid  bool                `json:"valid"`
				Errors map[string][]string `json:"errors"`
			} `json:"invalid"`
			Valid struct {
				Valid  bool                `json:"valid"`
				Errors map[string][]string `json:"errors"`
			} `json:"valid"`
			MapInvalid struct {
				Valid  bool                `json:"valid"`
				Errors map[string][]string `json:"errors"`
			} `json:"mapInvalid"`
		}
		if err := json.Unmarshal(out, &jsOut); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if !jsOut.Valid.Valid || jsOut.Invalid.Valid {
			t.Fatalf("unexpected JS validation booleans: valid=%+v invalid=%+v", jsOut.Valid, jsOut.Invalid)
		}
		for field, goMsgs := range goInvalidRes.ToErrors() {
			jsMsgs := jsOut.Invalid.Errors[field]
			if len(jsMsgs) == 0 || jsMsgs[0] != goMsgs[0] {
				t.Errorf("field %q mismatch: Go=%v JS=%v", field, goMsgs, jsMsgs)
			}
		}
		for groupField, goMsgs := range goMapRes.ToErrors() {
			jsMsgs := jsOut.MapInvalid.Errors[groupField]
			if len(jsMsgs) == 0 || jsMsgs[0] != goMsgs[0] {
				t.Errorf("group %q mismatch: Go=%v JS=%v", groupField, goMsgs, jsMsgs)
			}
		}
	})

	t.Run("WSClientManifestAndRawSocketClient", func(t *testing.T) {
		manifest := rawws.NewClientWSManifest([]rawws.ClientWSRouteEntry{
			{Name: "orders.create", Direction: "client-to-server", Namespace: "/commerce", Event: "orders:create", Ack: rawws.ClientWSAckSpec{Mode: "required", TimeoutMs: 3000}},
			{Name: "orders.updated", Direction: "server-to-client", Namespace: "/commerce", Event: "orders:updated", Ack: rawws.ClientWSAckSpec{Mode: "none", TimeoutMs: 5000}},
		})
		rawManifest, _ := json.Marshal(manifest)
		legacyAck, _ := rawws.EncodeRawSocketAckLegacy("ack_42", map[string]any{"ok": true, "orderId": "ORD-900"})
		wsJS := filepath.Join(frontendRoot, "ws-client/index.js")
		script := `
import { RawSocketClient, ClientWsManifest, ClientWsRouter, ACK_EVENT } from ` + strconvQuote(wsJS) + `;
const manifestJson = JSON.parse(process.argv[1]);
const legacyAckFrame = JSON.parse(process.argv[2]);
if (ACK_EVENT !== '__ack__') throw new Error('unexpected ACK_EVENT');
const manifest = new ClientWsManifest(manifestJson, { strict: true });
if (!manifest.loaded || manifest.fingerprint() !== manifestJson.fingerprint) throw new Error('fingerprint mismatch');
const client = new RawSocketClient('ws://127.0.0.1:18080/ws', { autoConnect: false, namespace: '/commerce' });
const router = new ClientWsRouter({ socket: client, manifest: manifestJson, autoAttach: false });
if (router.manifest.list({ direction: 'client-to-server' }).length !== 1) throw new Error('unexpected route count');
if (legacyAckFrame[0] !== '__ack__' || legacyAckFrame[1] !== 'ack_42' || legacyAckFrame[2]?.orderId !== 'ORD-900') throw new Error('unexpected ack frame');
`
		if out, err := exec.Command(nodeBin, "--input-type=module", "-e", script, string(rawManifest), string(legacyAck)).CombinedOutput(); err != nil {
			t.Fatalf("Node ws-client failed: %v\nOutput: %s", err, string(out))
		}
	})
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(strings.ReplaceAll(s, "\\", "/"))
	return string(b)
}
