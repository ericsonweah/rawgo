package router_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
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
			"project":   router.Param(r, "projectID"),
			"incident":  router.Param(r, "incidentID"),
			"pathValue": r.PathValue("incidentID"),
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

	builtURL, err := rt.URL("incidents.show", "projectID", "p-10", "incidentID", "inc-20")
	if err != nil || builtURL != "/projects/p-10/incidents/inc-20" {
		t.Fatalf("URL() = %q, err=%v", builtURL, err)
	}

	rec1 := httptest.NewRecorder()
	rt.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, builtURL, nil))
	if rec1.Code != http.StatusOK || !strings.Contains(rec1.Body.String(), `"pathValue":"inc-20"`) {
		t.Fatalf("GET status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	if strings.Join(order, ",") != "global,group,handler" {
		t.Errorf("middleware order = %v, want [global group handler]", order)
	}

	form := url.Values{"_method": {"DELETE"}}
	delReq := httptest.NewRequest(http.MethodPost, "/projects/p-10", strings.NewReader(form.Encode()))
	delReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	delRec := httptest.NewRecorder()
	rt.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Errorf("spoofed DELETE status = %d, want 204", delRec.Code)
	}

	mnaRec := httptest.NewRecorder()
	rt.ServeHTTP(mnaRec, httptest.NewRequest(http.MethodPut, "/projects/p-10/incidents/inc-20", nil))
	if mnaRec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", mnaRec.Code)
	}
	if !strings.Contains(mnaRec.Header().Get("Allow"), "GET") || !strings.Contains(mnaRec.Header().Get("Allow"), "HEAD") {
		t.Errorf("Allow header = %q, expected GET, HEAD", mnaRec.Header().Get("Allow"))
	}

	// Automatic HEAD fallback to GET
	headRec := httptest.NewRecorder()
	rt.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, builtURL, nil))
	if headRec.Code != http.StatusOK {
		t.Errorf("HEAD fallback status = %d, want 200", headRec.Code)
	}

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

func TestNativeGoServeMuxInteropAndZeroAllocModes(t *testing.T) {
	// 1. Mount standard http.ServeMux inside router.Router via MountStrip
	legacyMux := http.NewServeMux()
	legacyMux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("legacy-mux-ok"))
	})

	rt := router.New(router.Options{DisableContextParams: true})
	rt.MountStrip("/legacy", legacyMux)

	// Standard Go 1.22 brace syntax + catch-all {filepath...} + standard func(http.Handler) http.Handler slice
	stdMiddlewares := []func(http.Handler) http.Handler{
		func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Std-MW", "1")
				next.ServeHTTP(w, r)
			})
		},
	}
	rt.HandleFunc(http.MethodGet, "/items/{itemID}/files/{filepath...}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "%s:%s", r.PathValue("itemID"), r.PathValue("filepath"))
	}, stdMiddlewares...)

	rt.Get("/static/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	rt.MustCompile()

	// Verify MountStrip -> ServeMux
	recMux := httptest.NewRecorder()
	rt.ServeHTTP(recMux, httptest.NewRequest(http.MethodGet, "/legacy/healthz", nil))
	if recMux.Code != http.StatusOK || recMux.Body.String() != "legacy-mux-ok" {
		t.Fatalf("MountStrip ServeMux got %d %q", recMux.Code, recMux.Body.String())
	}

	// Verify Go 1.22 brace + catch-all + stdlib middleware slice
	recBrace := httptest.NewRecorder()
	rt.ServeHTTP(recBrace, httptest.NewRequest(http.MethodGet, "/items/42/files/docs/spec.pdf", nil))
	if recBrace.Code != http.StatusOK || recBrace.Body.String() != "42:docs/spec.pdf" || recBrace.Header().Get("X-Std-MW") != "1" {
		t.Fatalf("brace route got %d %q hdr=%q", recBrace.Code, recBrace.Body.String(), recBrace.Header().Get("X-Std-MW"))
	}

	// 2. Mount router.Router onto an outer standard http.ServeMux
	outerMux := http.NewServeMux()
	outerMux.Handle("/v2/", http.StripPrefix("/v2", rt))
	recOuter := httptest.NewRecorder()
	outerMux.ServeHTTP(recOuter, httptest.NewRequest(http.MethodGet, "/v2/static/ping", nil))
	if recOuter.Code != http.StatusNoContent {
		t.Fatalf("Router inside outer ServeMux status = %d, want 204", recOuter.Code)
	}

	// 3. Verify 0 heap allocations on compiled static HTTP dispatch
	staticReq := httptest.NewRequest(http.MethodGet, "/static/ping", nil)
	nopW := discardResponseWriter{}
	allocs := testing.AllocsPerRun(200, func() {
		rt.ServeHTTP(nopW, staticReq)
	})
	if allocs != 0 {
		t.Errorf("static HTTP route AllocsPerRun = %v, want 0", allocs)
	}
}

type discardResponseWriter struct{}

func (discardResponseWriter) Header() http.Header         { return dummyHeader }
func (discardResponseWriter) Write(b []byte) (int, error) { return len(b), nil }
func (discardResponseWriter) WriteHeader(int)             {}

var dummyHeader = make(http.Header)

