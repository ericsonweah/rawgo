package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ErrServerDetached indicates that a customer-owned host has been explicitly detached from RawXForge
// management; running customer releases and shared data remain untouched on the host, while new
// control-plane mutations targeting that server are blocked.
var ErrServerDetached = errors.New("control: server has been detached from RawXForge management")

// ErrServerRevoked indicates that a host agent credential has been revoked; running customer releases
// remain untouched on the host, while new control-plane deployments and rollbacks targeting that server
// fail closed until a fresh credential is enrolled.
var ErrServerRevoked = errors.New("control: server agent credential has been revoked")

func (s *Service) collectServerDetachedWorkloads(ctx context.Context, orgID, serverID string) []domain.DetachedWorkloadItem {
	envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, orgID)
	items := make([]domain.DetachedWorkloadItem, 0)
	for _, env := range envs {
		if !slices.Contains(env.EffectiveServerIDs(), serverID) {
			continue
		}
		items = append(items, domain.DetachedWorkloadItem{
			EnvID:           env.EnvID,
			EnvName:         env.Name,
			Domain:          env.Domain,
			ActiveReleaseID: env.ActiveReleaseID,
			ObservedHTTP:    env.ObservedHTTPAddr,
			SharedPaths: []string{
				fmt.Sprintf("envs/%s/current", env.EnvID),
				fmt.Sprintf("envs/%s/shared/data", env.EnvID),
			},
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].EnvID < items[j].EnvID
	})
	return items
}

// PreviewServerDetach returns a non-destructive summary of what continues running untouched on the
// customer host and what RawXForge credentials/authority are removed upon supported detach.
func (s *Service) PreviewServerDetach(ctx context.Context, actor *domain.User, orgID, serverID string) (domain.ServerDetachPreview, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "server.detach_preview"); err != nil {
		return domain.ServerDetachPreview{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(serverID), orgID)
	if err != nil {
		return domain.ServerDetachPreview{}, err
	}
	workloads := s.collectServerDetachedWorkloads(ctx, orgID, srv.ServerID)
	exportPath := "/api/v1/export?org_id=" + url.QueryEscape(orgID)

	return domain.ServerDetachPreview{
		ServerID:           srv.ServerID,
		ServerName:         srv.Name,
		CurrentState:       srv.State,
		AlreadyDetached:    srv.State == domain.ServerDetached,
		PreservedWorkloads: workloads,
		RevokedItems: []string{
			fmt.Sprintf("Vault-sealed host bearer credential (servers/%s/token, token_id=%s)", srv.ServerID, defaultStr(srv.TokenID, "none")),
			"Customer-Host Agent tokens.json RPC authorization digests (live RPC credentials wiped)",
			"Future RawXForge deployments, rollbacks, restarts, and host mutations targeting this server",
		},
		PreservedOnHostItems: []string{
			"All active customer application processes and supervised background workers",
			"Live HTTP, HTTPS/SNI, WebSocket, TCP, and UDP edge routing and TLS certificates",
			"Immutable releases/<release_id> directories and atomic current/ symlinks",
			"Customer persistent data under envs/<env_id>/shared/* and any local SQLite/MariaDB state",
			"Customer SSH authorized_keys, OS packages, firewall rules, and non-Forge services",
		},
		PostDetachSteps: []string{
			"Download the SHA-256-verified standalone offboarding bundle (" + exportPath + ") before or after detaching.",
			"Optionally transition supervision to native systemd units (systemd/app.service) or bin/run-standalone.sh.",
			"When no longer using rawxforge-agent as the local process/edge supervisor, disable it cleanly on your host (`systemctl disable --now rawxforge-agent`).",
		},
		ExportBundlePath: exportPath,
	}, nil
}

