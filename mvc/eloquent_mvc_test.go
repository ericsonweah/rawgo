package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/analytics"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

type mvcWorkspace struct {
	ID          string         `db:"id,primary"`
	Name        string         `db:"name,required,cast=trim"`
	Slug        string         `db:"slug,required,unique,cast=lowercase"`
	WebhookKey  string         `db:"webhook_key,encrypted,hidden"`
	Settings    map[string]any `db:"settings,cast=json"`
	Active      bool           `db:"active,default=true"`
	Version     int            `db:"version,version"`
	CreatedAt   time.Time      `db:"created_at,auto_now_add"`
	UpdatedAt   time.Time      `db:"updated_at,auto_now"`
	Tickets     []mvcTicket    `db:"has_many=mvc_tickets,foreign_key=workspace_id"`
	Tags        []mvcTag       `db:"many_to_many=mvc_workspace_tags,foreign_key=workspace_id,related_key=tag_id"`
	TicketCount int            `db:"count_of=Tickets" json:"ticket_count"`
}

func (mvcWorkspace) TableName() string { return "mvc_workspaces" }

func (w mvcWorkspace) Appends() map[string]any {
	return map[string]any{
		"public_url": "https://rawgo.local/w/" + w.Slug,
	}
}

type mvcTicket struct {
	ID          string        `db:"id,primary"`
	WorkspaceID string        `db:"workspace_id,required,index"`
	Title       string        `db:"title,required"`
	Priority    int           `db:"priority,default=1"`
	Workspace   *mvcWorkspace `db:"belongs_to=mvc_workspaces,foreign_key=workspace_id,touches=Workspace"`
}

func (mvcTicket) TableName() string { return "mvc_tickets" }

type mvcTag struct {
	ID   string `db:"id,primary"`
	Name string `db:"name,required,unique"`
}

func (mvcTag) TableName() string { return "mvc_tags" }

func TestEloquentMVCCompositionObserversEventBusEncryptionAndRelations(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "EloquentMVCTest",
		"APP_ENV":    "testing",
		"APP_SECRET": "super-secret-mvc-eloquent-key-32bytes!",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	for _, mig := range []func() error{
		func() error { return mvc.AutoMigrate[mvcWorkspace](ctx, app) },
		func() error { return mvc.AutoMigrate[mvcTicket](ctx, app) },
		func() error { return mvc.AutoMigrate[mvcTag](ctx, app) },
	} {
		if err := mig(); err != nil {
			t.Fatalf("mvc.AutoMigrate failed: %v", err)
		}
	}

	// Subscribe to app.Events to verify Eloquent lifecycle events bridge onto the MVC Event Bus
	var mu sync.Mutex
	var busEvents []string
	app.Events.Subscribe("eloquent.mvc_workspaces.*", func(_ context.Context, ev event.Event) error {
		mu.Lock()
		busEvents = append(busEvents, ev.Name)
		mu.Unlock()
		return nil
	})

	var observerDirty []string
	mvc.Observe[mvcWorkspace](app, store.FuncObserver[mvcWorkspace]{
		OnUpdating: func(_ context.Context, _ *mvcWorkspace, changes *store.DirtyChanges) error {
			observerDirty = changes.ChangedColumns()
			return nil
		},
	})

	mvc.RegisterGlobalScope[mvcWorkspace](app, "active_only", func(q *store.ModelQuery[mvcWorkspace]) *store.ModelQuery[mvcWorkspace] {
		return q.WhereEq("active", "true")
	})

	ws := mvcWorkspace{
		Name:       "  Core Platform  ",
		Slug:       "CORE-PLATFORM",
		WebhookKey: "whsec_live_987654321",
		Settings:   map[string]any{"region": "us-east", "replicas": float64(3)},
		Active:     true,
	}
	if err := mvc.Model[mvcWorkspace](app).Create(ctx, &ws); err != nil {
		t.Fatalf("mvc.Model.Create: %v", err)
	}
	if ws.Name != "Core Platform" || ws.Slug != "core-platform" || ws.Version != 1 {
		t.Fatalf("unexpected cast/version state after Create: %+v", ws)
	}

	// Update workspace and verify dirty tracking + optimistic locking
	ws.Name = "Core Platform v2"
	if err := mvc.Model[mvcWorkspace](app).Save(ctx, &ws); err != nil {
		t.Fatalf("mvc.Model.Save: %v", err)
	}
	if ws.Version != 2 || len(observerDirty) == 0 {
		t.Fatalf("expected Version=2 and non-empty observerDirty, got version=%d dirty=%v", ws.Version, observerDirty)
	}

	stale := ws
	stale.Version = 1
	if err := mvc.Model[mvcWorkspace](app).Save(ctx, &stale); !errors.Is(err, store.ErrOptimisticLock) {
		t.Fatalf("expected ErrOptimisticLock on stale MVC model save, got %v", err)
	}

	// Create tickets & pivot tags
	t1 := mvcTicket{WorkspaceID: ws.ID, Title: "Upgrade ORM", Priority: 10}
	t2 := mvcTicket{WorkspaceID: ws.ID, Title: "Add Observers", Priority: 20}
	_ = mvc.Model[mvcTicket](app).Create(ctx, &t1)
	_ = mvc.Model[mvcTicket](app).Create(ctx, &t2)

	tagGo := mvcTag{Name: "golang"}
	tagORM := mvcTag{Name: "eloquent"}
	_ = mvc.Model[mvcTag](app).Create(ctx, &tagGo)
	_ = mvc.Model[mvcTag](app).Create(ctx, &tagORM)

	if _, err := mvc.Pivot[mvcWorkspace](app, ws, "Tags").Sync(ctx, []string{tagGo.ID, tagORM.ID}); err != nil {
		t.Fatalf("mvc.Pivot.Sync failed: %v", err)
	}

	loaded, err := mvc.Model[mvcWorkspace](app).
		With("Tickets", "Tags").
		WithCount("Tickets").
		WhereHas("Tickets", func(qb *store.QueryBuilder) {
			qb.WhereEq("priority", "20")
		}).
		FirstOrFail(ctx)
	if err != nil {
		t.Fatalf("mvc.Model FirstOrFail failed: %v", err)
	}
	if loaded.TicketCount != 2 || len(loaded.Tickets) != 2 || len(loaded.Tags) != 2 {
		t.Fatalf("unexpected hydrated workspace: %+v", loaded)
	}
	if loaded.WebhookKey != "whsec_live_987654321" {
		t.Fatalf("expected decrypted WebhookKey, got %q", loaded.WebhookKey)
	}

	// Verify ToMap hides WebhookKey and appends public_url
	m := mvc.ToMap(loaded)
	if _, hasSecret := m["webhook_key"]; hasSecret {
		t.Fatalf("expected webhook_key hidden in mvc.ToMap")
	}
	if m["public_url"] != "https://rawgo.local/w/core-platform" {
		t.Fatalf("expected Appends public_url, got %v", m["public_url"])
	}

	mu.Lock()
	gotEvents := strings.Join(busEvents, ",")
	mu.Unlock()
	for _, wantEv := range []string{
		"eloquent.mvc_workspaces.saving",
		"eloquent.mvc_workspaces.creating",
		"eloquent.mvc_workspaces.created",
		"eloquent.mvc_workspaces.updating",
		"eloquent.mvc_workspaces.updated",
		"eloquent.mvc_workspaces.saved",
		"eloquent.mvc_workspaces.retrieved",
	} {
		if !strings.Contains(gotEvents, wantEv) {
			t.Fatalf("expected MVC Event Bus to receive %q, got %s", wantEv, gotEvents)
		}
	}
}

func TestEloquentMultiprotocolRealtimeModelObserverHubWS_TCP_UDP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "EloquentMultiprotocolHubTest",
		"APP_SECRET": "0123456789abcdef0123456789abcdef",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{
		Config: cfg,
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}

	addr := app.UnifiedServer.Addr()
	if app.UnifiedServer.TCPAddr().String() != app.UnifiedServer.UDPAddr().String() {
		t.Fatalf("expected identical TCP and UDP host:port, got tcp=%s udp=%s", app.UnifiedServer.TCPAddr(), app.UnifiedServer.UDPAddr())
	}

	if err := mvc.AutoMigrate[mvcWorkspace](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcWorkspace: %v", err)
	}
	if err := mvc.AutoMigrate[mvcTicket](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcTicket: %v", err)
	}

	// 1. Connect WebSocket client on the shared unified port and subscribe to "eloquent.mvc_workspaces.*"
	wsEvents := make(chan store.ModelEvent, 16)
	wsCli, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS failed: %v", err)
	}
	defer wsCli.Close(rawunified.CloseNormalClosure, "done")

	wsCli.On("eloquent.event", func(c *rawunified.WSContext) error {
		var ev store.ModelEvent
		if err := c.Bind(&ev); err == nil {
			wsEvents <- ev
		}
		return nil
	})
	if _, err := wsCli.Call(ctx, "eloquent.subscribe", map[string]any{
		"pattern": "eloquent.mvc_workspaces.*",
	}); err != nil {
		t.Fatalf("wsCli eloquent.subscribe failed: %v", err)
	}

	// 2. Connect TCP Envelope v1 client on the exact same unified port and subscribe to "eloquent.mvc_workspaces.*"
	tcpEvents := make(chan store.ModelEvent, 16)
	tcpCfg := rawunified.DefaultTCPClientConfig(addr)
	tcpCfg.PushHandler = func(env *rawunified.TCPEnvelope) {
		var ev store.ModelEvent
		if err := json.Unmarshal(env.Payload, &ev); err == nil {
			tcpEvents <- ev
		}
	}
	tcpCli, err := rawunified.NewTCPClient(tcpCfg)
	if err != nil {
		t.Fatalf("NewTCPClient failed: %v", err)
	}
	defer tcpCli.Close()

	var tcpSubAck map[string]any
	if _, err := tcpCli.CallJSON(ctx, "ELOQUENT.SUBSCRIBE eloquent.mvc_workspaces.*", nil, &tcpSubAck); err != nil {
		t.Fatalf("tcpCli ELOQUENT.SUBSCRIBE failed: %v", err)
	}

	// 3. Connect UDP Envelope v1 client on the exact same unified port and subscribe to "eloquent.mvc_workspaces.*"
	udpEvents := make(chan store.ModelEvent, 16)
	udpCfg := rawunified.DefaultUDPClientConfig(addr)
	udpCfg.PushHandler = func(env *rawunified.UDPEnvelope) {
		var ev store.ModelEvent
		if err := json.Unmarshal(env.Payload, &ev); err == nil {
			udpEvents <- ev
		}
	}
	udpCli, err := rawunified.NewUDPClient(udpCfg)
	if err != nil {
		t.Fatalf("NewUDPClient failed: %v", err)
	}
	defer udpCli.Close()

	var udpSubAck map[string]any
	if _, err := udpCli.CallJSON(ctx, "ELOQUENT.SUBSCRIBE eloquent.mvc_workspaces.*", nil, &udpSubAck); err != nil {
		t.Fatalf("udpCli ELOQUENT.SUBSCRIBE failed: %v", err)
	}

	// 4. Verify AfterCommit rollback safety: a rolled-back transaction must NOT broadcast to WS, TCP, or UDP!
	_ = app.DB.WithTx(ctx, func(tx *store.Tx) error {
		ghost := mvcWorkspace{
			ID:         "ws-rollback",
			Name:       "Rolled Back Workspace",
			Slug:       "rolled-back",
			WebhookKey: "whsec_should_never_leak",
		}
		if err := mvc.ModelTx[mvcWorkspace](tx).Create(ctx, &ghost); err != nil {
			return err
		}
		return errors.New("rollback workspace creation")
	})

	// 5. Verify pattern filtering: creating an mvcTicket ("eloquent.mvc_tickets.created") must NOT match "eloquent.mvc_workspaces.*"
	unrelatedTicket := mvcTicket{ID: "t-unrelated", WorkspaceID: "none", Title: "Unrelated Ticket"}
	if err := mvc.Model[mvcTicket](app).Create(ctx, &unrelatedTicket); err != nil {
		t.Fatalf("Create unrelated mvcTicket: %v", err)
	}

	// 6. Perform a committed Eloquent Create on mvcWorkspace -> WS, TCP, and UDP all receive it in real time!
	ws := mvcWorkspace{
		ID:         "ws-live-1",
		Name:       "  Multiprotocol Realtime Hub  ",
		Slug:       "MULTIPROTOCOL-HUB",
		WebhookKey: "whsec_top_secret_hidden_key",
		Settings:   map[string]any{"region": "us-east"},
	}
	if err := mvc.Model[mvcWorkspace](app).Create(ctx, &ws); err != nil {
		t.Fatalf("mvc.Model.Create failed: %v", err)
	}

	waitCreated := func(name string, ch <-chan store.ModelEvent) store.ModelEvent {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for {
			select {
			case ev := <-ch:
				if ev.Stage == "created" {
					return ev
				}
			case <-timeout:
				t.Fatalf("%s timed out waiting for eloquent.mvc_workspaces.created event", name)
			}
		}
	}

	wsEv := waitCreated("WebSocket", wsEvents)
	tcpEv := waitCreated("TCP", tcpEvents)
	udpEv := waitCreated("UDP", udpEvents)

	for proto, ev := range map[string]store.ModelEvent{
		"WebSocket": wsEv,
		"TCP":       tcpEv,
		"UDP":       udpEv,
	} {
		if ev.EventName != "eloquent.mvc_workspaces.created" || ev.ModelID != "ws-live-1" || !ev.Committed {
			t.Fatalf("%s received unexpected ModelEvent: %+v", proto, ev)
		}
		if ev.Model["name"] != "Multiprotocol Realtime Hub" || ev.Model["slug"] != "multiprotocol-hub" {
			t.Fatalf("%s received unexpected cast model fields: %+v", proto, ev.Model)
		}
		if ev.Model["public_url"] != "https://rawgo.local/w/multiprotocol-hub" {
			t.Fatalf("%s missing Appends public_url: %+v", proto, ev.Model)
		}
		if _, leaked := ev.Model["webhook_key"]; leaked {
			t.Fatalf("%s leaked db:hidden webhook_key in realtime payload!", proto)
		}
	}
}

