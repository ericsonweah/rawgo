package sbom

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Version is the semantic version of primitives/sbom.
const Version = "v0.2.0"

var (
	ErrForbiddenThirdPartyDep = errors.New("sbom: forbidden third-party dependency detected in component")
	ErrInvalidDSSEEnvelope    = errors.New("sbom: invalid DSSE signature or envelope")
	ErrUntrustedBuilder       = errors.New("sbom: SLSA provenance builder ID is not in trusted allowlist")
	ErrArtifactDigestMismatch = errors.New("sbom: artifact SHA-256 digest does not match signed SLSA provenance subject")
)

// ComponentKind identifies the ecosystem type of an SBOM component.
type ComponentKind string

const (
	KindGoModule    ComponentKind = "golang"
	KindESMPackage  ComponentKind = "npm"
	KindApplication ComponentKind = "application"
)

// Component describes a single software module or package in an SBOM inventory.
type Component struct {
	ID                 string        `json:"id"`
	Name               string        `json:"name"`
	Version            string        `json:"version"`
	Kind               ComponentKind `json:"kind"`
	PURL               string        `json:"purl"`
	License            string        `json:"license"`
	Supplier           string        `json:"supplier"`
	SHA256             string        `json:"sha256"`
	ZeroThirdPartyDeps bool          `json:"zero_third_party_deps"`
	DirectDependencies []string      `json:"direct_dependencies,omitempty"`
}

// Inventory represents a collection of components and their relationships.
type Inventory struct {
	DocumentName string      `json:"document_name"`
	Namespace    string      `json:"namespace"`
	CreatedAt    time.Time   `json:"created_at"`
	CreatorTool  string      `json:"creator_tool"`
	Components   []Component `json:"components"`
}

// ParseGoModComponent parses a go.mod file into an SBOM Component and verifies whether all required
// modules belong to the allowed first-party prefix (e.g. "rawgo.local/").
func ParseGoModComponent(goModBytes []byte, version, license, treeSHA256, firstPartyPrefix string) (Component, error) {
	if strings.TrimSpace(version) == "" {
		version = "v0.1.0"
	}
	if strings.TrimSpace(license) == "" {
		license = "Apache-2.0"
	}
	if strings.TrimSpace(firstPartyPrefix) == "" {
		firstPartyPrefix = "github.com/ericsonweah/rawgo/"
	}
	var modulePath string
	var deps []string
	inRequireBlock := false

	for _, rawLine := range strings.Split(string(goModBytes), "\n") {
		line := strings.TrimSpace(rawLine)
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "module ") {
			modulePath = strings.TrimSpace(strings.TrimPrefix(line, "module "))
			continue
		}
		if strings.HasPrefix(line, "require (") {
			inRequireBlock = true
			continue
		}
		if inRequireBlock && line == ")" {
			inRequireBlock = false
			continue
		}
		if strings.HasPrefix(line, "require ") {
			fields := strings.Fields(strings.TrimPrefix(line, "require "))
			if len(fields) >= 1 {
				deps = append(deps, fields[0])
			}
			continue
		}
		if inRequireBlock {
			fields := strings.Fields(line)
			if len(fields) >= 1 {
				deps = append(deps, fields[0])
			}
		}
	}
	if modulePath == "" {
		return Component{}, errors.New("sbom: go.mod missing module directive")
	}

	zeroThirdParty := true
	for _, d := range deps {
		if !strings.HasPrefix(d, firstPartyPrefix) {
			zeroThirdParty = false
			break
		}
	}
	slices.Sort(deps)

	return Component{
		ID:                 "SPDXRef-Go-" + sanitizeSPDXID(modulePath),
		Name:               modulePath,
		Version:            version,
		Kind:               KindGoModule,
		PURL:               fmt.Sprintf("pkg:golang/%s@%s", modulePath, version),
		License:            license,
		Supplier:           "Organization: RawGo First-Party",
		SHA256:             strings.TrimSpace(treeSHA256),
		ZeroThirdPartyDeps: zeroThirdParty,
		DirectDependencies: deps,
	}, nil
}

