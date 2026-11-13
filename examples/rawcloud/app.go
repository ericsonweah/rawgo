package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ericsonweah/rawgo/mvc/core"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/feature"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/i18n"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/pdf"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/security"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/vault"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

const cloudEmbeddingDim = 16

// CloudOptions configures a self-contained RawCloud Sovereign Control Plane instance
// composing github.com/ericsonweah/rawgo/mvc/core + all 6 opt-in domain packs (41 active primitives).
type CloudOptions struct {
	Config            *config.Config
	DotEnvDir         string
	DataDir           string
	DatabaseDSN       string
	EnableHTTP3       bool
	HTTP3Addr         string
	ServerTLS         *tls.Config
	EnableLocalACME   bool
	ACMEDirectoryURL  string
	DisableAutoUnseal bool
}

// cloudSQLiteDialect implements rawsql.Dialect for ?-placeholder SQLite statements
// without importing root github.com/ericsonweah/rawgo/mvc (preserving mvc/core + 6-pack modularity).
type cloudSQLiteDialect struct{}

func (cloudSQLiteDialect) Name() string { return "sqlite" }
func (cloudSQLiteDialect) PlaceholderStyle() rawsql.PlaceholderStyle {
	return rawsql.PlaceholderQuestion
}
func (cloudSQLiteDialect) Placeholder(_ int) string { return "?" }
func (cloudSQLiteDialect) QuoteIdent(ident string) (string, error) {
	trimmed := strings.TrimSpace(ident)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", errors.New("rawcloud: invalid SQL identifier")
	}
	parts := strings.Split(trimmed, ".")
	quoted := make([]string, len(parts))
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return "", errors.New("rawcloud: empty SQL identifier segment")
		}
		if p == "*" {
			quoted[i] = "*"
			continue
		}
		quoted[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
	}
	return strings.Join(quoted, "."), nil
}
func (cloudSQLiteDialect) Capabilities() rawsql.DialectCapabilities {
	return rawsql.DialectCapabilities{
		SupportsReturning:        true,
		SupportsSavepoints:       true,
		SupportsTransactionalDDL: true,
		SupportsOnConflictTarget: true,
		LiveServerVerified:       true,
	}
}
func (cloudSQLiteDialect) SupportsIsolation(level sql.IsolationLevel, _ bool) error {
	switch level {
	case sql.LevelDefault, sql.LevelSerializable, sql.LevelReadCommitted:
		return nil
	default:
		return fmt.Errorf("rawcloud: unsupported isolation level %v", level)
	}
}

var rawcloudSQLiteDialect rawsql.Dialect = cloudSQLiteDialect{}

// liveCloudHub fans out real-time control-plane events to SSE (/events/stream)
// and TLS 1.3 HTTP/3 WebTransport (/wt/events) subscribers.
type liveCloudHub struct {
	mu      sync.RWMutex
	nextID  uint64
	clients map[uint64]chan LiveCloudEvent
}

func newLiveCloudHub() *liveCloudHub {
	return &liveCloudHub{
		clients: make(map[uint64]chan LiveCloudEvent),
	}
}

func (h *liveCloudHub) subscribe() (<-chan LiveCloudEvent, func()) {
	ch := make(chan LiveCloudEvent, 24)
	h.mu.Lock()
	h.nextID++
	id := h.nextID
	h.clients[id] = ch
	h.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.clients, id)
			h.mu.Unlock()
		})
	}
	return ch, unsub
}

func (h *liveCloudHub) publish(ev LiveCloudEvent) {
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, ch := range h.clients {
		select {
		case ch <- ev:
		default:
		}
	}
}

// CloudApp composes github.com/ericsonweah/rawgo/mvc/core with all 6 domain packs:
// data, ai, protocol, ops, observability, and commerce (41 active primitives).
type CloudApp struct {
	Core          *core.App
	Data          *datapack.Pack
	AI            *aipack.Pack
	Protocol      *protocolpack.Pack
	Ops           *opspack.Pack
	Observability *obspack.Pack
	Commerce      *commercepack.Pack
	ClientTLS     *tls.Config
	ColdDBPath    string

	hub         *liveCloudHub
	localACMECA *acme.LocalTestCA
	stopOnce    sync.Once
	stopCh      chan struct{}
	snapMu      sync.Mutex
}

// GenerateSelfSignedHTTP3TLS generates an ephemeral ECDSA P-256 TLS 1.3 keypair
// suitable for local HTTP/3 and WebTransport verification without external PKI tools.
func GenerateSelfSignedHTTP3TLS() (serverTLS *tls.Config, clientTLS *tls.Config, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(20261112),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost", "cloud.rawgo.local"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{
			Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
			NextProtos:   []string{"h3"},
			MinVersion:   tls.VersionTLS13,
		}, &tls.Config{
			RootCAs:    pool,
			ServerName: "localhost",
			NextProtos: []string{"h3"},
			MinVersion: tls.VersionTLS13,
		}, nil
}

// NewCloudApp wires mvc/core + all 6 domain packs (data, ai, protocol, ops, observability, commerce),
// configures RBAC, templates, reusable operations, MCP SRE tools, RPC service, and HTTP/WebTransport routes.
func NewCloudApp(opts CloudOptions) (*CloudApp, error) {
	cfg := opts.Config
	if cfg == nil {
		cfg = config.New()
	}
	if opts.DotEnvDir == "" {
		if _, ok := cfg.Get("APP_NAME"); !ok {
			cfg.Set("APP_NAME", "RawCloud Sovereign Zero-Trust Control Plane")
		}
		if _, ok := cfg.Get("APP_SECRET"); !ok {
			cfg.Set("APP_SECRET", "rawcloud-default-dev-secret-2026")
		}
	}

	cloud := &CloudApp{
		hub:    newLiveCloudHub(),
		stopCh: make(chan struct{}),
	}

	var dbPath string
	if opts.DatabaseDSN != "" {
		dbPath = opts.DatabaseDSN
	} else if opts.DataDir != "" {
		dbPath = filepath.Join(opts.DataDir, "sqlite", "rawcloud.sqlite")
	}
	if opts.DataDir != "" {
		cloud.ColdDBPath = filepath.Join(opts.DataDir, "sqlite", "cold_compliance.sqlite")
	} else {
		cloud.ColdDBPath = ":memory:"
	}

	// 1. Data pack (sqlite, sql, search)
	dp := datapack.New(datapack.Options{
		DatabaseFile: dbPath,
		SearchOpts: &search.Options{
			FieldBoosts: map[string]float64{
				"code":        4.0,
				"title":       3.5,
				"summary":     2.0,
				"remediation": 1.5,
			},
			DefaultHighlightFields: []string{"summary", "remediation"},
		},
	})

	// 2. AI pack (ai, mcp, vector)
	ap := aipack.New(aipack.Options{
		VectorOptions: &vector.Options{
			Dimension:      cloudEmbeddingDim,
			Metric:         vector.MetricCosine,
			M:              16,
			EfConstruction: 64,
			EfSearch:       32,
		},
	})

	// 3. Protocol pack (quic v0.2.0 HTTP/3 & WebTransport, ws, rpc, unified)
	srvTLS := opts.ServerTLS
	if opts.EnableHTTP3 && srvTLS == nil {
		var err error
		srvTLS, cloud.ClientTLS, err = GenerateSelfSignedHTTP3TLS()
		if err != nil {
			return nil, fmt.Errorf("rawcloud: generate HTTP/3 TLS: %w", err)
		}
	}
	h3Addr := strings.TrimSpace(opts.HTTP3Addr)
	if h3Addr == "" && srvTLS != nil {
		h3Addr = "127.0.0.1:0"
	}
	pp := protocolpack.New(protocolpack.Options{
		HTTP3Addr:       h3Addr,
		TLSConfig:       srvTLS,
		EnableDatagrams: true,
	})

	// 4. Ops pack (deploy, pm, vault, acme)
	acmeDirURL := strings.TrimSpace(opts.ACMEDirectoryURL)
	if acmeDirURL == "" {
		acmeDirURL = strings.TrimSpace(cfg.String("ACME_DIRECTORY_URL", ""))
	}
	var acmeCfg *acme.ManagerConfig
	if opts.EnableLocalACME && acmeDirURL == "" {
		ca, err := acme.StartLocalTestCA(acme.LocalTestCAConfig{})
		if err != nil {
			return nil, fmt.Errorf("rawcloud: start local ACME CA: %w", err)
		}
		cloud.localACMECA = ca
		acmeDirURL = ca.DirectoryURL()
	}
	if acmeDirURL != "" {
		acmeCfg = &acme.ManagerConfig{
			DirectoryURL: acmeDirURL,
			HostPolicy:   acme.AllowDomains("cloud.rawgo.local", "localhost"),
		}
	}
	op := opspack.New(opspack.Options{
		ACMEConfig: acmeCfg,
	})

	// 5. Observability pack (telemetry, monitor, waf)
	obp := obspack.New(obspack.Options{
		NodeID:     "rawcloud-ctrl-1",
		MaxSpans:   4096,
		RedactKeys: []string{"plaintext", "ciphertext_b64", "password"},
	})

	// 6. Commerce pack (payment, pdf, i18n, feature)
	appTitle := cfg.String("APP_NAME", "RawCloud Sovereign Zero-Trust Control Plane")
	cp := commercepack.New(commercepack.Options{
		DefaultLocale:   "en-US",
		PersistentFlags: opts.DataDir != "",
		PDFOptions: &pdf.Options{
			Title:           appTitle + " — SOC2 & Zero-Trust Attestation",
			Author:          appTitle,
			Subject:         "Immutable Compliance Ledger, Vault KMS & Progressive Canary Attestation",
			HeaderText:      "RAWCLOUD ZERO-TRUST ATTESTATION (ISO 32000-1 PDF 1.7)",
			FooterText:      "Generated by RawGo Sovereign Control Plane — 100% Zero Third-Party Dependencies",
			PageSize:        pdf.PageA4,
			Margin:          44.0,
			CompressStreams: true,
		},
	})

	cloud.Data = dp
	cloud.AI = ap
	cloud.Protocol = pp
	cloud.Ops = op
	cloud.Observability = obp
	cloud.Commerce = cp

	app, err := core.New(core.Options{
		Config:            cfg,
		DotEnvDir:         opts.DotEnvDir,
		DataDir:           opts.DataDir,
		PrincipalResolver: cloud.resolvePrincipal,
		Extensions:        []core.Extension{dp, ap, pp, op, obp, cp},
	})
	if err != nil {
		if cloud.localACMECA != nil {
			cloud.localACMECA.Close()
		}
		return nil, err
	}
	cloud.Core = app
	if cloud.ColdDBPath == ":memory:" && app.DataDir != "" {
		cloud.ColdDBPath = filepath.Join(app.DataDir, "sqlite", "cold_compliance.sqlite")
	}

	// Persist or restore Shamir threshold shares across local CLI invocations when VaultDir is durable.
	if err := cloud.ensureVaultUnsealed(opts.DisableAutoUnseal); err != nil {
		_ = cloud.Shutdown(context.Background())
		return nil, err
	}

	// Normalize /_rpc/<Service>/<Method> and /_rpc/rpc/<Service>/<Method> onto Protocol.RPCServer's /rpc base path.
	app.Router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/_rpc/") {
				r2 := r.Clone(r.Context())
				trimmed := strings.TrimPrefix(r.URL.Path, "/_rpc")
				if !strings.HasPrefix(trimmed, "/rpc/") {
					trimmed = "/rpc" + trimmed
				}
				r2.URL.Path = trimmed
				r2.URL.RawPath = ""
				next.ServeHTTP(w, r2)
				return
			}
			next.ServeHTTP(w, r)
		})
	})

	// Ensure HTTPServer wraps Core.Handler() with Observability.Middleware (eBPF WAF + W3C traceparent + SLOs).
	maxUpload, _ := app.Config.Int("MAX_UPLOAD_BYTES", 5<<20)
	httpCfg := rawhttp.DefaultServerConfig()
	httpCfg.Addr = app.Config.String("HTTP_ADDR", "127.0.0.1:8096")
	httpCfg.MaxBodyBytes = int64(maxUpload)
	if wrappedSrv, sErr := rawhttp.NewServer(httpCfg, cloud.Handler()); sErr == nil {
		app.HTTPServer = wrappedSrv
	}

	// Configure least-privilege Zero-Trust RBAC permissions on app.Gate.
	app.Gate.GrantRolePermissions(
		"auditor",
		"runbook.search",
		"compliance.read",
		"compliance.pdf",
	)
	app.Gate.GrantRolePermissions(
		"sre-admin",
		"secret.create",
		"secret.rotate",
		"secret.decrypt",
		"rollout.start",
		"rollout.advance",
		"rollout.rollback",
		"runbook.create",
		"runbook.search",
		"compliance.read",
		"compliance.snapshot",
		"compliance.pdf",
	)

	if err := cloud.registerEmbeddedViews(); err != nil {
		_ = cloud.Shutdown(context.Background())
		return nil, err
	}

	cloud.registerOperations()
	if err := cloud.registerMCPSurface(); err != nil {
		_ = cloud.Shutdown(context.Background())
		return nil, err
	}
	if err := cloud.registerRPCSurface(); err != nil {
		_ = cloud.Shutdown(context.Background())
		return nil, err
	}
	if err := cloud.registerHTTPRoutes(); err != nil {
		_ = cloud.Shutdown(context.Background())
		return nil, err
	}

	return cloud, nil
}

