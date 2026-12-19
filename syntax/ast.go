package syntax

// Attribute kinds for variables.
const (
	AttrNone  = 0
	AttrConst = 1
	AttrClose = 2
)

// LocalVar describes a local variable (or parameter) of a function.
type LocalVar struct {
	Name        string
	Slot        int  // slot index in the function frame
	Captured    bool // used as an upvalue by a nested function
	Attrib      int
	VarargTable bool // named vararg table parameter
	// IntSlot, when > 0, means the variable is the counter of an integer
	// numeric for loop kept unboxed in the frame's ints[IntSlot-1] (set by
	// the compiler).
	IntSlot int
}

// Scope lists the local variables active at some point of a function, in
// declaration order (used by debug.getlocal).
type Scope struct {
	Vars []*LocalVar
}

// UpvalDesc describes how a function obtains an upvalue when its closure
// is created.
type UpvalDesc struct {
	Name      string
	FromLocal bool // true: enclosing function's local slot; false: enclosing upvalue
	Index     int  // slot (FromLocal) or upvalue index in the enclosing function
	Var       *LocalVar
}

// FuncProto is a parsed function.
type FuncProto struct {
	Name      string
	Source    string // chunk name
	Line      int
	LastLine  int
	Params    []*LocalVar
	IsVararg  bool
	VarargVar *LocalVar // named vararg table, if any
	NumSlots  int
	Upvals    []UpvalDesc
	Body      *Block
	IsMain    bool
	Lines     []int  // lines with statements (for debug.getinfo activelines)
	EndScope  *Scope // active locals at the end of the body
}

// Block is a sequence of statements.
type Block struct {
	Stats    []Stmt
	Lines    []int          // line of each statement
	Scopes   []*Scope       // active locals before each statement
	Labels   map[string]int // label name -> index of the statement following it
	HasClose bool           // block declares to-be-closed variables
	SlotFrom int            // slots used by the block's locals: [SlotFrom, SlotTo)
	SlotTo   int
}

// Expr is an expression node.
type Expr interface{ exprNode() }

// Stmt is a statement node.
type Stmt interface{ stmtNode() }

type (
	NilExpr    struct{}
	TrueExpr   struct{}
	FalseExpr  struct{}
	VarargExpr struct{ Line int }
	IntExpr    struct{ V int64 }
	FloatExpr  struct{ V float64 }
	StringExpr struct{ V string }

	// LocalExpr refers to a local variable of the current function.
	LocalExpr struct {
		Var *LocalVar
	}
	// UpvalExpr refers to an upvalue of the current function.
	UpvalExpr struct {
		Index int
		Name  string
		Const bool
	}
	// GlobalExpr is a free name, resolved as Env[Name].
	GlobalExpr struct {
		Env  Expr // LocalExpr or UpvalExpr for _ENV
		Name string
		Line int
	}
	IndexExpr struct {
		Obj  Expr
		Key  Expr
		Line int
	}
	CallExpr struct {
		Fn    Expr
		Args  []Expr
		Line  int
		Scope *Scope
	}
	MethodCallExpr struct {
		Obj   Expr
		Name  string
		Args  []Expr
		Line  int
		Scope *Scope
	}
	FunctionExpr struct {
		Proto *FuncProto
	}
	BinOpExpr struct {
		Op   int
		L, R Expr
		Line int
	}
	UnOpExpr struct {
		Op   int
		X    Expr
		Line int
	}
	AndExpr   struct{ L, R Expr }
	OrExpr    struct{ L, R Expr }
	ParenExpr struct {
		X Expr
	}
	TableExpr struct {
		Fields []TableField
		Line   int
	}
)

// TableField is one field of a table constructor. Key is nil for
// positional fields.
type TableField struct {
	Key Expr
	Val Expr
}

