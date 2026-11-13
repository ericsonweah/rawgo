package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/rpc"
)

// ReserveInventoryReq is the typed request contract for inventory.InventoryService/Reserve.
type ReserveInventoryReq struct {
	WarehouseID string `json:"warehouse_id"`
	SKU         string `json:"sku"`
	Units       int    `json:"units"`
	Priority    string `json:"priority,omitempty"` // Additive optional field in v1.1+
}

func (r ReserveInventoryReq) Validate() error {
	if strings.TrimSpace(r.WarehouseID) == "" {
		return errors.New("warehouse_id is required")
	}
	if strings.TrimSpace(r.SKU) == "" {
		return errors.New("sku is required")
	}
	if r.Units <= 0 {
		return errors.New("units must be positive")
	}
	return nil
}

// ReserveInventoryResp is the typed response contract for inventory.InventoryService/Reserve.
type ReserveInventoryResp struct {
	ReservationID     string `json:"reservation_id"`
	WarehouseID       string `json:"warehouse_id"`
	SKU               string `json:"sku"`
	ReservedUnits     int    `json:"reserved_units"`
	NegotiatedVersion string `json:"negotiated_version"`
	PeerCN            string `json:"peer_cn"`
	CallerPrincipal   string `json:"caller_principal"`
}

// ShowcaseSummary captures the verified results of running the standalone rpc-showcase workflow.
type ShowcaseSummary struct {
	MTLSReservationID   string `json:"mtls_reservation_id"`
	NegotiatedVersion   string `json:"negotiated_version"`
	VerifiedPeerCN      string `json:"verified_peer_cn"`
	IdempotentReplayHit bool   `json:"idempotent_replay_hit"`
	ConflictRejected    bool   `json:"conflict_rejected"`
	HTTPReservationID   string `json:"http_reservation_id"`
	CancelPropagated    bool   `json:"cancel_propagated"`
	ServerCallsTotal    uint64 `json:"server_calls_total"`
}

