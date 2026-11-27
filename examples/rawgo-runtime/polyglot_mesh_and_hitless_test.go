package runtime_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawgo-runtime/kernel"
	"github.com/ericsonweah/rawgo/primitives/bridge"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
)

func waitForCondition(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, desc)
}

// TestPolyglotMesh_CrossLanguageEventPubSub_DurableQueueUncertainSafety_And_CompensatingSaga proves
// Runtime v3 across Go, RawPress (php-fpm 8.4 FastCGI v1), RawPHP (PHP 8.4 RawGoBridge.php v1.2),
// and RawPy (Python 3.12 rawgo_bridge.py v1.2) on one shared unified IP:port:
//  1. Bidirectional wildcard Polyglot Event Mesh (RBG1 FrameEvent 0x0C + FastCGI webhook + X-RawGo-Publish-Event
//     + external RBG1 TCP gateway peer) with a single linked W3C trace waterfall across all 4 runtimes.
//  2. WAL-backed durable cross-language Job Queue across RawPHP, RawPy, and RawPress php-fpm, PLUS
//     post-commit PHP worker crash transition to queue.StatusUncertain with EffectInFlight, ZERO silent
//     replay, and explicit external-state ReconcileUncertainJobs resolution.
//  3. Declarative 3-runtime Compensating Saga (RawPHP -> RawPy -> RawPress php-fpm) proving cross-runtime
//     state propagation on completion AND automatic reverse-order compensation when Step 3 rejects.
func TestPolyglotMesh_CrossLanguageEventPubSub_DurableQueueUncertainSafety_And_CompensatingSaga(t *testing.T) {
	phpBin := resolveRuntimeBin("/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
	phpFPMBin := resolveRuntimeBin("/usr/local/opt/php@8.4/sbin/php-fpm", "/usr/local/opt/php/sbin/php-fpm", "php-fpm")
	pyBin := resolveRuntimeBin("/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")
	if phpBin == "" || phpFPMBin == "" || pyBin == "" {
		t.Skipf("requires php (%q), php-fpm (%q), and python3 (%q)", phpBin, phpFPMBin, pyBin)
	}

	shortDir, err := os.MkdirTemp("/tmp", "rgm3-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortDir) })
	if canon, cErr := filepath.EvalSymlinks(shortDir); cErr == nil {
		shortDir = canon
	}

	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	fcgiScript := filepath.Join(wd, "testdata", "php", "rawpress_fcgi_index.php")
	phpSDKScript := filepath.Join(wd, "testdata", "php", "rbg1_sdk_worker.php")
	pySDKScript := filepath.Join(wd, "testdata", "python", "rbg1_sdk_worker.py")

	fpmSock := filepath.Join(shortDir, "fpm.sock")
	fpmConf := filepath.Join(shortDir, "php-fpm.conf")
	rawpressStateFile := filepath.Join(shortDir, "rawpress_state.json")
	confBody := fmt.Sprintf(
		"[global]\npid = %s/fpm.pid\nerror_log = %s/fpm.err.log\ndaemonize = no\n[www]\nlisten = %s\npm = static\npm.max_children = 2\ncatch_workers_output = yes\nclear_env = no\n",
		shortDir, shortDir, fpmSock,
	)
	if err := os.WriteFile(fpmConf, []byte(confBody), 0o600); err != nil {
		t.Fatalf("WriteFile(fpmConf): %v", err)
	}

	pins := make(map[string]string)
	for _, p := range []string{phpBin, phpFPMBin, pyBin, fcgiScript, phpSDKScript, pySDKScript, fpmConf} {
		sum, sErr := kernel.FileSHA256Hex(p)
		if sErr != nil {
			t.Fatalf("FileSHA256Hex(%s): %v", p, sErr)
		}
		pins[p] = sum
	}

	// Optional read-only sibling checkout discovery (never mutated).
	rawphpValidator := "/Users/ericsonweah/sites/projects/php/rawphp/packages/rawphp-validation/src/Validator.php"
	if _, stErr := os.Stat(rawphpValidator); stErr != nil {
		rawphpValidator = ""
	}
	rawpyRoot := "/Users/ericsonweah/sites/projects/python/RawPy"
	if st, stErr := os.Stat(rawpyRoot); stErr != nil || !st.IsDir() {
		rawpyRoot = ""
	}

	destPol := bridge.DefaultLocalWorkerPolicy()
	destPol.AllowedUnixSocketPrefixes = []string{shortDir}

	krn, err := kernel.New(kernel.KernelConfig{
		ListenAddr:       "127.0.0.1:0",
		IPCDir:           filepath.Join(shortDir, "ipc"),
		StateDir:         filepath.Join(shortDir, "state"),
		DestinationPol:   &destPol,
		EnableRBG1Router: true,
		EnableWAF:        true,
		EnableAdminAPI:   true,
		TrustPolicy: kernel.ExecutableTrustPolicy{
			AllowedExecutables: []string{phpBin, phpFPMBin, pyBin},
			PinnedSHA256:       pins,
			AllowedEnvKeys:     []string{"PYTHONDONTWRITEBYTECODE", "WORKER_VERSION", "RAWPRESS_STATE_FILE", "RAWPHP_AUTOLOAD", "RAWPY_ROOT"},
		},
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	if err := krn.Start(ctx); err != nil {
		t.Fatalf("krn.Start: %v", err)
	}
	t.Cleanup(func() {
		shutCtx, sCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer sCancel()
		if sErr := krn.Shutdown(shutCtx); sErr != nil {
			t.Errorf("krn.Shutdown: %v", sErr)
		}
		snap := krn.ResourceSnapshot()
		if len(snap.ActiveChildPIDs) != 0 || snap.ActiveBridgePools != 0 {
			t.Errorf("leaked resources after shutdown: %+v", snap)
		}
	})

	// Register Go in-process wildcard subscriber on *event.Bus.
	var goEventsMu sync.Mutex
	goEvents := make(map[string]event.Event)
	_, err = krn.EventBus().SubscribeWithError("orders.*", func(_ context.Context, ev event.Event) error {
		goEventsMu.Lock()
		goEvents[ev.ID] = ev
		goEventsMu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("SubscribeWithError: %v", err)
	}

	// 1. Register supervised RawPress php-fpm FastCGI service with v3 event webhook subscription.
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                  "rawpress-fpm",
		RuntimeFamily:         "rawpress",
		Version:               "1.1.0",
		Mode:                  kernel.ServiceModeFastCGI,
		HTTPRoutePrefix:       "/fpm",
		StripHTTPPrefix:       true,
		EventSubscriptions:    []string{"orders.*"},
		EventWebhookPath:      "/fpm/_events",
		FastCGIDocumentRoot:   filepath.Dir(fcgiScript),
		FastCGIScriptFilename: fcgiScript,
		StaticTarget:          &bridge.TargetEndpoint{Network: "unix", Address: fpmSock},
		Capabilities:          []string{"fastcgi-v1", "keep-conn", "w3c-trace", "event-webhook"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:        phpFPMBin,
			Args:           []string{"-F", "-y", fpmConf, "-p", shortDir},
			StartupTimeout: 5 * time.Second,
			Env:            map[string]string{"RAWPRESS_STATE_FILE": rawpressStateFile},
		},
	}); err != nil {
		t.Fatalf("RegisterOrUpdateService(rawpress-fpm): %v", err)
	}

	// 2. Register supervised RawPHP RBG1 v1.2 worker pool (2 replicas).
	phpEnv := map[string]string{"WORKER_VERSION": "v1"}
	if rawphpValidator != "" {
		phpEnv["RAWPHP_AUTOLOAD"] = rawphpValidator
	}
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                 "rawphp-sdk",
		RuntimeFamily:        "rawphp",
		Version:              "0.3.0",
		Mode:                 kernel.ServiceModeBridgeV1,
		Replicas:             2,
		Capabilities:         []string{"unary", "streaming", "bidirectional", "event_push"},
		RequiredCapabilities: []string{"unary", "bidirectional", "event_push"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:       phpBin,
			Args:          []string{phpSDKScript, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           phpEnv,
		},
	}); err != nil {
		t.Fatalf("RegisterOrUpdateService(rawphp-sdk): %v", err)
	}

	// 3. Register supervised RawPy RBG1 v1.2 worker pool (2 replicas).
	pyEnv := map[string]string{"PYTHONDONTWRITEBYTECODE": "1", "WORKER_VERSION": "v1"}
	if rawpyRoot != "" {
		pyEnv["RAWPY_ROOT"] = rawpyRoot
	}
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                 "rawpy-sdk",
		RuntimeFamily:        "rawpy",
		Version:              "0.3.0",
		Mode:                 kernel.ServiceModeBridgeV1,
		Replicas:             2,
		Capabilities:         []string{"unary", "streaming", "cancel", "bidirectional", "event_push"},
		RequiredCapabilities: []string{"unary", "bidirectional", "event_push"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pySDKScript, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           pyEnv,
		},
	}); err != nil {
		t.Fatalf("RegisterOrUpdateService(rawpy-sdk): %v", err)
	}

	// Connect an external RBG1 v1.2 TCP peer on the shared unified port to verify Gateway FrameEvent push!
	var gwEventsMu sync.Mutex
	gwEvents := make(map[string]*bridge.EventMessage)
	gwPol := bridge.DefaultLocalWorkerPolicy()
	gwCfg := bridge.DefaultClientConfig(bridge.TargetEndpoint{Network: "tcp", Address: krn.Addr()})
	gwCfg.Policy = gwPol
	gwCfg.ServiceName = "external-rbg1-consumer"
	gwCfg.EventHandler = func(_ context.Context, ev *bridge.EventMessage) {
		gwEventsMu.Lock()
		gwEvents[ev.EventID] = ev
		gwEventsMu.Unlock()
	}
	gwPeer, err := bridge.DialClient(ctx, gwCfg)
	if err != nil {
		t.Fatalf("DialClient(external RBG1 peer): %v", err)
	}
	defer func() { _ = gwPeer.Close() }()
	if !gwPeer.SupportsEventPush() {
		t.Fatalf("expected external RBG1 gateway peer to negotiate CapEventPush")
	}

	fetchRawPressState := func() map[string]any {
		resp, gErr := http.Get("http://" + krn.Addr() + "/fpm/wp-json/rawpress/v1/mesh-state")
		if gErr != nil {
			return nil
		}
		defer func() { _ = resp.Body.Close() }()
		var doc map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&doc)
		return doc
	}

	// =========================================================================
	// Subtest A: 4-Runtime Bidirectional Polyglot Event Mesh + W3C Waterfall
	// =========================================================================
	t.Run("PolyglotEventMesh_BidirectionalFourRuntimesAndW3CWaterfall", func(t *testing.T) {
		// Wait briefly for PHP & Python workers' dynamic host.event.subscribe callbacks to complete.
		waitForCondition(t, 3*time.Second, "PHP and Python dynamic event subscriptions", func() bool {
			rep, pErr := krn.PublishPolyglotEvent(ctx, kernel.PolyglotEvent{
				EventID: "evt-warmup",
				Topic:   "orders.warmup",
				Source:  "go-warmup",
				Payload: json.RawMessage(`{"warmup":true}`),
			})
			return pErr == nil && len(rep.DeliveredServices) == 3
		})

		// 1. HTTP ingress publish -> Go *event.Bus + RawPHP (FrameEvent) + RawPy (FrameEvent) + RawPress php-fpm + external RBG1 TCP peer!
		pubBody := `{"event_id":"evt-go-1","topic":"orders.created","source":"go-api","payload":{"order_id":"ord-900","total_cents":4200}}`
		resp, err := http.Post("http://"+krn.Addr()+"/_runtime/mesh/events/publish", "application/json", strings.NewReader(pubBody))
		if err != nil {
			t.Fatalf("POST /_runtime/mesh/events/publish: %v", err)
		}
		var rep kernel.PolyglotPublishReport
		if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
			_ = resp.Body.Close()
			t.Fatalf("decode PolyglotPublishReport: %v", err)
		}
		traceHeader := resp.Header.Get("X-Trace-ID")
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK || !rep.GoDispatched || rep.GatewayPeersPushed < 1 {
			t.Fatalf("unexpected publish report (HTTP %d): %+v", resp.StatusCode, rep)
		}
		if len(rep.DeliveredServices) != 3 {
			t.Fatalf("expected 3 delivered polyglot services (rawphp-sdk, rawpress-fpm, rawpy-sdk), got %+v (errors=%v)", rep.DeliveredServices, rep.FailedServiceErrors)
		}

		waitForCondition(t, 4*time.Second, "all 4 runtimes + external RBG1 peer to process evt-go-1", func() bool {
			goEventsMu.Lock()
			_, hasGo := goEvents["evt-go-1"]
			goEventsMu.Unlock()

			gwEventsMu.Lock()
			_, hasGW := gwEvents["evt-go-1"]
			gwEventsMu.Unlock()

			_, hasPHP := krn.HostKVGet("event:php:evt-go-1")
			_, hasPy := krn.HostKVGet("event:py:evt-go-1")
			rpState := fetchRawPressState()
			rpEvents, _ := rpState["events"].(map[string]any)
			_, hasFPM := rpEvents["evt-go-1"]
			return hasGo && hasGW && hasPHP && hasPy && hasFPM
		})

		// Verify unified W3C Trace Waterfall links Go mesh fan-out + PHP FrameEvent + Python FrameEvent + php-fpm FastCGI webhook!
		waitForCondition(t, 3*time.Second, "complete W3C trace waterfall for evt-go-1", func() bool {
			wf, ok := krn.BuildTraceWaterfall(traceHeader)
			if !ok || wf == nil {
				return false
			}
			svcs := make(map[string]bool)
			for _, sp := range wf.Spans {
				svcs[sp.ServiceName] = true
			}
			return svcs["rawgo-polyglot-mesh"] && svcs["rawphp-sdk-v1"] && svcs["rawpy-sdk-v1"] && svcs["rawpress-fcgi"]
		})

		// 2. Guest PHP worker publishes binary FrameEvent (0x0C) -> Go + Python + RawPress php-fpm (no self-echo to PHP!).
		phpPubResp, err := krn.CallBridge(ctx, "rawphp-sdk", bridge.CallRequest{
			Operation:   "php.publish_event",
			ContentType: "application/json",
			Payload:     []byte(`{"event_id":"evt-php-1","topic":"orders.paid","payload":{"order_id":"ord-900","by":"rawphp"}}`),
		})
		if err != nil || phpPubResp.Status != 200 {
			t.Fatalf("php.publish_event failed (err=%v, resp=%+v)", err, phpPubResp)
		}

		waitForCondition(t, 4*time.Second, "Go, Python, and php-fpm to receive evt-php-1 from PHP FrameEvent", func() bool {
			goEventsMu.Lock()
			_, hasGo := goEvents["evt-php-1"]
			goEventsMu.Unlock()
			_, hasPy := krn.HostKVGet("event:py:evt-php-1")
			rpState := fetchRawPressState()
			rpEvents, _ := rpState["events"].(map[string]any)
			_, hasFPM := rpEvents["evt-php-1"]
			return hasGo && hasPy && hasFPM
		})
		if _, selfEchoed := krn.HostKVGet("event:php:evt-php-1"); selfEchoed {
			t.Fatalf("expected origin service rawphp-sdk not to receive self-echo for evt-php-1")
		}

		// 3. RawPress php-fpm emits event via X-RawGo-Publish-Event FastCGI response header -> Go + PHP + Python!
		emitResp, err := http.Post(
			"http://"+krn.Addr()+"/fpm/wp-json/rawpress/v1/events/emit",
			"application/json",
			strings.NewReader(`{"event_id":"evt-fpm-1","topic":"orders.shipped","payload":{"order_id":"ord-900","carrier":"rawpress"}}`),
		)
		if err != nil {
			t.Fatalf("POST /fpm/wp-json/rawpress/v1/events/emit: %v", err)
		}
		_ = emitResp.Body.Close()
		if emitResp.StatusCode != http.StatusOK {
			t.Fatalf("expected HTTP 200 from php-fpm emit endpoint, got %d", emitResp.StatusCode)
		}

		waitForCondition(t, 4*time.Second, "Go, PHP, and Python to receive evt-fpm-1 emitted by php-fpm", func() bool {
			goEventsMu.Lock()
			_, hasGo := goEvents["evt-fpm-1"]
			goEventsMu.Unlock()
			_, hasPHP := krn.HostKVGet("event:php:evt-fpm-1")
			_, hasPy := krn.HostKVGet("event:py:evt-fpm-1")
			return hasGo && hasPHP && hasPy
		})
	})

	// =========================================================================
	// Subtest B: Durable WAL Queue + Non-Idempotent Crash StatusUncertain Proof
	// =========================================================================
	t.Run("DurableCrossLanguageQueue_NormalAndUncertainOutcomeZeroSilentReplay", func(t *testing.T) {
		if err := krn.RegisterPolyglotJobRoute(kernel.PolyglotJobRoute{
			JobType:       "invoice.generate",
			TargetService: "rawphp-sdk",
			Operation:     "php.job.invoice",
			Idempotent:    false,
		}); err != nil {
			t.Fatalf("RegisterPolyglotJobRoute(invoice.generate): %v", err)
		}
		if err := krn.RegisterPolyglotJobRoute(kernel.PolyglotJobRoute{
			JobType:       "inventory.fulfill",
			TargetService: "rawpy-sdk",
			Operation:     "py.job.fulfill",
			Idempotent:    false,
		}); err != nil {
			t.Fatalf("RegisterPolyglotJobRoute(inventory.fulfill): %v", err)
		}
		if err := krn.RegisterPolyglotJobRoute(kernel.PolyglotJobRoute{
			JobType:       "catalog.sync",
			TargetService: "rawpress-fpm",
			Operation:     "/fpm/wp-json/rawpress/v1/jobs/sync-catalog",
			Idempotent:    false,
		}); err != nil {
			t.Fatalf("RegisterPolyglotJobRoute(catalog.sync): %v", err)
		}

		// Enqueue all 3 polyglot jobs via HTTP and direct Kernel API.
		enqHTTPResp, err := http.Post(
			"http://"+krn.Addr()+"/_runtime/mesh/jobs/enqueue",
			"application/json",
			strings.NewReader(`{"id":"job-php-inv-1","type":"invoice.generate","payload":{"order_id":"ord-901"}}`),
		)
		if err != nil {
			t.Fatalf("POST /_runtime/mesh/jobs/enqueue: %v", err)
		}
		_ = enqHTTPResp.Body.Close()
		if enqHTTPResp.StatusCode != http.StatusAccepted {
			t.Fatalf("expected HTTP 202 Accepted, got %d", enqHTTPResp.StatusCode)
		}

		if _, err := krn.EnqueuePolyglotJob(ctx, kernel.PolyglotJobRequest{
			ID:      "job-py-ful-1",
			Type:    "inventory.fulfill",
			Payload: json.RawMessage(`{"order_id":"ord-901"}`),
		}); err != nil {
			t.Fatalf("EnqueuePolyglotJob(job-py-ful-1): %v", err)
		}
		if _, err := krn.EnqueuePolyglotJob(ctx, kernel.PolyglotJobRequest{
			ID:      "job-fpm-cat-1",
			Type:    "catalog.sync",
			Payload: json.RawMessage(`{"sku":"SKU-901"}`),
		}); err != nil {
			t.Fatalf("EnqueuePolyglotJob(job-fpm-cat-1): %v", err)
		}

		waitForCondition(t, 4*time.Second, "all 3 cross-language durable jobs to complete", func() bool {
			j1, ok1 := krn.GetPolyglotJob("job-php-inv-1")
			j2, ok2 := krn.GetPolyglotJob("job-py-ful-1")
			j3, ok3 := krn.GetPolyglotJob("job-fpm-cat-1")
			return ok1 && ok2 && ok3 &&
				j1.Status == queue.StatusCompleted &&
				j2.Status == queue.StatusCompleted &&
				j3.Status == queue.StatusCompleted
		})

		if _, ok := krn.HostKVGet("job:php:job-php-inv-1"); !ok {
			t.Fatalf("expected PHP worker to persist job:php:job-php-inv-1 in host KV")
		}
		if _, ok := krn.HostKVGet("job:py:job-py-ful-1"); !ok {
			t.Fatalf("expected Python worker to persist job:py:job-py-ful-1 in host KV")
		}
		rpJobs, _ := fetchRawPressState()["jobs"].(map[string]any)
		if _, ok := rpJobs["job-fpm-cat-1"]; !ok {
			t.Fatalf("expected php-fpm worker to record job-fpm-cat-1 in state")
		}

		// Non-idempotent post-commit worker crash proof: ZERO silent replay!
		effectFile := filepath.Join(shortDir, "charge_side_effect.counter")
		if err := krn.RegisterPolyglotJobRoute(kernel.PolyglotJobRoute{
			JobType:       "payment.charge_once",
			TargetService: "rawphp-sdk",
			Operation:     "php.job.charge_crash_once",
			Idempotent:    false,
		}); err != nil {
			t.Fatalf("RegisterPolyglotJobRoute(payment.charge_once): %v", err)
		}

		crashPayload, _ := json.Marshal(map[string]any{
			"effect_file":             effectFile,
			"crash_after_side_effect": true,
		})
		if _, err := krn.EnqueuePolyglotJob(ctx, kernel.PolyglotJobRequest{
			ID:          "job-crash-uncertain-1",
			Type:        "payment.charge_once",
			MaxAttempts: 4,
			Payload:     crashPayload,
		}); err != nil {
			t.Fatalf("EnqueuePolyglotJob(job-crash-uncertain-1): %v", err)
		}

		waitForCondition(t, 4*time.Second, "job-crash-uncertain-1 to enter queue.StatusUncertain", func() bool {
			j, ok := krn.GetPolyglotJob("job-crash-uncertain-1")
			return ok && j.Status == queue.StatusUncertain
		})

		// Pause 150ms (> several RetryBackoff ticks) to prove the queue NEVER silently replays StatusUncertain!
		time.Sleep(150 * time.Millisecond)

		uncertainJob, ok := krn.GetPolyglotJob("job-crash-uncertain-1")
		if !ok || uncertainJob.Status != queue.StatusUncertain {
			t.Fatalf("expected StatusUncertain, got %+v", uncertainJob)
		}
		if uncertainJob.Attempts != 1 {
			t.Fatalf("expected exactly 1 attempt with zero silent replay, got Attempts=%d", uncertainJob.Attempts)
		}
		if len(uncertainJob.Effects) != 1 || uncertainJob.Effects[0].Status != queue.EffectInFlight {
			t.Fatalf("expected EffectInFlight recorded in WAL, got %+v", uncertainJob.Effects)
		}

		rawCount, rErr := os.ReadFile(effectFile)
		if rErr != nil {
			t.Fatalf("ReadFile(effectFile): %v", rErr)
		}
		if strings.TrimSpace(string(rawCount)) != "1" {
			t.Fatalf("expected external side-effect count == 1 (no duplicate charge!), got %q", string(rawCount))
		}

		// Register external-state reconciler that inspects the ledger file and confirms the charge succeeded!
		krn.RegisterPolyglotJobReconciler("payment.charge_once", func(_ context.Context, _ queue.Job, _ queue.ExternalEffectRecord) (queue.ReconcileResult, error) {
			b, err := os.ReadFile(effectFile)
			if err == nil && strings.TrimSpace(string(b)) == "1" {
				return queue.ReconcileResult{
					Outcome:     queue.ReconcileConfirmedCompleted,
					ExternalRef: "external-ledger-count=1",
					CompleteJob: true,
				}, nil
			}
			return queue.ReconcileResult{Outcome: queue.ReconcileStillUncertain}, nil
		})

		resolved, recErr := krn.JobQueue().ReconcileUncertainJobs(ctx)
		if recErr != nil || resolved != 1 {
			t.Fatalf("ReconcileUncertainJobs failed: resolved=%d err=%v", resolved, recErr)
		}
		reconciledJob, _ := krn.GetPolyglotJob("job-crash-uncertain-1")
		if reconciledJob.Status != queue.StatusCompleted || reconciledJob.Effects[0].Status != queue.EffectReconciledCompleted {
			t.Fatalf("expected reconciled job StatusCompleted + EffectReconciledCompleted, got %+v", reconciledJob)
		}

		// Wait for rawgo-pm supervisor to finish auto-restarting the crashed PHP replica before Subtest C.
		waitForCondition(t, 4*time.Second, "rawphp-sdk pool healthy after replica crash recovery", func() bool {
			r, cErr := krn.CallBridge(ctx, "rawphp-sdk", bridge.CallRequest{
				Operation:   "php.checkout",
				ContentType: "application/json",
				Payload:     []byte(`{"order_id":"ord-post-crash"}`),
			})
			return cErr == nil && r.Status == 200
		})
	})

	// =========================================================================
	// Subtest C: 3-Runtime Compensating Saga (RawPHP -> RawPy -> RawPress FPM)
	// =========================================================================
	t.Run("CrossLanguageCompensatingSaga_ForwardAndReverseCompensation", func(t *testing.T) {
		if err := krn.RegisterPolyglotSaga(kernel.PolyglotSagaSpec{
			Name:        "order.fulfill.v3",
			Description: "3-runtime saga spanning RawPHP credit, RawPy stock, and RawPress php-fpm publish",
			Steps: []kernel.PolyglotSagaStepSpec{
				{
					Name:          "reserve_credit",
					TargetService: "rawphp-sdk",
					ForwardOp:     "php.saga.reserve_credit",
					CompensateOp:  "php.saga.release_credit",
				},
				{
					Name:          "allocate_stock",
					TargetService: "rawpy-sdk",
					ForwardOp:     "py.saga.allocate_stock",
					CompensateOp:  "py.saga.deallocate_stock",
				},
				{
					Name:          "publish_order",
					TargetService: "rawpress-fpm",
					ForwardOp:     "/fpm/wp-json/rawpress/v1/saga/publish-order",
					CompensateOp:  "/fpm/wp-json/rawpress/v1/saga/revert-order",
				},
			},
		}); err != nil {
			t.Fatalf("RegisterPolyglotSaga: %v", err)
		}

		// 1. Happy path across all 3 runtimes!
		happyReq := `{"saga_id":"saga-happy-1","saga":"order.fulfill.v3","input":{"order_id":"ord-saga-ok","amount_cents":5500,"sku":"SKU-SAGA","fail_publish":false}}`
		respOK, err := http.Post("http://"+krn.Addr()+"/_runtime/mesh/sagas/execute", "application/json", strings.NewReader(happyReq))
		if err != nil {
			t.Fatalf("POST /_runtime/mesh/sagas/execute (happy): %v", err)
		}
		var execOK reconcile.SagaExecution
		_ = json.NewDecoder(respOK.Body).Decode(&execOK)
		_ = respOK.Body.Close()

		if respOK.StatusCode != http.StatusOK || execOK.Status != reconcile.SagaStatusCompleted {
			t.Fatalf("expected HTTP 200 + SagaStatusCompleted, got HTTP %d %+v", respOK.StatusCode, execOK)
		}
		if execOK.State["credit_reservation_id"] != "cred-ord-saga-ok" ||
			execOK.State["stock_allocation_id"] != "stk-ord-saga-ok" ||
			execOK.State["cms_post_id"] != "wp-order-ord-saga-ok" {
			t.Fatalf("expected merged cross-language saga state from PHP + Python + php-fpm, got %+v", execOK.State)
		}

		// 2. Step-3 failure in RawPress php-fpm -> automatic reverse compensation across Python then PHP!
		failReq := `{"saga_id":"saga-rollback-1","saga":"order.fulfill.v3","input":{"order_id":"ord-saga-rb","amount_cents":9900,"sku":"SKU-RARE","fail_publish":true}}`
		respRB, err := http.Post("http://"+krn.Addr()+"/_runtime/mesh/sagas/execute", "application/json", strings.NewReader(failReq))
		if err != nil {
			t.Fatalf("POST /_runtime/mesh/sagas/execute (rollback): %v", err)
		}
		var execRB reconcile.SagaExecution
		_ = json.NewDecoder(respRB.Body).Decode(&execRB)
		_ = respRB.Body.Close()

		if respRB.StatusCode != http.StatusConflict || execRB.Status != reconcile.SagaStatusCompensated {
			t.Fatalf("expected HTTP 409 + SagaStatusCompensated, got HTTP %d %+v", respRB.StatusCode, execRB)
		}
		if len(execRB.Steps) != 3 ||
			execRB.Steps[0].Status != reconcile.SagaStepCompensated ||
			execRB.Steps[1].Status != reconcile.SagaStepCompensated ||
			execRB.Steps[2].Status != reconcile.SagaStepFailed {
			t.Fatalf("unexpected per-step compensation statuses: %+v", execRB.Steps)
		}

		stockVal, okStock := krn.HostKVGet("saga:stock:ord-saga-rb")
		creditVal, okCred := krn.HostKVGet("saga:credit:ord-saga-rb")
		if !okStock || stockVal != "compensated_deallocated:stk-ord-saga-rb" {
			t.Fatalf("expected Python reverse stock compensation in KV, got %q (ok=%v)", stockVal, okStock)
		}
		if !okCred || creditVal != "compensated_released:cred-ord-saga-rb" {
			t.Fatalf("expected PHP reverse credit compensation in KV, got %q (ok=%v)", creditVal, okCred)
		}
	})
}

