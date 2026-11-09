package test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type customErr struct {
	Code int
	Msg  string
}

func (e *customErr) Error() string {
	return fmt.Sprintf("code=%d: %s", e.Code, e.Msg)
}

type cyclicNode struct {
	Name string
	Next *cyclicNode
}

func TestAssertionsEqualityAndDiagnostics(t *testing.T) {
	t.Parallel()

	// Fast-path generic assertions
	RequireTrue(t, Equal(t, 42, 42))
	RequireEqual(t, "rawgo", "rawgo")
	RequireNotEqual(t, 10, 20)
	RequireTrue(t, True(t, true))
	RequireTrue(t, False(t, false))

	// Deliberate failures captured via RecorderTB
	rec := NewRecorderTB(t)
	aborted := rec.RunGuarded(func(tb testing.TB) {
		Equal(tb, 10, 20, "mismatch index=%d", 3)
		RequireEqual(tb, "alpha", "beta")
		// Unreachable after RequireEqual
		Equal(tb, 1, 2)
	})
	RequireTrue(t, aborted, "RequireEqual should trigger FailNow on RecorderTB")
	RequireTrue(t, rec.Failed())
	RequireTrue(t, rec.WasFatal())
	RequireLen(t, rec.Messages(), 2)
	ContainsSubstring(t, rec.Messages()[0], "mismatch index=3")

	// Typed nil vs untyped nil semantics
	var typedNil *cyclicNode
	RequireTrue(t, Nil(t, nil))
	RequireTrue(t, Nil(t, typedNil))
	RequireTrue(t, NotNil(t, &cyclicNode{Name: "root"}))

	// DeepCompare distinguishes (*cyclicNode)(nil) from untyped nil and from different pointer types
	ok, reason := DeepCompare(typedNil, nil)
	RequireFalse(t, ok)
	ContainsSubstring(t, reason, "(*test.cyclicNode)(nil)")

	var otherNil *customErr
	ok, reason = DeepCompare(typedNil, otherNil)
	RequireFalse(t, ok)
	ContainsSubstring(t, reason, "type mismatch")

	// Nil vs empty slices and maps
	var nilSlice []int
	emptySlice := []int{}
	ok, reason = DeepCompare(nilSlice, emptySlice)
	RequireFalse(t, ok)
	ContainsSubstring(t, reason, "nil vs empty slice")
	RequireTrue(t, DeepEqual(t, nilSlice, emptySlice, WithEquateEmpty()))

	var nilMap map[string]int
	emptyMap := map[string]int{}
	ok, _ = DeepCompare(nilMap, emptyMap)
	RequireFalse(t, ok)
	RequireTrue(t, DeepEqual(t, nilMap, emptyMap, WithEquateEmpty()))

	// Cyclic structures and MaxDepth bounds
	a1 := &cyclicNode{Name: "cycle"}
	a1.Next = a1
	a2 := &cyclicNode{Name: "cycle"}
	a2.Next = a2
	RequireTrue(t, DeepEqual(t, a1, a2))

	deep1 := &cyclicNode{Name: "l1", Next: &cyclicNode{Name: "l2", Next: &cyclicNode{Name: "l3"}}}
	deep2 := &cyclicNode{Name: "l1", Next: &cyclicNode{Name: "l2", Next: &cyclicNode{Name: "l3"}}}
	ok, reason = DeepCompare(deep1, deep2, WithMaxDepth(1))
	RequireFalse(t, ok)
	ContainsSubstring(t, reason, "<max depth 1 reached>")

	// Float tolerances and NaN semantics
	RequireTrue(t, InDelta(t, 10.001, 10.0, 0.01))
	RequireTrue(t, InEpsilon(t, 100.5, 100.0, 0.01))
	recFloat := NewRecorderTB(t)
	False(t, InDelta(recFloat, 10.5, 10.0, -0.1))

	// Ignore fields, custom comparers, and redaction
	type accountRecord struct {
		ID        int
		SecretKey string
		UpdatedAt time.Time
	}
	accA := accountRecord{ID: 7, SecretKey: "super-secret-a", UpdatedAt: time.Now()}
	accB := accountRecord{ID: 7, SecretKey: "super-secret-a", UpdatedAt: time.Now().Add(time.Hour)}
	RequireTrue(t, DeepEqual(t, accA, accB, WithIgnoreStructFields("UpdatedAt")))

	accMismatch := accountRecord{ID: 7, SecretKey: "super-secret-b"}
	_, redactedReason := DeepCompare(accA, accMismatch,
		WithIgnoreStructFields("UpdatedAt"),
		WithRedactor(func(path, val string) string {
			if strings.HasSuffix(path, "SecretKey") {
				return "[REDACTED]"
			}
			return val
		}),
	)
	ContainsSubstring(t, redactedReason, "[REDACTED]")
	False(t, strings.Contains(redactedReason, "super-secret-a"))

	// Errors: ErrorIs, ErrorAs, ErrorContains
	rootErr := &customErr{Code: 404, Msg: "item missing"}
	wrapped := fmt.Errorf("lookup failed: %w", rootErr)
	RequireNoError(t, nil)
	RequireError(t, wrapped)
	RequireErrorIs(t, wrapped, rootErr)
	var targetErr *customErr
	RequireErrorAs(t, wrapped, &targetErr)
	RequireEqual(t, targetErr.Code, 404)
	RequireErrorContains(t, wrapped, "item missing")

	// Collections, strings, bytes, JSON, panics
	RequireTrue(t, Contains(t, []string{"a", "b", "c"}, "b"))
	RequireTrue(t, NotContains(t, []string{"a", "b"}, "z"))
	RequireTrue(t, ElementsMatch(t, []int{1, 2, 2, 3}, []int{2, 3, 1, 2}))
	RequireTrue(t, HasPrefix(t, "rawgo-test", "rawgo-"))
	RequireTrue(t, HasSuffix(t, "rawgo-test", "-test"))
	RequireTrue(t, MatchesRegexp(t, "v0.1.0", `^v\d+\.\d+\.\d+$`))
	RequireTrue(t, BytesEqual(t, []byte("abc"), []byte("abc")))
	RequireJSONEqual(t, `{"b":2,"a":[1,2]}`, `{"a": [1, 2], "b": 2}`)
	RequirePanics(t, func() { panic("boom") })
	RequireTrue(t, NotPanics(t, func() {}))
}

