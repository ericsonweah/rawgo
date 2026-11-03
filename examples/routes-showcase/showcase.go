// Package showcase demonstrates rawgo-routes standalone across HTTP (native Go + ServeMux
// and Laravel-inspired MVC style), WebSocket, TCP, and UDP without MVC or third-party dependencies.
package showcase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"rawgo.local/primitives/router"
)

// Cluster represents a managed cluster record shared across HTTP, WS, TCP, and UDP endpoints.
type Cluster struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Status  string            `json:"status"`
	Metrics map[string]string `json:"metrics,omitempty"`
}

// Service bundles the standalone HTTP, WebSocket, TCP, and UDP routers.
type Service struct {
	HTTP *router.Router
	WS   *router.WSRouter
	TCP  *router.TCPRouter
	UDP  *router.UDPRouter

	mu       sync.RWMutex
	clusters map[string]*Cluster
	apiToken string
}

// NewService constructs a fully wired polymorphic routing service using only stdlib + rawgo-routes.
func NewService(apiToken string) *Service {
	if apiToken == "" {
		apiToken = "dev-routes-token"
	}
	svc := &Service{
		clusters: map[string]*Cluster{
			"1": {ID: "1", Name: "us-east-prod", Status: "healthy", Metrics: make(map[string]string)},
			"2": {ID: "2", Name: "eu-west-core", Status: "healthy", Metrics: make(map[string]string)},
		},
		apiToken: apiToken,
	}
	svc.setupWS()
	svc.setupHTTP()
	svc.setupTCP()
	svc.setupUDP()
	return svc
}

