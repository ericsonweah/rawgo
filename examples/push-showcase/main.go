// Command push-showcase demonstrates RawGo's standalone Web Push primitive
// (github.com/ericsonweah/rawgo/primitives/push) in an ordinary Go net/http application with
// server-rendered HTML, vanilla JavaScript Service Worker registration,
// authenticated multi-device subscription management, CSRF protection,
// VAPID key rotation & revisit reconciliation, and encrypted RFC 8291 delivery.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/push"
)

// AuthPrincipal represents the authenticated user and tenant bound to the server session.
type AuthPrincipal struct {
	UserID    string
	TenantID  string
	CSRFToken string
}

// AppOwnedSubscriptionStore is an application-owned, tenant- and user-isolated store
// for browser Web Push subscriptions.
type AppOwnedSubscriptionStore struct {
	mu      sync.RWMutex
	byFP    map[string]push.Subscription
	order   []string
}

func NewAppOwnedSubscriptionStore() *AppOwnedSubscriptionStore {
	return &AppOwnedSubscriptionStore{
		byFP: make(map[string]push.Subscription),
	}
}

func (s *AppOwnedSubscriptionStore) Upsert(sub push.Subscription) push.Subscription {
	s.mu.Lock()
	defer s.mu.Unlock()
	fp := sub.Fingerprint()
	now := time.Now().UTC()
	if existing, ok := s.byFP[fp]; ok {
		sub.ID = existing.ID
		sub.CreatedAt = existing.CreatedAt
	} else {
		sub.ID = "sub_" + fp[:12]
		sub.CreatedAt = now
		s.order = append(s.order, fp)
	}
	sub.UpdatedAt = now
	s.byFP[fp] = sub.Clone()
	return sub.Clone()
}

func (s *AppOwnedSubscriptionStore) DeleteForPrincipal(tenantID, userID, endpoint string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	endpoint = strings.TrimSpace(endpoint)
	for fp, sub := range s.byFP {
		if sub.Endpoint == endpoint {
			if sub.TenantID != tenantID || sub.UserID != userID {
				return false
			}
			s.deleteLocked(fp)
			return true
		}
	}
	return false
}

func (s *AppOwnedSubscriptionStore) DeleteByFingerprint(fp string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleteLocked(fp)
}

