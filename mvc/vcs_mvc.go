package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/storage"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/vcs"
)

// VCSManager integrates primitives/vcs (Git-style content-addressable blob/tree/commit/tag store,
// Myers O(ND) diffing, and deterministic 3-way branch merging) with app.Storage and Eloquent documents.
type VCSManager struct {
	app  *App
	Repo *vcs.Repository
}

func (app *App) configureVCSIntegration() error {
	vm := &VCSManager{
		app:  app,
		Repo: vcs.NewRepository(),
	}
	app.VCS = vm
	app.registerVCSRoutes()
	return nil
}

// CommitStrings commits a map of path -> text string onto branch and broadcasts a live event.
func (vm *VCSManager) CommitStrings(branch, author, message string, files map[string]string) (vcs.Commit, error) {
	raw := make(map[string][]byte, len(files))
	for p, content := range files {
		raw[p] = []byte(content)
	}
	c, err := vm.Repo.CommitFiles(branch, author, message, raw)
	if err != nil {
		return vcs.Commit{}, err
	}
	if vm.app != nil {
		ctx := context.Background()
		if vm.app.Events != nil {
			_ = vm.app.Events.Publish(ctx, event.Event{
				Name:    "vcs.committed",
				Payload: c,
			})
		}
		vm.app.PublishLiveEnvelope(ctx, "vcs", "vcs.committed", "vcs", c)
	}
	return c, nil
}

// CommitOwnerStorage snapshots all files owned by ownerID in app.Storage into a Git-style commit on branch.
func (vm *VCSManager) CommitOwnerStorage(ctx context.Context, ownerID, branch, author, message string) (vcs.Commit, error) {
	if vm.app == nil || vm.app.Storage == nil {
		return vcs.Commit{}, errors.New("mvc/vcs: app.Storage is not configured")
	}
	snap, err := vm.app.Storage.SnapshotFilesForOwner(ctx, ownerID)
	if err != nil {
		return vcs.Commit{}, err
	}
	return vm.Repo.CommitFiles(branch, author, message, snap.Blobs)
}

// RestoreOwnerStorageFromRef checks out refOrHash from the VCS repository and writes the files back into app.Storage for ownerID.
func (vm *VCSManager) RestoreOwnerStorageFromRef(ctx context.Context, ownerID, refOrHash string) ([]storage.FileMeta, error) {
	if vm.app == nil || vm.app.Storage == nil {
		return nil, errors.New("mvc/vcs: app.Storage is not configured")
	}
	blobs, err := vm.Repo.Checkout(refOrHash)
	if err != nil {
		return nil, err
	}
	return vm.app.Storage.RestoreVersionedSnapshot(ctx, ownerID, blobs)
}

func (app *App) registerVCSRoutes() {
	if app == nil || app.Router == nil || app.VCS == nil {
		return
	}

	commitHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Branch  string            `json:"branch"`
			Author  string            `json:"author"`
			Message string            `json:"message"`
			Files   map[string]string `json:"files"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		c, err := app.VCS.CommitStrings(req.Branch, req.Author, req.Message, req.Files)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "commit": c})
	}

	mergeHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TargetBranch string `json:"target_branch"`
			SourceBranch string `json:"source_branch"`
			Author       string `json:"author"`
			Message      string `json:"message"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		report, err := app.VCS.Repo.MergeBranches(req.TargetBranch, req.SourceBranch, req.Author, req.Message)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "merge": report})
	}

	diffHandler := func(w http.ResponseWriter, r *http.Request) {
		refA := r.URL.Query().Get("from")
		refB := r.URL.Query().Get("to")
		diffs, err := app.VCS.Repo.DiffCommits(refA, refB)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "diffs": diffs})
	}

	logHandler := func(w http.ResponseWriter, r *http.Request) {
		ref := r.URL.Query().Get("ref")
		commits, err := app.VCS.Repo.Log(ref)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"commits":  commits,
			"branches": app.VCS.Repo.Branches(),
			"tags":     app.VCS.Repo.Tags(),
			"objects":  app.VCS.Repo.ObjectCount(),
		})
	}

	for _, prefix := range []string{"/_rawgo/vcs", "/api/vcs"} {
		app.Router.Post(prefix+"/commit", commitHandler)
		app.Router.Post(prefix+"/merge", mergeHandler)
		app.Router.Get(prefix+"/diff", diffHandler)
		app.Router.Get(prefix+"/log", logHandler)
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("vcs.log", func(c *rawunified.WSContext) error {
			var req struct {
				Ref string `json:"ref"`
			}
			_ = c.Bind(&req)
			commits, err := app.VCS.Repo.Log(req.Ref)
			if err != nil {
				return c.Reply(400, map[string]any{"ok": false, "error": err.Error()})
			}
			return c.Reply(200, map[string]any{"ok": true, "commits": commits})
		})
	}
}
