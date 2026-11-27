package live_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/live"
)

func newHorizonTestEngine(t *testing.T, fn func(cfg *live.Config)) *live.Engine {
	t.Helper()
	cfg := live.Config{
		Secret:           []byte("horizon-v6-test-secret-key-32b!!"),
		EncryptSnapshots: true,
	}
	if fn != nil {
		fn(&cfg)
	}
	eng := live.MustNewEngine(cfg)
	t.Cleanup(func() {
		_ = eng.Shutdown(context.Background())
	})
	return eng
}

func readHorizonWSUntil(t *testing.T, ws *live.WSConn, match func(live.Envelope) bool) live.Envelope {
	t.Helper()
	for i := 0; i < 16; i++ {
		var env live.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			t.Fatalf("ReadJSON failed: %v", err)
		}
		if match(env) {
			return env
		}
	}
	t.Fatalf("did not receive matching WebSocket envelope within 16 frames")
	return live.Envelope{}
}

// ============================================================================
// Horizon v0.6 Frontier 1 Test: 100,000-Row Server-Driven Virtualized Viewport
// ============================================================================

func TestHorizonFrontier1VirtualViewport100kRows(t *testing.T) {
	const totalRows = 100_000
	const rowHeight = 36
	const visibleRows = 10
	const overscanRows = 3

	vp := live.NewLiveVirtualViewport[string](totalRows, rowHeight, visibleRows, overscanRows, func(start, count int) []string {
		out := make([]string, count)
		for i := 0; i < count; i++ {
			out[i] = fmt.Sprintf("EventRow-%06d", start+i+1)
		}
		return out
	})

	// Scroll to row 50,000 (0-based)
	slice := vp.ComputeSlice(50_000)
	if slice.TotalRows != totalRows {
		t.Fatalf("expected TotalRows=%d, got %d", totalRows, slice.TotalRows)
	}
	if slice.StartIndex != 49_997 || slice.EndIndex != 50_013 {
		t.Fatalf("unexpected window [%d, %d)", slice.StartIndex, slice.EndIndex)
	}
	expectedCount := visibleRows + 2*overscanRows // 16 rows
	if len(slice.Items) != expectedCount {
		t.Fatalf("expected %d materialized items, got %d", expectedCount, len(slice.Items))
	}
	if slice.TopSpacerPx+len(slice.Items)*rowHeight+slice.BottomSpacerPx != slice.TotalHeightPx {
		t.Fatalf("spacer geometry mismatch: top=%d + rows=%d + bottom=%d != total=%d",
			slice.TopSpacerPx, len(slice.Items)*rowHeight, slice.BottomSpacerPx, slice.TotalHeightPx)
	}

	gridHTML := vp.RenderGridHTML("audit-log-grid", "100k Audit Log Stream", 50_000, func(rowIdx int, item string) live.HTML {
		return live.HTML(fmt.Sprintf(`<span>#%d %s</span>`, rowIdx, live.Escape(item)))
	})
	raw := string(gridHTML)
	for _, want := range []string{
		`role="grid"`,
		`aria-rowcount="100000"`,
		`aria-rowindex="49998"`,
		`EventRow-050001`,
		`data-virtual-spacer="top"`,
		`data-virtual-spacer="bottom"`,
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("expected virtual grid HTML to contain %q, got:\n%s", want, raw)
		}
	}

	// Verify WCAG 2.2 AA audit score on the rendered virtualized grid
	report := live.AuditComponentHTML("grid-1", "virtual-grid", raw)
	if !report.Passed || report.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA score on virtualized grid, got score=%d violations=%+v", report.Score, report.Violations)
	}
}

// ============================================================================
// Horizon v0.6 Frontier 2 Test: Server-Authoritative Global Command Palette
// ============================================================================

