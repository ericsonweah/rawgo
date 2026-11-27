package mvc_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/sdspa"
	"github.com/ericsonweah/rawgo/primitives/view"
)

const (
	conformanceAppSecretHex     = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	conformanceExactUnsafeInt64 = int64(9007199254740993) // > Number.MAX_SAFE_INTEGER (9007199254740991)
	conformanceInitialMinorUSD  = int64(125099)           // USD 1250.99

	conformanceLayoutTemplate = `<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>{{ $pageTitle }}</title></head>
<body><main id="main" data-sdspa-outlet="main">@yield('content')</main></body>
</html>`

	conformanceStatCardTemplate = `<article {{ $attributes->merge(['class' => 'stat-card']) }}>
  <span class="stat-label">{{ $label }}</span>
  <strong class="stat-value">{{ $value }}</strong>
  <div class="stat-body">{{ $slot }}</div>
</article>`

	conformanceOverviewTemplateV1 = `<section class="account-overview" data-version="{{ $version }}">
  <h1>{{ $user->name }}</h1>
  <p class="bio">{{ $user?->profile?->bio ?? 'Pending bio' }}</p>
  <p class="fallback-bio">{{ $user?->missingProfile?->bio ?? 'Pending bio' }}</p>
  @if($accountActive)
    <span class="status-badge">active</span>
  @else
    <span class="status-badge">suspended</span>
  @endif
  <ul class="activities">
    @foreach($activities as $act)
      <li data-index="{{ $loop->index }}">{{ $act->title }}</li>
    @endforeach
  </ul>
  <x-stat-card label="Ledger Sequence" :value="$ledgerSeq" class="stat-seq">Next: {{ $ledgerSeq + 2 }}</x-stat-card>
  <x-stat-card label="Balance" :value="$balance" class="stat-money">Exact minor units</x-stat-card>
  <div class="notes">@markdown
# Notes for {{ $user->name }}

Untrusted: {{ $untrustedNote }} and [Bad](javascript:alert(1)) plus [Docs](https://rawgo.dev/docs).
@endmarkdown</div>
</section>`

	conformanceEditorTemplate = `<section class="editor-shell" data-rev="{{ $version }}">
  <h1 id="owner-heading">{{ $userName }}</h1>
  <p id="active-tab-banner">Tab: {{ $activeTab }}</p>
  <input id="draft-name-input" type="text" name="draftName" data-rawgo-field="draftName" value="{{ $draftName }}">
  <button id="action-btn" type="button" r-on:click="onActionClick">Clicks: {{ $clicks }}</button>
</section>`

	conformancePrivateAdminTemplate = `@php($internalRootSecret = 'TOP_SECRET_SERVER_ONLY_991')
<div class="admin-secret">{{ $internalRootSecret }}</div>`
)

var sha256HexPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type conformanceNodePhaseResult struct {
	Phase            string `json:"phase"`
	OK               bool   `json:"ok"`
	ManifestRevision string `json:"manifestRevision"`
	OverviewRevision string `json:"overviewRevision"`
	CommittedVersion int    `json:"committedVersion"`
	DurableActionID  string `json:"durableActionId"`
	Version          int    `json:"version"`
	Replayed         bool   `json:"replayed"`
}

type conformanceAccountRow struct {
	Email        string
	DisplayName  string
	Bio          string
	LedgerSeq    int64
	BalanceMinor int64
	Currency     string
	Version      int
}

type conformanceHarness struct {
	App        *mvc.App
	Server     *httptest.Server
	SQLDB      *sql.DB
	EricsonID  string
	BobID      string
	CloseAll   func(t *testing.T)
	ReadRow    func(email string) (conformanceAccountRow, error)
	BuildState func(email string) (map[string]any, error)
}

func writeConformanceViewsOnDisk(t *testing.T, viewsDir string, overviewContent string) {
	t.Helper()
	files := map[string]string{
		filepath.Join(viewsDir, "layouts", "app.blade.html"):             conformanceLayoutTemplate,
		filepath.Join(viewsDir, "components", "stat-card.blade.html"):    conformanceStatCardTemplate,
		filepath.Join(viewsDir, "account", "overview.blade.html"):        overviewContent,
		filepath.Join(viewsDir, "account", "editor.blade.html"):          conformanceEditorTemplate,
		filepath.Join(viewsDir, "admin", "secret.server.blade.html"):     conformancePrivateAdminTemplate,
		filepath.Join(viewsDir, "account", "internal.server.blade.html"): conformancePrivateAdminTemplate,
	}
	for fullPath, content := range files {
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(fullPath), err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", fullPath, err)
		}
	}
}