func TestLaravelMVCConstraintsPrecedenceResourcesDomainsAndVersioning(t *testing.T) {
	rt := router.New(router.Options{
		StrictConflictCheck:    true,
		RecordMatchedRouteInfo: true,
	})

	var trace []string
	rt.AliasMiddleware("auth", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			trace = append(trace, "auth")
			next.ServeHTTP(w, r)
		})
	})
	rt.MiddlewareGroup("api",
		func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				trace = append(trace, "api-1")
				next.ServeHTTP(w, r)
			})
		},
		func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				trace = append(trace, "api-2")
				next.ServeHTTP(w, r)
			})
		},
	)

	// Precedence & Backtracking:
	// 1. Static: /users/me
	// 2. Constrained numeric: /users/{id:[0-9]+}
	// 3. Constrained UUID: /users/:uuid (WhereUUID)
	// 4. Unconstrained with downstream extra segment: /users/:handle/audit
	// 5. Constrained numeric WITHOUT /audit (forces radix backtracking on /users/999/audit!)
	rt.Get("/users/me", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("static-me")) })
	rt.Get("/users/{id:[0-9]+}", func(w http.ResponseWriter, r *http.Request) {
		id, err := router.ParamInt(r, "id")
		if err != nil {
			t.Errorf("ParamInt error: %v", err)
		}
		_, _ = fmt.Fprintf(w, "num:%d", id)
	}).Name("users.num")
	rt.Get("/users/:uuid", func(w http.ResponseWriter, r *http.Request) {
		u, err := router.ParamUUID(r, "uuid")
		if err != nil {
			t.Errorf("ParamUUID error: %v", err)
		}
		_, _ = fmt.Fprintf(w, "uuid:%s", u)
	}).WhereUUID("uuid")
	rt.Get("/users/:handle/audit", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "audit:%s", router.Param(r, "handle"))
	})

	// Typed params & WhereIn / WhereAlpha / Defaults
	rt.Get("/flags/:active/:env/:code", func(w http.ResponseWriter, r *http.Request) {
		b, err1 := router.ParamBool(r, "active")
		u, err2 := router.ParamUint64(r, "code")
		i64, err3 := router.ParamInt64(r, "code")
		info, hasInfo := router.MatchedRouteFromContext(r.Context())
		if err1 != nil || err2 != nil || err3 != nil || !hasInfo {
			t.Errorf("typed params failed: %v %v %v hasInfo=%v", err1, err2, err3, hasInfo)
		}
		_, _ = fmt.Fprintf(w, "%v:%s:%d:%d:%s:%s", b, router.Param(r, "env"), u, i64, router.Param(r, "region"), info.Name)
	}).WhereIn("env", "staging", "prod").WhereNumber("code").Defaults("region", "us-east").Name("flags.check")

	// Domain + Subdomain + API Versioning + MiddlewareGroup + APIResource
	v1 := rt.Domain("{tenant}.api.example.com").Version("v1").Group("/api").WithMiddleware("api", "auth").NamePrefix("v1.")
	v1.APIResource("incidents", router.APIResourceFuncs{
		IndexFunc: func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprintf(w, "v1-index:%s", router.Param(r, "tenant"))
		},
		ShowFunc: func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprintf(w, "v1-show:%s:%s", router.Param(r, "tenant"), router.Param(r, "incident"))
		},
		StoreFunc:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) },
		UpdateFunc:  func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) },
		DestroyFunc: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) },
	}, router.ResourceOptions{
		Where: map[string]string{"incident": "^[0-9]+$"},
	})

	v2 := rt.Domain("{tenant}.api.example.com").Version("v2").Group("/api")
	v2.Get("/incidents", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "v2-index:%s", router.Param(r, "tenant"))
	})

	// Full 7-action Web Resource + Controller action map + Redirect + Fallback
	rt.Resource("companies", router.ResourceFuncs{
		IndexFunc:   func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("companies.index")) },
		CreateFunc:  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("companies.create")) },
		StoreFunc:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) },
		ShowFunc:    func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprintf(w, "company:%s", router.Param(r, "company")) },
		EditFunc:    func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprintf(w, "edit:%s", router.Param(r, "company")) },
		UpdateFunc:  func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) },
		DestroyFunc: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) },
	})

	rt.Controller(map[string]http.HandlerFunc{
		"archive": func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprintf(w, "archived:%s", router.Param(r, "id"))
		},
	}, func(c *router.ControllerGroup) {
		c.Post("/companies/:id/archive", "archive").Name("companies.archive")
	})

	rt.PermanentRedirect("/old-docs", "/docs")
	rt.Redirect("/unsafe-redir", "javascript:alert(1)", http.StatusFound)
	rt.Fallback(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("custom-fallback"))
	})

	if err := rt.Compile(); err != nil {
		t.Fatalf("Compile() unexpected error: %v", err)
	}

	assertGET := func(path, host, ver, want string, wantCode int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if host != "" {
			req.Host = host
		}
		if ver != "" {
			req.Header.Set("X-API-Version", ver)
		}
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != wantCode || (want != "" && rec.Body.String() != want) {
			t.Fatalf("GET %s (host=%s ver=%s) -> %d %q, want %d %q", path, host, ver, rec.Code, rec.Body.String(), wantCode, want)
		}
	}

	assertGET("/users/me", "", "", "static-me", http.StatusOK)
	assertGET("/users/42", "", "", "num:42", http.StatusOK)
	assertGET("/users/550e8400-e29b-41d4-a716-446655440000", "", "", "uuid:550e8400-e29b-41d4-a716-446655440000", http.StatusOK)
	// Backtracking check: "999" matches {id:[0-9]+} on segment 2, but segment 3 "/audit" forces backtrack to :handle/audit!
	assertGET("/users/999/audit", "", "", "audit:999", http.StatusOK)
	assertGET("/flags/true/prod/77", "", "", "true:prod:77:77:us-east:flags.check", http.StatusOK)

	// Subdomain + Version v1 + MiddlewareGroup("api") + AliasMiddleware("auth")
	trace = nil
	assertGET("/api/incidents/108", "acme.api.example.com:8443", "v1", "v1-show:acme:108", http.StatusOK)
	if strings.Join(trace, ",") != "api-1,api-2,auth" {
		t.Fatalf("named middleware trace = %v, want [api-1 api-2 auth]", trace)
	}

	// Accept header version negotiation for v2
	reqV2 := httptest.NewRequest(http.MethodGet, "/api/incidents", nil)
	reqV2.Host = "globex.api.example.com"
	reqV2.Header.Set("Accept", "application/json; version=v2")
	recV2 := httptest.NewRecorder()
	rt.ServeHTTP(recV2, reqV2)
	if recV2.Body.String() != "v2-index:globex" {
		t.Fatalf("v2 response = %q", recV2.Body.String())
	}

	// Resource singularization ("companies" -> ":company") & static "/companies/create" vs "/companies/:company"
	assertGET("/companies/create", "", "", "companies.create", http.StatusOK)
	assertGET("/companies/c-9", "", "", "company:c-9", http.StatusOK)
	assertGET("/companies/c-9/edit", "", "", "edit:c-9", http.StatusOK)

	// Named URL with constraint enforcement
	if _, err := rt.URL("v1.incidents.show", "incident", "not-a-number"); !errors.Is(err, router.ErrParamType) {
		t.Errorf("expected ErrParamType on invalid constrained URL param, got %v", err)
	}
	u, err := rt.URLQuery("v1.incidents.show", map[string]string{"incident": "108"}, url.Values{"expand": {"logs"}})
	if err != nil || u != "/api/incidents/108?expand=logs" {
		t.Errorf("URLQuery = %q, err=%v", u, err)
	}

	// Open-redirect sanitization
	recRedir := httptest.NewRecorder()
	rt.ServeHTTP(recRedir, httptest.NewRequest(http.MethodGet, "/unsafe-redir", nil))
	if loc := recRedir.Header().Get("Location"); loc != "/" {
		t.Errorf("unsafe redirect Location = %q, want /", loc)
	}

	// Fallback
	assertGET("/completely/unmatched/route", "", "", "custom-fallback", http.StatusTeapot)
}

