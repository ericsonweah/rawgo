// Package main implements RawPress Forge, a first-party multi-tenant server provisioning
// and zero-downtime site release orchestration reference application built on RawGo MVC
// and RawGo's standalone primitives.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/queue"
)

// ForgeServer represents a managed server in a tenant organization.
type ForgeServer struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id"`
	Name          string    `json:"name"`
	Region        string    `json:"region"`
	ProviderRef   string    `json:"provider_ref,omitempty"`
	Status        string    `json:"status"` // "pending", "provisioning", "ready", "failed"
	ProvisionedAt time.Time `json:"provisioned_at,omitempty"`
}

// ForgeSite represents a hosted WordPress/PHP/Go site on a ForgeServer.
// Deployable defaults keep AllowTestProbes=false and AllowRootFixture=false;
// test/validation fixtures must opt in explicitly on the site registration.
type ForgeSite struct {
	ID                string    `json:"id"`
	TenantID          string    `json:"tenant_id"`
	ServerID          string    `json:"server_id"`
	Domain            string    `json:"domain"`
	RootDir           string    `json:"root_dir"`
	RuntimeMode       string    `json:"runtime_mode,omitempty"` // "" / "filesystem" or "rawpress"
	RuntimeUser       string    `json:"runtime_user,omitempty"`
	AllowTestProbes   bool      `json:"allow_test_probes,omitempty"`
	AllowRootFixture  bool      `json:"allow_root_fixture,omitempty"`
	IngressPort       int       `json:"ingress_port,omitempty"`
	ActiveReleaseID   string    `json:"active_release_id,omitempty"`
	CurrentSymlink    string    `json:"current_symlink,omitempty"`
	LastResourceEpoch uint64    `json:"last_resource_epoch,omitempty"`
	LastDeployedAt    time.Time `json:"last_deployed_at,omitempty"`
}

// DeployReleasePayload is the typed payload for "forge.site.deploy".
type DeployReleasePayload struct {
	SiteID                     string `json:"site_id"`
	ReleaseID                  string `json:"release_id"`
	CommitSHA                  string `json:"commit_sha"`
	BuildCommand               string `json:"build_command,omitempty"`
	SimulateCrash              bool   `json:"simulate_crash_after_symlink,omitempty"`
	SchemaVersion              int    `json:"schema_version,omitempty"`
	MinCompatibleSchemaVersion int    `json:"min_compatible_schema_version,omitempty"`
	MigrationSQL               string `json:"migration_sql,omitempty"`
	EnableTestProbes           bool   `json:"enable_test_probes,omitempty"`
	InjectBrokenPHPSyntax      bool   `json:"inject_broken_php_syntax,omitempty"`
	PauseAfterValidationKey    string `json:"pause_after_validation_key,omitempty"`
}

// ProvisionServerPayload is the typed payload for "forge.server.provision".
type ProvisionServerPayload struct {
	ServerID string `json:"server_id"`
	Name     string `json:"name"`
	Region   string `json:"region"`
}

// ErrInvalidForgeIdentifier is returned when a server, site, or release identifier contains unsafe characters or path traversal.
var ErrInvalidForgeIdentifier = errors.New("forge: invalid or unsafe identifier")

// ErrTestProbesDisallowed is returned when a deployment requests synthetic test probes or syntax fault injection
// on a site where AllowTestProbes is false (the deployable production default).
var ErrTestProbesDisallowed = errors.New("forge: test probes and fault injection require AllowTestProbes=true on the target site")

// ErrRootRuntimeDisallowed is returned when the coordinator runs as uid 0 without an explicit non-root RuntimeUser
// or explicit disposable root-container fixture opt-in (AllowRootFixture or RAWPRESS_FORGE_ALLOW_ROOT_FIXTURE=1).
var ErrRootRuntimeDisallowed = errors.New("forge: running MariaDB or WP-CLI as root (uid 0) requires explicit fixture opt-in (AllowRootFixture or RAWPRESS_FORGE_ALLOW_ROOT_FIXTURE=1) or a non-root RuntimeUser")

// ErrInsecureDatabaseTransport is returned when --skip-ssl is requested for a network/TCP MariaDB connection
// instead of a private local Unix domain socket.
var ErrInsecureDatabaseTransport = errors.New("forge: --skip-ssl is restricted to local Unix-socket connections and forbidden on TCP/network database hosts")

func validateSafeForgeIdentifier(kind, id string) error {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 128 || id == "." || id == ".." {
		return fmt.Errorf("%w: %s %q", ErrInvalidForgeIdentifier, kind, id)
	}
	if strings.Contains(id, "..") || strings.ContainsAny(id, "/\\") {
		return fmt.Errorf("%w: %s %q contains path traversal or separator", ErrInvalidForgeIdentifier, kind, id)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' && c != '.' {
			return fmt.Errorf("%w: %s %q contains disallowed character %q", ErrInvalidForgeIdentifier, kind, id, c)
		}
	}
	return nil
}

// ForgeApp wraps mvc.App with Forge's application-domain state and workflows.
// All Forge domain concepts (servers, sites, releases, symlinks) stay strictly in this application package.
// Execution Classification: Controlled local filesystem and OS subprocess reference orchestrator.
type ForgeApp struct {
	MVC       *mvc.App
	SitesRoot string

	mu                  sync.RWMutex
	servers             map[string]*ForgeServer
	sites               map[string]*ForgeSite
	principals          map[string]mvc.OperationActor
	activationPauseHook map[string]func(job queue.Job)
}

// SetActivationPauseHook registers a test barrier invoked after Step 2 (validation/build) and before
// Step 3/4 (symlink switch and runtime activation) so tests can deterministically trigger lease expiry
// and ownership handoff between validation and activation.
func (f *ForgeApp) SetActivationPauseHook(key string, fn func(job queue.Job)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.activationPauseHook == nil {
		f.activationPauseHook = make(map[string]func(job queue.Job))
	}
	f.activationPauseHook[key] = fn
}

