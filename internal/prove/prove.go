// Package prove proves claims about shipped functions, for every input an int can hold.
//
// It reads the source of the real function, so a proof is about the code that runs and cannot
// drift from it. It needs neither a Go toolchain nor an outside prover.
package prove

import (
	"fmt"
	"go/ast"
	"go/parser"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Claim is something that must hold whenever its assumptions do.
type Claim struct {
	Name  string   `toml:"name"`
	Given []string `toml:"given"`
	Let   []string `toml:"let"`  // Go assignments that call the code, like `a, b := F(x)`
	Show  string   `toml:"show"` // a Go condition. implies(a, b) is available too
}

// File is one file of claims, in proofs/.
type File struct {
	Source []string `toml:"source"` // Go files the claims are about
	Vars   []string `toml:"vars"`   // stand for any int
	Given  []string `toml:"given"`  // assumed by every claim in the file
	Claims []Claim  `toml:"claim"`
}

func Load(path string) (File, error) {
	var file File
	meta, err := toml.DecodeFile(path, &file)
	if err != nil {
		return file, fmt.Errorf("%s: %w", path, err)
	}
	if extra := meta.Undecoded(); len(extra) > 0 {
		return file, fmt.Errorf("%s: unknown key %s", path, extra[0])
	}
	return file, nil
}

func (p *Program) condition(text string, in scope, when formula) (formula, error) {
	e, err := parser.ParseExpr(text)
	if err != nil {
		return nil, fmt.Errorf("%q: %w", text, err)
	}
	ways, err := p.expr(e, in, when)
	if err != nil {
		return nil, err
	}
	var out []formula
	for _, way := range ways {
		if way.out.truth == nil {
			return nil, fmt.Errorf("%q is not a condition", text)
		}
		out = append(out, and(way.when, way.out.truth))
	}
	return or(out...), nil
}

// Refute gives "" if the claim is proved, and otherwise why not. Undecided is a failure, never a
// pass. An error means the claim itself makes no sense.
func (p *Program) Refute(file File, claim Claim) (string, error) {
	start := scope{env{}, false}
	assumed := formula(truth(true))
	for _, name := range file.Vars {
		start.env[name] = numeric(variable(name))
		assumed = and(assumed, fits(variable(name)))
	}
	p.risks = nil
	for _, text := range append(slices.Clone(file.Given), claim.Given...) {
		holds, err := p.condition(text, start, truth(true))
		if err != nil {
			return "", err
		}
		assumed = and(assumed, holds)
	}
	switch got, _ := satisfy(assumed); got {
	case impossible:
		return "its assumptions can never hold, so it says nothing", nil
	case undecided:
		return "undecided: could not find any input that meets its assumptions", nil
	}

	var body []ast.Stmt
	for _, text := range claim.Let {
		tree, err := parser.ParseFile(p.files, "", "package p; func _() { "+text+" }", 0)
		if err != nil {
			return "", fmt.Errorf("%q: %w", text, err)
		}
		body = append(body, tree.Decls[0].(*ast.FuncDecl).Body.List...)
	}
	show, err := parser.ParseExpr(claim.Show)
	if err != nil {
		return "", fmt.Errorf("%q: %w", claim.Show, err)
	}
	ways, err := p.block(append(body, &ast.ReturnStmt{Results: []ast.Expr{show}}), start, truth(true))
	if err != nil {
		return "", err
	}
	for _, r := range p.risks {
		if problem := p.search(file, and(assumed, r.when, fits(r.l).not())); problem != "" {
			return r.what + " can overflow, " + problem, nil
		}
	}
	for _, way := range ways {
		if way.out.truth == nil {
			return "", fmt.Errorf("%q is not a condition", claim.Show)
		}
		if problem := p.search(file, and(assumed, way.when, way.out.truth.not())); problem != "" {
			return "false " + problem, nil
		}
	}
	return "", nil
}

// search looks for a counterexample. "" means there is none.
func (p *Program) search(file File, f formula) string {
	got, at := satisfy(f)
	switch got {
	case impossible:
		return ""
	case undecided:
		return "or at least undecided"
	}
	var values []string
	for _, name := range slices.Sorted(maps.Keys(at)) {
		if slices.Contains(file.Vars, name) {
			values = append(values, name+" = "+at[name].String())
		}
	}
	return "when " + strings.Join(values, ", ")
}

// Run checks every claim in the files, says how each went, and counts the proved ones.
func Run(root string, patterns []string, say func(string)) (proved, failed int, err error) {
	for _, pattern := range patterns {
		paths, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return proved, failed, err
		}
		if len(paths) == 0 {
			return proved, failed, fmt.Errorf("no claims in %s", pattern)
		}
		for _, path := range paths {
			file, err := Load(path)
			if err != nil {
				return proved, failed, err
			}
			program := NewProgram()
			for _, source := range file.Source {
				text, err := os.ReadFile(filepath.Join(root, source))
				if err != nil {
					return proved, failed, err
				}
				if err := program.Add(source, string(text)); err != nil {
					return proved, failed, err
				}
			}
			for _, claim := range file.Claims {
				problem, err := program.Refute(file, claim)
				if err != nil {
					return proved, failed, fmt.Errorf("%s: %s: %w", path, claim.Name, err)
				}
				if problem == "" {
					proved++
					say("proved: " + claim.Name)
				} else {
					failed++
					say("FAILED: " + claim.Name + "\n  " + problem)
				}
			}
		}
	}
	return proved, failed, nil
}
