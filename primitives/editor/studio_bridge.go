package editor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// StudioBlock provides bidirectional compatibility between canonical Go RichBlock
// and the browser <raw-editor> / EditorStudioApplication block representation.
type StudioBlock struct {
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Level    int               `json:"level,omitempty"`
	Language string            `json:"language,omitempty"`
	Code     string            `json:"code,omitempty"`
	Attrs    map[string]string `json:"attrs,omitempty"`
	Spans    []RichSpan        `json:"spans,omitempty"`
	Children []RichSpan        `json:"children,omitempty"`
}

// BlockOperation represents a single incremental block mutation emitted by <raw-editor>.
type BlockOperation struct {
	ID          string            `json:"id,omitempty"`
	Type        string            `json:"type"` // update_block | insert_block | remove_block | move_block | replace_document | set_meta
	DocumentID  string            `json:"documentId,omitempty"`
	BlockID     string            `json:"blockId,omitempty"`
	Index       *int              `json:"index,omitempty"`
	ToIndex     *int              `json:"toIndex,omitempty"`
	BaseVersion int64             `json:"baseVersion,omitempty"`
	ActorID     string            `json:"actorId,omitempty"`
	Patch       *StudioBlock      `json:"patch,omitempty"`
	Block       *StudioBlock      `json:"block,omitempty"`
	Document    *Document         `json:"document,omitempty"`
	Meta        map[string]string `json:"meta,omitempty"`
}

// EditorDefinitionManifest matches the schema validated by frontend/editor/studio/EditorDefinitionClient.js.
type EditorDefinitionManifest struct {
	ID                    string            `json:"id"`
	Title                 string            `json:"title"`
	Mode                  string            `json:"mode"` // plain-text | markdown | block | structured | template | collaborative
	Version               int               `json:"version"`
	DocumentSchemaVersion int               `json:"documentSchemaVersion"`
	Fingerprint           string            `json:"fingerprint"`
	Blocks                []map[string]any  `json:"blocks"`
	Marks                 []map[string]any  `json:"marks"`
	Toolbar               []string          `json:"toolbar"`
	Commands              []map[string]any  `json:"commands"`
	Workflow              map[string]any    `json:"workflow,omitempty"`
	Client                map[string]any    `json:"client"`
	Metadata              map[string]string `json:"metadata,omitempty"`
}

// DefaultDefinitions returns the built-in Studio editor definitions for RawGo.
func DefaultDefinitions() map[string]EditorDefinitionManifest {
	defs := []EditorDefinitionManifest{
		{
			ID:                    "article",
			Title:                 "Article Studio",
			Mode:                  "block",
			Version:               1,
			DocumentSchemaVersion: 1,
			Blocks: []map[string]any{
				{"type": "paragraph", "label": "Paragraph"},
				{"type": "heading", "label": "Heading"},
				{"type": "quote", "label": "Quote"},
				{"type": "code", "label": "Code Block"},
			},
			Marks: []map[string]any{
				{"type": "bold"},
				{"type": "italic"},
				{"type": "code"},
				{"type": "link"},
			},
			Toolbar: []string{"history.undo", "history.redo", "mark.bold", "mark.italic", "block.link", "studio.insert", "studio.palette"},
			Commands: []map[string]any{
				{"id": "document.save", "title": "Save Document"},
				{"id": "document.preview", "title": "Preview Document"},
				{"id": "document.publish", "title": "Publish Document"},
			},
			Workflow: map[string]any{
				"initial": "draft",
				"states":  []string{"draft", "review", "published"},
			},
			Client: map[string]any{
				"panels": []string{"inserter", "outline", "block", "definition", "comments", "history", "workflow", "presence", "preview"},
			},
		},
		{
			ID:                    "collaborative",
			Title:                 "Collaborative Workspace",
			Mode:                  "collaborative",
			Version:               1,
			DocumentSchemaVersion: 1,
			Blocks: []map[string]any{
				{"type": "paragraph", "label": "Paragraph"},
				{"type": "heading", "label": "Heading"},
				{"type": "quote", "label": "Quote"},
				{"type": "code", "label": "Code Block"},
			},
			Marks: []map[string]any{
				{"type": "bold"},
				{"type": "italic"},
				{"type": "code"},
				{"type": "link"},
			},
			Toolbar: []string{"history.undo", "history.redo", "mark.bold", "mark.italic", "studio.insert", "studio.palette"},
			Commands: []map[string]any{
				{"id": "document.save", "title": "Save Document"},
				{"id": "document.preview", "title": "Preview Document"},
			},
			Client: map[string]any{
				"panels": []string{"inserter", "outline", "block", "comments", "history", "presence", "preview"},
			},
		},
		{
			ID:                    "markdown",
			Title:                 "Markdown Authoring",
			Mode:                  "markdown",
			Version:               1,
			DocumentSchemaVersion: 1,
			Blocks: []map[string]any{
				{"type": "paragraph", "label": "Paragraph"},
				{"type": "heading", "label": "Heading"},
				{"type": "code", "label": "Code Block"},
			},
			Marks: []map[string]any{
				{"type": "bold"},
				{"type": "italic"},
				{"type": "code"},
			},
			Toolbar:  []string{"history.undo", "history.redo", "mark.bold", "mark.italic", "document.preview"},
			Commands: []map[string]any{{"id": "document.save", "title": "Save"}, {"id": "document.preview", "title": "Preview"}},
			Client:   map[string]any{"panels": []string{"outline", "history", "preview"}},
		},
	}

	out := make(map[string]EditorDefinitionManifest, len(defs))
	for _, d := range defs {
		raw, _ := json.Marshal(d)
		sum := sha256.Sum256(raw)
		d.Fingerprint = hex.EncodeToString(sum[:12])
		out[d.ID] = d
	}
	return out
}