func (s *AppOwnedSubscriptionStore) deleteLocked(fp string) {
	delete(s.byFP, fp)
	for i, k := range s.order {
		if k == fp {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}

func (s *AppOwnedSubscriptionStore) ListForPrincipal(tenantID, userID string) []push.Subscription {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []push.Subscription
	for _, fp := range s.order {
		sub, ok := s.byFP[fp]
		if ok && sub.TenantID == tenantID && sub.UserID == userID {
			out = append(out, sub.Clone())
		}
	}
	return out
}

func (s *AppOwnedSubscriptionStore) FindByEndpointForPrincipal(tenantID, userID, endpoint string) (push.Subscription, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	endpoint = strings.TrimSpace(endpoint)
	for _, fp := range s.order {
		sub, ok := s.byFP[fp]
		if ok && sub.TenantID == tenantID && sub.UserID == userID && sub.Endpoint == endpoint {
			return sub.Clone(), true
		}
	}
	return push.Subscription{}, false
}

// ShowcaseApp wires the standalone push.Sender, VAPIDKeyRing, and HTTP handlers.
type ShowcaseApp struct {
	Sender        *push.Sender
	KeyRing       *push.VAPIDKeyRing
	Subscriptions *AppOwnedSubscriptionStore
	SessionSecret []byte
}

// ShowcaseOptions configures ShowcaseApp for production or local TLS test fixtures.
type ShowcaseOptions struct {
	VAPIDKey          *push.VAPIDKey
	DestinationPolicy *push.DestinationPolicy
	AllowLocalTLS     *tls.Config
}

// NewShowcaseApp initializes a standalone ShowcaseApp.
func NewShowcaseApp(opts ShowcaseOptions) (*ShowcaseApp, error) {
	vk := opts.VAPIDKey
	if vk == nil {
		var err error
		vk, err = push.GenerateVAPIDKey()
		if err != nil {
			return nil, err
		}
	}
	ring, err := push.NewVAPIDKeyRing(vk)
	if err != nil {
		return nil, err
	}

	store := NewAppOwnedSubscriptionStore()
	destPolicy := opts.DestinationPolicy
	if destPolicy == nil && opts.AllowLocalTLS != nil {
		destPolicy = push.NewLoopbackTestDestinationPolicy(false, opts.AllowLocalTLS)
	}

	sender, err := push.NewSender(push.SenderConfig{
		VAPIDKeyRing:      ring,
		VAPIDSubject:      "mailto:webpush@rawgo.example.com",
		DestinationPolicy: destPolicy,
		SubscriptionHook: push.SubscriptionLifecycleHook{
			OnStaleSubscription: func(_ context.Context, sub push.Subscription, _ push.DeliveryResult) {
				// Automatically prune subscriptions confirmed gone (404/410) by the push service
				store.DeleteByFingerprint(sub.Fingerprint())
			},
		},
	})
	if err != nil {
		return nil, err
	}

	var secret [32]byte
	_, _ = rand.Read(secret[:])

	return &ShowcaseApp{
		Sender:        sender,
		KeyRing:       ring,
		Subscriptions: store,
		SessionSecret: secret[:],
	}, nil
}

// Close releases Sender resources.
func (a *ShowcaseApp) Close() error {
	return a.Sender.Close()
}

// IssueSessionCookie creates an HMAC-SHA256 authenticated session cookie and CSRF token for (tenantID, userID).
func (a *ShowcaseApp) IssueSessionCookie(tenantID, userID string) (*http.Cookie, string) {
	sum := hmac.New(sha256.New, a.SessionSecret)
	_, _ = sum.Write([]byte("csrf:" + tenantID + ":" + userID))
	csrfToken := hex.EncodeToString(sum.Sum(nil)[:16])

	payload := tenantID + "|" + userID + "|" + csrfToken
	mac := hmac.New(sha256.New, a.SessionSecret)
	_, _ = mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))

	return &http.Cookie{
		Name:     "rawgo_push_session",
		Value:    payload + "|" + sig,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	}, csrfToken
}

func (a *ShowcaseApp) authenticateRequest(r *http.Request) (AuthPrincipal, error) {
	c, err := r.Cookie("rawgo_push_session")
	if err != nil || c == nil || c.Value == "" {
		return AuthPrincipal{}, errors.New("missing session cookie")
	}
	parts := strings.Split(c.Value, "|")
	if len(parts) != 4 {
		return AuthPrincipal{}, errors.New("malformed session cookie")
	}
	payload := parts[0] + "|" + parts[1] + "|" + parts[2]
	mac := hmac.New(sha256.New, a.SessionSecret)
	_, _ = mac.Write([]byte(payload))
	expectedSig := hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(parts[3]), []byte(expectedSig)) != 1 {
		return AuthPrincipal{}, errors.New("invalid session signature")
	}
	if parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return AuthPrincipal{}, errors.New("empty principal claims")
	}
	return AuthPrincipal{
		TenantID:  parts[0],
		UserID:    parts[1],
		CSRFToken: parts[2],
	}, nil
}

func verifyCSRF(r *http.Request, p AuthPrincipal) bool {
	hdr := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
	if hdr == "" || p.CSRFToken == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hdr), []byte(p.CSRFToken)) == 1
}

