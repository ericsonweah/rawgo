package live

import (
	"encoding/json"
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
	if !strings.Contains(rootHTML, `data-rawgo-cid="comp-proposal-1"`) || !strings.Contains(rootHTML, `data-rawgo-forms=`) || !strings.Contains(rootHTML, `data-rawgo-state=`) {
		t.Fatalf("unexpected rootHTML: %s", rootHTML)
	}

	// 1. Server 422 validation error response wire contract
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
	var decodedFail ControlPlaneComponentResponse
	if err := json.Unmarshal(failRespJSON, &decodedFail); err != nil {
		t.Fatalf("json.Unmarshal failResp: %v", err)
	}
	if decodedFail.Status != "validation_failed" || len(decodedFail.ValidationErrors["proposal.title"]) != 1 {
		t.Fatalf("unexpected decoded failResp: %+v", decodedFail)
	}

	// 2. Server 200 acknowledged settlement response wire contract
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
	var decodedOK ControlPlaneComponentResponse
	if err := json.Unmarshal(okRespJSON, &decodedOK); err != nil {
		t.Fatalf("json.Unmarshal okResp: %v", err)
	}
	if decodedOK.Status != "acknowledged" || decodedOK.Snapshot == nil || decodedOK.Snapshot.StateRevision != 3 {
		t.Fatalf("unexpected decoded okResp: %+v", decodedOK)
	}
}
