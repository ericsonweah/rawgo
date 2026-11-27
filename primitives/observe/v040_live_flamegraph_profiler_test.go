package observe

import (
	"sync"
	"testing"
	"time"
)

func TestCaptureLiveRuntimeProfileGoroutineAndHeapFlamegraph(t *testing.T) {
	stopCh := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-stopCh
		}()
	}
	defer func() {
		close(stopCh)
		wg.Wait()
	}()

	// Allocate sample heap slice so MemStats/MemProfile are active
	sink := make([][]byte, 32)
	for i := range sink {
		sink[i] = make([]byte, 4096)
	}

	gSnap := CaptureLiveRuntimeProfile("goroutine", 0, 6)
	if gSnap.NumGoroutine < 5 || len(gSnap.Frames) == 0 || len(gSnap.GoroutineGroups) == 0 || gSnap.TopHotSymbol == "" {
		t.Fatalf("expected populated goroutine flamegraph & state groups, got %+v", gSnap)
	}

	hSnap := CaptureLiveRuntimeProfile("heap", 0, 6)
	if hSnap.HeapAllocBytes == 0 || len(hSnap.Frames) == 0 {
		t.Fatalf("expected populated heap flamegraph snapshot, got %+v", hSnap)
	}

	cSnap := CaptureLiveRuntimeProfile("cpu", 15*time.Millisecond, 6)
	if cSnap.Focus != "cpu" || len(cSnap.Frames) == 0 {
		t.Fatalf("expected populated cpu flamegraph snapshot, got %+v", cSnap)
	}
	_ = sink
}