func TestConflictDetectionSlashPoliciesAndHostilePaths(t *testing.T) {
	// 1. Ambiguous conflict detection
	conflictRT := router.New(router.Options{StrictConflictCheck: true})
	conflictRT.Get("/orders/:id", func(http.ResponseWriter, *http.Request) {})
	conflictRT.Get("/orders/{orderID}", func(http.ResponseWriter, *http.Request) {})
	if err := conflictRT.Validate(); !errors.Is(err, router.ErrRouteConflict) {
		t.Fatalf("expected ErrRouteConflict, got %v", err)
	}

	// 2. Duplicate route name detection
	dupNameRT := router.New(router.Options{StrictConflictCheck: true})
	dupNameRT.Get("/a", func(http.ResponseWriter, *http.Request) {}).Name("dup")
	dupNameRT.Get("/b", func(http.ResponseWriter, *http.Request) {}).Name("dup")
	if err := dupNameRT.Validate(); !errors.Is(err, router.ErrDuplicateRouteName) {
		t.Fatalf("expected ErrDuplicateRouteName, got %v", err)
	}

	// 3. SlashRedirect policy (301 on GET, 308 on POST preserving query)
	slashRT := router.New(router.Options{SlashPolicy: router.SlashRedirect})
	slashRT.Get("/articles", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	slashRT.Post("/submit/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })

	recGet := httptest.NewRecorder()
	slashRT.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/articles/?tag=go", nil))
	if recGet.Code != http.StatusMovedPermanently || recGet.Header().Get("Location") != "/articles?tag=go" {
		t.Fatalf("SlashRedirect GET -> %d Location=%q", recGet.Code, recGet.Header().Get("Location"))
	}

	recPost := httptest.NewRecorder()
	slashRT.ServeHTTP(recPost, httptest.NewRequest(http.MethodPost, "/submit?draft=1", nil))
	if recPost.Code != http.StatusPermanentRedirect || recPost.Header().Get("Location") != "/submit/?draft=1" {
		t.Fatalf("SlashRedirect POST -> %d Location=%q", recPost.Code, recPost.Header().Get("Location"))
	}

	// 4. Encoded slash %2F security, null-byte rejection, wildcard dot-traversal rejection, and panic recovery
	secRT := router.New()
	secRT.Get("/admin/secret", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("admin-secret")) })
	secRT.Get("/objects/:key/meta", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(router.Param(r, "key"))) })
	secRT.Get("/files/*filepath", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(router.Param(r, "filepath"))) })
	secRT.Get("/boom", func(http.ResponseWriter, *http.Request) { panic("simulated explosion") })

	// %2F must NOT smuggle into static /admin/secret
	reqSmuggle := httptest.NewRequest(http.MethodGet, "/admin%2Fsecret", nil)
	recSmuggle := httptest.NewRecorder()
	secRT.ServeHTTP(recSmuggle, reqSmuggle)
	if recSmuggle.Code != http.StatusNotFound {
		t.Fatalf("encoded slash smuggle returned %d, want 404", recSmuggle.Code)
	}

	// %2F inside a single param segment stays a single parameter "team/logo.png"
	reqObj := httptest.NewRequest(http.MethodGet, "/objects/team%2Flogo.png/meta", nil)
	recObj := httptest.NewRecorder()
	secRT.ServeHTTP(recObj, reqObj)
	if recObj.Code != http.StatusOK || recObj.Body.String() != "team/logo.png" {
		t.Fatalf("encoded param got %d %q, want 200 team/logo.png", recObj.Code, recObj.Body.String())
	}

	// Null byte %00 rejected with 400
	reqNull := httptest.NewRequest(http.MethodGet, "/files/hello%00.txt", nil)
	recNull := httptest.NewRecorder()
	secRT.ServeHTTP(recNull, reqNull)
	if recNull.Code != http.StatusBadRequest {
		t.Fatalf("null byte status = %d, want 400", recNull.Code)
	}

	// Wildcard .. traversal rejected
	reqTrav := httptest.NewRequest(http.MethodGet, "/files/assets/../../etc/passwd", nil)
	reqTrav.URL.Path = "/files/assets/../../etc/passwd"
	recTrav := httptest.NewRecorder()
	secRT.ServeHTTP(recTrav, reqTrav)
	if recTrav.Code != http.StatusNotFound {
		t.Fatalf("wildcard traversal status = %d, want 404", recTrav.Code)
	}

	// Panic recovery
	recBoom := httptest.NewRecorder()
	secRT.ServeHTTP(recBoom, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if recBoom.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", recBoom.Code)
	}
}