// Handler returns the edge-protected HTTP handler wrapping Core.Handler() with Observability.Middleware
// (eBPF-style WAF blocking /.git/config and /.env, W3C traceparent propagation, OTLP span recording, and SLO tracking).
func (c *CloudApp) Handler() http.Handler {
	return c.Observability.Middleware(c.Core.Handler())
}

// Start initializes SQLite v0.3.0 WAL mode, FTS5 virtual table, immutable audit triggers, seed records,
// vector/search indexes, Commerce feature gates, and starts Core + all 6 domain packs.
func (c *CloudApp) Start(ctx context.Context) error {
	if err := c.initSchemaAndSeed(ctx); err != nil {
		return err
	}
	if err := c.rebuildRunbookIndexes(ctx); err != nil {
		return err
	}
	return c.Core.Start(ctx)
}

// Shutdown cleanly drains WebTransport/SSE streams, HTTP/3, ACME, PM supervisor, Vault KMS, Monitor, Queue, and SQLite.
func (c *CloudApp) Shutdown(ctx context.Context) error {
	c.stopOnce.Do(func() {
		close(c.stopCh)
	})
	err := c.Core.Shutdown(ctx)
	if c.localACMECA != nil {
		c.localACMECA.Close()
	}
	return err
}

func (c *CloudApp) ensureVaultUnsealed(disableAuto bool) error {
	if disableAuto || c.Ops == nil || c.Ops.Vault == nil || c.Core == nil || c.Core.DataDir == "" {
		return nil
	}
	sealFile := filepath.Join(c.Core.DataDir, "ops", "dev_unseal_shares.json")
	if len(c.Ops.BootstrapShares) >= 3 {
		if err := os.MkdirAll(filepath.Dir(sealFile), 0o700); err != nil {
			return err
		}
		raw, err := json.Marshal(c.Ops.BootstrapShares[:3])
		if err != nil {
			return err
		}
		if err := os.WriteFile(sealFile, raw, 0o600); err != nil {
			return err
		}
	}
	if c.Ops.Vault.IsSealed() {
		raw, err := os.ReadFile(sealFile)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		var shares []vault.Share
		if err := json.Unmarshal(raw, &shares); err != nil {
			return err
		}
		for _, sh := range shares {
			unsealed, _, uErr := c.Ops.Vault.SubmitUnsealShare(sh)
			if uErr != nil {
				return uErr
			}
			if unsealed {
				break
			}
		}
	}
	_, _ = c.Ops.Vault.CreateKey(DefaultKEKName)
	return nil
}

func (c *CloudApp) registerEmbeddedViews() error {
	c.Core.Views.SetRoot("")
	for _, name := range []string{"login", "console"} {
		raw, err := fs.ReadFile(EmbeddedAssets, "resources/views/"+name+".rawgo.html")
		if err != nil {
			return fmt.Errorf("rawcloud: read embedded view %s: %w", name, err)
		}
		if err := c.Core.Views.RegisterPage(name, string(raw)); err != nil {
			return fmt.Errorf("rawcloud: compile view %s: %w", name, err)
		}
	}
	return nil
}

func (c *CloudApp) resolvePrincipal(ctx context.Context, userID string) (*security.Principal, error) {
	if c.Data == nil || c.Data.SQLiteDB == nil {
		return nil, nil
	}
	q, args, err := rawsql.Select("id", "email", "display_name", "roles").
		From("users").
		WhereEq("email", strings.ToLower(strings.TrimSpace(userID))).
		Limit(1).
		Build(rawcloudSQLiteDialect)
	if err != nil {
		return nil, err
	}
	var id int64
	var email, displayName, rolesCSV string
	err = c.Data.SQLiteDB.QueryRowContext(ctx, q, args...).Scan(&id, &email, &displayName, &rolesCSV)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var roles []string
	for _, r := range strings.Split(rolesCSV, ",") {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			roles = append(roles, trimmed)
		}
	}
	return &security.Principal{
		ID:       email,
		Username: displayName,
		Email:    email,
		Roles:    roles,
		Attributes: map[string]string{
			"uid": fmt.Sprintf("%d", id),
		},
	}, nil
}

func (c *CloudApp) authenticateCredentials(ctx context.Context, email, password string) (*security.Principal, error) {
	cleanEmail := strings.ToLower(strings.TrimSpace(email))
	q, args, err := rawsql.Select("password_hash").
		From("users").
		WhereEq("email", cleanEmail).
		Limit(1).
		Build(rawcloudSQLiteDialect)
	if err != nil {
		return nil, err
	}
	var pwHash string
	if err := c.Data.SQLiteDB.QueryRowContext(ctx, q, args...).Scan(&pwHash); err != nil {
		return nil, errors.New("invalid credentials")
	}
	ok, err := c.Core.Hasher.Verify(pwHash, password)
	if err != nil || !ok {
		return nil, errors.New("invalid credentials")
	}
	p, err := c.resolvePrincipal(ctx, cleanEmail)
	if err != nil || p == nil {
		return nil, errors.New("principal lookup failed")
	}
	return p, nil
}

