package unified

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestDrainControllerBoundedDrainLoadSheddingAndWaitZero(t *testing.T) {
	dc := NewDrainController(DrainBackpressurePolicy{
		MaxInFlightDuringDrain: 1,
		RetryAfterSeconds:      2,
		GracePeriod:            3 * time.Second,
		EmitDrainHeaders:       true,
	})

	if dc.Phase() != DrainPhaseNormal {
		t.Fatalf("expected initial phase NORMAL, got %q", dc.Phase())
	}

	normalEntered := make(chan struct{})
	releaseNormal := make(chan struct{})
	drainAdmittedEntered := make(chan struct{})
	releaseDrainAdmitted := make(chan struct{})

	mux := http.NewServeMux()
	mux.HandleFunc("/fast", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("fast-ok"))
	})
	mux.HandleFunc("/slow-normal", func(w http.ResponseWriter, _ *http.Request) {
		close(normalEntered)
		<-releaseNormal
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("slow-normal-drained"))
	})
	mux.HandleFunc("/slow-drain", func(w http.ResponseWriter, _ *http.Request) {
		close(drainAdmittedEntered)
		<-releaseDrainAdmitted
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("slow-drain-admitted"))
	})

	wrapped := DrainLoadShedMiddleware(dc)(mux)

	// 1. Steady-state NORMAL fast request: 200 OK, zero drain headers, zero allocations on middleware fast path.
	recFast := httptest.NewRecorder()
	wrapped.ServeHTTP(recFast, httptest.NewRequest(http.MethodGet, "/fast", nil))
	if recFast.Code != http.StatusOK {
		t.Fatalf("expected 200 OK in NORMAL, got %d", recFast.Code)
	}
	if got := recFast.Header().Get(DrainStateHeader); got != "" {
		t.Fatalf("expected empty %s in NORMAL, got %q", DrainStateHeader, got)
	}

	// Verify steady-state NORMAL middleware wrapper incurs 0 heap allocations.
	benchReq := httptest.NewRequest(http.MethodGet, "/noop", nil)
	noopHandler := dc.WrapHTTP(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	var nopRW zeroAllocResponseWriter
	allocs := testing.AllocsPerRun(200, func() {
		noopHandler.ServeHTTP(&nopRW, benchReq)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op in NORMAL fast path, got %.2f", allocs)
	}

	admittedBaseline := dc.Snapshot().AdmittedTotal

	// 2. Start a slow request during NORMAL so InFlight == 1 when BeginDrain() fires.
	type httpResult struct {
		code   int
		header http.Header
		body   string
	}
	slowNormalCh := make(chan httpResult, 1)
	go func() {
		rec := httptest.NewRecorder()
		wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/slow-normal", nil))
		slowNormalCh <- httpResult{
			code:   rec.Code,
			header: rec.Result().Header,
			body:   rec.Body.String(),
		}
	}()
	<-normalEntered

	snapPreDrain := dc.Snapshot()
	if snapPreDrain.Phase != DrainPhaseNormal || snapPreDrain.InFlight != 1 || snapPreDrain.AdmittedTotal != admittedBaseline+1 {
		t.Fatalf("unexpected pre-drain snapshot: %+v", snapPreDrain)
	}

	// 3. Transition NORMAL -> DRAINING (idempotent).
	dc.BeginDrain()
	firstStartedAt := dc.Snapshot().DrainStartedAt
	if firstStartedAt.IsZero() {
		t.Fatalf("expected non-zero DrainStartedAt after BeginDrain()")
	}
	dc.BeginDrain()
	if !dc.Snapshot().DrainStartedAt.Equal(firstStartedAt) {
		t.Fatalf("expected idempotent BeginDrain() to preserve DrainStartedAt")
	}

	// Because InFlight == 1 == MaxInFlightDuringDrain (held by slow-normal), newly arriving
	// requests must immediately shed with 503 Service Unavailable + Retry-After: 2!
	for i := 0; i < 3; i++ {
		recShed := httptest.NewRecorder()
		wrapped.ServeHTTP(recShed, httptest.NewRequest(http.MethodGet, "/fast", nil))
		if recShed.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 shed when InFlight == MaxInFlightDuringDrain, got %d", recShed.Code)
		}
		if got := recShed.Header().Get("Retry-After"); got != "2" {
			t.Fatalf("expected Retry-After: 2 on shed response, got %q", got)
		}
		if got := recShed.Header().Get("Connection"); got != "close" {
			t.Fatalf("expected Connection: close on shed response, got %q", got)
		}
		if got := recShed.Header().Get(DrainStateHeader); got != "draining" {
			t.Fatalf("expected %s: draining on shed response, got %q", DrainStateHeader, got)
		}
		var payload struct {
			Error             string `json:"error"`
			RetryAfterSeconds int    `json:"retry_after_seconds"`
		}
		if err := json.Unmarshal(recShed.Body.Bytes(), &payload); err != nil {
			t.Fatalf("invalid 503 JSON body %q: %v", recShed.Body.String(), err)
		}
		if payload.Error != "server_draining" || payload.RetryAfterSeconds != 2 {
			t.Fatalf("unexpected 503 JSON payload: %+v", payload)
		}
	}

	// 4. Release the in-flight slow request that started in NORMAL: it MUST complete 200 OK
	// with Connection: close and X-RawGo-Drain-State: draining!
	close(releaseNormal)
	normalRes := <-slowNormalCh
	if normalRes.code != http.StatusOK || normalRes.body != "slow-normal-drained" {
		t.Fatalf("expected slow-normal to finish 200 OK, got %+v", normalRes)
	}
	if normalRes.header.Get("Connection") != "close" || normalRes.header.Get(DrainStateHeader) != "draining" {
		t.Fatalf("expected drain cycling headers on slow-normal completion, got %v", normalRes.header)
	}

	// 5. Now InFlight == 0 while still DRAINING with MaxInFlightDuringDrain == 1:
	// admit 1 request, verify a 2nd concurrent request is shed, and verify WaitZeroInFlight wakes deterministically!
	slowDrainCh := make(chan httpResult, 1)
	go func() {
		rec := httptest.NewRecorder()
		wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/slow-drain", nil))
		slowDrainCh <- httpResult{
			code:   rec.Code,
			header: rec.Result().Header,
			body:   rec.Body.String(),
		}
	}()
	<-drainAdmittedEntered

	recExcess := httptest.NewRecorder()
	wrapped.ServeHTTP(recExcess, httptest.NewRequest(http.MethodGet, "/fast", nil))
	if recExcess.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected excess request during drain to be shed with 503, got %d", recExcess.Code)
	}

	waitErrCh := make(chan error, 1)
	go func() {
		waitErrCh <- dc.WaitZeroInFlight(context.Background())
	}()

	select {
	case err := <-waitErrCh:
		t.Fatalf("WaitZeroInFlight returned prematurely while request still in flight: %v", err)
	case <-time.After(25 * time.Millisecond):
	}

	close(releaseDrainAdmitted)
	if err := <-waitErrCh; err != nil {
		t.Fatalf("WaitZeroInFlight failed: %v", err)
	}
	drainRes := <-slowDrainCh
	if drainRes.code != http.StatusOK || drainRes.header.Get("Connection") != "close" || drainRes.header.Get(DrainStateHeader) != "draining" {
		t.Fatalf("unexpected drain-admitted response: %+v", drainRes)
	}

	// 6. MarkClosed sheds everything with 503.
	dc.MarkClosed()
	recClosed := httptest.NewRecorder()
	wrapped.ServeHTTP(recClosed, httptest.NewRequest(http.MethodGet, "/fast", nil))
	if recClosed.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 in CLOSED phase, got %d", recClosed.Code)
	}

	finalSnap := dc.Snapshot()
	if finalSnap.Phase != DrainPhaseClosed || finalSnap.InFlight != 0 || finalSnap.AdmittedTotal != admittedBaseline+2 || finalSnap.ShedTotal != 5 {
		t.Fatalf("unexpected final DrainSnapshot: %+v", finalSnap)
	}
}

