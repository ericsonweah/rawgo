package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Version is the semantic version of the RawGo primitives/mcp module.
const Version = "0.2.0"

// Supported Model Context Protocol specification revisions.
const (
	ProtocolVersion20250618 = "2025-06-18"
	ProtocolVersion20250326 = "2025-03-26"
	ProtocolVersion20241105 = "2024-11-05"
	LatestProtocolVersion   = ProtocolVersion20250618
)

// SupportedProtocolVersions lists the MCP wire versions negotiated by Server and Client,
// ordered from newest to oldest.
var SupportedProtocolVersions = []string{
	ProtocolVersion20250618,
	ProtocolVersion20250326,
	ProtocolVersion20241105,
}

// Standard MCP JSON-RPC method and notification names.
const (
	MethodInitialize               = "initialize"
	NotificationInitialized        = "notifications/initialized"
	MethodPing                     = "ping"
	NotificationCancelled          = "notifications/cancelled"
	NotificationProgress           = "notifications/progress"
	MethodToolsList                = "tools/list"
	MethodToolsCall                = "tools/call"
	NotificationToolsListChanged   = "notifications/tools/list_changed"
	MethodResourcesList            = "resources/list"
	MethodResourcesTemplatesList   = "resources/templates/list"
	MethodResourcesRead            = "resources/read"
	MethodResourcesSubscribe       = "resources/subscribe"
	MethodResourcesUnsubscribe     = "resources/unsubscribe"
	NotificationResourceUpdated    = "notifications/resources/updated"
	NotificationResourcesChanged   = "notifications/resources/list_changed"
	MethodPromptsList              = "prompts/list"
	MethodPromptsGet               = "prompts/get"
	NotificationPromptsListChanged = "notifications/prompts/list_changed"
	MethodSamplingCreateMessage    = "sampling/createMessage"
	MethodElicitationCreate        = "elicitation/create"
	MethodRootsList                = "roots/list"
	NotificationRootsListChanged   = "notifications/roots/list_changed"
	MethodLoggingSetLevel          = "logging/setLevel"
	NotificationLoggingMessage     = "notifications/message"
)

// Bool returns a pointer to b for optional tri-state protocol hint fields.
func Bool(b bool) *bool {
	return &b
}

// Float64 returns a pointer to f for optional numeric protocol fields.
func Float64(f float64) *float64 {
	return &f
}

// Implementation identifies an MCP client or server endpoint.
type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ToolsCapability describes server tool support.
type ToolsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

// ResourcesCapability describes server resource support.
type ResourcesCapability struct {
	Subscribe   bool `json:"subscribe,omitempty"`
	ListChanged bool `json:"listChanged,omitempty"`
}

// PromptsCapability describes server prompt support.
type PromptsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

// LoggingCapability describes server structured logging support.
type LoggingCapability struct{}

// CompletionsCapability describes server argument completion support.
type CompletionsCapability struct{}

// ServerCapabilities advertises features supported by an MCP server.
type ServerCapabilities struct {
	Tools        *ToolsCapability       `json:"tools,omitempty"`
	Resources    *ResourcesCapability   `json:"resources,omitempty"`
	Prompts      *PromptsCapability     `json:"prompts,omitempty"`
	Logging      *LoggingCapability     `json:"logging,omitempty"`
	Completions  *CompletionsCapability `json:"completions,omitempty"`
	Experimental map[string]any         `json:"experimental,omitempty"`
}

// RootsCapability describes client workspace root listing support.
type RootsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

// SamplingCapability describes client LLM sampling support.
type SamplingCapability struct{}

// ElicitationCapability describes client interactive user-input elicitation support (MCP 2025-06-18).
type ElicitationCapability struct{}

// ClientCapabilities advertises features supported by an MCP client.
type ClientCapabilities struct {
	Roots        *RootsCapability       `json:"roots,omitempty"`
	Sampling     *SamplingCapability    `json:"sampling,omitempty"`
	Elicitation  *ElicitationCapability `json:"elicitation,omitempty"`
	Experimental map[string]any         `json:"experimental,omitempty"`
}

