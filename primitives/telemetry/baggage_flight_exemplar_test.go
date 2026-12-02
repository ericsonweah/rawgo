package telemetry

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestW3CBaggagePropagationLimitsAndSpanEnrichment(t *testing.T) {
	raw := "tenant.id=acme%20corp;tier=enterprise,experiment.flag=canary-v2,secret.token=should_redact,unlisted.key=ignored"
	bag, err := ParseBaggage(raw)
	if err != nil {
		t.Fatalf("ParseBaggage: %v", err)
	}
	if v, ok := bag.Get("tenant.id"); !ok || v != "acme corp" {
		t.Fatalf("expected decoded 'acme corp', got %q (ok=%v)", v, ok)
	}

	// Round-trip via Inject & Extract over HTTPCarrier and MapCarrier
	tr := NewTracer(TracerConfig{
		ServiceName:         "checkout-svc",
		NodeID:              "node-a",
		RedactKeys:          []string{"baggage.secret.token"},
		BaggageSpanPrefixes: []string{"tenant.", "experiment.", "secret."},
	})

	ctx := ContextWithBaggage(context.Background(), bag)
	ctx, rootSpan := tr.Start(ctx, "POST /checkout")
	defer rootSpan.End()

	// Verify allowlisted baggage attributes enriched onto Span and secret redacted!
	snap := rootSpan.Snapshot()
	if snap.Attributes["baggage.tenant.id"] != "acme corp" {
		t.Fatalf("expected baggage.tenant.id='acme corp', got %+v", snap.Attributes)
	}
	if snap.Attributes["baggage.secret.token"] != "[REDACTED]" {
		t.Fatalf("expected baggage.secret.token to be redacted, got %+v", snap.Attributes["baggage.secret.token"])
	}
	if _, leaked := snap.Attributes["baggage.unlisted.key"]; leaked {
		t.Fatalf("unlisted baggage key must not be copied onto span attributes")
	}

	hdr := make(http.Header)
	if !Inject(ctx, HTTPCarrier(hdr)) {
		t.Fatalf("expected Inject to succeed")
	}
	downstreamCtx, extractedSC := Extract(context.Background(), HTTPCarrier(hdr))
	if !extractedSC.IsValid() || extractedSC.TraceID != snap.TraceID {
		t.Fatalf("unexpected extracted SpanContext: %+v", extractedSC)
	}
	extractedBag, ok := BaggageFromContext(downstreamCtx)
	if !ok {
		t.Fatalf("expected BaggageFromContext on downstream context")
	}
	if v, _ := extractedBag.Get("tenant.id"); v != "acme corp" {
		t.Fatalf("round-trip baggage mismatch: got %q", v)
	}

	// Enforce 64-member W3C ceiling
	var big Baggage
	for i := 0; i < MaxBaggageMembers; i++ {
		var setErr error
		big, setErr = big.Set("k"+strings.Repeat("x", 1)+string(rune('a'+(i%26)))+string(rune('0'+(i/26))), "v")
		if setErr != nil {
			t.Fatalf("unexpected error at member %d: %v", i, setErr)
		}
	}
	if _, overErr := big.Set("overflow_key", "1"); !errors.Is(overErr, ErrBaggageLimitExceeded) {
		t.Fatalf("expected ErrBaggageLimitExceeded beyond 64 members, got %v", overErr)
	}
}