func TestEloquentMultiprotocolLiveQuerySubscriptionsWS_TCP_UDP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "EloquentLiveQueryTest",
		"APP_SECRET": "0123456789abcdef0123456789abcdef",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{
		Config: cfg,
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}

	addr := app.UnifiedServer.Addr()
	if err := mvc.AutoMigrate[mvcWorkspace](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcWorkspace: %v", err)
	}
	if err := mvc.AutoMigrate[mvcTicket](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcTicket: %v", err)
	}

	// Seed 1 active workspace before subscribing
	wsAlpha := mvcWorkspace{
		ID:         "ws-alpha",
		Name:       "Alpha Engineering",
		Slug:       "alpha-eng",
		WebhookKey: "whsec_alpha_secret",
		Active:     true,
	}
	if err := mvc.Model[mvcWorkspace](app).Create(ctx, &wsAlpha); err != nil {
		t.Fatalf("Create wsAlpha: %v", err)
	}

	spec := store.LiveQuerySpec{
		SubscriptionID: "lq-active-workspaces",
		Table:          "mvc_workspaces",
		Filters: []store.LiveQueryFilter{
			{Column: "active", Operator: "=", Value: true},
		},
		With:      []string{"Tickets"},
		WithCount: []string{"Tickets"},
		OrderBy:   "name",
	}

	// 1. WebSocket Live Query subscription on the unified port
	wsDeltas := make(chan store.LiveQueryDelta, 16)
	wsCli, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS failed: %v", err)
	}
	defer wsCli.Close(rawunified.CloseNormalClosure, "done")

	wsCli.On("eloquent.live_query", func(c *rawunified.WSContext) error {
		var d store.LiveQueryDelta
		if err := c.Bind(&d); err == nil {
			wsDeltas <- d
		}
		return nil
	})
	wsResp, err := wsCli.Call(ctx, "eloquent.live_query.subscribe", spec)
	if err != nil {
		t.Fatalf("wsCli eloquent.live_query.subscribe failed: %v", err)
	}
	var wsSnap store.LiveQueryDelta
	if err := json.Unmarshal(wsResp.Payload, &wsSnap); err != nil {
		t.Fatalf("unmarshal wsSnap: %v", err)
	}

	// 2. TCP Envelope v1 Live Query subscription on the exact same unified port
	tcpDeltas := make(chan store.LiveQueryDelta, 16)
	tcpCfg := rawunified.DefaultTCPClientConfig(addr)
	tcpCfg.PushHandler = func(env *rawunified.TCPEnvelope) {
		if env.Route == "eloquent.live_query.mvc_workspaces" {
			var d store.LiveQueryDelta
			if err := json.Unmarshal(env.Payload, &d); err == nil {
				tcpDeltas <- d
			}
		}
	}
	tcpCli, err := rawunified.NewTCPClient(tcpCfg)
	if err != nil {
		t.Fatalf("NewTCPClient failed: %v", err)
	}
	defer tcpCli.Close()

	var tcpSnap store.LiveQueryDelta
	if _, err := tcpCli.CallJSON(ctx, "ELOQUENT.LIVE_QUERY.SUBSCRIBE", spec, &tcpSnap); err != nil {
		t.Fatalf("tcpCli ELOQUENT.LIVE_QUERY.SUBSCRIBE failed: %v", err)
	}

	// 3. UDP Envelope v1 Live Query subscription on the exact same unified port
	udpDeltas := make(chan store.LiveQueryDelta, 16)
	udpCfg := rawunified.DefaultUDPClientConfig(addr)
	udpCfg.PushHandler = func(env *rawunified.UDPEnvelope) {
		if env.Route == "eloquent.live_query.mvc_workspaces" {
			var d store.LiveQueryDelta
			if err := json.Unmarshal(env.Payload, &d); err == nil {
				udpDeltas <- d
			}
		}
	}
	udpCli, err := rawunified.NewUDPClient(udpCfg)
	if err != nil {
		t.Fatalf("NewUDPClient failed: %v", err)
	}
	defer udpCli.Close()

	var udpSnap store.LiveQueryDelta
	if _, err := udpCli.CallJSON(ctx, "ELOQUENT.LIVE_QUERY.SUBSCRIBE", spec, &udpSnap); err != nil {
		t.Fatalf("udpCli ELOQUENT.LIVE_QUERY.SUBSCRIBE failed: %v", err)
	}

	// Verify initial snapshots across WS, TCP, and UDP
	for proto, snap := range map[string]store.LiveQueryDelta{
		"WebSocket": wsSnap,
		"TCP":       tcpSnap,
		"UDP":       udpSnap,
	} {
		if snap.Kind != "snapshot" || snap.Revision != 1 || snap.Total != 1 || snap.Items[0]["id"] != "ws-alpha" {
			t.Fatalf("%s received unexpected initial snapshot: %+v", proto, snap)
		}
		if _, leaked := snap.Items[0]["webhook_key"]; leaked {
			t.Fatalf("%s leaked db:hidden webhook_key in initial snapshot!", proto)
		}
		if snap.Items[0]["public_url"] != "https://rawgo.local/w/alpha-eng" {
			t.Fatalf("%s missing Appends public_url in initial snapshot: %+v", proto, snap.Items[0])
		}
	}

	waitDelta := func(proto string, ch <-chan store.LiveQueryDelta, wantRev uint64) store.LiveQueryDelta {
		t.Helper()
		select {
		case d := <-ch:
			if d.Revision != wantRev {
				t.Fatalf("%s expected Revision %d, got %d (%+v)", proto, wantRev, d.Revision, d)
			}
			return d
		case <-time.After(3 * time.Second):
			t.Fatalf("%s timed out waiting for LiveQuery delta Revision %d", proto, wantRev)
			return store.LiveQueryDelta{}
		}
	}

	// 4. Create a new matching active workspace ("ws-beta") -> Revision 2 Added delta across WS, TCP, and UDP
	wsBeta := mvcWorkspace{
		ID:         "ws-beta",
		Name:       "Beta Systems",
		Slug:       "beta-sys",
		WebhookKey: "whsec_beta_secret",
		Active:     true,
	}
	if err := mvc.Model[mvcWorkspace](app).Create(ctx, &wsBeta); err != nil {
		t.Fatalf("Create wsBeta: %v", err)
	}

	for proto, ch := range map[string]<-chan store.LiveQueryDelta{
		"WebSocket": wsDeltas,
		"TCP":       tcpDeltas,
		"UDP":       udpDeltas,
	} {
		d := waitDelta(proto, ch, 2)
		if len(d.Added) != 1 || d.Added[0]["id"] != "ws-beta" || d.Total != 2 {
			t.Fatalf("%s Revision 2 unexpected Added delta: %+v", proto, d)
		}
		if _, leaked := d.Added[0]["webhook_key"]; leaked {
			t.Fatalf("%s Revision 2 leaked webhook_key!", proto)
		}
	}

	// 5. Create a related mvcTicket for ws-beta -> triggers Revision 3 Updated delta on mvc_workspaces (via With("Tickets") & WithCount("Tickets"))!
	ticket := mvcTicket{
		ID:          "t-beta-1",
		WorkspaceID: "ws-beta",
		Title:       "Zero-Dependency Live Query Engine",
		Priority:    10,
	}
	if err := mvc.Model[mvcTicket](app).Create(ctx, &ticket); err != nil {
		t.Fatalf("Create ticket: %v", err)
	}

	for proto, ch := range map[string]<-chan store.LiveQueryDelta{
		"WebSocket": wsDeltas,
		"TCP":       tcpDeltas,
		"UDP":       udpDeltas,
	} {
		d := waitDelta(proto, ch, 3)
		if len(d.Updated) != 1 || d.Updated[0]["id"] != "ws-beta" {
			t.Fatalf("%s Revision 3 expected Updated=[ws-beta], got %+v", proto, d)
		}
		// JSON unmarshaling decodes numbers as float64
		if d.Updated[0]["ticket_count"] != float64(1) {
			t.Fatalf("%s Revision 3 expected ticket_count=1, got %v", proto, d.Updated[0]["ticket_count"])
		}
		ticketsRaw, ok := d.Updated[0]["tickets"].([]any)
		if !ok || len(ticketsRaw) != 1 {
			t.Fatalf("%s Revision 3 expected 1 eager-loaded ticket in Updated[0], got %+v", proto, d.Updated[0]["tickets"])
		}
	}

	// 6. Update ws-alpha to Active=false so it no longer matches the filter -> triggers Revision 4 RemovedIDs=["ws-alpha"] across WS, TCP, and UDP!
	if _, err := mvc.Model[mvcWorkspace](app).Update(ctx, "ws-alpha", map[string]any{"active": false}); err != nil {
		t.Fatalf("Update ws-alpha active=false: %v", err)
	}

	for proto, ch := range map[string]<-chan store.LiveQueryDelta{
		"WebSocket": wsDeltas,
		"TCP":       tcpDeltas,
		"UDP":       udpDeltas,
	} {
		d := waitDelta(proto, ch, 4)
		if len(d.RemovedIDs) != 1 || d.RemovedIDs[0] != "ws-alpha" || d.Total != 1 {
			t.Fatalf("%s Revision 4 expected RemovedIDs=[ws-alpha] Total=1, got %+v", proto, d)
		}
	}
}

type workspaceBoardLiveComponent struct {
	ActiveOnly bool   `json:"active_only" live:"active_only"`
	LastDelta  string `json:"last_delta" live:"last_delta"`
}

func (c *workspaceBoardLiveComponent) Name() string { return "workspace-board" }

func (c *workspaceBoardLiveComponent) Mount(_ context.Context, props map[string]any) error {
	c.ActiveOnly = true
	if v, ok := props["active_only"].(bool); ok {
		c.ActiveOnly = v
	}
	return nil
}

func (c *workspaceBoardLiveComponent) LiveQueries() []realtime.LiveQuerySpec {
	return []realtime.LiveQuerySpec{
		{
			Name:  "workspaces",
			Table: "mvc_workspaces",
			Where: []realtime.LiveQueryFilter{
				{Column: "active", Op: "=", Value: c.ActiveOnly},
			},
			OrderBy:   "name",
			With:      []string{"Tickets"},
			WithCount: []string{"Tickets"},
		},
	}
}

func (c *workspaceBoardLiveComponent) OnLiveQueryDelta(_ context.Context, queryName string, delta realtime.LiveQueryDelta) error {
	c.LastDelta = queryName + ":" + delta.Kind
	return nil
}

func (c *workspaceBoardLiveComponent) ToggleActive(_ context.Context) error {
	c.ActiveOnly = !c.ActiveOnly
	return nil
}

func (c *workspaceBoardLiveComponent) View() string {
	return `<section class="ws-board" data-active-only="{{ $active_only }}" data-last-delta="{{ $last_delta }}" data-total="{{ $workspaces_total }}">@foreach($workspaces as $ws)<article data-ws="{{ $ws['id'] }}" data-tickets="{{ $ws['ticket_count'] }}">{{ $ws['name'] }} ({{ $ws['public_url'] }})</article>@endforeach</section>`
}

