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
// Stratosphere v0.7 Frontier 1 Test: Zero-JS SVG Reactive Charting & Sparkline
// ============================================================================

func TestStratosphereFrontier1SparklineSVGAndWCAG(t *testing.T) {
	svgHTML := live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "throughput-spark",
		Title:       "Cluster Throughput (req/s)",
		Description: "Last 5 telemetry intervals ranging from 1,200 to 1,950 req/s",
		Width:       300,
		Height:      80,
		Points: []live.ChartPoint{
			{Key: "t1", Label: "10:00", Value: 1200},
			{Key: "t2", Label: "10:01", Value: 1450},
			{Key: "t3", Label: "10:02", Value: 1380},
			{Key: "t4", Label: "10:03", Value: 1720},
			{Key: "t5", Label: "10:04", Value: 1950},
		},
	})
	raw := string(svgHTML)
	for _, want := range []string{
		`<svg id="throughput-spark" role="img" aria-labelledby="throughput-spark-title throughput-spark-desc"`,
		`<title id="throughput-spark-title">Cluster Throughput (req/s)</title>`,
		`data-live-key="throughput-spark-line"`,
		`data-live-key="throughput-spark-dot-t5"`,
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("expected sparkline SVG to contain %q, got:\n%s", want, raw)
		}
	}

	report := live.AuditComponentHTML("spark-1", "sparkline", raw)
	if !report.Passed || report.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA score on sparkline SVG, got score=%d violations=%+v", report.Score, report.Violations)
	}
}

// ============================================================================
// Stratosphere v0.7 Frontier 2 Test: Declarative Drag-and-Drop Kanban Board
// ============================================================================

type kanbanCard struct {
	ID    string
	Title string
}

func TestStratosphereFrontier2SortableBoardAndKanbanHTML(t *testing.T) {
	board := live.NewSortableBoard[kanbanCard](
		func(c kanbanCard) string { return c.ID },
		live.SortableLane[kanbanCard]{
			ID:    "todo",
			Title: "Queued",
			Items: []kanbanCard{
				{ID: "c-1", Title: "Calibrate LQR Gain"},
				{ID: "c-2", Title: "Verify WCAG Audit"},
			},
		},
		live.SortableLane[kanbanCard]{
			ID:    "active",
			Title: "In Flight",
			Items: []kanbanCard{
				{ID: "c-3", Title: "Stream Token Deltas"},
			},
		},
	)

	// Move c-1 from "todo" into "active" at index 0
	if !board.MoveItem("c-1", "active", 0) {
		t.Fatalf("expected MoveItem('c-1', 'active', 0) to succeed")
	}
	if len(board.Lanes[0].Items) != 1 || board.Lanes[0].Items[0].ID != "c-2" {
		t.Fatalf("unexpected source lane items after move: %+v", board.Lanes[0].Items)
	}
	if len(board.Lanes[1].Items) != 2 || board.Lanes[1].Items[0].ID != "c-1" || board.Lanes[1].Items[1].ID != "c-3" {
		t.Fatalf("unexpected target lane items after move: %+v", board.Lanes[1].Items)
	}

	htmlOut := string(board.RenderKanbanHTML("ops-kanban", "MoveBoardItem", func(c kanbanCard) live.HTML {
		return live.HTML(`<span>` + live.Escape(c.Title) + `</span>`)
	}))
	for _, want := range []string{
		`data-live-kanban="ops-kanban"`,
		`data-live-dropzone="active"`,
		`data-live-sortable="c-1"`,
		`draggable="true"`,
	} {
		if !strings.Contains(htmlOut, want) {
			t.Fatalf("expected Kanban HTML to contain %q, got:\n%s", want, htmlOut)
		}
	}
}

// ============================================================================
// Stratosphere v0.7 Frontier 3 Test: Reactive Server-Driven DataGrid
// ============================================================================

type nodeRow struct {
	ID      string
	Region  string
	Latency int
}

func TestStratosphereFrontier3LiveDataGridSortFilterFacetAndPagination(t *testing.T) {
	rows := []nodeRow{
		{ID: "node-1", Region: "us-east", Latency: 18},
		{ID: "node-2", Region: "eu-west", Latency: 9},
		{ID: "node-3", Region: "us-east", Latency: 12},
		{ID: "node-4", Region: "ap-south", Latency: 27},
	}
	grid := live.NewLiveDataGrid[nodeRow](
		"cluster-nodes-grid",
		"Active Cluster Nodes",
		rows,
		[]live.DataGridColumn[nodeRow]{
			{
				Key:   "id",
				Label: "Node ID",
				Less:  func(a, b nodeRow) bool { return a.ID < b.ID },
				Render: func(r nodeRow) live.HTML {
					return live.HTML(live.Escape(r.ID))
				},
			},
			{
				Key:   "latency",
				Label: "Latency (ms)",
				Less:  func(a, b nodeRow) bool { return a.Latency < b.Latency },
				Render: func(r nodeRow) live.HTML {
					return live.HTML(fmt.Sprintf("%d ms", r.Latency))
				},
			},
		},
		func(r nodeRow) string { return r.ID },
	)
	grid.MatchFilter = func(r nodeRow, q string) bool {
		return strings.Contains(strings.ToLower(r.Region), q) || strings.Contains(strings.ToLower(r.ID), q)
	}
	grid.FacetOf = func(r nodeRow) string { return r.Region }

	// Sort by latency ascending -> node-2 (9ms) first
	grid.ToggleSort("latency")
	view := grid.ComputeView()
	if len(view.Rows) != 4 || view.Rows[0].ID != "node-2" {
		t.Fatalf("expected node-2 first when sorted ascending by latency, got %+v", view.Rows)
	}
	if view.Facets["us-east"] != 2 || view.Facets["eu-west"] != 1 {
		t.Fatalf("unexpected facet counts: %+v", view.Facets)
	}

	// Toggle sort again -> descending -> node-4 (27ms) first
	grid.ToggleSort("latency")
	tableHTML := string(grid.RenderTableHTML("SortGrid"))
	if !strings.Contains(tableHTML, `aria-sort="descending"`) {
		t.Fatalf("expected aria-sort=\"descending\" in rendered table HTML, got:\n%s", tableHTML)
	}

	// Filter to "us-east" -> 2 rows
	grid.SetFilter("us-east")
	filteredView := grid.ComputeView()
	if filteredView.TotalFiltered != 2 {
		t.Fatalf("expected 2 filtered rows for 'us-east', got %d", filteredView.TotalFiltered)
	}
}

