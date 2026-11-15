package auth_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
)

// ============================================================================
// 1. RFC 8949 CBOR Tag 24 & Date Tag Tests
// ============================================================================

func TestCBORTag24AndDateTagEncoding(t *testing.T) {
	innerItem, err := auth.EncodeCBOR(map[string]any{
		"digestID":          int64(0),
		"elementIdentifier": "age_over_21",
		"elementValue":      true,
	})
	if err != nil {
		t.Fatalf("EncodeCBOR inner item: %v", err)
	}

	tag24Bytes, err := auth.EncodeCBOR(auth.CBORTag{
		Number:  auth.CBORTagEncodedCBORBytes,
		Content: innerItem,
	})
	if err != nil {
		t.Fatalf("EncodeCBOR Tag 24: %v", err)
	}
	if len(tag24Bytes) < 3 || tag24Bytes[0] != 0xd8 || tag24Bytes[1] != 0x18 {
		t.Fatalf("expected RFC 8949 Tag 24 prefix 0xd8 0x18, got %x", tag24Bytes[:min(4, len(tag24Bytes))])
	}

	decoded, err := auth.DecodeCBOR(tag24Bytes)
	if err != nil {
		t.Fatalf("DecodeCBOR Tag 24: %v", err)
	}
	tagVal, ok := decoded.(auth.CBORTag)
	if !ok || tagVal.Number != 24 {
		t.Fatalf("expected CBORTag(24), got %#v", decoded)
	}
	contentBytes, ok := tagVal.Content.([]byte)
	if !ok || !bytes.Equal(contentBytes, innerItem) {
		t.Fatalf("Tag 24 inner bytes mismatch")
	}

	// Tag 0 (RFC 3339 date-time) and Tag 1004 (RFC 8943 full-date)
	dateMapBytes, err := auth.EncodeCBOR(map[string]any{
		"signed":     auth.CBORTag{Number: auth.CBORTagDateTimeString, Content: "2026-11-14T15:00:00Z"},
		"birth_date": auth.CBORTag{Number: auth.CBORTagFullDate, Content: "1992-08-19"},
	})
	if err != nil {
		t.Fatalf("EncodeCBOR date tags: %v", err)
	}
	decodedDates, err := auth.DecodeCBOR(dateMapBytes)
	if err != nil {
		t.Fatalf("DecodeCBOR date tags: %v", err)
	}
	dm := decodedDates.(*auth.CBORMap)
	signedRaw, _ := dm.GetString("signed")
	if st, ok := signedRaw.(auth.CBORTag); !ok || st.Number != 0 || st.Content != "2026-11-14T15:00:00Z" {
		t.Fatalf("unexpected Tag 0 value: %#v", signedRaw)
	}
	birthRaw, _ := dm.GetString("birth_date")
	if bt, ok := birthRaw.(auth.CBORTag); !ok || bt.Number != 1004 || bt.Content != "1992-08-19" {
		t.Fatalf("unexpected Tag 1004 value: %#v", birthRaw)
	}
}

// ============================================================================
// 2. ISO/IEC 18013-5 `mso_mdoc` Issuance, Selective Disclosure & Security Tests
// ============================================================================