// DetachServer disconnects a customer-owned host from RawXForge management idempotently:
//  1. Notifies a reachable HostAgent via DetachHost RPC to clear tokens.json while leaving all
//     customer releases, edge routes, TLS certs, and shared/* persistent data running untouched.
//  2. Seals the server credential as revoked/detached in Vault.
//  3. Transitions Server.State to ServerDetached so future control-plane mutations fail fast with
//     ErrServerDetached while audit, release history, and offboarding export remain available.
func (s *Service) DetachServer(ctx context.Context, actor *domain.User, orgID, serverID, reason string) (domain.ServerDetachResult, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "server.detach"); err != nil {
		return domain.ServerDetachResult{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(serverID), orgID)
	if err != nil {
		return domain.ServerDetachResult{}, err
	}
	workloads := s.collectServerDetachedWorkloads(ctx, orgID, srv.ServerID)
	cleanReason := strings.TrimSpace(reason)
	if cleanReason == "" {
		cleanReason = "customer-initiated host detach"
	}

	// Idempotent replay when already detached
	if srv.State == domain.ServerDetached {
		detAt := srv.UpdatedAt
		if srv.DetachedAt != nil {
			detAt = *srv.DetachedAt
		}
		s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "server", srv.ServerID, "server.detach", "allow",
			fmt.Sprintf("idempotent detach check on already-detached host %s", srv.Name))
		return domain.ServerDetachResult{
			Server:               srv,
			AlreadyDetached:      true,
			HostAgentNotified:    srv.DetachHostConfirmed,
			HostDisconnectDetail: "server already detached; running customer workloads remain untouched",
			VaultTokenRevoked:    true,
			PreservedWorkloads:   workloads,
			DetachedAt:           detAt,
		}, nil
	}

	hostNotified := false
	hostDetail := "host agent had no active RPC token or endpoint; revoked control-plane credentials locally"
	if srv.RPCAddr != "" && srv.State != domain.ServerRevoked {
		if sec, serr := s.Vault.GetTenantSecret(orgID, orgID, "servers/"+srv.ServerID+"/token"); serr == nil && sec["raw_token"] != "" && sec["revoked"] != "true" {
			dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			targetHostID := defaultStr(srv.AgentHostID, srv.ServerID)
			if cli, cerr := agent.DialAgentRPC(srv.RPCAddr, sec["raw_token"], targetHostID, srv.TLSCertPEM, srv.TLSFingerprintSHA); cerr == nil {
				var dResp agent.DetachHostResp
				if ierr := invokeAgentRPC(dctx, cli, agent.AgentServiceName, "DetachHost", agent.DetachHostReq{Reason: cleanReason}, &dResp, rpc.CallOptions{
					Version:        agent.AgentContractV2,
					Idempotent:     true,
					IdempotencyKey: "detach:" + srv.ServerID,
				}); ierr == nil && dResp.Detached {
					hostNotified = true
					srv.ManagedProcessCnt = dResp.ManagedProcessCnt
					srv.ActiveEnvs = dResp.ActiveEnvs
					hostDetail = fmt.Sprintf("host agent %s cleared control tokens; %d supervised process(es) across %d active environment(s) preserved running",
						dResp.HostID, dResp.ManagedProcessCnt, len(dResp.ActiveEnvs))
				} else if ierr != nil {
					hostDetail = "host agent RPC detach returned warning (control-plane credentials still revoked): " + s.scrubKnownSecrets(orgID, "", ierr.Error())
				}
				_ = cli.Close()
			} else {
				hostDetail = "host agent unreachable during detach (control-plane credentials still revoked): " + s.scrubKnownSecrets(orgID, "", cerr.Error())
			}
			cancel()
		}
	}

	now := time.Now().UTC()
	_ = s.Vault.PutTenantSecret(orgID, orgID, "servers/"+srv.ServerID+"/token", map[string]string{
		"revoked":     "true",
		"detached":    "true",
		"detached_at": now.Format(time.RFC3339),
	})

	srv.State = domain.ServerDetached
	srv.DetachedAt = &now
	srv.DetachReason = cleanReason
	srv.DetachHostConfirmed = hostNotified
	srv.RotationGraceUntil = nil
	srv.DriftSummary = "Detached from RawXForge management; customer workloads and shared data preserved on host."
	srv.UpdatedAt = now
	s.persistServerRecord(ctx, srv)

	// Annotate bound environments without clearing ActiveReleaseID or disturbing live traffic.
	envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, orgID)
	for _, env := range envs {
		if !slices.Contains(env.EffectiveServerIDs(), srv.ServerID) {
			continue
		}
		env.DriftNotes = fmt.Sprintf("Host %s detached at %s; active release %s continues running independently on customer host.",
			srv.Name, now.Format(time.RFC3339), defaultStr(env.ActiveReleaseID, "uninitialized"))
		env.UpdatedAt = now
		eRaw, _ := json.Marshal(env)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableEnvironments, env.EnvID, map[string]string{
				"org_id":      env.OrgID,
				"project_id":  env.ProjectID,
				"service_id":  env.ServiceID,
				"server_id":   env.ServerID,
				"domain":      env.Domain,
				"record_json": string(eRaw),
			})
		})
	}

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "server", srv.ServerID, "server.detach", "allow",
		fmt.Sprintf("detached host %s (%s; preserved_envs=%d)", srv.Name, hostDetail, len(workloads)))
	s.Events.Publish(SSEEvent{
		OrgID: orgID,
		Type:  "server.status",
		Payload: map[string]any{
			"server_id":        srv.ServerID,
			"name":             srv.Name,
			"state":            srv.State,
			"detached_at":      now.Format(time.RFC3339),
			"host_notified":    hostNotified,
			"preserved_envs":   len(workloads),
			"disconnect_notes": hostDetail,
		},
	})

	return domain.ServerDetachResult{
		Server:               srv,
		AlreadyDetached:      false,
		HostAgentNotified:    hostNotified,
		HostDisconnectDetail: hostDetail,
		VaultTokenRevoked:    true,
		PreservedWorkloads:   workloads,
		DetachedAt:           now,
	}, nil
}

