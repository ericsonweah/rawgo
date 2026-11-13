package config_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
)

var benchmarkJSONPayload = []byte(`{
	"app": {
		"name": "RawGo-Service",
		"env": "production",
		"debug": false
	},
	"http": {
		"host": "0.0.0.0",
		"port": 8443,
		"read_timeout": "5s",
		"write_timeout": "10s",
		"allowed_hosts": ["api.example.com", "admin.example.com", "internal.example.com"]
	},
	"database": {
		"primary": {
			"host": "db-primary.internal",
			"port": 5432,
			"max_conns": 64
		}
	}
}`)

func setupBenchmarkFiles(b *testing.B) string {
	b.Helper()
	dir := b.TempDir()
	jsonPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(jsonPath, benchmarkJSONPayload, 0o600); err != nil {
		b.Fatalf("write benchmark json: %v", err)
	}
	return jsonPath
}

func setupBenchmarkConfig(b *testing.B) *config.Config {
	b.Helper()
	jsonPath := setupBenchmarkFiles(b)
	b.Setenv("RAWGO_BENCH_HTTP_PORT", "9443")
	b.Setenv("RAWGO_BENCH_APP_SECRET", "super-secret-production-signing-key-2026")
	cfg, err := config.Load(
		config.WithDefaults(map[string]string{
			"APP_NAME":          "Fallback",
			"APP_ENV":           "development",
			"HTTP_PORT":         "8080",
			"HTTP_READ_TIMEOUT": "3s",
			"WORKERS":           "8",
		}),
		config.WithJSONFile(jsonPath, false),
		config.WithEnv("RAWGO_BENCH_", true),
	)
	if err != nil {
		b.Fatalf("Load: %v", err)
	}
	return cfg
}

func BenchmarkStdlibJSONAndEnvBaseline(b *testing.B) {
	jsonPath := setupBenchmarkFiles(b)
	b.Setenv("RAWGO_BENCH_HTTP_PORT", "9443")
	type stdConfig struct {
		App struct {
			Name  string `json:"name"`
			Env   string `json:"env"`
			Debug bool   `json:"debug"`
		} `json:"app"`
		HTTP struct {
			Host         string   `json:"host"`
			Port         int      `json:"port"`
			ReadTimeout  string   `json:"read_timeout"`
			WriteTimeout string   `json:"write_timeout"`
			AllowedHosts []string `json:"allowed_hosts"`
		} `json:"http"`
		Database struct {
			Primary struct {
				Host     string `json:"host"`
				Port     int    `json:"port"`
				MaxConns int    `json:"max_conns"`
			} `json:"primary"`
		} `json:"database"`
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := os.ReadFile(jsonPath)
		if err != nil {
			b.Fatal(err)
		}
		var sc stdConfig
		if err := json.Unmarshal(raw, &sc); err != nil {
			b.Fatal(err)
		}
		if envPort := os.Getenv("RAWGO_BENCH_HTTP_PORT"); envPort != "" {
			p, err := strconv.Atoi(envPort)
			if err != nil {
				b.Fatal(err)
			}
			sc.HTTP.Port = p
		}
		if sc.HTTP.Port != 9443 {
			b.Fatal("unexpected port")
		}
	}
}

func BenchmarkLoadMultiSource(b *testing.B) {
	jsonPath := setupBenchmarkFiles(b)
	b.Setenv("RAWGO_BENCH_HTTP_PORT", "9443")
	b.Setenv("RAWGO_BENCH_APP_SECRET", "super-secret-production-signing-key-2026")
	defaults := map[string]string{
		"APP_NAME":          "Fallback",
		"APP_ENV":           "development",
		"HTTP_PORT":         "8080",
		"HTTP_READ_TIMEOUT": "3s",
		"WORKERS":           "8",
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cfg, err := config.Load(
			config.WithDefaults(defaults),
			config.WithJSONFile(jsonPath, false),
			config.WithEnv("RAWGO_BENCH_", true),
		)
		if err != nil || cfg == nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLookupString(b *testing.B) {
	cfg := setupBenchmarkConfig(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if v := cfg.String("app_name", ""); v == "" {
			b.Fatal("empty")
		}
	}
}

func BenchmarkLookupNestedKey(b *testing.B) {
	cfg := setupBenchmarkConfig(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if v := cfg.String("database_primary_host", ""); v == "" {
			b.Fatal("empty")
		}
	}
}

func BenchmarkTypedAccess(b *testing.B) {
	cfg := setupBenchmarkConfig(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p, err := cfg.Int("http_port", 8080)
		if err != nil || p != 9443 {
			b.Fatal(err)
		}
		d, err := cfg.Duration("http_read_timeout", time.Second)
		if err != nil || d != 5*time.Second {
			b.Fatal(err)
		}
		dbg, err := cfg.Bool("app_debug", true)
		if err != nil || dbg {
			b.Fatal(err)
		}
	}
}

func BenchmarkSecretRead(b *testing.B) {
	cfg := setupBenchmarkConfig(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := cfg.Secret("app_secret")
		if s.IsEmpty() {
			b.Fatal("empty secret")
		}
	}
}

func BenchmarkValidateSchema(b *testing.B) {
	cfg := setupBenchmarkConfig(b)
	minConns := 1
	maxConns := 512
	rules := []config.Rule{
		{Key: "APP_NAME", Type: config.TypeString, Required: true},
		{Key: "APP_ENV", AllowedValues: []string{"development", "test", "production"}},
		{Key: "HTTP_PORT", Type: config.TypePort, Required: true},
		{Key: "HTTP_READ_TIMEOUT", Type: config.TypeDuration, Required: true},
		{Key: "DATABASE_PRIMARY_MAX_CONNS", Type: config.TypeInt, MinInt: &minConns, MaxInt: &maxConns},
		{Key: "APP_SECRET", Type: config.TypeString, Required: true, Sensitive: true},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := cfg.Validate(rules...); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRedactedSnapshot(b *testing.B) {
	cfg := setupBenchmarkConfig(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap := cfg.RedactedSnapshot()
		if snap["APP_SECRET"] != config.RedactedMask {
			b.Fatal("not redacted")
		}
	}
}

func BenchmarkConcurrentReadString(b *testing.B) {
	cfg := setupBenchmarkConfig(b)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if v := cfg.String("database_primary_host", ""); v == "" {
				b.Fatal("empty")
			}
		}
	})
}

func BenchmarkConcurrentReadMixedWithSecret(b *testing.B) {
	cfg := setupBenchmarkConfig(b)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if v := cfg.String("http_host", ""); v == "" {
				b.Fatal("empty")
			}
			if s := cfg.Secret("app_secret"); s.IsEmpty() {
				b.Fatal("empty secret")
			}
		}
	})
}

