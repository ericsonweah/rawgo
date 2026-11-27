package queue

import (
	"context"
	"path/filepath"
	"os"
	"strconv"
	"testing"
	"time"
)

func FuzzWALRecordDecodeAndRecovery(f *testing.F) {
	f.Add([]byte(""))
	f.Add([]byte("[]\n"))
	f.Add([]byte("{\"v\":1,\"op\":\"upsert\",\"seq\":1,\"crc\":0,\"data\":{\"id\":\"job_1\",\"type\":\"demo\"}}\n"))
	f.Add([]byte("{\"v\":1,\"op\":\"snapshot\",\"seq\":1,\"crc\":12345,\"data\":{\"v\":1,\"jobs\":[]}}"))
	f.Add([]byte("{\"v\":99,\"op\":\"upsert\",\"seq\":1,\"crc\":0,\"data\":{}}\n"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 256*1024 {
			return
		}
		dir := t.TempDir()
		storePath := filepath.Join(dir, "fuzz.wal")
		if err := os.WriteFile(storePath, raw, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		_, _ = VerifyStorageFile(storePath, 64*1024)

		q, err := New(Options{
			StoragePath:       storePath,
			MaxWALRecordBytes: 64 * 1024,
		})
		if err == nil && q != nil {
			_ = q.Shutdown(context.Background())
		}
	})
}

func FuzzJobAdmissionAndValidation(f *testing.F) {
	f.Add("email.send", "notifications", "tenant_1", "idem_1", 1, "k1", "v1", []byte(`{"ok":true}`))
	f.Add("", "default", "", "", 0, "", "", []byte{})
	f.Add("billing.charge", "critical", "t_2", "idem_2", 2, "meta_key", "meta_val", []byte(`12345`))

	f.Fuzz(func(t *testing.T, jobType, queueName, tenantID, idemKey string, version int, metaK, metaV string, data []byte) {
		q, err := New(Options{
			MaxPayloadBytes:       1024,
			MaxMetadataEntries:    4,
			MaxMetadataKeyBytes:   32,
			MaxMetadataValueBytes: 64,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = q.Shutdown(context.Background()) }()

		var meta map[string]string
		if metaK != "" || metaV != "" {
			meta = map[string]string{metaK: metaV}
		}
		job, err := q.Enqueue(context.Background(), Job{
			Type:           jobType,
			Queue:          queueName,
			TenantID:       tenantID,
			IdempotencyKey: idemKey,
			PayloadVersion: version,
			Metadata:       meta,
			Data:           data,
		})
		if err == nil {
			if got, ok := q.Get(job.ID); !ok || got.ID != job.ID {
				t.Fatalf("accepted job %s missing from Get()", job.ID)
			}
		}
	})
}

func FuzzParseCron(f *testing.F) {
	f.Add("*/5 * * * *")
	f.Add("0 9-17/2 * 1-6 1,3,5")
	f.Add("invalid cron")
	f.Add("59 23 31 12 7")

	ref := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, expr string) {
		sched, err := ParseCron(expr)
		if err == nil && sched != nil {
			next := sched.Next(ref)
			if !next.IsZero() && !next.After(ref) {
				t.Fatalf("Next(%v) returned non-future timestamp %v for expr %q", ref, next, expr)
			}
		}
	})
}

func BenchmarkVolatileEnqueue(b *testing.B) {
	ctx := context.Background()
	q, err := New(Options{
		MaxPending: b.N + 1024,
	})
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	payload := []byte(`{"invoice_id":"inv_9001","amount_cents":14900}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := q.Enqueue(ctx, Job{
			Type: "invoice.issue",
			Data: payload,
		}); err != nil {
			b.Fatalf("Enqueue: %v", err)
		}
	}
}

func BenchmarkDurableEnqueue(b *testing.B) {
	ctx := context.Background()
	storePath := filepath.Join(b.TempDir(), "bench_enqueue.wal")
	q, err := New(Options{
		StoragePath:           storePath,
		MaxPending:            b.N + 1024,
		DisableAutoCompaction: true,
	})
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	payload := []byte(`{"invoice_id":"inv_9001","amount_cents":14900}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := q.Enqueue(ctx, Job{
			Type: "invoice.issue",
			Data: payload,
		}); err != nil {
			b.Fatalf("Enqueue: %v", err)
		}
	}
}

func BenchmarkDurableEnqueueBatch16(b *testing.B) {
	ctx := context.Background()
	storePath := filepath.Join(b.TempDir(), "bench_batch16.wal")
	q, err := New(Options{
		StoragePath:           storePath,
		MaxPending:            (b.N * 16) + 1024,
		DisableAutoCompaction: true,
	})
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	batch := make([]Job, 16)
	for i := range batch {
		batch[i] = Job{
			Type: "invoice.issue",
			Data: []byte(`{"invoice_id":"inv_batch","amount_cents":2500}`),
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := q.EnqueueBatch(ctx, batch, BatchEnqueueOptions{Mode: BatchAtomic}); err != nil {
			b.Fatalf("EnqueueBatch: %v", err)
		}
	}
}

func BenchmarkDurableReserveAck(b *testing.B) {
	ctx := context.Background()
	storePath := filepath.Join(b.TempDir(), "bench_reserve_ack.wal")
	q, err := New(Options{
		StoragePath:           storePath,
		MaxPending:            b.N + 1024,
		DisableAutoCompaction: true,
	})
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	defer func() { _ = q.Shutdown(ctx) }()

	payload := []byte(`{"user_id":"usr_42"}`)
	for i := 0; i < b.N; i++ {
		if _, err := q.Enqueue(ctx, Job{Type: "audit.write", Data: payload}); err != nil {
			b.Fatalf("seed Enqueue: %v", err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, ok, err := q.Reserve(ctx)
		if err != nil || !ok {
			b.Fatalf("Reserve: ok=%v err=%v", ok, err)
		}
		if _, err := q.Ack(ctx, res.Receipt); err != nil {
			b.Fatalf("Ack: %v", err)
		}
	}
}

func BenchmarkColdRestartRecovery100Jobs(b *testing.B) {
	ctx := context.Background()
	storePath := filepath.Join(b.TempDir(), "bench_cold_recovery.wal")
	qSeed, err := New(Options{
		StoragePath: storePath,
		MaxPending:  256,
	})
	if err != nil {
		b.Fatalf("seed New: %v", err)
	}
	for i := 0; i < 100; i++ {
		_, err := qSeed.Enqueue(ctx, Job{
			Type:           "index.document",
			IdempotencyKey: "doc_" + strconv.Itoa(i),
			Payload:        map[string]string{"doc_id": strconv.Itoa(i)},
		})
		if err != nil {
			b.Fatalf("seed Enqueue: %v", err)
		}
	}
	_ = qSeed.Shutdown(ctx)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		qRec, err := New(Options{StoragePath: storePath})
		if err != nil {
			b.Fatalf("recovery New: %v", err)
		}
		_ = qRec.Shutdown(ctx)
	}
}
