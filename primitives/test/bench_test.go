package test

import (
	"net/http"
	"strings"
	"testing"
)

func BenchmarkEqualPass(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		_ = Equal(b, 42, 42)
	}
}

func BenchmarkDeepEqualStructPass(b *testing.B) {
	type benchPayload struct {
		ID     int
		Name   string
		Values []int
	}
	a := benchPayload{ID: 101, Name: "rawgo-test", Values: []int{1, 2, 3, 4, 5}}
	c := benchPayload{ID: 101, Name: "rawgo-test", Values: []int{1, 2, 3, 4, 5}}

	b.ReportAllocs()
	for b.Loop() {
		_, _ = DeepCompare(a, c)
	}
}

func BenchmarkDiffStringsFailure(b *testing.B) {
	want := "line 1\nline 2\nline 3\nline 4\nline 5\n"
	got := "line 1\nline TWO\nline 3\nline FOUR\nline 5\n"

	b.ReportAllocs()
	for b.Loop() {
		_ = DiffStrings(want, got, 4096)
	}
}

func BenchmarkHTTPHandlerClientGet(b *testing.B) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"pong":true}`))
	})
	client := NewHandlerClient(b, mux)

	b.ReportAllocs()
	for b.Loop() {
		res := client.GetJSON("/ping")
		if res.Code != http.StatusOK {
			b.Fatalf("unexpected code %d", res.Code)
		}
	}
}

func BenchmarkParseTestJSONStream(b *testing.B) {
	stream := strings.Join([]string{
		`{"Action":"start","Package":"github.com/ericsonweah/rawgo/primitives/test"}`,
		`{"Action":"run","Package":"github.com/ericsonweah/rawgo/primitives/test","Test":"TestFast"}`,
		`{"Action":"output","Package":"github.com/ericsonweah/rawgo/primitives/test","Test":"TestFast","Output":"--- PASS: TestFast (0.00s)\n"}`,
		`{"Action":"pass","Package":"github.com/ericsonweah/rawgo/primitives/test","Test":"TestFast","Elapsed":0.001}`,
		`{"Action":"pass","Package":"github.com/ericsonweah/rawgo/primitives/test","Elapsed":0.002}`,
	}, "\n")

	b.ReportAllocs()
	for b.Loop() {
		rep, err := ParseTestJSONStream(strings.NewReader(stream), ReportParseOptions{ProcessExitCode: 0})
		if err != nil || !rep.OverallPassed {
			b.Fatalf("unexpected parse result: err=%v", err)
		}
	}
}
