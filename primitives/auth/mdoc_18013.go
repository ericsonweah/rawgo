package auth

import (
	"bytes"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"
)

// ISO/IEC 18013-5 mdoc & OpenID4VP 1.0 format constants.
const (
	CredentialFormatMSOMDoc   = "mso_mdoc"
	MDOCDefaultDocTypeMDL     = "org.iso.18013.5.1.mDL"
	MDOCDefaultNamespaceMDL   = "org.iso.18013.5.1"
	MDOCHandoverTypeOpenID4VP = "OpenID4VPHandover"

	minMDOCRandomSaltBytes = 16
)

// IssuerSignedItem represents an ISO/IEC 18013-5 §8.3.2.1.2.2 data element bound into an MSO namespace.
type IssuerSignedItem struct {
	DigestID          int64
	Random            []byte
	ElementIdentifier string
	ElementValue      any
	RawItemBytes      []byte
}

// MDOCValidityInfo holds the RFC 3339 timestamps inside an ISO/IEC 18013-5 MobileSecurityObject.
type MDOCValidityInfo struct {
	Signed     time.Time `json:"signed"`
	ValidFrom  time.Time `json:"valid_from"`
	ValidUntil time.Time `json:"valid_until"`
}

// MobileSecurityObject represents a decoded ISO/IEC 18013-5 §9.1.2.4 MobileSecurityObject (MSO).
type MobileSecurityObject struct {
	Version         string
	DigestAlgorithm string
	ValueDigests    map[string]map[int64][]byte
	DeviceKey       crypto.PublicKey
	DeviceKeyCOSE   map[int64]any
	DocType         string
	ValidityInfo    MDOCValidityInfo
	Status          *StatusListReference
}

// MDOCDocument represents an issued or selectively filtered ISO/IEC 18013-5 Document.
type MDOCDocument struct {
	DocType    string
	NameSpaces map[string][]IssuerSignedItem
	IssuerAuth []any
	MSO        *MobileSecurityObject
}

// MDOCIssueOptions configures ISO/IEC 18013-5 mso_mdoc issuance.
type MDOCIssueOptions struct {
	DocType         string
	NameSpaces      map[string]map[string]any
	IssuerSigner    crypto.Signer
	KeyID           string
	DevicePublicKey any
	SignedAt        time.Time
	ValidFrom       time.Time
	ValidUntil      time.Time
	Status          *StatusListReference
}

// MDOCPresentationOptions configures holder selective disclosure and device-signed presentation
// over an ISO/IEC 18013-5 / OpenID4VP SessionTranscript.
type MDOCPresentationOptions struct {
	MDOC             string
	Document         *MDOCDocument
	SelectiveClaims  map[string][]string
	DeviceSigner     crypto.Signer
	DeviceKeyID      string
	ClientID         string
	ResponseURI      string
	Nonce            string
	JWKThumbprint    []byte
	DeviceNameSpaces map[string]any
}

// MDOCVerifyOptions configures verifier validation of an ISO/IEC 18013-5 DeviceResponse vp_token.
type MDOCVerifyOptions struct {
	TrustedIssuerKeys  []crypto.PublicKey
	TrustedIssuerJWKs  []map[string]any
	ExpectedDocType    string
	ClientID           string
	ResponseURI        string
	Nonce              string
	JWKThumbprint      []byte
	StatusListResolver StatusListResolver
	Now                func() time.Time
	ClockSkew          time.Duration
}

// VerifiedMDOC contains the verified claims and metadata extracted from an mso_mdoc presentation.
type VerifiedMDOC struct {
	DocType          string                    `json:"doctype"`
	NameSpaces       map[string]map[string]any `json:"namespaces"`
	DeviceNameSpaces map[string]map[string]any `json:"device_namespaces,omitempty"`
	ValidityInfo     MDOCValidityInfo          `json:"validity_info"`
	DeviceKeyJWK     map[string]any            `json:"device_key_jwk,omitempty"`
	Status           *StatusListReference      `json:"status,omitempty"`
}

