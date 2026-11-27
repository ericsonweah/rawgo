package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/billing"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/session"
)

var urlUserInfoRe = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/@\s]+@)`)

// allowlistedSafeDraftFields lists strictly non-secret form fields eligible for retention across recoverable POST errors.
var allowlistedSafeDraftFields = map[string]bool{
	"org_name":         true,
	"display_name":     true,
	"email":            true,
	"billing_email":    true,
	"plan_code":        true,
	"role":             true,
	"name":             true,
	"description":      true,
	"project_id":       true,
	"framework":        true,
	"composition_mode": true,
	"repo_id":          true,
	"branch":           true,
	"service_id":       true,
	"server_id":        true,
	"kind":             true,
	"domain":           true,
	"rpc_addr":         true,
	"repo_full_name":   true,
	"clone_url":        true,
	"default_branch":   true,
	"auto_deploy":      true,
	"env_id":           true,
	"key":              true,
	"commit_sha":       true,
	"target_arch":      true,
	"rpc_port":         true,
	"http_port":        true,
	"https_port":       true,
}

// secretFormKeys lists form keys whose values must be scrubbed from any visible error string.
var secretFormKeys = []string{
	"setup_token",
	"password",
	"raw_token",
	"cert_pem",
	"webhook_secret",
	"signing_secret",
	"access_token",
	"api_token",
	"value",
	"code",
	"passphrase",
	"secret_access_key",
	"access_key_id",
}

type envVarPair struct {
	Key   string
	Value string
}

type liveEnvLogsView struct {
	EnvID           string
	EnvName         string
	Domain          string
	ActiveReleaseID string
	CanaryReleaseID string
	CanaryWeightPct int
	LiveHealthy     bool
	Lines           []string
}

// uiPermissions captures derived RBAC and subscription capabilities with concrete explanations.
type uiPermissions struct {
	Role                     string
	RoleLabel                string
	EntitlementState         string
	EntitlementAllowed       bool
	EntitlementBanner        string
	CanEnrollServer          bool
	CanOperate               bool
	CanManageSecrets         bool
	CanManageMembers         bool
	CanManageBilling         bool
	EnrollRestrictionReason  string
	OperateRestrictionReason string
	SecretsRestrictionReason string
	UntrustedBuildsAvailable bool
	UntrustedUnavailableNote string
}

// setupContext tracks the operator's selected onboarding resources per organization across refreshes and deep links.
type setupContext struct {
	ServerID  string `json:"server_id,omitempty"`
	RepoID    string `json:"repo_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	ServiceID string `json:"service_id,omitempty"`
	EnvID     string `json:"env_id,omitempty"`
	Framework string `json:"framework,omitempty"`
}

// setupStepView describes one of the 4 guided first-deployment steps.
type setupStepView struct {
	Number      int
	Key         string
	Title       string
	StatusLabel string // "Complete", "Next step", "In progress", "Pending verification", "Disconnected", "Failed", "Pending", "View only"
	StatusTone  string // "success", "primary", "info", "warning", "danger", "neutral"
	IsComplete  bool
	IsCurrent   bool
	IsBlocked   bool
	Summary     string
	Detail      string
	ActionLabel string
	ActionHref  string
	CanExecute  bool
}

// setupFlowState drives both the empty/onboarding dashboard and prerequisite guidance on /deployments.
type setupFlowState struct {
	ShowProminentSetup       bool
	ForceOpenDrawer          bool
	HasHealthyRelease        bool
	CompletedSteps           int
	TotalSteps               int
	SelectedProject          *domain.Project
	SelectedService          *domain.Service
	SelectedEnv              *domain.Environment
	SelectedServer           *domain.Server
	SelectedRepo             *domain.RepositoryConnection
	SelectedFramework        string
	PrimaryActionLabel       string
	PrimaryActionHref        string
	PrimaryActionIsEnroll    bool
	NewDeploymentReady       bool
	NewDeploymentHref        string
	MissingPrerequisiteTitle string
	MissingPrerequisiteBody  string
	NextEligibleLabel        string
	NextEligibleHref         string
	Steps                    []setupStepView
}

// workspaceRunRecord summarizes a live/disposable deployment run executed inside this workspace (kept separate from baseline qualification).
type workspaceRunRecord struct {
	ReleaseID     string
	OperationID   string
	Environment   string
	EnvKind       string
	ServerName    string
	Target        string
	SourceCommit  string
	Status        string
	StatusTone    string
	HealthSummary string
	CreatedAt     string
}

// frameworkMatrixRow joins a framework deployment contract with host toolchain discovery and recorded execution evidence.
type frameworkMatrixRow struct {
	Contract          profiles.FrameworkContract
	IsSelectable      bool
	IsLaunchTarget    bool
	Qualification     profiles.FrameworkQualificationStatus // Host toolchain/checkout probe
	Evidence          profiles.ProfileQualificationEvaluation
	DetailHref        string
	WorkspaceRunCount int
}

// profileDetailView backs GET /profiles/:framework with full version, target, check-by-check evidence, and separate workspace runs.
type profileDetailView struct {
	Row             frameworkMatrixRow
	EvaluatedTarget string
	TargetOptions   []string
	WorkspaceRuns   []workspaceRunRecord
}

// releaseHistoryRow enriches a Release with rollback eligibility and serving status.
type releaseHistoryRow struct {
	Release               domain.Release
	EnvName               string
	EnvKind               string
	EnvDomain             string
	ServiceName           string
	ServerName            string
	CommitShort           string
	IsCurrentlyServing    bool
	StatusLabel           string
	StatusTone            string
	CreatedAtDisplay      string
	ActivatedAtDisplay    string
	OperationHref         string
	CanRollback           bool
	RollbackBlockedReason string
}

// operationSummaryRow enriches an Operation with human-readable step, failure guidance, and log deep links.
type operationSummaryRow struct {
	Operation       domain.Operation
	EnvName         string
	ServiceName     string
	ServerName      string
	StateLabel      string
	StateTone       string
	StepDisplay     string
	IsActive        bool
	IsFailed        bool
	IsUncertain     bool
	DetailHref      string
	UpdatedDisplay  string
	GuidanceSummary string
}

// environmentReleaseStatus answers the 3 operator questions per environment at a glance:
//  1. Which commit is live?
//  2. Which environment and server are serving it?
//  3. If the latest attempt failed, which step failed and what can I do next?
type environmentReleaseStatus struct {
	Env                   domain.Environment
	Project               domain.Project
	Service               domain.Service
	Server                *domain.Server
	ServerName            string
	ServerTarget          string
	ServerState           string
	ServerStateTone       string
	IsServerDisconnected  bool
	IsStale               bool
	StaleExplanation      string
	ServingRelease        *domain.Release
	LiveCommitShort       string
	LiveCommitFull        string
	ServingSince          string
	ServingSummary        string
	CanaryRelease         *domain.Release
	CanaryCommitShort     string
	StableWeightPct       int
	EnvVarsSorted         []envVarPair
	ClusterSize           int
	RollingBatchSize      int
	ClusterHosts          []clusterHostView
	LatestOperation       *domain.Operation
	LatestCandidate       *domain.Release
	LatestOpStateLabel    string
	LatestOpTone          string
	LatestOpStep          string
	LatestOpUpdated       string
	LatestOpHref          string
	IsBusy                bool
	HasFailedAttempt      bool
	FailedStepLabel       string
	FailedReason          string
	NextStepGuidance      string
	CanRetry              bool
	RetryBranch           string
	RetryCommit           string
	EligibleRollback      *domain.Release
	CanRollback           bool
	RollbackBlockedReason string
	PromotionTargets      []domain.Environment
	ProfileQualification  profiles.ProfileQualificationEvaluation
	ProfileDetailHref     string
}

// byosKitView backs the one-click Ubuntu/Debian BYOS & Hostinger VPS onboarding card on /servers.
type byosKitView struct {
	Server             domain.Server
	TargetArch         string
	Script             string
	ScriptDownloadHref string
	BinaryDownloadHref string
	AltArch            string
	AltBinaryHref      string
}

type clusterHostView struct {
	ServerID        string
	ServerName      string
	IsPrimary       bool
	IsSelected      bool
	ActiveReleaseID string
	HTTPAddr        string
	HealthState     string
	HealthTone      string
	LatencyMS       int64
	ErrorDetail     string
}

type backingServiceView struct {
	Record                domain.BackingServiceRecord
	ServerName            string
	LinkedEnvName         string
	LastSnapshotShort     string
	LastSnapshotAtDisplay string
}