func (c *CloudApp) initSchemaAndSeed(ctx context.Context) error {
	db := c.Data.SQLiteDB
	if _, err := db.ExecContext(ctx, `PRAGMA journal_mode = WAL;`); err != nil {
		return fmt.Errorf("rawcloud: pragma journal_mode=WAL: %w", err)
	}
	if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = ON;`); err != nil {
		return fmt.Errorf("rawcloud: pragma foreign_keys=ON: %w", err)
	}

	ddlStatements := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY,
			email TEXT UNIQUE NOT NULL,
			display_name TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			roles TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS managed_secrets (
			id INTEGER PRIMARY KEY,
			name TEXT UNIQUE NOT NULL,
			kek_name TEXT NOT NULL,
			key_version INTEGER NOT NULL,
			ciphertext_b64 TEXT NOT NULL,
			rotated_by TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS service_rollouts (
			id INTEGER PRIMARY KEY,
			service_name TEXT UNIQUE NOT NULL,
			version_tag TEXT NOT NULL,
			phase TEXT NOT NULL,
			canary_weight INTEGER NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS runbooks (
			id INTEGER PRIMARY KEY,
			code TEXT UNIQUE NOT NULL,
			title TEXT NOT NULL,
			severity TEXT NOT NULL,
			summary TEXT NOT NULL,
			remediation TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS compliance_events (
			id INTEGER PRIMARY KEY,
			actor TEXT NOT NULL,
			event_kind TEXT NOT NULL,
			target TEXT NOT NULL,
			detail TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		// SQLite v0.3.0 FTS5 Virtual Table with Porter stemming
		`CREATE VIRTUAL TABLE IF NOT EXISTS runbooks_fts USING fts5(code, title, summary, remediation, tokenize = 'porter');`,
		// SQLite v0.3.0 Triggers: FTS5 synchronization, Vault KEK rotation audit, and append-only immutability
		`CREATE TRIGGER IF NOT EXISTS trg_runbooks_fts_sync AFTER INSERT ON runbooks BEGIN INSERT INTO runbooks_fts(rowid, code, title, summary, remediation) VALUES (NEW.id, NEW.code, NEW.title, NEW.summary, NEW.remediation); END;`,
		`CREATE TRIGGER IF NOT EXISTS trg_secrets_rotation_audit AFTER UPDATE OF key_version ON managed_secrets WHEN NEW.key_version > OLD.key_version BEGIN INSERT INTO compliance_events(actor, event_kind, target, detail, created_at) VALUES (NEW.rotated_by, 'SECRET_ROTATED', NEW.name, 'Rotated key version', NEW.updated_at); END;`,
		`CREATE TRIGGER IF NOT EXISTS trg_compliance_immutable_delete BEFORE DELETE ON compliance_events BEGIN SELECT RAISE(ABORT, 'compliance_events ledger is append-only immutable'); END;`,
		`CREATE TRIGGER IF NOT EXISTS trg_compliance_immutable_update BEFORE UPDATE ON compliance_events BEGIN SELECT RAISE(ABORT, 'compliance_events ledger is append-only immutable'); END;`,
	}
	for _, stmt := range ddlStatements {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("rawcloud: schema DDL failed: %w\nSQL: %s", err, stmt)
		}
	}

	// Configure Commerce feature flag & i18n catalog entries.
	if _, ok := c.Commerce.Features.Get(ZeroTrustCanaryFlagKey); !ok {
		if err := c.Commerce.Features.Upsert(feature.Flag{
			Key:                ZeroTrustCanaryFlagKey,
			Description:        "Controls progressive canary blast-radius progression across Zero-Trust edge slots",
			Enabled:            true,
			RolloutBasisPoints: 10000,
		}); err != nil {
			return fmt.Errorf("rawcloud: upsert feature flag: %w", err)
		}
	}
	_ = c.Commerce.I18n.SetMessages("en-US", map[string]string{
		"attestation.header": "Zero-Trust Control Plane Attestation for {org}",
		"attestation.slo":    "HTTP Availability SLI: {sli} (Target 99.9%)",
	})

	now := time.Now().UTC().Format(time.RFC3339)

	// 1. Seed SRE Admin & Read-Only Compliance Auditor accounts
	var userCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&userCount); err != nil {
		return err
	}
	if userCount == 0 {
		sreHash, err := c.Core.Hasher.Hash(DemoSREPass)
		if err != nil {
			return err
		}
		audHash, err := c.Core.Hasher.Hash(DemoAuditorPass)
		if err != nil {
			return err
		}
		seedUsers := []struct {
			email, name, hash, roles string
		}{
			{DemoSREEmail, "Grace Hopper (SRE Admin)", sreHash, "sre-admin"},
			{DemoAuditorEmail, "Ken Thompson (SOC2 Auditor)", audHash, "auditor"},
		}
		for _, u := range seedUsers {
			if _, err := db.ExecContext(ctx,
				`INSERT INTO users (email, display_name, password_hash, roles, created_at) VALUES (?, ?, ?, ?, ?)`,
				u.email, u.name, u.hash, u.roles, now,
			); err != nil {
				return err
			}
		}
	}

	// 2. Seed initial immutable compliance boot event if empty
	var compCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM compliance_events`).Scan(&compCount); err != nil {
		return err
	}
	if compCount == 0 {
		if err := c.appendComplianceEvent(ctx, "system@rawcloud.local", "CONTROL_PLANE_BOOT", "rawcloud-ctrl-1", "Initialized 41-primitive Zero-Trust kernel, SQLite WAL & Shamir Vault KMS"); err != nil {
			return err
		}
	}

	// 3. Seed envelope-encrypted Vault KMS secrets
	var secCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM managed_secrets`).Scan(&secCount); err != nil {
		return err
	}
	if secCount == 0 {
		seedSecrets := []struct {
			name, plaintext string
		}{
			{"prod-postgres-dsn", "postgres://cloud_rw:9f8e7d6c5b4a@db-primary.internal:5432/rawcloud?sslmode=verify-full"},
			{"edge-mtls-root-pin", "sha256// sovereign-zero-trust-spki-pin-2026-v1"},
			{"billing-webhook-hmac", "whsec_rawcloud_sovereign_hmac_signing_key_2026"},
		}
		for _, s := range seedSecrets {
			if _, err := c.encryptAndUpsertSecret(ctx, s.name, s.plaintext, DemoSREEmail); err != nil {
				return fmt.Errorf("rawcloud: seed secret %s: %w", s.name, err)
			}
		}
	}

	// 4. Seed OCI Artifact Layer + ReleaseLayout + Canary & Promoted Service Rollouts
	var rolloutCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM service_rollouts`).Scan(&rolloutCount); err != nil {
		return err
	}
	if rolloutCount == 0 {
		if err := c.seedInitialRollouts(ctx); err != nil {
			return fmt.Errorf("rawcloud: seed rollouts: %w", err)
		}
	} else {
		c.restoreRolloutSlots(ctx)
	}

	// 5. Seed SRE Incident Runbooks (automatically synced into runbooks_fts via trg_runbooks_fts_sync!)
	var rbCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM runbooks`).Scan(&rbCount); err != nil {
		return err
	}
	if rbCount == 0 {
		seedRunbooks := []CreateRunbookInput{
			{
				Code:        "RB-VAULT-01",
				Title:       "Vault KMS KEK Rotation & Envelope Rewrap Procedure",
				Severity:    "critical",
				Summary:     "Zero-downtime rotation of default-ops-kek envelope encryption keys and Shamir seal verification.",
				Remediation: "Execute cloud.rotate_secret or CLI rotate-secret to rotate default-ops-kek, rewrap DEK envelopes in managed_secrets, and verify SECRET_ROTATED audit trail in compliance_events.",
			},
			{
				Code:        "RB-CANARY-02",
				Title:       "Canary Traffic Wave Progression & Automatic SLO Burn-Rate Rollback",
				Severity:    "high",
				Summary:     "Progressive blue-green canary rollout gating with error-budget burn-rate protection.",
				Remediation: "Check zero-trust-canary-gate in Commerce.Features and http_availability SLI in Observability.Monitor before advancing canary waves; trigger immediate rollback if P99 latency or 5xx error budget burns.",
			},
			{
				Code:        "RB-WAF-03",
				Title:       "Edge eBPF WAF Dotfile Probe & Credential Exposure Mitigation",
				Severity:    "high",
				Summary:     "Investigating 403 Forbidden blocks from core-observability-bpf-shield on /.env and /.git/config.",
				Remediation: "Inspect recent WAF attack verdicts at /_packs/observability/status and correlate W3C traceparent spans in /_packs/observability/traces/otlp before rotating exposed credentials.",
			},
			{
				Code:        "RB-SQLITE-04",
				Title:       "Immutable Compliance Ledger & Cold Vault ATTACH DATABASE Snapshot",
				Severity:    "medium",
				Summary:     "Cross-database archival from WAL main.compliance_events into cold_compliance.sqlite.",
				Remediation: "Run compliance.snapshot_cold to ATTACH cold_compliance.sqlite, copy append-only rows, verify cross-database JOIN parity, DETACH cleanly, and export signed PDF 1.7 SOC2 attestation.",
			},
		}
		for _, rb := range seedRunbooks {
			if _, err := db.ExecContext(ctx,
				`INSERT INTO runbooks (code, title, severity, summary, remediation) VALUES (?, ?, ?, ?, ?)`,
				rb.Code, rb.Title, rb.Severity, rb.Summary, rb.Remediation,
			); err != nil {
				return fmt.Errorf("rawcloud: seed runbook %s: %w", rb.Code, err)
			}
		}
	}

	return nil
}

func (c *CloudApp) seedInitialRollouts(ctx context.Context) error {
	// Stage a deterministic OCI artifact layer + manifest + release layout in Ops.Layers & Ops.OpenReleaseLayout
	if c.Ops != nil && c.Ops.Layers != nil && c.Core.DataDir != "" {
		layerDesc, lErr := c.Ops.Layers.BuildLayerFromFiles(map[string][]byte{
			"bin/edge-gateway.manifest": []byte("service=edge-gateway\nversion=v2.4.0-rc1\nmode=zero-trust\n"),
		}, map[string]string{"org.opencontainers.image.title": "edge-gateway"})
		if lErr == nil {
			mDesc, manifest, mErr := c.Ops.Layers.BuildManifest(
				"edge-gateway:v2.4.0-rc1",
				deploy.OCIImageConfig{
					Architecture: "arm64",
					OS:           "linux",
					Entrypoint:   []string{"/bin/edge-gateway"},
					CreatedAt:    time.Now().UTC(),
				},
				[]deploy.OCIDescriptor{layerDesc},
				map[string]string{"rawcloud.channel": "canary"},
			)
			_ = manifest
			if mErr == nil {
				relRoot := filepath.Join(c.Core.DataDir, "ops", "releases", "edge-gateway")
				if layout, rErr := c.Ops.OpenReleaseLayout(relRoot); rErr == nil {
					for _, prof := range deploy.BuiltinProfileCatalog() {
						if prof.Name != deploy.ProfileRawGoServiceV1 {
							continue
						}
						att, aErr := deploy.SignArtifactHMAC(deploy.ArtifactAttestation{
							ManifestDigest: mDesc.Digest,
							ProfileName:    prof.Name,
							ProfileSchema:  prof.SchemaVersion,
							SourceRevision: "edge-gateway@v2.4.0-rc1",
							BuilderID:      "rawcloud-control-plane",
							SignedAt:       time.Now().UTC(),
						}, "rawcloud-ci-hmac", []byte(c.Core.Config.String("APP_SECRET", "rawcloud-default-dev-secret-2026")))
						if aErr == nil {
							if _, sErr := layout.StageRelease(c.Ops.Layers, "v2.4.0-rc1", mDesc.Digest, prof, att, 1); sErr == nil {
								_, _ = layout.ActivateRelease("v2.4.0-rc1", 1)
							}
						}
						break
					}
				}
			}
		}
	}

	// 1. Progressive canary service: edge-gateway at 25% canary weight
	st1, err := c.Ops.Rollouts.StartRollout(deploy.RolloutSpec{
		ServiceName: "edge-gateway",
		StableSlot:  "blue",
		CanarySlot:  "green",
		StableImage: "edge-gateway:v2.3.8",
		CanaryImage: "edge-gateway:v2.4.0-rc1",
		CanarySteps: []int{10, 25, 50, 100},
		SLO: deploy.SLOThresholds{
			MaxErrorRate:   0.02,
			MaxP99Latency:  250 * time.Millisecond,
			MinSampleCount: 5,
		},
	})
	if err != nil {
		return err
	}
	st1, err = c.Ops.Rollouts.AdvanceCanary("edge-gateway")
	if err != nil {
		return err
	}
	if err := c.persistRolloutStatus(ctx, st1, "v2.4.0-rc1"); err != nil {
		return err
	}

	// 2. Promoted baseline service: vault-kms-agent at 100%
	st2, err := c.Ops.Rollouts.StartRollout(deploy.RolloutSpec{
		ServiceName: "vault-kms-agent",
		StableSlot:  "blue",
		CanarySlot:  "green",
		StableImage: "vault-kms-agent:v1.8.0",
		CanaryImage: "vault-kms-agent:v1.9.0",
		CanarySteps: []int{100},
	})
	if err != nil {
		return err
	}
	return c.persistRolloutStatus(ctx, st2, "v1.9.0")
}

func (c *CloudApp) restoreRolloutSlots(ctx context.Context) {
	rows, err := c.listRollouts(ctx)
	if err != nil {
		return
	}
	for _, r := range rows {
		if _, ok := c.Ops.Rollouts.GetRollout(r.ServiceName); !ok {
			steps := []int{10, 25, 50, 100}
			if r.CanaryWeight >= 100 || r.Phase == string(deploy.PhasePromoted) {
				steps = []int{100}
			}
			_, _ = c.Ops.Rollouts.StartRollout(deploy.RolloutSpec{
				ServiceName: r.ServiceName,
				StableSlot:  "blue",
				CanarySlot:  "green",
				StableImage: r.ServiceName + ":stable",
				CanaryImage: r.ServiceName + ":" + r.VersionTag,
				CanarySteps: steps,
			})
		}
	}
}

func (c *CloudApp) persistRolloutStatus(ctx context.Context, st deploy.RolloutStatus, versionTag string) error {
	if versionTag == "" {
		if idx := strings.LastIndex(st.CanaryImage, ":"); idx >= 0 && idx+1 < len(st.CanaryImage) {
			versionTag = st.CanaryImage[idx+1:]
		} else {
			versionTag = "v1.0.0"
		}
	}
	now := st.UpdatedAt.UTC().Format(time.RFC3339)
	res, err := c.Data.SQLiteDB.ExecContext(ctx,
		`UPDATE service_rollouts SET version_tag = ?, phase = ?, canary_weight = ?, updated_at = ? WHERE service_name = ?`,
		versionTag, string(st.Phase), st.CanaryWeight, now, st.ServiceName,
	)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		_, err = c.Data.SQLiteDB.ExecContext(ctx,
			`INSERT INTO service_rollouts (service_name, version_tag, phase, canary_weight, updated_at) VALUES (?, ?, ?, ?, ?)`,
			st.ServiceName, versionTag, string(st.Phase), st.CanaryWeight, now,
		)
	}
	return err
}

func (c *CloudApp) rebuildRunbookIndexes(ctx context.Context) error {
	runbooks, err := c.listRunbooks(ctx)
	if err != nil {
		return err
	}
	for _, rb := range runbooks {
		if err := c.indexSingleRunbook(ctx, rb); err != nil {
			return err
		}
	}
	return nil
}

func (c *CloudApp) indexSingleRunbook(ctx context.Context, rb RunbookRecord) error {
	if err := c.Data.Search.Index(ctx, search.Document{
		ID: rb.Code,
		Fields: map[string]string{
			"code":        rb.Code,
			"title":       rb.Title,
			"severity":    rb.Severity,
			"summary":     rb.Summary,
			"remediation": rb.Remediation,
		},
	}); err != nil {
		return err
	}
	vec := embedCloudText(rb.Code + " " + rb.Title + " " + rb.Summary + " " + rb.Remediation)
	return c.AI.Vectors.Upsert(vector.Record{
		ID:     rb.Code,
		Vector: vec,
		Metadata: map[string]string{
			"code":     rb.Code,
			"severity": rb.Severity,
			"title":    rb.Title,
		},
	})
}

func embedCloudText(text string) []float32 {
	vec := make([]float32, cloudEmbeddingDim)
	tokens := strings.Fields(strings.ToLower(text))
	if len(tokens) == 0 {
		vec[0] = 1.0
		return vec
	}
	for _, tok := range tokens {
		tok = strings.Trim(tok, ".,;:!?()[]{}\"'`")
		if len(tok) < 2 {
			continue
		}
		sum := sha256.Sum256([]byte(tok))
		idx1 := int(binary.LittleEndian.Uint16(sum[0:2])) % cloudEmbeddingDim
		idx2 := int(binary.LittleEndian.Uint16(sum[2:4])) % cloudEmbeddingDim
		sign := float32(1.0)
		if sum[4]&1 == 1 {
			sign = -1.0
		}
		vec[idx1] += sign * 1.0
		vec[idx2] += 0.5

		switch {
		case strings.Contains(tok, "vault") || strings.Contains(tok, "kek") || strings.Contains(tok, "secret") || strings.Contains(tok, "rotat") || strings.Contains(tok, "envelop") || strings.Contains(tok, "shamir"):
			vec[0] += 2.4
			vec[1] += 1.6
		case strings.Contains(tok, "canary") || strings.Contains(tok, "rollout") || strings.Contains(tok, "slo") || strings.Contains(tok, "rollback") || strings.Contains(tok, "blue") || strings.Contains(tok, "deploy"):
			vec[2] += 2.4
			vec[3] += 1.6
		case strings.Contains(tok, "waf") || strings.Contains(tok, "bpf") || strings.Contains(tok, "env") || strings.Contains(tok, "git") || strings.Contains(tok, "trace") || strings.Contains(tok, "otlp"):
			vec[4] += 2.4
			vec[5] += 1.6
		case strings.Contains(tok, "sqlite") || strings.Contains(tok, "attach") || strings.Contains(tok, "cold") || strings.Contains(tok, "compliance") || strings.Contains(tok, "audit") || strings.Contains(tok, "pdf"):
			vec[6] += 2.4
			vec[7] += 1.6
		}
	}
	var norm float64
	for _, v := range vec {
		norm += float64(v * v)
	}
	if norm > 0 {
		inv := float32(1.0 / math.Sqrt(norm))
		for i := range vec {
			vec[i] *= inv
		}
	}
	return vec
}