// --- WebSocket Routing Tests (RFC 6455 + Pluggable Transport) ---

func TestWebSocketRouterHandshakeEventsSubprotocolSecurityAndShutdown(t *testing.T) {
	ws := router.NewWSRouter(router.WSOptions{
		Upgrader: &router.DefaultWSUpgrader{
			MaxMessageBytes: 512,
		},
		Subprotocols:       []string{"rawgo.v1"},
		MaxConcurrentConns: 2,
		AuthHook: func(r *http.Request) (any, error) {
			tok := r.URL.Query().Get("token")
			if tok == "" {
				return nil, errors.New("missing token")
			}
			return tok, nil
		},
	})

	var middlewareHits atomic.Int32
	ws.Use(func(next router.WSHandlerFunc) router.WSHandlerFunc {
		return func(ctx *router.WSContext) error {
			middlewareHits.Add(1)
			return next(ctx)
		}
	})

	rooms := ws.Group("room.:action")
	rooms.On("send", func(ctx *router.WSContext) error {
		var body struct {
			Text string `json:"text"`
		}
		if err := ctx.DecodePayload(&body); err != nil {
			return err
		}
		return ctx.ReplyJSON("room.ack", map[string]any{
			"room":      ctx.Param("roomID"),
			"action":    ctx.Param("action"),
			"principal": ctx.Session.Principal,
			"subproto":  ctx.Session.Conn.Subprotocol(),
			"text":      body.Text,
		})
	})

	ws.OnBinaryOpcode(0x0102, func(ctx *router.WSContext) error {
		return ctx.Session.Conn.WriteMessage(ctx.Context(), router.WSBinary, append([]byte("BIN:"), ctx.Raw...))
	})

	ws.On("boom", func(*router.WSContext) error {
		panic("ws handler panic")
	})

	httpRT := router.New()
	httpRT.Get("/ws/rooms/:roomID", ws.ServeHTTP)

	srv := httptest.NewServer(httpRT)
	defer srv.Close()

	// 1. Missing token -> 401 before upgrade
	resp401, err := http.Get(srv.URL + "/ws/rooms/ops")
	if err != nil {
		t.Fatalf("GET 401 check: %v", err)
	}
	_ = resp401.Body.Close()
	if resp401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", resp401.StatusCode)
	}

	// 2. Cross-origin handshake -> 403 Forbidden
	badOriginConn, status, err := dialTestWS(srv.Listener.Addr().String(), "/ws/rooms/ops?token=u1", "https://evil.attacker.example", "rawgo.v1")
	if err == nil {
		_ = badOriginConn.Close()
		t.Fatalf("expected cross-origin upgrade rejection, got 101")
	}
	if status != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", status)
	}

	// 3. Valid same-origin upgrade + subprotocol + fragmented JSON event + Ping/Pong + binary opcode + panic recovery
	host := srv.Listener.Addr().String()
	c1, status, err := dialTestWS(host, "/ws/rooms/alpha?token=alice", "http://"+host, "other.v0, rawgo.v1")
	if err != nil || status != http.StatusSwitchingProtocols {
		t.Fatalf("valid WS upgrade failed: status=%d err=%v", status, err)
	}
	defer c1.Close()

	// Send Ping -> expect Pong automatically when next reading
	if err := writeMaskedWSFrame(c1, true, 0x9, []byte("hb")); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	op, pongPayload, err := readServerWSFrame(c1)
	if err != nil || op != 0xA || string(pongPayload) != "hb" {
		t.Fatalf("expected Pong 'hb', got op=0x%x payload=%q err=%v", op, pongPayload, err)
	}

	// Send fragmented JSON text message across 2 frames (FIN=0 text + FIN=1 continuation)
	msgJSON := `{"type":"room.chat.send","id":"req-7","payload":{"text":"hello-polymorphic"}}`
	half := len(msgJSON) / 2
	if err := writeMaskedWSFrame(c1, false, 0x1, []byte(msgJSON[:half])); err != nil {
		t.Fatalf("write frag 1: %v", err)
	}
	if err := writeMaskedWSFrame(c1, true, 0x0, []byte(msgJSON[half:])); err != nil {
		t.Fatalf("write frag 2: %v", err)
	}

	op, replyBytes, err := readServerWSFrame(c1)
	if err != nil || op != 0x1 {
		t.Fatalf("read JSON reply: op=0x%x err=%v", op, err)
	}
	var replyEnv router.WSEnvelope
	if err := json.Unmarshal(replyBytes, &replyEnv); err != nil {
		t.Fatalf("unmarshal reply envelope: %v", err)
	}
	if replyEnv.Event != "room.ack" || replyEnv.ID != "req-7" || !strings.Contains(string(replyEnv.Payload), `"room":"alpha"`) || !strings.Contains(string(replyEnv.Payload), `"action":"chat"`) || !strings.Contains(string(replyEnv.Payload), `"subproto":"rawgo.v1"`) {
		t.Fatalf("unexpected WS reply envelope: %s", string(replyBytes))
	}

	// Send binary opcode 0x0102
	if err := writeMaskedWSFrame(c1, true, 0x2, []byte{0x01, 0x02, 'O', 'K'}); err != nil {
		t.Fatalf("write binary opcode: %v", err)
	}
	op, binReply, err := readServerWSFrame(c1)
	if err != nil || op != 0x2 || string(binReply) != "BIN:OK" {
		t.Fatalf("binary opcode reply: op=0x%x %q err=%v", op, binReply, err)
	}

	// Trigger panic on "boom" event -> connection stays alive!
	if err := writeMaskedWSFrame(c1, true, 0x1, []byte(`{"type":"boom"}`)); err != nil {
		t.Fatalf("write boom: %v", err)
	}
	if err := writeMaskedWSFrame(c1, true, 0x9, []byte("still-alive")); err != nil {
		t.Fatalf("write post-panic ping: %v", err)
	}
	op, pong2, err := readServerWSFrame(c1)
	if err != nil || op != 0xA || string(pong2) != "still-alive" {
		t.Fatalf("post-panic ping failed: op=0x%x %q err=%v", op, pong2, err)
	}

	// 4. MaxConcurrentConns = 2 enforcement
	c2, _, err := dialTestWS(host, "/ws/rooms/beta?token=bob", "http://"+host, "rawgo.v1")
	if err != nil {
		t.Fatalf("second WS conn failed: %v", err)
	}
	defer c2.Close()

	c3, status3, err := dialTestWS(host, "/ws/rooms/gamma?token=carol", "http://"+host, "rawgo.v1")
	if err == nil {
		_ = c3.Close()
		t.Fatalf("expected 3rd connection to be rejected by MaxConcurrentConns=2")
	}
	if status3 != http.StatusServiceUnavailable {
		t.Fatalf("overload status = %d, want 503", status3)
	}

	// 5. Oversized frame on c2 -> rejected with 1009 Message Too Big
	if err := writeMaskedWSFrame(c2, true, 0x1, bytes.Repeat([]byte("A"), 1024)); err != nil {
		t.Fatalf("write oversized frame: %v", err)
	}
	opClose, closePayload, err := readServerWSFrame(c2)
	if err != nil || opClose != 0x8 || len(closePayload) < 2 || binary.BigEndian.Uint16(closePayload[:2]) != 1009 {
		t.Fatalf("expected close 1009 for oversized WS frame, got op=0x%x payload=%v err=%v", opClose, closePayload, err)
	}

	// 6. Graceful Shutdown closes remaining active connections with 1001 Going Away
	shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := ws.Shutdown(shutCtx); err != nil {
		t.Fatalf("ws.Shutdown: %v", err)
	}
	stats := ws.Stats()
	if stats.ActiveConns != 0 || stats.PanicsRecovered != 1 || stats.OverloadDrops != 1 || middlewareHits.Load() < 3 {
		t.Fatalf("unexpected WSStats after shutdown: %+v mwHits=%d", stats, middlewareHits.Load())
	}
}

