// Package showcase demonstrates rawgo-routes (github.com/ericsonweah/rawgo/primitives/router v0.2.0)
// standalone using only the Go standard library + rawgo-routes:
//   - Native Go net/http + http.ServeMux composition (MountStrip & RegisterOnMux)
//   - Expressive HTTP groups, middleware aliases, error adapters, constraints, APIResource, & named URLs
//   - Caller-owned WebSocket HTTP upgrade + frame reader dispatching complete envelopes via router.Dispatcher
//   - Caller-owned TCP line framing dispatching commands via router.Dispatcher
//   - Caller-owned UDP PacketConn datagram loop dispatching telemetry via router.Dispatcher
package showcase

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/router"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// Cluster represents a managed cluster record shared across HTTP, WS, TCP, and UDP handlers.
type Cluster struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Status  string            `json:"status"`
	Metrics map[string]string `json:"metrics,omitempty"`
}

// WSMessage represents a complete caller-decoded WebSocket application message.
type WSMessage struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	ClusterID string          `json:"-"`
	ReplyJSON func(event string, data any) error `json:"-"`
}

// TCPCommand represents a complete caller-framed TCP control command on a stateful session.
type TCPCommand struct {
	Authed *bool
	Reply  func(line string) error
}

// UDPDatagram represents a complete caller-decoded UDP datagram.
type UDPDatagram struct {
	Reply func(payload []byte) error
}

// Service bundles the standalone HTTP Router and transport-agnostic message Dispatchers.
// Socket listeners and wire framing remain explicitly owned by Service (outside rawgo-routes).
type Service struct {
	HTTP        *router.Router
	WSDispatch  *router.Dispatcher[*WSMessage]
	TCPDispatch *router.Dispatcher[*TCPCommand]
	UDPDispatch *router.Dispatcher[*UDPDatagram]

	mu       sync.RWMutex
	clusters map[string]*Cluster
	apiToken string
}

// NewService constructs a standalone multi-transport routing showcase using only stdlib + rawgo-routes.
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
	svc.setupWSDispatcher()
	svc.setupHTTP()
	svc.setupTCPDispatcher()
	svc.setupUDPDispatcher()
	return svc
}

func (s *Service) setupHTTP() {
	rt := router.New(router.Options{
		MaxBodyBytes: 1 << 20,
		SlashPolicy:  router.SlashRedirect,
	})

	// 1. Native Go HTTP + stdlib http.ServeMux composition
	legacyMux := http.NewServeMux()
	legacyMux.HandleFunc("/ping", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("legacy-servemux-pong"))
	})
	rt.MountStrip("/legacy", legacyMux)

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

	// 2. Expressive HTTP routing: middleware aliases, groups, constraints, APIResource, named URLs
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
		IndexFunc:   s.httpListClusters,
		StoreFunc:   s.httpCreateCluster,
		ShowFunc:    s.httpShowCluster,
		UpdateFunc:  s.httpUpdateClusterStatus,
		DestroyFunc: s.httpDeleteCluster,
	}, router.ResourceOptions{
		Where: map[string]string{"cluster": "^[0-9]+$"},
	})

	// 3. HTTP upgrade route separated from post-upgrade message dispatch
	rt.Get("/ws/clusters/:clusterID", s.handleWebSocketUpgrade).WhereNumber("clusterID").Name("ws.cluster")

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
		if c.Metrics != nil {
			copyCluster.Metrics = make(map[string]string, len(c.Metrics))
			for k, v := range c.Metrics {
				copyCluster.Metrics[k] = v
			}
		}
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

func (s *Service) setupWSDispatcher() {
	d := router.NewDispatcher[*WSMessage](router.DispatchOptions[*WSMessage]{
		KeyMode: router.KeyModeHierarchical,
	})
	d.Handle("cluster.:action", func(ctx context.Context, msg *WSMessage) error {
		action := router.DispatchParam(ctx, "action")
		if action == "inspect" {
			s.mu.RLock()
			c, exists := s.clusters[msg.ClusterID]
			var status string
			if exists {
				status = c.Status
			}
			s.mu.RUnlock()
			return msg.ReplyJSON("cluster.snapshot", map[string]any{
				"cluster_id": msg.ClusterID,
				"exists":     exists,
				"status":     status,
			})
		}
		return msg.ReplyJSON("cluster.error", map[string]string{"error": "unsupported action"})
	}).Name("ws.cluster.action")
	d.MustCompile()
	s.WSDispatch = d
}