func TestFlightRecorderRetroactiveBlackBoxAndExemplars(t *testing.T) {
	dumpDir := t.TempDir()
	tr := NewTracer(TracerConfig{
		ServiceName: "orders-api",
		NodeID:      "node-1",
		MaxSpans:    64,
		TailSampling: TailSamplingConfig{
			Enabled:            true,
			BaseSampleRate:     0.0, // Drop 100% of normal OK traces in Tracer!
			AlwaysSampleErrors: true,
			SlowThreshold:      500 * time.Millisecond,
		},
	})

	fr := NewFlightRecorder(FlightRecorderConfig{
		WindowDuration:     time.Minute,
		MaxSpans:           512,
		TriggerOnError:     true,
		MinTriggerInterval: 10 * time.Millisecond,
		AutoDumpDir:        dumpDir,
	})
	eh := NewExemplarHistogram("orders_span_seconds", 64)
	tr.SetFlightRecorder(fr)
	tr.SetExemplarHistogram(eh)

	// Concurrently generate 24 healthy precursor spans across goroutines (all dropped by TailSampling!)
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 4; i++ {
				c, sp := tr.Start(context.Background(), "db.select.inventory")
				sp.SetTransport("db")
				sp.SetStatus(StatusOK, "")
				fr.RecordNote(c, "sql", "inventory check ok", map[string]string{"worker": "w"})
				sp.End()
			}
		}(g)
	}
	wg.Wait()

	if tr.Stats().StoredSpans != 0 || tr.Stats().TailDroppedSpans != 24 {
		t.Fatalf("expected 0 stored & 24 tail-dropped spans before incident, got %+v", tr.Stats())
	}

	// Now emit 1 failing checkout span -> auto-triggers FlightRecorder!
	_, errSpan := tr.Start(context.Background(), "POST /v1/checkout")
	errSpan.SetTransport("http")
	errSpan.SetStatus(StatusError, "deadlock detected")
	errSpan.End()

	snaps := fr.Snapshots()
	if len(snaps) != 1 {
		t.Fatalf("expected 1 auto-triggered FlightSnapshot, got %d", len(snaps))
	}
	incident := snaps[0]
	// All 24 healthy precursor spans + 1 error span = 25 spans preserved in the black-box snapshot!
	if len(incident.Spans) != 25 || len(incident.Notes) != 24 || incident.Vitals.Goroutines <= 0 {
		t.Fatalf("expected 25 retroactive spans & 24 notes in FlightSnapshot, got spans=%d notes=%d vitals=%+v",
			len(incident.Spans), len(incident.Notes), incident.Vitals)
	}

	// Verify auto-dumped .rfrec.gz bundle via CLI inspect-flight
	bundlePath := filepath.Join(dumpDir, incident.ID+".rfrec.gz")
	var outBuf, errBuf bytes.Buffer
	if code := RunCLI(context.Background(), []string{"inspect-flight", "--file", bundlePath}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("inspect-flight CLI failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), "spans=25") {
		t.Fatalf("unexpected inspect-flight output: %s", outBuf.String())
	}

	// Verify OpenMetrics 1.0 exemplar formatting
	om := eh.RenderOpenMetrics()
	if !strings.Contains(om, `orders_span_seconds_bucket{`) || !strings.Contains(om, `trace_id="`) || !strings.HasSuffix(om, "# EOF\n") {
		t.Fatalf("unexpected OpenMetrics exemplar output:\n%s", om)
	}
}

func FuzzParseBaggageAndFlightRecorder(f *testing.F) {
	f.Add("tenant.id=acme%20corp;region=us-east,mode=fast")
	f.Add("invalid_no_equals,;;=bad,%ZZ")
	f.Add(strings.Repeat("a=b,", 80))

	fr := NewFlightRecorder(FlightRecorderConfig{MaxSpans: 128})
	f.Fuzz(func(t *testing.T, rawHeader string) {
		bag, err := ParseBaggage(rawHeader)
		if err == nil && bag.Len() > 0 {
			encoded := bag.String()
			reparsed, err2 := ParseBaggage(encoded)
			if err2 != nil {
				t.Fatalf("round-trip ParseBaggage(%q) failed: %v", encoded, err2)
			}
			if reparsed.Len() != bag.Len() {
				t.Fatalf("member count changed on round-trip: %d != %d", reparsed.Len(), bag.Len())
			}
		}
		fr.RecordNote(context.Background(), "fuzz", rawHeader, nil)
	})
}

func BenchmarkBaggageAndFlightRecorderHotPath(b *testing.B) {
	tr := NewTracer(TracerConfig{
		ServiceName:         "bench-svc",
		NodeID:              "n1",
		BaggageSpanPrefixes: []string{"tenant."},
		TailSampling: TailSamplingConfig{
			Enabled:        true,
			BaseSampleRate: 0.01,
		},
	})
	fr := NewFlightRecorder(FlightRecorderConfig{MaxSpans: 4096})
	eh := NewExemplarHistogram("bench_span_seconds", 128)
	tr.SetFlightRecorder(fr)
	tr.SetExemplarHistogram(eh)

	bag, _ := ParseBaggage("tenant.id=t-100,release.sha=abcdef1")
	ctx := ContextWithBaggage(context.Background(), bag)

	b.Run("SpanStartEndWithBaggageFlightAndExemplar", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, sp := tr.Start(ctx, "GET /items")
			sp.End()
		}
	})

	b.Run("ParseAndFormatW3CBaggage", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			parsed, err := ParseBaggage("tenant.id=acme%20corp;tier=pro,region=eu-central")
			if err != nil {
				b.Fatal(err)
			}
			_ = parsed.String()
		}
	})
}
