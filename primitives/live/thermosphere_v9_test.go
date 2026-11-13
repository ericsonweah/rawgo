package live_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/live"
)

type thermosphereLabComp struct {
	live.ComponentBase `live:"-"`
	Pane               *live.SplitPane `live:"pane"`
	ModeScale          float64         `live:"modeScale"`
	Hits               int             `live:"hits"`
}

func newThermosphereLabComp() *thermosphereLabComp {
	return &thermosphereLabComp{
		Pane: live.NewSplitPane(live.SplitPaneSpec{
			ID:           "thermo-split",
			Label:        "Resize Koopman heatmap and telemetry inspector",
			Orientation:  "horizontal",
			InitialRatio: 55,
			MinRatio:     20,
			MaxRatio:     80,
		}),
		ModeScale: 1.0,
	}
}

func (c *thermosphereLabComp) Name() string { return "thermo-lab" }

func (c *thermosphereLabComp) ResizeSplitPane(params map[string]any) {
	if c.Pane == nil {
		c.Pane = live.NewSplitPane(live.SplitPaneSpec{ID: "thermo-split"})
	}
	if tog, ok := params["toggleCollapse"].(bool); ok && tog {
		c.Pane.ToggleCollapse()
		return
	}
	switch r := params["ratio"].(type) {
	case float64:
		c.Pane.SetRatio(r)
	case int:
		c.Pane.SetRatio(float64(r))
	}
}

func (c *thermosphereLabComp) BoostScale() {
	c.ModeScale += 0.5
}

func (c *thermosphereLabComp) FloodPulse() {
	c.Hits++
}

func (c *thermosphereLabComp) HeartbeatPing() {
	c.Hits++
}

func (c *thermosphereLabComp) Render(_ context.Context) (live.HTML, error) {
	if c.Pane == nil {
		c.Pane = live.NewSplitPane(live.SplitPaneSpec{ID: "thermo-split"})
	}
	hm := live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "thermo-heatmap",
		Title:       "Koopman Spectral Energy Matrix",
		Description: "2D spatiotemporal modal amplitude grid",
		Width:       280,
		Height:      150,
		Palette:     "viridis",
		RowLabels:   []string{"M1", "M2", "M3"},
		ColLabels:   []string{"T1", "T2", "T3", "T4"},
		Matrix: [][]float64{
			{0.10 * c.ModeScale, 0.45 * c.ModeScale, 0.80 * c.ModeScale, 0.35 * c.ModeScale},
			{0.55 * c.ModeScale, 0.95 * c.ModeScale, 0.60 * c.ModeScale, 0.25 * c.ModeScale},
			{0.20 * c.ModeScale, 0.30 * c.ModeScale, 0.70 * c.ModeScale, 0.90 * c.ModeScale},
		},
		ShowLegend: true,
	})

	reg := live.NewShortcutRegistry(
		live.ShortcutSpec{Key: "Mod+B", Action: "BoostScale", Description: "Boost modal amplitude scale", PreventDefault: true},
		live.ShortcutSpec{Key: "Alt+P", Action: "FloodPulse", Description: "Trigger telemetry pulse"},
	)

	rightHTML, err := live.RenderTemplate("thermo-right", `<div data-hits="{{.Hits}}">
  <button type="button" live:click="BoostScale" {{.BoostShortcut}} {{.DebounceAttr}}>Boost Scale ({{.Scale}})</button>
  <button type="button" live:click="FloodPulse" {{.ThrottleAttr}}>Pulse ({{.Hits}})</button>
  {{.Legend}}
</div>`, map[string]any{
		"Hits":          c.Hits,
		"Scale":         c.ModeScale,
		"BoostShortcut": live.ShortcutAttrs(live.ShortcutSpec{Key: "Mod+B", Action: "BoostScale", PreventDefault: true}),
		"DebounceAttr":  live.DebounceAttrs(180),
		"ThrottleAttr":  live.ThrottleAttrs(250),
		"Legend":        reg.RenderLegendHTML("thermo-shortcuts"),
	})
	if err != nil {
		return "", err
	}

	return c.Pane.RenderSplitPaneHTML("ResizeSplitPane", hm, rightHTML), nil
}