// EncodeBase64URL encodes d as an ISO/IEC 18013-5 Document CBOR structure in raw base64url form.
func (d *MDOCDocument) EncodeBase64URL() (string, error) {
	if d == nil || strings.TrimSpace(d.DocType) == "" || len(d.IssuerAuth) != 4 {
		return "", ErrInvalidMDOC
	}
	nsMap, err := encodeMDOCNameSpacesMap(d.NameSpaces)
	if err != nil {
		return "", err
	}
	docMap := map[string]any{
		"docType": d.DocType,
		"issuerSigned": map[string]any{
			"nameSpaces": nsMap,
			"issuerAuth": d.IssuerAuth,
		},
	}
	raw, err := EncodeCBOR(docMap)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidMDOC, err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// IssueMDOC issues an ISO/IEC 18013-5 mso_mdoc credential signed with ES256 (-7) or EdDSA (-8)
// COSE_Sign1 over a Tag-24-wrapped MobileSecurityObject.
func IssueMDOC(opts MDOCIssueOptions) (*MDOCDocument, string, error) {
	if opts.IssuerSigner == nil || opts.DevicePublicKey == nil || len(opts.NameSpaces) == 0 {
		return nil, "", ErrInvalidMDOC
	}
	docType := strings.TrimSpace(opts.DocType)
	if docType == "" {
		docType = MDOCDefaultDocTypeMDL
	}

	issuerAlg, err := coseAlgForSigner(opts.IssuerSigner)
	if err != nil {
		return nil, "", err
	}
	devicePub, deviceCOSEKey, err := resolveMDOCDevicePublicKey(opts.DevicePublicKey)
	if err != nil {
		return nil, "", err
	}

	signedAt := opts.SignedAt.UTC()
	if signedAt.IsZero() {
		signedAt = time.Now().UTC()
	}
	validFrom := opts.ValidFrom.UTC()
	if validFrom.IsZero() {
		validFrom = signedAt
	}
	validUntil := opts.ValidUntil.UTC()
	if validUntil.IsZero() {
		validUntil = validFrom.Add(365 * 24 * time.Hour)
	}
	if !validUntil.After(validFrom) {
		return nil, "", fmt.Errorf("%w: validUntil must be after validFrom", ErrInvalidMDOC)
	}

	if opts.Status != nil {
		if opts.Status.Idx < 0 || strings.TrimSpace(opts.Status.URI) == "" {
			return nil, "", ErrInvalidStatusList
		}
	}

	nsKeys := make([]string, 0, len(opts.NameSpaces))
	for ns, elems := range opts.NameSpaces {
		if strings.TrimSpace(ns) == "" || len(elems) == 0 {
			return nil, "", ErrInvalidMDOC
		}
		nsKeys = append(nsKeys, ns)
	}
	sort.Strings(nsKeys)

	issuedItems := make(map[string][]IssuerSignedItem, len(nsKeys))
	valueDigestsCBOR := make(map[string]any, len(nsKeys))
	valueDigestsModel := make(map[string]map[int64][]byte, len(nsKeys))

	var digestID int64
	for _, ns := range nsKeys {
		elems := opts.NameSpaces[ns]
		elemKeys := make([]string, 0, len(elems))
		for k := range elems {
			if strings.TrimSpace(k) == "" {
				return nil, "", ErrInvalidMDOC
			}
			elemKeys = append(elemKeys, k)
		}
		sort.Strings(elemKeys)

		nsItems := make([]IssuerSignedItem, 0, len(elemKeys))
		nsDigestCBOR := make(map[int64]any, len(elemKeys))
		nsDigestModel := make(map[int64][]byte, len(elemKeys))

		for _, elemID := range elemKeys {
			elemVal := normalizeMDOCValueForCBOR(elems[elemID])
			salt := make([]byte, minMDOCRandomSaltBytes)
			if _, err := rand.Read(salt); err != nil {
				return nil, "", fmt.Errorf("%w: csprng failure: %v", ErrInvalidMDOC, err)
			}
			id := digestID
			digestID++

			itemMap := map[string]any{
				"digestID":          id,
				"random":            salt,
				"elementIdentifier": elemID,
				"elementValue":      elemVal,
			}
			itemBytes, err := EncodeCBOR(itemMap)
			if err != nil {
				return nil, "", fmt.Errorf("%w: encode IssuerSignedItem %s/%s: %v", ErrInvalidMDOC, ns, elemID, err)
			}
			tag24Bytes, err := EncodeCBOR(CBORTag{
				Number:  CBORTagEncodedCBORBytes,
				Content: itemBytes,
			})
			if err != nil {
				return nil, "", fmt.Errorf("%w: encode Tag24: %v", ErrInvalidMDOC, err)
			}
			sum := sha256.Sum256(tag24Bytes)

			nsItems = append(nsItems, IssuerSignedItem{
				DigestID:          id,
				Random:            salt,
				ElementIdentifier: elemID,
				ElementValue:      elems[elemID],
				RawItemBytes:      itemBytes,
			})
			nsDigestCBOR[id] = bytes.Clone(sum[:])
			nsDigestModel[id] = bytes.Clone(sum[:])
		}

		issuedItems[ns] = nsItems
		valueDigestsCBOR[ns] = nsDigestCBOR
		valueDigestsModel[ns] = nsDigestModel
	}

	msoMap := map[string]any{
		"version":         "1.0",
		"digestAlgorithm": "SHA-256",
		"valueDigests":    valueDigestsCBOR,
		"deviceKeyInfo": map[string]any{
			"deviceKey": deviceCOSEKey,
		},
		"docType": docType,
		"validityInfo": map[string]any{
			"signed":     CBORTag{Number: CBORTagDateTimeString, Content: signedAt.Format(time.RFC3339)},
			"validFrom":  CBORTag{Number: CBORTagDateTimeString, Content: validFrom.Format(time.RFC3339)},
			"validUntil": CBORTag{Number: CBORTagDateTimeString, Content: validUntil.Format(time.RFC3339)},
		},
	}
	var statusClone *StatusListReference
	if opts.Status != nil {
		cp := *opts.Status
		statusClone = &cp
		msoMap["status"] = map[string]any{
			"status_list": map[string]any{
				"idx": int64(opts.Status.Idx),
				"uri": strings.TrimSpace(opts.Status.URI),
			},
		}
	}

	msoBytes, err := EncodeCBOR(msoMap)
	if err != nil {
		return nil, "", fmt.Errorf("%w: encode MSO: %v", ErrInvalidMDOC, err)
	}
	msoTag24Bytes, err := EncodeCBOR(CBORTag{
		Number:  CBORTagEncodedCBORBytes,
		Content: msoBytes,
	})
	if err != nil {
		return nil, "", fmt.Errorf("%w: encode MSO Tag24: %v", ErrInvalidMDOC, err)
	}

	issuerAuth, err := signCOSESign1(issuerAlg, opts.IssuerSigner, opts.KeyID, msoTag24Bytes, false)
	if err != nil {
		return nil, "", err
	}

	doc := &MDOCDocument{
		DocType:    docType,
		NameSpaces: issuedItems,
		IssuerAuth: issuerAuth,
		MSO: &MobileSecurityObject{
			Version:         "1.0",
			DigestAlgorithm: "SHA-256",
			ValueDigests:    valueDigestsModel,
			DeviceKey:       devicePub,
			DeviceKeyCOSE:   deviceCOSEKey,
			DocType:         docType,
			ValidityInfo: MDOCValidityInfo{
				Signed:     signedAt,
				ValidFrom:  validFrom,
				ValidUntil: validUntil,
			},
			Status: statusClone,
		},
	}
	b64, err := doc.EncodeBase64URL()
	if err != nil {
		return nil, "", err
	}
	return doc, b64, nil
}

// ParseMDOC decodes a base64url-encoded ISO/IEC 18013-5 Document (or single-document DeviceResponse)
// into an MDOCDocument while preserving exact Tag-24 IssuerSignedItem bytes.
func ParseMDOC(mdocB64 string) (*MDOCDocument, error) {
	raw, err := decodeBase64URLBounded(mdocB64, MaxCBORBytes)
	if err != nil {
		return nil, ErrInvalidMDOC
	}
	decoded, err := DecodeCBOR(raw)
	if err != nil {
		return nil, ErrInvalidMDOC
	}
	root, ok := decoded.(*CBORMap)
	if !ok || root == nil {
		return nil, ErrInvalidMDOC
	}
	if docsVal, hasDocs := root.GetString("documents"); hasDocs {
		docsArr, ok := docsVal.([]any)
		if !ok || len(docsArr) == 0 {
			return nil, ErrInvalidMDOC
		}
		firstDoc, ok := docsArr[0].(*CBORMap)
		if !ok {
			return nil, ErrInvalidMDOC
		}
		root = firstDoc
	}
	return parseMDOCDocumentMap(root)
}

// SelectMDOCDisclosures filters an issued mso_mdoc credential's namespaces so only the requested
// `namespace -> elementIdentifiers` remain, without invalidating the MSO valueDigests or IssuerAuth signature.
func SelectMDOCDisclosures(mdocB64 string, requested map[string][]string) (*MDOCDocument, error) {
	doc, err := ParseMDOC(mdocB64)
	if err != nil {
		return nil, err
	}
	return filterMDOCDocumentDisclosures(doc, requested), nil
}

func filterMDOCDocumentDisclosures(doc *MDOCDocument, requested map[string][]string) *MDOCDocument {
	filtered := make(map[string][]IssuerSignedItem, len(requested))
	for ns, reqElems := range requested {
		srcItems, ok := doc.NameSpaces[ns]
		if !ok || len(reqElems) == 0 {
			continue
		}
		allowed := make(map[string]struct{}, len(reqElems))
		for _, id := range reqElems {
			allowed[id] = struct{}{}
		}
		var kept []IssuerSignedItem
		for _, item := range srcItems {
			if _, ok := allowed[item.ElementIdentifier]; ok {
				kept = append(kept, IssuerSignedItem{
					DigestID:          item.DigestID,
					Random:            bytes.Clone(item.Random),
					ElementIdentifier: item.ElementIdentifier,
					ElementValue:      item.ElementValue,
					RawItemBytes:      bytes.Clone(item.RawItemBytes),
				})
			}
		}
		if len(kept) > 0 {
			filtered[ns] = kept
		}
	}
	return &MDOCDocument{
		DocType:    doc.DocType,
		NameSpaces: filtered,
		IssuerAuth: doc.IssuerAuth,
		MSO:        doc.MSO,
	}
}

// ComputeMDOCSessionTranscript builds the canonical OpenID4VP 1.0 / ISO/IEC 18013-5 SessionTranscript:
//
//	OpenID4VPHandoverInfoBytes = cbor([clientID, nonce, jwkThumbprintOrNull, responseURI])
//	OpenID4VPHandover          = ["OpenID4VPHandover", sha256(OpenID4VPHandoverInfoBytes)]
//	SessionTranscript          = [null, null, OpenID4VPHandover]
//
// This encoding is kept byte-for-byte identical between Go (`primitives/auth`) and Browser ESM (`@rawgo/frontend`).
func ComputeMDOCSessionTranscript(clientID, responseURI, nonce string, jwkThumbprint []byte) ([]any, []byte, error) {
	cid := strings.TrimSpace(clientID)
	ruri := strings.TrimSpace(responseURI)
	n := strings.TrimSpace(nonce)
	if cid == "" || ruri == "" || n == "" {
		return nil, nil, ErrInvalidMDOC
	}
	var jwkThumbElem any
	if len(jwkThumbprint) > 0 {
		jwkThumbElem = bytes.Clone(jwkThumbprint)
	}
	handoverInfoBytes, err := EncodeCBOR([]any{cid, n, jwkThumbElem, ruri})
	if err != nil {
		return nil, nil, fmt.Errorf("%w: encode handover info: %v", ErrInvalidMDOC, err)
	}
	handoverHash := sha256.Sum256(handoverInfoBytes)
	sessionTranscript := []any{
		nil,
		nil,
		[]any{MDOCHandoverTypeOpenID4VP, bytes.Clone(handoverHash[:])},
	}
	encodedTranscript, err := EncodeCBOR(sessionTranscript)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: encode SessionTranscript: %v", ErrInvalidMDOC, err)
	}
	return sessionTranscript, encodedTranscript, nil
}

