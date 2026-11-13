package support_test

import (
	"context"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/support"
)

func FuzzTextCaseAndSlugify(f *testing.F) {
	f.Add("HTTPServerID")
	f.Add("Élodie Sørensen & Co. 2026!")
	f.Add("snake_case_identifier_v2")
	f.Add("   ---   ")

	f.Fuzz(func(t *testing.T, input string) {
		_ = support.SnakeCase(input)
		_ = support.ScreamingSnakeCase(input)
		_ = support.KebabCase(input)
		_ = support.CamelCase(input)
		_ = support.PascalCase(input)
		_ = support.Slugify(input)
		_ = support.MaskSensitive(input, 2, 2)
		_ = support.TruncateRunes(input, 12, "...")
	})
}

func FuzzDotPathSetAndFlatten(f *testing.F) {
	f.Add("service.database.host", "localhost")
	f.Add("a.b.c.d", "val")

	f.Fuzz(func(t *testing.T, path, val string) {
		m := make(map[string]any)
		if err := support.SetPath(m, path, val); err == nil {
			_, _ = support.GetPath(m, path)
			if flat, err := support.FlattenMap(m); err == nil {
				_, _ = support.UnflattenMap(flat)
			}
		}
	})
}

var benchSlice = func() []int {
	s := make([]int, 1024)
	for i := range s {
		s[i] = i
	}
	return s
}()

func BenchmarkEagerFilterMapSlice(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		filtered := support.Filter(benchSlice, func(n int) bool { return n%2 == 0 })
		mapped := support.Map(filtered, func(n int) int { return n * 3 })
		if len(mapped) > 10 {
			mapped = mapped[:10]
		}
		if len(mapped) != 10 {
			b.Fatal("unexpected len")
		}
	}
}

func BenchmarkLazySeqFilterMapTake10(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := support.TakeSeq(
			support.MapSeq(
				support.FilterSeq(support.SeqFromSlice(benchSlice), func(n int) bool { return n%2 == 0 }),
				func(n int) int { return n * 3 },
			),
			10,
		)
		sum := 0
		for v := range seq {
			sum += v
		}
		if sum == 0 {
			b.Fatal("unexpected sum")
		}
	}
}

func BenchmarkSnakeCaseAcronymAware(b *testing.B) {
	input := "HTTPServerRequestID"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got := support.SnakeCase(input); got == "" {
			b.Fatal("empty")
		}
	}
}

func BenchmarkPipelineExecute3Stages(b *testing.B) {
	pipe := support.NewPipeline[int]().
		Pipe("add", func(ctx context.Context, v int) (int, error) { return v + 10, nil }).
		Pipe("mul", func(ctx context.Context, v int) (int, error) { return v * 2, nil }).
		Pipe("sub", func(ctx context.Context, v int) (int, error) { return v - 5, nil })
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := pipe.Execute(ctx, 7)
		if err != nil || res != 29 {
			b.Fatal("unexpected pipeline result")
		}
	}
}

func BenchmarkParallelMapWorkers(b *testing.B) {
	items := benchSlice[:64]
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := support.ParallelMap(ctx, items, 4, func(ctx context.Context, idx int, v int) (int, error) {
			return v * 2, nil
		})
		if err != nil || len(res) != 64 {
			b.Fatal("unexpected ParallelMap result")
		}
	}
}