// ============================================================================
// Stratosphere v0.7 Frontier 4 Test: Hot-Reloadable State Schema Migration
// ============================================================================

type profileCompV1 struct {
	live.ComponentBase `live:"-"`
	FullName           string `live:"fullName"`
}

func (c *profileCompV1) Name() string { return "versioned-profile" }
func (c *profileCompV1) Render(ctx context.Context) (live.HTML, error) {
	return live.HTML(`<div>` + live.Escape(c.FullName) + `</div>`), nil
}

type profileCompV2 struct {
	live.ComponentBase `live:"-"`
	FirstName          string `live:"firstName"`
	LastName           string `live:"lastName"`
}

func (c *profileCompV2) Name() string               { return "versioned-profile" }
func (c *profileCompV2) StateSchemaVersion() int    { return 2 }
func (c *profileCompV2) MigrateState(fromVer int, state map[string]any) (map[string]any, error) {
	if fromVer < 2 {
		if full, ok := state["fullName"].(string); ok && full != "" {
			parts := strings.SplitN(strings.TrimSpace(full), " ", 2)
			state["firstName"] = parts[0]
			if len(parts) > 1 {
				state["lastName"] = parts[1]
			}
			delete(state, "fullName")
		}
	}
	return state, nil
}
func (c *profileCompV2) PromoteTitle() {
	c.LastName = c.LastName + " (Verified v2)"
}
func (c *profileCompV2) Render(ctx context.Context) (live.HTML, error) {
	return live.HTML(fmt.Sprintf(`<div data-v2="%s|%s">%s %s</div>`,
		live.Escape(c.FirstName), live.Escape(c.LastName),
		live.Escape(c.FirstName), live.Escape(c.LastName),
	)), nil
}

func TestStratosphereFrontier4HotReloadVersionedStateMigration(t *testing.T) {
	secret := []byte("stratosphere-v7-schema-secret-32b!")

	// 1. Engine v1 mounts profileCompV1 and seals a v1 snapshot
	engV1 := live.MustNewEngine(live.Config{
		Secret:           secret,
		EncryptSnapshots: true,
	})
	defer engV1.Shutdown(context.Background())
	engV1.Register("versioned-profile", func() live.Component {
		return &profileCompV1{FullName: "Grace Hopper"}
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mountedV1, err := engV1.Mount(req.Context(), rec, req, "versioned-profile", "prof-1", nil)
	if err != nil {
		t.Fatalf("Mount v1 failed: %v", err)
	}

	// 2. Rolling deploy to Engine v2 with profileCompV2 (SchemaVersion = 2)
	engV2 := live.MustNewEngine(live.Config{
		Secret:           secret,
		EncryptSnapshots: true,
	})
	defer engV2.Shutdown(context.Background())
	engV2.Register("versioned-profile", func() live.Component {
		return &profileCompV2{}
	})

	mux := http.NewServeMux()
	mux.Handle("/_live", engV2)
	mux.Handle("/_live/", engV2)
	srv := httptest.NewServer(mux)
	defer srv.Close()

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

	// Client mounts its v1 snapshot onto Engine v2 and invokes PromoteTitle
	_ = ws.WriteJSON(live.Envelope{
		Type:      "mount",
		ID:        "prof-1",
		Component: "versioned-profile",
		Snapshot:  mountedV1.Snapshot,
	})
	_ = readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "ack" && env.Status == "mounted"
	})

	_ = ws.WriteJSON(live.Envelope{
		Type:     "action",
		ID:       "prof-1",
		Action:   "PromoteTitle",
		ActionID: "act-mig-1",
	})
	patch := readHorizonWSUntil(t, ws, func(env live.Envelope) bool {
		return env.Type == "patch" && env.ActionID == "act-mig-1"
	})
	if !strings.Contains(patch.HTML, `data-v2="Grace|Hopper (Verified v2)"`) {
		t.Fatalf("expected v1->v2 state migration to produce Grace|Hopper (Verified v2), got:\n%s", patch.HTML)
	}
}
