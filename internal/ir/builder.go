package ir

import (
	"fmt"

	"github.com/cafecito-games/luascript/internal/ops"
)

type Name string

type RegData struct {
	IsCell     bool
	IsConstant bool
	IsLocal    bool // the register holds a named local variable
	IsFixed    bool // no write follows a point where its value is seen (see markFixed)
}

const regHasUpvalue uint = 1

type CodeBuilder struct {
	chunkName    string
	registers    []RegData
	context      lexicalContext
	parent       *CodeBuilder
	upvalues     []Register
	upvalueDests []Register
	upnames      []string
	code         []Instruction
	lines        []int
	labels       []bool
	constantPool *ConstantPool
}

func NewCodeBuilder(chunkName string, constantPool *ConstantPool) *CodeBuilder {
	return &CodeBuilder{
		chunkName:    chunkName,
		context:      newLexicalContext(),
		constantPool: constantPool,
	}
}

func (c *CodeBuilder) NewChild(chunkName string) *CodeBuilder {
	return &CodeBuilder{
		chunkName:    chunkName,
		context:      newLexicalContext(),
		constantPool: c.constantPool,
		parent:       c,
	}
}

func (c *CodeBuilder) Dump() {
	fmt.Println("--context")
	c.context.dump()
	fmt.Println("--constants")
	for i, k := range c.constantPool.Constants() {
		fmt.Printf("k%d: %s\n", i, k)
	}
	fmt.Println("--code")
	for _, instr := range c.code {
		fmt.Println(instr)
	}
}

func (c *CodeBuilder) DeclareUniqueGotoLabel(name Name, line int) (Label, error) {
	existing, ok := c.context.getLabelWithDepth(name)
	if ok && (existing.scopeDepth == c.context.currentDepth() || c.labels[existing.Label]) {
		if existing.line > 0 {
			return 0, fmt.Errorf("label '%s' already defined at line %d", name, existing.line)
		}
		return 0, fmt.Errorf("label '%s' already defined", name)
	}
	return c.DeclareGotoLabel(name, line), nil
}

func (c *CodeBuilder) DeclareGotoLabelNoLine(name Name) Label {
	return c.DeclareGotoLabel(name, 0)
}

func (c *CodeBuilder) DeclareGotoLabel(name Name, line int) Label {
	lbl := c.GetNewLabel()
	c.context.addLabel(name, lbl, line)
	return lbl
}

func (c *CodeBuilder) getGotoLabel(name Name) (Label, int, bool) {
	return c.context.getLabel(name)
}

func (c *CodeBuilder) EmitGotoLabel(name Name) error {
	label, line, ok := c.getGotoLabel(name)
	if !ok {
		return fmt.Errorf("cannot emit undeclared label '%s'", name)
	}
	if c.labels[label] {
		return fmt.Errorf("label '%s' used twice", name)
	}
	return c.EmitLabel(label, line)
}

func (c *CodeBuilder) GetNewLabel() Label {
	lbl := Label(len(c.labels))
	c.labels = append(c.labels, false)
	return lbl
}

func (c *CodeBuilder) EmitLabel(lbl Label, line int) error {
	if c.labels[lbl] {
		return fmt.Errorf("label '%s' emitted twice", lbl)
	}
	c.labels[lbl] = true
	c.Emit(DeclareLabel{Label: lbl}, line)
	return nil
}

func (c *CodeBuilder) EmitLabelNoLine(lbl Label) error {
	return c.EmitLabel(lbl, 0)
}

func (c *CodeBuilder) GetRegister(name Name) (Register, bool) {
	reg, result := c.getRegister(name, 0)
	return reg, result == regFound
}

// GetLocalRegister looks up name in the current function's lexical context
// without capturing from enclosing functions.
func (c *CodeBuilder) GetLocalRegister(name Name) (Register, bool) {
	reg, result := c.context.getRegister(name, 0)
	return reg, result == regFound
}

func (c *CodeBuilder) getRegister(name Name, tags uint) (Register, regLookupResult) {
	reg, result := c.context.getRegister(name, tags)
	if result != regNotFound || c.parent == nil {
		return reg, result
	}
	reg, result = c.parent.getRegister(name, regHasUpvalue)
	if result == regFound {
		isConstant := c.parent.IsConstantReg(reg)
		c.parent.registers[reg].IsCell = true
		c.upvalues = append(c.upvalues, reg)
		c.upnames = append(c.upnames, string(name))
		reg = c.GetFreeRegister()
		c.upvalueDests = append(c.upvalueDests, reg)
		c.registers[reg].IsCell = true
		c.registers[reg].IsConstant = isConstant
		c.context.addToRoot(name, reg)
	}
	return reg, result
}

func (c *CodeBuilder) GetFreeRegister() Register {
	reg := Register(len(c.registers))
	c.registers = append(c.registers, RegData{})
	return reg
}

func (c *CodeBuilder) PushContext() {
	c.context.pushNew()
}

func (c *CodeBuilder) PopContext() {
	prevHeight, oldHeight, clearedRegs := c.context.pop()
	if prevHeight < oldHeight {
		c.EmitNoLine(TruncateCloseStack{Height: prevHeight})
	}
	for _, reg := range clearedRegs {
		c.EmitNoLine(ClearReg{Dst: reg})
	}
}

// PoppingEmits reports whether popping the n innermost contexts would emit
// instructions: closing the to-be-closed variables declared in them, or
// clearing the registers of their locals that closures capture.
func (c *CodeBuilder) PoppingEmits(n int) bool {
	if n <= 0 {
		return false
	}
	firstPopped := len(c.context.scopes) - n
	baseHeight := 0
	if firstPopped > 0 {
		baseHeight = c.context.scopes[firstPopped-1].height
	}
	if c.context.getHeight() > baseHeight {
		return true
	}
	if c.context.capturedCount == 0 {
		return false
	}
	localStart := c.context.scopes[firstPopped].localStart
	for i := localStart; i < len(c.context.localEntries); i++ {
		if c.context.localEntries[i].tags&regHasUpvalue != 0 {
			return true
		}
	}
	return false
}