func dialTestWS(host, path, origin, proto string) (net.Conn, int, error) {
	conn, err := net.DialTimeout("tcp", host, 2*time.Second)
	if err != nil {
		return nil, 0, err
	}
	var rawKey [16]byte
	_, _ = rand.Read(rawKey[:])
	key := base64.StdEncoding.EncodeToString(rawKey[:])

	var req strings.Builder
	fmt.Fprintf(&req, "GET %s HTTP/1.1\r\n", path)
	fmt.Fprintf(&req, "Host: %s\r\n", host)
	req.WriteString("Upgrade: websocket\r\n")
	req.WriteString("Connection: Upgrade\r\n")
	req.WriteString("Sec-WebSocket-Version: 13\r\n")
	fmt.Fprintf(&req, "Sec-WebSocket-Key: %s\r\n", key)
	if origin != "" {
		fmt.Fprintf(&req, "Origin: %s\r\n", origin)
	}
	if proto != "" {
		fmt.Fprintf(&req, "Sec-WebSocket-Protocol: %s\r\n", proto)
	}
	req.WriteString("\r\n")

	if _, err := conn.Write([]byte(req.String())); err != nil {
		_ = conn.Close()
		return nil, 0, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = conn.Close()
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = resp.Body.Close()
		_ = conn.Close()
		return nil, resp.StatusCode, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return conn, resp.StatusCode, nil
}

func writeMaskedWSFrame(w io.Writer, fin bool, opcode byte, payload []byte) error {
	var hdr []byte
	b0 := opcode & 0x0F
	if fin {
		b0 |= 0x80
	}
	hdr = append(hdr, b0)
	n := len(payload)
	switch {
	case n <= 125:
		hdr = append(hdr, 0x80|byte(n))
	case n <= 65535:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, 0x80|127)
		hdr = append(hdr, ext[:]...)
	}
	mask := [4]byte{0x37, 0xFA, 0x21, 0x3D}
	hdr = append(hdr, mask[:]...)
	masked := make([]byte, n)
	for i := range payload {
		masked[i] = payload[i] ^ mask[i&3]
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(masked)
	return err
}

func readServerWSFrame(r io.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	opcode := hdr[0] & 0x0F
	length := int(hdr[1] & 0x7F)
	if length == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	} else if length == 127 {
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = int(binary.BigEndian.Uint64(ext[:]))
	}
	buf := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, buf); err != nil {
			return 0, nil, err
		}
	}
	return opcode, buf, nil
}

