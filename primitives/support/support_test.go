package support_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/support"
)

func TestSetAlgebraAndDeterministicSort(t *testing.T) {
	a := support.NewSet("go", "rust", "zig")
	b := support.NewSet("go", "python", "c")

	u := a.Union(b).SortedValues(cmp.Compare[string])
	if strings.Join(u, ",") != "c,go,python,rust,zig" {
		t.Fatalf("Union = %v", u)
	}

	inter := a.Intersect(b).SortedValues(cmp.Compare[string])
	if strings.Join(inter, ",") != "go" {
		t.Fatalf("Intersect = %v", inter)
	}

	diff := a.Difference(b).SortedValues(cmp.Compare[string])
	if strings.Join(diff, ",") != "rust,zig" {
		t.Fatalf("Difference = %v", diff)
	}

	sym := a.SymmetricDifference(b).SortedValues(cmp.Compare[string])
	if strings.Join(sym, ",") != "c,python,rust,zig" {
		t.Fatalf("SymmetricDifference = %v", sym)
	}

	sub := support.NewSet("go", "zig")
	if !sub.IsSubset(a) || a.IsSubset(sub) {
		t.Fatal("IsSubset failed")
	}
	if !a.Clone().Equal(a) {
		t.Fatal("Clone.Equal failed")
	}
}

func TestCollectionTransformationsPaginationAndLazySeq(t *testing.T) {
	nums := []int{1, 2, 3, 4, 5, 6, 7}

	evens := support.Filter(nums, func(n int) bool { return n%2 == 0 })
	if len(evens) != 3 || evens[0] != 2 || evens[2] != 6 {
		t.Fatalf("Filter = %v", evens)
	}

	squaredEvens := support.FilterMap(nums, func(n int) (int, bool) {
		if n%2 == 0 {
			return n * n, true
		}
		return 0, false
	})
	if len(squaredEvens) != 3 || squaredEvens[0] != 4 || squaredEvens[2] != 36 {
		t.Fatalf("FilterMap = %v", squaredEvens)
	}

	sum := support.Reduce(nums, 0, func(acc, n int) int { return acc + n })
	if sum != 28 {
		t.Fatalf("Reduce sum = %d, want 28", sum)
	}

	groups := support.GroupBy(nums, func(n int) string {
		if n%2 == 0 {
			return "even"
		}
		return "odd"
	})
	if len(groups["even"]) != 3 || len(groups["odd"]) != 4 {
		t.Fatalf("GroupBy = %v", groups)
	}

	chunks := support.Chunk(nums, 3)
	if len(chunks) != 3 || len(chunks[0]) != 3 || len(chunks[2]) != 1 {
		t.Fatalf("Chunk = %v", chunks)
	}

	windows := support.Window([]int{10, 20, 30, 40}, 2, 1)
	if len(windows) != 3 || windows[1][0] != 20 || windows[1][1] != 30 {
		t.Fatalf("Window = %v", windows)
	}

	uniq := support.Unique([]string{"b", "a", "b", "c", "a"})
	if strings.Join(uniq, ",") != "b,a,c" {
		t.Fatalf("Unique = %v", uniq)
	}

	page := support.PaginateSlice(nums, 2, 3)
	if len(page.Items) != 3 || page.Items[0] != 4 || page.TotalPages != 3 || !page.HasNext || !page.HasPrev {
		t.Fatalf("PaginateSlice = %+v", page)
	}

	// Lazy iter.Seq pipeline: filter odd -> multiply by 10 -> take 2
	seq := support.TakeSeq(
		support.MapSeq(
			support.FilterSeq(support.SeqFromSlice(nums), func(n int) bool { return n%2 == 1 }),
			func(n int) int { return n * 10 },
		),
		2,
	)
	collected := support.CollectSeq(seq)
	if len(collected) != 2 || collected[0] != 10 || collected[1] != 30 {
		t.Fatalf("CollectSeq = %v, want [10 30]", collected)
	}
}