func TestEloquentReactiveBladeComponentsOverLiveWSAndMultiprotocolUnifiedPort(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "RawGoReactiveBladeMVC",
		"APP_SECRET": "0123456789abcdef0123456789abcdef",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{
		Config: cfg,
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	addr := app.UnifiedServer.Addr()

	if err := mvc.AutoMigrate[mvcWorkspace](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcWorkspace: %v", err)
	}
	if err := mvc.AutoMigrate[mvcTicket](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcTicket: %v", err)
	}

	// Register custom Go LiveQueryProvider component on app.Live
	app.Live.Register("workspace-board", func() realtime.LiveComponent {
		return &workspaceBoardLiveComponent{ActiveOnly: true}
	})

	// Seed 1 active workspace and 1 inactive workspace
	wsAlpha := mvcWorkspace{
		ID:         "ws-alpha",
		Name:       "Alpha Core",
		Slug:       "alpha-core",
		WebhookKey: "whsec_alpha_secret",
		Active:     true,
	}
	wsDormant := mvcWorkspace{
		ID:         "ws-dormant",
		Name:       "Dormant Archive",
		Slug:       "dormant-archive",
		WebhookKey: "whsec_dormant_secret",
		Active:     false,
	}
	if err := mvc.Model[mvcWorkspace](app).Create(ctx, &wsAlpha); err != nil {
		t.Fatalf("Create wsAlpha: %v", err)
	}
	if err := mvc.Model[mvcWorkspace](app).Create(ctx, &wsDormant); err != nil {
		t.Fatalf("Create wsDormant: %v", err)
	}

	// 1. Server-Side Render (SSR) both a custom @live('workspace-board') component AND a zero-boilerplate @liveQuery Blade component
	inlineDeclarativeTemplate := `<ul class="decl-list" data-count="{{ $total }}">@foreach($items as $w)<li data-id="{{ $w['id'] }}" data-tcount="{{ $w['ticket_count'] }}">{{ $w['name'] }}</li>@endforeach</ul>`
	pageBlade := strings.Join([]string{
		`<div id="page">`,
		`  @live('workspace-board', ['id' => 'board-1', 'active_only' => true])`,
		`  @liveQuery($declTpl, ['id' => 'decl-1', 'table' => 'mvc_workspaces', 'where' => ['active' => true], 'order_by' => 'name', 'with_count' => ['Tickets']])`,
		`</div>`,
	}, "\n")

	ssrHTML, err := app.Views.RenderBladeFragment(pageBlade, map[string]any{
		"declTpl": inlineDeclarativeTemplate,
	})
	if err != nil {
		t.Fatalf("RenderBladeFragment SSR failed: %v", err)
	}

	for _, want := range []string{
		`raw-live="workspace-board"`,
		`id="board-1"`,
		`data-rn-live-query="mvc_workspaces"`,
		`Alpha Core (https://rawgo.local/w/alpha-core)`,
		`id="decl-1"`,
		`<li data-id="ws-alpha" data-tcount="0">Alpha Core</li>`,
	} {
		if !strings.Contains(ssrHTML, want) {
			t.Fatalf("SSR HTML missing %q:\n%s", want, ssrHTML)
		}
	}
	if strings.Contains(ssrHTML, "Dormant Archive") || strings.Contains(ssrHTML, "whsec_") {
		t.Fatalf("SSR HTML leaked inactive workspace or hidden webhook_key:\n%s", ssrHTML)
	}

	// Extract board-1 and decl-1 snapshots & signatures from SSR HTML
	divRe := regexp.MustCompile(`<div id="([^"]+)"[^>]*raw-live="([^"]+)"[^>]*raw-snapshot="([^"]+)" raw-signature="([^"]+)"`)
	matches := divRe.FindAllStringSubmatch(ssrHTML, -1)
	if len(matches) != 2 {
		t.Fatalf("expected 2 mounted live components in SSR HTML, found %d:\n%s", len(matches), ssrHTML)
	}
	boardSnap := strings.ReplaceAll(matches[0][3], "&quot;", `"`)
	boardSig := matches[0][4]
	declSnap := strings.ReplaceAll(matches[1][3], "&quot;", `"`)
	declSig := matches[1][4]

	// 2. Connect a browser LiveProtocol v2 WebSocket client to /ws/live on the UnifiedServer port
	liveWS, err := realtime.DialWebSocket(ctx, "ws://"+addr+"/ws/live", nil)
	if err != nil {
		t.Fatalf("DialWebSocket /ws/live: %v", err)
	}
	defer liveWS.Close()

	if err := liveWS.WriteJSON(realtime.LiveEnvelope{
		Version: 2,
		ID:      "sync_1",
		Type:    "recovery_sync",
		AckID:   "sync_1",
		Payload: map[string]any{
			"components": []map[string]any{
				{
					"componentId": "board-1",
					"name":        "workspace-board",
					"generation":  1,
					"snapshot":    boardSnap,
					"signature":   boardSig,
				},
				{
					"componentId": "decl-1",
					"name":        "live-query",
					"generation":  1,
					"snapshot":    declSnap,
					"signature":   declSig,
				},
			},
		},
	}); err != nil {
		t.Fatalf("liveWS WriteJSON recovery_sync: %v", err)
	}
	readLiveWS := func(wantType string) realtime.LiveEnvelope {
		t.Helper()
		for attempt := 0; attempt < 2048; attempt++ {
			var env realtime.LiveEnvelope
			if err := liveWS.ReadJSON(&env); err != nil {
				t.Fatalf("liveWS ReadJSON waiting for %q: %v", wantType, err)
			}
			if env.Type == wantType {
				return env
			}
			if env.Type == "event" {
				continue
			}
			t.Fatalf("liveWS expected %q envelope, got %+v", wantType, env)
		}
		t.Fatalf("liveWS exceeded max event skips waiting for %q", wantType)
		return realtime.LiveEnvelope{}
	}
	_ = readLiveWS("ack")

	// 3. Also subscribe to Reactive Blade Components over Unified WebSocket (/ws), TCP, and UDP on the exact same port!
	bladeSubReq := mvc.BladeComponentSubscribeRequest{
		View: inlineDeclarativeTemplate,
		Props: map[string]any{
			"table":      "mvc_workspaces",
			"where":      map[string]any{"active": true},
			"order_by":   "name",
			"with_count": []string{"Tickets"},
		},
	}

	wsBladePatches := make(chan realtime.LivePatchPacket, 8)
	tcpBladePatches := make(chan realtime.LivePatchPacket, 8)
	udpBladePatches := make(chan realtime.LivePatchPacket, 8)

	// 3a. Unified WebSocket (/ws)
	uniWS, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS /ws: %v", err)
	}
	defer uniWS.Close(rawunified.CloseNormalClosure, "done")
	uniWS.On("eloquent.blade.patch", func(c *rawunified.WSContext) error {
		var p realtime.LivePatchPacket
		if err := c.Bind(&p); err == nil {
			wsBladePatches <- p
		}
		return nil
	})
	wsSubResp, err := uniWS.Call(ctx, "eloquent.blade.subscribe", bladeSubReq)
	if err != nil {
		t.Fatalf("uniWS Call eloquent.blade.subscribe: %v", err)
	}
	var wsInitPatch realtime.LivePatchPacket
	if err := json.Unmarshal(wsSubResp.Payload, &wsInitPatch); err != nil {
		t.Fatalf("unmarshal wsInitPatch: %v", err)
	}
	if !strings.Contains(wsInitPatch.HTML, `<li data-id="ws-alpha" data-tcount="0">Alpha Core</li>`) {
		t.Fatalf("unexpected wsInitPatch.HTML: %s", wsInitPatch.HTML)
	}

	// 3b. Unified TCP
	tcpCfg := rawunified.DefaultTCPClientConfig(addr)
	tcpCfg.PushHandler = func(env *rawunified.TCPEnvelope) {
		if strings.HasPrefix(env.Route, "eloquent.blade.patch.") {
			var p realtime.LivePatchPacket
			if json.Unmarshal(env.Payload, &p) == nil {
				tcpBladePatches <- p
			}
		}
	}
	tcpClient, err := rawunified.NewTCPClient(tcpCfg)
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer tcpClient.Close()
	var tcpInitPatch realtime.LivePatchPacket
	if _, err := tcpClient.CallJSON(ctx, "ELOQUENT.BLADE.SUBSCRIBE", bladeSubReq, &tcpInitPatch); err != nil {
		t.Fatalf("TCP ELOQUENT.BLADE.SUBSCRIBE failed: %v", err)
	}
	if !strings.Contains(tcpInitPatch.HTML, `<li data-id="ws-alpha" data-tcount="0">Alpha Core</li>`) {
		t.Fatalf("unexpected tcpInitPatch.HTML: %s", tcpInitPatch.HTML)
	}

	// 3c. Unified UDP
	udpCfg := rawunified.DefaultUDPClientConfig(addr)
	udpCfg.PushHandler = func(env *rawunified.UDPEnvelope) {
		if strings.HasPrefix(env.Route, "eloquent.blade.patch.") {
			var p realtime.LivePatchPacket
			if json.Unmarshal(env.Payload, &p) == nil {
				udpBladePatches <- p
			}
		}
	}
	udpClient, err := rawunified.NewUDPClient(udpCfg)
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer udpClient.Close()
	var udpInitPatch realtime.LivePatchPacket
	if _, err := udpClient.CallJSON(ctx, "ELOQUENT.BLADE.SUBSCRIBE", bladeSubReq, &udpInitPatch); err != nil {
		t.Fatalf("UDP ELOQUENT.BLADE.SUBSCRIBE failed: %v", err)
	}
	if !strings.Contains(udpInitPatch.HTML, `<li data-id="ws-alpha" data-tcount="0">Alpha Core</li>`) {
		t.Fatalf("unexpected udpInitPatch.HTML: %s", udpInitPatch.HTML)
	}

	// 4. Commit a new active workspace ("ws-beta") in Eloquent ->
	//    Verify:
	//    - /ws/live pushes 2 LiveProtocol v2 "patch" frames (for "board-1" and "decl-1") with updated server-rendered Blade HTML + liveQueryDelta!
	//    - Unified WS (/ws), TCP, and UDP each push an "eloquent.blade.patch" with updated server-rendered Blade HTML!
	wsBeta := mvcWorkspace{
		ID:         "ws-beta",
		Name:       "Beta Nexus",
		Slug:       "beta-nexus",
		WebhookKey: "whsec_beta_secret",
		Active:     true,
	}
	if err := mvc.Model[mvcWorkspace](app).Create(ctx, &wsBeta); err != nil {
		t.Fatalf("Create wsBeta: %v", err)
	}

	gotLiveWSPatches := make(map[string]realtime.LiveEnvelope)
	for i := 0; i < 2; i++ {
		env := readLiveWS("patch")
		gotLiveWSPatches[env.ComponentID] = env
	}

	boardPatchPayload, _ := gotLiveWSPatches["board-1"].Payload.(map[string]any)
	boardPatchHTML, _ := boardPatchPayload["html"].(string)
	for _, want := range []string{
		`data-total="2"`,
		`data-last-delta="workspaces:delta"`,
		`Alpha Core (https://rawgo.local/w/alpha-core)`,
		`Beta Nexus (https://rawgo.local/w/beta-nexus)`,
	} {
		if !strings.Contains(boardPatchHTML, want) {
			t.Fatalf("board-1 /ws/live patch HTML missing %q:\n%s", want, boardPatchHTML)
		}
	}

	declPatchPayload, _ := gotLiveWSPatches["decl-1"].Payload.(map[string]any)
	declPatchHTML, _ := declPatchPayload["html"].(string)
	if !strings.Contains(declPatchHTML, `data-count="2"`) || !strings.Contains(declPatchHTML, `<li data-id="ws-beta" data-tcount="0">Beta Nexus</li>`) {
		t.Fatalf("decl-1 /ws/live patch HTML unexpected:\n%s", declPatchHTML)
	}
	if declPatchPayload["liveQueryDelta"] == nil {
		t.Fatalf("expected liveQueryDelta in decl-1 /ws/live patch payload")
	}

	// Verify Unified WS, TCP, and UDP also received the re-rendered Blade patch!
	for _, entry := range []struct {
		proto string
		ch    <-chan realtime.LivePatchPacket
	}{
		{"Unified WS", wsBladePatches},
		{"Unified TCP", tcpBladePatches},
		{"Unified UDP", udpBladePatches},
	} {
		select {
		case p := <-entry.ch:
			if !strings.Contains(p.HTML, `data-count="2"`) || !strings.Contains(p.HTML, `<li data-id="ws-beta" data-tcount="0">Beta Nexus</li>`) {
				t.Fatalf("%s blade patch HTML missing ws-beta:\n%s", entry.proto, p.HTML)
			}
			if p.LiveQueryDelta == nil || p.LiveQueryDelta.Total != 2 {
				t.Fatalf("%s expected LiveQueryDelta.Total=2, got %+v", entry.proto, p.LiveQueryDelta)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s timed out waiting for eloquent.blade.patch after ws-beta Create (udpSent=%d)", entry.proto, app.Metrics.Counter("rawgo_eloquent_blade_udp_sent_total").Value())
		}
	}

	// 5. Create a child mvcTicket for ws-beta -> triggers related-table invalidation on mvc_workspaces (With("Tickets") & WithCount("Tickets"))
	//    and re-renders all reactive Blade components with data-tcount="1" / data-tickets="1"!
	ticket := mvcTicket{
		ID:          "tk-beta-1",
		WorkspaceID: "ws-beta",
		Title:       "Reactive Blade Morphing",
		Priority:    1,
	}
	if err := mvc.Model[mvcTicket](app).Create(ctx, &ticket); err != nil {
		t.Fatalf("Create ticket: %v", err)
	}

	for i := 0; i < 2; i++ {
		env := readLiveWS("patch")
		gotLiveWSPatches[env.ComponentID] = env
	}
	boardPatchPayload, _ = gotLiveWSPatches["board-1"].Payload.(map[string]any)
	boardPatchHTML, _ = boardPatchPayload["html"].(string)
	if !strings.Contains(boardPatchHTML, `<article data-ws="ws-beta" data-tickets="1">Beta Nexus`) {
		t.Fatalf("expected board-1 to re-render with data-tickets=\"1\" after child ticket insert:\n%s", boardPatchHTML)
	}

	for _, entry := range []struct {
		proto string
		ch    <-chan realtime.LivePatchPacket
	}{
		{"Unified WS", wsBladePatches},
		{"Unified TCP", tcpBladePatches},
		{"Unified UDP", udpBladePatches},
	} {
		select {
		case p := <-entry.ch:
			if !strings.Contains(p.HTML, `<li data-id="ws-beta" data-tcount="1">Beta Nexus</li>`) {
				t.Fatalf("%s blade patch HTML missing data-tcount=\"1\":\n%s", entry.proto, p.HTML)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s timed out waiting for eloquent.blade.patch after child ticket Create", entry.proto)
		}
	}

	// 6. Invoke "ToggleActive" action on "board-1" over /ws/live -> switches filter to Active=false ("Dormant Archive")
	//    AND invoke "SetFilter" action on TCP subscription ("ELOQUENT.BLADE.ACTION") -> switches TCP blade component to active=false!
	gen := 1
	if err := liveWS.WriteJSON(realtime.LiveEnvelope{
		Version:     2,
		ID:          "act_toggle_1",
		Type:        "action",
		ComponentID: "board-1",
		Generation:  &gen,
		AckID:       "act_toggle_1",
		Payload: map[string]any{
			"action": "ToggleActive",
		},
	}); err != nil {
		t.Fatalf("liveWS WriteJSON ToggleActive: %v", err)
	}
	_ = readLiveWS("ack")
	togglePatch := readLiveWS("patch")
	togglePayload, _ := togglePatch.Payload.(map[string]any)
	toggleHTML, _ := togglePayload["html"].(string)
	if !strings.Contains(toggleHTML, "Dormant Archive") || strings.Contains(toggleHTML, "Alpha Core") {
		t.Fatalf("expected board-1 after ToggleActive to render only Dormant Archive:\n%s", toggleHTML)
	}

	// Dispatch ELOQUENT.BLADE.ACTION over TCP to switch the TCP component filter to active=false
	var tcpActPatch realtime.LivePatchPacket
	if _, err := tcpClient.CallJSON(ctx, "ELOQUENT.BLADE.ACTION", mvc.BladeComponentActionRequest{
		ComponentID: tcpInitPatch.ComponentID,
		Action:      "SetFilter",
		Params:      []any{"active", false},
	}, &tcpActPatch); err != nil {
		t.Fatalf("TCP ELOQUENT.BLADE.ACTION failed: %v", err)
	}
	if !strings.Contains(tcpActPatch.HTML, `<li data-id="ws-dormant" data-tcount="0">Dormant Archive</li>`) || strings.Contains(tcpActPatch.HTML, "Alpha Core") {
		t.Fatalf("expected TCP blade component after SetFilter(active=false) to render only Dormant Archive:\n%s", tcpActPatch.HTML)
	}
}

func TestEloquentMultiprotocolCursorPaginationChunkStreamUpsertAndPluck(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "RawGoBatchStreamingMVC",
		"APP_SECRET": "0123456789abcdef0123456789abcdef",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{
		Config: cfg,
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() {
		_ = app.Shutdown(context.Background())
	}()

	if err := mvc.AutoMigrate[mvcWorkspace](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcWorkspace: %v", err)
	}
	if err := mvc.AutoMigrate[mvcTicket](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcTicket: %v", err)
	}
	store.RegisterModel[mvcWorkspace](app.DB)
	store.RegisterModel[mvcTicket](app.DB)

	// 1. Seed workspace & batch-create/upsert tickets via mvc.CreateMany, mvc.Upsert, and mvc.InsertOrIgnore
	ws := mvcWorkspace{
		ID:         "ws-stream-1",
		Name:       "Stream Core",
		Slug:       "stream-core",
		WebhookKey: "whsec_stream_hidden",
		Active:     true,
	}
	if err := mvc.Model[mvcWorkspace](app).Create(ctx, &ws); err != nil {
		t.Fatalf("Create workspace: %v", err)
	}

	_, err = mvc.CreateMany(ctx, app, []mvcTicket{
		{ID: "tk-01", WorkspaceID: ws.ID, Title: "Alpha Job", Priority: 10},
		{ID: "tk-02", WorkspaceID: ws.ID, Title: "Beta Job", Priority: 10},
		{ID: "tk-03", WorkspaceID: ws.ID, Title: "Gamma Job", Priority: 20},
	})
	if err != nil {
		t.Fatalf("mvc.CreateMany failed: %v", err)
	}

	upRes, err := mvc.Upsert(ctx, app, []mvcTicket{
		{ID: "tk-01", WorkspaceID: ws.ID, Title: "Alpha Job v2", Priority: 15},
		{ID: "tk-02", WorkspaceID: ws.ID, Title: "Beta Job", Priority: 10},
		{ID: "tk-04", WorkspaceID: ws.ID, Title: "Delta Job", Priority: 15},
		{ID: "tk-05", WorkspaceID: ws.ID, Title: "Epsilon Job", Priority: 30},
	}, []string{"id"}, "title", "priority")
	if err != nil {
		t.Fatalf("mvc.Upsert failed: %v", err)
	}
	if upRes.Inserted != 2 || upRes.Updated != 1 || upRes.Unchanged != 1 {
		t.Fatalf("expected Upsert Inserted=2 Updated=1 Unchanged=1, got %+v", upRes)
	}

	insCount, err := mvc.InsertOrIgnore(ctx, app, []mvcTicket{
		{ID: "tk-01", WorkspaceID: ws.ID, Title: "Ignored", Priority: 1},
		{ID: "tk-06", WorkspaceID: ws.ID, Title: "Zeta Job", Priority: 15},
	}, "id")
	if err != nil || insCount != 1 {
		t.Fatalf("expected mvc.InsertOrIgnore count=1, got %d (err=%v)", insCount, err)
	}

	// 2. Verify mvc.Pluck, mvc.PluckKeyed, mvc.Cursor, mvc.LazyById, and mvc.ChunkById
	prioritiesByID, err := mvc.PluckKeyed[mvcTicket, string, int](ctx, mvc.Model[mvcTicket](app), "id", "priority")
	if err != nil || len(prioritiesByID) != 6 || prioritiesByID["tk-05"] != 30 {
		t.Fatalf("mvc.PluckKeyed failed: %v (err=%v)", prioritiesByID, err)
	}

	var iterIDs []string
	for tk, cErr := range mvc.LazyById[mvcTicket](ctx, app, 2) {
		if cErr != nil {
			t.Fatalf("mvc.LazyById error: %v", cErr)
		}
		iterIDs = append(iterIDs, tk.ID)
	}
	if len(iterIDs) != 6 || iterIDs[0] != "tk-01" || iterIDs[5] != "tk-06" {
		t.Fatalf("unexpected mvc.LazyById order: %v", iterIDs)
	}

	// 3. Start UnifiedServer and verify Multiprotocol Cursor Pagination, Pluck, and Chunked Streaming over WS, TCP, and UDP on the SAME host:port!
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	addr := app.UnifiedServer.Addr()

	// 3a. Unified WebSocket (/ws): CursorPaginate (forward + backward), Pluck, and Stream
	uniWS, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer uniWS.Close(rawunified.CloseNormalClosure, "done")

	wsChunks := make(chan store.StreamChunkFrame, 8)
	uniWS.On("eloquent.query.chunk", func(c *rawunified.WSContext) error {
		var frame store.StreamChunkFrame
		if err := c.Bind(&frame); err == nil {
			wsChunks <- frame
		}
		return nil
	})

	wsPage1Resp, err := uniWS.Call(ctx, "eloquent.query.cursor_paginate", store.CursorPaginateSpec{
		Query: store.LiveQuerySpec{
			Table:     "mvc_tickets",
			OrderBy:   "priority",
			OrderDesc: true,
		},
		PerPage: 2,
	})
	if err != nil {
		t.Fatalf("WS eloquent.query.cursor_paginate page1: %v", err)
	}
	var wsPage1 store.CursorPageResult[map[string]any]
	if err := json.Unmarshal(wsPage1Resp.Payload, &wsPage1); err != nil {
		t.Fatalf("unmarshal wsPage1: %v", err)
	}
	if len(wsPage1.Items) != 2 || wsPage1.Items[0]["id"] != "tk-05" || wsPage1.Items[1]["id"] != "tk-03" || !wsPage1.HasMore || wsPage1.HasPrev {
		t.Fatalf("unexpected wsPage1: %+v", wsPage1)
	}

	wsPage2Resp, err := uniWS.Call(ctx, "eloquent.query.cursor_paginate", store.CursorPaginateSpec{
		Query: store.LiveQuerySpec{
			Table:     "mvc_tickets",
			OrderBy:   "priority",
			OrderDesc: true,
		},
		Cursor:  wsPage1.NextCursor,
		PerPage: 2,
	})
	if err != nil {
		t.Fatalf("WS eloquent.query.cursor_paginate page2: %v", err)
	}
	var wsPage2 store.CursorPageResult[map[string]any]
	if err := json.Unmarshal(wsPage2Resp.Payload, &wsPage2); err != nil {
		t.Fatalf("unmarshal wsPage2: %v", err)
	}
	if len(wsPage2.Items) != 2 || wsPage2.Items[0]["id"] != "tk-06" || wsPage2.Items[1]["id"] != "tk-04" || !wsPage2.HasMore || !wsPage2.HasPrev {
		t.Fatalf("unexpected wsPage2: %+v", wsPage2)
	}

	wsStreamResp, err := uniWS.Call(ctx, "eloquent.query.stream", store.StreamSpec{
		StreamID:  "ws-stream-tickets",
		Query:     store.LiveQuerySpec{Table: "mvc_tickets"},
		ChunkSize: 2,
		ByID:      true,
	})
	if err != nil {
		t.Fatalf("WS eloquent.query.stream: %v", err)
	}
	var wsSummary store.StreamSummary
	if err := json.Unmarshal(wsStreamResp.Payload, &wsSummary); err != nil {
		t.Fatalf("unmarshal wsSummary: %v", err)
	}
	if wsSummary.TotalItems != 6 || wsSummary.TotalChunks != 3 {
		t.Fatalf("unexpected WS stream summary=%+v", wsSummary)
	}
	for i := 0; i < 3; i++ {
		select {
		case f := <-wsChunks:
			if f.Count != 2 {
				t.Fatalf("expected WS chunk Count=2, got %+v", f)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for WS chunk #%d", i+1)
		}
	}

	// 3b. Unified TCP: CursorPaginate (backward using wsPage2.PrevCursor), Pluck, and Stream
	tcpChunks := make(chan store.StreamChunkFrame, 8)
	tcpCfg := rawunified.DefaultTCPClientConfig(addr)
	tcpCfg.PushHandler = func(env *rawunified.TCPEnvelope) {
		if strings.HasPrefix(env.Route, "eloquent.query.chunk.") {
			var frame store.StreamChunkFrame
			if json.Unmarshal(env.Payload, &frame) == nil {
				tcpChunks <- frame
			}
		}
	}
	tcpClient, err := rawunified.NewTCPClient(tcpCfg)
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer tcpClient.Close()

	var tcpBackToPage1 store.CursorPageResult[map[string]any]
	if _, err := tcpClient.CallJSON(ctx, "ELOQUENT.QUERY.CURSOR_PAGINATE", store.CursorPaginateSpec{
		Query: store.LiveQuerySpec{
			Table:     "mvc_tickets",
			OrderBy:   "priority",
			OrderDesc: true,
		},
		Cursor:  wsPage2.PrevCursor,
		PerPage: 2,
	}, &tcpBackToPage1); err != nil {
		t.Fatalf("TCP ELOQUENT.QUERY.CURSOR_PAGINATE failed: %v", err)
	}
	if len(tcpBackToPage1.Items) != 2 || tcpBackToPage1.Items[0]["id"] != "tk-05" || tcpBackToPage1.Items[1]["id"] != "tk-03" {
		t.Fatalf("unexpected tcpBackToPage1: %+v", tcpBackToPage1)
	}

	var tcpPluckResp map[string]any
	if _, err := tcpClient.CallJSON(ctx, "ELOQUENT.QUERY.PLUCK", store.PluckSpec{
		Query:     store.LiveQuerySpec{Table: "mvc_workspaces"},
		KeyColumn: "id",
		Column:    "public_url", // virtual Appends() attribute on mvcWorkspace!
	}, &tcpPluckResp); err != nil {
		t.Fatalf("TCP ELOQUENT.QUERY.PLUCK failed: %v", err)
	}
	pluckValues, _ := tcpPluckResp["values"].(map[string]any)
	if pluckValues["ws-stream-1"] != "https://rawgo.local/w/stream-core" {
		t.Fatalf("expected virtual Appends() public_url in TCP pluck response, got %#v", tcpPluckResp)
	}

	var tcpSummary store.StreamSummary
	if _, err := tcpClient.CallJSON(ctx, "ELOQUENT.QUERY.STREAM", store.StreamSpec{
		StreamID:  "tcp-stream-tickets",
		Query:     store.LiveQuerySpec{Table: "mvc_tickets"},
		ChunkSize: 2,
		ByID:      true,
	}, &tcpSummary); err != nil {
		t.Fatalf("TCP ELOQUENT.QUERY.STREAM failed: %v", err)
	}
	if tcpSummary.TotalItems != 6 || tcpSummary.TotalChunks != 3 {
		t.Fatalf("unexpected TCP stream summary=%+v", tcpSummary)
	}
	for i := 0; i < 3; i++ {
		select {
		case f := <-tcpChunks:
			if f.Count != 2 {
				t.Fatalf("expected TCP chunk Count=2, got %+v", f)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for TCP chunk #%d", i+1)
		}
	}

	// 3c. Unified UDP: CursorPaginate, Pluck, and Stream
	udpChunks := make(chan store.StreamChunkFrame, 8)
	udpCfg := rawunified.DefaultUDPClientConfig(addr)
	udpCfg.PushHandler = func(env *rawunified.UDPEnvelope) {
		if strings.HasPrefix(env.Route, "eloquent.query.chunk.") {
			var frame store.StreamChunkFrame
			if json.Unmarshal(env.Payload, &frame) == nil {
				udpChunks <- frame
			}
		}
	}
	udpClient, err := rawunified.NewUDPClient(udpCfg)
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer udpClient.Close()

	var udpPage3 store.CursorPageResult[map[string]any]
	if _, err := udpClient.CallJSON(ctx, "ELOQUENT.QUERY.CURSOR_PAGINATE", store.CursorPaginateSpec{
		Query: store.LiveQuerySpec{
			Table:     "mvc_tickets",
			OrderBy:   "priority",
			OrderDesc: true,
		},
		Cursor:  wsPage2.NextCursor,
		PerPage: 2,
	}, &udpPage3); err != nil {
		t.Fatalf("UDP ELOQUENT.QUERY.CURSOR_PAGINATE failed: %v", err)
	}
	if len(udpPage3.Items) != 2 || udpPage3.Items[0]["id"] != "tk-01" || udpPage3.Items[1]["id"] != "tk-02" || udpPage3.HasMore || !udpPage3.HasPrev {
		t.Fatalf("unexpected udpPage3: %+v", udpPage3)
	}

	var udpSummary store.StreamSummary
	if _, err := udpClient.CallJSON(ctx, "ELOQUENT.QUERY.STREAM", store.StreamSpec{
		StreamID:  "udp-stream-tickets",
		Query:     store.LiveQuerySpec{Table: "mvc_tickets"},
		ChunkSize: 3,
		ByID:      true,
	}, &udpSummary); err != nil {
		t.Fatalf("UDP ELOQUENT.QUERY.STREAM failed: %v", err)
	}
	if udpSummary.TotalItems != 6 || udpSummary.TotalChunks != 2 {
		t.Fatalf("unexpected UDP stream summary=%+v", udpSummary)
	}
	for i := 0; i < 2; i++ {
		select {
		case f := <-udpChunks:
			if f.Count != 3 {
				t.Fatalf("expected UDP chunk Count=3, got %+v", f)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for UDP chunk #%d", i+1)
		}
	}
}

type mvcPolyTag struct {
	ID            string               `db:"id,primary"`
	Name          string               `db:"name,required,unique"`
	Slug          string               `db:"slug,required,unique"`
	Docs          []mvcKnowledgeDoc    `db:"morphed_by_many=mvc_taggables,morph=taggable,foreign_key=tag_id"`
	Runbooks      []mvcIncidentRunbook `db:"morphed_by_many=mvc_taggables,morph=taggable,foreign_key=tag_id"`
	DocsCount     int                  `db:"count_of=Docs"`
	RunbooksCount int                  `db:"count_of=Runbooks"`
}

func (mvcPolyTag) TableName() string { return "mvc_poly_tags" }

type mvcKnowledgeDoc struct {
	ID        string       `db:"id,primary"`
	Title     string       `db:"title,required"`
	Body      string       `db:"body,required"`
	Category  string       `db:"category,default=engineering"`
	Status    string       `db:"status,default=published"`
	Tags      []mvcPolyTag `db:"morph_to_many=mvc_taggables,morph=taggable,related_key=tag_id"`
	TagsCount int          `db:"count_of=Tags"`
}

func (mvcKnowledgeDoc) TableName() string { return "mvc_knowledge_docs" }

func (d mvcKnowledgeDoc) ShouldBeSearchable() bool {
	return d.Status == "published"
}

type mvcIncidentRunbook struct {
	ID        string       `db:"id,primary"`
	Title     string       `db:"title,required"`
	Summary   string       `db:"summary,required"`
	Severity  string       `db:"severity,default=sev2"`
	Tags      []mvcPolyTag `db:"morph_to_many=mvc_taggables,morph=taggable,related_key=tag_id"`
	TagsCount int          `db:"count_of=Tags"`
}

func (mvcIncidentRunbook) TableName() string { return "mvc_incident_runbooks" }

func TestEloquentMorphToManyAndAutomaticSearchVectorRAGSync(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":     "EloquentRAGSyncTest",
		"APP_ENV":      "testing",
		"APP_SECRET":   "super-secret-mvc-rag-key-32bytes!",
		"DATA_DIR":     t.TempDir(),
		"UNIFIED_ADDR": "127.0.0.1:0",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{
		Config:                  cfg,
		EnablePersistentSearch:  true,
		EnablePersistentVectors: true,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if err := mvc.AutoMigrate[mvcPolyTag](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcPolyTag: %v", err)
	}
	if err := mvc.AutoMigrate[mvcKnowledgeDoc](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcKnowledgeDoc: %v", err)
	}
	if err := mvc.AutoMigrate[mvcIncidentRunbook](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcIncidentRunbook: %v", err)
	}

	// Register declarative AfterCommit Hybrid RAG observer (with polymorphic Tags preload) on mvcKnowledgeDoc,
	// and declarative AfterCommit BM25F Search observer on mvcIncidentRunbook!
	unsubRAG := mvc.ObserveHybridRAG[mvcKnowledgeDoc](app, mvc.WithRAGPreloads[mvcKnowledgeDoc]("Tags"))
	defer unsubRAG()

	unsubSearch := mvc.ObserveSearchable[mvcIncidentRunbook](app, mvc.WithSearchPreloads[mvcIncidentRunbook]("Tags"))
	defer unsubSearch()

	// 1. Create polymorphic tags
	tagWebAuthn := &mvcPolyTag{ID: "tag-webauthn", Name: "WebAuthn Passkeys", Slug: "webauthn"}
	tagWAL := &mvcPolyTag{ID: "tag-wal", Name: "WAL Storage", Slug: "wal-storage"}
	for _, tg := range []*mvcPolyTag{tagWebAuthn, tagWAL} {
		if err := mvc.Model[mvcPolyTag](app).Create(ctx, tg); err != nil {
			t.Fatalf("Create tag %s: %v", tg.ID, err)
		}
	}

	// 2. Create two published mvcKnowledgeDoc records -> AfterCommit automatically indexes them into app.Search + app.Vectors!
	doc1 := &mvcKnowledgeDoc{
		ID:       "doc-passkeys",
		Title:    "FIDO2 WebAuthn Hardware Passkeys Architecture",
		Body:     "Verify COSE ES256 signatures and enforce resident discoverable credentials during login.",
		Category: "security",
		Status:   "published",
	}
	if err := mvc.Model[mvcKnowledgeDoc](app).Create(ctx, doc1); err != nil {
		t.Fatalf("Create doc1: %v", err)
	}

	doc2 := &mvcKnowledgeDoc{
		ID:       "doc-wal",
		Title:    "CRC32 Write-Ahead Log Recovery Protocol",
		Body:     "Replay committed frames and truncate torn tail segments during crash recovery.",
		Category: "storage",
		Status:   "published",
	}
	if err := mvc.Model[mvcKnowledgeDoc](app).Create(ctx, doc2); err != nil {
		t.Fatalf("Create doc2: %v", err)
	}

	// Attach polymorphic tags via mvc.MorphToMany -> AfterCommit event ("eloquent.mvc_knowledge_docs.updated")
	// automatically reloads doc1/doc2 with With("Tags") and re-indexes their tag facets into app.Search & app.Vectors!
	if err := mvc.MorphToMany[mvcKnowledgeDoc](app, doc1, "Tags").Attach(ctx, []string{tagWebAuthn.ID}, nil); err != nil {
		t.Fatalf("MorphToMany Attach on doc1: %v", err)
	}
	if err := mvc.MorphToMany[mvcKnowledgeDoc](app, doc2, "Tags").Attach(ctx, []string{tagWAL.ID}, nil); err != nil {
		t.Fatalf("MorphToMany Attach on doc2: %v", err)
	}

	// Also create a runbook and attach tagWebAuthn via inverse MorphedByMany!
	rb1 := &mvcIncidentRunbook{
		ID:       "rb-auth-outage",
		Title:    "Passkey Assertion Verification Incident Runbook",
		Summary:  "Rotate RP ID origin certificates and validate WebAuthn attestation roots.",
		Severity: "sev1",
	}
	if err := mvc.Model[mvcIncidentRunbook](app).Create(ctx, rb1); err != nil {
		t.Fatalf("Create rb1: %v", err)
	}
	if err := mvc.MorphedByMany[mvcPolyTag](app, tagWebAuthn, "Runbooks").Attach(ctx, []string{rb1.ID}, nil); err != nil {
		t.Fatalf("MorphedByMany Attach rb1: %v", err)
	}

	// Verify MorphedByMany eager loading on mvcPolyTag (both Docs and Runbooks share mvc_taggables!)
	loadedTag, err := mvc.Model[mvcPolyTag](app).
		With("Docs", "Runbooks").
		WithCount("Docs", "Runbooks").
		Find(ctx, tagWebAuthn.ID)
	if err != nil {
		t.Fatalf("Find tagWebAuthn: %v", err)
	}
	if loadedTag.DocsCount != 1 || loadedTag.RunbooksCount != 1 || len(loadedTag.Docs) != 1 || loadedTag.Docs[0].ID != doc1.ID || len(loadedTag.Runbooks) != 1 || loadedTag.Runbooks[0].ID != rb1.ID {
		t.Fatalf("expected tagWebAuthn to have 1 Doc (%s) and 1 Runbook (%s), got %+v", doc1.ID, rb1.ID, loadedTag)
	}

	// 3. Transaction Rollback Safety: a rolled-back Create MUST NOT enter app.Search or app.Vectors!
	_ = app.DB.WithTx(ctx, func(tx *store.Tx) error {
		ghost := &mvcKnowledgeDoc{
			ID:       "doc-ghost-rollback",
			Title:    "Rolled Back Quantum Hypervisor Secret",
			Body:     "This rolled back transaction must never appear in BM25F or HNSW vector indices.",
			Category: "classified",
			Status:   "published",
		}
		if err := mvc.ModelTx[mvcKnowledgeDoc](tx).Create(ctx, ghost); err != nil {
			return err
		}
		return errors.New("simulated transaction rollback")
	})

	ghostRAG, err := app.HybridSearchRAG(ctx, "Quantum Hypervisor Secret", 5)
	if err != nil {
		t.Fatalf("HybridSearchRAG for ghost query failed: %v", err)
	}
	for _, h := range ghostRAG.Hits {
		if h.ID == "doc-ghost-rollback" {
			t.Fatalf("rolled-back record doc-ghost-rollback leaked into HybridRAG index: %+v", h)
		}
	}

	// 4. Verify HybridSearchRAG Filtered by Polymorphic Tag Facet ("tags": ["webauthn"])
	ragRes, err := app.HybridSearchRAGFiltered(
		ctx,
		"COSE ES256 resident discoverable credentials",
		3,
		map[string][]string{"tags": {"webauthn"}},
		nil,
	)
	if err != nil {
		t.Fatalf("HybridSearchRAGFiltered failed: %v", err)
	}
	if len(ragRes.Hits) == 0 || ragRes.Hits[0].ID != "doc-passkeys" {
		t.Fatalf("expected top hit doc-passkeys, got %+v", ragRes.Hits)
	}
	if ragRes.Hits[0].BM25Rank == 0 || ragRes.Hits[0].VectorRank == 0 {
		t.Fatalf("expected both BM25Rank and VectorRank > 0 on top hit, got %+v", ragRes.Hits[0])
	}
	if ragRes.Hits[0].Metadata["tags"] != "webauthn" {
		t.Fatalf("expected polymorphic tag metadata 'webauthn' on top hit, got %+v", ragRes.Hits[0].Metadata)
	}
	if ragRes.Answer == "" {
		t.Fatalf("expected synthesized AI answer in ragRes")
	}

	// 5. ConditionalSearchable (ShouldBeSearchable() == false): archiving doc2 automatically removes it from app.Search & app.Vectors!
	if _, err := mvc.Model[mvcKnowledgeDoc](app).Update(ctx, doc2.ID, map[string]any{"status": "archived"}); err != nil {
		t.Fatalf("Update doc2 status=archived: %v", err)
	}
	walRAG, err := app.HybridSearchRAG(ctx, "CRC32 Write-Ahead Log torn tail", 5)
	if err != nil {
		t.Fatalf("HybridSearchRAG after archiving doc2: %v", err)
	}
	for _, h := range walRAG.Hits {
		if h.ID == doc2.ID {
			t.Fatalf("expected archived doc2 to be automatically removed from HybridRAG indices, but still found hit: %+v", h)
		}
	}

	// Restore doc2 back to "published" -> automatically re-indexed into app.Search & app.Vectors!
	if _, err := mvc.Model[mvcKnowledgeDoc](app).Update(ctx, doc2.ID, map[string]any{"status": "published"}); err != nil {
		t.Fatalf("Update doc2 status=published: %v", err)
	}

	// 6. Verify Multiprotocol Unified Server ("eloquent.rag.search" on WS and "ELOQUENT.RAG.SEARCH" on TCP & UDP) on the shared port!
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	addr := app.UnifiedServer.Addr()

	// 6a. WebSocket: "eloquent.rag.search"
	uniWS, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS failed: %v", err)
	}
	defer uniWS.Close(rawunified.CloseNormalClosure, "done")

	wsEnv, err := uniWS.Call(ctx, "eloquent.rag.search", mvc.HybridRAGSearchSpec{
		Query:       "COSE ES256 discoverable credentials",
		TopK:        2,
		TermFilters: map[string][]string{"tags": {"webauthn"}},
	})
	if err != nil {
		t.Fatalf("WS eloquent.rag.search failed: %v", err)
	}
	var wsRAG mvc.HybridRAGResponse
	if err := json.Unmarshal(wsEnv.Payload, &wsRAG); err != nil {
		t.Fatalf("unmarshal wsRAG: %v", err)
	}
	if len(wsRAG.Hits) == 0 || wsRAG.Hits[0].ID != "doc-passkeys" || wsRAG.Answer == "" {
		t.Fatalf("unexpected WS RAG response: %+v", wsRAG)
	}

	// 6b. TCP: "ELOQUENT.RAG.SEARCH"
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient failed: %v", err)
	}
	defer tcpClient.Close()

	var tcpRAG mvc.HybridRAGResponse
	if _, err := tcpClient.CallJSON(ctx, "ELOQUENT.RAG.SEARCH", mvc.HybridRAGSearchSpec{
		Query:       "CRC32 Write-Ahead Log crash recovery",
		TopK:        2,
		TermFilters: map[string][]string{"tags": {"wal-storage"}},
	}, &tcpRAG); err != nil {
		t.Fatalf("TCP ELOQUENT.RAG.SEARCH failed: %v", err)
	}
	if len(tcpRAG.Hits) == 0 || tcpRAG.Hits[0].ID != "doc-wal" || tcpRAG.Answer == "" {
		t.Fatalf("unexpected TCP RAG response: %+v", tcpRAG)
	}

	// 6c. UDP: "ELOQUENT.RAG.SEARCH"
	udpClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient failed: %v", err)
	}
	defer udpClient.Close()

	var udpRAG mvc.HybridRAGResponse
	if _, err := udpClient.CallJSON(ctx, "ELOQUENT.RAG.SEARCH", mvc.HybridRAGSearchSpec{
		Query: "FIDO2 WebAuthn Hardware Passkeys",
		TopK:  2,
	}, &udpRAG); err != nil {
		t.Fatalf("UDP ELOQUENT.RAG.SEARCH failed: %v", err)
	}
	if len(udpRAG.Hits) == 0 || udpRAG.Hits[0].ID != "doc-passkeys" {
		t.Fatalf("unexpected UDP RAG response: %+v", udpRAG)
	}

	// 7. Delete doc2 -> automatically removes doc2 from both app.Search and app.Vectors!
	if err := mvc.Model[mvcKnowledgeDoc](app).Delete(ctx, doc2.ID); err != nil {
		t.Fatalf("Delete doc2: %v", err)
	}
	afterDeleteRAG, err := app.HybridSearchRAG(ctx, "CRC32 Write-Ahead Log", 5)
	if err != nil {
		t.Fatalf("HybridSearchRAG after Delete: %v", err)
	}
	for _, h := range afterDeleteRAG.Hits {
		if h.ID == doc2.ID {
			t.Fatalf("expected deleted doc2 to be removed from HybridRAG indices, found: %+v", h)
		}
	}
}

func TestMVCEloquentTimeTravelDiffInspectionAuditReplayAndPointInTimeRecovery(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "MVCTimeTravelTest",
		"APP_ENV":    "testing",
		"APP_SECRET": "super-secret-mvc-timetravel-key-32b!",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	if err := mvc.AutoMigrate[mvcWorkspace](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcWorkspace: %v", err)
	}
	if err := mvc.AutoMigrate[mvcTicket](ctx, app); err != nil {
		t.Fatalf("AutoMigrate mvcTicket: %v", err)
	}

	// Step 1 (Tx 1): Create workspace V1 + 1 ticket
	ws := mvcWorkspace{
		ID:         "ws-tt-1",
		Name:       "Chrono Core V1",
		Slug:       "chrono-core",
		WebhookKey: "whsec_v1",
		Active:     true,
	}
	if err := mvc.Model[mvcWorkspace](app).Create(ctx, &ws); err != nil {
		t.Fatalf("Create ws v1: %v", err)
	}
	tkt1 := mvcTicket{
		ID:          "tkt-tt-1",
		WorkspaceID: ws.ID,
		Title:       "Initial Ticket V1",
		Priority:    1,
	}
	if err := mvc.Model[mvcTicket](app).WithoutEvents().Create(ctx, &tkt1); err != nil {
		t.Fatalf("Create tkt1: %v", err)
	}
	tx1 := app.DB.LastTxID()
	time.Sleep(15 * time.Millisecond)
	ts1 := time.Now().UTC()
	time.Sleep(15 * time.Millisecond)

	// Step 2 (Tx 2): Update workspace to V2 + add 2nd ticket
	if _, err := mvc.Model[mvcWorkspace](app).Update(ctx, ws.ID, map[string]any{
		"name":        "Chrono Core V2",
		"webhook_key": "whsec_v2",
	}); err != nil {
		t.Fatalf("Update ws v2: %v", err)
	}
	txWSUpdateV2 := app.DB.LastTxID()
	tkt2 := mvcTicket{
		ID:          "tkt-tt-2",
		WorkspaceID: ws.ID,
		Title:       "Second Ticket V2",
		Priority:    2,
	}
	if err := mvc.Model[mvcTicket](app).WithoutEvents().Create(ctx, &tkt2); err != nil {
		t.Fatalf("Create tkt2: %v", err)
	}
	tx2 := app.DB.LastTxID()
	time.Sleep(15 * time.Millisecond)
	ts2 := time.Now().UTC()
	time.Sleep(15 * time.Millisecond)

	// Step 3 (Tx 3): Update workspace to V3 and delete tkt1
	if _, err := mvc.Model[mvcWorkspace](app).Update(ctx, ws.ID, map[string]any{
		"name":   "Chrono Core V3",
		"active": false,
	}); err != nil {
		t.Fatalf("Update ws v3: %v", err)
	}
	if err := mvc.Model[mvcTicket](app).WithoutEvents().Delete(ctx, tkt1.ID); err != nil {
		t.Fatalf("Delete tkt1: %v", err)
	}
	tx3 := app.DB.LastTxID()

	// 1. Verify direct MVC time-travel queries (AsOfTx & AsOfTime) with eager loading
	wsAtTx1, err := mvc.Model[mvcWorkspace](app).
		AsOfTx(tx1).
		With("Tickets").
		WithCount("Tickets").
		Find(ctx, ws.ID)
	if err != nil {
		t.Fatalf("AsOfTx(tx1) Find failed: %v", err)
	}
	if wsAtTx1.Name != "Chrono Core V1" || wsAtTx1.TicketCount != 1 || len(wsAtTx1.Tickets) != 1 {
		t.Fatalf("AsOfTx(tx1) mismatch: %+v", wsAtTx1)
	}

	wsAtTs2, err := mvc.Model[mvcWorkspace](app).
		AsOfTime(ts2).
		With("Tickets").
		WithCount("Tickets").
		Find(ctx, ws.ID)
	if err != nil {
		t.Fatalf("AsOfTime(ts2) Find failed: %v", err)
	}
	if wsAtTs2.Name != "Chrono Core V2" || wsAtTs2.TicketCount != 2 || len(wsAtTs2.Tickets) != 2 {
		t.Fatalf("AsOfTime(ts2) mismatch: %+v", wsAtTs2)
	}

	// 2. Verify mvc.ModelHistory, mvc.InspectTxDiff, mvc.DiffBetweenTx, and mvc.ReplayAuditLog
	history, err := mvc.ModelHistory[mvcWorkspace](ctx, app, ws.ID)
	if err != nil || len(history) != 5 {
		t.Fatalf("expected 5 versions in mvc.ModelHistory (create + 2 updates + 2 child touches=Workspace), got %d (err=%v)", len(history), err)
	}
	if history[0].ChangeType != "created" || history[0].Model == nil || history[0].Model.Name != "Chrono Core V1" {
		t.Fatalf("unexpected initial version in mvc.ModelHistory: %+v", history[0])
	}
	if history[len(history)-1].Model == nil || history[len(history)-1].Model.Name != "Chrono Core V3" {
		t.Fatalf("unexpected latest version in mvc.ModelHistory: %+v", history[len(history)-1])
	}
	txEntry, err := mvc.InspectTxDiff(app, txWSUpdateV2)
	if err != nil || len(txEntry.Diffs) != 1 || txEntry.Diffs[0].RecordID != ws.ID {
		t.Fatalf("mvc.InspectTxDiff mismatch: %+v (err=%v)", txEntry, err)
	}
	rangeDiffs, err := mvc.DiffBetweenTx(app, tx1, tx3)
	if err != nil || len(rangeDiffs) != 3 {
		t.Fatalf("expected 3 net record diffs between tx1 and tx3 (ws updated, tkt1 deleted, tkt2 created), got %d (err=%v)", len(rangeDiffs), err)
	}
	var auditCount int
	replayed, err := mvc.ReplayAuditLog(ctx, app, tx1, tx3, func(entry store.TxAuditEntry) error {
		auditCount++
		return nil
	})
	if err != nil || replayed == 0 || replayed != auditCount {
		t.Fatalf("mvc.ReplayAuditLog mismatch: replayed=%d auditCount=%d err=%v", replayed, auditCount, err)
	}

	// 3. Verify Multiprotocol Unified Server Time-Travel, Diff, History & PITR across WS, TCP, UDP & HTTP
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	addr := app.UnifiedServer.Addr()

	// 3a. WebSocket: "eloquent.time_travel.query" & "eloquent.tx.diff"
	uniWS, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS failed: %v", err)
	}
	defer uniWS.Close(rawunified.CloseNormalClosure, "done")

	wsTTEnv, err := uniWS.Call(ctx, "eloquent.time_travel.query", store.LiveQuerySpec{
		Table:     "mvc_workspaces",
		AsOfTx:    tx1,
		With:      []string{"Tickets"},
		WithCount: []string{"Tickets"},
	})
	if err != nil {
		t.Fatalf("WS eloquent.time_travel.query failed: %v", err)
	}
	var wsTTResp struct {
		Count int              `json:"count"`
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(wsTTEnv.Payload, &wsTTResp); err != nil {
		t.Fatalf("unmarshal wsTTResp: %v", err)
	}
	if wsTTResp.Count != 1 || wsTTResp.Items[0]["name"] != "Chrono Core V1" {
		t.Fatalf("unexpected WS time-travel response: %+v", wsTTResp)
	}

	wsDiffEnv, err := uniWS.Call(ctx, "eloquent.tx.diff", mvc.TxDiffRequest{
		FromTxID: tx1,
		ToTxID:   tx3,
	})
	if err != nil {
		t.Fatalf("WS eloquent.tx.diff failed: %v", err)
	}
	var wsDiffResp struct {
		Mode  string             `json:"mode"`
		Count int                `json:"count"`
		Diffs []store.RecordDiff `json:"diffs"`
	}
	if err := json.Unmarshal(wsDiffEnv.Payload, &wsDiffResp); err != nil {
		t.Fatalf("unmarshal wsDiffResp: %v", err)
	}
	if wsDiffResp.Mode != "range" || wsDiffResp.Count != 3 {
		t.Fatalf("unexpected WS tx.diff response: %+v", wsDiffResp)
	}

	// 3b. TCP Envelope v1: "ELOQUENT.TIME_TRAVEL.QUERY" & "ELOQUENT.TX.HISTORY"
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer tcpClient.Close()

	var tcpTTResp struct {
		Table    string           `json:"table"`
		AsOfTx   uint64           `json:"as_of_tx"`
		AsOfTime string           `json:"as_of_time"`
		Count    int              `json:"count"`
		Items    []map[string]any `json:"items"`
	}
	if _, err := tcpClient.CallJSON(ctx, "ELOQUENT.TIME_TRAVEL.QUERY", store.LiveQuerySpec{
		Table:     "mvc_workspaces",
		AsOfTime:  ts2.Format(time.RFC3339Nano),
		With:      []string{"Tickets"},
		WithCount: []string{"Tickets"},
	}, &tcpTTResp); err != nil {
		t.Fatalf("TCP ELOQUENT.TIME_TRAVEL.QUERY failed: %v", err)
	}
	if tcpTTResp.Count != 1 || tcpTTResp.Items[0]["name"] != "Chrono Core V2" {
		t.Fatalf("unexpected TCP time-travel response: %+v", tcpTTResp)
	}

	var tcpHistResp struct {
		SinceTxID uint64               `json:"since_tx_id"`
		Count     int                  `json:"count"`
		Entries   []store.TxAuditEntry `json:"entries"`
	}
	if _, err := tcpClient.CallJSON(ctx, "ELOQUENT.TX.HISTORY", map[string]any{
		"since_tx_id": tx1,
	}, &tcpHistResp); err != nil {
		t.Fatalf("TCP ELOQUENT.TX.HISTORY failed: %v", err)
	}
	if tcpHistResp.Count == 0 {
		t.Fatalf("expected non-empty TCP tx.history entries")
	}

	// 3c. UDP Envelope v1: "ELOQUENT.TIME_TRAVEL.QUERY" & "ELOQUENT.PITR.RECOVER"
	udpClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer udpClient.Close()

	var udpTTResp struct {
		Count int              `json:"count"`
		Items []map[string]any `json:"items"`
	}
	if _, err := udpClient.CallJSON(ctx, "ELOQUENT.TIME_TRAVEL.QUERY", store.LiveQuerySpec{
		Table:    "mvc_workspaces",
		AsOfTime: ts1.Format(time.RFC3339Nano),
	}, &udpTTResp); err != nil {
		t.Fatalf("UDP ELOQUENT.TIME_TRAVEL.QUERY failed: %v", err)
	}
	if udpTTResp.Count != 1 || udpTTResp.Items[0]["name"] != "Chrono Core V1" {
		t.Fatalf("unexpected UDP time-travel response: %+v", udpTTResp)
	}

	// Trigger Point-in-Time Recovery to tx2 over UDP!
	var udpPITRResp struct {
		Recovered     bool   `json:"recovered"`
		TargetTxID    uint64 `json:"target_tx_id"`
		RecoveredTxID uint64 `json:"recovered_tx_id"`
	}
	if _, err := udpClient.CallJSON(ctx, "ELOQUENT.PITR.RECOVER", mvc.PITRRecoverRequest{
		TargetTxID: tx2,
	}, &udpPITRResp); err != nil {
		t.Fatalf("UDP ELOQUENT.PITR.RECOVER failed: %v", err)
	}
	if !udpPITRResp.Recovered || udpPITRResp.TargetTxID != tx2 || udpPITRResp.RecoveredTxID <= tx3 {
		t.Fatalf("unexpected UDP PITR response: %+v", udpPITRResp)
	}

	// Verify current head state is now restored to tx2 ("Chrono Core V2" with 2 tickets, including restored tkt-tt-1!)
	headAfterUDPPITR, err := mvc.Model[mvcWorkspace](app).With("Tickets").WithCount("Tickets").Find(ctx, ws.ID)
	if err != nil || headAfterUDPPITR.Name != "Chrono Core V2" || headAfterUDPPITR.TicketCount != 2 {
		t.Fatalf("expected head state restored to tx2 after UDP PITR, got %+v (err=%v)", headAfterUDPPITR, err)
	}

	// 3d. HTTP: POST /api/eloquent/time-travel, GET /api/eloquent/tx/diff, and POST /api/eloquent/pitr/recover
	ttBody, _ := json.Marshal(store.LiveQuerySpec{
		Table:  "mvc_workspaces",
		AsOfTx: tx3,
	})
	httpTTReq := httptest.NewRequest(http.MethodPost, "/api/eloquent/time-travel", bytes.NewReader(ttBody))
	httpTTReq.Header.Set("Content-Type", "application/json")
	httpTTReq.Header.Set("X-Requested-With", "RawGo-Test")
	requesttest.AddCSRF(t, app.CSRF, httpTTReq)
	httpTTRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, httpTTRec, httpTTReq)
	if httpTTRec.Code != http.StatusOK || !strings.Contains(httpTTRec.Body.String(), "Chrono Core V3") {
		t.Fatalf("HTTP /api/eloquent/time-travel failed: status=%d body=%s", httpTTRec.Code, httpTTRec.Body.String())
	}

	httpDiffReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/eloquent/tx/diff?tx_id=%d", txWSUpdateV2), nil)
	httpDiffRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, httpDiffRec, httpDiffReq)
	if httpDiffRec.Code != http.StatusOK || !strings.Contains(httpDiffRec.Body.String(), "Chrono Core V2") {
		t.Fatalf("HTTP /api/eloquent/tx/diff failed: status=%d body=%s", httpDiffRec.Code, httpDiffRec.Body.String())
	}

	pitrBody, _ := json.Marshal(mvc.PITRRecoverRequest{
		TargetTime: ts1.Format(time.RFC3339Nano),
	})
	httpPITRReq := httptest.NewRequest(http.MethodPost, "/api/eloquent/pitr/recover", bytes.NewReader(pitrBody))
	httpPITRReq.Header.Set("Content-Type", "application/json")
	httpPITRReq.Header.Set("X-Requested-With", "RawGo-Test")
	requesttest.AddCSRF(t, app.CSRF, httpPITRReq)
	httpPITRRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, httpPITRRec, httpPITRReq)
	if httpPITRRec.Code != http.StatusOK {
		t.Fatalf("HTTP /api/eloquent/pitr/recover failed: status=%d body=%s", httpPITRRec.Code, httpPITRRec.Body.String())
	}

	// Verify current head state is now restored to ts1 / tx1 ("Chrono Core V1" with 1 ticket!)
	headAfterHTTPPITR, err := mvc.Model[mvcWorkspace](app).With("Tickets").WithCount("Tickets").Find(ctx, ws.ID)
	if err != nil || headAfterHTTPPITR.Name != "Chrono Core V1" || headAfterHTTPPITR.TicketCount != 1 {
		t.Fatalf("expected head state restored to ts1/tx1 after HTTP PITR, got %+v (err=%v)", headAfterHTTPPITR, err)
	}
}

type mvcVaultAccount struct {
	ID            string            `db:"id,primary"`
	Name          string            `db:"name,required"`
	Email         string            `db:"encrypted,blind_index=email_bidx,unique"`
	APISecret     string            `db:"api_secret,encrypted=chacha20-poly1305,blind_index=api_secret_bidx,hidden"`
	RecoverySeed  string            `db:"recovery_seed,encrypted=xchacha20-poly1305,hidden"`
	EncryptedMeta map[string]string `db:"encrypted_meta,cast=encrypted_json,cipher=chacha20-poly1305"`
	CreatedAt     time.Time         `db:"created_at,auto_now_add"`
	UpdatedAt     time.Time         `db:"updated_at,auto_now"`
}

func (mvcVaultAccount) TableName() string { return "mvc_vault_accounts" }

func TestMVCEloquentEncryptedColumnsBlindIndexAndKeyRotation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":     "RawGo-Crypto-Vault-Test",
		"APP_ENV":      "testing",
		"APP_SECRET":   "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"UNIFIED_ADDR": "127.0.0.1:0",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.Crypto == nil || app.Crypto.PrimaryKeyID() != "k1" {
		t.Fatalf("expected app.Crypto initialized with PrimaryKeyID 'k1'")
	}

	if err := mvc.AutoMigrate[mvcVaultAccount](ctx, app); err != nil {
		t.Fatalf("AutoMigrate[mvcVaultAccount]: %v", err)
	}

	// 1. Insert 2 accounts using mvc.Model[mvcVaultAccount](app)
	acc1 := mvcVaultAccount{
		Name:          "Grace Hopper",
		Email:         "Grace.Hopper@Navy.MIL",
		APISecret:     "sk_live_cobol_compiler_001",
		RecoverySeed:  "nanosecond-wire-bundle-alpha",
		EncryptedMeta: map[string]string{"clearance": "top-secret", "station": "pentagon"},
	}
	if err := mvc.Model[mvcVaultAccount](app).Create(ctx, &acc1); err != nil {
		t.Fatalf("Create acc1: %v", err)
	}
	acc2 := mvcVaultAccount{
		Name:          "Katherine Johnson",
		Email:         "katherine@nasa.gov",
		APISecret:     "sk_live_orbital_mechanics_002",
		RecoverySeed:  "apollo-trajectory-beta",
		EncryptedMeta: map[string]string{"clearance": "directorate", "station": "langley"},
	}
	if err := mvc.Model[mvcVaultAccount](app).Create(ctx, &acc2); err != nil {
		t.Fatalf("Create acc2: %v", err)
	}

	// Verify raw database storage contains AEAD envelopes and HMAC blind indexes under k1
	_ = app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		raw, err := tx.Get("mvc_vault_accounts", acc1.ID)
		if err != nil {
			t.Fatalf("tx.Get acc1: %v", err)
		}
		if !strings.HasPrefix(raw.String("email"), "enc:v1:k1:aes-256-gcm:") {
			t.Fatalf("expected enc:v1:k1:aes-256-gcm: on email, got %q", raw.String("email"))
		}
		if !strings.HasPrefix(raw.String("api_secret"), "enc:v1:k1:chacha20-poly1305:") {
			t.Fatalf("expected enc:v1:k1:chacha20-poly1305: on api_secret, got %q", raw.String("api_secret"))
		}
		if !strings.HasPrefix(raw.String("recovery_seed"), "enc:v1:k1:xchacha20-poly1305:") {
			t.Fatalf("expected enc:v1:k1:xchacha20-poly1305: on recovery_seed, got %q", raw.String("recovery_seed"))
		}
		if !strings.HasPrefix(raw.String("email_bidx"), "bidx:v1:k1:") || !strings.HasPrefix(raw.String("api_secret_bidx"), "bidx:v1:k1:") {
			t.Fatalf("expected bidx:v1:k1: blind indexes, got email_bidx=%q api_secret_bidx=%q", raw.String("email_bidx"), raw.String("api_secret_bidx"))
		}
		return nil
	})

	// 2. Search via blind indexes (case-insensitive email & exact API secret)
	foundGrace, err := mvc.Model[mvcVaultAccount](app).WhereEq("email", "grace.hopper@navy.mil").First(ctx)
	if err != nil || foundGrace.ID != acc1.ID || foundGrace.APISecret != "sk_live_cobol_compiler_001" {
		t.Fatalf("WhereEq('email') blind index lookup failed: %+v (err=%v)", foundGrace, err)
	}
	foundKath, err := mvc.Model[mvcVaultAccount](app).WhereBlind("api_secret", "sk_live_orbital_mechanics_002").First(ctx)
	if err != nil || foundKath.ID != acc2.ID || foundKath.EncryptedMeta["station"] != "langley" {
		t.Fatalf("WhereBlind('api_secret') lookup failed: %+v (err=%v)", foundKath, err)
	}

	// 3. Rotate key ring to k2 (ChaCha20-Poly1305) and re-encrypt mvc_vault_accounts via HTTP POST /_rawgo/crypto/rotate
	rotPayload, _ := json.Marshal(map[string]any{
		"key_id":     "k2",
		"key_secret": "k2-mvc-quantum-vault-key-32-byte",
		"algorithm":  string(crypto.ChaCha20Poly1305),
		"tables":     []string{"mvc_vault_accounts"},
	})
	rotReq := httptest.NewRequest(http.MethodPost, "/_rawgo/crypto/rotate", bytes.NewReader(rotPayload))
	rotReq.Header.Set("Content-Type", "application/json")
	rotReq.Header.Set("X-Requested-With", "RawGo-Test")
	requesttest.AddCSRF(t, app.CSRF, rotReq)
	rotRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rotRec, rotReq)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("POST /_rawgo/crypto/rotate failed: status=%d body=%s", rotRec.Code, rotRec.Body.String())
	}

	var rotResp struct {
		OK               bool                      `json:"ok"`
		PrimaryKeyID     string                    `json:"primary_key_id"`
		PrimaryAlgorithm string                    `json:"primary_algorithm"`
		Reports          []store.KeyRotationReport `json:"reports"`
	}
	if err := json.Unmarshal(rotRec.Body.Bytes(), &rotResp); err != nil {
		t.Fatalf("decode rotate response: %v", err)
	}
	if !rotResp.OK || rotResp.PrimaryKeyID != "k2" || len(rotResp.Reports) != 1 || rotResp.Reports[0].RecordsRotated != 2 {
		t.Fatalf("unexpected rotate response: %+v", rotResp)
	}

	// Verify raw storage is now encrypted and blind-indexed under k2
	_ = app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		raw, err := tx.Get("mvc_vault_accounts", acc1.ID)
		if err != nil {
			t.Fatalf("tx.Get acc1 after rotation: %v", err)
		}
		if !strings.HasPrefix(raw.String("email"), "enc:v1:k2:chacha20-poly1305:") {
			t.Fatalf("expected rotated email to use enc:v1:k2:chacha20-poly1305:, got %q", raw.String("email"))
		}
		if !strings.HasPrefix(raw.String("email_bidx"), "bidx:v1:k2:") {
			t.Fatalf("expected rotated email_bidx to use bidx:v1:k2:, got %q", raw.String("email_bidx"))
		}
		return nil
	})

	// 4. Verify TCP Envelope v1 CRYPTO.STATUS and CRYPTO.BLIND_INDEX on the shared unified port
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	tcpAddr := app.UnifiedServer.Addr()
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(tcpAddr))
	if err != nil {
		t.Fatalf("NewTCPClient(%s): %v", tcpAddr, err)
	}
	defer tcpClient.Close()

	var tcpStatus map[string]any
	if _, err := tcpClient.CallJSON(ctx, "CRYPTO.STATUS", nil, &tcpStatus); err != nil {
		t.Fatalf("TCP CRYPTO.STATUS: %v", err)
	}
	if tcpStatus["primary_key_id"] != "k2" {
		t.Fatalf("expected TCP CRYPTO.STATUS primary_key_id=k2, got %+v", tcpStatus)
	}

	var tcpBidx struct {
		OK           bool     `json:"ok"`
		Table        string   `json:"table"`
		Column       string   `json:"column"`
		PrimaryKeyID string   `json:"primary_key_id"`
		BlindIndex   string   `json:"blind_index"`
		Candidates   []string `json:"candidates"`
	}
	if _, err := tcpClient.CallJSON(ctx, "CRYPTO.BLIND_INDEX", map[string]any{
		"table":     "mvc_vault_accounts",
		"column":    "email_bidx",
		"plaintext": "Grace.Hopper@Navy.MIL",
	}, &tcpBidx); err != nil {
		t.Fatalf("TCP CRYPTO.BLIND_INDEX: %v", err)
	}
	if !tcpBidx.OK || !strings.HasPrefix(tcpBidx.BlindIndex, "bidx:v1:k2:") || len(tcpBidx.Candidates) != 2 {
		t.Fatalf("expected active k2 blind index and 2 candidates (k2, k1), got %+v", tcpBidx)
	}

	// Verify rotated records still query & decrypt cleanly via Eloquent
	afterRot, err := mvc.Model[mvcVaultAccount](app).WhereEq("email", "grace.hopper@navy.mil").First(ctx)
	if err != nil || afterRot.RecoverySeed != "nanosecond-wire-bundle-alpha" || afterRot.EncryptedMeta["clearance"] != "top-secret" {
		t.Fatalf("expected decrypted Grace Hopper after rotation, got %+v (err=%v)", afterRot, err)
	}
}