func computeUIPermissions(s *Service, org domain.Organization, mem domain.Membership) uiPermissions {
	role := strings.ToLower(strings.TrimSpace(mem.Role))
	roleLabel := capitalizeWord(defaultStr(role, "viewer"))
	entErr := s.Billing.CheckMutationEntitlement(org, time.Now().UTC())
	entOK := entErr == nil

	var entBanner string
	if entErr != nil {
		entBanner = fmt.Sprintf("Subscription state is %s: existing customer workloads remain running and standalone offboarding export stays available, while new control-plane mutations are paused until billing is renewed.", org.EntitlementState)
	}

	isAdminPlus := RoleRank(role) >= RoleRank(domain.RoleAdmin)
	isOperatorPlus := RoleRank(role) >= RoleRank(domain.RoleOperator)
	isBillingAllowed := role == domain.RoleBilling || isAdminPlus

	p := uiPermissions{
		Role:                     role,
		RoleLabel:                roleLabel,
		EntitlementState:         string(org.EntitlementState),
		EntitlementAllowed:       entOK,
		EntitlementBanner:        entBanner,
		CanEnrollServer:          isAdminPlus && entOK,
		CanOperate:               isOperatorPlus && entOK,
		CanManageSecrets:         isAdminPlus && entOK,
		CanManageMembers:         isAdminPlus,
		CanManageBilling:         isBillingAllowed,
		UntrustedBuildsAvailable: s.hostReport.UntrustedBuildsPermitted,
	}

	if !s.hostReport.UntrustedBuildsPermitted {
		p.UntrustedUnavailableNote = "Untrusted/hostile repository isolation is unavailable on this host (verified Linux OCI/microVM isolation not detected). Trusted and customer-controlled profiles execute in supervised 0700 process groups."
	}

	if !isAdminPlus {
		p.EnrollRestrictionReason = fmt.Sprintf("Enrolling or revoking servers requires Organization Admin or Owner permissions (your current role is %s).", roleLabel)
		p.SecretsRestrictionReason = fmt.Sprintf("Sealing or rotating Vault secrets requires Organization Admin or Owner permissions (your current role is %s).", roleLabel)
	} else if !entOK {
		p.EnrollRestrictionReason = entBanner
		p.SecretsRestrictionReason = entBanner
	}

	if !isOperatorPlus {
		p.OperateRestrictionReason = fmt.Sprintf("Connecting Git sources, creating projects/environments, and running deployments require Operator, Admin, or Owner permissions (your current role is %s — read-only).", roleLabel)
	} else if !entOK {
		p.OperateRestrictionReason = entBanner
	}

	return p
}

func loadAndSyncSetupContext(r *http.Request, orgID string) setupContext {
	var sc setupContext
	sess := session.FromContext(r.Context())
	key := "setup_ctx_" + orgID
	if sess != nil {
		if raw := sess.Get(key); raw != "" {
			_ = json.Unmarshal([]byte(raw), &sc)
		}
	}
	q := r.URL.Query()
	changed := false
	if v := strings.TrimSpace(q.Get("setup_project_id")); v != "" {
		sc.ProjectID = v
		sc.ServiceID = ""
		sc.EnvID = ""
		changed = true
	}
	if v := strings.TrimSpace(q.Get("setup_service_id")); v != "" {
		sc.ServiceID = v
		sc.EnvID = ""
		changed = true
	}
	if v := strings.TrimSpace(q.Get("setup_env_id")); v != "" {
		sc.EnvID = v
		changed = true
	} else if v := strings.TrimSpace(q.Get("env_id")); v != "" {
		sc.EnvID = v
		changed = true
	}
	if v := strings.TrimSpace(q.Get("setup_server_id")); v != "" {
		sc.ServerID = v
		changed = true
	}
	if v := strings.TrimSpace(q.Get("setup_repo_id")); v != "" {
		sc.RepoID = v
		if strings.TrimSpace(q.Get("setup_framework")) == "" {
			sc.Framework = ""
		}
		changed = true
	}
	if v := strings.ToLower(strings.TrimSpace(q.Get("setup_framework"))); v != "" {
		if _, err := profiles.ResolveByFramework(v); err == nil {
			sc.Framework = v
			changed = true
		}
	}
	if changed && sess != nil {
		if b, err := json.Marshal(sc); err == nil {
			sess.Set(key, string(b))
		}
	}
	return sc
}

func updateSetupContextInSession(r *http.Request, orgID string, mutate func(*setupContext)) {
	sess := session.FromContext(r.Context())
	if sess == nil || strings.TrimSpace(orgID) == "" {
		return
	}
	key := "setup_ctx_" + orgID
	var sc setupContext
	if raw := sess.Get(key); raw != "" {
		_ = json.Unmarshal([]byte(raw), &sc)
	}
	mutate(&sc)
	if b, err := json.Marshal(sc); err == nil {
		sess.Set(key, string(b))
	}
}

