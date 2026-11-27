package iam

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// RoleMappingRule maps external IdP groups and attribute claims to RawGo tenant roles.
type RoleMappingRule struct {
	ID            string            `json:"id"`
	MatchGroup    string            `json:"match_group,omitempty"`
	MatchAttrs    map[string]string `json:"match_attrs,omitempty"`
	GrantRoles    []string          `json:"grant_roles"`
	TargetTenant  string            `json:"target_tenant,omitempty"`
}

// EvaluateJITRoles computes the deduplicated list of roles granted by rules for the given groups and attributes.
func EvaluateJITRoles(rules []RoleMappingRule, groups []string, attrs map[string]string) []string {
	var granted []string
	for _, rule := range rules {
		matched := true
		if strings.TrimSpace(rule.MatchGroup) != "" {
			groupFound := false
			for _, g := range groups {
				if strings.EqualFold(strings.TrimSpace(g), strings.TrimSpace(rule.MatchGroup)) {
					groupFound = true
					break
				}
			}
			if !groupFound {
				matched = false
			}
		}
		if matched && len(rule.MatchAttrs) > 0 {
			for k, expected := range rule.MatchAttrs {
				actual := ""
				if attrs != nil {
					actual = attrs[strings.ToLower(strings.TrimSpace(k))]
					if actual == "" {
						actual = attrs[strings.TrimSpace(k)]
					}
				}
				if !strings.EqualFold(strings.TrimSpace(actual), strings.TrimSpace(expected)) {
					matched = false
					break
				}
			}
		}
		if matched {
			for _, r := range rule.GrantRoles {
				role := strings.TrimSpace(r)
				if role != "" && !slices.Contains(granted, role) {
					granted = append(granted, role)
				}
			}
		}
	}
	return granted
}

// SAMLAttribute represents an attribute inside a SAML 2.0 AttributeStatement.
type SAMLAttribute struct {
	XMLName xml.Name `xml:"Attribute"`
	Name    string   `xml:"Name,attr"`
	Values  []string `xml:"AttributeValue"`
}

// SAMLAssertion represents a SAML 2.0 Assertion (`urn:oasis:names:tc:SAML:2.0:assertion`).
type SAMLAssertion struct {
	XMLName            xml.Name        `xml:"Assertion"`
	ID                 string          `xml:"ID,attr"`
	IssueInstant       string          `xml:"IssueInstant,attr"`
	Issuer             string          `xml:"Issuer"`
	SubjectNameID      string          `xml:"Subject>NameID"`
	InResponseTo       string          `xml:"Subject>SubjectConfirmation>InResponseTo,omitempty"`
	NotBefore          string          `xml:"Conditions>NotBefore"`
	NotOnOrAfter       string          `xml:"Conditions>NotOnOrAfter"`
	Audience           string          `xml:"Conditions>AudienceRestriction>Audience"`
	AuthnContextClass  string          `xml:"AuthnStatement>AuthnContext>AuthnContextClassRef"`
	SessionIndex       string          `xml:"AuthnStatement>SessionIndex,omitempty"`
	Attributes         []SAMLAttribute `xml:"AttributeStatement>Attribute"`
	SignatureAlgorithm string          `xml:"Signature>SignedInfo>SignatureMethod"`
	ReferenceURI       string          `xml:"Signature>SignedInfo>Reference>URI"`
	DigestValue        string          `xml:"Signature>SignedInfo>Reference>DigestValue"`
	SignatureValue     string          `xml:"Signature>SignatureValue"`
}

// SAMLResponse represents a SAML 2.0 Response envelope (`urn:oasis:names:tc:SAML:2.0:protocol`).
type SAMLResponse struct {
	XMLName      xml.Name        `xml:"Response"`
	ID           string          `xml:"ID,attr"`
	InResponseTo string          `xml:"InResponseTo,attr,omitempty"`
	Destination  string          `xml:"Destination,attr,omitempty"`
	IssueInstant string          `xml:"IssueInstant,attr"`
	Issuer       string          `xml:"Issuer"`
	StatusCode   string          `xml:"Status>StatusCode"`
	Assertions   []SAMLAssertion `xml:"Assertion"`
}

