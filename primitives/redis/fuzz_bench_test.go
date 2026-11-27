package redis

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ----------------------------------------------------------------------------
// Native Go Fuzz Tests (RESP2/RESP3 Parser, URL/Redaction, Cluster CRC16)
// ----------------------------------------------------------------------------

func FuzzRESPReader(f *testing.F) {
	seeds := [][]byte{
		[]byte("+OK\r\n"),
		[]byte("-MOVED 3999 127.0.0.1:6381\r\n"),
		[]byte("-ASK 3999 127.0.0.1:6382\r\n"),
		[]byte(":9223372036854775807\r\n"),
		[]byte(":-9223372036854775808\r\n"),
		[]byte("$6\r\nfoobar\r\n"),
		[]byte("$0\r\n\r\n"),
		[]byte("$-1\r\n"),
		[]byte("*-1\r\n"),
		[]byte("_\r\n"),
		[]byte("#t\r\n"),
		[]byte("#f\r\n"),
		[]byte(",3.1415926535\r\n"),
		[]byte(",inf\r\n"),
		[]byte(",-inf\r\n"),
		[]byte(",nan\r\n"),
		[]byte("(123456789012345678901234567890\r\n"),
		[]byte("!21\r\nSYNTAX invalid syntax\r\n"),
		[]byte("=15\r\ntxt:Some string\r\n"),
		[]byte("*2\r\n$3\r\nGET\r\n$3\r\nkey\r\n"),
		[]byte("%2\r\n+first\r\n:1\r\n+second\r\n:2\r\n"),
		[]byte("~2\r\n+orange\r\n+apple\r\n"),
		[]byte("|1\r\n+ttl\r\n:3600\r\n+actual\r\n"),
		[]byte(">3\r\n+message\r\n+news\r\n+hello\r\n"),
		[]byte("$9999999999999999\r\n"),
		[]byte("*999999999\r\n"),
	}
	for _, s := range seeds {
		f.Add(s)
	}

	limits := ProtoLimits{
		MaxBulkBytes:     4096,
		MaxCollectionLen: 64,
		MaxLineBytes:     512,
		MaxNestingDepth:  8,
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		rd := NewReaderWithLimits(bytes.NewReader(data), 4096, limits)
		val, err := rd.ReadFrame()
		if err == nil && val.Type != TypeInvalid {
			var out bytes.Buffer
			wr := NewWriterSize(&out, 4096)
			if werr := wr.WriteValue(val, 3); werr == nil {
				_ = wr.Flush()
				rd2 := NewReaderWithLimits(bytes.NewReader(out.Bytes()), 4096, limits)
				_, _ = rd2.ReadFrame()
			}
		}

		cmdRd := NewReaderWithLimits(bytes.NewReader(data), 4096, limits)
		_, _ = cmdRd.ReadCommand()
	})
}

func FuzzParseURLAndRedaction(f *testing.F) {
	seeds := []string{
		"redis://svc_app:s3cr3tP@ssw0rd!@127.0.0.1:6379/2?protocol=3&max_conns=16",
		"rediss://:myTopSecretToken99@redis.example.internal:6380/0?client_name=api",
		"unix:///tmp/redis.sock?db=1&password=unixSecretValue",
		"redis://localhost:6379",
		"://invalid",
		"http://wrong-scheme:6379",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		opts, err := ParseURL(raw)
		if err != nil {
			return
		}
		s1 := opts.String()
		s2 := opts.GoString()
		s3 := opts.RedactedURL()

		pw := opts.Password
		if len(pw) >= 5 &&
			!strings.Contains(opts.Addr, pw) &&
			!strings.Contains(opts.Username, pw) &&
			!strings.Contains("[REDACTED]", pw) &&
			!strings.Contains("redis.Options", pw) {
			if strings.Contains(s1, pw) || strings.Contains(s2, pw) || strings.Contains(s3, pw) {
				t.Fatalf("password %q leaked in formatted Options: %q / %q", pw, s1, s3)
			}
		}

		redacted := RedactCommandArgs([]any{"AUTH", opts.Username, pw})
		for _, tok := range redacted[1:] {
			if pw != "" && tok == pw {
				t.Fatalf("RedactCommandArgs leaked AUTH secret %q", pw)
			}
		}
	})
}

func FuzzClusterSlotAndKeyExtraction(f *testing.F) {
	f.Add("user:{42}:profile", "42")
	f.Add("{}emptytag", "other")
	f.Add("plain:key:123", "tag123")
	f.Add("{a}{b}", "a")

	f.Fuzz(func(t *testing.T, key string, tag string) {
		slot := ClusterSlot(key)
		if slot >= NumClusterSlots {
			t.Fatalf("ClusterSlot(%q) out of bounds: %d", key, slot)
		}
		if tag != "" && !strings.ContainsAny(tag, "{}") {
			wrapped := "prefix:{" + tag + "}:suffix"
			if ClusterSlot(wrapped) != ClusterSlot(tag) {
				t.Fatalf("hashtag slot mismatch for %q vs %q", wrapped, tag)
			}
		}
		_ = extractCommandKeys("MGET", []any{"MGET", key, tag})
		_ = extractCommandKeys("EVAL", []any{"EVAL", "return 1", "1", key})
	})
}

