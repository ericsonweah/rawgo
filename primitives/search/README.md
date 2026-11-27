# `github.com/ericsonweah/rawgo/primitives/search` (`v0.1.0`)

Zero-dependency full-text search engine with Unicode tokenization, Latin diacritic folding, multi-language stopword filtering (`en`, `es`, `fr`, `de`), deterministic Porter-style English stemming, Okapi **BM25F** field-weighted ranking, boolean/phrase/prefix/fuzzy query parsing, categorical facet aggregations, XSS-safe `<mark>` snippet highlighting, and crash-safe WAL + atomic snapshot persistence.

## Architectural Guarantees

- **100% Zero Third-Party Dependencies**: Built exclusively on the Go 1.27 standard library (`unicode`, `html`, `hash/crc32`, `encoding/binary`, `sync`). Zero sibling `github.com/ericsonweah/rawgo/primitives/*` imports and zero `golang.org/x/*` dependencies.
- **Inert Package Import**: Importing `github.com/ericsonweah/rawgo/primitives/search` or calling `search.NewMemory(...)` starts zero background goroutines and opens zero files or sockets.
- **Okapi BM25F Multi-Field Ranking**: Configurable `K1`, `B`, and per-field weights (`title=3.0`, `tags=2.0`, `summary=1.5`, `body=1.0` by default).
- **Rich Query Grammar (`ParseQuery`)**: Supports `+must`, `-must_not`, `"exact phrase"`, `prefix*`, bounded Levenshtein `term~1` / `term~2` (`MaxFuzzyDistance = 2`), and `field:term` / `field:"phrase"`.
- **XSS-Safe Highlighting**: `HighlightSnippet` escapes all document text via `html.EscapeString` before wrapping matched token spans in literal `<mark>` and `</mark>`.
- **Crash-Safe Durable Mode (`Open`)**: Acquires an exclusive directory lock (`LOCK`), appends CRC32-IEEE framed WAL records (`index.wal`), compacts via `.tmp` + `fsync` + `os.Rename` (`snapshot.json`), automatically repairs torn trailing writes at EOF, and fails closed (`ErrCorruptIndex`) on interior checksum corruption.

## Standalone Quick Start

```go
package main

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/search"
)

func main() {
	eng := search.NewMemory(search.Options{
		DefaultHighlightFields: []string{"title", "body"},
	})
	defer eng.Close()

	_ = eng.Index(context.Background(), search.Document{
		ID: "doc-1",
		Fields: map[string]string{
			"title": "Zero-Dependency WebAuthn Passkeys",
			"body":  "Hardware-backed FIDO2 CTAP2 passkey authentication in pure Go.",
		},
		Facets:  map[string][]string{"category": {"security"}},
		Numbers: map[string]float64{"priority": 1},
	})

	res, _ := eng.Search(context.Background(), search.SearchRequest{
		Query:  `+passkey "pure Go"`,
		Facets: []search.FacetRequest{{Field: "category"}},
	})
	fmt.Printf("Total=%d TopHit=%s Snippet=%s\n",
		res.Total, res.Hits[0].ID, res.Hits[0].Highlights["title"])
}
```

## Isolated Verification

```sh
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOTOOLCHAIN=local go test -fuzz=FuzzParseQueryAndHighlight -fuzztime=3s .
```


## v0.2.0 Capabilities

- **Ding–Suel Block-Max WAND (`BlockMaxWANDIndex`)**: 64-document block upper-bound dynamic pruning (`228.2 µs/op` on 8,000 docs) with 100% exact BM25 top-$K$ parity.
- **Robertson–Zaragoza Multi-Field `SearchBM25F`**: Per-field boost weights and independent field length normalizations $b_f$.
- **Typo-Tolerant Autocomplete (`AutocompleteSuggester`)**: $O(|\text{prefix}|)$ top-$K$ completion (`591.0 ns/op`, `1 alloc/op`) plus Damerau–Levenshtein $\le 1$ fuzzy suggestions.
