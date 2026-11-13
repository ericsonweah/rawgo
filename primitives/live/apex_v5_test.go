package live_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/live"
)

type apexWizardState struct {
	ClusterName string
	Region      string
	Replicas    int
}

type apexWizardComponent struct {
	live.ComponentBase `live:"-"`
	StepIdx            int              `live:"stepIdx"`
	ClusterName        string           `live:"clusterName"`
	Region             string           `live:"region"`
	Replicas           int              `live:"replicas"`
	DrawerOpen         bool             `live:"drawerOpen"`
	wizard             *live.LiveWizard[apexWizardState]
}

func newApexWizardComponent() *apexWizardComponent {
	c := &apexWizardComponent{
		Region:   "us-east-1",
		Replicas: 3,
	}
	c.wizard = live.NewLiveWizard[apexWizardState](
		live.WizardStepSpec[apexWizardState]{
			ID:          "identity",
			Title:       "Cluster Identity",
			Description: "Name the target cluster.",
			Validate: func(_ context.Context, st *apexWizardState, bag *live.ErrorBag) error {
				if len(strings.TrimSpace(st.ClusterName)) < 3 {
					bag.Add("clusterName", "Cluster name must be at least 3 characters.")
					return live.NewPublicError("Invalid cluster identity.")
				}
				return nil
			},
		},
		live.WizardStepSpec[apexWizardState]{
			ID:          "topology",
			Title:       "Topology & Replicas",
			Description: "Choose region and replica factor.",
			Validate: func(_ context.Context, st *apexWizardState, bag *live.ErrorBag) error {
				if st.Replicas < 1 || st.Replicas > 9 {
					bag.Add("replicas", "Replicas must be between 1 and 9.")
					return live.NewPublicError("Invalid replica count.")
				}
				return nil
			},
		},
		live.WizardStepSpec[apexWizardState]{
			ID:          "confirm",
			Title:       "Confirm Launch",
			Description: "Review and launch cluster.",
		},
	)
	return c
}

func (c *apexWizardComponent) Name() string { return "apex-wizard" }

func (c *apexWizardComponent) Hydrate(_ context.Context) error {
	c.wizard.SetCurrentIndex(c.StepIdx)
	return nil
}

func (c *apexWizardComponent) NextStep(ctx context.Context, params map[string]any) error {
	if v, ok := params["clusterName"].(string); ok {
		c.ClusterName = v
	}
	if v, ok := params["region"].(string); ok && v != "" {
		c.Region = v
	}
	if v, ok := params["replicas"].(float64); ok {
		c.Replicas = int(v)
	}
	st := apexWizardState{
		ClusterName: c.ClusterName,
		Region:      c.Region,
		Replicas:    c.Replicas,
	}
	err := c.wizard.Next(ctx, &st, c.Errors())
	c.StepIdx = c.wizard.CurrentIndex()
	if err != nil {
		return err
	}
	return nil
}

func (c *apexWizardComponent) PrevStep() {
	c.wizard.Prev()
	c.StepIdx = c.wizard.CurrentIndex()
}

func (c *apexWizardComponent) OpenTeleportDrawer() {
	c.DrawerOpen = true
	c.Teleport("#portal-root", "wizard-summary-drawer", live.HTML(fmt.Sprintf(
		`<aside data-testid="teleported-drawer"><strong>Summary Portal:</strong> %s (%s, %d replicas)</aside>`,
		live.Escape(c.ClusterName), live.Escape(c.Region), c.Replicas,
	)))
}

func (c *apexWizardComponent) CloseTeleportDrawer() {
	c.DrawerOpen = false
	c.RemoveTeleport("#portal-root", "wizard-summary-drawer")
}

