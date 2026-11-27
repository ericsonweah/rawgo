package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/myersbitvector"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling"
)

func (ha *HostAgent) rpcCertifyHostMyersBitVector(_ context.Context, req CertifyHostMyersBitVectorReq) (CertifyHostMyersBitVectorResp, error) {
	rep, err := myersbitvector.CertifyMyersBitVector(req.Spec)
	if err != nil {
		return CertifyHostMyersBitVectorResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "myersbitvector certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "myersbitvector")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostMyersBitVectorResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostWeintraubCycle(_ context.Context, req CertifyHostWeintraubCycleReq) (CertifyHostWeintraubCycleResp, error) {
	rep, err := weintraubcyclecanceling.CertifyWeintraubCycle(req.Spec)
	if err != nil {
		return CertifyHostWeintraubCycleResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "weintraubcyclecanceling certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "weintraubcyclecanceling")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostWeintraubCycleResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) inspectCurrentEnvTCPEdgeLocked(envID string) (activeTarget, listenAddr string) {
	if ha.defaultTCPEnvID == envID {
		if v, ok := ha.tcpTarget.Load().(string); ok {
			activeTarget = v
		}
		listenAddr = ha.TCPEdgeAddr
		return activeTarget, listenAddr
	}
	if fwd := ha.l4Forwarders[envID]; fwd != nil {
		if v, ok := fwd.tcpTarget.Load().(string); ok {
			activeTarget = v
		}
		listenAddr = fwd.tcpEdgeAddr
	}
	return activeTarget, listenAddr
}

// rpcExecuteDualProtocolCutover verifies BOTH candidate HTTP readiness (200 OK) AND candidate L4 TCP
// socket readiness before atomically promoting both protocols on HostAgent. If either protocol fails
// readiness, NEITHER route is modified (preventing HTTP/TCP split-brain!).
func (ha *HostAgent) rpcExecuteDualProtocolCutover(ctx context.Context, req ExecuteDualProtocolCutoverReq) (ExecuteDualProtocolCutoverResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ExecuteDualProtocolCutoverResp{}, err
	}
	ha.mu.Lock()
	es := ha.envStateLocked(req.EnvID, req.Domain)
	dom := defaultIfEmpty(req.Domain, es.Domain)
	localHTTP := es.ActiveHTTPAddr
	ha.mu.Unlock()

	trimmedHTTP := strings.TrimRight(strings.TrimSpace(req.HTTPTargetURL), "/")
	if (trimmedHTTP == "" || strings.EqualFold(trimmedHTTP, "local")) && localHTTP != "" {
		trimmedHTTP = "http://" + localHTTP
	}
	parsedHTTP, err := url.Parse(trimmedHTTP)
	if err != nil || (parsedHTTP.Scheme != "http" && parsedHTTP.Scheme != "https") || parsedHTTP.Host == "" {
		return ExecuteDualProtocolCutoverResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid http_target_url %q", req.HTTPTargetURL)
	}
	trimmedTCP := strings.TrimSpace(req.TCPTargetAddr)
	if _, _, sErr := net.SplitHostPort(trimmedTCP); sErr != nil {
		return ExecuteDualProtocolCutoverResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid tcp_target_addr %q", req.TCPTargetAddr)
	}

	readyPath := strings.TrimSpace(req.HTTPReadyPath)
	if readyPath == "" {
		readyPath = "/healthz"
	}
	if !strings.HasPrefix(readyPath, "/") {
		readyPath = "/" + readyPath
	}

	// 1. Pre-Cutover HTTP Readiness Probe (preserving SNI/Host routing header)
	candHTTPReady := false
	var abortReasons []string
	httpCli := &http.Client{Timeout: 2500 * time.Millisecond}
	pReq, pErr := http.NewRequestWithContext(ctx, http.MethodGet, trimmedHTTP+readyPath, nil)
	if pErr == nil {
		probeHost := strings.TrimSpace(req.HostHeaderOverride)
		if probeHost == "" {
			probeHost = dom
		}
		if probeHost != "" {
			pReq.Host = probeHost
		}
		if resp, dErr := httpCli.Do(pReq); dErr == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				candHTTPReady = true
			} else {
				abortReasons = append(abortReasons, fmt.Sprintf("candidate HTTP %s returned status %d", readyPath, resp.StatusCode))
			}
		} else {
			abortReasons = append(abortReasons, fmt.Sprintf("candidate HTTP dial failed: %v", dErr))
		}
	}

	// 2. Pre-Cutover L4 TCP Readiness Probe
	candTCPReady := false
	tcpConn, tErr := net.DialTimeout("tcp", trimmedTCP, 2500*time.Millisecond)
	if tErr != nil {
		abortReasons = append(abortReasons, fmt.Sprintf("candidate L4 TCP %s unreachable: %v", trimmedTCP, tErr))
	} else {
		candTCPReady = true
		_ = tcpConn.Close()
	}

	// 3. Atomic Gate: If EITHER protocol is unhealthy, abort WITHOUT touching live HTTP or L4 TCP!
	if !candHTTPReady || !candTCPReady {
		ha.mu.Lock()
		curTCP, listenTCP := ha.inspectCurrentEnvTCPEdgeLocked(req.EnvID)
		ha.mu.Unlock()
		return ExecuteDualProtocolCutoverResp{
			HostID:              ha.HostID,
			EnvID:               req.EnvID,
			CandidateHTTPReady:  candHTTPReady,
			CandidateTCPReady:   candTCPReady,
			Committed:           false,
			ActiveTCPTargetAddr: curTCP,
			TCPEdgeListenAddr:   listenTCP,
			AbortReason:         strings.Join(abortReasons, "; "),
			UpdatedAt:           time.Now().UTC(),
		}, nil
	}

	// 4. Both protocols passed pre-cutover verification -> Atomically cut over HTTP EdgeProxy + L4 TCP forwarder!

	poolName := "pool-" + sanitizeID(req.EnvID)
	candBackendID := "dual-cand-" + sanitizeID(req.EnvID)
	localBackendID := "dual-local-" + sanitizeID(req.EnvID)

	backends := []proxy.BackendConfig{
		{ID: candBackendID, URL: trimmedHTTP, Weight: 100, Draining: false},
	}
	if localHTTP != "" && "http://"+localHTTP != trimmedHTTP {
		backends = append(backends, proxy.BackendConfig{
			ID: localBackendID, URL: "http://" + localHTTP, Weight: 100, Draining: true,
		})
	}
	timeouts := proxy.DefaultTimeoutPolicy()
	timeouts.DrainTimeout = 2500 * time.Millisecond

	if err := ha.EdgeProxy.UpsertPool(proxy.PoolConfig{
		Name:                  poolName,
		Balancer:              proxy.BalancerRoundRobin,
		AllowWebSocketUpgrade: true,
		Timeouts:              &timeouts,
		Backends:              backends,
		Retry:                 proxy.RetryPolicy{MaxAttempts: 1},
	}); err != nil {
		return ExecuteDualProtocolCutoverResp{}, rpc.WrapError(rpc.CodeInternal, "upsert dual-protocol HTTP pool failed", err)
	}
	_ = ha.EdgeProxy.UndrainBackend(poolName, candBackendID)
	if len(backends) > 1 {
		_ = ha.EdgeProxy.DrainBackend(poolName, localBackendID)
	}

	allowWS := true
	rw := proxy.RewriteConfig{PreserveHost: true}
	if strings.TrimSpace(req.HostHeaderOverride) != "" {
		rw = proxy.RewriteConfig{HostOverride: strings.TrimSpace(req.HostHeaderOverride)}
	}
	if err := ha.EdgeProxy.UpsertRoute(proxy.RouteConfig{
		ID:                    "route-" + sanitizeID(req.EnvID),
		Priority:              100,
		Hosts:                 ha.routeHostsForEnv(req.EnvID, dom),
		PathPrefix:            "/",
		Pool:                  poolName,
		AllowWebSocketUpgrade: &allowWS,
		Rewrite:               rw,
	}); err != nil {
		return ExecuteDualProtocolCutoverResp{}, rpc.WrapError(rpc.CodeInternal, "upsert dual-protocol HTTP route failed", err)
	}

	ha.mu.Lock()
	var listenTCP string
	if (ha.defaultTCPEnvID == "" || ha.defaultTCPEnvID == req.EnvID) && ha.TCPEdgeAddr != "" {
		ha.defaultTCPEnvID = req.EnvID
		ha.tcpTarget.Store(trimmedTCP)
		listenTCP = ha.TCPEdgeAddr
	} else {
		fwd := ha.l4Forwarders[req.EnvID]
		if fwd == nil {
			fwd = &envL4Forwarder{}
			ha.l4Forwarders[req.EnvID] = fwd
		}
		if fwd.tcpLn == nil {
			wantBind := es.TCPEdgeListenAddr
			if wantBind == "" || wantBind == ha.TCPEdgeAddr {
				wantBind = "0.0.0.0:0"
			}
			ln, lErr := net.Listen("tcp", wantBind)
			if lErr != nil {
				ha.mu.Unlock()
				return ExecuteDualProtocolCutoverResp{}, rpc.WrapError(rpc.CodeInternal, "bind L4 TCP forwarder failed", lErr)
			}
			fwd.tcpLn = ln
			fwd.tcpEdgeAddr = ln.Addr().String()
			if ha.bgCtx != nil {
				ha.bgWG.Add(1)
				go func(l net.Listener, tgt *atomic.Value) {
					defer ha.bgWG.Done()
					serveTCPForwarder(ha.bgCtx, l, tgt)
				}(ln, &fwd.tcpTarget)
			}
		}
		fwd.tcpTarget.Store(trimmedTCP)
		listenTCP = fwd.tcpEdgeAddr
	}
	ha.mu.Unlock()

	return ExecuteDualProtocolCutoverResp{
		HostID:              ha.HostID,
		EnvID:               req.EnvID,
		CandidateHTTPReady:  true,
		CandidateTCPReady:   true,
		Committed:           true,
		ActiveTCPTargetAddr: trimmedTCP,
		TCPEdgeListenAddr:   listenTCP,
		UpdatedAt:           time.Now().UTC(),
	}, nil
}
