package live

import (
	"encoding/json"
	"fmt"
	"html"
	"strings"
)

// ControlPlaneBrowserVersion is the isomorphic wire contract version spoken by
// frontend/live/browser/LiveBrowserControlPlane.js (RAWNODE_LIVE_BROWSER_VERSION).
const ControlPlaneBrowserVersion = "5.0.0"

// ControlPlaneSnapshot carries the component tree and revision metadata expected by
// LiveBrowserControlPlane.applyComponentResponse and LiveComponentGraph.
type ControlPlaneSnapshot struct {
	TreeID              string         `json:"treeId,omitempty"`
	RootID              string         `json:"rootId,omitempty"`
	ParentID            string         `json:"parentId,omitempty"`
	ComponentKey        string         `json:"componentKey,omitempty"`
	TreePath            string         `json:"treePath,omitempty"`
	Depth               int            `json:"depth,omitempty"`
	TreeGeneration      int64          `json:"treeGeneration,omitempty"`
	ComponentRevision   int64          `json:"componentRevision,omitempty"`
	PropsRevision       int64          `json:"propsRevision,omitempty"`
	PublicPropsRevision int64          `json:"publicPropsRevision,omitempty"`
	StateRevision       int64          `json:"stateRevision,omitempty"`
	RenderRevision      int64          `json:"renderRevision,omitempty"`
	Data                map[string]any `json:"data,omitempty"`
	Props               map[string]any `json:"props,omitempty"`
}

// ControlPlaneCommand represents a declarative browser command dispatched via
// LiveCommandExecutor (e.g. "focus", "scroll", "dispatch", "transition").
type ControlPlaneCommand struct {
	Name    string         `json:"name"`
	Target  string         `json:"target,omitempty"`
	Payload map[string]any `json:"payload,omitempty"`
}

// ControlPlaneStreamOperation represents a streaming collection append/prepend/replace/remove
// operation consumed by LiveStreamController.
type ControlPlaneStreamOperation struct {
	Stream string `json:"stream"`
	Action string `json:"action"` // "append", "prepend", "replace", "remove", "reset"
	Key    string `json:"key,omitempty"`
	HTML   string `json:"html,omitempty"`
	Data   any    `json:"data,omitempty"`
}

// ControlPlaneComponentResponse is the authoritative server response envelope consumed by
// LiveBrowserControlPlane.applyComponentResponse and LiveFormController.reconcileResponse.
type ControlPlaneComponentResponse struct {
	ComponentID          string                           `json:"componentId"`
	OperationID          string                           `json:"operationId,omitempty"`
	Status               string                           `json:"status,omitempty"` // "acknowledged", "validation_failed", "conflict"
	HTML                 string                           `json:"html,omitempty"`
	Revision             int64                            `json:"revision,omitempty"`
	BaseRevision         int64                            `json:"baseRevision,omitempty"`
	ResponseSequence     int64                            `json:"responseSequence,omitempty"`
	ComponentRevision    int64                            `json:"componentRevision,omitempty"`
	Data                 map[string]any                   `json:"data,omitempty"`
	FormErrors           map[string]map[string][]string   `json:"formErrors,omitempty"`
	ValidationErrors     map[string][]string              `json:"validationErrors,omitempty"`
	Snapshot             *ControlPlaneSnapshot            `json:"snapshot,omitempty"`
	ReusedChildSnapshots []ControlPlaneSnapshot           `json:"reusedChildSnapshots,omitempty"`
	Commands             []ControlPlaneCommand            `json:"commands,omitempty"`
	Streams              []ControlPlaneStreamOperation    `json:"streams,omitempty"`
}

// ControlPlaneBatchOperation is a single operation inside a LiveRequestBundler ['live_batch', payload] envelope.
type ControlPlaneBatchOperation struct {
	OperationID string         `json:"operationId"`
	ComponentID string         `json:"componentId"`
	Action      string         `json:"action"`
	Params      []any          `json:"params,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// ControlPlaneBatchRequest is the batched action payload sent by LiveRequestBundler.
type ControlPlaneBatchRequest struct {
	BatchID    string                       `json:"batchId"`
	Operations []ControlPlaneBatchOperation `json:"operations"`
}

// ControlPlaneBatchOperationResult reports the per-operation outcome in a ControlPlaneBatchResponse.
type ControlPlaneBatchOperationResult struct {
	OperationID string                         `json:"operationId"`
	Status      string                         `json:"status"` // "acknowledged", "validation_failed", "error"
	Response    *ControlPlaneComponentResponse `json:"response,omitempty"`
	Error       string                         `json:"error,omitempty"`
}

// ControlPlaneBatchResponse is returned for a ControlPlaneBatchRequest.
type ControlPlaneBatchResponse struct {
	BatchID    string                             `json:"batchId"`
	Operations []ControlPlaneBatchOperationResult `json:"operations"`
}

// RenderControlPlaneRoot wraps innerHTML in a [raw-live] root container carrying the exact
// data-rawgo-cid, data-rn-cid, data-rawgo-state, and data-rawgo-forms attributes scanned by
// LiveBrowserControlPlane.start() and LiveFormController.hydrateFromElement().
func RenderControlPlaneRoot(componentID string, revision int64, state map[string]any, formsAttrJSON string, innerHTML string) (string, error) {
	cid := strings.TrimSpace(componentID)
	if cid == "" {
		return "", fmt.Errorf("live: componentID is required")
	}
	if revision <= 0 {
		revision = 1
	}

	var stateJSON string
	if len(state) > 0 {
		raw, err := json.Marshal(state)
		if err != nil {
			return "", fmt.Errorf("live: marshal state: %w", err)
		}
		stateJSON = string(raw)
	}

	var b strings.Builder
	b.WriteString(`<div raw-live="true" data-rawgo-cid="`)
	b.WriteString(html.EscapeString(cid))
	b.WriteString(`" data-rn-cid="`)
	b.WriteString(html.EscapeString(cid))
	b.WriteString(fmt.Sprintf(`" data-rawgo-revision="%d" data-rn-revision="%d"`, revision, revision))

	if stateJSON != "" {
		escapedState := html.EscapeString(stateJSON)
		b.WriteString(` data-rawgo-state="`)
		b.WriteString(escapedState)
		b.WriteString(`" data-rn-state="`)
		b.WriteString(escapedState)
		b.WriteString(`"`)
	}
	if trimmedForms := strings.TrimSpace(formsAttrJSON); trimmedForms != "" {
		escapedForms := html.EscapeString(trimmedForms)
		b.WriteString(` data-rawgo-forms="`)
		b.WriteString(escapedForms)
		b.WriteString(`" data-rn-forms="`)
		b.WriteString(escapedForms)
		b.WriteString(`"`)
	}
	b.WriteString(">")
	b.WriteString(innerHTML)
	b.WriteString("</div>")
	return b.String(), nil
}
