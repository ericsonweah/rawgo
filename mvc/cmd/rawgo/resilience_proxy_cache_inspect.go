package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/session"
)

func cmdResilienceProxyCacheInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("resilience-proxy-cache-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Reconcile v0.2.0 + Resilience v0.2.0 + Proxy v0.2.0 + Session v0.2.0 + Cache v0.2.0 + Scheduler v0.2.0 self-test")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "usage: rawgo resilience-proxy-cache-inspect --self-test [--json]")
		return 2
	}

	ctx := context.Background()
	tmpDir, err := os.MkdirTemp("", "rawgo-inc15-inspect-*")
	if err != nil {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED TempDir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	// 1. Reconcile v0.2.0: Crash-safe CRC32C WAL DurableSagaCoordinator + OracleInspector + MerkleDriftTree
	walPath := filepath.Join(tmpDir, "saga.wal")
	coord, err := reconcile.OpenDurableSagaCoordinator(reconcile.DurableSagaConfig{
		StoragePath: walPath,
	})
	if err != nil {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED OpenDurableSagaCoordinator: %v\n", err)
		return 1
	}
	var compensated atomic.Int32
	sagaDef := reconcile.DurableSagaDef{
		Name: "settlement.wire",
		Steps: []reconcile.DurableSagaStep{
			{
				Name: "reserve_hold",
				Action: func(_ context.Context, sc *reconcile.DurableStepContext) (map[string]any, error) {
					sc.Set("hold_id", "HOLD-9001")
					return map[string]any{"hold_id": "HOLD-9001"}, nil
				},
				Compensate: func(_ context.Context, _ *reconcile.DurableStepContext) (map[string]any, error) {
					compensated.Add(1)
					return map[string]any{"released": true}, nil
				},
			},
			{
				Name: "wire_dispatch",
				Action: func(_ context.Context, _ *reconcile.DurableStepContext) (map[string]any, error) {
					return nil, reconcile.ErrEffectUncertain
				},
				InspectExternal: func(_ context.Context, _ *reconcile.DurableStepContext) (reconcile.EffectResolution, error) {
					return reconcile.ResolutionConfirmedAbsent, nil
				},
			},
		},
	}
	if err := coord.RegisterSaga(sagaDef); err != nil {
		_ = coord.Close()
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED RegisterSaga: %v\n", err)
		return 1
	}
	run1, _ := coord.Execute(ctx, "saga-inc15-1", "settlement.wire", map[string]any{"amount_cents": 25000})
	if run1.Status != reconcile.SagaStatusQuarantinedUncertain {
		_ = coord.Close()
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED expected SagaStatusQuarantinedUncertain, got %s\n", run1.Status)
		return 1
	}
	_ = coord.Close()

	// Re-open WAL from disk and resolve uncertain saga via OracleInspector -> reverse compensation
	coord2, err := reconcile.OpenDurableSagaCoordinator(reconcile.DurableSagaConfig{
		StoragePath: walPath,
	})
	if err != nil {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED reopen WAL: %v\n", err)
		return 1
	}
	_ = coord2.RegisterSaga(sagaDef)
	sweepRep, err := coord2.SweepUncertainSagas(ctx)
	_ = coord2.Close()
	if err != nil || len(sweepRep.CompensatedSagas) != 1 || compensated.Load() != 1 {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED SweepUncertainSagas: err=%v rep=%+v comp=%d\n", err, sweepRep, compensated.Load())
		return 1
	}

	desiredTree := reconcile.NewMerkleDriftTree(256)
	observedTree := reconcile.NewMerkleDriftTree(256)
	for i := 0; i < 1000; i++ {
		k := reconcile.NewKey("prod", "Route", fmt.Sprintf("rt-%04d", i))
		spec := []byte(fmt.Sprintf(`{"rev":1,"idx":%d}`, i))
		desiredTree.Upsert(k, spec)
		if i == 77 || i == 512 {
			observedTree.Upsert(k, []byte(`{"rev":0,"stale":true}`))
		} else {
			observedTree.Upsert(k, spec)
		}
	}
	diffRes := reconcile.DiffMerkleTrees(desiredTree, observedTree)
	if len(diffRes.DriftedKeys) != 2 {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED DiffMerkleTrees expected 2 drifted keys, got %d\n", len(diffRes.DriftedKeys))
		return 1
	}

	// 2. Resilience v0.2.0: Google SRE Ch. 21 AdaptiveThrottle + AIMDBulkhead + ExecuteHedged[T]
	atCfg := resilience.DefaultAdaptiveThrottleConfig("inspect-sre-throttle")
	atCfg.MinRequests = 10
	atCfg.Seed = 42
	throttle, err := resilience.NewAdaptiveThrottle(atCfg)
	if err != nil {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED NewAdaptiveThrottle: %v\n", err)
		return 1
	}
	for i := 0; i < 40; i++ {
		if throttle.Allow() {
			throttle.RecordReject()
		}
	}
	atSnap := throttle.Snapshot()
	if atSnap.RejectProbability <= 0.5 || atSnap.TotalLocalRejects == 0 {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED AdaptiveThrottle did not shed overload: %+v\n", atSnap)
		return 1
	}

	aimdCfg := resilience.DefaultAIMDBulkheadConfig("inspect-aimd")
	aimdCfg.InitialLimit = 10
	aimdCfg.MinLimit = 2
	aimdCfg.MaxLimit = 20
	aimdCfg.BackoffFactor = 0.7
	aimd, err := resilience.NewAIMDBulkhead(aimdCfg)
	if err != nil {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED NewAIMDBulkhead: %v\n", err)
		return 1
	}
	p, err := aimd.Acquire(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED AIMDBulkhead.Acquire: %v\n", err)
		return 1
	}
	p.ReleaseWithError(context.DeadlineExceeded)
	if aimd.CurrentLimit() >= 10 {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED AIMDBulkhead multiplicative decrease: limit=%d\n", aimd.CurrentLimit())
		return 1
	}

	hb, _ := resilience.NewHedgeBudget(resilience.HedgeBudgetConfig{MaxHedgeRatio: 0.5, BurstHedges: 4})
	hedgeWinner, err := resilience.ExecuteHedged(ctx, resilience.HedgedCallConfig{
		Operation:  "read.quote",
		ReplayMode: resilience.ReplayIdempotent,
		HedgeDelay: 5 * time.Millisecond,
		Budget:     hb,
	}, func(legCtx context.Context, leg int) (string, error) {
		if leg == 1 {
			select {
			case <-legCtx.Done():
				return "", legCtx.Err()
			case <-time.After(80 * time.Millisecond):
				return "slow-primary", nil
			}
		}
		return "fast-hedged-leg-2", nil
	})
	if err != nil || hedgeWinner != "fast-hedged-leg-2" {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED ExecuteHedged: winner=%q err=%v\n", hedgeWinner, err)
		return 1
	}

	// 3. Proxy v0.2.0: Google Maglev O(1) Lookup Table + OutlierDetector
	maglev, err := proxy.BuildMaglevTable([]proxy.MaglevBackend{
		{ID: "backend-a", Weight: 1},
		{ID: "backend-b", Weight: 1},
		{ID: "backend-c", Weight: 1},
		{ID: "backend-d", Weight: 1},
	}, 4099)
	if err != nil {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED BuildMaglevTable: %v\n", err)
		return 1
	}
	picked, ok := maglev.Lookup("tenant:enterprise-42")
	if !ok || picked == "" {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED MaglevTable.Lookup\n")
		return 1
	}
	od := proxy.NewOutlierDetector(proxy.OutlierDetectionConfig{
		Consecutive5xxThreshold: 3,
		MaxEjectionPercent:      50,
		BaseEjectionTime:        30 * time.Second,
	}, "b1", "b2", "b3", "b4")
	for i := 0; i < 3; i++ {
		od.RecordOutcome("b1", 503)
	}
	if !od.IsEjected("b1") {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED OutlierDetector did not eject b1\n")
		return 1
	}

	// 4. Session v0.2.0: Monotonic SecurityEpoch O(1) Fleet Invalidation + Risk Evaluation
	sessMgr, err := session.NewManager(session.Options{
		Secret: []byte("0123456789abcdef0123456789abcdef"),
		Store:  session.NewMemoryStore(),
	})
	if err != nil {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED session.NewManager: %v\n", err)
		return 1
	}
	ep1, err := sessMgr.BumpUserSecurityEpoch(ctx, "usr-99")
	if err != nil || ep1 != 1 {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED BumpUserSecurityEpoch: ep=%d err=%v\n", ep1, err)
		return 1
	}
	riskDec := session.EvaluateSessionRisk(
		session.SessionSignals{IPPrefix: "203.0.113.0/24", UserAgentFamily: "Chrome", AssuranceLevel: session.AssuranceAAL2},
		session.SessionSignals{IPPrefix: "198.51.100.0/24", UserAgentFamily: "Firefox", AssuranceLevel: session.AssuranceAAL1},
	)
	if riskDec.Action != session.RiskActionRevokeSession {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED EvaluateSessionRisk expected revoke_session, got %s\n", riskDec.Action)
		return 1
	}

	// 5. Cache v0.2.0: Window-TinyLFU + XFetch + 4-Slot CuckooFilter
	wt := cache.NewWTinyLFUCache[string, int](128)
	wt.Set("hot-key", 777)
	wtVal, wtOK := wt.Get("hot-key")
	if !wtOK || wtVal != 777 {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED WTinyLFUCache Get\n")
		return 1
	}
	cf := cache.NewCuckooFilter(1024)
	if !cf.InsertString("acct:1001") || !cf.LookupString("acct:1001") {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED CuckooFilter Insert/Lookup\n")
		return 1
	}
	if !cf.DeleteString("acct:1001") || cf.LookupString("acct:1001") {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED CuckooFilter Delete\n")
		return 1
	}

	// 6. Scheduler v0.2.0: Monotonic FencedTaskGuard + HolidayCalendar Business-Day Shifting
	leaseCoord := scheduler.NewMemoryLeaseCoordinator()
	tok1, ok1, _ := leaseCoord.Acquire(ctx, "sched-eod", "occ-1", time.Minute)
	tok2, _ := leaseCoord.ForcePreempt(ctx, "sched-eod", "occ-2", time.Minute)
	guard := scheduler.NewFencedTaskGuard()
	if !ok1 || guard.ValidateAndAdvance("sched-eod", tok2.FencingToken) != nil {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED FencedTaskGuard advance\n")
		return 1
	}
	staleErr := guard.ValidateAndAdvance("sched-eod", tok1.FencingToken)
	if !errors.Is(staleErr, scheduler.ErrStaleFencingToken) {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED expected ErrStaleFencingToken, got %v\n", staleErr)
		return 1
	}
	cal := scheduler.NewHolidayCalendar(scheduler.HolidayNextBusinessDay).
		ExcludeWeekends().
		WithFixedDates("2026-07-03")
	sat := time.Date(2026, 7, 3, 9, 30, 0, 0, time.UTC) // Friday holiday -> Monday 2026-07-06
	shifted, keep := cal.Adjust(sat, time.UTC)
	if !keep || shifted.Format("2006-01-02") != "2026-07-06" {
		fmt.Fprintf(stderr, "resilience-proxy-cache-inspect FAILED HolidayCalendar.Adjust got %s keep=%v\n", shifted.Format("2006-01-02"), keep)
		return 1
	}

	report := map[string]any{
		"status":                    "ok",
		"reconcile_version":         reconcile.Version,
		"reconcile_compensated":     len(sweepRep.CompensatedSagas),
		"merkle_drifted_keys":       len(diffRes.DriftedKeys),
		"resilience_reject_prob":    atSnap.RejectProbability,
		"aimd_limit_after_timeout":  aimd.CurrentLimit(),
		"hedge_winner":              hedgeWinner,
		"proxy_maglev_backend":      picked,
		"proxy_outlier_ejected":     od.IsEjected("b1"),
		"session_version":           session.Version,
		"session_security_epoch":    ep1,
		"session_risk_action":       string(riskDec.Action),
		"cache_version":             cache.Version,
		"cuckoo_filter_deleted":     !cf.LookupString("acct:1001"),
		"scheduler_version":         scheduler.Version,
		"scheduler_fencing_epoch":   tok2.FencingToken,
		"scheduler_shifted_date":    shifted.Format("2006-01-02"),
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	fmt.Fprintf(
		stdout,
		"RESILIENCE_PROXY_CACHE_INSPECT_OK reconcile=v%s merkle_drift=%d sre_p_reject=%.2f aimd=%d hedge=%s maglev=%s session=v%s epoch=%d cache=v%s scheduler=v%s fence=%d next_bday=%s\n",
		reconcile.Version,
		len(diffRes.DriftedKeys),
		atSnap.RejectProbability,
		aimd.CurrentLimit(),
		hedgeWinner,
		picked,
		session.Version,
		ep1,
		cache.Version,
		scheduler.Version,
		tok2.FencingToken,
		shifted.Format("2006-01-02"),
	)
	return 0
}
