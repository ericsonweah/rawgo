package iam

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestOpenIDFederationTrustChainConstraintsAndMixedEdDSAES256(t *testing.T) {
	now := time.Date(2026, 11, 16, 4, 0, 0, 0, time.UTC)

	// Trust Anchor uses ECDSA P-256 (ES256)
	taPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa P-256 keygen: %v", err)
	}
	taJWK, err := NewFederationJWKFromECDSAP256("ta-es256-1", &taPriv.PublicKey)
	if err != nil {
		t.Fatalf("NewFederationJWKFromECDSAP256: %v", err)
	}
	pinnedAnchorJWKS := FederationJWKS{Keys: []FederationJWK{taJWK}}

	// Intermediate Authority uses Ed25519 (EdDSA)
	iaPub, iaPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519 keygen: %v", err)
	}
	iaJWK, err := NewFederationJWKFromEd25519("ia-ed25519-1", iaPub)
	if err != nil {
		t.Fatalf("NewFederationJWKFromEd25519: %v", err)
	}

	// Leaf Relying Party uses ECDSA P-256 (ES256)
	rpPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("rp ecdsa keygen: %v", err)
	}
	rpJWK, err := NewFederationJWKFromPublicKey("rp-es256-1", &rpPriv.PublicKey)
	if err != nil {
		t.Fatalf("NewFederationJWKFromPublicKey: %v", err)
	}

	// Trust Mark Issuer (delegated by Trust Anchor)
	tmPub, tmPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("tm ed25519 keygen: %v", err)
	}
	tmJWK, _ := NewFederationJWKFromEd25519("tmi-ed-1", tmPub)

	taID := "https://ta.federation.example.org"
	iaID := "https://ia.federation.example.org"
	rpID := "https://portal.uni.edu"
	tmIssuerID := "https://accreditor.federation.example.org"
	tmID := "https://ta.federation.example.org/trust-marks/academic-sp"

	// Issue a valid TrustMark for the RP
	tmJWT, err := IssueTrustMark(TrustMarkClaims{
		TrustMarkID: tmID,
		Iss:         tmIssuerID,
		Sub:         rpID,
		Iat:         now.Add(-10 * time.Minute).Unix(),
		Exp:         now.Add(2 * time.Hour).Unix(),
	}, "tmi-ed-1", tmPriv)
	if err != nil {
		t.Fatalf("IssueTrustMark: %v", err)
	}

	// 1. Self-signed Trust Anchor Configuration
	taConfigClaims := EntityStatementClaims{
		Iss:  taID,
		Sub:  taID,
		Iat:  now.Add(-1 * time.Hour).Unix(),
		Exp:  now.Add(24 * time.Hour).Unix(),
		JWKS: pinnedAnchorJWKS,
		TrustMarkIssuers: map[string][]string{
			tmID: {tmIssuerID},
		},
	}
	taConfigJWT, err := SignEntityStatement(taConfigClaims, "ta-es256-1", taPriv)
	if err != nil {
		t.Fatalf("SignEntityStatement(TA): %v", err)
	}

	// Verify TrustMark directly against TrustAnchor delegation
	verifiedTM, err := VerifyTrustMark(tmJWT, FederationJWKS{Keys: []FederationJWK{tmJWK}}, &taConfigClaims, now)
	if err != nil || verifiedTM.EffectiveID() != tmID {
		t.Fatalf("VerifyTrustMark failed: %+v (err=%v)", verifiedTM, err)
	}

	// 2. Subordinate Statement from TA -> IA (with max_path_length=0, naming_constraints, allowed_entity_types, and superior policy)
	subTAToIAClaims := EntityStatementClaims{
		Iss:  taID,
		Sub:  iaID,
		Iat:  now.Add(-30 * time.Minute).Unix(),
		Exp:  now.Add(12 * time.Hour).Unix(),
		JWKS: FederationJWKS{Keys: []FederationJWK{iaJWK}},
		Constraints: &FederationConstraints{
			MaxPathLength: IntPtr(0), // IA may certify Leaf entities directly, no further intermediates
			NamingConstraints: &NamingConstraints{
				Permitted: []string{".edu"},
				Excluded:  []string{"suspended.uni.edu"},
			},
			AllowedEntityTypes: []string{"openid_relying_party"},
		},
		MetadataPolicy: MetadataPolicy{
			"openid_relying_party": {
				"grant_types": {
					Default:    []any{"authorization_code"},
					SubsetOf:   []any{"authorization_code", "refresh_token"},
					SupersetOf: []any{"authorization_code"},
					Essential:  BoolPtr(true),
				},
				"token_endpoint_auth_method": {
					OneOf:     []any{"private_key_jwt", "self_signed_tls_client_auth"},
					Essential: BoolPtr(true),
				},
				"contacts": {
					Add: []any{"fed-sec@ta.federation.example.org"},
				},
				"application_type": {
					Value: "web",
				},
			},
		},
	}
	subTAToIAJWT, err := SignEntityStatement(subTAToIAClaims, "ta-es256-1", taPriv)
	if err != nil {
		t.Fatalf("SignEntityStatement(TA->IA): %v", err)
	}

	// 3. Subordinate Statement from IA -> Leaf RP (tightens one_of & adds IA contact)
	subIAToRPClaims := EntityStatementClaims{
		Iss:  iaID,
		Sub:  rpID,
		Iat:  now.Add(-15 * time.Minute).Unix(),
		Exp:  now.Add(6 * time.Hour).Unix(),
		JWKS: FederationJWKS{Keys: []FederationJWK{rpJWK}},
		MetadataPolicy: MetadataPolicy{
			"openid_relying_party": {
				"token_endpoint_auth_method": {
					OneOf: []any{"private_key_jwt"},
				},
				"contacts": {
					Add: []any{"noc@ia.federation.example.org"},
				},
			},
		},
	}
	subIAToRPJWT, err := SignEntityStatement(subIAToRPClaims, "ia-ed25519-1", iaPriv)
	if err != nil {
		t.Fatalf("SignEntityStatement(IA->RP): %v", err)
	}

	// 4. Self-signed Leaf RP Configuration
	leafConfigClaims := EntityStatementClaims{
		Iss:            rpID,
		Sub:            rpID,
		Iat:            now.Add(-5 * time.Minute).Unix(),
		Exp:            now.Add(2 * time.Hour).Unix(),
		JWKS:           FederationJWKS{Keys: []FederationJWK{rpJWK}},
		AuthorityHints: []string{iaID},
		TrustMarks: []TrustMarkAttachment{
			{TrustMarkID: tmID, TrustMark: tmJWT},
		},
		Metadata: map[string]map[string]any{
			"openid_relying_party": {
				"redirect_uris":              []any{"https://portal.uni.edu/oidc/callback"},
				"token_endpoint_auth_method": "private_key_jwt",
				"contacts":                   []any{"admin@portal.uni.edu"},
				"application_type":           "native", // overridden to "web" by TA's `value` operator!
			},
		},
	}
	leafConfigJWT, err := SignEntityStatement(leafConfigClaims, "rp-es256-1", rpPriv)
	if err != nil {
		t.Fatalf("SignEntityStatement(Leaf): %v", err)
	}

	// Verify complete 4-statement Trust Chain!
	chain := []string{leafConfigJWT, subIAToRPJWT, subTAToIAJWT, taConfigJWT}
	verified, err := VerifyTrustChain(chain, taID, pinnedAnchorJWKS, now)
	if err != nil {
		t.Fatalf("VerifyTrustChain failed: %v", err)
	}
	if verified.Subject != rpID || verified.TrustAnchor != taID {
		t.Fatalf("unexpected verified chain endpoints: %+v", verified)
	}
	rpMeta := verified.ResolvedMetadata["openid_relying_party"]
	if rpMeta["application_type"] != "web" {
		t.Fatalf("expected value operator to force application_type=web, got %v", rpMeta["application_type"])
	}
	grantTypes, _ := toAnySlice(rpMeta["grant_types"])
	if len(grantTypes) != 1 || grantTypes[0] != "authorization_code" {
		t.Fatalf("expected default grant_types=[authorization_code], got %v", rpMeta["grant_types"])
	}
	contacts, _ := toAnySlice(rpMeta["contacts"])
	if len(contacts) != 3 {
		t.Fatalf("expected 3 merged contacts (leaf + TA add + IA add), got %v", contacts)
	}

	// Negative Case A: Expired statement -> ErrFederationStatementExpired
	if _, err := VerifyTrustChain(chain, taID, pinnedAnchorJWKS, now.Add(3*time.Hour)); !errors.Is(err, ErrFederationStatementExpired) {
		t.Fatalf("expected ErrFederationStatementExpired, got %v", err)
	}

	// Negative Case B: Naming constraint violation (Excluded subdomain `suspended.uni.edu` and outside Permitted `evil.com`)
	for _, badLeafID := range []string{"https://app.suspended.uni.edu", "https://portal.evil.com"} {
		badLeaf := leafConfigClaims
		badLeaf.Iss = badLeafID
		badLeaf.Sub = badLeafID
		badLeaf.TrustMarks = nil
		badLeafJWT, _ := SignEntityStatement(badLeaf, "rp-es256-1", rpPriv)

		badSubIA := subIAToRPClaims
		badSubIA.Sub = badLeafID
		badSubIAJWT, _ := SignEntityStatement(badSubIA, "ia-ed25519-1", iaPriv)

		_, err := VerifyTrustChain([]string{badLeafJWT, badSubIAJWT, subTAToIAJWT, taConfigJWT}, taID, pinnedAnchorJWKS, now)
		if !errors.Is(err, ErrFederationNamingViolation) {
			t.Fatalf("expected ErrFederationNamingViolation for %q, got %v", badLeafID, err)
		}
	}

	// Negative Case C: max_path_length exceeded (adding a second intermediate IA2 below IA when MaxPathLength=0)
	ia2Pub, ia2Priv, _ := ed25519.GenerateKey(rand.Reader)
	ia2JWK, _ := NewFederationJWKFromEd25519("ia2-ed-1", ia2Pub)
	ia2ID := "https://ia2.uni.edu"

	subIAToIA2, _ := SignEntityStatement(EntityStatementClaims{
		Iss:  iaID,
		Sub:  ia2ID,
		Iat:  now.Add(-15 * time.Minute).Unix(),
		Exp:  now.Add(6 * time.Hour).Unix(),
		JWKS: FederationJWKS{Keys: []FederationJWK{ia2JWK}},
	}, "ia-ed25519-1", iaPriv)
	subIA2ToRP, _ := SignEntityStatement(EntityStatementClaims{
		Iss:  ia2ID,
		Sub:  rpID,
		Iat:  now.Add(-10 * time.Minute).Unix(),
		Exp:  now.Add(6 * time.Hour).Unix(),
		JWKS: FederationJWKS{Keys: []FederationJWK{rpJWK}},
	}, "ia2-ed-1", ia2Priv)

	_, err = VerifyTrustChain([]string{leafConfigJWT, subIA2ToRP, subIAToIA2, subTAToIAJWT, taConfigJWT}, taID, pinnedAnchorJWKS, now)
	if !errors.Is(err, ErrFederationPathLengthExceeded) {
		t.Fatalf("expected ErrFederationPathLengthExceeded, got %v", err)
	}

	// Negative Case D: Disallowed entity type (`openid_provider` when only `openid_relying_party` allowed)
	opLeaf := leafConfigClaims
	opLeaf.Metadata = map[string]map[string]any{
		"openid_provider": {"issuer": rpID},
	}
	opLeafJWT, _ := SignEntityStatement(opLeaf, "rp-es256-1", rpPriv)
	_, err = VerifyTrustChain([]string{opLeafJWT, subIAToRPJWT, subTAToIAJWT, taConfigJWT}, taID, pinnedAnchorJWKS, now)
	if !errors.Is(err, ErrFederationEntityTypeDisallowed) {
		t.Fatalf("expected ErrFederationEntityTypeDisallowed, got %v", err)
	}

	// Negative Case E: Trust chain cycle/loop detection -> ErrFederationCycleDetected
	subRPToIA, _ := SignEntityStatement(EntityStatementClaims{
		Iss:  rpID,
		Sub:  iaID,
		Iat:  now.Add(-10 * time.Minute).Unix(),
		Exp:  now.Add(6 * time.Hour).Unix(),
		JWKS: FederationJWKS{Keys: []FederationJWK{iaJWK}},
	}, "rp-es256-1", rpPriv)
	subTAToRP, _ := SignEntityStatement(EntityStatementClaims{
		Iss:  taID,
		Sub:  rpID,
		Iat:  now.Add(-20 * time.Minute).Unix(),
		Exp:  now.Add(6 * time.Hour).Unix(),
		JWKS: FederationJWKS{Keys: []FederationJWK{rpJWK}},
	}, "ta-es256-1", taPriv)
	if _, err := VerifyTrustChain([]string{leafConfigJWT, subIAToRPJWT, subRPToIA, subTAToRP, taConfigJWT}, taID, pinnedAnchorJWKS, now); !errors.Is(err, ErrFederationCycleDetected) {
		t.Fatalf("expected ErrFederationCycleDetected on cyclic chain, got %v", err)
	}

	// Negative Case F: Unauthorized TrustMark issuer rejected
	roguePub, roguePriv, _ := ed25519.GenerateKey(rand.Reader)
	rogueJWK, _ := NewFederationJWKFromEd25519("rogue-1", roguePub)
	rogueTM, _ := IssueTrustMark(TrustMarkClaims{
		TrustMarkID: tmID,
		Iss:         "https://rogue.example.org",
		Sub:         rpID,
		Iat:         now.Add(-1 * time.Minute).Unix(),
		Exp:         now.Add(1 * time.Hour).Unix(),
	}, "rogue-1", roguePriv)
	if _, err := VerifyTrustMark(rogueTM, FederationJWKS{Keys: []FederationJWK{rogueJWK}}, &taConfigClaims, now); !errors.Is(err, ErrTrustMarkUnauthorizedIssuer) {
		t.Fatalf("expected ErrTrustMarkUnauthorizedIssuer, got %v", err)
	}
}