// CreateMDOCDevicePresentation creates a base64url-encoded ISO/IEC 18013-5 DeviceResponse CBOR vp_token
// bound to `(ClientID, ResponseURI, Nonce, JWKThumbprint)` and signed by the holder's device key.
func CreateMDOCDevicePresentation(opts MDOCPresentationOptions) (string, error) {
	if opts.DeviceSigner == nil {
		return "", ErrInvalidMDOC
	}
	var doc *MDOCDocument
	var err error
	switch {
	case opts.Document != nil:
		doc = opts.Document
	case strings.TrimSpace(opts.MDOC) != "":
		doc, err = ParseMDOC(opts.MDOC)
		if err != nil {
			return "", err
		}
	default:
		return "", ErrInvalidMDOC
	}

	if opts.SelectiveClaims != nil {
		doc = filterMDOCDocumentDisclosures(doc, opts.SelectiveClaims)
	}
	if strings.TrimSpace(doc.DocType) == "" || len(doc.IssuerAuth) != 4 {
		return "", ErrInvalidMDOC
	}

	deviceAlg, err := coseAlgForSigner(opts.DeviceSigner)
	if err != nil {
		return "", err
	}

	sessionTranscript, _, err := ComputeMDOCSessionTranscript(
		opts.ClientID,
		opts.ResponseURI,
		opts.Nonce,
		opts.JWKThumbprint,
	)
	if err != nil {
		return "", err
	}

	devNSVal := map[string]any{}
	if opts.DeviceNameSpaces != nil {
		for k, v := range opts.DeviceNameSpaces {
			devNSVal[k] = normalizeMDOCValueForCBOR(v)
		}
	}
	devNSBytes, err := EncodeCBOR(devNSVal)
	if err != nil {
		return "", fmt.Errorf("%w: encode deviceNameSpaces: %v", ErrInvalidMDOC, err)
	}

	deviceAuthBytes, err := buildDeviceAuthenticationBytes(sessionTranscript, doc.DocType, devNSBytes)
	if err != nil {
		return "", err
	}

	deviceSigCOSE, err := signCOSESign1(deviceAlg, opts.DeviceSigner, opts.DeviceKeyID, deviceAuthBytes, true)
	if err != nil {
		return "", err
	}

	nsMap, err := encodeMDOCNameSpacesMap(doc.NameSpaces)
	if err != nil {
		return "", err
	}

	docEntry := map[string]any{
		"docType": doc.DocType,
		"issuerSigned": map[string]any{
			"nameSpaces": nsMap,
			"issuerAuth": doc.IssuerAuth,
		},
		"deviceSigned": map[string]any{
			"nameSpaces": CBORTag{
				Number:  CBORTagEncodedCBORBytes,
				Content: devNSBytes,
			},
			"deviceAuth": map[string]any{
				"deviceSignature": deviceSigCOSE,
			},
		},
	}

	deviceResponse := map[string]any{
		"version":   "1.0",
		"documents": []any{docEntry},
		"status":    int64(0),
	}
	respBytes, err := EncodeCBOR(deviceResponse)
	if err != nil {
		return "", fmt.Errorf("%w: encode DeviceResponse: %v", ErrInvalidMDOC, err)
	}
	return base64.RawURLEncoding.EncodeToString(respBytes), nil
}