func TestTextCaseSlugifyMaskingAndDotPathCoercion(t *testing.T) {
	if got := support.SnakeCase("HTTPServerID"); got != "http_server_id" {
		t.Fatalf("SnakeCase = %q", got)
	}
	if got := support.ScreamingSnakeCase("HTTPServerID"); got != "HTTP_SERVER_ID" {
		t.Fatalf("ScreamingSnakeCase = %q", got)
	}
	if got := support.KebabCase("userProfileURL"); got != "user-profile-url" {
		t.Fatalf("KebabCase = %q", got)
	}
	if got := support.CamelCase("http_server_id"); got != "httpServerId" {
		t.Fatalf("CamelCase = %q", got)
	}
	if got := support.PascalCase("http_server_id"); got != "HttpServerId" {
		t.Fatalf("PascalCase = %q", got)
	}
	if got := support.Slugify("Élodie Sørensen & Co. — 2026!"); got != "elodie-sorensen-co-2026" {
		t.Fatalf("Slugify = %q", got)
	}
	if got := support.TruncateRunes("Hello 世界!", 8, "..."); got != "Hello..." {
		t.Fatalf("TruncateRunes = %q", got)
	}
	if got := support.MaskSensitive("rgo_live_9876543210", 4, 4); got != "rgo_****3210" {
		t.Fatalf("MaskSensitive = %q", got)
	}
	if got := support.MaskSensitive("short", 4, 4); got != "****" {
		t.Fatalf("MaskSensitive short = %q, want ****", got)
	}
	if got := support.HumanBytes(1572864); got != "1.50 MiB" {
		t.Fatalf("HumanBytes = %q", got)
	}

	// Dot-path map navigation & flattening
	doc := make(map[string]any)
	if err := support.SetPath(doc, "service.database.host", "db.internal"); err != nil {
		t.Fatalf("SetPath: %v", err)
	}
	if err := support.SetPath(doc, "service.database.port", 5432); err != nil {
		t.Fatalf("SetPath: %v", err)
	}
	host, ok := support.GetPath(doc, "service.database.host")
	if !ok || host != "db.internal" {
		t.Fatalf("GetPath = %v, %v", host, ok)
	}
	flat, err := support.FlattenMap(doc)
	if err != nil || flat["service.database.host"] != "db.internal" {
		t.Fatalf("FlattenMap = %v, err=%v", flat, err)
	}
	unflat, err := support.UnflattenMap(flat)
	if err != nil {
		t.Fatalf("UnflattenMap: %v", err)
	}
	portVal, _ := support.GetPath(unflat, "service.database.port")
	portInt, err := support.CoerceInt64(portVal)
	if err != nil || portInt != 5432 {
		t.Fatalf("CoerceInt64 = %d, err=%v", portInt, err)
	}

	// Overflow and invalid coercion checks
	if _, err := support.CoerceInt64(uint64(1 << 63)); !errors.Is(err, support.ErrConversionFailed) {
		t.Fatalf("expected uint64 overflow error, got %v", err)
	}
	if b, err := support.CoerceBool("yes"); err != nil || !b {
		t.Fatalf("CoerceBool('yes') = %v, %v", b, err)
	}
}

func TestOptionalJSONAndPipelineStages(t *testing.T) {
	type PatchUser struct {
		Nickname support.Optional[string] `json:"nickname"`
		Age      support.Optional[int]    `json:"age"`
	}

	var p PatchUser
	if err := json.Unmarshal([]byte(`{"nickname":"Ada","age":null}`), &p); err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	if !p.Nickname.IsPresent() || p.Nickname.ValueOr("") != "Ada" {
		t.Fatalf("Nickname = %+v", p.Nickname)
	}
	if !p.Age.IsEmpty() || p.Age.ValueOr(42) != 42 {
		t.Fatalf("Age = %+v", p.Age)
	}

	// Typed Pipeline[string] with Pipe, When, Tap, and StageError diagnostics
	var tapped string
	pipe := support.NewPipeline[string]().
		Pipe("trim", func(ctx context.Context, s string) (string, error) {
			return strings.TrimSpace(s), nil
		}).
		When("slugify_if_spaces", func(s string) bool { return strings.Contains(s, " ") }, func(ctx context.Context, s string) (string, error) {
			return support.Slugify(s), nil
		}).
		Tap("record", func(ctx context.Context, s string) error {
			tapped = s
			return nil
		})

	res, err := pipe.Execute(context.Background(), "  RawGo Support Engine  ")
	if err != nil || res != "rawgo-support-engine" || tapped != "rawgo-support-engine" {
		t.Fatalf("Pipeline.Execute = %q (tapped=%q), err=%v", res, tapped, err)
	}

	// Pipeline stage error diagnostic check
	failPipe := support.NewPipeline[int]().
		Pipe("double", func(ctx context.Context, n int) (int, error) { return n * 2, nil }).
		Pipe("reject_negative", func(ctx context.Context, n int) (int, error) {
			if n < 0 {
				return 0, errors.New("negative value")
			}
			return n, nil
		})
	_, err = failPipe.Execute(context.Background(), -5)
	var stErr *support.StageError
	if !errors.As(err, &stErr) || stErr.StageName != "reject_negative" || stErr.StageIndex != 1 {
		t.Fatalf("expected StageError at index 1 ('reject_negative'), got %v", err)
	}
}

