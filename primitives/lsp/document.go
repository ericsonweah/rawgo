package lsp

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// ErrDocumentNotOpen indicates an incremental operation referenced a document URI
// that has not been opened via textDocument/didOpen.
var ErrDocumentNotOpen = errors.New("lsp: document not open")

// Document represents an immutable point-in-time snapshot of an open editor buffer.
type Document struct {
	URI        DocumentURI
	LanguageID string
	Version    int
	Text       string
}

// DocumentStore manages open LSP documents and applies full or incremental UTF-16
// TextDocumentContentChangeEvent patches safely across goroutines.
type DocumentStore struct {
	mu   sync.RWMutex
	docs map[DocumentURI]Document
}

// NewDocumentStore creates an empty thread-safe DocumentStore.
func NewDocumentStore() *DocumentStore {
	return &DocumentStore{
		docs: make(map[DocumentURI]Document),
	}
}

// InferLanguageID infers a language identifier from a document URI or filename when
// the editor omits an explicit LanguageID.
func InferLanguageID(uri string) string {
	lower := strings.ToLower(uri)
	if q := strings.IndexByte(lower, '?'); q >= 0 {
		lower = lower[:q]
	}
	base := filepath.Base(lower)
	switch {
	case strings.HasSuffix(base, ".blade.html"),
		strings.HasSuffix(base, ".rawgo.html"),
		strings.HasSuffix(base, ".blade.tmpl"),
		strings.HasSuffix(base, ".raw.html"):
		return "blade"
	case strings.HasSuffix(base, ".tmpl"):
		return "tmpl"
	case strings.HasSuffix(base, ".html"), strings.HasSuffix(base, ".htm"):
		return "html"
	case strings.HasSuffix(base, ".go"):
		return "go"
	case base == ".env" || strings.HasPrefix(base, ".env."):
		return "dotenv"
	case strings.HasSuffix(base, ".json"):
		return "json"
	default:
		return "plaintext"
	}
}

// Open inserts or replaces a document in the store (`textDocument/didOpen`).
func (ds *DocumentStore) Open(item TextDocumentItem) Document {
	lang := strings.TrimSpace(item.LanguageID)
	if lang == "" {
		lang = InferLanguageID(item.URI)
	}
	doc := Document{
		URI:        item.URI,
		LanguageID: lang,
		Version:    item.Version,
		Text:       item.Text,
	}
	ds.mu.Lock()
	ds.docs[item.URI] = doc
	ds.mu.Unlock()
	return doc
}

// ApplyChanges applies a sequence of full or ranged UTF-16 changes to text in order.
func ApplyChanges(text string, changes []TextDocumentContentChangeEvent) (string, error) {
	cur := text
	for idx, ch := range changes {
		if ch.Range == nil {
			cur = ch.Text
			continue
		}
		start, end, err := RangeToByteOffsets(cur, *ch.Range)
		if err != nil {
			return "", fmt.Errorf("change[%d]: %w", idx, err)
		}
		cur = cur[:start] + ch.Text + cur[end:]
	}
	return cur, nil
}

// Change applies incremental or full content changes to an open document (`textDocument/didChange`).
func (ds *DocumentStore) Change(uri DocumentURI, version int, changes []TextDocumentContentChangeEvent) (Document, error) {
	ds.mu.Lock()
	defer ds.mu.Unlock()

	doc, ok := ds.docs[uri]
	if !ok {
		return Document{}, fmt.Errorf("%w: %s", ErrDocumentNotOpen, uri)
	}
	nextText, err := ApplyChanges(doc.Text, changes)
	if err != nil {
		return Document{}, err
	}
	doc.Text = nextText
	doc.Version = version
	ds.docs[uri] = doc
	return doc, nil
}

// Save updates an open document on `textDocument/didSave` when optionalText is provided.
func (ds *DocumentStore) Save(uri DocumentURI, optionalText *string) (Document, error) {
	ds.mu.Lock()
	defer ds.mu.Unlock()

	doc, ok := ds.docs[uri]
	if !ok {
		if optionalText == nil {
			return Document{}, fmt.Errorf("%w: %s", ErrDocumentNotOpen, uri)
		}
		doc = Document{
			URI:        uri,
			LanguageID: InferLanguageID(uri),
			Text:       *optionalText,
		}
		ds.docs[uri] = doc
		return doc, nil
	}
	if optionalText != nil {
		doc.Text = *optionalText
		ds.docs[uri] = doc
	}
	return doc, nil
}

// Close removes a document from the open store (`textDocument/didClose`).
func (ds *DocumentStore) Close(uri DocumentURI) bool {
	ds.mu.Lock()
	_, ok := ds.docs[uri]
	delete(ds.docs, uri)
	ds.mu.Unlock()
	return ok
}

// Get returns a snapshot of the open document for uri, if present.
func (ds *DocumentStore) Get(uri DocumentURI) (Document, bool) {
	ds.mu.RLock()
	doc, ok := ds.docs[uri]
	ds.mu.RUnlock()
	return doc, ok
}

// All returns snapshots of all currently open documents sorted deterministically by URI.
func (ds *DocumentStore) All() []Document {
	ds.mu.RLock()
	out := make([]Document, 0, len(ds.docs))
	for _, doc := range ds.docs {
		out = append(out, doc)
	}
	ds.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].URI < out[j].URI
	})
	return out
}