func startConformanceServer(t *testing.T, viewsDir, dataDir, sqlitePath string) *conformanceHarness {
	t.Helper()

	cfg := config.New()
	cfg.Set("APP_NAME", "RawGoIsomorphicLiveConformance")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", conformanceAppSecretHex)
	cfg.Set("APP_KEY", conformanceAppSecretHex)
	cfg.Set("DATA_DIR", dataDir)
	cfg.Set("SQLITE_FILE", sqlitePath)
	cfg.Set("AUTH_REQUIRE_EMAIL_VERIFICATION", "false")
	cfg.Set("LIVE_REQUIRE_SECURE_WS", "false")

	app, err := mvc.New(mvc.Options{
		Config:   cfg,
		DataDir:  dataDir,
		ViewsDir: viewsDir,
	})
	if err != nil {
		t.Fatalf("mvc.New conformance app: %v", err)
	}
	app.Views.SetDevReload(true)
	app.MountLiveWorkspaceRoutes("/workspace")

	sqlDB, err := app.SQLite.Open(sqlitePath)
	if err != nil {
		_ = app.Shutdown(context.Background())
		t.Fatalf("app.SQLite.Open(%s): %v", sqlitePath, err)
	}

	schemaStmts := []string{
		`CREATE TABLE IF NOT EXISTS account_profiles (
			email TEXT PRIMARY KEY,
			display_name TEXT NOT NULL,
			bio TEXT NOT NULL,
			ledger_seq INTEGER NOT NULL,
			balance_minor INTEGER NOT NULL,
			currency TEXT NOT NULL,
			version INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS durable_action_ledger (
			scope_key TEXT NOT NULL,
			action_id TEXT NOT NULL,
			version INTEGER NOT NULL,
			balance_minor INTEGER NOT NULL,
			PRIMARY KEY (scope_key, action_id)
		)`,
	}
	for _, stmt := range schemaStmts {
		if _, err := sqlDB.Exec(stmt); err != nil {
			_ = sqlDB.Close()
			_ = app.Shutdown(context.Background())
			t.Fatalf("init SQLite schema: %v", err)
		}
	}

	// Idempotently seed initial account_profiles row in pure-Go SQLite if absent (survives restart unchanged!)
	var existingCount int
	if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM account_profiles WHERE email = ?`, "ericson@rawgo.local").Scan(&existingCount); err != nil {
		_ = sqlDB.Close()
		_ = app.Shutdown(context.Background())
		t.Fatalf("count account_profiles: %v", err)
	}
	if existingCount == 0 {
		if _, err := sqlDB.Exec(
			`INSERT INTO account_profiles (email, display_name, bio, ledger_seq, balance_minor, currency, version) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			"ericson@rawgo.local",
			"Ericson",
			"Distributed Systems Architect",
			conformanceExactUnsafeInt64,
			conformanceInitialMinorUSD,
			"USD",
			1,
		); err != nil {
			_ = sqlDB.Close()
			_ = app.Shutdown(context.Background())
			t.Fatalf("seed ericson profile in SQLite: %v", err)
		}
	}

	// Ensure deterministic starter auth accounts exist across server restarts
	ctx := context.Background()
	ericsonRes, err := app.Auth.Register(ctx, auth.RegisterInput{
		ID:          "usr_ericson_conformance",
		Email:       "ericson@rawgo.local",
		Username:    "ericson",
		DisplayName: "Ericson",
		Password:    "CorrectHorseBatteryStaple!99",
		Roles:       []string{"user"},
	})
	if err != nil {
		_ = sqlDB.Close()
		_ = app.Shutdown(ctx)
		t.Fatalf("seed ericson auth account: %v", err)
	}
	bobRes, err := app.Auth.Register(ctx, auth.RegisterInput{
		ID:          "usr_bob_conformance",
		Email:       "bob@rawgo.local",
		Username:    "bob",
		DisplayName: "Bob",
		Password:    "BobSeparateProfilePassword!88",
		Roles:       []string{"user"},
	})
	if err != nil {
		_ = sqlDB.Close()
		_ = app.Shutdown(ctx)
		t.Fatalf("seed bob auth account: %v", err)
	}

	if _, foundDoc, _ := app.LiveStore.LoadDocument(ctx, "default", "doc-conformance-durable-1"); !foundDoc {
		if err := app.LiveStore.SeedDocument(ctx, live.WorkspaceDocument{
			ID:        "doc-conformance-durable-1",
			TenantID:  "default",
			OwnerID:   ericsonRes.Account.ID,
			Title:     "Initial Conformance Spec",
			Status:    "in_review",
			Severity:  "high",
			Summary:   "Initial server-authoritative summary rendered over rawgo-view Blade.",
			Version:   1,
			UpdatedBy: ericsonRes.Account.ID,
		}); err != nil {
			_ = sqlDB.Close()
			_ = app.Shutdown(ctx)
			t.Fatalf("SeedDocument: %v", err)
		}
	}

	readProfileRow := func(email string) (conformanceAccountRow, error) {
		var row conformanceAccountRow
		err := sqlDB.QueryRow(
			`SELECT email, display_name, bio, ledger_seq, balance_minor, currency, version FROM account_profiles WHERE email = ?`,
			email,
		).Scan(&row.Email, &row.DisplayName, &row.Bio, &row.LedgerSeq, &row.BalanceMinor, &row.Currency, &row.Version)
		return row, err
	}

	buildAccountPortableState := func(email string) (map[string]any, error) {
		row, err := readProfileRow(email)
		if err != nil {
			return nil, err
		}
		moneyVal := view.NewPortableMoney(row.BalanceMinor, row.Currency, 2)
		return map[string]any{
			"version":       row.Version,
			"accountActive": true,
			"user": map[string]any{
				"name": row.DisplayName,
				"profile": map[string]any{
					"bio": row.Bio,
				},
			},
			"activities": []map[string]any{
				{"title": "Key rotation"},
				{"title": "Ledger settlement"},
			},
			"ledgerSeq":     row.LedgerSeq,
			"balance":       moneyVal,
			"untrustedNote": `<script>alert("xss")</script>`,
		}, nil
	}

	writeJSON := func(w http.ResponseWriter, status int, payload any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(payload)
	}

	requireActivePrincipal := func(w http.ResponseWriter, r *http.Request) (live.Principal, bool) {
		lp := app.ExtractLivePrincipal(r)
		if lp.UserID == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"code": "UNAUTHENTICATED"})
			return live.Principal{}, false
		}
		if err := app.ValidateLivePrincipal(r.Context(), lp); err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"code": "SESSION_REVOKED", "detail": err.Error()})
			return live.Principal{}, false
		}
		return lp, true
	}

	// Register canonical SSR + SDSPA overview endpoint
	app.Router.Get("/account/overview", func(w http.ResponseWriter, r *http.Request) {
		state, err := buildAccountPortableState("ericson@rawgo.local")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		fragmentHTML, err := app.Views.RenderBladeFragment("account/overview", state)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if r.URL.Query().Get("fragment") == "1" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, fragmentHTML)
			return
		}
		manifest, mErr := app.Views.BuildViewManifest()
		if mErr == nil && app.SDSPA != nil {
			_, _ = app.SDSPA.NotifyVersion(manifest.ManifestRevision)
		}
		_ = app.SDSPA.RenderPage(w, r, sdspa.Page{
			Title:  "Account Overview",
			Layout: "layouts/app",
			Outlets: map[string]string{
				"main": fragmentHTML,
			},
			ShellFunc: func(outlets map[string]template.HTML, headExtra template.HTML) (string, error) {
				return fmt.Sprintf(
					"<!DOCTYPE html>\n<html lang=\"en\">\n<head><meta charset=\"utf-8\"><title>Account Overview</title>%s</head>\n<body><main id=\"main\" data-sdspa-outlet=\"main\">%s</main></body>\n</html>",
					string(headExtra),
					string(outlets["main"]),
				), nil
			},
		})
	}).Name("conformance.account.overview")

	// Also exercise fluent RegisterSDSPAPageRoute helper directly
	app.RegisterSDSPAPageRoute(
		"/account/overview-spa",
		"conformance.account.overview.spa",
		"layouts/app",
		"main",
		func(_ *http.Request) (string, string, error) {
			state, err := buildAccountPortableState("ericson@rawgo.local")
			if err != nil {
				return "", "", err
			}
			frag, err := app.Views.RenderBladeFragment("account/overview", state)
			return "Account Overview SPA", frag, err
		},
	)

	// Interactive editor SSR fragment endpoint for hydration mismatch & continuity proof
	app.Router.Get("/account/editor", func(w http.ResponseWriter, r *http.Request) {
		row, err := readProfileRow("ericson@rawgo.local")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		editorState := map[string]any{
			"version":   row.Version,
			"userName":  row.DisplayName,
			"activeTab": "overview",
			"draftName": row.DisplayName,
			"clicks":    0,
		}
		frag, err := app.Views.RenderBladeFragment("account/editor", editorState)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, frag)
	}).Name("conformance.account.editor")

	// Portable hydration state JSON endpoint (encodes int64 > MAX_SAFE_INTEGER + PortableMoney losslessly)
	app.Router.Get("/api/conformance/account/state", func(w http.ResponseWriter, _ *http.Request) {
		state, err := buildAccountPortableState("ericson@rawgo.local")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		encoded, err := view.EncodePortableState(state)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(encoded)
	}).Name("conformance.account.state")

	// Authenticated session validation probe
	app.Router.Get("/api/conformance/session-check", func(w http.ResponseWriter, r *http.Request) {
		lp, ok := requireActivePrincipal(w, r)
		if !ok {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"user_id":    lp.UserID,
			"session_id": lp.SessionID,
		})
	})

	// Tier A / Tier E optimistic-concurrency profile read & write over pure-Go SQLite
	app.Router.Get("/api/conformance/account/profile", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireActivePrincipal(w, r); !ok {
			return
		}
		row, err := readProfileRow("ericson@rawgo.local")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"email":   row.Email,
			"name":    row.DisplayName,
			"bio":     row.Bio,
			"version": row.Version,
		})
	})

	app.Router.Post("/api/conformance/account/profile", func(w http.ResponseWriter, r *http.Request) {
		lp, ok := requireActivePrincipal(w, r)
		if !ok {
			return
		}
		if lp.UserID != ericsonRes.Account.ID {
			writeJSON(w, http.StatusForbidden, map[string]any{"code": "FORBIDDEN"})
			return
		}
		var body struct {
			Name            string `json:"name"`
			ExpectedVersion int    `json:"expected_version"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"code": "INVALID_JSON"})
			return
		}

		tx, err := sqlDB.BeginTx(r.Context(), nil)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "TX_BEGIN_FAILED"})
			return
		}
		defer func() { _ = tx.Rollback() }()

		var curName string
		var curVer int
		if err := tx.QueryRowContext(
			r.Context(),
			`SELECT display_name, version FROM account_profiles WHERE email = ?`,
			"ericson@rawgo.local",
		).Scan(&curName, &curVer); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "READ_FAILED"})
			return
		}

		if body.ExpectedVersion != curVer {
			writeJSON(w, http.StatusConflict, map[string]any{
				"code":             "VERSION_CONFLICT",
				"expected_version": body.ExpectedVersion,
				"current": map[string]any{
					"name":    curName,
					"version": curVer,
				},
			})
			return
		}

		nextVer := curVer + 1
		nextName := strings.TrimSpace(body.Name)
		if _, err := tx.ExecContext(
			r.Context(),
			`UPDATE account_profiles SET display_name = ?, version = ? WHERE email = ?`,
			nextName,
			nextVer,
			"ericson@rawgo.local",
		); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "UPDATE_FAILED"})
			return
		}
		if err := tx.Commit(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "COMMIT_FAILED"})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"name":    nextName,
			"version": nextVer,
		})
	})

	// Durable idempotent action mutation over pure-Go SQLite (survives server restart without double-applying)
	app.Router.Post("/api/conformance/account/durable-action", func(w http.ResponseWriter, r *http.Request) {
		lp, ok := requireActivePrincipal(w, r)
		if !ok {
			return
		}
		if lp.UserID != ericsonRes.Account.ID {
			writeJSON(w, http.StatusForbidden, map[string]any{"code": "FORBIDDEN"})
			return
		}
		var body struct {
			ActionID   string `json:"action_id"`
			DeltaMinor int64  `json:"delta_minor"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"code": "INVALID_JSON"})
			return
		}
		actionID := strings.TrimSpace(body.ActionID)
		if actionID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"code": "MISSING_ACTION_ID"})
			return
		}
		scopeKey := "account:ericson@rawgo.local"

		tx, err := sqlDB.BeginTx(r.Context(), nil)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "TX_BEGIN_FAILED"})
			return
		}
		defer func() { _ = tx.Rollback() }()

		var savedVer int
		var savedMinor int64
		err = tx.QueryRowContext(
			r.Context(),
			`SELECT version, balance_minor FROM durable_action_ledger WHERE scope_key = ? AND action_id = ?`,
			scopeKey,
			actionID,
		).Scan(&savedVer, &savedMinor)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"status":        "duplicate_ignored",
				"replayed":      true,
				"action_id":     actionID,
				"version":       savedVer,
				"balance_minor": strconv.FormatInt(savedMinor, 10),
			})
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "LEDGER_LOOKUP_FAILED", "detail": err.Error()})
			return
		}

		var curMinor int64
		var curVer int
		if err := tx.QueryRowContext(
			r.Context(),
			`SELECT balance_minor, version FROM account_profiles WHERE email = ?`,
			"ericson@rawgo.local",
		).Scan(&curMinor, &curVer); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "PROFILE_READ_FAILED"})
			return
		}
		nextMinor := curMinor + body.DeltaMinor
		nextVer := curVer + 1

		if _, err := tx.ExecContext(
			r.Context(),
			`UPDATE account_profiles SET balance_minor = ?, version = ? WHERE email = ?`,
			nextMinor,
			nextVer,
			"ericson@rawgo.local",
		); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "PROFILE_UPDATE_FAILED"})
			return
		}
		if _, err := tx.ExecContext(
			r.Context(),
			`INSERT INTO durable_action_ledger (scope_key, action_id, version, balance_minor) VALUES (?, ?, ?, ?)`,
			scopeKey,
			actionID,
			nextVer,
			nextMinor,
		); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "LEDGER_INSERT_FAILED"})
			return
		}
		if err := tx.Commit(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "COMMIT_FAILED"})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"status":        "committed",
			"replayed":      false,
			"action_id":     actionID,
			"version":       nextVer,
			"balance_minor": strconv.FormatInt(nextMinor, 10),
		})
	})

	// Private user-scoped data & Live room authorization checks (proves cross-profile isolation)
	app.Router.Get("/api/conformance/account/private", func(w http.ResponseWriter, r *http.Request) {
		lp, ok := requireActivePrincipal(w, r)
		if !ok {
			return
		}
		owner := strings.TrimSpace(r.URL.Query().Get("owner"))
		if owner == "" || lp.UserID != owner {
			writeJSON(w, http.StatusForbidden, map[string]any{"code": "FORBIDDEN_PRIVATE_OWNER"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"owner":       owner,
			"privateData": "ericson-private-vault",
		})
	})

	app.Router.Get("/api/conformance/live/room-check", func(w http.ResponseWriter, r *http.Request) {
		lp, ok := requireActivePrincipal(w, r)
		if !ok {
			return
		}
		room := strings.TrimSpace(r.URL.Query().Get("room"))
		if err := app.AuthorizeLiveRoom(r.Context(), lp, room); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"code": "FORBIDDEN_LIVE_ROOM", "detail": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"allowed": true, "room": room})
	})

	// Authorized shared directory (shows only committed server-persisted profile state, never private drafts)
	app.Router.Get("/api/conformance/shared-directory", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireActivePrincipal(w, r); !ok {
			return
		}
		row, err := readProfileRow("ericson@rawgo.local")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"profiles": []map[string]any{
				{
					"email":   row.Email,
					"name":    row.DisplayName,
					"version": row.Version,
				},
			},
		})
	})

	srv := httptest.NewServer(app)
	return &conformanceHarness{
		App:       app,
		Server:    srv,
		SQLDB:     sqlDB,
		EricsonID: ericsonRes.Account.ID,
		BobID:     bobRes.Account.ID,
		ReadRow:   readProfileRow,
		BuildState: buildAccountPortableState,
		CloseAll: func(t *testing.T) {
			t.Helper()
			srv.Close()
			if err := sqlDB.Close(); err != nil {
				t.Fatalf("sqlDB.Close: %v", err)
			}
			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := app.Shutdown(shutCtx); err != nil {
				t.Fatalf("app.Shutdown: %v", err)
			}
		},
	}
}

