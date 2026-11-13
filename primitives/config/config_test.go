package config_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestLayeredLoadAndPrecedence(t *testing.T) {
	tmpDir := t.TempDir()
	dotEnvPath := filepath.Join(tmpDir, ".env")
	err := os.WriteFile(dotEnvPath, []byte(`
# Application configuration
APP_NAME="OpsBoard"
HTTP_PORT=8080
DEBUG=true
READ_TIMEOUT=5s
SESSION_SECRET="super-secret-from-dotenv"
`), 0o600)
	if err != nil {
		t.Fatalf("write .env: %v", err)
	}

	jsonPath := filepath.Join(tmpDir, "config.json")
	err = os.WriteFile(jsonPath, []byte(`{
		"http": {
			"port": 9090
		},
		"allowed_hosts": ["localhost", "127.0.0.1"]
	}`), 0o600)
	if err != nil {
		t.Fatalf("write json: %v", err)
	}

	t.Setenv("RAWGO_TEST_HTTP_PORT", "9191")

	cfg, err := config.Load(
		config.WithDefaults(map[string]string{
			"APP_ENV":   "development",
			"HTTP_PORT": "3000",
		}),
		config.WithDotEnvFile(dotEnvPath, false),
		config.WithJSONFile(jsonPath, false),
		config.WithEnv("RAWGO_TEST_", true),
	)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if got := cfg.String("APP_NAME", ""); got != "OpsBoard" {
		t.Errorf("APP_NAME = %q, want OpsBoard", got)
	}
	if got := cfg.String("APP_ENV", ""); got != "development" {
		t.Errorf("APP_ENV = %q, want development", got)
	}
	port, err := cfg.Int("HTTP_PORT", 0)
	if err != nil || port != 9191 {
		t.Errorf("HTTP_PORT = %d (err=%v), want 9191 (env override)", port, err)
	}
	dbg, err := cfg.Bool("DEBUG", false)
	if err != nil || !dbg {
		t.Errorf("DEBUG = %v (err=%v), want true", dbg, err)
	}
	dur, err := cfg.Duration("READ_TIMEOUT", 0)
	if err != nil || dur != 5*time.Second {
		t.Errorf("READ_TIMEOUT = %v (err=%v), want 5s", dur, err)
	}
	hosts := cfg.Strings("ALLOWED_HOSTS", ",")
	if len(hosts) != 2 || hosts[0] != "localhost" || hosts[1] != "127.0.0.1" {
		t.Errorf("ALLOWED_HOSTS = %v, want [localhost 127.0.0.1]", hosts)
	}
}

func TestSecretRedactionNeverLeaks(t *testing.T) {
	rawSecret := "top-secret-signing-key-99999"
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":       "RawGo",
		"SESSION_SECRET": rawSecret,
		"DB_PASSWORD":    "hunter2",
		"CUSTOM_FIELD":   "sensitive-custom-val",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.MarkSensitive("CUSTOM_FIELD")

	sec := cfg.Secret("SESSION_SECRET")
	if sec.Expose() != rawSecret {
		t.Fatalf("Expose() = %q, want %q", sec.Expose(), rawSecret)
	}
	if fmt.Sprint(sec) != config.RedactedMask {
		t.Errorf("fmt.Sprint(sec) leaked: %q", fmt.Sprint(sec))
	}
	if fmt.Sprintf("%#v", sec) != "config.SecretValue{[REDACTED]}" {
		t.Errorf("GoString leaked: %#v", sec)
	}
	jb, err := json.Marshal(sec)
	if err != nil || string(jb) != `"[REDACTED]"` {
		t.Errorf("json.Marshal(sec) = %s, err=%v", jb, err)
	}

	snap := cfg.RedactedSnapshot()
	if snap["SESSION_SECRET"] != config.RedactedMask {
		t.Errorf("snapshot SESSION_SECRET = %q", snap["SESSION_SECRET"])
	}
	if snap["DB_PASSWORD"] != config.RedactedMask {
		t.Errorf("snapshot DB_PASSWORD = %q", snap["DB_PASSWORD"])
	}
	if snap["CUSTOM_FIELD"] != config.RedactedMask {
		t.Errorf("snapshot CUSTOM_FIELD = %q", snap["CUSTOM_FIELD"])
	}
	if snap["APP_NAME"] != "RawGo" {
		t.Errorf("snapshot APP_NAME = %q", snap["APP_NAME"])
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	logger.Info("config loaded", slog.Any("config", cfg), slog.Any("secret", sec))
	logOut := logBuf.String()
	if strings.Contains(logOut, rawSecret) || strings.Contains(logOut, "hunter2") || strings.Contains(logOut, "sensitive-custom-val") {
		t.Fatalf("structured log leaked sensitive material: %s", logOut)
	}
}

func TestValidationRulesAndFailurePaths(t *testing.T) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"HTTP_PORT":   "99999",
		"APP_ENV":     "staging-invalid",
		"API_KEY":     "bad-int-secret",
		"WORKERS":     "0",
		"BAD_BOOLEAN": "notabool",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	minWorkers := 1
	err = cfg.Validate(
		config.Rule{Key: "REQUIRED_MISSING", Required: true},
		config.Rule{Key: "HTTP_PORT", Type: config.TypePort, Required: true},
		config.Rule{Key: "APP_ENV", AllowedValues: []string{"development", "test", "production"}},
		config.Rule{Key: "API_KEY", Type: config.TypeInt, Sensitive: true},
		config.Rule{Key: "WORKERS", Type: config.TypeInt, MinInt: &minWorkers},
		config.Rule{Key: "BAD_BOOLEAN", Type: config.TypeBool},
		config.Rule{Key: "DEFAULT_APPLIED", Default: "ok-default"},
	)
	if err == nil {
		t.Fatal("expected validation error, got nil")
	}
	msg := err.Error()
	for _, expected := range []string{
		"REQUIRED_MISSING is required",
		"HTTP_PORT must be a valid TCP port",
		"APP_ENV must be one of",
		"API_KEY must be a valid integer (got \"[REDACTED]\")",
		"WORKERS must be >= 1",
		"BAD_BOOLEAN must be a valid boolean",
	} {
		if !strings.Contains(msg, expected) {
			t.Errorf("error %q missing expected phrase %q", msg, expected)
		}
	}
	if strings.Contains(msg, "bad-int-secret") {
		t.Fatalf("validation error leaked sensitive value: %s", msg)
	}
	if got := cfg.String("DEFAULT_APPLIED", ""); got != "ok-default" {
		t.Errorf("DEFAULT_APPLIED = %q, want ok-default", got)
	}
}

func TestMalformedDotEnvFailsClearly(t *testing.T) {
	cases := []string{
		"NO_EQUALS_SIGN",
		"BAD KEY=value",
		`UNTERMINATED="hello`,
		`UNTERMINATED_SINGLE='hello`,
	}
	for _, tc := range cases {
		_, err := config.ParseDotEnv(strings.NewReader(tc))
		if err == nil {
			t.Errorf("ParseDotEnv(%q) succeeded, expected error", tc)
		}
	}
}

func FuzzParseDotEnv(f *testing.F) {
	f.Add("APP_NAME=RawGo\nPORT=8080\n")
	f.Add("export SECRET=\"escaped \\\"quote\\\"\\nline\"\n")
	f.Add("# comment\nKEY='single quoted'")
	f.Fuzz(func(t *testing.T, input string) {
		_, _ = config.ParseDotEnv(strings.NewReader(input))
	})
}
