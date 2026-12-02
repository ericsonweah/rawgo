package cdc

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"
)

type smallStepReader struct {
	r    io.Reader
	step int
}

func (s *smallStepReader) Read(p []byte) (int, error) {
	if len(p) > s.step {
		p = p[:s.step]
	}
	return s.r.Read(p)
}

func FuzzFastCDCSplitAndStream(f *testing.F) {
	f.Add([]byte{}, uint8(0))
	f.Add([]byte("short-payload"), uint8(1))
	f.Add(makeDeterministicStream(4096, 0x123456789abcdef0), uint8(7))
	f.Add(bytes.Repeat([]byte("A"), 5000), uint8(19))

	f.Fuzz(func(t *testing.T, data []byte, stepByte uint8) {
		cfg := Config{
			MinSize: 32 + int(stepByte%32),
			AvgSize: 128 + int(stepByte%128),
			MaxSize: 512 + int(stepByte)*2,
		}
		chunker, err := NewChunker(cfg)
		if err != nil {
			t.Fatalf("NewChunker(%+v) failed: %v", cfg, err)
		}

		expected := chunker.Split(data)

		step := int(stepByte%63) + 1
		var streamed []Chunk
		var reconstructed bytes.Buffer
		err = chunker.SplitReader(&smallStepReader{r: bytes.NewReader(data), step: step}, func(ch Chunk) error {
			streamed = append(streamed, ch)
			reconstructed.Write(ch.Data)
			return nil
		})
		if err != nil {
			t.Fatalf("SplitReader failed: %v", err)
		}

		if !bytes.Equal(reconstructed.Bytes(), data) {
			t.Fatalf("reconstructed bytes (len=%d) != input data (len=%d)", reconstructed.Len(), len(data))
		}
		if len(streamed) != len(expected) {
			t.Fatalf("SplitReader produced %d chunks, Split produced %d chunks", len(streamed), len(expected))
		}
		curOff := 0
		for i := range expected {
			a, b := expected[i], streamed[i]
			if b.Offset != curOff || a.Index != b.Index || a.Offset != b.Offset || a.Length != b.Length ||
				a.SHA256 != b.SHA256 || a.GearFP != b.GearFP || !bytes.Equal(a.Data, b.Data) {
				t.Fatalf("chunk[%d] mismatch: Split=%+v vs SplitReader=%+v", i, a, b)
			}
			curOff += b.Length
		}
	})
}

func TestCompactBeforeLSNBoundsRetentionSafely(t *testing.T) {
	ctx := context.Background()

	// 1. TransactionalOutboxRouter.CompactBeforeLSN
	router := NewTransactionalOutboxRouter(OutboxRouterConfig{MaxDedupWindow: 32, MaxDeliveryAttempts: 2})
	for i := uint64(1); i <= 6; i++ {
		if _, err := router.Publish(ctx, OutboxEvent{
			EventID:     "ev-" + string(rune('0'+i)),
			ProducerID:  "prod-1",
			SequenceLSN: i,
			EventType:   "item.saved",
		}, nil); err != nil {
			t.Fatalf("Publish %d: %v", i, err)
		}
	}
	if removed := router.CompactBeforeLSN(4); removed != 3 {
		t.Fatalf("expected 3 compacted outbox events (< LSN 4), got %d", removed)
	}
	var replayed []uint64
	rep, err := router.ReplayFromLSN(ctx, 0, func(_ context.Context, ev OutboxEvent) error {
		replayed = append(replayed, ev.CommitLSN)
		return nil
	})
	if err != nil || rep.EventsReplayed != 3 || replayed[0] != 4 || replayed[2] != 6 {
		t.Fatalf("unexpected post-compaction replay: rep=%+v lsns=%v err=%v", rep, replayed, err)
	}

	// 2. ImmutableMutationStream.CompactBeforeLSN preserves chain verification & monotonic Seq
	stream := NewImmutableMutationStream()
	t0 := time.Now().UTC()
	for i := 1; i <= 5; i++ {
		stream.AppendMutation("tenant_a", "doc", "d1", CDCOpUpdate, "sys", map[string]any{"v": i}, t0)
	}
	if removed := stream.CompactBeforeLSN(4); removed != 3 {
		t.Fatalf("expected 3 compacted stream events, got %d", removed)
	}
	e6 := stream.AppendMutation("tenant_a", "doc", "d1", CDCOpUpdate, "sys", map[string]any{"v": 6}, t0)
	if e6.Seq != 6 {
		t.Fatalf("expected post-compaction AppendMutation Seq=6, got %d", e6.Seq)
	}
	if ok, head := stream.VerifyIntegrity(); !ok || head != 6 {
		t.Fatalf("expected intact SHA-256 chain up to seq 6 after compaction, got ok=%v head=%d", ok, head)
	}

	// 3. LiveMemoryTable.CompactBeforeLSN
	tbl := NewLiveMemoryTable("items", 1)
	for i := 1; i <= 5; i++ {
		tbl.Upsert("k1", map[string]any{"rev": i})
	}
	if removed := tbl.CompactBeforeLSN(4); removed != 3 {
		t.Fatalf("expected 3 compacted WAL records, got %d", removed)
	}
	if tail := tbl.ReadWALAfter(0, 10); len(tail) != 2 || tail[0].LSN != 4 || tail[1].LSN != 5 {
		t.Fatalf("unexpected post-compaction WAL tail: %+v", tail)
	}
}

func TestCDCCLISelfTestJSON(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s, stdout=%s)", code, errBuf.String(), out.String())
	}
	if !bytes.Contains(out.Bytes(), []byte(`"ok":true`)) {
		t.Fatalf("expected ok:true in JSON output, got %s", out.String())
	}
}
