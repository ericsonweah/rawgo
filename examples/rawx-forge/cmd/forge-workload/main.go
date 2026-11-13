// Command forge-workload is a real multi-protocol RawGo customer service deployed by RawXForge.
// It serves HTTP (/healthz, /version, /state), WebSocket (/ws), framed TCP ("status"), and
// routed UDP ("ping"), backed by persistent store.DB + schema migrations in shared/data.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/primitives/store"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	if err := runWorkload(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "forge-workload fatal: %v\n", err)
		os.Exit(1)
	}
}

func runWorkload(ctx context.Context) error {
	releaseVer := envOr("WORKLOAD_RELEASE_VERSION", "v1.0.0")
	schemaVer, _ := strconv.Atoi(envOr("WORKLOAD_SCHEMA_VERSION", "1"))
	if schemaVer <= 0 {
		schemaVer = 1
	}
	failHealth := strings.EqualFold(envOr("WORKLOAD_FAIL_HEALTH", "false"), "true")
	httpAddr := envOr("WORKLOAD_HTTP_ADDR", "127.0.0.1:0")
	tcpAddr := envOr("WORKLOAD_TCP_ADDR", "127.0.0.1:0")
	udpAddr := envOr("WORKLOAD_UDP_ADDR", "127.0.0.1:0")
	dataDir := envOr("WORKLOAD_DATA_DIR", filepath.Join(".", "data"))
	secretVal := envOr("WORKLOAD_SECRET_KEY", "")

	if err := os.MkdirAll(filepath.Join(dataDir, "db"), 0o700); err != nil {
		return err
	}
	db, err := store.Open(filepath.Join(dataDir, "db"))
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() { _ = db.Close() }()

	migrations := []store.Migration{
		{
			Version: 1,
			Name:    "create_kv_items_v1",
			Up: func(tx *store.Tx) error {
				return tx.CreateTable(store.TableSchema{
					Name: "kv_items",
					Columns: []store.ColumnDef{
						{Name: "value", Required: true},
					},
				})
			},
		},
	}
	if schemaVer >= 2 {
		migrations = append(migrations, store.Migration{
			Version: 2,
			Name:    "add_audit_tag_column_v2",
			Up: func(tx *store.Tx) error {
				return tx.CreateTable(store.TableSchema{
					Name: "schema_v2_ledger",
					Columns: []store.ColumnDef{
						{Name: "release", Required: true},
					},
				})
			},
		})
	}
	mig, err := store.NewMigrator(db, migrations...)
	if err != nil {
		return fmt.Errorf("migrator init: %w", err)
	}
	if _, err := mig.Up(ctx); err != nil {
		return fmt.Errorf("migrator up: %w", err)
	}

	// 1. WebSocket router & server mounted on /ws
	wsRouter := rawws.NewRouter()
	wsRouter.On("ping", func(c *rawws.Context) error {
		return c.Reply(200, map[string]any{
			"pong":           true,
			"protocol":       "ws",
			"version":        releaseVer,
			"schema_version": schemaVer,
		})
	})
	wsCfg := rawws.DefaultServerConfig()
	wsSrv := rawws.NewServer(wsCfg, wsRouter)

	// 2. HTTP mux (/healthz, /version, /state, /ws)
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if failHealth {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":  "unhealthy",
				"version": releaseVer,
				"reason":  "WORKLOAD_FAIL_HEALTH injected",
			})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":         "ok",
			"version":        releaseVer,
			"schema_version": schemaVer,
			"has_secret":     secretVal != "",
		})
	})
	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version":        releaseVer,
			"schema_version": schemaVer,
			"host":           r.Host,
		})
	})
	mux.HandleFunc("/state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost:
			var body struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Key) == "" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "key and value required"})
				return
			}
			err := db.WithTx(r.Context(), func(tx *store.Tx) error {
				if _, gerr := tx.Get("kv_items", body.Key); gerr == nil {
					_, uerr := tx.Update("kv_items", body.Key, store.Record{"value": body.Value})
					return uerr
				}
				_, ierr := tx.Insert("kv_items", store.Record{"id": body.Key, "value": body.Value})
				return ierr
			})
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "key": body.Key, "value": body.Value, "version": releaseVer})
		default:
			key := strings.TrimSpace(r.URL.Query().Get("key"))
			var val string
			var found bool
			_ = db.WithReadTx(r.Context(), func(tx *store.Tx) error {
				if rec, gerr := tx.Get("kv_items", key); gerr == nil {
					val = rec.String("value")
					found = true
				}
				return nil
			})
			if !found {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"found": false, "version": releaseVer})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"found": true, "key": key, "value": val, "version": releaseVer})
		}
	})
	mux.Handle("/ws", wsSrv)

	httpLn, err := net.Listen("tcp", httpAddr)
	if err != nil {
		return fmt.Errorf("listen http %s: %w", httpAddr, err)
	}
	httpSrv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	// 3. Framed TCP server ("status")
	tcpCfg := rawtcp.DefaultServerConfig()
	tcpCfg.Addr = tcpAddr
	tcpCfg.AllowInsecurePlaintext = true
	tcpSrv, err := rawtcp.NewServer(tcpCfg)
	if err != nil {
		_ = httpLn.Close()
		return fmt.Errorf("new tcp server: %w", err)
	}
	tcpSrv.Router().Route("status", func(c *rawtcp.Context) error {
		return c.ReplyJSON(200, map[string]any{
			"protocol":       "tcp",
			"version":        releaseVer,
			"schema_version": schemaVer,
			"healthy":        !failHealth,
		})
	})
	tcpLn, err := net.Listen("tcp", tcpAddr)
	if err != nil {
		_ = httpLn.Close()
		return fmt.Errorf("listen tcp %s: %w", tcpAddr, err)
	}

	// 4. Routed UDP server ("ping") with stateless return-path CookieProtector
	cookieProt, err := rawudp.NewCookieProtector(nil, 30*time.Second)
	if err != nil {
		_ = tcpLn.Close()
		_ = httpLn.Close()
		return fmt.Errorf("new udp cookie protector: %w", err)
	}
	udpCfg := rawudp.DefaultServerConfig()
	udpCfg.Addr = udpAddr
	udpCfg.CookieProtector = cookieProt
	udpSrv, err := rawudp.NewServer(udpCfg)
	if err != nil {
		_ = tcpLn.Close()
		_ = httpLn.Close()
		return fmt.Errorf("new udp server: %w", err)
	}
	udpSrv.Router().Use(rawudp.CookieChallengeMiddleware(cookieProt))
	udpSrv.Router().Route("ping", func(c *rawudp.Context) error {
		return c.ReplyJSON(200, map[string]any{
			"protocol":       "udp",
			"version":        releaseVer,
			"schema_version": schemaVer,
			"healthy":        !failHealth,
		})
	})
	udpPC, err := udpSrv.Listen()
	if err != nil {
		_ = tcpLn.Close()
		_ = httpLn.Close()
		return fmt.Errorf("listen udp %s: %w", udpAddr, err)
	}

	fmt.Fprintf(os.Stdout, "forge-workload started version=%s schema=%d http=%s tcp=%s udp=%s\n",
		releaseVer, schemaVer, httpLn.Addr().String(), tcpLn.Addr().String(), udpPC.LocalAddr().String())

	errCh := make(chan error, 3)
	go func() {
		if serr := httpSrv.Serve(httpLn); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			errCh <- serr
		}
	}()
	go func() {
		if serr := tcpSrv.Serve(ctx, tcpLn); serr != nil && !errors.Is(serr, context.Canceled) {
			errCh <- serr
		}
	}()
	go func() {
		if serr := udpSrv.ServePacketConn(ctx, udpPC, true); serr != nil && !errors.Is(serr, context.Canceled) {
			errCh <- serr
		}
	}()

	select {
	case <-ctx.Done():
	case runErr := <-errCh:
		return runErr
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = wsSrv.Shutdown(shutCtx)
	_ = httpSrv.Shutdown(shutCtx)
	_ = tcpSrv.Shutdown(shutCtx)
	_ = udpSrv.Shutdown(shutCtx)
	return nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