func buildSetupFlowState(
	r *http.Request,
	org domain.Organization,
	perms uiPermissions,
	servers []domain.Server,
	repos []domain.RepositoryConnection,
	projects []domain.Project,
	services []domain.Service,
	envs []domain.Environment,
	ops []domain.Operation,
	rels []domain.Release,
) setupFlowState {
	orgID := org.OrgID
	orgQ := "org_id=" + url.QueryEscape(orgID)
	sc := loadAndSyncSetupContext(r, orgID)

	srvByID := make(map[string]domain.Server, len(servers))
	serversUsedByProject := make(map[string]map[string]bool)
	for _, sv := range servers {
		srvByID[sv.ServerID] = sv
	}

	repoByID := make(map[string]domain.RepositoryConnection, len(repos))
	reposUsedByProject := make(map[string]map[string]bool)
	for _, rc := range repos {
		repoByID[rc.RepoID] = rc
	}
	for _, svcItem := range services {
		if svcItem.RepoID != "" {
			if reposUsedByProject[svcItem.RepoID] == nil {
				reposUsedByProject[svcItem.RepoID] = make(map[string]bool)
			}
			reposUsedByProject[svcItem.RepoID][svcItem.ProjectID] = true
		}
	}
	for _, envItem := range envs {
		if envItem.ServerID != "" {
			if serversUsedByProject[envItem.ServerID] == nil {
				serversUsedByProject[envItem.ServerID] = make(map[string]bool)
			}
			serversUsedByProject[envItem.ServerID][envItem.ProjectID] = true
		}
	}

	// 0. If an explicit env_id / setup_env_id was requested in ActiveOrg, align project/service scope to it
	explicitNewProject := sc.ProjectID == "new"
	if !explicitNewProject && sc.EnvID != "" {
		for _, ev := range envs {
			if ev.EnvID == sc.EnvID {
				sc.ProjectID = ev.ProjectID
				sc.ServiceID = ev.ServiceID
				break
			}
		}
	}

	// 1. Resolve selected Project (strictly within ActiveOrg)
	var selProj *domain.Project
	if !explicitNewProject && sc.ProjectID != "" {
		for i := range projects {
			if projects[i].ProjectID == sc.ProjectID {
				cp := projects[i]
				selProj = &cp
				break
			}
		}
	}
	if !explicitNewProject && selProj == nil && len(projects) > 0 {
		// Prefer most recently created project
		sortedProj := slices.Clone(projects)
		sort.Slice(sortedProj, func(i, j int) bool { return sortedProj[i].CreatedAt.After(sortedProj[j].CreatedAt) })
		cp := sortedProj[0]
		selProj = &cp
	}

	// 2. Resolve selected Service strictly inside SelectedProject
	var selSvc *domain.Service
	if selProj != nil {
		var projServices []domain.Service
		for _, sv := range services {
			if sv.ProjectID == selProj.ProjectID {
				projServices = append(projServices, sv)
			}
		}
		if sc.ServiceID != "" {
			for i := range projServices {
				if projServices[i].ServiceID == sc.ServiceID {
					cp := projServices[i]
					selSvc = &cp
					break
				}
			}
		}
		if selSvc == nil && len(projServices) > 0 {
			sort.Slice(projServices, func(i, j int) bool { return projServices[i].CreatedAt.After(projServices[j].CreatedAt) })
			cp := projServices[0]
			selSvc = &cp
		}
	}

	// 3. Resolve selected Staging (or active) Environment strictly inside SelectedService
	var selEnv *domain.Environment
	if selSvc != nil {
		var svcEnvs []domain.Environment
		for _, ev := range envs {
			if ev.ServiceID == selSvc.ServiceID {
				svcEnvs = append(svcEnvs, ev)
			}
		}
		if sc.EnvID != "" {
			for i := range svcEnvs {
				if svcEnvs[i].EnvID == sc.EnvID {
					cp := svcEnvs[i]
					selEnv = &cp
					break
				}
			}
		}
		if selEnv == nil {
			// Prefer staging environment for first-deployment onboarding
			for i := range svcEnvs {
				if isStagingEnvironment(svcEnvs[i]) {
					cp := svcEnvs[i]
					selEnv = &cp
					break
				}
			}
		}
		if selEnv == nil && len(svcEnvs) > 0 {
			cp := svcEnvs[0]
			selEnv = &cp
		}
	}

	explicitServerParam := strings.TrimSpace(r.URL.Query().Get("setup_server_id")) != ""
	explicitRepoParam := strings.TrimSpace(r.URL.Query().Get("setup_repo_id")) != ""
	multiProjectUnbound := explicitNewProject || (selProj != nil && len(projects) > 1)

	projScopeName := "this new project"
	if selProj != nil {
		projScopeName = selProj.Name
	}

	// 4. Resolve selected Server for this deployment configuration (never accidentally completed by an unrelated project's server)
	var selSrv *domain.Server
	serverBoundOnlyToOtherProject := false
	if selEnv != nil && selEnv.ServerID != "" {
		if sv, ok := srvByID[selEnv.ServerID]; ok {
			selSrv = &sv
		}
	} else if sc.ServerID != "" && (!multiProjectUnbound || explicitServerParam || (selProj != nil && serversUsedByProject[sc.ServerID][selProj.ProjectID])) {
		if sv, ok := srvByID[sc.ServerID]; ok {
			if selProj == nil || len(serversUsedByProject[sv.ServerID]) == 0 || serversUsedByProject[sv.ServerID][selProj.ProjectID] {
				selSrv = &sv
			}
		}
	}
	if selSrv == nil && len(servers) > 0 {
		if multiProjectUnbound {
			var boundCandidates []domain.Server
			if selProj != nil {
				for _, sv := range servers {
					if serversUsedByProject[sv.ServerID][selProj.ProjectID] {
						boundCandidates = append(boundCandidates, sv)
					}
				}
			}
			if len(boundCandidates) > 0 {
				selSrv = pickRepresentativeServer(boundCandidates)
			} else {
				serverBoundOnlyToOtherProject = true
			}
		} else {
			var candidates []domain.Server
			for _, sv := range servers {
				usedBy := serversUsedByProject[sv.ServerID]
				if selProj == nil || len(usedBy) == 0 || usedBy[selProj.ProjectID] {
					candidates = append(candidates, sv)
				}
			}
			if len(candidates) > 0 {
				selSrv = pickRepresentativeServer(candidates)
			} else if selProj != nil {
				serverBoundOnlyToOtherProject = true
			}
		}
	}

	// 5. Resolve selected Git Repository for this deployment configuration (never accidentally completed by an unrelated project's repo)
	var selRepo *domain.RepositoryConnection
	repoBoundOnlyToOtherProject := false
	if selSvc != nil {
		if selSvc.RepoID != "" {
			if rc, ok := repoByID[selSvc.RepoID]; ok {
				selRepo = &rc
			}
		}
	} else if sc.RepoID != "" && (!multiProjectUnbound || explicitRepoParam || (selProj != nil && reposUsedByProject[sc.RepoID][selProj.ProjectID])) {
		if rc, ok := repoByID[sc.RepoID]; ok {
			if selProj == nil || len(reposUsedByProject[rc.RepoID]) == 0 || reposUsedByProject[rc.RepoID][selProj.ProjectID] {
				selRepo = &rc
			}
		}
	}
	if selRepo == nil && selSvc == nil && len(repos) > 0 {
		if multiProjectUnbound {
			var boundCandidates []domain.RepositoryConnection
			if selProj != nil {
				for _, rc := range repos {
					if reposUsedByProject[rc.RepoID][selProj.ProjectID] {
						boundCandidates = append(boundCandidates, rc)
					}
				}
			}
			if len(boundCandidates) > 0 {
				sort.Slice(boundCandidates, func(i, j int) bool { return boundCandidates[i].CreatedAt.After(boundCandidates[j].CreatedAt) })
				cp := boundCandidates[0]
				selRepo = &cp
			} else {
				repoBoundOnlyToOtherProject = true
			}
		} else {
			var candidates []domain.RepositoryConnection
			for _, rc := range repos {
				usedBy := reposUsedByProject[rc.RepoID]
				if selProj == nil || len(usedBy) == 0 || usedBy[selProj.ProjectID] {
					candidates = append(candidates, rc)
				}
			}
			if len(candidates) > 0 {
				sort.Slice(candidates, func(i, j int) bool { return candidates[i].CreatedAt.After(candidates[j].CreatedAt) })
				cp := candidates[0]
				selRepo = &cp
			} else if selProj != nil {
				repoBoundOnlyToOtherProject = true
			}
		}
	}

	// Evaluate Step 1: Enroll server & confirm readiness
	step1 := setupStepView{
		Number:     1,
		Key:        "server",
		Title:      "Enroll server and confirm readiness",
		ActionHref: "/servers?" + orgQ + "#enroll-server",
		CanExecute: perms.CanEnrollServer,
	}
	switch {
	case selSrv != nil && selSrv.State == domain.ServerOnline:
		step1.IsComplete = true
		step1.StatusLabel = "Ready"
		step1.StatusTone = "success"
		step1.Summary = fmt.Sprintf("%s (%s) verified online via TLS RPC", selSrv.Name, profiles.FormatTarget(selSrv.OSName, selSrv.Arch))
		step1.Detail = fmt.Sprintf("HTTP %s · Agent %s", defaultStr(selSrv.HTTPAddr, selSrv.RPCAddr), defaultStr(selSrv.ContractVersion, "v2"))
		step1.ActionLabel = "View Server"
		step1.ActionHref = "/servers?" + orgQ + "#server-" + url.PathEscape(selSrv.ServerID)
		step1.CanExecute = true

	case selSrv != nil && (selSrv.State == domain.ServerPendingEnrollment || selSrv.State == domain.ServerProvisioning):
		step1.IsBlocked = true
		step1.StatusLabel = "Pending verification"
		step1.StatusTone = "warning"
		step1.Summary = fmt.Sprintf("%s is registered (%s) — agent readiness not yet verified", selSrv.Name, selSrv.State)
		step1.Detail = "Start rawxforge-agent on the host and run Verify Readiness over TLS RPC before deploying."
		step1.ActionLabel = "Verify Server"
		step1.ActionHref = "/servers?" + orgQ + "#server-" + url.PathEscape(selSrv.ServerID)

	case selSrv != nil && (selSrv.State == domain.ServerUnreachable || selSrv.State == domain.ServerDriftDetected):
		step1.IsBlocked = true
		step1.StatusLabel = "Disconnected"
		step1.StatusTone = "danger"
		step1.Summary = fmt.Sprintf("%s is currently %s", selSrv.Name, selSrv.State)
		step1.Detail = defaultStr(selSrv.DriftSummary, "Reconnect the customer-host agent and verify RPC connectivity to receive deployments.")
		step1.ActionLabel = "Reconnect Server"
		step1.ActionHref = "/servers?" + orgQ + "#server-" + url.PathEscape(selSrv.ServerID)

	case selSrv != nil && selSrv.State == domain.ServerRevoked:
		step1.IsBlocked = true
		step1.StatusLabel = "Token revoked"
		step1.StatusTone = "danger"
		step1.Summary = fmt.Sprintf("%s token was revoked", selSrv.Name)
		step1.Detail = "Enroll a new host credential before scheduling deployments."
		step1.ActionLabel = "Enroll Server"

	case selSrv != nil && selSrv.State == domain.ServerDetached:
		step1.IsBlocked = true
		step1.StatusLabel = "Host detached"
		step1.StatusTone = "neutral"
		step1.Summary = fmt.Sprintf("%s was detached from RawXForge management", selSrv.Name)
		step1.Detail = "Running customer workloads and shared/* data remain active on the host; enroll a server to resume managed deployments."
		step1.ActionLabel = "Enroll Server"

	case serverBoundOnlyToOtherProject:
		step1.StatusLabel = "Select or enroll server"
		step1.StatusTone = "info"
		step1.Summary = fmt.Sprintf("No server assigned to %s yet", projScopeName)
		step1.Detail = "Existing servers in this organization belong to another project; bind a server in Step 3 or enroll a dedicated host."
		step1.ActionLabel = "Select or Enroll Server"
		step1.ActionHref = "/projects?" + orgQ + "#create-environment"
		step1.CanExecute = perms.CanOperate || perms.CanEnrollServer

	default:
		step1.StatusLabel = "Not enrolled"
		step1.StatusTone = "neutral"
		step1.Summary = "No server enrolled in this organization yet"
		if perms.CanEnrollServer {
			step1.Detail = "Connect your VPS or local host agent with a scoped bearer token and TLS certificate."
			step1.ActionLabel = "Enroll Server"
		} else {
			step1.Detail = perms.EnrollRestrictionReason
			step1.ActionLabel = "View Servers"
			step1.CanExecute = false
		}
	}

	// Evaluate Step 2: Connect or select Git source, repository, and branch
	step2 := setupStepView{
		Number:     2,
		Key:        "git",
		Title:      "Connect Git source and choose branch",
		ActionHref: "/servers?" + orgQ + "#connect-git",
		CanExecute: perms.CanOperate,
	}
	if selRepo != nil && selRepo.Status == "connected" {
		branch := selRepo.DefaultBranch
		if selSvc != nil && strings.TrimSpace(selSvc.Branch) != "" {
			branch = selSvc.Branch
		}
		step2.IsComplete = true
		step2.StatusLabel = "Connected"
		step2.StatusTone = "success"
		step2.Summary = fmt.Sprintf("%s · branch %s", selRepo.RepoFullName, defaultStr(branch, "main"))
		step2.Detail = sanitizeDisplayURL(selRepo.CloneURL)
		step2.ActionLabel = "Manage Git Source"
	} else if selSvc != nil && selSvc.RepoID == "" {
		step2.StatusLabel = "Repository needed"
		step2.StatusTone = "warning"
		step2.Summary = fmt.Sprintf("Service %s has no Git source attached", selSvc.Name)
		step2.Detail = "Connect a Git repository (e.g. NexosJs or RawNode docs fixture) and bind it to your service."
		step2.ActionLabel = "Connect Git Source"
	} else if repoBoundOnlyToOtherProject {
		step2.StatusLabel = "Select or connect source"
		step2.StatusTone = "info"
		step2.Summary = fmt.Sprintf("No Git repository selected for %s", projScopeName)
		step2.Detail = "Another project in this organization has a Git source; connect a repository for this project or select one when adding its service."
		step2.ActionLabel = "Connect Git Source"
	} else {
		step2.StatusLabel = "Pending"
		step2.StatusTone = "neutral"
		step2.Summary = "No Git source connected yet"
		if perms.CanOperate {
			step2.Detail = "Connect a GitHub repository or local Git fixture and choose the branch to deploy."
			step2.ActionLabel = "Connect Git Source"
		} else {
			step2.Detail = perms.OperateRestrictionReason
			step2.ActionLabel = "View Git Sources"
		}
	}

	// Evaluate Step 3: Create or select project, service/profile, and staging environment
	step3 := setupStepView{
		Number:     3,
		Key:        "project",
		Title:      "Configure project, profile, and staging environment",
		ActionHref: "/projects?" + orgQ,
		CanExecute: perms.CanOperate,
	}
	switch {
	case selProj != nil && selSvc != nil && selEnv != nil && selEnv.ServerID != "":
		// Check whether Step 1 & Step 2 are also satisfied for this service/env
		if selSvc.RepoID != "" {
			step3.IsComplete = true
			step3.StatusLabel = "Configured"
			step3.StatusTone = "success"
		} else {
			step3.IsComplete = true
			step3.StatusLabel = "Configured (representative source)"
			step3.StatusTone = "success"
		}
		step3.Summary = fmt.Sprintf("%s / %s (%s) -> %s", selProj.Name, selSvc.Name, selSvc.ProfileName, selEnv.Name)
		step3.Detail = fmt.Sprintf("Domain %s · Environment kind: %s", selEnv.Domain, defaultStr(selEnv.Kind, "staging"))
		step3.ActionLabel = "Review Environment"
		step3.ActionHref = "/projects?" + orgQ + "#env-" + url.PathEscape(selEnv.EnvID)

	case selProj != nil && selSvc == nil:
		step3.StatusLabel = "Add service & profile"
		step3.StatusTone = "info"
		step3.Summary = fmt.Sprintf("Project %s created — select deployment profile next", selProj.Name)
		step3.Detail = "Choose NexosJs, RawNode, or another family profile and bind your connected Git repository."
		step3.ActionLabel = "Add Service"
		step3.ActionHref = "/projects?" + orgQ + "#create-service"

	case selProj != nil && selSvc != nil && selEnv == nil:
		step3.StatusLabel = "Add staging environment"
		step3.StatusTone = "info"
		step3.Summary = fmt.Sprintf("%s (%s) ready — create staging environment", selSvc.Name, selSvc.ProfileName)
		step3.Detail = "Bind the service to your enrolled server and staging domain."
		step3.ActionLabel = "Create Staging Environment"
		step3.ActionHref = "/projects?" + orgQ + "#create-environment"

	case selProj != nil && selSvc != nil && selEnv != nil && selEnv.ServerID == "":
		step3.StatusLabel = "Assign server"
		step3.StatusTone = "warning"
		step3.Summary = fmt.Sprintf("Environment %s has no target server assigned", selEnv.Name)
		step3.Detail = "Create or bind a staging environment targeting an online server."
		step3.ActionLabel = "Configure Environment"
		step3.ActionHref = "/projects?" + orgQ + "#create-environment"

	default:
		step3.StatusLabel = "Pending"
		step3.StatusTone = "neutral"
		step3.Summary = "No project or staging environment configured yet"
		if perms.CanOperate {
			step3.Detail = "Create a project, select a deployment profile (such as nexosjs/v1 or rawnode/v1), and add a Staging environment."
			step3.ActionLabel = "Create Project"
			step3.ActionHref = "/projects?" + orgQ + "#create-project"
		} else {
			step3.Detail = perms.OperateRestrictionReason
			step3.ActionLabel = "View Projects"
		}
	}

	// Evaluate Step 4: Start deployment & follow progress through first healthy release
	var activeRel *domain.Release
	var latestEnvOp *domain.Operation
	if selEnv != nil {
		if selEnv.ActiveReleaseID != "" {
			for i := range rels {
				if rels[i].ReleaseID == selEnv.ActiveReleaseID && rels[i].EnvID == selEnv.EnvID && rels[i].Status == "active" {
					cp := rels[i]
					activeRel = &cp
					break
				}
			}
		}
		for i := range ops {
			if ops[i].EnvID == selEnv.EnvID {
				cp := ops[i]
				latestEnvOp = &cp
				break
			}
		}
	}

	// Also check if ANY environment in the active org has a healthy active release when no explicit unfinished project was selected
	anyHealthyInOrg := false
	for _, ev := range envs {
		if ev.ActiveReleaseID != "" && ev.ObservedState == "healthy" {
			anyHealthyInOrg = true
			break
		}
	}

	step4 := setupStepView{
		Number:     4,
		Key:        "deploy",
		Title:      "Start deployment and verify first healthy release",
		ActionHref: "/deployments?" + orgQ + "#trigger-deploy",
		CanExecute: perms.CanOperate && step1.IsComplete && step3.IsComplete,
	}

	switch {
	case activeRel != nil && selEnv != nil && selEnv.ObservedState == "healthy":
		step4.IsComplete = true
		step4.StatusLabel = "Healthy release live"
		step4.StatusTone = "success"
		step4.Summary = fmt.Sprintf("Release v%d (%s) is serving on %s", activeRel.VersionNumber, shortSHA(activeRel.SourceCommit), selEnv.Name)
		step4.Detail = fmt.Sprintf("Domain %s · %s", selEnv.Domain, defaultStr(activeRel.HealthSummary, "health probes passing"))
		step4.ActionLabel = "View Release"
		step4.ActionHref = "/deployments?" + orgQ
		step4.CanExecute = true

	case latestEnvOp != nil && isOperationActive(latestEnvOp.State):
		step4.StatusLabel = "In progress"
		step4.StatusTone = "info"
		step4.Summary = fmt.Sprintf("Operation %s is %s (%s)", latestEnvOp.OperationID, latestEnvOp.State, describeOperationStep(*latestEnvOp))
		step4.Detail = "Waiting for backend build, candidate readiness verification, and atomic cutover before marking healthy."
		step4.ActionLabel = "Follow Live Progress"
		step4.ActionHref = "/operations/" + url.PathEscape(latestEnvOp.OperationID) + "?" + orgQ
		step4.CanExecute = true

	case latestEnvOp != nil && (latestEnvOp.State == domain.OpFailed || latestEnvOp.State == domain.OpUncertain):
		step4.IsBlocked = true
		step4.StatusLabel = capitalizeWord(string(latestEnvOp.State))
		step4.StatusTone = "danger"
		step4.Summary = fmt.Sprintf("Attempt failed at %s", describeOperationStep(*latestEnvOp))
		step4.Detail = sErrorSummary(*latestEnvOp)
		step4.ActionLabel = "Inspect Logs & Retry"
		step4.ActionHref = "/operations/" + url.PathEscape(latestEnvOp.OperationID) + "?" + orgQ
		step4.CanExecute = true

	default:
		step4.StatusLabel = "Pending"
		step4.StatusTone = "neutral"
		if step1.IsComplete && step3.IsComplete && selEnv != nil {
			step4.Summary = fmt.Sprintf("Ready to deploy %s to %s", selSvc.Name, selEnv.Name)
			step4.Detail = "Trigger the initial build, candidate health check, and atomic release cutover."
			step4.ActionLabel = "Start Deployment"
			step4.ActionHref = "/deployments?" + orgQ + "&env_id=" + url.QueryEscape(selEnv.EnvID) + "#trigger-deploy"
		} else {
			step4.Summary = "Complete server, Git source, and staging environment setup first"
			step4.Detail = "Once Steps 1–3 are ready, launch the deployment and follow live operation logs."
			step4.ActionLabel = "Open Deployments"
		}
	}

	steps := []setupStepView{step1, step2, step3, step4}
	completed := 0
	currentIdx := -1
	for i := range steps {
		if steps[i].IsComplete {
			completed++
		} else if currentIdx == -1 {
			currentIdx = i
		}
	}
	if currentIdx >= 0 {
		steps[currentIdx].IsCurrent = true
		if steps[currentIdx].StatusTone == "neutral" && (perms.CanOperate || perms.CanEnrollServer) {
			steps[currentIdx].StatusLabel = "Next step"
			steps[currentIdx].StatusTone = "primary"
		}
	}

	hasHealthySelected := step4.IsComplete
	if !explicitNewProject && sc.ProjectID == "" && anyHealthyInOrg && selEnv != nil && selEnv.ActiveReleaseID != "" {
		hasHealthySelected = true
	}

	forceOpen := r.URL.Query().Get("setup") == "open" || explicitNewProject || (sc.ProjectID != "" && !step4.IsComplete)
	showProminent := !hasHealthySelected || forceOpen

	selectedFramework := sc.Framework
	if selectedFramework == "" && selRepo != nil {
		selectedFramework = inferFrameworkFromRepo(*selRepo)
	}

	flow := setupFlowState{
		ShowProminentSetup: showProminent,
		ForceOpenDrawer:    forceOpen,
		HasHealthyRelease:  hasHealthySelected || anyHealthyInOrg,
		CompletedSteps:     completed,
		TotalSteps:         4,
		SelectedProject:    selProj,
		SelectedService:    selSvc,
		SelectedEnv:        selEnv,
		SelectedServer:     selSrv,
		SelectedRepo:       selRepo,
		SelectedFramework:  selectedFramework,
		NewDeploymentReady: step1.IsComplete && step2.IsComplete && step3.IsComplete && perms.CanOperate,
		NewDeploymentHref:  "/deployments?" + orgQ + "#trigger-deploy",
		Steps:              steps,
	}

	// Derive primary action & missing-prerequisite routing strictly from permissions + backend state
	if !step1.IsComplete {
		flow.MissingPrerequisiteTitle = "Server readiness is required before deploying"
		if selSrv == nil && serverBoundOnlyToOtherProject {
			flow.MissingPrerequisiteBody = fmt.Sprintf("Step 1 of 4: Select an online organization server for %s in Step 3 or enroll a dedicated host before deploying.", projScopeName)
		} else if selSrv == nil {
			flow.MissingPrerequisiteBody = "Step 1 of 4: Enroll a target server and confirm its TLS RPC agent is online so RawXForge has a verified host to stage and serve your release."
		} else {
			flow.MissingPrerequisiteBody = fmt.Sprintf("Step 1 of 4: Server %s is currently %s. Verify or reconnect the host agent before starting a deployment.", selSrv.Name, selSrv.State)
		}
		if perms.CanEnrollServer {
			flow.PrimaryActionLabel = step1.ActionLabel
			flow.PrimaryActionHref = step1.ActionHref
			flow.PrimaryActionIsEnroll = !serverBoundOnlyToOtherProject
			flow.NextEligibleLabel = step1.ActionLabel
			flow.NextEligibleHref = step1.ActionHref
		} else if perms.CanOperate {
			flow.MissingPrerequisiteBody += " " + perms.EnrollRestrictionReason
			flow.PrimaryActionLabel = step2.ActionLabel
			flow.PrimaryActionHref = step2.ActionHref
			flow.NextEligibleLabel = step2.ActionLabel
			flow.NextEligibleHref = step2.ActionHref
		} else {
			flow.NextEligibleLabel = "View Server Status"
			flow.NextEligibleHref = "/servers?" + orgQ
		}
	} else if !step2.IsComplete {
		flow.MissingPrerequisiteTitle = "Connect or select a Git source next"
		if selSvc != nil && selSvc.RepoID == "" {
			flow.MissingPrerequisiteBody = fmt.Sprintf("Step 2 of 4: Service %s has no Git source attached yet. Connect your Git repository (or deploy the built-in representative app below).", selSvc.Name)
		} else {
			flow.MissingPrerequisiteBody = "Step 2 of 4: Your server is online. Connect your Git repository (for example, NexosJs or RawNode docs) and choose the branch to deploy."
		}
		if perms.CanOperate {
			flow.PrimaryActionLabel = step2.ActionLabel
			flow.PrimaryActionHref = step2.ActionHref
			flow.NextEligibleLabel = step2.ActionLabel
			flow.NextEligibleHref = step2.ActionHref
		}
	} else if !step3.IsComplete {
		flow.MissingPrerequisiteTitle = "Project and staging environment required"
		flow.MissingPrerequisiteBody = "Step 3 of 4: Create or select your project, bind a framework deployment profile, and add a staging environment targeting your online server."
		if perms.CanOperate {
			flow.PrimaryActionLabel = step3.ActionLabel
			flow.PrimaryActionHref = step3.ActionHref
			flow.NextEligibleLabel = step3.ActionLabel
			flow.NextEligibleHref = step3.ActionHref
		}
	} else {
		if perms.CanOperate {
			flow.PrimaryActionLabel = "New Deployment"
			if selEnv != nil {
				flow.PrimaryActionHref = "/deployments?" + orgQ + "&env_id=" + url.QueryEscape(selEnv.EnvID) + "#trigger-deploy"
				flow.NewDeploymentHref = flow.PrimaryActionHref
			} else {
				flow.PrimaryActionHref = "/deployments?" + orgQ + "#trigger-deploy"
			}
		}
	}

	return flow
}