func (s *Service) setupHTTP() {
	rt := router.New(router.Options{
		MaxBodyBytes:        1 << 20,
		SlashPolicy:         router.SlashRedirect,
		StrictConflictCheck: true,
	})

	// 1. Native Go HTTP + stdlib http.ServeMux bidirectional composition
	legacyMux := http.NewServeMux()
	legacyMux.HandleFunc("/ping", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("legacy-servemux-pong"))
	})
	rt.MountStrip("/legacy", legacyMux)

	// Native Go 1.22 brace syntax + r.PathValue(name) + standard func(http.Handler) http.Handler middleware
	addServerHeader := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Router", "rawgo-routes")
			next.ServeHTTP(w, r)
		})
	}
	rt.Use(addServerHeader)

	rt.HandleFunc(http.MethodGet, "/native/nodes/{nodeID}", func(w http.ResponseWriter, r *http.Request) {
		_ = router.JSON(w, http.StatusOK, map[string]string{
			"mode":   "native-go",
			"nodeID": r.PathValue("nodeID"),
		})
	})

	// 2. Laravel-inspired MVC routing: middleware aliases, groups, constraints, APIResource, named URLs
	rt.AliasMiddleware("token", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") != s.apiToken {
				_ = router.WriteProblem(w, r, router.ProblemDetails{
					Status: http.StatusUnauthorized,
					Detail: "Valid Bearer token required.",
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	rt.MiddlewareGroup("api", router.TimeoutMiddleware(3*time.Second))

	api := rt.Group("/api/v1").WithMiddleware("api", "token").NamePrefix("v1.")
	api.APIResource("clusters", router.APIResourceFuncs{
		IndexFunc: s.httpListClusters,
		StoreFunc: s.httpCreateCluster,
		ShowFunc:  s.httpShowCluster,
		UpdateFunc: func(w http.ResponseWriter, r *http.Request) {
			s.httpUpdateClusterStatus(w, r)
		},
		DestroyFunc: s.httpDeleteCluster,
	}, router.ResourceOptions{
		Where: map[string]string{"cluster": "^[0-9]+$"},
	})

	// Mount WebSocket endpoint with handshake path parameter :clusterID
	rt.Get("/ws/clusters/:clusterID", s.WS.ServeHTTP).WhereNumber("clusterID").Name("ws.cluster")

	rt.MustCompile()
	s.HTTP = rt
}

func (s *Service) httpListClusters(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	out := make([]Cluster, 0, len(s.clusters))
	for _, c := range s.clusters {
		out = append(out, *c)
	}
	s.mu.RUnlock()
	_ = router.JSON(w, http.StatusOK, out)
}

func (s *Service) httpShowCluster(w http.ResponseWriter, r *http.Request) {
	id := router.Param(r, "cluster")
	s.mu.RLock()
	c, ok := s.clusters[id]
	var copyCluster Cluster
	if ok {
		copyCluster = *c
	}
	s.mu.RUnlock()
	if !ok {
		_ = router.WriteProblem(w, r, router.ProblemDetails{Status: http.StatusNotFound, Detail: "Cluster not found"})
		return
	}
	wsURL, _ := s.HTTP.URL("ws.cluster", "clusterID", id)
	_ = router.JSON(w, http.StatusOK, map[string]any{
		"cluster": copyCluster,
		"ws_url":  wsURL,
	})
}

func (s *Service) httpCreateCluster(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.ID == "" || in.Name == "" {
		_ = router.WriteProblem(w, r, router.ProblemDetails{Status: http.StatusBadRequest, Detail: "id and name required"})
		return
	}
	s.mu.Lock()
	s.clusters[in.ID] = &Cluster{ID: in.ID, Name: in.Name, Status: "provisioning", Metrics: make(map[string]string)}
	s.mu.Unlock()
	selfURL, _ := s.HTTP.URL("v1.clusters.show", "cluster", in.ID)
	w.Header().Set("Location", selfURL)
	_ = router.JSON(w, http.StatusCreated, map[string]string{"id": in.ID, "url": selfURL})
}

func (s *Service) httpUpdateClusterStatus(w http.ResponseWriter, r *http.Request) {
	id := router.Param(r, "cluster")
	var in struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Status == "" {
		_ = router.WriteProblem(w, r, router.ProblemDetails{Status: http.StatusBadRequest, Detail: "status required"})
		return
	}
	s.mu.Lock()
	c, ok := s.clusters[id]
	if ok {
		c.Status = in.Status
	}
	s.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = router.JSON(w, http.StatusOK, map[string]string{"id": id, "status": in.Status})
}

func (s *Service) httpDeleteCluster(w http.ResponseWriter, r *http.Request) {
	id := router.Param(r, "cluster")
	s.mu.Lock()
	delete(s.clusters, id)
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) setupWS() {
	ws := router.NewWSRouter(router.WSOptions{
		Subprotocols:       []string{"rawgo.telemetry.v1"},
		MaxConcurrentConns: 256,
		MessageTimeout:     2 * time.Second,
		AuthHook: func(r *http.Request) (any, error) {
			if r.URL.Query().Get("token") != s.apiToken {
				return nil, errors.New("invalid ws token")
			}
			return "ws-operator", nil
		},
	})

	ws.On("cluster.:action", func(ctx *router.WSContext) error {
		clusterID := ctx.Param("clusterID")
		action := ctx.Param("action")
		if action == "inspect" {
			s.mu.RLock()
			c, exists := s.clusters[clusterID]
			var status string
			if exists {
				status = c.Status
			}
			s.mu.RUnlock()
			return ctx.ReplyJSON("cluster.snapshot", map[string]any{
				"cluster_id": clusterID,
				"exists":     exists,
				"status":     status,
			})
		}
		return ctx.ReplyJSON("cluster.error", map[string]string{"error": "unsupported action"})
	})

	ws.OnBinaryOpcode(0x0101, func(ctx *router.WSContext) error {
		return ctx.Session.Conn.WriteMessage(ctx.Context(), router.WSBinary, append([]byte("PONG:"), ctx.Raw...))
	})

	s.WS = ws
}

func (s *Service) setupTCP() {
	tr := router.NewTCPRouter(router.TCPOptions{
		Framer:             router.NewLineFramer('\n'),
		MaxFrameBytes:      4096,
		MaxConcurrentConns: 128,
		IdleTimeout:        30 * time.Second,
		WriteTimeout:       5 * time.Second,
	})

	tr.Route("PING", func(ctx *router.TCPContext) error {
		return ctx.Session.SendString("PONG")
	})

	tr.Route("AUTH :token", func(ctx *router.TCPContext) error {
		if ctx.Param("token") != s.apiToken {
			return ctx.Session.SendString("ERR invalid_token")
		}
		ctx.Session.Set("authed", true)
		return ctx.Session.SendString("OK authenticated")
	})

	requireAuth := func(next router.TCPHandlerFunc) router.TCPHandlerFunc {
		return func(ctx *router.TCPContext) error {
			if ok, _ := ctx.Session.Get("authed"); ok != true {
				return ctx.Session.SendString("ERR auth_required")
			}
			return next(ctx)
		}
	}

	clusterGrp := tr.Group("CLUSTER", requireAuth)
	clusterGrp.Route("STATUS :id *status", func(ctx *router.TCPContext) error {
		id := ctx.Param("id")
		st := ctx.Param("status")
		s.mu.Lock()
		c, ok := s.clusters[id]
		if ok {
			c.Status = st
		}
		s.mu.Unlock()
		if !ok {
			return ctx.Session.SendString("ERR not_found")
		}
		return ctx.Session.SendString(fmt.Sprintf("OK cluster=%s status=%s", id, st))
	})
	clusterGrp.Route("GET :id", func(ctx *router.TCPContext) error {
		id := ctx.Param("id")
		s.mu.RLock()
		c, ok := s.clusters[id]
		var st string
		if ok {
			st = c.Status
		}
		s.mu.RUnlock()
		if !ok {
			return ctx.Session.SendString("ERR not_found")
		}
		return ctx.Session.SendString("STATUS " + st)
	})

	s.TCP = tr
}

func (s *Service) setupUDP() {
	ur := router.NewUDPRouter(router.UDPOptions{
		MaxPayloadBytes:          1472, // Ethernet MTU-safe datagram ceiling
		MaxInFlight:              8,
		DropOnOverload:           true,
		MaxResponseAmplification: 3,
	})

	ur.Route("PING :seq", func(ctx *router.UDPContext) error {
		_, err := ctx.Reply([]byte("PONG " + ctx.Param("seq")))
		return err
	})

	ur.Route("METRIC :clusterID/:metric *value", func(ctx *router.UDPContext) error {
		cid := ctx.Param("clusterID")
		metric := ctx.Param("metric")
		val := ctx.Param("value")
		s.mu.Lock()
		if c, ok := s.clusters[cid]; ok {
			if c.Metrics == nil {
				c.Metrics = make(map[string]string)
			}
			c.Metrics[metric] = val
		}
		s.mu.Unlock()
		return nil
	})

	s.UDP = ur
}

// Shutdown gracefully drains WebSocket, TCP, and UDP routers within ctx.
func (s *Service) Shutdown(ctx context.Context) error {
	return errors.Join(
		s.WS.Shutdown(ctx),
		s.TCP.Shutdown(ctx),
		s.UDP.Shutdown(ctx),
	)
}
