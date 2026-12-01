package pm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunOneShotTaskStreamingEnvCapAndTimeoutCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix sh fixture")
	}

	var mu sync.Mutex
	var streamed []string
	res, err := RunOneShotTask(context.Background(), OneShotSpec{
		Command: "/bin/sh",
		Args:    []string{"-c", `printf "migrating=%s\n" "$MIGRATE_TARGET"; printf "warn-line\n" >&2`},
		Env: map[string]string{
			"MIGRATE_TARGET": "schema_v8",
		},
		Timeout:        5 * time.Second,
		MaxOutputBytes: 4096,
		OnLine: func(stream, line string) {
			mu.Lock()
			streamed = append(streamed, stream+":"+line)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("RunOneShotTask: %v", err)
	}
	if res.ExitCode != 0 || res.TimedOut || !strings.Contains(res.Output, "migrating=schema_v8") || !strings.Contains(res.Output, "warn-line") {
		t.Fatalf("unexpected oneshot result: %+v", res)
	}
	if len(streamed) < 2 {
		t.Fatalf("expected >=2 streamed lines, got %v", streamed)
	}

	// Timeout & output truncation check
	tRes, err := RunOneShotTask(context.Background(), OneShotSpec{
		Command:        "/bin/sh",
		Args:           []string{"-c", `printf "0123456789abcdef0123456789abcdef\n"; sleep 10`},
		Timeout:        120 * time.Millisecond,
		KillGrace:      80 * time.Millisecond,
		MaxOutputBytes: 16,
	})
	if err != nil {
		t.Fatalf("RunOneShotTask timeout run: %v", err)
	}
	if !tRes.TimedOut || !tRes.Truncated || len(tRes.Output) != 16 {
		t.Fatalf("expected TimedOut && Truncated len=16, got %+v (len=%d)", tRes, len(tRes.Output))
	}

	// Newline-less multi-megabyte flood must cap both Output (MaxOutputBytes) and OnLine line buffer cleanly
	var maxLineSeen int
	floodRes, err := RunOneShotTask(context.Background(), OneShotSpec{
		Command:        "/bin/sh",
		Args:           []string{"-c", `dd if=/dev/zero bs=4096 count=64 2>/dev/null | tr '\0' 'X'`},
		Timeout:        5 * time.Second,
		MaxOutputBytes: 1024,
		OnLine: func(_, line string) {
			mu.Lock()
			if len(line) > maxLineSeen {
				maxLineSeen = len(line)
			}
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("RunOneShotTask newline-less flood: %v", err)
	}
	if !floodRes.Truncated || len(floodRes.Output) != 1024 {
		t.Fatalf("expected newline-less output capped at 1024 bytes, got len=%d trunc=%v", len(floodRes.Output), floodRes.Truncated)
	}
	if maxLineSeen != 4096 {
		t.Fatalf("expected OnLine buffer bounded at 4096 bytes for 256 KiB newline-less stream, got %d", maxLineSeen)
	}
}

func TestDrainControllerLivezReadyzAndGracefulInFlightDrain(t *testing.T) {
	sup, err := NewSupervisor(SupervisorConfig{})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	defer func() { _ = sup.Shutdown(context.Background()) }()

	dc := NewDrainController(sup)

	// 1. Healthy baseline: both /livez and /readyz return 200 OK.
	liveRec := httptest.NewRecorder()
	dc.LivezHandler().ServeHTTP(liveRec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if liveRec.Code != http.StatusOK {
		t.Fatalf("expected /livez 200 OK, got %d", liveRec.Code)
	}
	readyRec := httptest.NewRecorder()
	dc.ReadyzHandler().ServeHTTP(readyRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if readyRec.Code != http.StatusOK {
		t.Fatalf("expected /readyz 200 OK, got %d", readyRec.Code)
	}

	// 2. Start an in-flight request, begin drain -> /readyz flips to 503 while /livez stays 200!
	entered := make(chan struct{})
	release := make(chan struct{})
	wrapped := dc.TrackRequests(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusOK)
	}))

	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		rec := httptest.NewRecorder()
		wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/work", nil))
	}()
	<-entered

	dc.BeginDrain("rolling_deploy")
	if dc.InFlight() != 1 {
		t.Fatalf("expected 1 in-flight request, got %d", dc.InFlight())
	}

	liveDrainRec := httptest.NewRecorder()
	dc.LivezHandler().ServeHTTP(liveDrainRec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if liveDrainRec.Code != http.StatusOK {
		t.Fatalf("expected /livez to stay 200 OK during drain, got %d", liveDrainRec.Code)
	}

	readyDrainRec := httptest.NewRecorder()
	dc.ReadyzHandler().ServeHTTP(readyDrainRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if readyDrainRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected /readyz 503 during drain, got %d", readyDrainRec.Code)
	}
	var rep HealthProbeReport
	if err := json.Unmarshal(readyDrainRec.Body.Bytes(), &rep); err != nil || !rep.Draining || rep.DrainReason != "rolling_deploy" {
		t.Fatalf("unexpected readyz drain payload: %+v err=%v", rep, err)
	}

	// 3. Release request and verify WaitForDrain completes deterministically.
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := dc.WaitForDrain(ctx); err != nil {
		t.Fatalf("WaitForDrain failed: %v", err)
	}
	<-reqDone

	// 4. Supervisor Shutdown transitions /livez to 503.
	if err := sup.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	liveClosedRec := httptest.NewRecorder()
	dc.LivezHandler().ServeHTTP(liveClosedRec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if liveClosedRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected /livez 503 after supervisor shutdown, got %d", liveClosedRec.Code)
	}
}