func TestParallelMapPanicRecoveryBatcherRetryAndSingleflight(t *testing.T) {
	ctx := context.Background()
	inputs := []int{1, 2, 3, 4, 5, 6, 7, 8}

	// 1. Order-preserving ParallelMap
	squared, err := support.ParallelMap(ctx, inputs, 3, func(ctx context.Context, idx int, v int) (int, error) {
		return v * v, nil
	})
	if err != nil || len(squared) != len(inputs) {
		t.Fatalf("ParallelMap: err=%v, len=%d", err, len(squared))
	}
	for i, v := range inputs {
		if squared[i] != v*v {
			t.Fatalf("ParallelMap order mismatch at %d: got %d, want %d", i, squared[i], v*v)
		}
	}

	// 2. Panic recovery inside ParallelMap
	_, panicErr := support.ParallelMap(ctx, inputs, 2, func(ctx context.Context, idx int, v int) (int, error) {
		if v == 4 {
			panic("boom on 4")
		}
		return v, nil
	})
	if panicErr == nil || !strings.Contains(panicErr.Error(), "panic in parallel worker") {
		t.Fatalf("expected recovered panic error, got %v", panicErr)
	}

	// 3. ParallelMapSettled collects outcomes without aborting healthy items
	outcomes := support.ParallelMapSettled(ctx, []int{10, 0, 20}, 2, func(ctx context.Context, idx int, v int) (int, error) {
		if v == 0 {
			return 0, errors.New("zero divisor")
		}
		return 100 / v, nil
	})
	if len(outcomes) != 3 || !outcomes[0].IsOk() || outcomes[1].IsOk() || !outcomes[2].IsOk() {
		t.Fatalf("ParallelMapSettled = %+v", outcomes)
	}

	// 4. Batcher automatic & close flush
	var flushedBatches [][]int
	batcher := support.NewBatcher[int](3, func(ctx context.Context, batch []int) error {
		flushedBatches = append(flushedBatches, batch)
		return nil
	})
	for _, v := range []int{1, 2, 3, 4, 5} {
		if err := batcher.Add(ctx, v); err != nil {
			t.Fatalf("batcher.Add: %v", err)
		}
	}
	if err := batcher.Close(ctx); err != nil {
		t.Fatalf("batcher.Close: %v", err)
	}
	if len(flushedBatches) != 2 || len(flushedBatches[0]) != 3 || len(flushedBatches[1]) != 2 {
		t.Fatalf("flushedBatches = %v", flushedBatches)
	}

	// 5. Retry with exponential backoff + jitter
	var attempts atomic.Int32
	val, err := support.Retry(ctx, support.RetryPolicy{
		MaxAttempts: 4,
		BaseDelay:   time.Millisecond,
		MaxDelay:    5 * time.Millisecond,
		Jitter:      true,
	}, func(ctx context.Context, attempt int) (string, error) {
		if attempts.Add(1) < 3 {
			return "", errors.New("temporary failure")
		}
		return "recovered", nil
	})
	if err != nil || val != "recovered" || attempts.Load() != 3 {
		t.Fatalf("Retry = %q, attempts=%d, err=%v", val, attempts.Load(), err)
	}

	// 6. Generic Singleflight Group[K, V]
	group := support.NewGroup[string, int]()
	var executions atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err, _ := group.Do(ctx, "expensive-key", func(ctx context.Context) (int, error) {
				executions.Add(1)
				time.Sleep(15 * time.Millisecond)
				return 42, nil
			})
			if err != nil || v != 42 {
				t.Errorf("singleflight Do: v=%d, err=%v", v, err)
			}
		}()
	}
	wg.Wait()
	if executions.Load() != 1 {
		t.Fatalf("expected 1 coalesced execution, got %d", executions.Load())
	}
}
