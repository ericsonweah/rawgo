package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	showcase "github.com/ericsonweah/rawgo/examples/live-showcase"
	"github.com/ericsonweah/rawgo/primitives/live"
)

func main() {
	defaultAddr := os.Getenv("HTTP_ADDR")
	if defaultAddr == "" {
		defaultAddr = "127.0.0.1:8090"
	}
	addrFlag := flag.String("addr", defaultAddr, "HTTP/WebSocket listen address")
	flag.Parse()
	addr := *addrFlag

	secret := os.Getenv("LIVE_SECRET")
	app, err := showcase.NewShowcaseApp([]byte(secret))
	if err != nil {
		fmt.Fprintf(os.Stderr, "live-showcase init failed: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Bind an active-active ClusterMesh node adapter
	mesh := live.NewClusterMesh([]byte("rawgo-live-showcase-cluster-secret-32b!!"))
	clusterNode := mesh.NodeAdapter("showcase-node-primary").WithLocalStores(app.WorkspaceStore, app.WorkspaceStore)
	app.Engine.BindClusterNode(clusterNode)

	// Seed default workspace document for interactive browser editing
	_ = app.WorkspaceStore.SeedDocument(live.WorkspaceDocument{
		ID:        "doc-standalone-1",
		TenantID:  "acme",
		OwnerID:   "user-alice",
		Title:     "RawGo Live v0.3 Architecture Runbook",
		Status:    "in_review",
		Severity:  "high",
		Summary:   "Interactive server-authoritative Live workspace with O(1) LiveStream[T], 60fps AI Token Deltas, Chunked SHA-256 Uploads, Time-Travel Flight Recorder, and Active-Active ClusterMesh.",
		Notes:     "Open this URL in two tabs (Alice and Bob) to test real-time cross-tab synchronization and optimistic concurrency!",
		Version:   1,
		UpdatedBy: "user-alice",
	})

	// Seed initial team collaboration messages
	app.BoardStore.Append("team:alpha", "user-alice", "Welcome to the RawGo Live v0.3 interactive collaboration room!")
	app.BoardStore.Append("team:alpha", "user-bob", "Keyed DOM morphing and scoped room presence are active.")

	// Background telemetry ticker pushing live updates to all connected browsers
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		step := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				step++
				rps := 1240 + ((step * 37) % 420)
				nodes := 12 + (step % 3)
				banner := fmt.Sprintf("ClusterMesh Heartbeat #%d — Active-Active Quorum Healthy", step)
				app.Feed.Update(rps, nodes, banner)
				app.Engine.BroadcastRoomRefresh(ctx, "public:dashboard", "live-dashboard")
			}
		}
	}()

	srv := &http.Server{
		Addr:              addr,
		Handler:           app.Mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Engine.Shutdown(shutCtx)
		_ = srv.Shutdown(shutCtx)
	}()

	baseURL := "http://" + addr
	fmt.Printf("RawGo Live Showcase listening on %s\n", baseURL)
	fmt.Printf("  - All Interactive Demos : %s/\n", baseURL)
	fmt.Printf("  - Skyline v0.3 Deck     : %s/skyline\n", baseURL)
	fmt.Printf("  - Workspace (Alice)     : %s/workspace?doc_id=doc-standalone-1&as_user=user-alice&tenant=acme\n", baseURL)
	fmt.Printf("  - Workspace (Bob)       : %s/workspace?doc_id=doc-standalone-1&as_user=user-bob&tenant=acme\n", baseURL)
	fmt.Printf("  - Team Collaboration    : %s/collab?room=team:alpha&as_user=user-alice&tenant=alpha\n", baseURL)
	fmt.Printf("  - Flight Recorder API   : %s/_live/devtools?componentId=demo-skyline\n", baseURL)

	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