// TestHitlessMultiProcessRollingUpgrade_SCMRightsZeroDroppedTraffic proves live two-OS-process
// rolling upgrade over Unix SCM_RIGHTS (ServeUpgradeHandoffSocket + StartInheritedFromUnixSocket)
// under continuous concurrent HTTP, rawgo.bridge/v1.2 ("RBG1") TCP, and UDP datagram load on the
// exact same 127.0.0.1:<port> with gen1_pid != gen2_pid and ZERO dropped requests or packets.
func TestHitlessMultiProcessRollingUpgrade_SCMRightsZeroDroppedTraffic(t *testing.T) {
	shortDir, err := os.MkdirTemp("/tmp", "rghu-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortDir) })
	if canon, cErr := filepath.EvalSymlinks(shortDir); cErr == nil {
		shortDir = canon
	}

	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}

	// 1. Build the standalone rawgo-runtime CLI binary for real multi-process execution.
	binPath := filepath.Join(shortDir, "rawgo-runtime-bin")
	buildCmd := exec.Command("go", "build", "-o", binPath, "./cmd/rawgo-runtime")
	buildCmd.Dir = wd
	buildCmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	if out, bErr := buildCmd.CombinedOutput(); bErr != nil {
		t.Fatalf("go build rawgo-runtime failed: %v\n%s", bErr, string(out))
	}

	handoffSock := filepath.Join(shortDir, "handoff.sock")
	gen1ReadyFile := filepath.Join(shortDir, "gen1.ready.json")
	gen2ReadyFile := filepath.Join(shortDir, "gen2.ready.json")
	const secret = "hitless-scm-rights-secret-v3"

	type readyDoc struct {
		Addr string `json:"addr"`
		Port int    `json:"port"`
		PID  int    `json:"pid"`
		Gen  string `json:"gen"`
	}
	readReady := func(path string) (readyDoc, bool) {
		b, rErr := os.ReadFile(path)
		if rErr != nil || len(b) == 0 {
			return readyDoc{}, false
		}
		var d readyDoc
		if jErr := json.Unmarshal(b, &d); jErr != nil || d.PID <= 0 || d.Port <= 0 {
			return readyDoc{}, false
		}
		return d, true
	}

	// 2. Spawn Generation-1 OS process!
	var gen1Out bytes.Buffer
	cmd1 := exec.Command(
		binPath, "serve",
		"--addr", "127.0.0.1:0",
		"--testdata", filepath.Join(wd, "testdata"),
		"--minimal",
		"--handoff-listen", handoffSock,
		"--handoff-secret", secret,
		"--ready-file", gen1ReadyFile,
		"--gen-label", "gen1",
	)
	cmd1.Stdout = &gen1Out
	cmd1.Stderr = &gen1Out
	if err := cmd1.Start(); err != nil {
		t.Fatalf("start gen1 process: %v", err)
	}
	gen1Done := make(chan error, 1)
	go func() { gen1Done <- cmd1.Wait() }()
	t.Cleanup(func() {
		if cmd1.Process != nil {
			_ = cmd1.Process.Signal(syscall.SIGTERM)
		}
	})

	var gen1 readyDoc
	waitForCondition(t, 8*time.Second, "gen1 ready file", func() bool {
		var ok bool
		gen1, ok = readReady(gen1ReadyFile)
		return ok
	})

	// 3. Start continuous concurrent HTTP, RBG1 TCP, and UDP traffic loops against gen1.Addr!
	loadCtx, stopLoad := context.WithCancel(context.Background())
	var loadWG sync.WaitGroup

	var (
		httpOK, httpErrCount atomic.Uint64
		rbg1OK, rbg1ErrCount atomic.Uint64
		udpOK, udpErrCount   atomic.Uint64

		pidMu        sync.Mutex
		httpPIDsSeen = make(map[int]uint64)
		rbg1PIDsSeen = make(map[int]uint64)
		udpPIDsSeen  = make(map[int]uint64)
		firstErrMsg  string
	)
	recordErr := func(counter *atomic.Uint64, proto string, err error) {
		if loadCtx.Err() != nil {
			return
		}
		counter.Add(1)
		pidMu.Lock()
		if firstErrMsg == "" {
			firstErrMsg = fmt.Sprintf("%s error: %v", proto, err)
		}
		pidMu.Unlock()
	}

	// 3a. HTTP load workers (fresh TCP dials on every request to hammer the inherited TCP accept socket)
	for w := 0; w < 3; w++ {
		loadWG.Add(1)
		go func() {
			defer loadWG.Done()
			cli := &http.Client{
				Timeout: 2 * time.Second,
				Transport: &http.Transport{
					DisableKeepAlives: true,
				},
			}
			for loadCtx.Err() == nil {
				req, _ := http.NewRequestWithContext(loadCtx, http.MethodGet, "http://"+gen1.Addr+"/go/pid", nil)
				resp, rErr := cli.Do(req)
				if rErr != nil {
					recordErr(&httpErrCount, "HTTP", rErr)
					continue
				}
				body, bErr := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if bErr != nil || resp.StatusCode != http.StatusOK {
					recordErr(&httpErrCount, "HTTP", fmt.Errorf("status=%d err=%v body=%s", resp.StatusCode, bErr, string(body)))
					continue
				}
				var doc struct {
					PID int `json:"pid"`
				}
				if jErr := json.Unmarshal(body, &doc); jErr != nil || doc.PID <= 0 {
					recordErr(&httpErrCount, "HTTP-JSON", fmt.Errorf("err=%v body=%s", jErr, string(body)))
					continue
				}
				pidMu.Lock()
				httpPIDsSeen[doc.PID]++
				pidMu.Unlock()
				httpOK.Add(1)
				time.Sleep(3 * time.Millisecond)
			}
		}()
	}

	// 3b. RBG1 v1.2 TCP load workers (fresh TCP dials + HELLO/HELLO_ACK + kernel.ping RPC)
	for w := 0; w < 2; w++ {
		loadWG.Add(1)
		go func() {
			defer loadWG.Done()
			pol := bridge.DefaultLocalWorkerPolicy()
			for loadCtx.Err() == nil {
				cCfg := bridge.DefaultClientConfig(bridge.TargetEndpoint{Network: "tcp", Address: gen1.Addr})
				cCfg.Policy = pol
				cCfg.DialTimeout = 2 * time.Second
				cCfg.HandshakeTimeout = 2 * time.Second
				cli, dErr := bridge.DialClient(loadCtx, cCfg)
				if dErr != nil {
					recordErr(&rbg1ErrCount, "RBG1-Dial", dErr)
					continue
				}
				resp, cErr := cli.Call(loadCtx, bridge.CallRequest{
					Operation:   "kernel.ping",
					ContentType: "application/json",
					Payload:     []byte(`{}`),
					Idempotent:  true,
				})
				_ = cli.Close()
				if cErr != nil || resp.Status != 200 {
					recordErr(&rbg1ErrCount, "RBG1-Call", fmt.Errorf("err=%v resp=%+v", cErr, resp))
					continue
				}
				var doc struct {
					PID int `json:"pid"`
				}
				if jErr := json.Unmarshal(resp.Payload, &doc); jErr != nil || doc.PID <= 0 {
					recordErr(&rbg1ErrCount, "RBG1-JSON", jErr)
					continue
				}
				pidMu.Lock()
				rbg1PIDsSeen[doc.PID]++
				pidMu.Unlock()
				rbg1OK.Add(1)
				time.Sleep(4 * time.Millisecond)
			}
		}()
	}

	// 3c. UDP datagram load workers ("UPNG:seq=..." -> "UPONG:<pid>:<gen>:seq=...")
	for w := 0; w < 2; w++ {
		workerID := w
		loadWG.Add(1)
		go func() {
			defer loadWG.Done()
			uAddr, _ := net.ResolveUDPAddr("udp", gen1.Addr)
			uConn, dErr := net.DialUDP("udp", nil, uAddr)
			if dErr != nil {
				recordErr(&udpErrCount, "UDP-Dial", dErr)
				return
			}
			defer func() { _ = uConn.Close() }()
			var seq uint64
			var buf [512]byte
			for loadCtx.Err() == nil {
				seq++
				tag := fmt.Sprintf("w%d-s%d", workerID, seq)
				_ = uConn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
				if _, wErr := uConn.Write([]byte("UPNG:" + tag)); wErr != nil {
					recordErr(&udpErrCount, "UDP-Write", wErr)
					continue
				}
				n, rErr := uConn.Read(buf[:])
				if rErr != nil {
					recordErr(&udpErrCount, "UDP-Read", rErr)
					continue
				}
				reply := string(buf[:n])
				// Expected: "UPONG:<pid>:<gen>:<tag>"
				parts := strings.SplitN(reply, ":", 4)
				if len(parts) != 4 || parts[0] != "UPONG" || parts[3] != tag {
					recordErr(&udpErrCount, "UDP-Match", fmt.Errorf("unexpected reply %q for tag %q", reply, tag))
					continue
				}
				pid, pErr := strconv.Atoi(parts[1])
				if pErr != nil || pid <= 0 {
					recordErr(&udpErrCount, "UDP-PID", fmt.Errorf("invalid pid in %q", reply))
					continue
				}
				pidMu.Lock()
				udpPIDsSeen[pid]++
				pidMu.Unlock()
				udpOK.Add(1)
				time.Sleep(3 * time.Millisecond)
			}
		}()
	}

	// Wait until all 3 protocol loops have verified live traffic through Generation-1!
	waitForCondition(t, 6*time.Second, "initial multi-protocol traffic on gen1", func() bool {
		pidMu.Lock()
		defer pidMu.Unlock()
		return httpPIDsSeen[gen1.PID] >= 10 && rbg1PIDsSeen[gen1.PID] >= 6 && udpPIDsSeen[gen1.PID] >= 10
	})

	// 4. Verify unauthorized handoff attempt is rejected and does NOT disrupt Generation-1!
	badConn, err := net.Dial("unix", handoffSock)
	if err != nil {
		stopLoad()
		loadWG.Wait()
		t.Fatalf("Dial(handoffSock) for unauthorized test: %v", err)
	}
	_, _ = io.WriteString(badConn, "HANDOFF wrong-token\n")
	badReply, _ := bufio.NewReader(badConn).ReadString('\n')
	_ = badConn.Close()
	if !strings.HasPrefix(badReply, "ERR unauthorized") {
		stopLoad()
		loadWG.Wait()
		t.Fatalf("expected ERR unauthorized from handoff socket, got %q", badReply)
	}

	// 5. Launch Generation-2 OS process inheriting TCP+UDP listeners over SCM_RIGHTS!
	var gen2Out bytes.Buffer
	cmd2 := exec.Command(
		binPath, "serve",
		"--inherit-from", handoffSock,
		"--handoff-secret", secret,
		"--testdata", filepath.Join(wd, "testdata"),
		"--minimal",
		"--ready-file", gen2ReadyFile,
		"--gen-label", "gen2",
	)
	cmd2.Stdout = &gen2Out
	cmd2.Stderr = &gen2Out
	if err := cmd2.Start(); err != nil {
		stopLoad()
		loadWG.Wait()
		t.Fatalf("start gen2 process: %v", err)
	}
	gen2Done := make(chan error, 1)
	go func() { gen2Done <- cmd2.Wait() }()
	t.Cleanup(func() {
		if cmd2.Process != nil {
			_ = cmd2.Process.Signal(syscall.SIGTERM)
		}
	})

	var gen2 readyDoc
	waitForCondition(t, 8*time.Second, "gen2 ready file", func() bool {
		var ok bool
		gen2, ok = readReady(gen2ReadyFile)
		return ok
	})

	if gen2.PID == gen1.PID {
		stopLoad()
		loadWG.Wait()
		t.Fatalf("expected distinct OS PIDs across rolling upgrade, got %d == %d", gen1.PID, gen2.PID)
	}
	if gen2.Port != gen1.Port || gen2.Addr != gen1.Addr {
		stopLoad()
		loadWG.Wait()
		t.Fatalf("expected inherited identical IP:port %s, got %s", gen1.Addr, gen2.Addr)
	}

	// Verify Generation-1 drains and exits cleanly with exit code 0 while traffic keeps flowing!
	select {
	case g1Err := <-gen1Done:
		if g1Err != nil {
			stopLoad()
			loadWG.Wait()
			t.Fatalf("expected Generation-1 OS process to exit 0 after SCM_RIGHTS handoff drain, got %v\n%s", g1Err, gen1Out.String())
		}
	case <-time.After(8 * time.Second):
		stopLoad()
		loadWG.Wait()
		t.Fatalf("timed out waiting for Generation-1 OS process (pid=%d) to drain and exit\n%s", gen1.PID, gen1Out.String())
	}

	// Wait until all 3 protocol loops have served substantial traffic on Generation-2 AFTER Gen-1 exited!
	waitForCondition(t, 6*time.Second, "post-upgrade multi-protocol traffic on gen2", func() bool {
		pidMu.Lock()
		defer pidMu.Unlock()
		return httpPIDsSeen[gen2.PID] >= 15 && rbg1PIDsSeen[gen2.PID] >= 8 && udpPIDsSeen[gen2.PID] >= 15
	})

	// Stop load generators cleanly and assert ZERO dropped requests/packets across the rolling upgrade!
	stopLoad()
	loadWG.Wait()

	if httpErrCount.Load() != 0 || rbg1ErrCount.Load() != 0 || udpErrCount.Load() != 0 {
		t.Fatalf(
			"expected ZERO dropped requests/packets during live SCM_RIGHTS rolling upgrade (gen1_pid=%d -> gen2_pid=%d on %s), got httpErr=%d rbg1Err=%d udpErr=%d (firstErr=%s)\ngen1:\n%s\ngen2:\n%s",
			gen1.PID, gen2.PID, gen1.Addr,
			httpErrCount.Load(), rbg1ErrCount.Load(), udpErrCount.Load(), firstErrMsg,
			gen1Out.String(), gen2Out.String(),
		)
	}
	if httpOK.Load() < 25 || rbg1OK.Load() < 14 || udpOK.Load() < 25 {
		t.Fatalf("unexpectedly low completed counts: httpOK=%d rbg1OK=%d udpOK=%d", httpOK.Load(), rbg1OK.Load(), udpOK.Load())
	}

	// 6. Gracefully stop Generation-2 and verify full socket release (immediate port reuse).
	_ = cmd2.Process.Signal(syscall.SIGTERM)
	select {
	case g2Err := <-gen2Done:
		if g2Err != nil {
			t.Fatalf("expected Generation-2 OS process to exit 0 on SIGTERM, got %v\n%s", g2Err, gen2Out.String())
		}
	case <-time.After(6 * time.Second):
		t.Fatalf("timed out waiting for Generation-2 OS process to exit on SIGTERM")
	}

	rebindTCP, err := net.Listen("tcp", gen1.Addr)
	if err != nil {
		t.Fatalf("expected immediate TCP port reuse on %s after Gen-2 shutdown: %v", gen1.Addr, err)
	}
	_ = rebindTCP.Close()
	rebindUDP, err := net.ListenPacket("udp", gen1.Addr)
	if err != nil {
		t.Fatalf("expected immediate UDP port reuse on %s after Gen-2 shutdown: %v", gen1.Addr, err)
	}
	_ = rebindUDP.Close()
}
