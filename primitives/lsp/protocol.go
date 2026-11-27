package lsp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
)

// JSON-RPC 2.0 and LSP 3.17 standard error codes.
const (
	CodeParseError           = -32700
	CodeInvalidRequest       = -32600
	CodeMethodNotFound       = -32601
	CodeInvalidParams        = -32602
	CodeInternalError        = -32603
	CodeServerNotInitialized = -32002
	CodeUnknownErrorCode     = -32001

	CodeRequestFailed    = -32803
	CodeServerCancelled  = -32802
	CodeContentModified  = -32801
	CodeRequestCancelled = -32800
)

// PositionEncodingUTF16 is the mandatory LSP 3.17 default position encoding.
const PositionEncodingUTF16 = "utf-16"

// DocumentURI represents a RFC 3986 document URI (for example, "file:///path/to/file.go").
type DocumentURI = string

// RequestID represents a JSON-RPC 2.0 request identifier, which LSP 3.17 permits
// to be either an integer or a string.
type RequestID struct {
	intVal int64
	strVal string
	isStr  bool
	valid  bool
}

// IntID constructs a numeric JSON-RPC 2.0 request ID.
func IntID(v int64) RequestID {
	return RequestID{intVal: v, valid: true}
}

// StringID constructs a string JSON-RPC 2.0 request ID.
func StringID(v string) RequestID {
	return RequestID{strVal: v, isStr: true, valid: true}
}

// IsValid reports whether id holds a non-null integer or string identifier.
func (id RequestID) IsValid() bool {
	return id.valid
}

// IsString reports whether id was encoded as a JSON string.
func (id RequestID) IsString() bool {
	return id.valid && id.isStr
}

// Int64 returns the numeric value when id is an integer ID.
func (id RequestID) Int64() (int64, bool) {
	if !id.valid || id.isStr {
		return 0, false
	}
	return id.intVal, true
}

// Key returns a canonical collision-free map key distinguishing integer IDs
// from string IDs (e.g. 1 vs "1").
func (id RequestID) Key() string {
	if !id.valid {
		return "null"
	}
	if id.isStr {
		return "s:" + id.strVal
	}
	return "i:" + strconv.FormatInt(id.intVal, 10)
}

// String returns a human-readable representation of the request ID.
func (id RequestID) String() string {
	if !id.valid {
		return "<null>"
	}
	if id.isStr {
		return id.strVal
	}
	return strconv.FormatInt(id.intVal, 10)
}

// MarshalJSON encodes RequestID as a JSON integer, string, or null.
func (id RequestID) MarshalJSON() ([]byte, error) {
	if !id.valid {
		return []byte("null"), nil
	}
	if id.isStr {
		return json.Marshal(id.strVal)
	}
	return []byte(strconv.FormatInt(id.intVal, 10)), nil
}

// UnmarshalJSON decodes a JSON integer, string, or null into RequestID.
func (id *RequestID) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*id = RequestID{}
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*id = StringID(s)
		return nil
	}
	var n int64
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return fmt.Errorf("lsp: invalid request id %q: %w", string(trimmed), err)
	}
	*id = IntID(n)
	return nil
}

// ResponseError represents a JSON-RPC 2.0 error object.
type ResponseError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *ResponseError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("lsp rpc error %d: %s", e.Code, e.Message)
}

// CancelParams is the payload of the "$/cancelRequest" notification.
type CancelParams struct {
	ID RequestID `json:"id"`
}

// Position in a text document expressed as 0-based line and 0-based UTF-16
// code unit character offset per LSP 3.17.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Range in a text document expressed as (inclusive) start and (exclusive) end
// UTF-16 positions.
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// Contains reports whether pos lies within r (inclusive of Start and End when
// cursor-adjacent, or strictly within Start..End).
func (r Range) Contains(pos Position) bool {
	if comparePos(pos, r.Start) < 0 {
		return false
	}
	if comparePos(pos, r.End) > 0 {
		return false
	}
	return true
}

func comparePos(a, b Position) int {
	if a.Line != b.Line {
		if a.Line < b.Line {
			return -1
		}
		return 1
	}
	if a.Character != b.Character {
		if a.Character < b.Character {
			return -1
		}
		return 1
	}
	return 0
}

// Location represents a range inside a specific document URI.
type Location struct {
	URI   DocumentURI `json:"uri"`
	Range Range       `json:"range"`
}

