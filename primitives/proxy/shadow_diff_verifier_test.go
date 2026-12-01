package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/proxy"
)

func TestHostShadowDiffRegistryParityAndDivergence(t *testing.T) {
	shadowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-RawGo-Shadow-Mirror") != "true" {
			t.Errorf("expected X-RawGo-Shadow-Mirror=true")
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("expected Authorization header redacted on shadow copy")
		}
		if r.URL.Path == "/diverge" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"ok":false}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"v":1}`))
	}))
	defer shadowSrv.Close()

	primaryHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"v":1}`))
	})

	reg := proxy.NewHostShadowDiffRegistry()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = reg.Shutdown(ctx)
	}()

	if err := reg.SetHostPolicy("shop.example.test", proxy.ShadowDiffPolicy{
		Enabled:           true,
		TargetURL:         shadowSrv.URL,
		SampleRateBps:     10000,
		SafeMethodsOnly:   true,
		RedactCredentials: true,
	}); err != nil {
		t.Fatalf("SetHostPolicy: %v", err)
	}

	edge := httptest.NewServer(reg.Wrap(primaryHandler))
	defer edge.Close()

	sendReq := func(method, path string) int {
		req, _ := http.NewRequest(method, edge.URL+path, nil)
		req.Host = "shop.example.test"
		req.Header.Set("Authorization", "Bearer top-secret")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	if code := sendReq(http.MethodGet, "/parity"); code != http.StatusOK {
		t.Fatalf("expected 200 on /parity, got %d", code)
	}
	if code := sendReq(http.MethodGet, "/diverge"); code != http.StatusOK {
		t.Fatalf("primary must stay 200 even when shadow 500s, got %d", code)
	}
	if code := sendReq(http.MethodPost, "/parity"); code != http.StatusOK {
		t.Fatalf("expected 200 on POST, got %d", code)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := reg.WaitPending(ctx); err != nil {
		t.Fatalf("WaitPending: %v", err)
	}

	m := reg.HostMetrics("shop.example.test")
	if m.MirroredTotal != 2 || m.StatusMatchTotal != 1 || m.StatusMismatchTotal != 1 || len(m.RecentDivergences) != 1 {
		t.Fatalf("unexpected ShadowDiffMetrics: %+v", m)
	}
}
