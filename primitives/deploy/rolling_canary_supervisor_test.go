package deploy

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func synthesizeSignedTestBundle(t *testing.T, serviceName string) (string, ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	bundleDir := t.TempDir()
	_, err = SynthesizeProductionBundle(bundleDir, ProductionBundleSpec{
		ServiceName:       serviceName,
		SigningPrivateKey: priv,
	})
	if err != nil {
		t.Fatalf("SynthesizeProductionBundle: %v", err)
	}
	return bundleDir, pub, priv
}

func TestRollingCanaryHappyPathPromotion(t *testing.T) {
	if Version != "0.4.0" {
		t.Fatalf("expected deploy.Version == %q, got %q", "0.4.0", Version)
	}

	bundleDir, pubKey, _ := synthesizeSignedTestBundle(t, "rawgo-canary-api")

	var probeHits atomic.Int32
	readySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			http.NotFound(w, r)
			return
		}
		probeHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready"))
	}))
	defer readySrv.Close()

	// Also verify NewTCPReadinessProbe against a live local TCP listener with payload/prefix exchange.
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen tcp: %v", err)
	}
	defer tcpLn.Close()
	go func() {
		conn, aErr := tcpLn.Accept()
		if aErr != nil {
			return
		}
		defer conn.Close()
		var buf [4]byte
		if _, rErr := conn.Read(buf[:]); rErr == nil && string(buf[:]) == "PING" {
			_, _ = conn.Write([]byte("PONG"))
		}
	}()
	tcpProbe := NewTCPReadinessProbe(tcpLn.Addr().String(), []byte("PING"), []byte("PONG"))
	if err := tcpProbe(context.Background()); err != nil {
		t.Fatalf("NewTCPReadinessProbe failed: %v", err)
	}

	var callOrder []string
	var orderMu sync.Mutex
	recordCall := func(step string) {
		orderMu.Lock()
		callOrder = append(callOrder, step)
		orderMu.Unlock()
	}

	samples := make([]CanaryRequestSample, 100)
	for i := 0; i < 100; i++ {
		samples[i] = CanaryRequestSample{
			Latency:    time.Duration(i+1) * time.Millisecond, // 1ms..100ms -> P50=50ms, P95=95ms, P99=99ms
			StatusCode: http.StatusOK,
			IsError:    false,
		}
	}

	sup := NewRollingCanarySupervisor(1, CanaryDriver{
		StartCandidate: func(_ context.Context, gen uint64) error {
			if gen != 2 {
				t.Errorf("unexpected StartCandidate gen=%d", gen)
			}
			recordCall("start")
			return nil
		},
		CollectSamples: func(_ context.Context, gen uint64) ([]CanaryRequestSample, error) {
			if gen != 2 {
				t.Errorf("unexpected CollectSamples gen=%d", gen)
			}
			recordCall("collect")
			return samples, nil
		},
		CommitCutover: func(_ context.Context, gen uint64) error {
			if gen != 2 {
				t.Errorf("unexpected CommitCutover gen=%d", gen)
			}
			recordCall("cutover")
			return nil
		},
		DrainPrevious: func(_ context.Context, prevGen uint64) error {
			if prevGen != 1 {
				t.Errorf("unexpected DrainPrevious prevGen=%d", prevGen)
			}
			recordCall("drain")
			return nil
		},
		AbortCandidate: func(_ context.Context, _ uint64, reason string) error {
			recordCall("abort:" + reason)
			return nil
		},
	})

	policy := CanarySLOPolicy{
		RequiredHealthyProbes: 3,
		ProbeInterval:         2 * time.Millisecond,
		ProbeTimeout:          time.Second,
		MinObservationSamples: 50,
		MaxErrorRateBps:       100, // 1.00%
		MaxP95Latency:         100 * time.Millisecond,
		MaxP99Latency:         110 * time.Millisecond,
	}

	snap, err := sup.ExecuteRollout(context.Background(), CanaryRolloutSpec{
		CandidateGeneration: 2,
		BundleDir:           bundleDir,
		TrustedPublicKey:    pubKey,
		SLOPolicy:           policy,
		HTTPReadinessURL:    readySrv.URL + "/readyz",
	})
	if err != nil {
		t.Fatalf("ExecuteRollout happy path failed: %v", err)
	}

	if probeHits.Load() != 3 {
		t.Fatalf("expected exactly 3 readiness probes, got %d", probeHits.Load())
	}
	if snap.State != CanaryStatePromoted || snap.ActiveGeneration != 2 || snap.CandidateGeneration != 2 {
		t.Fatalf("unexpected promoted snapshot: %+v", snap)
	}
	if snap.PromotedCount != 1 || snap.RollbackCount != 0 {
		t.Fatalf("expected PromotedCount=1 RollbackCount=0, got %+v", snap)
	}

	v := snap.LastSLOVerdict
	if !v.Passed || v.SampleCount != 100 || v.ErrorCount != 0 || v.ErrorRateBps != 0 {
		t.Fatalf("unexpected SLO verdict counts: %+v", v)
	}
	if v.P50Latency != 50*time.Millisecond || v.P95Latency != 95*time.Millisecond || v.P99Latency != 99*time.Millisecond {
		t.Fatalf("unexpected percentile latencies: P50=%s P95=%s P99=%s", v.P50Latency, v.P95Latency, v.P99Latency)
	}

	expectedHooks := []string{"start", "collect", "cutover", "drain"}
	if strings.Join(callOrder, ",") != strings.Join(expectedHooks, ",") {
		t.Fatalf("expected hook order %v, got %v", expectedHooks, callOrder)
	}

	expectedStates := []CanaryState{
		CanaryStateVerifyingBundle,
		CanaryStateStartingCandidate,
		CanaryStateProbingReadiness,
		CanaryStateObservingSLO,
		CanaryStateCuttingOver,
		CanaryStateDrainingPrevious,
		CanaryStatePromoted,
	}
	if len(snap.Transitions) != len(expectedStates) {
		t.Fatalf("expected %d transitions, got %d (%+v)", len(expectedStates), len(snap.Transitions), snap.Transitions)
	}
	if snap.Transitions[0].From != CanaryStateIdle {
		t.Fatalf("expected initial transition From=IDLE, got %s", snap.Transitions[0].From)
	}
	for i, wantTo := range expectedStates {
		if snap.Transitions[i].To != wantTo {
			t.Fatalf("transition[%d]: expected To=%s, got %s", i, wantTo, snap.Transitions[i].To)
		}
	}
}

