package live_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/live"
)

// ============================================================================
// Exosphere v0.8 Frontier 1 Test: CSS View Transitions & Shared-Element Attrs
// ============================================================================

type exosphereVTComp struct {
	live.ComponentBase `live:"-"`
	CardIndex          int `live:"cardIndex"`
}

func (c *exosphereVTComp) Name() string { return "exo-vt" }

func (c *exosphereVTComp) NextCard() {
	c.CardIndex++
	c.WithViewTransition("card-flip", "slide-inline")
}

func (c *exosphereVTComp) Render(ctx context.Context) (live.HTML, error) {
	return live.RenderTemplate("exo-vt", `<article aria-label="Transition Card" {{.VTAttr}}>
  <h3>Card #{{.Idx}}</h3>
  <div {{.SentinelAttr}}>Load More Sentinel</div>
</article>`, map[string]any{
		"Idx":          c.CardIndex,
		"VTAttr":       live.ViewTransitionAttrs(fmt.Sprintf("hero-card-%d", c.CardIndex)),
		"SentinelAttr": live.IntersectAttrs(live.IntersectSpec{Action: "NextCard", Once: true, RootMargin: "120px", Threshold: 0.25}),
	})
}

func TestExosphereFrontier1And3ViewTransitionsAndIntersectAttrs(t *testing.T) {
	eng := newHorizonTestEngine(t, nil)
	eng.Register("exo-vt", func() live.Component { return &exosphereVTComp{CardIndex: 1} })

	mux := http.NewServeMux()
	mux.Handle("/_live", eng)
	mux.Handle("/_live/", eng)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mounted, err := eng.Mount(req.Context(), rec, req, "exo-vt", "vt-1", nil)
	if err != nil {
		t.Fatalf("Mount failed: %v", err)
	}
	rawHTML := string(mounted.HTML)
	if strings.Contains(rawHTML, "ZgotmplZ") {
		t.Fatalf("unexpected ZgotmplZ in rendered HTML:\n%s", rawHTML)
	}
	for _, want := range []string{
		`style="view-transition-name:hero-card-1;"`,
		`data-live-intersect="NextCard"`,
		`data-live-intersect-once="true"`,
		`data-live-intersect-margin="120px"`,
	} {
		if !strings.Contains(rawHTML, want) {
			t.Fatalf("expected rendered HTML to contain %q, got:\n%s", want, rawHTML)
		}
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
		ID:        "vt-1",
		Component: "exo-vt",
		Snapshot:  mounted.Snapshot,
	})
	_ = readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.Status == "mounted"
	})

	_ = ws.WriteJSON(live.Envelope{
		Type:     "action",
		ID:       "vt-1",
		Action:   "NextCard",
		ActionID: "act-vt-1",
	})
	patch := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "patch" && env.ActionID == "act-vt-1"
	})
	if patch.Effects == nil || patch.Effects.ViewTransition == nil || patch.Effects.ViewTransition.Name != "card-flip" {
		t.Fatalf("expected ViewTransitionEffect in patch.Effects, got %+v", patch.Effects)
	}
}

// ============================================================================
// Exosphere v0.8 Frontier 2 Test: Server-Authoritative Undo / Redo Stack
// ============================================================================

func TestExosphereFrontier2LiveHistoryUndoRedoStack(t *testing.T) {
	hist := live.NewLiveHistory[string]("Initial Draft", "v1: Hello", 3)
	if hist.CanUndo() || hist.CanRedo() {
		t.Fatalf("expected empty undo/redo on fresh history")
	}

	hist.Push("Add World", "v2: Hello World")
	hist.Push("Add Exclamation", "v3: Hello World!")

	if !hist.CanUndo() {
		t.Fatalf("expected CanUndo=true after 2 pushes")
	}
	state, ok := hist.Undo()
	if !ok || state != "v2: Hello World" {
		t.Fatalf("expected Undo() -> 'v2: Hello World', got %q (ok=%v)", state, ok)
	}
	if !hist.CanRedo() {
		t.Fatalf("expected CanRedo=true after Undo()")
	}
	redoState, ok := hist.Redo()
	if !ok || redoState != "v3: Hello World!" {
		t.Fatalf("expected Redo() -> 'v3: Hello World!', got %q (ok=%v)", redoState, ok)
	}
}

// ============================================================================
// Exosphere v0.8 Frontier 4 Test: Multi-Tenant Render Payload Quota Policy
// ============================================================================

type bloatComp struct {
	live.ComponentBase `live:"-"`
	RepeatCount        int `live:"repeatCount"`
}

func (c *bloatComp) Name() string { return "exo-bloat" }

func (c *bloatComp) Inflate(count int) {
	c.RepeatCount = count
}

func (c *bloatComp) Render(ctx context.Context) (live.HTML, error) {
	return live.HTML(`<div>` + strings.Repeat("PAYLOAD-BLOCK-", c.RepeatCount) + `</div>`), nil
}

func TestExosphereFrontier4ComponentQuotaPolicyMaxPatchBytes(t *testing.T) {
	eng := newHorizonTestEngine(t, nil)
	eng.Register("exo-bloat", func() live.Component { return &bloatComp{RepeatCount: 1} })
	eng.SetQuotaPolicy(live.ComponentQuotaPolicy{
		Enabled:       true,
		MaxPatchBytes: 1024,
	})

	mux := http.NewServeMux()
	mux.Handle("/_live", eng)
	mux.Handle("/_live/", eng)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mounted, err := eng.Mount(req.Context(), rec, req, "exo-bloat", "bloat-1", nil)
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
		ID:        "bloat-1",
		Component: "exo-bloat",
		Snapshot:  mounted.Snapshot,
	})
	_ = readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.Status == "mounted"
	})

	// Request a render that exceeds MaxPatchBytes (200 * 14 = 2800 bytes > 1024 bytes)
	_ = ws.WriteJSON(live.Envelope{
		Type:     "action",
		ID:       "bloat-1",
		Action:   "Inflate",
		ActionID: "act-bloat-exceed",
		Params:   map[string]any{"value": 200},
	})
	ack := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.ActionID == "act-bloat-exceed"
	})
	if ack.Status != "error" || ack.ErrorCode != "payload_too_large" {
		t.Fatalf("expected payload_too_large error when exceeding ComponentQuotaPolicy, got %+v", ack)
	}
}