func TestMDOCIssueSelectiveDisclosureTamperAndSessionTranscript(t *testing.T) {
	now := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)

	// 2a. ES256 (-7) Issuer & Holder Device Key
	issuerPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey issuer: %v", err)
	}
	devicePriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey device: %v", err)
	}

	issuedDoc, mdocB64, err := auth.IssueMDOC(auth.MDOCIssueOptions{
		DocType: auth.MDOCDefaultDocTypeMDL,
		NameSpaces: map[string]map[string]any{
			auth.MDOCDefaultNamespaceMDL: {
				"family_name":      "Lovelace",
				"given_name":       "Ada",
				"age_over_21":      true,
				"document_number":  "UK-MDL-1843",
				"resident_address": "10 St James Square, London",
				"portrait":         []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a},
			},
		},
		IssuerSigner:    issuerPriv,
		KeyID:           "gov-mdl-es256-1",
		DevicePublicKey: &devicePriv.PublicKey,
		SignedAt:        now,
		ValidFrom:       now.Add(-1 * time.Hour),
		ValidUntil:      now.Add(365 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("IssueMDOC ES256: %v", err)
	}
	if issuedDoc.DocType != auth.MDOCDefaultDocTypeMDL {
		t.Fatalf("unexpected docType %q", issuedDoc.DocType)
	}

	// Selective disclosure: reveal ONLY age_over_21 and family_name!
	filteredDoc, err := auth.SelectMDOCDisclosures(mdocB64, map[string][]string{
		auth.MDOCDefaultNamespaceMDL: {"age_over_21", "family_name"},
	})
	if err != nil {
		t.Fatalf("SelectMDOCDisclosures: %v", err)
	}
	if len(filteredDoc.NameSpaces[auth.MDOCDefaultNamespaceMDL]) != 2 {
		t.Fatalf("expected 2 disclosed items, got %d", len(filteredDoc.NameSpaces[auth.MDOCDefaultNamespaceMDL]))
	}

	vpToken, err := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
		MDOC: mdocB64,
		SelectiveClaims: map[string][]string{
			auth.MDOCDefaultNamespaceMDL: {"age_over_21", "family_name"},
		},
		DeviceSigner: devicePriv,
		ClientID:     "https://verifier.rawgo.example",
		ResponseURI:  "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:        "mdoc-nonce-es256-001",
	})
	if err != nil {
		t.Fatalf("CreateMDOCDevicePresentation: %v", err)
	}

	verified, err := auth.VerifyMDOCPresentation(vpToken, auth.MDOCVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{&issuerPriv.PublicKey},
		ExpectedDocType:   auth.MDOCDefaultDocTypeMDL,
		ClientID:          "https://verifier.rawgo.example",
		ResponseURI:       "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:             "mdoc-nonce-es256-001",
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("VerifyMDOCPresentation: %v", err)
	}
	mdlClaims := verified.NameSpaces[auth.MDOCDefaultNamespaceMDL]
	if mdlClaims["age_over_21"] != true || mdlClaims["family_name"] != "Lovelace" {
		t.Fatalf("unexpected disclosed mDL claims: %#v", mdlClaims)
	}
	for _, hidden := range []string{"given_name", "document_number", "resident_address", "portrait"} {
		if _, leaked := mdlClaims[hidden]; leaked {
			t.Fatalf("undisclosed element %q leaked into verified presentation", hidden)
		}
	}

	// Security Check 1: Wrong SessionTranscript nonce, client_id, or response_uri MUST fail holder deviceSignature!
	if _, err := auth.VerifyMDOCPresentation(vpToken, auth.MDOCVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{&issuerPriv.PublicKey},
		ClientID:          "https://verifier.rawgo.example",
		ResponseURI:       "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:             "wrong-nonce",
		Now:               func() time.Time { return now },
	}); !errors.Is(err, auth.ErrInvalidMDOC) {
		t.Fatalf("expected ErrInvalidMDOC on SessionTranscript nonce mismatch, got %v", err)
	}
	if _, err := auth.VerifyMDOCPresentation(vpToken, auth.MDOCVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{&issuerPriv.PublicKey},
		ClientID:          "https://evil-verifier.example",
		ResponseURI:       "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:             "mdoc-nonce-es256-001",
		Now:               func() time.Time { return now },
	}); !errors.Is(err, auth.ErrInvalidMDOC) {
		t.Fatalf("expected ErrInvalidMDOC on SessionTranscript client_id mismatch, got %v", err)
	}

	// Security Check 2: Expired validityInfo window MUST fail!
	if _, err := auth.VerifyMDOCPresentation(vpToken, auth.MDOCVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{&issuerPriv.PublicKey},
		ClientID:          "https://verifier.rawgo.example",
		ResponseURI:       "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:             "mdoc-nonce-es256-001",
		Now:               func() time.Time { return now.Add(400 * 24 * time.Hour) },
	}); !errors.Is(err, auth.ErrInvalidMDOC) {
		t.Fatalf("expected ErrInvalidMDOC for expired mdoc, got %v", err)
	}

	// Security Check 3: Wrong device signer (holder impersonation) MUST fail!
	attackerDevicePriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	forgedHolderVP, err := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
		MDOC:            mdocB64,
		SelectiveClaims: map[string][]string{auth.MDOCDefaultNamespaceMDL: {"age_over_21"}},
		DeviceSigner:    attackerDevicePriv,
		ClientID:        "https://verifier.rawgo.example",
		ResponseURI:     "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:           "mdoc-nonce-es256-001",
	})
	if err != nil {
		t.Fatalf("CreateMDOCDevicePresentation attacker: %v", err)
	}
	if _, err := auth.VerifyMDOCPresentation(forgedHolderVP, auth.MDOCVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{&issuerPriv.PublicKey},
		ClientID:          "https://verifier.rawgo.example",
		ResponseURI:       "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:             "mdoc-nonce-es256-001",
		Now:               func() time.Time { return now },
	}); !errors.Is(err, auth.ErrInvalidMDOC) {
		t.Fatalf("expected ErrInvalidMDOC when signed by wrong device key, got %v", err)
	}

	// Security Check 4: Tampered IssuerSignedItem elementValue inside Tag 24 MUST fail MSO valueDigests!
	tamperedDoc, err := auth.SelectMDOCDisclosures(mdocB64, map[string][]string{
		auth.MDOCDefaultNamespaceMDL: {"age_over_21"},
	})
	if err != nil {
		t.Fatalf("SelectMDOCDisclosures for tamper: %v", err)
	}
	origItem := tamperedDoc.NameSpaces[auth.MDOCDefaultNamespaceMDL][0]
	forgedBytes, _ := auth.EncodeCBOR(map[string]any{
		"digestID":          origItem.DigestID,
		"random":            origItem.Random,
		"elementIdentifier": "age_over_21",
		"elementValue":      false, // flipped boolean!
	})
	tamperedDoc.NameSpaces[auth.MDOCDefaultNamespaceMDL][0].RawItemBytes = forgedBytes
	tamperedVP, err := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
		Document:     tamperedDoc,
		DeviceSigner: devicePriv,
		ClientID:     "https://verifier.rawgo.example",
		ResponseURI:  "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:        "mdoc-nonce-es256-001",
	})
	if err != nil {
		t.Fatalf("CreateMDOCDevicePresentation tampered: %v", err)
	}
	if _, err := auth.VerifyMDOCPresentation(tamperedVP, auth.MDOCVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{&issuerPriv.PublicKey},
		ClientID:          "https://verifier.rawgo.example",
		ResponseURI:       "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:             "mdoc-nonce-es256-001",
		Now:               func() time.Time { return now },
	}); !errors.Is(err, auth.ErrInvalidMDOC) {
		t.Fatalf("expected ErrInvalidMDOC on tampered IssuerSignedItem value, got %v", err)
	}

	// Security Check 5: Namespace swap MUST fail MSO valueDigests!
	swappedDoc, _ := auth.SelectMDOCDisclosures(mdocB64, map[string][]string{
		auth.MDOCDefaultNamespaceMDL: {"age_over_21"},
	})
	swappedDoc.NameSpaces["org.example.forged.ns"] = swappedDoc.NameSpaces[auth.MDOCDefaultNamespaceMDL]
	delete(swappedDoc.NameSpaces, auth.MDOCDefaultNamespaceMDL)
	swappedVP, err := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
		Document:     swappedDoc,
		DeviceSigner: devicePriv,
		ClientID:     "https://verifier.rawgo.example",
		ResponseURI:  "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:        "mdoc-nonce-es256-001",
	})
	if err != nil {
		t.Fatalf("CreateMDOCDevicePresentation swapped: %v", err)
	}
	if _, err := auth.VerifyMDOCPresentation(swappedVP, auth.MDOCVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{&issuerPriv.PublicKey},
		ClientID:          "https://verifier.rawgo.example",
		ResponseURI:       "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:             "mdoc-nonce-es256-001",
		Now:               func() time.Time { return now },
	}); !errors.Is(err, auth.ErrInvalidMDOC) {
		t.Fatalf("expected ErrInvalidMDOC on namespace swap, got %v", err)
	}

	// 2b. EdDSA (-8, Ed25519) Issuer & Holder Device Key
	edIssuerPub, edIssuerPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey issuer: %v", err)
	}
	edDevPub, edDevPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey device: %v", err)
	}
	_, edMDOC, err := auth.IssueMDOC(auth.MDOCIssueOptions{
		DocType: auth.MDOCDefaultDocTypeMDL,
		NameSpaces: map[string]map[string]any{
			auth.MDOCDefaultNamespaceMDL: {
				"age_over_21":     true,
				"issuing_country": "US",
			},
		},
		IssuerSigner:    edIssuerPriv,
		DevicePublicKey: edDevPub,
		SignedAt:        now,
		ValidFrom:       now,
		ValidUntil:      now.Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("IssueMDOC EdDSA: %v", err)
	}
	edVP, err := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
		MDOC:            edMDOC,
		SelectiveClaims: map[string][]string{auth.MDOCDefaultNamespaceMDL: {"age_over_21"}},
		DeviceSigner:    edDevPriv,
		ClientID:        "https://verifier.rawgo.example",
		ResponseURI:     "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:           "eddsa-nonce-1",
	})
	if err != nil {
		t.Fatalf("CreateMDOCDevicePresentation EdDSA: %v", err)
	}
	edVerified, err := auth.VerifyMDOCPresentation(edVP, auth.MDOCVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{edIssuerPub},
		ClientID:          "https://verifier.rawgo.example",
		ResponseURI:       "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:             "eddsa-nonce-1",
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("VerifyMDOCPresentation EdDSA: %v", err)
	}
	if edVerified.NameSpaces[auth.MDOCDefaultNamespaceMDL]["age_over_21"] != true {
		t.Fatalf("expected age_over_21=true for EdDSA mdoc")
	}
}

