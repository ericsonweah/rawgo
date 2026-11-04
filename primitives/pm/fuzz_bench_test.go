package pm

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func FuzzValidateProcessSpec(f *testing.F) {
	f.Add("api-server", "/usr/bin/env", "--port=8080", "API_TOKEN", "secret123")
	f.Add("bad name", "/bin/sh", "-c\x00evil", "KEY=BAD", "val")
	f.Add("worker#1", "", "", "", "")

	f.Fuzz(func(t *testing.T, name, cmd, arg, envKey, envVal string) {
		spec := ProcessSpec{
			Name:    name,
			Command: cmd,
			Args:    []string{arg},
			Env: map[string]string{
				envKey: envVal,
			},
		}
		err := spec.NormalizeAndValidate()
		if err == nil {
			red := spec.RedactedCopy()
			_ = red.CommandFingerprint()
		}
	})
}

func FuzzParseManifestAndDAG(f *testing.F) {
	f.Add([]byte(`{"processes":[{"name":"db","command":"/bin/true"},{"name":"api","command":"/bin/true","depends_on":["db"]}]}`))
	f.Add([]byte(`{"processes":[{"name":"a","command":"/bin/true","depends_on":["b"]},{"name":"b","command":"/bin/true","depends_on":["a"]}]}`))
	f.Add([]byte(`invalid-json`))

	f.Fuzz(func(t *testing.T, raw []byte) {
		_, _, _ = ParseManifestJSON(raw)
	})
}

func FuzzRingLineBuffer(f *testing.F) {
	f.Add("log line content", 16, 1024)
	f.Add("very long line content that exceeds small byte limit", 4, 32)

	f.Fuzz(func(t *testing.T, line string, maxLines, maxBytes int) {
		if maxLines <= 0 || maxLines > 512 {
			maxLines = 32
		}
		if maxBytes <= 0 || maxBytes > 65536 {
			maxBytes = 2048
		}
		buf := NewRingLineBuffer(maxLines, maxBytes)
		now := time.Now().UTC()
		for range 8 {
			_ = buf.Append("inst-0", StreamStdout, line, now)
		}
		entries := buf.Tail(maxLines)
		if len(entries) > maxLines {
			t.Fatalf("RingLineBuffer exceeded maxLines=%d: got %d", maxLines, len(entries))
		}
	})
}

func FuzzStateStoreSnapshot(f *testing.F) {
	f.Add([]byte(`{"version":1,"sha256_digest":"deadbeef"}`))
	f.Add([]byte(`{}`))

	f.Fuzz(func(t *testing.T, raw []byte) {
		tmpDir := t.TempDir()
		store, err := NewStateStore(tmpDir)
		if err != nil {
			return
		}
		_ = os.WriteFile(filepath.Join(tmpDir, "supervisor_state.json"), raw, 0o600)
		_, _ = store.Load()
	})
}

func BenchmarkSpecValidateAndRedact(b *testing.B) {
	base := ProcessSpec{
		Name:    "payment-worker",
		Command: "/usr/local/bin/worker",
		Args:    []string{"--concurrency", "8", "--queue", "critical"},
		Env: map[string]string{
			"APP_ENV":        "production",
			"DATABASE_TOKEN": "tok_live_secret_999",
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sp := base
		if err := sp.NormalizeAndValidate(); err != nil {
			b.Fatal(err)
		}
		red := sp.RedactedCopy()
		_ = red.CommandFingerprint()
	}
}

func BenchmarkDependencyTopologicalSort(b *testing.B) {
	specs := make([]ProcessSpec, 16)
	for i := range 16 {
		name := fmt.Sprintf("svc-%02d", i)
		var deps []string
		if i > 0 {
			deps = []string{fmt.Sprintf("svc-%02d", i-1)}
		}
		specs[i] = ProcessSpec{
			Name:      name,
			Command:   "/bin/true",
			DependsOn: deps,
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ValidateSpecsAndTopologicalOrder(specs); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRingLineBufferAppend(b *testing.B) {
	buf := NewRingLineBuffer(500, 256*1024)
	now := time.Now().UTC()
	line := "2026-11-04T20:00:00Z INFO http request completed status=200 latency_ms=1.42"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = buf.Append("web#0", StreamStdout, line, now)
	}
}

func BenchmarkStatusSnapshotConcurrent(b *testing.B) {
	sup, err := NewSupervisor(SupervisorConfig{})
	if err != nil {
		b.Fatal(err)
	}
	for i := range 8 {
		_ = sup.Register(ProcessSpec{
			Name:    fmt.Sprintf("proc-%d", i),
			Command: "/bin/sleep",
			Args:    []string{"10"},
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _ = sup.Status("proc-0")
		}
	})
}