// RequestMeta carries request-scoped metadata (`_meta`), such as a progress token or capability token.
type RequestMeta struct {
	ProgressToken   any    `json:"progressToken,omitempty"`
	CapabilityToken string `json:"capabilityToken,omitempty"`
}

// InitializeParams are sent by the client in `initialize`.
type InitializeParams struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ClientCapabilities `json:"capabilities"`
	ClientInfo      Implementation     `json:"clientInfo"`
	Meta            *RequestMeta       `json:"_meta,omitempty"`
}

// InitializeResult is returned by the server from `initialize`.
type InitializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ServerCapabilities `json:"capabilities"`
	ServerInfo      Implementation     `json:"serverInfo"`
	Instructions    string             `json:"instructions,omitempty"`
}

// ContentAnnotations carries optional audience and priority hints on content blocks.
type ContentAnnotations struct {
	Audience []string `json:"audience,omitempty"`
	Priority *float64 `json:"priority,omitempty"`
}

// Content is implemented by MCP content blocks (`TextContent`, `ImageContent`,
// `AudioContent`, and `EmbeddedResource`).
type Content interface {
	ContentType() string
	isMCPContent()
}

// TextContent represents a `"text"` MCP content block.
type TextContent struct {
	Type        string              `json:"type"`
	Text        string              `json:"text"`
	Annotations *ContentAnnotations `json:"annotations,omitempty"`
}

// ContentType returns `"text"`.
func (TextContent) ContentType() string { return "text" }
func (TextContent) isMCPContent()       {}

// MarshalJSON guarantees `"type":"text"` is always populated on the wire.
func (t TextContent) MarshalJSON() ([]byte, error) {
	type alias TextContent
	a := alias(t)
	a.Type = "text"
	return json.Marshal(a)
}

// ImageContent represents a base64-encoded `"image"` MCP content block.
type ImageContent struct {
	Type        string              `json:"type"`
	Data        string              `json:"data"`
	MIMEType    string              `json:"mimeType"`
	Annotations *ContentAnnotations `json:"annotations,omitempty"`
}

// ContentType returns `"image"`.
func (ImageContent) ContentType() string { return "image" }
func (ImageContent) isMCPContent()       {}

// MarshalJSON guarantees `"type":"image"` is always populated on the wire.
func (i ImageContent) MarshalJSON() ([]byte, error) {
	type alias ImageContent
	a := alias(i)
	a.Type = "image"
	return json.Marshal(a)
}

// AudioContent represents a base64-encoded `"audio"` MCP content block (2025-03-26).
type AudioContent struct {
	Type        string              `json:"type"`
	Data        string              `json:"data"`
	MIMEType    string              `json:"mimeType"`
	Annotations *ContentAnnotations `json:"annotations,omitempty"`
}

// ContentType returns `"audio"`.
func (AudioContent) ContentType() string { return "audio" }
func (AudioContent) isMCPContent()       {}

// MarshalJSON guarantees `"type":"audio"` is always populated on the wire.
func (au AudioContent) MarshalJSON() ([]byte, error) {
	type alias AudioContent
	a := alias(au)
	a.Type = "audio"
	return json.Marshal(a)
}

// EmbeddedResource embeds a `ResourceContents` item directly inside a tool or prompt message.
type EmbeddedResource struct {
	Type        string              `json:"type"`
	Resource    ResourceContents    `json:"resource"`
	Annotations *ContentAnnotations `json:"annotations,omitempty"`
}

// ContentType returns `"resource"`.
func (EmbeddedResource) ContentType() string { return "resource" }
func (EmbeddedResource) isMCPContent()       {}

// MarshalJSON guarantees `"type":"resource"` is always populated on the wire.
func (er EmbeddedResource) MarshalJSON() ([]byte, error) {
	type alias EmbeddedResource
	a := alias(er)
	a.Type = "resource"
	return json.Marshal(a)
}