func TestSafeTBGoroutinesAndSubprocessFatalFixture(t *testing.T) {
	t.Parallel()

	// 1. SafeTB child goroutine calling RequireEqual (FailNow) safely unwinds and reports to owner
	rec := NewRecorderTB(t)
	aborted := rec.RunGuarded(func(tb testing.TB) {
		stb := NewSafeTB(tb)
		stb.Go(func(childTB testing.TB) {
			RequireEqual(childTB, "wrong", "expected")
		})
		stb.Wait()
	})
	RequireTrue(t, aborted)
	RequireTrue(t, rec.Failed())
	ContainsSubstring(t, strings.Join(rec.Messages(), "\n"), "RequireEqual")

	// 2. Late calls after test completion are intercepted without panicking
	recLate := NewRecorderTB(t)
	stbLate := NewSafeTB(recLate)
	stbLate.MarkCompleted()
	stbLate.Logf("late log after completion %d", 1)
	stbLate.Errorf("late error after completion")
	late := stbLate.LateCalls()
	RequireLen(t, late, 2)
	ContainsSubstring(t, late[0], "LOG: late log after completion 1")
	ContainsSubstring(t, late[1], "ERROR: late error after completion")

	// 3. Subprocess fixture verifying real testing.T fatal exit code and caller diagnostics
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSubprocessHelperFixture$")
	cmd.Env = append(os.Environ(), "RAWGO_SUBPROCESS_FIXTURE=1")
	out, err := cmd.CombinedOutput()
	RequireError(t, err, "subprocess fixture must exit non-zero on RequireEqual failure")
	ContainsSubstring(t, string(out), "[RequireEqual] mismatch (subprocess fatal check)")
}