func (c *CloudApp) encryptAndUpsertSecret(ctx context.Context, name, plaintext, actor string) (ManagedSecretRecord, error) {
	cleanName := strings.TrimSpace(name)
	if actor == "" {
		actor = DemoSREEmail
	}
	env, err := c.Ops.Vault.EncryptEnvelope(DefaultKEKName, []byte(plaintext), []byte(cleanName))
	if err != nil {
		return ManagedSecretRecord{}, err
	}
	rawEnv, err := json.Marshal(env)
	if err != nil {
		return ManagedSecretRecord{}, err
	}
	b64 := base64.StdEncoding.EncodeToString(rawEnv)
	_ = c.Ops.Vault.PutSecret("managed/"+cleanName, map[string]string{
		"kek_name":    env.KeyName,
		"key_version": fmt.Sprintf("%d", env.KeyVersion),
	})

	now := time.Now().UTC().Format(time.RFC3339)
	res, err := c.Data.SQLiteDB.ExecContext(ctx,
		`UPDATE managed_secrets SET kek_name = ?, key_version = ?, ciphertext_b64 = ?, rotated_by = ?, updated_at = ? WHERE name = ?`,
		env.KeyName, env.KeyVersion, b64, actor, now, cleanName,
	)
	if err != nil {
		return ManagedSecretRecord{}, err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		if _, err := c.Data.SQLiteDB.ExecContext(ctx,
			`INSERT INTO managed_secrets (name, kek_name, key_version, ciphertext_b64, rotated_by, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			cleanName, env.KeyName, env.KeyVersion, b64, actor, now,
		); err != nil {
			return ManagedSecretRecord{}, err
		}
	}
	return c.getSecretByName(ctx, cleanName)
}

func (c *CloudApp) appendComplianceEvent(ctx context.Context, actor, kind, target, detail string) error {
	if strings.TrimSpace(actor) == "" {
		actor = "system@rawcloud.local"
	}
	_, err := c.Data.SQLiteDB.ExecContext(ctx,
		`INSERT INTO compliance_events (actor, event_kind, target, detail, created_at) VALUES (?, ?, ?, ?, ?)`,
		actor, kind, target, detail, time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func sanitizeFTS5MatchQuery(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	// Preserve explicit FTS5 boolean/phrase queries if free of unsafe syntax characters
	hasSpecial := false
	for _, r := range trimmed {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSpace(r) || r == '"' || r == '*' || r == '_' || r == '-') {
			hasSpecial = true
			break
		}
	}
	if !hasSpecial && !strings.Contains(trimmed, "-") && strings.Count(trimmed, `"`)%2 == 0 {
		return trimmed
	}
	var toks []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			w := cur.String()
			cur.Reset()
			upper := strings.ToUpper(w)
			if upper == "AND" || upper == "OR" || upper == "NOT" {
				return
			}
			toks = append(toks, w)
		}
	}
	for _, r := range trimmed {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	if len(toks) == 0 {
		return ""
	}
	return strings.Join(toks, " OR ")
}