// --- TCP Routing Tests (Line Framed & Binary Length-Prefixed) ---

func TestTCPRouterLineAndBinaryFramingAuthGroupsTimeoutsAndShutdown(t *testing.T) {
	var kvStore sync.Map

	tr := router.NewTCPRouter(router.TCPOptions{
		Framer:             router.NewLineFramer('\n'),
		MaxFrameBytes:      128,
		MaxConcurrentConns: 8,
		IdleTimeout:        250 * time.Millisecond,
		WriteTimeout:       1 * time.Second,
	})

	tr.Route("PING", func(ctx *router.TCPContext) error {
		return ctx.Session.SendString("PONG")
	})

	tr.Route("AUTH :token", func(ctx *router.TCPContext) error {
		tok := ctx.Param("token")
		if tok != "secret-tcp" {
			return ctx.Session.SendString("ERR bad_token")
		}
		ctx.Session.Set("authed", true)
		return ctx.Session.SendString("OK authed")
	})

	requireAuth := func(next router.TCPHandlerFunc) router.TCPHandlerFunc {
		return func(ctx *router.TCPContext) error {
			if ok, _ := ctx.Session.Get("authed"); ok != true {
				return ctx.Session.SendString("ERR unauthorized")
			}
			return next(ctx)
		}
	}

	kv := tr.Group("KV", requireAuth)
	kv.Route("SET :ns/:key *value", func(ctx *router.TCPContext) error {
		fullKey := ctx.Param("ns") + ":" + ctx.Param("key")
		kvStore.Store(fullKey, ctx.Param("value"))
		return ctx.Session.SendString("STORED " + fullKey)
	})
	kv.Route("GET :ns/:key", func(ctx *router.TCPContext) error {
		fullKey := ctx.Param("ns") + ":" + ctx.Param("key")
		val, ok := kvStore.Load(fullKey)
		if !ok {
			return ctx.Session.SendString("NOT_FOUND")
		}
		return ctx.Session.SendString("VALUE " + val.(string))
	})

	tr.Route("PANIC", func(*router.TCPContext) error {
		panic("tcp command boom")
	})
	tr.Fallback(func(ctx *router.TCPContext) error {
		return ctx.Session.SendString("ERR unknown_command")
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("tcp listen: %v", err)
	}
	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()
	go func() { _ = tr.Serve(serveCtx, ln) }()

	conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("tcp dial: %v", err)
	}
	defer conn.Close()
	br := bufio.NewReader(conn)

	sendRecv := func(cmd string) string {
		t.Helper()
		if _, err := conn.Write([]byte(cmd + "\r\n")); err != nil {
			t.Fatalf("write %q: %v", cmd, err)
		}
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read reply for %q: %v", cmd, err)
		}
		return strings.TrimSpace(line)
	}

	if got := sendRecv("PING"); got != "PONG" {
		t.Fatalf("PING = %q", got)
	}
	if got := sendRecv("KV GET prod/db"); got != "ERR unauthorized" {
		t.Fatalf("unauthed KV GET = %q", got)
	}
	if got := sendRecv("AUTH secret-tcp"); got != "OK authed" {
		t.Fatalf("AUTH = %q", got)
	}
	if got := sendRecv("KV SET prod/db primary-01 replica=2"); got != "STORED prod:db" {
		t.Fatalf("KV SET = %q", got)
	}
	if got := sendRecv("KV GET prod/db"); got != "VALUE primary-01 replica=2" {
		t.Fatalf("KV GET = %q", got)
	}
	if got := sendRecv("UNKNOWN_CMD 123"); got != "ERR unknown_command" {
		t.Fatalf("fallback = %q", got)
	}
	// Panic isolation: send PANIC (no reply), then PING still responds PONG!
	_, _ = conn.Write([]byte("PANIC\n"))
	if got := sendRecv("PING"); got != "PONG" {
		t.Fatalf("post-panic PING = %q", got)
	}

	// Oversized frame without newline -> closed immediately by MaxFrameBytes=128
	cBig, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial cBig: %v", err)
	}
	_, _ = cBig.Write(bytes.Repeat([]byte("X"), 300))
	_ = cBig.SetReadDeadline(time.Now().Add(time.Second))
	var tmp [8]byte
	if _, err := cBig.Read(tmp[:]); err == nil {
		t.Fatalf("expected oversized TCP stream to be closed")
	}
	_ = cBig.Close()

	// Binary LengthPrefixedFramer + OpcodeTCPClassifier test via net.Pipe
	binTR := router.NewTCPRouter(router.TCPOptions{
		Framer:        router.NewLengthPrefixedFramer(4),
		Classifier:    router.OpcodeTCPClassifier{Width: 2},
		MaxFrameBytes: 64,
	})
	binTR.OpcodeRoute(0x0042, func(ctx *router.TCPContext) error {
		return ctx.Session.Send(append([]byte("ACK:"), ctx.Payload...))
	})
	serverSide, clientSide := net.Pipe()
	go func() { _ = binTR.HandleConn(context.Background(), serverSide) }()

	framer := router.NewLengthPrefixedFramer(4)
	if err := framer.WriteFrame(clientSide, []byte{0x00, 0x42, 'h', 'i'}); err != nil {
		t.Fatalf("write binary frame: %v", err)
	}
	respFrame, err := framer.ReadFrame(bufio.NewReader(clientSide), 64)
	if err != nil || string(respFrame) != "ACK:hi" {
		t.Fatalf("binary opcode reply = %q, err=%v", respFrame, err)
	}
	// Hostile 2 GiB length prefix -> rejected without OOM!
	var hostileHdr [4]byte
	binary.BigEndian.PutUint32(hostileHdr[:], 0x7FFFFFFF)
	_, _ = clientSide.Write(hostileHdr[:])
	if _, err := clientSide.Read(tmp[:]); err == nil {
		t.Fatalf("expected hostile 2GiB length header to close connection")
	}
	_ = clientSide.Close()

	shutCtx, cancelShut := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelShut()
	if err := tr.Shutdown(shutCtx); err != nil {
		t.Fatalf("tr.Shutdown: %v", err)
	}
}

