package search

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
)

type cliSelfTestReport struct {
	OK                 bool   `json:"ok"`
	Primitive          string `json:"primitive"`
	Version            string `json:"version"`
	IndexedDocs        int    `json:"indexed_docs"`
	BM25Hits           int    `json:"bm25_hits"`
	BMWTopHit          string `json:"bmw_top_hit"`
	FuzzyHits          int    `json:"fuzzy_hits"`
	AutocompleteHits   int    `json:"autocomplete_hits"`
	RoaringMatchedDocs int    `json:"roaring_matched_docs"`
	Error              string `json:"error,omitempty"`
}

// RunCLI executes the standalone rawgo-search command-line tool without booting any web runtime.
// Exit codes: 0 = success, 1 = runtime/self-test failure, 2 = invalid CLI arguments.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-search: %v\n", err)
		return 1
	}

	if len(args) == 0 {
		printSearchUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		printSearchUsage(stdout)
		return 0
	case "version":
		fs := flag.NewFlagSet("version", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(map[string]any{
				"ok":        true,
				"primitive": "search",
				"version":   Version,
			})
		} else {
			fmt.Fprintf(stdout, "rawgo-search %s\n", Version)
		}
		return 0
	case "self-test":
		fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "emit structured JSON report")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		rep, err := runSearchSelfTest(ctx)
		if err != nil {
			rep.OK = false
			rep.Error = err.Error()
			if *asJSON {
				_ = json.NewEncoder(stdout).Encode(rep)
			} else {
				fmt.Fprintf(stderr, "rawgo-search self-test failed: %v\n", err)
			}
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(rep)
		} else {
			fmt.Fprintf(stdout, "rawgo-search %s self-test ok (docs=%d bm25=%d bmw_top=%s fuzzy=%d roaring=%d)\n",
				rep.Version, rep.IndexedDocs, rep.BM25Hits, rep.BMWTopHit, rep.FuzzyHits, rep.RoaringMatchedDocs)
		}
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-search: unknown subcommand %q\n", args[0])
		printSearchUsage(stderr)
		return 2
	}
}

func printSearchUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-search <command> [flags]")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  self-test [--json]   Verify Engine BM25F, Block-Max WAND, Fuzzy, Autocomplete, and Roaring facets")
	fmt.Fprintln(w, "  version   [--json]   Print module semantic version")
	fmt.Fprintln(w, "  help                 Show this help text")
}

func runSearchSelfTest(ctx context.Context) (cliSelfTestReport, error) {
	rep := cliSelfTestReport{
		Primitive: "search",
		Version:   Version,
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}

	docs := []Document{
		{
			ID:     "doc-passkey",
			Fields: map[string]string{"title": "WebAuthn Passkey Authentication", "body": "hardware backed fido2 login"},
			Facets: map[string][]string{"domain": {"security"}, "tier": {"ga"}},
		},
		{
			ID:     "doc-raft",
			Fields: map[string]string{"title": "Distributed Raft Consensus", "body": "linearizable quorum log replication"},
			Facets: map[string][]string{"domain": {"distributed"}, "tier": {"ga"}},
		},
		{
			ID:     "doc-roaring",
			Fields: map[string]string{"title": "Roaring Bitmap Facet Index", "body": "compressed roaring bitset analytics"},
			Facets: map[string][]string{"domain": {"search"}, "tier": {"ga"}},
		},
	}

	eng := NewEngine(Options{DefaultHighlightFields: []string{"title"}})
	defer eng.Close()
	if err := eng.BatchIndex(ctx, docs); err != nil {
		return rep, fmt.Errorf("batch index: %w", err)
	}
	rep.IndexedDocs = eng.Stats().Documents

	// 1. BM25F + Rarest-first OccurMust search
	bm25Res, err := eng.Search(ctx, SearchRequest{
		Query:  "+fido2 +passkey",
		Facets: []FacetRequest{{Field: "domain"}},
	})
	if err != nil {
		return rep, fmt.Errorf("bm25 search: %w", err)
	}
	if bm25Res.Total != 1 || bm25Res.Hits[0].ID != "doc-passkey" {
		return rep, fmt.Errorf("unexpected bm25 result: %+v", bm25Res)
	}
	rep.BM25Hits = bm25Res.Total

	// 2. Block-Max WAND top-k search
	bmw := BuildBlockMaxWANDIndex(docs, 1.2, 0.75)
	bmwHits, _ := bmw.SearchTopK("raft consensus quorum", 2)
	if len(bmwHits) == 0 || bmwHits[0].ID != "doc-raft" {
		return rep, fmt.Errorf("unexpected block-max wand hits: %+v", bmwHits)
	}
	rep.BMWTopHit = bmwHits[0].ID

	// 3. Fuzzy BoundedLevenshtein search
	if d := BoundedLevenshtein("passkey", "paskey", 2); d != 1 {
		return rep, fmt.Errorf("expected BoundedLevenshtein == 1, got %d", d)
	}
	fuzzyRes, err := eng.Search(ctx, SearchRequest{Query: "paskey~1"})
	if err != nil || fuzzyRes.Total != 1 {
		return rep, fmt.Errorf("unexpected fuzzy search result: %+v (err=%v)", fuzzyRes, err)
	}
	rep.FuzzyHits = fuzzyRes.Total

	// 4. AutocompleteSuggester
	sug := NewAutocompleteSuggester(5)
	sug.Upsert("passkey authentication", 10.0)
	sug.Upsert("parquet columnar", 8.0)
	completions := sug.SuggestFuzzy("paskey", 3)
	if len(completions) == 0 || completions[0].Term != "passkey authentication" {
		return rep, fmt.Errorf("unexpected autocomplete completions: %+v", completions)
	}
	rep.AutocompleteHits = len(completions)

	// 5. RoaringFacetAccelerator
	acc := eng.BuildRoaringFacetAccelerator()
	matched, facets := acc.FilterDocs(
		[]string{"roar"},
		[]TermFilter{{Field: "tier", Values: []string{"ga"}}},
		nil,
	)
	if len(matched) != 1 || matched[0] != "doc-roaring" || len(facets["domain"]) != 1 {
		return rep, fmt.Errorf("unexpected roaring facet result: matched=%v facets=%+v", matched, facets)
	}
	rep.RoaringMatchedDocs = len(matched)
	rep.OK = true
	return rep, nil
}
