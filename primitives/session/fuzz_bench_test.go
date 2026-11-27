package session_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/session"
)

func FuzzCookieVerification(f *testing.F) {
	f.Add("")
	f.Add("invalid")
	f.Add(strings.Repeat("a", 64) + ".bad_sig")
	f.Add(strings.Repeat("z", 64) + ".sig")
	f.Add(strings.Repeat("a", 500))

	mgr, err := session.NewManager(session.Options{
		Secret: []byte("fuzz-cookie-secret-key-16-bytes!"),
	})
	if err != nil {
		f.Fatalf("NewManager: %v", err)
	}

	f.Fuzz(func(t *testing.T, cookieVal string) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Cookie", "rawgo_sid="+cookieVal)
		sess, err := mgr.LoadRequest(req)
		if err != nil {
			t.Fatalf("LoadRequest returned unexpected error on fuzz input: %v", err)
		}
		if !sess.IsNew() {
			t.Fatalf("forged cookie accepted as existing session: %q", cookieVal)
		}
	})
}

func FuzzEncryptedCookieCodec(f *testing.F) {
	f.Add("rawgo_sid", "")
	f.Add("rawgo_sid", "not-base64!!!")
	f.Add("rawgo_sid", "YWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXo")

	codec, err := session.NewEncryptedCookieCodec(
		[]byte("fuzz-primary-secret-key-16bytes!"),
		[]byte("fuzz-fallback-secret-key-16bytes"),
	)
	if err != nil {
		f.Fatalf("NewEncryptedCookieCodec: %v", err)
	}

	f.Fuzz(func(t *testing.T, cookieName, payload string) {
		data, _, err := codec.Decode(cookieName, payload)
		if err == nil && data == nil {
			t.Fatal("Decode returned nil error and nil Data")
		}
	})
}

func FuzzCSRFVerification(f *testing.F) {
	f.Add("")
	f.Add("0123456789abcdef")
	f.Add(strings.Repeat("0", 64))
	f.Add(strings.Repeat("f", 128))

	mgr, _ := session.NewManager(session.Options{
		Secret: []byte("fuzz-csrf-secret-key-16-bytes!!!"),
	})
	sess, _ := mgr.LoadRequest(httptest.NewRequest(http.MethodGet, "/", nil))
	validTok := sess.CSRFToken()

	f.Fuzz(func(t *testing.T, candidate string) {
		ok := sess.VerifyCSRFToken(candidate)
		if ok && strings.TrimSpace(candidate) == "" {
			t.Fatal("empty CSRF token accepted")
		}
		_ = validTok
	})
}

func BenchmarkSessionCreateAndCommit_Memory(b *testing.B) {
	mgr, _ := session.NewManager(session.Options{
		Secret:        []byte("bench-create-secret-key-16bytes!"),
		TouchInterval: time.Minute,
	})
	ctx := context.Background()
	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		s, err := mgr.LoadRequest(req)
		if err != nil {
			b.Fatal(err)
		}
		s.SetUserID("u-bench")
		s.Set("role", "admin")
		if err := mgr.Commit(ctx, rec, s); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSessionReadOnlyRequest_Memory(b *testing.B) {
	mgr, _ := session.NewManager(session.Options{
		Secret:        []byte("bench-readonly-secret-16-bytes!!"),
		TouchInterval: 5 * time.Minute,
	})
	initReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	s0, _ := mgr.LoadRequest(initReq)
	s0.SetUserID("u-readonly")
	s0.Set("theme", "dark")
	rec0 := httptest.NewRecorder()
	_ = mgr.Commit(initReq.Context(), rec0, s0)
	ck := rec0.Result().Cookies()[0]

	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	req.AddCookie(ck)
	ctx := req.Context()
	w := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s, err := mgr.LoadRequest(req)
		if err != nil {
			b.Fatal(err)
		}
		_ = s.Get("theme")
		if err := mgr.Commit(ctx, w, s); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSessionUpdateAndCommit_Memory(b *testing.B) {
	mgr, _ := session.NewManager(session.Options{
		Secret:        []byte("bench-update-secret-key-16bytes!"),
		TouchInterval: 5 * time.Minute,
	})
	initReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	s0, _ := mgr.LoadRequest(initReq)
	s0.SetUserID("u-update")
	rec0 := httptest.NewRecorder()
	_ = mgr.Commit(initReq.Context(), rec0, s0)
	ck := rec0.Result().Cookies()[0]

	req := httptest.NewRequest(http.MethodPost, "/update", nil)
	req.AddCookie(ck)
	ctx := req.Context()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := httptest.NewRecorder()
		s, err := mgr.LoadRequest(req)
		if err != nil {
			b.Fatal(err)
		}
		s.Set("step", "active")
		if err := mgr.Commit(ctx, w, s); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSessionRegenerateAndCommit_Memory(b *testing.B) {
	mgr, _ := session.NewManager(session.Options{
		Secret:        []byte("bench-regen-secret-key-16bytes!!"),
		TouchInterval: 5 * time.Minute,
	})
	ctx := context.Background()
	req := httptest.NewRequest(http.MethodPost, "/login", nil)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := httptest.NewRecorder()
		s, _ := mgr.LoadRequest(req)
		s.Set("cart", "items")
		if err := s.Regenerate(ctx); err != nil {
			b.Fatal(err)
		}
		s.SetUserID("u-regen")
		if err := mgr.Commit(ctx, w, s); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSessionExpirationAndCleanup_Memory(b *testing.B) {
	ctx := context.Background()
	mem := session.NewMemoryStore()
	past := time.Now().UTC().Add(-time.Minute)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := fmt.Sprintf("%064x", i+1)
		_ = mem.Save(ctx, &session.Data{
			ID:           id,
			Values:       map[string]string{"k": "v"},
			CreatedAt:    past,
			LastActiveAt: past,
			ExpiresAt:    past,
		})
		if i%64 == 63 {
			_, _ = mem.CleanupExpired(ctx, time.Now().UTC())
		}
	}
}

func BenchmarkSessionParallelSharedSession_Memory(b *testing.B) {
	mgr, _ := session.NewManager(session.Options{
		Secret:        []byte("bench-shared-secret-key-16bytes!"),
		TouchInterval: 5 * time.Minute,
	})
	initReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	s0, _ := mgr.LoadRequest(initReq)
	s0.SetUserID("u-shared")
	s0.Set("k", "v")
	rec0 := httptest.NewRecorder()
	_ = mgr.Commit(initReq.Context(), rec0, s0)
	ck := rec0.Result().Cookies()[0]

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		req := httptest.NewRequest(http.MethodGet, "/shared", nil)
		req.AddCookie(ck)
		for pb.Next() {
			s, err := mgr.LoadRequest(req)
			if err != nil {
				b.Fatal(err)
			}
			_ = s.Get("k")
		}
	})
}

func BenchmarkSessionParallelIndependentSessions_Memory(b *testing.B) {
	mgr, _ := session.NewManager(session.Options{
		Secret:        []byte("bench-indep-secret-key-16bytes!!"),
		TouchInterval: 5 * time.Minute,
	})
	const poolSize = 64
	cookies := make([]*http.Cookie, poolSize)
	for i := 0; i < poolSize; i++ {
		r := httptest.NewRequest(http.MethodPost, "/login", nil)
		s, _ := mgr.LoadRequest(r)
		s.SetUserID(fmt.Sprintf("u-%d", i))
		s.Set("k", "v")
		rec := httptest.NewRecorder()
		_ = mgr.Commit(r.Context(), rec, s)
		cookies[i] = rec.Result().Cookies()[0]
	}

	var idx atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		n := idx.Add(1)
		ck := cookies[n%poolSize]
		req := httptest.NewRequest(http.MethodGet, "/indep", nil)
		req.AddCookie(ck)
		for pb.Next() {
			s, err := mgr.LoadRequest(req)
			if err != nil {
				b.Fatal(err)
			}
			_ = s.Get("k")
		}
	})
}

