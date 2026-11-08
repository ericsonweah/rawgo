package mvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"rawgo.local/mvc"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/event"
	"rawgo.local/primitives/store"
	rawunified "rawgo.local/primitives/unified"
)

type mvcWorkspace struct {
	ID          string       `db:"id,primary"`
	Name        string       `db:"name,required,cast=trim"`
	Slug        string       `db:"slug,required,unique,cast=lowercase"`
	WebhookKey  string       `db:"webhook_key,encrypted,hidden"`
	Settings    map[string]any `db:"settings,cast=json"`
	Active      bool         `db:"active,default=true"`
	Version     int          `db:"version,version"`
	CreatedAt   time.Time    `db:"created_at,auto_now_add"`
	UpdatedAt   time.Time    `db:"updated_at,auto_now"`
	Tickets     []mvcTicket  `db:"has_many=mvc_tickets,foreign_key=workspace_id"`
	Tags        []mvcTag     `db:"many_to_many=mvc_workspace_tags,foreign_key=workspace_id,related_key=tag_id"`
	TicketCount int          `db:"count_of=Tickets" json:"ticket_count"`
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