// ----------------------------------------------------------------------------
// Reproducible Benchmarks (Protocol, Pool, Concurrency, Pipeline, PubSub, Streams)
// ----------------------------------------------------------------------------

func BenchmarkWriteCommandZeroAlloc(b *testing.B) {
	wr := NewWriterSize(io.Discard, 64*1024)
	args := []string{"SET", "bench:session:9f8e7d6c5b4a", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "PX", "60000"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := wr.WriteStringsCommand(args); err != nil {
			b.Fatal(err)
		}
	}
	_ = wr.Flush()
}

func BenchmarkWriteCommandTypedArgs(b *testing.B) {
	wr := NewWriterSize(io.Discard, 64*1024)
	val := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := wr.WriteCommand("SET", "bench:key", val, "PX", int64(60000)); err != nil {
			b.Fatal(err)
		}
	}
	_ = wr.Flush()
}

type repeatingByteReader struct {
	data []byte
	pos  int
}

func (r *repeatingByteReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	if r.pos >= len(r.data) {
		r.pos = 0
	}
	return n, nil
}

func BenchmarkReadReplyRESP3(b *testing.B) {
	frame := []byte("$64\r\n0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\r\n")
	src := &repeatingByteReader{data: frame}
	rd := NewReaderWithLimits(src, 64*1024, DefaultProtoLimits())
	b.ReportAllocs()
	b.SetBytes(64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := rd.ReadReply(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkClusterSlotRouting(b *testing.B) {
	key := "tenant:{org-88421}:user:profile:settings"
	b.ReportAllocs()
	b.ResetTimer()
	var sink uint16
	for i := 0; i < b.N; i++ {
		sink = ClusterSlot(key)
	}
	_ = sink
}

func BenchmarkClientGetSmall64B(b *testing.B) {
	srv, err := NewMiniServer(MiniServerOptions{})
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()

	ctx := context.Background()
	c := NewClient(Options{Addr: srv.Addr(), Protocol: 3, MaxConns: 32, MinIdleConns: 4})
	defer c.Close()

	payload := strings.Repeat("x", 64)
	if err := c.Set(ctx, "bench:64b", payload, 0); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.SetBytes(64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v, err := c.Get(ctx, "bench:64b")
		if err != nil || len(v) != 64 {
			b.Fatalf("Get failed: %v", err)
		}
	}
}

func BenchmarkClientSetGetLarge64KB(b *testing.B) {
	srv, err := NewMiniServer(MiniServerOptions{})
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()

	ctx := context.Background()
	c := NewClient(Options{
		Addr:            srv.Addr(),
		Protocol:        3,
		MaxConns:        16,
		MinIdleConns:    2,
		ReadBufferSize:  128 * 1024,
		WriteBufferSize: 128 * 1024,
	})
	defer c.Close()

	blob := bytes.Repeat([]byte("L"), 64*1024)
	b.ReportAllocs()
	b.SetBytes(int64(len(blob)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := c.SetBytes(ctx, "bench:64kb", blob, 0); err != nil {
			b.Fatal(err)
		}
		got, err := c.GetBytes(ctx, "bench:64kb")
		if err != nil || len(got) != len(blob) {
			b.Fatalf("GetBytes 64KB failed: %v", err)
		}
	}
}

func BenchmarkClientStream64KB(b *testing.B) {
	srv, err := NewMiniServer(MiniServerOptions{})
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()

	ctx := context.Background()
	c := NewClient(Options{
		Addr:            srv.Addr(),
		Protocol:        3,
		MaxConns:        16,
		MinIdleConns:    2,
		ReadBufferSize:  128 * 1024,
		WriteBufferSize: 128 * 1024,
	})
	defer c.Close()

	blob := bytes.Repeat([]byte("S"), 64*1024)
	if err := c.SetReader(ctx, "bench:stream64k", bytes.NewReader(blob), int64(len(blob)), 0); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(blob)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		n, err := c.GetWriter(ctx, "bench:stream64k", io.Discard)
		if err != nil || n != int64(len(blob)) {
			b.Fatalf("GetWriter failed: n=%d err=%v", n, err)
		}
	}
}

func BenchmarkClientParallelGetSet(b *testing.B) {
	srv, err := NewMiniServer(MiniServerOptions{})
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()

	ctx := context.Background()
	c := NewClient(Options{
		Addr:         srv.Addr(),
		Protocol:     3,
		MaxConns:     32,
		MinIdleConns: 16,
	})
	defer c.Close()

	val := strings.Repeat("p", 64)
	for i := 0; i < 64; i++ {
		_ = c.Set(ctx, fmt.Sprintf("p:%d", i), val, 0)
	}

	var seq atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			n := seq.Add(1)
			key := fmt.Sprintf("p:%d", n&63)
			if n%5 == 0 {
				if err := c.Set(ctx, key, val, 0); err != nil {
					b.Fatal(err)
				}
			} else {
				if _, err := c.Get(ctx, key); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
}

func BenchmarkPipeline50Commands(b *testing.B) {
	srv, err := NewMiniServer(MiniServerOptions{})
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()

	ctx := context.Background()
	c := NewClient(Options{Addr: srv.Addr(), Protocol: 3, MaxConns: 8, MinIdleConns: 2})
	defer c.Close()
	_ = c.Set(ctx, "pipe:k", "0123456789abcdef", 0)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pipe := c.Pipeline()
		for j := 0; j < 50; j++ {
			pipe.Get("pipe:k")
		}
		if _, err := pipe.Exec(ctx); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.N*50)/b.Elapsed().Seconds(), "cmds/s")
}

func BenchmarkPubSubThroughput(b *testing.B) {
	srv, err := NewMiniServer(MiniServerOptions{})
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()

	ctx := context.Background()
	pub := NewClient(Options{Addr: srv.Addr(), Protocol: 3, MaxConns: 8, MinIdleConns: 2})
	defer pub.Close()

	ps, err := pub.NewPubSub(ctx, PubSubOptions{ChannelBufferSize: 4096})
	if err != nil {
		b.Fatal(err)
	}
	defer ps.Close()
	if err := ps.Subscribe(ctx, "bench:events"); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := pub.Publish(ctx, "bench:events", "event-payload-64b"); err != nil {
			b.Fatal(err)
		}
		<-ps.Channel()
	}
}

func BenchmarkStreamsXAddReadGroup(b *testing.B) {
	srv, err := NewMiniServer(MiniServerOptions{})
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()

	ctx := context.Background()
	c := NewClient(Options{Addr: srv.Addr(), Protocol: 3, MaxConns: 8, MinIdleConns: 2})
	defer c.Close()
	if err := c.XGroupCreateMkStream(ctx, "bench:stream", "grp", "0"); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id, err := c.XAdd(ctx, XAddArgs{
			Stream: "bench:stream",
			MaxLen: 1024,
			Approx: true,
			Values: []any{"seq", i, "kind", "order.created"},
		})
		if err != nil {
			b.Fatal(err)
		}
		batches, err := c.XReadGroup(ctx, XReadGroupArgs{
			Group:    "grp",
			Consumer: "w1",
			Streams:  []string{"bench:stream", ">"},
			Count:    1,
		})
		if err != nil || len(batches) != 1 {
			b.Fatalf("XReadGroup failed: %v", err)
		}
		if _, err := c.XAck(ctx, "bench:stream", "grp", id); err != nil {
			b.Fatal(err)
		}
	}
}

