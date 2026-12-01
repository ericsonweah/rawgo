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
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

type queueInspectReport struct {
	Status                 string   `json:"status"`
	SchedulerVersion       string   `json:"scheduler_version"`
	BackendsVerified       []string `json:"backends_verified"`
	JobsPerCluster         int      `json:"jobs_per_cluster"`
	DuplicateExecutions    int32    `json:"duplicate_executions"`
	RedisCompletedJobs     int      `json:"redis_completed_jobs"`
	SQLiteCompletedJobs    int      `json:"sqlite_completed_jobs"`
	FencedCronLeaseWinners int32    `json:"fenced_cron_lease_winners"`
}

func cmdQueueInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("queue-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run multi-node distributed Queue (Redis KVBroker + SQLite SQLBroker) & Fenced Scheduler Lease self-test")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "queue-inspect: specify --self-test (and optional --json)")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	tmpDir, err := os.MkdirTemp("", "rawgo-queue-inspect-*")
	if err != nil {
		fmt.Fprintf(stderr, "queue-inspect: tempdir error: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	// 1. Standalone local WAL Queue smoke check
	localWAL, err := queue.New(queue.Options{StoragePath: filepath.Join(tmpDir, "local.wal")})
	if err != nil {
		fmt.Fprintf(stderr, "queue-inspect FAILED local WAL init: %v\n", err)
		return 1
	}
	if _, err := localWAL.Enqueue(ctx, queue.Job{Type: "local.smoke"}); err != nil {
		_ = localWAL.Shutdown(ctx)
		fmt.Fprintf(stderr, "queue-inspect FAILED local WAL enqueue: %v\n", err)
		return 1
	}
	_ = localWAL.Shutdown(ctx)

	// 2. Multi-node Redis MiniServer + KVBroker + KVLeaseCoordinator
	mini, err := redis.NewMiniServer()
	if err != nil {
		fmt.Fprintf(stderr, "queue-inspect FAILED redis.NewMiniServer: %v\n", err)
		return 1
	}
	defer func() { _ = mini.Close() }()

	rCliA := redis.NewClient(redis.Options{Addr: mini.Addr()})
	defer func() { _ = rCliA.Close() }()
	rCliB := redis.NewClient(redis.Options{Addr: mini.Addr()})
	defer func() { _ = rCliB.Close() }()

	redisDone, redisDups, redisWinners, err := verifyDistributedQueueAndLeasePair(
		ctx,
		mvc.NewRedisQueueBroker(rCliA, "qinsp:q:"),
		mvc.NewRedisQueueBroker(rCliB, "qinsp:q:"),
		func(owner string) scheduler.LeaseCoordinator {
			return mvc.NewRedisSchedulerLeaseCoordinator(rCliA, owner, "qinsp:l:")
		},
	)
	if err != nil {
		fmt.Fprintf(stderr, "queue-inspect FAILED Redis cluster check: %v\n", err)
		return 1
	}

	// 3. Multi-node pure-Go SQLite + SQLBroker + SQLLeaseCoordinator
	sqlDB, err := sqlite.Open(filepath.Join(tmpDir, "queue_inspect.sqlite"))
	if err != nil {
		fmt.Fprintf(stderr, "queue-inspect FAILED sqlite.Open: %v\n", err)
		return 1
	}
	defer func() { _ = sqlDB.Close() }()

	sqlBrokerA, err := queue.NewSQLBroker(ctx, sqlDB, queue.SQLBrokerOptions{TablePrefix: "qinsp_"})
	if err != nil {
		fmt.Fprintf(stderr, "queue-inspect FAILED NewSQLBroker(A): %v\n", err)
		return 1
	}
	sqlBrokerB, err := queue.NewSQLBroker(ctx, sqlDB, queue.SQLBrokerOptions{TablePrefix: "qinsp_", SkipSchemaInit: true})
	if err != nil {
		fmt.Fprintf(stderr, "queue-inspect FAILED NewSQLBroker(B): %v\n", err)
		return 1
	}
	sqlCoordSeed, err := scheduler.NewSQLLeaseCoordinator(ctx, sqlDB, scheduler.SQLLeaseOptions{TablePrefix: "qinsp_", OwnerID: "seed"})
	if err != nil {
		fmt.Fprintf(stderr, "queue-inspect FAILED NewSQLLeaseCoordinator: %v\n", err)
		return 1
	}

	sqlDone, sqlDups, sqlWinners, err := verifyDistributedQueueAndLeasePair(
		ctx,
		sqlBrokerA,
		sqlBrokerB,
		func(owner string) scheduler.LeaseCoordinator {
			return sqlCoordSeed.WithOwner(owner)
		},
	)
	if err != nil {
		fmt.Fprintf(stderr, "queue-inspect FAILED SQLite cluster check: %v\n", err)
		return 1
	}
	if redisWinners != 1 || sqlWinners != 1 {
		fmt.Fprintf(stderr, "queue-inspect FAILED fenced lease winner check: redis=%d sql=%d\n", redisWinners, sqlWinners)
		return 1
	}

	rep := queueInspectReport{
		Status:                 "OK",
		SchedulerVersion:       scheduler.Version,
		BackendsVerified:       []string{"LocalWALQueue", "RedisKVBroker+KVLeaseCoordinator", "SQLiteSQLBroker+SQLLeaseCoordinator"},
		JobsPerCluster:         16,
		DuplicateExecutions:    redisDups + sqlDups,
		RedisCompletedJobs:     redisDone,
		SQLiteCompletedJobs:    sqlDone,
		FencedCronLeaseWinners: redisWinners,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return 0
	}
	fmt.Fprintf(stdout, "queue-inspect self-test: PASS (backends=%v, redisJobs=%d, sqliteJobs=%d, duplicates=%d, leaseWinners=%d)\n",
		rep.BackendsVerified, rep.RedisCompletedJobs, rep.SQLiteCompletedJobs, rep.DuplicateExecutions, rep.FencedCronLeaseWinners)
	return 0
}

func verifyDistributedQueueAndLeasePair(
	ctx context.Context,
	bA, bB queue.DistributedBroker,
	makeLease func(owner string) scheduler.LeaseCoordinator,
) (int, int32, int32, error) {
	// 8-node concurrent scheduler lease contention check
	const leaseNodes = 8
	barrier := make(chan struct{})
	var lwg sync.WaitGroup
	var winners atomic.Int32
	for i := 0; i < leaseNodes; i++ {
		lwg.Add(1)
		coord := makeLease(fmt.Sprintf("owner-%d", i))
		go func() {
			defer lwg.Done()
			<-barrier
			if _, ok, err := coord.Acquire(ctx, "hourly-rollup", "slot-1", 10*time.Second); err == nil && ok {
				winners.Add(1)
			}
		}()
	}
	close(barrier)
	lwg.Wait()

	producer, err := queue.New(queue.Options{Broker: bA, PollInterval: 10 * time.Millisecond})
	if err != nil {
		return 0, 0, 0, err
	}
	defer func() { _ = producer.Shutdown(ctx) }()

	worker1, err := queue.New(queue.Options{Broker: bA, PollInterval: 10 * time.Millisecond})
	if err != nil {
		return 0, 0, 0, err
	}
	defer func() { _ = worker1.Shutdown(ctx) }()

	worker2, err := queue.New(queue.Options{Broker: bB, PollInterval: 10 * time.Millisecond})
	if err != nil {
		return 0, 0, 0, err
	}
	defer func() { _ = worker2.Shutdown(ctx) }()

	var seen sync.Map
	var dups atomic.Int32
	var doneCount atomic.Int32
	handler := func(hCtx context.Context, job queue.Job) error {
		if err := queue.VerifyLease(hCtx); err != nil {
			return err
		}
		if _, loaded := seen.LoadOrStore(job.ID, true); loaded {
			dups.Add(1)
		} else {
			doneCount.Add(1)
		}
		return nil
	}
	worker1.Register("inspect.task", handler)
	worker2.Register("inspect.task", handler)

	const total = 16
	for i := 0; i < total; i++ {
		if _, err := producer.Enqueue(ctx, queue.Job{
			Type:           "inspect.task",
			IdempotencyKey: "qinsp-idem-" + strconv.Itoa(i),
			Priority:       i % 4,
		}); err != nil {
			return 0, 0, 0, err
		}
	}

	worker1.StartWorkers(ctx, 2)
	worker2.StartWorkers(ctx, 2)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && doneCount.Load() < total {
		time.Sleep(15 * time.Millisecond)
	}
	if doneCount.Load() != total {
		return int(doneCount.Load()), dups.Load(), winners.Load(), errors.New("timed out waiting for distributed workers to complete all jobs")
	}
	if dups.Load() != 0 {
		return int(doneCount.Load()), dups.Load(), winners.Load(), fmt.Errorf("detected %d duplicate job executions", dups.Load())
	}
	return int(doneCount.Load()), dups.Load(), winners.Load(), nil
}