func (f *ForgeApp) invokeActivationPauseHook(key string, job queue.Job) {
	if key == "" {
		return
	}
	f.mu.RLock()
	fn := f.activationPauseHook[key]
	f.mu.RUnlock()
	if fn != nil {
		fn(job)
	}
}

// NewForgeApp constructs and wires a complete RawPress Forge instance.
func NewForgeApp(dataDir string) (*ForgeApp, error) {
	if strings.TrimSpace(dataDir) == "" {
		var err error
		dataDir, err = os.MkdirTemp("", "rawpress-forge-*")
		if err != nil {
			return nil, err
		}
	}
	cfg := config.New()
	cfg.Set("APP_NAME", "RawPressForge")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawpress-forge-secret-key-2026-0123456789abcdef0123456789abcdef")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: filepath.Join(dataDir, "mvc"),
	})
	if err != nil {
		return nil, err
	}

	sitesRoot := filepath.Join(dataDir, "sites")
	if err := os.MkdirAll(sitesRoot, 0o755); err != nil {
		return nil, err
	}

	forge := &ForgeApp{
		MVC:                 app,
		SitesRoot:           sitesRoot,
		servers:             make(map[string]*ForgeServer),
		sites:               make(map[string]*ForgeSite),
		principals:          make(map[string]mvc.OperationActor),
		activationPauseHook: make(map[string]func(job queue.Job)),
	}
	forge.loadPersistedSites()

	if err := forge.configureAccessPolicies(); err != nil {
		return nil, err
	}
	forge.registerHandlersAndReconcilers()
	forge.mountRoutes()
	return forge, nil
}

func (f *ForgeApp) sitesCatalogPath() string {
	return filepath.Join(filepath.Dir(f.SitesRoot), "forge-sites.json")
}

func (f *ForgeApp) persistSitesLocked() {
	list := make([]ForgeSite, 0, len(f.sites))
	for _, s := range f.sites {
		if s != nil {
			list = append(list, *s)
		}
	}
	_ = writeJSONAtomic(f.sitesCatalogPath(), list, 0o600)
}

func (f *ForgeApp) loadPersistedSites() {
	raw, err := os.ReadFile(f.sitesCatalogPath())
	if err != nil {
		return
	}
	var list []ForgeSite
	if err := json.Unmarshal(raw, &list); err != nil {
		return
	}
	for _, s := range list {
		cp := s
		f.sites[s.ID] = &cp
	}
}