func BenchmarkSessionStatelessEncryptedCookie_RoundTrip(b *testing.B) {
	mgr, _ := session.NewManager(session.Options{
		Secret:          []byte("bench-stateless-secret-16-bytes!"),
		StatelessCookie: true,
	})
	initReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	s0, _ := mgr.LoadRequest(initReq)
	s0.SetUserID("u-stateless")
	s0.Set("role", "editor")
	rec0 := httptest.NewRecorder()
	_ = mgr.Commit(initReq.Context(), rec0, s0)
	ck := rec0.Result().Cookies()[0]

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.AddCookie(ck)
	ctx := req.Context()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := httptest.NewRecorder()
		s, err := mgr.LoadRequest(req)
		if err != nil {
			b.Fatal(err)
		}
		s.Set("role", "editor")
		if err := mgr.Commit(ctx, w, s); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSessionFileStore_ReadAndWrite(b *testing.B) {
	fs, err := session.NewFileStore(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	mgr, _ := session.NewManager(session.Options{
		Store:         fs,
		Secret:        []byte("bench-filestore-secret-16-bytes!"),
		TouchInterval: 5 * time.Minute,
	})
	initReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	s0, _ := mgr.LoadRequest(initReq)
	s0.SetUserID("u-file")
	s0.Set("theme", "light")
	rec0 := httptest.NewRecorder()
	_ = mgr.Commit(initReq.Context(), rec0, s0)
	ck := rec0.Result().Cookies()[0]

	req := httptest.NewRequest(http.MethodGet, "/page", nil)
	req.AddCookie(ck)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s, err := mgr.LoadRequest(req)
		if err != nil {
			b.Fatal(err)
		}
		_ = s.Get("theme")
	}
}

func BenchmarkSessionPayloadSizes(b *testing.B) {
	sizes := []struct {
		name  string
		bytes int
	}{
		{"Small_128B", 128},
		{"Medium_1KiB", 1024},
		{"Large_8KiB", 8192},
	}
	for _, sz := range sizes {
		b.Run(sz.name, func(b *testing.B) {
			mgr, _ := session.NewManager(session.Options{
				Secret:        []byte("bench-payload-secret-16-bytes!!!"),
				TouchInterval: 5 * time.Minute,
			})
			val := strings.Repeat("x", sz.bytes)
			req := httptest.NewRequest(http.MethodPost, "/payload", nil)
			s0, _ := mgr.LoadRequest(req)
			s0.Set("blob", val)
			rec0 := httptest.NewRecorder()
			_ = mgr.Commit(req.Context(), rec0, s0)
			ck := rec0.Result().Cookies()[0]

			readReq := httptest.NewRequest(http.MethodGet, "/payload", nil)
			readReq.AddCookie(ck)
			ctx := readReq.Context()

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				w := httptest.NewRecorder()
				s, _ := mgr.LoadRequest(readReq)
				s.Set("blob", val)
				_ = mgr.Commit(ctx, w, s)
			}
		})
	}
}
