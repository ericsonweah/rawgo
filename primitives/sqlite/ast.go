package sqlite

// Statement is a parsed SQL AST statement node.
type Statement interface {
	stmtNode()
}

// IndexedColumn describes an indexed column or expression and its sort direction.
type IndexedColumn struct {
	Name      string
	Expr      Expr
	RawExpr   string
	Collation string
	Desc      bool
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
	Name            string
	TypeName        string
	Collation       string
	PrimaryKey      bool
	PKDesc          bool
	AutoIncrement   bool
	NotNull         bool
	Unique          bool
	HasDefault      bool
	DefaultExpr     Expr
	DefaultRaw      string
	References      *ForeignKeyRef
	CheckExpr       Expr
	IsGenerated     bool
	GeneratedStored bool
	GeneratedExpr   Expr
	GeneratedRaw    string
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
	Temp         bool
	IfNotExists  bool
	WithoutRowID bool
	Strict       bool
	Schema       string
	Name         string
	Columns      []ColumnDef
	Constraints  []TableConstraint
	RawSQL       string
}

func (*CreateTableStmt) stmtNode() {}

type DropTableStmt struct {
	IfExists bool
	Schema   string
	Name     string
}

func (*DropTableStmt) stmtNode() {}

type CreateIndexStmt struct {
	Unique      bool
	IfNotExists bool
	Schema      string
	Name        string
	Table       string
	Columns     []IndexedColumn
	Where       Expr
	RawSQL      string
}

func (*CreateIndexStmt) stmtNode() {}

type DropIndexStmt struct {
	IfExists bool
	Schema   string
	Name     string
}

func (*DropIndexStmt) stmtNode() {}

type CreateViewStmt struct {
	Temp        bool
	IfNotExists bool
	Schema      string
	Name        string
	Columns     []string
	Select      *SelectStmt
	RawSQL      string
}

func (*CreateViewStmt) stmtNode() {}

type DropViewStmt struct {
	IfExists bool
	Schema   string
	Name     string
}

func (*DropViewStmt) stmtNode() {}

type CreateIncrementalViewStmt struct {
	IfNotExists bool
	Schema      string
	Name        string
	Select      *SelectStmt
	QuerySQL    string
}

func (*CreateIncrementalViewStmt) stmtNode() {}

type DropIncrementalViewStmt struct {
	IfExists bool
	Schema   string
	Name     string
}

func (*DropIncrementalViewStmt) stmtNode() {}

type TriggerTiming uint8

const (
	TriggerBefore TriggerTiming = iota + 1
	TriggerAfter
	TriggerInsteadOf
)

type TriggerEvent uint8

const (
	TriggerInsert TriggerEvent = iota + 1
	TriggerUpdate
	TriggerDelete
)

type CreateTriggerStmt struct {
	Temp        bool
	IfNotExists bool
	Schema      string
	Name        string
	Timing      TriggerTiming
	Event       TriggerEvent
	UpdateCols  []string
	Table       string
	ForEachRow  bool
	When        Expr
	Body        []Statement
	RawSQL      string
}

func (*CreateTriggerStmt) stmtNode() {}

type DropTriggerStmt struct {
	IfExists bool
	Schema   string
	Name     string
}

func (*DropTriggerStmt) stmtNode() {}

type VirtualColumnDef struct {
	Name      string
	Unindexed bool
	IsAux     bool
}

type CreateVirtualTableStmt struct {
	IfNotExists bool
	Schema      string
	Name        string
	Module      string
	Columns     []VirtualColumnDef
	Tokenizer   string
	RawSQL      string
}

func (*CreateVirtualTableStmt) stmtNode() {}

type AttachStmt struct {
	Expr       Expr
	SchemaName string
}

func (*AttachStmt) stmtNode() {}

type DetachStmt struct {
	SchemaName string
}

func (*DetachStmt) stmtNode() {}

type ConflictAction uint8

const (
	ConflictNone ConflictAction = iota
	ConflictIgnore
	ConflictReplace
	ConflictOmit
	ConflictAbort
)

type Assignment struct {
	Column string
	Expr   Expr
}

type UpsertClause struct {
	TargetCols  []string
	TargetExprs []IndexedColumn
	TargetWhere Expr
	DoNothing   bool
	Assignments []Assignment
	Where       Expr
}

type InsertStmt struct {
	OrAction      ConflictAction
	Schema        string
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
	Star       bool
	SchemaStar string
	TableStar  string
	Expr       Expr
	Alias      string
	RawLabel   string
}

type PivotAggItem struct {
	Func  *FuncCallExpr
	Alias string
}

type PivotValueItem struct {
	Value Expr
	Label string
}

type PivotClause struct {
	Aggregates []PivotAggItem
	PivotCol   string
	InValues   []PivotValueItem
}

type UnpivotInItem struct {
	ColName string
	Label   string
}

type UnpivotClause struct {
	IncludeNulls bool
	ValueCol     string
	NameCol      string
	InCols       []UnpivotInItem
}