// VerifyMDOCPresentation validates an ISO/IEC 18013-5 DeviceResponse CBOR presentation (`mso_mdoc`):
//  1. Verifies `IssuerAuth` COSE_Sign1 against trusted issuer public keys.
//  2. Validates MSO `version`, `digestAlgorithm` ("SHA-256"), `docType`, and `validityInfo` (`validFrom <= now <= validUntil`).
//  3. Recomputes `SHA-256(Tag24(IssuerSignedItemBytes))` for every disclosed element against `MSO.valueDigests`,
//     rejecting tampered values, forged/duplicate `digestID`s, or namespace swaps.
//  4. Verifies `DeviceSigned` detached COSE_Sign1 over `Tag24(["DeviceAuthentication", SessionTranscript, docType, Tag24(deviceNameSpaces)])`
//     against `MSO.deviceKeyInfo.deviceKey` bound to `(ClientID, ResponseURI, Nonce, JWKThumbprint)`.
//  5. Checks MSO `status` (`status_list`) via `opts.StatusListResolver` when present.
func VerifyMDOCPresentation(vpTokenB64 string, opts MDOCVerifyOptions) (*VerifiedMDOC, error) {
	raw, err := decodeBase64URLBounded(vpTokenB64, MaxCBORBytes)
	if err != nil {
		return nil, ErrInvalidMDOC
	}
	decoded, err := DecodeCBOR(raw)
	if err != nil {
		return nil, ErrInvalidMDOC
	}
	root, ok := decoded.(*CBORMap)
	if !ok || root == nil {
		return nil, ErrInvalidMDOC
	}

	verVal, ok := root.GetString("version")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	if verStr, ok := verVal.(string); !ok || verStr != "1.0" {
		return nil, ErrInvalidMDOC
	}
	if statusVal, hasStatus := root.GetString("status"); hasStatus {
		stInt, ok := cborAsInt64(statusVal)
		if !ok || stInt != 0 {
			return nil, ErrInvalidMDOC
		}
	}
	docsVal, ok := root.GetString("documents")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	docsArr, ok := docsVal.([]any)
	if !ok || len(docsArr) == 0 {
		return nil, ErrInvalidMDOC
	}
	docMap, ok := docsArr[0].(*CBORMap)
	if !ok || docMap == nil {
		return nil, ErrInvalidMDOC
	}

	docTypeVal, ok := docMap.GetString("docType")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	docType, ok := docTypeVal.(string)
	if !ok || strings.TrimSpace(docType) == "" {
		return nil, ErrInvalidMDOC
	}
	if expDT := strings.TrimSpace(opts.ExpectedDocType); expDT != "" && docType != expDT {
		return nil, fmt.Errorf("%w: docType %q does not match expected %q", ErrInvalidMDOC, docType, expDT)
	}

	trustedKeys, err := collectMDOCTrustedIssuerKeys(opts.TrustedIssuerKeys, opts.TrustedIssuerJWKs)
	if err != nil || len(trustedKeys) == 0 {
		return nil, fmt.Errorf("%w: no trusted issuer keys configured", ErrInvalidMDOC)
	}

	issuerSignedVal, ok := docMap.GetString("issuerSigned")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	issuerSignedMap, ok := issuerSignedVal.(*CBORMap)
	if !ok || issuerSignedMap == nil {
		return nil, ErrInvalidMDOC
	}

	issuerAuthVal, ok := issuerSignedMap.GetString("issuerAuth")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	issuerAuthArr, ok := issuerAuthVal.([]any)
	if !ok {
		return nil, ErrInvalidMDOC
	}

	msoPayloadBytes, _, err := verifyCOSESign1(issuerAuthArr, nil, trustedKeys)
	if err != nil {
		return nil, ErrInvalidMDOC
	}

	mso, err := decodeMobileSecurityObject(msoPayloadBytes)
	if err != nil {
		return nil, err
	}
	if mso.DocType != docType {
		return nil, fmt.Errorf("%w: MSO docType mismatch", ErrInvalidMDOC)
	}

	now := time.Now().UTC()
	if opts.Now != nil {
		now = opts.Now().UTC()
	}
	skew := opts.ClockSkew
	if skew < 0 {
		skew = 0
	}
	if now.Add(skew).Before(mso.ValidityInfo.ValidFrom) || now.Add(-skew).After(mso.ValidityInfo.ValidUntil) {
		return nil, fmt.Errorf("%w: mdoc outside validityInfo window", ErrInvalidMDOC)
	}

	// Verify every disclosed IssuerSignedItem against MSO.ValueDigests.
	disclosedClaims := make(map[string]map[string]any)
	if nsVal, hasNS := issuerSignedMap.GetString("nameSpaces"); hasNS && nsVal != nil {
		nsMap, ok := nsVal.(*CBORMap)
		if !ok {
			return nil, ErrInvalidMDOC
		}
		for _, nsEntry := range nsMap.Entries {
			nsName, ok := nsEntry.Key.(string)
			if !ok || strings.TrimSpace(nsName) == "" {
				return nil, ErrInvalidMDOC
			}
			expectedDigestsForNS, hasNSDigests := mso.ValueDigests[nsName]
			if !hasNSDigests {
				return nil, fmt.Errorf("%w: namespace %q missing from MSO valueDigests", ErrInvalidMDOC, nsName)
			}
			itemsArr, ok := nsEntry.Value.([]any)
			if !ok {
				return nil, ErrInvalidMDOC
			}

			seenDigestIDs := make(map[int64]struct{}, len(itemsArr))
			seenElemNames := make(map[string]struct{}, len(itemsArr))
			nsClaims := make(map[string]any, len(itemsArr))

			for _, rawElem := range itemsArr {
				tag, ok := rawElem.(CBORTag)
				if !ok || tag.Number != CBORTagEncodedCBORBytes {
					return nil, fmt.Errorf("%w: IssuerSignedItem must be wrapped in CBOR Tag 24", ErrInvalidMDOC)
				}
				itemBytes, ok := tag.Content.([]byte)
				if !ok || len(itemBytes) == 0 {
					return nil, ErrInvalidMDOC
				}

				canonicalTag24, err := EncodeCBOR(CBORTag{
					Number:  CBORTagEncodedCBORBytes,
					Content: itemBytes,
				})
				if err != nil {
					return nil, ErrInvalidMDOC
				}
				computedDigest := sha256.Sum256(canonicalTag24)

				parsedItem, err := decodeIssuerSignedItemBytes(itemBytes)
				if err != nil {
					return nil, err
				}
				if _, dup := seenDigestIDs[parsedItem.DigestID]; dup {
					return nil, fmt.Errorf("%w: duplicate digestID %d in namespace %q", ErrInvalidMDOC, parsedItem.DigestID, nsName)
				}
				seenDigestIDs[parsedItem.DigestID] = struct{}{}

				if _, dup := seenElemNames[parsedItem.ElementIdentifier]; dup {
					return nil, fmt.Errorf("%w: duplicate elementIdentifier %q in namespace %q", ErrInvalidMDOC, parsedItem.ElementIdentifier, nsName)
				}
				seenElemNames[parsedItem.ElementIdentifier] = struct{}{}

				expectedDigest, ok := expectedDigestsForNS[parsedItem.DigestID]
				if !ok || len(expectedDigest) != sha256.Size || subtle.ConstantTimeCompare(computedDigest[:], expectedDigest) != 1 {
					return nil, fmt.Errorf("%w: valueDigest mismatch for %s/%s (digestID=%d)", ErrInvalidMDOC, nsName, parsedItem.ElementIdentifier, parsedItem.DigestID)
				}

				nsClaims[parsedItem.ElementIdentifier] = parsedItem.ElementValue
			}
			disclosedClaims[nsName] = nsClaims
		}
	}

	// Verify DeviceSigned COSE_Sign1 holder binding against MSO.DeviceKey & SessionTranscript.
	deviceSignedVal, ok := docMap.GetString("deviceSigned")
	if !ok {
		return nil, fmt.Errorf("%w: missing deviceSigned", ErrInvalidMDOC)
	}
	deviceSignedMap, ok := deviceSignedVal.(*CBORMap)
	if !ok || deviceSignedMap == nil {
		return nil, ErrInvalidMDOC
	}

	devNSRaw, ok := deviceSignedMap.GetString("nameSpaces")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	devNSTag, ok := devNSRaw.(CBORTag)
	if !ok || devNSTag.Number != CBORTagEncodedCBORBytes {
		return nil, fmt.Errorf("%w: deviceSigned.nameSpaces must be CBOR Tag 24", ErrInvalidMDOC)
	}
	devNSBytes, ok := devNSTag.Content.([]byte)
	if !ok || len(devNSBytes) == 0 {
		return nil, ErrInvalidMDOC
	}
	decodedDevNS, err := DecodeCBOR(devNSBytes)
	if err != nil {
		return nil, ErrInvalidMDOC
	}
	devNSMap, ok := decodedDevNS.(*CBORMap)
	if !ok {
		return nil, ErrInvalidMDOC
	}

	deviceAuthVal, ok := deviceSignedMap.GetString("deviceAuth")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	deviceAuthMap, ok := deviceAuthVal.(*CBORMap)
	if !ok || deviceAuthMap == nil {
		return nil, ErrInvalidMDOC
	}
	deviceSigVal, ok := deviceAuthMap.GetString("deviceSignature")
	if !ok {
		return nil, fmt.Errorf("%w: missing deviceSignature", ErrInvalidMDOC)
	}
	deviceSigArr, ok := deviceSigVal.([]any)
	if !ok {
		return nil, ErrInvalidMDOC
	}

	sessionTranscript, _, err := ComputeMDOCSessionTranscript(
		opts.ClientID,
		opts.ResponseURI,
		opts.Nonce,
		opts.JWKThumbprint,
	)
	if err != nil {
		return nil, err
	}
	deviceAuthBytes, err := buildDeviceAuthenticationBytes(sessionTranscript, docType, devNSBytes)
	if err != nil {
		return nil, err
	}

	if _, _, err := verifyCOSESign1(deviceSigArr, deviceAuthBytes, []crypto.PublicKey{mso.DeviceKey}); err != nil {
		return nil, fmt.Errorf("%w: deviceSignature verification failed", ErrInvalidMDOC)
	}

	// Check optional MSO credential status (draft-ietf-oauth-status-list).
	if mso.Status != nil && opts.StatusListResolver != nil {
		if _, err := CheckCredentialStatusRef(*mso.Status, opts.StatusListResolver); err != nil {
			return nil, err
		}
	}

	devNSGo := make(map[string]map[string]any)
	for _, entry := range devNSMap.Entries {
		nsKey, ok := entry.Key.(string)
		if !ok {
			continue
		}
		if inner, ok := cborValueToGoNative(entry.Value).(map[string]any); ok {
			devNSGo[nsKey] = inner
		}
	}

	devJWK, _, _ := publicJWKFromSignerOrVerifier(mso.DeviceKey, "")
	var statusCopy *StatusListReference
	if mso.Status != nil {
		cp := *mso.Status
		statusCopy = &cp
	}

	return &VerifiedMDOC{
		DocType:          docType,
		NameSpaces:       disclosedClaims,
		DeviceNameSpaces: devNSGo,
		ValidityInfo:     mso.ValidityInfo,
		DeviceKeyJWK:     devJWK,
		Status:           statusCopy,
	}, nil
}