// DiagnosticSeverity indicates the severity level of a Diagnostic.
type DiagnosticSeverity int

const (
	DiagnosticSeverityError       DiagnosticSeverity = 1
	DiagnosticSeverityWarning     DiagnosticSeverity = 2
	DiagnosticSeverityInformation DiagnosticSeverity = 3
	DiagnosticSeverityHint        DiagnosticSeverity = 4
)

// Diagnostic represents a compiler, template, schema, or reference diagnostic.
type Diagnostic struct {
	Range    Range              `json:"range"`
	Severity DiagnosticSeverity `json:"severity,omitempty"`
	Code     string             `json:"code,omitempty"`
	Source   string             `json:"source,omitempty"`
	Message  string             `json:"message"`
}

// TextDocumentItem transfers a full text document from client to server on open.
type TextDocumentItem struct {
	URI        DocumentURI `json:"uri"`
	LanguageID string      `json:"languageId"`
	Version    int         `json:"version"`
	Text       string      `json:"text"`
}

// TextDocumentIdentifier identifies a text document by URI.
type TextDocumentIdentifier struct {
	URI DocumentURI `json:"uri"`
}

// VersionedTextDocumentIdentifier identifies a specific version of a text document.
type VersionedTextDocumentIdentifier struct {
	URI     DocumentURI `json:"uri"`
	Version int         `json:"version"`
}

// TextDocumentPositionParams identifies a document and a UTF-16 cursor position.
type TextDocumentPositionParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Position     Position               `json:"position"`
}

// DidOpenTextDocumentParams is sent with "textDocument/didOpen".
type DidOpenTextDocumentParams struct {
	TextDocument TextDocumentItem `json:"textDocument"`
}

// TextDocumentContentChangeEvent describes either an incremental ranged UTF-16
// text edit (Range != nil) or a full-document replacement (Range == nil).
type TextDocumentContentChangeEvent struct {
	Range       *Range `json:"range,omitempty"`
	RangeLength *int   `json:"rangeLength,omitempty"`
	Text        string `json:"text"`
}

// DidChangeTextDocumentParams is sent with "textDocument/didChange".
type DidChangeTextDocumentParams struct {
	TextDocument   VersionedTextDocumentIdentifier  `json:"textDocument"`
	ContentChanges []TextDocumentContentChangeEvent `json:"contentChanges"`
}

// DidSaveTextDocumentParams is sent with "textDocument/didSave".
type DidSaveTextDocumentParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Text         *string                `json:"text,omitempty"`
}

// DidCloseTextDocumentParams is sent with "textDocument/didClose".
type DidCloseTextDocumentParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
}

