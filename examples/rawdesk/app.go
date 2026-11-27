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
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"math/big"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	rawai "github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/security"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

const (
	DemoAdminEmail     = "ada@rawdesk.local"
	DemoAdminPass      = "ada-admin-2026"
	DemoRequesterEmail = "linus@rawdesk.local"
	DemoRequesterPass  = "linus-req-2026"
	embeddingDim       = 16
)

// DeskOptions configures a self-contained RawDesk application instance on mvc/core.
type DeskOptions struct {
	Config      *config.Config
	DotEnvDir   string
	DataDir     string
	DatabaseDSN string
	EnableHTTP3 bool
	HTTP3Addr   string
	ServerTLS   *tls.Config
}

// sqliteBuilderDialect implements rawsql.Dialect for ?-placeholder SQLite statements
// without importing root github.com/ericsonweah/rawgo/mvc (preserving mvc/core's lean dependency graph).
type sqliteBuilderDialect struct{}

func (sqliteBuilderDialect) Name() string { return "sqlite" }
func (sqliteBuilderDialect) PlaceholderStyle() rawsql.PlaceholderStyle {
	return rawsql.PlaceholderQuestion
}
func (sqliteBuilderDialect) Placeholder(_ int) string { return "?" }
func (sqliteBuilderDialect) QuoteIdent(ident string) (string, error) {
	trimmed := strings.TrimSpace(ident)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", errors.New("rawdesk: invalid SQL identifier")
	}
	parts := strings.Split(trimmed, ".")
	quoted := make([]string, len(parts))
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return "", errors.New("rawdesk: empty SQL identifier segment")
		}
		if p == "*" {
			quoted[i] = "*"
			continue
		}
		quoted[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
	}
	return strings.Join(quoted, "."), nil
}
func (sqliteBuilderDialect) Capabilities() rawsql.DialectCapabilities {
	return rawsql.DialectCapabilities{
		SupportsReturning:        true,
		SupportsSavepoints:       true,
		SupportsTransactionalDDL: true,
		SupportsOnConflictTarget: true,
		LiveServerVerified:       true,
	}
}
func (sqliteBuilderDialect) SupportsIsolation(level sql.IsolationLevel, _ bool) error {
	switch level {
	case sql.LevelDefault, sql.LevelSerializable, sql.LevelReadCommitted:
		return nil
	default:
		return fmt.Errorf("rawdesk: unsupported isolation level %v", level)
	}
}

var deskSQLiteDialect rawsql.Dialect = sqliteBuilderDialect{}

// liveHub fans out real-time workspace notifications to SSE and HTTP/3 WebTransport clients.
type liveHub struct {
	mu      sync.RWMutex
	nextID  uint64
	clients map[uint64]chan LiveDeskEvent
}

func newLiveHub() *liveHub {
	return &liveHub{
		clients: make(map[uint64]chan LiveDeskEvent),
	}
}