func TestMDOCJSFrontendWireCompatibilityAndOpenID4VPDCQL(t *testing.T) {
	now := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)

	// 1. Verify an exact base64url CBOR `DeviceResponse` produced by `@rawgo/frontend` `createMDOCDevicePresentation`!
	jsIssuerPubJWK := map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"x":   "AlRLcD8X34riM7xMLruSOeqBBALust6eNaV3GiJ2Ajs",
		"y":   "3lHwx3yfl0c7XkxIqBfvUcyfDyBEdphj41VFlzEntkE",
	}
	const jsVPToken = "o2ZzdGF0dXMAZ3ZlcnNpb25jMS4waWRvY3VtZW50c4GjZ2RvY1R5cGV1b3JnLmlzby4xODAxMy41LjEubURMbGRldmljZVNpZ25lZKJqZGV2aWNlQXV0aKFvZGV2aWNlU2lnbmF0dXJlhEOhASag9lhA2CUfVm4d55Cm0gPflUQonOE72FgFjFGk8kgp30c4VyST-21yVSWeg0--td1_E4kco7JcsTwg94_I8hDFh6T_32puYW1lU3BhY2Vz2BhBoGxpc3N1ZXJTaWduZWSiamlzc3VlckF1dGiEQ6EBJqEES2pzLWlzc3Vlci0xWQHH2BhZAcKmZ2RvY1R5cGV1b3JnLmlzby4xODAxMy41LjEubURMZ3ZlcnNpb25jMS4wbHZhbGlkaXR5SW5mb6Nmc2lnbmVkwHQyMDI2LTExLTE0VDEyOjAwOjAwWml2YWxpZEZyb23AdDIwMjYtMDEtMDFUMDA6MDA6MDBaanZhbGlkVW50aWzAdDIwMzUtMDEtMDFUMDA6MDA6MDBabHZhbHVlRGlnZXN0c6Fxb3JnLmlzby4xODAxMy41LjGkAFgg8jrqxg3qBN6OYHA0FiOLwB99rdNgNc8AJpv1gwpLqxIBWCANlq4P1J2LZ2d4W-EXz-GAkL04gArGCz_SGsMlL67yRAJYIPrdNKxGqCI8_nfaFZjOX-_YJM1JoWMcLLXa_ZqbCywIA1ggEIwnb57IdtkHlcfurMDB0ld3tvCJKaPlG1PCQQ0nbWVtZGV2aWNlS2V5SW5mb6FpZGV2aWNlS2V5pQECAyYgASFYIOgGxkIvEK9_8Sfenp77e_XOHZGpYBj-KeQpbcfSIVQKIlggK1gDuOJA5WLloqTegtzwq0mvDm04uPjWqdP9G2f-pdRvZGlnZXN0QWxnb3JpdGhtZ1NIQS0yNTZYQAM2psufR-ly8Y_hxG9tb11S8wXM0Kxv6J-5zaO9Nz8RXD7yNsIC9wlAY8JFKHF3XnFdQidRBUznOtpayXNvtPhqbmFtZVNwYWNlc6Fxb3JnLmlzby4xODAxMy41LjGC2BhYT6RmcmFuZG9tUMDsKTjpJ4ka0J-2cMQAnD9oZGlnZXN0SUQAbGVsZW1lbnRWYWx1ZfVxZWxlbWVudElkZW50aWZpZXJrYWdlX292ZXJfMjHYGFhVpGZyYW5kb21QhjgHqTSqe2yOCX15J6rpWmhkaWdlc3RJRAFsZWxlbWVudFZhbHVlZkhvcHBlcnFlbGVtZW50SWRlbnRpZmllcmtmYW1pbHlfbmFtZQ"

	verifiedJS, err := auth.VerifyMDOCPresentation(jsVPToken, auth.MDOCVerifyOptions{
		TrustedIssuerJWKs: []map[string]any{jsIssuerPubJWK},
		ExpectedDocType:   auth.MDOCDefaultDocTypeMDL,
		ClientID:          "https://verifier.rawgo.example",
		ResponseURI:       "https://verifier.rawgo.example/oauth/vp/response",
		Nonce:             "cross-runtime-nonce-001",
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("VerifyMDOCPresentation on @rawgo/frontend JS DeviceResponse failed: %v", err)
	}
	if verifiedJS.NameSpaces[auth.MDOCDefaultNamespaceMDL]["family_name"] != "Hopper" ||
		verifiedJS.NameSpaces[auth.MDOCDefaultNamespaceMDL]["age_over_21"] != true {
		t.Fatalf("unexpected claims from JS DeviceResponse: %#v", verifiedJS.NameSpaces)
	}
	if _, hasHidden := verifiedJS.NameSpaces[auth.MDOCDefaultNamespaceMDL]["resident_address"]; hasHidden {
		t.Fatalf("hidden resident_address should not be present in JS selective presentation")
	}

	// 2. End-to-End OAuth2Server OpenID4VP DCQL (`format: "mso_mdoc"`, `doctype_value`, `direct_post.jwt`)
	issuerPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	devicePriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	encKeyPriv, _ := ecdh.P256().GenerateKey(rand.Reader)

	encKeyMat := auth.JWEKeyMaterial{
		KID:            "vp-enc-p256",
		Alg:            auth.JWEAlgECDHESA256KW,
		Use:            "enc",
		ECDHPrivateKey: encKeyPriv,
	}
	encPubJWK, err := encKeyMat.PublicJWK()
	if err != nil {
		t.Fatalf("encKeyMat.PublicJWK: %v", err)
	}
	encThumbB64, err := auth.ComputeJWKThumbprintSHA256(encPubJWK)
	if err != nil {
		t.Fatalf("ComputeJWKThumbprintSHA256: %v", err)
	}
	encThumbBytes, _ := base64.RawURLEncoding.DecodeString(encThumbB64)

	srv, err := auth.NewOAuth2Server(auth.OAuth2ServerConfig{
		Issuer:                   "https://verifier.rawgo.example",
		SigningKey:               []byte("0123456789abcdef0123456789abcdef"),
		VPTrustedIssuerKeys:      &issuerPriv.PublicKey,
		VPResponseEncryptionKeys: []auth.JWEKeyMaterial{encKeyMat},
		Clock:                    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	dcql := auth.DCQLQuery{
		Credentials: []auth.DCQLCredentialQuery{
			{
				ID:     "mdl_age",
				Format: auth.CredentialFormatMSOMDoc,
				Meta: auth.DCQLCredentialMeta{
					DoctypeValue: auth.MDOCDefaultDocTypeMDL,
				},
				Claims: []auth.DCQLClaimQuery{
					{
						ID:     "over_21",
						Path:   []any{auth.MDOCDefaultNamespaceMDL, "age_over_21"},
						Values: []any{true},
					},
					{
						ID:   "surname",
						Path: []any{auth.MDOCDefaultNamespaceMDL, "family_name"},
					},
				},
			},
		},
	}
	if err := dcql.Validate(); err != nil {
		t.Fatalf("DCQLQuery.Validate mso_mdoc: %v", err)
	}

	vpSess, err := srv.CreateVPSession(auth.VPCreateSessionRequest{
		DCQLQuery:    dcql,
		ResponseMode: auth.VPResponseModeDirectPostJWT,
	})
	if err != nil {
		t.Fatalf("CreateVPSession: %v", err)
	}

	_, mdocB64, err := auth.IssueMDOC(auth.MDOCIssueOptions{
		DocType: auth.MDOCDefaultDocTypeMDL,
		NameSpaces: map[string]map[string]any{
			auth.MDOCDefaultNamespaceMDL: {
				"family_name":     "Turing",
				"age_over_21":     true,
				"document_number": "SECRET-DOC-999",
			},
		},
		IssuerSigner:    issuerPriv,
		DevicePublicKey: &devicePriv.PublicKey,
		SignedAt:        now,
		ValidFrom:       now.Add(-time.Minute),
		ValidUntil:      now.Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("IssueMDOC: %v", err)
	}

	vpTokB64, err := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
		MDOC: mdocB64,
		SelectiveClaims: map[string][]string{
			auth.MDOCDefaultNamespaceMDL: {"age_over_21", "family_name"},
		},
		DeviceSigner:  devicePriv,
		ClientID:      vpSess.ClientID,
		ResponseURI:   vpSess.ResponseURI,
		Nonce:         vpSess.Nonce,
		JWKThumbprint: encThumbBytes,
	})
	if err != nil {
		t.Fatalf("CreateMDOCDevicePresentation direct_post.jwt: %v", err)
	}

	verifierPubMat, err := auth.ParseJWEPublicKeyFromJWK(vpSess.ClientMetadata.JWKS.Keys[0])
	if err != nil {
		t.Fatalf("ParseJWEPublicKeyFromJWK: %v", err)
	}
	jweCompact, err := auth.EncryptVPAuthorizationResponseJWE(
		auth.VPAuthorizationResponsePayload{
			VPToken: map[string]any{
				"mdl_age": vpTokB64,
			},
			State: vpSess.State,
		},
		verifierPubMat,
		auth.JWEAlgECDHESA256KW,
		auth.JWEEncA256GCM,
	)
	if err != nil {
		t.Fatalf("EncryptVPAuthorizationResponseJWE: %v", err)
	}

	handler := srv.Handler()
	form := url.Values{"response": {jweCompact}}
	postReq := httptest.NewRequest(http.MethodPost, "/oauth/vp/response", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST /oauth/vp/response status = %d, body = %s", postRec.Code, postRec.Body.String())
	}

	vpRes, err := srv.GetVPResult(vpSess.RequestID)
	if err != nil {
		t.Fatalf("GetVPResult: %v", err)
	}
	if vpRes.Status != auth.VPSessionStatusVerified {
		t.Fatalf("expected VP session verified, got %#v", vpRes)
	}
	if vpRes.DisclosedClaims["mdl_age"]["over_21"] != true || vpRes.DisclosedClaims["mdl_age"]["surname"] != "Turing" {
		t.Fatalf("unexpected extracted DCQL claims: %#v", vpRes.DisclosedClaims)
	}
	nsClaims, ok := vpRes.DisclosedClaims["mdl_age"][auth.MDOCDefaultNamespaceMDL].(map[string]any)
	if !ok || nsClaims["age_over_21"] != true || nsClaims["family_name"] != "Turing" {
		t.Fatalf("expected namespace claims in DisclosedClaims: %#v", vpRes.DisclosedClaims["mdl_age"])
	}
	if vpRes.MDOCCredentials["mdl_age"] == nil || vpRes.MDOCCredentials["mdl_age"].DocType != auth.MDOCDefaultDocTypeMDL {
		t.Fatalf("expected MDOCCredentials[\"mdl_age\"] populated")
	}
}

// ============================================================================
// 3. IETF OAuth Status List (`statuslist+jwt`) & Revocation Enforcement Tests
// ============================================================================

func TestStatusList1Bit2BitEndpointZipBombAndCredentialRevocation(t *testing.T) {
	now := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)

	// 1. 1-bit & 2-bit 10,000-credential compression & round-trip
	sl1, err := auth.NewStatusList(10_000, 1)
	if err != nil {
		t.Fatalf("NewStatusList 1-bit: %v", err)
	}
	for _, idx := range []int{0, 7, 8, 512, 9999} {
		if err := sl1.Set(idx, auth.StatusInvalid); err != nil {
			t.Fatalf("sl1.Set(%d): %v", idx, err)
		}
	}
	lst1, err := sl1.EncodeCompressed()
	if err != nil {
		t.Fatalf("sl1.EncodeCompressed: %v", err)
	}
	if len(lst1) > 120 {
		t.Fatalf("expected 10k 1-bit compressed lst <= 120 chars, got %d", len(lst1))
	}
	dec1, err := auth.DecodeCompressedStatusList(lst1, 1)
	if err != nil {
		t.Fatalf("DecodeCompressedStatusList 1-bit: %v", err)
	}
	for _, idx := range []int{0, 7, 8, 512, 9999} {
		st, err := dec1.Get(idx)
		if err != nil || st != auth.StatusInvalid {
			t.Fatalf("dec1.Get(%d) = (%d, %v), want StatusInvalid", idx, st, err)
		}
	}
	if st, _ := dec1.Get(42); st != auth.StatusValid {
		t.Fatalf("expected index 42 to remain StatusValid, got %d", st)
	}

	// 2. Zip-Bomb DoS protection (> 1 MiB decompressed payload rejected strictly via io.LimitReader!)
	var bombBuf bytes.Buffer
	zw := zlib.NewWriter(&bombBuf)
	zeros := make([]byte, 64*1024)
	for i := 0; i < 20; i++ { // 1.25 MiB > MaxStatusListDecompressedBytes (1 MiB)
		if _, err := zw.Write(zeros); err != nil {
			t.Fatalf("zw.Write: %v", err)
		}
	}
	_ = zw.Close()
	bombLst := base64.RawURLEncoding.EncodeToString(bombBuf.Bytes())
	if _, err := auth.DecodeCompressedStatusList(bombLst, 1); !errors.Is(err, auth.ErrInvalidStatusList) {
		t.Fatalf("expected ErrInvalidStatusList on >1MiB zip-bomb lst, got %v", err)
	}

	// 3. OAuth2Server Status List Registry, GET /oauth/statuslist/{id}, SD-JWT & mdoc live revocation/suspension!
	issuerPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	holderPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)

	srv, err := auth.NewOAuth2Server(auth.OAuth2ServerConfig{
		Issuer:               "https://issuer.rawgo.example",
		SigningKey:           []byte("0123456789abcdef0123456789abcdef"),
		CredentialSigningKey: issuerPriv,
		CredentialSigningKID: "issuer-es256-1",
		VPTrustedIssuerKeys:  &issuerPriv.PublicKey,
		VPTrustedIssuers:     map[string]any{"https://issuer.rawgo.example": &issuerPriv.PublicKey},
		StatusListTTL:        5 * time.Minute,
		Clock:                func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	_, listURI, err := srv.RegisterStatusList("gov-2bit", 10_000, 2)
	if err != nil {
		t.Fatalf("RegisterStatusList: %v", err)
	}

	// Fetch GET /oauth/statuslist/gov-2bit and verify Content-Type + Cache-Control + token signature!
	httpHandler := srv.Handler()
	getReq := httptest.NewRequest(http.MethodGet, "/oauth/statuslist/gov-2bit", nil)
	getRec := httptest.NewRecorder()
	httpHandler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /oauth/statuslist/gov-2bit status = %d, body = %s", getRec.Code, getRec.Body.String())
	}
	if ct := getRec.Header().Get("Content-Type"); ct != auth.StatusListMediaType {
		t.Fatalf("expected Content-Type %q, got %q", auth.StatusListMediaType, ct)
	}
	if cc := getRec.Header().Get("Cache-Control"); !strings.Contains(cc, "max-age=300") {
		t.Fatalf("expected Cache-Control with max-age=300, got %q", cc)
	}
	verifiedSL, err := auth.VerifyStatusListToken(getRec.Body.String(), auth.StatusListVerifyOptions{
		TrustedKeys:     &issuerPriv.PublicKey,
		ExpectedSubject: listURI,
		ExpectedIssuer:  "https://issuer.rawgo.example",
		Now:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("VerifyStatusListToken: %v", err)
	}
	if verifiedSL.Bits != 2 || verifiedSL.TTLSeconds != 300 {
		t.Fatalf("unexpected verified status list metadata: %+v", verifiedSL)
	}

	// Issue an SD-JWT at index 11 and an mso_mdoc at index 22 bound to `listURI`
	holderPubJWK := p256PublicJWK(&holderPriv.PublicKey)
	sdjwtStr, err := auth.IssueSDJWT(issuerPriv, auth.SDJWTIssueOptions{
		Issuer:                   "https://issuer.rawgo.example",
		Subject:                  "acct-grace",
		VerifiableCredentialType: "urn:rawgo:pid:1",
		Alg:                      "ES256",
		Typ:                      auth.SDJWTTypDC,
		IssuedAt:                 now,
		ExpiresAt:                now.Add(time.Hour),
		HolderPublicJWK:          holderPubJWK,
		SelectiveClaims:          map[string]any{"given_name": "Grace", "age_over_21": true},
		Status:                   &auth.StatusListReference{Idx: 11, URI: listURI},
	})
	if err != nil {
		t.Fatalf("IssueSDJWT with Status: %v", err)
	}
	filteredSDJWT, err := auth.SelectSDJWTDisclosures(sdjwtStr, []string{"age_over_21"})
	if err != nil {
		t.Fatalf("SelectSDJWTDisclosures: %v", err)
	}
	sdjwtPres, err := auth.CreateSDJWTPresentation(
		filteredSDJWT,
		holderPriv,
		"ES256",
		"https://issuer.rawgo.example",
		"kb-nonce-1",
		now,
	)
	if err != nil {
		t.Fatalf("CreateSDJWTPresentation: %v", err)
	}

	_, mdocB64, err := auth.IssueMDOC(auth.MDOCIssueOptions{
		DocType: auth.MDOCDefaultDocTypeMDL,
		NameSpaces: map[string]map[string]any{
			auth.MDOCDefaultNamespaceMDL: {"age_over_21": true},
		},
		IssuerSigner:    issuerPriv,
		DevicePublicKey: &holderPriv.PublicKey,
		SignedAt:        now,
		ValidFrom:       now.Add(-time.Minute),
		ValidUntil:      now.Add(time.Hour),
		Status:          &auth.StatusListReference{Idx: 22, URI: listURI},
	})
	if err != nil {
		t.Fatalf("IssueMDOC with Status: %v", err)
	}
	mdocPres, err := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
		MDOC:         mdocB64,
		DeviceSigner: holderPriv,
		ClientID:     "https://issuer.rawgo.example",
		ResponseURI:  "https://issuer.rawgo.example/oauth/vp/response",
		Nonce:        "mdoc-sl-nonce",
	})
	if err != nil {
		t.Fatalf("CreateMDOCDevicePresentation: %v", err)
	}

	// Initially both credentials are VALID (0)
	if _, err := auth.VerifySDJWTPresentation(sdjwtPres, &issuerPriv.PublicKey, auth.SDJWTVerifyOptions{
		RequireKeyBinding:  true,
		ExpectedAudience:   "https://issuer.rawgo.example",
		ExpectedNonce:      "kb-nonce-1",
		StatusListResolver: srv.StatusListResolver(),
		Now:                func() time.Time { return now },
	}); err != nil {
		t.Fatalf("VerifySDJWTPresentation active failed: %v", err)
	}
	if _, err := auth.VerifyMDOCPresentation(mdocPres, auth.MDOCVerifyOptions{
		TrustedIssuerKeys:  []crypto.PublicKey{&issuerPriv.PublicKey},
		ClientID:           "https://issuer.rawgo.example",
		ResponseURI:        "https://issuer.rawgo.example/oauth/vp/response",
		Nonce:              "mdoc-sl-nonce",
		StatusListResolver: srv.StatusListResolver(),
		Now:                func() time.Time { return now },
	}); err != nil {
		t.Fatalf("VerifyMDOCPresentation active failed: %v", err)
	}

	// Suspend SD-JWT (idx 11 -> StatusSuspended = 2) and Revoke mdoc (idx 22 -> StatusInvalid = 1)!
	if err := srv.UpdateCredentialStatus("gov-2bit", 11, auth.StatusSuspended); err != nil {
		t.Fatalf("UpdateCredentialStatus suspend: %v", err)
	}
	if err := srv.UpdateCredentialStatus("gov-2bit", 22, auth.StatusInvalid); err != nil {
		t.Fatalf("UpdateCredentialStatus revoke: %v", err)
	}

	if _, err := auth.VerifySDJWTPresentation(sdjwtPres, &issuerPriv.PublicKey, auth.SDJWTVerifyOptions{
		RequireKeyBinding:  true,
		ExpectedAudience:   "https://issuer.rawgo.example",
		ExpectedNonce:      "kb-nonce-1",
		StatusListResolver: srv.StatusListResolver(),
		Now:                func() time.Time { return now },
	}); !errors.Is(err, auth.ErrCredentialSuspended) {
		t.Fatalf("expected ErrCredentialSuspended for suspended SD-JWT, got %v", err)
	}

	if _, err := auth.VerifyMDOCPresentation(mdocPres, auth.MDOCVerifyOptions{
		TrustedIssuerKeys:  []crypto.PublicKey{&issuerPriv.PublicKey},
		ClientID:           "https://issuer.rawgo.example",
		ResponseURI:        "https://issuer.rawgo.example/oauth/vp/response",
		Nonce:              "mdoc-sl-nonce",
		StatusListResolver: srv.StatusListResolver(),
		Now:                func() time.Time { return now },
	}); !errors.Is(err, auth.ErrCredentialRevoked) {
		t.Fatalf("expected ErrCredentialRevoked for revoked mdoc, got %v", err)
	}

	// Also verify OAuth2Server.SubmitVPResponse automatically rejects the revoked mdoc!
	vpSess, err := srv.CreateVPSession(auth.VPCreateSessionRequest{
		DCQLQuery: auth.DCQLQuery{
			Credentials: []auth.DCQLCredentialQuery{
				{
					ID:     "mdl",
					Format: auth.CredentialFormatMSOMDoc,
					Meta:   auth.DCQLCredentialMeta{DoctypeValue: auth.MDOCDefaultDocTypeMDL},
					Claims: []auth.DCQLClaimQuery{{Path: []any{auth.MDOCDefaultNamespaceMDL, "age_over_21"}}},
				},
			},
		},
		ResponseMode: auth.VPResponseModeDirectPost,
	})
	if err != nil {
		t.Fatalf("CreateVPSession: %v", err)
	}
	revokedVPForSess, _ := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
		MDOC:         mdocB64,
		DeviceSigner: holderPriv,
		ClientID:     vpSess.ClientID,
		ResponseURI:  vpSess.ResponseURI,
		Nonce:        vpSess.Nonce,
	})
	if _, err := srv.SubmitVPResponse(auth.VPResponseSubmission{
		State:   vpSess.State,
		VPToken: map[string]any{"mdl": revokedVPForSess},
	}); !errors.Is(err, auth.ErrCredentialRevoked) {
		t.Fatalf("expected SubmitVPResponse to reject revoked mdoc with ErrCredentialRevoked, got %v", err)
	}
}

