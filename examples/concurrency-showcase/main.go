package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/concurrency"
)

// ShowcaseReport summarizes the verified outcomes of the standalone concurrency showcase.
type ShowcaseReport struct {
	DirectExecutorValue      string
	DirectExecutorClean      bool
	FanOutCancelledSiblings  bool
	FanOutOrderedSquares     []int
	PipelineOrderedCount     int
	PipelineEarlyExitCount   int
	SharedBudgetImpossible   bool
	SharedBudgetOverloaded   bool
	SharedBudgetFinalReserve int64
	StubbornTimeoutDetected  bool
	StubbornEventuallyClean  bool
}

// RunShowcase executes all five standalone concurrency workflows (direct executor,
// bounded request fan-out with cancellation, concurrent pipeline with backpressure
// and early exit, shared weighted budgets with overload handling, and graceful/timeout shutdown).
func RunShowcase() (ShowcaseReport, error) {
	var rep ShowcaseReport
	ctx := context.Background()

	// 1. Shared weighted memory budget + Direct Executor execution.
	sharedMemBudget, err := concurrency.NewBudget(concurrency.BudgetConfig{
		Name:       "tenant-buffer-kb",
		Capacity:   512,
		MaxWaiters: 4,
		Fairness:   concurrency.FairnessFIFO,
	})
	if err != nil {
		return rep, err
	}

	exec, err := concurrency.NewExecutor(concurrency.ExecutorConfig{
		Name:          "compute-pool",
		MaxWorkers:    4,
		QueueCapacity: 8,
		Budget:        sharedMemBudget,
	})
	if err != nil {
		return rep, err
	}

	fut, err := concurrency.SubmitValue(exec, ctx, func(runCtx context.Context) (string, error) {
		return "batch-digest:ok", nil
	}, concurrency.WithTaskName("compute-digest"), concurrency.WithTaskWeight(128))
	if err != nil {
		return rep, err
	}
	val, err := fut.Wait(ctx)
	if err != nil {
		return rep, err
	}
	rep.DirectExecutorValue = val

	// 2. Bounded request fan-out with cancellation (CancelOnError) and ordered ResultGroup.
	failGroup, err := concurrency.NewTaskGroup(ctx, concurrency.GroupConfig{
		Name:           "shard-fanout",
		Mode:           concurrency.CancelOnError,
		MaxConcurrency: 3,
		Executor:       exec,
	})
	if err != nil {
		return rep, err
	}

	siblingStarted := make(chan struct{})
	siblingObservedCancel := make(chan struct{}, 1)
	_ = failGroup.Go(func(gCtx context.Context) error {
		<-siblingStarted
		return errors.New("shard-2 unavailable")
	}, concurrency.WithTaskName("shard-2"))
	_ = failGroup.Go(func(gCtx context.Context) error {
		close(siblingStarted)
		<-gCtx.Done()
		select {
		case siblingObservedCancel <- struct{}{}:
		default:
		}
		return context.Cause(gCtx)
	}, concurrency.WithTaskName("shard-1"))

	_, gErr := failGroup.Wait(ctx)
	if gErr != nil {
		select {
		case <-siblingObservedCancel:
			rep.FanOutCancelledSiblings = true
		default:
		}
	}

	rg, err := concurrency.NewResultGroup(ctx, concurrency.ResultGroupConfig[int]{
		GroupConfig: concurrency.GroupConfig{
			Name:           "ordered-squares",
			Mode:           concurrency.CancelOnError,
			MaxConcurrency: 3,
			Executor:       exec,
		},
		MaxRetainedResults: 16,
	})
	if err != nil {
		return rep, err
	}
	for i := 1; i <= 4; i++ {
		n := i
		if err := rg.Submit(ctx, func(runCtx context.Context) (int, error) {
			return n * n, nil
		}); err != nil {
			return rep, err
		}
	}
	indexed, _, err := rg.Wait(ctx)
	if err != nil {
		return rep, err
	}
	for _, item := range indexed {
		rep.FanOutOrderedSquares = append(rep.FanOutOrderedSquares, item.Value)
	}

	// 3. Concurrent pipeline with OrderPreserveInput, backpressure, and early consumer exit.
	inputs := []int{10, 20, 30, 40, 50, 60}
	src := concurrency.SourceFromSlice(ctx, inputs, 2)
	orderedOut, ordHandle, err := concurrency.RunStage(ctx, src, concurrency.StageConfig{
		Name:             "enrich-ordered",
		Workers:          3,
		OutputBuffer:     2,
		Order:            concurrency.OrderPreserveInput,
		MaxReorderBuffer: 4,
		Budget:           sharedMemBudget,
		ItemWeight:       64,
	}, func(sCtx context.Context, v int) (int, error) {
		if v == 10 {
			time.Sleep(2 * time.Millisecond)
		}
		return v + 1, nil
	})
	if err != nil {
		return rep, err
	}
	for item := range orderedOut {
		if item.Err != nil {
			return rep, item.Err
		}
		rep.PipelineOrderedCount++
	}
	if err := ordHandle.Wait(ctx); err != nil {
		return rep, err
	}

	// Early consumer termination after 3 items on a 100-item stream.
	many := make([]int, 100)
	for i := range many {
		many[i] = i + 1
	}
	earlyCtx, earlyCancel := context.WithCancel(ctx)
	earlySrc := concurrency.SourceFromSlice(earlyCtx, many, 2)
	pipeOut, pipeHandle, err := concurrency.Pipe(earlyCtx, earlySrc, concurrency.StageConfig{
		Name:         "early-exit-stage",
		Workers:      2,
		OutputBuffer: 1,
		Budget:       sharedMemBudget,
		ItemWeight:   32,
	}, func(sCtx context.Context, v int) (int, error) {
		return v * 3, nil
	})
	if err != nil {
		earlyCancel()
		return rep, err
	}
	partial, cErr := concurrency.CollectStream(earlyCtx, pipeOut, 3, pipeHandle)
	earlyCancel()
	_ = pipeHandle.Wait(ctx)
	if errors.Is(cErr, concurrency.ErrResultLimitExceeded) {
		rep.PipelineEarlyExitCount = len(partial)
	}

	// 4. Shared weighted budgets: impossible requests and explicit overload handling.
	if _, err := sharedMemBudget.TryAcquire(1024); errors.Is(err, concurrency.ErrWeightExceedsCapacity) {
		rep.SharedBudgetImpossible = true
	}
	heldLease, err := sharedMemBudget.Acquire(ctx, 450)
	if err != nil {
		return rep, err
	}
	if _, err := sharedMemBudget.TryAcquire(100); errors.Is(err, concurrency.ErrInsufficientCapacity) && errors.Is(err, concurrency.ErrOverloaded) {
		rep.SharedBudgetOverloaded = true
	}
	heldLease.Release()

	// Graceful shutdown of primary executor.
	shRep, err := exec.Shutdown(ctx)
	if err != nil {
		return rep, err
	}
	rep.DirectExecutorClean = shRep.Clean

	// 5. Uncooperative task shutdown timeout followed by cooperative recovery.
	uncoopExec, err := concurrency.NewExecutor(concurrency.ExecutorConfig{
		Name:          "uncoop-demo",
		MaxWorkers:    1,
		QueueCapacity: 1,
		Budget:        sharedMemBudget,
	})
	if err != nil {
		return rep, err
	}
	started := make(chan struct{})
	release := make(chan struct{})
	_, err = uncoopExec.Submit(ctx, func(runCtx context.Context) error {
		close(started)
		<-release
		return nil
	}, concurrency.WithTaskWeight(64))
	if err != nil {
		return rep, err
	}
	<-started

	shortCtx, shortCancel := context.WithTimeout(ctx, 15*time.Millisecond)
	_, tErr := uncoopExec.StopAndCancel(shortCtx)
	shortCancel()
	if errors.Is(tErr, concurrency.ErrShutdownTimeout) {
		rep.StubbornTimeoutDetected = true
	}
	close(release)
	finalSh, err := uncoopExec.Shutdown(ctx)
	if err == nil && finalSh.Clean {
		rep.StubbornEventuallyClean = true
	}
	rep.SharedBudgetFinalReserve = sharedMemBudget.Reserved()

	return rep, nil
}

func main() {
	rep, err := RunShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Printf("[concurrency-showcase] direct=%s clean=%v fanout_cancel=%v squares=%v ordered_pipe=%d early_exit=%d impossible_rejected=%v overload_detected=%v stubborn_timeout=%v stubborn_recovered=%v final_reserved=%d\n",
		rep.DirectExecutorValue,
		rep.DirectExecutorClean,
		rep.FanOutCancelledSiblings,
		rep.FanOutOrderedSquares,
		rep.PipelineOrderedCount,
		rep.PipelineEarlyExitCount,
		rep.SharedBudgetImpossible,
		rep.SharedBudgetOverloaded,
		rep.StubbornTimeoutDetected,
		rep.StubbornEventuallyClean,
		rep.SharedBudgetFinalReserve,
	)
}
