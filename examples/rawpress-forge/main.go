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
	"strings"
	"sync"
	"time"

	"rawgo.local/mvc"
	"rawgo.local/primitives/access"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/queue"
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
type ForgeSite struct {
	ID                string    `json:"id"`
	TenantID          string    `json:"tenant_id"`
	ServerID          string    `json:"server_id"`
	Domain            string    `json:"domain"`
	RootDir           string    `json:"root_dir"`
	ActiveReleaseID   string    `json:"active_release_id,omitempty"`
	CurrentSymlink    string    `json:"current_symlink,omitempty"`
	LastResourceEpoch uint64    `json:"last_resource_epoch,omitempty"`
	LastDeployedAt    time.Time `json:"last_deployed_at,omitempty"`
}

// DeployReleasePayload is the typed payload for "forge.site.deploy".
type DeployReleasePayload struct {
	SiteID        string `json:"site_id"`
	ReleaseID     string `json:"release_id"`
	CommitSHA     string `json:"commit_sha"`
	BuildCommand  string `json:"build_command,omitempty"`
	SimulateCrash bool   `json:"simulate_crash_after_symlink,omitempty"`
}

// ProvisionServerPayload is the typed payload for "forge.server.provision".
type ProvisionServerPayload struct {
	ServerID string `json:"server_id"`
	Name     string `json:"name"`
	Region   string `json:"region"`
}