// CanonicalAssertionPayload produces the deterministic canonical byte representation of a SAMLAssertion
// bound to its ID, Issuer, Subject, Conditions, Audience, and sorted Attributes to prevent XML Signature Wrapping (XSW).
func CanonicalAssertionPayload(a SAMLAssertion) []byte {
	var sb strings.Builder
	sb.WriteString("SAML2-CANONICAL-V1\n")
	sb.WriteString("ID=" + strings.TrimSpace(a.ID) + "\n")
	sb.WriteString("Issuer=" + strings.TrimSpace(a.Issuer) + "\n")
	sb.WriteString("Subject=" + strings.TrimSpace(a.SubjectNameID) + "\n")
	sb.WriteString("NotBefore=" + strings.TrimSpace(a.NotBefore) + "\n")
	sb.WriteString("NotOnOrAfter=" + strings.TrimSpace(a.NotOnOrAfter) + "\n")
	sb.WriteString("Audience=" + strings.TrimSpace(a.Audience) + "\n")
	sb.WriteString("AuthnContext=" + strings.TrimSpace(a.AuthnContextClass) + "\n")

	attrs := slices.Clone(a.Attributes)
	sort.Slice(attrs, func(i, j int) bool {
		return attrs[i].Name < attrs[j].Name
	})
	for _, attr := range attrs {
		vals := slices.Clone(attr.Values)
		sort.Strings(vals)
		sb.WriteString("Attr:" + attr.Name + "=" + strings.Join(vals, ",") + "\n")
	}
	return []byte(sb.String())
}

// SignSAMLAssertion signs a SAMLAssertion using Ed25519 (if privKey is provided) or HMAC-SHA256 (with sharedSecret)
// and populates ReferenceURI (`#<AssertionID>`), DigestValue, and SignatureValue.
func SignSAMLAssertion(a *SAMLAssertion, sharedSecret []byte, edPriv ed25519.PrivateKey) error {
	if a == nil {
		return ErrSAMLInvalidSignature
	}
	if strings.TrimSpace(a.ID) == "" {
		a.ID = randomID("saml-assert")
	}
	canon := CanonicalAssertionPayload(*a)
	digest := sha256.Sum256(canon)
	a.ReferenceURI = "#" + a.ID
	a.DigestValue = base64.StdEncoding.EncodeToString(digest[:])

	if len(edPriv) == ed25519.PrivateKeySize {
		a.SignatureAlgorithm = "http://www.w3.org/2001/04/xmldsig-more#eddsa-ed25519"
		sig := ed25519.Sign(edPriv, canon)
		a.SignatureValue = base64.StdEncoding.EncodeToString(sig)
		return nil
	}
	if len(sharedSecret) == 0 {
		return ErrSAMLInvalidSignature
	}
	a.SignatureAlgorithm = "http://www.w3.org/2001/04/xmldsig-more#hmac-sha256"
	mac := hmac.New(sha256.New, sharedSecret)
	mac.Write(canon)
	a.SignatureValue = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return nil
}

// BuildSignedSAMLResponse serializes a signed SAML 2.0 Response XML document.
func BuildSignedSAMLResponse(respID, issuer, destination, inResponseTo string, assertion SAMLAssertion, sharedSecret []byte, edPriv ed25519.PrivateKey) ([]byte, error) {
	if err := SignSAMLAssertion(&assertion, sharedSecret, edPriv); err != nil {
		return nil, err
	}
	if strings.TrimSpace(respID) == "" {
		respID = randomID("saml-resp")
	}
	resp := SAMLResponse{
		ID:           respID,
		InResponseTo: inResponseTo,
		Destination:  destination,
		IssueInstant: time.Now().UTC().Format(time.RFC3339),
		Issuer:       issuer,
		StatusCode:   "urn:oasis:names:tc:SAML:2.0:status:Success",
		Assertions:   []SAMLAssertion{assertion},
	}
	return xml.MarshalIndent(resp, "", "  ")
}