func buildFrameworkRowsAndDetail(
	s *Service,
	r *http.Request,
	orgID string,
	selectedFramework string,
	servers []domain.Server,
	envs []domain.Environment,
	rels []domain.Release,
	flow setupFlowState,
) (rows []frameworkMatrixRow, selectableCount int, declaredScope int, targetQualifiedCount int, evaluatedTarget string, targetOpts []string, detail *profileDetailView) {
	declaredScope = profiles.DeclaredScopeCount()
	enabledContracts := s.EnabledProfilesCatalog()
	selectableCount = len(enabledContracts)
	enabledMap := make(map[string]bool, len(enabledContracts))
	for _, ec := range enabledContracts {
		enabledMap[ec.Framework] = true
	}

	// Determine target OS/arch to evaluate against:
	// 1. Explicit ?target=os/arch query parameter
	// 2. Selected/online server in ActiveOrg
	// 3. Local control-plane host target (darwin/amd64)
	explicitTarget := strings.TrimSpace(r.URL.Query().Get("target"))
	var evalOS, evalArch string
	if explicitTarget != "" {
		evalOS, evalArch = profiles.ParseTarget(explicitTarget)
	} else if flow.SelectedServer != nil {
		evalOS, evalArch = flow.SelectedServer.OSName, flow.SelectedServer.Arch
	} else if repSrv := pickRepresentativeServer(servers); repSrv != nil {
		evalOS, evalArch = repSrv.OSName, repSrv.Arch
	} else {
		evalOS, evalArch = s.hostReport.GOOS, s.hostReport.GOARCH
	}
	evaluatedTarget = profiles.FormatTarget(evalOS, evalArch)

	manifest := s.QualificationManifest()

	// Build lookup maps for separate workspace deployment runs
	envByID := make(map[string]domain.Environment, len(envs))
	for _, e := range envs {
		envByID[e.EnvID] = e
	}
	srvByID := make(map[string]domain.Server, len(servers))
	for _, sv := range servers {
		srvByID[sv.ServerID] = sv
	}
	runsByFramework := make(map[string][]workspaceRunRecord)
	for _, rel := range rels {
		ev := envByID[rel.EnvID]
		sv := srvByID[ev.ServerID]
		runsByFramework[rel.Framework] = append(runsByFramework[rel.Framework], workspaceRunRecord{
			ReleaseID:     rel.ReleaseID,
			OperationID:   rel.OperationID,
			Environment:   defaultStr(ev.Name, rel.EnvID),
			EnvKind:       defaultStr(ev.Kind, "staging"),
			ServerName:    defaultStr(sv.Name, ev.ServerID),
			Target:        profiles.FormatTarget(sv.OSName, sv.Arch),
			SourceCommit:  shortSHA(rel.SourceCommit),
			Status:        rel.Status,
			StatusTone:    releaseStatusTone(rel.Status),
			HealthSummary: defaultStr(rel.HealthSummary, "recorded"),
			CreatedAt:     formatTimestamp(rel.CreatedAt),
		})
	}

	orgQ := "org_id=" + url.QueryEscape(orgID)
	targetQ := ""
	if explicitTarget != "" {
		targetQ = "&target=" + url.QueryEscape(evaluatedTarget)
	}

	targetOpts = []string{"darwin/amd64", "linux/amd64", "linux/arm64", "darwin/arm64"}
	if evaluatedTarget != "" && !slices.Contains(targetOpts, evaluatedTarget) {
		targetOpts = append([]string{evaluatedTarget}, targetOpts...)
	}

	for _, c := range profiles.Catalog() {
		var hostQual profiles.FrameworkQualificationStatus
		for _, cand := range s.hostReport.Frameworks {
			if cand.Framework == c.Framework {
				hostQual = cand
				break
			}
		}
		isSel := enabledMap[c.Framework]
		ev := profiles.EvaluateProfileQualification(c, manifest, evalOS, evalArch, false)
		if isSel && ev.IsQualified {
			targetQualifiedCount++
		}
		row := frameworkMatrixRow{
			Contract:          c,
			IsSelectable:      isSel,
			IsLaunchTarget:    c.LaunchPriority == "initial_public_launch",
			Qualification:     hostQual,
			Evidence:          ev,
			DetailHref:        "/profiles/" + url.PathEscape(c.Framework) + "?" + orgQ + targetQ,
			WorkspaceRunCount: len(runsByFramework[c.Framework]),
		}
		rows = append(rows, row)
		if selectedFramework != "" && (strings.EqualFold(c.Framework, selectedFramework) || strings.EqualFold(c.BaseProfile.Name, selectedFramework)) {
			detail = &profileDetailView{
				Row:             row,
				EvaluatedTarget: evaluatedTarget,
				TargetOptions:   targetOpts,
				WorkspaceRuns:   runsByFramework[c.Framework],
			}
		}
	}
	return rows, selectableCount, declaredScope, targetQualifiedCount, evaluatedTarget, targetOpts, detail
}