func TestDrainControllerZeroMaxInFlightShedsAllNewRequestsAndTimeout(t *testing.T) {
	policy := DefaultDrainBackpressurePolicy() // MaxInFlightDuringDrain == 0, EmitDrainHeaders == true
	policy.GracePeriod = 40 * time.Millisecond
	dc := NewDrainController(policy)

	entered := make(chan struct{})
	release := make(chan struct{})

	h := dc.WrapHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hold" {
			close(entered)
			<-release
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	doneHold := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hold", nil))
		doneHold <- rec
	}()
	<-entered

	dc.BeginDrain()

	// Verify WaitZeroInFlight enforces GracePeriod timeout while /hold is still running.
	if err := dc.WaitZeroInFlight(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded from GracePeriod while /hold is active, got %v", err)
	}

	close(release)
	holdRec := <-doneHold
	if holdRec.Code != http.StatusOK || holdRec.Header().Get(DrainStateHeader) != "draining" {
		t.Fatalf("expected /hold to complete 200 OK with draining header, got code=%d hdr=%v", holdRec.Code, holdRec.Header())
	}

	if err := dc.WaitZeroInFlight(context.Background()); err != nil {
		t.Fatalf("expected immediate WaitZeroInFlight nil once InFlight == 0, got %v", err)
	}

	// New request arriving at InFlight == 0 with MaxInFlightDuringDrain == 0 must STILL be shed 503!
	recNew := httptest.NewRecorder()
	h.ServeHTTP(recNew, httptest.NewRequest(http.MethodGet, "/after-drain", nil))
	if recNew.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when MaxInFlightDuringDrain == 0, got %d", recNew.Code)
	}
}