// ParsePackageJSONComponent parses a frontend package.json into an SBOM Component and checks for zero npm dependencies.
func ParsePackageJSONComponent(pkgJSONBytes []byte, treeSHA256 string) (Component, error) {
	var raw struct {
		Name                 string            `json:"name"`
		Version              string            `json:"version"`
		License              string            `json:"license"`
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
		PeerDependencies     map[string]string `json:"peerDependencies"`
	}
	if err := json.Unmarshal(pkgJSONBytes, &raw); err != nil {
		return Component{}, err
	}
	if strings.TrimSpace(raw.Name) == "" {
		return Component{}, errors.New("sbom: package.json missing name")
	}
	if raw.Version == "" {
		raw.Version = "1.0.0"
	}
	if raw.License == "" {
		raw.License = "Apache-2.0"
	}
	var deps []string
	for k := range raw.Dependencies {
		deps = append(deps, k)
	}
	for k := range raw.DevDependencies {
		deps = append(deps, k)
	}
	for k := range raw.OptionalDependencies {
		deps = append(deps, k)
	}
	for k := range raw.PeerDependencies {
		deps = append(deps, k)
	}
	slices.Sort(deps)

	escapedName := strings.ReplaceAll(url.PathEscape(raw.Name), "@", "%40")
	return Component{
		ID:                 "SPDXRef-NPM-" + sanitizeSPDXID(raw.Name),
		Name:               raw.Name,
		Version:            raw.Version,
		Kind:               KindESMPackage,
		PURL:               fmt.Sprintf("pkg:npm/%s@%s", escapedName, raw.Version),
		License:            raw.License,
		Supplier:           "Organization: RawGo First-Party",
		SHA256:             strings.TrimSpace(treeSHA256),
		ZeroThirdPartyDeps: len(deps) == 0,
		DirectDependencies: deps,
	}, nil
}

func sanitizeSPDXID(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('-')
		}
	}
	return sb.String()
}

// SPDX23Document represents an SPDX 2.3 JSON SBOM document.
type SPDX23Document struct {
	SPDXVersion       string             `json:"spdxVersion"`
	DataLicense       string             `json:"dataLicense"`
	SPDXID            string             `json:"SPDXID"`
	Name              string             `json:"name"`
	DocumentNamespace string             `json:"documentNamespace"`
	CreationInfo      SPDXCreationInfo   `json:"creationInfo"`
	Packages          []SPDXPackage      `json:"packages"`
	Relationships     []SPDXRelationship `json:"relationships"`
}

type SPDXCreationInfo struct {
	Created  string   `json:"created"`
	Creators []string `json:"creators"`
}

type SPDXChecksum struct {
	Algorithm     string `json:"algorithm"`
	ChecksumValue string `json:"checksumValue"`
}

type SPDXExternalRef struct {
	ReferenceCategory string `json:"referenceCategory"`
	ReferenceType     string `json:"referenceType"`
	ReferenceLocator  string `json:"referenceLocator"`
}

type SPDXPackage struct {
	Name             string            `json:"name"`
	SPDXID           string            `json:"SPDXID"`
	VersionInfo      string            `json:"versionInfo"`
	Supplier         string            `json:"supplier"`
	DownloadLocation string            `json:"downloadLocation"`
	FilesAnalyzed    bool              `json:"filesAnalyzed"`
	LicenseConcluded string            `json:"licenseConcluded"`
	LicenseDeclared  string            `json:"licenseDeclared"`
	Checksums        []SPDXChecksum    `json:"checksums,omitempty"`
	ExternalRefs     []SPDXExternalRef `json:"externalRefs,omitempty"`
}

type SPDXRelationship struct {
	SpdxElementID      string `json:"spdxElementId"`
	RelatedSpdxElement string `json:"relatedSpdxElement"`
	RelationshipType   string `json:"relationshipType"`
}