// --- UDP Routing Tests (Stateless Datagram Dispatch + Guardrails) ---

func TestUDPRouterStatelessDispatchOpcodesAmplificationPeerTableAndShutdown(t *testing.T) {
	peerTable := router.NewUDPPeerTable(2, 5*time.Second) // Small maxPeers=2 to verify LRU eviction

	ur := router.NewUDPRouter(router.UDPOptions{
		MaxPayloadBytes:          64,
		MaxInFlight:              4,
		DropOnOverload:           true,
		MaxResponseAmplification: 3, // Reply cannot exceed 3x incoming datagram size
		PeerTable:                peerTable,
		ValidationHook: func(pkt []byte, _ net.Addr) error {
			if bytes.HasPrefix(pkt, []byte("BADMAGIC")) {
				return router.ErrUDPValidationRejected
			}
			return nil
		},
	})

	ur.Route("PING :seq", func(ctx *router.UDPContext) error {
		ctx.PeerTable.Set(ctx.RemoteAddr.String(), "last_seq", ctx.Param("seq"))
		_, err := ctx.Reply([]byte("PONG " + ctx.Param("seq")))
		return err
	})

	ur.Route("AMPLIFY", func(ctx *router.UDPContext) error {
		// 7-byte request -> 100-byte reply must be blocked by MaxResponseAmplification=3!
		_, err := ctx.Reply(bytes.Repeat([]byte("Z"), 100))
		if errors.Is(err, router.ErrUDPAmplificationLimit) {
			_, _ = ctx.Reply([]byte("AMP_BLOCKED"))
			return nil
		}
		return err
	})

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("udp listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = ur.ServePacketConn(ctx, pc) }()

	client, err := net.Dial("udp", pc.LocalAddr().String())
	if err != nil {
		t.Fatalf("udp dial: %v", err)
	}
	defer client.Close()

	// 1. Normal stateless request/reply
	if _, err := client.Write([]byte("PING 101")); err != nil {
		t.Fatalf("udp write: %v", err)
	}
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 128)
	n, err := client.Read(buf)
	if err != nil || string(buf[:n]) != "PONG 101" {
		t.Fatalf("UDP PING reply = %q, err=%v", buf[:n], err)
	}

	// 2. Anti-amplification protection check
	if _, err := client.Write([]byte("AMPLIFY")); err != nil {
		t.Fatalf("udp write amplify: %v", err)
	}
	n, err = client.Read(buf)
	if err != nil || string(buf[:n]) != "AMP_BLOCKED" {
		t.Fatalf("UDP AMPLIFY reply = %q, err=%v", buf[:n], err)
	}

	// 3. Oversized datagram (>64 bytes) & invalid magic dropped cleanly without crashing
	_, _ = client.Write(bytes.Repeat([]byte("M"), 96))
	_, _ = client.Write([]byte("BADMAGIC dropme"))

	// Send one more valid PING to synchronize and verify counters
	_, _ = client.Write([]byte("PING 102"))
	n, err = client.Read(buf)
	if err != nil || string(buf[:n]) != "PONG 102" {
		t.Fatalf("post-drop UDP PING reply = %q, err=%v", buf[:n], err)
	}

	var stats router.UDPStats
	for i := 0; i < 50; i++ {
		stats = ur.Stats()
		if stats.OversizedDropped >= 1 && stats.ValidationFailed >= 1 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if stats.OversizedDropped < 1 || stats.ValidationFailed < 1 {
		t.Fatalf("expected oversized & validation drops in UDPStats, got %+v", stats)
	}

	// 4. Bounded PeerTable LRU capacity verification (maxPeers = 2)
	peerTable.Set("10.0.0.1:9000", "k", 1)
	peerTable.Set("10.0.0.2:9000", "k", 2)
	peerTable.Set("10.0.0.3:9000", "k", 3)
	if peerTable.Len() != 2 {
		t.Fatalf("UDPPeerTable.Len() = %d, want bounded 2", peerTable.Len())
	}
	if _, exists := peerTable.Get("10.0.0.1:9000", "k"); exists {
		t.Fatalf("expected oldest peer 10.0.0.1:9000 to be evicted")
	}

	// 5. Binary OpcodeUDPClassifier in-memory verification
	binUDP := router.NewUDPRouter(router.UDPOptions{
		Classifier: router.OpcodeUDPClassifier{Magic: []byte("RG"), Width: 2},
	})
	var gotBin string
	binUDP.OpcodeRoute(0x00A1, func(c *router.UDPContext) error {
		gotBin = string(c.Payload)
		return nil
	})
	binUDP.DispatchPacket(context.Background(), nil, []byte{'R', 'G', 0x00, 0xA1, 'f', 'a', 's', 't'}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5000})
	if gotBin != "fast" {
		t.Fatalf("binary UDP payload = %q, want 'fast'", gotBin)
	}

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutCancel()
	if err := ur.Shutdown(shutCtx); err != nil {
		t.Fatalf("ur.Shutdown: %v", err)
	}
}