func TestThermosphereFrontier1To3HeatmapSplitPaneAndShortcuts(t *testing.T) {
	eng := newHorizonTestEngine(t, nil)
	eng.Register("thermo-lab", func() live.Component { return newThermosphereLabComp() })

	mux := http.NewServeMux()
	mux.Handle("/_live", eng)
	mux.Handle("/_live/", eng)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mounted, err := eng.Mount(req.Context(), rec, req, "thermo-lab", "thermo-1", nil)
	if err != nil {
		t.Fatalf("Mount failed: %v", err)
	}
	rawHTML := string(mounted.HTML)
	if strings.Contains(rawHTML, "ZgotmplZ") {
		t.Fatalf("unexpected ZgotmplZ in rendered HTML:\n%s", rawHTML)
	}

	for _, want := range []string{
		`data-live-chart="heatmap"`,
		`role="img"`,
		`data-live-key="thermo-heatmap-cell-0-0"`,
		`data-live-key="thermo-heatmap-leg-0"`,
		`role="separator"`,
		`aria-orientation="vertical"`,
		`aria-valuenow="55"`,
		`aria-valuemin="20"`,
		`aria-valuemax="80"`,
		`min-inline-size:24px;min-block-size:24px;touch-action:pan-y;`,
		`aria-keyshortcuts="Control+B Meta+B"`,
		`data-live-shortcut="Mod+B"`,
		`data-live-shortcut-action="BoostScale"`,
		`data-live-debounce="180"`,
		`data-live-throttle="250"`,
		`data-live-shortcut-legend="true"`,
	} {
		if !strings.Contains(rawHTML, want) {
			t.Fatalf("expected rendered HTML to contain %q, got:\n%s", want, rawHTML)
		}
	}

	a11y := live.AuditComponentHTML("thermo-1", "thermo-lab", rawHTML)
	if !a11y.Passed || a11y.Score < 100 {
		t.Fatalf("expected WCAG 2.2 AA audit score=100, got %+v", a11y)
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
		ID:        "thermo-1",
		Component: "thermo-lab",
		Snapshot:  mounted.Snapshot,
	})
	_ = readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.Status == "mounted"
	})

	// Resize split pane to 70% over WebSocket
	_ = ws.WriteJSON(live.Envelope{
		Type:     "action",
		ID:       "thermo-1",
		Action:   "ResizeSplitPane",
		ActionID: "act-split-70",
		Params:   map[string]any{"ratio": 70},
	})
	patch70 := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "patch" && env.ActionID == "act-split-70"
	})
	if !strings.Contains(patch70.HTML, `aria-valuenow="70"`) {
		t.Fatalf("expected split pane aria-valuenow=70 after resize, got:\n%s", patch70.HTML)
	}

	// Toggle collapse on split pane
	_ = ws.WriteJSON(live.Envelope{
		Type:     "action",
		ID:       "thermo-1",
		Action:   "ResizeSplitPane",
		ActionID: "act-split-collapse",
		Params:   map[string]any{"toggleCollapse": true},
	})
	patchCol := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "patch" && env.ActionID == "act-split-collapse"
	})
	if !strings.Contains(patchCol.HTML, `id="thermo-split-secondary" data-live-key="thermo-split-secondary" hidden`) {
		t.Fatalf("expected secondary pane hidden when collapsed, got:\n%s", patchCol.HTML)
	}
}

func TestThermosphereFrontier4PerActionRateWindowFloodGuard(t *testing.T) {
	var nowUnixNano atomic.Int64
	baseNow := time.Date(2026, 11, 10, 15, 0, 0, 0, time.UTC)
	nowUnixNano.Store(baseNow.UnixNano())

	eng, err := live.NewEngine(live.Config{
		Secret:          []byte("thermosphere-v9-action-rate-key!"),
		RateLimitPerSec: 1000,
		RateLimitBurst:  1000,
		Now: func() time.Time {
			return time.Unix(0, nowUnixNano.Load()).UTC()
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Shutdown(context.Background())

	eng.Register("thermo-lab", func() live.Component { return newThermosphereLabComp() })
	eng.SetActionRatePolicy(live.ActionRatePolicy{
		Enabled:       true,
		Window:        2 * time.Second,
		MaxActions:    2,
		ExemptActions: []string{"HeartbeatPing"},
	})

	mux := http.NewServeMux()
	mux.Handle("/_live", eng)
	mux.Handle("/_live/", eng)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mounted, err := eng.Mount(req.Context(), rec, req, "thermo-lab", "thermo-rate-1", nil)
	if err != nil {
		t.Fatalf("Mount: %v", err)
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
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{
		Type:      "mount",
		ID:        "thermo-rate-1",
		Component: "thermo-lab",
		Snapshot:  mounted.Snapshot,
	})
	_ = readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.Status == "mounted"
	})

	// 1st and 2nd FloodPulse within 2s window succeed
	for i := 1; i <= 2; i++ {
		actID := "pulse-ok-" + string(rune('0'+i))
		_ = ws.WriteJSON(live.Envelope{
			Type:     "action",
			ID:       "thermo-rate-1",
			Action:   "FloodPulse",
			ActionID: actID,
		})
		ack := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
			return env.Type == "ack" && env.ActionID == actID
		})
		if ack.Status != "ok" {
			t.Fatalf("expected pulse #%d ok, got %+v", i, ack)
		}
	}

	// 3rd FloodPulse within 2s window -> rate_limited!
	_ = ws.WriteJSON(live.Envelope{
		Type:     "action",
		ID:       "thermo-rate-1",
		Action:   "FloodPulse",
		ActionID: "pulse-blocked-3",
	})
	blockedAck := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.ActionID == "pulse-blocked-3"
	})
	if blockedAck.Status != "error" || blockedAck.ErrorCode != "rate_limited" {
		t.Fatalf("expected 3rd FloodPulse in window to fail with rate_limited, got %+v", blockedAck)
	}

	// Exempt action ("HeartbeatPing") still succeeds immediately even while FloodPulse is throttled!
	_ = ws.WriteJSON(live.Envelope{
		Type:     "action",
		ID:       "thermo-rate-1",
		Action:   "HeartbeatPing",
		ActionID: "ping-exempt-1",
	})
	exemptAck := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.ActionID == "ping-exempt-1"
	})
	if exemptAck.Status != "ok" {
		t.Fatalf("expected exempt HeartbeatPing to succeed, got %+v", exemptAck)
	}

	// Advance clock past the 2s sliding window -> FloodPulse succeeds again!
	nowUnixNano.Store(baseNow.Add(2500 * time.Millisecond).UnixNano())
	eng.Sweep()
	_ = ws.WriteJSON(live.Envelope{
		Type:     "action",
		ID:       "thermo-rate-1",
		Action:   "FloodPulse",
		ActionID: "pulse-after-window",
	})
	afterAck := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.ActionID == "pulse-after-window"
	})
	if afterAck.Status != "ok" {
		t.Fatalf("expected FloodPulse after sliding window expiry to succeed, got %+v", afterAck)
	}
}
