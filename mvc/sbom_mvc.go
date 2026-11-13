package mvc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cicd"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/sbom"
)

// SBOMManager integrates `github.com/ericsonweah/rawgo/primitives/sbom` (SPDX 2.3, CycloneDX 1.5, DSSE v1.0 & SLSA v1.0 Provenance)
// with `primitives/cicd` (`SupplyChainAdmissionGate`) and `App.Nexos`.
type SBOMManager struct {
	app            *App
	Inventory      sbom.Inventory
	AdmissionGate  *cicd.SupplyChainAdmissionGate
	SigningPubKey  ed25519.PublicKey
	SigningPrivKey ed25519.PrivateKey
}

func (a *App) configureSBOMIntegration() error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}

	prims := IntegratedPrimitives()
	comps := make([]sbom.Component, 0, len(prims)+3)
	var mvcDeps []string

	for _, ip := range prims {
		sum := sha256.Sum256([]byte(ip.ModulePath + "@" + ip.Version))
		comps = append(comps, sbom.Component{
			ID:                 "SPDXRef-Go-primitives-" + ip.Name,
			Name:               ip.ModulePath,
			Version:            ip.Version,
			Kind:               sbom.KindGoModule,
			PURL:               fmt.Sprintf("pkg:golang/%s@%s", ip.ModulePath, ip.Version),
			License:            "MIT",
			Supplier:           "Organization: RawGo First-Party",
			SHA256:             hex.EncodeToString(sum[:]),
			ZeroThirdPartyDeps: true,
		})
		mvcDeps = append(mvcDeps, ip.ModulePath)
	}

	mvcSum := sha256.Sum256([]byte("github.com/ericsonweah/rawgo/mvc@v0.1.0"))
	comps = append(comps,
		sbom.Component{
			ID:                 "SPDXRef-Go-mvc",
			Name:               "github.com/ericsonweah/rawgo/mvc",
			Version:            "v0.1.0",
			Kind:               sbom.KindGoModule,
			PURL:               "pkg:golang/github.com/ericsonweah/rawgo/mvc@v0.1.0",
			License:            "MIT",
			Supplier:           "Organization: RawGo First-Party",
			SHA256:             hex.EncodeToString(mvcSum[:]),
			ZeroThirdPartyDeps: true,
			DirectDependencies: mvcDeps,
		},
		sbom.Component{
			ID:                 "SPDXRef-NPM-rawgo-frontend",
			Name:               "@rawgo/frontend",
			Version:            "1.2.0",
			Kind:               sbom.KindESMPackage,
			PURL:               "pkg:npm/%40rawgo/frontend@1.2.0",
			License:            "MIT",
			Supplier:           "Organization: RawGo First-Party",
			SHA256:             hex.EncodeToString(mvcSum[:]),
			ZeroThirdPartyDeps: true,
		},
		sbom.Component{
			ID:                 "SPDXRef-NPM-rawgo-reactive",
			Name:               "@rawgo/reactive",
			Version:            "2.1.0",
			Kind:               sbom.KindESMPackage,
			PURL:               "pkg:npm/%40rawgo/reactive@2.1.0",
			License:            "MIT",
			Supplier:           "Organization: RawGo First-Party",
			SHA256:             hex.EncodeToString(mvcSum[:]),
			ZeroThirdPartyDeps: true,
		},
	)

	inv := sbom.Inventory{
		DocumentName: "RawGo-FullStack-Ecosystem",
		Namespace:    "https://rawgo.local/spdxdocs/rawgo-ecosystem",
		CreatedAt:    time.Now().UTC(),
		CreatorTool:  "RawGo-SBOM-Engine-1.0",
		Components:   comps,
	}

	mgr := &SBOMManager{
		app:            a,
		Inventory:      inv,
		AdmissionGate:  cicd.NewSupplyChainAdmissionGate(),
		SigningPubKey:  pub,
		SigningPrivKey: priv,
	}
	a.SBOM = mgr
	mgr.registerRoutesAndOperations()
	return nil
}

// VerifyAndAdmitRelease verifies a signed DSSE SLSA v1.0 provenance envelope against the live SBOM inventory
// and records the verdict in the CI/CD SupplyChainAdmissionGate.
func (m *SBOMManager) VerifyAndAdmitRelease(pipelineName, releaseID string, dsseEnv sbom.DSSEEnvelope, expectedArtifacts map[string]string) (sbom.AdmissionVerdict, cicd.SupplyChainAdmissionRecord, error) {
	verdict, err := sbom.VerifyReleaseAdmission(sbom.AdmissionPolicy{
		TrustedPublicKey:          m.SigningPubKey,
		RequireZeroThirdPartyDeps: true,
	}, dsseEnv, m.Inventory, expectedArtifacts)
	if err != nil {
		rec := m.AdmissionGate.RecordAdmission(pipelineName, releaseID, "", len(m.Inventory.Components), true, false)
		return verdict, rec, err
	}
	rec := m.AdmissionGate.RecordAdmission(
		pipelineName,
		releaseID,
		verdict.BuilderID,
		verdict.ComponentCount,
		verdict.ZeroThirdPartyOK,
		true,
	)
	return verdict, rec, nil
}

func (m *SBOMManager) registerRoutesAndOperations() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Get("/api/sbom/spdx", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, sbom.GenerateSPDX23(m.Inventory))
	})

	m.app.Router.Get("/api/sbom/cyclonedx", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, sbom.GenerateCycloneDX15(m.Inventory))
	})

	m.app.Router.Post("/api/sbom/provenance", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Subjects     []sbom.InTotoSubject `json:"subjects"`
			BuilderID    string               `json:"builder_id"`
			InvocationID string               `json:"invocation_id"`
			SourceCommit string               `json:"source_commit"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if req.BuilderID == "" {
			req.BuilderID = "https://rawgo.local/builders/sovereign-01"
		}
		env, stmt, err := sbom.BuildAndSignSLSAProvenance(
			req.Subjects,
			"https://rawgo.local/cicd/isolated-build@v1",
			req.BuilderID,
			req.InvocationID,
			req.SourceCommit,
			"rawgo-ed25519-main",
			m.SigningPrivKey,
		)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"dsse":      env,
			"statement": stmt,
		})
	})

	m.app.Router.Post("/api/sbom/admit", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PipelineName      string            `json:"pipeline_name"`
			ReleaseID         string            `json:"release_id"`
			DSSE              sbom.DSSEEnvelope `json:"dsse"`
			ExpectedArtifacts map[string]string `json:"expected_artifacts"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		verdict, gateRec, err := m.VerifyAndAdmitRelease(req.PipelineName, req.ReleaseID, req.DSSE, req.ExpectedArtifacts)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{"error": err.Error(), "gate_record": gateRec})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"verdict":     verdict,
			"gate_record": gateRec,
		})
	})

	m.app.Router.Get("/_rawgo/sbom/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":            "rawgo-sbom-spdx23-cyclonedx15-dsse-slsa1",
			"total_components":  len(m.Inventory.Components),
			"admission_records": len(m.AdmissionGate.Records()),
		})
	})

	m.app.RegisterOperation("sbom.spdx", func(_ context.Context, _ *App, _ map[string]any) (any, error) {
		doc := sbom.GenerateSPDX23(m.Inventory)
		return map[string]any{
			"spdx_version":  doc.SPDXVersion,
			"package_count": len(doc.Packages),
			"relationships": len(doc.Relationships),
		}, nil
	})
}