// ValidatedSAMLPrincipal holds the verified claims extracted from a SAML 2.0 Assertion.
type ValidatedSAMLPrincipal struct {
	AssertionID  string              `json:"assertion_id"`
	Issuer       string              `json:"issuer"`
	SubjectEmail string              `json:"subject_email"`
	Audience     string              `json:"audience"`
	Groups       []string            `json:"groups,omitempty"`
	Attributes   map[string][]string `json:"attributes,omitempty"`
	GrantedRoles []string            `json:"granted_roles,omitempty"`
}

// SAMLServiceProvider validates SAML 2.0 Responses with XSW protection, clock-skew bounds, and replay prevention.
type SAMLServiceProvider struct {
	mu           sync.Mutex
	EntityID     string
	ACSURL       string
	AllowedIdPs  []string
	SharedSecret []byte
	Ed25519Pub   ed25519.PublicKey
	ClockSkew    time.Duration
	RoleRules    []RoleMappingRule
	seenIDs      map[string]time.Time
}

// NewSAMLServiceProvider creates a configured SAML 2.0 Service Provider validator.
func NewSAMLServiceProvider(entityID, acsURL string, allowedIdPs []string, sharedSecret []byte, edPub ed25519.PublicKey) *SAMLServiceProvider {
	return &SAMLServiceProvider{
		EntityID:     strings.TrimSpace(entityID),
		ACSURL:       strings.TrimSpace(acsURL),
		AllowedIdPs:  slices.Clone(allowedIdPs),
		SharedSecret: slices.Clone(sharedSecret),
		Ed25519Pub:   slices.Clone(edPub),
		ClockSkew:    2 * time.Minute,
		seenIDs:      make(map[string]time.Time),
	}
}