func TestHitlessHandoffWithDrainBackpressureKeepAliveCycling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix SCM_RIGHTS FD passing is unsupported on Windows")
	}
	ctx := context.Background()
	sockDir := shortUnixSocketDir(t)
	sockPath := filepath.Join(sockDir, "drain-hitless.sock")
	secret := []byte("hitless-drain-backpressure-secret-v090")

	slowEntered := make(chan struct{})
	releaseSlow := make(chan struct{})

	srv1, err := New(WithAddr("127.0.0.1:0"), WithShutdownTimeout(5*time.Second))
	if err != nil {
		t.Fatalf("New(srv1): %v", err)
	}
	dc1 := srv1.EnableDrainBackpressure(DrainBackpressurePolicy{
		MaxInFlightDuringDrain: 2,
		RetryAfterSeconds:      1,
		GracePeriod:            5 * time.Second,
		EmitDrainHeaders:       true,
	})
	srv1.HTTP().Get("/gen", func(w http.ResponseWriter, _ *http.Request) {
		_ = Text(w, http.StatusOK, "gen=1")
	})
	srv1.HTTP().Get("/slow", func(w http.ResponseWriter, _ *http.Request) {
		close(slowEntered)
		<-releaseSlow
		_ = Text(w, http.StatusOK, "gen=1-slow-complete")
	})

	if err := srv1.Start(ctx); err != nil {
		t.Fatalf("srv1.Start: %v", err)
	}
	defer srv1.Shutdown(context.Background())

	sharedAddr := srv1.Addr()
	coordCfg := DefaultHitlessHandoffConfig(sockPath, secret)
	coordCfg.Generation = 1
	coordCfg.AutoDrainOnReadyAck = true

	coord, err := srv1.StartHitlessHandoffCoordinator(ctx, coordCfg)
	if err != nil {
		t.Fatalf("StartHitlessHandoffCoordinator: %v", err)
	}
	defer coord.Close()

	// Reuse a single persistent HTTP/1.1 keep-alive client across the SCM_RIGHTS upgrade.
	keepAliveTransport := &http.Transport{
		MaxIdleConnsPerHost: 4,
		DisableKeepAlives:   false,
	}
	keepAliveCli := &http.Client{
		Timeout:   4 * time.Second,
		Transport: keepAliveTransport,
	}
	defer keepAliveTransport.CloseIdleConnections()

	// Warm HTTP/1.1 keep-alive connection against Gen-1.
	resp1, err := keepAliveCli.Get("http://" + sharedAddr + "/gen")
	if err != nil {
		t.Fatalf("pre-handoff GET /gen: %v", err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if string(body1) != "gen=1" || resp1.Header.Get(DrainStateHeader) != "" {
		t.Fatalf("unexpected pre-handoff response body=%q hdr=%v", string(body1), resp1.Header)
	}

	// Hold an active slow request open on Gen-1 across the SCM_RIGHTS cutover!
	type slowRes struct {
		status     int
		drainState string
		connClose  bool
		body       string
		err        error
	}
	slowCh := make(chan slowRes, 1)
	go func() {
		r, sErr := keepAliveCli.Get("http://" + sharedAddr + "/slow")
		if sErr != nil {
			slowCh <- slowRes{err: sErr}
			return
		}
		b, rErr := io.ReadAll(r.Body)
		_ = r.Body.Close()
		slowCh <- slowRes{
			status:     r.StatusCode,
			drainState: r.Header.Get(DrainStateHeader),
			connClose:  r.Close || r.Header.Get("Connection") == "close",
			body:       string(b),
			err:        rErr,
		}
	}()
	<-slowEntered

	// Inherit sockets into Gen-2 and signal READY!
	sess, err := InheritHitlessListeners(ctx, sockPath, secret, 2, 5*time.Second)
	if err != nil {
		close(releaseSlow)
		t.Fatalf("InheritHitlessListeners: %v", err)
	}
	defer sess.Close()

	srv2, err := New(WithAddr("127.0.0.1:0"), WithShutdownTimeout(5*time.Second))
	if err != nil {
		close(releaseSlow)
		t.Fatalf("New(srv2): %v", err)
	}
	srv2.EnableDrainBackpressure(DefaultDrainBackpressurePolicy())
	srv2.HTTP().Get("/gen", func(w http.ResponseWriter, _ *http.Request) {
		_ = Text(w, http.StatusOK, "gen=2")
	})

	if err := sess.StartServer(ctx, srv2); err != nil {
		close(releaseSlow)
		t.Fatalf("sess.StartServer(srv2): %v", err)
	}
	defer srv2.Shutdown(context.Background())

	if err := sess.SignalReady(); err != nil {
		close(releaseSlow)
		t.Fatalf("sess.SignalReady: %v", err)
	}

	// Immediately upon SignalReady returning, srv1's DrainController MUST already be in DRAINING (or CLOSED)!
	snapDuring := srv1.DrainSnapshot()
	if snapDuring.Phase != DrainPhaseDraining && snapDuring.Phase != DrainPhaseClosed {
		close(releaseSlow)
		t.Fatalf("expected srv1 DrainController in DRAINING immediately after SignalReady, got %+v", snapDuring)
	}
	if dc1.Snapshot().InFlight < 1 {
		close(releaseSlow)
		t.Fatalf("expected slow request tracked in dc1.InFlight, got %+v", dc1.Snapshot())
	}

	// Release slow Gen-1 request: it completes 200 OK with Connection: close and X-RawGo-Drain-State: draining!
	close(releaseSlow)
	sr := <-slowCh
	if sr.err != nil || sr.status != http.StatusOK || sr.body != "gen=1-slow-complete" {
		t.Fatalf("expected slow Gen-1 request 200 OK, got %+v", sr)
	}
	if sr.drainState != "draining" || !sr.connClose {
		t.Fatalf("expected %s: draining and Connection: close on slow Gen-1 response, got %+v", DrainStateHeader, sr)
	}

	// Wait for predecessor drain to finish and transition srv1 DrainSnapshot to CLOSED.
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := coord.WaitDrain(waitCtx); err != nil {
		t.Fatalf("coord.WaitDrain: %v", err)
	}
	if srv1.DrainSnapshot().Phase != DrainPhaseClosed {
		t.Fatalf("expected srv1 DrainSnapshot().Phase == CLOSED after drain, got %+v", srv1.DrainSnapshot())
	}

	// The exact same keepAliveCli now seamlessly reconnects to Gen-2 on sharedAddr!
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, gErr := keepAliveCli.Get("http://" + sharedAddr + "/gen")
			if gErr != nil {
				t.Errorf("post-cutover GET /gen failed: %v", gErr)
				return
			}
			b, _ := io.ReadAll(r.Body)
			_ = r.Body.Close()
			if r.StatusCode != http.StatusOK || string(b) != "gen=2" {
				t.Errorf("expected post-cutover gen=2, got status=%d body=%q", r.StatusCode, string(b))
			}
		}()
	}
	wg.Wait()
}

