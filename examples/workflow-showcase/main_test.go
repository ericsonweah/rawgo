package main

import (
	"context"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/workflow"
)

func TestStandaloneWorkflowShowcase(t *testing.T) {
	eng := buildEngine()
	run, err := eng.Start(context.Background(), workflow.StartOptions{
		RunID:        "demo-wf-test",
		WorkflowName: "inventory_pipeline",
		Input:        map[string]any{"sku": "SKU-900"},
	})
	if err != nil || run.Status != workflow.StatusCompleted || run.Output["reservation_id"] != "res_101" {
		t.Fatalf("unexpected run result: %+v (err=%v)", run, err)
	}
}