// PopulateStudioFields enriches doc with Version (= Revision) and Blocks (derived from RichContent or Content)
// so both RawGoEditor and <raw-editor> / EditorStudioApplication work seamlessly with the same Document payload.
func PopulateStudioFields(doc *Document) {
	if doc == nil {
		return
	}
	doc.Version = doc.Revision
	if len(doc.Blocks) > 0 {
		for i := range doc.Blocks {
			normalizeStudioBlock(&doc.Blocks[i], i)
		}
		return
	}
	if doc.RichContent != nil && len(doc.RichContent.Blocks) > 0 {
		blocks := make([]StudioBlock, 0, len(doc.RichContent.Blocks))
		for i, rb := range doc.RichContent.Blocks {
			blocks = append(blocks, richBlockToStudioBlock(rb, i))
		}
		doc.Blocks = blocks
		return
	}
	// Synthesize blocks from plain/markdown/code content
	if doc.Mode == ModeCode {
		lang := doc.Language
		if lang == "" {
			lang = "go"
		}
		doc.Blocks = []StudioBlock{
			{
				ID:       "blk-1",
				Type:     "code",
				Language: lang,
				Code:     doc.Content,
				Attrs:    map[string]string{"lang": lang, "theme": "vs-modern"},
				Children: []RichSpan{{Text: doc.Content}},
				Spans:    []RichSpan{{Text: doc.Content}},
			},
		}
		return
	}
	lines := strings.Split(NormalizeNewlines(doc.Content), "\n\n")
	blocks := make([]StudioBlock, 0, len(lines))
	for i, para := range lines {
		trimmed := strings.TrimSpace(para)
		if trimmed == "" && len(lines) > 1 {
			continue
		}
		id := fmt.Sprintf("blk-%d", i+1)
		if strings.HasPrefix(trimmed, "# ") {
			txt := strings.TrimPrefix(trimmed, "# ")
			blocks = append(blocks, StudioBlock{
				ID:       id,
				Type:     "heading",
				Level:    2,
				Children: []RichSpan{{Text: txt}},
				Spans:    []RichSpan{{Text: txt}},
			})
		} else if strings.HasPrefix(trimmed, "## ") {
			txt := strings.TrimPrefix(trimmed, "## ")
			blocks = append(blocks, StudioBlock{
				ID:       id,
				Type:     "heading",
				Level:    2,
				Children: []RichSpan{{Text: txt}},
				Spans:    []RichSpan{{Text: txt}},
			})
		} else {
			blocks = append(blocks, StudioBlock{
				ID:       id,
				Type:     "paragraph",
				Children: []RichSpan{{Text: trimmed}},
				Spans:    []RichSpan{{Text: trimmed}},
			})
		}
	}
	if len(blocks) == 0 {
		blocks = append(blocks, StudioBlock{
			ID:       "blk-1",
			Type:     "paragraph",
			Children: []RichSpan{{Text: ""}},
			Spans:    []RichSpan{{Text: ""}},
		})
	}
	doc.Blocks = blocks
}

