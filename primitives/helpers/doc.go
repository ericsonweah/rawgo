// Package helpers provides RawGo's zero-dependency, high-performance collection
// of idiomatic Go utilities across strings and text formatting, overflow-safe
// mathematics and statistics, DST-safe calendar and business-day time handling,
// generic slices/maps and diffing, safe type conversions, URL/path builders,
// and panic-safe/context-aware control flow.
//
// Architectural guarantees:
//   - 100% Zero Third-Party Dependencies: Uses exclusively the Go standard library.
//   - Complete Standalone Independence: Never imports another RawGo primitive or MVC.
//   - Zero Global State or Hidden Goroutines: Importing this package starts no
//     background workers and mutates no global state.
package helpers