func TestRollingCanaryTamperedEd25519BundlePreFlightRejection(t *testing.T) {
	bundleDir, pubKey, _ := synthesizeSignedTestBundle(t, "rawgo-tamper-svc")

	// Tamper with a synthesized file in the bundle after Ed25519 signing!
	envPath := bundleDir + "/rawgo-tamper-svc.env.example"
	if err := os.WriteFile(envPath, []byte("TAMPERED_ENV=malicious\n"), 0o600); err != nil {
		t.Fatalf("tamper WriteFile: %v", err)
	}

	var candidateStarted atomic.Bool
	var cutoverCalled atomic.Bool
	var abortedReason string

	sup := NewRollingCanarySupervisor(1, CanaryDriver{
		StartCandidate: func(_ context.Context, _ uint64) error {
			candidateStarted.Store(true)
			return nil
		},
		CommitCutover: func(_ context.Context, _ uint64) error {
			cutoverCalled.Store(true)
			return nil
		},
		AbortCandidate: func(_ context.Context, _ uint64, reason string) error {
			abortedReason = reason
			return nil
		},
	})

	snap, err := sup.ExecuteRollout(context.Background(), CanaryRolloutSpec{
		CandidateGeneration: 2,
		BundleDir:           bundleDir,
		TrustedPublicKey:    pubKey,
		SLOPolicy:           DefaultCanarySLOPolicy(),
	})
	if err == nil || !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch on tampered bundle, got %v", err)
	}
	if candidateStarted.Load() {
		t.Fatalf("StartCandidate MUST NOT be called when Ed25519 bundle pre-flight verification fails")
	}
	if cutoverCalled.Load() {
		t.Fatalf("CommitCutover MUST NOT be called on bundle failure")
	}
	if snap.State != CanaryStateRolledBack || snap.ActiveGeneration != 1 || snap.RollbackCount != 1 || snap.PromotedCount != 0 {
		t.Fatalf("expected fail-closed ROLLED_BACK with ActiveGeneration=1, got %+v", snap)
	}
	if !strings.Contains(abortedReason, "pre-flight bundle verification failed") {
		t.Fatalf("expected pre-flight abort reason, got %q", abortedReason)
	}

	// Also verify untrusted/wrong Ed25519 public key fails closed before spawn!
	validBundleDir, _, _ := synthesizeSignedTestBundle(t, "rawgo-wrongkey-svc")
	wrongPub, _, _ := ed25519.GenerateKey(rand.Reader)
	snap2, err2 := sup.ExecuteRollout(context.Background(), CanaryRolloutSpec{
		CandidateGeneration: 3,
		BundleDir:           validBundleDir,
		TrustedPublicKey:    wrongPub,
		SLOPolicy:           DefaultCanarySLOPolicy(),
	})
	if err2 == nil || !errors.Is(err2, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong Ed25519 public key, got %v", err2)
	}
	if candidateStarted.Load() || snap2.ActiveGeneration != 1 || snap2.RollbackCount != 2 || snap2.State != CanaryStateRolledBack {
		t.Fatalf("expected fail-closed rollback on wrong Ed25519 key, got %+v", snap2)
	}
}

