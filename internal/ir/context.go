package ir

import (
	"fmt"
	"slices"
)

// GlobalDeclType represents the type of a global variable declaration.
type GlobalDeclType uint8

const (
	MutableGlobal GlobalDeclType = 1 << iota
	ConstGlobal
	LegacyGlobal
	NoDeclaredGlobal = 0
)

func (d GlobalDeclType) IsLegacy() bool {
	return d&LegacyGlobal != 0
}

func (d GlobalDeclType) IsDeclared() bool {
	return d&LegacyGlobal == 0 && d != 0
}

func (d GlobalDeclType) IsAllowed() bool {
	return d != 0
}

func (d GlobalDeclType) StripLegacy() GlobalDeclType {
	return d &^ LegacyGlobal
}

type regLookupResult uint8

const (
	regNotFound regLookupResult = iota
	regFound
	regShadowedByGlobal
)

type localBinding struct {
	reg        Register
	scopeDepth int
	entryIndex int
	isGlobal   bool
}

type localEntry struct {
	name       Name
	reg        Register
	tags       uint
	scopeDepth int
}

type bindingUndo struct {
	name    Name
	prev    localBinding
	hasPrev bool
}

type globalEntry struct {
	name        Name
	prevDecl    GlobalDeclType
	hasPrevDecl bool
}

type labelEntry struct {
	name    Name
	prev    labelWithLine
	hasPrev bool
}

type labelWithLine struct {
	Label
	line       int
	scopeDepth int
}

type lexicalScope struct {
	localStart       int
	bindingUndoStart int
	globalStart      int
	labelStart       int
	height           int
	prevWildcard     GlobalDeclType
	hasWildcard      bool
}

// A lexicalContext maintains nested mappings of names to registers, global
// declarations, and jump labels corresponding to nested lexical scopes.
// Active maps provide O(1) lookups while per-scope undo slices restore outer
// bindings on scope exit.
type lexicalContext struct {
	scopes        []lexicalScope
	localEntries  []localEntry
	bindingUndos  []bindingUndo
	globalEntries []globalEntry
	labelEntries  []labelEntry
	capturedCount int

	activeBindings map[Name]localBinding
	activeGlobals  map[Name]GlobalDeclType
	activeLabels   map[Name]labelWithLine
	activeWildcard GlobalDeclType
}

func newLexicalContext() lexicalContext {
	context := lexicalContext{
		activeBindings: make(map[Name]localBinding),
		activeGlobals:  make(map[Name]GlobalDeclType),
		activeLabels:   make(map[Name]labelWithLine),
		activeWildcard: NoDeclaredGlobal,
	}
	context.pushNew()
	return context
}

// getRegister looks up name in the current function's lexical context.
// It distinguishes a local binding, an explicit global declaration shadowing
// outer locals, and an unbound name.
func (c *lexicalContext) getRegister(name Name, tags uint) (Register, regLookupResult) {
	binding, ok := c.activeBindings[name]
	if !ok {
		return 0, regNotFound
	}
	if binding.isGlobal {
		return 0, regShadowedByGlobal
	}
	if tags != 0 && binding.entryIndex >= 0 {
		entry := &c.localEntries[binding.entryIndex]
		if entry.tags&regHasUpvalue == 0 && tags&regHasUpvalue != 0 {
			c.capturedCount++
		}
		entry.tags |= tags
	}
	return binding.reg, regFound
}

// getLabel returns the label associated with the given name if it has been
// defined in one of the accessible scopes.
func (c *lexicalContext) getLabel(name Name) (label Label, line int, ok bool) {
	ll, ok := c.activeLabels[name]
	if ok {
		return ll.Label, ll.line, true
	}
	return 0, 0, false
}

func (c *lexicalContext) currentDepth() int {
	return len(c.scopes) - 1
}

func (c *lexicalContext) getLabelWithDepth(name Name) (labelWithLine, bool) {
	ll, ok := c.activeLabels[name]
	return ll, ok
}

// addToRoot caches an upvalue name => reg mapping in the root lexical scope.
func (c *lexicalContext) addToRoot(name Name, reg Register) bool {
	if len(c.scopes) == 0 {
		return false
	}
	c.activeBindings[name] = localBinding{
		reg:        reg,
		scopeDepth: 0,
		entryIndex: -1,
		isGlobal:   false,
	}
	return true
}

// addToTop adds a name => reg mapping to the topmost lexical scope.
func (c *lexicalContext) addToTop(name Name, reg Register) bool {
	if len(c.scopes) == 0 {
		return false
	}
	prev, hasPrev := c.activeBindings[name]
	depth := len(c.scopes) - 1
	entryIndex := len(c.localEntries)
	c.localEntries = append(c.localEntries, localEntry{
		name:       name,
		reg:        reg,
		scopeDepth: depth,
	})
	c.bindingUndos = append(c.bindingUndos, bindingUndo{
		name:    name,
		prev:    prev,
		hasPrev: hasPrev,
	})
	c.activeBindings[name] = localBinding{
		reg:        reg,
		scopeDepth: depth,
		entryIndex: entryIndex,
		isGlobal:   false,
	}
	return true
}

// addLabel adds a name => label mapping to the topmost lexical scope.
func (c *lexicalContext) addLabel(name Name, label Label, line int) bool {
	if len(c.scopes) == 0 {
		return false
	}
	prev, hasPrev := c.activeLabels[name]
	c.labelEntries = append(c.labelEntries, labelEntry{
		name:    name,
		prev:    prev,
		hasPrev: hasPrev,
	})
	c.activeLabels[name] = labelWithLine{
		Label:      label,
		line:       line,
		scopeDepth: len(c.scopes) - 1,
	}
	return true
}

