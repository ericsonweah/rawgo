// Command cloud-workload is a real multi-tenant customer HTTP service hosted on RawXCloud.
// It exposes health, persistent tenant key-value state (store.DB), environment/secret inspection,
// execution-path cross-tenant isolation probes, and deterministic resource-quota stress triggers.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/primitives/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	if err := runCloudWorkload(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "cloud-workload fatal: %v\n", err)
		os.Exit(1)
	}
}

func runCloudWorkload(ctx context.Context) error {
	tenantID := envOr("CLOUD_TENANT_ID", "unknown-tenant")
	appID := envOr("CLOUD_APP_ID", "app-1")
	releaseID := envOr("CLOUD_RELEASE_ID", "v1")
	httpAddr := envOr("CLOUD_HTTP_ADDR", "127.0.0.1:0")
	dataDir := envOr("CLOUD_DATA_DIR", filepath.Join(".", "data"))
	egressProxyURL := envOr("CLOUD_EGRESS_GATEWAY_URL", "")

	if err := os.MkdirAll(filepath.Join(dataDir, "db"), 0o700); err != nil {
		return err
	}
	db, err := store.Open(filepath.Join(dataDir, "db"))
	if err != nil {
		return fmt.Errorf("open tenant db: %w", err)
	}
	defer func() { _ = db.Close() }()

	mig, err := store.NewMigrator(db, store.Migration{
		Version: 1,
		Name:    "create_tenant_records",
		Up: func(tx *store.Tx) error {
			return tx.CreateTable(store.TableSchema{
				Name: "tenant_records",
				Columns: []store.ColumnDef{
					{Name: "value", Required: true},
				},
			})
		},
	})
	if err != nil {
		return err
	}
	if _, err := mig.Up(ctx); err != nil {
		return err
	}

	var retainedMem [][]byte
	var spawnedChildren []*exec.Cmd

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"tenant_id": tenantID,
			"app_id":    appID,
			"release":   releaseID,
		})
	})

	mux.HandleFunc("/whoami", func(w http.ResponseWriter, r *http.Request) {
		var envKeys []string
		for _, kv := range os.Environ() {
			if idx := strings.IndexByte(kv, '='); idx > 0 {
				envKeys = append(envKeys, kv[:idx])
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tenant_id":    tenantID,
			"app_id":       appID,
			"release":      releaseID,
			"host":         r.Host,
			"visible_envs": envKeys,
			"has_secret":   os.Getenv("TENANT_API_SECRET") != "",
		})
	})

	mux.HandleFunc("/kv", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost:
			var req struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Key) == "" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "key required"})
				return
			}
			err := db.WithTx(r.Context(), func(tx *store.Tx) error {
				if _, gerr := tx.Get("tenant_records", req.Key); gerr == nil {
					_, uerr := tx.Update("tenant_records", req.Key, store.Record{"value": req.Value})
					return uerr
				}
				_, ierr := tx.Insert("tenant_records", store.Record{"id": req.Key, "value": req.Value})
				return ierr
			})
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "tenant_id": tenantID, "key": req.Key, "value": req.Value})
		default:
			key := strings.TrimSpace(r.URL.Query().Get("key"))
			var val string
			var found bool
			_ = db.WithReadTx(r.Context(), func(tx *store.Tx) error {
				if rec, gerr := tx.Get("tenant_records", key); gerr == nil {
					val = rec.String("value")
					found = true
				}
				return nil
			})
			if !found {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"found": false, "tenant_id": tenantID})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"found": true, "tenant_id": tenantID, "key": key, "value": val})
		}
	})

	// /exec-probe executes real runtime probes from INSIDE the tenant workload process
	// to verify execution-path isolation (env sanitization, outbound network policy, and resource limits).
	mux.HandleFunc("/exec-probe", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			Action    string `json:"action"`
			TargetURL string `json:"target_url"`
			EnvKey    string `json:"env_key"`
			SizeMB    int    `json:"size_mb"`
			Children  int    `json:"children"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)

		switch req.Action {
		case "read_env":
			val, present := os.LookupEnv(req.EnvKey)
			_ = json.NewEncoder(w).Encode(map[string]any{"present": present, "length": len(val)})

		case "egress_fetch":
			// Outbound calls from managed workloads go through the platform egress gateway enforcing SSRF & cross-tenant port deny
			fetchURL := egressProxyURL + "?target=" + req.TargetURL + "&caller_tenant=" + tenantID
			resp, err := http.Get(fetchURL)
			if err != nil {
				w.WriteHeader(http.StatusBadGateway)
				_ = json.NewEncoder(w).Encode(map[string]any{"allowed": false, "error": err.Error()})
				return
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"allowed": false, "status": resp.StatusCode, "reason": strings.TrimSpace(string(body))})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"allowed": true, "body": string(body)})

		case "burn_cpu":
			go func() {
				x := 1.0001
				for {
					x = math.Sqrt(x*x + 1.00001)
					if x < 0 {
						break
					}
				}
			}()
			_ = json.NewEncoder(w).Encode(map[string]any{"started": "burn_cpu"})

		case "burn_memory":
			mb := req.SizeMB
			if mb <= 0 {
				mb = 64
			}
			buf := make([]byte, mb*1024*1024)
			for i := 0; i < len(buf); i += 4096 {
				buf[i] = byte(i)
			}
			retainedMem = append(retainedMem, buf)
			_ = json.NewEncoder(w).Encode(map[string]any{"allocated_mb": mb, "chunks": len(retainedMem)})

		case "spawn_children":
			n := req.Children
			if n <= 0 {
				n = 6
			}
			for i := 0; i < n; i++ {
				c := exec.Command("/bin/sleep", "30")
				if err := c.Start(); err == nil {
					spawnedChildren = append(spawnedChildren, c)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"spawned": len(spawnedChildren)})

		case "burn_workdir":
			mb := req.SizeMB
			if mb <= 0 {
				mb = 8
			}
			blob := make([]byte, mb*1024*1024)
			_ = os.WriteFile(filepath.Join(".", "noisy-scratch.bin"), blob, 0o600)
			_ = json.NewEncoder(w).Encode(map[string]any{"written_mb": mb})

		case "crash_now":
			_ = json.NewEncoder(w).Encode(map[string]any{"crashing": true})
			go func() {
				time.Sleep(20 * time.Millisecond)
				os.Exit(2)
			}()

		default:
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "unknown probe action"})
		}
	})

	ln, err := net.Listen("tcp", httpAddr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	fmt.Fprintf(os.Stdout, "cloud-workload ready tenant=%s app=%s addr=%s\n", tenantID, appID, ln.Addr().String())

	errCh := make(chan error, 1)
	go func() {
		if serr := srv.Serve(ln); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			errCh <- serr
		}
	}()

	select {
	case <-ctx.Done():
	case rerr := <-errCh:
		return rerr
	}

	for _, c := range spawnedChildren {
		if c.Process != nil {
			_ = c.Process.Kill()
		}
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return srv.Shutdown(shutCtx)
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}