func TestMetadataPolicySevenOperatorsConflictsAndViolations(t *testing.T) {
	// 1. Superior vs Subordinate Policy Conflict checks (`ErrMetadataPolicyConflict`)
	conflictCases := []struct {
		name string
		sup  MetadataPolicy
		sub  MetadataPolicy
	}{
		{
			name: "conflicting_value",
			sup:  MetadataPolicy{"openid_relying_party": {"application_type": {Value: "web"}}},
			sub:  MetadataPolicy{"openid_relying_party": {"application_type": {Value: "native"}}},
		},
		{
			name: "disjoint_one_of",
			sup:  MetadataPolicy{"openid_relying_party": {"id_token_signed_response_alg": {OneOf: []any{"ES256", "EdDSA"}}}},
			sub:  MetadataPolicy{"openid_relying_party": {"id_token_signed_response_alg": {OneOf: []any{"RS256"}}}},
		},
		{
			name: "disjoint_subset_of",
			sup:  MetadataPolicy{"openid_relying_party": {"grant_types": {SubsetOf: []any{"authorization_code"}}}},
			sub:  MetadataPolicy{"openid_relying_party": {"grant_types": {SubsetOf: []any{"implicit"}}}},
		},
		{
			name: "superset_of_exceeds_subset_of",
			sup:  MetadataPolicy{"openid_relying_party": {"scopes": {SubsetOf: []any{"openid", "email"}}}},
			sub:  MetadataPolicy{"openid_relying_party": {"scopes": {SupersetOf: []any{"openid", "offline_access"}}}},
		},
		{
			name: "downgrade_essential_true_to_false",
			sup:  MetadataPolicy{"openid_relying_party": {"jwks_uri": {Essential: BoolPtr(true)}}},
			sub:  MetadataPolicy{"openid_relying_party": {"jwks_uri": {Essential: BoolPtr(false)}}},
		},
		{
			name: "conflicting_default",
			sup:  MetadataPolicy{"oauth_client": {"subject_type": {Default: "pairwise"}}},
			sub:  MetadataPolicy{"oauth_client": {"subject_type": {Default: "public"}}},
		},
	}

	for _, tc := range conflictCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CombineMetadataPolicies(tc.sup, tc.sub)
			if !errors.Is(err, ErrMetadataPolicyConflict) {
				t.Fatalf("%s: expected ErrMetadataPolicyConflict, got %v", tc.name, err)
			}
		})
	}

	// 2. Non-compliant Leaf Metadata checks (`ErrMetadataPolicyViolation`)
	combined, err := CombineMetadataPolicies(
		MetadataPolicy{
			"openid_provider": {
				"id_token_signing_alg_values_supported": {
					SubsetOf:   []any{"ES256", "EdDSA", "PS256"},
					SupersetOf: []any{"ES256"},
					Essential:  BoolPtr(true),
				},
				"subject_types_supported": {
					Add:        []any{"pairwise"},
					SupersetOf: []any{"pairwise", "public"},
				},
				"issuer": {
					Essential: BoolPtr(true),
				},
				"userinfo_signing_alg": {
					OneOf:   []any{"ES256", "EdDSA"},
					Default: "EdDSA",
				},
			},
		},
		MetadataPolicy{
			"openid_provider": {
				"id_token_signing_alg_values_supported": {
					SupersetOf: []any{"EdDSA"},
				},
			},
		},
	)
	if err != nil {
		t.Fatalf("CombineMetadataPolicies valid merge failed: %v", err)
	}

	// Missing essential `issuer`
	_, err = ApplyMetadataPolicy(combined, map[string]map[string]any{
		"openid_provider": {
			"id_token_signing_alg_values_supported": []any{"ES256", "EdDSA"},
			"subject_types_supported":               []any{"public"},
		},
	})
	if !errors.Is(err, ErrMetadataPolicyViolation) {
		t.Fatalf("expected ErrMetadataPolicyViolation for missing essential issuer, got %v", err)
	}

	// Violating subset_of (`RS256` not allowed)
	_, err = ApplyMetadataPolicy(combined, map[string]map[string]any{
		"openid_provider": {
			"issuer":                                "https://op.example.org",
			"id_token_signing_alg_values_supported": []any{"ES256", "EdDSA", "RS256"},
			"subject_types_supported":               []any{"public"},
		},
	})
	if !errors.Is(err, ErrMetadataPolicyViolation) {
		t.Fatalf("expected ErrMetadataPolicyViolation for subset_of violation, got %v", err)
	}

	// Violating superset_of (missing `EdDSA`)
	_, err = ApplyMetadataPolicy(combined, map[string]map[string]any{
		"openid_provider": {
			"issuer":                                "https://op.example.org",
			"id_token_signing_alg_values_supported": []any{"ES256"},
			"subject_types_supported":               []any{"public"},
		},
	})
	if !errors.Is(err, ErrMetadataPolicyViolation) {
		t.Fatalf("expected ErrMetadataPolicyViolation for superset_of violation, got %v", err)
	}

	// Violating one_of (`HS256`)
	_, err = ApplyMetadataPolicy(combined, map[string]map[string]any{
		"openid_provider": {
			"issuer":                                "https://op.example.org",
			"id_token_signing_alg_values_supported": []any{"ES256", "EdDSA"},
			"subject_types_supported":               []any{"public"},
			"userinfo_signing_alg":                  "HS256",
		},
	})
	if !errors.Is(err, ErrMetadataPolicyViolation) {
		t.Fatalf("expected ErrMetadataPolicyViolation for one_of violation, got %v", err)
	}

	// Compliant metadata passes and applies `add` + `default`!
	resolved, err := ApplyMetadataPolicy(combined, map[string]map[string]any{
		"openid_provider": {
			"issuer":                                "https://op.example.org",
			"id_token_signing_alg_values_supported": []any{"ES256", "EdDSA"},
			"subject_types_supported":               []any{"public"}, // `add` supplies "pairwise", satisfying superset_of!
		},
	})
	if err != nil {
		t.Fatalf("ApplyMetadataPolicy compliant metadata failed: %v", err)
	}
	if resolved["openid_provider"]["userinfo_signing_alg"] != "EdDSA" {
		t.Fatalf("expected default userinfo_signing_alg=EdDSA, got %v", resolved["openid_provider"]["userinfo_signing_alg"])
	}
}