func (c *CloudApp) registerOperations() {
	app := c.Core

	// 1. Create or update envelope-encrypted Vault KMS secret
	app.RegisterOperation("secret.create", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		in := CreateSecretInput{
			Name:      strings.TrimSpace(cloudStrVal(input["name"])),
			Plaintext: cloudStrVal(input["plaintext"]),
		}
		if res, err := app.Validator.ValidateContext(ctx, in); err != nil || !res.Valid() {
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}
		actor := cloudStrVal(input["actor"])
		if actor == "" {
			actor = DemoSREEmail
		}
		rec, err := c.encryptAndUpsertSecret(ctx, in.Name, in.Plaintext, actor)
		if err != nil {
			return nil, err
		}
		_ = c.appendComplianceEvent(ctx, actor, "SECRET_CREATED", rec.Name, fmt.Sprintf("Encrypted with %s@v%d", rec.KEKName, rec.KeyVersion))
		c.hub.publish(LiveCloudEvent{
			Kind:   "secret.created",
			Target: rec.Name,
			Phase:  fmt.Sprintf("v%d", rec.KeyVersion),
			Actor:  actor,
			Detail: fmt.Sprintf("Envelope encrypted under %s@v%d", rec.KEKName, rec.KeyVersion),
		})
		return rec, nil
	})

	// 2. Decrypt envelope-encrypted Vault KMS secret in memory
	app.RegisterOperation("secret.decrypt", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		name := strings.TrimSpace(cloudStrVal(input["name"]))
		rec, err := c.getSecretByName(ctx, name)
		if err != nil {
			return nil, err
		}
		rawEnv, err := base64.StdEncoding.DecodeString(rec.CiphertextB64)
		if err != nil {
			return nil, err
		}
		var env vault.EnvelopeCiphertext
		if err := json.Unmarshal(rawEnv, &env); err != nil {
			return nil, err
		}
		pt, err := c.Ops.Vault.DecryptEnvelope(env, []byte(rec.Name))
		if err != nil {
			return nil, err
		}
		return DecryptedSecretView{
			Name:       rec.Name,
			KEKName:    rec.KEKName,
			KeyVersion: rec.KeyVersion,
			Plaintext:  string(pt),
			RotatedBy:  rec.RotatedBy,
			UpdatedAt:  rec.UpdatedAt,
		}, nil
	})

	// 3. Rotate Vault KEK & re-wrap envelope ciphertext (fires SQLite trigger trg_secrets_rotation_audit!)
	app.RegisterOperation("secret.rotate", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		in := RotateSecretInput{
			Name: strings.TrimSpace(cloudStrVal(input["name"])),
		}
		if res, err := app.Validator.ValidateContext(ctx, in); err != nil || !res.Valid() {
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}
		actor := cloudStrVal(input["actor"])
		if actor == "" {
			actor = DemoSREEmail
		}

		rec, err := c.getSecretByName(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		rawEnv, err := base64.StdEncoding.DecodeString(rec.CiphertextB64)
		if err != nil {
			return nil, err
		}
		var env vault.EnvelopeCiphertext
		if err := json.Unmarshal(rawEnv, &env); err != nil {
			return nil, err
		}

		if _, err := c.Ops.Vault.RotateKey(rec.KEKName); err != nil {
			return nil, err
		}
		rewrapped, err := c.Ops.Vault.RewrapEnvelope(env)
		if err != nil {
			return nil, err
		}
		newRaw, err := json.Marshal(rewrapped)
		if err != nil {
			return nil, err
		}
		newB64 := base64.StdEncoding.EncodeToString(newRaw)
		now := time.Now().UTC().Format(time.RFC3339)

		// Updating key_version > OLD.key_version automatically fires trg_secrets_rotation_audit in SQLite!
		if _, err := c.Data.SQLiteDB.ExecContext(ctx,
			`UPDATE managed_secrets SET key_version = ?, ciphertext_b64 = ?, rotated_by = ?, updated_at = ? WHERE name = ?`,
			rewrapped.KeyVersion, newB64, actor, now, rec.Name,
		); err != nil {
			return nil, err
		}
		_ = c.Ops.Vault.PutSecret("managed/"+rec.Name, map[string]string{
			"kek_name":    rewrapped.KeyName,
			"key_version": fmt.Sprintf("%d", rewrapped.KeyVersion),
		})

		updated, err := c.getSecretByName(ctx, rec.Name)
		if err != nil {
			return nil, err
		}
		c.hub.publish(LiveCloudEvent{
			Kind:   "secret.rotated",
			Target: updated.Name,
			Phase:  fmt.Sprintf("v%d", updated.KeyVersion),
			Actor:  actor,
			Detail: fmt.Sprintf("Rotated KEK %s to v%d and rewrapped DEK", updated.KEKName, updated.KeyVersion),
		})
		return updated, nil
	})

	// 4. Start new Blue-Green / Canary service rollout
	app.RegisterOperation("rollout.start", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		in := StartRolloutInput{
			ServiceName: strings.TrimSpace(cloudStrVal(input["service_name"])),
			VersionTag:  strings.TrimSpace(cloudStrVal(input["version_tag"])),
		}
		if res, err := app.Validator.ValidateContext(ctx, in); err != nil || !res.Valid() {
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}
		actor := cloudStrVal(input["actor"])
		if actor == "" {
			actor = DemoSREEmail
		}

		gateEval := c.Commerce.Features.Evaluate(ZeroTrustCanaryFlagKey, feature.EvalContext{
			SubjectKey: in.ServiceName,
		})
		if !gateEval.Enabled {
			return nil, fmt.Errorf("canary gate %s blocked rollout (%s)", ZeroTrustCanaryFlagKey, gateEval.Reason)
		}

		st, err := c.Ops.Rollouts.StartRollout(deploy.RolloutSpec{
			ServiceName: in.ServiceName,
			StableSlot:  "blue",
			CanarySlot:  "green",
			StableImage: in.ServiceName + ":stable",
			CanaryImage: in.ServiceName + ":" + in.VersionTag,
			CanarySteps: []int{10, 25, 50, 100},
			SLO: deploy.SLOThresholds{
				MaxErrorRate:   0.02,
				MaxP99Latency:  250 * time.Millisecond,
				MinSampleCount: 5,
			},
		})
		if err != nil {
			return nil, err
		}
		if err := c.persistRolloutStatus(ctx, st, in.VersionTag); err != nil {
			return nil, err
		}
		_ = c.appendComplianceEvent(ctx, actor, "ROLLOUT_STARTED", in.ServiceName, fmt.Sprintf("Started canary %s at %d%% weight", in.VersionTag, st.CanaryWeight))
		c.AI.MCPServer.NotifyResourceUpdated("rawcloud://rollouts/" + in.ServiceName)
		c.hub.publish(LiveCloudEvent{
			Kind:   "rollout.started",
			Target: in.ServiceName,
			Phase:  string(st.Phase),
			Actor:  actor,
			Detail: fmt.Sprintf("Canary %s started at %d%% traffic", in.VersionTag, st.CanaryWeight),
		})
		return c.getRolloutByService(ctx, in.ServiceName)
	})

	// 5. Advance progressive canary rollout wave (gated by Commerce.Features & Monitor.SLOs)
	app.RegisterOperation("rollout.advance", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		in := AdvanceRolloutInput{
			ServiceName: strings.TrimSpace(cloudStrVal(input["service_name"])),
		}
		if res, err := app.Validator.ValidateContext(ctx, in); err != nil || !res.Valid() {
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}
		actor := cloudStrVal(input["actor"])
		if actor == "" {
			actor = DemoSREEmail
		}

		gateEval := c.Commerce.Features.Evaluate(ZeroTrustCanaryFlagKey, feature.EvalContext{
			SubjectKey: in.ServiceName,
		})
		if !gateEval.Enabled {
			return nil, fmt.Errorf("canary gate %s disabled (%s)", ZeroTrustCanaryFlagKey, gateEval.Reason)
		}

		existing, err := c.getRolloutByService(ctx, in.ServiceName)
		if err != nil {
			return nil, err
		}
		if _, ok := c.Ops.Rollouts.GetRollout(in.ServiceName); !ok {
			_, _ = c.Ops.Rollouts.StartRollout(deploy.RolloutSpec{
				ServiceName: in.ServiceName,
				StableSlot:  "blue",
				CanarySlot:  "green",
				StableImage: in.ServiceName + ":stable",
				CanaryImage: in.ServiceName + ":" + existing.VersionTag,
				CanarySteps: []int{10, 25, 50, 100},
			})
		}

		st, err := c.Ops.Rollouts.AdvanceCanary(in.ServiceName)
		if err != nil {
			return nil, err
		}
		if err := c.persistRolloutStatus(ctx, st, existing.VersionTag); err != nil {
			return nil, err
		}
		_ = c.appendComplianceEvent(ctx, actor, "ROLLOUT_ADVANCED", in.ServiceName, fmt.Sprintf("Phase=%s canary_weight=%d%%", st.Phase, st.CanaryWeight))
		c.AI.MCPServer.NotifyResourceUpdated("rawcloud://rollouts/" + in.ServiceName)
		c.hub.publish(LiveCloudEvent{
			Kind:   "rollout.advanced",
			Target: in.ServiceName,
			Phase:  string(st.Phase),
			Actor:  actor,
			Detail: fmt.Sprintf("Advanced %s to %d%% (%s)", in.ServiceName, st.CanaryWeight, st.Phase),
		})
		return c.getRolloutByService(ctx, in.ServiceName)
	})

	// 6. Rollback canary deployment on SLO breach or operator abort
	app.RegisterOperation("rollout.rollback", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		reason := strings.TrimSpace(cloudStrVal(input["reason"]))
		if reason == "" {
			reason = "Operator-initiated Zero-Trust blast-radius abort"
		}
		in := RollbackRolloutInput{
			ServiceName: strings.TrimSpace(cloudStrVal(input["service_name"])),
			Reason:      reason,
		}
		if res, err := app.Validator.ValidateContext(ctx, in); err != nil || !res.Valid() {
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}
		actor := cloudStrVal(input["actor"])
		if actor == "" {
			actor = DemoSREEmail
		}

		existing, err := c.getRolloutByService(ctx, in.ServiceName)
		if err != nil {
			return nil, err
		}
		st, _, evalErr := c.Ops.Rollouts.EvaluateSLO(in.ServiceName, deploy.SLOMetricsSnapshot{
			SampleCount: 100,
			ErrorRate:   0.25,
			P99Latency:  900 * time.Millisecond,
		})
		if evalErr != nil || st.Phase != deploy.PhaseRolledBack {
			st = deploy.RolloutStatus{
				ServiceName:  in.ServiceName,
				Phase:        deploy.PhaseRolledBack,
				StableWeight: 100,
				CanaryWeight: 0,
				UpdatedAt:    time.Now().UTC(),
			}
		}
		if err := c.persistRolloutStatus(ctx, st, existing.VersionTag); err != nil {
			return nil, err
		}
		_ = c.appendComplianceEvent(ctx, actor, "ROLLOUT_ROLLED_BACK", in.ServiceName, in.Reason)
		c.AI.MCPServer.NotifyResourceUpdated("rawcloud://rollouts/" + in.ServiceName)
		c.hub.publish(LiveCloudEvent{
			Kind:   "rollout.rolled_back",
			Target: in.ServiceName,
			Phase:  string(deploy.PhaseRolledBack),
			Actor:  actor,
			Detail: in.Reason,
		})
		return c.getRolloutByService(ctx, in.ServiceName)
	})

	// 7. Create SRE Incident Runbook (syncs automatically to runbooks_fts via trg_runbooks_fts_sync + HNSW)
	app.RegisterOperation("runbook.create", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		in := CreateRunbookInput{
			Code:        strings.ToUpper(strings.TrimSpace(cloudStrVal(input["code"]))),
			Title:       strings.TrimSpace(cloudStrVal(input["title"])),
			Severity:    strings.ToLower(strings.TrimSpace(cloudStrVal(input["severity"]))),
			Summary:     strings.TrimSpace(cloudStrVal(input["summary"])),
			Remediation: strings.TrimSpace(cloudStrVal(input["remediation"])),
		}
		if res, err := app.Validator.ValidateContext(ctx, in); err != nil || !res.Valid() {
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}
		actor := cloudStrVal(input["actor"])
		if actor == "" {
			actor = DemoSREEmail
		}

		if _, err := c.Data.SQLiteDB.ExecContext(ctx,
			`INSERT INTO runbooks (code, title, severity, summary, remediation) VALUES (?, ?, ?, ?, ?)`,
			in.Code, in.Title, in.Severity, in.Summary, in.Remediation,
		); err != nil {
			return nil, err
		}
		rb, err := c.getRunbookByCode(ctx, in.Code)
		if err != nil {
			return nil, err
		}
		if err := c.indexSingleRunbook(ctx, rb); err != nil {
			return nil, err
		}
		_ = c.appendComplianceEvent(ctx, actor, "RUNBOOK_PUBLISHED", rb.Code, rb.Title)
		c.hub.publish(LiveCloudEvent{
			Kind:   "runbook.created",
			Target: rb.Code,
			Phase:  rb.Severity,
			Actor:  actor,
			Detail: rb.Title,
		})
		return rb, nil
	})

	// 8. SQLite v0.3.0 FTS5 (MATCH + bm25 + <mark> snippet) + HNSW Vector Hybrid Runbook Search
	app.RegisterOperation("runbook.search", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		in := SearchRunbookInput{
			Query: strings.TrimSpace(cloudStrVal(input["query"])),
			Limit: 6,
		}
		if lim, ok := input["limit"].(int); ok && lim > 0 {
			in.Limit = lim
		} else if limF, ok := input["limit"].(float64); ok && limF > 0 {
			in.Limit = int(limF)
		}
		if res, err := app.Validator.ValidateContext(ctx, in); err != nil || !res.Valid() {
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}

		type ftsHit struct {
			code     string
			title    string
			severity string
			bm25Val  float64
			snippet  string
			rank     int
		}
		ftsHits := make(map[string]ftsHit)
		matchExpr := sanitizeFTS5MatchQuery(in.Query)
		if matchExpr != "" {
			const ftsSQL = `SELECT r.code, r.title, r.severity, bm25(runbooks_fts), snippet(runbooks_fts, 3, '<mark>', '</mark>', '...', 14) FROM runbooks_fts JOIN runbooks r ON r.id = runbooks_fts.rowid WHERE runbooks_fts MATCH ? ORDER BY bm25(runbooks_fts)`
			rows, qErr := c.Data.SQLiteDB.QueryContext(ctx, ftsSQL, matchExpr)
			if qErr != nil {
				return nil, fmt.Errorf("rawcloud: FTS5 query failed: %w", qErr)
			}
			idx := 0
			for rows.Next() {
				var h ftsHit
				if sErr := rows.Scan(&h.code, &h.title, &h.severity, &h.bm25Val, &h.snippet); sErr != nil {
					_ = rows.Close()
					return nil, sErr
				}
				idx++
				h.rank = idx
				ftsHits[h.code] = h
			}
			_ = rows.Close()
		}

		qVec := embedCloudText(in.Query)
		vecResults, vErr := c.AI.Vectors.Search(vector.SearchRequest{
			Vector: qVec,
			TopK:   in.Limit * 2,
		})
		if vErr != nil {
			return nil, vErr
		}
		vecRanks := make(map[string]int, len(vecResults))
		vecScores := make(map[string]float64, len(vecResults))
		for i, vr := range vecResults {
			vecRanks[vr.ID] = i + 1
			vecScores[vr.ID] = float64(vr.Score)
		}

		candidateCodes := make(map[string]struct{}, len(ftsHits)+len(vecResults))
		for code := range ftsHits {
			candidateCodes[code] = struct{}{}
		}
		for _, vr := range vecResults {
			candidateCodes[vr.ID] = struct{}{}
		}

		const rrfK = 60.0
		out := make([]HybridRunbookHit, 0, len(candidateCodes))
		for code := range candidateCodes {
			rb, gErr := c.getRunbookByCode(ctx, code)
			if gErr != nil {
				continue
			}
			fh, hasFTS := ftsHits[code]
			vRank := vecRanks[code]
			vScore := vecScores[code]

			// Require either an FTS5 lexical match or a meaningful positive cosine vector match
			if !hasFTS && vScore < 0.20 {
				continue
			}

			var rrf float64
			fRank := 0
			snip := rb.Summary
			bm25Score := 0.0
			if hasFTS {
				fRank = fh.rank
				bm25Score = fh.bm25Val
				if strings.TrimSpace(fh.snippet) != "" {
					snip = fh.snippet
				}
				rrf += 1.0 / (rrfK + float64(fRank))
			}
			if vRank > 0 {
				rrf += 1.0 / (rrfK + float64(vRank))
			}

			out = append(out, HybridRunbookHit{
				Code:        rb.Code,
				Title:       rb.Title,
				Severity:    rb.Severity,
				Summary:     rb.Summary,
				Remediation: rb.Remediation,
				Snippet:     snip,
				FTSBM25:     math.Round(bm25Score*10000) / 10000,
				VectorScore: math.Round(vScore*10000) / 10000,
				HybridScore: math.Round(rrf*10000) / 10000,
				FTSRank:     fRank,
				VectorRank:  vRank,
			})
		}

		sort.Slice(out, func(i, j int) bool {
			if out[i].HybridScore == out[j].HybridScore {
				if out[i].FTSRank > 0 && out[j].FTSRank > 0 && out[i].FTSRank != out[j].FTSRank {
					return out[i].FTSRank < out[j].FTSRank
				}
				return out[i].Code < out[j].Code
			}
			return out[i].HybridScore > out[j].HybridScore
		})
		if len(out) > in.Limit {
			out = out[:in.Limit]
		}
		return out, nil
	})

	// 9. SQLite v0.3.0 ATTACH DATABASE Cold Compliance Vault Snapshot & Cross-DB JOIN Verification
	app.RegisterOperation("compliance.snapshot_cold", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		c.snapMu.Lock()
		defer c.snapMu.Unlock()

		actor := cloudStrVal(input["actor"])
		if actor == "" {
			actor = DemoSREEmail
		}

		if c.ColdDBPath != "" && c.ColdDBPath != ":memory:" {
			if err := os.MkdirAll(filepath.Dir(c.ColdDBPath), 0o755); err != nil {
				return nil, err
			}
		}

		conn, err := c.Data.SQLiteDB.Conn(ctx)
		if err != nil {
			return nil, err
		}
		defer conn.Close()

		if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS cold_compliance`, c.ColdDBPath); err != nil {
			return nil, fmt.Errorf("rawcloud: ATTACH DATABASE cold_compliance failed: %w", err)
		}
		detached := false
		defer func() {
			if !detached {
				_, _ = conn.ExecContext(context.Background(), `DETACH DATABASE cold_compliance`)
			}
		}()

		if _, err := conn.ExecContext(ctx,
			`CREATE TABLE IF NOT EXISTS cold_compliance.immutable_archive (
				event_id INTEGER PRIMARY KEY,
				actor TEXT,
				event_kind TEXT,
				target TEXT,
				detail TEXT,
				created_at TEXT
			)`,
		); err != nil {
			return nil, fmt.Errorf("rawcloud: create cold_compliance.immutable_archive: %w", err)
		}

		if _, err := conn.ExecContext(ctx,
			`INSERT OR IGNORE INTO cold_compliance.immutable_archive
			 SELECT id, actor, event_kind, target, detail, created_at
			 FROM main.compliance_events
			 WHERE id NOT IN (SELECT event_id FROM cold_compliance.immutable_archive)`,
		); err != nil {
			return nil, fmt.Errorf("rawcloud: cross-DB archive INSERT failed: %w", err)
		}

		var mainCount, coldCount, joinedParity int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM main.compliance_events`).Scan(&mainCount); err != nil {
			return nil, err
		}
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM cold_compliance.immutable_archive`).Scan(&coldCount); err != nil {
			return nil, err
		}
		if err := conn.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM main.compliance_events m
			 INNER JOIN cold_compliance.immutable_archive c
			 ON c.event_id = m.id AND c.event_kind = m.event_kind AND c.target = m.target`,
		).Scan(&joinedParity); err != nil {
			return nil, fmt.Errorf("rawcloud: cross-DB JOIN parity check failed: %w", err)
		}

		if _, err := conn.ExecContext(ctx, `DETACH DATABASE cold_compliance`); err != nil {
			return nil, fmt.Errorf("rawcloud: DETACH DATABASE cold_compliance failed: %w", err)
		}
		detached = true

		report := ColdComplianceSnapshotReport{
			ColdDatabasePath:  c.ColdDBPath,
			MainEventCount:    mainCount,
			ColdArchivedCount: coldCount,
			JoinedParityCount: joinedParity,
			ParityVerified:    mainCount > 0 && mainCount == coldCount && joinedParity == mainCount,
			SnapshottedAt:     time.Now().UTC().Format(time.RFC3339),
		}
		c.hub.publish(LiveCloudEvent{
			Kind:   "compliance.snapshotted",
			Target: filepath.Base(c.ColdDBPath),
			Phase:  fmt.Sprintf("archived=%d", coldCount),
			Actor:  actor,
			Detail: fmt.Sprintf("Verified cross-DB JOIN parity (%d/%d events)", joinedParity, mainCount),
		})
		return report, nil
	})

	// 10. Control-Plane Live Stats across all 6 domain packs
	app.RegisterOperation("cloud.stats", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return c.computeStats(ctx)
	})
}