func buildReleaseAndOperationViews(
	s *Service,
	orgID string,
	perms uiPermissions,
	projects []domain.Project,
	services []domain.Service,
	envs []domain.Environment,
	servers []domain.Server,
	ops []domain.Operation,
	rels []domain.Release,
) ([]environmentReleaseStatus, []releaseHistoryRow, []operationSummaryRow) {
	manifest := s.QualificationManifest()
	projByID := make(map[string]domain.Project, len(projects))
	for _, p := range projects {
		projByID[p.ProjectID] = p
	}
	svcByID := make(map[string]domain.Service, len(services))
	for _, sv := range services {
		svcByID[sv.ServiceID] = sv
	}
	srvByID := make(map[string]domain.Server, len(servers))
	for _, sr := range servers {
		srvByID[sr.ServerID] = sr
	}
	envByID := make(map[string]domain.Environment, len(envs))
	for _, ev := range envs {
		envByID[ev.EnvID] = ev
	}
	relByID := make(map[string]domain.Release, len(rels))
	relsByEnv := make(map[string][]domain.Release)
	for _, rel := range rels {
		relByID[rel.ReleaseID] = rel
		relsByEnv[rel.EnvID] = append(relsByEnv[rel.EnvID], rel)
	}
	opsByEnv := make(map[string][]domain.Operation)
	for _, op := range ops {
		if op.EnvID != "" {
			opsByEnv[op.EnvID] = append(opsByEnv[op.EnvID], op)
		}
	}

	orgQ := "org_id=" + url.QueryEscape(orgID)
	sortedEnvs := slices.Clone(envs)
	sort.Slice(sortedEnvs, func(i, j int) bool { return sortedEnvs[i].UpdatedAt.After(sortedEnvs[j].UpdatedAt) })

	envBusy := make(map[string]bool, len(envs))
	var envStatuses []environmentReleaseStatus

	for _, ev := range sortedEnvs {
		proj := projByID[ev.ProjectID]
		svcItem := svcByID[ev.ServiceID]
		var srvPtr *domain.Server
		srvName := "Unassigned"
		srvTarget := "unassigned"
		srvState := "unassigned"
		if sr, ok := srvByID[ev.ServerID]; ok {
			cp := sr
			srvPtr = &cp
			srvName = sr.Name
			srvTarget = profiles.FormatTarget(sr.OSName, sr.Arch)
			srvState = string(sr.State)
		}

		st := environmentReleaseStatus{
			Env:                  ev,
			Project:              proj,
			Service:              svcItem,
			Server:               srvPtr,
			ServerName:           srvName,
			ServerTarget:         srvTarget,
			ServerState:          srvState,
			ServerStateTone:      serverStateTone(srvState),
			IsServerDisconnected: srvPtr == nil || srvPtr.State != domain.ServerOnline,
		}

		if contract, cerr := profiles.ResolveByFramework(svcItem.Framework); cerr == nil {
			var tOS, tArch string
			if srvPtr != nil {
				tOS, tArch = srvPtr.OSName, srvPtr.Arch
			}
			hasOverride := len(svcItem.BuildCommandOverride) > 0 || strings.TrimSpace(svcItem.EntrypointOverride) != ""
			st.ProfileQualification = profiles.EvaluateProfileQualification(contract, manifest, tOS, tArch, hasOverride)
			tQuery := ""
			if srvTarget != "" && srvTarget != "unassigned" {
				tQuery = "&target=" + url.QueryEscape(srvTarget)
			}
			st.ProfileDetailHref = "/profiles/" + url.PathEscape(svcItem.Framework) + "?" + orgQ + tQuery
		}

		if srvPtr != nil && srvPtr.State == domain.ServerDetached {
			st.IsStale = true
			st.StaleExplanation = fmt.Sprintf("Host %s is detached (customer-managed); displayed release continues running independently on the host.", srvPtr.Name)
		} else if srvPtr != nil && (srvPtr.State == domain.ServerUnreachable || srvPtr.State == domain.ServerDriftDetected || srvPtr.State == domain.ServerRevoked) {
			st.IsStale = true
			st.StaleExplanation = fmt.Sprintf("Host %s is %s; displayed release reflects last verified control-plane record.", srvPtr.Name, srvPtr.State)
		} else if ev.ObservedState == "degraded" || ev.ObservedState == "drifted" {
			st.IsStale = true
			st.StaleExplanation = defaultStr(ev.DriftNotes, fmt.Sprintf("Environment state is %s; inspect host health.", ev.ObservedState))
		}

		// 1. Currently serving release (strictly from Env.ActiveReleaseID!)
		if ev.ActiveReleaseID != "" {
			if activeRel, ok := relByID[ev.ActiveReleaseID]; ok {
				cp := activeRel
				st.ServingRelease = &cp
				st.LiveCommitFull = activeRel.SourceCommit
				st.LiveCommitShort = shortSHA(activeRel.SourceCommit)
				if activeRel.ActivatedAt != nil {
					st.ServingSince = formatTimestamp(*activeRel.ActivatedAt)
				} else {
					st.ServingSince = formatTimestamp(activeRel.CreatedAt)
				}
				addr := ev.Domain
				if ev.ObservedHTTPAddr != "" {
					addr = fmt.Sprintf("%s (%s)", ev.Domain, ev.ObservedHTTPAddr)
				}
				st.ServingSummary = fmt.Sprintf("v%d · commit %s on %s via %s", activeRel.VersionNumber, st.LiveCommitShort, addr, srvName)
			}
		}

		if ev.CanaryReleaseID != "" && ev.CanaryWeightPct > 0 {
			st.StableWeightPct = max(0, 100-ev.CanaryWeightPct)
			st.CanaryCommitShort = shortSHA(ev.CanaryCommitSHA)
			if canRel, ok := relByID[ev.CanaryReleaseID]; ok {
				cp := canRel
				st.CanaryRelease = &cp
				if st.CanaryCommitShort == "" {
					st.CanaryCommitShort = shortSHA(canRel.SourceCommit)
				}
			}
		}

		if len(ev.EnvVars) > 0 {
			keys := make([]string, 0, len(ev.EnvVars))
			for k := range ev.EnvVars {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			st.EnvVarsSorted = make([]envVarPair, 0, len(keys))
			for _, k := range keys {
				st.EnvVarsSorted = append(st.EnvVarsSorted, envVarPair{Key: k, Value: ev.EnvVars[k]})
			}
		}

		effHosts := ev.EffectiveServerIDs()
		st.ClusterSize = len(effHosts)
		st.RollingBatchSize = max(1, ev.RollingBatchSize)
		for _, srvItem := range servers {
			isPrimary := srvItem.ServerID == ev.ServerID
			isSel := isPrimary
			if !isSel {
				for _, cid := range ev.ClusterServerIDs {
					if cid == srvItem.ServerID {
						isSel = true
						break
					}
				}
			}
			hv := clusterHostView{
				ServerID:    srvItem.ServerID,
				ServerName:  srvItem.Name,
				IsPrimary:   isPrimary,
				IsSelected:  isSel,
				HTTPAddr:    srvItem.HTTPAddr,
				HealthState: "uninitialized",
				HealthTone:  "neutral",
			}
			if obs, ok := ev.HostStatuses[srvItem.ServerID]; ok {
				hv.ActiveReleaseID = obs.ActiveReleaseID
				if obs.HTTPAddr != "" {
					hv.HTTPAddr = obs.HTTPAddr
				}
				hv.HealthState = defaultStr(obs.HealthState, "healthy")
				hv.LatencyMS = obs.LatencyMS
				hv.ErrorDetail = obs.ErrorDetail
				switch hv.HealthState {
				case "healthy":
					hv.HealthTone = "success"
				case "draining":
					hv.HealthTone = "info"
				case "outlier_ejected", "failed":
					hv.HealthTone = "danger"
				default:
					hv.HealthTone = "warning"
				}
			} else if isPrimary && ev.ActiveReleaseID != "" {
				hv.ActiveReleaseID = ev.ActiveReleaseID
				hv.HTTPAddr = defaultStr(ev.ObservedHTTPAddr, srvItem.HTTPAddr)
				if ev.ObservedState == "healthy" {
					hv.HealthState = "healthy"
					hv.HealthTone = "success"
				} else {
					hv.HealthState = defaultStr(ev.ObservedState, "degraded")
					hv.HealthTone = "warning"
				}
			}
			st.ClusterHosts = append(st.ClusterHosts, hv)
		}

		// 2. Latest deployment/rollback operation on this environment
		envOps := opsByEnv[ev.EnvID]
		if len(envOps) > 0 {
			latest := envOps[0]
			st.LatestOperation = &latest
			st.LatestOpStateLabel = operationStateLabel(latest.State)
			st.LatestOpTone = operationStateTone(latest.State)
			st.LatestOpStep = describeOperationStep(latest)
			st.LatestOpUpdated = formatTimestamp(latest.UpdatedAt)
			st.LatestOpHref = "/operations/" + url.PathEscape(latest.OperationID) + "?" + orgQ
			st.IsBusy = isOperationActive(latest.State)
			envBusy[ev.EnvID] = st.IsBusy

			if latest.ReleaseID != "" {
				if cand, ok := relByID[latest.ReleaseID]; ok {
					cp := cand
					st.LatestCandidate = &cp
				}
			}

			if latest.State == domain.OpFailed || latest.State == domain.OpUncertain {
				st.HasFailedAttempt = true
				st.FailedStepLabel = describeOperationStep(latest)
				st.FailedReason = sErrorSummary(latest)
				st.NextStepGuidance = operationNextStepGuidance(latest)
				if perms.CanOperate && !st.IsBusy && srvPtr != nil && srvPtr.State == domain.ServerOnline && latest.State == domain.OpFailed && latest.Kind == "deploy" {
					st.CanRetry = true
					st.RetryBranch = svcItem.Branch
					if st.LatestCandidate != nil {
						st.RetryCommit = st.LatestCandidate.SourceCommit
					}
				}
			}
		}

		// 3. Most recent eligible rollback release for this environment
		for _, candRel := range relsByEnv[ev.EnvID] {
			okRb, blockedWhy := checkReleaseRollbackEligibility(ev, candRel, srvPtr, st.IsBusy, perms)
			if okRb {
				cp := candRel
				st.EligibleRollback = &cp
				st.CanRollback = true
				break
			} else if st.RollbackBlockedReason == "" && candRel.ReleaseID != ev.ActiveReleaseID && candRel.Status != "rejected_unhealthy" {
				st.RollbackBlockedReason = blockedWhy
			}
		}

		// 4. Sibling environments of the same service eligible for one-click release promotion (e.g. Staging -> Production)
		if st.ServingRelease != nil && perms.CanOperate {
			for _, otherEnv := range envs {
				if otherEnv.ServiceID == ev.ServiceID && otherEnv.EnvID != ev.EnvID && !envBusy[otherEnv.EnvID] {
					st.PromotionTargets = append(st.PromotionTargets, otherEnv)
				}
			}
			sort.Slice(st.PromotionTargets, func(i, j int) bool {
				pi := strings.EqualFold(st.PromotionTargets[i].Kind, "production")
				pj := strings.EqualFold(st.PromotionTargets[j].Kind, "production")
				if pi != pj {
					return pi
				}
				return st.PromotionTargets[i].Name < st.PromotionTargets[j].Name
			})
		}

		envStatuses = append(envStatuses, st)
	}

	// Build Release History rows with exact per-release rollback eligibility
	var relRows []releaseHistoryRow
	for _, rel := range rels {
		ev := envByID[rel.EnvID]
		sv := svcByID[rel.ServiceID]
		var srvPtr *domain.Server
		srvName := ev.ServerID
		if sr, ok := srvByID[ev.ServerID]; ok {
			cp := sr
			srvPtr = &cp
			srvName = sr.Name
		}
		isServing := ev.ActiveReleaseID != "" && ev.ActiveReleaseID == rel.ReleaseID && rel.Status == "active"
		canRb, blockedWhy := checkReleaseRollbackEligibility(ev, rel, srvPtr, envBusy[rel.EnvID], perms)
		var actStr string
		if rel.ActivatedAt != nil {
			actStr = formatTimestamp(*rel.ActivatedAt)
		}
		opHref := ""
		if rel.OperationID != "" {
			opHref = "/operations/" + url.PathEscape(rel.OperationID) + "?" + orgQ
		}
		relRows = append(relRows, releaseHistoryRow{
			Release:               rel,
			EnvName:               defaultStr(ev.Name, rel.EnvID),
			EnvKind:               defaultStr(ev.Kind, "staging"),
			EnvDomain:             ev.Domain,
			ServiceName:           defaultStr(sv.Name, rel.Framework),
			ServerName:            defaultStr(srvName, "unassigned"),
			CommitShort:           shortSHA(rel.SourceCommit),
			IsCurrentlyServing:    isServing,
			StatusLabel:           releaseStatusLabel(rel.Status, isServing),
			StatusTone:            releaseStatusTone(rel.Status),
			CreatedAtDisplay:      formatTimestamp(rel.CreatedAt),
			ActivatedAtDisplay:    actStr,
			OperationHref:         opHref,
			CanRollback:           canRb,
			RollbackBlockedReason: blockedWhy,
		})
	}

	// Build Operation Summary rows
	var opRows []operationSummaryRow
	for _, op := range ops {
		ev := envByID[op.EnvID]
		sv := svcByID[op.ServiceID]
		sr := srvByID[op.ServerID]
		var guidance string
		if op.State == domain.OpFailed || op.State == domain.OpUncertain {
			guidance = operationNextStepGuidance(op)
		}
		opRows = append(opRows, operationSummaryRow{
			Operation:       op,
			EnvName:         defaultStr(ev.Name, op.EnvID),
			ServiceName:     defaultStr(sv.Name, op.ServiceID),
			ServerName:      defaultStr(sr.Name, op.ServerID),
			StateLabel:      operationStateLabel(op.State),
			StateTone:       operationStateTone(op.State),
			StepDisplay:     describeOperationStep(op),
			IsActive:        isOperationActive(op.State),
			IsFailed:        op.State == domain.OpFailed,
			IsUncertain:     op.State == domain.OpUncertain,
			DetailHref:      "/operations/" + url.PathEscape(op.OperationID) + "?" + orgQ,
			UpdatedDisplay:  formatTimestamp(op.UpdatedAt),
			GuidanceSummary: guidance,
		})
	}

	return envStatuses, relRows, opRows
}

func checkReleaseRollbackEligibility(
	ev domain.Environment,
	rel domain.Release,
	srv *domain.Server,
	envIsBusy bool,
	perms uiPermissions,
) (bool, string) {
	if ev.EnvID == "" {
		return false, "Environment not found"
	}
	if rel.ReleaseID == ev.ActiveReleaseID || rel.Status == "active" {
		return false, "Currently serving release"
	}
	if rel.ReleaseID == ev.CanaryReleaseID || rel.Status == "canary" {
		return false, "Active canary candidate (promote or abort above)"
	}
	if rel.Status == "rejected_unhealthy" {
		return false, "Rejected pre-cutover (unhealthy candidate)"
	}
	if !perms.CanOperate {
		return false, perms.OperateRestrictionReason
	}
	if envIsBusy {
		return false, "Another operation is currently active on this environment"
	}
	if srv == nil || srv.State != domain.ServerOnline {
		return false, "Target server must be online to execute rollback"
	}
	targetSchema := max(1, rel.AppSchemaVersion)
	if ev.CurrentSchemaVersion > targetSchema {
		return false, fmt.Sprintf("Schema v%d exceeds release schema v%d (restore backup first)", ev.CurrentSchemaVersion, targetSchema)
	}
	return true, ""
}

func pickRepresentativeServer(servers []domain.Server) *domain.Server {
	if len(servers) == 0 {
		return nil
	}
	// Priority: online > pending_enrollment/provisioning > unreachable/drift > revoked
	rank := func(st domain.ServerState) int {
		switch st {
		case domain.ServerOnline:
			return 5
		case domain.ServerPendingEnrollment, domain.ServerProvisioning:
			return 4
		case domain.ServerUnreachable, domain.ServerDriftDetected:
			return 3
		default:
			return 1
		}
	}
	sorted := slices.Clone(servers)
	sort.Slice(sorted, func(i, j int) bool {
		ri, rj := rank(sorted[i].State), rank(sorted[j].State)
		if ri != rj {
			return ri > rj
		}
		return sorted[i].UpdatedAt.After(sorted[j].UpdatedAt)
	})
	cp := sorted[0]
	return &cp
}

func isStagingEnvironment(ev domain.Environment) bool {
	return strings.EqualFold(ev.Kind, "staging") ||
		strings.Contains(strings.ToLower(ev.Name), "stag") ||
		strings.Contains(strings.ToLower(ev.Slug), "stag")
}

func inferEnvironmentKind(name, explicitKind string) string {
	k := strings.ToLower(strings.TrimSpace(explicitKind))
	if k == "staging" || k == "production" || k == "preview" {
		return k
	}
	lowName := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(lowName, "stag"):
		return "staging"
	case strings.Contains(lowName, "prev") || strings.Contains(lowName, "dev"):
		return "preview"
	case strings.Contains(lowName, "prod"):
		return "production"
	default:
		return "staging"
	}
}

