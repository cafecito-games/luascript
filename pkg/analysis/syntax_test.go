package analysis

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/parsing"
	"github.com/cafecito-games/luascript/internal/scanner"
)

func mustParseSyntax(t testing.TB, source string) *SyntaxSnapshot {
	t.Helper()
	snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{})
	require.NoError(t, err)
	return snapshot
}

// dumpNode renders a node as Kind<token>(role=child ...), with "!" after the
// kind of an unterminated node.
func dumpNode(node *Node) string {
	var builder strings.Builder
	writeNode(&builder, node)
	return builder.String()
}

func writeNode(builder *strings.Builder, node *Node) {
	builder.WriteString(node.Kind().String())
	if node.Unterminated() {
		builder.WriteByte('!')
	}
	if identifying, ok := node.Token(); ok {
		builder.WriteByte('<')
		builder.WriteString(identifying.Text)
		builder.WriteByte('>')
	}
	if node.ChildCount() == 0 {
		return
	}
	builder.WriteByte('(')
	for index := range node.ChildCount() {
		if index > 0 {
			builder.WriteByte(' ')
		}
		child := node.Child(index)
		builder.WriteString(child.Role().String())
		builder.WriteByte('=')
		writeNode(builder, child)
	}
	builder.WriteByte(')')
}

func rootBlock(snapshot *SyntaxSnapshot) *Node {
	return snapshot.Root().ChildWithRole(RoleBody)
}

func dumpStatements(snapshot *SyntaxSnapshot) []string {
	var statements []string
	for statement := range rootBlock(snapshot).Children() {
		statements = append(statements, dumpNode(statement))
	}
	return statements
}

func statementKinds(block *Node) []NodeKind {
	var kinds []NodeKind
	for statement := range block.ChildrenWithRole(RoleStatement) {
		kinds = append(kinds, statement.Kind())
	}
	return kinds
}

func recoveryMessages(snapshot *SyntaxSnapshot) []string {
	var messages []string
	for recovery := range snapshot.Recoveries() {
		messages = append(messages, recovery.Kind.String()+": "+recovery.Message)
	}
	return messages
}

func findNode(root *Node, kind NodeKind) *Node {
	for node := range root.Walk() {
		if node.Kind() == kind {
			return node
		}
	}
	return nil
}

func strictParseError(source string, reservedGlobal bool) error {
	var options []scanner.Option
	if reservedGlobal {
		options = append(options, scanner.WithReservedGlobal())
	}
	_, err := parsing.ParseChunk(scanner.New("test", []byte(source), options...))
	return err
}

