package jwt_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/jwt"
)

func TestRFC8693TokenExchangeDelegationChainAttenuationAndCLI(t *testing.T) {
	ctx := context.Background()
	k, err := jwt.GenerateKey("ed-main", jwt.EdDSA)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	ring, err := jwt.NewKeyRing(k)
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	mgr, err := jwt.NewManager(jwt.ManagerConfig{
		KeyRing:           ring,
		Issuer:            "https://id.rawgo.dev",
		Audience:          "api://edge",
		AccessTTL:         10 * time.Minute,
		AllowedAlgorithms: []jwt.Algorithm{jwt.EdDSA},
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Issue upstream user token with wildcard scope "orders:*" + "profile:read" and may_act restricted to "svc:gateway".
	userTok, _, err := mgr.IssueAccessToken("user:99", func(c *jwt.Claims) {
		c.Scopes = []string{"orders:*", "profile:read"}
		c.Roles = []string{"member"}
		c.TenantID = "t-acme"
		c.MayAct = &jwt.MayActClaim{Subject: "svc:gateway"}
	})
	if err != nil {
		t.Fatalf("IssueAccessToken user: %v", err)
	}

	gatewayTok, _, _ := mgr.IssueAccessToken("svc:gateway", nil)
	rogueTok, _, _ := mgr.IssueAccessToken("svc:rogue", nil)
	workerTok, _, _ := mgr.IssueAccessToken("svc:ledger-worker", nil)

	// 1. Unauthorized actor rejected by may_act.
	if _, err := mgr.ExchangeToken(ctx, jwt.TokenExchangeRequest{
		SubjectToken: userTok,
		ActorToken:   rogueTok,
	}); !errors.Is(err, jwt.ErrUnauthorizedActor) {
		t.Fatalf("expected ErrUnauthorizedActor for rogue actor, got %v", err)
	}

	// 2. Scope escalation rejected ("billing:write" not in ["orders:*", "profile:read"]).
	if _, err := mgr.ExchangeToken(ctx, jwt.TokenExchangeRequest{
		SubjectToken:    userTok,
		ActorToken:      gatewayTok,
		RequestedScopes: []string{"billing:write"},
	}); !errors.Is(err, jwt.ErrScopeEscalation) {
		t.Fatalf("expected ErrScopeEscalation, got %v", err)
	}

	// 3. Hop 1 exchange: narrows "orders:*" -> "orders:read", caps TTL at 10m ceiling even if 1h requested,
	// and authorizes next hop actor "svc:ledger-worker".
	hop1, err := mgr.ExchangeToken(ctx, jwt.TokenExchangeRequest{
		SubjectToken:       userTok,
		ActorToken:         gatewayTok,
		TargetAudience:     []string{"api://orders"},
		RequestedScopes:    []string{"orders:read"},
		RequestedTTL:       time.Hour, // must be clamped to userTok's 10m exp!
		AllowScopeWildcard: true,
		MayActForNext:      &jwt.MayActClaim{Subject: "svc:ledger-worker"},
	})
	if err != nil {
		t.Fatalf("Hop 1 ExchangeToken: %v", err)
	}
	if hop1.ExpiresIn != 600 || hop1.Scope != "orders:read" || hop1.Claims.Actor.Depth() != 1 {
		t.Fatalf("unexpected Hop 1 response: expires_in=%d scope=%q depth=%d", hop1.ExpiresIn, hop1.Scope, hop1.Claims.Actor.Depth())
	}

	// 4. Hop 2 exchange via HTTP RFC 8693 form-urlencoded handler -> nested act chain depth=2!
	// Note: hop1 audience is "api://orders", so create an orders-audience manager sharing ring.
	ordersMgr, _ := jwt.NewManager(jwt.ManagerConfig{
		KeyRing:           ring,
		Issuer:            "https://id.rawgo.dev",
		Audience:          "api://orders",
		AccessTTL:         5 * time.Minute,
		AllowedAlgorithms: []jwt.Algorithm{jwt.EdDSA},
		Now:               func() time.Time { return now },
	})
	exHandler := ordersMgr.TokenExchangeHandler(jwt.TokenExchangeOptions{
		MaxDelegationDepth: 2,
		AllowedAudiences:   []string{"api://storage"},
	})

	form := url.Values{
		"grant_type":         {jwt.GrantTypeTokenExchange},
		"subject_token":      {hop1.AccessToken},
		"subject_token_type": {jwt.TokenTypeAccessToken},
		"actor_token":        {workerTok},
		"audience":           {"api://storage"},
		"scope":              {"orders:read"},
	}
	reqHTTP := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	reqHTTP.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recHTTP := httptest.NewRecorder()
	exHandler.ServeHTTP(recHTTP, reqHTTP)
	if recHTTP.Code != http.StatusOK {
		t.Fatalf("HTTP TokenExchangeHandler status=%d body=%s", recHTTP.Code, recHTTP.Body.String())
	}
	var hop2 jwt.TokenExchangeResponse
	if err := json.Unmarshal(recHTTP.Body.Bytes(), &hop2); err != nil {
		t.Fatalf("decode hop2: %v", err)
	}

	unv, err := jwt.InspectUnverified[jwt.Claims](hop2.AccessToken)
	if err != nil {
		t.Fatalf("InspectUnverified hop2: %v", err)
	}
	c2 := unv.UnverifiedClaims()
	if c2.Subject != "user:99" || c2.Actor == nil || c2.Actor.Depth() != 2 || c2.Actor.Subject != "svc:ledger-worker" || c2.Actor.Actor.Subject != "svc:gateway" {
		t.Fatalf("unexpected nested act chain on hop2: %+v", c2.Actor)
	}

	// 5. Hop 3 exceeds MaxDelegationDepth=2 -> rejected with ErrMaxDelegationDepth!
	storageMgr, _ := jwt.NewManager(jwt.ManagerConfig{
		KeyRing:           ring,
		Issuer:            "https://id.rawgo.dev",
		Audience:          "api://storage",
		AllowedAlgorithms: []jwt.Algorithm{jwt.EdDSA},
		Now:               func() time.Time { return now },
	})
	if _, err := storageMgr.ExchangeToken(ctx, jwt.TokenExchangeRequest{
		SubjectToken: hop2.AccessToken,
		ActorSubject: "svc:leaf",
	}, jwt.TokenExchangeOptions{MaxDelegationDepth: 2}); !errors.Is(err, jwt.ErrMaxDelegationDepth) {
		t.Fatalf("expected ErrMaxDelegationDepth on hop3, got %v", err)
	}

	// 6. Exercise RunCLI subcommands: self-test, inspect, thumbprint, bench.
	var out, errBuf bytes.Buffer
	if code := jwt.RunCLI(ctx, []string{"self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI self-test exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true in self-test output: %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := jwt.RunCLI(ctx, []string{"inspect", "--token", hop2.AccessToken, "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI inspect exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"act_depth":2`) {
		t.Fatalf("expected act_depth:2 in inspect output: %s", out.String())
	}

	pubJWK, _ := k.PublicJWK()
	jwkBytes, _ := json.Marshal(pubJWK)
	out.Reset()
	errBuf.Reset()
	if code := jwt.RunCLI(ctx, []string{"thumbprint", "--jwk", string(jwkBytes), "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI thumbprint exit=%d stderr=%s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := jwt.RunCLI(ctx, []string{"bench", "--ops", "500", "--alg", "EdDSA", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI bench exit=%d stderr=%s", code, errBuf.String())
	}
}
