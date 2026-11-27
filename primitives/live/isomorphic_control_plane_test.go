package live

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestLiveBrowserControlPlaneAndFormControllerParity(t *testing.T) {
	formsPayload := map[string]any{
		"proposal": map[string]any{
			"name":         "proposal",
			"statePath":    "proposal",
			"submitAction": "saveProposal",
			"rules": map[string][]string{
				"title": {"string", "required", "min:4", "max:80"},
				"email": {"string", "required", "email"},
			},
			"labels": map[string]string{
				"title": "Title",
				"email": "Email",
			},
			"initial": map[string]any{
				"title": "Draft",
				"email": "author@rawgo.dev",
			},
		},
	}
	formsJSON, err := json.Marshal(formsPayload)
	if err != nil {
		t.Fatalf("json.Marshal formsPayload: %v", err)
	}

	initialState := map[string]any{
		"proposal": map[string]any{
			"title": "Draft",
			"email": "author@rawgo.dev",
		},
	}
	rootHTML, err := RenderControlPlaneRoot(
		"comp-proposal-1",
		1,
		initialState,
		string(formsJSON),
		`<form data-rawgo-form="proposal"><input name="title" value="Draft"><input name="email" value="author@rawgo.dev"></form>`,
	)
	if err != nil {
		t.Fatalf("RenderControlPlaneRoot: %v", err)
	}
	if !strings.Contains(rootHTML, `data-rawgo-cid="comp-proposal-1"`) || !strings.Contains(rootHTML, `data-rawgo-forms=`) {
		t.Fatalf("unexpected rootHTML: %s", rootHTML)
	}

	// 1. Server 422 validation error response
	failResp := ControlPlaneComponentResponse{
		ComponentID:       "comp-proposal-1",
		OperationID:       "op-101",
		Status:            "validation_failed",
		Revision:          2,
		ComponentRevision: 2,
		Data: map[string]any{
			"proposal": map[string]any{
				"title": "Hi",
				"email": "bad-email",
			},
		},
		ValidationErrors: map[string][]string{
			"proposal.title": {"Title must be at least 4 characters."},
			"proposal.email": {"Email must be a valid email address."},
		},
	}
	failRespJSON, err := json.Marshal(failResp)
	if err != nil {
		t.Fatalf("json.Marshal failResp: %v", err)
	}

	// 2. Server 200 acknowledged settlement response
	okResp := ControlPlaneComponentResponse{
		ComponentID:       "comp-proposal-1",
		OperationID:       "op-102",
		Status:            "acknowledged",
		Revision:          3,
		ComponentRevision: 3,
		Data: map[string]any{
			"proposal": map[string]any{
				"title": "Sovereign Live Architecture",
				"email": "architect@rawgo.dev",
			},
		},
		Snapshot: &ControlPlaneSnapshot{
			TreeID:            "tree-1",
			RootID:            "comp-proposal-1",
			ComponentRevision: 3,
			StateRevision:     3,
		},
	}
	okRespJSON, err := json.Marshal(okResp)
	if err != nil {
		t.Fatalf("json.Marshal okResp: %v", err)
	}

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not in PATH")
	}
	if _, err := os.Stat("../../frontend/live/browser/index.js"); err != nil {
		t.Skip("sibling ../../frontend not present in standalone isolated checkout; pure-Go control-plane envelope verified")
	}

	script := `
import { LiveBrowserControlPlane, LiveFormController, RAWNODE_LIVE_BROWSER_VERSION } from '../../frontend/live/browser/index.js';

const formsAttr = process.argv[1];
const stateAttr = process.argv[2];
const failResp = JSON.parse(process.argv[3]);
const okResp = JSON.parse(process.argv[4]);

if (RAWNODE_LIVE_BROWSER_VERSION !== '5.0.0') {
  throw new Error('unexpected RAWNODE_LIVE_BROWSER_VERSION: ' + RAWNODE_LIVE_BROWSER_VERSION);
}

const plane = new LiveBrowserControlPlane();
const forms = plane.forms;

const mockRoot = {
  getAttribute(attr) {
    if (attr === 'data-rawgo-cid' || attr === 'data-rn-cid') return 'comp-proposal-1';
    if (attr === 'data-rawgo-forms' || attr === 'data-rn-forms') return formsAttr;
    if (attr === 'data-rawgo-state' || attr === 'data-rn-state') return stateAttr;
    return null;
  },
  querySelectorAll() { return []; },
};

const hydrated = forms.hydrateFromElement(mockRoot, 'comp-proposal-1');
if (hydrated.length !== 1) {
  throw new Error('expected 1 hydrated form, got ' + hydrated.length);
}

const api = forms.getApi('proposal', 'comp-proposal-1');
if (!api || api.get('title') !== 'Draft' || !api.valid()) {
  throw new Error('unexpected initial form state: ' + JSON.stringify(api?.snapshot()));
}

// Reconcile 422 validation failure from Go ControlPlaneComponentResponse
forms.reconcileResponse('comp-proposal-1', failResp, mockRoot);
if (api.valid() || api.firstError('title') !== 'Title must be at least 4 characters.') {
  throw new Error('expected validation failure on title, got: ' + JSON.stringify(api.snapshot()));
}

// Reconcile 200 acknowledged settlement from Go ControlPlaneComponentResponse
forms.reconcileResponse('comp-proposal-1', okResp, mockRoot);
if (!api.valid() || api.get('title') !== 'Sovereign Live Architecture' || api.dirty().length !== 0) {
  throw new Error('expected settled valid form state, got: ' + JSON.stringify(api.snapshot()));
}
`
	stateJSON, _ := json.Marshal(initialState)
	cmd := exec.Command("node", "--input-type=module", "-e", script, string(formsJSON), string(stateJSON), string(failRespJSON), string(okRespJSON))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Node LiveBrowserControlPlane verification failed: %v\nOutput: %s", err, string(out))
	}
}