type zeroAllocResponseWriter struct {
	hdr    http.Header
	status int
}

func (w *zeroAllocResponseWriter) Header() http.Header {
	if w.hdr == nil {
		w.hdr = make(http.Header, 4)
	}
	return w.hdr
}

func (w *zeroAllocResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return len(p), nil
}

func (w *zeroAllocResponseWriter) WriteHeader(statusCode int) {
	w.status = statusCode
}

func (w *zeroAllocResponseWriter) reset() {
	for k := range w.hdr {
		delete(w.hdr, k)
	}
	w.status = 0
}

func BenchmarkDrainControllerMiddlewareNormal(b *testing.B) {
	dc := NewDrainController(DefaultDrainBackpressurePolicy())
	h := dc.WrapHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/bench", nil)
	var rw zeroAllocResponseWriter
	_ = rw.Header()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.ServeHTTP(&rw, req)
	}
}

func BenchmarkDrainControllerMiddlewareDraining(b *testing.B) {
	dc := NewDrainController(DrainBackpressurePolicy{
		MaxInFlightDuringDrain: 0,
		RetryAfterSeconds:      1,
		GracePeriod:            5 * time.Second,
		EmitDrainHeaders:       true,
	})
	dc.BeginDrain()
	h := dc.WrapHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/bench-shed", nil)
	var rw zeroAllocResponseWriter
	_ = rw.Header()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.reset()
		h.ServeHTTP(&rw, req)
		if rw.status != http.StatusServiceUnavailable {
			b.Fatalf("expected 503 shed status, got %d", rw.status)
		}
	}
}
