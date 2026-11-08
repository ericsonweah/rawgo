package graphql

import "fmt"

// Location represents a 1-based line and column offset in a GraphQL source document.
type Location struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

// GraphQLError represents a specification-compliant GraphQL syntax, validation, or execution error.
type GraphQLError struct {
	Message    string         `json:"message"`
	Locations  []Location     `json:"locations,omitempty"`
	Path       []any          `json:"path,omitempty"`
	Extensions map[string]any `json:"extensions,omitempty"`
}

func (e GraphQLError) Error() string {
	if len(e.Locations) > 0 {
		return fmt.Sprintf("graphql: %s (line %d, column %d)", e.Message, e.Locations[0].Line, e.Locations[0].Column)
	}
	return "graphql: " + e.Message
}

// OperationType identifies a GraphQL operation kind.
type OperationType string

const (
	OperationQuery        OperationType = "query"
	OperationMutation     OperationType = "mutation"
	OperationSubscription OperationType = "subscription"
)

// Document is the root AST node of a parsed GraphQL query document.
type Document struct {
	Operations []*OperationDefinition
	Fragments  map[string]*FragmentDefinition
}

// OperationDefinition represents a query, mutation, or subscription operation.
type OperationDefinition struct {
	Operation           OperationType
	Name                string
	VariableDefinitions []*VariableDefinition
	Directives          []*Directive
	SelectionSet        []Selection
	Location            Location
}

// VariableDefinition represents an operation variable declaration (e.g., `$id: ID! = "1"`).
type VariableDefinition struct {
	Variable     string
	Type         TypeRef
	DefaultValue Value
	Location     Location
}

// TypeRef represents a GraphQL AST type reference (`NamedType`, `ListType`, or `NonNullType`).
type TypeRef struct {
	Named   string
	Elem    *TypeRef
	NonNull bool
}

func (t TypeRef) String() string {
	var base string
	if t.Elem != nil {
		base = "[" + t.Elem.String() + "]"
	} else {
		base = t.Named
	}
	if t.NonNull {
		return base + "!"
	}
	return base
}

// Directive represents an AST directive (e.g., `@include(if: $flag)` or `@skip(if: $flag)`).
type Directive struct {
	Name      string
	Arguments map[string]Value
	Location  Location
}

// Selection is implemented by Field, FragmentSpread, and InlineFragment AST nodes.
type Selection interface {
	isSelection()
}

// Field represents a selected field in a SelectionSet.
type Field struct {
	Alias        string
	Name         string
	Arguments    map[string]Value
	Directives   []*Directive
	SelectionSet []Selection
	Location     Location
}

func (*Field) isSelection() {}

// ResponseKey returns the field's Alias if non-empty, otherwise its Name.
func (f *Field) ResponseKey() string {
	if f.Alias != "" {
		return f.Alias
	}
	return f.Name
}

// FragmentSpread represents `...FragmentName` inside a SelectionSet.
type FragmentSpread struct {
	Name       string
	Directives []*Directive
	Location   Location
}

func (*FragmentSpread) isSelection() {}

// InlineFragment represents `... on TypeName { ... }` or `... @dir { ... }` inside a SelectionSet.
type InlineFragment struct {
	TypeCondition string
	Directives    []*Directive
	SelectionSet  []Selection
	Location      Location
}

func (*InlineFragment) isSelection() {}

// FragmentDefinition represents `fragment Name on TypeName { ... }`.
type FragmentDefinition struct {
	Name          string
	TypeCondition string
	Directives    []*Directive
	SelectionSet  []Selection
	Location      Location
}

// ValueKind identifies the kind of an AST Value literal.
type ValueKind int

const (
	ValueVariable ValueKind = iota
	ValueInt
	ValueFloat
	ValueString
	ValueBoolean
	ValueNull
	ValueEnum
	ValueList
	ValueObject
)

// Value represents a literal or variable value in a GraphQL AST.
type Value struct {
	Kind     ValueKind
	Raw      string
	Bool     bool
	List     []Value
	Object   map[string]Value
	Location Location
}