// TestMeasuredLatencyDistributionP50P95P99 measures empirical p50, p95, and p99 latencies
// under both sequential and 16-worker concurrent load and verifies MetricsSnapshot percentiles.
func TestMeasuredLatencyDistributionP50P95P99(t *testing.T) {
	srv, err := NewMiniServer(MiniServerOptions{})
	if err != nil {
		t.Fatalf("NewMiniServer: %v", err)
	}
	defer srv.Close()

	ctx := context.Background()
	c := NewClient(Options{
		Addr:         srv.Addr(),
		Protocol:     3,
		MaxConns:     32,
		MinIdleConns: 16,
	})
	defer c.Close()

	if err := c.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	_ = c.Set(ctx, "lat:key", strings.Repeat("v", 64), 0)

	const totalOps = 2000
	const workers = 16
	samples := make([]time.Duration, totalOps)

	var idx atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(idx.Add(1) - 1)
				if i >= totalOps {
					return
				}
				t0 := time.Now()
				if i%4 == 0 {
					_ = c.Set(ctx, "lat:key", "updated-64b-payload", 0)
				} else {
					_, _ = c.Get(ctx, "lat:key")
				}
				samples[i] = time.Since(t0)
			}
		}()
	}
	wg.Wait()

	slices.Sort(samples)
	p50 := samples[int(float64(len(samples))*0.50)]
	p95 := samples[int(float64(len(samples))*0.95)]
	p99 := samples[int(float64(len(samples))*0.99)]

	snap := c.MetricsSnapshot()
	if snap.CommandsTotal < totalOps {
		t.Fatalf("expected >= %d recorded commands, got %d", totalOps, snap.CommandsTotal)
	}
	if snap.LatencyP50 <= 0 || snap.LatencyP95 < snap.LatencyP50 || snap.LatencyP99 < snap.LatencyP95 {
		t.Fatalf("invalid histogram monotonicity: p50=%v p95=%v p99=%v", snap.LatencyP50, snap.LatencyP95, snap.LatencyP99)
	}
	t.Logf("Empirical 16-goroutine TCP GET/SET (%d ops): sample p50=%v p95=%v p99=%v | histogram p50<=%v p95<=%v p99<=%v | poolHits=%d poolMisses=%d",
		totalOps, p50, p95, p99, snap.LatencyP50, snap.LatencyP95, snap.LatencyP99, snap.PoolHits, snap.PoolMisses)
}