func (s *Service) ensureEnvironmentServersMutable(ctx context.Context, orgID string, env domain.Environment) error {
	for _, srvID := range env.EffectiveServerIDs() {
		srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID)
		if err != nil {
			continue
		}
		if srv.State == domain.ServerDetached {
			return fmt.Errorf("%w: server %s (%s) was detached; enroll a new server credential to resume managed deployments", ErrServerDetached, srv.Name, srv.ServerID)
		}
		if srv.State == domain.ServerRevoked {
			return fmt.Errorf("%w: server %s (%s) token was revoked; enroll a fresh server credential to resume managed deployments", ErrServerRevoked, srv.Name, srv.ServerID)
		}
	}
	return nil
}

// FinalizeServerTokenRotation drops any expired previous grace-window token digest from both Vault and HostAgent.
func (s *Service) FinalizeServerTokenRotation(ctx context.Context, orgID, serverID string) error {
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(serverID), orgID)
	if err != nil {
		return err
	}
	if srv.State == domain.ServerRevoked || srv.State == domain.ServerDetached {
		return nil
	}
	sec, err := s.Vault.GetTenantSecret(orgID, orgID, "servers/"+srv.ServerID+"/token")
	if err != nil || sec["raw_token"] == "" || sec["revoked"] == "true" {
		return nil
	}
	sum := sha256.Sum256([]byte(sec["raw_token"]))
	curHash := hex.EncodeToString(sum[:])

	if srv.RPCAddr != "" {
		targetHostID := defaultStr(srv.AgentHostID, srv.ServerID)
		if cli, cerr := agent.DialAgentRPC(srv.RPCAddr, sec["raw_token"], targetHostID, srv.TLSCertPEM, srv.TLSFingerprintSHA); cerr == nil {
			var uResp agent.UpdateAuthorizedTokensResp
			_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "UpdateAuthorizedTokens", agent.UpdateAuthorizedTokensReq{
				TokenHashesSHA256: []string{curHash},
				Reason:            "rotation grace window expired",
			}, &uResp, rpc.CallOptions{Version: agent.AgentContractV2, Idempotent: true})
			_ = cli.Close()
		}
	}
	_ = s.Vault.PutTenantSecret(orgID, orgID, "servers/"+srv.ServerID+"/token", map[string]string{
		"token_id":  sec["token_id"],
		"raw_token": sec["raw_token"],
	})
	srv.PreviousTokenID = ""
	srv.RotationGraceUntil = nil
	srv.UpdatedAt = time.Now().UTC()
	s.persistServerRecord(ctx, srv)
	return nil
}

// populateControlPlaneOfflineExport synthesizes standalone runtime files, release_current.tar.gz, and
// latest verified persistent_shared.tar.gz from durable control-plane records when the target server
// is already detached or unreachable at export time.
func (s *Service) populateControlPlaneOfflineExport(
	ctx context.Context,
	orgID, envFolder string,
	env domain.Environment,
	releases []domain.Release,
	backups []domain.BackupRecord,
	bundleFiles map[string][]byte,
) {
	if env.ActiveReleaseID == "" {
		return
	}
	var activeRel *domain.Release
	for i := range releases {
		if releases[i].ReleaseID == env.ActiveReleaseID && releases[i].EnvID == env.EnvID {
			activeRel = &releases[i]
			break
		}
	}
	if activeRel == nil {
		return
	}

	var relSHA string
	if art, aerr := getScopedByID[domain.Artifact](ctx, s.Core.DB, domain.TableArtifacts, activeRel.ArtifactID, orgID); aerr == nil && art.ArchivePath != "" {
		relBytes, rerr := os.ReadFile(art.ArchivePath)
		if rerr != nil {
			relBytes, rerr = os.ReadFile(filepath.Join(s.DataDir, "artifacts", "archives", filepath.Base(art.ArchivePath)))
		}
		if rerr == nil && len(relBytes) > 0 {
			bundleFiles[fmt.Sprintf("%s/release_current.tar.gz", envFolder)] = relBytes
			relSHA = art.ArchiveSHA256
		}
	}

	var latestBk *domain.BackupRecord
	for i := range backups {
		bk := &backups[i]
		if bk.EnvID != env.EnvID || !bk.IntegrityVerified {
			continue
		}
		if latestBk == nil || bk.CreatedAt.After(latestBk.CreatedAt) {
			latestBk = bk
		}
	}
	var sharedSHA string
	if latestBk != nil && latestBk.ArchivePath != "" {
		bkBytes, berr := os.ReadFile(latestBk.ArchivePath)
		if berr != nil {
			bkBytes, berr = os.ReadFile(filepath.Join(s.DataDir, "backups", orgID, filepath.Base(latestBk.ArchivePath)))
		}
		if berr == nil && len(bkBytes) > 0 {
			bundleFiles[fmt.Sprintf("%s/persistent_shared.tar.gz", envFolder)] = bkBytes
			sharedSHA = latestBk.SHA256
		}
	}

	standaloneFiles := agent.BuildPortableEnvironmentFiles(
		env.EnvID,
		env.Domain,
		activeRel.ReleaseID,
		activeRel.Profile,
		relSHA,
		sharedSHA,
	)
	for rel, content := range standaloneFiles {
		bundleFiles[fmt.Sprintf("%s/%s", envFolder, rel)] = []byte(content)
	}
}
