package sbom

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	KindCargoCrate     ComponentKind = "cargo"
	KindPyPIPackage    ComponentKind = "pypi"
	KindComposerPkg    ComponentKind = "composer"
	KindBinaryArtifact ComponentKind = "binary"
)

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ParseCargoTomlComponent extracts basic crate metadata and [dependencies] from a Cargo.toml manifest.
func ParseCargoTomlComponent(cargoBytes []byte, treeSHA256 string) (Component, error) {
	var pkgName, pkgVersion, pkgLicense string
	var deps []string
	section := ""
	for _, rawLine := range strings.Split(string(cargoBytes), "\n") {
		line := strings.TrimSpace(rawLine)
		if idx := strings.Index(line, "#"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch section {
		case "package":
			switch k {
			case "name":
				pkgName = v
			case "version":
				pkgVersion = v
			case "license":
				pkgLicense = v
			}
		case "dependencies", "dev-dependencies", "build-dependencies":
			if k != "" {
				deps = append(deps, k)
			}
		}
	}
	if pkgName == "" {
		pkgName = "cargo-app"
	}
	if pkgVersion == "" {
		pkgVersion = "0.1.0"
	}
	if pkgLicense == "" {
		pkgLicense = "Apache-2.0"
	}
	slices.Sort(deps)
	return Component{
		ID:                 "SPDXRef-Cargo-" + sanitizeSPDXID(pkgName),
		Name:               pkgName,
		Version:            pkgVersion,
		Kind:               KindCargoCrate,
		PURL:               fmt.Sprintf("pkg:cargo/%s@%s", pkgName, pkgVersion),
		License:            pkgLicense,
		Supplier:           "Organization: RawGo Build Pipeline",
		SHA256:             strings.TrimSpace(treeSHA256),
		ZeroThirdPartyDeps: len(deps) == 0,
		DirectDependencies: deps,
	}, nil
}

// ParseComposerJSONComponent parses a PHP composer.json manifest into an SBOM Component.
func ParseComposerJSONComponent(rawBytes []byte, treeSHA256 string) (Component, error) {
	var raw struct {
		Name       string            `json:"name"`
		Version    string            `json:"version"`
		License    any               `json:"license"`
		Require    map[string]string `json:"require"`
		RequireDev map[string]string `json:"require-dev"`
	}
	if err := json.Unmarshal(rawBytes, &raw); err != nil {
		return Component{}, err
	}
	name := strings.TrimSpace(raw.Name)
	if name == "" {
		name = "php-app"
	}
	ver := strings.TrimSpace(raw.Version)
	if ver == "" {
		ver = "1.0.0"
	}
	lic := "Apache-2.0"
	if s, ok := raw.License.(string); ok && strings.TrimSpace(s) != "" {
		lic = strings.TrimSpace(s)
	}
	var deps []string
	for k := range raw.Require {
		if k == "php" || strings.HasPrefix(k, "ext-") {
			continue
		}
		deps = append(deps, k)
	}
	for k := range raw.RequireDev {
		deps = append(deps, k)
	}
	slices.Sort(deps)
	return Component{
		ID:                 "SPDXRef-Composer-" + sanitizeSPDXID(name),
		Name:               name,
		Version:            ver,
		Kind:               KindComposerPkg,
		PURL:               fmt.Sprintf("pkg:composer/%s@%s", name, ver),
		License:            lic,
		Supplier:           "Organization: RawGo Build Pipeline",
		SHA256:             strings.TrimSpace(treeSHA256),
		ZeroThirdPartyDeps: len(deps) == 0,
		DirectDependencies: deps,
	}, nil
}

// ScanDirectoryInventory inspects standard language manifests inside rootDir (go.mod, package.json,
// Cargo.toml, composer.json, requirements.txt) plus compiled release artifact digests, producing a
// deterministic Inventory ready for CycloneDX 1.5, SPDX 2.3, and SLSA v1.0 admission verification.
func ScanDirectoryInventory(rootDir, appName, version, firstPartyPrefix string, artifactDigests map[string]string) (Inventory, error) {
	if strings.TrimSpace(appName) == "" {
		appName = "rawgo-release"
	}
	if strings.TrimSpace(version) == "" {
		version = "v0.1.0"
	}
	var comps []Component

	if strings.TrimSpace(rootDir) != "" {
		if b, err := os.ReadFile(filepath.Join(rootDir, "go.mod")); err == nil {
			if c, pErr := ParseGoModComponent(b, version, "Apache-2.0", sha256HexBytes(b), firstPartyPrefix); pErr == nil {
				comps = append(comps, c)
			}
		}
		if b, err := os.ReadFile(filepath.Join(rootDir, "package.json")); err == nil {
			if c, pErr := ParsePackageJSONComponent(b, sha256HexBytes(b)); pErr == nil {
				comps = append(comps, c)
			}
		}
		if b, err := os.ReadFile(filepath.Join(rootDir, "Cargo.toml")); err == nil {
			if c, pErr := ParseCargoTomlComponent(b, sha256HexBytes(b)); pErr == nil {
				comps = append(comps, c)
			}
		}
		if b, err := os.ReadFile(filepath.Join(rootDir, "composer.json")); err == nil {
			if c, pErr := ParseComposerJSONComponent(b, sha256HexBytes(b)); pErr == nil {
				comps = append(comps, c)
			}
		}
		if b, err := os.ReadFile(filepath.Join(rootDir, "requirements.txt")); err == nil {
			var pyDeps []string
			for _, line := range strings.Split(string(b), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				pyDeps = append(pyDeps, line)
			}
			slices.Sort(pyDeps)
			comps = append(comps, Component{
				ID:                 "SPDXRef-PyPI-" + sanitizeSPDXID(appName),
				Name:               appName + "-python",
				Version:            version,
				Kind:               KindPyPIPackage,
				PURL:               fmt.Sprintf("pkg:pypi/%s@%s", sanitizeSPDXID(appName), version),
				License:            "Apache-2.0",
				Supplier:           "Organization: RawGo Build Pipeline",
				SHA256:             sha256HexBytes(b),
				ZeroThirdPartyDeps: len(pyDeps) == 0,
				DirectDependencies: pyDeps,
			})
		}
	}

	artifactNames := make([]string, 0, len(artifactDigests))
	for name := range artifactDigests {
		artifactNames = append(artifactNames, name)
	}
	slices.Sort(artifactNames)
	for _, name := range artifactNames {
		sha := strings.ToLower(strings.TrimSpace(artifactDigests[name]))
		comps = append(comps, Component{
			ID:                 "SPDXRef-Artifact-" + sanitizeSPDXID(name),
			Name:               name,
			Version:            version,
			Kind:               KindBinaryArtifact,
			PURL:               fmt.Sprintf("pkg:generic/%s@%s?checksum=sha256:%s", sanitizeSPDXID(name), version, sha),
			License:            "Apache-2.0",
			Supplier:           "Organization: RawGo Release Builder",
			SHA256:             sha,
			ZeroThirdPartyDeps: true,
		})
	}

	if len(comps) == 0 {
		comps = append(comps, Component{
			ID:                 "SPDXRef-App-" + sanitizeSPDXID(appName),
			Name:               appName,
			Version:            version,
			Kind:               KindApplication,
			PURL:               fmt.Sprintf("pkg:generic/%s@%s", sanitizeSPDXID(appName), version),
			License:            "Apache-2.0",
			Supplier:           "Organization: RawGo Release Builder",
			ZeroThirdPartyDeps: true,
		})
	}

	return Inventory{
		DocumentName: appName + "-" + version,
		Namespace:    "https://rawgo.local/spdxdocs/" + sanitizeSPDXID(appName+"-"+version),
		CreatedAt:    time.Now().UTC(),
		CreatorTool:  "RawGo-SBOM-Engine-" + Version,
		Components:   comps,
	}, nil
}

// ReleaseAttestationBundle packages CycloneDX 1.5 JSON, SPDX 2.3 JSON, and an Ed25519-signed DSSE SLSA v1.0 provenance envelope.
type ReleaseAttestationBundle struct {
	Inventory        Inventory               `json:"inventory"`
	CycloneDXJSON    []byte                  `json:"cyclonedx_json"`
	SPDXJSON         []byte                  `json:"spdx_json"`
	DSSEEnvelope     DSSEEnvelope            `json:"dsse_envelope"`
	DSSEEnvelopeJSON []byte                  `json:"dsse_envelope_json"`
	Statement        SLSAProvenanceStatement `json:"statement"`
	ZeroThirdPartyOK bool                    `json:"zero_third_party_ok"`
}

// BuildReleaseAttestationBundle scans rootDir + artifactDigests, generates CycloneDX 1.5 and SPDX 2.3 JSON SBOMs,
// and signs an in-toto v1 / SLSA v1.0 DSSE provenance envelope with priv.
func BuildReleaseAttestationBundle(
	rootDir, appName, version, firstPartyPrefix string,
	artifactDigests map[string]string,
	buildType, builderID, invocationID, sourceCommit, keyID string,
	priv ed25519.PrivateKey,
) (*ReleaseAttestationBundle, error) {
	inv, err := ScanDirectoryInventory(rootDir, appName, version, firstPartyPrefix, artifactDigests)
	if err != nil {
		return nil, err
	}
	cdxDoc := GenerateCycloneDX15(inv)
	cdxBytes, err := json.MarshalIndent(cdxDoc, "", "  ")
	if err != nil {
		return nil, err
	}
	spdxDoc := GenerateSPDX23(inv)
	spdxBytes, err := json.MarshalIndent(spdxDoc, "", "  ")
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(artifactDigests))
	for name := range artifactDigests {
		names = append(names, name)
	}
	slices.Sort(names)
	subjects := make([]InTotoSubject, 0, len(names)+2)
	for _, name := range names {
		subjects = append(subjects, InTotoSubject{
			Name:   name,
			Digest: map[string]string{"sha256": strings.ToLower(strings.TrimSpace(artifactDigests[name]))},
		})
	}
	subjects = append(subjects,
		InTotoSubject{
			Name:   "sbom.cyclonedx.json",
			Digest: map[string]string{"sha256": sha256HexBytes(cdxBytes)},
		},
		InTotoSubject{
			Name:   "sbom.spdx.json",
			Digest: map[string]string{"sha256": sha256HexBytes(spdxBytes)},
		},
	)

	env, stmt, err := BuildAndSignSLSAProvenance(subjects, buildType, builderID, invocationID, sourceCommit, keyID, priv)
	if err != nil {
		return nil, err
	}
	envBytes, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, err
	}

	zeroOK := true
	for _, c := range inv.Components {
		if !c.ZeroThirdPartyDeps {
			zeroOK = false
			break
		}
	}

	return &ReleaseAttestationBundle{
		Inventory:        inv,
		CycloneDXJSON:    cdxBytes,
		SPDXJSON:         spdxBytes,
		DSSEEnvelope:     env,
		DSSEEnvelopeJSON: envBytes,
		Statement:        stmt,
		ZeroThirdPartyOK: zeroOK,
	}, nil
}
