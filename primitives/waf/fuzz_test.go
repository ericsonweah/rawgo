package waf

import "testing"

// FuzzWAFLexicalAndTaintAnalyzers fuzzes payload normalization, OWASP CRS taint inspection,
// O(n) zero-ReDoS SQLi/XSS lexical scanners, path traversal canonicalization, and BPF execution.
func FuzzWAFLexicalAndTaintAnalyzers(f *testing.F) {
	f.Add("GET", "/users/profile", "id=1'+UNION+SELECT+password+FROM+users--", `{"bio":"hello"}`)
	f.Add("POST", "/files/%2e%2e/%2e%2e/etc/passwd", "html=%3Cscript%3Ealert(1)%3C/script%3E", "<svg onload=alert(1)>")
	f.Add("GET", "/proxy", "url=http://169.254.169.254/latest/meta-data/", "")
	f.Add("POST", "/graphql", "", `{"query":"{ __schema { types { name } } }"}`)

	prog := BPFProgram{
		Name:     "fuzz-bpf",
		MaxSteps: 32,
		Instructions: []BPFInstruction{
			{Op: OpLoadField, Operand: "path"},
			{Op: OpJumpContains, Operand: "admin", JumpTrue: 0, JumpFalse: 1},
			{Op: OpAddScore, IntVal: 25, RuleID: "ADMIN-PATH"},
			{Op: OpLoadField, Operand: "body_len"},
			{Op: OpJumpGT, IntVal: 2048, JumpTrue: 0, JumpFalse: 1},
			{Op: OpAddScore, IntVal: 10, RuleID: "LARGE-BODY"},
		},
	}

	f.Fuzz(func(_ *testing.T, method, path, rawQuery, body string) {
		if len(path) > 4096 || len(rawQuery) > 4096 || len(body) > 8192 {
			return
		}
		_ = NormalizePayload(rawQuery)
		_, _ = CanonicalizeAndCheckPathTraversal(path + "?" + rawQuery)
		_ = AnalyzeSQLiLexical(rawQuery)
		_ = AnalyzeSQLiLexical(body)
		_ = AnalyzeXSSLexical(rawQuery)
		_ = AnalyzeXSSLexical(body)

		pkt := RequestPacket{
			ClientIP: "203.0.113.10",
			Method:   method,
			Path:     path,
			RawQuery: rawQuery,
			Body:     body,
		}
		_ = AnalyzeTaint(pkt)
		_ = prog.Execute(pkt)
	})
}
