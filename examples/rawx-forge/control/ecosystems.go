package control

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// BuildEcosystemReleaseRequest describes inputs for building and Ed25519-signing an OCI release
// for any versioned rawx.profile/v1 ecosystem preset (e.g., static-edge/v1, node-ssr/v1, php-web/v1).
type BuildEcosystemReleaseRequest struct {
	TenantID         string
	ActorID          string
	ProjectID        string
	ReleaseID        string
	ProfileName      string
	SourceRevision   string
	BundleFiles              map[string][]byte
	EnvVars                  map[string]string
	NetworkProtocolsOverride []string
	AppSchemaVersion         int
	MinSchemaVersion int
	SigningPrivKey   ed25519.PrivateKey
}

// SupportedEcosystemProfiles returns the versioned rawx.profile/v1 catalog supported by RawXForge.
func SupportedEcosystemProfiles() []deploy.DeploymentProfile {
	return deploy.BuiltinProfileCatalog()
}

// BuildAndAttestEcosystemRelease packages multi-ecosystem bundle files into an immutable OCI manifest,
// computes W3C SRI digests for static-edge/v1 bundles, signs and verifies an Ed25519 ArtifactAttestation,
// and persists the release for deployment via TriggerDeploy / TriggerRollback.
func (s *Service) BuildAndAttestEcosystemRelease(ctx context.Context, req BuildEcosystemReleaseRequest) (ReleaseArtifact, error) {
	if err := s.authorize(ctx, req.TenantID, req.ActorID, "release:build", "project", req.ProjectID); err != nil {
		return ReleaseArtifact{}, err
	}
	prof, err := deploy.ResolveProfilePreset(req.ProfileName)
	if err != nil {
		return ReleaseArtifact{}, err
	}
	if req.AppSchemaVersion > 0 {
		prof.AppSchemaVersion = req.AppSchemaVersion
	}
	if req.MinSchemaVersion > 0 {
		prof.MinSchemaVersion = req.MinSchemaVersion
	}
	if len(req.NetworkProtocolsOverride) > 0 {
		prof.NetworkProtocols = append([]string(nil), req.NetworkProtocolsOverride...)
	}
	if err := prof.Validate(); err != nil {
		return ReleaseArtifact{}, err
	}
	if len(req.BundleFiles) == 0 {
		return ReleaseArtifact{}, errors.New("forge control: ecosystem release requires BundleFiles")
	}

	files := make(map[string][]byte, len(req.BundleFiles)+2)
	for k, v := range req.BundleFiles {
		clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(k)), "/")
		if prof.Ecosystem == "static" && !strings.HasPrefix(clean, "public/") {
			clean = "public/" + clean
		}
		files[clean] = append([]byte(nil), v...)
	}

	var sri map[string]string
	if prof.Ecosystem == "static" {
		sri = deploy.BuildSRIManifest(files)
		sriJSON, _ := json.Marshal(sri)
		files["sri-manifest.json"] = sriJSON
	}

	relMetaJSON, _ := json.Marshal(map[string]any{
		"release_id":      req.ReleaseID,
		"profile":         prof.Name,
		"ecosystem":       prof.Ecosystem,
		"source_revision": req.SourceRevision,
		"schema_version":  prof.AppSchemaVersion,
	})
	files["release.json"] = relMetaJSON

	annotations := map[string]string{
		"org.opencontainers.image.revision": req.SourceRevision,
		"rawx.profile":                      prof.Name,
		"rawx.ecosystem":                    prof.Ecosystem,
		"rawx.release_id":                   req.ReleaseID,
	}
	fixedCreated := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	imgCfg := deploy.OCIImageConfig{
		Architecture: runtime.GOARCH,
		OS:           runtime.GOOS,
		Entrypoint:   []string{prof.Entrypoint},
		CreatedAt:    fixedCreated,
	}

	bundleLayer, err := s.App.Deploy.Layers.BuildLayerFromFiles(files, annotations)
	if err != nil {
		return ReleaseArtifact{}, err
	}
	manifestDesc, _, err := s.App.Deploy.Layers.BuildManifest(
		req.ProjectID+":"+req.ReleaseID,
		imgCfg,
		[]deploy.OCIDescriptor{bundleLayer},
		annotations,
	)
	if err != nil {
		return ReleaseArtifact{}, err
	}

	priv := req.SigningPrivKey
	if len(priv) == 0 {
		priv = s.BuilderPriv
	}
	unsignedAtt := deploy.ArtifactAttestation{
		ManifestDigest: manifestDesc.Digest,
		ProfileName:    prof.Name,
		ProfileSchema:  prof.SchemaVersion,
		SourceRevision: req.SourceRevision,
		BuilderID:      "rawx-forge-builder/v1",
		BuildInputs: map[string]string{
			"profile":   prof.Name,
			"ecosystem": prof.Ecosystem,
			"git_sha":   req.SourceRevision,
		},
		SignedAt: fixedCreated,
	}
	signedAtt, err := deploy.SignArtifactEd25519(unsignedAtt, "builder-key-1", priv)
	if err != nil {
		return ReleaseArtifact{}, err
	}
	if err := deploy.VerifyArtifactEd25519(signedAtt, manifestDesc.Digest, s.TrustedBuilderPub); err != nil {
		return ReleaseArtifact{}, err
	}

	envVars := make(map[string]string, len(req.EnvVars)+1)
	for k, v := range req.EnvVars {
		envVars[k] = v
	}
	envVars["WORKLOAD_RELEASE_VERSION"] = req.ReleaseID

	art := ReleaseArtifact{
		ReleaseID:      req.ReleaseID,
		TenantID:       req.TenantID,
		ProjectID:      req.ProjectID,
		ManifestDigest: manifestDesc.Digest,
		Files:          files,
		ImageConfig:    imgCfg,
		Annotations:    annotations,
		Profile:        prof,
		Attestation:    signedAtt,
		EnvVars:        envVars,
	}
	if err := s.persistReleaseArtifact(ctx, art); err != nil {
		return ReleaseArtifact{}, err
	}
	s.appendAudit(ctx, req.TenantID, req.ActorID, "", req.ReleaseID, "release.accepted", map[string]any{
		"profile":         prof.Name,
		"ecosystem":       prof.Ecosystem,
		"manifest_digest": manifestDesc.Digest,
		"source_revision": req.SourceRevision,
		"sri_count":       len(sri),
	})
	return art, nil
}

func (s *Service) persistReleaseArtifact(ctx context.Context, art ReleaseArtifact) error {
	artDir := filepath.Join(s.DataDir, "release_bundles")
	if err := os.MkdirAll(artDir, 0o700); err != nil {
		return err
	}
	rawArt, err := json.Marshal(art)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(artDir, art.ReleaseID+".json"), rawArt, 0o600); err != nil {
		return err
	}
	return s.saveRecord(ctx, "forge_releases", art.ReleaseID, store.Record{
		"id":              art.ReleaseID,
		"tenant_id":       art.TenantID,
		"project_id":      art.ProjectID,
		"manifest_digest": art.ManifestDigest,
	})
}