func TestFederationAuthorityServerHTTPEndpoints(t *testing.T) {
	now := time.Date(2026, 11, 16, 4, 0, 0, 0, time.UTC)
	taPub, taPriv, _ := ed25519.GenerateKey(rand.Reader)
	taJWK, _ := NewFederationJWKFromEd25519("ta-key-1", taPub)
	taJWKS := FederationJWKS{Keys: []FederationJWK{taJWK}}

	rpPub, rpPriv, _ := ed25519.GenerateKey(rand.Reader)
	rpJWK, _ := NewFederationJWKFromEd25519("rp-key-1", rpPub)

	taID := "https://ta.rawgo.internal"
	rpID := "https://rp.rawgo.internal"
	tmID := "https://ta.rawgo.internal/marks/verified-rp"

	authSrv, err := NewFederationAuthorityServer(taID, "ta-key-1", taPriv, taJWK, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewFederationAuthorityServer: %v", err)
	}

	tmJWT, err := authSrv.IssueAndRecordTrustMark(TrustMarkClaims{
		TrustMarkID: tmID,
		Sub:         rpID,
		Iat:         now.Add(-5 * time.Minute).Unix(),
		Exp:         now.Add(2 * time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("IssueAndRecordTrustMark: %v", err)
	}

	leafJWT, err := SignEntityStatement(EntityStatementClaims{
		Iss:            rpID,
		Sub:            rpID,
		Iat:            now.Add(-5 * time.Minute).Unix(),
		Exp:            now.Add(2 * time.Hour).Unix(),
		JWKS:           FederationJWKS{Keys: []FederationJWK{rpJWK}},
		AuthorityHints: []string{taID},
		Metadata: map[string]map[string]any{
			"openid_relying_party": {
				"redirect_uris": []any{"https://rp.rawgo.internal/cb"},
			},
		},
	}, "rp-key-1", rpPriv)
	if err != nil {
		t.Fatalf("SignEntityStatement(leaf): %v", err)
	}

	_, err = authSrv.RegisterSubordinate(EntityStatementClaims{
		Sub:  rpID,
		Iat:  now.Add(-5 * time.Minute).Unix(),
		Exp:  now.Add(4 * time.Hour).Unix(),
		JWKS: FederationJWKS{Keys: []FederationJWK{rpJWK}},
		MetadataPolicy: MetadataPolicy{
			"openid_relying_party": {
				"application_type": {Value: "web"},
			},
		},
	}, []string{"openid_relying_party"}, []string{tmID}, leafJWT)
	if err != nil {
		t.Fatalf("RegisterSubordinate: %v", err)
	}

	ts := httptest.NewServer(authSrv.Handler())
	defer ts.Close()

	// 1. GET /.well-known/openid-federation
	wkResp, err := http.Get(ts.URL + "/.well-known/openid-federation")
	if err != nil {
		t.Fatalf("GET well-known: %v", err)
	}
	defer wkResp.Body.Close()
	if wkResp.StatusCode != http.StatusOK || wkResp.Header.Get("Content-Type") != MediaTypeEntityStatement {
		t.Fatalf("unexpected well-known response: status=%d ct=%q", wkResp.StatusCode, wkResp.Header.Get("Content-Type"))
	}
	wkBody, _ := io.ReadAll(wkResp.Body)
	wkClaims, err := ParseAndVerifyEntityStatement(string(wkBody), taJWKS, now)
	if err != nil || wkClaims.Iss != taID {
		t.Fatalf("ParseAndVerifyEntityStatement(well-known): %+v (err=%v)", wkClaims, err)
	}

	// 2. GET /federation/fetch
	fetchResp, err := http.Get(ts.URL + "/federation/fetch?sub=" + url.QueryEscape(rpID))
	if err != nil {
		t.Fatalf("GET /federation/fetch: %v", err)
	}
	defer fetchResp.Body.Close()
	fetchBody, _ := io.ReadAll(fetchResp.Body)
	fetchClaims, err := ParseAndVerifyEntityStatement(string(fetchBody), taJWKS, now)
	if err != nil || fetchClaims.Sub != rpID {
		t.Fatalf("ParseAndVerifyEntityStatement(fetch): %+v (err=%v)", fetchClaims, err)
	}

	// 3. GET /federation/list
	listResp, err := http.Get(ts.URL + "/federation/list?entity_type=openid_relying_party&trust_mark_id=" + url.QueryEscape(tmID))
	if err != nil {
		t.Fatalf("GET /federation/list: %v", err)
	}
	defer listResp.Body.Close()
	var entities []string
	if err := json.NewDecoder(listResp.Body).Decode(&entities); err != nil || !slices.Equal(entities, []string{rpID}) {
		t.Fatalf("unexpected /federation/list result: %v (err=%v)", entities, err)
	}

	// 4. GET /federation/resolve
	resResp, err := http.Get(ts.URL + "/federation/resolve?sub=" + url.QueryEscape(rpID) + "&anchor=" + url.QueryEscape(taID))
	if err != nil {
		t.Fatalf("GET /federation/resolve: %v", err)
	}
	defer resResp.Body.Close()
	if resResp.StatusCode != http.StatusOK || resResp.Header.Get("Content-Type") != MediaTypeResolveResponse {
		t.Fatalf("unexpected /federation/resolve status=%d ct=%q", resResp.StatusCode, resResp.Header.Get("Content-Type"))
	}
	resJWT, _ := io.ReadAll(resResp.Body)
	resClaims, err := ParseAndVerifyResolveResponse(string(resJWT), taJWKS, now)
	if err != nil || resClaims.Sub != rpID || resClaims.Metadata["openid_relying_party"]["application_type"] != "web" {
		t.Fatalf("unexpected resolve claims: %+v (err=%v)", resClaims, err)
	}

	// 5. GET /federation/trust_mark_status (active -> revoked)
	tmResp1, err := http.Get(ts.URL + "/federation/trust_mark_status?trust_mark=" + url.QueryEscape(tmJWT))
	if err != nil {
		t.Fatalf("GET /federation/trust_mark_status: %v", err)
	}
	defer tmResp1.Body.Close()
	var tmStatus1 map[string]any
	_ = json.NewDecoder(tmResp1.Body).Decode(&tmStatus1)
	if tmStatus1["active"] != true {
		t.Fatalf("expected active=true before revocation, got %v", tmStatus1)
	}

	authSrv.RevokeTrustMark(rpID, tmID)
	tmResp2, err := http.Get(ts.URL + "/federation/trust_mark_status?trust_mark=" + url.QueryEscape(tmJWT))
	if err != nil {
		t.Fatalf("GET /federation/trust_mark_status after revoke: %v", err)
	}
	defer tmResp2.Body.Close()
	var tmStatus2 map[string]any
	_ = json.NewDecoder(tmResp2.Body).Decode(&tmStatus2)
	if tmStatus2["active"] != false || tmStatus2["status"] != "revoked" {
		t.Fatalf("expected active=false status=revoked after revocation, got %v", tmStatus2)
	}
}

func TestOAuth2ClientAttestationPoPReplayChallengeAndMiddleware(t *testing.T) {
	now := time.Date(2026, 11, 16, 4, 0, 0, 0, time.UTC)

	// Attester uses Ed25519
	attPub, attPriv, _ := ed25519.GenerateKey(rand.Reader)
	attJWK, _ := NewFederationJWKFromEd25519("attester-ed-1", attPub)

	// Client wallet instance uses P-256 ECDSA hardware-backed key
	instPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	instJWK, _ := NewFederationJWKFromECDSAP256("wallet-inst-1", &instPriv.PublicKey)

	asIssuer := "https://as.rawgo.internal"
	attesterID := "https://attester.mobile-os.example"
	clientID := "wallet-ios-prod"

	verifier := NewClientAttestationVerifier(ClientAttestationVerifierConfig{
		AuthorizationServerIssuer: asIssuer,
		TrustedAttesters: map[string]FederationJWKS{
			attesterID: {Keys: []FederationJWK{attJWK}},
		},
		MaxPoPAge:        5 * time.Minute,
		ClockSkew:        15 * time.Second,
		MaxReplayEntries: 64,
		RequireChallenge: true,
		Clock:            func() time.Time { return now },
	})

	attestationJWT, err := IssueClientAttestation(ClientAttestationClaims{
		Iss: attesterID,
		Sub: clientID,
		Iat: now.Add(-10 * time.Minute).Unix(),
		Exp: now.Add(1 * time.Hour).Unix(),
		Cnf: AttestationConfirmation{JWK: instJWK},
		Posture: map[string]any{
			"secure_enclave": true,
			"app_version":    "4.2.0",
		},
	}, "attester-ed-1", attPriv)
	if err != nil {
		t.Fatalf("IssueClientAttestation: %v", err)
	}

	challenge := verifier.IssueChallenge()
	popJWT, err := CreateClientAttestationPoP(ClientAttestationPoPClaims{
		Iss:       clientID,
		Aud:       asIssuer,
		Jti:       "pop-jti-0001",
		Iat:       now.Unix(),
		Challenge: challenge,
	}, "wallet-inst-1", instPriv)
	if err != nil {
		t.Fatalf("CreateClientAttestationPoP: %v", err)
	}

	// Test HTTP Middleware happy path
	protected := verifier.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ac, ok := AttestedClientFromContext(r.Context())
		if !ok || ac.ClientID != clientID || ac.Posture["secure_enclave"] != true {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("authenticated:" + ac.ClientID))
	}))

	req1 := httptest.NewRequest(http.MethodPost, "/oauth/token", nil)
	req1.Header.Set(HeaderClientAttestation, attestationJWT)
	req1.Header.Set(HeaderClientAttestationPoP, popJWT)
	rec1 := httptest.NewRecorder()
	protected.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on valid client attestation + PoP, got %d (%s)", rec1.Code, rec1.Body.String())
	}

	// Replay of exact same PoP JWT (even with fresh challenge supplied in header) MUST fail with ErrAttestationPoPReplay!
	hdrReplay := make(http.Header)
	hdrReplay.Set(HeaderClientAttestation, attestationJWT)
	hdrReplay.Set(HeaderClientAttestationPoP, popJWT)
	_, err = verifier.VerifyHeaders(hdrReplay, challenge)
	if !errors.Is(err, ErrAttestationPoPReplay) {
		t.Fatalf("expected ErrAttestationPoPReplay on replayed jti, got %v", err)
	}

	// Audience mismatch -> ErrAttestationAudienceMismatch
	badAudPoP, _ := CreateClientAttestationPoP(ClientAttestationPoPClaims{
		Iss:       clientID,
		Aud:       "https://wrong-as.example",
		Jti:       "pop-jti-0002",
		Iat:       now.Unix(),
		Challenge: verifier.IssueChallenge(),
	}, "wallet-inst-1", instPriv)
	if _, err := verifier.VerifyTokens(attestationJWT, badAudPoP, "", now); !errors.Is(err, ErrAttestationAudienceMismatch) {
		t.Fatalf("expected ErrAttestationAudienceMismatch, got %v", err)
	}

	// Challenge mismatch -> ErrAttestationChallengeMismatch
	badChalPoP, _ := CreateClientAttestationPoP(ClientAttestationPoPClaims{
		Iss:       clientID,
		Aud:       asIssuer,
		Jti:       "pop-jti-0003",
		Iat:       now.Unix(),
		Challenge: "forged-challenge",
	}, "wallet-inst-1", instPriv)
	if _, err := verifier.VerifyTokens(attestationJWT, badChalPoP, "", now); !errors.Is(err, ErrAttestationChallengeMismatch) {
		t.Fatalf("expected ErrAttestationChallengeMismatch, got %v", err)
	}

	// Wrong instance key signing PoP -> ErrAttestationPoPInvalid
	otherPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	wrongKeyPoP, _ := CreateClientAttestationPoP(ClientAttestationPoPClaims{
		Iss:       clientID,
		Aud:       asIssuer,
		Jti:       "pop-jti-0004",
		Iat:       now.Unix(),
		Challenge: verifier.IssueChallenge(),
	}, "wallet-inst-1", otherPriv)
	if _, err := verifier.VerifyTokens(attestationJWT, wrongKeyPoP, "", now); !errors.Is(err, ErrAttestationPoPInvalid) {
		t.Fatalf("expected ErrAttestationPoPInvalid on wrong PoP signing key, got %v", err)
	}
}

