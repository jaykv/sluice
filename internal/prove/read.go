package prove

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// value is an integer, a truth value, or several of them returned together.
type value struct {
	number *linear
	truth  formula
	many   []value
}

// branch is one way through the code: what has to hold to get there, and what comes out.
type branch struct {
	when formula
	out  value
}

// risk is arithmetic that must stay inside an int64 whenever it is reached.
type risk struct {
	when formula
	what string
	l    linear
}

// Program is a set of Go functions, read from source without a Go toolchain.
//
// It understands pure functions of ints and bools: assignment, if, return, + and -, * by a
// constant, / and % by a positive constant, comparison, && || !, min, max, and calls to each
// other. Anything else is an error, because a proof about half a function proves nothing.
type Program struct {
	files     *token.FileSet
	functions map[string]*ast.FuncDecl
	fresh     int
	depth     int
	risks     []risk
}

func NewProgram() *Program {
	return &Program{files: token.NewFileSet(), functions: map[string]*ast.FuncDecl{}}
}

// Add reads the functions of one source file.
func (p *Program) Add(name, source string) error {
	tree, err := parser.ParseFile(p.files, name, source, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	for _, declaration := range tree.Decls {
		if f, ok := declaration.(*ast.FuncDecl); ok && f.Recv == nil {
			p.functions[f.Name.Name] = f
		}
	}
	return nil
}

type env map[string]value

func (e env) with(name string, v value) env {
	out := env{name: v}
	for key, old := range e {
		if key != name {
			out[key] = old
		}
	}
	return out
}

// scope is where an expression stands: in the code, whose arithmetic must not overflow, or in a
// claim about it, whose arithmetic is mathematics.
type scope struct {
	env    env
	inCode bool
}

func (p *Program) unsupported(node ast.Node) error {
	var text strings.Builder
	printer.Fprint(&text, p.files, node)
	return fmt.Errorf("cannot reason about %q", text.String())
}

func numeric(l linear) value  { return value{number: &l} }
func boolean(f formula) value { return value{truth: f} }
func dead(when formula) bool  { return when == truth(false) }

func (p *Program) call(f *ast.FuncDecl, args []value, when formula) ([]branch, error) {
	if p.depth++; p.depth > 100 {
		return nil, fmt.Errorf("%s calls itself too deeply", f.Name.Name)
	}
	defer func() { p.depth-- }()
	inner := env{}
	n := 0
	for _, field := range f.Type.Params.List {
		kind, _ := field.Type.(*ast.Ident)
		if kind == nil || kind.Name != "int" && kind.Name != "int64" && kind.Name != "bool" {
			return nil, fmt.Errorf("%s takes something other than int, int64 and bool", f.Name.Name)
		}
		for _, name := range field.Names {
			if n >= len(args) || (kind.Name == "bool") != (args[n].truth != nil) {
				return nil, fmt.Errorf("wrong arguments for %s", f.Name.Name)
			}
			inner[name.Name] = args[n]
			n++
		}
	}
	if n != len(args) || f.Body == nil {
		return nil, fmt.Errorf("wrong arguments for %s", f.Name.Name)
	}
	return p.block(f.Body.List, scope{inner, true}, when)
}

// block runs statements until every path has returned.
func (p *Program) block(body []ast.Stmt, in scope, when formula) ([]branch, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("a path returns nothing")
	}
	first, rest := body[0], body[1:]
	switch s := first.(type) {
	case *ast.ReturnStmt:
		return p.list(s.Results, in, when)
	case *ast.AssignStmt:
		return p.assign(s, in, when, func(in scope, when formula) ([]branch, error) { return p.block(rest, in, when) })
	case *ast.BlockStmt:
		return p.block(append(append([]ast.Stmt(nil), s.List...), rest...), in, when)
	case *ast.IfStmt:
		if s.Init != nil {
			break
		}
		tests, err := p.expr(s.Cond, in, when)
		if err != nil {
			return nil, err
		}
		no := rest
		if s.Else != nil {
			no = append([]ast.Stmt{s.Else}, rest...)
		}
		var out []branch
		for _, test := range tests {
			for _, way := range []struct {
				when formula
				body []ast.Stmt
			}{
				{and(test.when, test.out.truth), append(append([]ast.Stmt(nil), s.Body.List...), rest...)},
				{and(test.when, test.out.truth.not()), no},
			} {
				if dead(way.when) {
					continue
				}
				more, err := p.block(way.body, in, way.when)
				if err != nil {
					return nil, err
				}
				out = append(out, more...)
			}
		}
		return out, nil
	}
	return nil, p.unsupported(first)
}