type mvcTenantDocument struct {
	ID            string            `db:"id,primary" json:"id"`
	TenantID      string            `db:"tenant_id,rls" json:"tenant_id"`
	Title         string            `db:"title,required" json:"title"`
	Body          string            `db:"body,required" json:"body"`
	ContactEmail  string            `db:"contact_email,encrypted,blind_index=email_bidx" json:"contact_email"`
	SecretPayload string            `db:"secret_payload,encrypted=chacha20-poly1305,blind_index=secret_bidx" json:"secret_payload"`
	Confidential  map[string]string `db:"confidential,cast=encrypted_json" json:"confidential"`
	CreatedAt     time.Time         `db:"created_at,auto_now_add" json:"created_at"`
	UpdatedAt     time.Time         `db:"updated_at,auto_now" json:"updated_at"`
}

func (mvcTenantDocument) TableName() string { return "mvc_tenant_documents" }

func TestMVCMultiTenantRLSCryptographicIsolationLiveQueryGraphQLAndRAG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":     "RawGo-MultiTenant-RLS-Test",
		"APP_ENV":      "testing",
		"APP_SECRET":   "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
		"UNIFIED_ADDR": "127.0.0.1:0",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	if err := mvc.AutoMigrate[mvcTenantDocument](ctx, app); err != nil {
		t.Fatalf("AutoMigrate[mvcTenantDocument]: %v", err)
	}
	mvc.RegisterGraphQLModel[mvcTenantDocument](app, mvc.GraphQLModelConfig[mvcTenantDocument]{
		TypeName: "TenantDocument",
		Singular: "tenantDocument",
		Plural:   "tenantDocuments",
	})
	unsubRAG := mvc.ObserveHybridRAG[mvcTenantDocument](app)
	defer unsubRAG()

	// 1. Unscoped Eloquent and GraphQL operations must fail with ErrTenantRequired
	if _, err := mvc.Model[mvcTenantDocument](app).Get(ctx); !errors.Is(err, mvc.ErrTenantRequired) {
		t.Fatalf("expected unscoped Get to fail with ErrTenantRequired, got %v", err)
	}
	unscopedGQL := app.GraphQL.Execute(ctx, graphql.Request{
		Query: `query { tenantDocuments { id title } }`,
	})
	if !unscopedGQL.HasErrors() {
		t.Fatalf("expected unscoped GraphQL query on RLS model to fail with error")
	}

	ctxAlpha := mvc.WithTenant(ctx, "tenant-alpha")
	ctxBeta := mvc.WithTenant(ctx, "tenant-beta")

	// 2. Subscribe LiveQuery & GraphQL Subscription for tenant-alpha before inserting records
	alphaLiveEvents := make(chan store.LiveQueryDelta, 8)
	_, unsubAlphaLive, err := app.DB.LiveQueries().Subscribe(ctxAlpha, store.LiveQuerySpec{
		Table: "mvc_tenant_documents",
	}, func(_ context.Context, d store.LiveQueryDelta) {
		alphaLiveEvents <- d
	})
	if err != nil {
		t.Fatalf("LiveQueries().Subscribe(ctxAlpha): %v", err)
	}
	defer unsubAlphaLive()

	alphaGQLSubCh, err := app.GraphQL.Subscribe(ctxAlpha, graphql.Request{
		Query: `subscription { tenantDocumentEvents(stage: "created") }`,
	})
	if err != nil {
		t.Fatalf("GraphQL.Subscribe(ctxAlpha): %v", err)
	}

	// 3. Create records for tenant-alpha and tenant-beta with IDENTICAL email & secret payload
	docAlpha := mvcTenantDocument{
		Title:         "Alpha Sovereign Architecture",
		Body:          "Alpha orbital telemetry protocol with zero-knowledge encryption.",
		ContactEmail:  "security@shared-enterprise.io",
		SecretPayload: "shared-plaintext-vault-token-999",
		Confidential:  map[string]string{"compartment": "alpha-core"},
	}
	if err := mvc.Model[mvcTenantDocument](app).Create(ctxAlpha, &docAlpha); err != nil {
		t.Fatalf("Create docAlpha: %v", err)
	}
	if docAlpha.TenantID != "tenant-alpha" {
		t.Fatalf("expected docAlpha.TenantID auto-populated to 'tenant-alpha', got %q", docAlpha.TenantID)
	}

	docBeta := mvcTenantDocument{
		Title:         "Beta Quantum Ledger",
		Body:          "Beta distributed settlement engine for planetary clearing.",
		ContactEmail:  "security@shared-enterprise.io",
		SecretPayload: "shared-plaintext-vault-token-999",
		Confidential:  map[string]string{"compartment": "beta-core"},
	}
	if err := mvc.Model[mvcTenantDocument](app).Create(ctxBeta, &docBeta); err != nil {
		t.Fatalf("Create docBeta: %v", err)
	}
	if docBeta.TenantID != "tenant-beta" {
		t.Fatalf("expected docBeta.TenantID auto-populated to 'tenant-beta', got %q", docBeta.TenantID)
	}

	// 4. Verify LiveQuery and GraphQL subscription for tenant-alpha ONLY received docAlpha (never docBeta!)
	select {
	case delta := <-alphaLiveEvents:
		if len(delta.Added) != 1 || fmt.Sprint(delta.Added[0]["id"]) != docAlpha.ID {
			t.Fatalf("expected alpha LiveQuery delta for docAlpha only, got %+v", delta)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for alpha LiveQuery delta")
	}
	select {
	case leak := <-alphaLiveEvents:
		t.Fatalf("cross-tenant LiveQuery leak! tenant-alpha received event from tenant-beta: %+v", leak)
	case <-time.After(60 * time.Millisecond):
	}

	select {
	case gqlEv := <-alphaGQLSubCh:
		raw, _ := json.Marshal(gqlEv.Data)
		if !strings.Contains(string(raw), docAlpha.ID) || strings.Contains(string(raw), docBeta.ID) {
			t.Fatalf("unexpected GraphQL subscription payload for tenant-alpha: %s", string(raw))
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for tenant-alpha GraphQL subscription event")
	}
	select {
	case leak := <-alphaGQLSubCh:
		t.Fatalf("cross-tenant GraphQL subscription leak! received: %+v", leak)
	case <-time.After(60 * time.Millisecond):
	}

	// 5. Verify on-disk cryptographic tenant isolation (distinct blind indexes + HKDF subkeys + tenant AAD)
	_ = app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rawAlpha, err := tx.Get("mvc_tenant_documents", docAlpha.ID)
		if err != nil {
			t.Fatalf("tx.Get docAlpha: %v", err)
		}
		rawBeta, err := tx.Get("mvc_tenant_documents", docBeta.ID)
		if err != nil {
			t.Fatalf("tx.Get docBeta: %v", err)
		}
		if rawAlpha.String("email_bidx") == rawBeta.String("email_bidx") {
			t.Fatalf("expected distinct tenant-isolated email_bidx tokens for identical email across tenants, got %q", rawAlpha.String("email_bidx"))
		}
		if rawAlpha.String("secret_bidx") == rawBeta.String("secret_bidx") {
			t.Fatalf("expected distinct tenant-isolated secret_bidx tokens across tenants, got %q", rawAlpha.String("secret_bidx"))
		}
		betaRing, err := app.TenantKeyRing("tenant-beta")
		if err != nil {
			t.Fatalf("TenantKeyRing(tenant-beta): %v", err)
		}
		if _, _, _, err := betaRing.Decrypt(rawAlpha.String("contact_email"), []byte("tenant:tenant-alpha|mvc_tenant_documents.contact_email")); err == nil {
			t.Fatalf("expected tenant-beta HKDF key ring to fail decrypting tenant-alpha ciphertext")
		}
		return nil
	})

	// 6. Verify blind-index search is strictly isolated per tenant
	foundAlpha, err := mvc.Model[mvcTenantDocument](app).WhereEq("contact_email", "security@shared-enterprise.io").Get(ctxAlpha)
	if err != nil || len(foundAlpha) != 1 || foundAlpha[0].ID != docAlpha.ID || foundAlpha[0].Confidential["compartment"] != "alpha-core" {
		t.Fatalf("expected tenant-alpha blind-index lookup to return only docAlpha, got %+v (err=%v)", foundAlpha, err)
	}
	foundBeta, err := mvc.Model[mvcTenantDocument](app).WhereEq("contact_email", "security@shared-enterprise.io").Get(ctxBeta)
	if err != nil || len(foundBeta) != 1 || foundBeta[0].ID != docBeta.ID || foundBeta[0].Confidential["compartment"] != "beta-core" {
		t.Fatalf("expected tenant-beta blind-index lookup to return only docBeta, got %+v (err=%v)", foundBeta, err)
	}

	// 7. Verify HTTP X-Tenant-ID automatic context binding on GraphQL & Crypto endpoints
	gqlBody, _ := json.Marshal(map[string]any{
		"query": `query { tenantDocuments { id tenant_id title contact_email } }`,
	})
	httpReq := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(gqlBody))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Requested-With", "RawGo-Test")
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	httpReq.Header.Set("X-Tenant-ID", "tenant-alpha")
	// Simulate a tenant already authorized by the application boundary.
	httpReq = httpReq.WithContext(store.WithTenant(httpReq.Context(), "tenant-alpha"))
	httpRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, httpRec, httpReq)
	if httpRec.Code != http.StatusOK || httpRec.Header().Get("X-Tenant-ID") != "tenant-alpha" {
		t.Fatalf("expected HTTP 200 with X-Tenant-ID=tenant-alpha, got status=%d body=%s", httpRec.Code, httpRec.Body.String())
	}
	if !strings.Contains(httpRec.Body.String(), docAlpha.ID) || strings.Contains(httpRec.Body.String(), docBeta.ID) {
		t.Fatalf("expected HTTP /graphql with X-Tenant-ID: tenant-alpha to return only docAlpha, got %s", httpRec.Body.String())
	}

	// 8. Per-tenant online key rotation for tenant-alpha via HTTP POST /_rawgo/crypto/rotate with X-Tenant-ID
	rotPayload, _ := json.Marshal(map[string]any{
		"key_id":     "k2-alpha",
		"key_secret": "alpha-dedicated-byok-secret-key-32b",
		"algorithm":  string(crypto.XChaCha20Poly1305),
		"tables":     []string{"mvc_tenant_documents"},
	})
	rotReq := httptest.NewRequest(http.MethodPost, "/_rawgo/crypto/rotate", bytes.NewReader(rotPayload))
	rotReq.Header.Set("Content-Type", "application/json")
	rotReq.Header.Set("X-Requested-With", "RawGo-Test")
	requesttest.AddCSRF(t, app.CSRF, rotReq)
	rotReq.Header.Set("X-Tenant-ID", "tenant-alpha")
	// Simulate a tenant already authorized by the application boundary.
	rotReq = rotReq.WithContext(store.WithTenant(rotReq.Context(), "tenant-alpha"))
	rotRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rotRec, rotReq)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("per-tenant POST /_rawgo/crypto/rotate failed: status=%d body=%s", rotRec.Code, rotRec.Body.String())
	}

	// Verify only tenant-alpha's record rotated to k2-alpha while tenant-beta remained on k1
	_ = app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rawAlpha, _ := tx.Get("mvc_tenant_documents", docAlpha.ID)
		rawBeta, _ := tx.Get("mvc_tenant_documents", docBeta.ID)
		if !strings.HasPrefix(rawAlpha.String("contact_email"), "enc:v1:k2-alpha:xchacha20-poly1305:") {
			t.Fatalf("expected docAlpha contact_email rotated to k2-alpha, got %q", rawAlpha.String("contact_email"))
		}
		if !strings.HasPrefix(rawBeta.String("contact_email"), "enc:v1:k1:aes-256-gcm:") {
			t.Fatalf("expected docBeta contact_email untouched on k1, got %q", rawBeta.String("contact_email"))
		}
		return nil
	})

	// 9. Verify Hybrid RAG tenant isolation (Alpha vs Beta vs Unscoped vs WithRLSBypass)
	ragAlpha, err := app.HybridSearchRAG(ctxAlpha, "orbital telemetry quantum settlement", 5)
	if err != nil {
		t.Fatalf("HybridSearchRAG(ctxAlpha): %v", err)
	}
	if ragAlpha.TenantID != "tenant-alpha" || len(ragAlpha.Hits) != 1 || ragAlpha.Hits[0].ID != docAlpha.ID {
		t.Fatalf("expected HybridSearchRAG(ctxAlpha) to return only docAlpha, got %+v", ragAlpha)
	}

	ragBeta, err := app.HybridSearchRAG(ctxBeta, "orbital telemetry quantum settlement", 5)
	if err != nil {
		t.Fatalf("HybridSearchRAG(ctxBeta): %v", err)
	}
	if ragBeta.TenantID != "tenant-beta" || len(ragBeta.Hits) != 1 || ragBeta.Hits[0].ID != docBeta.ID {
		t.Fatalf("expected HybridSearchRAG(ctxBeta) to return only docBeta, got %+v", ragBeta)
	}

	// Unscoped RAG query must NOT leak RLS tenant documents
	ragUnscoped, err := app.HybridSearchRAG(ctx, "orbital telemetry quantum settlement", 5)
	if err != nil {
		t.Fatalf("HybridSearchRAG(unscoped): %v", err)
	}
	if len(ragUnscoped.Hits) != 0 {
		t.Fatalf("expected unscoped HybridSearchRAG to return 0 RLS tenant documents, got %+v", ragUnscoped.Hits)
	}

	// Explicit WithRLSBypass can inspect across all tenants
	ragBypass, err := app.HybridSearchRAG(mvc.WithRLSBypass(ctx), "orbital telemetry quantum settlement", 5)
	if err != nil || len(ragBypass.Hits) != 2 {
		t.Fatalf("expected WithRLSBypass HybridSearchRAG to return both tenant documents, got %+v (err=%v)", ragBypass.Hits, err)
	}

	// 10. Verify TCP Envelope v1 automatic tenant propagation from ctxAlpha -> server handler
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(app.UnifiedServer.Addr()))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer tcpClient.Close()

	var tcpBidx map[string]any
	if _, err := tcpClient.CallJSON(ctxAlpha, "CRYPTO.BLIND_INDEX", map[string]any{
		"table":     "mvc_tenant_documents",
		"column":    "email_bidx",
		"plaintext": "security@shared-enterprise.io",
	}, &tcpBidx); err != nil {
		t.Fatalf("TCP CRYPTO.BLIND_INDEX with ctxAlpha: %v", err)
	}
	if tcpBidx["tenant_id"] != "tenant-alpha" || tcpBidx["primary_key_id"] != "k2-alpha" {
		t.Fatalf("expected TCP CRYPTO.BLIND_INDEX to auto-propagate tenant-alpha (primary_key_id=k2-alpha), got %+v", tcpBidx)
	}
}