// --- Fuzz Targets (HTTP, TCP Framing/Classification, UDP Dispatch) ---

func FuzzHTTPRouter(f *testing.F) {
	f.Add("GET", "/users/42", "acme.example.com")
	f.Add("GET", "/users/admin%2Fsecret", "acme.example.com")
	f.Add("GET", "/files/../../etc/passwd", "evil.example.com")
	f.Add("POST", "/users/550e8400-e29b-41d4-a716-446655440000", "")

	rt := router.New()
	rt.Get("/users/me", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	rt.Get("/users/{id:[0-9]+}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(router.Param(r, "id")))
	})
	rt.Get("/users/:uuid", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(router.Param(r, "uuid")))
	}).WhereUUID("uuid")
	rt.Get("/files/*filepath", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(router.Param(r, "filepath"), "..") {
			panic("dot-segment traversal leaked into wildcard param")
		}
		w.WriteHeader(http.StatusOK)
	})
	rt.MustCompile()

	f.Fuzz(func(t *testing.T, method, rawPath, host string) {
		if method == "" {
			method = http.MethodGet
		}
		req := &http.Request{
			Method: method,
			Host:   host,
			Header: make(http.Header),
			Body:   http.NoBody,
			URL:    &url.URL{Path: rawPath},
		}
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code < 100 || rec.Code > 599 {
			t.Fatalf("invalid HTTP status code %d", rec.Code)
		}
	})
}

func FuzzTCPFramerAndRouter(f *testing.F) {
	f.Add([]byte("PING\r\nKV GET ns/key\n"))
	f.Add(bytes.Repeat([]byte("A"), 512))
	f.Add([]byte{0, 0, 0, 4, 'T', 'E', 'S', 'T'})

	tr := router.NewTCPRouter(router.TCPOptions{
		Framer:        router.NewLineFramer('\n'),
		MaxFrameBytes: 128,
	})
	tr.Route("PING", func(*router.TCPContext) error { return nil })
	tr.Route("KV GET :ns/:key", func(ctx *router.TCPContext) error {
		_ = ctx.Param("ns")
		_ = ctx.Param("key")
		return nil
	})

	lenFramer := router.NewLengthPrefixedFramer(4)

	f.Fuzz(func(t *testing.T, data []byte) {
		br := bufio.NewReader(bytes.NewReader(data))
		for {
			frame, err := tr.DispatchFrame, error(nil)
			_ = frame
			line, rerr := router.NewLineFramer('\n').ReadFrame(br, 128)
			if rerr != nil {
				break
			}
			if len(line) > 128 {
				t.Fatalf("LineFramer exceeded maxFrameBytes: %d", len(line))
			}
			tr.DispatchFrame(context.Background(), nil, line)
			_ = err
		}

		// Also fuzz LengthPrefixedFramer bounds check
		bf := bufio.NewReader(bytes.NewReader(data))
		pkt, err := lenFramer.ReadFrame(bf, 128)
		if err == nil && len(pkt) > 128 {
			t.Fatalf("LengthPrefixedFramer exceeded maxFrameBytes: %d", len(pkt))
		}
	})
}

func FuzzUDPRouter(f *testing.F) {
	f.Add([]byte("METRIC cpu.busy 0.91"))
	f.Add([]byte("PING 42"))
	f.Add(bytes.Repeat([]byte{0xFF}, 256))

	ur := router.NewUDPRouter(router.UDPOptions{
		MaxPayloadBytes: 128,
	})
	ur.Route("METRIC :name *val", func(ctx *router.UDPContext) error {
		_ = ctx.Param("name")
		return nil
	})
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9999}

	f.Fuzz(func(t *testing.T, packet []byte) {
		ur.DispatchPacket(context.Background(), nil, packet, addr)
	})
}