// handleWebSocketUpgrade performs caller-owned HTTP upgrade & RFC 6455 short-frame reading,
// delegating complete decoded JSON messages to s.WSDispatch.
func (s *Service) handleWebSocketUpgrade(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("token") != s.apiToken {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	secKey := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || secKey == "" {
		http.Error(w, "upgrade required", http.StatusUpgradeRequired)
		return
	}
	clusterID := router.Param(r, "clusterID")
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()

	sum := sha1.Sum([]byte(secKey + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\nSec-WebSocket-Protocol: rawgo.telemetry.v1\r\n\r\n")
	_ = rw.Flush()

	replyJSON := func(event string, data any) error {
		payload, err := json.Marshal(map[string]any{"type": event, "data": data})
		if err != nil {
			return err
		}
		return writeServerWSFrame(conn, payload)
	}

	for {
		rawPayload, err := readClientWSFrame(rw.Reader, 64<<10)
		if err != nil {
			return
		}
		err = router.DecodeAndDispatch(r.Context(), s.WSDispatch, rawPayload, func(raw []byte) (string, *WSMessage, error) {
			var m WSMessage
			if err := json.Unmarshal(raw, &m); err != nil {
				return "", nil, err
			}
			m.ClusterID = clusterID
			m.ReplyJSON = replyJSON
			return m.Type, &m, nil
		})
		if err != nil {
			_ = replyJSON("cluster.error", map[string]string{"error": err.Error()})
		}
	}
}

func (s *Service) setupTCPDispatcher() {
	d := router.NewDispatcher[*TCPCommand](router.DispatchOptions[*TCPCommand]{
		KeyMode: router.KeyModeCommand,
	})

	d.Handle("PING", func(_ context.Context, cmd *TCPCommand) error {
		return cmd.Reply("PONG")
	})

	d.Handle("AUTH :token", func(ctx context.Context, cmd *TCPCommand) error {
		if router.DispatchParam(ctx, "token") != s.apiToken {
			return cmd.Reply("ERR invalid_token")
		}
		*cmd.Authed = true
		return cmd.Reply("OK authenticated")
	})

	requireAuth := func(next router.DispatchHandlerFunc[*TCPCommand]) router.DispatchHandlerFunc[*TCPCommand] {
		return func(ctx context.Context, cmd *TCPCommand) error {
			if cmd.Authed == nil || !*cmd.Authed {
				return cmd.Reply("ERR auth_required")
			}
			return next(ctx, cmd)
		}
	}

	clusterGrp := d.Group("CLUSTER", requireAuth)
	clusterGrp.Handle("STATUS :id *status", func(ctx context.Context, cmd *TCPCommand) error {
		id := router.DispatchParam(ctx, "id")
		st := router.DispatchParam(ctx, "status")
		s.mu.Lock()
		c, ok := s.clusters[id]
		if ok {
			c.Status = st
		}
		s.mu.Unlock()
		if !ok {
			return cmd.Reply("ERR not_found")
		}
		return cmd.Reply(fmt.Sprintf("OK cluster=%s status=%s", id, st))
	})
	clusterGrp.Handle("GET :id", func(ctx context.Context, cmd *TCPCommand) error {
		id := router.DispatchParam(ctx, "id")
		s.mu.RLock()
		c, ok := s.clusters[id]
		var st string
		if ok {
			st = c.Status
		}
		s.mu.RUnlock()
		if !ok {
			return cmd.Reply("ERR not_found")
		}
		return cmd.Reply("STATUS " + st)
	})

	d.MustCompile()
	s.TCPDispatch = d
}

// ServeTCP runs caller-owned line framing on ln and dispatches each complete command line via s.TCPDispatch.
func (s *Service) ServeTCP(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go s.handleTCPConn(ctx, conn)
	}
}

func (s *Service) handleTCPConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	authed := false
	reply := func(line string) error {
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, err := io.WriteString(conn, line+"\n")
		return err
	}
	scanner := bufio.NewScanner(io.LimitReader(conn, 1<<20))
	scanner.Buffer(make([]byte, 4096), 4096)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return
		}
		line := strings.TrimSpace(scanner.Text())
		cmd := &TCPCommand{Authed: &authed, Reply: reply}
		if err := s.TCPDispatch.Dispatch(ctx, line, cmd); err != nil {
			_ = reply("ERR " + err.Error())
		}
	}
}

func (s *Service) setupUDPDispatcher() {
	d := router.NewDispatcher[*UDPDatagram](router.DispatchOptions[*UDPDatagram]{
		KeyMode: router.KeyModeCommand,
	})
	d.Handle("PING :seq", func(ctx context.Context, dg *UDPDatagram) error {
		return dg.Reply([]byte("PONG " + router.DispatchParam(ctx, "seq")))
	})
	d.Handle("METRIC :clusterID/:metric *value", func(ctx context.Context, _ *UDPDatagram) error {
		cid := router.DispatchParam(ctx, "clusterID")
		metric := router.DispatchParam(ctx, "metric")
		val := router.DispatchParam(ctx, "value")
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
	d.MustCompile()
	s.UDPDispatch = d
}

// ServeUDP runs a caller-owned UDP datagram loop on pc and dispatches decoded datagrams via s.UDPDispatch.
func (s *Service) ServeUDP(ctx context.Context, pc net.PacketConn) error {
	go func() {
		<-ctx.Done()
		_ = pc.Close()
	}()
	buf := make([]byte, 1472)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		text := strings.TrimSpace(string(buf[:n]))
		dg := &UDPDatagram{
			Reply: func(payload []byte) error {
				_, werr := pc.WriteTo(payload, addr)
				return werr
			},
		}
		_ = s.UDPDispatch.Dispatch(ctx, text, dg)
	}
}

func readClientWSFrame(r io.Reader, maxBytes int) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	opcode := hdr[0] & 0x0F
	if opcode == 0x08 {
		return nil, io.EOF
	}
	masked := (hdr[1] & 0x80) != 0
	length := int(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return nil, err
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	case 127:
		return nil, errors.New("frame exceeds showcase limit")
	}
	if length > maxBytes {
		return nil, errors.New("frame exceeds maxBytes")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return payload, nil
}

func writeServerWSFrame(w io.Writer, payload []byte) error {
	var hdr []byte
	if len(payload) <= 125 {
		hdr = []byte{0x81, byte(len(payload))}
	} else {
		hdr = []byte{0x81, 126, byte(len(payload) >> 8), byte(len(payload))}
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}
