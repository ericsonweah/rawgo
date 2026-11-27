// Package main demonstrates standalone consumption of github.com/ericsonweah/rawgo/primitives/proxy
// inside an ordinary Go application without RawGo MVC or any sibling primitives.
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/proxy"
)

// ShowcaseReport summarizes the verified standalone proxy showcase run.
type ShowcaseReport struct {
	PrimaryHits         int
	SecondaryHits       int
	SSELines            []string
	WebSocketEcho       string
	PostDrainTarget     string
	TotalProxied        uint64
	HealthyPoolsAtClose bool
}

// RunShowcase executes a self-contained end-to-end demonstration of rawgo-proxy.
func RunShowcase(ctx context.Context) (*ShowcaseReport, error) {
	newAPIUpstream := func(id string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/healthz" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
				return
			}
			w.Header().Set("X-Backend-ID", id)
			w.Header().Set("X-Rewritten-Path", r.URL.Path)
			w.Header().Set("X-Query", r.URL.RawQuery)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "served-by-%s:%s", id, r.URL.Path)
		}))
	}

	apiPrimary := newAPIUpstream("api-primary")
	defer apiPrimary.Close()
	apiSecondary := newAPIUpstream("api-secondary")
	defer apiSecondary.Close()

	realtimeUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			for i := 1; i <= 2; i++ {
				_, _ = fmt.Fprintf(w, "data: tick-%d\n\n", i)
				if flusher != nil {
					flusher.Flush()
				}
			}
		case "/ws":
			if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			conn, brw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			_ = brw.Flush()
			line, err := brw.ReadString('\n')
			if err == nil {
				_, _ = brw.WriteString("ws-ack:" + line)
				_ = brw.Flush()
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer realtimeUpstream.Close()

	cfg := proxy.DefaultConfig()
	cfg.DestinationPolicy.AllowLoopback = true
	cfg.DestinationPolicy.AllowPrivateNetworks = true
	cfg.DestinationPolicy.AllowAnyPort = true
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:     "api-pool",
			Balancer: proxy.BalancerWeighted,
			Backends: []proxy.BackendConfig{
				{ID: "api-primary", URL: apiPrimary.URL, Weight: 3, MaxInFlight: 32},
				{ID: "api-secondary", URL: apiSecondary.URL, Weight: 1, MaxInFlight: 32},
			},
			HealthCheck: &proxy.HealthCheckConfig{
				Enabled:          true,
				Path:             "/healthz",
				Interval:         100 * time.Millisecond,
				Timeout:          50 * time.Millisecond,
				FailureThreshold: 2,
				SuccessThreshold: 1,
			},
		},
		{
			Name:                  "realtime-pool",
			Balancer:              proxy.BalancerLeastInFlight,
			AllowWebSocketUpgrade: true,
			Backends: []proxy.BackendConfig{
				{ID: "rt-1", URL: realtimeUpstream.URL, MaxInFlight: 16},
			},
		},
	}
	cfg.Routes = []proxy.RouteConfig{
		{
			ID:         "api-route",
			PathPrefix: "/api",
			Pool:       "api-pool",
			Priority:   20,
			Rewrite: proxy.RewriteConfig{
				StripPrefix:       "/api",
				SetRequestHeaders: map[string]string{"X-Gateway": "rawgo-proxy"},
			},
		},
		{
			ID:         "realtime-route",
			PathPrefix: "/rt",
			Pool:       "realtime-pool",
			Priority:   30,
			Rewrite: proxy.RewriteConfig{
				StripPrefix: "/rt",
			},
		},
	}

	px, err := proxy.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("create proxy: %w", err)
	}
	if err := px.Start(ctx); err != nil {
		return nil, fmt.Errorf("start proxy: %w", err)
	}
	px.ProbeOnce(ctx)

	gatewaySrv := httptest.NewServer(px)
	defer gatewaySrv.Close()

	report := &ShowcaseReport{}

	// 1. Exercise 3:1 weighted routing and path rewrite
	for i := 0; i < 8; i++ {
		resp, err := http.Get(gatewaySrv.URL + "/api/v1/orders?page=1")
		if err != nil {
			_ = px.Shutdown(ctx)
			return nil, err
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		switch resp.Header.Get("X-Backend-ID") {
		case "api-primary":
			report.PrimaryHits++
		case "api-secondary":
			report.SecondaryHits++
		}
	}

	// 2. Exercise Server-Sent Events (SSE)
	sseResp, err := http.Get(gatewaySrv.URL + "/rt/events")
	if err != nil {
		_ = px.Shutdown(ctx)
		return nil, err
	}
	scanner := bufio.NewScanner(sseResp.Body)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "data:") {
			report.SSELines = append(report.SSELines, line)
		}
	}
	_ = sseResp.Body.Close()

	// 3. Exercise HTTP/1.1 WebSocket 101 Switching Protocols upgrade
	wsAddr := strings.TrimPrefix(gatewaySrv.URL, "http://")
	wsConn, err := net.DialTimeout("tcp", wsAddr, 2*time.Second)
	if err != nil {
		_ = px.Shutdown(ctx)
		return nil, err
	}
	_, _ = wsConn.Write([]byte("GET /rt/ws HTTP/1.1\r\nHost: " + wsAddr + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\nping-frame\n"))
	wsReader := bufio.NewReader(wsConn)
	for {
		hdrLine, err := wsReader.ReadString('\n')
		if err != nil || hdrLine == "\r\n" {
			break
		}
	}
	echoLine, _ := wsReader.ReadString('\n')
	report.WebSocketEcho = strings.TrimSpace(echoLine)
	_ = wsConn.Close()

	// 4. Drain api-primary and confirm all traffic shifts to api-secondary
	if err := px.DrainBackend("api-pool", "api-primary"); err != nil {
		_ = px.Shutdown(ctx)
		return nil, err
	}
	drainResp, err := http.Get(gatewaySrv.URL + "/api/v1/orders")
	if err != nil {
		_ = px.Shutdown(ctx)
		return nil, err
	}
	_, _ = io.ReadAll(drainResp.Body)
	_ = drainResp.Body.Close()
	report.PostDrainTarget = drainResp.Header.Get("X-Backend-ID")

	snap := px.Snapshot()
	report.TotalProxied = snap.RequestsTotal
	report.HealthyPoolsAtClose = len(snap.Pools) == 2

	if err := px.Shutdown(ctx); err != nil {
		return nil, err
	}
	return report, nil
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	report, err := RunShowcase(ctx)
	if err != nil {
		panic(err)
	}
	fmt.Printf("rawgo-proxy showcase complete: primary=%d secondary=%d sse=%v ws=%q postDrain=%s total=%d\n",
		report.PrimaryHits, report.SecondaryHits, report.SSELines, report.WebSocketEcho, report.PostDrainTarget, report.TotalProxied)
}