// PushCloseAction emits a PushCloseStack instruction and updates the current
// lexical context accordingly
func (c *CodeBuilder) PushCloseAction(reg Register) {
	c.context.addHeight(1)
	c.EmitNoLine(PushCloseStack{Src: reg})
}

// HasPendingCloseActions returns true if there are close actions in the current
// context.  In this case tail calls are disabled in order to allow the close
// actions to take place after the call.
func (c *CodeBuilder) HasPendingCloseActions() bool {
	return c.context.getHeight() > 0
}

func (c *CodeBuilder) EmitJump(lblName Name, line int) bool {
	target, ok := c.context.getLabelWithDepth(lblName)
	if !ok {
		return false
	}
	// Clear captured locals whose scopes this jump exits so markFixed sees
	// their lifetimes end along back-edges (e.g. backward goto loops) and
	// PropagateCopies invalidates copies across the jump. LowerCells drops
	// ClearReg for cells once those passes finish.
	if c.context.capturedCount > 0 && target.scopeDepth+1 < len(c.context.scopes) {
		start := c.context.scopes[target.scopeDepth+1].localStart
		for _, reg := range c.context.capturedRegsInRange(start, len(c.context.localEntries)) {
			c.EmitNoLine(ClearReg{Dst: reg})
		}
	}
	targetHeight := c.context.scopes[target.scopeDepth].height
	if targetHeight < c.context.getHeight() {
		c.EmitNoLine(TruncateCloseStack{Height: targetHeight})
	}
	c.Emit(Jump{Label: target.Label}, line)
	return true
}

func (c *CodeBuilder) DeclareLocal(name Name, reg Register) {
	c.registers[reg].IsLocal = true
	c.context.addToTop(name, reg)
}

// DeclareGlobal records an explicit global variable declaration in the current scope
func (c *CodeBuilder) DeclareGlobal(name Name, declType GlobalDeclType) {
	c.context.declareGlobal(name, declType)
}

// SetGlobalWildcard records a wildcard global declaration (global * or global<const> *)
// in the current scope
func (c *CodeBuilder) SetGlobalWildcard(declType GlobalDeclType) {
	c.context.setGlobalWildcard(declType)
}

// GetGlobalDeclType returns the declaration type for a global variable.
// Per Lua 5.5 §3.3.7, any explicit global declaration in scope (inner or outer
// function) takes precedence over wildcard declarations; otherwise the
// innermost wildcard declaration applies.
func (c *CodeBuilder) GetGlobalDeclType(name Name) GlobalDeclType {
	hasAnyGlobalDecls := false
	for curr := c; curr != nil; curr = curr.parent {
		declType, found, hasAny := curr.context.getExplicitGlobalDecl(name)
		if found {
			return declType
		}
		if hasAny {
			hasAnyGlobalDecls = true
		}
	}
	for curr := c; curr != nil; curr = curr.parent {
		if wildcard := curr.context.getWildcardGlobalDecl(); wildcard != NoDeclaredGlobal {
			return wildcard
		}
	}
	if hasAnyGlobalDecls {
		return NoDeclaredGlobal
	}
	return MutableGlobal | LegacyGlobal
}

func (c *CodeBuilder) MarkConstantReg(reg Register) {
	c.registers[reg].IsConstant = true
}

func (c *CodeBuilder) IsConstantReg(reg Register) bool {
	return c.registers[reg].IsConstant
}

// IsLocalReg returns true if reg holds a named local variable.
func (c *CodeBuilder) IsLocalReg(reg Register) bool {
	return c.registers[reg].IsLocal
}

// IsCellReg returns true if reg is a cell register (a local captured by a
// closure, or an upvalue).
func (c *CodeBuilder) IsCellReg(reg Register) bool {
	return c.registers[reg].IsCell
}

func (c *CodeBuilder) EmitNoLine(instr Instruction) {
	c.Emit(instr, 0)
}

func (c *CodeBuilder) Emit(instr Instruction, line int) {
	c.code = append(c.code, instr)
	c.lines = append(c.lines, line)
}

func (c *CodeBuilder) Close() (uint, []Register) {
	return c.getConstantIndex(c.getCode()), c.upvalues
}

func (c *CodeBuilder) getConstantIndex(k Constant) uint {
	return c.constantPool.GetConstantIndex(k)
}

// GetConstantIndex returns the index of k in the constant table, adding it if
// needed.
func (c *CodeBuilder) GetConstantIndex(k Constant) uint {
	return c.getConstantIndex(k)
}

func (c *CodeBuilder) getCode() *Code {
	return &Code{
		Instructions: c.code,
		Lines:        c.lines,
		Constants:    c.constantPool.Constants(),
		Registers:    c.registers,
		UpvalueDests: c.upvalueDests,
		UpNames:      c.upnames,
		Name:         c.chunkName,
	}
}

func EmitConstant(c *CodeBuilder, k Constant, reg Register, line int) {
	c.Emit(LoadConst{Dst: reg, Kidx: c.getConstantIndex(k)}, line)
}

func EmitMoveNoLine(c *CodeBuilder, dst Register, src Register) {
	EmitMove(c, dst, src, 0)
}

func EmitMove(c *CodeBuilder, dst Register, src Register, line int) {
	if dst != src {
		c.Emit(Transform{Op: ops.OpId, Dst: dst, Src: src}, line)
	}
}