func runNodeLiveConformancePhase(t *testing.T, args ...string) conformanceNodePhaseResult {
	t.Helper()
	scriptPath := filepath.Join("..", "frontend", "tools", "test-live-server-conformance.mjs")
	cmdArgs := append([]string{scriptPath}, args...)
	cmd := exec.Command("node", cmdArgs...)
	outBytes, err := cmd.CombinedOutput()
	out := string(outBytes)
	if err != nil {
		t.Fatalf("node %s failed (%v):\n%s", strings.Join(cmdArgs, " "), err, out)
	}
	const marker = "CONFORMANCE_PHASE_RESULT:"
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, marker) {
			rawJSON := strings.TrimPrefix(line, marker)
			var parsed conformanceNodePhaseResult
			if uErr := json.Unmarshal([]byte(rawJSON), &parsed); uErr != nil {
				t.Fatalf("unmarshal node phase result %q: %v", rawJSON, uErr)
			}
			if !parsed.OK {
				t.Fatalf("node phase reported ok=false: %s", rawJSON)
			}
			return parsed
		}
	}
	t.Fatalf("missing %s marker in node output:\n%s", marker, out)
	return conformanceNodePhaseResult{}
}

func loginConformanceCookieClient(t *testing.T, h *conformanceHarness, email, password string) (cookieHeader string, accountID string) {
	t.Helper()
	baseURL := h.Server.URL
	payload, _ := json.Marshal(map[string]any{
		"email":    email,
		"password": password,
	})
	req, err := http.NewRequest(http.MethodPost, baseURL+"/auth/login", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("build login request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", baseURL)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, h.App.CSRF, req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /auth/login: %v", err)
	}
	defer resp.Body.Close()
	rawBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /auth/login(%s) status=%d body=%s", email, resp.StatusCode, string(rawBody))
	}
	var parsed map[string]any
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	accountID, _ = parsed["account_id"].(string)
	var cookies []string
	for _, c := range resp.Cookies() {
		if c.Value != "" && c.MaxAge >= 0 {
			cookies = append(cookies, c.Name+"="+c.Value)
		}
	}
	if len(cookies) == 0 || accountID == "" {
		t.Fatalf("expected session cookie and account_id on login, got cookies=%v body=%s", cookies, string(rawBody))
	}
	return strings.Join(cookies, "; "), accountID
}

