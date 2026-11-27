package mvc_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/proxy"
)

func TestMVCWave4PasskeysShieldOneShotTaskAndOpenMetrics(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave4MVC",
		"APP_SECRET": "wave4-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	hasher, err := auth.NewPasswordHasher(auth.PasswordConfig{Algorithm: auth.AlgorithmPBKDF2SHA256, PBKDF2Iterations: 10000})
	if err != nil {
		t.Fatalf("auth.NewPasswordHasher: %v", err)
	}
	authSvc, err := auth.NewAuthenticator(auth.Config{
		Store:  auth.NewMemoryStore(),
		Hasher: hasher,
		WebAuthn: auth.WebAuthnConfig{
			RPID:          "localhost",
			RPDisplayName: "Wave4MVC",
		},
	})
	if err != nil {
		t.Fatalf("auth.NewAuthenticator: %v", err)
	}

	shield := proxy.NewEdgeShield()
	rawTok := "mvc_scrape_secret_token"
	tokSum := sha256.Sum256([]byte(rawTok))
	app.RegisterWave4PlatformOperations(
		authSvc,
		shield,
		observe.ConstantTimeSHA256TokenVerifier([]string{hex.EncodeToString(tokSum[:])}),
	)

	// 1. Passkey begin_login operation
	loginOpts, err := app.ExecuteOperation(ctx, "passkeys.begin_login", map[string]any{"conditional": true})
	if err != nil || loginOpts == nil {
		t.Fatalf("passkeys.begin_login: %v", err)
	}

	// 2. EdgeShield configure + enforcement
	if _, err := app.ExecuteOperation(ctx, "edge_shield.configure", map[string]any{
		"host": "mvc.local",
		"policy": proxy.EdgeShieldPolicy{
			Enabled:      true,
			BlockSQLiXSS: true,
		},
	}); err != nil {
		t.Fatalf("edge_shield.configure: %v", err)
	}
	protected := mvc.WrapWithEdgeShield(shield, app.Router)
	xssReq := httptest.NewRequest(http.MethodGet, "http://mvc.local/healthz?q=%3Cscript%3Ealert(1)%3C/script%3E", nil)
	xssRec := httptest.NewRecorder()
	protected.ServeHTTP(xssRec, xssReq)
	if xssRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 from EdgeShield, got %d", xssRec.Code)
	}

	// 3. One-shot release task operation
	if runtime.GOOS != "windows" {
		taskOut, err := app.ExecuteOperation(ctx, "release_task.exec", map[string]any{
			"command": "/bin/sh",
			"args":    []string{"-c", "printf 'mvc-task-ok'"},
			"timeout": 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("release_task.exec: %v", err)
		}
		res := taskOut.(pm.OneShotResult)
		if res.ExitCode != 0 || !strings.Contains(res.Output, "mvc-task-ok") {
			t.Fatalf("unexpected task result: %+v", res)
		}
	}

	// 4. Synthetic probe + bearer-authenticated /metrics
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("healthy-upstream"))
	}))
	defer upstream.Close()

	if _, err := app.ExecuteOperation(ctx, "uptime_probe.run", map[string]any{
		"target": observe.SyntheticProbeTarget{
			ID:     "mvc_up",
			Kind:   "http",
			Target: upstream.URL,
		},
	}); err != nil {
		t.Fatalf("uptime_probe.run: %v", err)
	}

	mReq := httptest.NewRequest(http.MethodGet, "http://mvc.local/metrics/openmetrics", nil)
	mReq.Header.Set("Authorization", "Bearer "+rawTok)
	mReq.Header.Set("Accept", "application/openmetrics-text")
	mRec := httptest.NewRecorder()
	protected.ServeHTTP(mRec, mReq)
	if mRec.Code != http.StatusOK || !strings.Contains(mRec.Body.String(), "synthetic_probe_up_mvc_up 1") {
		t.Fatalf("unexpected /metrics response %d: %s", mRec.Code, mRec.Body.String())
	}
}