// Handler returns the HTTP handler for the Web Push showcase application.
func (a *ShowcaseApp) Handler() http.Handler {
	mux := http.NewServeMux()

	indexTmpl := template.Must(template.New("index").Parse(showcaseHTMLTemplate))

	// 1. Server-rendered HTML UI (issues default demo session cookie if unauthenticated)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		p, err := a.authenticateRequest(r)
		if err != nil {
			cookie, csrf := a.IssueSessionCookie("tenant_default", "user_demo")
			http.SetCookie(w, cookie)
			p = AuthPrincipal{TenantID: "tenant_default", UserID: "user_demo", CSRFToken: csrf}
		}
		subs := a.Subscriptions.ListForPrincipal(p.TenantID, p.UserID)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		_ = indexTmpl.Execute(w, map[string]any{
			"UserID":            p.UserID,
			"TenantID":          p.TenantID,
			"CSRFToken":         p.CSRFToken,
			"VAPIDPublicKey":    a.Sender.VAPIDPublicKeyBase64URL(),
			"VAPIDKeyID":        a.Sender.VAPIDPrimaryKeyID(),
			"SubscriptionCount": len(subs),
			"Subscriptions":     subs,
		})
	})

	// 2. Service Worker asset at root scope
	mux.HandleFunc("/sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.Header().Set("Service-Worker-Allowed", "/")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = io.WriteString(w, push.ServiceWorkerScript())
	})

	// 3. Vanilla JS Browser Push Client helper
	mux.HandleFunc("/push-client.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = io.WriteString(w, push.BrowserClientScript())
	})

	// 4. Authenticated + CSRF-protected subscription registration
	mux.HandleFunc("/api/push/subscribe", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		p, err := a.authenticateRequest(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if !verifyCSRF(r, p) {
			writeJSONError(w, http.StatusForbidden, "invalid or missing CSRF token")
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 16384))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "failed to read body")
			return
		}
		sub, err := push.ParseSubscriptionJSON(body)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		// Reject forged identity fields if the client tried to supply another user_id or tenant_id
		if (sub.UserID != "" && sub.UserID != p.UserID) || (sub.TenantID != "" && sub.TenantID != p.TenantID) {
			writeJSONError(w, http.StatusForbidden, "forged user_id or tenant_id in subscription payload")
			return
		}
		sub.UserID = p.UserID
		sub.TenantID = p.TenantID
		if sub.VAPIDKeyID == "" {
			sub.VAPIDKeyID = a.Sender.VAPIDPrimaryKeyID()
		}
		if _, err := a.KeyRing.ResolveKey(sub, ""); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		stored := a.Subscriptions.Upsert(sub)
		writeJSON(w, http.StatusCreated, map[string]any{
			"status":            "subscribed",
			"subscription_id":   stored.ID,
			"fingerprint":       stored.Fingerprint(),
			"redacted_endpoint": stored.RedactedEndpoint(),
			"vapid_key_id":      stored.VAPIDKeyID,
		})
	})

	// 5. Authenticated + CSRF-protected revisit reconciliation
	mux.HandleFunc("/api/push/reconcile", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		p, err := a.authenticateRequest(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if !verifyCSRF(r, p) {
			writeJSONError(w, http.StatusForbidden, "invalid or missing CSRF token")
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 16384))
		sub, err := push.ParseSubscriptionJSON(body)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		existing, found := a.Subscriptions.FindByEndpointForPrincipal(p.TenantID, p.UserID, sub.Endpoint)
		keyIDToCheck := sub.VAPIDKeyID
		if found && existing.VAPIDKeyID != "" {
			keyIDToCheck = existing.VAPIDKeyID
		}
		probeSub := sub.Clone()
		probeSub.VAPIDKeyID = keyIDToCheck
		if keyIDToCheck != "" {
			if _, err := a.KeyRing.ResolveKey(probeSub, ""); errors.Is(err, push.ErrVAPIDKeyMismatch) {
				if found {
					a.Subscriptions.DeleteByFingerprint(existing.Fingerprint())
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"status":               "resubscribe_required",
					"should_resubscribe":   true,
					"active_vapid_key_id":  a.Sender.VAPIDPrimaryKeyID(),
					"active_vapid_pub_key": a.Sender.VAPIDPublicKeyBase64URL(),
				})
				return
			}
		}
		sub.UserID = p.UserID
		sub.TenantID = p.TenantID
		if sub.VAPIDKeyID == "" {
			sub.VAPIDKeyID = a.Sender.VAPIDPrimaryKeyID()
		}
		stored := a.Subscriptions.Upsert(sub)
		writeJSON(w, http.StatusOK, map[string]any{
			"status":             "reconciled",
			"should_resubscribe": false,
			"subscription_id":    stored.ID,
			"vapid_key_id":       stored.VAPIDKeyID,
		})
	})

	// 6. Authenticated + CSRF-protected unsubscribe
	mux.HandleFunc("/api/push/unsubscribe", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		p, err := a.authenticateRequest(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if !verifyCSRF(r, p) {
			writeJSONError(w, http.StatusForbidden, "invalid or missing CSRF token")
			return
		}
		var req struct {
			Endpoint string `json:"endpoint"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req)
		deleted := a.Subscriptions.DeleteForPrincipal(p.TenantID, p.UserID, req.Endpoint)
		writeJSON(w, http.StatusOK, map[string]any{
			"status":  "unsubscribed",
			"removed": deleted,
		})
	})

	// 7. Authenticated + CSRF-protected Web Push send to the authenticated user's subscriptions
	mux.HandleFunc("/api/push/send", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		p, err := a.authenticateRequest(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if !verifyCSRF(r, p) {
			writeJSONError(w, http.StatusForbidden, "invalid or missing CSRF token")
			return
		}
		var req struct {
			Title     string       `json:"title"`
			Body      string       `json:"body"`
			Tag       string       `json:"tag"`
			ActionURL string       `json:"action_url"`
			Topic     string       `json:"topic"`
			TTL       int          `json:"ttl"`
			Urgency   push.Urgency `json:"urgency"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON request")
			return
		}
		payloadContract := &push.WebPushNotificationPayload{
			Title:     req.Title,
			Body:      req.Body,
			Tag:       req.Tag,
			ActionURL: req.ActionURL,
		}
		payloadBytes, err := payloadContract.NormalizeAndValidate(false)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		msg := push.NewMessage(payloadBytes)
		if req.TTL > 0 {
			msg.TTL = req.TTL
			msg.TTLSet = true
		}
		msg.Topic = req.Topic
		msg.Urgency = req.Urgency

		subs := a.Subscriptions.ListForPrincipal(p.TenantID, p.UserID)
		if len(subs) == 0 {
			writeJSONError(w, http.StatusNotFound, "no active push subscriptions registered for current user")
			return
		}
		bulk := a.Sender.SendBulk(r.Context(), subs, msg)
		writeJSON(w, http.StatusOK, map[string]any{
			"total_targets":            bulk.TotalTargets,
			"accepted_count":           bulk.AcceptedCount,
			"rejected_permanent_count": bulk.RejectedPermanentCount,
			"validation_failed_count":  bulk.ValidationFailedCount,
			"results":                  bulk.Results,
		})
	})

	return mux
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

const showcaseHTMLTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>RawGo Web Push Showcase (RFC 8030 / 8188 / 8291 / 8292)</title>
  <style>
    :root { font-family: system-ui, -apple-system, sans-serif; color: #0f172a; background: #f8fafc; }
    body { max-width: 820px; margin: 2rem auto; padding: 0 1rem; line-height: 1.5; }
    .card { background: #fff; border: 1px solid #cbd5e1; border-radius: 8px; padding: 1.25rem; margin-bottom: 1.25rem; }
    button { background: #0f172a; color: #fff; border: none; border-radius: 6px; padding: 0.6rem 1rem; cursor: pointer; font-weight: 600; margin-right: 0.5rem; }
    button.secondary { background: #475569; }
    code { background: #f1f5f9; padding: 0.15rem 0.35rem; border-radius: 4px; font-size: 0.9em; }
    input { width: 100%; padding: 0.5rem; margin-bottom: 0.75rem; border: 1px solid #cbd5e1; border-radius: 4px; box-sizing: border-box; }
    pre { background: #0f172a; color: #e2e8f0; padding: 1rem; border-radius: 6px; overflow-x: auto; font-size: 0.85rem; }
  </style>
</head>
<body>
  <h1>RawGo Web Push Showcase</h1>
  <p>Authenticated Principal: <code>{{.TenantID}} / {{.UserID}}</code> | Active VAPID Key ID: <code>{{.VAPIDKeyID}}</code></p>

  <div class="card">
    <h2>1. Browser Capability &amp; Subscription Controls</h2>
    <p id="support-status">Checking browser Web Push support...</p>
    <button id="btn-enable-push" type="button">Enable Push Notifications</button>
    <button id="btn-unsubscribe-push" class="secondary" type="button">Unsubscribe Device</button>
    <button id="btn-reconcile-push" class="secondary" type="button">Reconcile Subscription</button>
  </div>

  <div class="card">
    <h2>2. Send Encrypted Web Push Notification (aes128gcm + VAPID ES256)</h2>
    <form id="push-send-form">
      <label>Title <input type="text" id="push-title" value="Incident #42 Resolved" required></label>
      <label>Body <input type="text" id="push-body" value="All primary database replicas are healthy."></label>
      <label>Safe Same-Origin Click URL <input type="text" id="push-url" value="/?incident=42"></label>
      <label>RFC 8030 Replacement Topic <input type="text" id="push-topic" value="incident-42"></label>
      <button type="submit">Send Encrypted Push</button>
    </form>
  </div>

  <div class="card">
    <h2>3. Live Activity Log</h2>
    <pre id="activity-log">Ready.</pre>
  </div>

  <script src="/push-client.js"></script>
  <script>
    const PUSH_CONFIG = {
      vapidPublicKey: "{{.VAPIDPublicKey}}",
      vapidKeyId: "{{.VAPIDKeyID}}",
      csrfToken: "{{.CSRFToken}}",
      serviceWorkerUrl: "/sw.js",
      scope: "/",
      subscribeEndpoint: "/api/push/subscribe",
      unsubscribeEndpoint: "/api/push/unsubscribe",
      reconcileEndpoint: "/api/push/reconcile"
    };

    const logEl = document.getElementById('activity-log');
    function logEvent(label, data) {
      logEl.textContent = '[' + new Date().toISOString() + '] ' + label + ':\n' + JSON.stringify(data, null, 2) + '\n\n' + logEl.textContent;
    }

    const support = window.RawGoPush.detectSupport();
    document.getElementById('support-status').textContent =
      support.supported
        ? ('Supported (SecureContext=true, Permission=' + support.permission + ')')
        : ('Unsupported or Insecure Context: ' + JSON.stringify(support));

    // Reconcile on revisit if permission is already granted
    window.RawGoPush.reconcileSubscription(PUSH_CONFIG)
      .then((res) => logEvent('Page-Load Reconcile', res))
      .catch((err) => logEvent('Reconcile Error', { error: String(err) }));

    if (navigator.serviceWorker) {
      navigator.serviceWorker.addEventListener('message', (event) => {
        if (event.data) logEvent('ServiceWorker Event', event.data);
      });
    }

    document.getElementById('btn-enable-push').addEventListener('click', async () => {
      try {
        const res = await window.RawGoPush.subscribeUser(PUSH_CONFIG);
        logEvent('Subscribe Result', res);
      } catch (err) {
        logEvent('Subscribe Failed', { error: String(err) });
      }
    });

    document.getElementById('btn-unsubscribe-push').addEventListener('click', async () => {
      try {
        const res = await window.RawGoPush.unsubscribeUser(PUSH_CONFIG);
        logEvent('Unsubscribe Result', res);
      } catch (err) {
        logEvent('Unsubscribe Failed', { error: String(err) });
      }
    });

    document.getElementById('btn-reconcile-push').addEventListener('click', async () => {
      try {
        const res = await window.RawGoPush.reconcileSubscription(PUSH_CONFIG);
        logEvent('Manual Reconcile Result', res);
      } catch (err) {
        logEvent('Reconcile Failed', { error: String(err) });
      }
    });

    document.getElementById('push-send-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      const res = await fetch('/api/push/send', {
        method: 'POST',
        credentials: 'same-origin',
        headers: {
          'Content-Type': 'application/json',
          'X-CSRF-Token': PUSH_CONFIG.csrfToken
        },
        body: JSON.stringify({
          title: document.getElementById('push-title').value,
          body: document.getElementById('push-body').value,
          action_url: document.getElementById('push-url').value,
          topic: document.getElementById('push-topic').value,
          urgency: 'high'
        })
      });
      const data = await res.json();
      logEvent('Push Send Result (HTTP ' + res.status + ')', data);
    });
  </script>
</body>
</html>
`

func main() {
	app, err := NewShowcaseApp(ShowcaseOptions{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "push-showcase init failed: %v\n", err)
		os.Exit(1)
	}
	defer app.Close()

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8095"
	}
	fmt.Printf("RawGo Web Push Showcase listening on http://%s\n", addr)
	if err := http.ListenAndServe(addr, app.Handler()); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
