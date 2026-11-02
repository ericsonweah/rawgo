package router_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"rawgo.local/primitives/router"
)

func TestRoutingParamsGroupsMethodSpoofingAndNamedURLs(t *testing.T) {
	rt := router.New(router.Options{
		MaxBodyBytes:         64,
		EnableMethodSpoofing: true,
	})

	var order []string
	rt.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "global")
			next.ServeHTTP(w, r)
		})
	})

	projects := rt.Group("/projects", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "group")
			next.ServeHTTP(w, r)
		})
	})

	projects.Get("/:projectID/incidents/:incidentID", func(w http.ResponseWriter, r *http.Request) {
		order = append(order, "handler")
		_ = router.JSON(w, http.StatusOK, map[string]string{
			"project":  router.Param(r, "projectID"),
			"incident": router.Param(r, "incidentID"),
		})
	}).Name("incidents.show")

	projects.Delete("/:projectID", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}).Name("projects.delete")

	projects.Post("/upload", func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})

	// 1. Named URL generation
	builtURL, err := rt.URL("incidents.show", "projectID", "p-10", "incidentID", "inc-20")
	if err != nil || builtURL != "/projects/p-10/incidents/inc-20" {
		t.Fatalf("URL() = %q, err=%v", builtURL, err)
	}

	// 2. GET with path params & middleware ordering
	rec1 := httptest.NewRecorder()
	rt.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, builtURL, nil))
	if rec1.Code != http.StatusOK || !strings.Contains(rec1.Body.String(), `"incident":"inc-20"`) {
		t.Fatalf("GET status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	if strings.Join(order, ",") != "global,group,handler" {
		t.Errorf("middleware order = %v, want [global group handler]", order)
	}

	// 3. Method spoofing via _method=DELETE in POST form
	form := url.Values{"_method": {"DELETE"}}
	delReq := httptest.NewRequest(http.MethodPost, "/projects/p-10", strings.NewReader(form.Encode()))
	delReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	delRec := httptest.NewRecorder()
	rt.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Errorf("spoofed DELETE status = %d, want 204", delRec.Code)
	}

	// 4. 405 Method Not Allowed sets Allow header
	mnaRec := httptest.NewRecorder()
	rt.ServeHTTP(mnaRec, httptest.NewRequest(http.MethodPut, "/projects/p-10/incidents/inc-20", nil))
	if mnaRec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", mnaRec.Code)
	}
	if !strings.Contains(mnaRec.Header().Get("Allow"), "GET") {
		t.Errorf("Allow header = %q, expected GET", mnaRec.Header().Get("Allow"))
	}

	// 5. Oversized payload rejected by MaxBodyBytes
	bigBody := strings.Repeat("x", 128)
	bigRec := httptest.NewRecorder()
	rt.ServeHTTP(bigRec, httptest.NewRequest(http.MethodPost, "/projects/upload", strings.NewReader(bigBody)))
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body status = %d, want 413", bigRec.Code)
	}
}

func TestRFC9457ProblemDetailsAndTimeoutMiddleware(t *testing.T) {
	rt := router.New()
	rt.Get("/api/incidents/:id", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Context().Deadline(); !ok {
			t.Error("expected TimeoutMiddleware to set context deadline")
		}
		_ = router.WriteProblem(w, r, router.ProblemDetails{
			Status: http.StatusUnprocessableEntity,
			Detail: "Incident validation failed.",
			Errors: map[string][]string{"code": {"Incident code is required."}},
		})
	}, router.TimeoutMiddleware(500*time.Millisecond))

	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/incidents/inc-99", nil))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/problem+json") {
		t.Errorf("Content-Type = %q, want application/problem+json", rec.Header().Get("Content-Type"))
	}
	var prob router.ProblemDetails
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode ProblemDetails: %v", err)
	}
	if prob.Type != "about:blank" || prob.Instance != "/api/incidents/inc-99" || len(prob.Errors["code"]) != 1 {
		t.Errorf("unexpected ProblemDetails: %+v", prob)
	}
}

func BenchmarkRouterServeHTTP(b *testing.B) {
	rt := router.New()
	rt.Get("/projects/:projectID/incidents/:incidentID", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/projects/p-10/incidents/inc-20", nil)
	rec := httptest.NewRecorder()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rt.ServeHTTP(rec, req)
	}
}