// registerMCPSurface registers SRE automation tools, RFC 6570 resource templates, and prompts on AI.MCPServer (/_mcp).
func (c *CloudApp) registerMCPSurface() error {
	srv := c.AI.MCPServer

	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "cloud.rotate_secret",
		Description: "Rotates Vault KMS default-ops-kek epoch, rewraps managed secret DEK envelope, and records immutable SQLite trigger audit",
	}, func(ctx context.Context, _ *mcp.CallContext, in RotateSecretInput) (ManagedSecretRecord, error) {
		res, err := c.Core.ExecuteOperation(ctx, "secret.rotate", map[string]any{
			"name":  in.Name,
			"actor": "mcp-sre@rawcloud.local",
		})
		if err != nil {
			return ManagedSecretRecord{}, err
		}
		rec, _ := res.(ManagedSecretRecord)
		return rec, nil
	}); err != nil {
		return err
	}

	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "cloud.advance_rollout",
		Description: "Advances progressive canary traffic split for a service after evaluating zero-trust-canary-gate and live SLOs",
	}, func(ctx context.Context, _ *mcp.CallContext, in AdvanceRolloutInput) (ServiceRolloutRecord, error) {
		res, err := c.Core.ExecuteOperation(ctx, "rollout.advance", map[string]any{
			"service_name": in.ServiceName,
			"actor":        "mcp-sre@rawcloud.local",
		})
		if err != nil {
			return ServiceRolloutRecord{}, err
		}
		rec, _ := res.(ServiceRolloutRecord)
		return rec, nil
	}); err != nil {
		return err
	}

	type mcpRunbookSearchOut struct {
		Hits []HybridRunbookHit `json:"hits"`
	}
	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "cloud.search_runbooks",
		Description: "Searches SRE incident runbooks using hybrid SQLite v0.3.0 FTS5 (BM25 + <mark> snippet) and HNSW vector similarity",
	}, func(ctx context.Context, _ *mcp.CallContext, in SearchRunbookInput) (mcpRunbookSearchOut, error) {
		res, err := c.Core.ExecuteOperation(ctx, "runbook.search", map[string]any{
			"query": in.Query,
			"limit": in.Limit,
		})
		if err != nil {
			return mcpRunbookSearchOut{}, err
		}
		hits, _ := res.([]HybridRunbookHit)
		return mcpRunbookSearchOut{Hits: hits}, nil
	}); err != nil {
		return err
	}

	type emptySnapshotIn struct{}
	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "cloud.snapshot_compliance",
		Description: "Attaches cold_compliance.sqlite via ATTACH DATABASE, archives immutable compliance events, verifies JOIN parity, and detaches",
	}, func(ctx context.Context, _ *mcp.CallContext, _ emptySnapshotIn) (ColdComplianceSnapshotReport, error) {
		res, err := c.Core.ExecuteOperation(ctx, "compliance.snapshot_cold", map[string]any{
			"actor": "mcp-sre@rawcloud.local",
		})
		if err != nil {
			return ColdComplianceSnapshotReport{}, err
		}
		rep, _ := res.(ColdComplianceSnapshotReport)
		return rep, nil
	}); err != nil {
		return err
	}

	if err := srv.RegisterResourceTemplate(mcp.ResourceTemplate{
		URITemplate: "rawcloud://runbooks/{code}",
		Name:        "RawCloud SRE Incident Runbook",
		Description: "Reads a full SRE incident runbook by code (e.g. RB-VAULT-01)",
		MIMEType:    "application/json",
	}, func(ctx context.Context, _ *mcp.CallContext, uri string, params map[string]string) ([]mcp.ResourceContents, error) {
		rb, err := c.getRunbookByCode(ctx, params["code"])
		if err != nil {
			return nil, mcp.ErrResourceNotFound
		}
		raw, _ := json.MarshalIndent(rb, "", "  ")
		return []mcp.ResourceContents{{URI: uri, MIMEType: "application/json", Text: string(raw)}}, nil
	}); err != nil {
		return err
	}

	if err := srv.RegisterResourceTemplate(mcp.ResourceTemplate{
		URITemplate: "rawcloud://rollouts/{service}",
		Name:        "RawCloud Service Rollout Status",
		Description: "Reads live canary/blue-green deployment status for a service",
		MIMEType:    "application/json",
	}, func(ctx context.Context, _ *mcp.CallContext, uri string, params map[string]string) ([]mcp.ResourceContents, error) {
		ro, err := c.getRolloutByService(ctx, params["service"])
		if err != nil {
			return nil, mcp.ErrResourceNotFound
		}
		raw, _ := json.MarshalIndent(ro, "", "  ")
		return []mcp.ResourceContents{{URI: uri, MIMEType: "application/json", Text: string(raw)}}, nil
	}); err != nil {
		return err
	}

	return srv.RegisterPrompt(mcp.Prompt{
		Name:        "sre-incident-response",
		Description: "Builds a grounded Zero-Trust SRE incident response plan from runbook FTS5/HNSW context",
		Arguments: []mcp.PromptArgument{
			{Name: "code", Description: "Runbook code such as RB-VAULT-01", Required: true},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]string) (*mcp.GetPromptResult, error) {
		rb, err := c.getRunbookByCode(ctx, args["code"])
		if err != nil {
			return nil, err
		}
		return &mcp.GetPromptResult{
			Description: "SRE remediation plan for " + rb.Code,
			Messages: []mcp.PromptMessage{{
				Role: "user",
				Content: mcp.TextContent{
					Type: "text",
					Text: fmt.Sprintf("Execute runbook %s (%s — %s): %s", rb.Code, rb.Severity, rb.Title, rb.Remediation),
				},
			}},
		}, nil
	})
}

