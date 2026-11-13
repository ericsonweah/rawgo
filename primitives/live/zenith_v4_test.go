package live_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/live"
)

func TestZenithFrontier1CollaborativeCursorsAndDisconnectCleanup(t *testing.T) {
	eng := live.MustNewEngine(live.Config{
		Secret:           []byte("zenith-v4-cursor-secret-key-32b!!"),
		EncryptSnapshots: true,
		PrincipalExtractor: func(r *http.Request) live.Principal {
			uid := strings.TrimSpace(r.Header.Get("X-User"))
			return live.Principal{
				SessionID: "sess-" + uid,
				UserID:    uid,
				TenantID:  "acme",
			}
		},
		RoomAuthorizer: func(_ context.Context, p live.Principal, room string) error {
			if strings.HasPrefix(room, "doc:") && p.TenantID == "acme" {
				return nil
			}
			return live.NewPublicError("unauthorized cursor room")
		},
	})
	defer eng.Shutdown(context.Background())

	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()
	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://") + "/_live"

	dialUser := func(uid string) *live.WSConn {
		hdr := http.Header{}
		hdr.Set("Origin", srv.URL)
		hdr.Set("X-User", uid)
		conn, err := live.DialWebSocketWithOptions(wsURL, live.DialWebSocketOptions{
			Headers:      hdr,
			ReadTimeout:  2 * time.Second,
			WriteTimeout: 2 * time.Second,
		})
		if err != nil {
			t.Fatalf("DialWebSocket(%s): %v", uid, err)
		}
		return conn
	}

	wsAlice := dialUser("alice")
	defer wsAlice.Close()
	wsBob := dialUser("bob")
	defer wsBob.Close()

	// Both join room "doc:spec-1"
	for _, conn := range []*live.WSConn{wsAlice, wsBob} {
		if err := conn.WriteJSON(live.Envelope{
			Version: live.ProtocolVersion,
			Type:    "join",
			Room:    "doc:spec-1",
		}); err != nil {
			t.Fatalf("join room: %v", err)
		}
	}

	readUntil := func(conn *live.WSConn, pred func(live.Envelope) bool) live.Envelope {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			var env live.Envelope
			if err := conn.ReadJSON(&env); err != nil {
				t.Fatalf("ReadJSON: %v", err)
			}
			if pred(env) {
				return env
			}
		}
		t.Fatalf("timeout waiting for envelope")
		return live.Envelope{}
	}

	_ = readUntil(wsAlice, func(e live.Envelope) bool { return e.Type == "ack" && e.Status == "joined" })
	_ = readUntil(wsBob, func(e live.Envelope) bool { return e.Type == "ack" && e.Status == "joined" })

	// Alice sends cursor_move on field "summary" at selection [12:28], typing=true
	if err := wsAlice.WriteJSON(live.Envelope{
		Version: live.ProtocolVersion,
		Type:    "cursor_move",
		Room:    "doc:spec-1",
		ID:      "editor-spec-1",
		Params: map[string]any{
			"field":          "summary",
			"selectionStart": 12,
			"selectionEnd":   28,
			"typing":         true,
		},
		Meta: map[string]string{"displayName": "Alice Chen"},
	}); err != nil {
		t.Fatalf("Alice cursor_move: %v", err)
	}

	// Bob receives cursor_diff broadcast with Alice's caret & color
	bobDiff := readUntil(wsBob, func(e live.Envelope) bool {
		return e.Type == "cursor_diff" && e.Cursor != nil && e.Cursor.Updated != nil && e.Cursor.Updated.UserID == "alice"
	})
	if bobDiff.Cursor.Updated.Field != "summary" || bobDiff.Cursor.Updated.SelectionStart != 12 || bobDiff.Cursor.Updated.SelectionEnd != 28 || !bobDiff.Cursor.Updated.Typing {
		t.Fatalf("unexpected cursor diff received by Bob: %+v", bobDiff.Cursor.Updated)
	}
	if bobDiff.Cursor.Updated.Color == "" {
		t.Fatalf("expected deterministic collaborator color assigned to Alice")
	}

	// Disconnect Alice and verify Bob receives cursor_diff removing Alice's cursor automatically
	_ = wsAlice.Close()
	removeDiff := readUntil(wsBob, func(e live.Envelope) bool {
		return e.Type == "cursor_diff" && e.Cursor != nil && e.Cursor.Removed != ""
	})
	if len(removeDiff.Cursor.Cursors) != 0 {
		t.Fatalf("expected 0 remaining cursors after Alice disconnected, got %+v", removeDiff.Cursor.Cursors)
	}
}

type zenithNavComponent struct {
	live.ComponentBase `live:"-"`
	Filter             string `live:"filter"`
}

func (z *zenithNavComponent) Name() string { return "zenith-nav" }

func (z *zenithNavComponent) ApplyFilter(f string) {
	z.Filter = f
	z.PatchURL("/zenith?filter="+f, false)
}

func (z *zenithNavComponent) Render(_ context.Context) (live.HTML, error) {
	opt := live.OptimisticAttrs(live.OptimisticSpec{
		TargetSelector: "#zenith-status",
		Text:           "Applying filter...",
		AddClass:       "is-optimistic",
	})
	return live.RenderTemplate("zenith-nav", `<section aria-labelledby="z-title">
  <h2 id="z-title">Zenith Nav</h2>
  <p id="zenith-status">Active: {{.Filter}}</p>
  <label for="z-filter-input">Filter</label>
  <input id="z-filter-input" name="filter" type="text" value="{{.Filter}}">
  <button type="button" live:click="ApplyFilter('active')" {{.Opt}}>Filter Active</button>
</section>`, map[string]any{
		"Filter": z.Filter,
		"Opt":    opt,
	})
}

