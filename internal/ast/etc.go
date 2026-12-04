package ast

import (
	"github.com/cafecito-games/luascript/internal/token"
)

// Etc is the "..." expression node (ellipsis).
type Etc struct {
	Location
}

var _ ExpNode = Etc{}
var _ TailExpNode = Etc{}

// NewEtc returns an Etc instance at the location given by the passed token.
func NewEtc(tok *token.Token) Etc {
	return Etc{Location: LocFromToken(tok)}
}

// ProcessExp uses the given ExpProcessor to process the receiver.
func (e Etc) ProcessExp(p ExpProcessor) {
	p.ProcessEtcExp(e)
}

// ProcessTailExp uses the given TailExpProcessor to process the reveiver.
func (e Etc) ProcessTailExp(p TailExpProcessor) {
	p.ProcessEtcTailExp(e)
}

// HWrite prints a tree representation of the node.
func (e Etc) HWrite(w HWriter) {
	w.Writef("...")
}

// InBrackets returns a parenthesized ellipsis expression, which adjusts to a
// single value instead of expanding as a tail expression.
func (e Etc) InBrackets() BEtc {
	return BEtc(e)
}

// BEtc is a parenthesized "..." expression node.
type BEtc struct {
	Location
}

var _ ExpNode = BEtc{}

// ProcessExp uses the given ExpProcessor to process the receiver.
func (e BEtc) ProcessExp(p ExpProcessor) {
	p.ProcessEtcExp(Etc(e))
}

// HWrite prints a tree representation of the node.
func (e BEtc) HWrite(w HWriter) {
	w.Writef("...")
}