// ============================================================================
// Internal ISO/IEC 18013-5 & RFC 9052 COSE_Sign1 / COSE_Key Helpers
// ============================================================================

func buildDeviceAuthenticationBytes(sessionTranscript []any, docType string, devNSBytes []byte) ([]byte, error) {
	deviceAuth := []any{
		"DeviceAuthentication",
		sessionTranscript,
		docType,
		CBORTag{
			Number:  CBORTagEncodedCBORBytes,
			Content: devNSBytes,
		},
	}
	innerBytes, err := EncodeCBOR(deviceAuth)
	if err != nil {
		return nil, fmt.Errorf("%w: encode DeviceAuthentication: %v", ErrInvalidMDOC, err)
	}
	wrapped, err := EncodeCBOR(CBORTag{
		Number:  CBORTagEncodedCBORBytes,
		Content: innerBytes,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: encode DeviceAuthenticationBytes Tag24: %v", ErrInvalidMDOC, err)
	}
	return wrapped, nil
}

func encodeMDOCNameSpacesMap(ns map[string][]IssuerSignedItem) (map[string]any, error) {
	out := make(map[string]any, len(ns))
	for nsName, items := range ns {
		arr := make([]any, 0, len(items))
		for _, item := range items {
			rawBytes := item.RawItemBytes
			if len(rawBytes) == 0 {
				var err error
				rawBytes, err = EncodeCBOR(map[string]any{
					"digestID":          item.DigestID,
					"random":            item.Random,
					"elementIdentifier": item.ElementIdentifier,
					"elementValue":      normalizeMDOCValueForCBOR(item.ElementValue),
				})
				if err != nil {
					return nil, fmt.Errorf("%w: %v", ErrInvalidMDOC, err)
				}
			}
			arr = append(arr, CBORTag{
				Number:  CBORTagEncodedCBORBytes,
				Content: rawBytes,
			})
		}
		out[nsName] = arr
	}
	return out, nil
}

func parseMDOCDocumentMap(docMap *CBORMap) (*MDOCDocument, error) {
	dtVal, ok := docMap.GetString("docType")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	docType, ok := dtVal.(string)
	if !ok || strings.TrimSpace(docType) == "" {
		return nil, ErrInvalidMDOC
	}
	isVal, ok := docMap.GetString("issuerSigned")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	isMap, ok := isVal.(*CBORMap)
	if !ok || isMap == nil {
		return nil, ErrInvalidMDOC
	}
	iaVal, ok := isMap.GetString("issuerAuth")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	iaArr, ok := iaVal.([]any)
	if !ok || len(iaArr) != 4 {
		return nil, ErrInvalidMDOC
	}

	var mso *MobileSecurityObject
	if payloadBytes, ok := iaArr[2].([]byte); ok && len(payloadBytes) > 0 {
		mso, _ = decodeMobileSecurityObject(payloadBytes)
	}

	parsedNS := make(map[string][]IssuerSignedItem)
	if nsVal, hasNS := isMap.GetString("nameSpaces"); hasNS && nsVal != nil {
		nsMap, ok := nsVal.(*CBORMap)
		if !ok {
			return nil, ErrInvalidMDOC
		}
		for _, entry := range nsMap.Entries {
			nsName, ok := entry.Key.(string)
			if !ok || strings.TrimSpace(nsName) == "" {
				return nil, ErrInvalidMDOC
			}
			arr, ok := entry.Value.([]any)
			if !ok {
				return nil, ErrInvalidMDOC
			}
			items := make([]IssuerSignedItem, 0, len(arr))
			for _, elem := range arr {
				tag, ok := elem.(CBORTag)
				if !ok || tag.Number != CBORTagEncodedCBORBytes {
					return nil, ErrInvalidMDOC
				}
				itemBytes, ok := tag.Content.([]byte)
				if !ok || len(itemBytes) == 0 {
					return nil, ErrInvalidMDOC
				}
				item, err := decodeIssuerSignedItemBytes(itemBytes)
				if err != nil {
					return nil, err
				}
				items = append(items, item)
			}
			parsedNS[nsName] = items
		}
	}

	return &MDOCDocument{
		DocType:    docType,
		NameSpaces: parsedNS,
		IssuerAuth: iaArr,
		MSO:        mso,
	}, nil
}

func decodeIssuerSignedItemBytes(itemBytes []byte) (IssuerSignedItem, error) {
	decoded, err := DecodeCBOR(itemBytes)
	if err != nil {
		return IssuerSignedItem{}, ErrInvalidMDOC
	}
	m, ok := decoded.(*CBORMap)
	if !ok || m == nil {
		return IssuerSignedItem{}, ErrInvalidMDOC
	}
	digVal, ok := m.GetString("digestID")
	if !ok {
		return IssuerSignedItem{}, ErrInvalidMDOC
	}
	digID, ok := cborAsInt64(digVal)
	if !ok || digID < 0 {
		return IssuerSignedItem{}, ErrInvalidMDOC
	}
	rndVal, ok := m.GetString("random")
	if !ok {
		return IssuerSignedItem{}, ErrInvalidMDOC
	}
	rndBytes, ok := rndVal.([]byte)
	if !ok || len(rndBytes) < minMDOCRandomSaltBytes {
		return IssuerSignedItem{}, fmt.Errorf("%w: IssuerSignedItem random salt shorter than 16 bytes", ErrInvalidMDOC)
	}
	idVal, ok := m.GetString("elementIdentifier")
	if !ok {
		return IssuerSignedItem{}, ErrInvalidMDOC
	}
	elemID, ok := idVal.(string)
	if !ok || strings.TrimSpace(elemID) == "" {
		return IssuerSignedItem{}, ErrInvalidMDOC
	}
	elemVal, hasElemVal := m.GetString("elementValue")
	if !hasElemVal {
		return IssuerSignedItem{}, ErrInvalidMDOC
	}

	return IssuerSignedItem{
		DigestID:          digID,
		Random:            bytes.Clone(rndBytes),
		ElementIdentifier: elemID,
		ElementValue:      cborValueToGoNative(elemVal),
		RawItemBytes:      bytes.Clone(itemBytes),
	}, nil
}

func decodeMobileSecurityObject(msoPayload []byte) (*MobileSecurityObject, error) {
	decoded, err := DecodeCBOR(msoPayload)
	if err != nil {
		return nil, ErrInvalidMDOC
	}
	if tag, ok := decoded.(CBORTag); ok && tag.Number == CBORTagEncodedCBORBytes {
		innerBytes, ok := tag.Content.([]byte)
		if !ok || len(innerBytes) == 0 {
			return nil, ErrInvalidMDOC
		}
		decoded, err = DecodeCBOR(innerBytes)
		if err != nil {
			return nil, ErrInvalidMDOC
		}
	}
	m, ok := decoded.(*CBORMap)
	if !ok || m == nil {
		return nil, ErrInvalidMDOC
	}

	verVal, _ := m.GetString("version")
	verStr, _ := verVal.(string)
	if verStr != "1.0" {
		return nil, ErrInvalidMDOC
	}
	algVal, _ := m.GetString("digestAlgorithm")
	algStr, _ := algVal.(string)
	if algStr != "SHA-256" {
		return nil, ErrInvalidMDOC
	}
	dtVal, _ := m.GetString("docType")
	docType, _ := dtVal.(string)
	if strings.TrimSpace(docType) == "" {
		return nil, ErrInvalidMDOC
	}

	vdVal, ok := m.GetString("valueDigests")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	vdMap, ok := vdVal.(*CBORMap)
	if !ok || vdMap == nil || vdMap.Len() == 0 {
		return nil, ErrInvalidMDOC
	}
	valueDigests := make(map[string]map[int64][]byte, vdMap.Len())
	for _, nsEntry := range vdMap.Entries {
		nsName, ok := nsEntry.Key.(string)
		if !ok || strings.TrimSpace(nsName) == "" {
			return nil, ErrInvalidMDOC
		}
		digMap, ok := nsEntry.Value.(*CBORMap)
		if !ok || digMap == nil {
			return nil, ErrInvalidMDOC
		}
		nsDigests := make(map[int64][]byte, digMap.Len())
		for _, dEntry := range digMap.Entries {
			dID, ok := cborAsInt64(dEntry.Key)
			if !ok || dID < 0 {
				return nil, ErrInvalidMDOC
			}
			dBytes, ok := dEntry.Value.([]byte)
			if !ok || len(dBytes) != sha256.Size {
				return nil, ErrInvalidMDOC
			}
			nsDigests[dID] = bytes.Clone(dBytes)
		}
		valueDigests[nsName] = nsDigests
	}

	dkiVal, ok := m.GetString("deviceKeyInfo")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	dkiMap, ok := dkiVal.(*CBORMap)
	if !ok || dkiMap == nil {
		return nil, ErrInvalidMDOC
	}
	dkVal, ok := dkiMap.GetString("deviceKey")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	dkMap, ok := dkVal.(*CBORMap)
	if !ok || dkMap == nil {
		return nil, ErrInvalidMDOC
	}
	devPub, devCOSEMap, err := parseMDOCDeviceCOSEKeyMap(dkMap)
	if err != nil {
		return nil, err
	}

	viVal, ok := m.GetString("validityInfo")
	if !ok {
		return nil, ErrInvalidMDOC
	}
	viMap, ok := viVal.(*CBORMap)
	if !ok || viMap == nil {
		return nil, ErrInvalidMDOC
	}
	signedTime, err1 := parseCBORTimestampField(viMap, "signed")
	validFromTime, err2 := parseCBORTimestampField(viMap, "validFrom")
	validUntilTime, err3 := parseCBORTimestampField(viMap, "validUntil")
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, ErrInvalidMDOC
	}

	var statusRef *StatusListReference
	if stVal, hasStatus := m.GetString("status"); hasStatus && stVal != nil {
		stMap, ok := stVal.(*CBORMap)
		if !ok {
			return nil, ErrInvalidMDOC
		}
		if slVal, hasSL := stMap.GetString("status_list"); hasSL && slVal != nil {
			slMap, ok := slVal.(*CBORMap)
			if !ok {
				return nil, ErrInvalidMDOC
			}
			idxVal, ok1 := slMap.GetString("idx")
			uriVal, ok2 := slMap.GetString("uri")
			idxInt, okIdx := cborAsInt64(idxVal)
			uriStr, okURI := uriVal.(string)
			if !ok1 || !ok2 || !okIdx || !okURI || idxInt < 0 || strings.TrimSpace(uriStr) == "" {
				return nil, ErrInvalidStatusList
			}
			statusRef = &StatusListReference{
				Idx: int(idxInt),
				URI: strings.TrimSpace(uriStr),
			}
		}
	}

	return &MobileSecurityObject{
		Version:         verStr,
		DigestAlgorithm: algStr,
		ValueDigests:    valueDigests,
		DeviceKey:       devPub,
		DeviceKeyCOSE:   devCOSEMap,
		DocType:         docType,
		ValidityInfo: MDOCValidityInfo{
			Signed:     signedTime,
			ValidFrom:  validFromTime,
			ValidUntil: validUntilTime,
		},
		Status: statusRef,
	}, nil
}