func TestSyntaxSnapshotMirrorsStrictStructure(t *testing.T) {
	cases := []struct {
		source   string
		expected []string
	}{
		{
			"local a <const>, b = 1, 'two'",
			[]string{"LocalStatement(name=Name<a>(attribute=Attribute<const>) name=Name<b> value=NumberExpression<1> value=StringExpression<'two'>)"},
		},
		{
			"local <close> a = nil",
			[]string{"LocalStatement(attribute=Attribute<close> name=Name<a> value=NilExpression)"},
		},
		{
			"a.b[c], d = f(1, ...), not true",
			[]string{"AssignmentStatement(" +
				"target=IndexExpression(object=MemberExpression(object=NameExpression<a> name=Name<b>) key=NameExpression<c>) " +
				"target=NameExpression<d> " +
				"value=CallExpression(callee=NameExpression<f> arguments=ArgumentList(argument=NumberExpression<1> argument=VarargExpression)) " +
				"value=UnaryExpression<not>(operand=BooleanExpression<true>))"},
		},
		{
			"return 1 + 2 * 3 - 4",
			[]string{"ReturnStatement(value=BinaryExpression<->(" +
				"left=BinaryExpression<+>(left=NumberExpression<1> right=BinaryExpression<*>(left=NumberExpression<2> right=NumberExpression<3>)) " +
				"right=NumberExpression<4>))"},
		},
		{
			"return a .. b .. c, -x ^ 2 ^ y, a or b and c",
			[]string{"ReturnStatement(" +
				"value=BinaryExpression<..>(left=NameExpression<a> right=BinaryExpression<..>(left=NameExpression<b> right=NameExpression<c>)) " +
				"value=UnaryExpression<->(operand=BinaryExpression<^>(left=NameExpression<x> right=BinaryExpression<^>(left=NumberExpression<2> right=NameExpression<y>))) " +
				"value=BinaryExpression<or>(left=NameExpression<a> right=BinaryExpression<and>(left=NameExpression<b> right=NameExpression<c>)))"},
		},
		{
			"function npc.shop.on_open(ctx, ...) end function bag:take(item) return item end",
			[]string{
				"FunctionStatement(target=MemberExpression(object=MemberExpression(object=NameExpression<npc> name=Name<shop>) name=Name<on_open>) " +
					"parameters=ParameterList(parameter=Name<ctx> parameter=VarargParameter) body=Block)",
				"FunctionStatement(target=NameExpression<bag> method=Name<take> parameters=ParameterList(parameter=Name<item>) " +
					"body=Block(statement=ReturnStatement(value=NameExpression<item>)))",
			},
		},
		{
			"local function f(...rest) end local g = function() end",
			[]string{
				"LocalFunctionStatement(name=Name<f> parameters=ParameterList(parameter=VarargParameter(name=Name<rest>)) body=Block)",
				"LocalStatement(name=Name<g> value=FunctionExpression(parameters=ParameterList body=Block))",
			},
		},
		{
			"if a then b() elseif c then d() else e() end",
			[]string{"IfStatement(" +
				"clause=IfClause(condition=NameExpression<a> body=Block(statement=ExpressionStatement(expression=CallExpression(callee=NameExpression<b> arguments=ArgumentList)))) " +
				"clause=ElseIfClause(condition=NameExpression<c> body=Block(statement=ExpressionStatement(expression=CallExpression(callee=NameExpression<d> arguments=ArgumentList)))) " +
				"clause=ElseClause(body=Block(statement=ExpressionStatement(expression=CallExpression(callee=NameExpression<e> arguments=ArgumentList)))))"},
		},
		{
			"for i = 1, 10, 2 do end for k, v in pairs(t) do break end",
			[]string{
				"NumericForStatement(name=Name<i> start=NumberExpression<1> limit=NumberExpression<10> step=NumberExpression<2> body=Block)",
				"GenericForStatement(name=Name<k> name=Name<v> value=CallExpression(callee=NameExpression<pairs> arguments=ArgumentList(argument=NameExpression<t>)) " +
					"body=Block(statement=BreakStatement))",
			},
		},
		{
			"while a do end repeat local x until x do end ; goto done ::done::",
			[]string{
				"WhileStatement(condition=NameExpression<a> body=Block)",
				"RepeatStatement(body=Block(statement=LocalStatement(name=Name<x>)) condition=NameExpression<x>)",
				"DoStatement(body=Block)",
				"EmptyStatement",
				"GotoStatement(label=Name<done>)",
				"LabelStatement(label=Name<done>)",
			},
		},
		{
			"local t = {1, x = 2, [3] = 4; f()}",
			[]string{"LocalStatement(name=Name<t> value=TableExpression(" +
				"field=TableField(value=NumberExpression<1>) " +
				"field=TableField(name=Name<x> value=NumberExpression<2>) " +
				"field=TableField(key=NumberExpression<3> value=NumberExpression<4>) " +
				"field=TableField(value=CallExpression(callee=NameExpression<f> arguments=ArgumentList))))"},
		},
		{
			"global x, y = 1 global <const> * global function f() end global = 1 global.x = 2",
			[]string{
				"GlobalStatement(name=Name<x> name=Name<y> value=NumberExpression<1>)",
				"GlobalWildcardStatement(attribute=Attribute<const>)",
				"GlobalFunctionStatement(name=Name<f> parameters=ParameterList body=Block)",
				"AssignmentStatement(target=NameExpression<global> value=NumberExpression<1>)",
				"AssignmentStatement(target=MemberExpression(object=NameExpression<global> name=Name<x>) value=NumberExpression<2>)",
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.source, func(t *testing.T) {
			require.NoError(t, strictParseError(testCase.source, false))
			snapshot := mustParseSyntax(t, testCase.source)
			assert.Equal(t, testCase.expected, dumpStatements(snapshot))
			assert.True(t, snapshot.Complete(), "recoveries: %v", recoveryMessages(snapshot))
			assert.False(t, snapshot.Root().Incomplete())
		})
	}
}

func TestSyntaxSnapshotParsesCallForms(t *testing.T) {
	snapshot := mustParseSyntax(t, "bag:take(items.pelt, 1) f{1} g'text' (h)()")
	assert.Equal(t, []string{
		"ExpressionStatement(expression=MethodCallExpression(object=NameExpression<bag> name=Name<take> " +
			"arguments=ArgumentList(argument=MemberExpression(object=NameExpression<items> name=Name<pelt>) argument=NumberExpression<1>)))",
		"ExpressionStatement(expression=CallExpression(callee=NameExpression<f> " +
			"arguments=ArgumentList(argument=TableExpression(field=TableField(value=NumberExpression<1>)))))",
		"ExpressionStatement(expression=CallExpression(callee=CallExpression(callee=CallExpression(callee=NameExpression<g> " +
			"arguments=ArgumentList(argument=StringExpression<'text'>)) " +
			"arguments=ArgumentList(argument=NameExpression<h>)) arguments=ArgumentList))",
	}, dumpStatements(snapshot))
	assert.True(t, snapshot.Complete())
}

func TestSyntaxSnapshotRetainsNeighborsOfUnfinishedMemberAccess(t *testing.T) {
	source := "local before = 1\nctx.player.\nlocal after = 2\nreturn after\n"
	require.Error(t, strictParseError(source, false))
	snapshot := mustParseSyntax(t, source)

	assert.Equal(t, []string{
		"LocalStatement(name=Name<before> value=NumberExpression<1>)",
		"ExpressionStatement(expression=MemberExpression(object=MemberExpression(object=NameExpression<ctx> name=Name<player>) name=Missing))",
		"LocalStatement(name=Name<after> value=NumberExpression<2>)",
		"ReturnStatement(value=NameExpression<after>)",
	}, dumpStatements(snapshot))
	assert.False(t, snapshot.Complete())
	assert.Equal(t, []string{"Missing: expected name"}, recoveryMessages(snapshot))

	statements := rootBlock(snapshot)
	assert.False(t, statements.Child(0).Incomplete())
	assert.True(t, statements.Child(1).Incomplete())
	assert.False(t, statements.Child(2).Incomplete())

	cursor := strings.Index(source, "player.") + len("player.")
	missing := snapshot.NodeAt(cursor)
	require.NotNil(t, missing)
	assert.True(t, missing.Missing())
	assert.Equal(t, RoleName, missing.Role())
	assert.Equal(t, Span{Start: cursor, End: cursor}, missing.Span())
	assert.Equal(t, "ctx.player", missing.Parent().ChildWithRole(RoleObject).Text())
}

func TestSyntaxSnapshotRetainsNeighborsOfUnfinishedCall(t *testing.T) {
	source := "local bag = ctx.player.bag\nbag:take(\nlocal after = 2\n"
	require.Error(t, strictParseError(source, false))
	snapshot := mustParseSyntax(t, source)

	assert.Equal(t, []string{
		"LocalStatement(name=Name<bag> value=MemberExpression(object=MemberExpression(object=NameExpression<ctx> name=Name<player>) name=Name<bag>))",
		"ExpressionStatement(expression=MethodCallExpression(object=NameExpression<bag> name=Name<take> arguments=ArgumentList!))",
		"LocalStatement(name=Name<after> value=NumberExpression<2>)",
	}, dumpStatements(snapshot))
	assert.Equal(t, []string{"Missing: expected ')'"}, recoveryMessages(snapshot))

	afterComma := mustParseSyntax(t, "bag:take(items.pelt,\nreturn pages.thanks")
	assert.Equal(t, []string{
		"ExpressionStatement(expression=MethodCallExpression(object=NameExpression<bag> name=Name<take> " +
			"arguments=ArgumentList!(argument=MemberExpression(object=NameExpression<items> name=Name<pelt>) argument=Missing)))",
		"ReturnStatement(value=MemberExpression(object=NameExpression<pages> name=Name<thanks>))",
	}, dumpStatements(afterComma))

	arguments := findNode(afterComma.Root(), NodeArgumentList)
	var own []string
	for _, owned := range arguments.OwnTokens() {
		own = append(own, owned.Text)
	}
	assert.Equal(t, []string{"(", ","}, own)
}

func TestSyntaxSnapshotRetainsAssignmentsAfterUnfinishedExpressions(t *testing.T) {
	cases := []struct {
		source   string
		expected []string
	}{
		{
			"local before = 1\nbag:take(\nafter = 2\nreturn after",
			[]string{
				"LocalStatement(name=Name<before> value=NumberExpression<1>)",
				"ExpressionStatement(expression=MethodCallExpression(object=NameExpression<bag> name=Name<take> arguments=ArgumentList!))",
				"AssignmentStatement(target=NameExpression<after> value=NumberExpression<2>)",
				"ReturnStatement(value=NameExpression<after>)",
			},
		},
		{
			"bag:take(items.pelt,\nctx.player.count = 2",
			[]string{
				"ExpressionStatement(expression=MethodCallExpression(object=NameExpression<bag> name=Name<take> " +
					"arguments=ArgumentList!(argument=MemberExpression(object=NameExpression<items> name=Name<pelt>) argument=Missing)))",
				"AssignmentStatement(target=MemberExpression(object=MemberExpression(object=NameExpression<ctx> name=Name<player>) name=Name<count>) " +
					"value=NumberExpression<2>)",
			},
		},
		{
			"local total = 1 +\nafter = 2",
			[]string{
				"LocalStatement(name=Name<total> value=BinaryExpression<+>(left=NumberExpression<1> right=Missing))",
				"AssignmentStatement(target=NameExpression<after> value=NumberExpression<2>)",
			},
		},
		{
			"if\nafter = 2",
			[]string{
				"IfStatement!(clause=IfClause(condition=Missing))",
				"AssignmentStatement(target=NameExpression<after> value=NumberExpression<2>)",
			},
		},
		{
			"return\nafter = 2",
			[]string{
				"ReturnStatement",
				"AssignmentStatement(target=NameExpression<after> value=NumberExpression<2>)",
			},
		},
		{
			// On one line the name reads as the argument it was typed as.
			"bag:take(after = 2",
			[]string{
				"AssignmentStatement(target=MethodCallExpression(object=NameExpression<bag> name=Name<take> " +
					"arguments=ArgumentList!(argument=NameExpression<after>)) value=NumberExpression<2>)",
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.source, func(t *testing.T) {
			require.Error(t, strictParseError(testCase.source, false))
			snapshot := mustParseSyntax(t, testCase.source)
			assert.Equal(t, testCase.expected, dumpStatements(snapshot))
			assert.False(t, snapshot.Complete())
			requireWellFormed(t, snapshot)
		})
	}

	// A name before "=" on a later line is still a table field or an
	// assignment target wherever the grammar allows one.
	for _, source := range []string{
		"local t = {\nafter = 2}",
		"local t = {1,\nafter = 2}",
		"a,\nafter = 1, 2",
		"local a =\nafter == 2",
		"f(\nafter)",
	} {
		require.NoError(t, strictParseError(source, false))
		assert.True(t, mustParseSyntax(t, source).Complete(), source)
	}
}

func TestSyntaxSnapshotRetainsNeighborsOfUnfinishedMethodName(t *testing.T) {
	source := "local hunt = ctx.player:quest(quests.hunt)\nhunt:\nbag:take(items.pelt, 1)\n"
	require.Error(t, strictParseError(source, false))
	snapshot := mustParseSyntax(t, source)

	statements := dumpStatements(snapshot)
	require.Len(t, statements, 3)
	assert.Equal(t, "ExpressionStatement(expression=MethodCallExpression(object=NameExpression<hunt> name=Missing arguments=Missing))", statements[1])
	assert.Equal(t, "ExpressionStatement(expression=MethodCallExpression(object=NameExpression<bag> name=Name<take> "+
		"arguments=ArgumentList(argument=MemberExpression(object=NameExpression<items> name=Name<pelt>) argument=NumberExpression<1>)))", statements[2])

	sameLine := mustParseSyntax(t, "hunt:advance\nreturn 1")
	assert.Equal(t, []string{
		"ExpressionStatement(expression=MethodCallExpression(object=NameExpression<hunt> name=Name<advance> arguments=Missing))",
		"ReturnStatement(value=NumberExpression<1>)",
	}, dumpStatements(sameLine))
}

func TestSyntaxSnapshotRetainsScopesOfUnfinishedFunctions(t *testing.T) {
	source := strings.Join([]string{
		"local npc = {}",
		"function npc.on_option_chosen(ctx, option)",
		"  local hunt = ctx.player:quest(quests.hunt)",
		"  ctx.player.",
	}, "\n")
	require.Error(t, strictParseError(source, false))
	snapshot := mustParseSyntax(t, source)

	block := rootBlock(snapshot)
	assert.Equal(t, []NodeKind{NodeLocalStatement, NodeFunctionStatement}, statementKinds(block))
	function := block.Child(1)
	assert.True(t, function.Unterminated())
	assert.Equal(t, "npc.on_option_chosen", function.ChildWithRole(RoleTarget).Text())
	body := function.ChildWithRole(RoleBody)
	assert.Equal(t, []NodeKind{NodeLocalStatement, NodeExpressionStatement}, statementKinds(body))
	assert.False(t, body.Child(0).Incomplete())

	missing := snapshot.NodeAt(len(source))
	require.NotNil(t, missing)
	assert.True(t, missing.Missing())
	enclosing := missing
	for enclosing != nil && enclosing.Kind() != NodeFunctionStatement {
		enclosing = enclosing.Parent()
	}
	assert.Same(t, function, enclosing)
}

func TestSyntaxSnapshotRetainsStatementsAfterUnfinishedFunctionHeaders(t *testing.T) {
	cases := []struct {
		source   string
		expected []string
	}{
		{
			"function npc.\nlocal after = 1",
			[]string{
				"FunctionStatement(target=MemberExpression(object=NameExpression<npc> name=Missing) parameters=Missing)",
				"LocalStatement(name=Name<after> value=NumberExpression<1>)",
			},
		},
		{
			"local function\nreturn 1",
			[]string{
				"LocalFunctionStatement(name=Missing parameters=Missing)",
				"ReturnStatement(value=NumberExpression<1>)",
			},
		},
		{
			"function f(a,\nlocal after = 1",
			[]string{
				"FunctionStatement(target=NameExpression<f> parameters=ParameterList!(parameter=Name<a> parameter=Missing))",
				"LocalStatement(name=Name<after> value=NumberExpression<1>)",
			},
		},
		{
			"local f = function(a)\n  return a\nlocal after = 1",
			[]string{
				"LocalStatement(name=Name<f> value=FunctionExpression!(parameters=ParameterList(parameter=Name<a>) " +
					"body=Block(statement=ReturnStatement(value=NameExpression<a>) statement=LocalStatement(name=Name<after> value=NumberExpression<1>))))",
			},
		},
		{
			"if ready\nlocal after = 1",
			[]string{
				"IfStatement!(clause=IfClause(condition=NameExpression<ready>))",
				"LocalStatement(name=Name<after> value=NumberExpression<1>)",
			},
		},
		{
			"while x do\n  step()\nfor i = 1 do end\nreturn",
			[]string{
				"WhileStatement!(condition=NameExpression<x> body=Block(" +
					"statement=ExpressionStatement(expression=CallExpression(callee=NameExpression<step> arguments=ArgumentList)) " +
					"statement=NumericForStatement(name=Name<i> start=NumberExpression<1> limit=Missing body=Block) " +
					"statement=ReturnStatement))",
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.source, func(t *testing.T) {
			require.Error(t, strictParseError(testCase.source, false))
			snapshot := mustParseSyntax(t, testCase.source)
			assert.Equal(t, testCase.expected, dumpStatements(snapshot))
			assert.False(t, snapshot.Complete())
		})
	}
}

func TestSyntaxSnapshotRecoversAtStatementBoundaries(t *testing.T) {
	cases := []struct {
		source   string
		expected []string
	}{
		{
			"local a = 1 ) = 3 local b = 2",
			[]string{"LocalStatement(name=Name<a> value=NumberExpression<1>)", "Error", "LocalStatement(name=Name<b> value=NumberExpression<2>)"},
		},
		{
			"end local a = 1 until x",
			[]string{"Error", "LocalStatement(name=Name<a> value=NumberExpression<1>)", "Error", "ExpressionStatement(expression=NameExpression<x>)"},
		},
		{
			"return 1 local a = 2",
			[]string{"ReturnStatement(value=NumberExpression<1>)", "LocalStatement(name=Name<a> value=NumberExpression<2>)"},
		},
		{
			"local a = \nlocal b = (1 + \nlocal c = {1, \nlocal d = t[\nlocal e = 5",
			[]string{
				"LocalStatement(name=Name<a> value=Missing)",
				"LocalStatement(name=Name<b> value=ParenthesizedExpression!(expression=BinaryExpression<+>(left=NumberExpression<1> right=Missing)))",
				"LocalStatement(name=Name<c> value=TableExpression!(field=TableField(value=NumberExpression<1>)))",
				"LocalStatement(name=Name<d> value=IndexExpression!(object=NameExpression<t> key=Missing))",
				"LocalStatement(name=Name<e> value=NumberExpression<5>)",
			},
		},
		{
			"x = $ 1 y = 2",
			[]string{
				"AssignmentStatement(target=NameExpression<x> value=NumberExpression<1>)",
				"AssignmentStatement(target=NameExpression<y> value=NumberExpression<2>)",
			},
		},
		{
			"(a) = 1 a.b f() = 2",
			[]string{
				"AssignmentStatement(target=ParenthesizedExpression(expression=NameExpression<a>) value=NumberExpression<1>)",
				"ExpressionStatement(expression=MemberExpression(object=NameExpression<a> name=Name<b>))",
				"AssignmentStatement(target=CallExpression(callee=NameExpression<f> arguments=ArgumentList) value=NumberExpression<2>)",
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.source, func(t *testing.T) {
			require.Error(t, strictParseError(testCase.source, false))
			snapshot := mustParseSyntax(t, testCase.source)
			assert.Equal(t, testCase.expected, dumpStatements(snapshot))
			assert.False(t, snapshot.Complete())
			assert.True(t, snapshot.Root().Incomplete())
		})
	}
}

func TestSyntaxSnapshotSuppressesCascadesAtOneMissingPoint(t *testing.T) {
	snapshot := mustParseSyntax(t, "local function")
	assert.Equal(t, []string{"Missing: expected name"}, recoveryMessages(snapshot))

	snapshot = mustParseSyntax(t, "function f() if a then while b do")
	assert.Equal(t, []string{"Missing: expected 'end'"}, recoveryMessages(snapshot))
	for _, kind := range []NodeKind{NodeFunctionStatement, NodeIfStatement, NodeWhileStatement} {
		assert.True(t, findNode(snapshot.Root(), kind).Unterminated(), kind.String())
	}
}

func TestSyntaxSnapshotIgnoresDelimitersInCommentsAndStrings(t *testing.T) {
	source := "bag:take(\"a(b,\" --[[ ( , ]] , [==[ ) ]==] -- )\n, 3)\nlocal after = 1 -- end ("
	require.NoError(t, strictParseError(source, false))
	snapshot := mustParseSyntax(t, source)
	assert.True(t, snapshot.Complete(), "recoveries: %v", recoveryMessages(snapshot))

	assert.Equal(t, []string{
		"ExpressionStatement(expression=MethodCallExpression(object=NameExpression<bag> name=Name<take> " +
			"arguments=ArgumentList(argument=StringExpression<\"a(b,\"> argument=StringExpression<[==[ ) ]==]> argument=NumberExpression<3>)))",
		"LocalStatement(name=Name<after> value=NumberExpression<1>)",
	}, dumpStatements(snapshot))

	var comments []string
	for comment := range snapshot.Comments() {
		text, err := snapshot.Text(comment.Span)
		require.NoError(t, err)
		comments = append(comments, text)
	}
	assert.Equal(t, []string{"--[[ ( , ]]", "-- )", "-- end ("}, comments)

	arguments := findNode(snapshot.Root(), NodeArgumentList)
	var own []string
	for _, owned := range arguments.OwnTokens() {
		own = append(own, owned.Text)
	}
	assert.Equal(t, []string{"(", ",", ",", ")"}, own)

	insideLong := strings.Index(source, "( ,")
	comment, ok := snapshot.CommentAt(insideLong)
	require.True(t, ok)
	assert.True(t, comment.Long)
	_, ok = snapshot.CommentAt(comment.Span.Start)
	assert.False(t, ok, "the start of a comment is outside it")
	_, ok = snapshot.CommentAt(comment.Span.End)
	assert.False(t, ok, "the end of a closed long comment is outside it")
	comment, ok = snapshot.CommentAt(len(source))
	require.True(t, ok, "the end of a short comment is inside it")
	assert.False(t, comment.Long)

	insideString := strings.Index(source, "(b,")
	index, ok := snapshot.TokenAt(insideString)
	require.True(t, ok)
	assert.Equal(t, TokenString, snapshot.Token(index).Kind)
	assert.Equal(t, "\"a(b,\"", snapshot.Token(index).Text)
}

func TestSyntaxSnapshotKeepsUnfinishedLiteralsAsTokens(t *testing.T) {
	source := "bag:take(\"pelt), (\nlocal after = 1\nlocal s = [[ never ) closed"
	snapshot := mustParseSyntax(t, source)

	assert.Equal(t, []string{
		"ExpressionStatement(expression=MethodCallExpression(object=NameExpression<bag> name=Name<take> " +
			"arguments=ArgumentList!(argument=StringExpression<\"pelt), (>)))",
		"LocalStatement(name=Name<after> value=NumberExpression<1>)",
		"LocalStatement(name=Name<s> value=StringExpression<[[ never ) closed>)",
	}, dumpStatements(snapshot))

	var malformed []string
	for _, scanned := range snapshot.Tokens() {
		if scanned.Malformed {
			malformed = append(malformed, scanned.Text)
		}
	}
	assert.Equal(t, []string{"\"pelt), (", "[[ never ) closed"}, malformed)
	assert.True(t, findNode(snapshot.Root(), NodeStringExpression).Incomplete())

	unterminated := mustParseSyntax(t, "local a = 1 --[[ never ( closed")
	assert.Equal(t, []string{"LocalStatement(name=Name<a> value=NumberExpression<1>)"}, dumpStatements(unterminated))
	assert.False(t, unterminated.Complete())
	comment, ok := unterminated.CommentAt(unterminated.SourceMap().Len())
	require.True(t, ok)
	assert.True(t, comment.Unterminated)

	numbers := mustParseSyntax(t, "local a = 0x local b = 3x4 local c = 1e+ local d = '\\q' local e = 5")
	assert.Equal(t, []string{
		"LocalStatement(name=Name<a> value=NumberExpression<0x>)",
		"LocalStatement(name=Name<b> value=NumberExpression<3x4>)",
		"LocalStatement(name=Name<c> value=NumberExpression<1e+>)",
		"LocalStatement(name=Name<d> value=StringExpression<'\\q'>)",
		"LocalStatement(name=Name<e> value=NumberExpression<5>)",
	}, dumpStatements(numbers))
	assert.Equal(t, 4, numbers.RecoveryCount())

	rejectedByCompiler := mustParseSyntax(t, `local a = "\300" local b = 1`)
	require.Error(t, strictParseError(`local a = "\300" local b = 1`, false))
	assert.False(t, rejectedByCompiler.Complete())
	assert.Equal(t, []NodeKind{NodeLocalStatement, NodeLocalStatement}, statementKinds(rootBlock(rejectedByCompiler)))
}

func TestSyntaxSnapshotTokensCoverTheSource(t *testing.T) {
	source := "local s = \"😀\"\r\nreturn s .. 'e\u0301' -- note\r\n$ x"
	snapshot := mustParseSyntax(t, source)

	var texts []string
	var kinds []TokenKind
	previousEnd := 0
	for index, scanned := range snapshot.Tokens() {
		assert.Equal(t, scanned, snapshot.Token(index))
		assert.GreaterOrEqual(t, scanned.Span.Start, previousEnd)
		assert.Equal(t, source[scanned.Span.Start:scanned.Span.End], scanned.Text)
		previousEnd = scanned.Span.End
		texts = append(texts, scanned.Text)
		kinds = append(kinds, scanned.Kind)
	}
	assert.Equal(t, []string{"local", "s", "=", "\"😀\"", "return", "s", "..", "'e\u0301'", "$", "x"}, texts)
	assert.Equal(t, []TokenKind{
		TokenKeyword, TokenIdentifier, TokenPunctuation, TokenString, TokenKeyword,
		TokenIdentifier, TokenPunctuation, TokenString, TokenInvalid, TokenIdentifier,
	}, kinds)
	assert.Equal(t, len(texts), snapshot.TokenCount())

	returnRange, err := snapshot.SourceMap().SpanToRange(snapshot.Token(4).Span)
	require.NoError(t, err)
	assert.Equal(t, Range{Start: Position{1, 0}, End: Position{1, 6}}, returnRange)
	stringRange, err := snapshot.SourceMap().SpanToRange(snapshot.Token(3).Span)
	require.NoError(t, err)
	assert.Equal(t, Range{Start: Position{0, 10}, End: Position{0, 14}}, stringRange)

	index, ok := snapshot.TokenEndingAt(snapshot.Token(1).Span.End)
	require.True(t, ok)
	assert.Equal(t, 1, index)
	_, ok = snapshot.TokenAt(snapshot.Token(1).Span.End)
	assert.False(t, ok, "whitespace holds no token")
	_, ok = snapshot.TokenAt(len(source))
	assert.False(t, ok)
	assert.Panics(t, func() { snapshot.Token(snapshot.TokenCount()) })
}

func TestSyntaxSnapshotLocatesNodes(t *testing.T) {
	source := "local hunt = ctx.player:quest(quests.hunt)"
	snapshot := mustParseSyntax(t, source)

	node := snapshot.NodeAt(strings.Index(source, "player") + 2)
	require.NotNil(t, node)
	assert.Equal(t, NodeName, node.Kind())
	assert.Equal(t, "player", node.Text())
	assert.Equal(t, NodeMemberExpression, node.Parent().Kind())

	node = snapshot.NodeAt(strings.Index(source, "(quests"))
	assert.Equal(t, NodeArgumentList, node.Kind())
	first, end := node.TokenRange()
	assert.Equal(t, "(", snapshot.Token(first).Text)
	assert.Equal(t, ")", snapshot.Token(end-1).Text)

	assert.Equal(t, NodeLocalStatement, snapshot.NodeAt(strings.Index(source, " =")).Kind())
	assert.Equal(t, NodeChunk, snapshot.NodeAt(len(source)).Kind())
	assert.Nil(t, snapshot.NodeAt(-1))
	assert.Nil(t, snapshot.NodeAt(len(source)+1))

	root := snapshot.Root()
	assert.Nil(t, root.Parent())
	assert.Equal(t, RoleNone, root.Role())
	assert.Equal(t, Span{Start: 0, End: len(source)}, root.Span())
	for node := range root.Walk() {
		for child := range node.Children() {
			assert.Same(t, node, child.Parent())
		}
	}
}

func TestSyntaxSnapshotHonorsReservedGlobal(t *testing.T) {
	source := "global = 1"
	soft, err := ParseSyntax([]byte(source), SyntaxOptions{})
	require.NoError(t, err)
	assert.True(t, soft.Complete())
	assert.Equal(t, TokenIdentifier, soft.Token(0).Kind)

	reserved, err := ParseSyntax([]byte(source), SyntaxOptions{ReservedGlobal: true})
	require.NoError(t, err)
	require.Error(t, strictParseError(source, true))
	assert.False(t, reserved.Complete())
	assert.Equal(t, TokenKeyword, reserved.Token(0).Kind)
	assert.True(t, reserved.Options().ReservedGlobal)
}

func TestParseSyntaxRejectsInputAtTheBoundary(t *testing.T) {
	_, err := ParseSyntax([]byte("return 1"), SyntaxOptions{MaxSourceBytes: 7})
	var tooLarge *SourceTooLargeError
	require.ErrorAs(t, err, &tooLarge)
	assert.Equal(t, 7, tooLarge.Limit)
	assert.Equal(t, 8, tooLarge.Actual)

	snapshot, err := ParseSyntax([]byte("return 1"), SyntaxOptions{MaxSourceBytes: 8})
	require.NoError(t, err)
	assert.True(t, snapshot.Complete())

	_, err = ParseSyntax([]byte(strings.Repeat(" ", 16*1024+1)), SyntaxOptions{})
	require.ErrorAs(t, err, &tooLarge)
	assert.Equal(t, 16*1024, tooLarge.Limit)

	_, err = ParseSyntax([]byte("return '\xff'"), SyntaxOptions{})
	require.ErrorIs(t, err, ErrSourceNotUTF8)

	_, err = ParseSyntax(nil, SyntaxOptions{MaxSourceBytes: -1})
	require.ErrorIs(t, err, ErrInvalidSyntaxOptions)
	_, err = ParseSyntax(nil, SyntaxOptions{MaxDepth: -1})
	require.ErrorIs(t, err, ErrInvalidSyntaxOptions)

	empty, err := ParseSyntax(nil, SyntaxOptions{})
	require.NoError(t, err)
	assert.True(t, empty.Complete())
	assert.Equal(t, "Chunk(body=Block)", dumpNode(empty.Root()))
	assert.Equal(t, DefaultMaxSyntaxDepth, empty.Options().MaxDepth)
}

func TestSyntaxSnapshotSurfacesTheDepthLimit(t *testing.T) {
	nested := strings.Repeat("(", 40) + "1" + strings.Repeat(")", 40)
	source := "local before = 1\nlocal deep = " + nested + "\nlocal after = 2\n"

	within, err := ParseSyntax([]byte(source), SyntaxOptions{MaxDepth: 200})
	require.NoError(t, err)
	assert.True(t, within.Complete())
	assert.False(t, within.DepthLimitExceeded())

	limited, err := ParseSyntax([]byte(source), SyntaxOptions{MaxDepth: 20})
	require.NoError(t, err)
	assert.True(t, limited.DepthLimitExceeded())
	assert.False(t, limited.Complete())
	assert.Equal(t, within.TokenCount(), limited.TokenCount(), "the limit never drops tokens")

	depthRecoveries := 0
	for recovery := range limited.Recoveries() {
		if recovery.Kind == RecoveryDepthLimit {
			depthRecoveries++
		}
	}
	assert.Equal(t, 1, depthRecoveries)

	kinds := statementKinds(rootBlock(limited))
	assert.Equal(t, NodeLocalStatement, kinds[0])
	assert.Equal(t, NodeLocalStatement, kinds[len(kinds)-1])
	assert.Equal(t, "local after = 2", rootBlock(limited).Child(len(kinds)-1).Text())
}

func TestSyntaxSnapshotBoundsNestingLikeTheCompiler(t *testing.T) {
	for _, source := range []string{
		"local x = " + strings.Repeat("1+", 2000) + "1",
		"local x = " + strings.Repeat("a.", 2000) + "a",
		"f" + strings.Repeat("()", 2000),
		"return " + strings.Repeat("(", 100) + "1" + strings.Repeat(")", 100),
		strings.Repeat("do ", 100) + strings.Repeat("end ", 100),
	} {
		require.NoError(t, strictParseError(source, false))
		snapshot := mustParseSyntax(t, source)
		assert.True(t, snapshot.Complete(), "%.40q: %v", source, recoveryMessages(snapshot))
	}
	for _, source := range []string{
		"return " + strings.Repeat("(", 500) + "1" + strings.Repeat(")", 500),
		strings.Repeat("do ", 500) + strings.Repeat("end ", 500),
		"return " + strings.Repeat("{", 500) + strings.Repeat("}", 500),
		"return " + strings.Repeat("not ", 500) + "1",
		"return " + strings.Repeat("a..", 500) + "a",
	} {
		require.Error(t, strictParseError(source, false))
		snapshot := mustParseSyntax(t, source)
		assert.True(t, snapshot.DepthLimitExceeded(), "%.40q", source)
	}
}

func TestSyntaxSnapshotIsDeterministicAndIsolated(t *testing.T) {
	source := []byte("local a = 1\nctx.player.\nbag:take(\nfunction f(\nreturn $ 2\n")
	first, err := ParseSyntax(source, SyntaxOptions{})
	require.NoError(t, err)
	firstDump := dumpNode(first.Root())
	firstRecoveries := recoveryMessages(first)

	for index := range source {
		source[index] = ' '
	}
	other, err := ParseSyntax([]byte("return 1"), SyntaxOptions{})
	require.NoError(t, err)
	assert.True(t, other.Complete())

	assert.Equal(t, firstDump, dumpNode(first.Root()), "a snapshot keeps its own copy of the source")
	second := mustParseSyntax(t, first.Source())
	assert.Equal(t, firstDump, dumpNode(second.Root()))
	assert.Equal(t, firstRecoveries, recoveryMessages(second))
	assert.NotEmpty(t, firstRecoveries)
}

// requireWellFormed checks the structural guarantees every snapshot gives,
// whatever its source. It runs on fuzz inputs, so it asserts only on failure.
func requireWellFormed(t testing.TB, snapshot *SyntaxSnapshot) {
	t.Helper()
	source := snapshot.Source()
	check := func(condition bool, format string, arguments ...any) {
		if !condition {
			t.Helper()
			require.FailNowf(t, "malformed snapshot", format+"\nsource: %q", append(arguments, source)...)
		}
	}

	// Tokens and comments are ordered, disjoint and account for every byte
	// that is not whitespace.
	covered := make([]bool, len(source))
	cover := func(span Span, what string) {
		check(span.Start < span.End && span.Start >= 0 && span.End <= len(source), "%s span %+v", what, span)
		for offset := span.Start; offset < span.End; offset++ {
			check(!covered[offset], "%s overlaps at offset %d", what, offset)
			covered[offset] = true
		}
	}
	previousEnd := 0
	for index, scanned := range snapshot.Tokens() {
		check(scanned.Span.Start >= previousEnd, "token %d is out of order", index)
		previousEnd = scanned.Span.End
		cover(scanned.Span, "token")
		check(scanned.Text == source[scanned.Span.Start:scanned.Span.End], "token %d text", index)
		check(utf8.ValidString(scanned.Text), "token %d splits a rune", index)
	}
	previousEnd = 0
	for comment := range snapshot.Comments() {
		check(comment.Span.Start >= previousEnd, "comment %+v is out of order", comment.Span)
		previousEnd = comment.Span.End
		cover(comment.Span, "comment")
	}
	for offset, isCovered := range covered {
		check(isCovered || strings.IndexByte(" \t\n\r\v\f", source[offset]) >= 0, "offset %d belongs to nothing", offset)
	}

	root := snapshot.Root()
	check(root.Kind() == NodeChunk, "root kind %s", root.Kind())
	check(root.Span() == Span{Start: 0, End: len(source)}, "root span %+v", root.Span())
	missingCount := 0
	owners := make([]*Node, snapshot.TokenCount())
	for node := range root.Walk() {
		for index := range node.OwnTokens() {
			owners[index] = node
		}
		span := node.Span()
		first, end := node.TokenRange()
		check(span.Start <= span.End, "%s span %+v", node.Kind(), span)
		check(first <= end && end <= snapshot.TokenCount(), "%s tokens [%d, %d)", node.Kind(), first, end)
		if node.Missing() {
			missingCount++
			check(span.Empty() && node.Incomplete() && node.ChildCount() == 0, "missing node %+v", span)
			found := snapshot.NodeAt(span.Start)
			check(found.Missing() && found.Span() == span, "NodeAt(%d) misses the missing node", span.Start)
		}
		childEnd := span.Start
		childTokenEnd := first
		incompleteChild := false
		for child := range node.Children() {
			childSpan := child.Span()
			childFirst, childLast := child.TokenRange()
			check(child.Parent() == node, "%s has the wrong parent", child.Kind())
			check(childSpan.Start >= childEnd && childSpan.End <= span.End, "%s %+v escapes %s %+v", child.Kind(), childSpan, node.Kind(), span)
			check(childFirst >= childTokenEnd && childLast <= end, "%s tokens escape %s", child.Kind(), node.Kind())
			childEnd = childSpan.End
			childTokenEnd = childLast
			incompleteChild = incompleteChild || child.Incomplete()
		}
		check(node.Incomplete() || (!incompleteChild && !node.Unterminated()), "%s hides an incomplete part", node.Kind())
	}
	// Semantic tokens visit the owners in token order, including across
	// gaps and missing nodes in an incomplete document.
	owner := root
	for index, expected := range owners {
		owner = owner.tokenOwner(index)
		check(owner == expected, "wrong owner of token %d", index)
	}
	check(snapshot.Complete() == !root.Incomplete(), "complete %t but root incomplete %t", snapshot.Complete(), root.Incomplete())
	check(snapshot.Complete() || snapshot.RecoveryCount() > 0, "incomplete without a recovery")
	check(missingCount == 0 || !snapshot.Complete(), "complete with missing nodes")
	check(!snapshot.DepthLimitExceeded() || !snapshot.Complete(), "complete past the depth limit")
	previousStart := 0
	for recovery := range snapshot.Recoveries() {
		check(recovery.Span.Start >= previousStart && recovery.Span.Start <= recovery.Span.End && recovery.Span.End <= len(source), "recovery span %+v", recovery.Span)
		previousStart = recovery.Span.Start
		check(recovery.Message != "" && recovery.Kind >= RecoveryMissing && recovery.Kind <= RecoveryDepthLimit, "recovery %+v", recovery)
		_, err := snapshot.SourceMap().SpanToRange(recovery.Span)
		check(err == nil, "recovery span %+v: %v", recovery.Span, err)
	}
}

// requireAgreesWithCompiler checks that a snapshot is complete exactly when
// the compiler's parser accepts the source.
func requireAgreesWithCompiler(t testing.TB, snapshot *SyntaxSnapshot, reservedGlobal bool) {
	t.Helper()
	strictErr := strictParseError(snapshot.Source(), reservedGlobal)
	if snapshot.DepthLimitExceeded() {
		return
	}
	var parseErr parsing.Error
	if errors.As(strictErr, &parseErr) && parseErr.Message == "too many syntax levels" {
		return
	}
	if strictErr == nil {
		require.True(t, snapshot.Complete(), "compiler accepts but snapshot recovered: %v\n%s", recoveryMessages(snapshot), snapshot.Source())
	} else {
		require.False(t, snapshot.Complete(), "compiler rejects (%v) but snapshot is complete\n%s", strictErr, snapshot.Source())
	}
}

var syntaxSeeds = []string{
	"local a <const>, b = 1, 'two'\nreturn a .. b",
	"function npc.on_option_chosen(ctx, option)\n  local hunt = ctx.player:quest(quests.hunt)\n  hunt:advance()\n  return pages.thanks\nend\nreturn npc",
	"local bag = ctx.player.bag\nbag:take(items.pelt, 1)",
	"for i = 1, 10 do if i % 2 == 0 then goto continue end print(i) ::continue:: end",
	"local t = {1, x = 2, [3] = 4; f(), [[long]], \"s\\n\"}\nwhile #t > 0 do t[#t] = nil end",
	"repeat local x = f() until x or not y -- done\n--[==[ long\ncomment ]==] return",
	"global x, y = 1\nglobal function f(...rest) return ... end\nglobal <const> *",
	"local s = '😀' .. \"e\u0301\"\r\nreturn s:len(), 0x1F, 1e10, .5, 3 // 2, 1 << 2, ~1, a ~= b",
	"ctx.player.",
	"bag:take(",
	"local f = function(a, b",
	"x = $ + @ 'unterminated\ny = [[open",
	"return ((((1))))",
	"if a then elseif b then else end",
	"A{!%",
	"bag:take(\nafter = 2\nreturn after",
	"local x = 1 +\nctx.player.count = 2\nx = {a =\nb = 2}",
	"x = {$ + 1, ! * 2} f(@ .. 'a')",
}

func TestSyntaxSnapshotAgreesWithCompilerOnEveryTruncation(t *testing.T) {
	for _, seed := range syntaxSeeds {
		for end := 0; end <= len(seed); end++ {
			if end < len(seed) && !utf8.RuneStart(seed[end]) {
				continue
			}
			for _, reservedGlobal := range []bool{false, true} {
				snapshot, err := ParseSyntax([]byte(seed[:end]), SyntaxOptions{ReservedGlobal: reservedGlobal})
				require.NoError(t, err)
				requireWellFormed(t, snapshot)
				requireAgreesWithCompiler(t, snapshot, reservedGlobal)
			}
		}
	}
}

func TestSyntaxSnapshotAgreesWithCompilerOnLuaTestSuite(t *testing.T) {
	directory := filepath.Join("..", "..", "conformance", "testdata", "lua-5.5.0-tests")
	files, err := filepath.Glob(filepath.Join(directory, "*.lua"))
	require.NoError(t, err)
	if len(files) == 0 {
		t.Skip("the Lua test suite lives in the conformance module and is absent from this checkout")
	}
	checked := 0
	for _, file := range files {
		source, err := os.ReadFile(file)
		require.NoError(t, err)
		if !utf8.Valid(source) {
			continue
		}
		checked++
		lines := strings.SplitAfter(string(source), "\n")
		stride := max(1, len(lines)/40)
		for count := stride; ; count += stride {
			count = min(count, len(lines))
			prefix := strings.Join(lines[:count], "")
			snapshot, err := ParseSyntax([]byte(prefix), SyntaxOptions{MaxSourceBytes: len(source)})
			require.NoError(t, err, file)
			requireAgreesWithCompiler(t, snapshot, false)
			if count == len(lines) {
				requireWellFormed(t, snapshot)
				break
			}
		}
	}
	assert.Positive(t, checked)
}

func FuzzSyntaxSnapshot(f *testing.F) {
	for _, seed := range syntaxSeeds {
		f.Add(seed, false, 0)
		f.Add(seed, true, 12)
	}
	f.Add(strings.Repeat("(", 600), false, 0)
	f.Add(strings.Repeat("do ", 600), false, 0)
	f.Add(strings.Repeat("{", 300)+strings.Repeat("f(", 300), false, 30)
	f.Add("return "+strings.Repeat("a..", 600), false, 0)
	f.Add(strings.Repeat("function f() if a then ", 300), true, 0)
	f.Fuzz(func(t *testing.T, source string, reservedGlobal bool, maxDepth int) {
		options := SyntaxOptions{ReservedGlobal: reservedGlobal, MaxSourceBytes: 1 << 20, MaxDepth: max(0, maxDepth%1024)}
		snapshot, err := ParseSyntax([]byte(source), options)
		if !utf8.ValidString(source) {
			require.ErrorIs(t, err, ErrSourceNotUTF8)
			return
		}
		require.NoError(t, err)
		requireWellFormed(t, snapshot)
		requireAgreesWithCompiler(t, snapshot, reservedGlobal)

		again, err := ParseSyntax([]byte(source), options)
		require.NoError(t, err)
		require.Equal(t, dumpNode(snapshot.Root()), dumpNode(again.Root()))
		require.Equal(t, recoveryMessages(snapshot), recoveryMessages(again))
	})
}

func BenchmarkParseSyntax(b *testing.B) {
	hook := "function npc.on_option_chosen(ctx, option)\n  local hunt = ctx.player:quest(quests.hunt)\n" +
		"  if option == options.hand_over then\n    ctx.player.bag:take(items.pelt, 1) -- hand it over\n    hunt:advance()\n  end\n" +
		"  return pages.thanks\nend\n"
	source := []byte("local npc = {}\n" + strings.Repeat(hook, 16*1024/len(hook)-1) + "return npc\n")
	b.SetBytes(int64(len(source)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ParseSyntax(source, SyntaxOptions{}); err != nil {
			b.Fatal(err)
		}
	}
}
