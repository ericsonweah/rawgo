package cicd_test

import (
	"context"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/cicd"
)

func FuzzParsePipelineJSON(f *testing.F) {
	f.Add([]byte(`{"id":"ci","name":"CI","tasks":[{"id":"build","action":"exec","command":["go","version"]}]}`))
	f.Add([]byte(`{"id":"cycle","tasks":[{"id":"a","needs":["b"],"action":"noop"},{"id":"b","needs":["a"],"action":"noop"}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = cicd.ParsePipelineJSON(data)
	})
}

func BenchmarkCompilePlanMatrixDAG(b *testing.B) {
	spec := cicd.PipelineSpec{
		ID: "bench-matrix",
		Tasks: []cicd.TaskSpec{
			{ID: "lint", Action: "noop"},
			{
				ID:     "test",
				Needs:  []string{"lint"},
				Matrix: map[string][]string{"go": {"1.26", "1.27"}, "os": {"linux", "darwin", "windows"}},
				Action: "noop",
			},
			{ID: "package", Needs: []string{"test"}, Action: "noop"},
		},
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := cicd.CompilePlan(spec)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkExecuteParallelDAG8Tasks(b *testing.B) {
	eng := cicd.NewEngine(cicd.EngineOptions{MaxConcurrency: 8})
	eng.RegisterAction("fast", func(ctx context.Context, tc *cicd.TaskExecutionContext) error {
		return nil
	})
	spec := cicd.PipelineSpec{
		ID: "parallel-8",
		Tasks: []cicd.TaskSpec{
			{ID: "root", Action: "fast"},
			{ID: "w1", Needs: []string{"root"}, Action: "fast"},
			{ID: "w2", Needs: []string{"root"}, Action: "fast"},
			{ID: "w3", Needs: []string{"root"}, Action: "fast"},
			{ID: "w4", Needs: []string{"root"}, Action: "fast"},
			{ID: "w5", Needs: []string{"root"}, Action: "fast"},
			{ID: "w6", Needs: []string{"root"}, Action: "fast"},
			{ID: "sink", Needs: []string{"w1", "w2", "w3", "w4", "w5", "w6"}, Action: "fast"},
		},
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := eng.ExecutePipeline(ctx, spec, cicd.RunOptions{})
		if err != nil {
			b.Fatal(err)
		}
	}
}
