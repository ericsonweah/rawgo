package agent

import (
	"context"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcPresentACMEChallenge(_ context.Context, req PresentACMEChallengeReq) (PresentACMEChallengeResp, error) {
	cType := strings.ToLower(strings.TrimSpace(req.ChallengeType))
	dom := strings.ToLower(strings.TrimSpace(req.Domain))
	switch cType {
	case acme.ChallengeHTTP01:
		tok := strings.TrimSpace(req.Token)
		if tok == "" || strings.TrimSpace(req.KeyAuth) == "" {
			return PresentACMEChallengeResp{}, rpc.NewError(rpc.CodeInvalidArgument, "http-01 requires token and key_auth")
		}
		ha.acmeChallenges.PresentHTTP01(tok, req.KeyAuth)
	case acme.ChallengeTLSALPN01:
		if dom == "" || strings.TrimSpace(req.KeyAuth) == "" {
			return PresentACMEChallengeResp{}, rpc.NewError(rpc.CodeInvalidArgument, "tls-alpn-01 requires domain and key_auth")
		}
		if strings.TrimSpace(req.CertPEM) != "" && strings.TrimSpace(req.KeyPEM) != "" {
			if err := ha.acmeChallenges.SetTLSALPN01CertPEM(dom, req.KeyAuth, []byte(req.CertPEM), []byte(req.KeyPEM)); err != nil {
				return PresentACMEChallengeResp{}, rpc.NewError(rpc.CodeInvalidArgument, err.Error())
			}
		} else {
			if err := ha.acmeChallenges.PresentTLSALPN01(dom, req.KeyAuth); err != nil {
				return PresentACMEChallengeResp{}, rpc.NewError(rpc.CodeInvalidArgument, err.Error())
			}
		}
	default:
		return PresentACMEChallengeResp{}, rpc.NewError(rpc.CodeInvalidArgument, "unsupported ACME challenge_type: "+req.ChallengeType)
	}
	return PresentACMEChallengeResp{
		ChallengeType: cType,
		Domain:        dom,
		HTTPAddr:      ha.HTTPAddr,
		HTTPSAddr:     ha.HTTPSAddr,
	}, nil
}

func (ha *HostAgent) rpcClearACMEChallenge(_ context.Context, req ClearACMEChallengeReq) (ClearACMEChallengeResp, error) {
	cType := strings.ToLower(strings.TrimSpace(req.ChallengeType))
	switch cType {
	case acme.ChallengeHTTP01:
		if tok := strings.TrimSpace(req.Token); tok != "" {
			ha.acmeChallenges.CleanUpHTTP01(tok)
		}
	case acme.ChallengeTLSALPN01:
		if dom := strings.ToLower(strings.TrimSpace(req.Domain)); dom != "" {
			ha.acmeChallenges.CleanUpTLSALPN01(dom)
		}
	}
	return ClearACMEChallengeResp{Cleaned: true}, nil
}

func (ha *HostAgent) routeHostsForEnv(envID, primaryDom string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(h string) {
		clean := strings.ToLower(strings.TrimSpace(h))
		if clean == "" {
			return
		}
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}

	ha.mu.Lock()
	es := ha.envStateLocked(envID, primaryDom)
	if ha.defaultHostEnvID == "" && (primaryDom != "" || es.Domain != "") {
		ha.defaultHostEnvID = envID
	}
	isDefault := ha.defaultHostEnvID == envID
	add(primaryDom)
	add(es.Domain)
	for _, alias := range es.DomainAliases {
		add(alias)
	}
	ha.mu.Unlock()

	if isDefault {
		add("localhost")
		add("127.0.0.1")
	}
	return out
}