type mvcAnalyticsOrder struct {
	ID         string    `db:"id,primary"`
	TenantID   string    `db:"tenant_id,rls"`
	Region     string    `db:"region,index"`
	CustomerID string    `db:"customer_id"`
	Amount     float64   `db:"amount"`
	OccurredAt time.Time `db:"occurred_at"`
}

func (mvcAnalyticsOrder) TableName() string { return "mvc_analytics_orders" }

func TestMVCColumnarAnalyticsCDCMaterializationWindowFunctionsAndClusterRollups(t *testing.T) {
	ctx := context.Background()

	// Spin up two ClusterMesh MVC nodes (nodeA and nodeB) to test both single-node real-time CDC materialization
	// and multi-node distributed scatter-gather OLAP across HTTP, WebSocket, TCP, and UDP!
	cfgA, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":        "RawGoAnalyticsNodeA",
		"APP_ENV":         "testing",
		"APP_SECRET":      "0123456789abcdef0123456789abcdef",
		"UNIFIED_ADDR":    "127.0.0.1:0",
		"CLUSTER_ID":      "analytics-mesh-v1",
		"CLUSTER_NODE_ID": "analytics-node-a",
		"CLUSTER_SECRET":  "shared-analytics-cluster-secret-key",
	}))
	if err != nil {
		t.Fatalf("config.Load cfgA: %v", err)
	}
	appA, err := mvc.New(mvc.Options{
		Config:                    cfgA,
		DataDir:                   t.TempDir(),
		EnablePersistentAnalytics: true,
	})
	if err != nil {
		t.Fatalf("mvc.New appA: %v", err)
	}
	defer appA.Shutdown(ctx)

	cfgB, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":        "RawGoAnalyticsNodeB",
		"APP_ENV":         "testing",
		"APP_SECRET":      "0123456789abcdef0123456789abcdef",
		"UNIFIED_ADDR":    "127.0.0.1:0",
		"CLUSTER_ID":      "analytics-mesh-v1",
		"CLUSTER_NODE_ID": "analytics-node-b",
		"CLUSTER_SECRET":  "shared-analytics-cluster-secret-key",
	}))
	if err != nil {
		t.Fatalf("config.Load cfgB: %v", err)
	}
	appB, err := mvc.New(mvc.Options{
		Config:  cfgB,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New appB: %v", err)
	}
	defer appB.Shutdown(ctx)

	if err := mvc.AutoMigrate[mvcAnalyticsOrder](ctx, appA); err != nil {
		t.Fatalf("AutoMigrate appA: %v", err)
	}
	if err := mvc.AutoMigrate[mvcAnalyticsOrder](ctx, appB); err != nil {
		t.Fatalf("AutoMigrate appB: %v", err)
	}

	// Register real-time Eloquent ModelEventHub -> Columnar Analytics CDC + pre-aggregated MaterializedRollup on both nodes
	rollupDef := analytics.RollupDefinition{
		Name:    "orders_by_region_hour",
		Table:   "mvc_analytics_orders",
		GroupBy: []string{"tenant_id", "region"},
		TimeBucket: &analytics.TimeBucketSpec{
			Column:   "occurred_at",
			Interval: "hour",
			Alias:    "hour_bucket",
		},
		Aggregates: []analytics.AggSpec{
			{Function: analytics.AggCount, Alias: "order_count"},
			{Function: analytics.AggSum, Column: "amount", Alias: "gross_revenue"},
			{Function: analytics.AggAvg, Column: "amount", Alias: "avg_order"},
			{Function: analytics.AggMin, Column: "amount", Alias: "min_order"},
			{Function: analytics.AggMax, Column: "amount", Alias: "max_order"},
			{Function: analytics.AggCountDistinct, Column: "customer_id", Alias: "unique_customers"},
		},
	}
	unsubA, _, err := mvc.MaterializeAnalytics[mvcAnalyticsOrder](ctx, appA, rollupDef)
	if err != nil {
		t.Fatalf("MaterializeAnalytics appA: %v", err)
	}
	defer unsubA()

	unsubB, _, err := mvc.MaterializeAnalytics[mvcAnalyticsOrder](ctx, appB, rollupDef)
	if err != nil {
		t.Fatalf("MaterializeAnalytics appB: %v", err)
	}
	defer unsubB()

	ctxAlpha := mvc.WithTenant(ctx, "tenant-alpha")
	ctxBeta := mvc.WithTenant(ctx, "tenant-beta")
	baseTime := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)

	// 1. Insert Eloquent orders on nodeA under tenant-alpha and tenant-beta -> verify real-time CDC materialization
	ordA1 := mvcAnalyticsOrder{ID: "ord-a1", Region: "us-east", CustomerID: "c1", Amount: 100.0, OccurredAt: baseTime.Add(5 * time.Minute)}
	ordA2 := mvcAnalyticsOrder{ID: "ord-a2", Region: "us-east", CustomerID: "c2", Amount: 300.0, OccurredAt: baseTime.Add(15 * time.Minute)}
	ordA3 := mvcAnalyticsOrder{ID: "ord-a3", Region: "eu-west", CustomerID: "c3", Amount: 200.0, OccurredAt: baseTime.Add(65 * time.Minute)}
	for _, o := range []*mvcAnalyticsOrder{&ordA1, &ordA2, &ordA3} {
		if err := mvc.Model[mvcAnalyticsOrder](appA).Create(ctxAlpha, o); err != nil {
			t.Fatalf("Create alpha order on appA: %v", err)
		}
	}
	// Insert a tenant-beta order on nodeA (must be isolated from tenant-alpha queries!)
	ordBeta := mvcAnalyticsOrder{ID: "ord-b1", Region: "us-east", CustomerID: "c9", Amount: 9999.0, OccurredAt: baseTime.Add(10 * time.Minute)}
	if err := mvc.Model[mvcAnalyticsOrder](appA).Create(ctxBeta, &ordBeta); err != nil {
		t.Fatalf("Create beta order on appA: %v", err)
	}

	// Verify real-time MaterializedRollup on appA for tenant-alpha (us-east hour 12:00 should have gross_revenue=400, max=300, unique=2)
	ruRes1, err := appA.QueryAnalyticsRollup(ctxAlpha, "orders_by_region_hour", analytics.QueryRequest{
		Where: []analytics.Filter{
			{Column: "region", Operator: "=", Value: "us-east"},
		},
	})
	if err != nil {
		t.Fatalf("QueryAnalyticsRollup 1: %v", err)
	}
	if !ruRes1.FromRollup || len(ruRes1.Rows) != 1 || ruRes1.Rows[0]["gross_revenue"] != 400.0 || ruRes1.Rows[0]["max_order"] != 300.0 || ruRes1.Rows[0]["unique_customers"] != int64(2) {
		t.Fatalf("unexpected initial materialized rollup for tenant-alpha: %+v", ruRes1)
	}

	// 2. Update ord-a2 in Eloquent (Amount 300 -> 150, CustomerID c2 -> c1) -> verify exact CDC retraction in MaterializedRollup!
	if _, err := mvc.Model[mvcAnalyticsOrder](appA).Update(ctxAlpha, ordA2.ID, map[string]any{
		"amount":      150.0,
		"customer_id": "c1",
	}); err != nil {
		t.Fatalf("Update ord-a2: %v", err)
	}
	ruRes2, err := appA.QueryAnalyticsRollup(ctxAlpha, "orders_by_region_hour", analytics.QueryRequest{
		Where: []analytics.Filter{
			{Column: "region", Operator: "=", Value: "us-east"},
		},
	})
	if err != nil {
		t.Fatalf("QueryAnalyticsRollup 2: %v", err)
	}
	if len(ruRes2.Rows) != 1 || ruRes2.Rows[0]["gross_revenue"] != 250.0 || ruRes2.Rows[0]["max_order"] != 150.0 || ruRes2.Rows[0]["unique_customers"] != int64(1) {
		t.Fatalf("expected CDC update to retract old 300/c2 and accumulate 150/c1, got %+v", ruRes2.Rows)
	}

	// 3. Verify cross-tenant analytics query rejection when ctxAlpha requests tenant-beta
	if _, err := appA.QueryAnalytics(ctxAlpha, analytics.QueryRequest{
		Table:    "mvc_analytics_orders",
		TenantID: "tenant-beta",
	}); !errors.Is(err, mvc.ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess when tenant-alpha queries tenant-beta analytics, got %v", err)
	}

	// 4. Start UnifiedServers on appA and appB, join ClusterMesh, and insert shard rows on appB
	if err := appA.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("appA.UnifiedServer.Start: %v", err)
	}
	if err := appB.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("appB.UnifiedServer.Start: %v", err)
	}
	if err := appA.Cluster.Join(ctx, appB.UnifiedServer.Addr()); err != nil {
		t.Fatalf("appA.Cluster.Join(appB): %v", err)
	}

	// Insert tenant-alpha orders on Shard B (nodeB)
	ordB1 := mvcAnalyticsOrder{ID: "ord-a4", Region: "us-east", CustomerID: "c4", Amount: 250.0, OccurredAt: baseTime.Add(25 * time.Minute)}
	ordB2 := mvcAnalyticsOrder{ID: "ord-a5", Region: "eu-west", CustomerID: "c3", Amount: 400.0, OccurredAt: baseTime.Add(75 * time.Minute)}
	for _, o := range []*mvcAnalyticsOrder{&ordB1, &ordB2} {
		if err := mvc.Model[mvcAnalyticsOrder](appB).Create(ctxAlpha, o); err != nil {
			t.Fatalf("Create alpha order on appB: %v", err)
		}
	}

	// 5. Execute Multiprotocol Queries (HTTP, WebSocket, TCP, UDP) including Window Functions & Distributed Cluster Scatter-Gather!
	appA.SetPrincipalResolver(func(_ context.Context, userID string) (*security.Principal, error) {
		return &security.Principal{ID: userID, Attributes: map[string]string{"tenant_id": "tenant-alpha"}}, nil
	})
	httpSrv := httptest.NewServer(appA.Router)
	defer httpSrv.Close()

	// 5a. HTTP POST /api/analytics/cluster/query with X-Tenant-ID: tenant-alpha
	// Across nodeA + nodeB for tenant-alpha:
	// - us-east: ord-a1 (100, c1), ord-a2 (150, c1), ord-a4 (250, c4) -> sum=500, avg=166.666667, unique_customers=2
	// - eu-west: ord-a3 (200, c3), ord-a5 (400, c3) -> sum=600, avg=300, unique_customers=1
	clusterQueryReq := analytics.QueryRequest{
		Table:   "mvc_analytics_orders",
		GroupBy: []string{"region"},
		Aggregates: []analytics.AggSpec{
			{Function: analytics.AggCount, Alias: "orders"},
			{Function: analytics.AggSum, Column: "amount", Alias: "total_rev"},
			{Function: analytics.AggAvg, Column: "amount", Alias: "avg_rev"},
			{Function: analytics.AggCountDistinct, Column: "customer_id", Alias: "unique_custs"},
		},
		Windows: []analytics.WindowSpec{
			{
				Function: analytics.WinRank,
				Alias:    "rev_rank",
				OrderBy:  []analytics.OrderSpec{{Column: "total_rev", Desc: true}},
			},
			{
				Function: analytics.WinPercentOfTotal,
				Column:   "total_rev",
				Alias:    "rev_share_pct",
			},
		},
		OrderBy: []analytics.OrderSpec{{Column: "total_rev", Desc: true}},
	}
	reqBytes, _ := json.Marshal(clusterQueryReq)
	httpReq, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/analytics/cluster/query", bytes.NewReader(reqBytes))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Tenant-ID", "tenant-alpha")
	// Simulate a tenant already authorized by the application boundary.
	token, err := appA.TokenSigner.Sign("analytics-reader", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpResp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("HTTP /api/analytics/cluster/query failed: %v", err)
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/analytics/cluster/query, got %d", httpResp.StatusCode)
	}
	var clusterRes analytics.QueryResult
	if err := json.NewDecoder(httpResp.Body).Decode(&clusterRes); err != nil {
		t.Fatalf("decode clusterRes: %v", err)
	}
	if !clusterRes.Federated || len(clusterRes.ParticipatingNodes) != 2 || len(clusterRes.Rows) != 2 {
		t.Fatalf("expected federated 2-node result with 2 region rows, got %+v", clusterRes)
	}
	if clusterRes.Rows[0]["region"] != "eu-west" || clusterRes.Rows[0]["total_rev"] != 600.0 || clusterRes.Rows[0]["unique_custs"] != float64(1) {
		t.Fatalf("unexpected eu-west federated row: %+v", clusterRes.Rows[0])
	}
	if clusterRes.Rows[1]["region"] != "us-east" || clusterRes.Rows[1]["total_rev"] != 500.0 || clusterRes.Rows[1]["unique_custs"] != float64(2) {
		t.Fatalf("unexpected us-east federated row: %+v", clusterRes.Rows[1])
	}

	// 5b. TCP Envelope v1 ("CLUSTER.ANALYTICS.QUERY") with automatic tenant context propagation
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(appA.UnifiedServer.Addr()))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer tcpClient.Close()

	var tcpRes analytics.QueryResult
	if _, err := tcpClient.CallJSON(ctxAlpha, "CLUSTER.ANALYTICS.QUERY", clusterQueryReq, &tcpRes); err != nil {
		t.Fatalf("TCP CLUSTER.ANALYTICS.QUERY failed: %v", err)
	}
	if !tcpRes.Federated || len(tcpRes.Rows) != 2 || tcpRes.Rows[0]["total_rev"] != 600.0 {
		t.Fatalf("unexpected TCP CLUSTER.ANALYTICS.QUERY result: %+v", tcpRes)
	}

	// 5c. UDP Envelope v1 ("ANALYTICS.ROLLUP.QUERY") with automatic tenant context propagation
	udpClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(appA.UnifiedServer.Addr()))
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer udpClient.Close()

	var udpRes analytics.QueryResult
	if _, err := udpClient.CallJSON(ctxAlpha, "ANALYTICS.ROLLUP.QUERY", analytics.QueryRequest{
		RollupName: "orders_by_region_hour",
		Where:      []analytics.Filter{{Column: "region", Operator: "=", Value: "us-east"}},
	}, &udpRes); err != nil {
		t.Fatalf("UDP ANALYTICS.ROLLUP.QUERY failed: %v", err)
	}
	if !udpRes.FromRollup || len(udpRes.Rows) != 1 || udpRes.Rows[0]["gross_revenue"] != 250.0 {
		t.Fatalf("unexpected UDP ANALYTICS.ROLLUP.QUERY result: %+v", udpRes)
	}

	// 5d. WebSocket ("analytics.query")
	wsClient, err := rawunified.DialWS(ctxAlpha, "ws://"+appA.UnifiedServer.Addr()+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer wsClient.Close(rawunified.CloseNormalClosure, "done")

	wsEnv, err := wsClient.Call(ctxAlpha, "analytics.query", analytics.QueryRequest{
		Table:    "mvc_analytics_orders",
		TenantID: "tenant-alpha",
		Aggregates: []analytics.AggSpec{
			{Function: analytics.AggSum, Column: "amount", Alias: "alpha_local_sum"},
		},
	})
	if err != nil {
		t.Fatalf("WS analytics.query failed: %v", err)
	}
	var wsRes analytics.QueryResult
	if err := json.Unmarshal(wsEnv.Payload, &wsRes); err != nil {
		t.Fatalf("unmarshal wsRes: %v", err)
	}
	if len(wsRes.Rows) != 1 || wsRes.Rows[0]["alpha_local_sum"] != 450.0 {
		t.Fatalf("expected alpha_local_sum=450.0 on nodeA via WebSocket, got %+v", wsRes.Rows)
	}
}