func TestHorizonFrontier2CommandPaletteRBACAndSearch(t *testing.T) {
	var purgedBy string
	palette := live.NewLiveCommandPalette(
		live.CommandSpec{
			ID:       "nav.dashboard",
			Title:    "Go to Telemetry Dashboard",
			Category: "Navigation",
			Shortcut: "G D",
			Keywords: []string{"home", "metrics", "overview"},
		},
		live.CommandSpec{
			ID:           "ops.purge_cache",
			Title:        "Purge Edge Cache Cluster",
			Category:     "Operations",
			Shortcut:     "Mod+Shift+P",
			Keywords:     []string{"flush", "invalidate", "cdn"},
			RequiredRole: "ops",
			Handler: func(ctx context.Context, p live.Principal) error {
				purgedBy = p.UserID
				return nil
			},
		},
	)

	viewer := live.Principal{UserID: "usr-viewer", Roles: []string{"viewer"}}
	opsAdmin := live.Principal{UserID: "usr-ops", Roles: []string{"ops"}}

	// Viewer should only see public commands, never the "ops"-restricted command
	viewerCmds := palette.Search("", viewer)
	if len(viewerCmds) != 1 || viewerCmds[0].ID != "nav.dashboard" {
		t.Fatalf("expected viewer to see only nav.dashboard, got %+v", viewerCmds)
	}

	// Viewer attempting to execute restricted command directly must be rejected with ErrUnauthorizedAction
	if _, err := palette.Execute(context.Background(), "ops.purge_cache", viewer); err == nil {
		t.Fatalf("expected unauthorized error when viewer executes ops.purge_cache")
	}

	// Ops principal searching by keyword "invalidate" finds ops.purge_cache and executes it
	opsMatches := palette.Search("invalidate", opsAdmin)
	if len(opsMatches) != 1 || opsMatches[0].ID != "ops.purge_cache" {
		t.Fatalf("expected ops search for 'invalidate' to match ops.purge_cache, got %+v", opsMatches)
	}
	if _, err := palette.Execute(context.Background(), "ops.purge_cache", opsAdmin); err != nil {
		t.Fatalf("unexpected error executing ops.purge_cache as ops: %v", err)
	}
	if purgedBy != "usr-ops" {
		t.Fatalf("expected command handler to record purgedBy='usr-ops', got %q", purgedBy)
	}
}

// ============================================================================
// Horizon v0.6 Frontier 3 Test: Cryptographically Signed Ephemeral Downloads
// ============================================================================

type horizonExportComp struct {
	live.ComponentBase `live:"-"`
	ExportCount        int `json:"exportCount"`
}

func (c *horizonExportComp) Name() string { return "horizon-export" }

func (c *horizonExportComp) ExportCSV(ctx context.Context) error {
	c.ExportCount++
	csvBytes := []byte("id,component,status\n1,skyline-deck,healthy\n2,horizon-grid,optimal\n")
	c.TriggerDownload("horizon-report.csv", "text/csv; charset=utf-8", csvBytes)
	return nil
}

func (c *horizonExportComp) Render(ctx context.Context) (live.HTML, error) {
	return live.HTML(fmt.Sprintf(
		`<section aria-label="Export Panel"><button type="button" live:click="ExportCSV">Export (%d)</button></section>`,
		c.ExportCount,
	)), nil
}