func TestZenithFrontier2And3OptimisticAttrsAndLiveNavigate(t *testing.T) {
	eng := live.MustNewEngine(live.Config{
		Secret:           []byte("zenith-v4-nav-secret-key-32-bytes!"),
		EncryptSnapshots: true,
	})
	defer eng.Shutdown(context.Background())
	eng.Register("zenith-nav", func() live.Component { return &zenithNavComponent{Filter: "all"} })

	req := httptest.NewRequest(http.MethodGet, "/zenith", nil)
	req.Header.Set("X-RawGo-Live-Navigate", "1")
	if !live.IsLiveNavigateRequest(req) {
		t.Fatalf("expected IsLiveNavigateRequest to be true")
	}

	rec := httptest.NewRecorder()
	mounted, err := eng.Mount(req.Context(), rec, req, "zenith-nav", "z-nav-1", nil)
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if !strings.Contains(string(mounted.HTML), `data-live-optimistic=`) || !strings.Contains(string(mounted.HTML), `data-live-optimistic-text="Applying filter..."`) {
		t.Fatalf("expected OptimisticAttrs in rendered HTML, got %s", mounted.HTML)
	}

	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()
	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://") + "/_live"
	hdr := http.Header{}
	hdr.Set("Origin", srv.URL)
	for _, c := range rec.Result().Cookies() {
		hdr.Add("Cookie", c.Name+"="+c.Value)
	}
	ws, err := live.DialWebSocketWithOptions(wsURL, live.DialWebSocketOptions{Headers: hdr, ReadTimeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "z-nav-1", Component: "zenith-nav", Snapshot: mounted.Snapshot})
	var ack live.Envelope
	_ = ws.ReadJSON(&ack)

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: "z-nav-1", Action: "ApplyFilter", ActionID: "act-filter-1", Revision: 1, Params: map[string]any{"value": "active"}})
	var patch live.Envelope
	_ = ws.ReadJSON(&patch)
	if patch.Effects == nil || patch.Effects.PatchURL != "/zenith?filter=active" {
		t.Fatalf("expected PatchURL effect '/zenith?filter=active', got %+v", patch.Effects)
	}
}

func TestZenithFrontier4AutomatedWCAGA11yAuditAndEndpoint(t *testing.T) {
	// 1. Verify AuditComponentHTML catches unlabeled inputs, missing alt text, and unlabeled dialogs
	badHTML := `<section>
		<input type="text" name="unlabeled_field">
		<input id="inv-1" type="email" name="email" aria-invalid="true">
		<label for="inv-1">Email</label>
		<img src="/logo.png">
		<dialog id="d1"><p>No title</p></dialog>
	</section>`
	badReport := live.AuditComponentHTML("bad-comp", "bad", badHTML)
	if badReport.Passed || len(badReport.Violations) < 4 {
		t.Fatalf("expected >= 4 violations and Passed=false on inaccessible HTML, got %+v", badReport)
	}

	// 1b. Verify AuditComponentHTML ignores HTML5 raw-text <script>/<style> and <!-- comments -->
	rawTextDoc := `<!doctype html><html lang="en"><head><style>dialog { padding: 1rem; }</style></head><body>` +
		`<!-- <dialog><p>commented out</p></dialog> -->` +
		`<dialog id="ok-dlg" aria-labelledby="ok-title"><h2 id="ok-title">Confirm</h2></dialog>` +
		`<script>// Native <dialog> helper & <img> comment</script></body></html>`
	rawTextReport := live.AuditComponentHTML("doc-1", "full-doc", rawTextDoc)
	if !rawTextReport.Passed || rawTextReport.Score != 100 || len(rawTextReport.Violations) != 0 {
		t.Fatalf("expected raw-text <script>/<style>/comments to be ignored with 100/100 score, got %+v", rawTextReport)
	}

	// 2. Verify accessible component passes 100/100 via Engine.AuditComponent and GET /_live/a11y
	eng := live.MustNewEngine(live.Config{
		Secret:           []byte("zenith-v4-a11y-secret-key-32bytes"),
		EncryptSnapshots: true,
	})
	defer eng.Shutdown(context.Background())
	eng.Register("zenith-nav", func() live.Component { return &zenithNavComponent{Filter: "all"} })

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	if _, err := eng.Mount(req.Context(), rec, req, "zenith-nav", "a11y-comp-1", nil); err != nil {
		t.Fatalf("Mount: %v", err)
	}

	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/_live/a11y?componentId=a11y-comp-1")
	if err != nil {
		t.Fatalf("GET /_live/a11y: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /_live/a11y, got %d", resp.StatusCode)
	}
	var payload struct {
		OK     bool            `json:"ok"`
		Report live.A11yReport `json:"report"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode /_live/a11y: %v", err)
	}
	if !payload.OK || !payload.Report.Passed || payload.Report.Score != 100 || len(payload.Report.Violations) != 0 {
		t.Fatalf("expected 100/100 passing A11yReport for zenith-nav, got %+v", payload.Report)
	}
}
