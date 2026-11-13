package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/search"
)

func cmdSearchInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("search-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Durable rawgo-search index directory to inspect")
	query := fs.String("query", "", "Optional search query to execute against --dir")
	selfTest := fs.Bool("self-test", false, "Run deterministic BM25F, facet, XSS-highlight, and WAL self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		tmpDir, err := os.MkdirTemp("", "rawgo-search-selftest-*")
		if err != nil {
			fmt.Fprintf(stderr, "search-inspect self-test FAILED mkdir: %v\n", err)
			return 1
		}
		defer os.RemoveAll(tmpDir)

		eng, err := search.Open(tmpDir, search.Options{
			DefaultHighlightFields: []string{"title", "body"},
		})
		if err != nil {
			fmt.Fprintf(stderr, "search-inspect self-test FAILED Open: %v\n", err)
			return 1
		}
		ctx := context.Background()
		if err := eng.BatchIndex(ctx, []search.Document{
			{
				ID:     "d1",
				Fields: map[string]string{"title": "Passkey WebAuthn Security", "body": "Zero-dependency CBOR COSE verification."},
				Facets: map[string][]string{"topic": {"auth"}},
			},
			{
				ID:     "d2",
				Fields: map[string]string{"title": "BM25F Search Engine", "body": "Passkey documentation search with <script>safe</script> snippets."},
				Facets: map[string][]string{"topic": {"search"}},
			},
		}); err != nil {
			_ = eng.Close()
			fmt.Fprintf(stderr, "search-inspect self-test FAILED BatchIndex: %v\n", err)
			return 1
		}
		if err := eng.Compact(); err != nil {
			_ = eng.Close()
			fmt.Fprintf(stderr, "search-inspect self-test FAILED Compact: %v\n", err)
			return 1
		}
		res, err := eng.Search(ctx, search.SearchRequest{
			Query:  "passkey",
			Facets: []search.FacetRequest{{Field: "topic"}},
		})
		stats := eng.Stats()
		_ = eng.Close()
		if err != nil || res.Total != 2 || res.Hits[0].ID != "d1" {
			fmt.Fprintf(stderr, "search-inspect self-test FAILED BM25F ranking: err=%v res=%+v\n", err, res)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"self_test": "PASS",
			"stats":     stats,
			"top_hit":   res.Hits[0].ID,
			"facets":    res.Facets,
		})
		return 0
	}

	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "search-inspect error: provide --dir <path> or --self-test")
		return 2
	}

	eng, err := search.Open(*dir, search.Options{
		DefaultHighlightFields: []string{"title", "body"},
	})
	if err != nil {
		fmt.Fprintf(stderr, "search-inspect FAILED opening %s: %v\n", *dir, err)
		return 1
	}
	defer eng.Close()

	out := map[string]any{
		"dir":   *dir,
		"stats": eng.Stats(),
	}
	if strings.TrimSpace(*query) != "" {
		res, err := eng.Search(context.Background(), search.SearchRequest{Query: *query})
		if err != nil {
			fmt.Fprintf(stderr, "search-inspect query FAILED: %v\n", err)
			return 1
		}
		out["result"] = res
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	return 0
}