func richBlockToStudioBlock(rb RichBlock, idx int) StudioBlock {
	id := rb.ID
	if id == "" {
		id = fmt.Sprintf("blk-%d", idx+1)
	}
	bType := string(rb.Type)
	if bType == string(BlockQuote) {
		bType = "quote"
	} else if bType == string(BlockCode) {
		bType = "code"
	}
	spans := rb.Spans
	if len(spans) == 0 {
		spans = []RichSpan{{Text: rb.Code}}
	}
	var attrs map[string]string
	if bType == "code" {
		lang := rb.Language
		if lang == "" {
			lang = "js"
		}
		attrs = map[string]string{"lang": lang, "theme": "vs-modern"}
	}
	return StudioBlock{
		ID:       id,
		Type:     bType,
		Level:    rb.Level,
		Language: rb.Language,
		Code:     rb.Code,
		Attrs:    attrs,
		Spans:    spans,
		Children: spans,
	}
}

func studioBlocksToRichDocument(blocks []StudioBlock) (*RichDocument, string) {
	richBlocks := make([]RichBlock, 0, len(blocks))
	var mdParts []string
	for i, sb := range blocks {
		normalizeStudioBlock(&sb, i)
		text := studioBlockText(sb)
		switch sb.Type {
		case "heading":
			lvl := sb.Level
			if lvl < 1 || lvl > 6 {
				lvl = 2
			}
			richBlocks = append(richBlocks, RichBlock{
				ID:    sb.ID,
				Type:  BlockHeading,
				Level: lvl,
				Spans: sb.Children,
			})
			mdParts = append(mdParts, strings.Repeat("#", lvl)+" "+text)
		case "quote", "blockquote":
			richBlocks = append(richBlocks, RichBlock{
				ID:    sb.ID,
				Type:  BlockQuote,
				Spans: sb.Children,
			})
			mdParts = append(mdParts, "> "+text)
		case "code", "code_block":
			lang := sb.Language
			if lang == "" && sb.Attrs != nil {
				lang = sb.Attrs["lang"]
			}
			if lang == "" {
				lang = "js"
			}
			codeText := sb.Code
			if codeText == "" {
				codeText = text
			}
			richBlocks = append(richBlocks, RichBlock{
				ID:       sb.ID,
				Type:     BlockCode,
				Language: lang,
				Code:     codeText,
			})
			mdParts = append(mdParts, "```"+lang+"\n"+codeText+"\n```")
		default:
			richBlocks = append(richBlocks, RichBlock{
				ID:    sb.ID,
				Type:  BlockParagraph,
				Spans: sb.Children,
			})
			mdParts = append(mdParts, text)
		}
	}
	if len(richBlocks) == 0 {
		richBlocks = append(richBlocks, RichBlock{
			ID:    "blk-1",
			Type:  BlockParagraph,
			Spans: []RichSpan{{Text: ""}},
		})
	}
	rd := &RichDocument{
		SchemaVersion: RichSchemaVersion,
		Blocks:        richBlocks,
	}
	_ = rd.ValidateAndNormalize()
	return rd, strings.Join(mdParts, "\n\n")
}

func normalizeStudioBlock(sb *StudioBlock, idx int) {
	if sb.ID == "" {
		sb.ID = fmt.Sprintf("blk-%d", idx+1)
	}
	if sb.Type == "" {
		sb.Type = "paragraph"
	}
	if len(sb.Children) == 0 && len(sb.Spans) > 0 {
		sb.Children = sb.Spans
	}
	if len(sb.Spans) == 0 && len(sb.Children) > 0 {
		sb.Spans = sb.Children
	}
	if len(sb.Children) == 0 {
		sb.Children = []RichSpan{{Text: sb.Code}}
		sb.Spans = sb.Children
	}
}

func studioBlockText(sb StudioBlock) string {
	var b strings.Builder
	for _, sp := range sb.Children {
		b.WriteString(sp.Text)
	}
	return b.String()
}