func (f *ForgeApp) configureAccessPolicies() error {
	ctx := context.Background()
	// Register tenant-scoped role definitions in rawgo-access for "deployer" and "viewer"
	return f.MVC.Access.Transact(ctx, func(tx *access.MutationTx) error {
		for _, tenant := range []string{"org-acme", "org-globex"} {
			if err := tx.DefineRole(access.RoleDefinition{
				Name:        "deployer",
				TenantID:    tenant,
				Permissions: []string{"provision", "deploy", "inspect", "cancel", "logs", "stream"},
			}); err != nil {
				return err
			}
			if err := tx.DefineRole(access.RoleDefinition{
				Name:        "viewer",
				TenantID:    tenant,
				Permissions: []string{"inspect", "logs", "stream"},
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// IssueActorToken registers the canonical server-side principal in Forge's trusted principal directory
// and returns a cryptographically signed HMAC-SHA256 Bearer token using mvc.App.TokenSigner.
// HTTP routes derive SubjectID, TenantID, and Roles exclusively from verified tokens and server-side records.
func (f *ForgeApp) IssueActorToken(actor mvc.OperationActor, ttl time.Duration) (string, error) {
	subjectID := strings.TrimSpace(actor.SubjectID)
	tenantID := strings.TrimSpace(actor.TenantID)
	if subjectID == "" || tenantID == "" {
		return "", errors.New("forge: actor SubjectID and TenantID are required")
	}
	if ttl <= 0 {
		ttl = time.Hour
	}
	canonical := mvc.OperationActor{
		SubjectID: subjectID,
		TenantID:  tenantID,
		Roles:     append([]string(nil), actor.Roles...),
		Scopes:    append([]string(nil), actor.Scopes...),
		Attributes: map[string]string{
			"require_access_grant": "true",
		},
	}
	for k, v := range actor.Attributes {
		canonical.Attributes[k] = v
	}
	f.mu.Lock()
	f.principals[subjectID] = canonical
	f.mu.Unlock()
	return f.MVC.TokenSigner.Sign(subjectID, ttl, map[string]string{
		"tenant_id": tenantID,
	})
}

// RegisterSite registers a tenant-owned site in the Forge catalog.
func (f *ForgeApp) RegisterSite(site ForgeSite) ForgeSite {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = validateSafeForgeIdentifier("tenant_id", site.TenantID)
	_ = validateSafeForgeIdentifier("site_id", site.ID)
	expectedRoot := filepath.Clean(filepath.Join(f.SitesRoot, site.TenantID, site.ID))
	if site.RootDir == "" {
		site.RootDir = expectedRoot
	} else {
		site.RootDir = filepath.Clean(site.RootDir)
	}
	if existing, ok := f.sites[site.ID]; ok && existing != nil {
		if site.IngressPort <= 0 {
			site.IngressPort = existing.IngressPort
		}
		if site.ActiveReleaseID == "" {
			site.ActiveReleaseID = existing.ActiveReleaseID
		}
		if site.CurrentSymlink == "" {
			site.CurrentSymlink = existing.CurrentSymlink
		}
		if site.LastResourceEpoch == 0 {
			site.LastResourceEpoch = existing.LastResourceEpoch
		}
		if site.RuntimeUser == "" {
			site.RuntimeUser = existing.RuntimeUser
		}
		if !site.AllowTestProbes {
			site.AllowTestProbes = existing.AllowTestProbes
		}
		if !site.AllowRootFixture {
			site.AllowRootFixture = existing.AllowRootFixture
		}
	}
	_ = os.MkdirAll(filepath.Join(site.RootDir, "releases"), 0o755)
	cp := site
	f.sites[site.ID] = &cp
	f.persistSitesLocked()
	return cp
}

// GetSite returns a tenant-owned site snapshot.
func (f *ForgeApp) GetSite(siteID string) (ForgeSite, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	s, ok := f.sites[siteID]
	if !ok {
		return ForgeSite{}, false
	}
	return *s, true
}

// GetServer returns a tenant-owned server snapshot.
func (f *ForgeApp) GetServer(serverID string) (ForgeServer, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	s, ok := f.servers[serverID]
	if !ok {
		return ForgeServer{}, false
	}
	return *s, true
}

// activateSiteReleaseSymlinkFenced enforces both queue-level and resource-side fencing right at the
// filesystem symlink mutation boundary so a stale worker from an older attempt or superseded deployment
// can never overwrite the active `current` symlink.
func (f *ForgeApp) activateSiteReleaseSymlinkFenced(fence queue.ResourceFence, siteID, releaseID, releaseDir, currentLink string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.MVC.Queue.VerifyResourceLease(fence.TenantID, fence.ResourceKey, fence.ResourceEpoch, fence.JobID, fence.LeaseEpoch, fence.LeaseToken); err != nil {
		return err
	}
	st, exists := f.sites[siteID]
	if !exists || st.TenantID != fence.TenantID {
		return queue.ErrLeaseLost
	}
	if fence.ResourceEpoch > 0 && fence.ResourceEpoch < st.LastResourceEpoch {
		return queue.ErrLeaseLost
	}

	tmpLink := currentLink + ".tmp." + releaseID
	_ = os.Remove(tmpLink)
	if err := os.Symlink(releaseDir, tmpLink); err != nil {
		return err
	}
	if err := os.Rename(tmpLink, currentLink); err != nil {
		_ = os.Remove(tmpLink)
		return err
	}
	if dirFile, err := os.Open(filepath.Dir(currentLink)); err == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}
	st.LastResourceEpoch = fence.ResourceEpoch
	f.persistSitesLocked()
	return nil
}

func (f *ForgeApp) registerHandlersAndReconcilers() {
	// 1. Server Provisioning Job ("forge.server.provision")
	queue.RegisterTyped(f.MVC.Queue, "forge.server.provision", func(jctx context.Context, p ProvisionServerPayload, job queue.Job) error {
		if err := queue.VerifyLease(jctx); err != nil {
			return err
		}
		if err := validateSafeForgeIdentifier("server_id", p.ServerID); err != nil {
			return queue.PermanentError(err)
		}
		if err := validateSafeForgeIdentifier("region", p.Region); err != nil {
			return queue.PermanentError(err)
		}
		if !queue.IsStepCompleted(jctx, "bootstrap-os") {
			_, err := f.MVC.RunSupervisedStepCommand(jctx, mvc.SupervisedStepCommandSpec{
				StepName: "bootstrap-os",
				Command:  "/bin/sh",
				Args:     []string{"-c", fmt.Sprintf("echo 'bootstrapping server %s in %s'; echo 'configuring ufw + fail2ban'", p.ServerID, p.Region)},
			})
			if err != nil {
				return err
			}
		}
		queue.ReportProgress(jctx, 50, "OS packages bootstrapped")

		ef, exists := queue.GetExternalEffect(jctx, "cloud-vm-allocate")
		providerRef := ef.ExternalRef
		if !exists || (ef.Status != queue.EffectCompleted && ef.Status != queue.EffectReconciledCompleted) {
			if err := queue.BeginExternalEffect(jctx, "cloud-vm-allocate", "allocate cloud instance for "+p.ServerID, map[string]string{
				"server_id": p.ServerID,
				"region":    p.Region,
			}); err != nil {
				return err
			}
			providerRef = "i-" + p.Region + "-" + p.ServerID
			if err := queue.CompleteExternalEffect(jctx, "cloud-vm-allocate", providerRef, nil); err != nil {
				return err
			}
		}

		f.mu.Lock()
		f.servers[p.ServerID] = &ForgeServer{
			ID:            p.ServerID,
			TenantID:      job.TenantID,
			Name:          p.Name,
			Region:        p.Region,
			ProviderRef:   providerRef,
			Status:        "ready",
			ProvisionedAt: time.Now().UTC(),
		}
		f.mu.Unlock()

		return queue.RecordStep(jctx, "verify-agent-heartbeat", "completed", "agent ready on "+providerRef)
	})

	// 2. Zero-Downtime Site Release Deployment Job ("forge.site.deploy")
	queue.RegisterTyped(f.MVC.Queue, "forge.site.deploy", func(jctx context.Context, p DeployReleasePayload, job queue.Job) error {
		if err := queue.VerifyLease(jctx); err != nil {
			return err
		}
		if err := validateSafeForgeIdentifier("site_id", p.SiteID); err != nil {
			return queue.PermanentError(err)
		}
		if err := validateSafeForgeIdentifier("release_id", p.ReleaseID); err != nil {
			return queue.PermanentError(err)
		}
		if p.InjectBrokenPHPSyntax && !p.EnableTestProbes {
			return queue.PermanentError(fmt.Errorf("%w: inject_broken_php_syntax requires enable_test_probes=true", ErrInvalidForgeIdentifier))
		}
		site, ok := f.GetSite(p.SiteID)
		if !ok || site.TenantID != job.TenantID {
			return queue.PermanentError(fmt.Errorf("forge: site %q not found in tenant %q", p.SiteID, job.TenantID))
		}
		if (p.EnableTestProbes || p.InjectBrokenPHPSyntax) && !site.AllowTestProbes {
			return queue.PermanentError(fmt.Errorf("%w: site %q has AllowTestProbes=false", ErrTestProbesDisallowed, p.SiteID))
		}

		releaseDir := filepath.Clean(filepath.Join(site.RootDir, "releases", p.ReleaseID))
		if !strings.HasPrefix(releaseDir, filepath.Clean(filepath.Join(site.RootDir, "releases"))+string(os.PathSeparator)) {
			return queue.PermanentError(fmt.Errorf("%w: release path escapes site releases root", ErrInvalidForgeIdentifier))
		}
		currentLink := filepath.Join(site.RootDir, "current")
		isRawPressMode := site.RuntimeMode == "rawpress"

		var rtState SiteRuntimeState
		if isRawPressMode {
			var err error
			rtState, err = f.EnsureSiteSharedStateInitialized(jctx, site.ID)
			if err != nil {
				return err
			}
		}

		// Step 1: Prepare release directory, write release manifest & stage application tree
		if !queue.IsStepCompleted(jctx, "prepare-release-dir") {
			if isRawPressMode {
				if _, err := f.stageRawPressReleaseDirectory(jctx, site, rtState, p); err != nil {
					return err
				}
			} else {
				if err := os.MkdirAll(releaseDir, 0o755); err != nil {
					return err
				}
				schemaVer := p.SchemaVersion
				if schemaVer <= 0 {
					schemaVer = 1
				}
				minCompatVer := p.MinCompatibleSchemaVersion
				if minCompatVer <= 0 {
					minCompatVer = 1
				}
				_ = writeJSONAtomic(filepath.Join(releaseDir, "RELEASE_MANIFEST.json"), ReleaseManifest{
					SiteID:                     p.SiteID,
					ReleaseID:                  p.ReleaseID,
					CommitSHA:                  p.CommitSHA,
					SchemaVersion:              schemaVer,
					MinCompatibleSchemaVersion: minCompatVer,
					CreatedAt:                  time.Now().UTC(),
				}, 0o644)
				manifest := fmt.Sprintf("release=%s\ncommit=%s\nsite=%s\n", p.ReleaseID, p.CommitSHA, p.SiteID)
				if err := os.WriteFile(filepath.Join(releaseDir, "RELEASE_MANIFEST"), []byte(manifest), 0o644); err != nil {
					return err
				}
				indexHTML := fmt.Sprintf("<!doctype html><html><head><title>%s</title></head><body><h1 id=\"site-title\">%s</h1><p id=\"active-release\" data-release=%q data-commit=%q>Release %s (%s)</p></body></html>\n",
					site.Domain, site.ID, p.ReleaseID, p.CommitSHA, p.ReleaseID, p.CommitSHA)
				if err := os.WriteFile(filepath.Join(releaseDir, "index.html"), []byte(indexHTML), 0o644); err != nil {
					return err
				}
			}
			if err := queue.RecordStep(jctx, "prepare-release-dir", "completed", "created "+releaseDir); err != nil {
				return err
			}
		}
		queue.ReportProgress(jctx, 25, "release directory prepared")

		// Step 2: Run supervised build and syntax validation command in dedicated OS process group
		if !queue.IsStepCompleted(jctx, "build-assets") {
			buildCmd := strings.TrimSpace(p.BuildCommand)
			if isRawPressMode {
				tc, err := DiscoverRawPressToolchain()
				if err != nil {
					return err
				}
				syntaxCmd := fmt.Sprintf("%q -l wp-content/mu-plugins/forge-release.php && %q -l wp-content/plugins/rawpress/rawpress.php", tc.PHPBinary, tc.PHPBinary)
				if buildCmd != "" {
					buildCmd = syntaxCmd + " && (" + buildCmd + ")"
				} else {
					buildCmd = syntaxCmd
				}
			} else if buildCmd == "" {
				buildCmd = fmt.Sprintf("echo 'compiling theme & blocks for %s (%s)'; echo 'asset bundle verified'", p.ReleaseID, p.CommitSHA)
			}
			if _, err := f.MVC.RunSupervisedStepCommand(jctx, mvc.SupervisedStepCommandSpec{
				StepName:    "build-assets",
				Command:     "/bin/sh",
				Args:        []string{"-c", buildCmd},
				WorkDir:     releaseDir,
				GracePeriod: 200 * time.Millisecond,
			}); err != nil {
				if isRawPressMode && jctx.Err() == nil {
					return queue.PermanentError(fmt.Errorf("PHP syntax validation failed: %w", err))
				}
				return err
			}
		}
		queue.ReportProgress(jctx, 50, "release assets built and validated")

		// Step 2b (RawPress mode): Ensure WordPress installed in shared MariaDB and apply release migrations
		if isRawPressMode && !queue.IsStepCompleted(jctx, "migrate-database") {
			if err := f.ensureWordPressInstalledAndMigrated(jctx, site, &rtState, releaseDir, p); err != nil {
				return err
			}
			if err := queue.RecordStep(jctx, "migrate-database", "completed", fmt.Sprintf("db schema v%d (min compatible v%d)", rtState.CurrentSchemaVersion, rtState.MinCompatibleSchemaVersion)); err != nil {
				return err
			}
		}

		// Optional test barrier between validation/migration and activation to verify ownership handoff fencing
		f.invokeActivationPauseHook(p.PauseAfterValidationKey, job)

		// Step 3: External Effect Boundary — Fenced Atomic Symlink Switch (`current` -> `releases/<releaseID>`)
		ef, exists := queue.GetExternalEffect(jctx, "switch-current-symlink")
		if !exists || (ef.Status != queue.EffectCompleted && ef.Status != queue.EffectReconciledCompleted) {
			if err := queue.BeginExternalEffect(jctx, "switch-current-symlink", "atomically switch current symlink to "+p.ReleaseID, map[string]string{
				"site_id":      p.SiteID,
				"release_id":   p.ReleaseID,
				"release_dir":  releaseDir,
				"current_link": currentLink,
			}); err != nil {
				return err
			}

			fence, ok := queue.CurrentResourceFence(jctx)
			if !ok {
				return queue.ErrLeaseLost
			}
			if err := f.activateSiteReleaseSymlinkFenced(fence, p.SiteID, p.ReleaseID, releaseDir, currentLink); err != nil {
				return err
			}

			// Optional real-process SIGKILL barrier or in-process fault-injection hook
			// AFTER the external symlink switch took place on disk, BEFORE CompleteExternalEffect is recorded.
			if os.Getenv("RAWGO_FORGE_CRASH_AFTER_SYMLINK") == "1" && job.Payload["__reconciled_symlink__"] != "true" {
				fmt.Println("FORGE_READY_FOR_SIGKILL_AFTER_SYMLINK")
				_ = os.Stdout.Sync()
				select {}
			}
			if p.SimulateCrash && job.Payload["__reconciled_symlink__"] != "true" {
				return queue.ErrUncertainOutcome
			}

			if err := queue.CompleteExternalEffect(jctx, "switch-current-symlink", releaseDir, nil); err != nil {
				return err
			}
		}
		queue.ReportProgress(jctx, 80, "current symlink switched to "+p.ReleaseID)

		// Step 4: Reload Runtime (`rawpress serve` bridge + PHP worker pools + site ingress upstream) & Update Site State
		if isRawPressMode {
			efReload, reloadExists := queue.GetExternalEffect(jctx, "reload-runtime")
			if !reloadExists || (efReload.Status != queue.EffectCompleted && efReload.Status != queue.EffectReconciledCompleted) {
				if err := queue.BeginExternalEffect(jctx, "reload-runtime", "start incoming rawpress serve bridge and switch site ingress upstream to "+p.ReleaseID, map[string]string{
					"site_id":     p.SiteID,
					"release_id":  p.ReleaseID,
					"release_dir": releaseDir,
					"site_root":   site.RootDir,
				}); err != nil {
					return err
				}
				fence, ok := queue.CurrentResourceFence(jctx)
				if !ok {
					return queue.ErrLeaseLost
				}
				if err := f.reloadRawPressSiteRuntimeFenced(jctx, fence, site, &rtState, p.ReleaseID, releaseDir); err != nil {
					return err
				}
				if os.Getenv("RAWGO_FORGE_CRASH_AFTER_RUNTIME_RELOAD") == "1" && job.Payload["__reconciled_runtime__"] != "true" {
					fmt.Println("FORGE_READY_FOR_SIGKILL_AFTER_RUNTIME_RELOAD")
					_ = os.Stdout.Sync()
					select {}
				}
				ref := fmt.Sprintf("pid:%d@127.0.0.1:%d", rtState.ActiveBridgePID, rtState.ActiveBridgePort)
				if err := queue.CompleteExternalEffect(jctx, "reload-runtime", ref, map[string]string{
					"pre_reload_observed_release": rtState.PreReloadObservedReleaseID,
					"bridge_port":                 strconv.Itoa(rtState.ActiveBridgePort),
				}); err != nil {
					return err
				}
			}
		}

		f.mu.Lock()
		if st, exists := f.sites[p.SiteID]; exists {
			if job.ResourceEpoch >= st.LastResourceEpoch {
				st.ActiveReleaseID = p.ReleaseID
				st.CurrentSymlink = releaseDir
				st.LastResourceEpoch = job.ResourceEpoch
				st.LastDeployedAt = time.Now().UTC()
				if isRawPressMode && rtState.IngressPort > 0 {
					st.IngressPort = rtState.IngressPort
				}
				f.persistSitesLocked()
			}
		}
		f.mu.Unlock()

		if !queue.IsStepCompleted(jctx, "reload-runtime") {
			summary := "activated release " + p.ReleaseID
			if isRawPressMode && rtState.PreReloadObservedReleaseID != "" {
				summary = fmt.Sprintf("activated release %s on port %d (pre-reload warm OPcache pool still served %s)", p.ReleaseID, rtState.ActiveBridgePort, rtState.PreReloadObservedReleaseID)
			}
			if err := queue.RecordStep(jctx, "reload-runtime", "completed", summary); err != nil {
				return err
			}
		}
		return nil
	})

	// 3. Reconciler for "forge.site.deploy": inspects both the filesystem symlink ("switch-current-symlink")
	// and live RawPress runtime state ("reload-runtime") to determine whether an interrupted external effect
	// actually succeeded before a crash. CompleteJob is false so any remaining steps execute cleanly!
	f.MVC.Queue.RegisterReconciler("forge.site.deploy", func(rctx context.Context, job queue.Job, effect queue.ExternalEffectRecord) (queue.ReconcileResult, error) {
		switch effect.Key {
		case "switch-current-symlink":
			currentLink := effect.Metadata["current_link"]
			wantReleaseDir := effect.Metadata["release_dir"]
			releaseID := effect.Metadata["release_id"]
			siteID := effect.Metadata["site_id"]

			target, err := os.Readlink(currentLink)
			if err == nil && target == wantReleaseDir {
				f.mu.Lock()
				if st, exists := f.sites[siteID]; exists {
					if effect.ResourceEpoch >= st.LastResourceEpoch {
						st.ActiveReleaseID = releaseID
						st.CurrentSymlink = wantReleaseDir
						st.LastResourceEpoch = effect.ResourceEpoch
						st.LastDeployedAt = time.Now().UTC()
						f.persistSitesLocked()
					}
				}
				f.mu.Unlock()

				return queue.ReconcileResult{
					Outcome:     queue.ReconcileConfirmedCompleted,
					ExternalRef: wantReleaseDir,
					Note:        "verified current symlink on disk points to " + wantReleaseDir + "; re-queueing to finish reload-runtime",
					CompleteJob: false,
					UpdatePayload: map[string]string{
						"__reconciled_symlink__": "true",
					},
				}, nil
			}
			return queue.ReconcileResult{
				Outcome: queue.ReconcileConfirmedAbsent,
				Note:    "current symlink was not switched before interruption; safe to retry",
			}, nil

		case "reload-runtime":
			siteID := effect.Metadata["site_id"]
			releaseID := effect.Metadata["release_id"]
			siteRoot := effect.Metadata["site_root"]
			wantReleaseDir := effect.Metadata["release_dir"]
			if siteRoot == "" {
				if site, ok := f.GetSite(siteID); ok {
					siteRoot = site.RootDir
				}
			}
			state, err := readSiteRuntimeState(siteRoot)
			if err == nil && state.ActiveReleaseID == releaseID && state.ActiveBridgePort > 0 {
				bridgeURL := fmt.Sprintf("http://127.0.0.1:%d", state.ActiveBridgePort)
				if checkRawPressBridgeReady(bridgeURL, state.SocketSecret) {
					if obsRel, _, pErr := probeSiteReleaseReady(fmt.Sprintf("http://127.0.0.1:%d", state.IngressPort), state.SocketSecret); pErr == nil && obsRel == releaseID {
						f.mu.Lock()
						if st, exists := f.sites[siteID]; exists {
							if effect.ResourceEpoch >= st.LastResourceEpoch {
								st.ActiveReleaseID = releaseID
								st.CurrentSymlink = wantReleaseDir
								st.LastResourceEpoch = effect.ResourceEpoch
								st.IngressPort = state.IngressPort
								st.LastDeployedAt = time.Now().UTC()
								f.persistSitesLocked()
							}
						}
						f.mu.Unlock()
						return queue.ReconcileResult{
							Outcome:     queue.ReconcileConfirmedCompleted,
							ExternalRef: fmt.Sprintf("pid:%d@127.0.0.1:%d", state.ActiveBridgePID, state.ActiveBridgePort),
							Note:        "verified live rawpress serve runtime and ingress proxy are already serving " + releaseID,
							CompleteJob: false,
							UpdatePayload: map[string]string{
								"__reconciled_runtime__": "true",
							},
						}, nil
					}
				}
			}
			return queue.ReconcileResult{
				Outcome: queue.ReconcileConfirmedAbsent,
				Note:    "incoming rawpress serve runtime was not active before interruption; safe to retry reload-runtime",
			}, nil

		default:
			return queue.ReconcileResult{Outcome: queue.ReconcileStillUncertain}, nil
		}
	})
}

func (f *ForgeApp) mountRoutes() {
	// Cryptographic Bearer authentication middleware:
	// Extracts Authorization: Bearer <signed-token>, verifies HMAC-SHA256 signature and expiration via f.MVC.TokenSigner,
	// and resolves the canonical OperationActor from the server-side f.principals registry.
	// Unverified X-Forge-* headers are never trusted as identity assertions; if X-Forge-Tenant is present and disagrees
	// with the authenticated principal's TenantID, we mark a tenant mismatch so authorization rejects with 403 Forbidden.
	f.MVC.Router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
			if strings.HasPrefix(authHeader, "Bearer ") {
				rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
				if claims, err := f.MVC.TokenSigner.Verify(rawToken); err == nil && claims != nil && claims.Subject != "" {
					f.mu.RLock()
					actor, exists := f.principals[claims.Subject]
					f.mu.RUnlock()
					if exists {
						if headerTenant := strings.TrimSpace(r.Header.Get("X-Forge-Tenant")); headerTenant != "" && headerTenant != actor.TenantID {
							w.Header().Set("Content-Type", "application/json; charset=utf-8")
							w.WriteHeader(http.StatusForbidden)
							_ = json.NewEncoder(w).Encode(map[string]any{
								"error": fmt.Sprintf("%v: header tenant %q mismatches authenticated actor tenant %q", mvc.ErrOperationForbidden, headerTenant, actor.TenantID),
							})
							return
						}
						r = r.WithContext(mvc.WithOperationActor(r.Context(), actor))
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	})

	// Mount standard MVC managed operation endpoints (/api/operations/detail, /cancel, /events, /stream)
	f.MVC.MountManagedOperationEndpoints("/api/operations")

	// Live Site HTTP Serving Endpoint: GET /sites/:siteID and GET /sites/:siteID/*filepath
	// Serves static/rendered files directly from the site's active `current` release symlink
	// so tests and browsers can verify zero-downtime release cutover and failed-deploy isolation.
	serveSiteRelease := func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/sites/")
		siteID := trimmed
		relFile := "index.html"
		if slash := strings.IndexByte(trimmed, '/'); slash >= 0 {
			siteID = trimmed[:slash]
			if rest := strings.TrimSpace(trimmed[slash+1:]); rest != "" {
				relFile = rest
			}
		}
		siteID = strings.TrimSpace(siteID)
		if err := validateSafeForgeIdentifier("site_id", siteID); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		site, ok := f.GetSite(siteID)
		if !ok {
			http.NotFound(w, r)
			return
		}
		currentLink := filepath.Join(site.RootDir, "current")
		resolvedReleaseDir, err := filepath.EvalSymlinks(currentLink)
		if err != nil {
			http.Error(w, "site has no active release deployed", http.StatusServiceUnavailable)
			return
		}
		cleanRel := filepath.Clean("/" + relFile)
		cleanRel = strings.TrimPrefix(cleanRel, "/")
		if cleanRel == "" || cleanRel == "." {
			cleanRel = "index.html"
		}
		targetPath := filepath.Clean(filepath.Join(resolvedReleaseDir, cleanRel))
		if !strings.HasPrefix(targetPath, filepath.Clean(resolvedReleaseDir)+string(os.PathSeparator)) && targetPath != filepath.Clean(resolvedReleaseDir) {
			http.Error(w, "forbidden path traversal", http.StatusForbidden)
			return
		}
		data, err := os.ReadFile(targetPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Forge-Site", site.ID)
		w.Header().Set("X-Forge-Release", filepath.Base(resolvedReleaseDir))
		if strings.HasSuffix(targetPath, ".html") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		} else {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
	f.MVC.Router.Get("/sites/:siteID", serveSiteRelease)
	f.MVC.Router.Get("/sites/:siteID/*filepath", serveSiteRelease)

	// POST /api/forge/servers/provision -> 202 Accepted
	f.MVC.Router.Post("/api/forge/servers/provision", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TenantID string `json:"tenant_id"`
			ServerID string `json:"server_id"`
			Name     string `json:"name"`
			Region   string `json:"region"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := validateSafeForgeIdentifier("server_id", body.ServerID); err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		if err := validateSafeForgeIdentifier("region", body.Region); err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		if strings.TrimSpace(body.TenantID) == "" {
			if actor, ok := mvc.OperationActorFromContext(r.Context()); ok {
				body.TenantID = actor.TenantID
			}
		}
		job, err := f.MVC.SubmitManagedOperation(r.Context(), mvc.ManagedOperationRequest{
			JobType:        "forge.server.provision",
			Queue:          "provisioning",
			Priority:       queue.PriorityHigh,
			TenantID:       body.TenantID,
			ResourceType:   "server",
			ResourceID:     body.ServerID,
			Action:         "provision",
			ConflictPolicy: queue.ConflictReject,
			Payload: ProvisionServerPayload{
				ServerID: body.ServerID,
				Name:     body.Name,
				Region:   body.Region,
			},
		})
		if err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(job)
	})

	// POST /api/forge/sites/deploy -> 202 Accepted (or 409 Conflict / 403 Forbidden)
	f.MVC.Router.Post("/api/forge/sites/deploy", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TenantID                   string               `json:"tenant_id"`
			SiteID                     string               `json:"site_id"`
			ReleaseID                  string               `json:"release_id"`
			CommitSHA                  string               `json:"commit_sha"`
			BuildCommand               string               `json:"build_command,omitempty"`
			ConflictPolicy             queue.ConflictPolicy `json:"conflict_policy,omitempty"`
			SimulateCrash              bool                 `json:"simulate_crash_after_symlink,omitempty"`
			SchemaVersion              int                  `json:"schema_version,omitempty"`
			MinCompatibleSchemaVersion int                  `json:"min_compatible_schema_version,omitempty"`
			MigrationSQL               string               `json:"migration_sql,omitempty"`
			EnableTestProbes           bool                 `json:"enable_test_probes,omitempty"`
			InjectBrokenPHPSyntax      bool                 `json:"inject_broken_php_syntax,omitempty"`
			PauseAfterValidationKey    string               `json:"pause_after_validation_key,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := validateSafeForgeIdentifier("site_id", body.SiteID); err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		if err := validateSafeForgeIdentifier("release_id", body.ReleaseID); err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		if body.InjectBrokenPHPSyntax && !body.EnableTestProbes {
			writeForgeHTTPStatus(w, fmt.Errorf("%w: inject_broken_php_syntax is only permitted when enable_test_probes is true", ErrInvalidForgeIdentifier))
			return
		}
		if strings.TrimSpace(body.TenantID) == "" {
			if actor, ok := mvc.OperationActorFromContext(r.Context()); ok {
				body.TenantID = actor.TenantID
			}
		}
		if site, ok := f.GetSite(body.SiteID); ok {
			if site.TenantID != strings.TrimSpace(body.TenantID) {
				writeForgeHTTPStatus(w, fmt.Errorf("%w: site %q belongs to tenant %q, not %q", mvc.ErrOperationForbidden, body.SiteID, site.TenantID, body.TenantID))
				return
			}
			if (body.EnableTestProbes || body.InjectBrokenPHPSyntax) && !site.AllowTestProbes {
				writeForgeHTTPStatus(w, fmt.Errorf("%w: site %q has AllowTestProbes=false", ErrTestProbesDisallowed, body.SiteID))
				return
			}
		}
		policy := body.ConflictPolicy
		if policy == "" {
			policy = queue.ConflictReject
		}
		job, err := f.MVC.SubmitManagedOperation(r.Context(), mvc.ManagedOperationRequest{
			JobType:        "forge.site.deploy",
			Queue:          "deployments",
			Priority:       queue.PriorityHigh,
			Timeout:        120 * time.Second,
			TenantID:       body.TenantID,
			ResourceType:   "site",
			ResourceID:     body.SiteID,
			Action:         "deploy",
			ConflictPolicy: policy,
			Payload: DeployReleasePayload{
				SiteID:                     body.SiteID,
				ReleaseID:                  body.ReleaseID,
				CommitSHA:                  body.CommitSHA,
				BuildCommand:               body.BuildCommand,
				SimulateCrash:              body.SimulateCrash,
				SchemaVersion:              body.SchemaVersion,
				MinCompatibleSchemaVersion: body.MinCompatibleSchemaVersion,
				MigrationSQL:               body.MigrationSQL,
				EnableTestProbes:           body.EnableTestProbes,
				InjectBrokenPHPSyntax:      body.InjectBrokenPHPSyntax,
				PauseAfterValidationKey:    body.PauseAfterValidationKey,
			},
		})
		if err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(job)
	})

	// POST /api/forge/sites/rollback -> 200 OK (or 409 Conflict on irreversible schema migration / 403 Forbidden)
	f.MVC.Router.Post("/api/forge/sites/rollback", func(w http.ResponseWriter, r *http.Request) {
		actor, ok := mvc.OperationActorFromContext(r.Context())
		if !ok || strings.TrimSpace(actor.SubjectID) == "" {
			writeForgeHTTPStatus(w, mvc.ErrOperationUnauthenticated)
			return
		}
		hasDeployPerm := false
		for _, role := range actor.Roles {
			if role == "deployer" {
				hasDeployPerm = true
				break
			}
		}
		if !hasDeployPerm {
			writeForgeHTTPStatus(w, fmt.Errorf("%w: role %v lacks deploy/rollback permission", mvc.ErrOperationForbidden, actor.Roles))
			return
		}

		var body struct {
			TenantID        string `json:"tenant_id"`
			SiteID          string `json:"site_id"`
			TargetReleaseID string `json:"target_release_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := validateSafeForgeIdentifier("site_id", body.SiteID); err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		if err := validateSafeForgeIdentifier("release_id", body.TargetReleaseID); err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		tenantID := strings.TrimSpace(body.TenantID)
		if tenantID == "" {
			tenantID = actor.TenantID
		}
		if tenantID != actor.TenantID {
			writeForgeHTTPStatus(w, fmt.Errorf("%w: cross-tenant rollback denied", mvc.ErrOperationForbidden))
			return
		}
		site, exists := f.GetSite(body.SiteID)
		if !exists {
			writeForgeHTTPStatus(w, queue.ErrJobNotFound)
			return
		}
		if site.TenantID != actor.TenantID {
			writeForgeHTTPStatus(w, fmt.Errorf("%w: site %q belongs to tenant %q, not %q", mvc.ErrOperationForbidden, body.SiteID, site.TenantID, actor.TenantID))
			return
		}

		res, err := f.RollbackSiteRelease(r.Context(), tenantID, body.SiteID, body.TargetReleaseID)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			if errors.Is(err, ErrRollbackSchemaIncompatible) {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(res)
				return
			}
			writeForgeHTTPStatus(w, err)
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(res)
	})

	// GET /api/forge/sites/runtime-status?site_id=<id> -> 200 OK
	f.MVC.Router.Get("/api/forge/sites/runtime-status", func(w http.ResponseWriter, r *http.Request) {
		actor, ok := mvc.OperationActorFromContext(r.Context())
		if !ok || strings.TrimSpace(actor.SubjectID) == "" {
			writeForgeHTTPStatus(w, mvc.ErrOperationUnauthenticated)
			return
		}
		siteID := strings.TrimSpace(r.URL.Query().Get("site_id"))
		if err := validateSafeForgeIdentifier("site_id", siteID); err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		site, exists := f.GetSite(siteID)
		if !exists {
			writeForgeHTTPStatus(w, queue.ErrJobNotFound)
			return
		}
		if site.TenantID != actor.TenantID {
			writeForgeHTTPStatus(w, fmt.Errorf("%w: cross-tenant runtime status denied", mvc.ErrOperationForbidden))
			return
		}
		state, err := readSiteRuntimeState(site.RootDir)
		if err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(state)
	})

	// POST /api/forge/sites/ensure-health -> 200 OK
	// Verifies and recovers failed data-plane components (site-ingress-proxy, rawpress serve, mariadbd)
	// independently without restarting healthy peer components.
	f.MVC.Router.Post("/api/forge/sites/ensure-health", func(w http.ResponseWriter, r *http.Request) {
		actor, ok := mvc.OperationActorFromContext(r.Context())
		if !ok || strings.TrimSpace(actor.SubjectID) == "" {
			writeForgeHTTPStatus(w, mvc.ErrOperationUnauthenticated)
			return
		}
		var body struct {
			TenantID string `json:"tenant_id"`
			SiteID   string `json:"site_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := validateSafeForgeIdentifier("site_id", body.SiteID); err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		tenantID := strings.TrimSpace(body.TenantID)
		if tenantID == "" {
			tenantID = actor.TenantID
		}
		state, err := f.EnsureSiteServingHealth(r.Context(), tenantID, body.SiteID)
		if err != nil {
			writeForgeHTTPStatus(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(state)
	})
}

func writeForgeHTTPStatus(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	switch {
	case errors.Is(err, mvc.ErrOperationUnauthenticated):
		w.WriteHeader(http.StatusUnauthorized)
	case errors.Is(err, mvc.ErrOperationForbidden):
		w.WriteHeader(http.StatusForbidden)
	case errors.Is(err, queue.ErrConflictingJob) || errors.Is(err, ErrRollbackSchemaIncompatible):
		w.WriteHeader(http.StatusConflict)
	case errors.Is(err, queue.ErrJobNotFound):
		w.WriteHeader(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
}

func main() {
	if len(os.Args) >= 4 && os.Args[1] == "site-ingress-proxy" {
		if err := RunSiteIngressProxyLoop(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintf(os.Stderr, "site-ingress-proxy error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if os.Getenv("RAWGO_FORGE_INGRESS_PROXY") == "1" {
		if err := RunSiteIngressProxyLoop(os.Getenv("RAWGO_FORGE_INGRESS_LISTEN"), os.Getenv("RAWGO_FORGE_INGRESS_UPSTREAM_FILE")); err != nil {
			fmt.Fprintf(os.Stderr, "site-ingress-proxy error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	ctx := context.Background()
	forge, err := NewForgeApp("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "rawpress-forge init error: %v\n", err)
		os.Exit(1)
	}
	defer func() {
		_ = forge.MVC.Shutdown(ctx)
		_ = os.RemoveAll(filepath.Dir(forge.SitesRoot))
	}()

	site := forge.RegisterSite(ForgeSite{
		ID:       "site-wp-enterprise",
		TenantID: "org-acme",
		ServerID: "srv-us-east-1",
		Domain:   "enterprise.acme.example",
	})

	actorCtx := mvc.WithOperationActor(ctx, mvc.OperationActor{
		SubjectID:  "alice@acme.example",
		TenantID:   "org-acme",
		Roles:      []string{"deployer"},
		Attributes: map[string]string{"require_access_grant": "true"},
	})

	job, err := forge.MVC.SubmitManagedOperation(actorCtx, mvc.ManagedOperationRequest{
		JobType:        "forge.site.deploy",
		Queue:          "deployments",
		TenantID:       site.TenantID,
		ResourceType:   "site",
		ResourceID:     site.ID,
		Action:         "deploy",
		ConflictPolicy: queue.ConflictReject,
		Payload: DeployReleasePayload{
			SiteID:    site.ID,
			ReleaseID: "rel-20261105-01",
			CommitSHA: "9f8e7d6c",
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "deploy submission failed: %v\n", err)
		os.Exit(1)
	}
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "worker execution failed: %v\n", err)
		os.Exit(1)
	}
	completed, _ := forge.MVC.InspectManagedOperation(actorCtx, job.ID)
	updatedSite, _ := forge.GetSite(site.ID)
	fmt.Printf("RawPress Forge reference deployment %s status=%s active_release=%s steps=%d events=%d\n",
		completed.ID, completed.Status, updatedSite.ActiveReleaseID, len(completed.Steps), len(completed.Events))
}