// UnmarshalContent decodes a raw JSON MCP content block into its concrete Go type.
func UnmarshalContent(data []byte) (Content, error) {
	var probe struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, err
	}
	switch probe.Type {
	case "text":
		var tc TextContent
		if err := json.Unmarshal(data, &tc); err != nil {
			return nil, err
		}
		tc.Type = "text"
		return tc, nil
	case "image":
		var ic ImageContent
		if err := json.Unmarshal(data, &ic); err != nil {
			return nil, err
		}
		ic.Type = "image"
		return ic, nil
	case "audio":
		var ac AudioContent
		if err := json.Unmarshal(data, &ac); err != nil {
			return nil, err
		}
		ac.Type = "audio"
		return ac, nil
	case "resource":
		var er EmbeddedResource
		if err := json.Unmarshal(data, &er); err != nil {
			return nil, err
		}
		er.Type = "resource"
		return er, nil
	default:
		if probe.Type == "" {
			return nil, errors.New("mcp: content block missing type field")
		}
		return nil, fmt.Errorf("mcp: unsupported content block type %q", probe.Type)
	}
}

func unmarshalContentSlice(raw []json.RawMessage) ([]Content, error) {
	out := make([]Content, 0, len(raw))
	for _, elem := range raw {
		c, err := UnmarshalContent(elem)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// ToolAnnotations provides behavioral hints about a tool per MCP 2025-03-26.
type ToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool  `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

// IsReadOnly reports the effective readOnlyHint (defaults to false per MCP spec).
func (a ToolAnnotations) IsReadOnly() bool {
	return a.ReadOnlyHint != nil && *a.ReadOnlyHint
}

// IsDestructive reports the effective destructiveHint (defaults to true unless read-only).
func (a ToolAnnotations) IsDestructive() bool {
	if a.IsReadOnly() {
		return false
	}
	if a.DestructiveHint == nil {
		return true
	}
	return *a.DestructiveHint
}

// IsIdempotent reports the effective idempotentHint (defaults to false per MCP spec).
func (a ToolAnnotations) IsIdempotent() bool {
	return a.IdempotentHint != nil && *a.IdempotentHint
}

// IsOpenWorld reports the effective openWorldHint (defaults to true per MCP spec).
func (a ToolAnnotations) IsOpenWorld() bool {
	if a.OpenWorldHint == nil {
		return true
	}
	return *a.OpenWorldHint
}

// ToolSpec defines metadata supplied to RegisterTypedTool.
type ToolSpec struct {
	Name         string
	Description  string
	OutputSchema *Schema
	Annotations  *ToolAnnotations
}

// Tool describes a callable MCP tool advertised via `tools/list`.
type Tool struct {
	Name         string           `json:"name"`
	Description  string           `json:"description,omitempty"`
	InputSchema  *Schema          `json:"inputSchema"`
	OutputSchema *Schema          `json:"outputSchema,omitempty"`
	Annotations  *ToolAnnotations `json:"annotations,omitempty"`
}

// ListParams is shared by paginated list endpoints (`tools/list`, `resources/list`, etc.).
type ListParams struct {
	Cursor string       `json:"cursor,omitempty"`
	Meta   *RequestMeta `json:"_meta,omitempty"`
}

// ListToolsResult is returned by `tools/list`.
type ListToolsResult struct {
	Tools      []Tool `json:"tools"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// CallToolParams are sent in `tools/call`.
type CallToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Meta      *RequestMeta    `json:"_meta,omitempty"`
}

// CallToolResult is returned by `tools/call`.
type CallToolResult struct {
	Content           []Content `json:"content"`
	StructuredContent any       `json:"structuredContent,omitempty"`
	IsError           bool      `json:"isError,omitempty"`
}

// NewTextResult creates a non-error CallToolResult with a single TextContent block.
func NewTextResult(text string) *CallToolResult {
	return &CallToolResult{
		Content: []Content{TextContent{Type: "text", Text: text}},
	}
}

// NewErrorResult creates an error CallToolResult (`IsError: true`) with a TextContent message.
func NewErrorResult(message string) *CallToolResult {
	return &CallToolResult{
		Content: []Content{TextContent{Type: "text", Text: message}},
		IsError: true,
	}
}

// FirstText returns the text of the first TextContent block in r, or "" if none is present.
func FirstText(r *CallToolResult) string {
	if r == nil {
		return ""
	}
	for _, c := range r.Content {
		switch tc := c.(type) {
		case TextContent:
			return tc.Text
		case *TextContent:
			if tc != nil {
				return tc.Text
			}
		}
	}
	return ""
}

// MarshalJSON ensures `content` is always a non-null JSON array on the wire.
func (r CallToolResult) MarshalJSON() ([]byte, error) {
	content := r.Content
	if content == nil {
		content = []Content{}
	}
	return json.Marshal(struct {
		Content           []Content `json:"content"`
		StructuredContent any       `json:"structuredContent,omitempty"`
		IsError           bool      `json:"isError,omitempty"`
	}{
		Content:           content,
		StructuredContent: r.StructuredContent,
		IsError:           r.IsError,
	})
}

// UnmarshalJSON decodes concrete Content blocks inside CallToolResult.
func (r *CallToolResult) UnmarshalJSON(data []byte) error {
	var wire struct {
		Content           []json.RawMessage `json:"content"`
		StructuredContent any               `json:"structuredContent,omitempty"`
		IsError           bool              `json:"isError,omitempty"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	blocks, err := unmarshalContentSlice(wire.Content)
	if err != nil {
		return err
	}
	r.Content = blocks
	r.StructuredContent = wire.StructuredContent
	r.IsError = wire.IsError
	return nil
}

// Resource describes a static readable resource advertised via `resources/list`.
type Resource struct {
	URI         string              `json:"uri"`
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	MIMEType    string              `json:"mimeType,omitempty"`
	Size        *int64              `json:"size,omitempty"`
	Annotations *ContentAnnotations `json:"annotations,omitempty"`
}

// ResourceTemplate describes a URI-templated dynamic resource (`resources/templates/list`).
type ResourceTemplate struct {
	URITemplate string              `json:"uriTemplate"`
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	MIMEType    string              `json:"mimeType,omitempty"`
	Annotations *ContentAnnotations `json:"annotations,omitempty"`
}

// ResourceContents represents the text or base64 binary payload of a resource.
type ResourceContents struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

// ListResourcesResult is returned by `resources/list`.
type ListResourcesResult struct {
	Resources  []Resource `json:"resources"`
	NextCursor string     `json:"nextCursor,omitempty"`
}

// ListResourceTemplatesResult is returned by `resources/templates/list`.
type ListResourceTemplatesResult struct {
	ResourceTemplates []ResourceTemplate `json:"resourceTemplates"`
	NextCursor        string             `json:"nextCursor,omitempty"`
}

// ReadResourceParams are sent in `resources/read`.
type ReadResourceParams struct {
	URI  string       `json:"uri"`
	Meta *RequestMeta `json:"_meta,omitempty"`
}

// ReadResourceResult is returned by `resources/read`.
type ReadResourceResult struct {
	Contents []ResourceContents `json:"contents"`
}

// SubscribeParams are sent in `resources/subscribe`.
type SubscribeParams struct {
	URI  string       `json:"uri"`
	Meta *RequestMeta `json:"_meta,omitempty"`
}

// UnsubscribeParams are sent in `resources/unsubscribe`.
type UnsubscribeParams struct {
	URI  string       `json:"uri"`
	Meta *RequestMeta `json:"_meta,omitempty"`
}

// ResourceUpdatedNotification is emitted in `notifications/resources/updated`.
type ResourceUpdatedNotification struct {
	URI string `json:"uri"`
}

// PromptArgument describes a named template parameter accepted by a Prompt.
type PromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// Prompt describes a reusable prompt template advertised via `prompts/list`.
type Prompt struct {
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Arguments   []PromptArgument `json:"arguments,omitempty"`
}

// ListPromptsResult is returned by `prompts/list`.
type ListPromptsResult struct {
	Prompts    []Prompt `json:"prompts"`
	NextCursor string   `json:"nextCursor,omitempty"`
}

// GetPromptParams are sent in `prompts/get`.
type GetPromptParams struct {
	Name      string            `json:"name"`
	Arguments map[string]string `json:"arguments,omitempty"`
	Meta      *RequestMeta      `json:"_meta,omitempty"`
}

// PromptMessage is a single user or assistant turn returned by `prompts/get`.
type PromptMessage struct {
	Role    string  `json:"role"`
	Content Content `json:"content"`
}

// UnmarshalJSON decodes the concrete Content block inside PromptMessage.
func (pm *PromptMessage) UnmarshalJSON(data []byte) error {
	var wire struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	c, err := UnmarshalContent(wire.Content)
	if err != nil {
		return err
	}
	pm.Role = wire.Role
	pm.Content = c
	return nil
}

// GetPromptResult is returned by `prompts/get`.
type GetPromptResult struct {
	Description string          `json:"description,omitempty"`
	Messages    []PromptMessage `json:"messages"`
}

// ModelHint suggests a preferred model family or substring during client sampling.
type ModelHint struct {
	Name string `json:"name,omitempty"`
}

// ModelPreferences guides model selection in `sampling/createMessage`.
type ModelPreferences struct {
	Hints                []ModelHint `json:"hints,omitempty"`
	CostPriority         *float64    `json:"costPriority,omitempty"`
	SpeedPriority        *float64    `json:"speedPriority,omitempty"`
	IntelligencePriority *float64    `json:"intelligencePriority,omitempty"`
}

// SamplingMessage is a conversation message passed to `sampling/createMessage`.
type SamplingMessage struct {
	Role    string  `json:"role"`
	Content Content `json:"content"`
}

// UnmarshalJSON decodes the concrete Content block inside SamplingMessage.
func (sm *SamplingMessage) UnmarshalJSON(data []byte) error {
	var wire struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	c, err := UnmarshalContent(wire.Content)
	if err != nil {
		return err
	}
	sm.Role = wire.Role
	sm.Content = c
	return nil
}

// SamplingRequest represents `sampling/createMessage` parameters sent from server to client.
type SamplingRequest struct {
	Messages         []SamplingMessage `json:"messages"`
	ModelPreferences *ModelPreferences `json:"modelPreferences,omitempty"`
	SystemPrompt     string            `json:"systemPrompt,omitempty"`
	IncludeContext   string            `json:"includeContext,omitempty"`
	Temperature      *float64          `json:"temperature,omitempty"`
	MaxTokens        int               `json:"maxTokens"`
	StopSequences    []string          `json:"stopSequences,omitempty"`
	Metadata         map[string]any    `json:"metadata,omitempty"`
	Meta             *RequestMeta      `json:"_meta,omitempty"`
}

// SamplingResult is returned by the client from `sampling/createMessage`.
type SamplingResult struct {
	Role       string  `json:"role"`
	Content    Content `json:"content"`
	Model      string  `json:"model"`
	StopReason string  `json:"stopReason,omitempty"`
}

// UnmarshalJSON decodes the concrete Content block inside SamplingResult.
func (sr *SamplingResult) UnmarshalJSON(data []byte) error {
	var wire struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		Model      string          `json:"model"`
		StopReason string          `json:"stopReason,omitempty"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	c, err := UnmarshalContent(wire.Content)
	if err != nil {
		return err
	}
	sr.Role = wire.Role
	sr.Content = c
	sr.Model = wire.Model
	sr.StopReason = wire.StopReason
	return nil
}

// Root represents a workspace/filesystem root URI exposed by the client via `roots/list`.
type Root struct {
	URI  string `json:"uri"`
	Name string `json:"name,omitempty"`
}

// ListRootsResult is returned by `roots/list`.
type ListRootsResult struct {
	Roots []Root `json:"roots"`
}

// ProgressNotification carries incremental execution progress (`notifications/progress`).
type ProgressNotification struct {
	ProgressToken any     `json:"progressToken"`
	Progress      float64 `json:"progress"`
	Total         float64 `json:"total,omitempty"`
	Message       string  `json:"message,omitempty"`
}

// CancelledNotification notifies the peer that an in-flight request was cancelled (`notifications/cancelled`).
type CancelledNotification struct {
	RequestID ID     `json:"requestId"`
	Reason    string `json:"reason,omitempty"`
}