// ApplyBlockOperation applies a single <raw-editor> BlockOperation against store and returns the updated Document.
func ApplyBlockOperation(ctx context.Context, store DocumentStore, docID string, op BlockOperation) (Document, error) {
	if err := ValidateDocumentID(docID); err != nil {
		return Document{}, err
	}
	doc, err := store.Load(ctx, docID)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			doc = Document{
				ID:       docID,
				Title:    docID,
				Mode:     ModeRichText,
				Revision: 0,
			}
		} else {
			return Document{}, err
		}
	}
	PopulateStudioFields(&doc)
	blocks := append([]StudioBlock(nil), doc.Blocks...)

	findIdx := func(blockID string) int {
		for i, b := range blocks {
			if b.ID == blockID {
				return i
			}
		}
		return -1
	}

	switch op.Type {
	case "replace_document":
		if op.Document != nil && len(op.Document.Blocks) > 0 {
			blocks = append([]StudioBlock(nil), op.Document.Blocks...)
		}
	case "insert_block":
		if op.Block != nil {
			blk := *op.Block
			normalizeStudioBlock(&blk, len(blocks))
			idx := len(blocks)
			if op.Index != nil {
				if *op.Index < 0 {
					idx = 0
				} else if *op.Index < len(blocks) {
					idx = *op.Index
				}
			}
			blocks = append(blocks[:idx], append([]StudioBlock{blk}, blocks[idx:]...)...)
		}
	case "update_block":
		if op.BlockID != "" && op.Patch != nil {
			idx := findIdx(op.BlockID)
			if idx != -1 {
				cur := blocks[idx]
				p := *op.Patch
				if p.Type != "" {
					cur.Type = p.Type
				}
				if p.Level > 0 {
					cur.Level = p.Level
				}
				if p.Code != "" || cur.Type == "code" {
					if p.Code != "" {
						cur.Code = p.Code
					}
				}
				if p.Attrs != nil {
					if cur.Attrs == nil {
						cur.Attrs = make(map[string]string)
					}
					for k, v := range p.Attrs {
						cur.Attrs[k] = v
					}
				}
				if len(p.Children) > 0 {
					cur.Children = p.Children
					cur.Spans = p.Children
				} else if len(p.Spans) > 0 {
					cur.Spans = p.Spans
					cur.Children = p.Spans
				}
				blocks[idx] = cur
			}
		}
	case "remove_block":
		if op.BlockID != "" {
			idx := findIdx(op.BlockID)
			if idx != -1 {
				blocks = append(blocks[:idx], blocks[idx+1:]...)
			}
		}
	case "move_block":
		if op.BlockID != "" {
			from := findIdx(op.BlockID)
			if from != -1 {
				blk := blocks[from]
				blocks = append(blocks[:from], blocks[from+1:]...)
				to := len(blocks)
				if op.ToIndex != nil {
					if *op.ToIndex < 0 {
						to = 0
					} else if *op.ToIndex < len(blocks) {
						to = *op.ToIndex
					}
				}
				blocks = append(blocks[:to], append([]StudioBlock{blk}, blocks[to:]...)...)
			}
		}
	case "set_meta":
		if len(op.Meta) > 0 {
			if doc.Metadata == nil {
				doc.Metadata = make(map[string]string)
			}
			for k, v := range op.Meta {
				doc.Metadata[k] = v
			}
		}
	}

	if len(blocks) == 0 {
		blocks = []StudioBlock{
			{
				ID:       "blk-1",
				Type:     "paragraph",
				Children: []RichSpan{{Text: ""}},
				Spans:    []RichSpan{{Text: ""}},
			},
		}
	}

	richDoc, mdContent := studioBlocksToRichDocument(blocks)
	saveRes, err := store.Save(ctx, SaveRequest{
		ID:             docID,
		Title:          doc.Title,
		Mode:           ModeRichText,
		Content:        mdContent,
		RichContent:    richDoc,
		BaseRevision:   doc.Revision,
		ForceOverwrite: true,
		ActorID:        op.ActorID,
		Metadata:       doc.Metadata,
	})
	if err != nil {
		return Document{}, err
	}
	updated := saveRes.Document
	updated.Blocks = blocks
	updated.Version = updated.Revision
	return updated, nil
}

func (s *Server) handleDefinitions(w http.ResponseWriter, r *http.Request, defID string) {
	defs := DefaultDefinitions()
	if defID == "" {
		list := make([]EditorDefinitionManifest, 0, len(defs))
		for _, id := range []string{"article", "collaborative", "markdown"} {
			if d, ok := defs[id]; ok {
				list = append(list, d)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"definitions": list,
		})
		return
	}
	d, ok := defs[defID]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"ok":    false,
			"error": map[string]any{"code": "DEFINITION_NOT_FOUND", "message": fmt.Sprintf("definition %q not found", defID)},
		})
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleDocumentOps(w http.ResponseWriter, r *http.Request, docID string) {
	if s.authorizer != nil {
		if err := s.authorizer(r, "write", docID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": map[string]any{"code": "FORBIDDEN", "message": err.Error()}})
			return
		}
	}
	body, ok := s.readBoundedBody(w, r)
	if !ok {
		return
	}
	var envelope struct {
		Operation *BlockOperation `json:"operation"`
		BlockOperation
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]any{"code": "INVALID_JSON", "message": err.Error()}})
		return
	}
	op := envelope.BlockOperation
	if envelope.Operation != nil {
		op = *envelope.Operation
	}
	updated, err := ApplyBlockOperation(r.Context(), s.store, docID, op)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]any{"code": "OP_FAILED", "message": err.Error()}})
		return
	}
	w.Header().Set("ETag", updated.ETag)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"document": updated,
		"version":  updated.Version,
	})
}