func isOperationActive(st domain.OperationState) bool {
	return st == domain.OpAccepted || st == domain.OpQueued || st == domain.OpRunning
}

func operationStateLabel(st domain.OperationState) string {
	switch st {
	case domain.OpAccepted:
		return "Accepted"
	case domain.OpQueued:
		return "Queued"
	case domain.OpRunning:
		return "Running"
	case domain.OpSucceeded:
		return "Succeeded"
	case domain.OpFailed:
		return "Failed"
	case domain.OpCancelled:
		return "Cancelled"
	case domain.OpUncertain:
		return "Uncertain — Reconcile"
	default:
		return capitalizeWord(string(st))
	}
}

func operationStateTone(st domain.OperationState) string {
	switch st {
	case domain.OpSucceeded:
		return "success"
	case domain.OpAccepted, domain.OpQueued, domain.OpRunning:
		return "info"
	case domain.OpFailed:
		return "danger"
	case domain.OpUncertain:
		return "warning"
	default:
		return "neutral"
	}
}

func releaseStatusLabel(status string, isServing bool) string {
	if isServing {
		return "Serving live"
	}
	switch status {
	case "active":
		return "Active"
	case "canary":
		return "Canary split"
	case "superseded":
		return "Previous (rollback ready)"
	case "rolled_back":
		return "Rolled back"
	case "rejected_unhealthy":
		return "Rejected (unhealthy)"
	case "staged":
		return "Staged candidate"
	default:
		return capitalizeWord(status)
	}
}

