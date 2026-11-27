package agent

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func normalizeAgentLookupHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	if hostOnly, _, err := net.SplitHostPort(h); err == nil {
		h = hostOnly
	}
	return strings.Trim(h, "[]")
}

func (ha *HostAgent) resolveEffectiveFlagPubKey(bundle feature.FlagBundle) (ed25519.PublicKey, error) {
	if len(ha.trustedPub) == ed25519.PublicKeySize {
		return ha.trustedPub, nil
	}
	pubBytes, err := hex.DecodeString(strings.TrimSpace(bundle.PublicKeyHex))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return nil, feature.ErrInvalidFlagBundleSignature
	}
	return ed25519.PublicKey(pubBytes), nil
}

func (ha *HostAgent) rpcSyncFeatureFlagBundle(_ context.Context, req SyncFeatureFlagBundleReq) (SyncFeatureFlagBundleResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return SyncFeatureFlagBundleResp{}, err
	}
	pub, err := ha.resolveEffectiveFlagPubKey(req.Bundle)
	if err != nil {
		return SyncFeatureFlagBundleResp{}, rpc.WrapError(rpc.CodePermissionDenied, "invalid flag bundle public key", err)
	}

	ha.flagMu.Lock()
	if ha.flagEngines == nil {
		ha.flagEngines = make(map[string]*feature.Engine)
	}
	if ha.flagDomainEnv == nil {
		ha.flagDomainEnv = make(map[string]string)
	}
	if ha.flagBundles == nil {
		ha.flagBundles = make(map[string]SyncFeatureFlagBundleReq)
	}
	eng := ha.flagEngines[req.EnvID]
	if eng == nil {
		eng = feature.NewMemory()
		ha.flagEngines[req.EnvID] = eng
	}
	var prevRev uint64
	if prev, ok := ha.flagBundles[req.EnvID]; ok {
		prevRev = prev.Bundle.Revision
	}
	if err := eng.ApplySignedBundle(req.Bundle, pub, prevRev); err != nil {
		ha.flagMu.Unlock()
		return SyncFeatureFlagBundleResp{}, rpc.WrapError(rpc.CodePermissionDenied, "flag bundle signature or revision rejected", err)
	}

	var domains []string
	for _, d := range req.Domains {
		if nd := normalizeAgentLookupHost(d); nd != "" {
			domains = append(domains, nd)
			ha.flagDomainEnv[nd] = req.EnvID
		}
	}
	for _, h := range ha.routeHostsForEnv(req.EnvID, "") {
		if nh := normalizeAgentLookupHost(h); nh != "" {
			domains = append(domains, nh)
			ha.flagDomainEnv[nh] = req.EnvID
		}
	}
	req.Domains = domains
	ha.flagBundles[req.EnvID] = req
	raw, _ := json.MarshalIndent(ha.flagBundles, "", "  ")
	_ = os.WriteFile(filepath.Join(ha.HostDir, "feature_flags.json"), raw, 0o600)
	ha.flagMu.Unlock()

	return SyncFeatureFlagBundleResp{
		EnvID:     req.EnvID,
		Revision:  req.Bundle.Revision,
		FlagCount: len(req.Bundle.Flags),
	}, nil
}

func (ha *HostAgent) loadPersistedFeatureFlags() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "feature_flags.json"))
	if err != nil {
		return
	}
	var saved map[string]SyncFeatureFlagBundleReq
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	ha.flagMu.Lock()
	defer ha.flagMu.Unlock()
	if ha.flagEngines == nil {
		ha.flagEngines = make(map[string]*feature.Engine)
	}
	if ha.flagDomainEnv == nil {
		ha.flagDomainEnv = make(map[string]string)
	}
	ha.flagBundles = saved
	for envID, req := range saved {
		pub, pErr := ha.resolveEffectiveFlagPubKey(req.Bundle)
		if pErr != nil {
			continue
		}
		eng := feature.NewMemory()
		if eng.ApplySignedBundle(req.Bundle, pub, 0) == nil {
			ha.flagEngines[envID] = eng
			for _, d := range req.Domains {
				if nd := normalizeAgentLookupHost(d); nd != "" {
					ha.flagDomainEnv[nd] = envID
				}
			}
		}
	}
}

type persistedHostDrain struct {
	Cordoned bool   `json:"cordoned"`
	Reason   string `json:"reason,omitempty"`
}

func (ha *HostAgent) rpcSetHostDrainState(ctx context.Context, req SetHostDrainStateReq) (SetHostDrainStateResp, error) {
	now := time.Now().UTC()
	if req.Cordoned {
		ha.DrainCoord.Cordon(ha.HostID, req.Reason, now)
	} else {
		ha.DrainCoord.Uncordon(ha.HostID, now)
	}
	raw, _ := json.MarshalIndent(persistedHostDrain{
		Cordoned: req.Cordoned,
		Reason:   strings.TrimSpace(req.Reason),
	}, "", "  ")
	_ = os.WriteFile(filepath.Join(ha.HostDir, "host_drain.json"), raw, 0o600)

	if req.Cordoned && req.WaitDrainMS > 0 {
		deadline := time.Now().Add(min(time.Duration(req.WaitDrainMS)*time.Millisecond, 15*time.Second))
		for time.Now().Before(deadline) {
			if ha.inFlightEdge.Load() == 0 {
				break
			}
			select {
			case <-ctx.Done():
				break
			case <-time.After(15 * time.Millisecond):
			}
		}
	}

	st := ha.DrainCoord.InspectNode(ha.HostID, time.Now().UTC())
	inFlight := ha.inFlightEdge.Load()
	return SetHostDrainStateResp{
		HostID:         ha.HostID,
		Cordoned:       st.Cordoned,
		CordonedReason: st.CordonedReason,
		ActiveInFlight: inFlight,
		Drained:        st.Cordoned && inFlight == 0,
	}, nil
}

