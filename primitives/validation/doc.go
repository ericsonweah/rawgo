// Package validation (rawgo-validator) provides a high-performance, zero-third-party-dependency
// validation engine for Go applications.
//
// It supports four complementary validation styles in a single cohesive package:
//  1. Fluent Value & Form Validation (*Validator): chainable field checks for HTTP forms,
//     CLI flags, and quick scalar checks.
//  2. Declarative Struct Tag Validation (*Engine): pre-compiled, reflection-cached validation
//     using `validate:"..."` tags, nested paths, `dive` collection traversal, cross-field
//     rules (`eqfield`, `required_if`, `required_without`, `excluded_with`), and cycle protection.
//  3. Immutable Compiled Schemas (*StructSchema[T] and *MapSchema): tag-free, reusable
//     type-safe struct schemas and dynamic map/PATCH schemas with group constraints
//     (RequireAtLeastOne, RequireExactlyOne, MutuallyExclusive, When).
//  4. Context-Aware & Domain Extension Rules: deterministic local rules run first; external
//     state-dependent rules (such as database uniqueness checks) execute via ContextRuleFunc
//     only after local constraints pass, propagating context.Context deadlines and cancellation.
//
// Zero-Value, Pointer, and Optional Semantics:
//   - By default, non-required rules (such as `email`, `min`, `uuid`, `oneof`) pass when a field
//     is empty/zero or a nil pointer (`optional` / `omitempty` semantics), allowing clean composition
//     with `required` or conditional rules (`required_if`, `required_without`).
//   - Adding `required` rejects Go zero values (empty strings, whitespace-only strings, 0 numbers,
//     false booleans, nil pointers, and empty slices/maps).
//   - Adding `nonnil` on a pointer requires the pointer itself to be non-nil while allowing the
//     dereferenced value to be a valid zero value (such as `0` or `false`).
package validation