func TestRollingCanaryReadinessProbeTimeoutRollback(t *testing.T) {
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(250 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer slowSrv.Close()

	var started, aborted, cutover atomic.Bool
	sup := NewRollingCanarySupervisor(1, CanaryDriver{
		StartCandidate: func(_ context.Context, _ uint64) error {
			started.Store(true)
			return nil
		},
		CommitCutover: func(_ context.Context, _ uint64) error {
			cutover.Store(true)
			return nil
		},
		AbortCandidate: func(_ context.Context, gen uint64, _ string) error {
			if gen == 2 {
				aborted.Store(true)
			}
			return nil
		},
	})

	policy := DefaultCanarySLOPolicy()
	policy.RequiredHealthyProbes = 2
	policy.ProbeTimeout = 35 * time.Millisecond

	snap, err := sup.ExecuteRollout(context.Background(), CanaryRolloutSpec{
		CandidateGeneration: 2,
		SLOPolicy:           policy,
		HTTPReadinessURL:    slowSrv.URL + "/readyz",
	})
	if !errors.Is(err, ErrCanaryReadinessFailed) {
		t.Fatalf("expected ErrCanaryReadinessFailed on probe timeout, got %v", err)
	}
	if !started.Load() || !aborted.Load() || cutover.Load() {
		t.Fatalf("expected started=true aborted=true cutover=false, got started=%v aborted=%v cutover=%v",
			started.Load(), aborted.Load(), cutover.Load())
	}
	if snap.State != CanaryStateRolledBack || snap.ActiveGeneration != 1 || snap.RollbackCount != 1 {
		t.Fatalf("expected ROLLED_BACK with ActiveGeneration=1, got %+v", snap)
	}
}

func TestRollingCanarySLOBreachAutoRollback(t *testing.T) {
	var abortReasons []string
	var mu sync.Mutex
	var cutoverCalls atomic.Int32

	sup := NewRollingCanarySupervisor(10, CanaryDriver{
		StartCandidate: func(_ context.Context, _ uint64) error { return nil },
		ProbeReadiness: func(_ context.Context, _ uint64) error { return nil },
		CommitCutover: func(_ context.Context, _ uint64) error {
			cutoverCalls.Add(1)
			return nil
		},
		DrainPrevious: func(_ context.Context, _ uint64) error { return nil },
		AbortCandidate: func(_ context.Context, _ uint64, reason string) error {
			mu.Lock()
			abortReasons = append(abortReasons, reason)
			mu.Unlock()
			return nil
		},
	})

	// Concurrently read Snapshot() throughout rollouts to validate thread safety under -race.
	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	for r := 0; r < 4; r++ {
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			for {
				select {
				case <-stopReaders:
					return
				default:
					s := sup.Snapshot()
					_ = len(s.Transitions)
					_ = len(s.LastSLOVerdict.BreachReasons)
				}
			}
		}()
	}
	defer func() {
		close(stopReaders)
		readerWG.Wait()
	}()

	policy := CanarySLOPolicy{
		RequiredHealthyProbes: 2,
		ProbeTimeout:          time.Second,
		MinObservationSamples: 20,
		MaxErrorRateBps:       100, // 1.00%
		MaxP95Latency:         80 * time.Millisecond,
		MaxP99Latency:         120 * time.Millisecond,
	}

	// 1. P99 latency SLO breach (0 errors and P95=12ms <= 80ms, but top 2% at 320ms breaches MaxP99Latency=120ms).
	latencyBreachSamples := make([]CanaryRequestSample, 100)
	for i := 0; i < 98; i++ {
		latencyBreachSamples[i] = CanaryRequestSample{Latency: 12 * time.Millisecond, StatusCode: 200}
	}
	latencyBreachSamples[98] = CanaryRequestSample{Latency: 320 * time.Millisecond, StatusCode: 200}
	latencyBreachSamples[99] = CanaryRequestSample{Latency: 320 * time.Millisecond, StatusCode: 200}

	snap1, err1 := sup.ExecuteRollout(context.Background(), CanaryRolloutSpec{
		CandidateGeneration: 11,
		SLOPolicy:           policy,
		Samples:             latencyBreachSamples,
	})
	if !errors.Is(err1, ErrCanarySLOBreach) {
		t.Fatalf("expected ErrCanarySLOBreach on P99 spike, got %v", err1)
	}
	if snap1.State != CanaryStateRolledBack || snap1.ActiveGeneration != 10 || snap1.RollbackCount != 1 {
		t.Fatalf("unexpected snapshot after P99 breach: %+v", snap1)
	}
	if snap1.LastSLOVerdict.P99Latency != 320*time.Millisecond || snap1.LastSLOVerdict.Passed {
		t.Fatalf("unexpected LastSLOVerdict after P99 breach: %+v", snap1.LastSLOVerdict)
	}

	// 2. Error-rate SLO breach (3 HTTP 502 errors in 100 samples = 300 bps > 100 bps).
	errBreachSamples := make([]CanaryRequestSample, 100)
	for i := 0; i < 100; i++ {
		status := 200
		if i < 3 {
			status = 502
		}
		errBreachSamples[i] = CanaryRequestSample{Latency: 10 * time.Millisecond, StatusCode: status}
	}

	snap2, err2 := sup.ExecuteRollout(context.Background(), CanaryRolloutSpec{
		CandidateGeneration: 12,
		SLOPolicy:           policy,
		Samples:             errBreachSamples,
	})
	if !errors.Is(err2, ErrCanarySLOBreach) {
		t.Fatalf("expected ErrCanarySLOBreach on error-rate breach, got %v", err2)
	}
	if snap2.ActiveGeneration != 10 || snap2.RollbackCount != 2 || cutoverCalls.Load() != 0 {
		t.Fatalf("expected ActiveGeneration=10 RollbackCount=2 cutoverCalls=0, got %+v (cutover=%d)", snap2, cutoverCalls.Load())
	}
	if snap2.LastSLOVerdict.ErrorCount != 3 || snap2.LastSLOVerdict.ErrorRateBps != 300 {
		t.Fatalf("expected ErrorCount=3 ErrorRateBps=300, got %+v", snap2.LastSLOVerdict)
	}

	// 3. Recovery promotion: clean Gen-13 candidate satisfies SLO and promotes ActiveGeneration 10 -> 13!
	cleanSamples := make([]CanaryRequestSample, 40)
	for i := range cleanSamples {
		cleanSamples[i] = CanaryRequestSample{Latency: 15 * time.Millisecond, StatusCode: 200}
	}
	snap3, err3 := sup.ExecuteRollout(context.Background(), CanaryRolloutSpec{
		CandidateGeneration: 13,
		SLOPolicy:           policy,
		Samples:             cleanSamples,
	})
	if err3 != nil {
		t.Fatalf("expected clean Gen-13 promotion after rollbacks, got %v", err3)
	}
	if snap3.State != CanaryStatePromoted || snap3.ActiveGeneration != 13 || snap3.PromotedCount != 1 || snap3.RollbackCount != 2 || cutoverCalls.Load() != 1 {
		t.Fatalf("unexpected recovery promotion snapshot: %+v", snap3)
	}
}

func BenchmarkEvaluateCanaryWindowSLO(b *testing.B) {
	samples := make([]CanaryRequestSample, 256)
	for i := range samples {
		samples[i] = CanaryRequestSample{
			Latency:    time.Duration((i*17)%95+5) * time.Millisecond,
			StatusCode: 200,
			IsError:    i == 127, // 1 error in 256 (~39.06 bps -> 40 ceiling bps)
		}
	}
	policy := DefaultCanarySLOPolicy()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		verdict := EvaluateCanaryWindow(samples, policy)
		if !verdict.Passed {
			b.Fatalf("expected Passed=true, got %+v", verdict)
		}
	}
}