func (h *liveHub) subscribe() (<-chan LiveDeskEvent, func()) {
	ch := make(chan LiveDeskEvent, 16)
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

func (h *liveHub) publish(ev LiveDeskEvent) {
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

// DeskApp composes mvc/core with mvc/packs/{data,ai,protocol} into an AI-native workspace.
type DeskApp struct {
	Core      *core.App
	Data      *datapack.Pack
	AI        *aipack.Pack
	Protocol  *protocolpack.Pack
	ClientTLS *tls.Config

	hub       *liveHub
	ticketSeq atomic.Int64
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
		DNSNames:     []string{"localhost"},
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

// NewDeskApp wires mvc/core + data/ai/protocol packs, registers templates, operations, MCP tools, and HTTP routes.
func NewDeskApp(opts DeskOptions) (*DeskApp, error) {
	cfg := opts.Config
	if cfg == nil {
		cfg = config.New()
	}
	if opts.DotEnvDir == "" {
		if _, ok := cfg.Get("APP_NAME"); !ok {
			cfg.Set("APP_NAME", "RawDesk AI Issue & Knowledge Workspace")
		}
		if _, ok := cfg.Get("APP_SECRET"); !ok {
			cfg.Set("APP_SECRET", "rawdesk-default-dev-secret-2026")
		}
	}

	desk := &DeskApp{
		hub: newLiveHub(),
	}

	var dbPath string
	if opts.DatabaseDSN != "" {
		dbPath = opts.DatabaseDSN
	} else if opts.DataDir != "" {
		dbPath = filepath.Join(opts.DataDir, "sqlite", "rawdesk.sqlite")
	}

	dp := datapack.New(datapack.Options{
		DatabaseFile: dbPath,
		SearchOpts: &search.Options{
			FieldBoosts: map[string]float64{
				"title":    3.5,
				"tags":     2.5,
				"summary":  2.0,
				"category": 1.5,
				"body":     1.0,
			},
			DefaultHighlightFields: []string{"summary", "body"},
		},
	})

	ap := aipack.New(aipack.Options{
		VectorOptions: &vector.Options{
			Dimension:      embeddingDim,
			Metric:         vector.MetricCosine,
			M:              16,
			EfConstruction: 64,
			EfSearch:       32,
		},
	})

	srvTLS := opts.ServerTLS
	if opts.EnableHTTP3 && srvTLS == nil {
		var err error
		srvTLS, desk.ClientTLS, err = GenerateSelfSignedHTTP3TLS()
		if err != nil {
			return nil, fmt.Errorf("rawdesk: generate HTTP/3 TLS: %w", err)
		}
	}
	h3Addr := opts.HTTP3Addr
	if h3Addr == "" && srvTLS != nil {
		h3Addr = "127.0.0.1:0"
	}
	pp := protocolpack.New(protocolpack.Options{
		HTTP3Addr:       h3Addr,
		TLSConfig:       srvTLS,
		EnableDatagrams: true,
	})

	desk.Data = dp
	desk.AI = ap
	desk.Protocol = pp

	app, err := core.New(core.Options{
		Config:            cfg,
		DotEnvDir:         opts.DotEnvDir,
		DataDir:           opts.DataDir,
		PrincipalResolver: desk.resolvePrincipal,
		Extensions:        []core.Extension{dp, ap, pp},
	})
	if err != nil {
		return nil, err
	}
	desk.Core = app

	// Configure RBAC permissions on app.Gate ("admin" is already superAdminRole).
	app.Gate.GrantRolePermissions("requester", "ticket.create", "kb.search")
	app.Gate.GrantRolePermissions("agent", "ticket.create", "ticket.triage", "ticket.resolve", "kb.create", "kb.search")

	if err := desk.registerEmbeddedViews(); err != nil {
		_ = app.Shutdown(context.Background())
		return nil, err
	}

	desk.registerOperations()
	if err := desk.registerMCPSurface(); err != nil {
		_ = app.Shutdown(context.Background())
		return nil, err
	}
	if err := desk.registerHTTPRoutes(); err != nil {
		_ = app.Shutdown(context.Background())
		return nil, err
	}

	return desk, nil
}

// Start initializes the pure-Go SQLite schema & seed data, rebuilds BM25F + HNSW indexes, and starts core.App.
func (d *DeskApp) Start(ctx context.Context) error {
	if err := d.initSchemaAndSeed(ctx); err != nil {
		return err
	}
	if err := d.rebuildKnowledgeIndexes(ctx); err != nil {
		return err
	}
	return d.Core.Start(ctx)
}

// Shutdown cleanly drains HTTP/3, MCP sessions, background queue workers, scheduler, and SQLite.
func (d *DeskApp) Shutdown(ctx context.Context) error {
	return d.Core.Shutdown(ctx)
}

func (d *DeskApp) registerEmbeddedViews() error {
	// Disable relative disk lookup so view.Engine renders deterministic embedded templates
	// from any working directory while keeping resources/views/*.rawgo.html on disk for LSP & typegen.
	d.Core.Views.SetRoot("")
	for _, name := range []string{"login", "workspace"} {
		raw, err := fs.ReadFile(EmbeddedAssets, "resources/views/"+name+".rawgo.html")
		if err != nil {
			return fmt.Errorf("rawdesk: read embedded view %s: %w", name, err)
		}
		if err := d.Core.Views.RegisterPage(name, string(raw)); err != nil {
			return fmt.Errorf("rawdesk: compile view %s: %w", name, err)
		}
	}
	return nil
}

func (d *DeskApp) resolvePrincipal(ctx context.Context, userID string) (*security.Principal, error) {
	if d.Data == nil || d.Data.SQLiteDB == nil {
		return nil, nil
	}
	q, args, err := rawsql.Select("id", "email", "display_name", "roles").
		From("users").
		WhereEq("email", strings.ToLower(strings.TrimSpace(userID))).
		Limit(1).
		Build(deskSQLiteDialect)
	if err != nil {
		return nil, err
	}
	var id int64
	var email, displayName, rolesCSV string
	err = d.Data.SQLiteDB.QueryRowContext(ctx, q, args...).Scan(&id, &email, &displayName, &rolesCSV)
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

func (d *DeskApp) authenticateCredentials(ctx context.Context, email, password string) (*security.Principal, error) {
	cleanEmail := strings.ToLower(strings.TrimSpace(email))
	if cleanEmail == "" || password == "" {
		return nil, security.ErrUnauthenticated
	}
	var pwHash string
	err := d.Data.SQLiteDB.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE email = ?`, cleanEmail).Scan(&pwHash)
	if err != nil {
		return nil, security.ErrUnauthenticated
	}
	ok, err := d.Core.Passwords.Verify(pwHash, password)
	if err != nil || !ok {
		return nil, security.ErrUnauthenticated
	}
	p, err := d.resolvePrincipal(ctx, cleanEmail)
	if err != nil || p == nil {
		return nil, security.ErrUnauthenticated
	}
	return p, nil
}

func (d *DeskApp) initSchemaAndSeed(ctx context.Context) error {
	ddl := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			email TEXT NOT NULL UNIQUE,
			display_name TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			roles TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS kb_articles (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			category TEXT NOT NULL,
			tags TEXT NOT NULL,
			summary TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS tickets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			severity TEXT NOT NULL,
			status TEXT NOT NULL,
			component TEXT NOT NULL,
			description TEXT NOT NULL,
			reporter_email TEXT NOT NULL,
			suggested_kb_code TEXT NOT NULL,
			recommended_prio TEXT NOT NULL,
			ai_summary TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_tickets_status ON tickets (status)`,
		`CREATE TABLE IF NOT EXISTS audit_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			actor TEXT NOT NULL,
			action TEXT NOT NULL,
			target TEXT NOT NULL,
			detail TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
	}
	for _, stmt := range ddl {
		if _, err := d.Data.SQLiteDB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("rawdesk: migrate SQLite schema: %w", err)
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)

	// Seed demo users idempotently.
	var userCount int
	if err := d.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&userCount); err != nil {
		return err
	}
	if userCount == 0 {
		adaHash, err := d.Core.Passwords.Hash(DemoAdminPass)
		if err != nil {
			return err
		}
		linusHash, err := d.Core.Passwords.Hash(DemoRequesterPass)
		if err != nil {
			return err
		}
		seedUsers := []struct {
			email, name, hash, roles string
		}{
			{DemoAdminEmail, "Ada Lovelace (Admin & Lead SRE)", adaHash, "admin,agent"},
			{DemoRequesterEmail, "Linus Torvalds (Requester)", linusHash, "requester"},
		}
		for _, u := range seedUsers {
			if _, err := d.Data.SQLiteDB.ExecContext(ctx,
				`INSERT INTO users (email, display_name, password_hash, roles, created_at) VALUES (?, ?, ?, ?, ?)`,
				u.email, u.name, u.hash, u.roles, now,
			); err != nil {
				return err
			}
		}
	}

	// Seed Knowledge Base runbooks idempotently.
	var kbCount int
	if err := d.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM kb_articles`).Scan(&kbCount); err != nil {
		return err
	}
	if kbCount == 0 {
		articles := []ArticleRecord{
			{
				Code:     "KB-QUIC-01",
				Title:    "TLS 1.3 HTTP/3 & WebTransport UDP Handshake Runbook",
				Category: "protocol",
				Tags:     "quic http3 webtransport udp datagram tls13 alpn port-8443",
				Summary:  "Diagnose UDP packet drops, ALPN h3 negotiation mismatches, and Extended CONNECT WebTransport datagram stalls.",
				Body:     "Verify UDP ingress on port 8443, confirm TLS 1.3 certificate SANs include localhost/127.0.0.1 with NextProtos=['h3'], and ensure Extended CONNECT (SETTINGS_ENABLE_CONNECT_PROTOCOL=1) and H3_DATAGRAM_00 are enabled on protocolpack.Options.",
			},
			{
				Code:     "KB-SQLITE-02",
				Title:    "Pure-Go SQLite3 B-Tree Page Cache & Rollback Journal Recovery",
				Category: "persistence",
				Tags:     "sqlite btree pager journal overflow lock integrity-check database",
				Summary:  "Inspect 100-byte file headers, verify PRAGMA integrity_check, and troubleshoot single-writer lock contention or hot rollback journals.",
				Body:     "Run `rawgo sqlite-inspect -file <db>` or `PRAGMA integrity_check` to validate table/index interior and leaf B-Tree pages plus overflow chains. Ensure single-process exclusive file locks are released via App.Shutdown(ctx).",
			},
			{
				Code:     "KB-SEC-03",
				Title:    "Zero-Trust CSRF BREACH Masking, Session Rotation & CSP Hardening",
				Category: "security",
				Tags:     "csrf session cookie csp script-src forbidden 403 origin auth",
				Summary:  "Resolve 403 CSRF rejections, strict script-src 'self' CSP violations, and session fixation rotation rules.",
				Body:     "HTML forms must include the masked `_csrf` hidden field (`csrfField .CSRFToken`). Browser fetch calls to `/api/*` must submit the page token in `X-CSRF-Token` (or `_csrf` form data). Inline `<script>` tags are blocked by `script-src 'self'`; keep scripts in `/static/*.js`.",
			},
		}
		for _, a := range articles {
			if _, err := d.Data.SQLiteDB.ExecContext(ctx,
				`INSERT INTO kb_articles (code, title, category, tags, summary, body, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				a.Code, a.Title, a.Category, a.Tags, a.Summary, a.Body, now,
			); err != nil {
				return err
			}
		}
	}

	// Seed baseline tickets idempotently.
	var tCount int
	if err := d.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets`).Scan(&tCount); err != nil {
		return err
	}
	if tCount == 0 {
		seedTickets := []TicketRecord{
			{
				Code:            "DESK-101",
				Title:           "WebTransport UDP datagrams timing out on staging edge",
				Severity:        "high",
				Status:          "triaged",
				Component:       "protocol",
				Description:     "Staging browsers negotiate HTTPS over TCP fine, but HTTP/3 Extended CONNECT and WebTransport UDP datagrams on port 8443 stall during handshake.",
				ReporterEmail:   DemoRequesterEmail,
				SuggestedKBCode: "KB-QUIC-01",
				RecommendedPrio: "P1",
				AISummary:       "Matched KB-QUIC-01 via hybrid BM25F+HNSW: verify UDP 8443 firewall rules, ALPN h3, and EnableDatagrams=true.",
			},
			{
				Code:            "DESK-102",
				Title:           "Custom inline script blocked by Content-Security-Policy header",
				Severity:        "medium",
				Status:          "triaged",
				Component:       "security",
				Description:     "Adding an inline theme snippet threw a CSP script-src 'self' violation and form POSTs without _csrf returned HTTP 403.",
				ReporterEmail:   DemoRequesterEmail,
				SuggestedKBCode: "KB-SEC-03",
				RecommendedPrio: "P2",
				AISummary:       "Matched KB-SEC-03: serve scripts from /static/*.js under script-src 'self' and include masked _csrf token.",
			},
			{
				Code:            "DESK-103",
				Title:           "Verify SQLite B-Tree overflow chain after 16KB runbook import",
				Severity:        "low",
				Status:          "resolved",
				Component:       "persistence",
				Description:     "Imported large markdown runbooks exceeding the 4096-byte page size and confirmed PRAGMA integrity_check passes.",
				ReporterEmail:   DemoAdminEmail,
				SuggestedKBCode: "KB-SQLITE-02",
				RecommendedPrio: "P3",
				AISummary:       "Matched KB-SQLITE-02: overflow page linked list verified clean via rawgo sqlite-inspect.",
			},
		}
		for _, t := range seedTickets {
			if _, err := d.Data.SQLiteDB.ExecContext(ctx,
				`INSERT INTO tickets (code, title, severity, status, component, description, reporter_email, suggested_kb_code, recommended_prio, ai_summary, created_at, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				t.Code, t.Title, t.Severity, t.Status, t.Component, t.Description, t.ReporterEmail,
				t.SuggestedKBCode, t.RecommendedPrio, t.AISummary, now, now,
			); err != nil {
				return err
			}
		}
		_, _ = d.Data.SQLiteDB.ExecContext(ctx,
			`INSERT INTO audit_events (actor, action, target, detail, created_at) VALUES (?, ?, ?, ?, ?)`,
			"system", "workspace.seeded", "rawdesk.sqlite", "Initialized users, 3 KB runbooks, and 3 baseline tickets", now,
		)
	}

	var maxID int64
	_ = d.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM tickets`).Scan(&maxID)
	d.ticketSeq.Store(100 + maxID)
	return nil
}

func (d *DeskApp) rebuildKnowledgeIndexes(ctx context.Context) error {
	articles, err := d.listArticles(ctx)
	if err != nil {
		return err
	}
	for _, a := range articles {
		if err := d.indexArticleInMemory(ctx, a); err != nil {
			return err
		}
	}
	return nil
}

func (d *DeskApp) indexArticleInMemory(ctx context.Context, a ArticleRecord) error {
	doc := search.Document{
		ID: a.Code,
		Fields: map[string]string{
			"title":    a.Title,
			"category": a.Category,
			"tags":     a.Tags,
			"summary":  a.Summary,
			"body":     a.Body,
		},
		Facets: map[string][]string{
			"category": {strings.ToLower(strings.TrimSpace(a.Category))},
		},
		Stored: map[string]any{
			"code":     a.Code,
			"title":    a.Title,
			"category": a.Category,
			"tags":     a.Tags,
			"summary":  a.Summary,
		},
	}
	if err := d.Data.Search.Index(ctx, doc); err != nil {
		return err
	}
	embText := a.Title + " " + a.Category + " " + a.Tags + " " + a.Summary + " " + a.Body
	return d.AI.Vectors.Upsert(vector.Record{
		ID:     a.Code,
		Vector: computeSemanticEmbedding(embText),
		Metadata: map[string]string{
			"code":     a.Code,
			"title":    a.Title,
			"category": strings.ToLower(strings.TrimSpace(a.Category)),
			"summary":  a.Summary,
		},
	})
}

// computeSemanticEmbedding projects technical incident & runbook text into a unit-norm 16-dimensional
// vector combining domain concept dimensions (0..5) and hashed character/token features (6..15).
func computeSemanticEmbedding(text string) []float32 {
	vec := make([]float32, embeddingDim)
	lower := strings.ToLower(text)

	conceptBuckets := [][]string{
		{"quic", "http3", "http/3", "webtransport", "udp", "datagram", "alpn", "8443", "tls", "handshake", "connect"},
		{"sqlite", "btree", "b-tree", "pager", "journal", "overflow", "pragma", "integrity", "lock", "database", "sql"},
		{"csrf", "csp", "script-src", "cookie", "session", "403", "forbidden", "origin", "breach", "token", "security"},
		{"mcp", "jsonrpc", "tool", "prompt", "resource", "agent", "triage", "ai", "model"},
		{"lsp", "template", "typegen", "route", "diagnostic", "dotenv", "schema"},
		{"search", "bm25", "vector", "hnsw", "hybrid", "rrf", "embedding", "cosine"},
	}
	for dim, terms := range conceptBuckets {
		for _, term := range terms {
			if strings.Contains(lower, term) {
				vec[dim] += 1.5
			}
		}
	}

	words := strings.FieldsFunc(lower, func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
	})
	for _, w := range words {
		if len(w) < 2 {
			continue
		}
		sum := sha256.Sum256([]byte("rawdesk-emb:" + w))
		slot := 6 + int(binary.BigEndian.Uint16(sum[:2])%10)
		sign := float32(1.0)
		if sum[2]&1 == 1 {
			sign = -0.5
		}
		vec[slot] += sign
	}

	var norm float64
	for _, v := range vec {
		norm += float64(v * v)
	}
	if norm == 0 {
		vec[0] = 1.0
		return vec
	}
	inv := float32(1.0 / math.Sqrt(norm))
	for i := range vec {
		vec[i] *= inv
	}
	return vec
}

func (d *DeskApp) recordAudit(ctx context.Context, actor, action, target, detail string) {
	if actor == "" {
		actor = "system"
	}
	_, _ = d.Data.SQLiteDB.ExecContext(ctx,
		`INSERT INTO audit_events (actor, action, target, detail, created_at) VALUES (?, ?, ?, ?, ?)`,
		actor, action, target, detail, time.Now().UTC().Format(time.RFC3339),
	)
}

func (d *DeskApp) listTickets(ctx context.Context, statusFilter string) ([]TicketRecord, error) {
	qb := rawsql.Select(
		"id", "code", "title", "severity", "status", "component", "description",
		"reporter_email", "suggested_kb_code", "recommended_prio", "ai_summary", "created_at", "updated_at",
	).From("tickets").OrderBy("id", true)
	if clean := strings.TrimSpace(statusFilter); clean != "" && clean != "all" {
		qb = qb.WhereEq("status", clean)
	}
	sqlStr, args, err := qb.Build(deskSQLiteDialect)
	if err != nil {
		return nil, err
	}
	rows, err := d.Data.SQLiteDB.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TicketRecord
	for rows.Next() {
		var r TicketRecord
		if err := rows.Scan(
			&r.ID, &r.Code, &r.Title, &r.Severity, &r.Status, &r.Component, &r.Description,
			&r.ReporterEmail, &r.SuggestedKBCode, &r.RecommendedPrio, &r.AISummary, &r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DeskApp) getTicketByCode(ctx context.Context, code string) (*TicketRecord, error) {
	sqlStr, args, err := rawsql.Select(
		"id", "code", "title", "severity", "status", "component", "description",
		"reporter_email", "suggested_kb_code", "recommended_prio", "ai_summary", "created_at", "updated_at",
	).From("tickets").WhereEq("code", strings.ToUpper(strings.TrimSpace(code))).Limit(1).Build(deskSQLiteDialect)
	if err != nil {
		return nil, err
	}
	var r TicketRecord
	err = d.Data.SQLiteDB.QueryRowContext(ctx, sqlStr, args...).Scan(
		&r.ID, &r.Code, &r.Title, &r.Severity, &r.Status, &r.Component, &r.Description,
		&r.ReporterEmail, &r.SuggestedKBCode, &r.RecommendedPrio, &r.AISummary, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (d *DeskApp) listArticles(ctx context.Context) ([]ArticleRecord, error) {
	sqlStr, args, err := rawsql.Select("id", "code", "title", "category", "tags", "summary", "body", "created_at").
		From("kb_articles").
		OrderBy("id", false).
		Build(deskSQLiteDialect)
	if err != nil {
		return nil, err
	}
	rows, err := d.Data.SQLiteDB.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ArticleRecord
	for rows.Next() {
		var a ArticleRecord
		if err := rows.Scan(&a.ID, &a.Code, &a.Title, &a.Category, &a.Tags, &a.Summary, &a.Body, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (d *DeskApp) getArticleByCode(ctx context.Context, code string) (*ArticleRecord, error) {
	sqlStr, args, err := rawsql.Select("id", "code", "title", "category", "tags", "summary", "body", "created_at").
		From("kb_articles").
		WhereEq("code", strings.ToUpper(strings.TrimSpace(code))).
		Limit(1).
		Build(deskSQLiteDialect)
	if err != nil {
		return nil, err
	}
	var a ArticleRecord
	if err := d.Data.SQLiteDB.QueryRowContext(ctx, sqlStr, args...).Scan(
		&a.ID, &a.Code, &a.Title, &a.Category, &a.Tags, &a.Summary, &a.Body, &a.CreatedAt,
	); err != nil {
		return nil, err
	}
	return &a, nil
}

func (d *DeskApp) listRecentAuditEvents(ctx context.Context, limit int) ([]AuditEventRecord, error) {
	if limit <= 0 {
		limit = 12
	}
	sqlStr, args, err := rawsql.Select("id", "actor", "action", "target", "detail", "created_at").
		From("audit_events").
		OrderBy("id", true).
		Limit(limit).
		Build(deskSQLiteDialect)
	if err != nil {
		return nil, err
	}
	rows, err := d.Data.SQLiteDB.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AuditEventRecord
	for rows.Next() {
		var ev AuditEventRecord
		if err := rows.Scan(&ev.ID, &ev.Actor, &ev.Action, &ev.Target, &ev.Detail, &ev.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (d *DeskApp) registerOperations() {
	app := d.Core

	// 1. Hybrid BM25F + HNSW Cosine + Reciprocal Rank Fusion Knowledge Base search
	app.RegisterOperation("kb.hybrid_search", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		query, _ := input["query"].(string)
		category, _ := input["category"].(string)
		limit := 5
		switch v := input["limit"].(type) {
		case int:
			if v > 0 {
				limit = v
			}
		case float64:
			if int(v) > 0 {
				limit = int(v)
			}
		}

		reqModel := SearchKBInput{Query: strings.TrimSpace(query), Category: strings.TrimSpace(category), Limit: limit}
		if res, verr := app.Validator.ValidateContext(ctx, reqModel); verr != nil || !res.Valid() {
			if verr != nil {
				return nil, verr
			}
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}

		var filter map[string]string
		var termFilters []search.TermFilter
		if reqModel.Category != "" {
			cat := strings.ToLower(reqModel.Category)
			filter = map[string]string{"category": cat}
			termFilters = []search.TermFilter{{Field: "category", Values: []string{cat}}}
		}

		vecHits, err := d.AI.Vectors.Search(vector.SearchRequest{
			Vector: computeSemanticEmbedding(reqModel.Query),
			TopK:   limit * 2,
			Filter: filter,
		})
		if err != nil {
			return nil, err
		}
		candidates := make([]search.VectorCandidate, 0, len(vecHits))
		for _, vh := range vecHits {
			if vh.Score > 0 {
				candidates = append(candidates, search.VectorCandidate{
					ID:       vh.ID,
					Score:    float64(vh.Score),
					Metadata: vh.Metadata,
				})
			}
		}

		hybridRes, err := d.Data.Search.SearchHybrid(ctx, search.HybridSearchRequest{
			Query:           reqModel.Query,
			PhraseSlop:      2,
			VectorHits:      candidates,
			RRFK:            60,
			LexicalWeight:   1.0,
			VectorWeight:    1.0,
			TermFilters:     termFilters,
			HighlightFields: []string{"summary", "body"},
			Limit:           limit,
		})
		if err != nil {
			return nil, err
		}

		hits := make([]HybridKBHit, 0, len(hybridRes.Hits))
		for _, h := range hybridRes.Hits {
			art, aerr := d.getArticleByCode(ctx, h.ID)
			if aerr != nil {
				continue
			}
			hl := h.Highlights["summary"]
			if hl == "" {
				hl = h.Highlights["body"]
			}
			hits = append(hits, HybridKBHit{
				Code:         art.Code,
				Title:        art.Title,
				Category:     art.Category,
				Tags:         art.Tags,
				Summary:      art.Summary,
				Highlight:    hl,
				RRFScore:     h.RRFScore,
				LexicalScore: h.LexicalScore,
				VectorScore:  h.VectorScore,
				LexicalRank:  h.LexicalRank,
				VectorRank:   h.VectorRank,
			})
		}
		return hits, nil
	})

	// 2. Create Knowledge Base Article (persisted in SQLite + indexed in BM25F + HNSW)
	app.RegisterOperation("kb.create", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		in := CreateArticleInput{
			Code:     strings.ToUpper(strings.TrimSpace(strVal(input["code"]))),
			Title:    strings.TrimSpace(strVal(input["title"])),
			Category: strings.ToLower(strings.TrimSpace(strVal(input["category"]))),
			Tags:     strings.TrimSpace(strVal(input["tags"])),
			Summary:  strings.TrimSpace(strVal(input["summary"])),
			Body:     strings.TrimSpace(strVal(input["body"])),
		}
		if res, verr := app.Validator.ValidateContext(ctx, in); verr != nil || !res.Valid() {
			if verr != nil {
				return nil, verr
			}
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}
		now := time.Now().UTC().Format(time.RFC3339)
		sqlRes, err := d.Data.SQLiteDB.ExecContext(ctx,
			`INSERT INTO kb_articles (code, title, category, tags, summary, body, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			in.Code, in.Title, in.Category, in.Tags, in.Summary, in.Body, now,
		)
		if err != nil {
			return nil, err
		}
		id, _ := sqlRes.LastInsertId()
		rec := ArticleRecord{
			ID:        id,
			Code:      in.Code,
			Title:     in.Title,
			Category:  in.Category,
			Tags:      in.Tags,
			Summary:   in.Summary,
			Body:      in.Body,
			CreatedAt: now,
		}
		if err := d.indexArticleInMemory(ctx, rec); err != nil {
			return nil, err
		}
		actor := strVal(input["actor"])
		d.recordAudit(ctx, actor, "kb.created", rec.Code, rec.Title)
		d.AI.MCPServer.NotifyResourcesChanged()
		d.hub.publish(LiveDeskEvent{
			Kind:    "kb.created",
			Code:    rec.Code,
			Summary: rec.Title,
			KBCode:  rec.Code,
		})
		return rec, nil
	})

	// 3. Create Issue Ticket & enqueue async AI RAG triage on core.Queue
	app.RegisterOperation("ticket.create", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		in := CreateTicketInput{
			Title:       strings.TrimSpace(strVal(input["title"])),
			Severity:    strings.ToLower(strings.TrimSpace(strVal(input["severity"]))),
			Component:   strings.ToLower(strings.TrimSpace(strVal(input["component"]))),
			Description: strings.TrimSpace(strVal(input["description"])),
		}
		if res, verr := app.Validator.ValidateContext(ctx, in); verr != nil || !res.Valid() {
			if verr != nil {
				return nil, verr
			}
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}
		reporter := strVal(input["reporter_email"])
		if reporter == "" {
			reporter = DemoRequesterEmail
		}
		seq := d.ticketSeq.Add(1)
		code := fmt.Sprintf("DESK-%d", seq)
		now := time.Now().UTC().Format(time.RFC3339)

		sqlRes, err := d.Data.SQLiteDB.ExecContext(ctx,
			`INSERT INTO tickets (code, title, severity, status, component, description, reporter_email, suggested_kb_code, recommended_prio, ai_summary, created_at, updated_at)
			 VALUES (?, ?, ?, 'open', ?, ?, ?, '', '', 'Queued for AI hybrid-RAG triage...', ?, ?)`,
			code, in.Title, in.Severity, in.Component, in.Description, reporter, now, now,
		)
		if err != nil {
			return nil, err
		}
		id, _ := sqlRes.LastInsertId()
		rec := TicketRecord{
			ID:            id,
			Code:          code,
			Title:         in.Title,
			Severity:      in.Severity,
			Status:        "open",
			Component:     in.Component,
			Description:   in.Description,
			ReporterEmail: reporter,
			AISummary:     "Queued for AI hybrid-RAG triage...",
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		d.recordAudit(ctx, reporter, "ticket.created", code, in.Title)
		d.hub.publish(LiveDeskEvent{
			Kind:    "ticket.created",
			Code:    code,
			Status:  "open",
			Summary: in.Title,
		})

		// Enqueue asynchronous background AI RAG triage via core.Queue's built-in "core.operation" worker!
		if strVal(input["skip_async_triage"]) != "true" {
			_, _ = app.Queue.Enqueue(ctx, queue.Job{
				Type:           "core.operation",
				Queue:          "default",
				IdempotencyKey: "triage:" + code,
				Payload: map[string]string{
					"operation": "ticket.ai_triage",
					"code":      code,
					"actor":     "ai-triage-worker",
				},
			})
		}
		return rec, nil
	})

	// 4. AI Triage Operation (reusable from background Queue workers, HTTP controller, CLI, and MCP tool)
	app.RegisterOperation("ticket.ai_triage", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		code := strings.ToUpper(strings.TrimSpace(strVal(input["code"])))
		if code == "" {
			return nil, errors.New("rawdesk: ticket code is required")
		}
		ticket, err := d.getTicketByCode(ctx, code)
		if err != nil {
			return nil, fmt.Errorf("rawdesk: ticket %s not found: %w", code, err)
		}

		rawHits, err := app.ExecuteOperation(ctx, "kb.hybrid_search", map[string]any{
			"query": ticket.Title + " " + ticket.Component + " " + ticket.Description,
			"limit": 2,
		})
		if err != nil {
			return nil, err
		}
		hits, _ := rawHits.([]HybridKBHit)
		suggestedKB := ""
		kbContext := "No matching runbook found."
		if len(hits) > 0 {
			suggestedKB = hits[0].Code
			kbContext = fmt.Sprintf("%s (%s): %s", hits[0].Code, hits[0].Title, hits[0].Summary)
		}

		prio := severityToPriority(ticket.Severity)
		aiResp, err := d.AI.Client.Generate(ctx, &rawai.Request{
			SystemInstruction: "You are RawDesk's deterministic SRE incident triage assistant.",
			Prompt:            fmt.Sprintf("Triage %s [%s/%s]: %s | Top Runbook: %s", ticket.Code, ticket.Severity, ticket.Component, ticket.Title, kbContext),
		})
		modelNote := ""
		if err == nil && aiResp != nil {
			modelNote = strings.TrimSpace(aiResp.Text)
		}

		summary := fmt.Sprintf("Priority %s recommended (%s severity). Matched %s.", prio, ticket.Severity, kbContext)
		if modelNote != "" && len(modelNote) <= 96 {
			summary += " [" + modelNote + "]"
		}

		now := time.Now().UTC().Format(time.RFC3339)
		nextStatus := "triaged"
		if ticket.Status == "resolved" {
			nextStatus = "resolved"
		}
		if _, err := d.Data.SQLiteDB.ExecContext(ctx,
			`UPDATE tickets SET status = ?, suggested_kb_code = ?, recommended_prio = ?, ai_summary = ?, updated_at = ? WHERE code = ?`,
			nextStatus, suggestedKB, prio, summary, now, ticket.Code,
		); err != nil {
			return nil, err
		}

		actor := strVal(input["actor"])
		if actor == "" {
			actor = "ai-triage-worker"
		}
		d.recordAudit(ctx, actor, "ticket.triaged", ticket.Code, fmt.Sprintf("suggested_kb=%s prio=%s", suggestedKB, prio))
		d.AI.MCPServer.NotifyResourceUpdated("rawdesk://tickets/" + ticket.Code)
		d.hub.publish(LiveDeskEvent{
			Kind:    "ticket.triaged",
			Code:    ticket.Code,
			Status:  nextStatus,
			Summary: summary,
			KBCode:  suggestedKB,
		})
		return d.getTicketByCode(ctx, ticket.Code)
	})

	// 5. Resolve Ticket Operation
	app.RegisterOperation("ticket.resolve", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		code := strings.ToUpper(strings.TrimSpace(strVal(input["code"])))
		if code == "" {
			return nil, errors.New("rawdesk: ticket code is required")
		}
		now := time.Now().UTC().Format(time.RFC3339)
		res, err := d.Data.SQLiteDB.ExecContext(ctx,
			`UPDATE tickets SET status = 'resolved', updated_at = ? WHERE code = ?`,
			now, code,
		)
		if err != nil {
			return nil, err
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return nil, fmt.Errorf("rawdesk: ticket %s not found", code)
		}
		actor := strVal(input["actor"])
		d.recordAudit(ctx, actor, "ticket.resolved", code, "Marked resolved")
		d.AI.MCPServer.NotifyResourceUpdated("rawdesk://tickets/" + code)
		d.hub.publish(LiveDeskEvent{
			Kind:    "ticket.resolved",
			Code:    code,
			Status:  "resolved",
			Summary: "Marked resolved by " + actor,
		})
		return d.getTicketByCode(ctx, code)
	})

	// 6. Workspace Operational Stats
	app.RegisterOperation("desk.stats", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return d.computeStats(ctx)
	})
}

func (d *DeskApp) computeStats(ctx context.Context) (*DeskStats, error) {
	st := &DeskStats{
		AppName:          d.Core.Config.String("APP_NAME", "RawDesk"),
		Kernel:           "github.com/ericsonweah/rawgo/mvc/core",
		ActivePrimitives: len(d.Core.ActivePrimitives()),
		Extensions:       d.Core.ExtensionNames(),
		SearchDocs:       d.Data.Search.Stats().Documents,
		VectorCount:      d.AI.Vectors.Stats().Count,
		HTTP3Addr:        d.Protocol.HTTP3Addr(),
	}
	_ = d.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets WHERE status = 'open'`).Scan(&st.OpenTickets)
	_ = d.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets WHERE status = 'triaged'`).Scan(&st.TriagedTickets)
	_ = d.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets WHERE status = 'resolved'`).Scan(&st.ResolvedTickets)
	_ = d.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM kb_articles`).Scan(&st.KBArticles)
	_ = d.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events`).Scan(&st.AuditEvents)
	return st, nil
}

// registerMCPSurface exposes domain-specific typed tools, RFC 6570 resource templates, and prompts on /_mcp.
func (d *DeskApp) registerMCPSurface() error {
	srv := d.AI.MCPServer

	type mcpSearchOut struct {
		Hits []HybridKBHit `json:"hits"`
	}
	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "desk.search_kb",
		Description: "Searches RawDesk Knowledge Base runbooks using hybrid BM25F + HNSW vector Reciprocal Rank Fusion",
	}, func(ctx context.Context, _ *mcp.CallContext, in SearchKBInput) (mcpSearchOut, error) {
		res, err := d.Core.ExecuteOperation(ctx, "kb.hybrid_search", map[string]any{
			"query":    in.Query,
			"category": in.Category,
			"limit":    in.Limit,
		})
		if err != nil {
			return mcpSearchOut{}, err
		}
		hits, _ := res.([]HybridKBHit)
		return mcpSearchOut{Hits: hits}, nil
	}); err != nil {
		return err
	}

	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "desk.create_ticket",
		Description: "Creates a new SQLite-backed incident ticket and enqueues background AI RAG triage",
	}, func(ctx context.Context, _ *mcp.CallContext, in CreateTicketInput) (TicketRecord, error) {
		res, err := d.Core.ExecuteOperation(ctx, "ticket.create", map[string]any{
			"title":          in.Title,
			"severity":       in.Severity,
			"component":      in.Component,
			"description":    in.Description,
			"reporter_email": "mcp-agent@rawdesk.local",
		})
		if err != nil {
			return TicketRecord{}, err
		}
		rec, _ := res.(TicketRecord)
		return rec, nil
	}); err != nil {
		return err
	}

	type mcpCodeIn struct {
		Code string `json:"code"`
	}
	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "desk.triage_ticket",
		Description: "Runs synchronous hybrid-RAG AI triage on an existing ticket by code (e.g. DESK-104)",
	}, func(ctx context.Context, _ *mcp.CallContext, in mcpCodeIn) (*TicketRecord, error) {
		res, err := d.Core.ExecuteOperation(ctx, "ticket.ai_triage", map[string]any{
			"code":  in.Code,
			"actor": "mcp-agent",
		})
		if err != nil {
			return nil, err
		}
		rec, _ := res.(*TicketRecord)
		return rec, nil
	}); err != nil {
		return err
	}

	type mcpListIn struct {
		Status string `json:"status,omitempty"`
	}
	type mcpListOut struct {
		Tickets []TicketRecord `json:"tickets"`
	}
	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "desk.list_tickets",
		Description: "Lists persisted tickets from pure-Go SQLite, optionally filtered by status",
	}, func(ctx context.Context, _ *mcp.CallContext, in mcpListIn) (mcpListOut, error) {
		list, err := d.listTickets(ctx, in.Status)
		if err != nil {
			return mcpListOut{}, err
		}
		return mcpListOut{Tickets: list}, nil
	}); err != nil {
		return err
	}

	if err := srv.RegisterResourceTemplate(mcp.ResourceTemplate{
		URITemplate: "rawdesk://tickets/{code}",
		Name:        "RawDesk Ticket Record",
		Description: "Reads a live SQLite ticket record with AI triage metadata by ticket code",
		MIMEType:    "application/json",
	}, func(ctx context.Context, _ *mcp.CallContext, uri string, params map[string]string) ([]mcp.ResourceContents, error) {
		rec, err := d.getTicketByCode(ctx, params["code"])
		if err != nil {
			return nil, mcp.ErrResourceNotFound
		}
		raw, _ := json.MarshalIndent(rec, "", "  ")
		return []mcp.ResourceContents{{
			URI:      uri,
			MIMEType: "application/json",
			Text:     string(raw),
		}}, nil
	}); err != nil {
		return err
	}

	if err := srv.RegisterResourceTemplate(mcp.ResourceTemplate{
		URITemplate: "rawdesk://kb/{code}",
		Name:        "RawDesk Knowledge Base Runbook",
		Description: "Reads a full Knowledge Base runbook article by code",
		MIMEType:    "application/json",
	}, func(ctx context.Context, _ *mcp.CallContext, uri string, params map[string]string) ([]mcp.ResourceContents, error) {
		art, err := d.getArticleByCode(ctx, params["code"])
		if err != nil {
			return nil, mcp.ErrResourceNotFound
		}
		raw, _ := json.MarshalIndent(art, "", "  ")
		return []mcp.ResourceContents{{
			URI:      uri,
			MIMEType: "application/json",
			Text:     string(raw),
		}}, nil
	}); err != nil {
		return err
	}

	return srv.RegisterPrompt(mcp.Prompt{
		Name:        "triage-incident",
		Description: "Builds a structured SRE triage prompt grounded in RawDesk ticket state and hybrid KB search",
		Arguments: []mcp.PromptArgument{
			{Name: "code", Description: "Ticket code such as DESK-101", Required: true},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]string) (*mcp.GetPromptResult, error) {
		rec, err := d.getTicketByCode(ctx, args["code"])
		if err != nil {
			return nil, err
		}
		return &mcp.GetPromptResult{
			Description: "Incident triage context for " + rec.Code,
			Messages: []mcp.PromptMessage{
				{
					Role: "user",
					Content: mcp.TextContent{
						Type: "text",
						Text: fmt.Sprintf("Analyze ticket %s (%s, component=%s): %s. Suggested KB: %s.",
							rec.Code, rec.Severity, rec.Component, rec.Description, rec.SuggestedKBCode),
					},
				},
			},
		}, nil
	})
}

func severityToPriority(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return "P0"
	case "high":
		return "P1"
	case "medium":
		return "P2"
	default:
		return "P3"
	}
}

func strVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