// RunShowcase executes the complete standalone rawgo-rpc demonstration workflow.
func RunShowcase(ctx context.Context) (*ShowcaseSummary, error) {
	serverCert, serverPool, _, err := rpc.GenerateSelfSignedCert("inventory-rpc.local", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, time.Hour)
	if err != nil {
		return nil, err
	}
	clientCert, clientPool, _, err := rpc.GenerateSelfSignedCert("checkout-caller.local", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, time.Hour)
	if err != nil {
		return nil, err
	}

	tokenAuth := rpc.NewBearerTokenAuthenticator()
	tokenAuth.RegisterToken("showcase-bearer-token-2026", rpc.Principal{
		ID:    "svc:checkout",
		Roles: []string{"inventory:reserve"},
	})

	srvCfg := rpc.DefaultServerConfig()
	srvCfg.ProductionMode = true
	srvCfg.AllowInsecurePlaintext = false
	srvCfg.TLSConfig = rpc.BuildServerTLSConfig(serverCert, clientPool, true)
	srvCfg.Authenticator = tokenAuth
	srvCfg.EnableHTTPIntrospection = true

	srv, err := rpc.NewServer(srvCfg)
	if err != nil {
		return nil, err
	}

	var seq atomic.Int64
	var cancelObserved atomic.Bool

	err = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service:              "inventory.InventoryService",
		Method:               "Reserve",
		Version:              "v1.2",
		MinCompatibleVersion: "v1.0",
		Idempotent:           true,
		RequireAuth:          true,
		RequiredRoles:        []string{"inventory:reserve"},
	}, func(ctx context.Context, req ReserveInventoryReq) (ReserveInventoryResp, error) {
		info, _ := rpc.CallInfoFromContext(ctx)
		princ, _ := rpc.PrincipalFromContext(ctx)
		peerCN := "http-peer"
		if peer, ok := rpc.VerifiedPeerFromContext(ctx); ok && peer.ClientCertVerified {
			peerCN = peer.SubjectCommonName
		}
		id := fmt.Sprintf("RES-%d", seq.Add(1))
		return ReserveInventoryResp{
			ReservationID:     id,
			WarehouseID:       req.WarehouseID,
			SKU:               req.SKU,
			ReservedUnits:     req.Units,
			NegotiatedVersion: info.NegotiatedVersion,
			PeerCN:            peerCN,
			CallerPrincipal:   princ.ID,
		}, nil
	})
	if err != nil {
		return nil, err
	}

	err = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service:     "inventory.InventoryService",
		Method:      "WatchStockHold",
		Version:     "v1",
		RequireAuth: true,
	}, func(ctx context.Context, holdMs int) (string, error) {
		select {
		case <-time.After(time.Duration(holdMs) * time.Millisecond):
			return "hold_completed", nil
		case <-ctx.Done():
			cancelObserved.Store(true)
			return "", ctx.Err()
		}
	})
	if err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	srvCtx, srvCancel := context.WithCancel(ctx)
	defer srvCancel()
	go func() { _ = srv.Serve(srvCtx, ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	// 1. Connect via mTLS Binary Multiplexed Frame Client
	cliCfg := rpc.DefaultClientConfig(ln.Addr().String())
	cliCfg.ProductionMode = true
	cliCfg.AllowInsecurePlaintext = false
	cliCfg.TLSConfig = rpc.BuildClientTLSConfig(serverPool, &clientCert, "localhost")
	cli, err := rpc.NewClient(cliCfg)
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	authMeta := rpc.Metadata{
		rpc.MetaKeyAuthToken: "Bearer showcase-bearer-token-2026",
	}
	req := ReserveInventoryReq{
		WarehouseID: "wh-us-east-1",
		SKU:         "RAWGO-EDGE-SERVER",
		Units:       3,
		Priority:    "high",
	}

	// Invoke requesting compatible version "v1.0" -> negotiates to "v1.2"
	firstResp, err := rpc.CallTyped[ReserveInventoryReq, ReserveInventoryResp](ctx, cli, "inventory.InventoryService", "Reserve", req, rpc.CallOptions{
		Version:        "v1.0",
		IdempotencyKey: "idem-res-001",
		Metadata:       authMeta,
	})
	if err != nil {
		return nil, err
	}

	// Replay with identical IdempotencyKey -> returns cached response without incrementing seq
	replayRaw, err := cli.Invoke(ctx, "inventory.InventoryService", "Reserve", req, rpc.CallOptions{
		Version:        "v1.0",
		IdempotencyKey: "idem-res-001",
		Metadata:       authMeta,
	})
	if err != nil {
		return nil, err
	}
	replayHit := replayRaw.Metadata[rpc.MetaKeyIdempotentReplay] == "true"

	// Reuse same IdempotencyKey with conflicting Units=99 -> rejected with ErrIdempotencyConflict
	conflictReq := req
	conflictReq.Units = 99
	_, conflictErr := rpc.CallTyped[ReserveInventoryReq, ReserveInventoryResp](ctx, cli, "inventory.InventoryService", "Reserve", conflictReq, rpc.CallOptions{
		Version:        "v1.0",
		IdempotencyKey: "idem-res-001",
		Metadata:       authMeta,
	})
	conflictRejected := errors.Is(conflictErr, rpc.ErrIdempotencyConflict)

	// 2. Cooperative wire cancellation (FrameCancel)
	cCtx, cCancel := context.WithCancel(ctx)
	go func() {
		time.Sleep(25 * time.Millisecond)
		cCancel()
	}()
	_, _ = rpc.CallTyped[int, string](cCtx, cli, "inventory.InventoryService", "WatchStockHold", 500, rpc.CallOptions{
		Metadata: authMeta,
	})
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) && !cancelObserved.Load() {
		time.Sleep(5 * time.Millisecond)
	}

	// 3. Invoke the exact same Server over standard net/http (ServeHTTP)
	httpServer := httptest.NewServer(srv)
	defer httpServer.Close()

	httpCli, err := rpc.NewClient(rpc.DefaultClientConfig(httpServer.URL))
	if err != nil {
		return nil, err
	}
	defer httpCli.Close()

	httpResp, err := rpc.CallTyped[ReserveInventoryReq, ReserveInventoryResp](ctx, httpCli, "inventory.InventoryService", "Reserve", req, rpc.CallOptions{
		Version:        "v1.2",
		IdempotencyKey: "idem-res-http-002",
		Metadata:       authMeta,
	})
	if err != nil {
		return nil, err
	}

	return &ShowcaseSummary{
		MTLSReservationID:   firstResp.ReservationID,
		NegotiatedVersion:   firstResp.NegotiatedVersion,
		VerifiedPeerCN:      firstResp.PeerCN,
		IdempotentReplayHit: replayHit,
		ConflictRejected:    conflictRejected,
		HTTPReservationID:   httpResp.ReservationID,
		CancelPropagated:    cancelObserved.Load(),
		ServerCallsTotal:    srv.Metrics().Snapshot().CallsStarted,
	}, nil
}

func main() {
	sum, err := RunShowcase(context.Background())
	if err != nil {
		fmt.Fprintf(os.Stderr, "rpc-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(sum)
}