func TestIsomorphicLiveServerBrowserConformance(t *testing.T) {
	tmpDir := t.TempDir()
	viewsDir := filepath.Join(tmpDir, "resources", "views")
	dataDir := filepath.Join(tmpDir, "data")
	sqlitePath := filepath.Join(tmpDir, "conformance.sqlite")

	writeConformanceViewsOnDisk(t, viewsDir, conformanceOverviewTemplateV1)

	nodeEnabled := false
	if os.Getenv("RAWGO_SKIP_NODE") != "1" {
		if _, err := exec.LookPath("node"); err == nil {
			nodeEnabled = true
		}
	}

	h1 := startConformanceServer(t, viewsDir, dataDir, sqlitePath)
	h1Closed := false
	defer func() {
		if !h1Closed {
			h1.CloseAll(t)
		}
	}()

	// =========================================================================
	// 1. Canonical Go Proof: Initial SSR, Lossless Portable Types, @markdown Safety & Server-Only Boundary
	// =========================================================================
	manifestV1, err := h1.App.Views.BuildViewManifest()
	if err != nil {
		t.Fatalf("BuildViewManifest v1: %v", err)
	}
	if !sha256HexPattern.MatchString(manifestV1.ManifestRevision) {
		t.Fatalf("invalid manifestRevision SHA-256: %q", manifestV1.ManifestRevision)
	}
	overviewEntryV1, ok := manifestV1.Views["account/overview"]
	if !ok || !sha256HexPattern.MatchString(overviewEntryV1.Revision) {
		t.Fatalf("expected account/overview in manifest with SHA-256 revision, got %+v", overviewEntryV1)
	}
	for name := range manifestV1.Views {
		if strings.HasPrefix(name, "admin/") || strings.Contains(name, ".server") {
			t.Fatalf("server-only template %q MUST NOT appear in /_view/manifest", name)
		}
	}

	// Verify HTTP /_view/artifacts blocks private server-only views with 403 Forbidden
	for _, forbiddenView := range []string{"admin/secret.server", "account/internal.server", "../secret"} {
		resp, err := http.Get(h1.Server.URL + "/_view/artifacts?view=" + forbiddenView)
		if err != nil {
			t.Fatalf("GET forbidden artifact %s: %v", forbiddenView, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for %q, got %d", forbiddenView, resp.StatusCode)
		}
	}

	// Verify lossless portable types (int64 > Number.MAX_SAFE_INTEGER + PortableMoney) & SSR output
	initialState, err := h1.BuildState("ericson@rawgo.local")
	if err != nil {
		t.Fatalf("BuildState v1: %v", err)
	}
	portableJSON, err := view.EncodePortableState(initialState)
	if err != nil {
		t.Fatalf("EncodePortableState: %v", err)
	}
	if !bytes.Contains(portableJSON, []byte(`"$rawgo_type":"int64"`)) || !bytes.Contains(portableJSON, []byte(`"9007199254740993"`)) {
		t.Fatalf("expected lossless int64 tag in portable JSON, got %s", string(portableJSON))
	}
	if !bytes.Contains(portableJSON, []byte(`"$rawgo_type":"money"`)) || !bytes.Contains(portableJSON, []byte(`"amount_minor":"125099"`)) {
		t.Fatalf("expected lossless money minor units in portable JSON, got %s", string(portableJSON))
	}
	decodedPortable, err := view.DecodePortableState(portableJSON)
	if err != nil {
		t.Fatalf("DecodePortableState: %v", err)
	}
	if gotSeq, ok := decodedPortable["ledgerSeq"].(int64); !ok || gotSeq != conformanceExactUnsafeInt64 {
		t.Fatalf("expected exact int64(%d) after DecodePortableState, got %T (%v)", conformanceExactUnsafeInt64, decodedPortable["ledgerSeq"], decodedPortable["ledgerSeq"])
	}
	if gotMoney, ok := decodedPortable["balance"].(view.PortableMoney); !ok || gotMoney.AmountMinor != conformanceInitialMinorUSD || gotMoney.Currency != "USD" {
		t.Fatalf("expected exact PortableMoney(125099 USD), got %T (%+v)", decodedPortable["balance"], decodedPortable["balance"])
	}

	ssrRespV1, err := http.Get(h1.Server.URL + "/account/overview?fragment=1")
	if err != nil {
		t.Fatalf("GET /account/overview?fragment=1 v1: %v", err)
	}
	ssrBytesV1, _ := io.ReadAll(ssrRespV1.Body)
	_ = ssrRespV1.Body.Close()
	normSSRV1 := view.NormalizeViewHTML(string(ssrBytesV1))
	for _, mustContain := range []string{
		"Ericson",
		"Distributed Systems Architect",
		"Pending bio",
		`data-index="0"`,
		`data-index="1"`,
		"9007199254740993",
		"9007199254740995",
		"USD 1250.99",
		"&lt;script&gt;alert(&quot;xss&quot;)&lt;/script&gt;",
		`href="https://rawgo.dev/docs"`,
	} {
		if !strings.Contains(normSSRV1, mustContain) {
			t.Fatalf("SSR v1 output missing %q:\n%s", mustContain, normSSRV1)
		}
	}
	if strings.Contains(normSSRV1, "<script>") || strings.Contains(normSSRV1, "javascript:alert") {
		t.Fatalf("SSR v1 @markdown failed to sanitize XSS / javascript: link:\n%s", normSSRV1)
	}

	var nodeV1Result conformanceNodePhaseResult
	if nodeEnabled {
		nodeV1Result = runNodeLiveConformancePhase(t, "--server-url", h1.Server.URL, "--phase", "v1")
		if nodeV1Result.ManifestRevision != manifestV1.ManifestRevision || nodeV1Result.OverviewRevision != overviewEntryV1.Revision {
			t.Fatalf("Node v1 revision mismatch: got %+v, want manifest=%s view=%s", nodeV1Result, manifestV1.ManifestRevision, overviewEntryV1.Revision)
		}
	}

	// =========================================================================
	// 2. Single Authoritative View Edit on Disk -> Simultaneous Server & Browser source_revision Proof
	// =========================================================================
	overviewTemplateV2 := strings.Replace(
		conformanceOverviewTemplateV1,
		"<h1>{{ $user->name }}</h1>",
		"<h1>{{ $user->name }}</h1>\n  <div class=\"v2-live-banner\">v2-live-revision: {{ $user->name }}</div>",
		1,
	)
	if err := os.WriteFile(filepath.Join(viewsDir, "account", "overview.blade.html"), []byte(overviewTemplateV2), 0o644); err != nil {
		t.Fatalf("update overview.blade.html on disk: %v", err)
	}

	manifestV2, err := h1.App.Views.BuildViewManifest()
	if err != nil {
		t.Fatalf("BuildViewManifest v2: %v", err)
	}
	overviewEntryV2 := manifestV2.Views["account/overview"]
	if manifestV2.ManifestRevision == manifestV1.ManifestRevision || overviewEntryV2.Revision == overviewEntryV1.Revision {
		t.Fatalf("expected SHA-256 revisions to advance after template edit on disk: v1=%s v2=%s", overviewEntryV1.Revision, overviewEntryV2.Revision)
	}
	for name := range manifestV2.Views {
		if strings.HasPrefix(name, "admin/") || strings.Contains(name, ".server") {
			t.Fatalf("server-only view %q leaked into manifest after reload", name)
		}
	}

	staleRevResp, err := http.Get(h1.Server.URL + "/_view/artifacts?view=account/overview&rev=" + overviewEntryV1.Revision)
	if err != nil {
		t.Fatalf("GET stale artifact rev: %v", err)
	}
	_ = staleRevResp.Body.Close()
	if staleRevResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for stale ?rev=%s, got %d", overviewEntryV1.Revision, staleRevResp.StatusCode)
	}

	ssrRespV2, err := http.Get(h1.Server.URL + "/account/overview?fragment=1")
	if err != nil {
		t.Fatalf("GET /account/overview?fragment=1 v2: %v", err)
	}
	ssrBytesV2, _ := io.ReadAll(ssrRespV2.Body)
	_ = ssrRespV2.Body.Close()
	if !strings.Contains(string(ssrBytesV2), "v2-live-revision: Ericson") {
		t.Fatalf("expected Go SSR v2 output to contain 'v2-live-revision: Ericson', got:\n%s", string(ssrBytesV2))
	}

	if nodeEnabled {
		nodeV2Result := runNodeLiveConformancePhase(
			t,
			"--server-url", h1.Server.URL,
			"--phase", "v2",
			"--prev-manifest-rev", manifestV1.ManifestRevision,
			"--prev-view-rev", overviewEntryV1.Revision,
		)
		if nodeV2Result.OverviewRevision != overviewEntryV2.Revision {
			t.Fatalf("Node v2 overview revision = %s, want %s", nodeV2Result.OverviewRevision, overviewEntryV2.Revision)
		}
	}

	// =========================================================================
	// 3 & 4. Live Browser/Go State Precedence (A-E), WebSocket Session Revocation & Pre-ACK Disconnect
	// =========================================================================
	// Also prove Live WebSocket session revocation (4401 / session_expired) AND LiveEngine ActionStore
	// disconnect-after-commit-before-ACK deduplication directly in pure Go!
	wsCookie, wsUserID := loginConformanceCookieClient(t, h1, "ericson@rawgo.local", "CorrectHorseBatteryStaple!99")
	if wsUserID != h1.EricsonID {
		t.Fatalf("unexpected Ericson account ID %q vs %q", wsUserID, h1.EricsonID)
	}

	extractHTMLAttr := func(pageHTML, attr string) string {
		needle := attr + `="`
		idx := strings.Index(pageHTML, needle)
		if idx < 0 {
			return ""
		}
		rest := pageHTML[idx+len(needle):]
		end := strings.IndexByte(rest, '"')
		if end < 0 {
			return ""
		}
		return html.UnescapeString(rest[:end])
	}
	loadWorkspaceMount := func(baseURL, cookie string) (compID string, snap string) {
		req, _ := http.NewRequest(http.MethodGet, baseURL+"/workspace?doc_id=doc-conformance-durable-1", nil)
		req.Header.Set("Cookie", cookie)
		req.Header.Set("X-Tenant-ID", "default")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET /workspace: %v", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /workspace status=%d body=%s", resp.StatusCode, string(raw))
		}
		page := string(raw)
		compID = extractHTMLAttr(page, "data-live-id")
		snap = extractHTMLAttr(page, "data-live-snapshot")
		if compID == "" || snap == "" {
			t.Fatalf("missing data-live-id or data-live-snapshot in /workspace page: %s", page)
		}
		return compID, snap
	}

	compID1, snap1 := loadWorkspaceMount(h1.Server.URL, wsCookie)

	// Simulate disconnect AFTER server commit BEFORE client receives ACK on LiveEngine WebSocket!
	var dropBeforeAckOnce atomic.Bool
	dropBeforeAckOnce.Store(true)
	h1.App.LiveEngine.SetAfterActionCommit(func(_ context.Context, env live.Envelope, _ live.ActionOutcome) bool {
		if env.ActionID == "live-ws-commit-drop-before-ack-1" && dropBeforeAckOnce.CompareAndSwap(true, false) {
			return false // Drop connection after durable commit in MVCLiveStore before ACK is written!
		}
		return true
	})

	wsURL1 := "ws" + strings.TrimPrefix(h1.Server.URL, "http") + "/_live"
	wsConn1, err := live.DialWebSocketWithOptions(wsURL1, live.DialWebSocketOptions{
		Headers: http.Header{
			"Origin":      []string{h1.Server.URL},
			"Cookie":      []string{wsCookie},
			"X-Tenant-ID": []string{"default"},
		},
		ReadTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocketWithOptions /_live: %v", err)
	}
	if err := wsConn1.WriteJSON(live.Envelope{
		Version:   live.ProtocolVersion,
		Type:      "mount",
		ID:        compID1,
		Component: "workspace-editor",
		Snapshot:  snap1,
	}); err != nil {
		_ = wsConn1.Close()
		t.Fatalf("wsConn1 mount: %v", err)
	}
	var mountAck1 live.Envelope
	if err := wsConn1.ReadJSON(&mountAck1); err != nil || mountAck1.Status != "mounted" {
		_ = wsConn1.Close()
		t.Fatalf("expected mounted ack on wsConn1, got %+v (err=%v)", mountAck1, err)
	}
	if err := wsConn1.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID1,
		Action:   "Save",
		ActionID: "live-ws-commit-drop-before-ack-1",
		Revision: 1,
		Params: map[string]any{
			"title":            "Durable Live WS Committed Title",
			"status":           "published",
			"severity":         "high",
			"summary":          "Saved once before simulated socket drop.",
			"expected_version": "1",
		},
	}); err != nil {
		_ = wsConn1.Close()
		t.Fatalf("wsConn1.WriteJSON action: %v", err)
	}
	// Connection MUST drop before ACK for live-ws-commit-drop-before-ack-1 because AfterActionCommit returned false
	for {
		var droppedRead live.Envelope
		if err := wsConn1.ReadJSON(&droppedRead); err != nil {
			break
		}
		if droppedRead.ActionID == "live-ws-commit-drop-before-ack-1" {
			_ = wsConn1.Close()
			t.Fatalf("expected WebSocket drop before ACK when AfterActionCommit=false, but got: %+v", droppedRead)
		}
	}
	_ = wsConn1.Close()
	h1.App.LiveEngine.SetAfterActionCommit(nil)

	var durableActionID string
	if nodeEnabled {
		tiersRes := runNodeLiveConformancePhase(t, "--server-url", h1.Server.URL, "--phase", "hydration-tiers-isolation")
		if tiersRes.CommittedVersion != 4 || tiersRes.DurableActionID == "" {
			t.Fatalf("unexpected Node hydration-tiers-isolation result: %+v", tiersRes)
		}
		durableActionID = tiersRes.DurableActionID
	} else {
		// Execute equivalent pure-Go HTTP conformance flow for Tiers A/E, cross-profile isolation, logout & durable action!
		ericsonCookie1, _ := loginConformanceCookieClient(t, h1, "ericson@rawgo.local", "CorrectHorseBatteryStaple!99")
		ericsonCookie2, _ := loginConformanceCookieClient(t, h1, "ericson@rawgo.local", "CorrectHorseBatteryStaple!99")
		bobCookie, _ := loginConformanceCookieClient(t, h1, "bob@rawgo.local", "BobSeparateProfilePassword!88")

		doJSON := func(method, path, cookie string, body any) (int, map[string]any, http.Header) {
			var rdr io.Reader
			if body != nil {
				b, _ := json.Marshal(body)
				rdr = bytes.NewReader(b)
			}
			req, _ := http.NewRequest(method, h1.Server.URL+path, rdr)
			req.Header.Set("Origin", h1.Server.URL)
			req.Header.Set("X-Requested-With", "XMLHttpRequest")
			if body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			if cookie != "" {
				req.Header.Set("Cookie", cookie)
			}
			requesttest.AddCSRF(t, h1.App.CSRF, req)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			var out map[string]any
			_ = json.Unmarshal(raw, &out)
			return resp.StatusCode, out, resp.Header
		}

		// Concurrent client advances Ericson rev 1 -> rev 2
		st, out, _ := doJSON(http.MethodPost, "/api/conformance/account/profile", ericsonCookie2, map[string]any{
			"name":             "Ericson Concurrent Rev2",
			"expected_version": 1,
		})
		if st != http.StatusOK || int(out["version"].(float64)) != 2 {
			t.Fatalf("expected rev 2 commit, got status=%d body=%+v", st, out)
		}

		// Stale expected_version: 1 returns 409 Conflict (Tier E)
		stConflict, outConflict, _ := doJSON(http.MethodPost, "/api/conformance/account/profile", ericsonCookie1, map[string]any{
			"name":             "Ericson W.",
			"expected_version": 1,
		})
		if stConflict != http.StatusConflict || outConflict["code"] != "VERSION_CONFLICT" {
			t.Fatalf("expected 409 VERSION_CONFLICT, got status=%d body=%+v", stConflict, outConflict)
		}

		// Re-submit against rev 2 -> committed rev 3
		st3, out3, _ := doJSON(http.MethodPost, "/api/conformance/account/profile", ericsonCookie1, map[string]any{
			"name":             "Ericson W.",
			"expected_version": 2,
		})
		if st3 != http.StatusOK || int(out3["version"].(float64)) != 3 {
			t.Fatalf("expected rev 3 commit, got status=%d body=%+v", st3, out3)
		}

		// Cross-profile isolation: Bob rejected (403) on Ericson's private endpoint & user:<id> Live room
		if stPriv, _, _ := doJSON(http.MethodGet, "/api/conformance/account/private?owner="+h1.EricsonID, bobCookie, nil); stPriv != http.StatusForbidden {
			t.Fatalf("expected 403 for Bob accessing Ericson private data, got %d", stPriv)
		}
		if stRoom, _, _ := doJSON(http.MethodGet, "/api/conformance/live/room-check?room=user:"+h1.EricsonID, bobCookie, nil); stRoom != http.StatusForbidden {
			t.Fatalf("expected 403 for Bob accessing Ericson private Live room, got %d", stRoom)
		}

		// Durable action commit (rev 3 -> rev 4, +500 minor units -> 125599)
		durableActionID = "act-durable-commit-before-restart-1"
		stDur, outDur, _ := doJSON(http.MethodPost, "/api/conformance/account/durable-action", ericsonCookie1, map[string]any{
			"action_id":   durableActionID,
			"delta_minor": 500,
		})
		if stDur != http.StatusOK || outDur["replayed"] != false || outDur["balance_minor"] != "125599" {
			t.Fatalf("expected initial durable commit 125599, got status=%d body=%+v", stDur, outDur)
		}

		// Logout all_devices: true revokes BOTH ericsonCookie1 and ericsonCookie2!
		stLogout, _, _ := doJSON(http.MethodPost, "/auth/logout", ericsonCookie1, map[string]any{"all_devices": true})
		if stLogout != http.StatusOK {
			t.Fatalf("POST /auth/logout failed with %d", stLogout)
		}
		if stReplay1, _, _ := doJSON(http.MethodGet, "/api/conformance/session-check", ericsonCookie1, nil); stReplay1 != http.StatusUnauthorized {
			t.Fatalf("expected 401 for replayed cookie after logout, got %d", stReplay1)
		}
		if stReplay2, _, _ := doJSON(http.MethodGet, "/api/conformance/session-check", ericsonCookie2, nil); stReplay2 != http.StatusUnauthorized {
			t.Fatalf("expected 401 for other device session after all_devices logout, got %d", stReplay2)
		}
	}

	// =========================================================================
	// 5. Server Shutdown & Restart Over Same TempDir SQLite + MVCLiveStore -> Durable Deduplication Proof
	// =========================================================================
	h1.CloseAll(t)
	h1Closed = true

	h2 := startConformanceServer(t, viewsDir, dataDir, sqlitePath)
	defer h2.CloseAll(t)

	// 5A. Verify pure-Go SQLite committed state survived full server shutdown & restart
	rowAfterRestart, err := h2.ReadRow("ericson@rawgo.local")
	if err != nil {
		t.Fatalf("ReadRow on restarted app2: %v", err)
	}
	if rowAfterRestart.DisplayName != "Ericson W." || rowAfterRestart.Version != 4 || rowAfterRestart.BalanceMinor != 125599 || rowAfterRestart.LedgerSeq != conformanceExactUnsafeInt64 {
		t.Fatalf("unexpected durable SQLite row after server restart: %+v", rowAfterRestart)
	}

	// 5B. Verify Live workspace-editor action committed before pre-ACK disconnect survived restart in MVCLiveStore
	// AND retrying the same action_id ("live-ws-commit-drop-before-ack-1") on app2 is deduplicated without double-saving!
	docAfterRestart, foundDoc, err := h2.App.LiveStore.LoadDocument(context.Background(), "default", "doc-conformance-durable-1")
	if err != nil || !foundDoc {
		t.Fatalf("expected workspace-editor document persisted in MVCLiveStore across restart: found=%v err=%v", foundDoc, err)
	}
	if docAfterRestart.Title != "Durable Live WS Committed Title" || docAfterRestart.SaveCount != 1 {
		t.Fatalf("unexpected persisted Live document after restart: %+v", docAfterRestart)
	}

	restartedCookie, _ := loginConformanceCookieClient(t, h2, "ericson@rawgo.local", "CorrectHorseBatteryStaple!99")
	compID2, snap2 := loadWorkspaceMount(h2.Server.URL, restartedCookie)
	wsURL2 := "ws" + strings.TrimPrefix(h2.Server.URL, "http") + "/_live"
	wsConn2, err := live.DialWebSocketWithOptions(wsURL2, live.DialWebSocketOptions{
		Headers: http.Header{
			"Origin":      []string{h2.Server.URL},
			"Cookie":      []string{restartedCookie},
			"X-Tenant-ID": []string{"default"},
		},
		ReadTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocketWithOptions /_live on restarted app2: %v", err)
	}
	defer wsConn2.Close()
	if err := wsConn2.WriteJSON(live.Envelope{
		Version:   live.ProtocolVersion,
		Type:      "mount",
		ID:        compID2,
		Component: "workspace-editor",
		Snapshot:  snap2,
	}); err != nil {
		t.Fatalf("wsConn2 mount: %v", err)
	}
	var mountAck2 live.Envelope
	if err := wsConn2.ReadJSON(&mountAck2); err != nil || mountAck2.Status != "mounted" {
		t.Fatalf("expected mounted ack on wsConn2, got %+v (err=%v)", mountAck2, err)
	}
	if err := wsConn2.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID2,
		Action:   "Save",
		ActionID: "live-ws-commit-drop-before-ack-1",
		Revision: 1,
		Params: map[string]any{
			"title":            "Durable Live WS Committed Title",
			"status":           "published",
			"severity":         "high",
			"summary":          "Saved once before simulated socket drop.",
			"expected_version": "1",
		},
	}); err != nil {
		t.Fatalf("wsConn2 retry action: %v", err)
	}
	foundDedupAck := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var env live.Envelope
		if err := wsConn2.ReadJSON(&env); err != nil {
			t.Fatalf("wsConn2 ReadJSON waiting for deduplicated ack: %v", err)
		}
		if env.Type == "ack" && env.ActionID == "live-ws-commit-drop-before-ack-1" {
			if env.Status != "duplicate_ignored" {
				t.Fatalf("expected duplicate_ignored status on retried action_id across restart, got %+v", env)
			}
			foundDedupAck = true
			break
		}
	}
	if !foundDedupAck {
		t.Fatal("timed out waiting for deduplicated ACK on restarted app2")
	}
	docAfterRetry, _, _ := h2.App.LiveStore.LoadDocument(context.Background(), "default", "doc-conformance-durable-1")
	if docAfterRetry.SaveCount != 1 {
		t.Fatalf("expected SaveCount to remain 1 (no double-apply on action retry across restart), got %d", docAfterRetry.SaveCount)
	}

	// 5C. Verify SQLite durable action retry (and Node browser post-restart equivalence when Node is enabled)
	if nodeEnabled {
		restartRes := runNodeLiveConformancePhase(
			t,
			"--server-url", h2.Server.URL,
			"--phase", "post-restart",
			"--durable-action-id", durableActionID,
		)
		if !restartRes.Replayed || restartRes.Version != 4 {
			t.Fatalf("expected Node post-restart deduplicated replay at version 4, got %+v", restartRes)
		}
	} else {
		retryPayload, _ := json.Marshal(map[string]any{
			"action_id":   durableActionID,
			"delta_minor": 500,
		})
		retryReq, _ := http.NewRequest(http.MethodPost, h2.Server.URL+"/api/conformance/account/durable-action", bytes.NewReader(retryPayload))
		retryReq.Header.Set("Content-Type", "application/json")
		retryReq.Header.Set("Origin", h2.Server.URL)
		retryReq.Header.Set("X-Requested-With", "XMLHttpRequest")
		retryReq.Header.Set("Cookie", restartedCookie)
		requesttest.AddCSRF(t, h2.App.CSRF, retryReq)
		retryResp, err := http.DefaultClient.Do(retryReq)
		if err != nil {
			t.Fatalf("POST durable-action retry on app2: %v", err)
		}
		rawRetry, _ := io.ReadAll(retryResp.Body)
		_ = retryResp.Body.Close()
		var parsedRetry map[string]any
		_ = json.Unmarshal(rawRetry, &parsedRetry)
		if retryResp.StatusCode != http.StatusOK || parsedRetry["replayed"] != true || parsedRetry["balance_minor"] != "125599" || int(parsedRetry["version"].(float64)) != 4 {
			t.Fatalf("expected deduplicated post-restart response (replayed=true, version=4, balance=125599), got status=%d body=%s", retryResp.StatusCode, string(rawRetry))
		}
	}
}