// ErrInvalidForgeIdentifier is returned when a server, site, or release identifier contains unsafe characters or path traversal.
var ErrInvalidForgeIdentifier = errors.New("forge: invalid or unsafe identifier")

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

	mu         sync.RWMutex
	servers    map[string]*ForgeServer
	sites      map[string]*ForgeSite
	principals map[string]mvc.OperationActor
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
		MVC:        app,
		SitesRoot:  sitesRoot,
		servers:    make(map[string]*ForgeServer),
		sites:      make(map[string]*ForgeSite),
		principals: make(map[string]mvc.OperationActor),
	}

	if err := forge.configureAccessPolicies(); err != nil {
		return nil, err
	}
	forge.registerHandlersAndReconcilers()
	forge.mountRoutes()
	return forge, nil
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
	_ = os.MkdirAll(filepath.Join(site.RootDir, "releases"), 0o755)
	cp := site
	f.sites[site.ID] = &cp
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
		site, ok := f.GetSite(p.SiteID)
		if !ok || site.TenantID != job.TenantID {
			return queue.PermanentError(fmt.Errorf("forge: site %q not found in tenant %q", p.SiteID, job.TenantID))
		}

		releaseDir := filepath.Clean(filepath.Join(site.RootDir, "releases", p.ReleaseID))
		if !strings.HasPrefix(releaseDir, filepath.Clean(filepath.Join(site.RootDir, "releases"))+string(os.PathSeparator)) {
			return queue.PermanentError(fmt.Errorf("%w: release path escapes site releases root", ErrInvalidForgeIdentifier))
		}
		currentLink := filepath.Join(site.RootDir, "current")

		// Step 1: Prepare release directory, write release manifest & index.html for live HTTP serving
		if !queue.IsStepCompleted(jctx, "prepare-release-dir") {
			if err := os.MkdirAll(releaseDir, 0o755); err != nil {
				return err
			}
			manifest := fmt.Sprintf("release=%s\ncommit=%s\nsite=%s\n", p.ReleaseID, p.CommitSHA, p.SiteID)
			if err := os.WriteFile(filepath.Join(releaseDir, "RELEASE_MANIFEST"), []byte(manifest), 0o644); err != nil {
				return err
			}
			indexHTML := fmt.Sprintf("<!doctype html><html><head><title>%s</title></head><body><h1 id=\"site-title\">%s</h1><p id=\"active-release\" data-release=%q data-commit=%q>Release %s (%s)</p></body></html>\n",
				site.Domain, site.ID, p.ReleaseID, p.CommitSHA, p.ReleaseID, p.CommitSHA)
			if err := os.WriteFile(filepath.Join(releaseDir, "index.html"), []byte(indexHTML), 0o644); err != nil {
				return err
			}
			if err := queue.RecordStep(jctx, "prepare-release-dir", "completed", "created "+releaseDir); err != nil {
				return err
			}
		}
		queue.ReportProgress(jctx, 25, "release directory prepared")

		// Step 2: Run supervised build command in dedicated OS process group
		if !queue.IsStepCompleted(jctx, "build-assets") {
			buildCmd := strings.TrimSpace(p.BuildCommand)
			if buildCmd == "" {
				buildCmd = fmt.Sprintf("echo 'compiling theme & blocks for %s (%s)'; echo 'asset bundle verified'", p.ReleaseID, p.CommitSHA)
			}
			if _, err := f.MVC.RunSupervisedStepCommand(jctx, mvc.SupervisedStepCommandSpec{
				StepName:    "build-assets",
				Command:     "/bin/sh",
				Args:        []string{"-c", buildCmd},
				WorkDir:     releaseDir,
				GracePeriod: 200 * time.Millisecond,
			}); err != nil {
				return err
			}
		}
		queue.ReportProgress(jctx, 60, "release assets built")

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
		queue.ReportProgress(jctx, 85, "current symlink switched to "+p.ReleaseID)

		// Step 4: Update site state & reload runtime
		f.mu.Lock()
		if st, exists := f.sites[p.SiteID]; exists {
			if job.ResourceEpoch >= st.LastResourceEpoch {
				st.ActiveReleaseID = p.ReleaseID
				st.CurrentSymlink = releaseDir
				st.LastResourceEpoch = job.ResourceEpoch
				st.LastDeployedAt = time.Now().UTC()
			}
		}
		f.mu.Unlock()

		if !queue.IsStepCompleted(jctx, "reload-runtime") {
			if err := queue.RecordStep(jctx, "reload-runtime", "completed", "activated release "+p.ReleaseID); err != nil {
				return err
			}
		}
		return nil
	})

	// 3. Reconciler for "forge.site.deploy": inspects the filesystem symlink to determine whether
	// an interrupted "switch-current-symlink" effect actually succeeded before the crash.
	// Importantly, CompleteJob is false so the resumed job executes Step 4 ("reload-runtime") cleanly!
	f.MVC.Queue.RegisterReconciler("forge.site.deploy", func(rctx context.Context, job queue.Job, effect queue.ExternalEffectRecord) (queue.ReconcileResult, error) {
		if effect.Key != "switch-current-symlink" {
			return queue.ReconcileResult{Outcome: queue.ReconcileStillUncertain}, nil
		}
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
			TenantID       string               `json:"tenant_id"`
			SiteID         string               `json:"site_id"`
			ReleaseID      string               `json:"release_id"`
			CommitSHA      string               `json:"commit_sha"`
			BuildCommand   string               `json:"build_command,omitempty"`
			ConflictPolicy queue.ConflictPolicy `json:"conflict_policy,omitempty"`
			SimulateCrash  bool                 `json:"simulate_crash_after_symlink,omitempty"`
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
		if strings.TrimSpace(body.TenantID) == "" {
			if actor, ok := mvc.OperationActorFromContext(r.Context()); ok {
				body.TenantID = actor.TenantID
			}
		}
		if site, ok := f.GetSite(body.SiteID); ok && site.TenantID != strings.TrimSpace(body.TenantID) {
			writeForgeHTTPStatus(w, fmt.Errorf("%w: site %q belongs to tenant %q, not %q", mvc.ErrOperationForbidden, body.SiteID, site.TenantID, body.TenantID))
			return
		}
		policy := body.ConflictPolicy
		if policy == "" {
			policy = queue.ConflictReject
		}
		job, err := f.MVC.SubmitManagedOperation(r.Context(), mvc.ManagedOperationRequest{
			JobType:        "forge.site.deploy",
			Queue:          "deployments",
			Priority:       queue.PriorityHigh,
			TenantID:       body.TenantID,
			ResourceType:   "site",
			ResourceID:     body.SiteID,
			Action:         "deploy",
			ConflictPolicy: policy,
			Payload: DeployReleasePayload{
				SiteID:        body.SiteID,
				ReleaseID:     body.ReleaseID,
				CommitSHA:     body.CommitSHA,
				BuildCommand:  body.BuildCommand,
				SimulateCrash: body.SimulateCrash,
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
}

func writeForgeHTTPStatus(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	switch {
	case errors.Is(err, mvc.ErrOperationUnauthenticated):
		w.WriteHeader(http.StatusUnauthorized)
	case errors.Is(err, mvc.ErrOperationForbidden):
		w.WriteHeader(http.StatusForbidden)
	case errors.Is(err, queue.ErrConflictingJob):
		w.WriteHeader(http.StatusConflict)
	case errors.Is(err, queue.ErrJobNotFound):
		w.WriteHeader(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
}

func main() {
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