// GenerateSPDX23 produces a deterministic SPDX 2.3 JSON document from an Inventory.
func GenerateSPDX23(inv Inventory) SPDX23Document {
	created := inv.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	tool := inv.CreatorTool
	if tool == "" {
		tool = "RawGo-SBOM-Engine-1.0"
	}
	ns := inv.Namespace
	if ns == "" {
		ns = "https://rawgo.local/spdxdocs/" + sanitizeSPDXID(inv.DocumentName)
	}

	idByName := make(map[string]string)
	pkgs := make([]SPDXPackage, 0, len(inv.Components))
	var rels []SPDXRelationship

	for _, c := range inv.Components {
		spdxID := c.ID
		if spdxID == "" {
			spdxID = "SPDXRef-Pkg-" + sanitizeSPDXID(c.Name)
		}
		idByName[c.Name] = spdxID
		p := SPDXPackage{
			Name:             c.Name,
			SPDXID:           spdxID,
			VersionInfo:      c.Version,
			Supplier:         c.Supplier,
			DownloadLocation: "NOASSERTION",
			FilesAnalyzed:    false,
			LicenseConcluded: c.License,
			LicenseDeclared:  c.License,
		}
		if c.SHA256 != "" {
			p.Checksums = []SPDXChecksum{{Algorithm: "SHA256", ChecksumValue: c.SHA256}}
		}
		if c.PURL != "" {
			p.ExternalRefs = []SPDXExternalRef{{
				ReferenceCategory: "PACKAGE-MANAGER",
				ReferenceType:     "purl",
				ReferenceLocator:  c.PURL,
			}}
		}
		pkgs = append(pkgs, p)
		rels = append(rels, SPDXRelationship{
			SpdxElementID:      "SPDXRef-DOCUMENT",
			RelatedSpdxElement: spdxID,
			RelationshipType:   "DESCRIBES",
		})
	}

	for _, c := range inv.Components {
		fromID := idByName[c.Name]
		for _, depName := range c.DirectDependencies {
			if toID, ok := idByName[depName]; ok {
				rels = append(rels, SPDXRelationship{
					SpdxElementID:      fromID,
					RelatedSpdxElement: toID,
					RelationshipType:   "DEPENDS_ON",
				})
			}
		}
	}

	return SPDX23Document{
		SPDXVersion:       "SPDX-2.3",
		DataLicense:       "CC0-1.0",
		SPDXID:            "SPDXRef-DOCUMENT",
		Name:              inv.DocumentName,
		DocumentNamespace: ns,
		CreationInfo: SPDXCreationInfo{
			Created:  created.UTC().Format(time.RFC3339),
			Creators: []string{"Tool: " + tool, "Organization: RawGo"},
		},
		Packages:      pkgs,
		Relationships: rels,
	}
}

// CycloneDX15BOM represents a CycloneDX 1.5 JSON SBOM document.
type CycloneDX15BOM struct {
	BOMFormat    string                `json:"bomFormat"`
	SpecVersion  string                `json:"specVersion"`
	Version      int                   `json:"version"`
	Metadata     map[string]any        `json:"metadata"`
	Components   []CycloneDXComponent  `json:"components"`
	Dependencies []CycloneDXDependency `json:"dependencies"`
}

type CycloneDXHash struct {
	Alg     string `json:"alg"`
	Content string `json:"content"`
}

type CycloneDXComponent struct {
	Type    string          `json:"type"`
	BOMRef  string          `json:"bom-ref"`
	Name    string          `json:"name"`
	Version string          `json:"version"`
	PURL    string          `json:"purl,omitempty"`
	Hashes  []CycloneDXHash `json:"hashes,omitempty"`
}

type CycloneDXDependency struct {
	Ref       string   `json:"ref"`
	DependsOn []string `json:"dependsOn,omitempty"`
}

// GenerateCycloneDX15 produces a deterministic CycloneDX 1.5 JSON BOM from an Inventory.
func GenerateCycloneDX15(inv Inventory) CycloneDX15BOM {
	created := inv.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	comps := make([]CycloneDXComponent, 0, len(inv.Components))
	deps := make([]CycloneDXDependency, 0, len(inv.Components))
	refByName := make(map[string]string)

	for _, c := range inv.Components {
		ref := c.PURL
		if ref == "" {
			ref = c.Name + "@" + c.Version
		}
		refByName[c.Name] = ref
		cc := CycloneDXComponent{
			Type:    "library",
			BOMRef:  ref,
			Name:    c.Name,
			Version: c.Version,
			PURL:    c.PURL,
		}
		if c.SHA256 != "" {
			cc.Hashes = []CycloneDXHash{{Alg: "SHA-256", Content: c.SHA256}}
		}
		comps = append(comps, cc)
	}

	for _, c := range inv.Components {
		ref := refByName[c.Name]
		var depRefs []string
		for _, d := range c.DirectDependencies {
			if targetRef, ok := refByName[d]; ok {
				depRefs = append(depRefs, targetRef)
			} else {
				depRefs = append(depRefs, d)
			}
		}
		deps = append(deps, CycloneDXDependency{
			Ref:       ref,
			DependsOn: depRefs,
		})
	}

	return CycloneDX15BOM{
		BOMFormat:   "CycloneDX",
		SpecVersion: "1.5",
		Version:     1,
		Metadata: map[string]any{
			"timestamp": created.UTC().Format(time.RFC3339),
			"component": map[string]any{
				"type": "application",
				"name": inv.DocumentName,
			},
		},
		Components:   comps,
		Dependencies: deps,
	}
}
