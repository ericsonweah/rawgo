package mvc_test

import (
	"context"
	"io"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

func TestDistributedQueueAndSchedulerMultiNodeFailover(t *testing.T) {
	t.Run("RedisMiniServer_ProducerAndMultiWorkerCluster", func(t *testing.T) {
		mini, err := redis.NewMiniServer()
		if err != nil {
			t.Fatalf("redis.NewMiniServer: %v", err)
		}
		defer func() { _ = mini.Close() }()

		runDistributedQueueAndSchedulerScenario(t, func(t *testing.T, nodeName string, workers int) *mvc.App {
			t.Helper()
			cfg := config.New()
			cfg.Set("APP_NAME", nodeName)
			cfg.Set("APP_SECRET", "distributed-queue-sched-secret-key-2026!")
			cfg.Set("DATA_DIR", t.TempDir())
			cfg.Set("REDIS_URL", "redis://"+mini.Addr())
			cfg.Set("QUEUE_WORKERS", strconv.Itoa(workers))
			app, err := mvc.New(mvc.Options{
				Config:                     cfg,
				LogWriter:                  io.Discard,
				EnableRedisQueueBroker:     true,
				EnableRedisSchedulerLeases: true,
			})
			if err != nil {
				t.Fatalf("mvc.New(%s): %v", nodeName, err)
			}
			return app
		})
	})

	t.Run("SQLiteSQLBrokerAndLeases_ProducerAndMultiWorkerCluster", func(t *testing.T) {
		sqlPath := filepath.Join(t.TempDir(), "mvc_cluster_queue_sched.sqlite")
		sqlDB, err := sqlite.Open(sqlPath)
		if err != nil {
			t.Fatalf("sqlite.Open: %v", err)
		}
		defer func() { _ = sqlDB.Close() }()

		ctx := context.Background()
		sharedBroker, err := queue.NewSQLBroker(ctx, sqlDB, queue.SQLBrokerOptions{
			TablePrefix: "mvc_q_",
			Dialect:     queue.SQLDialectQuestion,
		})
		if err != nil {
			t.Fatalf("queue.NewSQLBroker: %v", err)
		}
		baseLeaseCoord, err := scheduler.NewSQLLeaseCoordinator(ctx, sqlDB, scheduler.SQLLeaseOptions{
			TablePrefix: "mvc_s_",
			Dialect:     scheduler.SQLDialectQuestion,
			OwnerID:     "seed",
		})
		if err != nil {
			t.Fatalf("scheduler.NewSQLLeaseCoordinator: %v", err)
		}

		runDistributedQueueAndSchedulerScenario(t, func(t *testing.T, nodeName string, workers int) *mvc.App {
			t.Helper()
			cfg := config.New()
			cfg.Set("APP_NAME", nodeName)
			cfg.Set("APP_SECRET", "distributed-queue-sched-secret-key-2026!")
			cfg.Set("DATA_DIR", t.TempDir())
			cfg.Set("QUEUE_WORKERS", strconv.Itoa(workers))
			app, err := mvc.New(mvc.Options{
				Config:                    cfg,
				LogWriter:                 io.Discard,
				QueueBroker:               sharedBroker,
				SchedulerLeaseCoordinator: baseLeaseCoord.WithOwner(nodeName),
			})
			if err != nil {
				t.Fatalf("mvc.New(%s): %v", nodeName, err)
			}
			return app
		})
	})
}

type fulfillOrderPayload struct {
	OrderID int    `json:"order_id"`
	Origin  string `json:"origin"`
}

func runDistributedQueueAndSchedulerScenario(
	t *testing.T,
	makeNode func(t *testing.T, nodeName string, workers int) *mvc.App,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Node A: Web producer node (0 background queue workers!)
	webNode := makeNode(t, "web-producer-a", 0)
	defer func() { _ = webNode.Shutdown(context.Background()) }()

	// Node B & Node C: Dedicated background worker + OnOneServer cron nodes (2 workers each)
	workerB := makeNode(t, "worker-node-b", 2)
	workerBStopped := false
	defer func() {
		if !workerBStopped {
			_ = workerB.Shutdown(context.Background())
		}
	}()

	workerC := makeNode(t, "worker-node-c", 2)
	defer func() { _ = workerC.Shutdown(context.Background()) }()

	var fulfilled sync.Map
	var duplicateFulfillments atomic.Int32
	var fulfilledCount atomic.Int32
	var cronSweepsB, cronSweepsC atomic.Int32

	attachWorkerHandlers := func(app *mvc.App, cronCounter *atomic.Int32) {
		queue.RegisterTyped(app.Queue, "order.fulfill", func(hCtx context.Context, p fulfillOrderPayload, job queue.Job) error {
			if err := queue.VerifyLease(hCtx); err != nil {
				return err
			}
			if _, dup := fulfilled.LoadOrStore(p.OrderID, app.Config.String("APP_NAME", "")); dup {
				duplicateFulfillments.Add(1)
			} else {
				fulfilledCount.Add(1)
			}
			return nil
		})
		app.Queue.Register("cron.billing.sweep", func(hCtx context.Context, _ queue.Job) error {
			if err := queue.VerifyLease(hCtx); err != nil {
				return err
			}
			cronCounter.Add(1)
			return nil
		})
		_, err := app.Scheduler.Register(scheduler.Definition{
			ID:            "billing-sweep",
			TaskName:      "cron.billing.sweep",
			Interval:      45 * time.Millisecond,
			ExecutionMode: scheduler.ExecutionModeDispatch,
			OnOneServer:   true,
			LeaseTTL:      70 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("Scheduler.Register: %v", err)
		}
	}

	attachWorkerHandlers(workerB, &cronSweepsB)
	attachWorkerHandlers(workerC, &cronSweepsC)

	if err := webNode.Start(ctx); err != nil {
		t.Fatalf("webNode.Start: %v", err)
	}
	if err := workerB.Start(ctx); err != nil {
		t.Fatalf("workerB.Start: %v", err)
	}
	if err := workerC.Start(ctx); err != nil {
		t.Fatalf("workerC.Start: %v", err)
	}

	// 1. Enqueue 20 typed jobs from webNode (which runs ZERO local workers!)
	const totalOrders = 20
	for i := 1; i <= totalOrders; i++ {
		if _, err := queue.DispatchTyped(ctx, webNode.Queue, "order.fulfill", fulfillOrderPayload{
			OrderID: i,
			Origin:  "web-producer-a",
		}, queue.WithPriority(i%3)); err != nil {
			t.Fatalf("DispatchTyped order %d: %v", i, err)
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && fulfilledCount.Load() < totalOrders {
		time.Sleep(15 * time.Millisecond)
	}
	if fulfilledCount.Load() != totalOrders {
		t.Fatalf("expected all %d orders fulfilled by remote workers, got %d (stats=%+v)", totalOrders, fulfilledCount.Load(), webNode.Queue.Stats())
	}
	if duplicateFulfillments.Load() != 0 {
		t.Fatalf("detected %d duplicate order executions across worker nodes!", duplicateFulfillments.Load())
	}

	// 2. Shut down workerB mid-run, enqueue 10 more orders on webNode, and verify workerC drains both queue + OnOneServer cron!
	if err := workerB.Shutdown(ctx); err != nil {
		t.Fatalf("workerB.Shutdown: %v", err)
	}
	workerBStopped = true

	sweepsBeforeFailover := cronSweepsB.Load() + cronSweepsC.Load()
	for i := totalOrders + 1; i <= totalOrders+10; i++ {
		if _, err := queue.DispatchTyped(ctx, webNode.Queue, "order.fulfill", fulfillOrderPayload{
			OrderID: i,
			Origin:  "post-failover",
		}); err != nil {
			t.Fatalf("DispatchTyped post-failover order %d: %v", i, err)
		}
	}

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if fulfilledCount.Load() >= totalOrders+10 && (cronSweepsB.Load()+cronSweepsC.Load()) > sweepsBeforeFailover {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if fulfilledCount.Load() != totalOrders+10 {
		t.Fatalf("expected %d total orders after workerB shutdown failover, got %d", totalOrders+10, fulfilledCount.Load())
	}
	if (cronSweepsB.Load() + cronSweepsC.Load()) <= sweepsBeforeFailover {
		t.Fatalf("expected workerC to continue OnOneServer cron sweeps after workerB shutdown (before=%d B=%d C=%d)",
			sweepsBeforeFailover, cronSweepsB.Load(), cronSweepsC.Load())
	}
}