func releaseStatusTone(status string) string {
	switch status {
	case "active":
		return "success"
	case "canary":
		return "primary"
	case "superseded", "staged":
		return "info"
	case "rolled_back":
		return "warning"
	case "rejected_unhealthy":
		return "danger"
	default:
		return "neutral"
	}
}

func serverStateTone(state string) string {
	switch domain.ServerState(state) {
	case domain.ServerOnline:
		return "success"
	case domain.ServerPendingEnrollment, domain.ServerProvisioning:
		return "warning"
	case domain.ServerUnreachable, domain.ServerDriftDetected, domain.ServerRevoked:
		return "danger"
	case domain.ServerDetached:
		return "neutral"
	default:
		return "neutral"
	}
}

func describeOperationStep(op domain.Operation) string {
	code := strings.TrimSpace(op.ErrorCode)
	step := strings.TrimSpace(op.CurrentStep)
	if op.State == domain.OpFailed && code != "" {
		switch code {
		case "git_checkout_failed", "source_unavailable", "repo_not_found":
			return "Source checkout (checkout_source)"
		case "build_failed", "workdir_error":
			return "Artifact build (build_artifact)"
		case "agent_unreachable", "server_not_found":
			return "Host agent connection (agent_rpc)"
		case "health_rejected":
			return "Candidate health verification (stage_and_verify)"
		case "fenced_stale_epoch":
			return "Epoch fencing guard (fenced_stale_epoch)"
		case "schema_rollback_incompatible":
			return "Schema compatibility check (rollback_cutover)"
		case "rollback_failed":
			return "Rollback cutover (rollback_cutover)"
		default:
			return code
		}
	}
	switch step {
	case "accepted":
		return "Accepted"
	case "queued", "queued_rollback":
		return "Queued for execution"
	case "checkout_source":
		return "Checking out Git source (checkout_source)"
	case "build_artifact":
		return "Building & signing artifact (build_artifact)"
	case "stage_and_verify":
		return "Staging & probing candidate health (stage_and_verify)"
	case "canary_traffic_split":
		return "Splitting weighted canary traffic (canary_traffic_split)"
	case "activate_cutover":
		return "Atomic release cutover (activate_cutover)"
	case "rollback_cutover":
		return "Switching to rollback release (rollback_cutover)"
	case "reconciliation_required":
		return "Host state reconciliation needed (activate_cutover)"
	case "completed":
		return "Completed"
	case "cancelled":
		return "Cancelled"
	default:
		return defaultStr(step, "queued")
	}
}