type TableRef struct {
	Schema        string
	Name          string
	Alias         string
	ColumnAliases []string
	IndexedBy     string
	NotIndexed    bool
	Subquery      *SelectStmt
	Lateral       bool
	IsTableFunc   bool
	TableFuncArgs []Expr
	Source        *TableRef
	Pivot         *PivotClause
	Unpivot       *UnpivotClause
}

func (r TableRef) HasPivotOrUnpivot() bool {
	return r.Pivot != nil || r.Unpivot != nil
}

type JoinType uint8

const (
	JoinInner JoinType = iota
	JoinLeft
	JoinCross
	JoinAsof
	JoinLeftAsof
)

type JoinClause struct {
	Type        JoinType
	PinnedOrder bool
	Right       TableRef
	On          Expr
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
	With            *WithClause
	Distinct        bool
	JoinOrderFixed  bool
	Items           []SelectItem
	ValuesRows      [][]Expr
	From            *TableRef
	Joins           []JoinClause
	Where           Expr
	GroupBy         []Expr
	GroupingSets    [][]Expr
	HasGroupingSets bool
	Having          Expr
	NamedWindows    []NamedWindowDef
	Qualify         Expr
	Compounds       []CompoundBranch
	OrderBy         []OrderByItem
	Limit           Expr
	Offset          Expr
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
	Schema         string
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
	With        *WithClause
	Schema      string
	Table       string
	Alias       string
	IndexedBy   string
	NotIndexed  bool
	Assignments []Assignment
	From        *TableRef
	Joins       []JoinClause
	Where       Expr
	Returning   []SelectItem
}

func (*UpdateStmt) stmtNode() {}

type DeleteStmt struct {
	Schema     string
	Table      string
	Alias      string
	IndexedBy  string
	NotIndexed bool
	Where      Expr
	Returning  []SelectItem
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
	Schema   string
	Name     string
	Arg      string
	HasValue bool
	Value    Expr
}

func (*PragmaStmt) stmtNode() {}

type ExplainStmt struct {
	QueryPlan bool
	Stmt      Statement
}

func (*ExplainStmt) stmtNode() {}

type AnalyzeStmt struct {
	Schema string
	Target string
}

func (*AnalyzeStmt) stmtNode() {}

type VacuumStmt struct {
	Schema   string
	IntoExpr Expr
}

func (*VacuumStmt) stmtNode() {}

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
	Schema string
	Table  string
	Name   string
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
	OpJSONExtractJson
	OpJSONExtractSql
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

// RowValueExpr represents a multi-column SQLite row-value tuple `(e1, e2, ...)`.
type RowValueExpr struct {
	Elems []Expr
}

func (*RowValueExpr) exprNode() {}

type LikeExpr struct {
	Expr    Expr
	Pattern Expr
	Escape  Expr
	Not     bool
}

func (*LikeExpr) exprNode() {}

type MatchExpr struct {
	Expr    Expr
	Pattern Expr
	Not     bool
}

func (*MatchExpr) exprNode() {}

type RaiseKind uint8

const (
	RaiseIgnore RaiseKind = iota + 1
	RaiseRollback
	RaiseAbort
	RaiseFail
)

type RaiseExpr struct {
	Kind    RaiseKind
	Message Expr
}

func (*RaiseExpr) exprNode() {}

type FuncCallExpr struct {
	Name        string
	Star        bool
	Distinct    bool
	Args        []Expr
	WithinGroup []OrderByItem
	Filter      Expr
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

type FrameExclude uint8

const (
	ExcludeNoOthers FrameExclude = iota
	ExcludeCurrentRow
	ExcludeGroup
	ExcludeTies
)

type FrameBound struct {
	Kind   FrameBoundKind
	Offset Expr
}

type FrameSpec struct {
	Mode    FrameMode
	Start   FrameBound
	End     FrameBound
	Exclude FrameExclude
}

type WindowSpec struct {
	BaseName    string
	HasParens   bool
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

type MergeMatchKind uint8

const (
	MergeWhenMatched MergeMatchKind = iota + 1
	MergeWhenNotMatchedByTarget
	MergeWhenNotMatchedBySource
)

type MergeActionKind uint8

const (
	MergeActionUpdate MergeActionKind = iota + 1
	MergeActionDelete
	MergeActionInsert
	MergeActionDoNothing
)

type MergeWhenClause struct {
	MatchKind     MergeMatchKind
	AndCond       Expr
	Action        MergeActionKind
	Assignments   []Assignment // UPDATE SET ...
	InsertColumns []string     // INSERT (cols...)
	InsertValues  []Expr       // VALUES (exprs...)
	DefaultValues bool         // INSERT DEFAULT VALUES
}

type MergeStmt struct {
	With              *WithClause
	Schema            string
	Table             string
	Alias             string
	Using             TableRef
	UsingColumnRename []string
	On                Expr
	WhenClauses       []MergeWhenClause
	Returning         []SelectItem
}

func (*MergeStmt) stmtNode() {}