// -----------------------------------------------------------------------------
// Benchmarks (`primitives/iam v0.2.0`)
// -----------------------------------------------------------------------------

func BenchmarkOpenIDFederationVerifyTrustChain(b *testing.B) {
	now := time.Date(2026, 11, 16, 4, 0, 0, 0, time.UTC)
	taPub, taPriv, _ := ed25519.GenerateKey(rand.Reader)
	taJWK, _ := NewFederationJWKFromEd25519("ta-1", taPub)
	pinned := FederationJWKS{Keys: []FederationJWK{taJWK}}

	iaPub, iaPriv, _ := ed25519.GenerateKey(rand.Reader)
	iaJWK, _ := NewFederationJWKFromEd25519("ia-1", iaPub)

	rpPub, rpPriv, _ := ed25519.GenerateKey(rand.Reader)
	rpJWK, _ := NewFederationJWKFromEd25519("rp-1", rpPub)

	taID := "https://ta.bench.example.org"
	iaID := "https://ia.bench.example.org"
	rpID := "https://rp.sub.bench.example.org"

	taJWT, _ := SignEntityStatement(EntityStatementClaims{
		Iss:  taID,
		Sub:  taID,
		Iat:  now.Add(-1 * time.Hour).Unix(),
		Exp:  now.Add(24 * time.Hour).Unix(),
		JWKS: pinned,
	}, "ta-1", taPriv)

	subTAJWT, _ := SignEntityStatement(EntityStatementClaims{
		Iss:  taID,
		Sub:  iaID,
		Iat:  now.Add(-30 * time.Minute).Unix(),
		Exp:  now.Add(12 * time.Hour).Unix(),
		JWKS: FederationJWKS{Keys: []FederationJWK{iaJWK}},
		Constraints: &FederationConstraints{
			MaxPathLength:     IntPtr(1),
			NamingConstraints: &NamingConstraints{Permitted: []string{".bench.example.org"}},
		},
		MetadataPolicy: MetadataPolicy{
			"openid_relying_party": {
				"grant_types":      {SubsetOf: []any{"authorization_code", "refresh_token"}, Default: []any{"authorization_code"}},
				"application_type": {Value: "web"},
			},
		},
	}, "ta-1", taPriv)

	subIAJWT, _ := SignEntityStatement(EntityStatementClaims{
		Iss:  iaID,
		Sub:  rpID,
		Iat:  now.Add(-10 * time.Minute).Unix(),
		Exp:  now.Add(6 * time.Hour).Unix(),
		JWKS: FederationJWKS{Keys: []FederationJWK{rpJWK}},
	}, "ia-1", iaPriv)

	leafJWT, _ := SignEntityStatement(EntityStatementClaims{
		Iss:  rpID,
		Sub:  rpID,
		Iat:  now.Add(-5 * time.Minute).Unix(),
		Exp:  now.Add(2 * time.Hour).Unix(),
		JWKS: FederationJWKS{Keys: []FederationJWK{rpJWK}},
		Metadata: map[string]map[string]any{
			"openid_relying_party": {
				"redirect_uris": []any{"https://rp.sub.bench.example.org/cb"},
			},
		},
	}, "rp-1", rpPriv)

	chain := []string{leafJWT, subIAJWT, subTAJWT, taJWT}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := VerifyTrustChain(chain, taID, pinned, now); err != nil {
			b.Fatalf("VerifyTrustChain failed: %v", err)
		}
	}
}

