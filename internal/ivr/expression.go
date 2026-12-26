package ivr

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// exprValue is one evaluated expression value.
type exprValue struct {
	kind    exprKind
	str     string
	num     float64
	boolean bool
	list    []exprValue
	missing bool
}

type exprKind int

const (
	exprString exprKind = iota
	exprNumber
	exprBool
	exprList
)

func stringValue(value string) exprValue { return exprValue{kind: exprString, str: value} }

func numericValue(value float64) exprValue { return exprValue{kind: exprNumber, num: value} }

func boolValue(value bool) exprValue { return exprValue{kind: exprBool, boolean: value} }

func (v exprValue) text() string {
	switch v.kind {
	case exprString:
		return v.str
	case exprNumber:
		return strconv.FormatFloat(v.num, 'f', -1, 64)
	case exprBool:
		if v.boolean {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func (v exprValue) truth() (bool, error) {
	switch v.kind {
	case exprBool:
		return v.boolean, nil
	case exprString:
		return v.str != "" && !v.missing, nil
	default:
		return false, errors.New("value is not a boolean")
	}
}

type exprNode interface {
	eval(scope *Scope) (exprValue, error)
	collectRefs(refs *[]string)
	validate() error
}

type literalNode struct{ value exprValue }

func (n *literalNode) eval(*Scope) (exprValue, error) { return n.value, nil }
func (n *literalNode) collectRefs(*[]string)          {}
func (n *literalNode) validate() error                { return nil }

type refNode struct{ name string }

func (n *refNode) eval(scope *Scope) (exprValue, error) {
	value, _ := scope.Lookup(n.name)
	if !scope.Has(n.name) {
		return exprValue{kind: exprString, str: value, missing: true}, nil
	}
	if !strings.HasPrefix(n.name, "call.") {
		switch scope.Type(n.name) {
		case "number":
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
				return numericValue(parsed), nil
			}
		case "bool":
			switch value {
			case "true":
				return boolValue(true), nil
			case "false":
				return boolValue(false), nil
			}
		}
	}
	return stringValue(value), nil
}
func (n *refNode) collectRefs(refs *[]string) { *refs = append(*refs, n.name) }
func (n *refNode) validate() error            { return nil }

type listNode struct{ items []exprNode }

func (n *listNode) eval(scope *Scope) (exprValue, error) {
	items := make([]exprValue, 0, len(n.items))
	for _, item := range n.items {
		value, err := item.eval(scope)
		if err != nil {
			return exprValue{}, err
		}
		items = append(items, value)
	}
	return exprValue{kind: exprList, list: items}, nil
}
func (n *listNode) collectRefs(refs *[]string) {
	for _, item := range n.items {
		item.collectRefs(refs)
	}
}
func (n *listNode) validate() error {
	for _, item := range n.items {
		if err := item.validate(); err != nil {
			return err
		}
	}
	return nil
}

type unaryNode struct {
	op   string
	name string
	arg  exprNode
}

func (n *unaryNode) collectRefs(refs *[]string) { n.arg.collectRefs(refs) }
func (n *unaryNode) validate() error            { return n.arg.validate() }
func (n *unaryNode) eval(scope *Scope) (exprValue, error) {
	value, err := n.arg.eval(scope)
	if err != nil {
		return exprValue{}, err
	}
	switch n.op {
	case "not":
		truth, err := value.truth()
		if err != nil {
			return exprValue{}, err
		}
		return boolValue(!truth), nil
	case "func":
		switch n.name {
		case "empty":
			return boolValue(value.missing || value.text() == ""), nil
		case "exists":
			return boolValue(!value.missing), nil
		case "len", "length":
			return numericValue(float64(len([]rune(value.text())))), nil
		default:
			return exprValue{}, fmt.Errorf("unknown function %q", n.name)
		}
	default:
		return exprValue{}, fmt.Errorf("unknown unary operator %q", n.op)
	}
}

type binaryNode struct {
	op       string
	left     exprNode
	right    exprNode
	compiled *regexp.Regexp
}

func (n *binaryNode) collectRefs(refs *[]string) {
	n.left.collectRefs(refs)
	n.right.collectRefs(refs)
}
func (n *binaryNode) validate() error {
	if err := n.left.validate(); err != nil {
		return err
	}
	if err := n.right.validate(); err != nil {
		return err
	}
	if n.op == "matches" && n.compiled == nil {
		if literal, ok := n.right.(*literalNode); ok && literal.value.kind == exprString {
			compiled, err := regexp.Compile(literal.value.str)
			if err != nil {
				return fmt.Errorf("invalid regexp: %v", err)
			}
			n.compiled = compiled
		}
	}
	return nil
}

func (n *binaryNode) eval(scope *Scope) (exprValue, error) {
	left, err := n.left.eval(scope)
	if err != nil {
		return exprValue{}, err
	}
	if n.op == "and" || n.op == "or" {
		leftTruth, err := left.truth()
		if err != nil {
			return exprValue{}, err
		}
		if n.op == "and" && !leftTruth {
			return boolValue(false), nil
		}
		if n.op == "or" && leftTruth {
			return boolValue(true), nil
		}
		right, err := n.right.eval(scope)
		if err != nil {
			return exprValue{}, err
		}
		rightTruth, err := right.truth()
		if err != nil {
			return exprValue{}, err
		}
		return boolValue(rightTruth), nil
	}
	right, err := n.right.eval(scope)
	if err != nil {
		return exprValue{}, err
	}
	switch n.op {
	case "==", "!=":
		equal := exprEqual(left, right)
		if n.op == "!=" {
			equal = !equal
		}
		return boolValue(equal), nil
	case "<", "<=", ">", ">=":
		cmp, err := exprCompare(left, right)
		if err != nil {
			return exprValue{}, err
		}
		switch n.op {
		case "<":
			return boolValue(cmp < 0), nil
		case "<=":
			return boolValue(cmp <= 0), nil
		case ">":
			return boolValue(cmp > 0), nil
		default:
			return boolValue(cmp >= 0), nil
		}
	case "matches":
		if right.kind != exprString {
			return exprValue{}, errors.New("matches needs a string pattern")
		}
		compiled := n.compiled
		if compiled == nil {
			var err error
			compiled, err = regexp.Compile(right.str)
			if err != nil {
				return exprValue{}, fmt.Errorf("invalid regexp: %v", err)
			}
		}
		return boolValue(compiled.MatchString(left.text())), nil
	case "in":
		if right.kind != exprList {
			return exprValue{}, errors.New("in needs a list on the right side")
		}
		for _, item := range right.list {
			if exprEqual(left, item) {
				return boolValue(true), nil
			}
		}
		return boolValue(false), nil
	default:
		return exprValue{}, fmt.Errorf("unknown operator %q", n.op)
	}
}

func numericOperands(left, right exprValue) (float64, float64, bool) {
	if left.kind != exprNumber || right.kind != exprNumber {
		return 0, 0, false
	}
	return left.num, right.num, true
}

func exprEqual(left, right exprValue) bool {
	if left.kind == exprList || right.kind == exprList {
		if left.kind != exprList || right.kind != exprList || len(left.list) != len(right.list) {
			return false
		}
		for i := range left.list {
			if !exprEqual(left.list[i], right.list[i]) {
				return false
			}
		}
		return true
	}
	if left.kind != right.kind {
		return false
	}
	switch left.kind {
	case exprNumber:
		return left.num == right.num
	case exprBool:
		return left.boolean == right.boolean
	default:
		return left.str == right.str
	}
}

func exprCompare(left, right exprValue) (int, error) {
	if left.kind == exprList || right.kind == exprList {
		return 0, errors.New("lists cannot be ordered")
	}
	if left.kind != right.kind {
		return 0, fmt.Errorf("cannot compare %s with %s", exprKindName(left.kind), exprKindName(right.kind))
	}
	if left.kind == exprNumber {
		switch {
		case left.num < right.num:
			return -1, nil
		case left.num > right.num:
			return 1, nil
		default:
			return 0, nil
		}
	}
	return strings.Compare(left.text(), right.text()), nil
}

func exprKindName(kind exprKind) string {
	switch kind {
	case exprNumber:
		return "number"
	case exprBool:
		return "bool"
	case exprList:
		return "list"
	default:
		return "string"
	}
}

type funcNode struct {
	name string
	args []exprNode
}

func (n *funcNode) collectRefs(refs *[]string) {
	for _, arg := range n.args {
		arg.collectRefs(refs)
	}
}
func (n *funcNode) validate() error {
	arity := map[string]int{
		"empty": 1, "exists": 1, "len": 1, "length": 1,
		"starts_with": 2, "ends_with": 2, "contains": 2, "in_list": 1,
	}[n.name]
	if arity == 0 {
		return fmt.Errorf("unknown function %q", n.name)
	}
	if len(n.args) != arity {
		return fmt.Errorf("function %s expects %d argument(s)", n.name, arity)
	}
	for _, arg := range n.args {
		if err := arg.validate(); err != nil {
			return err
		}
	}
	if n.name == "in_list" {
		literal, ok := n.args[0].(*literalNode)
		if !ok || literal.value.kind != exprString {
			return errors.New("in_list needs a literal list name")
		}
		name := strings.TrimSpace(literal.value.str)
		if name == "" {
			return errors.New("in_list needs a non-empty literal list name")
		}
		if err := patterns["calendar"](name); err != nil {
			return fmt.Errorf("in_list list name %q %v", name, err)
		}
	}
	return nil
}
func (n *funcNode) eval(scope *Scope) (exprValue, error) {
	values := make([]exprValue, 0, len(n.args))
	for _, arg := range n.args {
		value, err := arg.eval(scope)
		if err != nil {
			return exprValue{}, err
		}
		values = append(values, value)
	}
	switch n.name {
	case "empty":
		return boolValue(values[0].missing || values[0].text() == ""), nil
	case "exists":
		return boolValue(!values[0].missing), nil
	case "len", "length":
		return numericValue(float64(len([]rune(values[0].text())))), nil
	case "starts_with":
		return boolValue(strings.HasPrefix(values[0].text(), values[1].text())), nil
	case "ends_with":
		return boolValue(strings.HasSuffix(values[0].text(), values[1].text())), nil
	case "contains":
		return boolValue(strings.Contains(values[0].text(), values[1].text())), nil
	case "in_list":
		if scope.lists == nil {
			return exprValue{}, errors.New("caller list resolver is not configured")
		}
		name := strings.TrimSpace(values[0].text())
		member, found, err := scope.lists.InCallerList(scope.call.Domain, name, scope.call.CallerNumber)
		if err != nil {
			return exprValue{}, err
		}
		if !found {
			return exprValue{}, fmt.Errorf("caller list %q not found", name)
		}
		return boolValue(member), nil
	default:
		return exprValue{}, fmt.Errorf("unknown function %q", n.name)
	}
}

// ParsedExpression is a validated expression ready for runtime evaluation.
type ParsedExpression struct {
	root     exprNode
	refs     []string
	listRefs []string
}

func (p *ParsedExpression) References() []string {
	if p == nil {
		return nil
	}
	return append([]string(nil), p.refs...)
}

// ListRefs lists the caller-list names used by in_list("name") calls.
func (p *ParsedExpression) ListRefs() []string {
	if p == nil {
		return nil
	}
	return append([]string(nil), p.listRefs...)
}

func collectListRefs(node exprNode, refs *[]string) {
	switch n := node.(type) {
	case *listNode:
		for _, item := range n.items {
			collectListRefs(item, refs)
		}
	case *unaryNode:
		collectListRefs(n.arg, refs)
	case *binaryNode:
		collectListRefs(n.left, refs)
		collectListRefs(n.right, refs)
	case *funcNode:
		if n.name == "in_list" && len(n.args) == 1 {
			if literal, ok := n.args[0].(*literalNode); ok && literal.value.kind == exprString {
				*refs = append(*refs, strings.TrimSpace(literal.value.str))
			}
		}
		for _, arg := range n.args {
			collectListRefs(arg, refs)
		}
	}
}

// ExpressionListRefs parses an expression and returns its in_list list names.
// A malformed expression has no extractable refs; node validation reports it.
func ExpressionListRefs(text string) []string {
	parsed, err := ParseExpression(text)
	if err != nil {
		return nil
	}
	return parsed.ListRefs()
}

func (p *ParsedExpression) Eval(scope *Scope) (bool, error) {
	if p == nil || p.root == nil {
		return false, errors.New("expression is empty")
	}
	value, err := p.root.eval(scope)
	if err != nil {
		return false, err
	}
	return value.truth()
}

// ParseExpression parses the small side-effect-free expression language used
// by the expression node.
func ParseExpression(text string) (*ParsedExpression, error) {
	tokens, err := lexExpression(text)
	if err != nil {
		return nil, err
	}
	parser := &exprParser{tokens: tokens}
	root, err := parser.parseOr()
	if err != nil {
		return nil, err
	}
	if parser.peek().kind != "eof" {
		return nil, fmt.Errorf("unexpected token %q", parser.peek().text)
	}
	if err := root.validate(); err != nil {
		return nil, err
	}
	var refs []string
	root.collectRefs(&refs)
	var listRefs []string
	collectListRefs(root, &listRefs)
	return &ParsedExpression{root: root, refs: refs, listRefs: listRefs}, nil
}

type exprToken struct {
	kind string // ident, string, number, op, punct, eof
	text string
}

func lexExpression(input string) ([]exprToken, error) {
	var tokens []exprToken
	for i := 0; i < len(input); {
		ch := rune(input[i])
		if unicode.IsSpace(ch) {
			i++
			continue
		}
		switch input[i] {
		case '(', ')', '[', ']', ',':
			tokens = append(tokens, exprToken{kind: "punct", text: string(input[i])})
			i++
		case '"':
			j := i + 1
			var builder strings.Builder
			for j < len(input) && input[j] != '"' {
				if input[j] == '\\' && j+1 < len(input) {
					j++
					switch input[j] {
					case 'n':
						builder.WriteByte('\n')
					case 't':
						builder.WriteByte('\t')
					case 'r':
						builder.WriteByte('\r')
					case '\\', '"':
						builder.WriteByte(input[j])
					default:
						// Preserve unknown escapes such as \d and \. for
						// regular expression patterns instead of silently
						// dropping the backslash.
						builder.WriteByte('\\')
						builder.WriteByte(input[j])
					}
					j++
					continue
				}
				builder.WriteByte(input[j])
				j++
			}
			if j >= len(input) {
				return nil, errors.New("unterminated string literal")
			}
			tokens = append(tokens, exprToken{kind: "string", text: builder.String()})
			i = j + 1
		case '=', '!', '<', '>':
			if i+1 < len(input) && (input[i+1] == '=' || (input[i] == '=' && input[i+1] == '=')) {
				op := input[i : i+2]
				if op == "==" || op == "!=" || op == "<=" || op == ">=" || op == "<" || op == ">" {
					tokens = append(tokens, exprToken{kind: "op", text: op})
					i += 2
					continue
				}
			}
			if input[i] == '!' {
				return nil, errors.New("unexpected '!' (use 'not')")
			}
			if i+1 < len(input) && input[i+1] == '=' {
				tokens = append(tokens, exprToken{kind: "op", text: input[i : i+2]})
				i += 2
				continue
			}
			tokens = append(tokens, exprToken{kind: "op", text: string(input[i])})
			i++
		default:
			if unicode.IsDigit(ch) || (input[i] == '-' && i+1 < len(input) && unicode.IsDigit(rune(input[i+1]))) {
				j := i + 1
				for j < len(input) && (unicode.IsDigit(rune(input[j])) || input[j] == '.') {
					j++
				}
				text := input[i:j]
				if _, err := strconv.ParseFloat(text, 64); err != nil {
					return nil, fmt.Errorf("invalid number %q", text)
				}
				tokens = append(tokens, exprToken{kind: "number", text: text})
				i = j
				continue
			}
			if unicode.IsLetter(ch) || input[i] == '_' {
				j := i + 1
				for j < len(input) {
					r := rune(input[j])
					if unicode.IsLetter(r) || unicode.IsDigit(r) || input[j] == '_' || input[j] == '.' {
						j++
						continue
					}
					break
				}
				word := input[i:j]
				switch word {
				case "and", "or", "not", "in", "matches":
					tokens = append(tokens, exprToken{kind: "op", text: word})
				case "true", "false":
					tokens = append(tokens, exprToken{kind: "bool", text: word})
				default:
					tokens = append(tokens, exprToken{kind: "ident", text: word})
				}
				i = j
				continue
			}
			return nil, fmt.Errorf("unexpected character %q", input[i])
		}
	}
	tokens = append(tokens, exprToken{kind: "eof"})
	return tokens, nil
}

type exprParser struct {
	tokens []exprToken
	pos    int
}

func (p *exprParser) peek() exprToken { return p.tokens[p.pos] }
func (p *exprParser) next() exprToken {
	token := p.tokens[p.pos]
	p.pos++
	return token
}

func (p *exprParser) parseOr() (exprNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == "op" && p.peek().text == "or" {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &binaryNode{op: "or", left: left, right: right}
	}
	return left, nil
}

func (p *exprParser) parseAnd() (exprNode, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == "op" && p.peek().text == "and" {
		p.next()
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = &binaryNode{op: "and", left: left, right: right}
	}
	return left, nil
}

func (p *exprParser) parseNot() (exprNode, error) {
	if p.peek().kind == "op" && p.peek().text == "not" {
		p.next()
		arg, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return &unaryNode{op: "not", arg: arg}, nil
	}
	return p.parseComparison()
}

func (p *exprParser) parseComparison() (exprNode, error) {
	left, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	token := p.peek()
	if token.kind != "op" {
		return left, nil
	}
	switch token.text {
	case "==", "!=", "<", "<=", ">", ">=", "matches", "in":
		p.next()
		right, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		return &binaryNode{op: token.text, left: left, right: right}, nil
	}
	return left, nil
}

func (p *exprParser) parsePrimary() (exprNode, error) {
	token := p.next()
	switch token.kind {
	case "string":
		return &literalNode{value: stringValue(token.text)}, nil
	case "number":
		parsed, _ := strconv.ParseFloat(token.text, 64)
		return &literalNode{value: numericValue(parsed)}, nil
	case "bool":
		return &literalNode{value: boolValue(token.text == "true")}, nil
	case "ident":
		if p.peek().kind == "punct" && p.peek().text == "(" {
			p.next()
			var args []exprNode
			if !(p.peek().kind == "punct" && p.peek().text == ")") {
				for {
					arg, err := p.parseOr()
					if err != nil {
						return nil, err
					}
					args = append(args, arg)
					if p.peek().kind == "punct" && p.peek().text == "," {
						p.next()
						continue
					}
					break
				}
			}
			if !(p.peek().kind == "punct" && p.peek().text == ")") {
				return nil, errors.New("expected ')' after function arguments")
			}
			p.next()
			return &funcNode{name: token.text, args: args}, nil
		}
		return &refNode{name: token.text}, nil
	case "punct":
		switch token.text {
		case "(":
			inner, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			if !(p.peek().kind == "punct" && p.peek().text == ")") {
				return nil, errors.New("expected ')'")
			}
			p.next()
			return inner, nil
		case "[":
			var items []exprNode
			if !(p.peek().kind == "punct" && p.peek().text == "]") {
				for {
					item, err := p.parseOr()
					if err != nil {
						return nil, err
					}
					items = append(items, item)
					if p.peek().kind == "punct" && p.peek().text == "," {
						p.next()
						continue
					}
					break
				}
			}
			if !(p.peek().kind == "punct" && p.peek().text == "]") {
				return nil, errors.New("expected ']'")
			}
			p.next()
			return &listNode{items: items}, nil
		}
	}
	if token.kind == "eof" {
		return nil, errors.New("unexpected end of expression")
	}
	return nil, fmt.Errorf("unexpected token %q", token.text)
}