func BenchmarkLoadSourcesStructured(b *testing.B) {
	ctx := context.Background()
	defaults := map[string]any{
		"app":  map[string]any{"name": "Fallback", "env": "development"},
		"http": map[string]any{"port": 8080, "read_timeout": "3s"},
	}
	envSlice := []string{
		"RAWGO_BENCH_HTTP_PORT=9443",
		"RAWGO_BENCH_APP_SECRET=super-secret-production-signing-key-2026",
	}
	srcJSON := config.JSONBytes(benchmarkJSONPayload)
	srcEnv := config.Env("RAWGO_BENCH_", config.WithEnviron(envSlice))
	srcDef := config.Defaults(defaults)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cfg, err := config.LoadSources(ctx, config.LoadOptions{}, srcDef, srcJSON, srcEnv)
		if err != nil || cfg == nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStructDecode(b *testing.B) {
	type BenchTarget struct {
		App struct {
			Name  string `config:"name"`
			Env   string `config:"env"`
			Debug bool   `config:"debug"`
		} `config:"app"`
		HTTP struct {
			Host         string        `config:"host"`
			Port         int           `config:"port"`
			ReadTimeout  time.Duration `config:"read_timeout"`
			WriteTimeout time.Duration `config:"write_timeout"`
			AllowedHosts []string      `config:"allowed_hosts"`
		} `config:"http"`
		Database struct {
			Primary struct {
				Host     string `config:"host"`
				Port     int    `config:"port"`
				MaxConns int    `config:"max_conns"`
			} `config:"primary"`
		} `config:"database"`
		AppSecret config.SecretValue `config:"app_secret,sensitive"`
	}

	cfg, err := config.LoadSources(context.Background(), config.LoadOptions{},
		config.JSONBytes(benchmarkJSONPayload),
		config.Env("RAWGO_BENCH_", config.WithEnviron([]string{
			"RAWGO_BENCH_HTTP_PORT=9443",
			"RAWGO_BENCH_APP_SECRET=super-secret-production-signing-key-2026",
		})),
	)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var out BenchTarget
		if err := cfg.Unmarshal(&out); err != nil {
			b.Fatal(err)
		}
		if out.HTTP.Port != 9443 {
			b.Fatal("unexpected port")
		}
	}
}

func BenchmarkSnapshotCanonicalFastPath(b *testing.B) {
	cfg := setupBenchmarkConfig(b)
	snap := cfg.Snapshot()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if v := snap.String("DATABASE_PRIMARY_HOST", ""); v == "" {
			b.Fatal("empty")
		}
	}
}

func BenchmarkAtomicReplace(b *testing.B) {
	ctx := context.Background()
	src1 := config.MapSource(map[string]any{
		"http":       map[string]any{"port": 8080},
		"app_secret": "secret-a-1234567890",
	})
	src2 := config.MapSource(map[string]any{
		"http":       map[string]any{"port": 9090},
		"app_secret": "secret-b-1234567890",
	})
	cfg, err := config.LoadSources(ctx, config.LoadOptions{}, src1)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			if err := cfg.Replace(ctx, src2); err != nil {
				b.Fatal(err)
			}
		} else {
			if err := cfg.Replace(ctx, src1); err != nil {
				b.Fatal(err)
			}
		}
	}
}