type rpcStatsRequest struct {
	IncludeCold bool `json:"include_cold,omitempty"`
}

func (c *CloudApp) registerRPCSurface() error {
	return rpc.RegisterServerMethod(c.Protocol.RPCServer, rpc.MethodSpec{
		Service:    "cloud.ControlPlane",
		Method:     "GetStats",
		Version:    "v1",
		Idempotent: true,
	}, func(ctx context.Context, _ rpcStatsRequest) (CloudStats, error) {
		st, err := c.computeStats(ctx)
		if err != nil {
			return CloudStats{}, err
		}
		return *st, nil
	})
}

func (c *CloudApp) computeStats(ctx context.Context) (*CloudStats, error) {
	exts := c.Core.ExtensionNames()
	vStatus := c.Ops.Vault.Status()
	tStats := c.Observability.Tracer.Stats()
	gateEval := c.Commerce.Features.Evaluate(ZeroTrustCanaryFlagKey, feature.EvalContext{SubjectKey: "edge-gateway"})

	sli := 1.0
	burnRate := 0.0
	if sloSt, ok := c.Observability.Monitor.SLOs.Status("http_availability"); ok && sloSt.TotalEvents > 0 {
		sli = sloSt.CurrentSLI
		burnRate = sloSt.BurnRate
	}

	st := &CloudStats{
		AppName:            c.Core.Config.String("APP_NAME", "RawCloud"),
		Kernel:             "github.com/ericsonweah/rawgo/mvc/core",
		ActivePrimitives:   len(c.Core.ActivePrimitives()),
		Extensions:         exts,
		ExtensionCSV:       strings.Join(exts, ","),
		VaultInitialized:   vStatus.Initialized,
		VaultSealed:        vStatus.Sealed,
		ACMEConfigured:     c.Ops.ACME != nil,
		VectorCount:        c.AI.Vectors.Stats().Count,
		CanaryGateEnabled:  gateEval.Enabled,
		StoredSpans:        tStats.StoredSpans,
		WAFBlockedEvents:   len(c.Observability.Shield.RecentAttackEvents()),
		SLOAvailabilitySLI: math.Round(sli*10000) / 10000,
		SLOBurnRate:        math.Round(burnRate*10000) / 10000,
		HTTP3Addr:          c.Protocol.HTTP3Addr(),
	}

	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(key_version), 0) FROM managed_secrets`).Scan(&st.ManagedSecrets, &st.LatestKEKVersion)
	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM service_rollouts WHERE phase = 'CANARY_PROGRESSING'`).Scan(&st.ActiveRollouts)
	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM service_rollouts WHERE phase = 'PROMOTED'`).Scan(&st.PromotedRollouts)
	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM runbooks`).Scan(&st.IncidentRunbooks)
	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM compliance_events`).Scan(&st.ComplianceEvents)

	if c.ColdDBPath != "" && c.ColdDBPath != ":memory:" {
		if _, statErr := os.Stat(c.ColdDBPath); statErr == nil {
			if coldDB, oErr := sql.Open("rawgo-sqlite", c.ColdDBPath); oErr == nil {
				_ = coldDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM immutable_archive`).Scan(&st.ColdArchivedEvents)
				_ = coldDB.Close()
			}
		}
	}
	return st, nil
}

