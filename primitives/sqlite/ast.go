package sqlite

// Statement is a parsed SQL AST statement node.
type Statement interface {
	stmtNode()
}

// IndexedColumn describes an indexed or key column and its sort direction.
type IndexedColumn struct {
	Name string
	Desc bool
}

// ForeignKeyRef describes a REFERENCES target.
type ForeignKeyRef struct {
	Table    string
	Columns  []string
	OnDelete string
	OnUpdate string
}

// ColumnDef describes a column definition inside CREATE TABLE.
type ColumnDef struct {
	Name          string
	TypeName      string
	PrimaryKey    bool
	PKDesc        bool
	AutoIncrement bool
	NotNull       bool
	Unique        bool
	HasDefault    bool
	DefaultExpr   Expr
	DefaultRaw    string
	References    *ForeignKeyRef
	CheckExpr     Expr
}

type ConstraintKind uint8

const (
	ConstraintPrimaryKey ConstraintKind = iota + 1
	ConstraintUnique
	ConstraintForeignKey
	ConstraintCheck
)

// TableConstraint describes a table-level constraint in CREATE TABLE.
type TableConstraint struct {
	Name       string
	Kind       ConstraintKind
	Columns    []IndexedColumn
	LocalCols  []string
	ForeignKey *ForeignKeyRef
	CheckExpr  Expr
}

type CreateTableStmt struct {
	IfNotExists bool
	Name        string
	Columns     []ColumnDef
	Constraints []TableConstraint
	RawSQL      string
}

func (*CreateTableStmt) stmtNode() {}

type DropTableStmt struct {
	IfExists bool
	Name     string
}

func (*DropTableStmt) stmtNode() {}

type CreateIndexStmt struct {
	Unique      bool
	IfNotExists bool
	Name        string
	Table       string
	Columns     []IndexedColumn
	RawSQL      string
}

func (*CreateIndexStmt) stmtNode() {}

type DropIndexStmt struct {
	IfExists bool
	Name     string
}

func (*DropIndexStmt) stmtNode() {}

type ConflictAction uint8

const (
	ConflictNone ConflictAction = iota
	ConflictIgnore
	ConflictReplace
)

type Assignment struct {
	Column string
	Expr   Expr
}

type UpsertClause struct {
	TargetCols  []string
	DoNothing   bool
	Assignments []Assignment
	Where       Expr
}

type InsertStmt struct {
	OrAction      ConflictAction
	Table         string
	Alias         string
	Columns       []string
	Values        [][]Expr
	Select        *SelectStmt
	DefaultValues bool
	Upsert        *UpsertClause
	Returning     []SelectItem
}

func (*InsertStmt) stmtNode() {}

type SelectItem struct {
	Star      bool
	TableStar string
	Expr      Expr
	Alias     string
	RawLabel  string
}

type TableRef struct {
	Name     string
	Alias    string
	Subquery *SelectStmt
}

type JoinType uint8

const (
	JoinInner JoinType = iota
	JoinLeft
	JoinCross
)

type JoinClause struct {
	Type  JoinType
	Right TableRef
	On    Expr
}

type OrderByItem struct {
	Expr       Expr
	Desc       bool
	NullsFirst *bool
}

type WithClause struct {
	Recursive bool
	CTEs      []CTEDef
}

type CTEDef struct {
	Name    string
	Columns []string
	Select  *SelectStmt
}

type CompoundOp uint8

const (
	CompoundUnion CompoundOp = iota + 1
	CompoundUnionAll
	CompoundIntersect
	CompoundExcept
)

type CompoundBranch struct {
	Op   CompoundOp
	Core *SelectStmt
}

type NamedWindowDef struct {
	Name string
	Spec WindowSpec
}

type SelectStmt struct {
	With         *WithClause
	Distinct     bool
	Items        []SelectItem
	ValuesRows   [][]Expr
	From         *TableRef
	Joins        []JoinClause
	Where        Expr
	GroupBy      []Expr
	Having       Expr
	NamedWindows []NamedWindowDef
	Compounds    []CompoundBranch
	OrderBy      []OrderByItem
	Limit        Expr
	Offset       Expr
}

func (*SelectStmt) stmtNode() {}

type AlterAction uint8

const (
	AlterAddColumn AlterAction = iota + 1
	AlterRenameTable
	AlterRenameColumn
	AlterDropColumn
)

type AlterTableStmt struct {
	Table          string
	Action         AlterAction
	NewColumn      ColumnDef
	NewTableName   string
	OldColumnName  string
	NewColumnName  string
	DropColumnName string
}