func TestHorizonFrontier3SignedDownloadTokenAndEndpoint(t *testing.T) {
	eng := newHorizonTestEngine(t, func(cfg *live.Config) {
		cfg.PrincipalExtractor = func(r *http.Request) live.Principal {
			uid := r.Header.Get("X-Test-User")
			if uid == "" {
				uid = "user-alpha"
			}
			return live.Principal{
				UserID:    uid,
				SessionID: "sess-" + uid,
			}
		}
	})
	eng.Register("horizon-export", func() live.Component { return &horizonExportComp{} })

	mux := http.NewServeMux()
	mux.Handle("/_live", eng)
	mux.Handle("/_live/", eng)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Test-User", "user-alpha")
	rec := httptest.NewRecorder()
	mounted, err := eng.Mount(req.Context(), rec, req, "horizon-export", "exp-1", nil)
	if err != nil {
		t.Fatalf("Mount failed: %v", err)
	}

	ws, err := live.DialWebSocketWithOptions("ws"+strings.TrimPrefix(srv.URL, "http")+"/_live", live.DialWebSocketOptions{
		Headers: http.Header{
			"Origin":      []string{srv.URL},
			"X-Test-User": []string{"user-alpha"},
		},
		ReadTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocket failed: %v", err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{
		Type:      "mount",
		ID:        "exp-1",
		Component: "horizon-export",
		Snapshot:  mounted.Snapshot,
	})
	_ = readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.Status == "mounted"
	})

	_ = ws.WriteJSON(live.Envelope{
		Type:     "action",
		ID:       "exp-1",
		Action:   "ExportCSV",
		ActionID: "act-dl-1",
	})
	patch := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "patch" && env.ActionID == "act-dl-1"
	})
	if patch.Effects == nil || len(patch.Effects.Downloads) != 1 {
		t.Fatalf("expected 1 DownloadEffect in patch.Effects, got %+v", patch.Effects)
	}
	dl := patch.Effects.Downloads[0]
	if dl.Filename != "horizon-report.csv" || !strings.HasPrefix(dl.URL, "/_live/download?token=") {
		t.Fatalf("unexpected DownloadEffect: %+v", dl)
	}

	// 1. Authorized user downloads the signed URL
	dlReq, _ := http.NewRequest(http.MethodGet, srv.URL+dl.URL, nil)
	dlReq.Header.Set("X-Test-User", "user-alpha")
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil {
		t.Fatalf("GET download failed: %v", err)
	}
	defer dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for valid download token, got %d", dlResp.StatusCode)
	}
	bodyBytes, _ := io.ReadAll(dlResp.Body)
	if !strings.Contains(string(bodyBytes), "skyline-deck,healthy") {
		t.Fatalf("unexpected downloaded CSV content: %s", string(bodyBytes))
	}

	// 2. Different user attempting to use user-alpha's token is rejected (403 Forbidden)
	otherReq, _ := http.NewRequest(http.MethodGet, srv.URL+dl.URL, nil)
	otherReq.Header.Set("X-Test-User", "user-intruder")
	otherResp, err := http.DefaultClient.Do(otherReq)
	if err != nil {
		t.Fatalf("GET download (intruder) failed: %v", err)
	}
	defer otherResp.Body.Close()
	if otherResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for cross-user download token, got %d", otherResp.StatusCode)
	}
}

// ============================================================================
// Horizon v0.6 Frontier 4 Test: Deterministic Chaos & Fault-Injection Policy
// ============================================================================

func TestHorizonFrontier4DeterministicChaosPolicy(t *testing.T) {
	eng := newHorizonTestEngine(t, nil)
	eng.Register("horizon-export", func() live.Component { return &horizonExportComp{} })

	mux := http.NewServeMux()
	mux.Handle("/_live", eng)
	mux.Handle("/_live/", eng)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mounted, err := eng.Mount(req.Context(), rec, req, "horizon-export", "chaos-1", nil)
	if err != nil {
		t.Fatalf("Mount failed: %v", err)
	}

	headers := http.Header{"Origin": []string{srv.URL}}
	if setCookie := rec.Header().Get("Set-Cookie"); setCookie != "" {
		headers.Set("Cookie", setCookie)
	}
	ws, err := live.DialWebSocketWithOptions("ws"+strings.TrimPrefix(srv.URL, "http")+"/_live", live.DialWebSocketOptions{
		Headers:     headers,
		ReadTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocket failed: %v", err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{
		Type:      "mount",
		ID:        "chaos-1",
		Component: "horizon-export",
		Snapshot:  mounted.Snapshot,
	})
	_ = readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.Status == "mounted"
	})

	// Configure ChaosPolicy to force a revision_conflict on ExportCSV
	eng.SetChaosPolicy(live.ChaosPolicy{
		Enabled:               true,
		ActionLatency:         5 * time.Millisecond,
		ForceConflictOnAction: "ExportCSV",
	})

	_ = ws.WriteJSON(live.Envelope{
		Type:     "action",
		ID:       "chaos-1",
		Action:   "ExportCSV",
		ActionID: "act-chaos-conflict",
	})
	conflictAck := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.ActionID == "act-chaos-conflict"
	})
	if conflictAck.Status != "error" || conflictAck.ErrorCode != "revision_conflict" {
		b, _ := json.Marshal(conflictAck)
		t.Fatalf("expected forced revision_conflict ack under ChaosPolicy, got %s", string(b))
	}

	// Disable ChaosPolicy and verify normal action execution resumes immediately
	eng.SetChaosPolicy(live.ChaosPolicy{Enabled: false})
	_ = ws.WriteJSON(live.Envelope{
		Type:     "action",
		ID:       "chaos-1",
		Action:   "ExportCSV",
		ActionID: "act-chaos-recovered",
	})
	okAck := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.ActionID == "act-chaos-recovered"
	})
	if okAck.Status != "ok" {
		t.Fatalf("expected status='ok' after disabling ChaosPolicy, got %+v", okAck)
	}
}