func (p *Program) assign(
	s *ast.AssignStmt, in scope, when formula, then func(scope, formula) ([]branch, error),
) ([]branch, error) {
	if s.Tok != token.DEFINE && s.Tok != token.ASSIGN {
		return nil, p.unsupported(s)
	}
	values, err := p.list(s.Rhs, in, when)
	if err != nil {
		return nil, err
	}
	var out []branch
	for _, v := range values {
		parts := v.out.many
		if parts == nil {
			parts = []value{v.out}
		}
		if len(parts) != len(s.Lhs) {
			return nil, p.unsupported(s)
		}
		next := in
		for i, left := range s.Lhs {
			name, ok := left.(*ast.Ident)
			if !ok {
				return nil, p.unsupported(s)
			}
			if name.Name != "_" {
				next.env = next.env.with(name.Name, parts[i])
			}
		}
		more, err := then(next, v.when)
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
	}
	return out, nil
}

// list evaluates expressions in order. One gives its own value, several give them together.
func (p *Program) list(exprs []ast.Expr, in scope, when formula) ([]branch, error) {
	if len(exprs) == 0 {
		return nil, fmt.Errorf("a path returns nothing")
	}
	if len(exprs) == 1 {
		return p.expr(exprs[0], in, when)
	}
	out := []branch{{when: when, out: value{many: []value{}}}}
	for _, e := range exprs {
		var next []branch
		for _, so := range out {
			more, err := p.expr(e, in, so.when)
			if err != nil {
				return nil, err
			}
			for _, m := range more {
				next = append(next, branch{m.when, value{many: append(append([]value{}, so.out.many...), m.out)}})
			}
		}
		out = next
	}
	return out, nil
}

// keep notes that a result of the code's arithmetic has to fit.
func (p *Program) keep(l linear, node ast.Node, in scope, when formula) branch {
	if in.inCode {
		var text strings.Builder
		printer.Fprint(&text, p.files, node)
		p.risks = append(p.risks, risk{when, text.String(), l})
	}
	return branch{when, numeric(l)}
}

func (p *Program) expr(e ast.Expr, in scope, when formula) ([]branch, error) {
	one := func(v value) ([]branch, error) { return []branch{{when, v}}, nil }
	switch n := e.(type) {
	case *ast.ParenExpr:
		return p.expr(n.X, in, when)
	case *ast.BasicLit:
		if amount, err := strconv.ParseInt(n.Value, 0, 64); err == nil && n.Kind == token.INT {
			return one(numeric(number(amount)))
		}
	case *ast.Ident:
		if v, ok := in.env[n.Name]; ok {
			return one(v)
		}
		if n.Name == "true" || n.Name == "false" {
			return one(boolean(truth(n.Name == "true")))
		}
	case *ast.UnaryExpr:
		inner, err := p.expr(n.X, in, when)
		if err != nil {
			return nil, err
		}
		for i, b := range inner {
			switch {
			case n.Op == token.NOT && b.out.truth != nil:
				inner[i].out = boolean(b.out.truth.not())
			case n.Op == token.SUB && b.out.number != nil:
				inner[i] = p.keep(b.out.number.negate(), n, in, b.when)
			default:
				return nil, p.unsupported(e)
			}
		}
		return inner, nil
	case *ast.BinaryExpr:
		if n.Op == token.LAND || n.Op == token.LOR {
			return p.shortCircuit(n.X, n.Y, n.Op == token.LAND, in, when)
		}
		return p.binary(n, in, when)
	case *ast.CallExpr:
		name, ok := n.Fun.(*ast.Ident)
		if !ok {
			break
		}
		if name.Name == "implies" && !in.inCode && len(n.Args) == 2 {
			return p.shortCircuit(&ast.UnaryExpr{Op: token.NOT, X: n.Args[0]}, n.Args[1], false, in, when)
		}
		args, err := p.list(n.Args, in, when)
		if err != nil {
			return nil, err
		}
		var out []branch
		for _, a := range args {
			given := a.out.many
			if given == nil {
				given = []value{a.out}
			}
			more, err := p.apply(name.Name, n, given, in, a.when)
			if err != nil {
				return nil, err
			}
			out = append(out, more...)
		}
		return out, nil
	}
	return nil, p.unsupported(e)
}

func (p *Program) shortCircuit(x, y ast.Expr, isAnd bool, in scope, when formula) ([]branch, error) {
	lefts, err := p.expr(x, in, when)
	if err != nil {
		return nil, err
	}
	var out []branch
	for _, left := range lefts {
		if left.out.truth == nil {
			return nil, p.unsupported(x)
		}
		settles, goesOn := left.out.truth, left.out.truth.not() // || stops at true, && at false
		if isAnd {
			settles, goesOn = goesOn, settles
		}
		if stop := and(left.when, settles); !dead(stop) {
			out = append(out, branch{stop, boolean(truth(!isAnd))})
		}
		if on := and(left.when, goesOn); !dead(on) {
			rights, err := p.expr(y, in, on)
			if err != nil {
				return nil, err
			}
			out = append(out, rights...)
		}
	}
	return out, nil
}