func parseCBORTimestampField(m *CBORMap, field string) (time.Time, error) {
	v, ok := m.GetString(field)
	if !ok {
		return time.Time{}, ErrInvalidMDOC
	}
	if tag, isTag := v.(CBORTag); isTag {
		if tag.Number != CBORTagDateTimeString {
			return time.Time{}, ErrInvalidMDOC
		}
		v = tag.Content
	}
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return time.Time{}, ErrInvalidMDOC
	}
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		ts, err = time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return time.Time{}, ErrInvalidMDOC
		}
	}
	return ts.UTC(), nil
}

func normalizeMDOCValueForCBOR(v any) any {
	switch val := v.(type) {
	case map[string]string:
		out := make(map[string]any, len(val))
		for k, s := range val {
			out[k] = s
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, elem := range val {
			out[k] = normalizeMDOCValueForCBOR(elem)
		}
		return out
	case []map[string]any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = normalizeMDOCValueForCBOR(elem)
		}
		return out
	case time.Time:
		return CBORTag{Number: CBORTagDateTimeString, Content: val.UTC().Format(time.RFC3339)}
	default:
		return v
	}
}

func cborValueToGoNative(v any) any {
	switch val := v.(type) {
	case CBORTag:
		switch val.Number {
		case CBORTagDateTimeString, CBORTagFullDate:
			if s, ok := val.Content.(string); ok {
				return s
			}
		}
		return cborValueToGoNative(val.Content)
	case *CBORMap:
		if val == nil {
			return map[string]any{}
		}
		out := make(map[string]any, len(val.Entries))
		for _, e := range val.Entries {
			ks, ok := e.Key.(string)
			if !ok {
				ks = fmt.Sprint(e.Key)
			}
			out[ks] = cborValueToGoNative(e.Value)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = cborValueToGoNative(elem)
		}
		return out
	default:
		return val
	}
}

