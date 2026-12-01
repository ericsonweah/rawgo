package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestEdgeWAFAndProxyInspectCLI(t *testing.T) {
	var out, errBuf bytes.Buffer

	if code := Run([]string{"waf-inspect", "--self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("waf-inspect --self-test --json exited %d: %s", code, errBuf.String())
	}
	var wafRep map[string]any
	if err := json.Unmarshal(out.Bytes(), &wafRep); err != nil {
		t.Fatalf("unmarshal waf-inspect JSON: %v\n%s", err, out.String())
	}
	if wafRep["status"] != "ok" || wafRep["cost_admission_429_ok"] != true {
		t.Fatalf("unexpected waf-inspect report: %+v", wafRep)
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"proxy-inspect", "--self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("proxy-inspect --self-test --json exited %d: %s", code, errBuf.String())
	}
	var proxyRep map[string]any
	if err := json.Unmarshal(out.Bytes(), &proxyRep); err != nil {
		t.Fatalf("unmarshal proxy-inspect JSON: %v\n%s", err, out.String())
	}
	if proxyRep["status"] != "ok" || proxyRep["origin_calls"] != float64(1) {
		t.Fatalf("unexpected proxy-inspect report: %+v", proxyRep)
	}
}
