package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/workflow"
)

func buildEngine() *workflow.Engine {
	eng := workflow.NewEngine(workflow.NewMemoryWorkflowStore())
	eng.RegisterActivity("reserve_inventory", func(ctx *workflow.ActivityContext, input map[string]any) (map[string]any, error) {
		ctx.RecordHeartbeat(map[string]any{"sku": input["sku"], "status": "reserving"})
		return map[string]any{"reservation_id": "res_101", "sku": input["sku"]}, nil
	})
	eng.RegisterWorkflow("inventory_pipeline", func(wctx *workflow.WorkflowContext, input map[string]any) (map[string]any, error) {
		res, err := wctx.ExecuteActivity("reserve_inventory", input)
		if err != nil {
			return nil, err
		}
		if err := wctx.Sleep(1 * time.Millisecond); err != nil {
			return nil, err
		}
		return res, nil
	})
	return eng
}

func main() {
	eng := buildEngine()
	run, err := eng.Start(context.Background(), workflow.StartOptions{
		RunID:        "demo-wf-1",
		WorkflowName: "inventory_pipeline",
		Input:        map[string]any{"sku": "SKU-900"},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "workflow error: %v\n", err)
		os.Exit(1)
	}
	raw, _ := json.MarshalIndent(run, "", "  ")
	fmt.Println(string(raw))
}
