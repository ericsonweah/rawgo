package mvc_test

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestMVCFrameworkConfigEnvironmentsSubsystemsAndReload(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	dotEnvDir := filepath.Join(tmpDir, "dotenv")
	if err := os.MkdirAll(dotEnvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dotEnvDir, ".env"), []byte(
		"APP_SECRET=mvc-production-secret-key-2026-secure\nSMTP_PASS=smtp-secret-token\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	cfgDir := filepath.Join(tmpDir, "conf")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(`{
		"app": {"name": "OpsCloud"},
		"http": {"addr": "127.0.0.1:8088", "public_url": "https://ops.rawgo.local"},
		"database": {"max_open_conns": 48, "max_idle_conns": 8},
		"queue": {"workers": 6}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	prodPath := filepath.Join(cfgDir, "config.production.json")
	if err := os.WriteFile(prodPath, []byte(`{
		"queue": {"workers": 10},
		"storage": {"max_upload_bytes": 10485760}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	fs := flag.NewFlagSet("mvc-cli", flag.ContinueOnError)
	fs.String("HTTP_ADDR", "127.0.0.1:8080", "HTTP listen addr")
	if err := fs.Parse([]string{"-HTTP_ADDR=0.0.0.0:9443"}); err != nil {
		t.Fatal(err)
	}

	dataDir := filepath.Join(tmpDir, "data")
	cfg, settings, err := mvc.LoadFrameworkConfig(ctx, mvc.ConfigBootstrapOptions{
		Environment: "production",
		DotEnvDir:   dotEnvDir,
		ConfigDir:   cfgDir,
		FlagSet:     fs,
		Environ: []string{
			"RAWGO_DATA_DIR=" + dataDir,
		},
	})
	if err != nil {
		t.Fatalf("LoadFrameworkConfig(production) failed: %v", err)
	}

	if settings.App.Name != "OpsCloud" || settings.App.Environment != "production" {
		t.Errorf("App = %+v", settings.App)
	}
	if settings.HTTP.Addr != "0.0.0.0:9443" {
		t.Errorf("HTTP.Addr = %q, want 0.0.0.0:9443 (CLI override)", settings.HTTP.Addr)
	}
	if settings.AuthSession.PBKDF2Iterations != security.DefaultPBKDF2Iterations || !settings.AuthSession.SecureCookie {
		t.Errorf("production AuthSession defaults not applied: %+v", settings.AuthSession)
	}
	if settings.Database.MaxOpenConns != 48 || settings.Database.MaxIdleConns != 8 {
		t.Errorf("Database = %+v", settings.Database)
	}
	if settings.Queue.Workers != 10 {
		t.Errorf("Queue.Workers = %d, want 10 (from config.production.json)", settings.Queue.Workers)
	}
	if settings.Storage.MaxUploadBytes != 10485760 {
		t.Errorf("Storage.MaxUploadBytes = %d, want 10485760", settings.Storage.MaxUploadBytes)
	}
	if settings.Mail.Password.Expose() != "smtp-secret-token" || settings.Mail.Password.String() != "[REDACTED]" {
		t.Errorf("Mail.Password secret handling failed")
	}

	// Boot full MVC App with the resolved *config.Config
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() {
		_ = app.Shutdown(ctx)
	}()

	// Live valid ReloadConfig via app.ReloadConfig(ctx)
	if err := os.WriteFile(prodPath, []byte(`{
		"queue": {"workers": 14},
		"storage": {"max_upload_bytes": 10485760}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reloaded, err := app.ReloadConfig(ctx)
	if err != nil {
		t.Fatalf("app.ReloadConfig failed: %v", err)
	}
	if reloaded.Queue.Workers != 14 {
		t.Errorf("reloaded Queue.Workers = %d, want 14", reloaded.Queue.Workers)
	}

	// Invalid ReloadConfig (idle 100 > open 48 violates cross-field validator) preserves Workers=14!
	if err := os.WriteFile(prodPath, []byte(`{
		"database": {"max_idle_conns": 100},
		"queue": {"workers": 99}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ReloadConfig(ctx); err == nil {
		t.Fatal("expected ReloadConfig failure on invalid pool bounds")
	}
	active, err := app.Settings()
	if err != nil || active.Queue.Workers != 14 {
		t.Fatalf("failed ReloadConfig did not preserve prior settings: workers=%d err=%v", active.Queue.Workers, err)
	}

	// Development profile uses fast PBKDF2 iterations and allows non-HTTPS local cookies
	devCfg, devSettings, err := mvc.LoadFrameworkConfig(ctx, mvc.ConfigBootstrapOptions{
		Environment: "development",
		Environ: []string{
			"RAWGO_APP_SECRET=dev-local-secret-key-12345678",
			"RAWGO_DATA_DIR=" + filepath.Join(tmpDir, "dev-data"),
		},
	})
	if err != nil {
		t.Fatalf("LoadFrameworkConfig(development) failed: %v", err)
	}
	defer devCfg.Close()
	if devSettings.AuthSession.PBKDF2Iterations != 15000 || devSettings.AuthSession.SecureCookie {
		t.Errorf("development defaults mismatch: %+v", devSettings.AuthSession)
	}
	if strings.Contains(devSettings.App.Secret.String(), "dev-local-secret") {
		t.Fatal("App.Secret leaked in String()")
	}
}