func TestSubprocessHelperFixture(t *testing.T) {
	if os.Getenv("RAWGO_SUBPROCESS_FIXTURE") != "1" {
		return
	}
	RequireEqual(t, "actual-value", "expected-value", "subprocess fatal check")
}

func TestFixturesResourceStackSpiesAndFakeClock(t *testing.T) {
	t.Parallel()

	// Deterministic PRNG seed
	rng1, seed1 := NewSeededRand(t, 987654321)
	rng2, seed2 := NewSeededRand(t, 987654321)
	RequireEqual(t, seed1, seed2)
	RequireEqual(t, rng1.Uint64(), rng2.Uint64())

	// LIFO ResourceStack & partial-setup rollback
	var order []string
	rs := NewResourceStack(t)
	_, err := Acquire(rs, "step-1", func() (int, func() error, error) {
		return 1, func() error {
			order = append(order, "cleanup-1")
			return nil
		}, nil
	})
	RequireNoError(t, err)

	_, err = Acquire(rs, "step-2", func() (int, func() error, error) {
		return 2, func() error {
			order = append(order, "cleanup-2")
			return nil
		}, nil
	})
	RequireNoError(t, err)

	// Step 3 fails during setup -> must immediately unwind step-2 then step-1 in LIFO order
	_, err = Acquire(rs, "step-3", func() (int, func() error, error) {
		return 0, nil, errors.New("db connection refused")
	})
	RequireErrorContains(t, err, "db connection refused")
	RequireDeepEqual(t, order, []string{"cleanup-2", "cleanup-1"})

	// TempDir and path-traversal guard on WriteTempFile
	rs2 := NewResourceStack(t)
	dir, err := rs2.TempDir("unit")
	RequireNoError(t, err)
	written, err := rs2.WriteTempFile(dir, "nested/config.json", []byte(`{"ok":true}`), 0o600)
	RequireNoError(t, err)
	RequireTrue(t, strings.HasPrefix(written, dir))

	_, err = rs2.WriteTempFile(dir, "../escape.txt", []byte("bad"), 0o600)
	RequireError(t, err)

	// Concurrency-safe Spy[In, Out]
	spy := NewSpy(func(in string) (int, error) {
		return len(in), nil
	})
	spy.StubNext(999, nil)

	out1, err := spy.Call("hello")
	RequireNoError(t, err)
	RequireEqual(t, out1, 999)

	go func() {
		_, _ = spy.Call("world")
	}()
	RequireNoError(t, spy.WaitForCalls(t.Context(), 2))
	RequireEqual(t, spy.Count(), 2)
	RequireEqual(t, spy.Calls()[1].Output, 5)

	// FakeClock
	fc := NewFakeClock(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	ch := fc.After(10 * time.Minute)
	fc.Advance(5 * time.Minute)
	RequireTrue(t, AssertNoRecv(t, ch, 5*time.Millisecond))
	fc.Advance(5 * time.Minute)
	firedAt := RequireRecvWithin(t, ch, 100*time.Millisecond)
	RequireEqual(t, firedAt, time.Date(2026, 5, 1, 12, 10, 0, 0, time.UTC))
}

func TestHTTPClientInProcessAndLoopbackModes(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "session_id", Value: "sess-123", Path: "/"})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<form><input type="hidden" name="_csrf" value="csrf-tok-99"></form>`))
	})
	mux.HandleFunc("POST /submit", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		ck, err := r.Cookie("session_id")
		if err != nil || ck.Value != "sess-123" {
			http.Error(w, "missing session", http.StatusUnauthorized)
			return
		}
		if r.FormValue("_csrf") != "csrf-tok-99" && r.Header.Get("X-CSRF-Token") != "csrf-tok-99" {
			http.Error(w, "bad csrf", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"status":"saved","nested":{"items":[{"id":"item-1"}]}}`))
	})
	mux.HandleFunc("POST /upload", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f, hdr, err := r.FormFile("doc")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer f.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(f)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"file":%q,"size":%d,"csrf":%q}`, hdr.Filename, buf.Len(), r.FormValue("_csrf"))
	})
	mux.HandleFunc("GET /large", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("A"), 2048))
	})

	for _, mode := range []string{"in-process", "loopback"} {
		t.Run(mode, func(t *testing.T) {
			var client *HTTPClient
			if mode == "loopback" {
				client = NewLoopbackServerClient(t, mux, WithMaxResponseBodyBytes(1024))
				RequireTrue(t, client.IsLoopback())
			} else {
				client = NewHandlerClient(t, mux, WithMaxResponseBodyBytes(1024))
				RequireFalse(t, client.IsLoopback())
			}

			resLogin := client.Get("/login").RequireStatus(http.StatusOK)
			RequireTrue(t, resLogin.AssertCookie("session_id", "sess-123"))
			RequireEqual(t, client.LastCSRFToken(), "csrf-tok-99")

			resSubmit := client.PostForm("/submit", url.Values{"title": {"Hello"}}, true).RequireStatus(http.StatusCreated)
			RequireTrue(t, resSubmit.AssertHeaderContains("Content-Type", "application/json"))
			RequireTrue(t, resSubmit.AssertJSONPath("status", "saved"))
			RequireTrue(t, resSubmit.AssertJSONPath("nested.items.0.id", "item-1"))

			resUpload := client.UploadMultipart("/upload", "doc", "report.txt", "text/plain", []byte("hello-world"), map[string]string{"tag": "v1"}, true).RequireStatus(http.StatusOK)
			RequireTrue(t, resUpload.AssertJSONPath("file", "report.txt"))
			RequireTrue(t, resUpload.AssertJSONPath("size", 11))
			RequireTrue(t, resUpload.AssertJSONPath("csrf", "csrf-tok-99"))

			resLarge := client.Get("/large").RequireStatus(http.StatusOK)
			RequireTrue(t, resLarge.Truncated)
			RequireEqual(t, len(resLarge.BodyBytes), 1024)
		})
	}
}

func TestAsyncSynctestEventuallyAndBarrier(t *testing.T) {
	t.Parallel()

	// 1. Go 1.27 testing/synctest isolated fake-time bubble
	wallStart := time.Now()
	RunSyncBubble(t, func(bt *testing.T) {
		bubbleStart := time.Now()
		var completed atomic.Bool
		go func() {
			time.Sleep(3 * time.Second)
			completed.Store(true)
		}()
		time.Sleep(1 * time.Second)
		WaitBubble()
		RequireFalse(bt, completed.Load(), "should not complete after 1s of synthetic time")

		time.Sleep(2 * time.Second)
		WaitBubble()
		RequireTrue(bt, completed.Load(), "must complete at 3s of synthetic time")
		RequireEqual(bt, time.Since(bubbleStart), 3*time.Second)
	})
	RequireTrue(t, time.Since(wallStart) < time.Second, "synctest bubble must advance synthetic time without waiting real wall-clock seconds")

	// 2. Bounded Eventually & Consistently
	var counter atomic.Int32
	go func() {
		time.Sleep(15 * time.Millisecond)
		counter.Store(5)
	}()
	RequireEventually(t, func(_ context.Context) (bool, error) {
		return counter.Load() == 5, nil
	}, 500*time.Millisecond, 5*time.Millisecond)

	RequireTrue(t, Consistently(t, func(_ context.Context) (bool, error) {
		return counter.Load() == 5, nil
	}, 30*time.Millisecond, 5*time.Millisecond))

	// 3. Multi-goroutine rendezvous Barrier
	const workers = 4
	barrier := NewBarrier(workers)
	var arrived atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			arrived.Add(1)
			err := barrier.Arrive(t.Context())
			RequireNoError(t, err)
			RequireEqual(t, arrived.Load(), int32(workers))
		}()
	}
	wg.Wait()
}

func TestGoldenSnapshotsSafetyAndScrubbers(t *testing.T) {
	t.Parallel()

	goldenDir := t.TempDir()
	payload := []byte("event_id: 550e8400-e29b-41d4-a716-446655440000\r\ntimestamp: 2026-11-06T05:30:00Z\r\nstatus: ok\r\n")

	// 1. Comparison by default fails when golden file does not exist yet
	err := CompareOrUpdateGolden("audit/event.golden", payload, WithGoldenDir(goldenDir))
	RequireErrorContains(t, err, "does not exist")

	// 2. Deliberate opt-in update creates normalized + scrubbed snapshot
	RequireGolden(t, "audit/event.golden", payload,
		WithGoldenDir(goldenDir),
		WithUpdateGolden(true),
		WithAllowUpdateInCI(true),
		WithUUIDScrubber(),
		WithTimestampScrubber(),
	)

	savedBytes, err := os.ReadFile(filepath.Join(goldenDir, "audit/event.golden"))
	RequireNoError(t, err)
	RequireEqual(t, string(savedBytes), "event_id: <UUID>\ntimestamp: <TIMESTAMP>\nstatus: ok\n")

	// 3. Subsequent comparison with different dynamic UUID and timestamp passes!
	payload2 := []byte("event_id: 123e4567-e89b-12d3-a456-426614174000\ntimestamp: 2026-12-31T23:59:59Z\nstatus: ok\n")
	RequireGolden(t, "audit/event.golden", payload2,
		WithGoldenDir(goldenDir),
		WithUUIDScrubber(),
		WithTimestampScrubber(),
	)

	// 4. Unsafe paths and symlinks are rejected
	err = CompareOrUpdateGolden("../escape.golden", []byte("x"), WithGoldenDir(goldenDir), WithUpdateGolden(true), WithAllowUpdateInCI(true))
	RequireErrorIs(t, err, ErrUnsafeSnapshotPath)

	symlinkTarget := filepath.Join(t.TempDir(), "outside.txt")
	RequireNoError(t, os.WriteFile(symlinkTarget, []byte("secret"), 0o600))
	symlinkPath := filepath.Join(goldenDir, "linked.golden")
	RequireNoError(t, os.Symlink(symlinkTarget, symlinkPath))

	err = CompareOrUpdateGolden("linked.golden", []byte("overwrite"), WithGoldenDir(goldenDir))
	RequireErrorIs(t, err, ErrUnsafeSnapshotPath)
}

func TestPropertyShrinkingAndAllocBudgets(t *testing.T) {
	// Note: Do not call t.Parallel() here because AssertMaxAllocs uses testing.AllocsPerRun,
	// which requires no parallel tests to be executing concurrently.

	// Passing property: reversing a slice twice yields the original slice
	intSliceGen := GenSlice(GenIntRange(-1000, 1000), 16)
	RequireTrue(t, CheckProperty(t, intSliceGen, func(xs []int) error {
		rev := make([]int, len(xs))
		for i := range xs {
			rev[i] = xs[len(xs)-1-i]
		}
		rev2 := make([]int, len(rev))
		for i := range rev {
			rev2[i] = rev[len(rev)-1-i]
		}
		for i := range xs {
			if xs[i] != rev2[i] {
				return fmt.Errorf("mismatch at %d", i)
			}
		}
		return nil
	}, WithIterations(50), WithPropertySeed(42)))

	// Failing property: shrinks counterexample deterministically toward minimal failing value >= 10
	failure, ok := RunProperty(t, GenIntRange(0, 1000), func(n int) error {
		if n >= 10 {
			return fmt.Errorf("value %d >= 10", n)
		}
		return nil
	}, WithIterations(100), WithPropertySeed(1337))
	RequireFalse(t, ok)
	RequireNotNil(t, failure)
	RequireEqual(t, failure.ShrunkInput, 10, "counterexample must shrink to minimal failing boundary 10")

	// Allocation budget verification on fast-path Equal
	RequireTrue(t, AssertMaxAllocs(t, 0, 100, func() {
		_ = Equal(t, 12345, 12345)
	}))
}

func TestParseTestJSONStreamAndReportIntegrity(t *testing.T) {
	t.Parallel()

	// 1. Interleaved parallel subtests + passing suite
	passingStream := strings.Join([]string{
		`{"Action":"start","Package":"example.com/pkg"}`,
		`{"Action":"run","Package":"example.com/pkg","Test":"TestParent"}`,
		`{"Action":"run","Package":"example.com/pkg","Test":"TestParent/SubA"}`,
		`{"Action":"pause","Package":"example.com/pkg","Test":"TestParent/SubA"}`,
		`{"Action":"run","Package":"example.com/pkg","Test":"TestParent/SubB"}`,
		`{"Action":"cont","Package":"example.com/pkg","Test":"TestParent/SubA"}`,
		`{"Action":"output","Package":"example.com/pkg","Test":"TestParent/SubA","Output":"subA output\n"}`,
		`{"Action":"pass","Package":"example.com/pkg","Test":"TestParent/SubB","Elapsed":0.01}`,
		`{"Action":"pass","Package":"example.com/pkg","Test":"TestParent/SubA","Elapsed":0.02}`,
		`{"Action":"pass","Package":"example.com/pkg","Test":"TestParent","Elapsed":0.03}`,
		`{"Action":"output","Package":"example.com/pkg","Output":"ok  \texample.com/pkg\t0.030s (cached)\n"}`,
		`{"Action":"pass","Package":"example.com/pkg","Elapsed":0.03}`,
	}, "\n")

	rep, err := ParseTestJSONStream(strings.NewReader(passingStream), ReportParseOptions{
		ProcessExitCode:       0,
		RequireAtLeastOneTest: true,
	})
	RequireNoError(t, err)
	RequireTrue(t, rep.OverallPassed)
	RequireEqual(t, rep.TotalPackages, 1)
	RequireEqual(t, rep.TotalTests, 3)
	RequireEqual(t, rep.PassedTests, 3)
	RequireTrue(t, rep.Packages[0].Cached)

	var humanBuf bytes.Buffer
	RequireNoError(t, rep.WriteHumanSummary(&humanBuf))
	ContainsSubstring(t, humanBuf.String(), "=== RawGo Test Suite Report: PASS")

	// 2. Interrupted stream (test started with "run" but never received "pass"/"fail"/"skip") MUST fail
	interruptedStream := strings.Join([]string{
		`{"Action":"start","Package":"example.com/crash"}`,
		`{"Action":"run","Package":"example.com/crash","Test":"TestHangOrCrash"}`,
		`{"Action":"output","Package":"example.com/crash","Test":"TestHangOrCrash","Output":"starting work...\n"}`,
	}, "\n")
	repInterrupted, err := ParseTestJSONStream(strings.NewReader(interruptedStream), ReportParseOptions{
		ProcessExitCode: 0,
	})
	RequireNoError(t, err)
	RequireFalse(t, repInterrupted.OverallPassed, "incomplete test must never be reported as OverallPassed")
	RequireEqual(t, repInterrupted.IncompleteTests, 1)

	// 3. Build failure event MUST fail
	buildFailStream := `{"ImportPath":"example.com/broken","Action":"build-fail","Output":"# example.com/broken\n./main.go:4:2: undefined: missingSymbol\n"}`
	repBuild, err := ParseTestJSONStream(strings.NewReader(buildFailStream), ReportParseOptions{
		ProcessExitCode: 2,
	})
	RequireNoError(t, err)
	RequireFalse(t, repBuild.OverallPassed)
	RequireEqual(t, repBuild.Packages[0].Status, StatusBuildFailed)

	// 4. Argument validation blocks flag injection in package patterns
	RequireError(t, ValidateGoTestArgs(GoTestRunConfig{
		Packages: []string{"-exec=sh"},
	}))
}

func FuzzParseTestJSONStream(f *testing.F) {
	SeedAndFuzzStrings(f, []string{
		`{"Action":"run","Package":"pkg/a","Test":"TestOne"}` + "\n" + `{"Action":"pass","Package":"pkg/a","Test":"TestOne"}`,
		`not-valid-json`,
		`{"Action":"output","Package":"pkg/a","Output":"panic: runtime error"}`,
	}, func(t *testing.T, input string) {
		rep, _ := ParseTestJSONStream(strings.NewReader(input), ReportParseOptions{
			ProcessExitCode:       1,
			MaxOutputBytesPerTest: 256,
		})
		RequireNotNil(t, rep)
		RequireFalse(t, rep.OverallPassed, "non-zero exit code must never produce OverallPassed=true")
	})
}

func FuzzCanonicalizeJSON(f *testing.F) {
	SeedAndFuzzStrings(f, []string{
		`{"b":1,"a":2}`,
		`[1, 2, {"x": true, "a": null}]`,
		`invalid`,
	}, func(t *testing.T, input string) {
		canon1, err := CanonicalizeJSON([]byte(input))
		if err != nil {
			return
		}
		canon2, err2 := CanonicalizeJSON(canon1)
		RequireNoError(t, err2)
		RequireEqual(t, string(canon1), string(canon2), "CanonicalizeJSON must be idempotent")
	})
}

func FuzzValidateSafeRelPath(f *testing.F) {
	SeedAndFuzzStrings(f, []string{
		"golden/snapshot.json",
		"../escape.json",
		"/abs/path",
		"a\x00b",
	}, func(t *testing.T, input string) {
		clean, err := ValidateSafeRelPath(input)
		if err == nil {
			RequireFalse(t, filepath.IsAbs(clean))
			RequireFalse(t, strings.HasPrefix(clean, ".."))
		}
	})
}

func TestJepsenLinearizabilityVerifierReBACZookiesAndSagaInvariants(t *testing.T) {
	t.Parallel()

	// 1. Concurrent Register History — Linearizable!
	// Client 1 writes "v1" at [10, 30]
	// Client 2 concurrently writes "v2" at [20, 40]
	// Client 3 concurrently reads "v2" at [25, 35]
	// Client 4 reads "v1" at [22, 28] (overlaps both writes, so order W(v2) -> R(v2) -> W(v1) -> R(v1) is valid!)
	validHistory := []HistoryOp{
		{ID: 1, ClientID: "c1", OpType: "write", Input: "v1", InvokeTime: 10, CompleteTime: 30},
		{ID: 2, ClientID: "c2", OpType: "write", Input: "v2", InvokeTime: 20, CompleteTime: 40},
		{ID: 3, ClientID: "c3", OpType: "read", Output: "v2", InvokeTime: 25, CompleteTime: 35},
		{ID: 4, ClientID: "c4", OpType: "read", Output: "v1", InvokeTime: 22, CompleteTime: 28},
	}
	resValid := CheckLinearizability(validHistory, RegisterModel("v0"))
	RequireTrue(t, resValid.Linearizable, "overlapping concurrent register history must be linearizable")
	RequireEqual(t, len(resValid.LinearizationOrder), 4)

	// 2. Non-Linearizable Stale Read Violation!
	// Op 1: W("v1") [10, 20]
	// Op 2: W("v2") [30, 40] (strictly after W("v1"))
	// Op 3: R("v1") [50, 60] (strictly after W("v2") completed -> stale read violation!)
	staleHistory := []HistoryOp{
		{ID: 1, ClientID: "c1", OpType: "write", Input: "v1", InvokeTime: 10, CompleteTime: 20},
		{ID: 2, ClientID: "c2", OpType: "write", Input: "v2", InvokeTime: 30, CompleteTime: 40},
		{ID: 3, ClientID: "c3", OpType: "read", Output: "v1", InvokeTime: 50, CompleteTime: 60},
	}
	resStale := CheckLinearizability(staleHistory, RegisterModel("v0"))
	RequireFalse(t, resStale.Linearizable, "stale read after completed write must fail linearizability")
	RequireEqual(t, resStale.ViolationOpID, 3)

	// 3. ReBAC Zanzibar Zookie Monotonicity & New-Enemy Verification
	zookieValid := VerifyReBACZookieConsistency([]ReBACZookieHistoryEvent{
		{EventID: 1, Kind: "write_tuple", Tuple: "doc:roadmap#viewer@user:eve", Zookie: 10},
		{EventID: 2, Kind: "check", Tuple: "doc:roadmap#viewer@user:eve", Zookie: 10, MinZookie: 10, Allowed: true},
		{EventID: 3, Kind: "delete_tuple", Tuple: "doc:roadmap#viewer@user:eve", Zookie: 11},
		{EventID: 4, Kind: "check", Tuple: "doc:roadmap#viewer@user:eve", Zookie: 11, MinZookie: 11, Allowed: false},
	})
	RequireTrue(t, zookieValid.Valid)

	zookieNewEnemy := VerifyReBACZookieConsistency([]ReBACZookieHistoryEvent{
		{EventID: 1, Kind: "write_tuple", Tuple: "doc:roadmap#viewer@user:eve", Zookie: 10},
		{EventID: 2, Kind: "delete_tuple", Tuple: "doc:roadmap#viewer@user:eve", Zookie: 11},
		// New-enemy violation: check at MinZookie=11 still returns Allowed=true!
		{EventID: 3, Kind: "check", Tuple: "doc:roadmap#viewer@user:eve", Zookie: 11, MinZookie: 11, Allowed: true},
	})
	RequireFalse(t, zookieNewEnemy.Valid)

	// 4. Distributed Saga Reverse Compensation & Pivot Invariant Checker
	sagaRes := VerifySagaInvariants([]SagaTraceRecord{
		{
			SagaID:     "saga-ok-compensated",
			Status:     "compensated",
			PivotIndex: 2,
			Events: []SagaStepEvent{
				{StepIndex: 0, StepName: "reserve_inventory", Phase: "forward", Status: "succeeded", IdempotencyKey: "k0"},
				{StepIndex: 1, StepName: "authorize_card", Phase: "forward", Status: "succeeded", IdempotencyKey: "k1"},
				{StepIndex: 2, StepName: "capture_payment", Phase: "forward", Status: "failed"},
				// Exact reverse order: 1 then 0
				{StepIndex: 1, StepName: "authorize_card", Phase: "compensate", Status: "compensated", IdempotencyKey: "c1"},
				{StepIndex: 0, StepName: "reserve_inventory", Phase: "compensate", Status: "compensated", IdempotencyKey: "c0"},
			},
		},
	})
	RequireTrue(t, sagaRes.Valid)

	// Violation: compensating after pivot passed!
	sagaPivotViolation := VerifySagaInvariants([]SagaTraceRecord{
		{
			SagaID:      "saga-bad-pivot",
			Status:      "compensated",
			PivotIndex:  1,
			PivotPassed: true,
			Events: []SagaStepEvent{
				{StepIndex: 0, StepName: "reserve_inventory", Phase: "forward", Status: "succeeded"},
				{StepIndex: 1, StepName: "capture_payment", Phase: "forward", Status: "succeeded"},
				{StepIndex: 0, StepName: "reserve_inventory", Phase: "compensate", Status: "compensated"},
			},
		},
	})
	RequireFalse(t, sagaPivotViolation.Valid)
}

