package test_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/test"
)

func ExampleEqual() {
	tb := &testing.T{}
	ok := test.Equal(tb, 42, 42)
	fmt.Println("equal:", ok)
	// Output:
	// equal: true
}

func ExampleDeepCompare() {
	type item struct {
		ID   int
		Tags []string
	}
	a := item{ID: 1, Tags: nil}
	b := item{ID: 1, Tags: []string{}}

	strictOK, _ := test.DeepCompare(a, b)
	equateOK, _ := test.DeepCompare(a, b, test.WithEquateEmpty())
	fmt.Println("strict:", strictOK, "equateEmpty:", equateOK)
	// Output:
	// strict: false equateEmpty: true
}

func ExampleNewHandlerClient() {
	tb := &testing.T{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	client := test.NewHandlerClient(tb, mux)
	res := client.GetJSON("/healthz")
	fmt.Println(res.Code, strings.TrimSpace(res.Body))
	// Output:
	// 200 {"status":"ok"}
}

func ExampleParseTestJSONStream() {
	stream := strings.Join([]string{
		`{"Action":"start","Package":"rawgo.local/demo"}`,
		`{"Action":"run","Package":"rawgo.local/demo","Test":"TestAdd"}`,
		`{"Action":"pass","Package":"rawgo.local/demo","Test":"TestAdd","Elapsed":0.002}`,
		`{"Action":"pass","Package":"rawgo.local/demo","Elapsed":0.003}`,
	}, "\n")

	rep, err := test.ParseTestJSONStream(strings.NewReader(stream), test.ReportParseOptions{
		ProcessExitCode: 0,
	})
	fmt.Println("err:", err, "passed:", rep.OverallPassed, "tests:", rep.PassedTests)
	// Output:
	// err: <nil> passed: true tests: 1
}