func (*NilExpr) exprNode()        {}
func (*TrueExpr) exprNode()       {}
func (*FalseExpr) exprNode()      {}
func (*VarargExpr) exprNode()     {}
func (*IntExpr) exprNode()        {}
func (*FloatExpr) exprNode()      {}
func (*StringExpr) exprNode()     {}
func (*LocalExpr) exprNode()      {}
func (*UpvalExpr) exprNode()      {}
func (*GlobalExpr) exprNode()     {}
func (*IndexExpr) exprNode()      {}
func (*CallExpr) exprNode()       {}
func (*MethodCallExpr) exprNode() {}
func (*FunctionExpr) exprNode()   {}
func (*BinOpExpr) exprNode()      {}
func (*UnOpExpr) exprNode()       {}
func (*AndExpr) exprNode()        {}
func (*OrExpr) exprNode()         {}
func (*ParenExpr) exprNode()      {}
func (*TableExpr) exprNode()      {}

// Binary operators.
const (
	OpAdd = iota
	OpSub
	OpMul
	OpMod
	OpPow
	OpDiv
	OpIDiv
	OpBAnd
	OpBOr
	OpBXor
	OpShl
	OpShr
	OpConcat
	OpEq
	OpNe
	OpLt
	OpLe
	OpGt
	OpGe
)

// Unary operators.
const (
	OpNeg = iota
	OpNot
	OpLen
	OpBNot
)

type (
	AssignStmt struct {
		Targets  []Expr
		Values   []Expr
		Line     int
		FuncStat bool // 'function name() ... end' statement
	}
	CallStmt struct {
		Call Expr // CallExpr or MethodCallExpr
		Line int
	}
	DoStmt struct {
		Body *Block
	}
	WhileStmt struct {
		Cond     Expr
		Body     *Block
		Line     int
		CondLine int
	}
	RepeatStmt struct {
		Body     *Block
		Cond     Expr
		Line     int
		CondLine int
	}
	IfStmt struct {
		Conds     []Expr
		CondLines []int
		Blocks    []*Block
		Else      *Block
		Line      int
	}
	NumForStmt struct {
		Var                *LocalVar
		Start, Limit, Step Expr
		Body               *Block
		Line               int
	}
	GenForStmt struct {
		State []*LocalVar // hidden "(for state)" variables: iterator, state, closing
		Vars  []*LocalVar
		Exprs []Expr
		Body  *Block
		Line  int
	}
	LocalStmt struct {
		Vars   []*LocalVar
		Values []Expr
		Line   int
		Scope  *Scope // scope after the declaration (for to-be-closed variables)
	}
	// LocalFuncStmt declares a local function; the variable is in scope in
	// the function body.
	LocalFuncStmt struct {
		Var  *LocalVar
		Func *FunctionExpr
		Line int
	}
	// GlobalStmt is a global declaration with initialization.
	GlobalStmt struct {
		Targets []*GlobalExpr
		Values  []Expr
		Line    int
	}
	ReturnStmt struct {
		Values []Expr
		Line   int
		Scope  *Scope
	}
	BreakStmt struct{ Line int }
	GotoStmt  struct {
		Label string
		Line  int
	}
	LabelStmt struct {
		Name string
	}
)

func (*AssignStmt) stmtNode()    {}
func (*CallStmt) stmtNode()      {}
func (*DoStmt) stmtNode()        {}
func (*WhileStmt) stmtNode()     {}
func (*RepeatStmt) stmtNode()    {}
func (*IfStmt) stmtNode()        {}
func (*NumForStmt) stmtNode()    {}
func (*GenForStmt) stmtNode()    {}
func (*LocalStmt) stmtNode()     {}
func (*LocalFuncStmt) stmtNode() {}
func (*GlobalStmt) stmtNode()    {}
func (*ReturnStmt) stmtNode()    {}
func (*BreakStmt) stmtNode()     {}
func (*GotoStmt) stmtNode()      {}
func (*LabelStmt) stmtNode()     {}