func (c *apexWizardComponent) Render(_ context.Context) (live.HTML, error) {
	slots := live.SlotMap{
		"header": c.wizard.RenderStepperHTML(),
	}
	return live.RenderTemplate("apex-wizard", `<section aria-labelledby="wiz-title" data-step-idx="{{.StepIdx}}" data-progress="{{.Progress}}" data-completed="{{.Completed}}">
  <h2 id="wiz-title">Apex Deployment Wizard</h2>
  {{.HeaderSlot}}
  <p data-cluster-summary>{{.ClusterName}} · {{.Region}} · {{.Replicas}} replicas</p>
</section>`, map[string]any{
		"StepIdx":     c.StepIdx,
		"Progress":    c.wizard.ProgressPercent(),
		"Completed":   c.wizard.Completed(),
		"ClusterName": c.ClusterName,
		"Region":      c.Region,
		"Replicas":    c.Replicas,
		"HeaderSlot":  slots.Get("header"),
	})
}

func TestApexFrontier1OfflineOutboxSyncAndDeduplication(t *testing.T) {
	eng := live.MustNewEngine(live.Config{
		Secret:           []byte("apex-v5-outbox-secret-key-32b!!!"),
		EncryptSnapshots: true,
	})
	defer eng.Shutdown(context.Background())
	eng.Register("apex-wizard", func() live.Component { return newApexWizardComponent() })

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mounted, err := eng.Mount(req.Context(), rec, req, "apex-wizard", "wiz-1", nil)
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}

	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()
	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://") + "/_live"
	hdr := http.Header{}
	hdr.Set("Origin", srv.URL)
	for _, ck := range rec.Result().Cookies() {
		hdr.Add("Cookie", ck.Name+"="+ck.Value)
	}
	ws, err := live.DialWebSocketWithOptions(wsURL, live.DialWebSocketOptions{Headers: hdr, ReadTimeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "wiz-1", Component: "apex-wizard", Snapshot: mounted.Snapshot})
	var mountAck live.Envelope
	_ = ws.ReadJSON(&mountAck)

	// Replay an offline outbox batch containing:
	// 1) Step 0 -> Step 1 with valid clusterName ("skyline-prod")
	// 2) Step 1 -> Step 2 with valid region & replicas ("eu-west-1", 5)
	// 3) Duplicate replay of #1 ("outbox-act-1") -> must be reported as duplicate_ignored!
	if err := ws.WriteJSON(live.Envelope{
		Version: live.ProtocolVersion,
		Type:    "sync_outbox",
		Outbox: []live.OutboxItem{
			{
				ActionID:    "outbox-act-1",
				ComponentID: "wiz-1",
				Component:   "apex-wizard",
				Action:      "NextStep",
				Params:      map[string]any{"clusterName": "skyline-prod"},
			},
			{
				ActionID:    "outbox-act-2",
				ComponentID: "wiz-1",
				Component:   "apex-wizard",
				Action:      "NextStep",
				Params:      map[string]any{"region": "eu-west-1", "replicas": 5},
			},
			{
				ActionID:    "outbox-act-1",
				ComponentID: "wiz-1",
				Component:   "apex-wizard",
				Action:      "NextStep",
				Params:      map[string]any{"clusterName": "skyline-prod"},
			},
		},
	}); err != nil {
		t.Fatalf("sync_outbox: %v", err)
	}

	var patchEnv, outboxAck live.Envelope
	for i := 0; i < 4; i++ {
		var env live.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			t.Fatalf("ReadJSON outbox response: %v", err)
		}
		if env.Type == "patch" {
			patchEnv = env
		}
		if env.Type == "outbox_ack" {
			outboxAck = env
			break
		}
	}

	if !strings.Contains(patchEnv.HTML, "skyline-prod · eu-west-1 · 5 replicas") || !strings.Contains(patchEnv.HTML, `data-step-idx="2"`) {
		t.Fatalf("expected converged patch at step 2 with skyline-prod · eu-west-1 · 5 replicas, got %s", patchEnv.HTML)
	}
	if len(outboxAck.OutboxResults) != 3 {
		t.Fatalf("expected 3 OutboxResults, got %+v", outboxAck.OutboxResults)
	}
	if outboxAck.OutboxResults[0].Status != "applied" || outboxAck.OutboxResults[1].Status != "applied" || outboxAck.OutboxResults[2].Status != "duplicate_ignored" {
		t.Fatalf("unexpected OutboxResults statuses: %+v", outboxAck.OutboxResults)
	}
}