// PublishDiagnosticsParams is pushed from server to client via "textDocument/publishDiagnostics".
type PublishDiagnosticsParams struct {
	URI         DocumentURI  `json:"uri"`
	Version     *int         `json:"version,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

// DocumentDiagnosticParams is sent with "textDocument/diagnostic" (LSP 3.17 pull diagnostics).
type DocumentDiagnosticParams struct {
	TextDocument     TextDocumentIdentifier `json:"textDocument"`
	Identifier       string                 `json:"identifier,omitempty"`
	PreviousResultID string                 `json:"previousResultId,omitempty"`
}

// DocumentDiagnosticReport is the full pull-diagnostic report returned by "textDocument/diagnostic".
type DocumentDiagnosticReport struct {
	Kind     string       `json:"kind"` // "full"
	ResultID string       `json:"resultId,omitempty"`
	Items    []Diagnostic `json:"items"`
}

// TextDocumentSyncKind defines how host editors synchronize text changes.
type TextDocumentSyncKind int

const (
	TextDocumentSyncKindNone        TextDocumentSyncKind = 0
	TextDocumentSyncKindFull        TextDocumentSyncKind = 1
	TextDocumentSyncKindIncremental TextDocumentSyncKind = 2
)

// SaveOptions configures "textDocument/didSave" notifications.
type SaveOptions struct {
	IncludeText bool `json:"includeText,omitempty"`
}

// TextDocumentSyncOptions advertises document synchronization support.
type TextDocumentSyncOptions struct {
	OpenClose bool                 `json:"openClose,omitempty"`
	Change    TextDocumentSyncKind `json:"change,omitempty"`
	Save      *SaveOptions         `json:"save,omitempty"`
}

// CompletionOptions advertises completion capabilities.
type CompletionOptions struct {
	TriggerCharacters []string `json:"triggerCharacters,omitempty"`
	ResolveProvider   bool     `json:"resolveProvider,omitempty"`
}

// DiagnosticOptions advertises LSP 3.17 pull-diagnostics capabilities.
type DiagnosticOptions struct {
	Identifier            string `json:"identifier,omitempty"`
	InterFileDependencies bool   `json:"interFileDependencies"`
	WorkspaceDiagnostics  bool   `json:"workspaceDiagnostics"`
}

// WorkspaceFolder describes a workspace root folder in InitializeParams.
type WorkspaceFolder struct {
	URI  DocumentURI `json:"uri"`
	Name string      `json:"name"`
}

// ClientCapabilities carries client capability flags sent during "initialize".
type ClientCapabilities struct {
	General      map[string]any `json:"general,omitempty"`
	TextDocument map[string]any `json:"textDocument,omitempty"`
	Workspace    map[string]any `json:"workspace,omitempty"`
}

// InitializeParams is sent as the first request ("initialize") from client to server.
type InitializeParams struct {
	ProcessID             *int               `json:"processId"`
	RootPath              string             `json:"rootPath,omitempty"`
	RootURI               DocumentURI        `json:"rootUri"`
	InitializationOptions map[string]any     `json:"initializationOptions,omitempty"`
	Capabilities          ClientCapabilities `json:"capabilities"`
	WorkspaceFolders      []WorkspaceFolder  `json:"workspaceFolders,omitempty"`
}

// ServerCapabilities describes the features supported by the LSP server.
type ServerCapabilities struct {
	PositionEncoding        string                   `json:"positionEncoding,omitempty"`
	TextDocumentSync        *TextDocumentSyncOptions `json:"textDocumentSync,omitempty"`
	CompletionProvider      *CompletionOptions       `json:"completionProvider,omitempty"`
	HoverProvider           bool                     `json:"hoverProvider,omitempty"`
	DefinitionProvider      bool                     `json:"definitionProvider,omitempty"`
	DocumentSymbolProvider  bool                     `json:"documentSymbolProvider,omitempty"`
	WorkspaceSymbolProvider bool                     `json:"workspaceSymbolProvider,omitempty"`
	CodeActionProvider      bool                     `json:"codeActionProvider,omitempty"`
	RenameProvider          *RenameOptions           `json:"renameProvider,omitempty"`
	SemanticTokensProvider  *SemanticTokensOptions   `json:"semanticTokensProvider,omitempty"`
	DiagnosticProvider      *DiagnosticOptions       `json:"diagnosticProvider,omitempty"`
}

// ServerInfo identifies the LSP server name and version.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// InitializeResult is returned by "initialize".
type InitializeResult struct {
	Capabilities ServerCapabilities `json:"capabilities"`
	ServerInfo   *ServerInfo        `json:"serverInfo,omitempty"`
}

// MarkupKind describes how documentation strings should be interpreted.
type MarkupKind string

const (
	MarkupKindPlainText MarkupKind = "plaintext"
	MarkupKindMarkdown  MarkupKind = "markdown"
)

// MarkupContent represents a string value with an explicit content kind ("plaintext" or "markdown").
type MarkupContent struct {
	Kind  MarkupKind `json:"kind"`
	Value string     `json:"value"`
}

// HoverParams is sent with "textDocument/hover".
type HoverParams struct {
	TextDocumentPositionParams
}

// Hover represents hover documentation returned by "textDocument/hover".
type Hover struct {
	Contents MarkupContent `json:"contents"`
	Range    *Range        `json:"range,omitempty"`
}

// CompletionItemKind classifies completion items for editor icons.
type CompletionItemKind int

const (
	CompletionItemKindText          CompletionItemKind = 1
	CompletionItemKindMethod        CompletionItemKind = 2
	CompletionItemKindFunction      CompletionItemKind = 3
	CompletionItemKindConstructor   CompletionItemKind = 4
	CompletionItemKindField         CompletionItemKind = 5
	CompletionItemKindVariable      CompletionItemKind = 6
	CompletionItemKindClass         CompletionItemKind = 7
	CompletionItemKindInterface     CompletionItemKind = 8
	CompletionItemKindModule        CompletionItemKind = 9
	CompletionItemKindProperty      CompletionItemKind = 10
	CompletionItemKindValue         CompletionItemKind = 12
	CompletionItemKindEnum          CompletionItemKind = 13
	CompletionItemKindKeyword       CompletionItemKind = 14
	CompletionItemKindSnippet       CompletionItemKind = 15
	CompletionItemKindFile          CompletionItemKind = 17
	CompletionItemKindReference     CompletionItemKind = 18
	CompletionItemKindConstant      CompletionItemKind = 21
	CompletionItemKindStruct        CompletionItemKind = 22
	CompletionItemKindEvent         CompletionItemKind = 23
)

// InsertTextFormat indicates whether insertText is plain text or a snippet.
type InsertTextFormat int

const (
	InsertTextFormatPlainText InsertTextFormat = 1
	InsertTextFormatSnippet   InsertTextFormat = 2
)

// TextEdit represents an atomic edit applied to a text document.
type TextEdit struct {
	Range   Range  `json:"range"`
	NewText string `json:"newText"`
}

// CompletionContext provides optional trigger metadata for "textDocument/completion".
type CompletionContext struct {
	TriggerKind      int    `json:"triggerKind,omitempty"`
	TriggerCharacter string `json:"triggerCharacter,omitempty"`
}

// CompletionParams is sent with "textDocument/completion".
type CompletionParams struct {
	TextDocumentPositionParams
	Context *CompletionContext `json:"context,omitempty"`
}

// CompletionItem represents a single autocomplete suggestion.
type CompletionItem struct {
	Label            string             `json:"label"`
	Kind             CompletionItemKind `json:"kind,omitempty"`
	Detail           string             `json:"detail,omitempty"`
	Documentation    *MarkupContent     `json:"documentation,omitempty"`
	SortText         string             `json:"sortText,omitempty"`
	FilterText       string             `json:"filterText,omitempty"`
	InsertText       string             `json:"insertText,omitempty"`
	InsertTextFormat InsertTextFormat   `json:"insertTextFormat,omitempty"`
	TextEdit         *TextEdit          `json:"textEdit,omitempty"`
}

// CompletionList wraps completion items returned by "textDocument/completion".
type CompletionList struct {
	IsIncomplete bool             `json:"isIncomplete"`
	Items        []CompletionItem `json:"items"`
}

// DefinitionParams is sent with "textDocument/definition".
type DefinitionParams struct {
	TextDocumentPositionParams
}

// SymbolKind classifies document and workspace symbols per LSP 3.17.
type SymbolKind int

const (
	SymbolKindFile        SymbolKind = 1
	SymbolKindModule      SymbolKind = 2
	SymbolKindNamespace   SymbolKind = 3
	SymbolKindPackage     SymbolKind = 4
	SymbolKindClass       SymbolKind = 5
	SymbolKindMethod      SymbolKind = 6
	SymbolKindProperty    SymbolKind = 7
	SymbolKindField       SymbolKind = 8
	SymbolKindConstructor SymbolKind = 9
	SymbolKindInterface   SymbolKind = 11
	SymbolKindFunction    SymbolKind = 12
	SymbolKindVariable    SymbolKind = 13
	SymbolKindConstant    SymbolKind = 14
	SymbolKindString      SymbolKind = 15
	SymbolKindKey         SymbolKind = 20
	SymbolKindStruct      SymbolKind = 23
	SymbolKindEvent       SymbolKind = 24
)

// DocumentSymbolParams is sent with "textDocument/documentSymbol".
type DocumentSymbolParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
}

// DocumentSymbol represents a hierarchical symbol within a document.
type DocumentSymbol struct {
	Name           string           `json:"name"`
	Detail         string           `json:"detail,omitempty"`
	Kind           SymbolKind       `json:"kind"`
	Range          Range            `json:"range"`
	SelectionRange Range            `json:"selectionRange"`
	Children       []DocumentSymbol `json:"children,omitempty"`
}

// WorkspaceSymbolParams is sent with "workspace/symbol".
type WorkspaceSymbolParams struct {
	Query string `json:"query"`
}

// SymbolInformation represents a flat symbol location across the workspace.
type SymbolInformation struct {
	Name          string     `json:"name"`
	Kind          SymbolKind `json:"kind"`
	Location      Location   `json:"location"`
	ContainerName string     `json:"containerName,omitempty"`
}