func (*AlterTableStmt) stmtNode() {}

type UpdateStmt struct {
	Table       string
	Alias       string
	Assignments []Assignment
	Where       Expr
	Returning   []SelectItem
}

func (*UpdateStmt) stmtNode() {}

type DeleteStmt struct {
	Table     string
	Alias     string
	Where     Expr
	Returning []SelectItem
}

func (*DeleteStmt) stmtNode() {}

type BeginStmt struct {
	Mode string // "DEFERRED", "IMMEDIATE", "EXCLUSIVE"
}

func (*BeginStmt) stmtNode() {}

type CommitStmt struct{}

func (*CommitStmt) stmtNode() {}

type RollbackStmt struct {
	ToSavepoint string
}

func (*RollbackStmt) stmtNode() {}

type SavepointStmt struct {
	Name string
}

func (*SavepointStmt) stmtNode() {}

type ReleaseStmt struct {
	Name string
}

func (*ReleaseStmt) stmtNode() {}

type PragmaStmt struct {
	Name     string
	Arg      string
	HasValue bool
	Value    Expr
}

func (*PragmaStmt) stmtNode() {}

// ============================================================================
// Expressions
// ============================================================================

type Expr interface {
	exprNode()
}

type LiteralExpr struct {
	Val Value
	Raw string
}

func (*LiteralExpr) exprNode() {}

type PlaceholderExpr struct {
	Index int // 1-based parameter ordinal
	Name  string
}

func (*PlaceholderExpr) exprNode() {}

type IdentExpr struct {
	Table string
	Name  string
}

func (*IdentExpr) exprNode() {}

type UnaryOp uint8

const (
	OpNeg UnaryOp = iota + 1
	OpPos
	OpNot
)

type UnaryExpr struct {
	Op   UnaryOp
	Expr Expr
}

func (*UnaryExpr) exprNode() {}

type BinaryOp uint8

const (
	OpEq BinaryOp = iota + 1
	OpNeq
	OpLt
	OpLte
	OpGt
	OpGte
	OpAnd
	OpOr
	OpAdd
	OpSub
	OpMul
	OpDiv
	OpMod
	OpConcat
	OpIs
	OpIsNot
)

type BinaryExpr struct {
	Op    BinaryOp
	Left  Expr
	Right Expr
}

func (*BinaryExpr) exprNode() {}

type IsNullExpr struct {
	Expr Expr
	Not  bool
}

func (*IsNullExpr) exprNode() {}

type BetweenExpr struct {
	Expr Expr
	Low  Expr
	High Expr
	Not  bool
}

func (*BetweenExpr) exprNode() {}

type InExpr struct {
	Expr     Expr
	List     []Expr
	Subquery *SelectStmt
	Not      bool
}

func (*InExpr) exprNode() {}

type LikeExpr struct {
	Expr    Expr
	Pattern Expr
	Escape  Expr
	Not     bool
}

func (*LikeExpr) exprNode() {}

type FuncCallExpr struct {
	Name     string
	Star     bool
	Distinct bool
	Args     []Expr
	Filter   Expr
}

func (*FuncCallExpr) exprNode() {}

type FrameMode uint8

const (
	FrameRows FrameMode = iota + 1
	FrameRange
	FrameGroups
)

type FrameBoundKind uint8

const (
	BoundUnboundedPreceding FrameBoundKind = iota + 1
	BoundPreceding
	BoundCurrentRow
	BoundFollowing
	BoundUnboundedFollowing
)

type FrameBound struct {
	Kind   FrameBoundKind
	Offset Expr
}

type FrameSpec struct {
	Mode  FrameMode
	Start FrameBound
	End   FrameBound
}

type WindowSpec struct {
	BaseName    string
	PartitionBy []Expr
	OrderBy     []OrderByItem
	Frame       *FrameSpec
}

type WindowExpr struct {
	Func   *FuncCallExpr
	Filter Expr
	Spec   WindowSpec
}

func (*WindowExpr) exprNode() {}

type CaseWhen struct {
	Cond Expr
	Then Expr
}

type CaseExpr struct {
	Operand Expr
	Whens   []CaseWhen
	Else    Expr
}

func (*CaseExpr) exprNode() {}

type CastExpr struct {
	Expr     Expr
	TypeName string
}

func (*CastExpr) exprNode() {}

type SubqueryExpr struct {
	Select *SelectStmt
	Exists bool
	Not    bool
}

func (*SubqueryExpr) exprNode() {}