func BenchmarkMetadataPolicyCombineAndApply(b *testing.B) {
	sup := MetadataPolicy{
		"openid_relying_party": {
			"grant_types": {
				Default:    []any{"authorization_code"},
				SubsetOf:   []any{"authorization_code", "refresh_token", "urn:ietf:params:oauth:grant-type:token-exchange"},
				SupersetOf: []any{"authorization_code"},
				Essential:  BoolPtr(true),
			},
			"token_endpoint_auth_method": {
				OneOf:     []any{"private_key_jwt", "self_signed_tls_client_auth"},
				Essential: BoolPtr(true),
			},
			"contacts": {
				Add: []any{"secops@ta.example.org"},
			},
			"application_type": {
				Value: "web",
			},
		},
	}
	sub := MetadataPolicy{
		"openid_relying_party": {
			"grant_types": {
				SubsetOf: []any{"authorization_code", "refresh_token"},
			},
			"token_endpoint_auth_method": {
				OneOf: []any{"private_key_jwt"},
			},
			"contacts": {
				Add: []any{"noc@ia.example.org"},
			},
		},
	}
	leafMeta := map[string]map[string]any{
		"openid_relying_party": {
			"redirect_uris":              []any{"https://rp.example.org/cb"},
			"token_endpoint_auth_method": "private_key_jwt",
			"contacts":                   []any{"dev@rp.example.org"},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		merged, err := CombineMetadataPolicies(sup, sub)
		if err != nil {
			b.Fatalf("CombineMetadataPolicies: %v", err)
		}
		if _, err := ApplyMetadataPolicy(merged, leafMeta); err != nil {
			b.Fatalf("ApplyMetadataPolicy: %v", err)
		}
	}
}

func BenchmarkOAuthClientAttestationVerify(b *testing.B) {
	now := time.Date(2026, 11, 16, 4, 0, 0, 0, time.UTC)
	attPub, attPriv, _ := ed25519.GenerateKey(rand.Reader)
	attJWK, _ := NewFederationJWKFromEd25519("att-1", attPub)

	instPub, instPriv, _ := ed25519.GenerateKey(rand.Reader)
	instJWK, _ := NewFederationJWKFromEd25519("inst-1", instPub)

	asIssuer := "https://as.bench.example.org"
	attesterID := "https://attester.bench.example.org"
	clientID := "bench-client"

	attJWT, _ := IssueClientAttestation(ClientAttestationClaims{
		Iss: attesterID,
		Sub: clientID,
		Iat: now.Add(-5 * time.Minute).Unix(),
		Exp: now.Add(1 * time.Hour).Unix(),
		Cnf: AttestationConfirmation{JWK: instJWK},
	}, "att-1", attPriv)

	const poolSize = 4096
	popPool := make([]string, poolSize)
	for i := 0; i < poolSize; i++ {
		popPool[i], _ = CreateClientAttestationPoP(ClientAttestationPoPClaims{
			Iss: clientID,
			Aud: asIssuer,
			Jti: "bench-jti-" + strconv.Itoa(i),
			Iat: now.Unix(),
		}, "inst-1", instPriv)
	}

	verifier := NewClientAttestationVerifier(ClientAttestationVerifierConfig{
		AuthorizationServerIssuer: asIssuer,
		TrustedAttesters: map[string]FederationJWKS{
			attesterID: {Keys: []FederationJWK{attJWK}},
		},
		MaxPoPAge:        5 * time.Minute,
		MaxReplayEntries: 512, // smaller than poolSize so benchmark continuously exercises verification without colliding on JTI
		Clock:            func() time.Time { return now },
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := verifier.VerifyTokens(attJWT, popPool[i&(poolSize-1)], "", now); err != nil {
			b.Fatalf("VerifyTokens failed at %d (%s): %v", i, fmt.Sprint(i&(poolSize-1)), err)
		}
	}
}