func (p *Program) binary(n *ast.BinaryExpr, in scope, when formula) ([]branch, error) {
	pairs, err := p.list([]ast.Expr{n.X, n.Y}, in, when)
	if err != nil {
		return nil, err
	}
	var out []branch
	for _, pair := range pairs {
		a, b := pair.out.many[0], pair.out.many[1]
		if a.truth != nil && b.truth != nil && (n.Op == token.EQL || n.Op == token.NEQ) {
			same := or(and(a.truth, b.truth), and(a.truth.not(), b.truth.not()))
			if n.Op == token.NEQ {
				same = same.not()
			}
			out = append(out, branch{pair.when, boolean(same)})
			continue
		}
		if a.number == nil || b.number == nil {
			return nil, p.unsupported(n)
		}
		x, y := *a.number, *b.number
		var is formula
		switch n.Op {
		case token.ADD:
			out = append(out, p.keep(x.plus(y), n, in, pair.when))
		case token.SUB:
			out = append(out, p.keep(x.minus(y), n, in, pair.when))
		case token.MUL:
			switch {
			case y.isConstant():
				out = append(out, p.keep(x.scale(y.c), n, in, pair.when))
			case x.isConstant():
				out = append(out, p.keep(y.scale(x.c), n, in, pair.when))
			default:
				return nil, p.unsupported(n)
			}
		case token.QUO, token.REM:
			if !y.isConstant() || y.c.Sign() <= 0 {
				return nil, fmt.Errorf("%w: only division by a positive constant", p.unsupported(n))
			}
			out = append(out, p.divide(x, y.c, n.Op == token.REM, pair.when)...)
		case token.LSS:
			is = less(x, y)
		case token.LEQ:
			is = atMost(x, y)
		case token.GTR:
			is = less(y, x)
		case token.GEQ:
			is = atMost(y, x)
		case token.EQL:
			is = equal(x, y)
		case token.NEQ:
			is = equal(x, y).not()
		default:
			return nil, p.unsupported(n)
		}
		if is != nil {
			out = append(out, branch{pair.when, boolean(is)})
		}
	}
	return out, nil
}

// divide follows Go, which rounds towards 0: a new integer q with x = by*q + r, where r has the
// sign of x.
func (p *Program) divide(x linear, by *big.Int, remainder bool, when formula) []branch {
	if x.isConstant() {
		q, r := new(big.Int).QuoRem(x.c, by, new(big.Int))
		if remainder {
			q = r
		}
		return []branch{{when, numeric(constant(q))}}
	}
	p.fresh++
	q := variable(fmt.Sprintf("quotient %d", p.fresh))
	r := x.minus(q.scale(by))
	result := q
	if remainder {
		result = r
	}
	most := constant(new(big.Int).Sub(by, big.NewInt(1)))
	zero := number(0)
	return []branch{
		{and(when, atMost(zero, x), atMost(zero, r), atMost(r, most)), numeric(result)},
		{and(when, less(x, zero), atMost(r, zero), atMost(most.negate(), r)), numeric(result)},
	}
}

func (p *Program) apply(name string, node ast.Node, args []value, in scope, when formula) ([]branch, error) {
	if (name == "min" || name == "max") && len(args) == 2 && args[0].number != nil && args[1].number != nil {
		low, high := *args[0].number, *args[1].number
		if name == "max" {
			low, high = high, low
		}
		var out []branch
		for _, b := range []branch{
			{and(when, atMost(low, high)), numeric(*args[0].number)},
			{and(when, less(high, low)), numeric(*args[1].number)},
		} {
			if !dead(b.when) {
				out = append(out, b)
			}
		}
		return out, nil
	}
	f, ok := p.functions[name]
	if !ok {
		return nil, fmt.Errorf("no function %s", name)
	}
	if !in.inCode {
		for _, arg := range args { // a claim may only pass what an int64 can hold
			if arg.number != nil {
				p.risks = append(p.risks, risk{when, "an argument of " + name, *arg.number})
			}
		}
	}
	return p.call(f, args, when)
}

func fits(l linear) formula {
	return and(atMost(number(math.MinInt64), l), atMost(l, number(math.MaxInt64)))
}

// Holds works out a claim with no variables in it, like `Decide(1, 2, 3) == 4`.
func (p *Program) Holds(text string) (bool, error) {
	e, err := parser.ParseExpr(text)
	if err != nil {
		return false, err
	}
	p.risks = nil
	out, err := p.expr(e, scope{env{}, false}, truth(true))
	if err != nil {
		return false, err
	}
	for _, r := range p.risks {
		if fits(r.l) != truth(true) {
			return false, fmt.Errorf("%s overflows", r.what)
		}
	}
	if len(out) != 1 || out[0].when != truth(true) {
		return false, fmt.Errorf("%s has no single answer", text)
	}
	is, ok := out[0].out.truth.(truth)
	if !ok {
		return false, fmt.Errorf("%s is neither true nor false", text)
	}
	return bool(is), nil
}