// ============================================================================
// 4. RFC 9470 OAuth 2.0 Step-Up Authentication Challenge Protocol Tests
// ============================================================================

func TestStepUpAuthRFC9470ChallengePARAuthorizeAndIntrospection(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 15, 30, 0, 0, time.UTC)

	const clientSecret = "stepup-secret-0123456789abcdef"
	srv, err := auth.NewOAuth2Server(auth.OAuth2ServerConfig{
		Issuer:     "https://id.rawgo.example",
		SigningKey: []byte("0123456789abcdef0123456789abcdef"),
		Clients: []auth.OAuthClientConfig{
			{
				ClientID:         "treasury-web",
				ClientSecretHash: auth.HashClientSecretSHA256(clientSecret),
				RedirectURIs:     []string{"https://treasury.rawgo.example/callback"},
				AllowedGrantTypes: []string{
					auth.GrantTypeAuthorizationCode,
					auth.GrantTypeRefreshToken,
				},
				AllowedScopes: []string{"openid", "profile", "payments:transfer"},
				RequirePAR:    true,
			},
		},
		Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	disc := srv.DiscoveryMetadata()
	if len(disc.ACRValuesSupported) == 0 || disc.ACRValuesSupported[0] != auth.ACRPhishingResistantHardware {
		t.Fatalf("expected ACRValuesSupported in OIDC Discovery, got %v", disc.ACRValuesSupported)
	}

	oauthMux := srv.Handler()

	// Protected resource requiring hardware passkey ACR + max_age <= 300s + scope "payments:transfer"
	protectedResource := auth.StepUpAuthMiddleware(srv, auth.StepUpPolicy{
		RequiredACRValues: []string{auth.ACRPhishingResistantHardware},
		MaxAge:            5 * time.Minute,
		Realm:             "treasury",
		Scope:             "payments:transfer",
		Now:               func() time.Time { return now },
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info, ok := auth.StepUpTokenFromContext(r.Context())
		if !ok {
			t.Errorf("expected StepUpTokenInfo in context")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":        true,
			"acr":       info.ACR,
			"auth_time": info.AuthTime.Unix(),
		})
	}))

	// 1. Missing token -> 401 Bearer error="invalid_token" (NOT insufficient_user_authentication!)
	unauthRec := httptest.NewRecorder()
	protectedResource.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodPost, "/api/wire", nil))
	if unauthRec.Code != http.StatusUnauthorized || !strings.Contains(unauthRec.Header().Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Fatalf("expected 401 invalid_token for missing token, got %d %q", unauthRec.Code, unauthRec.Header().Get("WWW-Authenticate"))
	}

	// 2. Obtain initial password-authenticated token (authenticated 10 minutes ago -> ACRPassword)
	verifier1 := "stepup_pkce_verifier_initial_pwd_0123456789abcdef"
	parRes1, err := srv.PushAuthorizationRequest(ctx, auth.PushedAuthorizationRequest{
		ClientID:            "treasury-web",
		ClientSecret:        clientSecret,
		RedirectURI:         "https://treasury.rawgo.example/callback",
		ResponseType:        "code",
		Scopes:              []string{"openid", "payments:transfer"},
		CodeChallenge:       auth.ComputePKCES256Challenge(verifier1),
		CodeChallengeMethod: "S256",
	})
	if err != nil {
		t.Fatalf("PushAuthorizationRequest 1: %v", err)
	}

	pwdPrincipal := &auth.Principal{
		AccountID:       "acct-treasury-1",
		TenantID:        "default",
		Method:          auth.MethodPassword,
		Assurance:       auth.AssuranceAAL1,
		AuthenticatedAt: now.Add(-10 * time.Minute),
	}
	authzReq1 := httptest.NewRequest(
		http.MethodGet,
		"/oauth/authorize?client_id=treasury-web&request_uri="+url.QueryEscape(parRes1.RequestURI),
		nil,
	)
	authzReq1 = authzReq1.WithContext(auth.WithPrincipal(ctx, pwdPrincipal))
	authzRec1 := httptest.NewRecorder()
	oauthMux.ServeHTTP(authzRec1, authzReq1)
	if authzRec1.Code != http.StatusFound {
		t.Fatalf("initial /oauth/authorize status = %d, body = %s", authzRec1.Code, authzRec1.Body.String())
	}
	loc1, _ := url.Parse(authzRec1.Header().Get("Location"))
	tok1, err := srv.ExchangeToken(ctx, auth.TokenExchangeRequest{
		GrantType:    auth.GrantTypeAuthorizationCode,
		ClientID:     "treasury-web",
		ClientSecret: clientSecret,
		Code:         loc1.Query().Get("code"),
		RedirectURI:  "https://treasury.rawgo.example/callback",
		CodeVerifier: verifier1,
	})
	if err != nil {
		t.Fatalf("ExchangeToken 1: %v", err)
	}

	// Introspect initial token -> verify acr="urn:rawgo:acr:pwd" & auth_time
	intro1, err := srv.IntrospectToken(ctx, tok1.AccessToken)
	if err != nil || !intro1.Active {
		t.Fatalf("IntrospectToken 1: %v %+v", err, intro1)
	}
	if intro1.ACR != auth.ACRPassword || intro1.AuthTime != now.Add(-10*time.Minute).Unix() {
		t.Fatalf("expected pwd ACR & auth_time in introspection, got ACR=%q AuthTime=%d", intro1.ACR, intro1.AuthTime)
	}

	// 3. Call protected resource with password token -> 401 RFC 9470 insufficient_user_authentication!
	stepRec := httptest.NewRecorder()
	stepReq := httptest.NewRequest(http.MethodPost, "/api/wire", nil)
	stepReq.Header.Set("Authorization", "Bearer "+tok1.AccessToken)
	protectedResource.ServeHTTP(stepRec, stepReq)
	if stepRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 step-up challenge, got %d", stepRec.Code)
	}
	wwwAuth := stepRec.Header().Get("WWW-Authenticate")
	challenge, ok := auth.ParseWWWAuthenticateStepUp(wwwAuth)
	if !ok {
		t.Fatalf("ParseWWWAuthenticateStepUp failed on header %q", wwwAuth)
	}
	if challenge.Error != auth.ErrCodeInsufficientUserAuthentication ||
		challenge.Realm != "treasury" ||
		len(challenge.ACRValues) != 1 ||
		challenge.ACRValues[0] != auth.ACRPhishingResistantHardware ||
		challenge.MaxAge == nil || *challenge.MaxAge != 300 ||
		challenge.Scope != "payments:transfer" {
		t.Fatalf("unexpected parsed StepUpChallenge: %+v", challenge)
	}

	// 4. Attempting step-up PAR + /oauth/authorize BEFORE re-authenticating with hardware passkey MUST fail with unmet_authentication_requirements!
	verifier2 := "stepup_pkce_verifier_elevated_hw_0123456789abcdef"
	parForm := url.Values{
		"client_id":             {"treasury-web"},
		"client_secret":         {clientSecret},
		"redirect_uri":          {"https://treasury.rawgo.example/callback"},
		"response_type":         {"code"},
		"scope":                 {"openid payments:transfer"},
		"code_challenge":        {auth.ComputePKCES256Challenge(verifier2)},
		"code_challenge_method": {"S256"},
		"acr_values":            {strings.Join(challenge.ACRValues, " ")},
		"max_age":               {"300"},
	}
	parHTTPReq := httptest.NewRequest(http.MethodPost, "/oauth/par", strings.NewReader(parForm.Encode()))
	parHTTPReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	parHTTPRec := httptest.NewRecorder()
	oauthMux.ServeHTTP(parHTTPRec, parHTTPReq)
	if parHTTPRec.Code != http.StatusCreated {
		t.Fatalf("POST /oauth/par step-up status = %d, body = %s", parHTTPRec.Code, parHTTPRec.Body.String())
	}
	var parRes2 auth.PushedAuthorizationResponse
	_ = json.Unmarshal(parHTTPRec.Body.Bytes(), &parRes2)

	failAuthzReq := httptest.NewRequest(
		http.MethodGet,
		"/oauth/authorize?client_id=treasury-web&request_uri="+url.QueryEscape(parRes2.RequestURI),
		nil,
	)
	failAuthzReq = failAuthzReq.WithContext(auth.WithPrincipal(ctx, pwdPrincipal))
	failAuthzRec := httptest.NewRecorder()
	oauthMux.ServeHTTP(failAuthzRec, failAuthzReq)
	if failAuthzRec.Code != http.StatusBadRequest || !strings.Contains(failAuthzRec.Body.String(), "unmet_authentication_requirements") {
		t.Fatalf("expected 400 unmet_authentication_requirements for weak session, got %d %s", failAuthzRec.Code, failAuthzRec.Body.String())
	}

	// 5. User completes WebAuthn hardware passkey step-up at `now` -> PAR + /oauth/authorize -> /oauth/token -> 200 OK!
	parHTTPRec3 := httptest.NewRecorder()
	parHTTPReq3 := httptest.NewRequest(http.MethodPost, "/oauth/par", strings.NewReader(parForm.Encode()))
	parHTTPReq3.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	oauthMux.ServeHTTP(parHTTPRec3, parHTTPReq3)
	var parRes3 auth.PushedAuthorizationResponse
	_ = json.Unmarshal(parHTTPRec3.Body.Bytes(), &parRes3)

	hwPrincipal := &auth.Principal{
		AccountID:       "acct-treasury-1",
		TenantID:        "default",
		Method:          auth.MethodPasskey,
		Assurance:       auth.AssuranceAAL2,
		AuthenticatedAt: now.Add(-10 * time.Minute),
		StepUpAt:        now,
	}
	okAuthzReq := httptest.NewRequest(
		http.MethodGet,
		"/oauth/authorize?client_id=treasury-web&request_uri="+url.QueryEscape(parRes3.RequestURI),
		nil,
	)
	okAuthzReq = okAuthzReq.WithContext(auth.WithPrincipal(ctx, hwPrincipal))
	okAuthzRec := httptest.NewRecorder()
	oauthMux.ServeHTTP(okAuthzRec, okAuthzReq)
	if okAuthzRec.Code != http.StatusFound {
		t.Fatalf("elevated /oauth/authorize status = %d, body = %s", okAuthzRec.Code, okAuthzRec.Body.String())
	}
	loc3, _ := url.Parse(okAuthzRec.Header().Get("Location"))

	tok3, err := srv.ExchangeToken(ctx, auth.TokenExchangeRequest{
		GrantType:    auth.GrantTypeAuthorizationCode,
		ClientID:     "treasury-web",
		ClientSecret: clientSecret,
		Code:         loc3.Query().Get("code"),
		RedirectURI:  "https://treasury.rawgo.example/callback",
		CodeVerifier: verifier2,
	})
	if err != nil {
		t.Fatalf("ExchangeToken elevated: %v", err)
	}

	// Verify ID Token carries acr & auth_time
	idParts := strings.Split(tok3.IDToken, ".")
	idPayloadBytes, _ := base64.RawURLEncoding.DecodeString(idParts[1])
	var idClaims map[string]any
	_ = json.Unmarshal(idPayloadBytes, &idClaims)
	if idClaims["acr"] != auth.ACRPhishingResistantHardware || int64(idClaims["auth_time"].(float64)) != now.Unix() {
		t.Fatalf("ID token missing expected acr/auth_time: %#v", idClaims)
	}

	// Retry protected resource with elevated token -> 200 OK!
	okRec := httptest.NewRecorder()
	okReq := httptest.NewRequest(http.MethodPost, "/api/wire", nil)
	okReq.Header.Set("Authorization", "Bearer "+tok3.AccessToken)
	protectedResource.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK after step-up elevation, got %d: %s", okRec.Code, okRec.Body.String())
	}

	// Refresh token rotation preserves elevated ACR & original AuthTime
	refreshed, err := srv.ExchangeToken(ctx, auth.TokenExchangeRequest{
		GrantType:    auth.GrantTypeRefreshToken,
		ClientID:     "treasury-web",
		ClientSecret: clientSecret,
		RefreshToken: tok3.RefreshToken,
	})
	if err != nil {
		t.Fatalf("ExchangeToken refresh: %v", err)
	}
	refClaims, err := srv.VerifyAccessToken(ctx, refreshed.AccessToken, "", "", nil)
	if err != nil || refClaims.ACR != auth.ACRPhishingResistantHardware || refClaims.AuthTime != now.Unix() {
		t.Fatalf("refreshed token lost ACR/AuthTime: err=%v claims=%+v", err, refClaims)
	}
}

