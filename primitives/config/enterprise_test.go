package config_test

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestSourcesPrecedenceAndFlagSetIntegration(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	baseJSON := filepath.Join(tmpDir, "base.json")
	if err := os.WriteFile(baseJSON, []byte(`{
		"app": {"name": "BaseApp", "env": "production"},
		"http": {"host": "127.0.0.1", "port": 8080, "read_timeout": "4s"},
		"features": ["audit,v2", "metrics"]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	prodJSON := filepath.Join(tmpDir, "production.json")
	if err := os.WriteFile(prodJSON, []byte(`{
		"http": {"port": 8443},
		"snowflake_epoch_id": 9007199254740993
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	memFS := fstest.MapFS{
		"embedded.json": &fstest.MapFile{
			Data: []byte(`{"http": {"write_timeout": "9s"}, "telemetry": {"sample_rate": 0.25}}`),
			Mode: 0o644,
		},
	}

	// Set up standard flag.FlagSet:
	// --http.port has default 3000, NOT passed on CLI -> must NOT clobber prodJSON's 8443!
	// --http.host IS passed on CLI -> MUST override baseJSON's 127.0.0.1!
	// --workers has default 12, NOT set anywhere else -> populated via WithIncludeFlagDefaults()!
	fs := flag.NewFlagSet("svc", flag.ContinueOnError)
	fs.Int("http.port", 3000, "HTTP listen port")
	fs.String("http.host", "localhost", "HTTP listen host")
	fs.Int("workers", 12, "Worker count")
	if err := fs.Parse([]string{"-http.host=0.0.0.0"}); err != nil {
		t.Fatal(err)
	}

	type DefaultSample struct {
		App struct {
			Region string `config:"region,default=us-east-1"`
		} `config:"app"`
	}

	cfg, err := config.LoadSources(ctx, config.LoadOptions{},
		config.StructDefaults(DefaultSample{}),
		config.Defaults(map[string]any{
			"http": map[string]any{"port": 8000},
		}),
		config.JSONFS(memFS, "embedded.json"),
		config.JSONFile(baseJSON),
		config.JSONFile(prodJSON),
		config.JSONFile(filepath.Join(tmpDir, "missing-local.json"), config.WithOptional()),
		config.JSONReader(strings.NewReader(`{"reader_loaded": true}`)),
		config.Env("SVC_",
			config.WithEnviron([]string{
				"SVC_TELEMETRY_SAMPLE_RATE=0.75",
				"SVC_UNLISTED_IGNORED=should_not_load",
				"UNRELATED_GLOBAL=ignored",
			}),
			config.WithEnvAllowlist("TELEMETRY_SAMPLE_RATE"),
		),
		config.FlagSet(fs, config.WithIncludeFlagDefaults()),
		config.CustomSource("vault-adapter", func(ctx context.Context, dst *config.LayerBuilder) error {
			return dst.SetSensitive("database.password", "vault-rotating-secret-77")
		}),
	)
	if err != nil {
		t.Fatalf("LoadSources failed: %v", err)
	}

	// Verify precedence:
	if got := cfg.String("app.region", ""); got != "us-east-1" {
		t.Errorf("app.region = %q, want us-east-1", got)
	}
	if port, err := cfg.Int("http.port", 0); err != nil || port != 8443 {
		t.Errorf("http.port = %d (err=%v), want 8443 (unset flag default 3000 must not clobber JSON)", port, err)
	}
	if got := cfg.String("http.host", ""); got != "0.0.0.0" {
		t.Errorf("http.host = %q, want 0.0.0.0 (explicit CLI flag override)", got)
	}
	if workers, err := cfg.Int("workers", 0); err != nil || workers != 12 {
		t.Errorf("workers = %d (err=%v), want 12 (from unset flag default fallback)", workers, err)
	}
	if rate, err := cfg.Float64("telemetry.sample_rate", 0); err != nil || rate != 0.75 {
		t.Errorf("telemetry.sample_rate = %v (err=%v), want 0.75", rate, err)
	}
	if cfg.Has("UNLISTED_IGNORED") {
		t.Errorf("expected WithEnvAllowlist to block UNLISTED_IGNORED")
	}
	// Verify >2^53 integer precision preserved via json.Number
	if id, err := cfg.Int64("snowflake_epoch_id", 0); err != nil || id != 9007199254740993 {
		t.Errorf("snowflake_epoch_id = %d (err=%v), want exact 9007199254740993", id, err)
	}
	// Verify array element containing comma is NOT corrupted!
	feats, err := cfg.StringSlice("features")
	if err != nil || !reflect.DeepEqual(feats, []string{"audit,v2", "metrics"}) {
		t.Errorf("StringSlice(features) = %#v (err=%v), want [\"audit,v2\", \"metrics\"]", feats, err)
	}
	if strs := cfg.Strings("features", ","); !reflect.DeepEqual(strs, []string{"audit,v2", "metrics"}) {
		t.Errorf("Strings(features) = %#v, want [\"audit,v2\", \"metrics\"]", strs)
	}
	// Verify custom source secret protection
	if !cfg.IsSensitive("database.password") {
		t.Errorf("expected database.password to be sensitive")
	}
	if sec := cfg.Secret("database.password"); sec.Expose() != "vault-rotating-secret-77" {
		t.Errorf("unexpected secret value")
	}
}

func TestTypedAccessNullabilityAndSecretSafeErrors(t *testing.T) {
	cfg, err := config.LoadSources(context.Background(), config.LoadOptions{},
		config.JSONBytes([]byte(`{
			"nullable_str": null,
			"empty_str": "",
			"ports": [8080, 8081, 9090],
			"weights": [0.1, 0.5, 0.9],
			"timeouts": ["100ms", "2s"],
			"labels": {"env": "prod", "tier": "edge"},
			"neg_num": -5,
			"bad_secret_int": "super-secret-not-an-int"
		}`)),
	)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MarkSensitive("bad_secret_int")

	if !cfg.Has("nullable_str") || !cfg.IsNull("nullable_str") {
		t.Fatalf("expected nullable_str Has=true IsNull=true")
	}
	if !cfg.Has("empty_str") || cfg.IsNull("empty_str") {
		t.Fatalf("expected empty_str Has=true IsNull=false")
	}
	if cfg.Has("completely_missing") {
		t.Fatalf("expected completely_missing Has=false")
	}

	val, ok := cfg.Lookup("nullable_str")
	if !ok || val.Kind() != config.KindNull || !val.IsNull() {
		t.Fatalf("Lookup(nullable_str) = %+v, ok=%v", val, ok)
	}

	// Require* distinguishes missing vs null vs invalid_type
	if _, err := cfg.RequireString("completely_missing"); err == nil {
		t.Fatal("expected missing error")
	} else {
		var ae *config.AccessError
		if !errors.As(err, &ae) || ae.Code != config.ErrCodeMissing {
			t.Fatalf("expected ErrCodeMissing, got %v", err)
		}
	}

	if _, err := cfg.RequireString("nullable_str"); err == nil {
		t.Fatal("expected null error")
	} else {
		var ae *config.AccessError
		if !errors.As(err, &ae) || ae.Code != config.ErrCodeNull {
			t.Fatalf("expected ErrCodeNull, got %v", err)
		}
	}

	// Negative int must fail Uint64 conversion (no silent wraparound!)
	if _, err := cfg.Uint64("neg_num", 0); err == nil {
		t.Fatal("expected Uint64 error on negative integer")
	}

	// Type error on sensitive key must NEVER echo raw secret!
	if _, err := cfg.Int("bad_secret_int", 0); err == nil {
		t.Fatal("expected Int error on bad_secret_int")
	} else if strings.Contains(err.Error(), "super-secret-not-an-int") {
		t.Fatalf("AccessError leaked secret value: %v", err)
	}

	// Typed slices & maps
	ports, err := cfg.IntSlice("ports")
	if err != nil || !reflect.DeepEqual(ports, []int{8080, 8081, 9090}) {
		t.Fatalf("IntSlice = %v, err=%v", ports, err)
	}
	weights, err := cfg.Float64Slice("weights")
	if err != nil || !reflect.DeepEqual(weights, []float64{0.1, 0.5, 0.9}) {
		t.Fatalf("Float64Slice = %v, err=%v", weights, err)
	}
	durs, err := cfg.DurationSlice("timeouts")
	if err != nil || !reflect.DeepEqual(durs, []time.Duration{100 * time.Millisecond, 2 * time.Second}) {
		t.Fatalf("DurationSlice = %v, err=%v", durs, err)
	}
	labels, err := cfg.StringMap("labels")
	if err != nil || labels["env"] != "prod" || labels["tier"] != "edge" {
		t.Fatalf("StringMap = %v, err=%v", labels, err)
	}

	// Generic GetTyped
	d, err := config.GetTyped(cfg, "timeouts_missing", 3*time.Second)
	if err != nil || d != 3*time.Second {
		t.Fatalf("GetTyped duration fallback = %v, err=%v", d, err)
	}
}

func TestHierarchicalNamespacesEscapingMergeStrategiesAndSub(t *testing.T) {
	ctx := context.Background()

	// 1. Escaped dots & underscore-vs-dot disambiguation
	escapedKey := "feature.flags." + config.EscapePathSegment("v1.2")
	cfg, err := config.LoadSources(ctx, config.LoadOptions{
		SliceMerge: config.SliceAppend,
	},
		config.MapSource(map[string]any{
			escapedKey: true,
			"a_b":      map[string]any{"c": "underscore-left"},
			"a":        map[string]any{"b_c": "underscore-right"},
			"tags":     []string{"base"},
			"database": map[string]any{
				"primary": map[string]any{
					"host":     "db1.internal",
					"port":     5432,
					"password": "db1-secret-password",
				},
				"replica": map[string]any{
					"host": "db2.internal",
				},
			},
		}),
		config.MapSource(map[string]any{
			"tags": []string{"extra"},
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	if ok, err := cfg.Bool(escapedKey, false); err != nil || !ok {
		t.Errorf("escaped dot lookup failed: ok=%v err=%v", ok, err)
	}
	if got := cfg.String("a_b.c", ""); got != "underscore-left" {
		t.Errorf("a_b.c = %q, want underscore-left", got)
	}
	if got := cfg.String("a.b_c", ""); got != "underscore-right" {
		t.Errorf("a.b_c = %q, want underscore-right", got)
	}
	if tags, _ := cfg.StringSlice("tags"); !reflect.DeepEqual(tags, []string{"base", "extra"}) {
		t.Errorf("SliceAppend tags = %v, want [base extra]", tags)
	}

	// Sub & Children
	children := cfg.Children("database")
	if !reflect.DeepEqual(children, []string{"primary", "replica"}) {
		t.Errorf("Children(database) = %v, want [primary replica]", children)
	}
	sub := cfg.Sub("database.primary")
	if got := sub.String("host", ""); got != "db1.internal" {
		t.Errorf("sub.String(host) = %q, want db1.internal", got)
	}
	subSnap := sub.RedactedSnapshot()
	if subSnap["PASSWORD"] != config.RedactedMask || subSnap["HOST"] != "db1.internal" {
		t.Errorf("sub.RedactedSnapshot() = %+v", subSnap)
	}

	// 2. StrictHierarchy conflict detection
	_, err = config.LoadSources(ctx, config.LoadOptions{StrictHierarchy: true},
		config.MapSource(map[string]any{"cache": "memory"}),
		config.MapSource(map[string]any{"cache": map[string]any{"driver": "redis"}}),
	)
	if err == nil {
		t.Fatal("expected ConflictError under StrictHierarchy")
	}
	var ce *config.ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *ConflictError, got %T (%v)", err, err)
	}
}

type customEndpoint struct {
	Host string
}

func (e *customEndpoint) UnmarshalText(text []byte) error {
	s := string(text)
	if !strings.Contains(s, ":") {
		return fmt.Errorf("missing port in %q", s)
	}
	e.Host = s
	return nil
}

func TestStructDecodingNestedGenericsAndUnusedKeys(t *testing.T) {
	type CommonMeta struct {
		ServiceName string `config:"service_name,default=billing-api"`
	}
	type TLSConfig struct {
		CertFile string `config:"cert_file,required"`
		KeyFile  string `config:"key_file,required"`
	}
	type ReplicaConfig struct {
		Name   string `config:"name"`
		Weight int    `config:"weight"`
	}
	type AppSettings struct {
		CommonMeta
		Env       string                   `config:"env,default=production"`
		BootTime  time.Time                `config:"boot_time"`
		Timeout   time.Duration            `config:"timeout,default=3s"`
		AdminUser string                   `config:"admin_user,env=CUSTOM_ADMIN_USER"`
		Signing   config.SecretValue       `config:"signing_key,required,sensitive"`
		Endpoint  customEndpoint           `config:"endpoint"`
		Origins   []string                 `config:"origins,default=https://a.local\\,https://b.local"`
		TLS       *TLSConfig               `config:"tls"`
		Replicas  []ReplicaConfig          `config:"replicas"`
		Pools     map[string]ReplicaConfig `config:"pools"`
	}

	cfg, err := config.LoadSources(context.Background(), config.LoadOptions{},
		config.JSONBytes([]byte(`{
			"boot_time": "2026-11-03T10:00:00Z",
			"signing_key": "prod-hmac-signing-secret-key",
			"endpoint": "api.rawgo.local:443",
			"replicas": [
				{"name": "r1", "weight": 70},
				{"name": "r2", "weight": 30}
			],
			"pools": {
				"analytics": {"name": "olap", "weight": 100}
			}
		}`)),
		config.Env("", config.WithEnviron([]string{"CUSTOM_ADMIN_USER=ops-root"})),
	)
	if err != nil {
		t.Fatal(err)
	}

	decoded, err := config.Decode[AppSettings](cfg, "", config.WithErrorUnused())
	if err != nil {
		t.Fatalf("Decode[AppSettings] failed: %v", err)
	}
	if decoded.ServiceName != "billing-api" {
		t.Errorf("ServiceName = %q, want billing-api", decoded.ServiceName)
	}
	if decoded.Timeout != 3*time.Second {
		t.Errorf("Timeout = %v, want 3s", decoded.Timeout)
	}
	if decoded.AdminUser != "ops-root" {
		t.Errorf("AdminUser = %q, want ops-root", decoded.AdminUser)
	}
	if decoded.Signing.Expose() != "prod-hmac-signing-secret-key" || decoded.Signing.String() != config.RedactedMask {
		t.Errorf("Signing secret mismatch or unredacted")
	}
	if decoded.Endpoint.Host != "api.rawgo.local:443" {
		t.Errorf("Endpoint = %q", decoded.Endpoint.Host)
	}
	if !reflect.DeepEqual(decoded.Origins, []string{"https://a.local", "https://b.local"}) {
		t.Errorf("Origins = %#v (escaped comma default failed)", decoded.Origins)
	}
	if decoded.TLS != nil {
		t.Errorf("expected optional TLS pointer to remain nil when absent, got %+v", decoded.TLS)
	}
	if len(decoded.Replicas) != 2 || decoded.Replicas[0].Weight != 70 {
		t.Errorf("Replicas = %+v", decoded.Replicas)
	}
	if decoded.Pools["analytics"].Name != "olap" {
		t.Errorf("Pools[analytics] = %+v", decoded.Pools["analytics"])
	}

	// Verify WithErrorUnused catches typos!
	cfg.Set("unknown_typo_field", "oops")
	if _, err := config.Decode[AppSettings](cfg, "", config.WithErrorUnused()); err == nil {
		t.Fatal("expected WithErrorUnused to fail on unknown_typo_field")
	} else {
		var de *config.DecodeError
		if !errors.As(err, &de) || de.Code != config.ErrCodeUnusedKeys {
			t.Fatalf("expected ErrCodeUnusedKeys, got %v", err)
		}
	}

	// Verify custom TextUnmarshaler failure on sensitive field NEVER echoes raw secret!
	type SecretEndpoint struct {
		SecretToken customEndpoint `config:"secret_token,sensitive"`
	}
	secCfg, _ := config.Load(config.WithMap(map[string]string{
		"SECRET_TOKEN": "raw-secret-without-colon",
	}))
	var se SecretEndpoint
	if err := secCfg.Unmarshal(&se); err == nil {
		t.Fatal("expected unmarshal error")
	} else if strings.Contains(err.Error(), "raw-secret-without-colon") {
		t.Fatalf("DecodeError leaked sensitive value from TextUnmarshaler: %v", err)
	}
}

func TestConditionalAndCrossFieldSchemaValidation(t *testing.T) {
	minRatio := 0.0
	maxRatio := 1.0
	minTimeout := 100 * time.Millisecond

	schema := config.Schema{
		EnvironmentKey: "APP_ENV",
		Rules: []config.Rule{
			{Key: "APP_ENV", Default: "production", AllowedValues: []string{"development", "production"}},
			{Key: "PUBLIC_URL", Type: config.TypeURL, Environments: []string{"production"}, Required: true},
			{Key: "LISTEN_ADDR", Type: config.TypeHostPort, Default: "0.0.0.0:8443"},
			{Key: "SAMPLE_RATIO", Type: config.TypeFloat, MinFloat: &minRatio, MaxFloat: &maxRatio},
			{Key: "REQ_TIMEOUT", Type: config.TypeDuration, MinDuration: &minTimeout},
			{Key: "TLS_ENABLED", Type: config.TypeBool, Default: "false"},
			{
				Key:  "TLS_CERT_FILE",
				Type: config.TypeString,
				RequiredIf: func(snap *config.Snapshot) bool {
					b, _ := snap.Bool("TLS_ENABLED", false)
					return b
				},
			},
		},
		CrossValidators: []config.CrossValidator{
			func(snap *config.Snapshot) error {
				minPool, _ := snap.Int("DB_MIN_POOL", 1)
				maxPool, _ := snap.Int("DB_MAX_POOL", 10)
				if minPool > maxPool {
					return errors.New("DB_MIN_POOL cannot exceed DB_MAX_POOL")
				}
				return nil
			},
		},
	}

	_, err := config.LoadSources(context.Background(), config.LoadOptions{Schema: &schema},
		config.FlatMapSource(map[string]string{
			"APP_ENV":      "production",
			"PUBLIC_URL":   "not-a-valid-url",
			"SAMPLE_RATIO": "1.5",
			"REQ_TIMEOUT":  "10ms",
			"TLS_ENABLED":  "true",
			"DB_MIN_POOL":  "20",
			"DB_MAX_POOL":  "5",
		}),
	)
	if err == nil {
		t.Fatal("expected schema validation failure")
	}
	var ve *config.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected *ValidationError, got %T", err)
	}
	if len(ve.Issues) != 5 {
		t.Fatalf("expected 5 structured issues, got %d: %+v", len(ve.Issues), ve.Issues)
	}
}

func TestSecureInterpolationCycleDetectionAndTaintPropagation(t *testing.T) {
	ctx := context.Background()

	// 1. Taint propagation from sensitive key to non-obvious composite key
	cfg, err := config.LoadSources(ctx, config.LoadOptions{
		Interpolation: config.InterpolationOptions{
			Enabled:            true,
			StrictUnresolved:   true,
			AllowEnvReferences: true,
			LookupEnv: func(k string) (string, bool) {
				if k == "DEPLOY_CLUSTER" {
					return "us-west-2", true
				}
				return "", false
			},
		},
	},
		config.MapSource(map[string]any{
			"db": map[string]any{
				"host":     "pg.internal",
				"port":     5432,
				"password": "ultra-secret-db-pass",
			},
			// Note: "primary_endpoint" does NOT match IsSensitiveKey by name,
			// but because it interpolates ${db.password}, it MUST inherit sensitivity taint!
			"primary_endpoint": "postgres://app:${db.password}@${db.host}:${db.port:-5432}/${env:DEPLOY_CLUSTER}?literal=$${KEEP}",
		}),
	)
	if err != nil {
		t.Fatalf("LoadSources with interpolation failed: %v", err)
	}

	wantEndpoint := "postgres://app:ultra-secret-db-pass@pg.internal:5432/us-west-2?literal=${KEEP}"
	if got := cfg.String("primary_endpoint", ""); got != wantEndpoint {
		t.Errorf("primary_endpoint = %q, want %q", got, wantEndpoint)
	}
	if !cfg.IsSensitive("primary_endpoint") {
		t.Fatal("taint propagation failed: primary_endpoint must be marked sensitive after interpolating db.password")
	}
	redacted := cfg.RedactedSnapshot()
	if redacted["PRIMARY_ENDPOINT"] != config.RedactedMask {
		t.Fatalf("RedactedSnapshot leaked tainted composite value: %q", redacted["PRIMARY_ENDPOINT"])
	}
	var logBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&logBuf, nil)).Info("snap", slog.Any("cfg", cfg))
	if strings.Contains(logBuf.String(), "ultra-secret-db-pass") {
		t.Fatalf("slog leaked tainted secret: %s", logBuf.String())
	}

	// 2. Cycle detection without leaking secrets
	_, err = config.LoadSources(ctx, config.LoadOptions{
		Interpolation: config.InterpolationOptions{Enabled: true},
	}, config.FlatMapSource(map[string]string{
		"A_SECRET": "${B_SECRET}",
		"B_SECRET": "${C_SECRET}",
		"C_SECRET": "${A_SECRET}",
	}))
	if err == nil {
		t.Fatal("expected cycle error")
	}
	var ie *config.InterpolationError
	if !errors.As(err, &ie) || ie.Code != config.ErrCodeCycle {
		t.Fatalf("expected ErrCodeCycle, got %v", err)
	}
}

func TestAtomicReloadRollbackWatcherAndHighConcurrency(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	jsonPath := filepath.Join(tmpDir, "runtime.json")
	if err := os.WriteFile(jsonPath, []byte(`{"http": {"port": 8080}, "app_secret": "initial-secret-123456"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	schema := config.Schema{
		Rules: []config.Rule{
			{Key: "http.port", Type: config.TypePort, Required: true},
			{Key: "app_secret", Type: config.TypeString, Required: true, Sensitive: true},
		},
	}

	cfg, err := config.LoadSources(ctx, config.LoadOptions{Schema: &schema}, config.JSONFile(jsonPath))
	if err != nil {
		t.Fatal(err)
	}
	defer cfg.Close()

	subHTTP := cfg.Sub("http")
	snapV1 := cfg.Snapshot()
	if snapV1.Version() != 1 {
		t.Fatalf("Version = %d, want 1", snapV1.Version())
	}

	var changeCount atomic.Int32
	var lastChanged []string
	var changeMu sync.Mutex
	unsub := cfg.OnChange(func(ev config.ChangeEvent) {
		changeCount.Add(1)
		changeMu.Lock()
		lastChanged = append([]string(nil), ev.ChangedKeys...)
		changeMu.Unlock()
	})

	// Valid reload -> v2
	if err := os.WriteFile(jsonPath, []byte(`{"http": {"port": 9090}, "app_secret": "rotated-secret-654321"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Reload(ctx); err != nil {
		t.Fatalf("valid Reload failed: %v", err)
	}
	// Held v1 snapshot MUST remain immutable at 8080!
	if p1, _ := snapV1.Int("http.port", 0); p1 != 8080 {
		t.Fatalf("snapV1 mutated to %d!", p1)
	}
	// Active config and Sub view MUST atomically observe 9090!
	if p2, _ := subHTTP.Int("port", 0); p2 != 9090 {
		t.Fatalf("subHTTP.Int(port) = %d, want 9090", p2)
	}
	if changeCount.Load() != 1 {
		t.Fatalf("expected 1 OnChange event, got %d", changeCount.Load())
	}
	changeMu.Lock()
	if !reflect.DeepEqual(lastChanged, []string{"APP_SECRET", "HTTP_PORT"}) {
		t.Errorf("ChangedKeys = %v, want [APP_SECRET HTTP_PORT]", lastChanged)
	}
	changeMu.Unlock()

	// Invalid reload (port 99999 fails TypePort validation) -> MUST preserve v2 (9090)!
	if err := os.WriteFile(jsonPath, []byte(`{"http": {"port": 99999}, "app_secret": "bad-reload-secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Reload(ctx); err == nil {
		t.Fatal("expected Reload failure for invalid port 99999")
	}
	if pCurr, _ := cfg.Int("http.port", 0); pCurr != 9090 {
		t.Fatalf("failed Reload corrupted active config: port=%d, want 9090", pCurr)
	}
	if cfg.Secret("app_secret").Expose() != "rotated-secret-654321" {
		t.Fatal("failed Reload corrupted active secret!")
	}
	unsub()

	// Watcher test: start explicit file polling, write valid update (port 9191), verify automatic reload
	watchErrCh := make(chan error, 4)
	reloadedCh := make(chan int, 4)
	unsubWatch := cfg.OnChange(func(ev config.ChangeEvent) {
		if p, err := ev.New.Int("http.port", 0); err == nil {
			select {
			case reloadedCh <- p:
			default:
			}
		}
	})
	watcher, err := cfg.Watch(ctx, 15*time.Millisecond, func(wErr error) {
		select {
		case watchErrCh <- wErr:
		default:
		}
	})
	if err != nil {
		t.Fatalf("Watch failed: %v", err)
	}
	if err := os.WriteFile(jsonPath, []byte(`{"http": {"port": 9191}, "app_secret": "watched-secret-999999"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case newPort := <-reloadedCh:
		if newPort != 9191 {
			t.Fatalf("watcher reloaded port = %d, want 9191", newPort)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Watcher to reload modified JSON file")
	}
	if err := watcher.Close(); err != nil {
		t.Fatalf("watcher.Close: %v", err)
	}
	unsubWatch()

	// High-concurrency stress test under -race
	var wg sync.WaitGroup
	stopCh := make(chan struct{})
	for r := 0; r < 12; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stopCh:
					return
				default:
					snap := cfg.Snapshot()
					_, _ = snap.Int("http.port", 8080)
					_ = cfg.Secret("app_secret")
					_ = cfg.RedactedSnapshot()
				}
			}
		}()
	}
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				_ = cfg.Replace(ctx, config.MapSource(map[string]any{
					"http":       map[string]any{"port": 8100 + id*100 + i},
					"app_secret": "concurrent-valid-secret-key",
				}))
			}
		}(w)
	}
	time.Sleep(40 * time.Millisecond)
	close(stopCh)
	wg.Wait()
}

func TestFilesystemBoundariesOversizedInputsAndCancellation(t *testing.T) {
	tmpDir := t.TempDir()

	// 1. Directory rejected as irregular file
	_, err := config.LoadSources(context.Background(), config.LoadOptions{}, config.JSONFile(tmpDir))
	if err == nil {
		t.Fatal("expected directory to be rejected by JSONFile")
	}
	var ae *config.AccessError
	if !errors.As(err, &ae) || ae.Code != config.ErrCodeIrregularFile {
		t.Fatalf("expected ErrCodeIrregularFile, got %v", err)
	}

	// 2. Oversized file rejected before/during read
	bigFile := filepath.Join(tmpDir, "oversized.json")
	if err := os.WriteFile(bigFile, []byte(`{"padding": "`+strings.Repeat("x", 2048)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = config.LoadSources(context.Background(), config.LoadOptions{},
		config.JSONFile(bigFile, config.WithMaxFileBytes(512)),
	)
	if !errors.As(err, &ae) || ae.Code != config.ErrCodeFileLimit {
		t.Fatalf("expected ErrCodeFileLimit, got %v", err)
	}

	// 3. Trailing JSON garbage rejected
	_, err = config.LoadSources(context.Background(), config.LoadOptions{},
		config.JSONReader(strings.NewReader(`{"ok": true} {"trailing": true}`)),
	)
	if err == nil {
		t.Fatal("expected trailing JSON data to be rejected")
	}

	// 4. Cancelled context aborts LoadSources immediately
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := config.LoadSources(cancelCtx, config.LoadOptions{}, config.Defaults(map[string]any{"a": 1})); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