func sErrorSummary(op domain.Operation) string {
	if op.State == domain.OpUncertain {
		return sanitizeDisplayURL(defaultStr(op.UncertainReason, "Cutover connection interrupted; host verification required."))
	}
	return sanitizeDisplayURL(defaultStr(op.ErrorMessage, "Operation failed."))
}

func operationNextStepGuidance(op domain.Operation) string {
	if op.State == domain.OpUncertain {
		return "Inspect operation logs and verify live environment state on the server before starting a new deployment."
	}
	switch op.ErrorCode {
	case "git_checkout_failed", "source_unavailable", "repo_not_found":
		return "Confirm the repository URL, branch name, or pinned commit SHA exists and retry the deployment."
	case "build_failed":
		return "Open operation logs to inspect the compiler/build output, push a fix to your branch, and deploy again."
	case "agent_unreachable", "server_not_found":
		return "Verify that rawxforge-agent is online on the target server (Servers & Git Sources), then retry."
	case "health_rejected":
		return "The candidate failed pre-cutover readiness probes; your previous serving release stayed live. Check /healthz logs and environment secrets, then deploy a fixed commit."
	case "schema_rollback_incompatible":
		return "Code rollback is blocked because the environment schema version is newer than the target release. Restore a verified backup in Networking & Backups first."
	default:
		return "Open the operation log view for the full error trace, address the failure, and retry or roll back if eligible."
	}
}

func sanitizeDisplayURL(raw string) string {
	return urlUserInfoRe.ReplaceAllString(raw, "${1}[REDACTED]@")
}

func formatUserFacingError(s *Service, orgID, envID string, form url.Values, err error) string {
	if err == nil {
		return ""
	}
	var msg string
	switch {
	case errors.Is(err, ErrBootstrapTokenInvalid):
		msg = "Setup token did not match the one-time token in bootstrap.token. Check the file on disk and try again."
	case errors.Is(err, ErrInsufficientRole):
		msg = "Your role in this organization does not permit that action (" + err.Error() + ")."
	case errors.Is(err, billing.ErrEntitlementExpired):
		msg = "Control-plane mutations are paused because the organization subscription is expired (existing workloads remain running)."
	case errors.Is(err, billing.ErrPlanLimitReached):
		msg = "Resource limit reached for the current plan (" + err.Error() + "). Upgrade plan in Billing & Offboarding or remove unused items."
	case errors.Is(err, queue.ErrConflictingJob):
		msg = "Another deployment or rollback is already queued or running for this environment. Wait for it to finish or open its live operation view."
	case errors.Is(err, vcs.ErrSSRFDenied):
		msg = "Repository URL was blocked by SSRF / local path policy (" + err.Error() + ")."
	default:
		msg = err.Error()
	}

	if s != nil {
		msg = s.scrubKnownSecrets(orgID, envID, msg)
	}
	for _, sk := range secretFormKeys {
		for _, sv := range form[sk] {
			trimmed := strings.TrimSpace(sv)
			if len(trimmed) >= 3 {
				msg = strings.ReplaceAll(msg, trimmed, "[REDACTED]")
				msg = strings.ReplaceAll(msg, sv, "[REDACTED]")
			}
		}
	}
	msg = sanitizeDisplayURL(msg)
	return msg
}

func saveSafeFormDraft(r *http.Request) {
	sess := session.FromContext(r.Context())
	if sess == nil || r.Form == nil {
		return
	}
	draft := make(map[string]string)
	for k, vals := range r.Form {
		if !allowlistedSafeDraftFields[k] || len(vals) == 0 {
			continue
		}
		v := strings.TrimSpace(vals[0])
		if k == "clone_url" || k == "rpc_addr" {
			v = sanitizeDisplayURL(v)
		}
		draft[k] = v
	}
	if len(draft) > 0 {
		if b, err := json.Marshal(draft); err == nil {
			sess.Set("rf_form_draft", string(b))
		}
	}
}

func popSafeFormDraft(r *http.Request) map[string]string {
	out := make(map[string]string)
	sess := session.FromContext(r.Context())
	if sess == nil {
		return out
	}
	raw := sess.Get("rf_form_draft")
	if raw == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	sess.Set("rf_form_draft", "")
	return out
}

func formatTimestamp(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}

func capitalizeWord(s string) string {
	clean := strings.TrimSpace(s)
	if clean == "" {
		return ""
	}
	return strings.ToUpper(clean[:1]) + clean[1:]
}

// LookupEnvironmentForOperation returns the environment release status matching op.EnvID if present.
func findEnvStatusByID(list []environmentReleaseStatus, envID string) *environmentReleaseStatus {
	for i := range list {
		if list[i].Env.EnvID == envID {
			cp := list[i]
			return &cp
		}
	}
	return nil
}

// countOnlineServers counts servers in ServerOnline state within ActiveOrg.
func countOnlineServers(servers []domain.Server) int {
	n := 0
	for _, sv := range servers {
		if sv.State == domain.ServerOnline {
			n++
		}
	}
	return n
}

// countHealthyEnvs counts environments with ObservedState == "healthy" and a non-empty ActiveReleaseID.
func countHealthyEnvs(envs []domain.Environment) int {
	n := 0
	for _, ev := range envs {
		if ev.ActiveReleaseID != "" && ev.ObservedState == "healthy" {
			n++
		}
	}
	return n
}

// ensureRepoSelectionForProject updates per-org setup context when a service or repo is created.
func recordCreatedResourceInSetup(ctx context.Context, r *http.Request, orgID string, fn func(*setupContext)) {
	_ = ctx
	updateSetupContextInSession(r, orgID, fn)
}

// inferFrameworkFromRepo matches a repository slug or URL to one of the 8 declared framework profiles.
func inferFrameworkFromRepo(rc domain.RepositoryConnection) string {
	haystack := strings.ToLower(rc.RepoFullName + " " + rc.DisplayName + " " + sanitizeDisplayURL(rc.CloneURL))
	// Check specific names before shorter prefixes
	for _, fw := range []string{
		domain.FrameworkNexosJS,
		domain.FrameworkRawPress,
		domain.FrameworkRawNode,
		domain.FrameworkRawRust,
		domain.FrameworkRawPHP,
		domain.FrameworkRawCPP,
		domain.FrameworkRawPy,
		domain.FrameworkRawGo,
	} {
		if strings.Contains(haystack, fw) {
			return fw
		}
	}
	return ""
}
