package mvc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestPMChildHelper(t *testing.T) {
	if os.Getenv("RAWGO_MVC_PM_CHILD") != "1" {
		return
	}
	readyFile := os.Getenv("RAWGO_MVC_PM_READY_FILE")
	if readyFile != "" {
		_ = os.WriteFile(readyFile, []byte("ready"), 0o600)
	}
	os.Stdout.WriteString("mvc companion worker ready\n")
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	<-sigCh
	os.Exit(0)
}

func TestMVCProcessManagerIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "PMIntegrationApp",
		"APP_SECRET": "mvc-pm-integration-secret-key-2026",
		"DATA_DIR":   tmpDir,
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := mvc.New(mvc.Options{
		Config: cfg,
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			return &security.Principal{ID: userID, Username: "ops-admin", Roles: []string{"admin"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(context.Background())

	var pmEvents atomic.Int32
	app.Events.Subscribe("pm.*", func(_ context.Context, _ event.Event) error {
		pmEvents.Add(1)
		return nil
	})

	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	readyFile := filepath.Join(tmpDir, "companion.ready")
	err = app.RegisterManagedProcess(pm.ProcessSpec{
		Name:          "companion-worker",
		Group:         "workers",
		Command:       exe,
		Args:          []string{"-test.run=^TestPMChildHelper$"},
		Env:           map[string]string{"RAWGO_MVC_PM_CHILD": "1", "RAWGO_MVC_PM_READY_FILE": readyFile},
		InheritEnv:    true,
		Mode:          pm.ModeService,
		RestartPolicy: pm.RestartOnFailure,
		ReadinessProbe: &pm.ProbeSpec{
			Type:             pm.ProbeFile,
			Target:           readyFile,
			Interval:         20 * time.Millisecond,
			Timeout:          50 * time.Millisecond,
			SuccessThreshold: 1,
		},
	})
	if err != nil {
		t.Fatalf("RegisterManagedProcess: %v", err)
	}

	if err := app.StartManagedProcesses(ctx); err != nil {
		t.Fatalf("StartManagedProcesses: %v", err)
	}

	// Execute reusable operation pm.status
	rawStatus, err := app.ExecuteOperation(ctx, "pm.status", map[string]any{"name": "companion-worker"})
	if err != nil {
		t.Fatalf("ExecuteOperation(pm.status): %v", err)
	}
	st := rawStatus.(pm.ProcessStatus)
	if st.State != pm.StateReady || st.PID <= 0 {
		t.Fatalf("expected companion-worker to be StateReady, got state=%s pid=%d", st.State, st.PID)
	}

	// Scale companion-worker to 2 instances via reusable operation pm.scale
	rawList, err := app.ExecuteOperation(ctx, "pm.scale", map[string]any{
		"name":      "companion-worker",
		"instances": 2,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(pm.scale): %v", err)
	}
	statuses := rawList.([]pm.ProcessStatus)
	if len(statuses) != 2 {
		t.Fatalf("expected 2 instances after pm.scale, got %d", len(statuses))
	}

	// Mount authenticated HTTP endpoints and verify response
	app.MountProcessManagerEndpoints("/_pm")
	tok, err := app.TokenSigner.Sign("admin-1", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/_pm/processes", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_pm/processes status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Processes []pm.ProcessStatus `json:"processes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("Unmarshal /_pm/processes: %v", err)
	}
	if len(body.Processes) != 2 {
		t.Fatalf("expected 2 processes in HTTP response, got %d", len(body.Processes))
	}

	// Verify /healthz includes healthy pm status
	hRec := httptest.NewRecorder()
	app.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status=%d body=%s", hRec.Code, hRec.Body.String())
	}

	if pmEvents.Load() == 0 {
		t.Fatalf("expected pm.* events to be published on app.Events")
	}

	// Shutdown app and verify managed processes are stopped
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown: %v", err)
	}
	for _, s := range app.ProcessStatuses() {
		if s.State != pm.StateStopped {
			t.Fatalf("expected process %s to be StateStopped after app.Shutdown, got %s", s.InstanceID, s.State)
		}
	}
}
