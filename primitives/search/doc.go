// Package search provides a 100% zero-third-party-dependency full-text search engine
// featuring Unicode tokenization, ASCII/diacritic folding, multi-language stopword filtering,
// deterministic English stemming, Okapi BM25F field-weighted ranking, boolean/phrase/prefix/fuzzy
// query parsing, categorical facet aggregations, XSS-safe `<mark>` snippet highlighting, and
// optional crash-safe WAL + atomic snapshot persistence.
//
// Importing this package starts zero background goroutines and opens zero files or network sockets.
package search
