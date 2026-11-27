package js

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func FuzzSerializeState(f *testing.F) {
	f.Add("hello", "</script><script>alert(1)</script>", 42)
	f.Add("__proto__", "polluted", 0)
	f.Add("normalKey", "line\u2028sep\u2029here", -99)

	f.Fuzz(func(t *testing.T, key string, val string, num int) {
		input := map[string]any{
			key:   val,
			"num": num,
		}
		out, err := SerializeStateWithLimit(input, 4096)
		if key == "__proto__" || key == "constructor" || key == "prototype" {
			if err == nil {
				t.Fatalf("expected forbidden key %q to fail SerializeState", key)
			}
			return
		}
		if err != nil {
			return
		}
		if strings.Contains(out, "</script>") || strings.Contains(out, "<script>") {
			t.Fatalf("unescaped script tag in SerializeState output: %s", out)
		}
	})
}

func BenchmarkSerializeState(b *testing.B) {
	payload := map[string]any{
		"user":    map[string]any{"id": 101, "name": "Ada Lovelace", "role": "engineer"},
		"filters": []string{"open", "urgent", "assigned"},
		"count":   24,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SerializeState(payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkImportMapHTML(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := ImportMapHTML("/_js", "nonce-12345"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAssetHandlerServe(b *testing.B) {
	handler := NewAssetHandler("/_js")
	req := httptest.NewRequest(http.MethodGet, "/_js/rawgo-js.mjs", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("unexpected status %d", rec.Code)
		}
	}
}