func TestApexFrontier2And3SlotsTeleportAndLiveWizardStateMachine(t *testing.T) {
	eng := live.MustNewEngine(live.Config{
		Secret:           []byte("apex-v5-wizard-secret-key-32b!!!"),
		EncryptSnapshots: true,
	})
	defer eng.Shutdown(context.Background())
	eng.Register("apex-wizard", func() live.Component { return newApexWizardComponent() })

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mounted, err := eng.Mount(req.Context(), rec, req, "apex-wizard", "wiz-2", nil)
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if !strings.Contains(string(mounted.HTML), `aria-label="Wizard progress"`) || !strings.Contains(string(mounted.HTML), `aria-current="step"`) {
		t.Fatalf("expected accessible wizard stepper slot in initial HTML, got %s", mounted.HTML)
	}

	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()
	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://") + "/_live"
	hdr := http.Header{}
	hdr.Set("Origin", srv.URL)
	for _, ck := range rec.Result().Cookies() {
		hdr.Add("Cookie", ck.Name+"="+ck.Value)
	}
	ws, err := live.DialWebSocketWithOptions(wsURL, live.DialWebSocketOptions{Headers: hdr, ReadTimeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "wiz-2", Component: "apex-wizard", Snapshot: mounted.Snapshot})
	var ack live.Envelope
	_ = ws.ReadJSON(&ack)

	// 1. Attempt NextStep with invalid short clusterName -> validation_failed
	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: "wiz-2", Action: "NextStep", ActionID: "w-inv-1", Params: map[string]any{"clusterName": "ab"}})
	var invPatch, invAck live.Envelope
	_ = ws.ReadJSON(&invPatch)
	_ = ws.ReadJSON(&invAck)
	if invAck.Status != "validation_failed" || invAck.Errors["clusterName"] == "" {
		t.Fatalf("expected step 0 validation failure on short clusterName, got %+v", invAck)
	}

	// 2. Advance with valid clusterName ("apex-core") and trigger OpenTeleportDrawer
	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: "wiz-2", Action: "NextStep", ActionID: "w-val-1", Params: map[string]any{"clusterName": "apex-core"}})
	_ = ws.ReadJSON(&invPatch)
	_ = ws.ReadJSON(&invAck)

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: "wiz-2", Action: "OpenTeleportDrawer", ActionID: "w-tp-1"})
	var tpPatch, tpAck live.Envelope
	_ = ws.ReadJSON(&tpPatch)
	_ = ws.ReadJSON(&tpAck)
	if tpPatch.Effects == nil || len(tpPatch.Effects.Teleports) != 1 {
		t.Fatalf("expected 1 TeleportEffect, got %+v", tpPatch.Effects)
	}
	tp := tpPatch.Effects.Teleports[0]
	if tp.Target != "#portal-root" || tp.PortalID != "wizard-summary-drawer" || tp.OwnerID != "wiz-2" || !strings.Contains(tp.HTML, "apex-core") {
		t.Fatalf("unexpected TeleportEffect: %+v", tp)
	}
}

func TestApexFrontier4PrometheusOpenMetricsExporter(t *testing.T) {
	eng := live.MustNewEngine(live.Config{
		Secret:           []byte("apex-v5-metrics-secret-key-32b!!"),
		EncryptSnapshots: true,
	})
	defer eng.Shutdown(context.Background())
	eng.Register("apex-wizard", func() live.Component { return newApexWizardComponent() })

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	_, _ = eng.Mount(req.Context(), rec, req, "apex-wizard", "wiz-metrics-1", nil)

	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/_live/metrics")
	if err != nil {
		t.Fatalf("GET /_live/metrics: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /_live/metrics, got %d", resp.StatusCode)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	metricsText := string(bodyBytes)
	for _, want := range []string{
		"# TYPE rawgo_live_mounts_total counter",
		"rawgo_live_mounts_total 1",
		"# TYPE rawgo_live_flight_recorder_entries gauge",
		"rawgo_live_flight_recorder_entries 1",
		"# TYPE rawgo_live_active_connections gauge",
	} {
		if !strings.Contains(metricsText, want) {
			t.Fatalf("expected %q in Prometheus metrics output, got:\n%s", want, metricsText)
		}
	}
}
