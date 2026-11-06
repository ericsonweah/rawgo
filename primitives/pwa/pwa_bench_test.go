package pwa

import (
	"crypto/ecdh"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func FuzzValidateManifest(f *testing.F) {
	f.Add("RawGo App", "RawGo", "/app/", "/app/start", "standalone", "#0f172a")
	f.Add("Evil App", "Evil", "https://evil.example.com/", "//evil.example.com", "fullscreen", "javascript:alert(1)")
	f.Add("Traversal", "Trav", "/app/../admin", "/app/../../etc/passwd", "browser", "#fff")

	f.Fuzz(func(t *testing.T, name, shortName, scope, startURL, display, themeColor string) {
		m := Manifest{
			Name:       name,
			ShortName:  shortName,
			Scope:      scope,
			StartURL:   startURL,
			Display:    DisplayMode(display),
			ThemeColor: themeColor,
			Icons:      DefaultManifestIcons("/_pwa"),
		}
		err := ValidateManifest(m)
		if err == nil {
			if strings.Contains(m.StartURL, "..") || strings.Contains(m.Scope, "..") {
				t.Fatalf("ValidateManifest accepted path traversal: scope=%q start=%q", m.Scope, m.StartURL)
			}
			if strings.HasPrefix(m.StartURL, "//") || strings.HasPrefix(m.Scope, "//") {
				t.Fatalf("ValidateManifest accepted protocol-relative URL: scope=%q start=%q", m.Scope, m.StartURL)
			}
		}
	})
}

func FuzzValidatePushEndpoint(f *testing.F) {
	f.Add("https://fcm.googleapis.com/fcm/send/token123")
	f.Add("http://fcm.googleapis.com/fcm/send/token123")
	f.Add("https://127.0.0.1:8443/push")
	f.Add("https://[::1]/push")
	f.Add("https://user:pass@fcm.googleapis.com/push")
	f.Add("https://169.254.169.254/latest/meta-data")

	f.Fuzz(func(t *testing.T, rawEndpoint string) {
		u, err := ValidatePushEndpoint(rawEndpoint, nil, false)
		if err == nil {
			if u.Scheme != "https" {
				t.Fatalf("ValidatePushEndpoint accepted non-https scheme: %q", u.Scheme)
			}
			if u.User != nil {
				t.Fatalf("ValidatePushEndpoint accepted userinfo in URL: %q", rawEndpoint)
			}
		}
	})
}

func FuzzOutboxPayloadSafety(f *testing.F) {
	f.Add(`{"title":"Safe Note","body":"Hello"}`, "application/json")
	f.Add(`{"title":"Bad","password":"secret"}`, "application/json")
	f.Add(`{"nested":{"api_key":"12345"}}`, "application/json")
	f.Add(`title=hello&totp=123456`, "application/x-www-form-urlencoded")

	f.Fuzz(func(t *testing.T, body, contentType string) {
		_ = ValidatePayloadSafety(contentType, []byte(body), 65536, nil)
	})
}

func FuzzDecryptWebPush(f *testing.F) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		f.Fatal(err)
	}
	authSecret := make([]byte, 16)
	_, _ = io.ReadFull(rand.Reader, authSecret)
	keys := PushSubscriptionKeys{
		P256dh: encodeBase64URL(priv.PublicKey().Bytes()),
		Auth:   encodeBase64URL(authSecret),
	}
	validCipher, err := EncryptWebPushPayload([]byte(`{"title":"seed"}`), keys)
	if err == nil {
		f.Add(validCipher)
	}
	f.Add([]byte("short"))
	f.Add(make([]byte, 120))

	privBytes := priv.Bytes()
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = DecryptWebPushPayload(data, privBytes, authSecret)
	})
}

func BenchmarkManifestServe(b *testing.B) {
	eng, err := NewEngine(Config{
		Namespace:  "bench-pwa",
		AppVersion: "v1.0.0",
		Manifest:   Manifest{Name: "Bench App"},
	})
	if err != nil {
		b.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/_pwa/manifest.webmanifest", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		eng.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status = %d", rec.Code)
		}
	}
}

func BenchmarkSWServe(b *testing.B) {
	eng, err := NewEngine(Config{
		Namespace:  "bench-pwa",
		AppVersion: "v1.0.0",
		Manifest:   Manifest{Name: "Bench App"},
	})
	if err != nil {
		b.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/_pwa/sw.js", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		eng.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status = %d", rec.Code)
		}
	}
}

func BenchmarkOutboxDeduplicate(b *testing.B) {
	eng, err := NewEngine(Config{
		Namespace:  "bench-outbox",
		AppVersion: "v1.0.0",
		Manifest:   Manifest{Name: "Bench Outbox"},
		Outbox: OutboxConfig{
			Enabled: true,
			Operations: []OutboxOperationSpec{
				{Name: "item.save", Method: http.MethodPost, PathPrefix: "/api/items"},
			},
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	handler := eng.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))

	payload := `{"name":"Widget A","qty":4}`
	seedReq := httptest.NewRequest(http.MethodPost, "/api/items", strings.NewReader(payload))
	seedReq.Header.Set("Content-Type", "application/json")
	seedReq.Header.Set(HeaderOutboxID, "op_bench_1")
	seedReq.Header.Set(HeaderOutboxOperation, "item.save")
	handler.ServeHTTP(httptest.NewRecorder(), seedReq)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/items", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(HeaderOutboxID, "op_bench_1")
		req.Header.Set(HeaderOutboxOperation, "item.save")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			b.Fatalf("status = %d", rec.Code)
		}
	}
}

func BenchmarkWebPushEncrypt(b *testing.B) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	authSecret := make([]byte, 16)
	_, _ = io.ReadFull(rand.Reader, authSecret)
	subKeys := PushSubscriptionKeys{
		P256dh: encodeBase64URL(priv.PublicKey().Bytes()),
		Auth:   encodeBase64URL(authSecret),
	}
	payload := []byte(`{"title":"Field Alert","body":"Substation 12 online","url":"/stations/12"}`)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := EncryptWebPushPayload(payload, subKeys); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVAPIDSign(b *testing.B) {
	keys, err := GenerateVAPIDKeys()
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now().UTC()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := BuildVAPIDAuthorizationHeader("https://fcm.googleapis.com/fcm/send/1", "mailto:ops@rawgo.local", keys, now, 6*time.Hour); err != nil {
			b.Fatal(err)
		}
	}
}