// ============================================================================
// 5. Benchmarks
// ============================================================================

func BenchmarkMDOCIssueAndVerify(b *testing.B) {
	now := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	issuerPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	devicePriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, mdocB64, err := auth.IssueMDOC(auth.MDOCIssueOptions{
			DocType: auth.MDOCDefaultDocTypeMDL,
			NameSpaces: map[string]map[string]any{
				auth.MDOCDefaultNamespaceMDL: {
					"family_name": "Lovelace",
					"given_name":  "Ada",
					"age_over_21": true,
				},
			},
			IssuerSigner:    issuerPriv,
			DevicePublicKey: &devicePriv.PublicKey,
			SignedAt:        now,
			ValidFrom:       now.Add(-time.Minute),
			ValidUntil:      now.Add(time.Hour),
		})
		if err != nil {
			b.Fatal(err)
		}
		vpTok, err := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
			MDOC:            mdocB64,
			SelectiveClaims: map[string][]string{auth.MDOCDefaultNamespaceMDL: {"age_over_21"}},
			DeviceSigner:    devicePriv,
			ClientID:        "https://verifier.rawgo.example",
			ResponseURI:     "https://verifier.rawgo.example/oauth/vp/response",
			Nonce:           "bench-nonce",
		})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := auth.VerifyMDOCPresentation(vpTok, auth.MDOCVerifyOptions{
			TrustedIssuerKeys: []crypto.PublicKey{&issuerPriv.PublicKey},
			ClientID:          "https://verifier.rawgo.example",
			ResponseURI:       "https://verifier.rawgo.example/oauth/vp/response",
			Nonce:             "bench-nonce",
			Now:               func() time.Time { return now },
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStatusList100kLookup(b *testing.B) {
	sl, err := auth.NewStatusList(100_000, 2)
	if err != nil {
		b.Fatal(err)
	}
	_ = sl.Set(42_424, auth.StatusSuspended)
	_ = sl.Set(99_999, auth.StatusInvalid)
	compressed, err := sl.EncodeCompressed()
	if err != nil {
		b.Fatal(err)
	}
	decoded, err := auth.DecodeCompressedStatusList(compressed, 2)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		st, err := decoded.Get(i % 100_000)
		if err != nil {
			b.Fatal(err)
		}
		_ = st
	}
}

func BenchmarkStepUpMiddlewareVerify(b *testing.B) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	srv, err := auth.NewOAuth2Server(auth.OAuth2ServerConfig{
		Issuer:     "https://id.rawgo.example",
		SigningKey: []byte("0123456789abcdef0123456789abcdef"),
		Clients: []auth.OAuthClientConfig{
			{
				ClientID:          "bench-cl",
				Public:            true,
				RedirectURIs:      []string{"https://app.rawgo.example/cb"},
				AllowedGrantTypes: []string{auth.GrantTypeAuthorizationCode},
				AllowedScopes:     []string{"payments:transfer"},
			},
		},
		Clock: func() time.Time { return now },
	})
	if err != nil {
		b.Fatal(err)
	}

	verifier := "bench_stepup_pkce_verifier_0123456789abcdefghijklmnopqrstuvwxyz"
	codeRes, err := srv.Authorize(ctx, auth.AuthorizeCodeRequest{
		ClientID:            "bench-cl",
		AccountID:           "acct-bench",
		RedirectURI:         "https://app.rawgo.example/cb",
		ResponseType:        "code",
		Scopes:              []string{"payments:transfer"},
		CodeChallenge:       auth.ComputePKCES256Challenge(verifier),
		CodeChallengeMethod: "S256",
		ACR:                 auth.ACRPhishingResistantHardware,
		AuthTime:            now,
	})
	if err != nil {
		b.Fatal(err)
	}
	tokRes, err := srv.ExchangeToken(ctx, auth.TokenExchangeRequest{
		GrantType:    auth.GrantTypeAuthorizationCode,
		ClientID:     "bench-cl",
		Code:         codeRes.Code,
		RedirectURI:  "https://app.rawgo.example/cb",
		CodeVerifier: verifier,
	})
	if err != nil {
		b.Fatal(err)
	}

	mw := auth.StepUpAuthMiddleware(srv, auth.StepUpPolicy{
		RequiredACRValues: []string{auth.ACRPhishingResistantHardware},
		MaxAge:            5 * time.Minute,
		Scope:             "payments:transfer",
		Now:               func() time.Time { return now },
	}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/protected", nil)
	req.Header.Set("Authorization", "Bearer "+tokRes.AccessToken)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			b.Fatalf("unexpected status %d", rec.Code)
		}
	}
}