// renderComplianceAttestationPDF generates a verifiable ISO 32000-1 %PDF-1.7 SOC2 & Zero-Trust Compliance Attestation
// combining live SQLite compliance ledger rows, Vault KMS key epochs, Canary rollouts, WAF/SLO telemetry, and Commerce billing metadata.
func (c *CloudApp) renderComplianceAttestationPDF(ctx context.Context, requestedBy string) (pdf.Result, error) {
	st, err := c.computeStats(ctx)
	if err != nil {
		return pdf.Result{}, err
	}
	secrets, _ := c.listSecrets(ctx)
	rollouts, _ := c.listRollouts(ctx)
	events, _ := c.listComplianceEvents(ctx, 15)

	// Record deterministic FinTech compliance attestation fee on Commerce.Paymentssandbox ledger if not yet recorded
	_, _ = c.Commerce.Payments.CreatePayment(ctx, payment.CreatePaymentInput{
		MerchantID:         commercepack.DefaultMerchantID,
		TenantID:           "default",
		IdempotencyKey:     "soc2-attestation-anchor-2026",
		Amount:             payment.Money{Amount: 0, Currency: payment.Currency("USD")},
		PaymentMethodRef:   "pm_tok_visa_ok",
		PaymentMethodType:  payment.MethodCard,
		ConfirmImmediately: true,
		Description:        "SOC2 Zero-Trust Compliance Attestation Anchor",
	})

	opts := c.Commerce.PDFOptions
	opts.Title = "RawCloud SOC2 & Zero-Trust Compliance Attestation"
	doc := pdf.NewDocument(opts)

	headerTitle, _ := c.Commerce.I18n.Format("en-US", "attestation.header", map[string]any{"org": st.AppName})
	if headerTitle == "" {
		headerTitle = st.AppName + " — SOC2 Type II & Zero-Trust Attestation"
	}
	doc.AddHeading(headerTitle, 1)
	doc.AddParagraph(fmt.Sprintf(
		"Generated At: %s | Requested By: %s | Kernel: %s (%d Active Primitives: %s)",
		time.Now().UTC().Format(time.RFC3339),
		requestedBy,
		st.Kernel,
		st.ActivePrimitives,
		st.ExtensionCSV,
	))
	doc.AddHorizontalRule()

	doc.AddHeading("1. Sovereign Cryptographic & Edge Security Posture", 2)
	doc.AddParagraph(fmt.Sprintf(
		"Vault KMS Initialized: %v | Sealed: %v | Active KEK Ring: %s (v%d) | Managed Envelopes: %d | Edge WAF Blocked Probes: %d | HTTP Availability SLI: %.2f%% | Cold Archive Events: %d | Enterprise Licensing Tier: %s",
		st.VaultInitialized,
		st.VaultSealed,
		DefaultKEKName,
		st.LatestKEKVersion,
		st.ManagedSecrets,
		st.WAFBlockedEvents,
		st.SLOAvailabilitySLI*100.0,
		st.ColdArchivedEvents,
		i18n.FormatCurrency("en-US", 0.00, "USD"),
	))

	doc.AddHeading("2. Vault KMS Envelope-Encrypted Secrets Inventory", 2)
	secRows := make([][]string, 0, len(secrets))
	for _, s := range secrets {
		secRows = append(secRows, []string{
			s.Name,
			fmt.Sprintf("%s@v%d", s.KEKName, s.KeyVersion),
			s.RotatedBy,
			s.UpdatedAt,
		})
	}
	doc.AddTable([]string{"Secret Name", "KEK Epoch", "Last Rotated By", "Updated UTC"}, secRows)

	doc.AddHeading("3. Progressive Blue-Green & Canary Rollout Topology", 2)
	roRows := make([][]string, 0, len(rollouts))
	for _, r := range rollouts {
		roRows = append(roRows, []string{
			r.ServiceName,
			r.VersionTag,
			r.Phase,
			fmt.Sprintf("%d%%", r.CanaryWeight),
		})
	}
	doc.AddTable([]string{"Service", "Version", "Phase", "Canary Weight"}, roRows)

	doc.AddHeading("4. Append-Only Immutable Compliance Ledger (Trigger-Protected)", 2)
	evRows := make([][]string, 0, len(events))
	for _, ev := range events {
		evRows = append(evRows, []string{
			fmt.Sprintf("#%d", ev.ID),
			ev.EventKind,
			ev.Target,
			ev.Actor,
			ev.CreatedAt,
		})
	}
	doc.AddTable([]string{"ID", "Event Kind", "Target", "Actor", "Timestamp"}, evRows)

	return doc.Render()
}

func (c *CloudApp) getSecretByName(ctx context.Context, name string) (ManagedSecretRecord, error) {
	var r ManagedSecretRecord
	err := c.Data.SQLiteDB.QueryRowContext(ctx,
		`SELECT id, name, kek_name, key_version, ciphertext_b64, rotated_by, updated_at FROM managed_secrets WHERE name = ?`,
		strings.TrimSpace(name),
	).Scan(&r.ID, &r.Name, &r.KEKName, &r.KeyVersion, &r.CiphertextB64, &r.RotatedBy, &r.UpdatedAt)
	return r, err
}

func (c *CloudApp) listSecrets(ctx context.Context) ([]ManagedSecretRecord, error) {
	rows, err := c.Data.SQLiteDB.QueryContext(ctx,
		`SELECT id, name, kek_name, key_version, ciphertext_b64, rotated_by, updated_at FROM managed_secrets ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ManagedSecretRecord
	for rows.Next() {
		var r ManagedSecretRecord
		if err := rows.Scan(&r.ID, &r.Name, &r.KEKName, &r.KeyVersion, &r.CiphertextB64, &r.RotatedBy, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (c *CloudApp) getRolloutByService(ctx context.Context, serviceName string) (ServiceRolloutRecord, error) {
	var r ServiceRolloutRecord
	err := c.Data.SQLiteDB.QueryRowContext(ctx,
		`SELECT id, service_name, version_tag, phase, canary_weight, updated_at FROM service_rollouts WHERE service_name = ?`,
		strings.TrimSpace(serviceName),
	).Scan(&r.ID, &r.ServiceName, &r.VersionTag, &r.Phase, &r.CanaryWeight, &r.UpdatedAt)
	if err != nil {
		return r, err
	}
	r.StableWeight = 100 - r.CanaryWeight
	if slot, ok := c.Ops.SlotTracker.GetSlotStatus(r.ServiceName); ok {
		r.ActiveSlot = slot.ActiveStableSlot
	} else {
		r.ActiveSlot = "blue"
	}
	return r, nil
}

func (c *CloudApp) listRollouts(ctx context.Context) ([]ServiceRolloutRecord, error) {
	rows, err := c.Data.SQLiteDB.QueryContext(ctx,
		`SELECT id, service_name, version_tag, phase, canary_weight, updated_at FROM service_rollouts ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ServiceRolloutRecord
	for rows.Next() {
		var r ServiceRolloutRecord
		if err := rows.Scan(&r.ID, &r.ServiceName, &r.VersionTag, &r.Phase, &r.CanaryWeight, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.StableWeight = 100 - r.CanaryWeight
		if slot, ok := c.Ops.SlotTracker.GetSlotStatus(r.ServiceName); ok {
			r.ActiveSlot = slot.ActiveStableSlot
		} else {
			r.ActiveSlot = "blue"
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (c *CloudApp) getRunbookByCode(ctx context.Context, code string) (RunbookRecord, error) {
	var r RunbookRecord
	err := c.Data.SQLiteDB.QueryRowContext(ctx,
		`SELECT id, code, title, severity, summary, remediation FROM runbooks WHERE code = ?`,
		strings.ToUpper(strings.TrimSpace(code)),
	).Scan(&r.ID, &r.Code, &r.Title, &r.Severity, &r.Summary, &r.Remediation)
	return r, err
}

func (c *CloudApp) listRunbooks(ctx context.Context) ([]RunbookRecord, error) {
	rows, err := c.Data.SQLiteDB.QueryContext(ctx,
		`SELECT id, code, title, severity, summary, remediation FROM runbooks ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunbookRecord
	for rows.Next() {
		var r RunbookRecord
		if err := rows.Scan(&r.ID, &r.Code, &r.Title, &r.Severity, &r.Summary, &r.Remediation); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (c *CloudApp) listComplianceEvents(ctx context.Context, limit int) ([]ComplianceEventRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := c.Data.SQLiteDB.QueryContext(ctx,
		`SELECT id, actor, event_kind, target, detail, created_at FROM compliance_events ORDER BY id DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ComplianceEventRecord
	for rows.Next() {
		var r ComplianceEventRecord
		if err := rows.Scan(&r.ID, &r.Actor, &r.EventKind, &r.Target, &r.Detail, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func cloudStrVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