// ValidateSAMLResponse parses and validates a SAML 2.0 XML Response at time `now`.
func (sp *SAMLServiceProvider) ValidateSAMLResponse(rawXML []byte, now time.Time) (ValidatedSAMLPrincipal, error) {
	var resp SAMLResponse
	if err := xml.Unmarshal(rawXML, &resp); err != nil {
		return ValidatedSAMLPrincipal{}, fmt.Errorf("%w: XML decode failed: %v", ErrSAMLInvalidSignature, err)
	}
	if resp.StatusCode != "urn:oasis:names:tc:SAML:2.0:status:Success" {
		return ValidatedSAMLPrincipal{}, fmt.Errorf("%w: non-success StatusCode %q", ErrSAMLInvalidSignature, resp.StatusCode)
	}
	// XSW (XML Signature Wrapping) defense: require exactly 1 Assertion in the Response envelope
	if len(resp.Assertions) != 1 {
		return ValidatedSAMLPrincipal{}, fmt.Errorf("%w: expected exactly 1 Assertion (XSW guard), got %d", ErrSAMLInvalidSignature, len(resp.Assertions))
	}
	a := resp.Assertions[0]
	if strings.TrimSpace(a.ID) == "" || a.ReferenceURI != "#"+a.ID {
		return ValidatedSAMLPrincipal{}, fmt.Errorf("%w: ReferenceURI %q does not match Assertion ID %q (XSW guard)", ErrSAMLInvalidSignature, a.ReferenceURI, a.ID)
	}
	if len(sp.AllowedIdPs) > 0 && !slices.Contains(sp.AllowedIdPs, strings.TrimSpace(a.Issuer)) {
		return ValidatedSAMLPrincipal{}, fmt.Errorf("%w: untrusted IdP Issuer %q", ErrSAMLInvalidSignature, a.Issuer)
	}

	// Verify canonical digest & cryptographic signature
	canon := CanonicalAssertionPayload(a)
	digest := sha256.Sum256(canon)
	expectedDigestB64 := base64.StdEncoding.EncodeToString(digest[:])
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(a.DigestValue)), []byte(expectedDigestB64)) != 1 {
		return ValidatedSAMLPrincipal{}, fmt.Errorf("%w: canonical digest mismatch", ErrSAMLInvalidSignature)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(a.SignatureValue))
	if err != nil {
		return ValidatedSAMLPrincipal{}, ErrSAMLInvalidSignature
	}
	switch a.SignatureAlgorithm {
	case "http://www.w3.org/2001/04/xmldsig-more#eddsa-ed25519":
		if len(sp.Ed25519Pub) != ed25519.PublicKeySize || !ed25519.Verify(sp.Ed25519Pub, canon, sigBytes) {
			return ValidatedSAMLPrincipal{}, ErrSAMLInvalidSignature
		}
	case "http://www.w3.org/2001/04/xmldsig-more#hmac-sha256":
		if len(sp.SharedSecret) == 0 {
			return ValidatedSAMLPrincipal{}, ErrSAMLInvalidSignature
		}
		mac := hmac.New(sha256.New, sp.SharedSecret)
		mac.Write(canon)
		if !hmac.Equal(sigBytes, mac.Sum(nil)) {
			return ValidatedSAMLPrincipal{}, ErrSAMLInvalidSignature
		}
	default:
		return ValidatedSAMLPrincipal{}, fmt.Errorf("%w: unsupported signature algorithm %q", ErrSAMLInvalidSignature, a.SignatureAlgorithm)
	}

	// Verify AudienceRestriction
	if sp.EntityID != "" && strings.TrimSpace(a.Audience) != sp.EntityID {
		return ValidatedSAMLPrincipal{}, fmt.Errorf("%w: audience %q != expected %q", ErrSAMLAudienceMismatch, a.Audience, sp.EntityID)
	}

	// Verify NotBefore and NotOnOrAfter with clock skew
	if now.IsZero() {
		now = time.Now().UTC()
	}
	skew := sp.ClockSkew
	if skew <= 0 {
		skew = 2 * time.Minute
	}
	if strings.TrimSpace(a.NotBefore) != "" {
		nb, err := time.Parse(time.RFC3339, strings.TrimSpace(a.NotBefore))
		if err != nil || now.Add(skew).Before(nb) {
			return ValidatedSAMLPrincipal{}, ErrSAMLExpiredAssertion
		}
	}
	if strings.TrimSpace(a.NotOnOrAfter) != "" {
		noa, err := time.Parse(time.RFC3339, strings.TrimSpace(a.NotOnOrAfter))
		if err != nil || !now.Add(-skew).Before(noa) {
			return ValidatedSAMLPrincipal{}, ErrSAMLExpiredAssertion
		}
	}

	// Replay check on Assertion ID
	sp.mu.Lock()
	if _, seen := sp.seenIDs[a.ID]; seen {
		sp.mu.Unlock()
		return ValidatedSAMLPrincipal{}, ErrSAMLReplayDetected
	}
	sp.seenIDs[a.ID] = now
	sp.mu.Unlock()

	attrMap := make(map[string][]string)
	flatAttrs := make(map[string]string)
	var groups []string
	for _, attr := range a.Attributes {
		attrMap[attr.Name] = slices.Clone(attr.Values)
		if len(attr.Values) > 0 {
			flatAttrs[strings.ToLower(attr.Name)] = attr.Values[0]
		}
		if strings.EqualFold(attr.Name, "groups") || strings.EqualFold(attr.Name, "memberOf") {
			groups = append(groups, attr.Values...)
		}
	}
	granted := EvaluateJITRoles(sp.RoleRules, groups, flatAttrs)

	return ValidatedSAMLPrincipal{
		AssertionID:  a.ID,
		Issuer:       strings.TrimSpace(a.Issuer),
		SubjectEmail: strings.ToLower(strings.TrimSpace(a.SubjectNameID)),
		Audience:     strings.TrimSpace(a.Audience),
		Groups:       groups,
		Attributes:   attrMap,
		GrantedRoles: granted,
	}, nil
}