func coseAlgForSigner(signer crypto.Signer) (int64, error) {
	switch k := signer.(type) {
	case *ecdsa.PrivateKey:
		if k == nil || k.Curve != elliptic.P256() {
			return 0, ErrInvalidMDOC
		}
		return COSEAlgES256, nil
	case ed25519.PrivateKey:
		if len(k) != ed25519.PrivateKeySize {
			return 0, ErrInvalidMDOC
		}
		return COSEAlgEdDSA, nil
	default:
		return 0, ErrInvalidMDOC
	}
}

func resolveMDOCDevicePublicKey(input any) (crypto.PublicKey, map[int64]any, error) {
	switch k := input.(type) {
	case *ecdsa.PublicKey:
		if k == nil || k.Curve != elliptic.P256() {
			return nil, nil, ErrInvalidMDOC
		}
		var xBuf, yBuf [32]byte
		k.X.FillBytes(xBuf[:])
		k.Y.FillBytes(yBuf[:])
		uncompressed := make([]byte, 65)
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xBuf[:])
		copy(uncompressed[33:65], yBuf[:])
		if _, err := ecdh.P256().NewPublicKey(uncompressed); err != nil {
			return nil, nil, ErrInvalidMDOC
		}
		return k, map[int64]any{
			1:  int64(2),
			3:  COSEAlgES256,
			-1: int64(1),
			-2: bytes.Clone(xBuf[:]),
			-3: bytes.Clone(yBuf[:]),
		}, nil

	case ed25519.PublicKey:
		if len(k) != ed25519.PublicKeySize {
			return nil, nil, ErrInvalidMDOC
		}
		return ed25519.PublicKey(bytes.Clone(k)), map[int64]any{
			1:  int64(1),
			3:  COSEAlgEdDSA,
			-1: int64(6),
			-2: bytes.Clone(k),
		}, nil

	case map[string]any:
		pub, err := parseJWKToPublicKey(k)
		if err != nil {
			return nil, nil, err
		}
		return resolveMDOCDevicePublicKey(pub)

	case []byte:
		decoded, err := DecodeCBOR(k)
		if err != nil {
			return nil, nil, ErrInvalidMDOC
		}
		m, ok := decoded.(*CBORMap)
		if !ok {
			return nil, nil, ErrInvalidMDOC
		}
		return parseMDOCDeviceCOSEKeyMap(m)

	default:
		return nil, nil, ErrInvalidMDOC
	}
}

func parseMDOCDeviceCOSEKeyMap(m *CBORMap) (crypto.PublicKey, map[int64]any, error) {
	ktyVal, ok := m.GetInt(1)
	if !ok {
		return nil, nil, ErrInvalidMDOC
	}
	kty, ok := cborAsInt64(ktyVal)
	if !ok {
		return nil, nil, ErrInvalidMDOC
	}
	crvVal, ok := m.GetInt(-1)
	if !ok {
		return nil, nil, ErrInvalidMDOC
	}
	crv, ok := cborAsInt64(crvVal)
	if !ok {
		return nil, nil, ErrInvalidMDOC
	}

	switch {
	case kty == 2 && crv == 1:
		if algVal, hasAlg := m.GetInt(3); hasAlg {
			if alg, ok := cborAsInt64(algVal); !ok || alg != COSEAlgES256 {
				return nil, nil, ErrInvalidMDOC
			}
		}
		xBytes, ok1 := getCBORBytes(m, -2)
		yBytes, ok2 := getCBORBytes(m, -3)
		if !ok1 || !ok2 || len(xBytes) != 32 || len(yBytes) != 32 {
			return nil, nil, ErrInvalidMDOC
		}
		uncompressed := make([]byte, 65)
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xBytes)
		copy(uncompressed[33:65], yBytes)
		if _, err := ecdh.P256().NewPublicKey(uncompressed); err != nil {
			return nil, nil, ErrInvalidMDOC
		}
		pub := &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}
		return pub, map[int64]any{
			1:  int64(2),
			3:  COSEAlgES256,
			-1: int64(1),
			-2: bytes.Clone(xBytes),
			-3: bytes.Clone(yBytes),
		}, nil

	case kty == 1 && crv == 6:
		if algVal, hasAlg := m.GetInt(3); hasAlg {
			if alg, ok := cborAsInt64(algVal); !ok || alg != COSEAlgEdDSA {
				return nil, nil, ErrInvalidMDOC
			}
		}
		xBytes, ok := getCBORBytes(m, -2)
		if !ok || len(xBytes) != ed25519.PublicKeySize {
			return nil, nil, ErrInvalidMDOC
		}
		pub := ed25519.PublicKey(bytes.Clone(xBytes))
		return pub, map[int64]any{
			1:  int64(1),
			3:  COSEAlgEdDSA,
			-1: int64(6),
			-2: bytes.Clone(xBytes),
		}, nil

	default:
		return nil, nil, ErrInvalidMDOC
	}
}