// addHeight increases the close stack height of the topmost lexical scope.
func (c *lexicalContext) addHeight(h int) bool {
	if len(c.scopes) == 0 {
		return false
	}
	c.scopes[len(c.scopes)-1].height += h
	return true
}

func (c *lexicalContext) getHeight() int {
	if len(c.scopes) > 0 {
		return c.scopes[len(c.scopes)-1].height
	}
	return 0
}

// declareGlobal adds an explicit global variable declaration to the topmost scope.
func (c *lexicalContext) declareGlobal(name Name, declType GlobalDeclType) bool {
	if len(c.scopes) == 0 {
		return false
	}
	prevDecl, hasPrevDecl := c.activeGlobals[name]
	prevBinding, hasPrevBinding := c.activeBindings[name]
	c.globalEntries = append(c.globalEntries, globalEntry{
		name:        name,
		prevDecl:    prevDecl,
		hasPrevDecl: hasPrevDecl,
	})
	c.bindingUndos = append(c.bindingUndos, bindingUndo{
		name:    name,
		prev:    prevBinding,
		hasPrev: hasPrevBinding,
	})
	c.activeGlobals[name] = declType
	c.activeBindings[name] = localBinding{
		scopeDepth: len(c.scopes) - 1,
		entryIndex: -1,
		isGlobal:   true,
	}
	return true
}

// setGlobalWildcard sets the wildcard declaration type in the topmost scope.
func (c *lexicalContext) setGlobalWildcard(declType GlobalDeclType) bool {
	if len(c.scopes) == 0 {
		return false
	}
	top := &c.scopes[len(c.scopes)-1]
	if !top.hasWildcard {
		top.prevWildcard = c.activeWildcard
		top.hasWildcard = true
	}
	c.activeWildcard = declType
	return true
}

func (c *lexicalContext) getExplicitGlobalDecl(name Name) (declType GlobalDeclType, found bool, hasAny bool) {
	declType, found = c.activeGlobals[name]
	hasAny = len(c.activeGlobals) > 0
	return declType, found, hasAny
}

func (c *lexicalContext) getWildcardGlobalDecl() GlobalDeclType {
	return c.activeWildcard
}

// pushNew opens a new nested lexical scope.
func (c *lexicalContext) pushNew() {
	c.scopes = append(c.scopes, lexicalScope{
		localStart:       len(c.localEntries),
		bindingUndoStart: len(c.bindingUndos),
		globalStart:      len(c.globalEntries),
		labelStart:       len(c.labelEntries),
		height:           c.getHeight(),
	})
}

// capturedRegsInRange returns the captured registers in localEntries[start:end]
// sorted in ascending register order so emitted code is deterministic.
func (c *lexicalContext) capturedRegsInRange(start, end int) []Register {
	var regs []Register
	for i := start; i < end; i++ {
		if c.localEntries[i].tags&regHasUpvalue != 0 {
			regs = append(regs, c.localEntries[i].reg)
		}
	}
	if len(regs) > 1 {
		slices.Sort(regs)
	}
	return regs
}

// pop closes the topmost lexical scope and restores active bindings.
func (c *lexicalContext) pop() (prevHeight int, oldHeight int, clearedRegs []Register) {
	if len(c.scopes) == 0 {
		panic("Cannot pop empty context")
	}
	top := c.scopes[len(c.scopes)-1]
	oldHeight = top.height
	if len(c.scopes) > 1 {
		prevHeight = c.scopes[len(c.scopes)-2].height
	}
	if c.capturedCount > 0 {
		clearedRegs = c.capturedRegsInRange(top.localStart, len(c.localEntries))
		c.capturedCount -= len(clearedRegs)
	}
	for i := len(c.bindingUndos) - 1; i >= top.bindingUndoStart; i-- {
		undo := c.bindingUndos[i]
		if undo.hasPrev {
			c.activeBindings[undo.name] = undo.prev
		} else {
			delete(c.activeBindings, undo.name)
		}
	}
	for i := len(c.globalEntries) - 1; i >= top.globalStart; i-- {
		entry := c.globalEntries[i]
		if entry.hasPrevDecl {
			c.activeGlobals[entry.name] = entry.prevDecl
		} else {
			delete(c.activeGlobals, entry.name)
		}
	}
	for i := len(c.labelEntries) - 1; i >= top.labelStart; i-- {
		entry := c.labelEntries[i]
		if entry.hasPrev {
			c.activeLabels[entry.name] = entry.prev
		} else {
			delete(c.activeLabels, entry.name)
		}
	}
	if top.hasWildcard {
		c.activeWildcard = top.prevWildcard
	}
	c.localEntries = c.localEntries[:top.localStart]
	c.bindingUndos = c.bindingUndos[:top.bindingUndoStart]
	c.globalEntries = c.globalEntries[:top.globalStart]
	c.labelEntries = c.labelEntries[:top.labelStart]
	c.scopes = c.scopes[:len(c.scopes)-1]
	return prevHeight, oldHeight, clearedRegs
}

func (c *lexicalContext) dump() {
	for i := range c.scopes {
		fmt.Printf("NS %d:\n", i)
		start := c.scopes[i].localStart
		end := len(c.localEntries)
		if i+1 < len(c.scopes) {
			end = c.scopes[i+1].localStart
		}
		for j := start; j < end; j++ {
			entry := c.localEntries[j]
			fmt.Printf("  %s: %s\n", entry.name, entry.reg)
		}
	}
}