// ExternalDirectoryUser represents an upstream corporate directory user snapshot entry.
type ExternalDirectoryUser struct {
	ExternalID  string   `json:"external_id"`
	UserName    string   `json:"user_name"`
	DisplayName string   `json:"display_name"`
	Department  string   `json:"department,omitempty"`
	Groups      []string `json:"groups,omitempty"`
	Active      bool     `json:"active"`
}

// ReconciliationResult summarizes the actions performed by ReconcileDirectorySnapshot.
type ReconciliationResult struct {
	CreatedUsers     []string `json:"created_users"`
	UpdatedUsers     []string `json:"updated_users"`
	DeactivatedUsers []string `json:"deactivated_users"`
	DigestSHA256     string   `json:"digest_sha256"`
}

// ReconcileDirectorySnapshot reconciles an upstream corporate directory snapshot into the SCIMDirectory,
// creating missing users, updating modified attributes/groups, and deactivating users omitted or marked inactive.
func (d *SCIMDirectory) ReconcileDirectorySnapshot(snapshot []ExternalDirectoryUser, deactivateMissing bool) (ReconciliationResult, error) {
	var res ReconciliationResult
	seenUserNames := make(map[string]bool)

	for _, ext := range snapshot {
		uname := strings.ToLower(strings.TrimSpace(ext.UserName))
		if uname == "" {
			continue
		}
		seenUserNames[uname] = true

		d.mu.RLock()
		existingID, exists := d.userByName[uname]
		d.mu.RUnlock()

		if !exists {
			created, err := d.CreateUser(SCIMUser{
				ExternalID:  ext.ExternalID,
				UserName:    ext.UserName,
				DisplayName: ext.DisplayName,
				Active:      ext.Active,
				Emails:      []SCIMEmail{{Value: uname, Primary: true}},
				Groups:      slices.Clone(ext.Groups),
				Enterprise:  &SCIMEnterpriseUser{Department: ext.Department},
			})
			if err != nil {
				return res, err
			}
			res.CreatedUsers = append(res.CreatedUsers, created.UserName)
			continue
		}

		// Patch existing user
		activeJSON, _ := base64.StdEncoding.DecodeString("")
		_ = activeJSON
		ops := []SCIMPatchOperation{
			{Op: "replace", Path: "displayName", Value: []byte(fmt.Sprintf("%q", ext.DisplayName))},
			{Op: "replace", Path: "active", Value: []byte(fmt.Sprintf("%t", ext.Active))},
			{Op: "replace", Path: "department", Value: []byte(fmt.Sprintf("%q", ext.Department))},
		}
		if _, err := d.PatchUser(existingID, SCIMPatchRequest{Operations: ops}, ""); err != nil {
			return res, err
		}
		if !ext.Active {
			res.DeactivatedUsers = append(res.DeactivatedUsers, ext.UserName)
		} else {
			res.UpdatedUsers = append(res.UpdatedUsers, ext.UserName)
		}
	}

	if deactivateMissing {
		d.mu.RLock()
		var toDeactivate []SCIMUser
		for _, u := range d.users {
			if u.Active && !seenUserNames[strings.ToLower(strings.TrimSpace(u.UserName))] {
				toDeactivate = append(toDeactivate, u)
			}
		}
		d.mu.RUnlock()

		for _, u := range toDeactivate {
			_, err := d.PatchUser(u.ID, SCIMPatchRequest{
				Operations: []SCIMPatchOperation{
					{Op: "replace", Path: "active", Value: []byte("false")},
				},
			}, "")
			if err != nil {
				return res, err
			}
			res.DeactivatedUsers = append(res.DeactivatedUsers, u.UserName)
		}
	}

	sort.Strings(res.CreatedUsers)
	sort.Strings(res.UpdatedUsers)
	sort.Strings(res.DeactivatedUsers)
	sum := sha256.Sum256([]byte(fmt.Sprintf("c=%v|u=%v|d=%v", res.CreatedUsers, res.UpdatedUsers, res.DeactivatedUsers)))
	res.DigestSHA256 = hex.EncodeToString(sum[:])
	return res, nil
}
