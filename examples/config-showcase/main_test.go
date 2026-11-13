package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestStandaloneConfigShowcaseLifecycleReloadAndRedaction(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	jsonPath := filepath.Join(tmpDir, "service.json")

	err := os.WriteFile(jsonPath, []byte(`{
		"app": {"name": "orders-api", "env": "production"},
		"http": {
			"port": 8090,
			"public_url": "https://orders.rawgo.local",
			"allowed_hosts": ["orders.rawgo.local", "internal,mesh.local"]
		},
		"database": {
			"host": "pg-primary.internal",
			"min_conns": 4,
			"max_conns": 32,
			"password": "prod-db-secret-password"
		}
	}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	svc, err := NewStandaloneService(
		ctx,
		jsonPath,
		[]string{"-http.port=9095"}, // Explicit CLI flag overrides JSON 8090
		[]string{
			"BILLING_SIGNING_KEY=prod-hmac-signing-key-99999",
		},
		0,
		&logBuf,
	)
	if err != nil {
		t.Fatalf("NewStandaloneService failed: %v", err)
	}
	defer func() {
		if err := svc.Close(); err != nil {
			t.Errorf("svc.Close: %v", err)
		}
	}()

	// 1. Verify GET /healthz reflects layered precedence (CLI 9095 > JSON 8090 > Default 8085)
	rec := httptest.NewRecorder()
	svc.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status=%d body=%s", rec.Code, rec.Body.String())
	}
	var health map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if int(health["http_port"].(float64)) != 9095 {
		t.Errorf("http_port = %v, want 9095", health["http_port"])
	}
	if int(health["db_max_conns"].(float64)) != 32 {
		t.Errorf("db_max_conns = %v, want 32", health["db_max_conns"])
	}

	// 2. Verify GET /config/redacted redacts both direct secrets and interpolated DSN!
	redRec := httptest.NewRecorder()
	svc.Handler.ServeHTTP(redRec, httptest.NewRequest(http.MethodGet, "/config/redacted", nil))
	body := redRec.Body.String()
	if strings.Contains(body, "prod-db-secret-password") || strings.Contains(body, "prod-hmac-signing-key-99999") {
		t.Fatalf("redacted endpoint leaked secret material: %s", body)
	}
	var redMap map[string]string
	_ = json.Unmarshal(redRec.Body.Bytes(), &redMap)
	if redMap["DATABASE_DSN"] != config.RedactedMask || redMap["SIGNING_KEY"] != config.RedactedMask {
		t.Fatalf("expected DATABASE_DSN and SIGNING_KEY to be redacted, got %+v", redMap)
	}

	// 3. Valid hot-reload updates max_conns from 32 -> 64
	err = os.WriteFile(jsonPath, []byte(`{
		"app": {"name": "orders-api", "env": "production"},
		"http": {
			"port": 8090,
			"public_url": "https://orders.rawgo.local",
			"allowed_hosts": ["orders.rawgo.local"]
		},
		"database": {
			"host": "pg-primary.internal",
			"min_conns": 8,
			"max_conns": 64,
			"password": "prod-db-secret-password-v2"
		}
	}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	relRec := httptest.NewRecorder()
	svc.Handler.ServeHTTP(relRec, httptest.NewRequest(http.MethodPost, "/config/reload", nil))
	if relRec.Code != http.StatusOK {
		t.Fatalf("valid reload failed: status=%d body=%s", relRec.Code, relRec.Body.String())
	}

	// 4. Invalid hot-reload (min_conns 100 > max_conns 16 violates cross-field validator)
	// MUST return 422 AND preserve previous valid max_conns=64!
	err = os.WriteFile(jsonPath, []byte(`{
		"app": {"name": "orders-api", "env": "production"},
		"http": {"port": 8090, "public_url": "https://orders.rawgo.local"},
		"database": {
			"host": "pg-primary.internal",
			"min_conns": 100,
			"max_conns": 16,
			"password": "prod-db-secret-password-v3"
		}
	}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	badRelRec := httptest.NewRecorder()
	svc.Handler.ServeHTTP(badRelRec, httptest.NewRequest(http.MethodPost, "/config/reload", nil))
	if badRelRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on invalid reload, got %d", badRelRec.Code)
	}

	// Verify active configuration preserved max_conns=64 (v2)
	recAfter := httptest.NewRecorder()
	svc.Handler.ServeHTTP(recAfter, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	var healthAfter map[string]any
	_ = json.Unmarshal(recAfter.Body.Bytes(), &healthAfter)
	if int(healthAfter["db_max_conns"].(float64)) != 64 {
		t.Fatalf("failed reload corrupted active state: db_max_conns=%v, want 64", healthAfter["db_max_conns"])
	}
}
