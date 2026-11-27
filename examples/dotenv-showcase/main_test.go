package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStandaloneDotEnvShowcaseEndToEnd(t *testing.T) {
	dir := t.TempDir()
	const liveToken = "tok_live_998877665544332211_DO_NOT_EXPOSE"
	const dbPass = "pg_super_secret_password_4455"

	mustWrite := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(".env.example", strings.Join([]string{
		"# @required",
		"SERVICE_NAME=billing-api",
		"# @required",
		"HTTP_ADDR=127.0.0.1:8080",
		"DB_HOST=127.0.0.1",
		"DB_PORT=5432",
		"# @required",
		"DATABASE_URL=postgres://user:placeholder@127.0.0.1:5432/app",
		"# @required",
		"API_SECRET_TOKEN=<replace-with-token>",
		"OPTIONAL_BANNER=",
	}, "\n")+"\n")

	mustWrite(".env", strings.Join([]string{
		"APP_ENV=development",
		"SERVICE_NAME=billing-api",
		"HTTP_ADDR=127.0.0.1:8080",
		"DB_HOST=127.0.0.1",
		"DB_PORT=5432",
		"DATABASE_URL=\"postgres://app:" + dbPass + "@${DB_HOST}:${DB_PORT}/billing\"",
		"API_SECRET_TOKEN=" + liveToken,
		"OPTIONAL_BANNER=",
	}, "\n")+"\n")

	mustWrite(".env.development", "DB_HOST=dev-postgres.internal\n")
	mustWrite(".env.local", "HTTP_ADDR=127.0.0.1:9091\n")

	var logBuf bytes.Buffer
	svc, err := Bootstrap(dir, "", &logBuf, func(k string) (string, bool) {
		if k == "DB_PORT" {
			return "6432", true // PgBouncer override from process environment
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("Bootstrap failed: %v", err)
	}

	// Verify layered + OS-override resolution
	wantDSN := "postgres://app:" + dbPass + "@dev-postgres.internal:6432/billing"
	if got := svc.Env.Value("DATABASE_URL"); got != wantDSN {
		t.Fatalf("DATABASE_URL = %q, want %q", got, wantDSN)
	}
	if got := svc.Env.Value("HTTP_ADDR"); got != "127.0.0.1:9091" {
		t.Fatalf("HTTP_ADDR = %q, want 127.0.0.1:9091", got)
	}

	// Verify structured slog output redacted both DATABASE_URL and API_SECRET_TOKEN
	if strings.Contains(logBuf.String(), liveToken) || strings.Contains(logBuf.String(), dbPass) {
		t.Fatalf("SECURITY VIOLATION: startup log exposed secret: %s", logBuf.String())
	}

	// Verify HTTP endpoints work and redact secrets
	h := svc.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "billing-api") {
		t.Fatalf("GET /healthz: code=%d body=%s", rec.Code, rec.Body.String())
	}

	sumRec := httptest.NewRecorder()
	h.ServeHTTP(sumRec, httptest.NewRequest(http.MethodGet, "/env/summary", nil))
	if sumRec.Code != http.StatusOK {
		t.Fatalf("GET /env/summary: code=%d body=%s", sumRec.Code, sumRec.Body.String())
	}
	body := sumRec.Body.String()
	if strings.Contains(body, liveToken) || strings.Contains(body, dbPass) {
		t.Fatalf("SECURITY VIOLATION: /env/summary exposed secret: %s", body)
	}
	if !strings.Contains(body, "[REDACTED]") || !strings.Contains(body, `"state":"empty"`) {
		t.Fatalf("expected [REDACTED] and empty state in summary: %s", body)
	}
}