func (ha *HostAgent) loadPersistedHostDrain() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "host_drain.json"))
	if err != nil {
		return
	}
	var saved persistedHostDrain
	if json.Unmarshal(raw, &saved) == nil && saved.Cordoned {
		ha.DrainCoord.Cordon(ha.HostID, saved.Reason, time.Now().UTC())
	}
}

func (ha *HostAgent) resolveFlagEnvByHost(hostHeader string) string {
	nh := normalizeAgentLookupHost(hostHeader)
	ha.flagMu.RLock()
	envID := ha.flagDomainEnv[nh]
	if envID == "" && len(ha.flagEngines) == 1 {
		for k := range ha.flagEngines {
			envID = k
		}
	}
	ha.flagMu.RUnlock()
	if envID != "" {
		return envID
	}
	ha.mu.Lock()
	defer ha.mu.Unlock()
	for id, st := range ha.envs {
		if normalizeAgentLookupHost(st.Domain) == nh {
			return id
		}
	}
	return ha.defaultHostEnvID
}

func (ha *HostAgent) wrapHostEdgeDrainAndFlags(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_rawxforge/healthz":
			st := ha.DrainCoord.InspectNode(ha.HostID, time.Now().UTC())
			inFlight := ha.inFlightEdge.Load()
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			if st.Cordoned {
				w.Header().Set("X-RawGo-Host-Drain", "draining")
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":               false,
					"host_id":          ha.HostID,
					"cordoned":         true,
					"reason":           st.CordonedReason,
					"active_in_flight": inFlight,
				})
				return
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":               true,
				"host_id":          ha.HostID,
				"cordoned":         false,
				"active_in_flight": inFlight,
			})
			return

		case "/_rawxforge/egress/check":
			q := r.URL.Query()
			scope := strings.TrimSpace(q.Get("env_id"))
			if scope == "" {
				scope = strings.TrimSpace(q.Get("scope"))
			}
			if scope == "" {
				scope = ha.resolveFlagEnvByHost(r.Host)
			}
			target := strings.TrimSpace(q.Get("target"))
			resolveDNS := q.Get("resolve_dns") == "true" || q.Get("resolve_dns") == "1"
			dec := ha.EgressRegistry.EvaluateDestination(r.Context(), scope, target, resolveDNS)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			if !dec.Allowed {
				w.WriteHeader(http.StatusForbidden)
			} else {
				w.WriteHeader(http.StatusOK)
			}
			_ = json.NewEncoder(w).Encode(dec)
			return

		case "/_rawxforge/crdt/state":
			q := r.URL.Query()
			envID := strings.TrimSpace(q.Get("env_id"))
			if envID == "" {
				envID = ha.resolveFlagEnvByHost(r.Host)
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			rep, err := ha.CRDTMesh.Status(envID)
			if err != nil {
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"mesh_id":   envID,
					"host_id":   ha.HostID,
					"converged": true,
					"replicas":  []any{},
				})
				return
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(rep)
			return

		case "/_rawxforge/flags/evaluate":
			q := r.URL.Query()
			envID := strings.TrimSpace(q.Get("env_id"))
			if envID == "" {
				envID = ha.resolveFlagEnvByHost(r.Host)
			}
			subj := strings.TrimSpace(q.Get("subject"))
			if subj == "" {
				subj = "anonymous"
			}
			attrs := make(map[string]string)
			for k, vals := range q {
				if k == "env_id" || k == "subject" || k == "keys" || len(vals) == 0 {
					continue
				}
				attrs[k] = vals[0]
			}
			var keys []string
			if rawKeys := strings.TrimSpace(q.Get("keys")); rawKeys != "" {
				for _, part := range strings.Split(rawKeys, ",") {
					if clean := strings.TrimSpace(part); clean != "" {
						keys = append(keys, clean)
					}
				}
			}

			ha.flagMu.RLock()
			eng := ha.flagEngines[envID]
			var rev uint64
			if b, ok := ha.flagBundles[envID]; ok {
				rev = b.Bundle.Revision
			}
			ha.flagMu.RUnlock()

			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			if eng == nil {
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"env_id":      envID,
					"revision":    0,
					"evaluations": []feature.EvaluationResult{},
				})
				return
			}
			evals := eng.EvaluateBatch(keys, feature.EvalContext{
				SubjectKey: subj,
				Attributes: attrs,
				Now:        time.Now().UTC(),
			})
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"env_id":      envID,
				"revision":    rev,
				"evaluations": evals,
			})
			return
		}

		ha.inFlightEdge.Add(1)
		defer ha.inFlightEdge.Add(-1)

		if st := ha.DrainCoord.InspectNode(ha.HostID, time.Now().UTC()); st.Cordoned {
			w.Header().Set("X-RawGo-Host-Drain", "draining")
			w.Header().Set("Connection", "close")
		}
		if rep := ha.activeReplicaCountForHost(r.Host); rep > 0 {
			w.Header().Set("X-RawGo-Replica-Count", strconv.Itoa(rep))
		}
		next.ServeHTTP(w, r)
	})
}
