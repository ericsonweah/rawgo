package concurrency_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/concurrency"
)

func ExampleNewExecutor() {
	budget, _ := concurrency.NewBudget(concurrency.BudgetConfig{
		Name:     "worker-memory-kb",
		Capacity: 1024,
	})
	exec, _ := concurrency.NewExecutor(concurrency.ExecutorConfig{
		Name:          "image-resizer",
		MaxWorkers:    2,
		QueueCapacity: 4,
		Budget:        budget,
	})

	fut, err := concurrency.SubmitValue(exec, context.Background(), func(ctx context.Context) (string, error) {
		return "resized:avatar.png", nil
	}, concurrency.WithTaskName("resize-avatar"), concurrency.WithTaskWeight(256))
	if err != nil {
		fmt.Println("error:", err)
		return
	}

	res, err := fut.Wait(context.Background())
	rep, _ := exec.Shutdown(context.Background())
	fmt.Printf("result=%s err=%v clean=%v reserved=%d\n", res, err, rep.Clean, budget.Reserved())
	// Output:
	// result=resized:avatar.png err=<nil> clean=true reserved=0
}

func ExampleNewTaskGroup() {
	tg, _ := concurrency.NewTaskGroup(context.Background(), concurrency.GroupConfig{
		Name:           "fanout-fetch",
		Mode:           concurrency.CancelOnError,
		MaxConcurrency: 2,
	})

	_ = tg.Go(func(ctx context.Context) error {
		return errors.New("upstream 503")
	})
	_ = tg.Go(func(ctx context.Context) error {
		<-ctx.Done()
		return context.Cause(ctx)
	})

	rep, err := tg.Wait(context.Background())
	fmt.Printf("finished=%v failed=%d err=%v\n", rep.Finished, rep.Failed, err)
	// Output:
	// finished=true failed=1 err=upstream 503
}

func ExampleRunStage() {
	ctx := context.Background()
	src := concurrency.SourceFromSlice(ctx, []int{1, 2, 3, 4}, 2)

	outCh, handle, _ := concurrency.RunStage(ctx, src, concurrency.StageConfig{
		Name:             "square-ordered",
		Workers:          2,
		OutputBuffer:     2,
		Order:            concurrency.OrderPreserveInput,
		MaxReorderBuffer: 4,
	}, func(ctx context.Context, v int) (int, error) {
		if v%2 == 1 {
			time.Sleep(time.Millisecond)
		}
		return v * v, nil
	})

	var vals []int
	for item := range outCh {
		vals = append(vals, item.Value)
	}
	_ = handle.Wait(ctx)
	fmt.Printf("ordered=%v\n", vals)
	// Output:
	// ordered=[1 4 9 16]
}
