package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func buildShowcaseServer() *rawws.Server {
	router := rawws.NewRouter()

	// Route group for room operations with parameterized route matching
	rooms := router.Group("rooms")
	rooms.On(":roomId.post", func(ctx *rawws.Context) error {
		roomID := ctx.Param("roomId")
		var msg struct {
			Text string `json:"text"`
		}
		if err := ctx.Bind(&msg); err != nil {
			return err
		}

		// Also demonstrate Server -> Client RPC back to the caller!
		clientInfo, err := ctx.Session().Call(ctx.Context(), "client.identify", map[string]string{"room": roomID})
		clientAgent := "unknown"
		if err == nil {
			var info map[string]string
			_ = clientInfo.DecodePayload(&info)
			clientAgent = info["agent"]
		}

		eventEnv, _ := rawws.NewEventEnvelope("rooms.message", map[string]any{
			"room":   roomID,
			"sender": ctx.Session().Principal(),
			"agent":  clientAgent,
			"text":   msg.Text,
		})
		delivered, dropped, err := ctx.Session().ServerHub().PublishToRoom(
			ctx.Context(),
			ctx.Session(),
			ctx.Session().Namespace(),
			roomID,
			eventEnv,
			false,
		)
		if err != nil {
			return err
		}
		return ctx.Reply(200, map[string]any{
			"room":      roomID,
			"delivered": delivered,
			"dropped":   dropped,
			"agent":     clientAgent,
		})
	})

	router.On("system.presence", func(ctx *rawws.Context) error {
		var req struct {
			Room string `json:"room"`
		}
		_ = ctx.Bind(&req)
		entries := ctx.Session().ServerHub().RoomPresence(ctx.Session().Namespace(), req.Room)
		return ctx.Reply(200, map[string]any{
			"room":     req.Room,
			"presence": entries,
		})
	})

	router.Freeze()

	cfg := rawws.DefaultServerConfig()
	cfg.Authenticator = func(r *http.Request) (string, string, map[string]string, time.Time, error) {
		user := r.Header.Get("X-Principal")
		if user == "" {
			user = "anonymous"
		}
		tenant := r.Header.Get("X-Tenant")
		if tenant == "" {
			tenant = "default"
		}
		return user, tenant, map[string]string{"role": "member"}, time.Time{}, nil
	}

	return rawws.NewServer(cfg, router)
}

func runDemo(ctx context.Context) (string, error) {
	wsSrv := buildShowcaseServer()
	mux := http.NewServeMux()
	mux.Handle("/ws", wsSrv)
	mux.Handle("/rawgo-ws.js", rawws.BrowserClientHandler())

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	httpSrv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = httpSrv.Serve(ln)
	}()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = wsSrv.Shutdown(shutCtx)
		_ = httpSrv.Shutdown(shutCtx)
	}()

	wsURL := "ws://" + ln.Addr().String() + "/ws"
	cliCfg := rawws.DefaultClientConfig()
	cliCfg.Headers = http.Header{
		"X-Principal": []string{"operator-1"},
		"X-Tenant":    []string{"acme"},
	}
	cliCfg.EnableCompression = true

	cli, err := rawws.Dial(ctx, wsURL, cliCfg)
	if err != nil {
		return "", err
	}
	defer cli.Close(rawws.CloseNormalClosure, "showcase complete")

	// Register client-side handler for Server -> Client RPC
	cli.On("client.identify", func(c *rawws.Context) error {
		return c.Reply(200, map[string]string{"agent": "rawgo-ws-showcase-cli/v0.2.0"})
	})

	receivedBroadcast := make(chan string, 1)
	cli.On("rooms.message", func(c *rawws.Context) error {
		var body map[string]any
		_ = c.Bind(&body)
		receivedBroadcast <- fmt.Sprintf("%s:%s", body["sender"], body["text"])
		return nil
	})

	if err := cli.Subscribe(ctx, "ops"); err != nil {
		return "", err
	}

	resp, err := cli.Call(ctx, "rooms.ops.post", map[string]string{"text": "deployment green"})
	if err != nil {
		return "", err
	}

	var postResult map[string]any
	if err := json.Unmarshal(resp.Payload, &postResult); err != nil {
		return "", err
	}

	var bcastMsg string
	select {
	case bcastMsg = <-receivedBroadcast:
	case <-time.After(2 * time.Second):
		return "", fmt.Errorf("timed out waiting for room broadcast")
	}

	metrics := wsSrv.Metrics()
	return fmt.Sprintf(
		"rawgo-ws showcase OK | broadcast=%q | agent=%v | compression=%v | upgrades=%d | rpcs=%d",
		bcastMsg,
		postResult["agent"],
		cli.CompressionEnabled(),
		metrics.TotalUpgrades,
		metrics.TotalRPCRequests,
	), nil
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	summary, err := runDemo(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ws-showcase error: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(summary)
}