func signCOSESign1(alg int64, signer crypto.Signer, keyID string, payload []byte, detached bool) ([]any, error) {
	protectedBytes, err := EncodeCBOR(map[int64]any{1: alg})
	if err != nil {
		return nil, err
	}
	unprotected := map[int64]any{}
	if trimmedKID := strings.TrimSpace(keyID); trimmedKID != "" {
		unprotected[4] = []byte(trimmedKID)
	}

	toBeSigned, err := EncodeCBOR([]any{
		"Signature1",
		protectedBytes,
		[]byte{},
		payload,
	})
	if err != nil {
		return nil, err
	}

	var sigBytes []byte
	switch alg {
	case COSEAlgES256:
		ecPriv, ok := signer.(*ecdsa.PrivateKey)
		if !ok || ecPriv == nil || ecPriv.Curve != elliptic.P256() {
			return nil, ErrInvalidMDOC
		}
		sum := sha256.Sum256(toBeSigned)
		rInt, sInt, err := ecdsa.Sign(rand.Reader, ecPriv, sum[:])
		if err != nil {
			return nil, err
		}
		sigBytes = make([]byte, 64)
		rInt.FillBytes(sigBytes[0:32])
		sInt.FillBytes(sigBytes[32:64])

	case COSEAlgEdDSA:
		edPriv, ok := signer.(ed25519.PrivateKey)
		if !ok || len(edPriv) != ed25519.PrivateKeySize {
			return nil, ErrInvalidMDOC
		}
		sigBytes = ed25519.Sign(edPriv, toBeSigned)

	default:
		return nil, ErrInvalidMDOC
	}

	var payloadElem any = bytes.Clone(payload)
	if detached {
		payloadElem = nil
	}
	return []any{protectedBytes, unprotected, payloadElem, sigBytes}, nil
}

func verifyCOSESign1(coseArr []any, detachedPayload []byte, trustedKeys []crypto.PublicKey) ([]byte, int64, error) {
	if len(coseArr) != 4 || len(trustedKeys) == 0 {
		return nil, 0, ErrInvalidMDOC
	}
	protectedBytes, ok := coseArr[0].([]byte)
	if !ok || len(protectedBytes) == 0 {
		return nil, 0, ErrInvalidMDOC
	}
	if _, ok := coseArr[1].(*CBORMap); !ok {
		return nil, 0, ErrInvalidMDOC
	}

	protDecoded, err := DecodeCBOR(protectedBytes)
	if err != nil {
		return nil, 0, ErrInvalidMDOC
	}
	protMap, ok := protDecoded.(*CBORMap)
	if !ok || protMap == nil {
		return nil, 0, ErrInvalidMDOC
	}
	algVal, ok := protMap.GetInt(1)
	if !ok {
		return nil, 0, ErrInvalidMDOC
	}
	alg, ok := cborAsInt64(algVal)
	if !ok || (alg != COSEAlgES256 && alg != COSEAlgEdDSA) {
		return nil, 0, ErrInvalidMDOC
	}

	var payloadBytes []byte
	if detachedPayload != nil {
		if coseArr[2] != nil {
			attached, ok := coseArr[2].([]byte)
			if !ok || !bytes.Equal(attached, detachedPayload) {
				return nil, 0, ErrInvalidMDOC
			}
		}
		payloadBytes = detachedPayload
	} else {
		attached, ok := coseArr[2].([]byte)
		if !ok || len(attached) == 0 {
			return nil, 0, ErrInvalidMDOC
		}
		payloadBytes = attached
	}

	sigBytes, ok := coseArr[3].([]byte)
	if !ok || len(sigBytes) != 64 {
		return nil, 0, ErrInvalidMDOC
	}

	toBeSigned, err := EncodeCBOR([]any{
		"Signature1",
		protectedBytes,
		[]byte{},
		payloadBytes,
	})
	if err != nil {
		return nil, 0, ErrInvalidMDOC
	}

	for _, key := range trustedKeys {
		switch alg {
		case COSEAlgES256:
			ecPub, ok := key.(*ecdsa.PublicKey)
			if !ok || ecPub == nil || ecPub.Curve != elliptic.P256() {
				continue
			}
			rInt := new(big.Int).SetBytes(sigBytes[0:32])
			sInt := new(big.Int).SetBytes(sigBytes[32:64])
			if rInt.Sign() <= 0 || sInt.Sign() <= 0 {
				continue
			}
			sum := sha256.Sum256(toBeSigned)
			if ecdsa.Verify(ecPub, sum[:], rInt, sInt) {
				return payloadBytes, alg, nil
			}
		case COSEAlgEdDSA:
			edPub, ok := key.(ed25519.PublicKey)
			if !ok || len(edPub) != ed25519.PublicKeySize {
				continue
			}
			if ed25519.Verify(edPub, toBeSigned, sigBytes) {
				return payloadBytes, alg, nil
			}
		}
	}
	return nil, 0, ErrInvalidMDOC
}

func collectMDOCTrustedIssuerKeys(keys []crypto.PublicKey, jwks []map[string]any) ([]crypto.PublicKey, error) {
	out := make([]crypto.PublicKey, 0, len(keys)+len(jwks))
	for _, k := range keys {
		if k != nil {
			out = append(out, k)
		}
	}
	for _, jwk := range jwks {
		if len(jwk) == 0 {
			continue
		}
		pub, err := parseJWKToPublicKey(jwk)
		if err == nil && pub != nil {
			out = append(out, pub)
		}
	}
	return out, nil
}

func parseJWKToPublicKey(jwk map[string]any) (crypto.PublicKey, error) {
	kty, _ := jwk["kty"].(string)
	crv, _ := jwk["crv"].(string)
	switch {
	case kty == "EC" && crv == "P-256":
		xStr, _ := jwk["x"].(string)
		yStr, _ := jwk["y"].(string)
		xBytes, err1 := base64.RawURLEncoding.DecodeString(xStr)
		yBytes, err2 := base64.RawURLEncoding.DecodeString(yStr)
		if err1 != nil || err2 != nil || len(xBytes) != 32 || len(yBytes) != 32 {
			return nil, ErrInvalidMDOC
		}
		uncompressed := make([]byte, 65)
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xBytes)
		copy(uncompressed[33:65], yBytes)
		if _, err := ecdh.P256().NewPublicKey(uncompressed); err != nil {
			return nil, ErrInvalidMDOC
		}
		return &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}, nil

	case kty == "OKP" && crv == "Ed25519":
		xStr, _ := jwk["x"].(string)
		xBytes, err := base64.RawURLEncoding.DecodeString(xStr)
		if err != nil || len(xBytes) != ed25519.PublicKeySize {
			return nil, ErrInvalidMDOC
		}
		return ed25519.PublicKey(bytes.Clone(xBytes)), nil

	default:
		return nil, ErrInvalidMDOC
	}
}

func decodeBase64URLBounded(s string, maxBytes int) ([]byte, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || len(trimmed) > maxBytes*2 {
		return nil, ErrInvalidMDOC
	}
	// Accept raw base64url (canonical) and strip any trailing '=' padding if supplied.
	trimmed = strings.TrimRight(trimmed, "=")
	raw, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil || len(raw) == 0 || len(raw) > maxBytes {
		return nil, ErrInvalidMDOC
	}
	return raw, nil
}
